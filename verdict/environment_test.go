package verdict

import (
	"context"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core/bundle"
)

// ADR-020: a Verdict that knows its environment takes no bundle built for
// another one, and keeps the bundle it has.
func TestBundleOfAnotherEnvironmentIsRejected(t *testing.T) {
	rt, src, _ := start(t, "PM_VERDICT_SYNC_ENVIRONMENT=prod")
	build := func(env string, version int) []byte {
		raw, _, err := bundle.Build(env, []map[string]any{examplePolicy(t, "guardrail-agent-tool.yaml", version)})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	src.Set(build("prod", 1))
	if result, err := rt.SyncOnce(context.Background()); result != "updated" || err != nil {
		t.Fatalf("the bundle of prod: %s %v", result, err)
	}
	src.Set(build("dev", 2))
	result, err := rt.SyncOnce(context.Background())
	if result != "rejected" || err == nil || !strings.Contains(err.Error(), `built for environment "dev"`) {
		t.Fatalf("the bundle of dev: %s %v", result, err)
	}
	h := &httpTarget{t: t, rt: rt, src: src}
	out, code, _ := h.Decide(map[string]any{"policy": "agent-tool-guardrail", "input": map[string]any{"tool": "search"}})
	if code != "" || out["trace"].(map[string]any)["version"] != float64(1) {
		t.Errorf("Verdict keeps deciding with the bundle of prod: %v %q", out, code)
	}
	// Without the setting any environment is accepted, as before.
	any, src2, _ := start(t)
	src2.Set(build("dev", 1))
	if result, err := any.SyncOnce(context.Background()); result != "updated" || err != nil {
		t.Errorf("no environment configured: %s %v", result, err)
	}
}
