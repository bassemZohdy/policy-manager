package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/registry"
	"github.com/bassemZohdy/policy-manager/spec"
)

// publishExample creates the example policy and publishes its first
// version. Later versions come from change.
func publishExample(t *testing.T, c client, name string) string {
	t.Helper()
	doc := example(t, name)
	delete(doc, "version")
	s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": doc})
	if s != 201 {
		t.Fatalf("create: %d %v", s, m)
	}
	id := m["id"].(string)
	if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil); s != 201 {
		t.Fatalf("publish: %d %v", s, m)
	}
	return id
}

// change publishes the next version of a policy, with another description.
func change(t *testing.T, c client, id, description string) {
	t.Helper()
	_, m, _, _ := c.do("GET", "/v1/policies/"+id+"/draft", nil)
	doc := m["document"].(map[string]any)
	doc["description"] = description
	if s, m, _, _ := c.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": doc}); s != 200 {
		t.Fatalf("save: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil); s != 201 {
		t.Fatalf("publish: %d %v", s, m)
	}
}

type envBundle struct {
	status   int
	hash     string
	raw      []byte
	versions map[string]int    // policy -> active version
	files    map[string]string // policy -> hash of its file in the bundle
}

func bundleOf(t *testing.T, c client, environment string) envBundle {
	t.Helper()
	path := "/v1/bundles/latest"
	if environment != "" {
		path += "?environment=" + environment
	}
	s, _, h, raw := c.do("GET", path, nil)
	out := envBundle{status: s, hash: h.Get("X-Bundle-Hash"), raw: raw, versions: map[string]int{}, files: map[string]string{}}
	if s != 200 {
		return out
	}
	reg, err := registry.Default()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := bundle.Load(raw, reg, bundle.LoadOptions{})
	if err != nil {
		t.Fatalf("the bundle of %s does not load: %v", environment, err)
	}
	if environment != "" && loaded.Environment != environment {
		t.Errorf("the bundle asked for %s says it is for %q", environment, loaded.Environment)
	}
	for _, e := range loaded.Manifest.Policies {
		out.versions[e.ID] = e.Version
		out.files[e.ID] = e.SHA256
	}
	return out
}

// FR-2.11: a publish reaches the first environment only; a promotion
// moves the stored version, unchanged, to the next one.
func TestEnvironmentsAndPromotion(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,staging,prod")
		id := publishExample(t, c, "guardrail-agent-tool.yaml")
		other := publishExample(t, c, "authorization-records-access.yaml")

		dev1 := bundleOf(t, c, "dev")
		if dev1.status != 200 || dev1.versions[id] != 1 || dev1.versions[other] != 1 {
			t.Fatalf("dev after two publishes: %+v", dev1.versions)
		}
		for _, env := range []string{"staging", "prod"} {
			if b := bundleOf(t, c, env); b.status != 404 {
				t.Errorf("%s must have no bundle before a promotion: %d", env, b.status)
			}
		}
		// Several environments: a runtime has to say which one it is in.
		if s, m, _, _ := c.do("GET", "/v1/bundles/latest", nil); s != 400 || !strings.Contains(fmt.Sprint(m), "dev, staging, prod") {
			t.Errorf("no environment named: %d %v", s, m)
		}
		if s, m, _, _ := c.do("GET", "/v1/bundles/latest?environment=qa", nil); s != 404 {
			t.Errorf("unknown environment: %d %v", s, m)
		}

		promote := func(version int, env string) (int, map[string]any, []byte) {
			s, m, _, raw := c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": version, "environment": env})
			return s, m, raw
		}
		// Promotion follows the order: prod only after staging.
		if s, m, _ := promote(1, "prod"); s != 409 || code(m) != "CONFLICT" || !strings.Contains(fmt.Sprint(m), "never active in staging") {
			t.Fatalf("skipping staging: %d %v", s, m)
		}
		s, m, raw := promote(1, "staging")
		if s != 200 || m["environment"] != "staging" || m["version"] != float64(1) {
			t.Fatalf("promote to staging: %d %v", s, m)
		}
		conforms(t, "promotion", api+"Promotion", raw)
		if s, m, _ := promote(1, "prod"); s != 200 {
			t.Fatalf("promote to prod: %d %v", s, m)
		}
		prod1 := bundleOf(t, c, "prod")
		if prod1.status != 200 || len(prod1.versions) != 1 || prod1.versions[id] != 1 {
			t.Fatalf("prod holds only what was promoted: %+v", prod1.versions)
		}
		// Byte for byte: the policy file in prod's bundle is the one in
		// dev's bundle.
		if prod1.files[id] == "" || prod1.files[id] != dev1.files[id] {
			t.Errorf("the promoted policy file differs: dev %s, prod %s", dev1.files[id], prod1.files[id])
		}
		if prod1.hash == dev1.hash {
			t.Error("each environment has its own bundle")
		}

		// A new version reaches dev and nothing else.
		change(t, c, id, "second version")
		dev2 := bundleOf(t, c, "dev")
		prodStill := bundleOf(t, c, "prod")
		if dev2.versions[id] != 2 || dev2.versions[other] != 1 {
			t.Errorf("dev after the second publish: %+v", dev2.versions)
		}
		if prodStill.hash != prod1.hash || !bytes.Equal(prodStill.raw, prod1.raw) {
			t.Error("a publish must not change the bundle of prod")
		}
		if s, m, _ := promote(2, "prod"); s != 409 {
			t.Errorf("version 2 was not in staging yet: %d %v", s, m)
		}

		// Promoting what is already active changes nothing.
		before := bundleOf(t, c, "staging")
		if s, m, _ := promote(1, "staging"); s != 200 || m["bundle"] != before.hash {
			t.Errorf("repeat promotion: %d %v", s, m)
		}

		// Staging and prod move to version 2; prod can go back to 1 at
		// once, because 1 has been through staging.
		promote(2, "staging")
		if s, m, _ := promote(2, "prod"); s != 200 {
			t.Fatalf("promote 2 to prod: %d %v", s, m)
		}
		prod2 := bundleOf(t, c, "prod")
		if prod2.versions[id] != 2 || prod2.files[id] != dev2.files[id] {
			t.Errorf("prod at version 2: %+v", prod2.versions)
		}
		if s, m, _ := promote(1, "prod"); s != 200 {
			t.Fatalf("back to version 1 in prod: %d %v", s, m)
		}
		if b := bundleOf(t, c, "prod"); b.versions[id] != 1 || b.files[id] != dev1.files[id] {
			t.Errorf("prod back at version 1: %+v", b.versions)
		}
		// The first environment takes any published version.
		if s, m, _ := promote(1, "dev"); s != 200 {
			t.Fatalf("dev back to version 1: %d %v", s, m)
		}
		// A later publish of another policy keeps that choice.
		change(t, c, other, "changed")
		if b := bundleOf(t, c, "dev"); b.versions[id] != 1 || b.versions[other] != 2 {
			t.Errorf("dev keeps the version chosen for it: %+v", b.versions)
		}

		for name, c2 := range map[string]struct {
			id     string
			body   any
			status int
		}{
			"unknown environment": {id, map[string]any{"version": 1, "environment": "qa"}, 400},
			"unknown version":     {id, map[string]any{"version": 9, "environment": "dev"}, 404},
			"unknown policy":      {"nope", map[string]any{"version": 1, "environment": "dev"}, 404},
			"no environment":      {id, map[string]any{"version": 1}, 400},
			"no version":          {id, map[string]any{"environment": "dev"}, 400},
		} {
			s, m, _, raw := c.do("POST", "/v1/policies/"+c2.id+"/promote", c2.body)
			if s != c2.status {
				t.Errorf("%s: want %d, got %d %v", name, c2.status, s, m)
			}
			conforms(t, name, spec.ErrorSchema, raw)
		}

		// The list, the policy summary and the audit log show it all.
		s, m, _, raw = c.do("GET", "/v1/environments", nil)
		envs := m["environments"].([]any)
		if s != 200 || len(envs) != 3 || envs[0].(map[string]any)["name"] != "dev" || envs[2].(map[string]any)["policies"] != float64(1) {
			t.Errorf("environments: %d %v", s, m)
		}
		conforms(t, "environments", "studio-api.openapi.yaml#/paths/~1v1~1environments/get/responses/200/content/application~1json/schema", raw)
		_, m, _, raw = c.do("GET", "/v1/policies/"+id, nil)
		if fmt.Sprint(m["deployed"]) != "[map[environment:dev mode:enforce version:1] map[environment:staging mode:enforce version:2] map[environment:prod mode:enforce version:1]]" {
			t.Errorf("deployed: %v", m["deployed"])
		}
		conforms(t, "summary", api+"PolicySummary", raw)
		_, m, _, raw = c.do("GET", "/v1/audit?policy="+id, nil)
		promotions := 0
		for _, e := range m["entries"].([]any) {
			entry := e.(map[string]any)
			if entry["action"] == "policy.promote" {
				promotions++
				d := entry["details"].(map[string]any)
				if d["environment"] == nil || d["version"] == nil || d["bundle"] == nil {
					t.Errorf("incomplete promotion entry: %v", entry)
				}
			}
		}
		if promotions != 6 {
			t.Errorf("want 6 promotion entries (the repeat is not one), got %d", promotions)
		}
		conforms(t, "audit", "studio-api.openapi.yaml#/paths/~1v1~1audit/get/responses/200/content/application~1json/schema", raw)
	})
}

// One environment, the default: nothing to name, nothing to promote to.
func TestSingleEnvironment(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	id := publishExample(t, c, "guardrail-agent-tool.yaml")
	b := bundleOf(t, c, "")
	if b.status != 200 || b.versions[id] != 1 {
		t.Fatalf("the bundle without an environment name: %d %+v", b.status, b.versions)
	}
	if named := bundleOf(t, c, "default"); named.hash != b.hash {
		t.Error("naming the only environment gives the same bundle")
	}
	for _, bad := range []string{"dev,,prod", "dev,dev", "Dev"} {
		if _, err := newStudioErr(t, "PM_STUDIO_ENVIRONMENTS="+bad); err == nil {
			t.Errorf("environments %q must stop startup", bad)
		}
	}
}

// A Registry filled before environments existed: the first start deploys
// the latest versions into the first environment, once.
func TestRegistryFromBeforeEnvironments(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
		doc := func(name string, version int) []byte {
			d := example(t, name)
			d["version"] = version
			raw, _ := json.Marshal(d)
			return raw
		}
		if err := store.Update(context.Background(), func(tx Tx) error {
			for v := 1; v <= 2; v++ {
				if err := tx.AddVersion(Version{PolicyID: "agent-tool-guardrail", Version: v, Document: doc("guardrail-agent-tool.yaml", v), PublishedAt: now, BundleHash: "sha256:old"}); err != nil {
					return err
				}
			}
			return tx.PutBundle(Bundle{Hash: "sha256:old", Raw: []byte("old"), CreatedAt: now})
		}); err != nil {
			t.Fatal(err)
		}
		_, c := newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,prod")
		b := bundleOf(t, c, "dev")
		if b.status != 200 || b.versions["agent-tool-guardrail"] != 2 {
			t.Fatalf("dev after the first start: %d %+v", b.status, b.versions)
		}
		if p := bundleOf(t, c, "prod"); p.status != 404 {
			t.Errorf("prod starts empty: %d", p.status)
		}
		_, m, _, _ := c.do("GET", "/v1/audit", nil)
		entries := m["entries"].([]any)
		if len(entries) != 1 || entries[0].(map[string]any)["action"] != "environment.initialize" || entries[0].(map[string]any)["actor"] != "studio" {
			t.Errorf("the initialization is recorded: %v", entries)
		}
		// A second start changes nothing.
		_, c = newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,prod")
		if again := bundleOf(t, c, "dev"); again.hash != b.hash {
			t.Error("a second start must not rebuild the bundle")
		}
		if _, m, _, _ := c.do("GET", "/v1/audit", nil); len(m["entries"].([]any)) != 1 {
			t.Error("a second start must not record anything")
		}
	})
}

// FR-7.7: custom profiles are added through Studio and kept in the
// Registry.
func TestCustomProfiles(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		profile := map[string]any{
			"id": "routing", "name": "Routing rule", "description": "Chooses a queue for a request.",
			"template": map[string]any{
				"scope": map[string]any{"kind": "business-rule"}, "language": "cel@1",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				"outcomeType": map[string]any{"kind": "value", "schema": map[string]any{"type": "string"}},
				"body": map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": []any{
					map[string]any{"id": "example-rule", "when": "false", "then": map[string]any{"outcome": "general"}}}},
				"onIndeterminate": "error", "mode": "enforce",
			},
			"authorMustSet": []any{map[string]any{"field": "default", "hint": "The queue when no rule matches.", "example": map[string]any{"outcome": "general"}}},
		}
		s, m, _, raw := c.do("PUT", "/v1/profiles/routing", profile)
		if s != 200 || m["id"] != "routing" || m["builtIn"] != false {
			t.Fatalf("add a profile: %d %v", s, m)
		}
		conforms(t, "profile", api+"Profile", raw)
		ids := func(c client) string {
			_, m, _, _ := c.do("GET", "/v1/profiles", nil)
			var out []string
			for _, p := range m["profiles"].([]any) {
				out = append(out, p.(map[string]any)["id"].(string))
			}
			return strings.Join(out, ",")
		}
		if got := ids(c); got != "authorization,business-rule,guardrail,routing" {
			t.Errorf("profiles: %s", got)
		}
		// It is in the Registry: another Studio on the same store has it.
		_, c2 := newStudio(t, store)
		if got := ids(c2); got != "authorization,business-rule,guardrail,routing" {
			t.Errorf("profiles of a second Studio: %s", got)
		}

		profile["name"] = "Routing"
		if s, m, _, _ := c.do("PUT", "/v1/profiles/routing", profile); s != 200 || m["name"] != "Routing" {
			t.Errorf("replace: %d %v", s, m)
		}
		bad := map[string]any{"id": "broken", "name": "Broken", "description": "x", "template": map[string]any{"language": "nope@9"}}
		for name, c3 := range map[string]struct {
			id     string
			body   any
			status int
		}{
			"template is not a policy": {"broken", bad, 400},
			"id differs":               {"other", profile, 400},
			"a built-in profile":       {"guardrail", map[string]any{"id": "guardrail", "name": profile["name"], "description": "x", "template": profile["template"], "authorMustSet": profile["authorMustSet"]}, 409},
			"not an object":            {"routing", []any{1}, 400},
		} {
			s, m, _, raw := c.do("PUT", "/v1/profiles/"+c3.id, c3.body)
			if s != c3.status {
				t.Errorf("%s: want %d, got %d %v", name, c3.status, s, m)
			}
			conforms(t, name, spec.ErrorSchema, raw)
		}
		if s, _, _, _ := c.do("DELETE", "/v1/profiles/guardrail", nil); s != 409 {
			t.Errorf("a built-in profile cannot be removed: %d", s)
		}
		if s, _, _, _ := c.do("DELETE", "/v1/profiles/nope", nil); s != 404 {
			t.Errorf("unknown profile: %d", s)
		}
		if s, _, _, _ := c.do("DELETE", "/v1/profiles/routing", nil); s != 204 {
			t.Errorf("remove: %d", s)
		}
		if got := ids(c); got != "authorization,business-rule,guardrail" {
			t.Errorf("profiles after the removal: %s", got)
		}
		_, m, _, _ = c.do("GET", "/v1/audit", nil)
		var actions []string
		for _, e := range m["entries"].([]any) {
			entry := e.(map[string]any)
			actions = append(actions, entry["action"].(string))
			if entry["details"].(map[string]any)["profile"] != "routing" {
				t.Errorf("the entry names the profile: %v", entry)
			}
		}
		if strings.Join(actions, ",") != "profile.delete,profile.save,profile.save" {
			t.Errorf("audit: %v", actions)
		}
	})
}

// newStudioErr builds a Studio from settings that may be invalid.
func newStudioErr(t *testing.T, env ...string) (*Runtime, error) {
	t.Helper()
	cfg, err := config.Load(config.Studio, config.Source{Env: append([]string{"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + testToken, "PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}, env...)})
	if err != nil {
		return nil, err
	}
	return New(context.Background(), cfg, Options{Log: io.Discard})
}
