package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
	"github.com/bassemZohdy/policy-manager/verdict"
)

// The Phase 4 exit scenario, end to end. A policy that decides with rules
// gets an agent as a last leaf, a service of its own that speaks the
// evaluator protocol. The new version runs in shadow mode next to the
// enforcing one: callers keep their answers, the agent is asked only when
// no rule decided, and every shadow decision is in the store with a trace
// that names the evaluator that answered. The version with the agent
// cannot become the enforcing one without a review by a second person,
// and when it is, an agent that fails is never an allow.
func TestPhase4Exit(t *testing.T) {
	// The agent: refuses to send anything outside the company.
	var asked, down atomic.Int64
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if down.Load() == 1 {
			http.Error(w, "model overloaded", http.StatusServiceUnavailable)
			return
		}
		var req struct {
			Policy string         `json:"policy"`
			Node   string         `json:"node"`
			Input  map[string]any `json:"input"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		answer := map[string]any{"status": "FIRED", "outcome": "ALLOW", "reason": "The agent sees no problem"}
		if to, _ := req.Input["to"].(string); to != "" && !strings.HasSuffix(to, "@example.com") {
			answer = map[string]any{"status": "FIRED", "outcome": "DENY", "reason": "The agent will not send this outside the company"}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(answer)
	}))
	defer agent.Close()
	evaluators := filepath.Join(t.TempDir(), "evaluators.yaml")
	if err := os.WriteFile(evaluators, []byte("evaluators:\n  - name: action-judge\n    type: agent\n    protocol: http\n    url: "+agent.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	const audience = "policy-studio"
	iss := authntest.New(audience)
	defer iss.Close()
	st := startStudio(t, nil, "PM_STUDIO_AUTH_MODE=oidc", "PM_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "PM_STUDIO_AUTH_OIDC_AUDIENCE="+audience,
		"PM_STUDIO_DECISIONS_ENABLED=true", "PM_STUDIO_EVALUATORS_FILE="+evaluators)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st.Shutdown(ctx)
	}()
	studioURL := "http://" + st.Addr()
	as := func(user string, roles ...any) func(method, path string, body any) (int, map[string]any) {
		bearer := iss.Token(user, map[string]any{"roles": roles})
		return func(method, path string, body any) (int, map[string]any) {
			return call(t, method, studioURL+path, bearer, body)
		}
	}
	// The reviewer role also reads the stored decisions and the audit log.
	dana, rae := as("dana", "author", "publisher"), as("rae", "reviewer")

	const id = "agent-actions"
	policy := func(mode string, withAgent bool) map[string]any {
		rules := []any{
			map[string]any{"id": "no-shell", "when": `input.tool == "shell"`, "then": map[string]any{"outcome": "DENY", "reason": "Shell access is not allowed"}},
			map[string]any{"id": "search", "when": `input.tool == "search"`, "then": map[string]any{"outcome": "ALLOW"}},
		}
		if withAgent {
			rules = append(rules, map[string]any{"kind": "evaluator", "id": "judge", "evaluator": "action-judge", "type": "agent", "timeout": "2s"})
		}
		return map[string]any{
			"id": id, "scope": map[string]any{"kind": "agent-action"}, "language": "cel@1", "mode": mode,
			"inputSchema": map[string]any{"type": "object", "required": []any{"tool"}, "properties": map[string]any{"tool": map[string]any{"type": "string"}, "to": map[string]any{"type": "string"}}},
			"outcomeType": map[string]any{"kind": "enum", "values": []any{"ALLOW", "DENY"}, "closed": "DENY", "open": "ALLOW"},
			"body":        map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": rules},
			"default":     map[string]any{"outcome": "DENY", "reason": "Not on the list"}, "onIndeterminate": "fail-closed",
		}
	}
	saveDraft := func(doc map[string]any) map[string]any {
		t.Helper()
		s, d := dana("GET", "/v1/policies/"+id+"/draft", nil)
		if s != 200 {
			s, m := dana("POST", "/v1/policies", map[string]any{"document": doc})
			if s != 201 {
				t.Fatalf("create: %d %v", s, m)
			}
			return m
		}
		s, m := dana("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": doc, "revision": d["revision"]})
		if s != 200 {
			t.Fatalf("save: %d %v", s, m)
		}
		return m
	}

	// Version 1: rules only, enforcing.
	saveDraft(policy("enforce", false))
	if s, m := dana("POST", "/v1/policies/"+id+"/publish", nil); s != 201 {
		t.Fatalf("publish version 1: %d %v", s, m)
	}
	vd := startVerdict(t, studioURL+"/v1/bundles/latest", "PM_VERDICT_EVALUATORS_FILE="+evaluators,
		"PM_VERDICT_DECISION_LOG_SHIP_ENABLED=true", "PM_VERDICT_DECISION_LOG_SHIP_INTERVAL=100ms", "PM_VERDICT_SYNC_REPORT_INSTANCE_ID=phase4")
	decide := func(input map[string]any) map[string]any {
		t.Helper()
		s, m := call(t, "POST", "http://"+vd.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": id, "input": input})
		if s != 200 {
			return map[string]any{"httpStatus": s, "trace": map[string]any{}}
		}
		return m
	}
	version := func(m map[string]any) any { return m["trace"].(map[string]any)["version"] }
	email := func(to string) map[string]any { return map[string]any{"tool": "send_email", "to": to} }
	eventually(t, "version 1 answers", func() bool {
		m := decide(email("someone@example.com"))
		return m["outcome"] == "DENY" && version(m) == float64(1)
	})

	// Version 2 adds the agent and runs in shadow mode. No review is
	// needed for that: it cannot change an answer.
	saveDraft(policy("shadow", true))
	if s, m := dana("POST", "/v1/policies/"+id+"/publish", nil); s != 201 || m["mode"] != "shadow" {
		t.Fatalf("a shadow version with an agent is published at once: %d %v", s, m)
	}
	eventually(t, "the shadow version runs next to version 1", func() bool {
		decide(map[string]any{"tool": "search"})
		_, m := rae("GET", "/v1/decisions?policy="+id+"&shadow=true", nil)
		list, _ := m["decisions"].([]any)
		return len(list) > 0
	})
	if n := asked.Load(); n != 0 {
		t.Fatalf("a rule decided every request so far, and the agent was asked %d times", n)
	}

	// Callers keep the answers of version 1, whatever the agent says.
	for _, to := range []string{"someone@example.com", "someone@elsewhere.org"} {
		m := decide(email(to))
		if m["outcome"] != "DENY" || m["reason"] != "Not on the list" || version(m) != float64(1) || strings.Contains(fmt.Sprint(m), "action-judge") {
			t.Fatalf("%s: the caller gets version 1 and nothing of the shadow version: %v", to, m)
		}
	}
	if n := asked.Load(); n != 2 {
		t.Fatalf("the agent is asked once for each request no rule decided: %d", n)
	}
	if m := decide(map[string]any{"tool": "shell"}); m["outcome"] != "DENY" || asked.Load() != 2 {
		t.Fatalf("a request a rule decides does not reach the agent: %v, asked %d", m, asked.Load())
	}

	// The store has what the shadow version said, with a full trace that
	// names the evaluator, and says where it differs from the answer.
	said := map[string]map[string]any{}
	eventually(t, "the three shadow decisions in the store", func() bool {
		_, m := rae("GET", "/v1/decisions?policy="+id+"&shadow=true", nil)
		list, _ := m["decisions"].([]any)
		for _, entry := range list {
			summary := entry.(map[string]any)
			s, one := rae("GET", "/v1/decisions/"+summary["id"].(string), nil)
			if s != 200 {
				return false
			}
			record := one["record"].(map[string]any)
			input := record["input"].(map[string]any)
			said[fmt.Sprint(input["tool"], " ", input["to"])] = map[string]any{"summary": summary, "output": record["output"]}
		}
		return said["send_email someone@example.com"] != nil && said["send_email someone@elsewhere.org"] != nil && said["shell <nil>"] != nil
	})
	leaf := func(key string) (output, last map[string]any, nodes []any) {
		t.Helper()
		entry, ok := said[key]
		if !ok {
			t.Fatalf("no shadow record for %q: %v", key, said)
		}
		output = entry["output"].(map[string]any)
		trace := output["trace"].(map[string]any)
		if trace["mode"] != "shadow" || trace["version"] != float64(2) {
			t.Fatalf("%s: the record of the shadow version: %v", key, trace)
		}
		nodes = trace["evaluated"].([]any)
		return output, nodes[len(nodes)-1].(map[string]any), nodes
	}
	out, last, nodes := leaf("send_email someone@example.com")
	if out["outcome"] != "ALLOW" || out["reason"] != "The agent sees no problem" || len(nodes) != 3 ||
		last["rule"] != "judge" || last["evaluator"] != "action-judge" || last["evaluatorType"] != "agent" || last["status"] != "FIRED" ||
		nodes[0].(map[string]any)["status"] != "NOT_APPLICABLE" || said["send_email someone@example.com"]["summary"].(map[string]any)["differs"] != true {
		t.Errorf("the trace says the rules did not decide and which evaluator did: %v", said["send_email someone@example.com"])
	}
	if out, last, _ := leaf("send_email someone@elsewhere.org"); out["outcome"] != "DENY" || last["evaluator"] != "action-judge" ||
		said["send_email someone@elsewhere.org"]["summary"].(map[string]any)["differs"] != false {
		t.Errorf("where the agent agrees with version 1: %v", said["send_email someone@elsewhere.org"])
	}
	if _, last, nodes := leaf("shell <nil>"); len(nodes) != 1 || last["rule"] != "no-shell" || last["evaluator"] != nil {
		t.Errorf("a rule decided and the trace has no evaluator: %v", nodes)
	}

	// Making the version with the agent the enforcing one. The draft is
	// valid, with a warning that says what will be needed.
	saved := saveDraft(policy("enforce", true))
	if !strings.Contains(fmt.Sprint(saved["validation"]), "AGENT_NEEDS_REVIEW") {
		t.Errorf("the draft says that it needs a review: %v", saved["validation"])
	}
	// The author cannot write the approval into the document.
	forged := policy("enforce", true)
	forged["agentEnforcement"] = map[string]any{"requestedBy": "dana", "approvedBy": "rae"}
	saveDraft(forged)
	if s, m := dana("POST", "/v1/policies/"+id+"/publish", nil); s != 422 || !strings.Contains(fmt.Sprint(m), "AGENT_APPROVAL") {
		t.Fatalf("an approval written by hand is refused: %d %v", s, m)
	}
	saveDraft(policy("enforce", true))
	// Review is not switched on in this Studio. This publish is reviewed
	// all the same.
	s, m := dana("POST", "/v1/policies/"+id+"/publish", nil)
	if s != 202 || m["status"] != "pending" || m["agentEnforcement"] != true {
		t.Fatalf("publishing an enforcing agent waits for a review: %d %v", s, m)
	}
	review := fmt.Sprint(m["id"])
	if s, m := dana("POST", "/v1/reviews/"+review+"/approve", nil); s != 403 {
		t.Fatalf("the one who asked must not approve: %d %v", s, m)
	}
	// Until someone else approves, nothing has changed for callers.
	time.Sleep(300 * time.Millisecond)
	if m := decide(email("someone@example.com")); m["outcome"] != "DENY" || version(m) != float64(1) {
		t.Fatalf("before the approval version 1 still answers: %v", m)
	}
	if s, m := rae("POST", "/v1/reviews/"+review+"/approve", map[string]any{"reason": "agreed with version 1 on recorded traffic"}); s != 200 {
		t.Fatalf("approve: %d %v", s, m)
	}
	_, v := dana("GET", "/v1/policies/"+id+"/versions/3", nil)
	record, _ := v["document"].(map[string]any)["agentEnforcement"].(map[string]any)
	if record["requestedBy"] != "dana" || record["approvedBy"] != "rae" {
		t.Fatalf("the version records who asked and who approved: %v", v["document"])
	}

	// The runtime takes the approved version, and the agent now answers
	// callers, with its name in the trace they get.
	eventually(t, "version 3 answers", func() bool {
		m := decide(email("someone@example.com"))
		return m["outcome"] == "ALLOW" && version(m) == float64(3)
	})
	m = decide(email("someone@elsewhere.org"))
	nodes = m["trace"].(map[string]any)["evaluated"].([]any)
	if last := nodes[len(nodes)-1].(map[string]any); m["outcome"] != "DENY" || m["reason"] != "The agent will not send this outside the company" || last["evaluator"] != "action-judge" || last["evaluatorType"] != "agent" {
		t.Fatalf("the agent's answer with its trace: %v", m)
	}
	// An agent that fails is never an allow, and the failure is not hidden.
	down.Store(1)
	m = decide(email("someone@example.com"))
	trace := m["trace"].(map[string]any)
	ind, _ := trace["indeterminate"].(map[string]any)
	if m["outcome"] != "DENY" || trace["onIndeterminateApplied"] != true || ind["cause"] != "EVALUATOR_ERROR" || strings.Contains(fmt.Sprint(m), "overloaded") || strings.Contains(fmt.Sprint(m), agent.URL) {
		t.Fatalf("a failing agent fails closed, without what it sent or where it is: %v", m)
	}
	if m := decide(map[string]any{"tool": "search"}); m["outcome"] != "ALLOW" {
		t.Fatalf("the rules still decide without the agent: %v", m)
	}

	// The audit log has the steps and who took them.
	_, audit := rae("GET", "/v1/audit?policy="+id, nil)
	var steps []string
	for _, e := range audit["entries"].([]any) {
		entry := e.(map[string]any)
		steps = append(steps, fmt.Sprint(entry["action"], " by ", entry["actor"]))
	}
	log := strings.Join(steps, "; ")
	for _, want := range []string{"review.request by dana", "policy.publish by rae", "review.approve by rae"} {
		if !strings.Contains(log, want) {
			t.Errorf("audit log misses %q: %s", want, log)
		}
	}
}
