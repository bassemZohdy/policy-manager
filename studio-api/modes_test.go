package studio

import (
	"fmt"
	"testing"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/registry"
)

// publishMode publishes the next version of a policy in the given mode.
func publishMode(t *testing.T, c client, id, mode string) {
	t.Helper()
	_, m, _, _ := c.do("GET", "/v1/policies/"+id+"/draft", nil)
	doc := m["document"].(map[string]any)
	doc["mode"] = mode
	if s, m, _, _ := c.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": doc}); s != 200 {
		t.Fatalf("save: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil); s != 201 {
		t.Fatalf("publish: %d %v", s, m)
	}
}

// answering loads the bundle of an environment and returns the version
// that answers for a policy, its mode, and the versions evaluated next to
// it in shadow mode.
func answering(t *testing.T, c client, environment, id string) (version int, mode string, shadows []int) {
	t.Helper()
	s, _, _, raw := c.do("GET", "/v1/bundles/latest?environment="+environment, nil)
	if s != 200 {
		t.Fatalf("bundle of %s: %d", environment, s)
	}
	reg, err := registry.Default()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := bundle.Load(raw, reg, bundle.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	p, found := loaded.Policy(id, 0)
	if !found || p == nil {
		t.Fatalf("%s is not in the bundle of %s", id, environment)
	}
	for _, sp := range loaded.Shadows(id) {
		shadows = append(shadows, sp.Version)
	}
	return p.Version, p.Mode, shadows
}

// FR-4.9, ADR-023: publishing a version in shadow mode leaves the version
// that enforces in place, in every environment the shadow version reaches;
// publishing it as enforce afterwards is the switch, and the audit log
// shows both.
func TestShadowVersionIsDeployedNextToTheEnforcingOne(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,prod")
		id := publishExample(t, c, "guardrail-agent-tool.yaml") // 1, enforce
		promote := func(version int) {
			t.Helper()
			if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": version, "environment": "prod"}); s != 200 {
				t.Fatalf("promote %d: %d %v", version, s, m)
			}
		}
		promote(1)
		state := func(environment string) string {
			v, mode, shadows := answering(t, c, environment, id)
			return fmt.Sprintf("%d %s %v", v, mode, shadows)
		}

		publishMode(t, c, id, core.ModeShadow) // 2
		if got := state("dev"); got != "1 enforce [2]" {
			t.Fatalf("dev after a shadow publish: %s", got)
		}
		if got := state("prod"); got != "1 enforce []" {
			t.Errorf("prod before the promotion: %s", got)
		}
		publishMode(t, c, id, core.ModeShadow) // 3: a second try replaces the first
		if got := state("dev"); got != "1 enforce [3]" {
			t.Errorf("dev after a second shadow publish: %s", got)
		}
		promote(3)
		if got := state("prod"); got != "1 enforce [3]" {
			t.Errorf("prod after promoting the shadow version: %s", got)
		}
		publishMode(t, c, id, core.ModeEnforce) // 4: the switch
		if got := state("dev"); got != "4 enforce []" {
			t.Errorf("dev after the switch: %s", got)
		}
		if got := state("prod"); got != "1 enforce [3]" {
			t.Errorf("prod is not touched by a publish: %s", got)
		}
		// Going back to the shadow version in dev keeps the newest
		// enforcing version answering, although its number is higher.
		if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 3, "environment": "dev"}); s != 200 {
			t.Fatalf("back to 3 in dev: %d %v", s, m)
		}
		if got := state("dev"); got != "4 enforce [3]" {
			t.Errorf("dev after redeploying the shadow version: %s", got)
		}
		publishMode(t, c, id, core.ModeAdvisory) // 5
		if got := state("dev"); got != "5 advisory []" {
			t.Errorf("dev after an advisory publish: %s", got)
		}

		_, m, _, _ := c.do("GET", "/v1/audit?policy="+id, nil)
		modes := map[string]string{}
		for _, e := range m["entries"].([]any) {
			e := e.(map[string]any)
			d, _ := e["details"].(map[string]any)
			if e["action"] == ActionPublish || e["action"] == ActionPromote {
				modes[fmt.Sprintf("%s %v %v", e["action"], d["version"], d["environment"])] = fmt.Sprint(d["mode"])
			}
		}
		for entry, mode := range map[string]string{
			ActionPublish + " 1 dev": "enforce", ActionPublish + " 2 dev": "shadow", ActionPromote + " 3 prod": "shadow",
			ActionPublish + " 4 dev": "enforce", ActionPublish + " 5 dev": "advisory",
		} {
			if modes[entry] != mode {
				t.Errorf("audit entry %q: mode %q, want %q (all: %v)", entry, modes[entry], mode, modes)
			}
		}
	})
}

// A policy that is first published in shadow mode has nothing to answer
// for it yet: its bundle holds the shadow version alone.
func TestPolicyFirstPublishedInShadowMode(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	id := publishExample(t, c, "guardrail-shadow.yaml")
	if v, mode, shadows := answering(t, c, "default", id); v != 1 || mode != core.ModeShadow || len(shadows) != 0 {
		t.Errorf("got %d %s %v", v, mode, shadows)
	}
}
