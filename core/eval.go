package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/evaluator"

	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

var printer = message.NewPrinter(language.English)

// result is the output of one node: FIRED with an outcome, NOT_APPLICABLE
// or INDETERMINATE (ADR-010: one Rule type, Input -> Output).
type result struct {
	status      string
	outcome     any
	reason      string
	obligations []map[string]any
	scores      map[string]float64 // of a classifier leaf
	// by: for FIRED, the ids of the rules the outcome comes from.
	by []string
	// for INDETERMINATE
	cause   string
	rule    string
	message string
}

// ConvertInput runs only the steps of a decision that come before any rule
// is evaluated: validating the input against the input schema and converting
// it for the engine. The benchmark uses it to report the input-conversion
// cost separately from evaluation (NFR-14). It returns the error that would
// make the decision INDETERMINATE with cause INVALID_INPUT.
func (p *Policy) ConvertInput(input map[string]any) error {
	if input == nil {
		input = map[string]any{}
	}
	if err := p.inputSchema.Validate(input); err != nil {
		return err
	}
	_, err := p.eng.Prepare(normalizeInput(input, p.inputTypes).(map[string]any))
	return err
}

// Evaluate decides one input. It is safe for concurrent use and has no
// side effects. The returned Output has trace.bundle set to DraftBundle;
// the caller that owns a bundle overwrites it.
//
// input holds decoded JSON: map[string]any with json.Number, float64 or Go
// integers for numbers.
func (p *Policy) Evaluate(input map[string]any) Output {
	return p.EvaluateContext(context.Background(), input)
}

// EvaluateContext is Evaluate for a policy with evaluator leaves: a leaf
// is not waited for after ctx ends. A policy without leaves does not look
// at ctx.
func (p *Policy) EvaluateContext(ctx context.Context, input map[string]any) Output {
	out := Output{
		Obligations: []map[string]any{},
		Trace:       Trace{Policy: p.ID, Version: p.Version, Bundle: DraftBundle, Mode: p.Mode, Evaluated: []TraceNode{}},
	}
	res := p.evaluateRules(ctx, input, &out.Trace.Evaluated)

	switch res.status {
	case Fired:
		out.Status, out.Outcome, out.Reason = Fired, res.outcome, res.reason
		out.DecidedBy = res.by
		if res.obligations != nil {
			out.Obligations = res.obligations
		}
	case NotApplicable:
		if p.hasDefault {
			out.Status, out.Outcome, out.Reason = Fired, p.def.outcome, p.def.reason
			out.Trace.DefaultApplied = true
		} else {
			out.Status = NotApplicable
		}
	case Indeterminate:
		out.Trace.Indeterminate = &IndeterminateTrace{Cause: res.cause, Rule: res.rule, Message: res.message}
		switch p.onInd.kind {
		case "outcome":
			out.Status, out.Outcome = Fired, p.onInd.outcome
			out.Trace.OnIndeterminateApplied = true
			out.Reason = p.onInd.reason
		case "escalate":
			out.Status, out.Reason = Escalate, ReasonEscalated
		default:
			out.Status = Indeterminate
		}
		if out.Reason == "" {
			out.Reason = standardReason(res.cause)
		}
	}
	return out
}

// evaluateRules validates the input and evaluates the rules of the
// policy: the result before the default and onIndeterminate are applied.
func (p *Policy) evaluateRules(ctx context.Context, input map[string]any, trace *[]TraceNode) result {
	if input == nil {
		input = map[string]any{}
	}
	if err := p.inputSchema.Validate(input); err != nil {
		return result{status: Indeterminate, cause: CauseInvalidInput, message: firstLine(lastLeaf(err))}
	}
	plain := normalizeInput(input, p.inputTypes).(map[string]any)
	prepared, err := p.eng.Prepare(plain)
	if err != nil {
		return result{status: Indeterminate, cause: CauseInvalidInput, message: err.Error()}
	}
	return p.eval(p.root, evalInput{ctx: ctx, raw: input, prepared: prepared}, trace, true)
}

// evalInput is the input of one decision: as the caller sent it, for the
// policies this one refers to, and as this policy's engine prepared it.
type evalInput struct {
	ctx      context.Context
	raw      map[string]any
	prepared any
}

// evalReference evaluates the policy a reference stands for, with the
// same input (FR-1.10). What the node takes from it is the author's
// choice, written on the reference:
//
//   - rules: the result of the other policy's rules. NOT_APPLICABLE when
//     none fired and INDETERMINATE when they could not be evaluated; its
//     default and its onIndeterminate are not applied, those of the policy
//     that refers are.
//   - answer: what the other policy would answer a caller, with its
//     default and its onIndeterminate applied. An answer that is
//     INDETERMINATE or ESCALATE is INDETERMINATE here.
func evalReference(n *node, in evalInput, trace *[]TraceNode) result {
	ref := n.ref
	tn := TraceNode{Rule: n.id, Policy: ref.ID, Version: ref.Version}
	var res result
	inner := func(cause, rule, message string) result {
		text := fmt.Sprintf("policy %s@%d", ref.ID, ref.Version)
		if rule != "" {
			text += ", rule " + rule
		}
		if message != "" {
			text += ": " + message
		}
		return result{status: Indeterminate, cause: cause, rule: n.id, message: text}
	}
	if n.refAnswer {
		out := ref.EvaluateContext(in.ctx, in.raw)
		tn.DefaultApplied, tn.OnIndeterminateApplied, tn.Evaluated = out.Trace.DefaultApplied, out.Trace.OnIndeterminateApplied, out.Trace.Evaluated
		switch out.Status {
		case Fired:
			res = result{status: Fired, outcome: out.Outcome, reason: out.Reason}
			if len(out.Obligations) > 0 {
				res.obligations = out.Obligations
			}
		case NotApplicable:
			res = result{status: NotApplicable}
		default:
			res = inner(CauseExpressionError, "", "")
			if i := out.Trace.Indeterminate; i != nil {
				res = inner(i.Cause, i.Rule, i.Message)
			}
		}
	} else {
		var evaluated []TraceNode
		res = ref.evaluateRules(in.ctx, in.raw, &evaluated)
		tn.Evaluated = evaluated
		if res.status == Indeterminate {
			res = inner(res.cause, res.rule, res.message)
		}
	}
	tn.Status = res.status
	if res.status == Indeterminate {
		tn.Error = res.message
	}
	if res.status == Fired {
		res.by = []string{n.id}
	}
	*trace = append(*trace, tn)
	return res
}

// evalLeaf asks the evaluator of a leaf (FR-1.11). Whatever goes wrong is
// INDETERMINATE at the node, with a cause that says what: the evaluator
// failed, did not answer within the leaf's timeout, or was not asked
// because its circuit is open or there is none here (FR-4.10). The rule
// set around the leaf then does what it does with any child that could
// not be evaluated.
func (p *Policy) evalLeaf(n *node, in evalInput, trace *[]TraceNode) result {
	l := n.leaf
	res := p.askLeaf(n, in)
	tn := TraceNode{Rule: n.id, Status: res.status, Error: res.message, Evaluator: l.name, EvaluatorType: l.typ, Scores: res.scores}
	*trace = append(*trace, tn)
	if res.status == Fired {
		res.by = []string{n.id}
	}
	return res
}

func (p *Policy) askLeaf(n *node, in evalInput) result {
	l := n.leaf
	ind := func(cause, format string, a ...any) result {
		return result{status: Indeterminate, cause: cause, rule: n.id, message: fmt.Sprintf(format, a...)}
	}
	req := evaluator.Request{Policy: p.ID, Version: p.Version, Node: n.id, Input: in.raw, Params: l.params}
	if c := l.classify; c != nil {
		// A text that is not there is not labelled, and the classifier is
		// not asked: the leaf does not apply.
		var at any = in.raw
		for _, name := range c.text {
			m, _ := at.(map[string]any)
			at = m[name]
		}
		text, isText := at.(string)
		switch {
		case at == nil || (isText && text == ""):
			return result{status: NotApplicable}
		case !isText:
			return ind(CauseInvalidInput, "the text to classify, input.%s, is not a string", strings.Join(c.text, "."))
		}
		req.Input, req.Text, req.Labels = nil, text, c.labels
	}
	if l.ev == nil {
		return ind(CauseEvaluatorUnavailable, "evaluator %s is not available here", l.name)
	}
	if !l.allow(time.Now()) {
		return ind(CauseEvaluatorUnavailable, "evaluator %s failed %d times in a row and is not asked again for %s", l.name, l.failures, l.cooldown)
	}
	parent := in.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, l.timeout)
	defer cancel()
	type answer struct {
		res evaluator.Result
		err error
	}
	// The evaluator is not trusted to return when the deadline ends, so
	// the decision does not wait for it.
	done := make(chan answer, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- answer{err: fmt.Errorf("the evaluator panicked: %v", r)}
			}
		}()
		res, err := l.ev.Evaluate(ctx, req)
		done <- answer{res, err}
	}()
	var a answer
	select {
	case a = <-done:
	case <-ctx.Done():
		a.err = ctx.Err()
	}
	if a.err == nil && l.classify != nil {
		a.err = l.classify.checkScores(a.res.Scores)
	}
	if a.err != nil {
		l.record(false, time.Now())
		if errors.Is(a.err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
			return ind(CauseEvaluatorTimeout, "evaluator %s did not answer within %s", l.name, l.timeout)
		}
		return ind(CauseEvaluatorError, "evaluator %s: %v", l.name, a.err)
	}
	l.record(true, time.Now())
	if c := l.classify; c != nil {
		// Only the labels the policy asks about are kept: what else a
		// classifier returns is not part of the decision.
		scores := make(map[string]float64, len(c.labels))
		for _, label := range c.labels {
			scores[label] = a.res.Scores[label]
		}
		for _, r := range c.rules {
			if scores[r.label] >= r.atLeast {
				return result{status: Fired, outcome: r.outcome, reason: r.reason, obligations: r.obligations, scores: scores}
			}
		}
		return result{status: NotApplicable, scores: scores}
	}
	switch a.res.Status {
	case evaluator.NotApplicable:
		return result{status: NotApplicable}
	case evaluator.Fired:
		outcome := toPlain(a.res.Outcome)
		if msg := p.outcome.check(outcome); msg != "" {
			return ind(CauseInvalidOutcome, "evaluator %s: %s", l.name, msg)
		}
		return result{status: Fired, outcome: outcome, reason: a.res.Reason, obligations: a.res.Obligations}
	}
	return ind(CauseEvaluatorError, "evaluator %s answered with the status %q, which is not FIRED or NOT_APPLICABLE", l.name, a.res.Status)
}

// checkScores says what is wrong with the scores a classifier returned: a
// label that was asked about must have a score from 0 to 1. A missing
// score is not read as 0, which would let the text pass.
func (c *classify) checkScores(scores map[string]float64) error {
	for _, label := range c.labels {
		score, ok := scores[label]
		switch {
		case !ok:
			return fmt.Errorf("the classifier returned no score for the label %s", label)
		case math.IsNaN(score) || score < 0 || score > 1:
			return fmt.Errorf("the score of the label %s is not a number from 0 to 1", label)
		}
	}
	return nil
}

// allow says whether the leaf's evaluator may be asked now. While the
// circuit is open it is not; when the cooldown is over one call is let
// through, and its result closes the circuit or opens it again.
func (l *leafEval) allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed < l.failures {
		return true
	}
	if now.Before(l.openUntil) {
		return false
	}
	l.openUntil = now.Add(l.cooldown) // the trial; others wait for its result
	return true
}

func (l *leafEval) record(ok bool, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ok {
		l.failed = 0
		return
	}
	l.failed++
	if l.failed >= l.failures {
		l.openUntil = now.Add(l.cooldown)
	}
}

// eval evaluates a node and appends the evaluated rules to trace. Only the
// root node's direct children are traced flat in Phase 1 (ADR-013).
func (p *Policy) eval(n *node, in evalInput, trace *[]TraceNode, root bool) result {
	if n.ref != nil {
		return evalReference(n, in, trace)
	}
	if n.leaf != nil {
		return p.evalLeaf(n, in, trace)
	}
	if !n.set {
		res := p.evalRule(n, in)
		*trace = append(*trace, TraceNode{Rule: n.id, Status: res.status, Error: res.message})
		if res.status == Fired {
			res.by = []string{n.id}
		}
		return res
	}
	switch n.hitPolicy {
	case "first":
		return p.firstMatch(n, n.children, in, trace)
	case "priority":
		return p.firstMatch(n, n.order, in, trace)
	case "unique", "collect":
		return p.tableAll(n, in, trace)
	}
	switch n.combinator {
	case "first-match":
		return p.firstMatch(n, n.children, in, trace)
	case "priority":
		// first-match over the children from the highest priority down.
		return p.firstMatch(n, n.order, in, trace)
	case "deny-overrides":
		// ADR-011: a maximum over F(closed) > I > other F(x) > N.
		return p.overrides(n, p.outcome.closed, p.outcome.values, in, trace)
	case "permit-overrides":
		// The mirror: a maximum over F(open) > I > other F(x) > N.
		return p.overrides(n, p.outcome.open, p.outcome.permit, in, trace)
	case "sum", "max":
		var firstInd *result
		var fired []result
		for _, c := range n.children {
			res := p.eval(c, in, trace, false)
			switch res.status {
			case Fired:
				fired = append(fired, res)
			case Indeterminate:
				if n.skip {
					(*trace)[len(*trace)-1].Skipped = true
				} else if firstInd == nil {
					r := res
					firstInd = &r
				}
			}
		}
		switch {
		case firstInd != nil:
			return *firstInd
		case len(fired) == 0:
			return result{status: NotApplicable}
		case n.combinator == "max":
			best := fired[0]
			for _, f := range fired[1:] {
				if asFloat(f.outcome) > asFloat(best.outcome) {
					best = f
				}
			}
			return best
		}
		return p.sum(n, fired)
	}
	return result{status: Indeterminate, cause: CauseExpressionError, rule: n.id, message: "unknown combinator " + n.combinator}
}

// firstMatch: the first child, in the given order, that is not
// NOT_APPLICABLE decides, and an INDETERMINATE child stops evaluation
// (ADR-011).
func (p *Policy) firstMatch(n *node, order []*node, in evalInput, trace *[]TraceNode) result {
	for _, c := range order {
		res := p.eval(c, in, trace, false)
		if res.status == Indeterminate && n.skip {
			(*trace)[len(*trace)-1].Skipped = true
			continue
		}
		if res.status != NotApplicable {
			return res
		}
	}
	return result{status: NotApplicable}
}

// overrides is deny-overrides and permit-overrides: a maximum over
// F(winner) > I > other F(x) > N. Evaluation stops at the first F(winner),
// since nothing can outrank it. rank orders the other outcomes, lower first.
func (p *Policy) overrides(n *node, winner string, rank map[string]int, in evalInput, trace *[]TraceNode) result {
	var best, firstInd *result
	bestRank := 0
	for _, c := range n.children {
		res := p.eval(c, in, trace, false)
		switch res.status {
		case Fired:
			if res.outcome == winner {
				return res
			}
			if r := rank[fmt.Sprint(res.outcome)]; best == nil || r < bestRank {
				keep := res
				best, bestRank = &keep, r
			}
		case Indeterminate:
			if n.skip {
				(*trace)[len(*trace)-1].Skipped = true
			} else if firstInd == nil {
				r := res
				firstInd = &r
			}
		}
	}
	switch {
	case firstInd != nil:
		return *firstInd
	case best != nil:
		return *best
	}
	return result{status: NotApplicable}
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case float64:
		return x
	}
	return math.NaN()
}

// sum adds the outcomes of the fired children in document order. Integers
// are added exactly; a total a JSON number cannot hold exactly, or that
// does not conform to the outcome type, is INDETERMINATE.
func (p *Policy) sum(n *node, fired []result) result {
	out := result{status: Fired}
	var reasons []string
	var ints int64
	var floats float64
	allInts := true
	for _, f := range fired {
		switch x := f.outcome.(type) {
		case int64:
			ints += x // each term is within 2^53, so int64 cannot overflow for any realistic rule count
			floats += float64(x)
		default:
			allInts = false
			floats += asFloat(f.outcome)
		}
		if f.reason != "" {
			reasons = append(reasons, f.reason)
		}
		out.obligations = append(out.obligations, f.obligations...)
		out.by = append(out.by, f.by...)
	}
	invalid := func(format string, a ...any) result {
		return result{status: Indeterminate, cause: CauseInvalidOutcome, rule: n.id, message: fmt.Sprintf(format, a...)}
	}
	if allInts {
		if ints > maxSafeInteger || ints < -maxSafeInteger {
			return invalid("the sum is an integer beyond 2^53")
		}
		out.outcome = ints
	} else {
		if math.IsNaN(floats) || math.IsInf(floats, 0) {
			return invalid("the sum is not a finite number")
		}
		out.outcome = plainNumber(floats)
	}
	if msg := p.outcome.check(out.outcome); msg != "" {
		return invalid("the sum %v does not conform to the outcome type: %s", out.outcome, msg)
	}
	out.reason = strings.Join(reasons, "; ")
	return out
}

// tableAll is the hit policies that look at every row: unique and collect.
func (p *Policy) tableAll(n *node, in evalInput, trace *[]TraceNode) result {
	var firstInd *result
	var fired []result
	var ids []string
	for _, row := range n.children {
		res := p.eval(row, in, trace, false)
		switch res.status {
		case Fired:
			fired = append(fired, res)
			ids = append(ids, row.id)
		case Indeterminate:
			if firstInd == nil {
				r := res
				firstInd = &r
			}
		}
	}
	switch {
	case firstInd != nil:
		return *firstInd
	case len(fired) == 0:
		return result{status: NotApplicable}
	case n.hitPolicy == "unique":
		if len(fired) > 1 {
			// Never a silent pick: which row is right is the author's call.
			return result{status: Indeterminate, cause: CauseAmbiguousMatch, rule: n.id,
				message: "rows " + strings.Join(ids, ", ") + " all matched"}
		}
		return fired[0]
	}
	out := result{status: Fired}
	list := make([]any, 0, len(fired))
	var reasons []string
	for _, f := range fired {
		list = append(list, f.outcome)
		if f.reason != "" {
			reasons = append(reasons, f.reason)
		}
		out.obligations = append(out.obligations, f.obligations...)
		out.by = append(out.by, f.by...)
	}
	if msg := p.outcome.check(list); msg != "" {
		return result{status: Indeterminate, cause: CauseInvalidOutcome, rule: n.id, message: "the collected list does not conform to the outcome type: " + msg}
	}
	out.outcome, out.reason = list, strings.Join(reasons, "; ")
	return out
}

func (p *Policy) evalRule(n *node, input evalInput) result {
	in := input.prepared
	ind := func(cause, format string, a ...any) result {
		return result{status: Indeterminate, cause: cause, rule: n.id, message: fmt.Sprintf(format, a...)}
	}
	conditions := n.cells // a table row: every cell must be true, in column order
	if !n.isRow {
		conditions = []engine.Compiled{n.when}
	}
	for _, c := range conditions {
		v, err := c.Evaluate(in)
		if err != nil {
			return ind(CauseExpressionError, "%v", err)
		}
		matched, ok := v.(bool)
		if !ok {
			return ind(CauseExpressionError, "the condition returned %s, not a boolean", describe(v))
		}
		if !matched {
			return result{status: NotApplicable}
		}
	}
	var err error
	outcome := n.outcome
	if n.outcomeExpr != nil {
		outcome, err = n.outcomeExpr.Evaluate(in)
		if err != nil {
			return ind(CauseExpressionError, "outcome expression: %v", err)
		}
		if msg := p.outcome.check(outcome); msg != "" && !n.unchecked {
			return ind(CauseInvalidOutcome, "%s", msg)
		}
	}
	return result{status: Fired, outcome: outcome, reason: n.reason, obligations: n.obligations}
}

func describe(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "a string"
	case int64, float64:
		return "a number"
	case []any:
		return "a list"
	case map[string]any:
		return "a map"
	}
	return fmt.Sprintf("%T", v)
}
