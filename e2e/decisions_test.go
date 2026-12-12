package e2e

import (
	"context"
	"testing"

	studio "github.com/bassemZohdy/policy-manager/studio-api"
	"github.com/bassemZohdy/policy-manager/verdict"
)

// FR-5.4, FR-2.16, ADR-026, end to end: the decisions of a running
// Verdict reach Studio's decision store, where they are found by policy
// and outcome and one of them shows its input and trace.
func TestDecisionsReachTheStore(t *testing.T) {
	st := startStudio(t, studio.NewMemoryStore(), "PM_STUDIO_DECISIONS_ENABLED=true")
	defer st.Shutdown(context.Background())
	studioURL := "http://" + st.Addr()
	publish(t, studioURL, example(t, "guardrail-agent-tool.yaml"))

	vd := startVerdict(t, studioURL+"/v1/bundles/latest", "PM_VERDICT_DECISION_LOG_SHIP_ENABLED=true", "PM_VERDICT_DECISION_LOG_SHIP_INTERVAL=100ms",
		"PM_VERDICT_SYNC_REPORT_INSTANCE_ID=verdict-e2e")
	eventually(t, "the bundle", func() bool {
		s, _ := call(t, "GET", "http://"+vd.Addr(verdict.InterfaceManagement)+"/readyz", "", nil)
		return s == 200
	})
	decideURL := "http://" + vd.Addr(verdict.InterfaceHTTP) + "/v1/decide"
	for _, domain := range []string{"external.com", "external.com", "example.org"} {
		if s, m := call(t, "POST", decideURL, "", map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "send_email", "recipientDomain": domain}}); s != 200 {
			t.Fatalf("decide: %d %v", s, m)
		}
	}

	var list []any
	eventually(t, "three decisions in the store", func() bool {
		_, m := call(t, "GET", studioURL+"/v1/decisions?policy=agent-tool-guardrail", token, nil)
		list, _ = m["decisions"].([]any)
		return len(list) == 3
	})
	_, m := call(t, "GET", studioURL+"/v1/decisions?outcome=DENY", token, nil)
	denied := m["decisions"].([]any)
	if len(denied) != 2 {
		t.Fatalf("two decisions were DENY, the store finds %d: %v", len(denied), m)
	}
	first := denied[0].(map[string]any)
	if first["runtime"] != "verdict-e2e" || first["environment"] != "default" || first["version"] != float64(1) || first["interface"] != "http" {
		t.Fatalf("summary: %v", first)
	}
	s, one := call(t, "GET", studioURL+"/v1/decisions/"+first["id"].(string), token, nil)
	if s != 200 {
		t.Fatalf("one decision: %d %v", s, one)
	}
	record := one["record"].(map[string]any)
	trace := record["output"].(map[string]any)["trace"].(map[string]any)
	if record["input"].(map[string]any)["recipientDomain"] != "external.com" || len(trace["evaluated"].([]any)) == 0 {
		t.Fatalf("the stored record must hold the input and the trace: %v", record)
	}
}
