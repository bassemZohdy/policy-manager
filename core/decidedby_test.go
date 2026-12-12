package core_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
)

// FR-5.6: an output names the rules its outcome comes from, so that the
// decision log can say which rule decided. It is not part of the output
// contract: a caller does not receive it.
func TestOutputNamesTheRulesThatDecided(t *testing.T) {
	compile := func(text string) *core.Policy {
		t.Helper()
		doc, err := core.ParseDocument("p.yaml", []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		p, issues := core.Compile(doc, cel, core.Options{})
		if p == nil {
			t.Fatal(issues)
		}
		return p
	}
	head := `
id: p
version: 1
scope: { kind: test }
inputSchema: { type: object, properties: { a: { type: boolean }, b: { type: boolean }, c: { type: boolean } } }
language: cel@1
mode: enforce
`
	guard := compile(head + `
outcomeType: { kind: enum, values: [ALLOW, DENY, MODIFY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: deny-overrides
  rules:
    - { id: modify, when: input.a, then: { outcome: MODIFY } }
    - { id: also-modify, when: input.c, then: { outcome: MODIFY } }
    - { id: deny, when: input.b, then: { outcome: DENY } }
default: { outcome: ALLOW }
onIndeterminate: fail-closed
`)
	sum := compile(head + `
outcomeType: { kind: value, schema: { type: number } }
body:
  kind: ruleSet
  combinator: sum
  rules:
    - { id: one, when: input.a, then: { outcome: 1 } }
    - { id: two, when: input.b, then: { outcome: 2 } }
    - { id: four, when: input.c, then: { outcome: 4 } }
default: { outcome: 0 }
onIndeterminate: error
`)
	first := compile(head + `
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - { id: broken, when: "1 / (input.a ? 0 : 1) == 2", then: { outcome: DENY } }
    - { id: allow, when: input.b, then: { outcome: ALLOW } }
default: { outcome: ALLOW }
onIndeterminate: fail-closed
`)
	for name, tc := range map[string]struct {
		p     *core.Policy
		input map[string]any
		want  string
	}{
		"the one rule that fired":                  {guard, map[string]any{"a": true, "b": false, "c": false}, "modify"},
		"the rule that overrode the other":         {guard, map[string]any{"a": true, "b": true, "c": false}, "deny"},
		"the first of two with the same outcome":   {guard, map[string]any{"a": true, "b": false, "c": true}, "modify"},
		"no rule: the default answered":            {guard, map[string]any{"a": false, "b": false, "c": false}, ""},
		"a sum: every rule that fired":             {sum, map[string]any{"a": true, "b": false, "c": true}, "one four"},
		"a sum: nothing fired":                     {sum, map[string]any{"a": false, "b": false, "c": false}, ""},
		"first-match":                              {first, map[string]any{"a": false, "b": true}, "allow"},
		"no rule: onIndeterminate gave the answer": {first, map[string]any{"a": true, "b": true}, ""},
	} {
		out := tc.p.Evaluate(tc.input)
		if got := strings.Join(out.DecidedBy, " "); got != tc.want {
			t.Errorf("%s: decided by %q, want %q (%s %v)", name, got, tc.want, out.Status, out.Outcome)
		}
		if b, _ := json.Marshal(out); strings.Contains(strings.ToLower(string(b)), "decidedby") {
			t.Errorf("%s: the output a caller gets names the deciding rules: %s", name, b)
		}
	}
}
