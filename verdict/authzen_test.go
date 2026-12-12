package verdict

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func authzenPolicies() []map[string]any {
	input := map[string]any{"type": "object", "required": []any{"subject", "resource", "action"}}
	return []map[string]any{
		{
			"id": "account-access", "version": 4, "scope": map[string]any{"kind": "api-access"}, "language": "cel@1", "mode": "enforce",
			"inputSchema": input,
			"outcomeType": map[string]any{"kind": "enum", "values": []any{"PERMIT", "DENY", "STEP_UP"}, "closed": "DENY", "open": "PERMIT"},
			"body": map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": []any{
				map[string]any{"id": "owner", "when": `has(input.resource.properties) && input.resource.properties.owner == input.subject.id`,
					"then": map[string]any{"outcome": "PERMIT", "reason": "The owner may", "obligations": []any{map[string]any{"type": "log"}}}},
				map[string]any{"id": "night", "when": `has(input.context) && input.context.night`, "then": map[string]any{"outcome": "STEP_UP", "reason": "Confirm it is you"}},
				map[string]any{"id": "broken", "when": `input.action.name == "break" && input.action.properties.missing == 1`, "then": map[string]any{"outcome": "PERMIT"}},
			}},
			"default": map[string]any{"outcome": "DENY", "reason": "Not the owner"}, "onIndeterminate": "escalate",
		},
		{
			"id": "document-access", "version": 1, "scope": map[string]any{"kind": "api-access"}, "language": "cel@1", "mode": "enforce",
			"inputSchema": input,
			"outcomeType": map[string]any{"kind": "value", "schema": map[string]any{"type": "boolean"}},
			"body":        map[string]any{"id": "readers", "when": `input.action.name == "read"`, "then": map[string]any{"outcomeExpr": `input.subject.type == "user"`}},
			"default":     "none", "onIndeterminate": "error",
		},
	}
}

func authzenRequest(subject, resourceType, owner, action string) map[string]any {
	return map[string]any{
		"subject":  map[string]any{"type": "user", "id": subject},
		"resource": map[string]any{"type": resourceType, "id": "123", "properties": map[string]any{"owner": owner}},
		"action":   map[string]any{"name": action},
	}
}

// FR-8.14, ADR-029: with the flag on an AuthZEN evaluation gets the
// boolean of the mapped policy, and what the boolean cannot say is in
// the context.
func TestAuthZENEvaluation(t *testing.T) {
	rt, src, sink := start(t, "PM_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN=true",
		"PM_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICY=account-access", "PM_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICIES=document=document-access, ghost=not-there",
		"PM_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "PM_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=authzen-key-0123456789")
	src.Set(buildBundle(t, authzenPolicies()...))
	rt.SyncOnce(context.Background())
	url := "http://" + rt.Addr(InterfaceHTTP) + authzenEvaluation
	const key = "authzen-key-0123456789"
	ask := func(body any) (bool, map[string]any) {
		t.Helper()
		s, m, _ := httpDo(t, "POST", url, key, body)
		if s != 200 {
			t.Fatalf("status %d: %v", s, m)
		}
		if len(m) != 2 {
			t.Errorf("the answer is a decision and a context: %v", m)
		}
		return m["decision"].(bool), m["context"].(map[string]any)
	}

	yes, ctx := ask(authzenRequest("alice", "account", "alice", "can_read"))
	if !yes || ctx["status"] != "FIRED" || ctx["outcome"] != "PERMIT" || ctx["reason"] != "The owner may" || ctx["policy"] != "account-access" || toInt(ctx["version"]) != 4 || len(ctx["obligations"].([]any)) != 1 {
		t.Errorf("the open decision is a yes, and the context has the rest: %v %v", yes, ctx)
	}
	if yes, ctx := ask(authzenRequest("bob", "account", "alice", "can_read")); yes || ctx["outcome"] != "DENY" || ctx["reason"] != "Not the owner" {
		t.Errorf("the default: %v %v", yes, ctx)
	}
	night := authzenRequest("bob", "account", "alice", "can_read")
	night["context"] = map[string]any{"night": true}
	if yes, ctx := ask(night); yes || ctx["outcome"] != "STEP_UP" {
		t.Errorf("a decision that is not the open one is a no: %v %v", yes, ctx)
	}
	if yes, ctx := ask(authzenRequest("bob", "account", "alice", "break")); yes || ctx["status"] != "ESCALATE" || ctx["outcome"] != nil {
		t.Errorf("a decision that could not be evaluated is a no: %v %v", yes, ctx)
	}
	// A policy by resource type, with a boolean outcome.
	if yes, ctx := ask(authzenRequest("alice", "document", "x", "read")); !yes || ctx["policy"] != "document-access" || ctx["outcome"] != true {
		t.Errorf("true is a yes: %v %v", yes, ctx)
	}
	if yes, ctx := ask(authzenRequest("alice", "document", "x", "write")); yes || ctx["status"] != "NOT_APPLICABLE" {
		t.Errorf("no answer is a no: %v %v", yes, ctx)
	}

	// What cannot be answered is an error, never a decision.
	for want, c := range map[string]struct {
		status int
		body   any
		key    string
	}{
		"MALFORMED_REQUEST": {400, map[string]any{"subject": map[string]any{"type": "user"}, "resource": map[string]any{"type": "account", "id": "1"}, "action": map[string]any{"name": "x"}}, key},
		"POLICY_NOT_FOUND":  {404, authzenRequest("alice", "ghost", "alice", "read"), key},
		"UNAUTHENTICATED":   {401, authzenRequest("alice", "account", "alice", "read"), "wrong-key-0123456789"},
	} {
		if s, m, _ := httpDo(t, "POST", url, c.key, c.body); s != c.status || errCode(m) != want {
			t.Errorf("%s: %d %v", want, s, m)
		}
	}
	if s, m, _ := httpDo(t, "POST", url, key, []byte(`{"subject":`)); s != 400 || errCode(m) != "MALFORMED_REQUEST" {
		t.Errorf("not JSON: %d %v", s, m)
	}
	if s, _, h := httpDo(t, "GET", url, key, nil); s != 405 || h.Get("Allow") != "POST" {
		t.Errorf("GET: %d", s)
	}

	// Every evaluation is a decision record like any other, under its own
	// interface name.
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt.Shutdown(sctx)
	recs := sink.Records()
	if len(recs) != 6 {
		t.Fatalf("records: %d", len(recs))
	}
	first := recs[0]
	if first.Interface != InterfaceAuthZEN || first.Policy != "account-access" || first.Output.Outcome != "PERMIT" || !reflect.DeepEqual(first.Input["subject"], map[string]any{"type": "user", "id": "alice"}) {
		t.Errorf("record: %+v", first)
	}
}

func TestAuthZENEvaluations(t *testing.T) {
	rt, src, _ := start(t, "PM_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN=true", "PM_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH=true",
		"PM_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICY=account-access", "PM_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICIES=ghost=not-there", "PM_VERDICT_LIMITS_MAX_BATCH_ITEMS=4")
	src.Set(buildBundle(t, authzenPolicies()...))
	rt.SyncOnce(context.Background())
	url := "http://" + rt.Addr(InterfaceHTTP) + authzenEvaluations
	resource := func(owner string) map[string]any {
		return map[string]any{"resource": map[string]any{"type": "account", "id": owner, "properties": map[string]any{"owner": owner}}}
	}
	batch := func(semantic string, owners ...string) map[string]any {
		items := make([]any, len(owners))
		for i, o := range owners {
			items[i] = resource(o)
		}
		body := map[string]any{"subject": map[string]any{"type": "user", "id": "alice"}, "action": map[string]any{"name": "can_read"}, "evaluations": items}
		if semantic != "" {
			body["options"] = map[string]any{"evaluations_semantic": semantic}
		}
		return body
	}
	decisions := func(body any) []bool {
		t.Helper()
		s, m, h := httpDo(t, "POST", url, "", body)
		if s != 200 {
			t.Fatalf("status %d: %v", s, m)
		}
		if h.Get("X-Request-ID") != "" {
			t.Error("a request without a request id gets none back")
		}
		var out []bool
		for _, e := range m["evaluations"].([]any) {
			out = append(out, e.(map[string]any)["decision"].(bool))
		}
		return out
	}
	// The members given once apply to every evaluation that does not give its own.
	if got := decisions(batch("", "alice", "bob", "alice")); !reflect.DeepEqual(got, []bool{true, false, true}) {
		t.Errorf("execute_all: %v", got)
	}
	if got := decisions(batch("deny_on_first_deny", "alice", "bob", "alice")); !reflect.DeepEqual(got, []bool{true, false}) {
		t.Errorf("deny_on_first_deny stops at the first no: %v", got)
	}
	if got := decisions(batch("permit_on_first_permit", "bob", "alice", "bob")); !reflect.DeepEqual(got, []bool{false, true}) {
		t.Errorf("permit_on_first_permit stops at the first yes: %v", got)
	}
	// One evaluation that cannot be answered is a no with the error; the others are answered.
	mixed := batch("", "alice", "alice")
	mixed["evaluations"].([]any)[0].(map[string]any)["resource"] = map[string]any{"type": "ghost", "id": "1"}
	s, m, _ := httpDo(t, "POST", url, "", mixed)
	evs, _ := m["evaluations"].([]any)
	if s != 200 || len(evs) != 2 || evs[0].(map[string]any)["decision"] != false || errCode(evs[0].(map[string]any)["context"].(map[string]any)) != "POLICY_NOT_FOUND" || evs[1].(map[string]any)["decision"] != true {
		t.Errorf("mixed: %d %v", s, m)
	}
	// Without the evaluations member it is one evaluation.
	one := authzenRequest("alice", "account", "alice", "can_read")
	if s, m, _ := httpDo(t, "POST", url, "", one); s != 200 || m["decision"] != true {
		t.Errorf("one: %d %v", s, m)
	}
	for what, body := range map[string]any{
		"too many":         batch("", "a", "b", "c", "d", "e"),
		"unknown semantic": batch("sometimes", "a"),
		"empty":            batch(""),
		"a bad entry":      map[string]any{"subject": map[string]any{"type": "user", "id": "alice"}, "evaluations": []any{resource("a")}},
	} {
		if s, m, _ := httpDo(t, "POST", url, "", body); s != 400 || errCode(m) != "MALFORMED_REQUEST" {
			t.Errorf("%s: %d %v", what, s, m)
		}
	}
}

// With the flag off the routes do not exist, and the batch route follows
// the batch switch of the interface.
func TestAuthZENIsOffByDefault(t *testing.T) {
	rt, src, _ := start(t)
	src.Set(buildBundle(t, authzenPolicies()...))
	rt.SyncOnce(context.Background())
	for _, path := range []string{authzenEvaluation, authzenEvaluations} {
		if s, m, _ := httpDo(t, "POST", "http://"+rt.Addr(InterfaceHTTP)+path, "", authzenRequest("alice", "account", "alice", "read")); s != 404 || errCode(m) != "NOT_FOUND" {
			t.Errorf("%s with the adapter off: %d %v", path, s, m)
		}
	}
	on, src2, _ := start(t, "PM_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN=true", "PM_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICY=account-access")
	src2.Set(buildBundle(t, authzenPolicies()...))
	on.SyncOnce(context.Background())
	if s, m, _ := httpDo(t, "POST", "http://"+on.Addr(InterfaceHTTP)+authzenEvaluations, "", authzenRequest("alice", "account", "alice", "read")); s != 404 || errCode(m) != "ENDPOINT_DISABLED" {
		t.Errorf("evaluations with batch off: %d %v", s, m)
	}
}

// ADR-034: an advisory policy does not bind, so through the adapter it is
// never a no. What it would have said is in the context.
func TestAuthZENAdvisoryPolicyNeverDenies(t *testing.T) {
	rt, src, _ := start(t, "PM_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN=true", "PM_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICY=new-rules")
	src.Set(buildBundle(t, adapterPolicy(t, "new-rules", "advisory", `    - {id: alice, when: 'input.subject.id == "alice"', then: {outcome: ALLOW}}`)))
	rt.SyncOnce(context.Background())
	url := "http://" + rt.Addr(InterfaceHTTP) + "/access/v1/evaluation"
	for subject, advice := range map[string]bool{"alice": true, "bob": false} {
		s, m, _ := httpDo(t, "POST", url, "", authzenRequest(subject, "account", "alice", "can_read"))
		ctx, _ := m["context"].(map[string]any)
		if s != 200 || m["decision"] != true || ctx["advisory"] != true || ctx["advice"] != advice || ctx["mode"] != "advisory" {
			t.Errorf("%s: %d %v", subject, s, m)
		}
	}
}
