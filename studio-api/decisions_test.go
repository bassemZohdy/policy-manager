package studio

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
)

// decisionRecord is a record as Verdict ships it. The test clock of a
// Studio starts at 10:00:00 on 2026-12-11.
func decisionRecord(id, at, policy string, version int, status string, outcome any, more map[string]any) map[string]any {
	output := map[string]any{"status": status, "obligations": []any{}, "trace": map[string]any{
		"policy": policy, "version": version, "bundle": "sha256:" + strings.Repeat("ab", 32), "mode": "enforce",
		"defaultApplied": false, "onIndeterminateApplied": false, "evaluated": []any{map[string]any{"rule": "r1", "status": status}},
	}}
	if outcome != nil {
		output["outcome"] = outcome
	}
	r := map[string]any{"id": id, "time": at, "interface": "http", "caller": "checkout", "policy": policy, "version": version,
		"bundle": "sha256:" + strings.Repeat("ab", 32), "input": map[string]any{"amount": 12}, "output": output, "latencyMicros": 80}
	for k, v := range more {
		r[k] = v
	}
	return r
}

func decisionIDs(m map[string]any) string {
	ids := []string{}
	for _, d := range m["decisions"].([]any) {
		ids = append(ids, d.(map[string]any)["id"].(string))
	}
	return strings.Join(ids, " ")
}

// FR-5.4, FR-2.16, ADR-026: Studio takes decision records from runtimes,
// lists them by policy, outcome and time, shows one with its trace, and
// removes those older than the retention.
func TestDecisionStore(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store, "PM_STUDIO_DECISIONS_ENABLED=true", "PM_STUDIO_DECISIONS_RETENTION=1h", "PM_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
		runtime := client{t: t, h: c.h, token: bundleKey}
		shadow := decisionRecord("a-3", "2026-12-11T09:50:00.5Z", "fees", 2, "NOT_APPLICABLE", nil, map[string]any{
			"shadow": true, "answered": map[string]any{"version": 1, "status": "FIRED", "outcome": "DENY", "differs": true}})
		shadow["output"].(map[string]any)["trace"].(map[string]any)["mode"] = "shadow"
		batch := map[string]any{"records": []any{
			decisionRecord("a-1", "2026-12-11T09:30:00Z", "fees", 1, "FIRED", "ALLOW", nil),
			decisionRecord("a-2", "2026-12-11T09:50:00.5Z", "fees", 1, "FIRED", "DENY", nil),
			shadow,
			decisionRecord("a-4", "2026-12-11T09:55:00Z", "limits", 1, "FIRED", map[string]any{"limit": 5, "currency": "EUR"}, nil),
			decisionRecord("bad id", "2026-12-11T09:55:00Z", "limits", 1, "FIRED", "ALLOW", nil), // not an id
			decisionRecord("a-5", "2026-12-11T08:00:00Z", "limits", 1, "FIRED", "ALLOW", nil),    // older than the retention
			decisionRecord("a-6", "2026-12-11T11:00:00Z", "limits", 1, "FIRED", "ALLOW", nil),    // from the future
			decisionRecord("a-7", "yesterday", "limits", 1, "FIRED", "ALLOW", nil),
			"not a record",
		}}

		// The records come with the key of the bundle endpoint.
		for name, who := range map[string]client{"nobody": {t: t, h: c.h}, "a person": c} {
			if s, m, _, _ := who.do("POST", "/v1/decisions", batch); s != 401 {
				t.Fatalf("records from %s: %d %v", name, s, m)
			}
		}
		s, m, _, raw := runtime.do("POST", "/v1/decisions", batch, "X-Verdict-Instance", "verdict-1")
		if s != 200 || m["stored"] != float64(4) || m["duplicates"] != float64(0) || m["rejected"] != float64(5) {
			t.Fatalf("store: %d %v", s, m)
		}
		conforms(t, "ingest", api+"DecisionIngest", raw)
		// Sending the batch again stores nothing twice.
		if s, m, _, _ := runtime.do("POST", "/v1/decisions", batch); s != 200 || m["stored"] != float64(0) || m["duplicates"] != float64(4) {
			t.Fatalf("store again: %d %v", s, m)
		}
		if s, m, _, _ := runtime.do("POST", "/v1/decisions", map[string]any{"records": make([]any, MaxDecisionBatch+1)}); s != 400 {
			t.Fatalf("an oversized batch: %d %v", s, m)
		}

		// Newest first; two records of the same instant are ordered by id.
		s, m, _, _ = c.do("GET", "/v1/decisions", nil)
		if s != 200 || m["enabled"] != true || m["retentionSeconds"] != float64(3600) || decisionIDs(m) != "a-4 a-3 a-2 a-1" {
			t.Fatalf("list: %d %v", s, m)
		}
		first := m["decisions"].([]any)[0].(map[string]any)
		if first["outcome"] != `{"currency":"EUR","limit":5}` || first["environment"] != "default" || first["runtime"] != "verdict-1" || first["caller"] != "checkout" {
			t.Fatalf("summary: %v", first)
		}
		for query, want := range map[string]string{
			"policy=fees":               "a-3 a-2 a-1",
			"policy=fees&outcome=DENY":  "a-2",
			"outcome=ALLOW":             "a-1",
			"status=NOT_APPLICABLE":     "a-3",
			"shadow=true":               "a-3",
			"shadow=false&policy=fees":  "a-2 a-1",
			"differs=true":              "a-3",
			"from=2026-12-11T09:50:00Z": "a-4 a-3 a-2",
			"to=2026-12-11T09:50:00Z":   "a-1",
			"from=2026-12-11T09:40:00Z&to=2026-12-11T09:52:00Z&policy=fees": "a-3 a-2",
			"limit=2":            "a-4 a-3",
			"limit=2&before=a-3": "a-2 a-1",
			"before=a-1":         "",
			"environment=prod":   "",
			"outcome=%7B%22currency%22%3A%22EUR%22%2C%22limit%22%3A5%7D": "a-4",
		} {
			if s, m, _, raw := c.do("GET", "/v1/decisions?"+query, nil); s != 200 || decisionIDs(m) != want {
				t.Errorf("?%s: %d %q, want %q", query, s, decisionIDs(m), want)
			} else if query == "policy=fees" {
				for _, d := range m["decisions"].([]any) {
					if _, has := d.(map[string]any)["record"]; has {
						t.Errorf("the list must not carry the records: %s", raw)
					}
				}
			}
		}
		for _, query := range []string{"policy=Not+An+Id", "shadow=maybe", "differs=1", "from=yesterday", "limit=0", "limit=501", "before=%20"} {
			if s, m, _, _ := c.do("GET", "/v1/decisions?"+query, nil); s != 400 {
				t.Errorf("?%s: %d %v", query, s, m)
			}
		}

		// One decision, with its input and trace.
		s, m, _, raw = c.do("GET", "/v1/decisions/a-3", nil)
		if s != 200 || m["shadow"] != true || m["differs"] != true || m["mode"] != "shadow" {
			t.Fatalf("one decision: %d %v", s, m)
		}
		conforms(t, "decision", api+"StoredDecision", raw)
		record := m["record"].(map[string]any)
		trace := record["output"].(map[string]any)["trace"].(map[string]any)
		if fmt.Sprint(record["input"]) != "map[amount:12]" || len(trace["evaluated"].([]any)) != 1 || record["answered"].(map[string]any)["outcome"] != "DENY" {
			t.Fatalf("the record must be kept as sent: %v", record)
		}
		if s, m, _, _ := c.do("GET", "/v1/decisions/a-99", nil); s != 404 || code(m) != CodeNotFound {
			t.Fatalf("an unknown decision: %d %v", s, m)
		}

		// Retention: 55 minutes later, the records from before 09:55 are gone.
		svc := rt.Service()
		svc.Now = func() time.Time { return time.Date(2026, 12, 11, 10, 52, 0, 0, time.UTC) }
		if n, err := svc.PurgeDecisions(context.Background()); err != nil || n != 3 {
			t.Fatalf("purge: %d %v", n, err)
		}
		if _, m, _, _ := c.do("GET", "/v1/decisions", nil); decisionIDs(m) != "a-4" {
			t.Fatalf("after the purge: %q", decisionIDs(m))
		}
		if n, err := svc.PurgeDecisions(context.Background()); err != nil || n != 0 {
			t.Fatalf("a second purge: %d %v", n, err)
		}
	})
}

// A running Studio removes old records by itself.
func TestDecisionRetentionRuns(t *testing.T) {
	rt, c := newStudio(t, NewMemoryStore(), "PM_STUDIO_DECISIONS_ENABLED=true", "PM_STUDIO_DECISIONS_RETENTION=1m", "PM_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
	if purgeInterval(time.Minute) != 6*time.Second || purgeInterval(time.Second) != time.Second || purgeInterval(30*24*time.Hour) != 10*time.Minute {
		t.Fatalf("purge intervals: %v %v %v", purgeInterval(time.Minute), purgeInterval(time.Second), purgeInterval(30*24*time.Hour))
	}
	runtime := client{t: t, h: c.h, token: bundleKey}
	if s, m, _, _ := runtime.do("POST", "/v1/decisions", map[string]any{"records": []any{decisionRecord("b-1", "2026-12-11T09:59:30Z", "fees", 1, "FIRED", "ALLOW", nil)}}); s != 200 || m["stored"] != float64(1) {
		t.Fatalf("store: %d %v", s, m)
	}
	// The clock of the test moves a second with every reading; from here
	// on the record is older than a minute.
	rt.Service().Now = func() time.Time { return time.Date(2026, 12, 11, 10, 5, 0, 0, time.UTC) }
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	until := time.Now().Add(3 * time.Second)
	for time.Now().Before(until) {
		if _, m, _, _ := c.do("GET", "/v1/decisions", nil); decisionIDs(m) == "" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the record older than the retention was not removed")
}

// The decision store is off unless asked for.
func TestDecisionStoreIsOffByDefault(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "PM_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
	runtime := client{t: t, h: c.h, token: bundleKey}
	if s, m, _, _ := runtime.do("POST", "/v1/decisions", map[string]any{"records": []any{}}); s != 404 || code(m) != CodeDisabled {
		t.Fatalf("store while off: %d %v", s, m)
	}
	if s, m, _, _ := c.do("GET", "/v1/decisions", nil); s != 200 || m["enabled"] != false || decisionIDs(m) != "" {
		t.Fatalf("list while off: %d %v", s, m)
	}
	if s, _, _, _ := c.do("GET", "/v1/decisions/a-1", nil); s != 404 {
		t.Fatalf("one decision while off: %d", s)
	}
}

// Decisions hold request inputs: they need the permission of the audit
// log, and a role limited to a namespace reads those of its policies.
func TestDecisionsNeedTheAuditPermission(t *testing.T) {
	iss := authntest.New(oidcAudience)
	defer iss.Close()
	_, c := newStudio(t, NewMemoryStore(), "PM_STUDIO_AUTH_MODE=oidc", "PM_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "PM_STUDIO_AUTH_OIDC_AUDIENCE="+oidcAudience,
		withNamespaces(t), "PM_STUDIO_DECISIONS_ENABLED=true", "PM_STUDIO_INTERFACES_BUNDLES_API_KEY="+bundleKey)
	c.token = ""
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	doc["id"], doc["namespace"] = "sec-rule", "security"
	if s, m, _, _ := c.as(iss, "ada", "admin").do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
		t.Fatalf("create: %d %v", s, m)
	}
	runtime := client{t: t, h: c.h, token: bundleKey}
	if s, m, _, _ := runtime.do("POST", "/v1/decisions", map[string]any{"records": []any{
		decisionRecord("c-1", "2026-12-11T09:59:00Z", "sec-rule", 1, "FIRED", "DENY", nil),
		decisionRecord("c-2", "2026-12-11T09:59:00Z", "other-rule", 1, "FIRED", "DENY", nil),
	}}); s != 200 || m["stored"] != float64(2) {
		t.Fatalf("store: %d %v", s, m)
	}
	viewer, reviewer, secReviewer := c.as(iss, "vic", "viewer"), c.as(iss, "rae", "reviewer"), c.as(iss, "sid", "reviewer@security")
	for name, tc := range map[string]struct {
		who  client
		path string
		want int
	}{
		"a viewer lists":                         {viewer, "/v1/decisions", 403},
		"a viewer reads one":                     {viewer, "/v1/decisions/c-1", 403},
		"a reviewer lists":                       {reviewer, "/v1/decisions", 200},
		"a reviewer reads one":                   {reviewer, "/v1/decisions/c-2", 200},
		"limited to a namespace, everything":     {secReviewer, "/v1/decisions", 403},
		"limited to a namespace, its policy":     {secReviewer, "/v1/decisions?policy=sec-rule", 200},
		"limited to a namespace, another policy": {secReviewer, "/v1/decisions?policy=other-rule", 403},
		"limited to a namespace, its record":     {secReviewer, "/v1/decisions/c-1", 200},
		"limited to a namespace, another record": {secReviewer, "/v1/decisions/c-2", 403},
	} {
		if s, m, _, _ := tc.who.do("GET", tc.path, nil); s != tc.want {
			t.Errorf("%s: %d, want %d: %v", name, s, tc.want, m)
		}
	}
}
