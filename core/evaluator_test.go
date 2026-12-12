package core_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/evaluator"
)

// fake is an evaluator whose behaviour a test sets while it runs.
type fake struct {
	typ   string
	calls atomic.Int64
	do    atomic.Value // func(context.Context) (evaluator.Result, error)
}

func (f *fake) Capabilities() evaluator.Capabilities {
	return evaluator.Capabilities{InterfaceVersion: evaluator.InterfaceVersion, Name: "risk-engine", Type: f.typ}
}

func (f *fake) Evaluate(ctx context.Context, _ evaluator.Request) (evaluator.Result, error) {
	f.calls.Add(1)
	return f.do.Load().(func(context.Context) (evaluator.Result, error))(ctx)
}

func (f *fake) set(do func(context.Context) (evaluator.Result, error)) { f.do.Store(do) }

func deny(context.Context) (evaluator.Result, error) {
	return evaluator.Result{Status: evaluator.Fired, Outcome: "DENY", Reason: "Too risky"}, nil
}

func broken(context.Context) (evaluator.Result, error) {
	return evaluator.Result{}, errors.New("connection refused")
}

// leafPolicy is a policy with one leaf, whose fields the test sets.
func leafPolicy(leaf, mode string) map[string]any {
	doc, err := core.ParseDocument("leaf.yaml", []byte(`
id: leaf-test
scope: {kind: agent-action}
inputSchema: {type: object}
language: cel@1
outcomeType: {kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW}
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - kind: evaluator
      id: risk-check
`+leaf+`
default: {outcome: ALLOW}
onIndeterminate: fail-closed
mode: `+mode+"\n"))
	if err != nil {
		panic(err)
	}
	return doc
}

const engineLeaf = `      evaluator: risk-engine
      type: engine
      timeout: 50ms
      breaker: {failures: 2, cooldown: 100ms}`

func compileLeaf(t *testing.T, leaf, mode string, reg evaluator.Resolver) (*core.Policy, core.Issues) {
	t.Helper()
	return core.Compile(leafPolicy(leaf, mode), cel, core.Options{Evaluators: reg})
}

func cause(out core.Output) string {
	if out.Trace.Indeterminate == nil {
		return ""
	}
	return out.Trace.Indeterminate.Cause
}

func TestLeafIsAskedAndNamedInTheTrace(t *testing.T) {
	f := &fake{typ: evaluator.TypeEngine}
	f.set(deny)
	p, issues := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(f))
	if p == nil {
		t.Fatal(issues)
	}
	out := p.Evaluate(map[string]any{})
	if out.Outcome != "DENY" || out.Reason != "Too risky" {
		t.Fatalf("got %+v", out)
	}
	n := out.Trace.Evaluated[0]
	if n.Rule != "risk-check" || n.Evaluator != "risk-engine" || n.EvaluatorType != "engine" {
		t.Errorf("trace node %+v", n)
	}
	if leaves := p.Leaves(); len(leaves) != 1 || leaves[0].Evaluator != "risk-engine" {
		t.Errorf("leaves %+v", leaves)
	}
}

// After the stated number of failures the leaf is not called until the
// cooldown is over; then one call is tried, and a success closes the circuit.
func TestCircuitBreaker(t *testing.T) {
	f := &fake{typ: evaluator.TypeEngine}
	f.set(broken)
	p, issues := compileLeaf(t, engineLeaf, "enforce", evaluator.NewRegistry(f))
	if p == nil {
		t.Fatal(issues)
	}
	for i := 0; i < 2; i++ {
		out := p.Evaluate(map[string]any{})
		if cause(out) != core.CauseEvaluatorError || out.Outcome != "DENY" {
			t.Fatalf("call %d: %+v", i, out)
		}
	}
	for i := 0; i < 3; i++ {
		if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseEvaluatorUnavailable {
			t.Fatalf("open circuit: %+v", out)
		}
	}
	if n := f.calls.Load(); n != 2 {
		t.Fatalf("the evaluator was called %d times with an open circuit, want 2", n)
	}

	time.Sleep(120 * time.Millisecond)
	if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseEvaluatorError { // the trial fails
		t.Fatalf("trial: %+v", out)
	}
	if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseEvaluatorUnavailable {
		t.Fatalf("after a failed trial: %+v", out)
	}
	if n := f.calls.Load(); n != 3 {
		t.Fatalf("%d calls, want 3", n)
	}

	time.Sleep(120 * time.Millisecond)
	f.set(deny)
	for i := 0; i < 3; i++ {
		if out := p.Evaluate(map[string]any{}); out.Status != "FIRED" || out.Reason != "Too risky" {
			t.Fatalf("closed again: %+v", out)
		}
	}
}

func TestLeafTimeoutPanicAndCancel(t *testing.T) {
	f := &fake{typ: evaluator.TypeEngine}
	p, issues := compileLeaf(t, strings.Replace(engineLeaf, "failures: 2", "failures: 100", 1), "enforce", evaluator.NewRegistry(f))
	if p == nil {
		t.Fatal(issues)
	}

	f.set(func(ctx context.Context) (evaluator.Result, error) {
		<-ctx.Done()
		return evaluator.Result{}, ctx.Err()
	})
	start := time.Now()
	out := p.Evaluate(map[string]any{})
	if cause(out) != core.CauseEvaluatorTimeout {
		t.Fatalf("timeout: %+v", out)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("a 50ms timeout took %s", took)
	}

	// An evaluator that ignores its context does not hold the decision.
	release := make(chan struct{})
	defer close(release)
	f.set(func(context.Context) (evaluator.Result, error) {
		<-release
		return evaluator.Result{}, nil
	})
	start = time.Now()
	if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseEvaluatorTimeout {
		t.Fatalf("stuck evaluator: %+v", out)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("a stuck evaluator held the decision for %s", took)
	}

	f.set(func(context.Context) (evaluator.Result, error) { panic("boom") })
	out = p.Evaluate(map[string]any{})
	if cause(out) != core.CauseEvaluatorError {
		t.Fatalf("panic: %+v", out)
	}
	if strings.Contains(out.Reason, "boom") {
		t.Errorf("the reason leaks the evaluator's error: %q", out.Reason)
	}

	f.set(func(context.Context) (evaluator.Result, error) {
		return evaluator.Result{Status: evaluator.Fired, Outcome: "MAYBE"}, nil
	})
	if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseInvalidOutcome {
		t.Fatalf("outcome not of the type: %+v", out)
	}

	f.set(func(context.Context) (evaluator.Result, error) {
		return evaluator.Result{Status: evaluator.NotApplicable}, nil
	})
	if out := p.Evaluate(map[string]any{}); out.Outcome != "ALLOW" || !out.Trace.DefaultApplied {
		t.Fatalf("not applicable: %+v", out)
	}
}

func TestLeafCompileChecks(t *testing.T) {
	engine := &fake{typ: evaluator.TypeEngine}
	reg := evaluator.NewRegistry(engine)
	agentLeaf := strings.Replace(engineLeaf, "type: engine", "type: agent", 1)
	cases := []struct {
		name, leaf, mode string
		reg              evaluator.Resolver
		code             string
	}{
		{"unknown evaluator", strings.Replace(engineLeaf, "risk-engine", "other", 1), "enforce", reg, "EVALUATOR_NOT_FOUND"},
		{"wrong type", strings.Replace(engineLeaf, "type: engine", "type: classifier", 1), "enforce", reg, "EVALUATOR_TYPE"},
		{"agent enforcing", agentLeaf, "enforce", nil, "AGENT_MODE"},
		{"timeout too long", strings.Replace(engineLeaf, "50ms", "31s", 1), "enforce", reg, "EVALUATOR_TIMEOUT"},
		{"cooldown not a duration", strings.Replace(engineLeaf, "100ms", "soon", 1), "enforce", reg, ""},
	}
	for _, c := range cases {
		p, issues := compileLeaf(t, c.leaf, c.mode, c.reg)
		if p != nil || !issues.HasErrors() {
			t.Errorf("%s: must be rejected", c.name)
			continue
		}
		found := c.code == ""
		for _, i := range issues {
			found = found || i.Code == c.code
		}
		if !found {
			t.Errorf("%s: want %s, got %v", c.name, c.code, issues)
		}
	}

	// An agent leaf is allowed where it cannot enforce.
	for _, mode := range []string{"shadow", "advisory"} {
		if p, issues := compileLeaf(t, agentLeaf, mode, nil); p == nil {
			t.Errorf("agent leaf in mode %s: %v", mode, issues)
		}
	}

	// Without a resolver the leaf is checked for form only, and is not
	// available when the policy is evaluated.
	p, issues := compileLeaf(t, strings.Replace(engineLeaf, "risk-engine", "other", 1), "enforce", nil)
	if p == nil {
		t.Fatal(issues)
	}
	if out := p.Evaluate(map[string]any{}); cause(out) != core.CauseEvaluatorUnavailable || out.Outcome != "DENY" {
		t.Fatalf("unbound leaf: %+v", out)
	}
}

// FR-6.4: an agent leaf comes after everything deterministic, and enforces
// only with the record of a review.
func TestAgentLeafRules(t *testing.T) {
	agent := &fake{typ: evaluator.TypeAgent}
	agent.set(deny)
	reg := evaluator.NewRegistry(agent)
	doc := func(mode string, change func(doc map[string]any)) map[string]any {
		d := leafPolicy(strings.Replace(engineLeaf, "type: engine", "type: agent", 1), mode)
		if change != nil {
			change(d)
		}
		return d
	}
	codes := func(issues core.Issues) string {
		var out []string
		for _, i := range issues {
			out = append(out, i.Severity+":"+i.Code)
		}
		return strings.Join(out, ",")
	}
	rules := func(d map[string]any) []any { return d["body"].(map[string]any)["rules"].([]any) }
	rule := map[string]any{"id": "r1", "when": "true", "then": map[string]any{"outcome": "ALLOW"}}
	record := map[string]any{"requestedBy": "dana", "approvedBy": "rae"}

	cases := []struct {
		name    string
		doc     map[string]any
		pending bool
		want    string // the issue codes; "" for none
	}{
		{"advisory", doc("advisory", nil), false, ""},
		{"shadow", doc("shadow", nil), false, ""},
		{"enforce without a record", doc("enforce", nil), false, "error:AGENT_MODE"},
		{"enforce without a record, where it is written", doc("enforce", nil), true, "warning:AGENT_NEEDS_REVIEW"},
		{"enforce with the record", doc("enforce", func(d map[string]any) { d["agentEnforcement"] = record }), false, ""},
		{"approved by the requester", doc("enforce", func(d map[string]any) {
			d["agentEnforcement"] = map[string]any{"requestedBy": "dana", "approvedBy": "dana"}
		}), false, "error:AGENT_APPROVAL"},
		{"a record on an advisory policy", doc("advisory", func(d map[string]any) { d["agentEnforcement"] = record }), false, "error:AGENT_APPROVAL"},
		{"a rule after the agent", doc("advisory", func(d map[string]any) { d["body"].(map[string]any)["rules"] = append(rules(d), rule) }), false, "error:AGENT_ORDER"},
		{"a rule before the agent", doc("advisory", func(d map[string]any) { d["body"].(map[string]any)["rules"] = append([]any{rule}, rules(d)...) }), false, ""},
		{"not first-match", doc("advisory", func(d map[string]any) { d["body"].(map[string]any)["combinator"] = "deny-overrides" }), false, "error:AGENT_ORDER"},
	}
	for _, c := range cases {
		p, issues := core.Compile(c.doc, cel, core.Options{Evaluators: reg, AgentReviewPending: c.pending})
		if got := codes(issues); got != c.want {
			t.Errorf("%s: issues %q, want %q", c.name, got, c.want)
		}
		if (p != nil) != !strings.Contains(c.want, "error:") {
			t.Errorf("%s: compiled=%v", c.name, p != nil)
		}
		if p != nil && p.NeedsAgentReview() != c.pending {
			t.Errorf("%s: NeedsAgentReview=%v", c.name, p.NeedsAgentReview())
		}
	}
}
