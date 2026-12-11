package studio

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
)

// traced is a decision record with the given trace nodes, written
// "rule:STATUS", and the rules the runtime says decided.
func traced(id, at, policy string, version int, status string, outcome any, decidedBy []string, nodes ...string) map[string]any {
	r := decisionRecord(id, at, policy, version, status, outcome, nil)
	evaluated := []any{}
	for _, n := range nodes {
		rule, st, _ := strings.Cut(n, ":")
		evaluated = append(evaluated, map[string]any{"rule": rule, "status": st})
	}
	r["output"].(map[string]any)["trace"].(map[string]any)["evaluated"] = evaluated
	if decidedBy != nil {
		r["decidedBy"] = decidedBy
	}
	return r
}

// FR-5.6, ADR-040: from the stored decisions of a period Studio says how
// often each rule of a policy decided and which never did, where shadow
// versions disagreed, and what people overrode. It takes the record of an
// override, and none of it changes a policy.
func TestFeedbackAnalytics(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "PM_STUDIO_DECISIONS_ENABLED=true", "PM_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
		runtime := client{t: t, h: c.h, token: bundleKey}
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		id := doc["id"].(string)
		if s, m, _, _ := c.do("GET", "/v1/policies/"+id+"/analytics", nil); s != 404 {
			t.Fatalf("a policy that does not exist: %d %v", s, m)
		}
		publish := func(method, path string, body map[string]any) {
			t.Helper()
			if s, m, _, _ := c.do(method, path, body); s != 200 && s != 201 {
				t.Fatalf("save: %d %v", s, m)
			}
			if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil); s != 201 {
				t.Fatalf("publish: %d %v", s, m)
			}
		}
		publish("POST", "/v1/policies", map[string]any{"document": doc})
		// Version 2 has a third rule.
		rules := doc["body"].(map[string]any)["rules"].([]any)
		doc["body"].(map[string]any)["rules"] = append(rules, map[string]any{"id": "block-wire", "when": `input.tool == "wire"`, "then": map[string]any{"outcome": "DENY"}})
		publish("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": doc})

		const email, transfer, wire = "block-external-email", "redact-large-transfers", "block-wire"
		byDefault := traced("d-4", "2026-12-11T09:40:00Z", id, 2, "FIRED", "ALLOW", nil, email+":NOT_APPLICABLE", transfer+":NOT_APPLICABLE", wire+":NOT_APPLICABLE")
		byDefault["output"].(map[string]any)["trace"].(map[string]any)["defaultApplied"] = true
		failed := traced("d-7", "2026-12-11T09:47:00Z", id, 2, "FIRED", "DENY", nil, email+":INDETERMINATE")
		failed["output"].(map[string]any)["trace"].(map[string]any)["onIndeterminateApplied"] = true
		shadowOf := func(n int, at, status string, outcome any, differs bool) map[string]any {
			r := traced(fmt.Sprintf("s-%d", n), at, id, 3, status, outcome, nil, email+":NOT_APPLICABLE")
			r["shadow"], r["answered"] = true, map[string]any{"version": 2, "status": "FIRED", "outcome": "DENY", "differs": differs}
			return r
		}
		batch := []any{
			traced("d-1", "2026-12-11T09:10:00Z", id, 1, "FIRED", "DENY", []string{email}, email+":FIRED"),
			traced("d-2", "2026-12-11T09:20:00Z", id, 1, "FIRED", "DENY", []string{email}, email+":FIRED"),
			traced("d-3", "2026-12-11T09:30:00Z", id, 2, "FIRED", "MODIFY", []string{transfer}, email+":NOT_APPLICABLE", transfer+":FIRED", wire+":NOT_APPLICABLE"),
			byDefault,
			// Records of a runtime that does not say which rule decided:
			// one fired rule is the one, several are not attributed.
			traced("d-5", "2026-12-11T09:45:00Z", id, 2, "FIRED", "MODIFY", nil, email+":NOT_APPLICABLE", transfer+":FIRED", wire+":NOT_APPLICABLE"),
			traced("d-6", "2026-12-11T09:46:00Z", id, 2, "FIRED", "MODIFY", nil, transfer+":FIRED", "a-rule-of-long-ago:FIRED"),
			failed,
			// The transfer rule fired and the wire rule gave the answer.
			traced("d-8", "2026-12-11T09:48:00Z", id, 2, "FIRED", "DENY", []string{wire}, email+":NOT_APPLICABLE", transfer+":FIRED", wire+":FIRED"),
			traced("d-9", "2026-12-11T09:49:00Z", id, 2, "NOT_APPLICABLE", nil, nil, email+":NOT_APPLICABLE"),
			shadowOf(1, "2026-12-11T09:50:00Z", "FIRED", "ALLOW", true),
			shadowOf(2, "2026-12-11T09:51:00Z", "FIRED", "ALLOW", true),
			shadowOf(3, "2026-12-11T09:52:00Z", "NOT_APPLICABLE", nil, true),
			shadowOf(4, "2026-12-11T09:53:00Z", "FIRED", "DENY", false),
			traced("x-1", "2026-12-11T09:54:00Z", "another-policy", 1, "FIRED", "DENY", []string{"r"}, "r:FIRED"),
		}
		if s, m, _, _ := runtime.do("POST", "/v1/decisions", map[string]any{"records": batch}); s != 200 || m["stored"] != float64(len(batch)) {
			t.Fatalf("store: %d %v", s, m)
		}
		before := registryState(t, c, id)

		// A person overrode two decisions.
		for name, tc := range map[string]struct {
			decision string
			body     map[string]any
			want     int
		}{
			"no reason":           {"d-1", map[string]any{"outcome": "ALLOW"}, 400},
			"an unknown decision": {"d-100", map[string]any{"reason": "x"}, 404},
			"a shadow record":     {"s-1", map[string]any{"reason": "x"}, 409},
			"an unknown field":    {"d-1", map[string]any{"reason": "x", "policy": "other"}, 400},
		} {
			if s, m, _, _ := c.do("PUT", "/v1/decisions/"+tc.decision+"/override", tc.body); s != tc.want {
				t.Errorf("override with %s: %d, want %d: %v", name, s, tc.want, m)
			}
		}
		s, m, _, raw := c.do("PUT", "/v1/decisions/d-1/override", map[string]any{"outcome": "ALLOW", "reason": " The partner is under contract ", "person": "dana@example.org"})
		if s != 200 || m["policy"] != id || m["version"] != float64(1) || m["reason"] != "The partner is under contract" || m["outcome"] != "ALLOW" || m["person"] != "dana@example.org" ||
			!reflect.DeepEqual(m["decidedBy"], []any{email}) || m["recorded"].(map[string]any)["outcome"] != "DENY" || m["actor"] == "" {
			t.Fatalf("override: %d %v", s, m)
		}
		conforms(t, "override", api+"Override", raw)
		// Recording it again replaces it.
		if s, m, _, _ := c.do("PUT", "/v1/decisions/d-1/override", map[string]any{"outcome": "ALLOW", "reason": "The partner is under contract"}); s != 200 || m["person"] != nil {
			t.Fatalf("override again: %d %v", s, m)
		}
		if s, m, _, _ := c.do("PUT", "/v1/decisions/d-8/override", map[string]any{"reason": "Approved by phone"}); s != 200 {
			t.Fatalf("second override: %d %v", s, m)
		}
		if s, m, _, _ := c.do("PUT", "/v1/decisions/d-3/override", map[string]any{"reason": "A mistake"}); s != 200 {
			t.Fatalf("third override: %d %v", s, m)
		}
		if s, m, _, _ := c.do("DELETE", "/v1/decisions/d-3/override", nil); s != 204 {
			t.Fatalf("take back: %d %v", s, m)
		}
		if s, m, _, _ := c.do("DELETE", "/v1/decisions/d-3/override", nil); s != 404 {
			t.Fatalf("take back twice: %d %v", s, m)
		}
		s, m, _, raw = c.do("GET", "/v1/decisions/d-1", nil)
		if s != 200 || m["override"].(map[string]any)["reason"] != "The partner is under contract" {
			t.Fatalf("a decision with its override: %d %v", s, m)
		}
		conforms(t, "decision", api+"StoredDecision", raw)
		if s, m, _, _ := c.do("GET", "/v1/decisions/d-3", nil); s != 200 || m["override"] != nil {
			t.Fatalf("a decision without: %d %v", s, m)
		}

		s, m, _, raw = c.do("GET", "/v1/policies/"+id+"/analytics", nil)
		if s != 200 {
			t.Fatalf("analytics: %d %v", s, m)
		}
		conforms(t, "analytics", api+"Analytics", raw)
		for key, want := range map[string]any{
			"rulesOf": 2.0, "decisions": 9.0, "truncated": false, "byRules": 6.0, "byDefault": 1.0, "byOnIndeterminate": 1.0, "unanswered": 1.0, "unattributed": 1.0,
			"oldest": "2026-12-11T09:10:00Z", "newest": "2026-12-11T09:49:00Z",
			"statuses":     map[string]any{"FIRED": 8.0, "NOT_APPLICABLE": 1.0},
			"versions":     []any{map[string]any{"version": 2.0, "decisions": 7.0}, map[string]any{"version": 1.0, "decisions": 2.0}},
			"neverDecided": []any{},
		} {
			if !reflect.DeepEqual(m[key], want) {
				t.Errorf("%s: %v, want %v", key, m[key], want)
			}
		}
		got := map[string]string{}
		var order []string
		for _, r := range m["rules"].([]any) {
			x := r.(map[string]any)
			order = append(order, x["rule"].(string))
			got[x["rule"].(string)] = fmt.Sprintf("in=%v evaluated=%v fired=%v decided=%v overruled=%v indeterminate=%v overridden=%v",
				x["inVersion"], x["evaluated"], x["fired"], x["decided"], x["overruled"], x["indeterminate"], x["overridden"])
		}
		for rule, want := range map[string]string{
			email:                "in=true evaluated=8 fired=2 decided=2 overruled=0 indeterminate=1 overridden=1",
			transfer:             "in=true evaluated=5 fired=4 decided=2 overruled=1 indeterminate=0 overridden=0",
			wire:                 "in=true evaluated=4 fired=1 decided=1 overruled=0 indeterminate=0 overridden=1",
			"a-rule-of-long-ago": "in=false evaluated=1 fired=1 decided=0 overruled=0 indeterminate=0 overridden=0",
		} {
			if got[rule] != want {
				t.Errorf("%s: %s, want %s", rule, got[rule], want)
			}
		}
		if strings.Join(order, " ") != email+" "+transfer+" "+wire+" a-rule-of-long-ago" {
			t.Errorf("the rules come in the order of the policy: %v", order)
		}
		shadow := m["shadow"].(map[string]any)
		if shadow["decisions"] != 4.0 || shadow["differs"] != 3.0 || !reflect.DeepEqual(shadow["versions"], []any{map[string]any{"version": 3.0, "decisions": 4.0, "differs": 3.0}}) ||
			!reflect.DeepEqual(shadow["transitions"], []any{map[string]any{"from": "DENY", "to": "ALLOW", "count": 2.0}, map[string]any{"from": "DENY", "to": "NOT_APPLICABLE", "count": 1.0}}) {
			t.Errorf("shadow: %v", shadow)
		}
		overrides := m["overrides"].(map[string]any)
		if recent := overrides["recent"].([]any); overrides["count"] != 2.0 || len(recent) != 2 || recent[0].(map[string]any)["decision"] != "d-8" || recent[1].(map[string]any)["decision"] != "d-1" {
			t.Errorf("overrides: %v", overrides)
		}

		// One version, and a period.
		s, m, _, _ = c.do("GET", "/v1/policies/"+id+"/analytics?version=1", nil)
		if s != 200 || m["rulesOf"] != 1.0 || m["decisions"] != 2.0 || !reflect.DeepEqual(m["neverDecided"], []any{transfer}) || len(m["rules"].([]any)) != 2 ||
			m["overrides"].(map[string]any)["count"] != 1.0 || m["shadow"].(map[string]any)["decisions"] != 0.0 {
			t.Errorf("version 1: %d %v", s, m)
		}
		s, m, _, _ = c.do("GET", "/v1/policies/"+id+"/analytics?from=2026-12-11T09:30:00Z&to=2026-12-11T09:46:00Z", nil)
		if s != 200 || m["decisions"] != 3.0 || !reflect.DeepEqual(m["neverDecided"], []any{email, wire}) || m["overrides"].(map[string]any)["count"] != 0.0 || m["from"] != "2026-12-11T09:30:00Z" {
			t.Errorf("a period: %d %v", s, m)
		}
		if s, m, _, _ := c.do("GET", "/v1/policies/"+id+"/analytics?environment=nowhere", nil); s != 200 || m["decisions"] != 0.0 || len(m["neverDecided"].([]any)) != 3 {
			t.Errorf("an environment without decisions: %d %v", s, m)
		}
		for _, query := range []string{"version=0", "version=x", "from=yesterday", "version=9"} {
			want := 400
			if query == "version=9" {
				want = 404
			}
			if s, m, _, _ := c.do("GET", "/v1/policies/"+id+"/analytics?"+query, nil); s != want {
				t.Errorf("?%s: %d, want %d: %v", query, s, want, m)
			}
		}

		// The overrides are in the audit log, and nothing else changed:
		// the policy, its draft, its versions and what is deployed are as
		// they were.
		_, m, _, _ = c.do("GET", "/v1/audit?policy="+id, nil)
		var actions []string
		for _, e := range m["entries"].([]any) {
			actions = append(actions, e.(map[string]any)["action"].(string))
		}
		if got := strings.Join(actions[:5], " "); got != "decision.override.remove decision.override decision.override decision.override decision.override" {
			t.Errorf("audit: %v", actions)
		}
		if after := registryState(t, c, id); after != before {
			t.Errorf("analytics and overrides changed the Registry:\n%s\n%s", before, after)
		}

		// An override goes with its decision.
		if n, err := store.PurgeDecisions(context.Background(), time.Date(2026, 12, 11, 9, 15, 0, 0, time.UTC)); err != nil || n != 1 {
			t.Fatalf("purge: %d %v", n, err)
		}
		left, err := store.Overrides(context.Background(), OverrideFilter{})
		if err != nil || len(left) != 1 || left[0].Decision != "d-8" {
			t.Errorf("overrides after the purge: %v %v", left, err)
		}
	})
}

// registryState is what must not change by itself: the versions of a
// policy, its draft, its tests and the bundle of the environment.
func registryState(t *testing.T, c client, id string) string {
	t.Helper()
	var out []string
	for _, path := range []string{"/v1/policies/" + id, "/v1/policies/" + id + "/versions", "/v1/policies/" + id + "/draft", "/v1/policies/" + id + "/tests", "/v1/environments"} {
		s, _, _, raw := c.do("GET", path, nil)
		out = append(out, fmt.Sprintf("%s %d %s", path, s, raw))
	}
	return strings.Join(out, "\n")
}

func TestAnalyticsNeedTheDecisionStore(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	if s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
		t.Fatalf("create: %d %v", s, m)
	}
	if s, m, _, _ := c.do("GET", "/v1/policies/agent-tool-guardrail/analytics", nil); s != 404 || code(m) != CodeDisabled {
		t.Fatalf("analytics without a store: %d %v", s, m)
	}
	if s, m, _, _ := c.do("PUT", "/v1/decisions/d-1/override", map[string]any{"reason": "x"}); s != 404 {
		t.Fatalf("an override without a store: %d %v", s, m)
	}
}

// Analytics and overrides are about stored decisions, which hold request
// inputs: they need the permission of the audit log, and a role limited
// to a namespace reaches the policies of that namespace.
func TestAnalyticsNeedTheAuditPermission(t *testing.T) {
	iss := authntest.New(oidcAudience)
	defer iss.Close()
	_, c := newStudio(t, NewMemoryStore(), "PM_STUDIO_AUTH_MODE=oidc", "PM_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "PM_STUDIO_AUTH_OIDC_AUDIENCE="+oidcAudience,
		withNamespaces(t), "PM_STUDIO_DECISIONS_ENABLED=true", "PM_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
	c.token = ""
	for id, ns := range map[string]string{"sec-rule": "security", "pay-rule": "pricing"} {
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		doc["id"], doc["namespace"] = id, ns
		if s, m, _, _ := c.as(iss, "ada", "admin").do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}
	}
	runtime := client{t: t, h: c.h, token: bundleKey}
	if s, m, _, _ := runtime.do("POST", "/v1/decisions", map[string]any{"records": []any{
		decisionRecord("c-1", "2026-12-11T09:59:00Z", "sec-rule", 1, "FIRED", "DENY", nil),
		decisionRecord("c-2", "2026-12-11T09:59:00Z", "pay-rule", 1, "FIRED", "DENY", nil),
	}}); s != 200 || m["stored"] != float64(2) {
		t.Fatalf("store: %d %v", s, m)
	}
	viewer, author, reviewer, secReviewer := c.as(iss, "vic", "viewer"), c.as(iss, "art", "author"), c.as(iss, "rae", "reviewer"), c.as(iss, "sid", "reviewer@security")
	override := map[string]any{"reason": "decided by hand"}
	for name, tc := range map[string]struct {
		who    client
		method string
		path   string
		want   int
	}{
		"a viewer reads analytics":                     {viewer, "GET", "/v1/policies/sec-rule/analytics", 403},
		"an author reads analytics":                    {author, "GET", "/v1/policies/sec-rule/analytics", 403},
		"an author records an override":                {author, "PUT", "/v1/decisions/c-1/override", 403},
		"a reviewer reads analytics":                   {reviewer, "GET", "/v1/policies/sec-rule/analytics", 200},
		"a reviewer records an override":               {reviewer, "PUT", "/v1/decisions/c-2/override", 200},
		"limited to a namespace, its policy":           {secReviewer, "GET", "/v1/policies/sec-rule/analytics", 200},
		"limited to a namespace, another policy":       {secReviewer, "GET", "/v1/policies/pay-rule/analytics", 403},
		"limited to a namespace, its decision":         {secReviewer, "PUT", "/v1/decisions/c-1/override", 200},
		"limited to a namespace, another decision":     {secReviewer, "PUT", "/v1/decisions/c-2/override", 403},
		"limited to a namespace, takes another's back": {secReviewer, "DELETE", "/v1/decisions/c-2/override", 403},
	} {
		var body any
		if tc.method == "PUT" {
			body = override
		}
		if s, m, _, _ := tc.who.do(tc.method, tc.path, body); s != tc.want {
			t.Errorf("%s: %d, want %d: %v", name, s, tc.want, m)
		}
	}
	// The record names who recorded it.
	if _, m, _, _ := reviewer.do("GET", "/v1/decisions/c-1", nil); m["override"].(map[string]any)["actor"] != "sid" {
		t.Errorf("the actor of an override: %v", m["override"])
	}
}
