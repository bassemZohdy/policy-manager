package studio

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/conformance"
	"github.com/bassemZohdy/policy-manager/core/registry"
)

// agentPolicy has a rule and, after it, an agent leaf answered by the
// scripted agent of the test runtime.
func agentPolicy(t *testing.T, mode string) map[string]any {
	t.Helper()
	doc, err := core.ParseDocument("agent.yaml", []byte(`
id: support-reply
scope: {kind: agent-action}
inputSchema: {type: object, properties: {tool: {type: string}}, required: [tool]}
language: cel@1
outcomeType: {kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW}
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - {id: no-shell, when: 'input.tool == "shell"', then: {outcome: DENY, reason: Shell access is not allowed}}
    - kind: evaluator
      id: judge
      evaluator: scripted-agent
      type: agent
      timeout: 2s
      params: {script: [{result: {status: FIRED, outcome: DENY, reason: The agent would not do this}}]}
default: {outcome: ALLOW}
onIndeterminate: fail-closed
mode: `+mode+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// FR-6.4: a policy with an agent leaf is published in advisory mode like
// any other; in mode enforce only when a second person approves exactly
// that publish, also where review is not required otherwise. The version
// records who approved, and a runtime accepts it only with that record.
func TestAgentEnforcesOnlyAfterAReview(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss := authntest.New(oidcAudience)
		t.Cleanup(iss.Close)
		_, c := newStudio(t, store, "PM_STUDIO_AUTH_MODE=oidc", "PM_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "PM_STUDIO_AUTH_OIDC_AUDIENCE="+oidcAudience)
		c.token = ""
		author := c.as(iss, "dana", "author", "publisher", "reviewer")
		reviewer := c.as(iss, "rae", "reviewer")
		const id = "support-reply"

		// Advisory: published at once, no review.
		if s, m, _, _ := author.do("POST", "/v1/policies", map[string]any{"document": agentPolicy(t, "advisory")}); s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}
		if s, m, _, _ := author.do("POST", "/v1/policies/"+id+"/publish", nil); s != 201 || m["version"] != float64(1) || m["mode"] != "advisory" {
			t.Fatalf("an advisory policy with an agent is published without a review: %d %v", s, m)
		}
		// A test run shows that the agent answered, after the rule.
		_, m, _, _ := author.do("POST", "/v1/test-run", map[string]any{"document": agentPolicy(t, "advisory"), "input": map[string]any{"tool": "search"}})
		nodes := m["output"].(map[string]any)["trace"].(map[string]any)["evaluated"].([]any)
		if last := nodes[len(nodes)-1].(map[string]any); len(nodes) != 2 || last["evaluatorType"] != "agent" || last["evaluator"] != "scripted-agent" || last["status"] != "FIRED" {
			t.Errorf("the trace names the agent: %v", nodes)
		}
		_, m, _, _ = author.do("POST", "/v1/test-run", map[string]any{"document": agentPolicy(t, "advisory"), "input": map[string]any{"tool": "shell"}})
		if nodes := m["output"].(map[string]any)["trace"].(map[string]any)["evaluated"].([]any); len(nodes) != 1 {
			t.Errorf("the rule decided and the agent was not asked: %v", nodes)
		}

		// Enforce: the draft is valid with a warning, and asking to publish
		// it stores a review.
		_, d, _, _ := author.do("GET", "/v1/policies/"+id+"/draft", nil)
		if s, m, _, _ := author.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": agentPolicy(t, "enforce"), "revision": d["revision"]}); s != 200 ||
			m["validation"].(map[string]any)["valid"] != true || !strings.Contains(fmt.Sprint(m["validation"]), "AGENT_NEEDS_REVIEW") {
			t.Fatalf("an enforcing agent is a valid draft with a warning: %d %v", s, m)
		}
		s, m, _, raw := author.do("POST", "/v1/policies/"+id+"/publish", nil)
		if s != 202 || m["status"] != "pending" || m["agentEnforcement"] != true {
			t.Fatalf("the publish waits for a review that says what it is about: %d %v", s, m)
		}
		conforms(t, "review", api+"Review", raw)
		review := fmt.Sprint(m["id"])
		if _, v, _, _ := author.do("GET", "/v1/policies/"+id+"/versions/2", nil); v["version"] != nil {
			t.Fatalf("nothing is published before the approval: %v", v)
		}
		if s, m, _, _ := author.do("POST", "/v1/reviews/"+review+"/approve", nil); s != 403 {
			t.Errorf("the one who asked does not approve: %d %v", s, m)
		}
		if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+review+"/approve", map[string]any{"reason": "watched it in advisory for a month"}); s != 200 {
			t.Fatalf("approve: %d %v", s, m)
		}
		_, v, _, _ := author.do("GET", "/v1/policies/"+id+"/versions/2", nil)
		doc := v["document"].(map[string]any)
		record, _ := doc["agentEnforcement"].(map[string]any)
		if doc["mode"] != "enforce" || record["requestedBy"] != "dana" || record["approvedBy"] != "rae" || fmt.Sprint(record["review"]) != review {
			t.Fatalf("the version records the approval: %v", doc)
		}
		actions := strings.Join(auditActions(t, author, id), "; ")
		if !strings.HasSuffix(actions, "review.request by dana; policy.publish by rae; review.approve by rae") {
			t.Errorf("audit: %s", actions)
		}

		// A runtime, which does not have Studio's leniency, loads the bundle
		// because the record is there; without it the policy is refused.
		b := bundleOf(t, author, "")
		engines, _ := registry.Default()
		strict := bundle.LoadOptions{Compile: core.Options{Evaluators: conformance.Evaluators()}}
		if _, err := bundle.Load(b.raw, engines, strict); err != nil {
			t.Errorf("a runtime loads the approved version: %v", err)
		}
		unapproved, _, _ := bundle.Build("test", []map[string]any{withVersion(agentPolicy(t, "enforce"), 1)})
		if _, err := bundle.Load(unapproved, engines, strict); err == nil || !strings.Contains(err.Error(), "after a review approved it") {
			t.Errorf("a runtime refuses an enforcing agent without the record: %v", err)
		}

		// The record belongs to that version: the next draft starts without
		// it, and a draft cannot bring its own.
		_, d, _, _ = author.do("GET", "/v1/policies/"+id+"/draft", nil)
		next := d["document"].(map[string]any)
		if _, has := next["agentEnforcement"]; has {
			t.Fatalf("a new draft carries the approval of the version before: %v", next)
		}
		next["description"] = "changed"
		next["agentEnforcement"] = map[string]any{"requestedBy": "dana", "approvedBy": "someone"}
		if s, m, _, _ := author.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": next}); s != 200 {
			t.Fatalf("save: %d %v", s, m)
		}
		if s, m, _, _ := author.do("POST", "/v1/policies/"+id+"/publish", nil); s != 422 || !strings.Contains(fmt.Sprint(m), "AGENT_APPROVAL") {
			t.Errorf("a draft that brings its own approval is refused: %d %v", s, m)
		}
		delete(next, "agentEnforcement")
		_, d, _, _ = author.do("GET", "/v1/policies/"+id+"/draft", nil)
		author.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": next, "revision": d["revision"]})
		if s, m, _, _ := author.do("POST", "/v1/policies/"+id+"/publish", nil); s != 202 || m["agentEnforcement"] != true {
			t.Errorf("the next version is reviewed again: %d %v", s, m)
		}
	})
}

func withVersion(doc map[string]any, version int) map[string]any {
	doc["version"] = version
	return doc
}

// Where Studio cannot tell people apart there is no second person, so an
// agent cannot be made to enforce there.
func TestAgentEnforcementNeedsPeople(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	if s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": agentPolicy(t, "enforce")}); s != 201 {
		t.Fatalf("create: %d %v", s, m)
	}
	s, m, _, _ := c.do("POST", "/v1/policies/support-reply/publish", nil)
	if s != 409 || !strings.Contains(fmt.Sprint(m), "auth.mode oidc") {
		t.Errorf("publish with a shared token: %d %v", s, m)
	}
}
