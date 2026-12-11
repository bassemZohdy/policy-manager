package e2e

import (
	"context"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/verdict"
)

// FR-1.9, FR-1.10, FR-4.8 end to end: a policy that names a shared outcome
// type and refers to another policy is published in Studio and decided by
// Verdict with the other policy's result; a new version of the other
// policy changes the answer without a new version of the first; and a
// policy that escalates answers ESCALATE.
func TestSharedTypeReferenceAndEscalate(t *testing.T) {
	st := startStudio(t, nil)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st.Shutdown(ctx)
	}()
	studioURL := "http://" + st.Addr()
	rt := startVerdict(t, studioURL+"/v1/bundles/latest")
	decide := func(policy string, input map[string]any) map[string]any {
		_, out := call(t, "POST", "http://"+rt.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": policy, "input": input})
		return out
	}

	if s, m := call(t, "PUT", studioURL+"/v1/outcome-types/decision", token, map[string]any{"kind": "enum", "values": []string{"ALLOW", "DENY", "MODIFY"}, "closed": "DENY", "open": "ALLOW"}); s != 200 {
		t.Fatalf("outcome type: %d %v", s, m)
	}
	company := example(t, "guardrail-agent-tool.yaml")
	delete(company, "version")
	company["id"] = "company-rules"
	company["outcomeType"] = map[string]any{"ref": "decision"}
	publish(t, studioURL, company)

	team := example(t, "guardrail-agent-tool.yaml")
	delete(team, "version")
	team["id"] = "team-rules"
	team["outcomeType"] = map[string]any{"ref": "decision"}
	team["onIndeterminate"] = "escalate"
	team["body"] = map[string]any{"kind": "ruleSet", "combinator": "deny-overrides", "rules": []any{
		map[string]any{"id": "company", "kind": "policy", "policy": "company-rules", "use": "rules"},
		map[string]any{"id": "search-is-fine", "when": `input.tool == "search"`, "then": map[string]any{"outcome": "ALLOW", "reason": "Search is fine"}},
	}}
	publish(t, studioURL, team)

	email := map[string]any{"tool": "send_email", "recipientDomain": "elsewhere.org"}
	eventually(t, "Verdict to decide with both policies", func() bool { return decide("team-rules", email)["status"] == "FIRED" })
	out := decide("team-rules", email)
	node := out["trace"].(map[string]any)["evaluated"].([]any)[0].(map[string]any)
	if out["outcome"] != "DENY" || out["reason"] != "External email is not allowed" || node["policy"] != "company-rules" || node["version"] != float64(1) {
		t.Fatalf("the answer through a reference: %v", out)
	}
	if out := decide("team-rules", map[string]any{"tool": "search"}); out["outcome"] != "ALLOW" || out["reason"] != "Search is fine" {
		t.Fatalf("a rule next to the reference: %v", out)
	}
	// What the other policy cannot evaluate, this one escalates.
	if out := decide("team-rules", map[string]any{"tool": 42}); out["status"] != "ESCALATE" || out["outcome"] != nil {
		t.Fatalf("an input neither policy accepts: %v", out)
	}

	// The company forbids search. The team's version is still 1.
	rules := company["body"].(map[string]any)["rules"].([]any)
	company["body"].(map[string]any)["rules"] = append(rules, map[string]any{"id": "no-search", "when": `input.tool == "search"`, "then": map[string]any{"outcome": "DENY", "reason": "Search is off"}})
	publish(t, studioURL, company)
	eventually(t, "the new company rules to reach the team's decisions", func() bool {
		out := decide("team-rules", map[string]any{"tool": "search"})
		return out["outcome"] == "DENY" && out["trace"].(map[string]any)["version"] == float64(1)
	})
}
