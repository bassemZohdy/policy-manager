package verdict

import (
	"context"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core/bundle"
)

// A bundle that needs an evaluator this Verdict does not have is refused,
// and the bundle in use stays in use (FR-1.11): deciding without the
// evaluator would be INDETERMINATE on every request, which the Verdict can
// know before it switches.
func TestBundleWithAnUnknownEvaluatorIsRefused(t *testing.T) {
	rt, src, _ := start(t)
	good := buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 1))
	src.Set(good)
	if r, err := rt.SyncOnce(context.Background()); r != "updated" || err != nil {
		t.Fatalf("sync: %s %v", r, err)
	}

	// The example names "risk-engine", which the test runtime does not register.
	src.Set(buildBundle(t, examplePolicy(t, "guardrail-agent-tool.yaml", 2), examplePolicy(t, "guardrail-with-evaluator.yaml", 1)))
	r, err := rt.SyncOnce(context.Background())
	if err == nil || !strings.Contains(err.Error(), "risk-engine") {
		t.Fatalf("the bundle must be refused with the missing evaluator named: %s %v", r, err)
	}
	if got := rt.svc.Bundle().Hash; got != bundle.Hash(good) {
		t.Errorf("the bundle in use changed to %s", got)
	}
	if s, b := mgmt(t, rt, "/readyz"); s != 200 || b["bundle"] != bundle.Hash(good) {
		t.Errorf("still ready with the earlier bundle: %d %v", s, b)
	}
}
