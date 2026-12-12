package embedded_test

import (
	"fmt"
	"log"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/embedded"
)

const refunds = `
id: refund-approval
version: 3
scope: {kind: refund}
inputSchema:
  type: object
  required: [amount, role]
  properties: {amount: {type: number}, role: {type: string}}
language: cel@1
outcomeType: {kind: enum, values: [APPROVE, REVIEW, REJECT], closed: REJECT, open: APPROVE}
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - {id: small, when: 'input.amount <= 100.0', then: {outcome: APPROVE, reason: Small refunds are approved}}
    - {id: managers, when: 'input.role == "manager" && input.amount <= 5000.0', then: {outcome: APPROVE, reason: A manager may approve up to 5000}}
    - {id: large, when: 'input.amount <= 5000.0', then: {outcome: REVIEW, reason: A manager has to look at this}}
default: {outcome: REJECT, reason: Above every limit}
onIndeterminate: fail-closed
mode: enforce
`

// exampleBundle stands in for the bundle file a program gets from Studio
// or from `pm bundle build`.
func exampleBundle() []byte {
	doc, err := core.ParseDocument("refund-approval.yaml", []byte(refunds))
	if err != nil {
		log.Fatal(err)
	}
	raw, _, err := bundle.Build("dev", []map[string]any{doc})
	if err != nil {
		log.Fatal(err)
	}
	return raw
}

// A program loads a bundle once and then asks for decisions with function
// calls. An error is never a yes.
func Example() {
	pm, err := embedded.New(embedded.Options{})
	if err != nil {
		log.Fatal(err)
	}
	if err := pm.Load(exampleBundle(), ""); err != nil {
		log.Fatal(err)
	}

	for _, input := range []map[string]any{
		{"amount": 40.0, "role": "agent"},
		{"amount": 900.0, "role": "agent"},
		{"amount": 900.0, "role": "manager"},
		{"amount": 90000.0, "role": "manager"},
	} {
		d, err := pm.Decide(embedded.Request{Policy: "refund-approval", Input: input})
		if err != nil {
			fmt.Println("no decision:", err)
			continue
		}
		fmt.Printf("%v by %s: %v, allowed %v (%s)\n", input["amount"], input["role"], d.Outcome, d.Allowed(), d.Reason)
	}

	_, err = pm.Decide(embedded.Request{Policy: "no-such-policy", Input: map[string]any{}})
	fmt.Println(err)
	// Output:
	// 40 by agent: APPROVE, allowed true (Small refunds are approved)
	// 900 by agent: REVIEW, allowed false (A manager has to look at this)
	// 900 by manager: APPROVE, allowed true (A manager may approve up to 5000)
	// 90000 by manager: REJECT, allowed false (Above every limit)
	// POLICY_NOT_FOUND: policy "no-such-policy" is not in the loaded bundle
}

// The trace says which rule decided, as it does in Verdict's answer.
func ExampleManager_Decide_trace() {
	pm, _ := embedded.New(embedded.Options{})
	if err := pm.Load(exampleBundle(), ""); err != nil {
		log.Fatal(err)
	}
	d, err := pm.Decide(embedded.Request{Policy: "refund-approval", Input: map[string]any{"amount": 900.0, "role": "manager"}})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(d.Trace.Policy, d.Trace.Version, d.Trace.Mode)
	for _, n := range d.Trace.Evaluated {
		fmt.Println(n.Rule, n.Status)
	}
	// Output:
	// refund-approval 3 enforce
	// small NOT_APPLICABLE
	// managers FIRED
}

// The Decisions hook is the decision log of an embedding program.
func ExampleOptions_decisions() {
	pm, _ := embedded.New(embedded.Options{Decisions: func(r embedded.Record) {
		fmt.Printf("log: %s v%d %s %v\n", r.Policy, r.Version, r.Output.Status, r.Output.Outcome)
	}})
	if err := pm.Load(exampleBundle(), ""); err != nil {
		log.Fatal(err)
	}
	pm.Decide(embedded.Request{Policy: "refund-approval", Input: map[string]any{"amount": 40.0, "role": "agent"}})
	// Output:
	// log: refund-approval v3 FIRED APPROVE
}
