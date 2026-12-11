package core

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/bassemZohdy/policy-manager/core/engine"
)

// Codes of the findings of Analyze (FR-2.10).
const (
	IssueNeverMatches = "RULE_NEVER_MATCHES"
	IssueUnreachable  = "UNREACHABLE_RULE"
	IssueOverlap      = "OVERLAP"
	IssueConflict     = "CONFLICT"
	IssueGap          = "GAP"
)

const (
	maxAnalysisCells    = 20000 // combinations looked at when searching for gaps
	maxAnalysisFindings = 50
)

// Analyze looks for mistakes in the structure of a valid policy (FR-2.10):
// a rule that can never match, a rule that an earlier one always takes
// first, rows of a table that both match where only one may, and inputs
// that no row of a table covers.
//
// Every finding is a warning; none makes the policy invalid or changes
// what it decides. The analysis reasons only about conditions that are a
// conjunction of comparisons between an input field and constants
// (engine.Simple), over fields that the input schema gives a type or an
// enum, and says nothing about a rule whose condition is anything else. Before a finding is reported it is checked against the
// engine with an example input, so the analysis cannot report an overlap
// or a gap that evaluation would not show.
func (p *Policy) Analyze() Issues {
	if p == nil || p.root == nil {
		return nil
	}
	describer, ok := p.eng.(engine.Describer)
	if !ok {
		return nil
	}
	a := &analysis{p: p, schema: mapOf(p.Doc["inputSchema"])}
	group := []*node{p.root}
	ordered, unique, table := false, false, false
	if p.root.set {
		group = p.root.children
		table = p.root.hitPolicy != ""
		unique = p.root.hitPolicy == "unique"
		switch {
		case p.root.hitPolicy == "first", p.root.combinator == "first-match":
			ordered = true
		case p.root.hitPolicy == "priority", p.root.combinator == "priority":
			ordered = true
			group = p.root.order
		}
	}
	for _, n := range group {
		r := &analyzed{n: n}
		a.rules = append(a.rules, r)
		if n.set || n.ref != nil || n.leaf != nil {
			continue // a nested set or another policy: nothing is known about it
		}
		r.simple = true
		for _, src := range n.sources {
			s, ok := describer.Describe(src)
			if !ok {
				r.simple = false
				break
			}
			r.never = r.never || s.Never
			r.terms = append(r.terms, s.Terms...)
		}
	}
	a.domains()
	for _, r := range a.rules {
		a.restrict(r)
	}

	a.neverMatches()
	if ordered {
		a.unreachable()
	}
	if unique {
		a.overlaps()
	}
	if table && !p.hasDefault {
		a.gaps()
	}
	sort.SliceStable(a.issues, func(i, j int) bool { return a.issues[i].Path < a.issues[j].Path })
	if len(a.issues) > maxAnalysisFindings {
		a.issues = a.issues[:maxAnalysisFindings]
	}
	return a.issues
}

type analysis struct {
	p      *Policy
	schema map[string]any
	rules  []*analyzed
	fields map[string]*field
	names  []string // the fields, sorted
	issues Issues
}

// analyzed is one rule or table row.
type analyzed struct {
	n      *node
	simple bool // every condition is in engine.Simple form, over fields the analysis understands
	never  bool // a condition is the constant false
	terms  []engine.Comparison
	allows map[string][]bool // per constrained field: which of its atoms the rule accepts
}

// field is an input field as the analysis sees it: a list of atoms that
// together are every value the field can have, such that each comparison
// in the policy is true for all of an atom or for none of it.
type field struct {
	name   string
	kind   string // string, number, boolean; "" when the analysis cannot follow the field
	whole  bool   // number only: the schema says integer
	atoms  []atom
	values []any // the constants the field is compared with
}

// atom is one value, a range of numbers between two constants, or every
// string that no condition mentions.
type atom struct {
	point  bool
	value  any     // of a point
	lo, hi float64 // of a range, both exclusive; may be infinite
	other  bool    // every other string
	sample any     // a value inside the atom
}

func mapOf(v any) map[string]any { m, _ := v.(map[string]any); return m }

func (r *analyzed) noun() string {
	if r.n.isRow {
		return "row"
	}
	return "rule"
}

func (r *analyzed) name() string {
	if r.n.id != "" {
		return r.noun() + " " + r.n.id
	}
	return "the " + r.noun()
}

func (a *analysis) warn(code, path, format string, args ...any) {
	a.issues = append(a.issues, Issue{Severity: "warning", Code: code, Path: path, Message: fmt.Sprintf(format, args...)})
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func kindOf(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	}
	if _, ok := number(v); ok {
		return "number"
	}
	return ""
}

// schemaOf follows properties from the input schema to a field such as
// input.user.tier. It returns nil when the schema does not describe it.
func (a *analysis) schemaOf(name string) map[string]any {
	s := a.schema
	for _, part := range strings.Split(name, ".")[1:] {
		s = mapOf(mapOf(s["properties"])[part])
		if s == nil {
			return nil
		}
	}
	return s
}

// domains works out the atoms of every field that a simple rule mentions.
func (a *analysis) domains() {
	a.fields = map[string]*field{}
	for _, r := range a.rules {
		if !r.simple {
			continue
		}
		for _, t := range r.terms {
			f := a.fields[t.Field]
			if f == nil {
				f = &field{name: t.Field}
				a.fields[t.Field] = f
				a.names = append(a.names, t.Field)
			}
			f.values = append(f.values, t.Values...)
		}
	}
	sort.Strings(a.names)
	for _, name := range a.names {
		f := a.fields[name]
		schema := a.schemaOf(name)
		switch schema["type"] {
		case "string", "boolean", "number":
			f.kind = schema["type"].(string)
		case "integer":
			f.kind, f.whole = "number", true
		}
		enum, hasEnum := schema["enum"].([]any)
		// Only a field whose values the input schema pins down is
		// followed: by a declared type or by an enum. Of any other field
		// a request may carry a value of another type, for which the
		// comparisons behave differently.
		if f.kind == "" && !hasEnum {
			continue
		}
		for _, v := range append(append([]any{}, f.values...), enum...) {
			switch k := kindOf(v); {
			case k == "":
				f.kind = "?"
			case f.kind == "":
				f.kind = k
			case f.kind != k:
				f.kind = "?"
			}
		}
		// A field that is also the parent of another one is an object.
		for _, other := range a.names {
			if strings.HasPrefix(other, name+".") || strings.HasPrefix(name, other+".") {
				f.kind = "?"
			}
		}
		if f.kind == "?" {
			f.kind = ""
			continue
		}
		switch {
		case hasEnum:
			for _, v := range enum {
				if n, ok := number(v); ok {
					v = n
				}
				f.atoms = append(f.atoms, atom{point: true, value: v, sample: v})
			}
		case f.kind == "boolean":
			f.atoms = []atom{{point: true, value: true, sample: true}, {point: true, value: false, sample: false}}
		case f.kind == "string":
			seen := map[string]bool{}
			for _, v := range f.values {
				if s := v.(string); !seen[s] {
					seen[s] = true
					f.atoms = append(f.atoms, atom{point: true, value: s, sample: s})
				}
			}
			other := "another value"
			for seen[other] {
				other += "."
			}
			f.atoms = append(f.atoms, atom{other: true, sample: other})
		default:
			f.atoms = numberAtoms(f, schema)
		}
	}
}

// numberAtoms cuts the number line at every constant the field is compared
// with, and keeps what the schema's bounds allow.
func numberAtoms(f *field, schema map[string]any) []atom {
	lowest, highest := math.Inf(-1), math.Inf(1)
	lowOpen, highOpen := true, true
	if v, ok := number(schema["minimum"]); ok {
		lowest, lowOpen = v, false
	}
	if v, ok := number(schema["exclusiveMinimum"]); ok && v >= lowest {
		lowest, lowOpen = v, true
	}
	if v, ok := number(schema["maximum"]); ok {
		highest, highOpen = v, false
	}
	if v, ok := number(schema["exclusiveMaximum"]); ok && v <= highest {
		highest, highOpen = v, true
	}
	var cuts []float64
	seen := map[float64]bool{}
	add := func(v float64) {
		if !seen[v] && !math.IsInf(v, 0) {
			seen[v] = true
			cuts = append(cuts, v)
		}
	}
	for _, v := range f.values {
		n, _ := number(v)
		add(n)
	}
	add(lowest)
	add(highest)
	sort.Float64s(cuts)
	allowed := func(v float64) bool {
		if v < lowest || v > highest || (v == lowest && lowOpen) || (v == highest && highOpen) {
			return false
		}
		return !f.whole || v == math.Trunc(v)
	}
	var out []atom
	between := func(lo, hi float64) {
		if lo < lowest || hi > highest {
			return
		}
		var sample float64
		switch {
		case f.whole:
			if sample = math.Floor(lo) + 1; math.IsInf(lo, -1) {
				sample = math.Ceil(hi) - 1
			}
			if !(sample > lo && sample < hi) {
				return // no whole number in between
			}
		case math.IsInf(lo, -1):
			sample = hi - 1
		case math.IsInf(hi, 1):
			sample = lo + 1
		default:
			sample = lo + (hi-lo)/2
		}
		out = append(out, atom{lo: lo, hi: hi, sample: sample})
	}
	prev := math.Inf(-1)
	for _, c := range cuts {
		between(prev, c)
		if allowed(c) {
			out = append(out, atom{point: true, value: c, sample: c})
		}
		prev = c
	}
	between(prev, math.Inf(1))
	return out
}

// accepts reports whether a comparison is true for the values of an atom.
// ok is false when the comparison is one the analysis does not follow.
func accepts(f *field, t engine.Comparison, at atom) (accepted, ok bool) {
	equal := func(v any) bool {
		if !at.point {
			return false // a range or "another value" contains no constant of the policy
		}
		if n, isNumber := number(v); isNumber {
			return at.value == n
		}
		return at.value == v
	}
	switch t.Op {
	case "==":
		return equal(t.Values[0]), true
	case "!=":
		return !equal(t.Values[0]), true
	case "in":
		for _, v := range t.Values {
			if equal(v) {
				return true, true
			}
		}
		return false, true
	}
	if f.kind != "number" {
		return false, false // ordering of strings is not followed
	}
	c, _ := number(t.Values[0])
	lo, hi := at.lo, at.hi
	if at.point {
		lo, _ = number(at.value)
		hi = lo
	}
	switch t.Op {
	case "<":
		return hi < c || (!at.point && hi == c), true
	case "<=":
		return hi <= c, true
	case ">":
		return lo > c || (!at.point && lo == c), true
	case ">=":
		return lo >= c, true
	}
	return false, false
}

// restrict works out which atoms of each field a rule accepts. A rule
// that touches a field the analysis cannot follow stops being simple.
func (a *analysis) restrict(r *analyzed) {
	if !r.simple {
		return
	}
	r.allows = map[string][]bool{}
	for _, t := range r.terms {
		f := a.fields[t.Field]
		if f.kind == "" {
			r.simple = false
			return
		}
		set := r.allows[t.Field]
		if set == nil {
			set = make([]bool, len(f.atoms))
			for i := range set {
				set[i] = true
			}
			r.allows[t.Field] = set
		}
		for i, at := range f.atoms {
			yes, ok := accepts(f, t, at)
			if !ok {
				r.simple = false
				return
			}
			set[i] = set[i] && yes
		}
	}
}

// empty names a field whose conditions leave no value, or "".
func (r *analyzed) empty() string {
	var names []string
	for name, set := range r.allows {
		any := false
		for _, ok := range set {
			any = any || ok
		}
		if !any {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

func (r *analyzed) satisfiable() bool { return r.simple && !r.never && r.empty() == "" }

// witness builds an input that picks, for every listed field, the first
// atom that all the given rules accept. ok is false when there is none.
func (a *analysis) witness(names []string, rules ...*analyzed) (map[string]any, string, bool) {
	choice := map[string]int{}
	for _, name := range names {
		found := -1
		for i := range a.fields[name].atoms {
			all := true
			for _, r := range rules {
				if set := r.allows[name]; set != nil && !set[i] {
					all = false
					break
				}
			}
			if all {
				found = i
				break
			}
		}
		if found < 0 {
			return nil, "", false
		}
		choice[name] = found
	}
	input, text := a.build(names, choice)
	return input, text, true
}

// build turns a choice of one atom per field into an input and into words.
func (a *analysis) build(names []string, choice map[string]int) (map[string]any, string) {
	input := map[string]any{}
	var words []string
	for _, name := range names {
		at := a.fields[name].atoms[choice[name]]
		parts := strings.Split(name, ".")[1:]
		m := input
		for _, part := range parts[:len(parts)-1] {
			next, ok := m[part].(map[string]any)
			if !ok {
				next = map[string]any{}
				m[part] = next
			}
			m = next
		}
		m[parts[len(parts)-1]] = at.sample
		if at.other {
			words = append(words, name+" is another value")
		} else {
			text, _ := json.Marshal(at.sample)
			words = append(words, name+" is "+string(text))
		}
	}
	return input, strings.Join(words, " and ")
}

func constrained(rules ...*analyzed) []string {
	seen := map[string]bool{}
	var names []string
	for _, r := range rules {
		for name := range r.allows {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// matches evaluates the conditions of a rule with the engine. ok is false
// when a condition fails to evaluate.
func (a *analysis) matches(r *analyzed, input map[string]any) (matched, ok bool) {
	prepared, err := a.p.eng.Prepare(normalizeInput(input, a.p.inputTypes).(map[string]any))
	if err != nil {
		return false, false
	}
	conditions := r.n.cells
	if !r.n.isRow {
		conditions = []engine.Compiled{r.n.when}
	}
	for _, c := range conditions {
		if c == nil {
			return false, false
		}
		v, err := c.Evaluate(prepared)
		if err != nil {
			return false, false
		}
		b, isBool := v.(bool)
		if !isBool {
			return false, false
		}
		if !b {
			return false, true
		}
	}
	return true, true
}

func (a *analysis) conditionPath(r *analyzed) string { return r.n.path + "/when" }

// neverMatches: a condition that no input can satisfy.
func (a *analysis) neverMatches() {
	for _, r := range a.rules {
		if !r.simple {
			continue
		}
		switch name := r.empty(); {
		case r.never:
			a.warn(IssueNeverMatches, a.conditionPath(r), "%s can never match: its condition is the constant false", r.name())
		case name != "":
			a.warn(IssueNeverMatches, a.conditionPath(r), "%s can never match: no value of %s that the input schema allows satisfies its conditions on that field", r.name(), name)
		}
	}
}

// covers reports whether every input that later matches also matches
// earlier: earlier constrains no field that later leaves open, and
// accepts every atom that later accepts.
func covers(earlier, later *analyzed) bool {
	for name, wide := range earlier.allows {
		narrow := later.allows[name]
		if narrow == nil {
			return false
		}
		for i, ok := range narrow {
			if ok && !wide[i] {
				return false
			}
		}
	}
	return true
}

// unreachable: where the first matching rule decides, a rule that an
// earlier rule always takes first never decides anything.
func (a *analysis) unreachable() {
	for j, later := range a.rules {
		for _, earlier := range a.rules[:j] {
			if !earlier.simple || earlier.never || earlier.empty() != "" {
				continue
			}
			always := len(earlier.allows) == 0 // no condition at all: it takes every request
			if !always && (!later.satisfiable() || !covers(earlier, later)) {
				continue
			}
			if !always {
				// One example, checked with the engine: both must match.
				input, _, ok := a.witness(constrained(later), later)
				if !ok {
					continue
				}
				if m, ok := a.matches(later, input); !m || !ok {
					continue
				}
				if m, ok := a.matches(earlier, input); !m || !ok {
					continue
				}
			}
			what := "every request that matches it also matches"
			if always {
				what = "it comes after"
			}
			tail := ", which is tried first"
			if always {
				tail = ", which matches every request"
			}
			a.warn(IssueUnreachable, later.n.path, "%s is never reached: %s %s%s", later.name(), what, earlier.name(), tail)
			break
		}
	}
}

func sameOutcome(x, y *node) bool {
	if x.outcomeExpr != nil || y.outcomeExpr != nil {
		return false
	}
	bx, _ := json.Marshal(x.outcome)
	by, _ := json.Marshal(y.outcome)
	return string(bx) == string(by)
}

// overlaps: in a table where exactly one row may match, two rows that can
// both match leave such a request without a decision.
func (a *analysis) overlaps() {
	for j, second := range a.rules {
		if !second.satisfiable() {
			continue
		}
		for _, first := range a.rules[:j] {
			if !first.satisfiable() {
				continue
			}
			input, text, ok := a.witness(constrained(first, second), first, second)
			if !ok {
				continue
			}
			if m, ok := a.matches(first, input); !m || !ok {
				continue
			}
			if m, ok := a.matches(second, input); !m || !ok {
				continue
			}
			when := "for every request"
			if text != "" {
				when = "for example when " + text
			}
			if sameOutcome(first.n, second.n) {
				a.warn(IssueOverlap, second.n.path, "%s and %s can both match, %s. With hit policy unique such a request gets no decision (INDETERMINATE), although both rows give the same outcome", first.name(), second.name(), when)
			} else {
				a.warn(IssueConflict, second.n.path, "%s and %s can both match, %s, and give different outcomes. With hit policy unique such a request gets no decision (INDETERMINATE)", first.name(), second.name(), when)
			}
			break // one finding per row is enough to act on
		}
	}
}

// gaps: in a table of a policy without a default, combinations of values
// that no row matches end as NOT_APPLICABLE.
func (a *analysis) gaps() {
	for _, r := range a.rules {
		if !r.simple {
			return // a row the analysis cannot follow may cover anything
		}
	}
	names := constrained(a.rules...)
	if len(names) == 0 {
		return
	}
	total := 1
	for _, name := range names {
		n := len(a.fields[name].atoms)
		if n == 0 {
			return
		}
		if total *= n; total > maxAnalysisCells {
			return
		}
	}
	choice := map[string]int{}
	for _, name := range names {
		choice[name] = 0
	}
	open, example := 0, ""
	for {
		covered := false
		for _, r := range a.rules {
			if r.never {
				continue
			}
			match := true
			for name, set := range r.allows {
				if !set[choice[name]] {
					match = false
					break
				}
			}
			if match {
				covered = true
				break
			}
		}
		if !covered {
			if open == 0 {
				// The first uncovered case is checked with the engine:
				// no row may match it, and none may fail on it.
				input, text := a.build(names, choice)
				for _, r := range a.rules {
					if m, ok := a.matches(r, input); m || !ok {
						return
					}
				}
				example = text
			}
			open++
		}
		// The next combination.
		i := len(names) - 1
		for ; i >= 0; i-- {
			if choice[names[i]]++; choice[names[i]] < len(a.fields[names[i]].atoms) {
				break
			}
			choice[names[i]] = 0
		}
		if i < 0 {
			break
		}
	}
	if open == 0 {
		return
	}
	more := ""
	if open > 1 {
		more = fmt.Sprintf(" (and %d more such cases)", open-1)
	}
	a.warn(IssueGap, a.p.root.path+"/rows", "no row matches when %s%s. The policy has no default, so such a request ends as NOT_APPLICABLE", example, more)
}
