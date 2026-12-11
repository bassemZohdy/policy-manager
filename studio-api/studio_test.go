package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/conformance"
	"github.com/bassemZohdy/policy-manager/core/registry"
	"github.com/bassemZohdy/policy-manager/spec"
)

const testToken = "studio-token-0123456789abcdef"

// stores returns the adapters of the Registry port to test: memory always,
// PostgreSQL when PM_TEST_DATABASE_URL names a database to use.
func stores(t *testing.T) map[string]Store {
	t.Helper()
	out := map[string]Store{"memory": NewMemoryStore()}
	if url := os.Getenv("PM_TEST_DATABASE_URL"); url != "" {
		pg, err := OpenPostgres(context.Background(), url, 4)
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"pm_drafts", "pm_bundles", "pm_tests", "pm_audit", "pm_profiles", "pm_runtimes", "pm_reviews", "pm_decisions", "pm_rollouts", "pm_outcome_types"} {
			if _, err := pg.db.Exec("TRUNCATE " + table); err != nil {
				t.Fatal(err)
			}
		}
		// Versions and deployments are immutable by trigger for rows;
		// TRUNCATE is not a row change, and tests start clean with it.
		if _, err := pg.db.Exec("TRUNCATE pm_deployments, pm_versions"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pg.Close() })
		out["postgres"] = pg
	}
	return out
}

func eachStore(t *testing.T, fn func(t *testing.T, s Store)) {
	for name, s := range stores(t) {
		t.Run(name, func(t *testing.T) { fn(t, s) })
	}
}

type client struct {
	t     *testing.T
	h     http.Handler
	token string
}

func (c client) do(method, path string, body any, headers ...string) (int, map[string]any, http.Header, []byte) {
	c.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Host = "localhost"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	raw := rec.Body.Bytes()
	var m map[string]any
	json.Unmarshal(raw, &m)
	return rec.Code, m, rec.Header(), raw
}

func code(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

func newStudio(t *testing.T, store Store, env ...string) (*Runtime, client) {
	t.Helper()
	base := []string{"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + testToken, "PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}
	cfg, err := config.Load(config.Studio, config.Source{Env: append(base, env...)})
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	rt, err := New(context.Background(), cfg, Options{Store: store, Log: io.Discard, Evaluators: conformance.Evaluators(), UIFiles: fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><title>Studio</title>")},
		"assets/app.js": {Data: []byte("console.log('studio')")},
	}, Now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clock = clock.Add(time.Second)
		return clock
	}})
	if err != nil {
		t.Fatal(err)
	}
	return rt, client{t: t, h: rt.Handler(), token: testToken}
}

func example(t *testing.T, name string) map[string]any {
	t.Helper()
	doc, err := spec.ReadDoc("examples/valid/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return doc.(map[string]any)
}

// conforms checks a response body against a schema of the Studio contract.
func conforms(t *testing.T, what, schemaName string, raw []byte) {
	t.Helper()
	schema, err := spec.Schema(schemaName)
	if err != nil {
		t.Fatalf("%s: %v", schemaName, err)
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s: not JSON: %s", what, raw)
	}
	if err := schema.Validate(v); err != nil {
		t.Errorf("%s does not match %s: %v\n%s", what, schemaName, err, raw)
	}
}

const api = "studio-api.openapi.yaml#/components/schemas/"

// The authoring loop of exit criterion 1, on every store adapter.
func TestAuthoringLoop(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)

		// Nothing published: the bundle endpoint says so.
		if s, m, _, _ := c.do("GET", "/v1/bundles/latest", nil); s != 404 || code(m) != "NOT_FOUND" {
			t.Errorf("bundle before the first publish: %d %v", s, m)
		}

		// Create an incomplete draft: saved, with its findings.
		s, m, _, raw := c.do("POST", "/v1/policies", map[string]any{"document": map[string]any{"id": "records-access", "scope": map[string]any{"kind": "data-access"}}})
		if s != 201 || m["revision"] != float64(1) || m["validation"].(map[string]any)["valid"] != false {
			t.Fatalf("create: %d %s", s, raw)
		}
		conforms(t, "createPolicy", api+"Draft", raw)
		if s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": map[string]any{"id": "records-access"}}); s != 409 || code(m) != "CONFLICT" {
			t.Errorf("duplicate id: %d %v", s, m)
		}
		for _, bad := range []string{"Bad_ID", "", "-x", strings.Repeat("a", 64)} {
			if s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": map[string]any{"id": bad}}); s != 400 || code(m) != "MALFORMED_REQUEST" {
				t.Errorf("id %q: %d %v", bad, s, m)
			}
		}

		// Publishing an invalid draft is refused and nothing changes.
		s, m, _, raw = c.do("POST", "/v1/policies/records-access/publish", nil)
		if s != 422 || code(m) != "INVALID_POLICY" {
			t.Fatalf("publishing an invalid draft: %d %s", s, raw)
		}
		conforms(t, "publish refusal", spec.ErrorSchema, raw)
		if issues := m["error"].(map[string]any)["details"].(map[string]any)["issues"].([]any); len(issues) == 0 {
			t.Error("the refusal must list the issues")
		}
		if s, m, _, _ := c.do("GET", "/v1/policies/records-access/versions", nil); s != 200 || len(m["versions"].([]any)) != 0 {
			t.Errorf("no version may exist after a refused publish: %d %v", s, m)
		}
		if s, _, _, _ := c.do("GET", "/v1/bundles/latest", nil); s != 404 {
			t.Errorf("no bundle may exist after a refused publish: %d", s)
		}

		// Save the real document. Optimistic concurrency on the revision.
		doc := example(t, "authorization-records-access.yaml")
		if s, m, _, _ := c.do("PUT", "/v1/policies/records-access/draft", map[string]any{"document": doc, "revision": 7}); s != 409 || code(m) != "CONFLICT" {
			t.Errorf("stale revision: %d %v", s, m)
		}
		if s, m, _, _ := c.do("PUT", "/v1/policies/records-access/draft", map[string]any{"document": doc}); s != 400 || code(m) != "MALFORMED_REQUEST" {
			t.Errorf("missing revision on an existing draft: %d %v", s, m)
		}
		other := example(t, "guardrail-agent-tool.yaml")
		if s, m, _, _ := c.do("PUT", "/v1/policies/records-access/draft", map[string]any{"document": other, "revision": 1}); s != 400 {
			t.Errorf("a document with another id: %d %v", s, m)
		}
		s, m, _, raw = c.do("PUT", "/v1/policies/records-access/draft", map[string]any{"document": doc, "revision": 1})
		if s != 200 || m["revision"] != float64(2) || m["validation"].(map[string]any)["valid"] != true {
			t.Fatalf("save: %d %s", s, raw)
		}
		conforms(t, "saveDraft", api+"Draft", raw)

		// Validate and test-run without saving.
		s, m, _, raw = c.do("POST", "/v1/validate", map[string]any{"document": map[string]any{"id": "x"}})
		if s != 200 || m["valid"] != false {
			t.Errorf("validate: %d %s", s, raw)
		}
		conforms(t, "validateDocument", api+"Validation", raw)
		s, m, _, raw = c.do("POST", "/v1/test-run", map[string]any{"document": doc, "input": map[string]any{"action": "read", "user": "u1", "resource": map[string]any{"owner": "u2"}}})
		out, _ := m["output"].(map[string]any)
		if s != 200 || out["outcome"] != "DENY" || out["trace"].(map[string]any)["defaultApplied"] != true || out["trace"].(map[string]any)["bundle"] != "draft" {
			t.Fatalf("test-run: %d %s", s, raw)
		}
		outRaw, _ := json.Marshal(out)
		conforms(t, "testRun output", spec.OutputSchema, outRaw)
		// An invalid input is INDETERMINATE and fails closed, never an allow.
		_, m, _, _ = c.do("POST", "/v1/test-run", map[string]any{"document": doc, "input": map[string]any{"action": 5}})
		if out := m["output"].(map[string]any); out["outcome"] != "DENY" || out["trace"].(map[string]any)["onIndeterminateApplied"] != true {
			t.Errorf("invalid input in a test-run: %v", out)
		}
		if s, m, _, _ := c.do("POST", "/v1/test-run", map[string]any{"document": map[string]any{"id": "x"}, "input": map[string]any{}}); s != 422 || code(m) != "INVALID_POLICY" {
			t.Errorf("test-run of an invalid document: %d %v", s, m)
		}

		// Publish.
		if s, m, _, _ := c.do("POST", "/v1/policies/records-access/publish", map[string]any{"revision": 1}); s != 409 {
			t.Errorf("publish pinned to a stale revision: %d %v", s, m)
		}
		s, m, _, raw = c.do("POST", "/v1/policies/records-access/publish", map[string]any{"revision": 2})
		if s != 201 || m["version"] != float64(1) {
			t.Fatalf("publish: %d %s", s, raw)
		}
		conforms(t, "publishDraft", api+"VersionSummary", raw)
		hash1 := m["bundle"].(string)

		// The bundle: ETag, hash, loadable by the Core, 304 when unchanged.
		s, _, h, bundleRaw := c.do("GET", "/v1/bundles/latest", nil)
		if s != 200 || h.Get("ETag") != `"`+hash1+`"` || h.Get("X-Bundle-Hash") != hash1 || bundle.Hash(bundleRaw) != hash1 {
			t.Fatalf("bundle: %d %v", s, h)
		}
		reg, _ := registry.Default()
		loaded, err := bundle.Load(bundleRaw, reg, bundle.LoadOptions{Compile: core.Options{Evaluators: conformance.Evaluators()}})
		if err != nil {
			t.Fatal(err)
		}
		if p, _ := loaded.Policy("records-access", 0); p == nil || loaded.Count() != 1 {
			t.Error("the bundle must hold the published policy")
		}
		if s, _, h, body := c.do("GET", "/v1/bundles/latest", nil, "If-None-Match", `"`+hash1+`"`); s != 304 || len(body) != 0 || h.Get("ETag") == "" {
			t.Errorf("an unchanged bundle must answer 304 without a body: %d", s)
		}

		// After publishing: no stored draft; a prepared one from version 1.
		s, m, _, raw = c.do("GET", "/v1/policies/records-access/draft", nil)
		if s != 200 || m["revision"] != float64(0) || m["basedOnVersion"] != float64(1) {
			t.Errorf("prepared draft: %d %s", s, raw)
		}
		if _, has := m["document"].(map[string]any)["version"]; has {
			t.Error("a draft document carries no version")
		}
		if s, m, _, _ := c.do("POST", "/v1/policies/records-access/publish", nil); s != 404 {
			t.Errorf("publishing without a draft: %d %v", s, m)
		}
		if s, _, _, _ := c.do("DELETE", "/v1/policies/records-access/draft", nil); s != 404 {
			t.Errorf("deleting a draft that does not exist: %d", s)
		}

		// The version is served with its document and never changes.
		s, m, _, raw = c.do("GET", "/v1/policies/records-access/versions/1", nil)
		if s != 200 || m["document"].(map[string]any)["version"] != float64(1) {
			t.Fatalf("getVersion: %d %s", s, raw)
		}
		conforms(t, "getVersion", api+"Version", raw)
		v1 := string(raw)

		// A second version of the same policy and a second policy.
		doc["description"] = "Who may read a record, second edition"
		if s, _, _, raw := c.do("PUT", "/v1/policies/records-access/draft", map[string]any{"document": doc, "revision": 0}); s != 200 {
			t.Fatalf("save from a prepared draft: %d %s", s, raw)
		}
		if _, m, _, _ = c.do("POST", "/v1/policies/records-access/publish", nil); m["version"] != float64(2) {
			t.Fatalf("second publish: %v", m)
		}
		if s, _, _, raw := c.do("POST", "/v1/policies", map[string]any{"document": other}); s != 201 {
			t.Fatalf("create second policy: %d %s", s, raw)
		}
		_, m, _, _ = c.do("POST", "/v1/policies/agent-tool-guardrail/publish", nil)
		hash3, _ := m["bundle"].(string)
		if hash3 == "" || hash3 == hash1 {
			t.Fatalf("third publish: %v", m)
		}
		if _, _, _, again := c.do("GET", "/v1/policies/records-access/versions/1", nil); string(again) != v1 {
			t.Error("a published version changed")
		}
		s, _, _, bundleRaw = c.do("GET", "/v1/bundles/latest", nil, "If-None-Match", `"`+hash1+`"`)
		if s != 200 || bundle.Hash(bundleRaw) != hash3 {
			t.Errorf("a new bundle must be served to a caller holding the old one: %d", s)
		}
		loaded, _ = bundle.Load(bundleRaw, reg, bundle.LoadOptions{Compile: core.Options{Evaluators: conformance.Evaluators()}})
		if p, _ := loaded.Policy("records-access", 2); p == nil || loaded.Count() != 2 {
			t.Errorf("the bundle holds the latest version of every policy; it has %d", loaded.Count())
		}

		// History, list, search.
		s, m, _, raw = c.do("GET", "/v1/policies/records-access/versions", nil)
		vs := m["versions"].([]any)
		if s != 200 || len(vs) != 2 || vs[0].(map[string]any)["version"] != float64(2) {
			t.Errorf("history, newest first: %s", raw)
		}
		s, m, _, raw = c.do("GET", "/v1/policies", nil)
		list := m["policies"].([]any)
		if s != 200 || len(list) != 2 || list[0].(map[string]any)["id"] != "agent-tool-guardrail" || list[1].(map[string]any)["latestVersion"] != float64(2) {
			t.Errorf("list: %s", raw)
		}
		for _, p := range list {
			one, _ := json.Marshal(p)
			conforms(t, "listPolicies item", api+"PolicySummary", one)
		}
		if _, m, _, _ = c.do("GET", "/v1/policies?q=SECOND+edition", nil); len(m["policies"].([]any)) != 1 {
			t.Errorf("search: %v", m)
		}
		if s, m, _, _ := c.do("GET", "/v1/policies/nope", nil); s != 404 || code(m) != "NOT_FOUND" {
			t.Errorf("unknown policy: %d %v", s, m)
		}

		// Discarding the draft of a never-published policy removes the policy.
		c.do("POST", "/v1/policies", map[string]any{"document": map[string]any{"id": "scratch"}})
		if s, _, _, _ := c.do("DELETE", "/v1/policies/scratch/draft", nil); s != 204 {
			t.Errorf("delete draft: %d", s)
		}
		if s, _, _, _ := c.do("GET", "/v1/policies/scratch", nil); s != 404 {
			t.Errorf("a never-published policy disappears with its draft: %d", s)
		}
	})
}

func TestProfilesAreData(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(dir+"/routing.yaml", []byte(`id: routing
name: Routing
description: Picks a route.
template:
  scope: { kind: routing }
  inputSchema: { type: object }
  language: cel@1
  outcomeType: { kind: value, schema: { type: string } }
  body: { kind: rule, id: example-rule, when: 'false', then: { outcome: a } }
  default: { outcome: b }
  onIndeterminate: error
  mode: enforce
`), 0o600)
	_, c := newStudio(t, NewMemoryStore(), "PM_STUDIO_PROFILES_DIR="+dir)
	s, m, _, raw := c.do("GET", "/v1/profiles", nil)
	ps := m["profiles"].([]any)
	if s != 200 || len(ps) != 4 {
		t.Fatalf("three built-in profiles and one from the directory: %d %s", s, raw)
	}
	ids := ""
	for _, p := range ps {
		one, _ := json.Marshal(p)
		conforms(t, "profile", api+"Profile", one)
		ids += p.(map[string]any)["id"].(string) + " "
	}
	if ids != "authorization business-rule guardrail routing " {
		t.Errorf("profiles sorted by id: %s", ids)
	}
	// A profile template becomes a valid policy once the author fills the rest in.
	for _, p := range ps[:3] {
		tmpl := p.(map[string]any)["template"].(map[string]any)
		tmpl["id"] = "from-profile"
		// What the UI does: ask the author for each authorMustSet field.
		if must, ok := p.(map[string]any)["authorMustSet"].([]any); ok {
			for _, f := range must {
				tmpl[f.(map[string]any)["field"].(string)] = f.(map[string]any)["example"]
			}
		}
		_, v, _, raw := c.do("POST", "/v1/validate", map[string]any{"document": tmpl})
		if v["valid"] != true {
			t.Errorf("the template of %s should validate once the author set the required fields: %s", p.(map[string]any)["id"], raw)
		}
	}
}

func TestAuthenticationAndSwitches(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "PM_STUDIO_INTERFACES_BUNDLES_API_KEY=bundle-key-0123456789abcdef")
	anon := client{t: t, h: c.h}
	for _, path := range []string{"/v1/policies", "/v1/profiles", "/v1/policies/x/draft"} {
		s, m, h, raw := anon.do("GET", path, nil)
		if s != 401 || code(m) != "UNAUTHENTICATED" || h.Get("WWW-Authenticate") == "" {
			t.Errorf("%s without a token: %d %v", path, s, m)
		}
		conforms(t, "401", spec.ErrorSchema, raw)
	}
	if s, _, _, _ := (client{t: t, h: c.h, token: "wrong-token-wrong-token"}).do("GET", "/v1/policies", nil); s != 401 {
		t.Errorf("wrong token: %d", s)
	}
	// The bundle endpoint has its own key; the management token does not open it.
	if s, m, _, _ := c.do("GET", "/v1/bundles/latest", nil); s != 401 {
		t.Errorf("bundle endpoint with the management token: %d %v", s, m)
	}
	if s, m, _, _ := (client{t: t, h: c.h, token: "bundle-key-0123456789abcdef"}).do("GET", "/v1/bundles/latest", nil); s != 404 || code(m) != "NOT_FOUND" {
		t.Errorf("bundle endpoint with its key, nothing published: %d %v", s, m)
	}
	// Health and the UI need no credentials.
	if s, m, _, _ := anon.do("GET", "/healthz", nil); s != 200 || m["status"] != "ok" {
		t.Errorf("healthz: %d", s)
	}
	if s, _, h, body := anon.do("GET", "/", nil); s != 200 || !strings.Contains(string(body), "Studio") || h.Get("Content-Security-Policy") == "" {
		t.Errorf("UI index: %d", s)
	}
	if s, _, _, body := anon.do("GET", "/policies/records-access", nil); s != 200 || !strings.Contains(string(body), "Studio") {
		t.Errorf("a UI route serves the page: %d", s)
	}
	if s, _, _, _ := anon.do("GET", "/assets/missing.js", nil); s != 404 {
		t.Errorf("a missing asset is not the page: %d", s)
	}

	// Routing errors use the error model.
	if s, m, _, _ := c.do("DELETE", "/v1/policies", nil); s != 405 || code(m) != "METHOD_NOT_ALLOWED" {
		t.Errorf("wrong method: %d %v", s, m)
	}
	if s, m, _, _ := c.do("GET", "/v1/nothing", nil); s != 404 || code(m) != "NOT_FOUND" {
		t.Errorf("unknown route: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/validate", `{"document": {"id": "x"}, "extra": 1}`); s != 400 || code(m) != "MALFORMED_REQUEST" {
		t.Errorf("unknown field: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/validate", `{"document": [1]}`); s != 400 {
		t.Errorf("document that is not an object: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/validate", `{`); s != 400 {
		t.Errorf("broken JSON: %d %v", s, m)
	}

	// Headless: no UI. Bundles only: no API.
	_, headless := newStudio(t, NewMemoryStore(), "PM_STUDIO_INTERFACES_UI_ENABLED=false")
	if s, m, _, _ := headless.do("GET", "/", nil); s != 404 || code(m) != "ENDPOINT_DISABLED" {
		t.Errorf("UI switched off: %d %v", s, m)
	}
	if s, _, _, _ := headless.do("GET", "/v1/policies", nil); s != 200 {
		t.Errorf("headless still serves the API: %d", s)
	}
	_, bundlesOnly := newStudio(t, NewMemoryStore(), "PM_STUDIO_INTERFACES_UI_ENABLED=false", "PM_STUDIO_INTERFACES_API_ENABLED=false")
	if s, m, _, _ := bundlesOnly.do("GET", "/v1/policies", nil); s != 404 || code(m) != "ENDPOINT_DISABLED" {
		t.Errorf("API switched off: %d %v", s, m)
	}
	if s, m, _, _ := bundlesOnly.do("GET", "/v1/bundles/latest", nil); s != 404 || code(m) != "NOT_FOUND" {
		t.Errorf("bundles still served: %d %v", s, m)
	}
	_, noBundles := newStudio(t, NewMemoryStore(), "PM_STUDIO_INTERFACES_BUNDLES_ENABLED=false")
	if s, m, _, _ := noBundles.do("GET", "/v1/bundles/latest", nil); s != 404 || code(m) != "ENDPOINT_DISABLED" {
		t.Errorf("bundle endpoint switched off: %d %v", s, m)
	}
	// Mode none needs no token.
	_, open := newStudio(t, NewMemoryStore(), "PM_STUDIO_AUTH_MODE=none")
	if s, _, _, _ := (client{t: t, h: open.h}).do("GET", "/v1/policies", nil); s != 200 {
		t.Errorf("auth mode none: %d", s)
	}
}

func TestLimits(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "PM_STUDIO_LIMITS_MAX_POLICY_BYTES=1024", "PM_STUDIO_INTERFACES_MAX_REQUEST_BYTES=4096", "PM_STUDIO_LIMITS_MAX_RULES_PER_POLICY=1")
	big := map[string]any{"document": map[string]any{"id": "big", "description": strings.Repeat("x", 2000)}}
	if s, m, _, _ := c.do("POST", "/v1/policies", big); s != 413 || code(m) != "REQUEST_TOO_LARGE" {
		t.Errorf("a document over the policy limit: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/validate", map[string]any{"document": map[string]any{"id": "big", "description": strings.Repeat("x", 8000)}}); s != 413 || code(m) != "REQUEST_TOO_LARGE" {
		t.Errorf("a body over the request limit: %d %v", s, m)
	}
	_, c = newStudio(t, NewMemoryStore(), "PM_STUDIO_LIMITS_MAX_RULES_PER_POLICY=1")
	_, m, _, raw := c.do("POST", "/v1/validate", map[string]any{"document": example(t, "guardrail-agent-tool.yaml")})
	if m["valid"] != false || !strings.Contains(string(raw), "TOO_MANY_RULES") {
		t.Errorf("the rule limit is a validation finding: %s", raw)
	}
}

// The Registry port contract, on every adapter: an Update is applied
// completely or not at all, and versions cannot be overwritten.
func TestStoreContract(t *testing.T) {
	eachStore(t, func(t *testing.T, s Store) {
		ctx := context.Background()
		now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
		boom := errors.New("boom")
		err := s.Update(ctx, func(tx Tx) error {
			tx.PutDraft(Draft{PolicyID: "p", Revision: 1, Document: []byte(`{"id":"p"}`), UpdatedAt: now})
			tx.AddVersion(Version{PolicyID: "p", Version: 1, Document: []byte(`{"id":"p","version":1}`), PublishedAt: now, BundleHash: "sha256:x"})
			tx.PutBundle(Bundle{Environment: "dev", Hash: "sha256:x", Raw: []byte("x"), CreatedAt: now})
			tx.AddDeployment(Deployment{Environment: "dev", PolicyID: "p", Version: 1, At: now})
			tx.PutProfile("custom", []byte(`{}`))
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("the error of fn is returned: %v", err)
		}
		s.View(ctx, func(tx Tx) error {
			ids, _ := tx.PolicyIDs()
			b, _ := tx.CurrentBundle("dev")
			any, _ := tx.AnyDeployment()
			profiles, _ := tx.Profiles()
			if len(ids) != 0 || b != nil || any || len(profiles) != 0 {
				t.Errorf("a failed update must leave nothing behind: %v %v %v %v", ids, b, any, profiles)
			}
			return nil
		})
		if err := s.Update(ctx, func(tx Tx) error {
			if err := tx.PutDraft(Draft{PolicyID: "p", Revision: 1, BasedOnVersion: 0, Document: []byte(`{"id":"p", "b":1, "a":2}`), Valid: true, UpdatedAt: now}); err != nil {
				return err
			}
			for v := 1; v <= 2; v++ {
				if err := tx.AddVersion(Version{PolicyID: "p", Version: v, Document: []byte(`{"id":"p"}`), PublishedAt: now, BundleHash: "sha256:x"}); err != nil {
					return err
				}
			}
			if err := tx.AddVersion(Version{PolicyID: "q", Version: 1, Document: []byte(`{"id":"q"}`), PublishedAt: now, BundleHash: "sha256:x"}); err != nil {
				return err
			}
			for _, d := range []Deployment{{Environment: "dev", PolicyID: "p", Version: 1, At: now}, {Environment: "dev", PolicyID: "q", Version: 1, At: now}, {Environment: "dev", PolicyID: "p", Version: 2, At: now}, {Environment: "prod", PolicyID: "p", Version: 1, At: now}} {
				if err := tx.AddDeployment(d); err != nil {
					return err
				}
			}
			if err := tx.PutProfile("custom", []byte(`{"id":"custom"}`)); err != nil {
				return err
			}
			if err := tx.PutProfile("gone", []byte(`{}`)); err != nil {
				return err
			}
			if err := tx.DeleteProfile("gone"); err != nil {
				return err
			}
			if err := tx.PutBundle(Bundle{Environment: "prod", Hash: "sha256:prod", Raw: []byte("prod"), CreatedAt: now}); err != nil {
				return err
			}
			if err := tx.PutBundle(Bundle{Environment: "dev", Hash: "sha256:old", Raw: []byte("old"), CreatedAt: now}); err != nil {
				return err
			}
			return tx.PutBundle(Bundle{Environment: "dev", Hash: "sha256:x", Raw: []byte{0, 1, 2, 255}, CreatedAt: now})
		}); err != nil {
			t.Fatal(err)
		}
		if pg, ok := s.(*PostgresStore); ok {
			for _, q := range []string{`UPDATE pm_deployments SET version = 9`, `DELETE FROM pm_deployments`} {
				if _, err := pg.db.Exec(q); err == nil || !strings.Contains(err.Error(), "immutable") {
					t.Errorf("%s must be refused by the database, got %v", q, err)
				}
			}
			if err := s.Update(ctx, func(tx Tx) error {
				return tx.AddDeployment(Deployment{Environment: "dev", PolicyID: "p", Version: 7, At: now})
			}); err == nil {
				t.Error("a deployment of a version that does not exist must be refused by the database")
			}
		}
		if pg, ok := s.(*PostgresStore); ok {
			// The database itself refuses to change or delete a version.
			for _, q := range []string{`UPDATE pm_versions SET document = '{}'`, `DELETE FROM pm_versions`} {
				if _, err := pg.db.Exec(q); err == nil || !strings.Contains(err.Error(), "immutable") {
					t.Errorf("%s must be refused by the database, got %v", q, err)
				}
			}
		}
		if err := s.Update(ctx, func(tx Tx) error {
			return tx.AddVersion(Version{PolicyID: "p", Version: 2, Document: []byte(`{}`), PublishedAt: now, BundleHash: "sha256:y"})
		}); !errors.Is(err, ErrImmutable) {
			t.Errorf("an existing version must not be overwritten: %v", err)
		}
		s.View(ctx, func(tx Tx) error {
			d, _ := tx.Draft("p")
			if d == nil || string(d.Document) != `{"id":"p", "b":1, "a":2}` || !d.Valid || !d.UpdatedAt.Equal(now) {
				t.Errorf("a draft is stored as written: %+v", d)
			}
			if none, _ := tx.Draft("q"); none != nil {
				t.Error("no draft for q")
			}
			vs, _ := tx.Versions("p")
			if len(vs) != 2 || vs[0].Version != 2 {
				t.Errorf("versions newest first: %+v", vs)
			}
			latest, _ := tx.LatestVersions()
			if len(latest) != 2 || latest[0].PolicyID != "p" || latest[0].Version != 2 || latest[1].PolicyID != "q" {
				t.Errorf("latest versions sorted by id: %+v", latest)
			}
			if v, _ := tx.Version("p", 9); v != nil {
				t.Error("unknown version")
			}
			b, _ := tx.CurrentBundle("dev")
			if b == nil || !bytes.Equal(b.Raw, []byte{0, 1, 2, 255}) || b.Hash != "sha256:x" || b.Environment != "dev" {
				t.Errorf("the newest bundle of dev: %+v", b)
			}
			if b, _ := tx.CurrentBundle("prod"); b == nil || string(b.Raw) != "prod" {
				t.Errorf("each environment has its own bundle: %+v", b)
			}
			if b, _ := tx.CurrentBundle("staging"); b != nil {
				t.Errorf("an environment without a bundle: %+v", b)
			}
			dev, _ := tx.Active("dev")
			prod, _ := tx.Active("prod")
			if len(dev) != 2 || dev["p"] != 2 || dev["q"] != 1 || len(prod) != 1 || prod["p"] != 1 {
				t.Errorf("the newest deployment is the active version: dev %v, prod %v", dev, prod)
			}
			was, _ := tx.Deployed("dev", "p", 1)
			never, _ := tx.Deployed("prod", "p", 2)
			any, _ := tx.AnyDeployment()
			if !was || never || !any {
				t.Errorf("deployment history: %v %v %v", was, never, any)
			}
			profiles, _ := tx.Profiles()
			if len(profiles) != 1 || string(profiles["custom"]) != `{"id":"custom"}` {
				t.Errorf("profiles: %v", profiles)
			}
			ids, _ := tx.PolicyIDs()
			if strings.Join(ids, ",") != "p,q" {
				t.Errorf("ids: %v", ids)
			}
			return nil
		})
	})
}

// Two publishes at once can never take the same version number.
func TestConcurrentPublishes(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		rt, c := newStudio(t, store)
		doc := example(t, "authorization-records-access.yaml")
		c.do("POST", "/v1/policies", map[string]any{"document": doc})
		var wg sync.WaitGroup
		results := make(chan int, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s, _, _, _ := c.do("POST", "/v1/policies/records-access/publish", nil)
				results <- s
			}()
		}
		wg.Wait()
		close(results)
		ok := 0
		for s := range results {
			if s == 201 {
				ok++
			} else if s != 404 {
				t.Errorf("a losing publish answers 404 (no draft left), got %d", s)
			}
		}
		vs, _ := rt.Service().ListVersions(context.Background(), "records-access")
		if ok != 1 || len(vs) != 1 {
			t.Errorf("exactly one publish wins: %d succeeded, %d versions", ok, len(vs))
		}
	})
}

// testRunTarget runs the conformance vectors through Studio's test run, the
// evaluation an author sees before publishing. Test run takes one document
// and an input, so cases about bundles and malformed decide requests are
// out of its scope; every case that expects a decision must match.
type testRunTarget struct {
	c         client
	policies  map[string][]map[string]any
	published map[string][]float64 // the versions Studio gave the policies of a suite with references
}

func (g *testRunTarget) Load(policies []map[string]any, _ bool) error {
	g.policies = map[string][]map[string]any{}
	for _, p := range policies {
		id, _ := p["id"].(string)
		g.policies[id] = append(g.policies[id], p)
	}
	// A suite whose policies refer to each other: the references of a test
	// run stand for the versions that are active in Studio, so the suite
	// is published first, in the order it is written.
	if all, _ := json.Marshal(policies); !bytes.Contains(all, []byte(`"kind":"policy"`)) {
		return nil
	}
	for _, p := range policies {
		draft := maps.Clone(p)
		delete(draft, "version")
		id, _ := p["id"].(string)
		path, method, body := "/v1/policies", "POST", map[string]any{"document": draft}
		if len(g.published[id]) > 0 {
			path, method = "/v1/policies/"+id+"/draft", "PUT"
		}
		if s, _, _, raw := g.c.do(method, path, body); s != 200 && s != 201 {
			return fmt.Errorf("save %s: %d %s", id, s, raw)
		}
		s, m, _, raw := g.c.do("POST", "/v1/policies/"+id+"/publish", nil)
		if s != 201 {
			return fmt.Errorf("publish %s: %d %s", id, s, raw)
		}
		if g.published == nil {
			g.published = map[string][]float64{}
		}
		g.published[id] = append(g.published[id], m["version"].(float64))
	}
	return nil
}

func (g *testRunTarget) Decide(request any) (map[string]any, string, error) {
	req, _ := request.(map[string]any)
	id, _ := req["policy"].(string)
	input, isObject := req["input"].(map[string]any)
	if !isObject || len(g.policies[id]) == 0 {
		return nil, "", conformance.ErrOutOfScope
	}
	for k := range req {
		if k != "policy" && k != "version" && k != "input" {
			return nil, "", conformance.ErrOutOfScope // a malformed decide request
		}
	}
	version := func(p map[string]any) float64 {
		j, _ := json.Marshal(p["version"])
		f, _ := strconv.ParseFloat(string(j), 64)
		return f
	}
	// A test run shows what a document decides, whatever its mode: the
	// author is trying the rules. Which version answers a caller, and
	// that a shadow version gives none, is the decision service's part.
	for _, p := range g.policies[id] {
		if p["mode"] == core.ModeShadow {
			return nil, "", conformance.ErrOutOfScope
		}
	}
	var doc map[string]any
	if v, pinned := req["version"]; pinned {
		want, isNumber := v.(int)
		if f, ok := v.(float64); ok {
			want, isNumber = int(f), f == float64(int(f))
		}
		if n, ok := v.(json.Number); ok {
			i, err := n.Int64()
			want, isNumber = int(i), err == nil
		}
		if !isNumber {
			return nil, "", conformance.ErrOutOfScope
		}
		for _, p := range g.policies[id] {
			if version(p) == float64(want) {
				doc = p
			}
		}
	} else {
		for _, p := range g.policies[id] {
			if doc == nil || version(p) > version(doc) {
				doc = p
			}
		}
	}
	if doc == nil {
		return nil, "", conformance.ErrOutOfScope
	}
	status, m, _, raw := g.c.do("POST", "/v1/test-run", map[string]any{"document": doc, "input": input})
	if status != 200 {
		return nil, "", fmt.Errorf("test run answered %d: %s", status, raw)
	}
	out, _ := m["output"].(map[string]any)
	return out, "", nil
}

// Conformance in both components (FEAT-004.7): what an author sees in
// Studio's test run is what Verdict answers, vector for vector.
func TestTestRunConformance(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	rep := conformance.RunPolicyVectors(&testRunTarget{c: c}, "cel@1")
	if err := rep.Error(); err != nil {
		t.Fatal(err)
	}
	if decided := rep.Cases - rep.Skipped; decided < 80 {
		t.Errorf("only %d of %d vectors were decided by the test run", decided, rep.Cases)
	}
	t.Logf("%d vectors, %d decided through the test run, %d about bundles or requests out of its scope", rep.Cases, rep.Cases-rep.Skipped, rep.Skipped)
}

// Saved test cases gate a publish, and diff and rollback work on the
// version history (FR-2.7, FR-2.8), on every store adapter.
func TestSavedTestsDiffAndRollback(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		const p = "/v1/policies/maintenance-window"
		doc := example(t, "single-rule-no-default.yaml")
		if s, _, _, raw := c.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create: %d %s", s, raw)
		}
		if s, m, _, raw := c.do("GET", p+"/tests", nil); s != 200 || len(m["tests"].([]any)) != 0 {
			t.Fatalf("no tests yet: %d %s", s, raw)
		}
		night := map[string]any{"name": "night is frozen", "input": map[string]any{"hourUtc": 23}, "expect": map[string]any{"status": "FIRED", "outcome": "HOLD", "rule": "night-freeze"}}
		day := map[string]any{"name": "day is open", "input": map[string]any{"hourUtc": 12}, "expect": map[string]any{"status": "NOT_APPLICABLE", "outcome": nil}}
		for what, bad := range map[string]any{
			"unknown expectation": map[string]any{"tests": []any{map[string]any{"name": "x", "input": map[string]any{}, "expect": map[string]any{"colour": "red"}}}},
			"empty expectation":   map[string]any{"tests": []any{map[string]any{"name": "x", "input": map[string]any{}, "expect": map[string]any{}}}},
			"duplicate names":     map[string]any{"tests": []any{night, night}},
			"not an object":       []any{},
		} {
			if s, m, _, _ := c.do("PUT", p+"/tests", bad); s != 400 || code(m) != "MALFORMED_REQUEST" {
				t.Errorf("%s: %d %v", what, s, m)
			}
		}
		if s, m, _, _ := c.do("PUT", "/v1/policies/nope/tests", map[string]any{"tests": []any{}}); s != 404 || code(m) != "NOT_FOUND" {
			t.Errorf("tests of an unknown policy: %d %v", s, m)
		}
		s, m, _, raw := c.do("PUT", p+"/tests", map[string]any{"tests": []any{night, day}})
		if s != 200 || len(m["tests"].([]any)) != 2 {
			t.Fatalf("put tests: %d %s", s, raw)
		}
		conforms(t, "putTests", api+"Tests", raw)
		s, m, _, raw = c.do("POST", p+"/tests/run", nil)
		if s != 200 || m["passed"] != true || m["total"] != float64(2) {
			t.Fatalf("run: %d %s", s, raw)
		}
		conforms(t, "runTests", api+"TestReport", raw)
		if s, _, _, raw := c.do("POST", p+"/publish", nil); s != 201 {
			t.Fatalf("publish with passing tests: %d %s", s, raw)
		}

		// A change that breaks a saved case is not published, and nothing changes.
		_, before, _, _ := c.do("GET", "/v1/bundles/latest", nil)
		changed := example(t, "single-rule-no-default.yaml")
		changed["body"].(map[string]any)["when"] = "input.hourUtc < 5"
		if s, _, _, raw := c.do("PUT", p+"/draft", map[string]any{"document": changed}); s != 200 {
			t.Fatalf("save: %d %s", s, raw)
		}
		s, m, _, raw = c.do("POST", p+"/tests/run", nil)
		if s != 200 || m["passed"] != false || m["failed"] != float64(1) {
			t.Fatalf("run against the changed draft: %d %s", s, raw)
		}
		s, m, _, raw = c.do("POST", p+"/publish", nil)
		if s != 422 || code(m) != "TESTS_FAILED" || !strings.Contains(string(raw), "night is frozen") {
			t.Fatalf("a failing saved test must block the publish: %d %s", s, raw)
		}
		conforms(t, "publish refusal", spec.ErrorSchema, raw)
		if s, m, _, _ := c.do("GET", p+"/versions", nil); s != 200 || len(m["versions"].([]any)) != 1 {
			t.Errorf("no version may be added by a refused publish: %v", m)
		}
		if _, after, _, _ := c.do("GET", "/v1/bundles/latest", nil); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Error("the bundle must not change on a refused publish")
		}

		// The diff names what changed; the same state has no changes.
		s, m, _, raw = c.do("GET", p+"/diff?from=1&to=draft", nil)
		changes, _ := m["changes"].([]any)
		if s != 200 || len(changes) != 1 || changes[0].(map[string]any)["path"] != "/body/when" || changes[0].(map[string]any)["op"] != "changed" {
			t.Fatalf("diff: %d %s", s, raw)
		}
		conforms(t, "diffPolicy", api+"Diff", raw)
		if s, m, _, _ := c.do("GET", p+"/diff?from=1&to=1", nil); s != 200 || len(m["changes"].([]any)) != 0 {
			t.Errorf("a version does not differ from itself: %v", m)
		}
		for q, want := range map[string]int{"?from=1": 400, "?from=1&to=x": 400, "?from=1&to=9": 404} {
			if s, _, _, _ := c.do("GET", p+"/diff"+q, nil); s != want {
				t.Errorf("diff%s: %d, want %d", q, s, want)
			}
		}

		// Updating the test with the policy lets the change through.
		night["input"] = map[string]any{"hourUtc": 3}
		c.do("PUT", p+"/tests", map[string]any{"tests": []any{night, day}})
		if s, m, _, raw := c.do("POST", p+"/publish", nil); s != 201 || m["version"] != float64(2) {
			t.Fatalf("publish after fixing the test: %d %s", s, raw)
		}

		// Rollback: version 1 becomes the draft, and publishing it is version 3.
		if s, m, _, _ := c.do("POST", p+"/rollback", map[string]any{"version": 9}); s != 404 || code(m) != "NOT_FOUND" {
			t.Errorf("rollback to a missing version: %d %v", s, m)
		}
		if s, m, _, _ := c.do("POST", p+"/rollback", map[string]any{}); s != 400 || code(m) != "MALFORMED_REQUEST" {
			t.Errorf("rollback without a version: %d %v", s, m)
		}
		s, m, _, raw = c.do("POST", p+"/rollback", map[string]any{"version": 1})
		if s != 200 || m["revision"] != float64(1) {
			t.Fatalf("rollback: %d %s", s, raw)
		}
		conforms(t, "rollbackPolicy", api+"Draft", raw)
		if s, m, _, _ := c.do("GET", p+"/diff?from=1&to=draft", nil); s != 200 || len(m["changes"].([]any)) != 0 {
			t.Errorf("the draft after a rollback is version 1: %v", m)
		}
		if s, m, _, _ := c.do("POST", p+"/rollback", map[string]any{"version": 1}); s != 400 || code(m) != "MALFORMED_REQUEST" {
			t.Errorf("a rollback over a draft in progress needs its revision: %d %v", s, m)
		}
		// The saved cases still guard it: a case written for version 2 fails on version 1.
		evening := map[string]any{"name": "late evening is open", "input": map[string]any{"hourUtc": 23}, "expect": map[string]any{"status": "NOT_APPLICABLE"}}
		c.do("PUT", p+"/tests", map[string]any{"tests": []any{evening}})
		if s, m, _, _ := c.do("POST", p+"/publish", nil); s != 422 || code(m) != "TESTS_FAILED" {
			t.Errorf("a rollback is published through the same gate: %d %v", s, m)
		}
		night["input"] = map[string]any{"hourUtc": 23}
		c.do("PUT", p+"/tests", map[string]any{"tests": []any{night, day}})
		if s, m, _, raw := c.do("POST", p+"/publish", nil); s != 201 || m["version"] != float64(3) {
			t.Fatalf("publishing the rollback: %d %s", s, raw)
		}
	})
}

// Every change in the authoring loop has an audit entry with who, what and
// when, and a refused change has none (FR-2.13).
func TestAuditLog(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		const p = "/v1/policies/maintenance-window"
		doc := example(t, "single-rule-no-default.yaml")
		must := func(what string, status int, method, path string, body any) {
			t.Helper()
			if s, _, _, raw := c.do(method, path, body); s != status {
				t.Fatalf("%s: %d %s", what, s, raw)
			}
		}
		must("create", 201, "POST", "/v1/policies", map[string]any{"document": doc})
		doc["description"] = "Change freeze at night"
		must("save", 200, "PUT", p+"/draft", map[string]any{"document": doc, "revision": 1})
		must("tests", 200, "PUT", p+"/tests", map[string]any{"tests": []any{map[string]any{"name": "night", "input": map[string]any{"hourUtc": 23}, "expect": map[string]any{"outcome": "HOLD"}}}})
		must("publish", 201, "POST", p+"/publish", nil)
		// Refused changes leave no entry.
		must("stale save", 409, "PUT", p+"/draft", map[string]any{"document": doc, "revision": 9})
		must("bad tests", 400, "PUT", p+"/tests", map[string]any{"tests": 1})
		must("nothing to publish", 404, "POST", p+"/publish", nil)
		doc["body"].(map[string]any)["when"] = "false"
		must("save a breaking change", 200, "PUT", p+"/draft", map[string]any{"document": doc})
		must("refused publish", 422, "POST", p+"/publish", nil)
		must("discard", 204, "DELETE", p+"/draft", nil)
		must("another policy", 201, "POST", "/v1/policies", map[string]any{"document": map[string]any{"id": "other"}})
		must("rollback", 200, "POST", p+"/rollback", map[string]any{"version": 1})
		// Reads leave no entry.
		must("read", 200, "GET", p+"/draft", nil)
		must("run", 200, "POST", p+"/tests/run", nil)

		s, m, _, raw := c.do("GET", "/v1/audit?policy=maintenance-window", nil)
		if s != 200 {
			t.Fatalf("audit: %d %s", s, raw)
		}
		schema := "studio-api.openapi.yaml#/paths/~1v1~1audit/get/responses/200/content/application~1json/schema"
		conforms(t, "listAudit", schema, raw)
		var got []string
		entries := m["entries"].([]any)
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i].(map[string]any)
			got = append(got, e["action"].(string))
			at, err := time.Parse(time.RFC3339, e["time"].(string))
			if e["actor"] != "api-token" || e["policy"] != "maintenance-window" || err != nil || at.Year() != 2026 {
				t.Errorf("entry needs who, what and when: %v", e)
			}
		}
		want := []string{ActionCreate, ActionSave, ActionTests, ActionPublish, ActionSave, ActionDiscard, ActionRollback}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("actions in order:\n got %v\nwant %v", got, want)
		}
		publish := entries[len(entries)-4].(map[string]any)["details"].(map[string]any)
		if publish["version"] != float64(1) || publish["testCases"] != float64(1) || !strings.HasPrefix(fmt.Sprint(publish["bundle"]), "sha256:") {
			t.Errorf("the publish entry says what was published: %v", publish)
		}
		if d := entries[0].(map[string]any)["details"].(map[string]any); d["fromVersion"] != float64(1) {
			t.Errorf("the rollback entry names the version: %v", d)
		}

		// All policies, newest first, in pages.
		_, m, _, _ = c.do("GET", "/v1/audit?limit=3", nil)
		page := m["entries"].([]any)
		if len(page) != 3 || page[0].(map[string]any)["action"] != ActionRollback || page[1].(map[string]any)["policy"] != "other" {
			t.Fatalf("first page: %v", page)
		}
		last := page[2].(map[string]any)["seq"].(float64)
		_, m, _, _ = c.do("GET", fmt.Sprintf("/v1/audit?limit=100&before=%d", int(last)), nil)
		if rest := m["entries"].([]any); len(rest) != 5 || rest[0].(map[string]any)["seq"].(float64) >= last {
			t.Errorf("next page: %v", rest)
		}
		for _, q := range []string{"?limit=0", "?limit=501", "?before=x", "?policy=Bad_ID"} {
			if s, m, _, _ := c.do("GET", "/v1/audit"+q, nil); s != 400 || code(m) != "MALFORMED_REQUEST" {
				t.Errorf("audit%s: %d %v", q, s, m)
			}
		}
		// The log needs the same credentials as the rest of the API.
		if s, _, _, _ := (client{t: t, h: c.h}).do("GET", "/v1/audit", nil); s != 401 {
			t.Errorf("audit without credentials: %d", s)
		}
		// In PostgreSQL an entry cannot be changed or removed, even by a mistake in Studio.
		if pg, ok := store.(*PostgresStore); ok {
			for _, stmt := range []string{"UPDATE pm_audit SET actor = 'someone-else'", "DELETE FROM pm_audit"} {
				if _, err := pg.db.Exec(stmt); err == nil || !strings.Contains(err.Error(), "immutable") {
					t.Errorf("%s must be refused: %v", stmt, err)
				}
			}
		}
	})
}

// Without authentication the actor is recorded as anonymous, not left out.
func TestAuditActorWithoutAuthentication(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), "PM_STUDIO_AUTH_MODE=none")
	c.token = ""
	if s, _, _, raw := c.do("POST", "/v1/policies", map[string]any{"document": map[string]any{"id": "open"}}); s != 201 {
		t.Fatalf("create: %d %s", s, raw)
	}
	_, m, _, _ := c.do("GET", "/v1/audit", nil)
	if e := m["entries"].([]any); len(e) != 1 || e[0].(map[string]any)["actor"] != "anonymous" {
		t.Errorf("entries: %v", m)
	}
}
