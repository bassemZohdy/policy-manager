package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/evaluator"
	"github.com/bassemZohdy/policy-manager/spec"
)

// Issue is one finding of policy validation.
type Issue struct {
	// Severity is error or warning. Only errors make a policy invalid.
	Severity string `json:"severity"`
	// Code is stable and machine-readable, for example SCHEMA or
	// DUPLICATE_RULE_ID.
	Code string `json:"code"`
	// Path locates the finding in the document, for example
	// /body/rules/0/when.
	Path    string `json:"path"`
	Message string `json:"message"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
}

// Issues is a list of findings.
type Issues []Issue

// HasErrors reports whether any finding is an error.
func (is Issues) HasErrors() bool {
	for _, i := range is {
		if i.Severity == "error" {
			return true
		}
	}
	return false
}

func (is Issues) Error() string {
	var parts []string
	for _, i := range is {
		if i.Severity == "error" {
			parts = append(parts, fmt.Sprintf("%s: %s", i.Path, i.Message))
		}
	}
	return strings.Join(parts, "; ")
}

// Options are the limits applied when a policy is compiled. They are
// safety limits (ADR-007): exceeding one rejects the policy, it never
// changes what a valid policy decides.
type Options struct {
	// MaxRules rejects a policy with more rules. 0 means no limit. The
	// rules of the policies it refers to count too.
	MaxRules int
	// OutcomeTypes are the shared outcome types by name (FR-1.9). A draft
	// that names one gets its definition from here. A published version
	// carries the definition it was published with, and needs none.
	OutcomeTypes map[string]map[string]any
	// Resolve returns the compiled policy a reference stands for
	// (FR-1.10). nil: a policy that refers to another cannot be compiled.
	// A Linker provides it, and refuses cycles.
	Resolve func(id string) (*Policy, error)
	// Evaluators are the evaluators that leaves can be answered by
	// (FR-1.11). When set, a policy that names an evaluator which is not
	// among them, or is of another type, is not compiled: this is how a
	// runtime refuses a bundle it cannot serve. nil: leaves are checked
	// for form only and are INDETERMINATE when evaluated, as in a place
	// that authors policies and does not run evaluators.
	Evaluators evaluator.Resolver
	// AgentReviewPending: a policy with an agent leaf in mode enforce and
	// no record of a review is valid, with a warning, and reports
	// NeedsAgentReview. Set where such a policy is written and waits for
	// its review; a runtime leaves it unset and refuses the policy.
	AgentReviewPending bool
}

// MaxEvaluatorTimeout is the longest timeout a leaf may ask for.
const MaxEvaluatorTimeout = 30 * time.Second

// Defaults of the circuit breaker of a leaf (FR-4.10). They are part of
// the policy model, not of deployment configuration, because an open
// circuit changes what a decision is.
const (
	DefaultBreakerFailures = 5
	DefaultBreakerCooldown = 10 * time.Second
)

// MaxReferenceDepth is how long a chain of references may be: a policy
// that refers to a policy that refers to a policy is a chain of two.
const MaxReferenceDepth = 5

// Policy is a validated, compiled policy, ready for concurrent evaluation.
type Policy struct {
	ID        string
	Namespace string // empty: the policy belongs to no namespace
	Version   int
	Mode      string
	Language  string
	// Doc is the normalized policy document (plain JSON values).
	Doc map[string]any

	eng         engine.Engine
	inputSchema *jsonschema.Schema
	inputTypes  *typeNode
	outcome     outcomeType
	root        *node
	hasDefault  bool
	def         fixedOutcome
	onInd       onIndeterminate
	ruleCount   int
	redaction   *Redaction
	refs        []*Policy // the policies it refers to, in document order
	leaves      []Leaf    // its evaluator leaves, in document order
	agentReview bool      // an agent leaf in mode enforce without the record of a review
	depth       int       // the longest chain of references below it
}

// References are the policies this one refers to, as it was compiled:
// the versions that answer where it runs.
func (p *Policy) References() []*Policy { return p.refs }

// OutcomeTypeName is the shared outcome type the policy names, or "".
func (p *Policy) OutcomeTypeName() string {
	ot, _ := p.Doc["outcomeType"].(map[string]any)
	name, _ := ot["ref"].(string)
	return name
}

// Redaction is what the policy keeps out of the decision log; nil when it
// keeps nothing out.
func (p *Policy) Redaction() *Redaction {
	if p == nil {
		return nil
	}
	return p.redaction
}

type outcomeType struct {
	enum   bool
	values map[string]int // value -> rank, lower ranks higher (deny-overrides)
	permit map[string]int // the same for permit-overrides: open first, closed last
	number bool           // a value type whose schema is a number or an integer
	array  bool           // a value type whose schema is an array
	closed string
	open   string
	schema *jsonschema.Schema
}

type fixedOutcome struct {
	outcome any
	reason  string
}

type onIndeterminate struct {
	kind string // error, outcome, escalate
	fixedOutcome
}

// leafEval is an evaluator leaf (FR-1.11): a node answered by an evaluator
// outside the policy's own rules, within a timeout, behind a circuit
// breaker (FR-4.10).
// classify is the part of a classifier leaf that says which text is
// labelled and what a score means (FR-6.3). The thresholds are here, in
// the policy, and not in the classifier or its configuration.
type classify struct {
	text   []string // the path of the text in the input
	labels []string // the labels asked about, each once, in the order of the policy
	asked  map[string]bool
	rules  []labelRule
}

// labelRule fires when the score of its label is at least its threshold.
type labelRule struct {
	label       string
	atLeast     float64
	outcome     any
	reason      string
	obligations []map[string]any
}

type leafEval struct {
	name     string
	typ      string
	timeout  time.Duration
	params   map[string]any
	classify *classify           // nil: the evaluator answers with an outcome
	ev       evaluator.Evaluator // nil: there is none where this policy was compiled
	failures int                 // consecutive failures that open the circuit
	cooldown time.Duration       // how long it stays open

	mu        sync.Mutex
	failed    int
	openUntil time.Time
}

// Leaf describes an evaluator leaf of a policy.
type Leaf struct {
	Node      string `json:"node"`
	Evaluator string `json:"evaluator"`
	Type      string `json:"type"`
}

// Leaves are the evaluator leaves of the policy, in document order.
func (p *Policy) Leaves() []Leaf { return p.leaves }

// NeedsAgentReview reports that the policy has an agent leaf, mode enforce
// and no record of a review (FR-6.4): it can be written and tested, and is
// published only through a review.
func (p *Policy) NeedsAgentReview() bool { return p.agentReview }

type node struct {
	path        string   // where the node is in the document, for example /body/rules/0
	sources     []string // the condition texts: when, or the cells of a table row
	id          string
	set         bool
	combinator  string
	skip        bool
	children    []*node
	order       []*node           // children in the order a priority set tries them
	hitPolicy   string            // set on a decision table; its rows are the children
	cells       []engine.Compiled // a table row: its cells in column order, in place of when
	isRow       bool
	unchecked   bool // the outcome is checked by the parent, not here
	priority    int64
	ref         *Policy   // a reference: the policy that is evaluated in its place
	leaf        *leafEval // an evaluator leaf: who is asked in its place
	refAnswer   bool      // the reference takes the other policy's answer, not only the result of its rules
	when        engine.Compiled
	outcome     any
	outcomeExpr engine.Compiled
	reason      string
	obligations []map[string]any
}

// Rules is the number of leaf rules.
func (p *Policy) Rules() int { return p.ruleCount }

// DefaultOutcome is the outcome the policy gives when no rule fires. ok is
// false when the policy has no default.
func (p *Policy) DefaultOutcome() (outcome any, ok bool) {
	if !p.hasDefault {
		return nil, false
	}
	return p.def.outcome, true
}

// IndeterminateOutcome is the outcome the policy gives when it could not
// be evaluated, with fail-closed and fail-open resolved to the outcome
// they stand for. ok is false when the policy answers INDETERMINATE
// instead of an outcome.
func (p *Policy) IndeterminateOutcome() (outcome any, ok bool) {
	if p.onInd.kind != "outcome" {
		return nil, false
	}
	return p.onInd.outcome, true
}

// ParseDocument decodes a policy document from JSON or YAML (chosen by
// name's extension; anything but .yaml/.yml is JSON) into plain values.
func ParseDocument(name string, raw []byte) (map[string]any, error) {
	v, err := spec.Decode(name, raw)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("a policy document must be a mapping")
	}
	return m, nil
}

// Compile validates a policy document and compiles it. It returns every
// finding; the policy is nil when any of them is an error. doc holds plain
// JSON values (as from ParseDocument or encoding/json).
func Compile(doc map[string]any, engines engine.Resolver, opts Options) (*Policy, Issues) {
	var issues Issues
	fail := func(code, path, format string, a ...any) {
		issues = append(issues, Issue{Severity: "error", Code: code, Path: path, Message: fmt.Sprintf(format, a...)})
	}

	// Normalize through JSON so numbers are json.Number whatever the caller
	// decoded with, and the caller's document is never aliased.
	raw, err := json.Marshal(doc)
	if err != nil {
		fail("SCHEMA", "", "the document is not plain JSON data: %v", err)
		return nil, issues
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		fail("SCHEMA", "", "%v", err)
		return nil, issues
	}
	doc = v.(map[string]any)

	// A shared outcome type (FR-1.9). A draft takes the definition from
	// the registry; a version keeps the one it was published with, so a
	// later change of the shared type does not change what it returns.
	if ot, ok := doc["outcomeType"].(map[string]any); ok {
		if name, ok := ot["ref"].(string); ok {
			_, published := doc["version"]
			_, inline := ot["kind"]
			shared, known := opts.OutcomeTypes[name]
			switch {
			case known && !(published && inline):
				resolved := map[string]any{"ref": name}
				for k, v := range toNumbers(shared).(map[string]any) {
					if k == "kind" || k == "values" || k == "closed" || k == "open" || k == "schema" {
						resolved[k] = v
					}
				}
				if inline && !sameJSON(withoutRef(ot), withoutRef(resolved)) {
					issues = append(issues, Issue{Severity: "warning", Code: "OUTCOME_TYPE_REPLACED", Path: "/outcomeType",
						Message: fmt.Sprintf("the definition written here differs from the shared outcome type %s; the shared type is used", name)})
				}
				doc["outcomeType"] = resolved
			case !inline:
				fail("OUTCOME_TYPE_NOT_FOUND", "/outcomeType/ref", "there is no shared outcome type named %s", name)
				return nil, issues
			}
		}
	}

	// 1. The published schema.
	schema, err := spec.Schema(spec.PolicySchema)
	if err != nil {
		fail("INTERNAL", "", "policy schema: %v", err)
		return nil, issues
	}
	if err := schema.Validate(doc); err != nil {
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			for _, leaf := range schemaLeaves(ve) {
				fail("SCHEMA", leaf.path, "%s", leaf.message)
			}
		} else {
			fail("SCHEMA", "", "%v", err)
		}
		return nil, issues
	}

	p := &Policy{Doc: doc}
	p.ID, _ = doc["id"].(string)
	if n, ok := doc["version"].(json.Number); ok {
		i, _ := n.Int64()
		p.Version = int(i)
	}
	p.Mode, _ = doc["mode"].(string)
	p.Namespace, _ = doc["namespace"].(string)
	if l, ok := doc["log"].(map[string]any); ok {
		list, _ := l["redact"].([]any)
		p.redaction = newRedaction(list)
	}
	p.Language, _ = doc["language"].(string)

	// 2. Semantic rules (spec/policy.md).
	eng, ok := engines.EngineFor(p.Language)
	if !ok {
		fail("UNSUPPORTED_LANGUAGE", "/language", "no engine is registered for the language %s (supported: %s)", p.Language, strings.Join(engines.Languages(), ", "))
	}
	p.eng = eng

	inputSchema, _ := doc["inputSchema"].(map[string]any)
	p.inputSchema, err = compileSchema(inputSchema)
	if err != nil {
		fail("INVALID_INPUT_SCHEMA", "/inputSchema", "inputSchema is not a valid JSON Schema: %v", firstLine(err))
	}
	p.inputTypes = typesOf(inputSchema)

	ot := doc["outcomeType"].(map[string]any)
	if ot["kind"] == "enum" {
		p.outcome.enum = true
		p.outcome.closed, _ = ot["closed"].(string)
		p.outcome.open, _ = ot["open"].(string)
		var values []string
		for _, v := range ot["values"].([]any) {
			values = append(values, v.(string))
		}
		has := func(s string) bool {
			for _, v := range values {
				if v == s {
					return true
				}
			}
			return false
		}
		if p.outcome.closed != "" && !has(p.outcome.closed) {
			fail("INVALID_OUTCOME_TYPE", "/outcomeType/closed", "closed value %s is not one of the values", p.outcome.closed)
		}
		if p.outcome.open != "" && !has(p.outcome.open) {
			fail("INVALID_OUTCOME_TYPE", "/outcomeType/open", "open value %s is not one of the values", p.outcome.open)
		}
		if p.outcome.closed != "" && p.outcome.closed == p.outcome.open {
			fail("INVALID_OUTCOME_TYPE", "/outcomeType/open", "closed and open must be different values")
		}
		// Rank for deny-overrides: closed first, then the declaration
		// order, open last (spec/policy.md).
		p.outcome.values, p.outcome.permit = map[string]int{}, map[string]int{}
		rank := 1
		for _, v := range values {
			switch v {
			case p.outcome.closed:
				p.outcome.values[v], p.outcome.permit[v] = 0, len(values)+1
			case p.outcome.open:
				p.outcome.values[v], p.outcome.permit[v] = len(values)+1, 0
			default:
				p.outcome.values[v], p.outcome.permit[v] = rank, rank
				rank++
			}
		}
	} else {
		switch ot["schema"].(map[string]any)["type"] {
		case "number", "integer":
			p.outcome.number = true
		case "array":
			p.outcome.array = true
		}
		p.outcome.schema, err = compileSchema(ot["schema"].(map[string]any))
		if err != nil {
			fail("INVALID_OUTCOME_TYPE", "/outcomeType/schema", "outcomeType.schema is not a valid JSON Schema: %v", firstLine(err))
		}
	}
	checkOutcome := func(path string, v any) any {
		plain := toPlain(v)
		if msg := p.outcome.check(plain); msg != "" {
			fail("INVALID_OUTCOME", path, "%s", msg)
		}
		return plain
	}

	switch d := doc["default"].(type) {
	case map[string]any:
		p.hasDefault = true
		p.def.outcome = checkOutcome("/default/outcome", d["outcome"])
		p.def.reason, _ = d["reason"].(string)
	}
	switch o := doc["onIndeterminate"].(type) {
	case string:
		switch o {
		case "error":
			p.onInd.kind = "error"
		case "fail-closed":
			p.onInd.kind, p.onInd.outcome = "outcome", p.outcome.closed
		case "fail-open":
			p.onInd.kind, p.onInd.outcome = "outcome", p.outcome.open
		case "escalate":
			p.onInd.kind = "escalate"
		default:
			fail("UNSUPPORTED_ON_INDETERMINATE", "/onIndeterminate", "%s is not a way to handle INDETERMINATE", o)
		}
	case map[string]any:
		p.onInd.kind = "outcome"
		p.onInd.outcome = checkOutcome("/onIndeterminate/outcome", o["outcome"])
		p.onInd.reason, _ = o["reason"].(string)
	}

	ids := map[string]string{}
	compileAt := func(path, source string, kind engine.ResultKind) engine.Compiled {
		if eng == nil {
			return nil
		}
		c, errs := eng.Compile(source, kind, inputSchema)
		for _, ce := range errs {
			issues = append(issues, Issue{Severity: "error", Code: "EXPRESSION", Path: path, Message: ce.Message, Line: ce.Line, Column: ce.Column})
		}
		return c
	}
	// leaf fills in what a rule and a table row share: the then part. A row of
	// a collect table produces one element of the outcome, so its outcome is
	// not checked on its own.
	leaf := func(n *node, path string, then map[string]any, checked bool) {
		n.unchecked = !checked
		n.reason, _ = then["reason"].(string)
		if obs, ok := then["obligations"].([]any); ok {
			for _, o := range obs {
				n.obligations = append(n.obligations, toPlain(o).(map[string]any))
			}
		}
		if src, ok := then["outcomeExpr"].(string); ok {
			n.outcomeExpr = compileAt(path+"/then/outcomeExpr", src, engine.Value)
		} else if checked {
			n.outcome = checkOutcome(path+"/then/outcome", then["outcome"])
		} else {
			n.outcome = toPlain(then["outcome"])
		}
	}
	var agents []string // the ids of the agent leaves
	var build func(path string, raw map[string]any, depth int) *node
	build = func(path string, raw map[string]any, depth int) *node {
		n := &node{path: path}
		n.id, _ = raw["id"].(string)
		if n.id != "" {
			if prev, dup := ids[n.id]; dup {
				fail("DUPLICATE_RULE_ID", path+"/id", "rule id %s is already used at %s", n.id, prev)
			}
			ids[n.id] = path
		}
		if raw["kind"] == "policy" {
			target, _ := raw["policy"].(string)
			p.ruleCount++
			refFail := func(code, format string, a ...any) *node {
				fail(code, path+"/policy", format, a...)
				return n
			}
			if depth == 0 {
				return refFail("REFERENCE_AS_BODY", "a reference is a child of a rule set; a body that is only a reference would be the other policy under a second name")
			}
			if target == p.ID {
				return refFail("REFERENCE_CYCLE", "a policy cannot refer to itself")
			}
			if opts.Resolve == nil {
				return refFail("REFERENCE_NOT_FOUND", "policy %s cannot be looked up here: references are resolved where the policies of an environment are known", target)
			}
			ref, err := opts.Resolve(target)
			if err != nil {
				var re *ReferenceError
				if errors.As(err, &re) {
					return refFail(re.Code, "%s", re.Message)
				}
				return refFail("REFERENCE_NOT_FOUND", "policy %s: %v", target, err)
			}
			if !sameJSON(withoutRef(mapOf(ref.Doc["outcomeType"])), withoutRef(ot)) {
				return refFail("REFERENCE_OUTCOME_TYPE", "policy %s@%d has a different outcome type; a policy and the policies it refers to must have the same one, which a shared outcome type guarantees", ref.ID, ref.Version)
			}
			if ref.Mode == ModeAdvisory && p.Mode == ModeEnforce {
				return refFail("REFERENCE_MODE", "policy %s@%d is in advisory mode: its answer is advice, and a policy in enforce mode would turn it into a verdict", ref.ID, ref.Version)
			}
			if ref.depth+1 > MaxReferenceDepth {
				return refFail("REFERENCE_TOO_DEEP", "the chain of references through %s is longer than %d", target, MaxReferenceDepth)
			}
			n.ref, n.refAnswer = ref, raw["use"] == "answer"
			p.refs = append(p.refs, ref)
			p.depth = max(p.depth, ref.depth+1)
			p.ruleCount += ref.ruleCount
			return n
		}
		if raw["kind"] == "evaluator" {
			p.ruleCount++
			l := &leafEval{failures: DefaultBreakerFailures, cooldown: DefaultBreakerCooldown}
			l.name, _ = raw["evaluator"].(string)
			l.typ, _ = raw["type"].(string)
			if params, ok := raw["params"].(map[string]any); ok {
				l.params = toPlain(params).(map[string]any)
			}
			if depth == 0 {
				fail("EVALUATOR_AS_BODY", path, "an evaluator leaf is a child of a rule set, so that the policy says what happens when the evaluator does not decide")
			}
			duration := func(key string, v any, max time.Duration) time.Duration {
				text, _ := v.(string)
				d, err := time.ParseDuration(text)
				if err != nil || d <= 0 || (max > 0 && d > max) {
					limit := ""
					if max > 0 {
						limit = fmt.Sprintf(", at most %s", max)
					}
					fail("EVALUATOR_TIMEOUT", path+"/"+key, "%s is not a duration above zero%s", text, limit)
				}
				return d
			}
			l.timeout = duration("timeout", raw["timeout"], MaxEvaluatorTimeout)
			if b, ok := raw["breaker"].(map[string]any); ok {
				if v, ok := b["failures"]; ok {
					f, _ := v.(json.Number).Int64()
					l.failures = int(f)
				}
				if v, ok := b["cooldown"]; ok {
					l.cooldown = duration("breaker/cooldown", v, 0)
				}
			}
			if c, ok := raw["classify"].(map[string]any); ok {
				if l.typ != evaluator.TypeClassifier {
					fail("CLASSIFY_TYPE", path+"/classify", "only a leaf of type classifier has a classify part")
				}
				text, _ := c["text"].(string)
				cl := &classify{text: strings.Split(text, ".")}
				labels, _ := c["labels"].([]any)
				for i, e := range labels {
					m, _ := e.(map[string]any)
					then, _ := m["then"].(map[string]any)
					r := labelRule{}
					r.label, _ = m["label"].(string)
					r.atLeast, _ = m["atLeast"].(json.Number).Float64()
					r.outcome = checkOutcome(fmt.Sprintf("%s/classify/labels/%d/then/outcome", path, i), then["outcome"])
					r.reason, _ = then["reason"].(string)
					if obs, ok := then["obligations"].([]any); ok {
						for _, o := range obs {
							r.obligations = append(r.obligations, toPlain(o).(map[string]any))
						}
					}
					if !cl.asked[r.label] {
						if cl.asked == nil {
							cl.asked = map[string]bool{}
						}
						cl.asked[r.label] = true
						cl.labels = append(cl.labels, r.label)
					}
					cl.rules = append(cl.rules, r)
				}
				l.classify = cl
			}
			// An agent judges, and is not deterministic: its answer is
			// logged or given as advice until a person has reviewed the
			// step to enforce (FR-6.4).
			if l.typ == evaluator.TypeAgent {
				agents = append(agents, n.id)
			}
			if opts.Evaluators != nil {
				ev, ok := opts.Evaluators.Evaluator(l.name)
				switch {
				case !ok:
					fail("EVALUATOR_NOT_FOUND", path+"/evaluator", "there is no evaluator named %s here", l.name)
				case ev.Capabilities().Type != l.typ:
					fail("EVALUATOR_TYPE", path+"/type", "evaluator %s is of type %s, not %s", l.name, ev.Capabilities().Type, l.typ)
				default:
					l.ev = ev
					if c, ok := ev.(evaluator.ParamChecker); ok {
						if err := c.CheckParams(l.params); err != nil {
							fail("EVALUATOR_PARAMS", path+"/params", "evaluator %s: %v", l.name, err)
						}
					}
				}
			}
			n.leaf = l
			p.leaves = append(p.leaves, Leaf{Node: n.id, Evaluator: l.name, Type: l.typ})
			return n
		}
		if raw["kind"] == "table" {
			n.set = true
			n.hitPolicy, _ = raw["hitPolicy"].(string)
			if n.hitPolicy == "collect" && !p.outcome.array {
				fail("COLLECT_NEEDS_ARRAY", path+"/hitPolicy", "collect returns a list: outcomeType.schema must have type array")
			}
			var columns []string
			known := map[string]bool{}
			for i, c := range raw["columns"].([]any) {
				id, _ := c.(map[string]any)["id"].(string)
				if known[id] {
					fail("UNKNOWN_COLUMN", fmt.Sprintf("%s/columns/%d/id", path, i), "column id %s is used twice", id)
				}
				known[id] = true
				columns = append(columns, id)
			}
			for i, r := range raw["rows"].([]any) {
				rpath := fmt.Sprintf("%s/rows/%d", path, i)
				rraw := r.(map[string]any)
				row := &node{isRow: true, path: rpath}
				row.id, _ = rraw["id"].(string)
				if prev, dup := ids[row.id]; dup {
					fail("DUPLICATE_RULE_ID", rpath+"/id", "rule id %s is already used at %s", row.id, prev)
				}
				ids[row.id] = rpath
				if pr, has := rraw["priority"]; has {
					if n.hitPolicy != "priority" {
						fail("PRIORITY_NOT_USED", rpath+"/priority", "priority only has an effect in a table with hit policy priority; this one is %s", n.hitPolicy)
					}
					row.priority, _ = toPlain(pr).(int64)
				}
				when, _ := rraw["when"].(map[string]any)
				names := make([]string, 0, len(when))
				for name := range when {
					names = append(names, name)
				}
				sort.Strings(names)
				for _, name := range names {
					if !known[name] {
						fail("UNKNOWN_COLUMN", rpath+"/when/"+name, "%s is not a column of this table", name)
					}
				}
				p.ruleCount++
				for _, col := range columns {
					if src, ok := when[col].(string); ok {
						row.cells = append(row.cells, compileAt(rpath+"/when/"+col, src, engine.Condition))
						row.sources = append(row.sources, src)
					}
				}
				leaf(row, rpath, rraw["then"].(map[string]any), n.hitPolicy != "collect")
				n.children = append(n.children, row)
			}
			if n.hitPolicy == "priority" {
				n.order = append([]*node{}, n.children...)
				sort.SliceStable(n.order, func(i, j int) bool { return n.order[i].priority > n.order[j].priority })
			}
			return n
		}
		if raw["kind"] == "ruleSet" {
			n.set = true
			n.combinator, _ = raw["combinator"].(string)
			if (n.combinator == "sum" || n.combinator == "max") && !p.outcome.number {
				fail("COMBINATOR_NEEDS_NUMBER", path+"/combinator", "%s combines numbers: outcomeType.schema must have type number or integer", n.combinator)
			}
			if raw["onChildIndeterminate"] == "skip" {
				n.skip = true
				issues = append(issues, Issue{Severity: "warning", Code: "SKIP_CHILD_INDETERMINATE", Path: path + "/onChildIndeterminate",
					Message: "onChildIndeterminate: skip ignores rules that fail to evaluate; a failing deny rule will not deny"})
			}
			if depth > 0 {
				fail("NESTING_NOT_SUPPORTED", path, "a rule set inside a rule set is not available yet; Phase 1 accepts one level of rules (ADR-013)")
				return n
			}
			agentSeen := false
			for i, c := range raw["rules"].([]any) {
				cpath := fmt.Sprintf("%s/rules/%d", path, i)
				child := build(cpath, c.(map[string]any), depth+1)
				if pr, has := c.(map[string]any)["priority"]; has {
					if n.combinator != "priority" {
						fail("PRIORITY_NOT_USED", cpath+"/priority", "priority only has an effect under a rule set with combinator priority; this one is %s", n.combinator)
					}
					child.priority, _ = toPlain(pr).(int64)
				}
				n.children = append(n.children, child)
				// Deterministic first (FR-6.4): an agent is asked only
				// when nothing before it decided, which only first-match
				// promises, and only when nothing deterministic follows.
				isAgent := child.leaf != nil && child.leaf.typ == evaluator.TypeAgent
				switch {
				case isAgent && n.combinator != "first-match":
					fail("AGENT_ORDER", cpath, "an agent leaf is a child of a first-match rule set, so that it is asked only when no rule before it decided; this one is %s", n.combinator)
				case isAgent:
					agentSeen = true
				case agentSeen:
					fail("AGENT_ORDER", cpath, "%s comes after an agent leaf; rules and other evaluators come first, so that the agent is asked only when they did not decide", child.id)
				}
			}
			if n.combinator == "priority" {
				n.order = append([]*node{}, n.children...)
				sort.SliceStable(n.order, func(i, j int) bool { return n.order[i].priority > n.order[j].priority })
			}
			return n
		}
		p.ruleCount++
		n.when = compileAt(path+"/when", raw["when"].(string), engine.Condition)
		n.sources = []string{raw["when"].(string)}
		leaf(n, path, raw["then"].(map[string]any), true)
		return n
	}
	p.root = build("/body", doc["body"].(map[string]any), 0)
	// An agent never enforces on the word of the author alone (FR-6.4,
	// ADR-033): a policy with an agent leaf enforces only when it carries
	// the record of a review that approved exactly that.
	approval, approved := doc["agentEnforcement"].(map[string]any)
	needs := len(agents) > 0 && p.Mode == ModeEnforce
	switch {
	case needs && !approved && opts.AgentReviewPending:
		p.agentReview = true
		issues = append(issues, Issue{Severity: "warning", Code: "AGENT_NEEDS_REVIEW", Path: "/mode",
			Message: fmt.Sprintf("this policy has an agent leaf (%s) and mode enforce: publishing it needs the approval of a second person", strings.Join(agents, ", "))})
	case needs && !approved:
		fail("AGENT_MODE", "/mode", "a policy with an agent leaf (%s) runs in shadow or advisory mode, or in enforce after a review approved it", strings.Join(agents, ", "))
	case approved && !needs:
		fail("AGENT_APPROVAL", "/agentEnforcement", "agentEnforcement is the record of a review that let an agent leaf enforce; this policy has no agent leaf in mode enforce")
	case approved && approval["approvedBy"] == approval["requestedBy"]:
		fail("AGENT_APPROVAL", "/agentEnforcement", "the approval of an enforcing agent is given by a second person")
	}
	if _, has := doc["body"].(map[string]any)["priority"]; has {
		fail("PRIORITY_NOT_USED", "/body/priority", "priority only has an effect under a rule set with combinator priority; the body has no parent")
	}
	if opts.MaxRules > 0 && p.ruleCount > opts.MaxRules {
		fail("TOO_MANY_RULES", "/body", "the policy has %d rules, the limit is %d%s", p.ruleCount, opts.MaxRules, map[bool]string{true: " (the rules of the policies it refers to count too)"}[len(p.refs) > 0])
	}

	sort.SliceStable(issues, func(i, j int) bool { return issues[i].Severity < issues[j].Severity })
	if issues.HasErrors() {
		return nil, issues
	}
	return p, issues
}

// ReferenceError is why a reference could not be resolved. Its code is the
// code of the validation issue.
type ReferenceError struct{ Code, Message string }

func (e *ReferenceError) Error() string { return e.Message }

// withoutRef is an outcome type without its name: what it is, whatever it
// is called.
func withoutRef(ot map[string]any) map[string]any {
	out := make(map[string]any, len(ot))
	for k, v := range ot {
		if k != "ref" {
			out[k] = v
		}
	}
	return out
}

func sameJSON(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// toNumbers converts a decoded JSON value to the form Compile works on,
// with json.Number for numbers.
func toNumbers(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	out, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return v
	}
	return out
}

// check returns "" when v conforms to the outcome type, else why not.
func (t *outcomeType) check(v any) string {
	if v == nil {
		return "an outcome cannot be null"
	}
	if t.enum {
		s, ok := v.(string)
		if !ok {
			return fmt.Sprintf("the outcome must be one of the declared values, got %v", v)
		}
		if _, ok := t.values[s]; !ok {
			return fmt.Sprintf("%s is not one of the declared outcome values", s)
		}
		return ""
	}
	if t.schema == nil {
		return ""
	}
	if err := t.schema.Validate(v); err != nil {
		return "the outcome does not match outcomeType.schema: " + firstLine(lastLeaf(err))
	}
	return ""
}

// CheckSchema says whether doc is a JSON Schema an outcome type or an
// input schema can use: valid, and without references to other documents.
func CheckSchema(doc map[string]any) error {
	_, err := compileSchema(toNumbers(doc).(map[string]any))
	if err != nil {
		return errors.New(firstLine(err))
	}
	return nil
}

func compileSchema(doc map[string]any) (*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	// Self-contained schemas only: nothing is read from a file or a URL
	// (spec/policy.md, "Input schema").
	c.UseLoader(noLoader{})
	const url = "urn:policy-manager:inline"
	if err := c.AddResource(url, doc); err != nil {
		return nil, err
	}
	return c.Compile(url)
}

type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("a $ref may only point inside the same schema, not to %s", url)
}

type schemaLeaf struct{ path, message string }

func schemaLeaves(ve *jsonschema.ValidationError) []schemaLeaf {
	var out []schemaLeaf
	seen := map[string]bool{}
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) > 0 {
			for _, c := range e.Causes {
				walk(c)
			}
			return
		}
		l := schemaLeaf{path: "/" + strings.Join(e.InstanceLocation, "/"), message: e.ErrorKind.LocalizedString(printer)}
		if l.path == "/" {
			l.path = ""
		}
		if key := l.path + "\x00" + l.message; !seen[key] {
			seen[key] = true
			out = append(out, l)
		}
	}
	walk(ve)
	return out
}

func lastLeaf(err error) error {
	var ve *jsonschema.ValidationError
	if errors.As(err, &ve) {
		if leaves := schemaLeaves(ve); len(leaves) > 0 {
			l := leaves[0]
			if l.path == "" {
				return errors.New(l.message)
			}
			return fmt.Errorf("%s: %s", l.path, l.message)
		}
	}
	return err
}

func firstLine(err error) string {
	s := err.Error()
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// toPlain converts decoded JSON (json.Number, float64 or Go integers) to
// the plain value model: integral numbers within the safe-integer range are
// int64, other numbers float64. Maps and slices are copied.
func toPlain(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = toPlain(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = toPlain(e)
		}
		return out
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return x.String()
		}
		return plainNumber(f)
	case float64:
		return plainNumber(x)
	case float32:
		return plainNumber(float64(x))
	case int:
		return int64(x)
	case int32:
		return int64(x)
	case int64:
		return x
	}
	return v
}

const maxSafeInteger = 1 << 53

func plainNumber(f float64) any {
	if f == math.Trunc(f) && math.Abs(f) <= maxSafeInteger {
		return int64(f)
	}
	return f
}

// The modes of a policy (FR-4.9, ADR-023). An enforce policy gives the
// verdict. An advisory policy answers too, and its answer is marked as
// advice that the caller must not enforce. A shadow policy is evaluated
// and logged and never answers: the caller gets what it would get if the
// shadow version did not exist.
const (
	ModeEnforce  = "enforce"
	ModeShadow   = "shadow"
	ModeAdvisory = "advisory"
)
