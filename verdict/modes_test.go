package verdict

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/core"
)

// exactRecords waits until the sink holds n records and returns them.
func exactRecords(t *testing.T, sink *MemorySink, n int) []Record {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for len(sink.Records()) < n && time.Now().Before(until) {
		time.Sleep(5 * time.Millisecond)
	}
	recs := sink.Records()
	if len(recs) != n {
		t.Fatalf("%d decision records, want %d: %+v", len(recs), n, recs)
	}
	return recs
}

// FR-4.9, ADR-023: a version in shadow mode is evaluated on every request,
// what it said is in the decision log next to what the caller received,
// and the caller's answer does not change. The same through HTTP, gRPC and
// a batch.
func TestShadowVersionIsLoggedAndGivesNoVerdict(t *testing.T) {
	rt, src, sink := start(t, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true", "PM_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH=true", "PM_VERDICT_INTERFACES_GRPC_ENDPOINTS_BATCH=true")
	enforcing := examplePolicy(t, "guardrail-agent-tool.yaml", 1)
	// The candidate allows external email: the first rule is gone.
	candidate := examplePolicy(t, "guardrail-agent-tool.yaml", 2)
	candidate["mode"] = core.ModeShadow
	body := candidate["body"].(map[string]any)
	body["rules"] = body["rules"].([]any)[1:]
	src.Set(buildBundle(t, enforcing, candidate))
	if r, err := rt.SyncOnce(context.Background()); r != "updated" {
		t.Fatal(r, err)
	}
	h := &httpTarget{t: t, rt: rt, src: src}
	g := &grpcTarget{httpTarget: *h, client: dial(t, rt)}
	external := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}}
	search := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}}

	answers := map[string]map[string]any{}
	answers["http"], _, _ = h.Decide(external)
	answers["grpc"], _, _ = g.Decide(external)
	answers["http batch"], _, _ = (&httpBatchTarget{*h}).Decide(external)
	answers["grpc batch"], _, _ = (&grpcBatchTarget{*g}).Decide(external)
	for via, out := range answers {
		trace, _ := out["trace"].(map[string]any)
		if out["outcome"] != "DENY" || trace == nil || trace["mode"] != core.ModeEnforce || toInt(trace["version"]) != 1 {
			t.Errorf("%s: the enforcing version must answer, got %v", via, out)
		}
	}
	if out, _, _ := h.Decide(search); out["outcome"] != "ALLOW" {
		t.Errorf("search: %v", out)
	}

	recs := exactRecords(t, sink, 10) // five requests, each with its answer and its shadow
	var answered, shadows, differing int
	interfaces := map[string]int{}
	for _, r := range recs {
		if !r.Shadow {
			answered++
			if r.Version != 1 || r.Answered != nil {
				t.Errorf("the record of an answer: %+v", r)
			}
			continue
		}
		shadows++
		interfaces[r.Interface]++
		if r.Version != 2 || r.Output.Trace.Mode != core.ModeShadow || r.Answered == nil || r.Answered.Version != 1 || r.Input["tool"] == nil {
			t.Errorf("the record of a shadow evaluation: %+v", r)
			continue
		}
		if r.Input["tool"] == "send_email" {
			differing++
			if r.Output.Outcome != "ALLOW" || r.Answered.Outcome != "DENY" || !r.Answered.Differs {
				t.Errorf("the shadow version allows what the enforcing version denies: %+v answered %+v", r.Output, r.Answered)
			}
		} else if r.Output.Outcome != "ALLOW" || r.Answered.Differs {
			t.Errorf("both versions allow a search: %+v answered %+v", r.Output, r.Answered)
		}
	}
	if answered != 5 || shadows != 5 || differing != 4 || interfaces["http"] != 3 || interfaces["grpc"] != 2 {
		t.Errorf("answers %d, shadow records %d (differing %d), by interface %v", answered, shadows, differing, interfaces)
	}
	_, metrics := mgmtRaw(t, rt, "/metrics")
	for _, line := range []string{
		`verdict_shadow_decisions_total{policy="agent-tool-guardrail",result="differs"} 4`,
		`verdict_shadow_decisions_total{policy="agent-tool-guardrail",result="same"} 1`,
	} {
		if !strings.Contains(metrics, line) {
			t.Errorf("metrics lack %s", line)
		}
	}
}

// A policy whose only version is in shadow mode: the caller is told that
// it gives no verdict, and the log holds what it would have said. Also on
// the second built-in engine.
func TestShadowOnlyPolicy(t *testing.T) {
	rt, src, sink := start(t, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true")
	scripted := map[string]any{
		"id": "scripted-candidate", "version": 1, "scope": map[string]any{"kind": "test"}, "inputSchema": map[string]any{"type": "object"},
		"language":    "scripted@1",
		"outcomeType": map[string]any{"kind": "enum", "values": []any{"ALLOW", "DENY"}, "closed": "DENY", "open": "ALLOW"},
		"body":        map[string]any{"kind": "rule", "id": "r1", "when": "conditions.r1", "then": map[string]any{"outcome": "DENY"}},
		"default":     map[string]any{"outcome": "ALLOW"}, "onIndeterminate": "fail-closed", "mode": core.ModeShadow,
	}
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-shadow.yaml", 1), scripted))
	if r, err := rt.SyncOnce(context.Background()); r != "updated" {
		t.Fatal(r, err)
	}
	h := &httpTarget{t: t, rt: rt, src: src}
	g := &grpcTarget{httpTarget: *h, client: dial(t, rt)}
	requests := []map[string]any{
		{"policy": "external-email-candidate", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}},
		{"policy": "scripted-candidate", "input": map[string]any{"conditions": map[string]any{"r1": true}}},
	}
	for _, req := range requests {
		for via, target := range map[string]interface {
			Decide(any) (map[string]any, string, error)
		}{"http": h, "grpc": g} {
			out, code, err := target.Decide(req)
			if err != nil || code != "" {
				t.Fatalf("%s: %s %v", via, code, err)
			}
			trace := out["trace"].(map[string]any)
			if out["status"] != "NOT_APPLICABLE" || out["outcome"] != nil || trace["mode"] != core.ModeShadow || !strings.Contains(out["reason"].(string), "shadow mode") {
				t.Errorf("%s %s: a shadow policy gives no verdict, got %v", via, req["policy"], out)
			}
			if evaluated, _ := trace["evaluated"].([]any); len(evaluated) != 0 {
				t.Errorf("%s %s: the answer must not show what the policy evaluated: %v", via, req["policy"], evaluated)
			}
		}
	}
	recs := exactRecords(t, sink, 4) // one per request: the placeholder is not a decision
	for _, r := range recs {
		if !r.Shadow || r.Answered != nil || r.Output.Outcome != "DENY" || len(r.Output.Trace.Evaluated) == 0 {
			t.Errorf("the log holds what the shadow policy said: %+v", r)
		}
	}
	_, metrics := mgmtRaw(t, rt, "/metrics")
	if line := `verdict_shadow_decisions_total{policy="scripted-candidate",result="no-verdict"} 2`; !strings.Contains(metrics, line) {
		t.Errorf("metrics lack %s", line)
	}
}

// An advisory policy answers in full; the trace tells the caller that the
// answer is not binding. It is logged as the decision it is.
func TestAdvisoryPolicyAnswersAndIsMarked(t *testing.T) {
	rt, src, sink := start(t, "PM_VERDICT_INTERFACES_GRPC_ENABLED=true")
	advisory := examplePolicy(t, "guardrail-agent-tool.yaml", 1)
	advisory["mode"] = core.ModeAdvisory
	src.Set(buildBundle(t, advisory))
	if r, err := rt.SyncOnce(context.Background()); r != "updated" {
		t.Fatal(r, err)
	}
	h := &httpTarget{t: t, rt: rt, src: src}
	req := map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}}
	out, _, _ := h.Decide(req)
	if out["outcome"] != "DENY" || out["trace"].(map[string]any)["mode"] != core.ModeAdvisory {
		t.Errorf("http: %v", out)
	}
	typedReq, err := typed(req)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := dial(t, rt).Decide(context.Background(), typedReq)
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetTrace().GetMode() != core.ModeAdvisory {
		t.Errorf("grpc: mode %v", resp.GetTrace().GetMode())

	}
	for _, r := range exactRecords(t, sink, 2) {
		if r.Shadow || r.Output.Trace.Mode != core.ModeAdvisory || r.Output.Outcome != "DENY" {
			t.Errorf("record: %+v", r)
		}
	}
}

func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return -1
}
