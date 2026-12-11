package studio

import (
	"testing"

	"github.com/bassemZohdy/policy-manager/core/bundle"
)

// ADR-022: every bundle of an environment has the next sequence, counted
// per environment, whatever made the bundle: a publish, a promotion, or a
// rollback that is published again.
func TestBundleSequence(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,prod")
		sequence := func(env string) int64 {
			t.Helper()
			b := bundleOf(t, c, env)
			if b.status != 200 {
				t.Fatalf("%s has no bundle: %d", env, b.status)
			}
			n, err := bundle.Sequence(b.raw)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		id := publishExample(t, c, "guardrail-agent-tool.yaml")
		if got := sequence("dev"); got != 1 {
			t.Fatalf("the first bundle of dev: sequence %d", got)
		}
		publishExample(t, c, "authorization-records-access.yaml")
		if got := sequence("dev"); got != 2 {
			t.Errorf("the second bundle of dev: sequence %d", got)
		}
		if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 1, "environment": "prod"}); s != 200 {
			t.Fatalf("promote: %d %v", s, m)
		}
		if dev, prod := sequence("dev"), sequence("prod"); dev != 2 || prod != 1 {
			t.Errorf("each environment counts for itself: dev %d, prod %d", dev, prod)
		}
		// Going back to version 1 is a new version with the old content,
		// so a new bundle: runtimes take it as newer, not as a replay.
		before := bundleOf(t, c, "dev")
		doc := example(t, "guardrail-agent-tool.yaml")
		doc["description"] = "changed"
		if s, m, _, _ := c.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": doc}); s != 200 {
			t.Fatalf("draft: %d %v", s, m)
		}
		if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil); s != 201 {
			t.Fatalf("publish: %d %v", s, m)
		}
		if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/rollback", map[string]any{"version": 1}); s != 200 {
			t.Fatalf("rollback: %d %v", s, m)
		}
		if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil); s != 201 {
			t.Fatalf("publish the rollback: %d %v", s, m)
		}
		if got := sequence("dev"); got != 4 {
			t.Errorf("after a change and a rollback: sequence %d, want 4", got)
		}
		if after := bundleOf(t, c, "dev"); after.hash == before.hash {
			t.Error("a rollback is a new bundle with its own hash")
		}
	})
}
