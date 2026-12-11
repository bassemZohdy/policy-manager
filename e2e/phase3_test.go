package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
	"github.com/bassemZohdy/policy-manager/verdict"
)

// The Phase 3 exit scenario, end to end, with people who can be told
// apart and runtimes in two environments: a namespace constraint stops a
// publish with the wrong default; a change to a policy is tried in shadow
// mode and compared with recorded traffic; it is published and promoted
// through review, rolled out to half the runtimes of production and
// rolled back; and the audit log has every step with who took it.
func TestPhase3Exit(t *testing.T) {
	const audience = "policy-studio"
	iss := authntest.New(audience)
	defer iss.Close()
	namespaces := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(namespaces, []byte("namespaces:\n  - id: security\n    constraints:\n      defaultOutcome: [DENY]\n      modes: [enforce, shadow]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := startStudio(t, nil,
		"PM_STUDIO_AUTH_MODE=oidc", "PM_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "PM_STUDIO_AUTH_OIDC_AUDIENCE="+audience,
		"PM_STUDIO_ENVIRONMENTS=staging,prod", "PM_STUDIO_NAMESPACES_FILE="+namespaces, "PM_STUDIO_REVIEW_REQUIRED=true",
		"PM_STUDIO_DECISIONS_ENABLED=true", "PM_STUDIO_DISTRIBUTION_ROLLOUT_INITIAL_SHARE=prod=50")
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
	dana, sam, rae := as("dana", "author"), as("sam", "publisher"), as("rae", "reviewer")

	const id = "tool-guardrail"
	policy := func(mode string, defaultOutcome string, allowed ...string) map[string]any {
		rules := []any{}
		for _, tool := range allowed {
			rules = append(rules, map[string]any{"id": "allow-" + strings.ReplaceAll(tool, "_", "-"), "when": fmt.Sprintf("input.tool == %q", tool), "then": map[string]any{"outcome": "ALLOW"}})
		}
		return map[string]any{
			"id": id, "namespace": "security", "scope": map[string]any{"kind": "agent-action"}, "language": "cel@1", "mode": mode,
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"tool": map[string]any{"type": "string"}}, "required": []any{"tool"}},
			"outcomeType": map[string]any{"kind": "enum", "values": []any{"ALLOW", "DENY"}, "closed": "DENY", "open": "ALLOW"},
			"body":        map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": rules},
			"default":     map[string]any{"outcome": defaultOutcome, "reason": "Not on the list"}, "onIndeterminate": "fail-closed",
		}
	}
	saveDraft := func(doc map[string]any) {
		t.Helper()
		s, d := dana("GET", "/v1/policies/"+id+"/draft", nil)
		if s != 200 {
			if s, m := dana("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
				t.Fatalf("create: %d %v", s, m)
			}
			return
		}
		if s, m := dana("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": doc, "revision": d["revision"]}); s != 200 {
			t.Fatalf("save: %d %v", s, m)
		}
	}
	// reviewed asks for a change as the publisher and approves it as the
	// reviewer; before the approval nothing has changed.
	reviewed := func(what, path string, body map[string]any) map[string]any {
		t.Helper()
		s, m := sam("POST", path, body)
		if s != 202 || m["status"] != "pending" {
			t.Fatalf("%s must wait for review: %d %v", what, s, m)
		}
		review := fmt.Sprint(m["id"])
		if s, m := sam("POST", "/v1/reviews/"+review+"/approve", nil); s != 403 {
			t.Fatalf("%s: the one who asked must not approve: %d %v", what, s, m)
		}
		s, m = rae("POST", "/v1/reviews/"+review+"/approve", nil)
		if s != 200 && s != 201 {
			t.Fatalf("%s: approve: %d %v", what, s, m)
		}
		return m
	}

	// A namespace constraint stops a publish with the wrong default.
	saveDraft(policy("enforce", "ALLOW", "search"))
	if s, m := sam("POST", "/v1/policies/"+id+"/publish", nil); s != 422 || !strings.Contains(fmt.Sprint(m), "NAMESPACE_CONSTRAINT") {
		t.Fatalf("the namespace requires default DENY: %d %v", s, m)
	}
	if _, m := rae("GET", "/v1/reviews", nil); len(m["reviews"].([]any)) != 0 {
		t.Fatalf("a draft that breaks the constraint is not sent to review: %v", m)
	}

	// Version 1, with the right default, through review into staging and
	// then into production. The first bundle of production goes to all.
	saveDraft(policy("enforce", "DENY", "search"))
	reviewed("publishing version 1", "/v1/policies/"+id+"/publish", nil)
	reviewed("promoting version 1", "/v1/policies/"+id+"/promote", map[string]any{"version": 1, "environment": "prod"})

	runtime := func(environment, instance string) *verdict.Runtime {
		return startVerdict(t, studioURL+"/v1/bundles/latest", "PM_VERDICT_SYNC_ENVIRONMENT="+environment, "PM_VERDICT_SYNC_REPORT_INSTANCE_ID="+instance,
			"PM_VERDICT_DECISION_LOG_SHIP_ENABLED=true", "PM_VERDICT_DECISION_LOG_SHIP_INTERVAL=100ms")
	}
	instance := func(from, to int) string {
		for n := 0; ; n++ {
			if b := studio.RolloutBucket(fmt.Sprintf("prod-%d", n)); b >= from && b < to {
				return fmt.Sprintf("prod-%d", n)
			}
		}
	}
	staging, first, second := runtime("staging", "staging-1"), runtime("prod", instance(0, 50)), runtime("prod", instance(50, 100))
	decide := func(rt *verdict.Runtime, tool string) (outcome any, version int) {
		s, m := call(t, "POST", "http://"+rt.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": id, "input": map[string]any{"tool": tool}})
		if s != 200 {
			return nil, 0
		}
		v, _ := m["trace"].(map[string]any)["version"].(float64)
		return m["outcome"], int(v)
	}
	answers := func(what string, rt *verdict.Runtime, tool string, outcome string, version int) {
		t.Helper()
		eventually(t, what, func() bool {
			o, v := decide(rt, tool)
			return o == outcome && v == version
		})
	}
	for _, rt := range []*verdict.Runtime{staging, first, second} {
		answers("version 1 on every runtime", rt, "send_email", "DENY", 1)
	}

	// Traffic in production, recorded in the decision store.
	for _, tool := range []string{"search", "send_email", "send_email", "calendar"} {
		decide(first, tool)
		decide(second, tool)
	}
	stored := func(query string) []any {
		_, m := rae("GET", "/v1/decisions?policy="+id+query, nil)
		list, _ := m["decisions"].([]any)
		return list
	}
	eventually(t, "the decisions of production in the store", func() bool { return len(stored("&outcome=ALLOW")) >= 2 && len(stored("&outcome=DENY")) >= 8 })

	// The change, tried in shadow mode: staging keeps answering with
	// version 1 and logs what version 2 would have said.
	saveDraft(policy("shadow", "DENY", "search", "send_email"))
	reviewed("publishing version 2 in shadow mode", "/v1/policies/"+id+"/publish", nil)
	eventually(t, "the shadow version on the staging runtime", func() bool {
		decide(staging, "send_email")
		return len(stored("&shadow=true&differs=true")) > 0
	})
	if o, v := decide(staging, "send_email"); o != "DENY" || v != 1 {
		t.Fatalf("during the trial callers get version 1: %v %d", o, v)
	}
	shadow := stored("&shadow=true&differs=true")[0].(map[string]any)
	if shadow["version"] != float64(2) || shadow["outcome"] != "ALLOW" || shadow["environment"] != "staging" {
		t.Fatalf("the shadow record: %v", shadow)
	}

	// Compared with recorded traffic: every recorded send_email would
	// change from DENY to ALLOW, and nothing else.
	s, report := rae("POST", "/v1/policies/"+id+"/replay", map[string]any{"version": 2})
	if s != 200 {
		t.Fatalf("replay: %d %v", s, report)
	}
	transitions, _ := report["transitions"].([]any)
	if report["changed"] == float64(0) || len(transitions) != 1 || report["replayed"].(float64) <= report["changed"].(float64) {
		t.Fatalf("the replay must list what would change: %v", report)
	}
	if tr := transitions[0].(map[string]any); tr["from"] != "DENY" || tr["to"] != "ALLOW" {
		t.Fatalf("transition: %v", tr)
	}

	// Accepted: the same rules as version 3, enforcing, through review
	// into staging, and through review into production, where it first
	// reaches half the runtimes.
	saveDraft(policy("enforce", "DENY", "search", "send_email"))
	reviewed("publishing version 3", "/v1/policies/"+id+"/publish", nil)
	answers("version 3 in staging", staging, "send_email", "ALLOW", 3)
	if o, v := decide(first, "send_email"); o != "DENY" || v != 1 {
		t.Fatalf("production keeps version 1 until the promotion: %v %d", o, v)
	}
	reviewed("promoting version 3", "/v1/policies/"+id+"/promote", map[string]any{"version": 3, "environment": "prod"})
	answers("version 3 on the runtime in the share", first, "send_email", "ALLOW", 3)
	time.Sleep(500 * time.Millisecond) // five polls of the other runtime
	if o, v := decide(second, "send_email"); o != "DENY" || v != 1 {
		t.Fatalf("the runtime outside the share keeps version 1: %v %d", o, v)
	}
	_, envs := sam("GET", "/v1/environments", nil)
	prod := envs["environments"].([]any)[1].(map[string]any)
	if r, _ := prod["rollout"].(map[string]any); r == nil || r["share"] != float64(50) {
		t.Fatalf("production is in a rollout at 50 percent: %v", prod)
	}

	// Rolled back in one step: both runtimes answer with version 1 again.
	if s, m := dana("POST", "/v1/environments/prod/rollback", nil); s != 403 {
		t.Fatalf("an author must not roll production back: %d %v", s, m)
	}
	if s, m := sam("POST", "/v1/environments/prod/rollback", nil); s != 200 {
		t.Fatalf("rollback: %d %v", s, m)
	}
	answers("version 1 again on the runtime that had version 3", first, "send_email", "DENY", 1)
	answers("version 1 on the other runtime", second, "send_email", "DENY", 1)
	if o, v := decide(staging, "send_email"); o != "ALLOW" || v != 3 {
		t.Fatalf("staging is not touched by a rollback of production: %v %d", o, v)
	}

	// The audit log has every step, in order, with who took it.
	_, audit := rae("GET", "/v1/audit?limit=200", nil)
	entries, _ := audit["entries"].([]any)
	var got []string
	for _, e := range entries {
		e := e.(map[string]any)
		got = append(got, fmt.Sprintf("%v by %v", e["action"], e["actor"]))
	}
	if len(got) > 1 && entries[0].(map[string]any)["seq"].(float64) > entries[len(entries)-1].(map[string]any)["seq"].(float64) {
		for i, j := 0, len(got)-1; i < j; i, j = i+1, j-1 {
			got[i], got[j] = got[j], got[i]
		}
	}
	// An approval performs the change, so the change is recorded first
	// and the approval that caused it right after.
	want := []string{
		"policy.create by dana", "draft.save by dana",
		"review.request by sam", "policy.publish by rae", "review.approve by rae", // version 1
		"review.request by sam", "policy.promote by rae", "review.approve by rae", // to production
		"draft.save by dana", "review.request by sam", "policy.publish by rae", "review.approve by rae", // version 2, shadow
		"draft.save by dana", "review.request by sam", "policy.publish by rae", "review.approve by rae", // version 3
		"review.request by sam", "rollout.start by rae", "policy.promote by rae", "review.approve by rae", // to production, in steps
		"environment.rollback by sam",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the audit log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
