package core_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"sync"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/engine/celgo"
	"github.com/bassemZohdy/policy-manager/spec"
)

var cel = engine.Single{Engine: celgo.MustNew()}

func compileFile(t *testing.T, name string) (*core.Policy, core.Issues) {
	t.Helper()
	raw, err := spec.Files.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := core.ParseDocument(name, raw)
	if err != nil {
		t.Fatal(err)
	}
	return core.Compile(doc, cel, core.Options{})
}

func TestValidExamplesCompile(t *testing.T) {
	entries, _ := fs.ReadDir(spec.Files, "examples/valid")
	for _, e := range entries {
		p, issues := compileFile(t, "examples/valid/"+e.Name())
		if p == nil {
			t.Errorf("%s: %v", e.Name(), issues)
		}
	}
}

// Every invalid example is rejected, and the semantic ones for the reason
// they were written for.
func TestInvalidExamplesAreRejected(t *testing.T) {
	codes := map[string]string{
		"duplicate-rule-ids": "DUPLICATE_RULE_ID", "sum-needs-number": "COMBINATOR_NEEDS_NUMBER", "table-unknown-column": "UNKNOWN_COLUMN", "table-collect-needs-array": "COLLECT_NEEDS_ARRAY", "table-priority-not-used": "PRIORITY_NOT_USED", "priority-not-used": "PRIORITY_NOT_USED", "outcome-not-in-enum": "INVALID_OUTCOME", "default-outcome-not-in-enum": "INVALID_OUTCOME",
		"on-indeterminate-outcome-not-in-enum": "INVALID_OUTCOME", "closed-not-in-values": "INVALID_OUTCOME_TYPE", "closed-equals-open": "INVALID_OUTCOME_TYPE",
		"nested-rule-set": "NESTING_NOT_SUPPORTED", "outcome-type-not-found": "OUTCOME_TYPE_NOT_FOUND", "reference-to-itself": "REFERENCE_CYCLE",
		"agent-leaf-enforcing": "AGENT_MODE", "agent-before-rule": "AGENT_ORDER", "agent-in-deny-overrides": "AGENT_ORDER", "agent-approval-without-agent": "AGENT_APPROVAL", "classify-on-engine": "CLASSIFY_TYPE", "classify-outcome-not-in-enum": "INVALID_OUTCOME", "evaluator-timeout-too-long": "EVALUATOR_TIMEOUT",
		"unsupported-language": "UNSUPPORTED_LANGUAGE", "condition-syntax-error": "EXPRESSION", "condition-not-boolean": "EXPRESSION",
		"condition-unknown-variable": "EXPRESSION", "input-schema-invalid": "INVALID_INPUT_SCHEMA", "input-schema-external-ref": "INVALID_INPUT_SCHEMA", "value-outcome-not-conforming": "INVALID_OUTCOME",
	}
	manifest, err := spec.ReadDoc("examples/invalid/expect.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range manifest.(map[string]any)["cases"].([]any) {
		m := c.(map[string]any)
		file, layer := m["file"].(string), m["layer"].(string)
		name := strings.TrimSuffix(file, path.Ext(file))
		p, issues := compileFile(t, "examples/invalid/"+file)
		if p != nil || !issues.HasErrors() {
			t.Errorf("%s must be rejected", file)
			continue
		}
		want := "SCHEMA"
		if layer == "semantic" {
			want = codes[name]
			if want == "" {
				t.Errorf("%s: the test has no expected issue code", file)
			}
		}
		found := false
		for _, i := range issues {
			found = found || (i.Code == want && i.Severity == "error")
		}
		if !found {
			t.Errorf("%s: expected an issue with the code %s, got %+v", file, want, issues)
		}
	}
}

func TestSkipWarnsAndLimitsApply(t *testing.T) {
	p, issues := compileFile(t, "examples/valid/guardrail-fail-open.yaml")
	if p == nil || len(issues) != 1 || issues[0].Severity != "warning" || issues[0].Code != "SKIP_CHILD_INDETERMINATE" {
		t.Errorf("onChildIndeterminate: skip must compile with one warning, got %+v", issues)
	}
	raw, _ := spec.Files.ReadFile("examples/valid/guardrail-agent-tool.yaml")
	doc, _ := core.ParseDocument("x.yaml", raw)
	if p, issues := core.Compile(doc, cel, core.Options{MaxRules: 1}); p != nil || issues[0].Code != "TOO_MANY_RULES" {
		t.Errorf("MaxRules must reject a larger policy, got %+v", issues)
	}
}

func decide(t *testing.T, p *core.Policy, inputJSON string) core.Output {
	t.Helper()
	var input map[string]any
	dec := json.NewDecoder(strings.NewReader(inputJSON))
	dec.UseNumber()
	if err := dec.Decode(&input); err != nil {
		t.Fatal(err)
	}
	return p.Evaluate(input)
}

// The three purposes of exit criterion 3 on one engine: a guardrail, a
// business rule with a computed outcome, and a default-deny security rule.
func TestExamplesDecide(t *testing.T) {
	guardrail, _ := compileFile(t, "examples/valid/guardrail-agent-tool.yaml")
	out := decide(t, guardrail, `{"tool":"send_email","recipientDomain":"external.com"}`)
	if out.Status != core.Fired || out.Outcome != "DENY" || out.Trace.DefaultApplied || len(out.Obligations) != 1 {
		t.Errorf("guardrail deny: %+v", out)
	}
	out = decide(t, guardrail, `{"tool":"search"}`)
	if out.Outcome != "ALLOW" || !out.Trace.DefaultApplied {
		t.Errorf("guardrail default allow: %+v", out)
	}
	// "transfer" with an integral amount: the schema says number, so the
	// comparison with 1000.0 works.
	out = decide(t, guardrail, `{"tool":"transfer","amount":5000}`)
	if out.Outcome != "MODIFY" {
		t.Errorf("guardrail modify: %+v", out)
	}
	// recipientDomain is missing: the first rule cannot be evaluated, and
	// fail-closed denies.
	out = decide(t, guardrail, `{"tool":"send_email"}`)
	if out.Outcome != "DENY" || !out.Trace.OnIndeterminateApplied || out.Trace.Indeterminate.Cause != core.CauseExpressionError {
		t.Errorf("guardrail fail-closed: %+v", out)
	}

	fee, _ := compileFile(t, "examples/valid/business-rule-transfer-fee.yaml")
	out = decide(t, fee, `{"amount":20000,"tier":"standard"}`)
	if out.Outcome != float64(20) || out.Reason != "0.1 % of the amount" {
		t.Errorf("computed fee: %+v", out)
	}
	out = decide(t, fee, `{"amount":50,"tier":"standard"}`)
	if out.Outcome != float64(2.5) || !out.Trace.DefaultApplied {
		t.Errorf("default fee: %+v", out)
	}
	table, _ := compileFile(t, "examples/valid/business-rule-fee-table.yaml")
	for input, want := range map[string]float64{`{"amount":5000,"tier":"gold"}`: 0, `{"amount":500,"tier":"standard"}`: 1.5, `{"amount":2000,"tier":"standard"}`: 4} {
		if out = decide(t, table, input); out.Status != core.Fired || fmt.Sprint(out.Outcome) != fmt.Sprint(want) {
			t.Errorf("fee table %s: want %v, got %+v", input, want, out)
		}
	}
	out = decide(t, fee, `{"amount":"50","tier":"standard"}`)
	if out.Status != core.Indeterminate || out.Trace.Indeterminate.Cause != core.CauseInvalidInput || out.Outcome != nil {
		t.Errorf("invalid input must be INDETERMINATE: %+v", out)
	}

	access, _ := compileFile(t, "examples/valid/authorization-records-access.yaml")
	out = decide(t, access, `{"action":"read","user":"ada","resource":{"owner":"ada"}}`)
	if out.Outcome != "ALLOW" || out.Trace.DefaultApplied {
		t.Errorf("owner can read: %+v", out)
	}
	out = decide(t, access, `{"action":"write","user":"ada","resource":{"owner":"ada"}}`)
	if out.Outcome != "DENY" || !out.Trace.DefaultApplied || out.Reason != "No rule allows this access" {
		t.Errorf("default deny must say so in the trace: %+v", out)
	}
	out = decide(t, access, `{"action":"read","user":"eve","roles":["auditor"],"resource":{"owner":"ada"}}`)
	if out.Outcome != "ALLOW" {
		t.Errorf("auditor can read: %+v", out)
	}

	routing, _ := compileFile(t, "examples/valid/routing-published.json")
	out = decide(t, routing, `{"priority":3,"language":"fr"}`)
	if q, _ := out.Outcome.(map[string]any); q["queue"] != "intl-fr" || out.Trace.Version != 3 {
		t.Errorf("computed route: %+v", out)
	}
}

// NFR-6: the same input and policy always give the same bytes, also under
// concurrency.
func TestDeterminism(t *testing.T) {
	p, _ := compileFile(t, "examples/valid/routing-published.json")
	inputs := []string{
		`{"priority":1}`, `{"priority":3,"language":"fr"}`, `{"priority":4,"language":"en"}`, `{"priority":9}`, `{}`,
	}
	want := make([]string, len(inputs))
	for i, in := range inputs {
		b, _ := json.Marshal(decide(t, p, in))
		want[i] = string(b)
	}
	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 300; n++ {
				i := n % len(inputs)
				var input map[string]any
				dec := json.NewDecoder(strings.NewReader(inputs[i]))
				dec.UseNumber()
				_ = dec.Decode(&input)
				b, _ := json.Marshal(p.Evaluate(input))
				if string(b) != want[i] {
					select {
					case errs <- string(b):
					default:
					}
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("non-deterministic output: %s", e)
	}
}

// Every output Core produces must satisfy the published output contract.
func TestOutputsMatchTheOutputSchema(t *testing.T) {
	schema, err := spec.Schema(spec.OutputSchema)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := compileFile(t, "examples/valid/guardrail-agent-tool.yaml")
	for _, in := range []string{`{"tool":"send_email","recipientDomain":"external.com"}`, `{"tool":"x"}`, `{}`, `{"tool":"send_email"}`, `{"tool":"transfer","amount":"a lot"}`} {
		b, _ := json.Marshal(decide(t, p, in))
		v, _ := spec.Decode("out.json", b)
		if err := schema.Validate(v); err != nil {
			t.Errorf("output for %s violates the contract: %v\n%s", in, err, b)
		}
	}
}

func TestFieldDependencies(t *testing.T) {
	c, errs := celgo.MustNew().Compile(`input.action == "read" && input.user == input.resource.owner && input.items[0].price > 1.0`, engine.Condition, nil)
	if errs != nil {
		t.Fatal(errs)
	}
	got := strings.Join(c.Fields(), ",")
	if got != "input.action,input.items,input.resource.owner,input.user" {
		t.Errorf("fields: %s", got)
	}
}
