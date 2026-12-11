// The cedar-go spike for ADR-017 (TASK-009). It answers, with running code,
// the questions the ADR leaves open before Cedar can be relied on as a
// language inside the Go runtime:
//
//  1. Does an authorization-shaped policy give the same decisions in Cedar
//     as in the reference language (cel@1)?
//  2. What does Cedar do when a policy cannot be evaluated, and can that be
//     mapped to INDETERMINATE (ADR-011)?
//  3. What of the output contract (reason, obligations, trace) can a Cedar
//     engine fill?
//  4. Which JSON inputs have no Cedar value?
//  5. How fast is cedar-go for 10, 100 and 1,000 policies?
//
// Run it from this folder: go run . > ../cedar-spike-results.md
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	cedar "github.com/cedar-policy/cedar-go"

	core "github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/registry"
)

// The records-access example policy (spec/examples/valid) in both languages.
const celPolicy = `{
  "id": "records-access", "scope": {"kind": "data-access"}, "language": "cel@1",
  "inputSchema": {"type": "object", "required": ["action", "user", "resource"], "properties": {
    "action": {"type": "string"}, "user": {"type": "string"},
    "roles": {"type": "array", "items": {"type": "string"}},
    "resource": {"type": "object", "required": ["owner"], "properties": {"owner": {"type": "string"}}}}},
  "outcomeType": {"kind": "enum", "values": ["ALLOW", "DENY"], "closed": "DENY", "open": "ALLOW"},
  "body": {"kind": "ruleSet", "combinator": "first-match", "rules": [
    {"id": "owner-can-read", "when": "input.action == \"read\" && input.user == input.resource.owner", "then": {"outcome": "ALLOW"}},
    {"id": "auditor-can-read", "when": "input.action == \"read\" && has(input.roles) && \"auditor\" in input.roles", "then": {"outcome": "ALLOW", "reason": "Auditors may read every record"}}]},
  "default": {"outcome": "DENY", "reason": "No rule allows this access"},
  "onIndeterminate": "fail-closed", "mode": "enforce"}`

// The same rules in Cedar. The whole decision input travels as the request
// context, so any JSON input can be mapped without a per-policy entity model.
const cedarPolicy = `
@id("owner-can-read")
permit (principal, action == Action::"read", resource)
when { context.user == context.resource.owner };

@id("auditor-can-read")
@reason("Auditors may read every record")
permit (principal, action == Action::"read", resource)
when { context has roles && context.roles.contains("auditor") };
`

// toCedar converts a JSON value. It reports the values Cedar cannot hold.
func toCedar(v any) (cedar.Value, error) {
	switch x := v.(type) {
	case string:
		return cedar.String(x), nil
	case bool:
		return cedar.Boolean(x), nil
	case float64:
		if x != math.Trunc(x) {
			return nil, fmt.Errorf("%v: Cedar has no floating-point number (only Long and a 4-digit decimal extension)", x)
		}
		return cedar.Long(int64(x)), nil
	case nil:
		return nil, fmt.Errorf("null: Cedar has no null value")
	case []any:
		items := make([]cedar.Value, 0, len(x))
		for _, e := range x {
			c, err := toCedar(e)
			if err != nil {
				return nil, err
			}
			items = append(items, c)
		}
		return cedar.NewSet(items...), nil // a set: order and duplicates are lost
	case map[string]any:
		m := cedar.RecordMap{}
		for k, e := range x {
			c, err := toCedar(e)
			if err != nil {
				return nil, err
			}
			m[cedar.String(k)] = c
		}
		return cedar.NewRecord(m), nil
	}
	return nil, fmt.Errorf("%T: no Cedar value", v)
}

// decide is the adapter a cedar@1 engine would need: it maps the input to a
// request, and maps Cedar's answer to the output contract. Cedar skips a
// policy that fails and still answers; the adapter turns any such failure
// into INDETERMINATE so a failing forbid can never become an allow.
func decide(ps *cedar.PolicySet, input map[string]any) (status, outcome, reason string, fired []string, raw cedar.Decision, errs []string) {
	ctx, err := toCedar(input)
	if err != nil {
		return "INDETERMINATE", "DENY", "", nil, cedar.Deny, []string{err.Error()}
	}
	action, _ := input["action"].(string)
	user, _ := input["user"].(string)
	req := cedar.Request{
		Principal: cedar.NewEntityUID("User", cedar.String(user)),
		Action:    cedar.NewEntityUID("Action", cedar.String(action)),
		Resource:  cedar.NewEntityUID("Resource", "request"),
		Context:   ctx.(cedar.Record),
	}
	d, diag := ps.IsAuthorized(cedar.EntityMap{}, req)
	for _, e := range diag.Errors {
		errs = append(errs, fmt.Sprintf("%s: %s", annotatedID(ps, e.PolicyID), e.Message))
	}
	for _, r := range diag.Reasons {
		fired = append(fired, annotatedID(ps, r.PolicyID))
		if a, ok := ps.Get(r.PolicyID).Annotations()["reason"]; ok && reason == "" {
			reason = string(a)
		}
	}
	sort.Strings(fired)
	if len(errs) > 0 {
		return "INDETERMINATE", "DENY", reason, fired, d, errs // fail-closed
	}
	if d == cedar.Allow {
		return "FIRED", "ALLOW", reason, fired, d, nil
	}
	return "FIRED", "DENY", reason, fired, d, nil
}

func annotatedID(ps *cedar.PolicySet, id cedar.PolicyID) string {
	if p := ps.Get(id); p != nil {
		if a, ok := p.Annotations()["id"]; ok {
			return string(a)
		}
	}
	return string(id)
}

func must[T any](v T, err error) T {
	if err != nil {
		fmt.Fprintln(os.Stderr, "cedar-spike:", err)
		os.Exit(1)
	}
	return v
}

func percentile(s []time.Duration, q float64) time.Duration {
	i := int(float64(len(s))*q/100+0.999999) - 1
	if i < 0 {
		i = 0
	}
	return s[i]
}

func micros(d time.Duration) string { return fmt.Sprintf("%.1f µs", float64(d.Nanoseconds())/1e3) }

func main() {
	reg := must(registry.Default())
	doc := must(core.ParseDocument("records-access.json", []byte(celPolicy)))
	cel, issues := core.Compile(doc, reg, core.Options{})
	if issues.HasErrors() {
		must(0, issues)
	}
	ps := must(cedar.NewPolicySetFromBytes("records-access.cedar", []byte(cedarPolicy)))

	fmt.Println("## 1. Same decisions as the reference language")
	fmt.Println()
	fmt.Println("The `records-access` example policy written in both languages, same inputs.")
	fmt.Println()
	fmt.Println("| Input | cel@1 | Cedar (adapter) | Same outcome | Cedar policies that decided |")
	fmt.Println("|---|---|---|---|---|")
	inputs := []string{
		`{"action":"read","user":"dana","resource":{"owner":"dana"}}`,
		`{"action":"read","user":"sam","roles":["auditor"],"resource":{"owner":"dana"}}`,
		`{"action":"read","user":"sam","roles":["clerk"],"resource":{"owner":"dana"}}`,
		`{"action":"read","user":"sam","resource":{"owner":"dana"}}`,
		`{"action":"write","user":"dana","resource":{"owner":"dana"}}`,
		`{"action":"delete","user":"sam","roles":["auditor"],"resource":{"owner":"dana"}}`,
	}
	same := 0
	for _, raw := range inputs {
		var in map[string]any
		json.Unmarshal([]byte(raw), &in)
		out := cel.Evaluate(in)
		status, outcome, _, fired, _, errs := decide(ps, in)
		ok := out.Outcome == outcome && out.Status == status && len(errs) == 0
		if ok {
			same++
		}
		fmt.Printf("| `%s` | %v | %s | %v | %s |\n", raw, out.Outcome, outcome, ok, strings.Join(fired, ", "))
	}
	fmt.Printf("\n%d of %d inputs give the same outcome.\n", same, len(inputs))

	fmt.Println("\n## 2. A policy that cannot be evaluated")
	fmt.Println()
	guard := must(cedar.NewPolicySetFromBytes("guard.cedar", []byte(`
@id("allow-tools")
permit (principal, action, resource);

@id("block-large-transfers")
forbid (principal, action, resource)
when { context.amount > 1000 };
`)))
	in := map[string]any{"action": "transfer", "user": "agent-7"} // amount is missing
	status, outcome, _, _, rawDecision, errs := decide(guard, in)
	rawName := map[cedar.Decision]string{cedar.Allow: "Allow", cedar.Deny: "Deny"}[rawDecision]
	fmt.Println("A permit-all policy with a forbid that reads `context.amount`, and an input without `amount`:")
	fmt.Println()
	fmt.Printf("- Cedar's own decision: **%s**. The failing forbid is skipped and reported in the diagnostics: `%s`\n", rawName, strings.Join(errs, "; "))
	fmt.Printf("- Through the adapter: status **%s**, outcome **%s** (fail-closed).\n", status, outcome)

	fmt.Println("\n## 3. What of the output contract a Cedar engine can fill")
	fmt.Println()
	var auditor map[string]any
	json.Unmarshal([]byte(inputs[1]), &auditor)
	_, _, reason, fired, _, _ := decide(ps, auditor)
	fmt.Printf("- Reason: read from a `@reason` annotation of the deciding policy: %q.\n", reason)
	fmt.Printf("- Trace: Cedar reports only the policies that decided (%s). Policies that did not apply are not listed, so the trace is shorter than for cel@1, which lists every evaluated rule.\n", strings.Join(fired, ", "))
	fmt.Println("- Outcome: Allow or Deny only. An enum with other values (MODIFY), a typed value outcome, and obligations have no Cedar form; obligations could travel in annotations, by convention only.")

	fmt.Println("\n## 4. Inputs without a Cedar value")
	fmt.Println()
	for _, raw := range []string{`{"amount": 2.5}`, `{"note": null}`, `{"tags": ["a", "b", "a"]}`} {
		var v map[string]any
		json.Unmarshal([]byte(raw), &v)
		if c, err := toCedar(v); err != nil {
			fmt.Printf("- `%s`: refused. %v.\n", raw, err)
		} else {
			fmt.Printf("- `%s`: accepted as `%s`. A JSON array becomes a set: order and duplicates are lost.\n", raw, c)
		}
	}

	fmt.Println("\n## 5. Speed of cedar-go")
	fmt.Println()
	fmt.Println("One goroutine, 3 s per size. Only the last policy matches, so every policy is evaluated. This is the authorizer alone: no input validation, no request decoding, no trace.")
	fmt.Println()
	fmt.Println("| Policies | p50 | p99 | p99.9 | Decisions/s |")
	fmt.Println("|---|---|---|---|---|")
	for _, n := range []int{10, 100, 1000} {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "permit (principal, action, resource) when { (context.amount >= %d && context.tier == \"premium\") || context.country == \"c%d\" };\n", 1000+i, i)
		}
		set := must(cedar.NewPolicySetFromBytes("bench.cedar", []byte(b.String())))
		ctx := must(toCedar(map[string]any{"amount": 500.0, "tier": "standard", "country": fmt.Sprintf("c%d", n-1)}))
		req := cedar.Request{Principal: cedar.NewEntityUID("User", "u"), Action: cedar.NewEntityUID("Action", "a"), Resource: cedar.NewEntityUID("Resource", "r"), Context: ctx.(cedar.Record)}
		var samples []time.Duration
		var spent time.Duration
		for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); {
			set.IsAuthorized(cedar.EntityMap{}, req)
		}
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
			t0 := time.Now()
			d, diag := set.IsAuthorized(cedar.EntityMap{}, req)
			took := time.Since(t0)
			if d != cedar.Allow || len(diag.Errors) != 0 {
				must(0, fmt.Errorf("unexpected decision with %d policies: %v", n, diag))
			}
			samples = append(samples, took)
			spent += took
		}
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		fmt.Printf("| %d | %s | %s | %s | %.0f |\n", n, micros(percentile(samples, 50)), micros(percentile(samples, 99)), micros(percentile(samples, 99.9)), float64(len(samples))/spent.Seconds())
	}
}
