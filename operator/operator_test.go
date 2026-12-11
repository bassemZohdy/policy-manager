package operator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
	"github.com/bassemZohdy/policy-manager/operator"
	"github.com/bassemZohdy/policy-manager/spec"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
)

const studioToken = "operator-test-token-0123456789abcdef"

// The spec of a Policy object: the maintenance window, frozen from the
// given hour.
func window(id string, from int) string {
	return fmt.Sprintf(`document:
  id: %s
  scope: { kind: deployment }
  inputSchema:
    type: object
    required: [hourUtc]
    properties:
      hourUtc: { type: integer, minimum: 0, maximum: 23 }
  language: cel@1
  outcomeType: { kind: enum, values: [HOLD] }
  body:
    kind: rule
    id: night-freeze
    when: input.hourUtc >= %d || input.hourUtc < 5
    then: { outcome: HOLD, reason: Change freeze at night }
  default: none
  onIndeterminate: { outcome: HOLD, reason: "Cannot tell the time, holding" }
  mode: enforce
tests:
  - name: night is frozen
    input: { hourUtc: 23 }
    expect: { status: FIRED, outcome: HOLD, rule: night-freeze }
  - name: day is open
    input: { hourUtc: 12 }
    expect: { status: NOT_APPLICABLE }
`, id, from)
}

// world is a Studio, an API server stand-in and an operator between them.
type world struct {
	t      *testing.T
	api    *apiServer
	studio string       // URL, through a door that can be shut
	down   *atomic.Bool // Studio cannot be reached
	token  string       // a token that may read everything in Studio
	op     *operator.Runtime
	tokens string // the file with the service account token
}

func start(t *testing.T, studioEnv []string, bearer string, operatorEnv ...string) *world {
	t.Helper()
	cfg, err := config.Load(config.Studio, config.Source{Env: append([]string{"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}, studioEnv...)})
	if err != nil {
		t.Fatal(err)
	}
	st, err := studio.New(context.Background(), cfg, studio.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, api: newAPIServer(t), down: &atomic.Bool{}, token: bearer}
	handler := st.Handler()
	door := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if w.down.Load() {
			http.Error(rw, "bad gateway", http.StatusBadGateway)
			return
		}
		handler.ServeHTTP(rw, r)
	}))
	t.Cleanup(door.Close)
	w.studio = door.URL

	w.tokens = filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(w.tokens, []byte("service-account-token-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ocfg, err := config.Load(config.Operator, config.Source{Env: append([]string{
		"PM_OPERATOR_STUDIO_URL=" + door.URL, "PM_OPERATOR_STUDIO_TOKEN=" + bearer,
		"PM_OPERATOR_KUBERNETES_API_SERVER=" + w.api.srv.URL, "PM_OPERATOR_KUBERNETES_TOKEN_FILE=" + w.tokens, "PM_OPERATOR_KUBERNETES_CA_FILE=",
		"PM_OPERATOR_RESYNC=1s", "PM_OPERATOR_INTERFACES_LISTEN=127.0.0.1:0",
	}, operatorEnv...)})
	if err != nil {
		t.Fatal(err)
	}
	w.op, err = operator.New(ocfg, operator.Options{Log: io.Discard, RetryBase: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.op.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		w.op.Shutdown(ctx)
	})
	return w
}

func (w *world) call(method, path, bearer string, body any) (int, map[string]any) {
	w.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, w.studio+path, rd)
	req.Header.Set("Authorization", "Bearer "+bearer)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func (w *world) get(path string) map[string]any {
	w.t.Helper()
	s, m := w.call("GET", path, w.token, nil)
	if s != 200 {
		w.t.Fatalf("GET %s: %d %v", path, s, m)
	}
	return m
}

func (w *world) apply(namespace, name, specYAML string) {
	w.t.Helper()
	if err := w.api.apply(namespace, name, specYAML); err != nil {
		w.t.Fatalf("the API server refused %s/%s: %v", namespace, name, err)
	}
}

// eventually waits for the status of an object to satisfy ok.
func (w *world) eventually(what, namespace, name string, ok func(operator.Status) bool) operator.Status {
	w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var st operator.Status
	for time.Now().Before(deadline) {
		if st = w.api.status(namespace, name); ok(st) {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	w.t.Fatalf("timed out waiting for %s; the status of %s/%s is %+v", what, namespace, name, st)
	return st
}

func published(version int) func(operator.Status) bool {
	return func(st operator.Status) bool { return st.Phase == operator.PhasePublished && st.Version == version }
}

func ready(st operator.Status) string {
	for _, c := range st.Conditions {
		if c.Type == operator.ConditionReady {
			return c.Status
		}
	}
	return ""
}

func TestOperator(t *testing.T) {
	w := start(t, []string{"PM_STUDIO_AUTH_TOKEN=" + studioToken}, studioToken)
	audit := func() []any { return w.get("/v1/audit")["entries"].([]any) }

	// The health listener: ready once the objects were listed.
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get("http://" + w.op.Addr() + "/readyz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("not ready: %v %v", resp, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if resp, err := http.Get("http://" + w.op.Addr() + "/healthz"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("healthz: %v %v", resp, err)
	}

	// A created object is published, with its test cases, and the status says so.
	w.apply("policies", "window", window("maintenance-window", 22))
	st := w.eventually("the first version", "policies", "window", published(1))
	if st.PolicyID != "maintenance-window" || st.ObservedGeneration != 1 || ready(st) != "True" || !strings.HasPrefix(st.Bundle, "sha256:") || st.Review != 0 {
		t.Errorf("the status of a published object: %+v", st)
	}
	if v := w.get("/v1/policies/maintenance-window")["latestVersion"]; v != float64(1) {
		t.Errorf("Studio has version %v", v)
	}
	if saved := w.get("/v1/policies/maintenance-window/tests")["tests"].([]any); len(saved) != 2 {
		t.Errorf("the test cases of the object are saved in Studio: %d", len(saved))
	}
	noted := false
	for _, e := range audit() {
		entry := e.(map[string]any)
		details, _ := entry["details"].(map[string]any)
		noted = noted || (entry["action"] == "policy.publish" && details["comment"] == "Kubernetes Policy policies/window, generation 1")
	}
	if !noted {
		t.Errorf("the audit log of Studio names the object:\n%v", audit())
	}

	// Left alone, the operator writes nothing: not to the cluster, not to Studio.
	patches, _ := w.api.counts()
	entries := len(audit())
	time.Sleep(2500 * time.Millisecond) // two passes
	if p, _ := w.api.counts(); p != patches || len(audit()) != entries {
		t.Errorf("two passes over an unchanged object wrote something: %d status patches (were %d), %d audit entries (were %d)", p, patches, len(audit()), entries)
	}

	// A changed object becomes the next version.
	w.apply("policies", "window", window("maintenance-window", 21))
	st = w.eventually("the second version", "policies", "window", published(2))
	if st.ObservedGeneration != 2 {
		t.Errorf("the status is about generation 2: %+v", st)
	}

	// What Studio refuses is not published, and the status says why.
	w.apply("policies", "window", strings.Replace(window("maintenance-window", 21), "input.hourUtc < 5", "input.hourUtc <", 1))
	st = w.eventually("an invalid policy to be refused", "policies", "window", func(st operator.Status) bool { return st.Phase == operator.PhaseRefused })
	if !strings.Contains(st.Message, "INVALID_POLICY") || ready(st) != "False" || st.ObservedGeneration != 3 || st.Version != 0 {
		t.Errorf("the status of a refused object: %+v", st)
	}
	w.apply("policies", "window", strings.Replace(window("maintenance-window", 21), "hourUtc: 12 }", "hourUtc: 22 }", 1))
	st = w.eventually("a failing test case to be refused", "policies", "window", func(st operator.Status) bool {
		return st.Phase == operator.PhaseRefused && strings.Contains(st.Message, "TESTS_FAILED")
	})
	if v := w.get("/v1/policies/maintenance-window")["latestVersion"]; v != float64(2) {
		t.Errorf("a refused object must not change what is published: version %v", v)
	}
	// Corrected, it is published.
	w.apply("policies", "window", window("maintenance-window", 20))
	st = w.eventually("the corrected policy", "policies", "window", published(3))
	if ready(st) != "True" || st.Message == "" {
		t.Errorf("the status after the correction: %+v", st)
	}

	// One policy has one object: a second object with the same id is refused, in whatever namespace.
	w.apply("other", "window-copy", window("maintenance-window", 19))
	st = w.eventually("the second object of one policy to be refused", "other", "window-copy", func(st operator.Status) bool { return st.Phase == operator.PhaseRefused })
	if !strings.Contains(st.Message, "policies/window") {
		t.Errorf("the status names the object that owns the policy: %+v", st)
	}
	if v := w.get("/v1/policies/maintenance-window")["latestVersion"]; v != float64(3) {
		t.Errorf("the second object must not publish: version %v", v)
	}

	// A change made in Studio is replaced at the next pass: the cluster is the source.
	s, draft := w.call("GET", "/v1/policies/maintenance-window/draft", studioToken, nil)
	doc := draft["document"].(map[string]any)
	doc["description"] = "edited in the UI"
	if s, m := w.call("PUT", "/v1/policies/maintenance-window/draft", studioToken, map[string]any{"document": doc, "revision": 0}); s != 200 {
		t.Fatalf("saving a draft: %d %v", s, m)
	}
	if s, m := w.call("POST", "/v1/policies/maintenance-window/publish", studioToken, map[string]any{}); s != 201 {
		t.Fatalf("publishing in Studio: %d %v", s, m)
	}
	_ = s
	st = w.eventually("the object to win over the edit in Studio", "policies", "window", published(5))

	// Studio is away: the status says so and the operator keeps trying.
	w.down.Store(true)
	w.apply("policies", "fees", window("fee-window", 22))
	st = w.eventually("an error while Studio is away", "policies", "fees", func(st operator.Status) bool { return st.Phase == operator.PhaseError })
	if ready(st) != "False" || st.Message == "" {
		t.Errorf("the status while Studio is away: %+v", st)
	}
	w.down.Store(false)
	w.eventually("the object once Studio is back", "policies", "fees", published(1))

	// The service account token is replaced by the cluster; the operator reads it again.
	w.api.mu.Lock()
	w.api.token = "service-account-token-2"
	w.api.mu.Unlock()
	if err := os.WriteFile(w.tokens, []byte("service-account-token-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.apply("policies", "fees", window("fee-window", 21))
	w.eventually("a change after the token was replaced", "policies", "fees", published(2))

	// The API server forgets old versions: the operator lists again and goes on.
	_, lists := w.api.counts()
	w.api.mu.Lock()
	w.api.gone = true
	w.api.mu.Unlock()
	w.api.srv.CloseClientConnections()
	w.apply("policies", "fees", window("fee-window", 20))
	w.eventually("a change after the watch had to start over", "policies", "fees", published(3))
	if _, now := w.api.counts(); now <= lists {
		t.Errorf("the operator did not list again after 410 Gone")
	}

	// A deleted object leaves the policy in Studio, and frees its id for the other object.
	w.api.delete("policies", "window")
	st = w.eventually("the other object to take over the policy", "other", "window-copy", func(st operator.Status) bool { return st.Phase == operator.PhasePublished })
	if st.Version != 6 {
		t.Errorf("the object that took over published its own document: %+v", st)
	}
	w.api.delete("policies", "fees")
	time.Sleep(200 * time.Millisecond)
	if v := w.get("/v1/policies/fee-window")["latestVersion"]; v != float64(3) {
		t.Errorf("deleting the object must leave the policy in Studio: version %v", v)
	}
}

// Objects that cannot be published at all are refused without asking Studio.
func TestOperatorRefusesWhatIsNotAPolicy(t *testing.T) {
	w := start(t, []string{"PM_STUDIO_AUTH_TOKEN=" + studioToken}, studioToken)
	// The CRD refuses these before the operator sees them.
	for name, bad := range map[string]string{
		"no document":         "tests: []\n",
		"no id":               "document: { scope: { kind: deployment } }\n",
		"an id Studio cannot": "document: { id: Not_An_Id }\n",
		"tests are a list":    "document: { id: a }\ntests: { name: x }\n",
	} {
		if err := w.api.apply("policies", "bad", bad); err == nil {
			t.Errorf("%s: the schema of the CRD admitted it", name)
		}
	}
	// These get past the schema, which does not know the policy format.
	w.apply("policies", "versioned", strings.Replace(window("with-version", 22), "  id: with-version", "  id: with-version\n  version: 4", 1))
	st := w.eventually("a document with a version", "policies", "versioned", func(st operator.Status) bool { return st.Phase == operator.PhaseRefused })
	if !strings.Contains(st.Message, "Studio assigns versions") {
		t.Errorf("status: %+v", st)
	}
	w.apply("policies", "bad-tests", window("bad-tests", 22)+"  - name: 7\n")
	st = w.eventually("test cases that are not test cases", "policies", "bad-tests", func(st operator.Status) bool { return st.Phase == operator.PhaseRefused })
	if !strings.Contains(st.Message, "spec.tests") {
		t.Errorf("status: %+v", st)
	}
	if n := len(w.get("/v1/policies")["policies"].([]any)); n != 0 {
		t.Errorf("nothing may have reached Studio: %d policies", n)
	}
}

// Where Studio requires a review, the object waits for it like anything
// else, and the operator cannot approve its own request.
func TestOperatorGoesThroughReview(t *testing.T) {
	const audience = "policy-studio"
	iss := authntest.New(audience)
	defer iss.Close()
	bot := iss.Token("policy-operator", map[string]any{"roles": []any{"author", "publisher", "viewer"}})
	reviewer := iss.Token("rae", map[string]any{"roles": []any{"reviewer"}})
	w := start(t, []string{"PM_STUDIO_AUTH_MODE=oidc", "PM_STUDIO_AUTH_OIDC_ISSUER=" + iss.URL, "PM_STUDIO_AUTH_OIDC_AUDIENCE=" + audience, "PM_STUDIO_REVIEW_REQUIRED=true"}, bot,
		"PM_OPERATOR_KUBERNETES_NAMESPACE=policies")

	// An object outside the watched namespace is not the operator's business.
	w.apply("elsewhere", "window", window("not-watched", 22))
	w.apply("policies", "window", window("maintenance-window", 22))
	st := w.eventually("a request for review", "policies", "window", func(st operator.Status) bool { return st.Phase == operator.PhaseInReview })
	if st.Review != 1 || st.Version != 0 || ready(st) != "False" || !strings.Contains(st.Message, "not in use yet") {
		t.Errorf("the status while the review waits: %+v", st)
	}
	s, m := w.call("GET", "/v1/reviews/1", reviewer, nil)
	if s != 200 || m["requestedBy"] != "policy-operator" || m["comment"] != "Kubernetes Policy policies/window, generation 1" {
		t.Fatalf("the reviewer sees who asks and for which object: %d %v", s, m)
	}
	if s, m := w.call("POST", "/v1/reviews/1/approve", bot, nil); s != 403 {
		t.Fatalf("the operator approved its own request: %d %v", s, m)
	}
	// Passes while it waits ask for nothing new.
	time.Sleep(1500 * time.Millisecond)
	if s, m := w.call("GET", "/v1/reviews?status=pending", reviewer, nil); s != 200 || len(m["reviews"].([]any)) != 1 {
		t.Fatalf("one request waits: %d %v", s, m)
	}
	// A person approves; the next pass sees it.
	if s, m := w.call("POST", "/v1/reviews/1/approve", reviewer, nil); s != 200 && s != 201 {
		t.Fatalf("approve: %d %v", s, m)
	}
	st = w.eventually("the approved version", "policies", "window", published(1))
	if st.Review != 0 || ready(st) != "True" {
		t.Errorf("the status after the approval: %+v", st)
	}
	// A rejected request stays refused until the object changes... it is asked again at the next pass.
	if st := w.api.status("elsewhere", "window"); st.Phase != "" {
		t.Errorf("an object outside the watched namespace was touched: %+v", st)
	}
	if s, _ := w.call("GET", "/v1/policies/not-watched", bot, nil); s != 404 {
		t.Errorf("an object outside the watched namespace reached Studio: %d", s)
	}
}

// The manifests are what a cluster is given. No API server runs here, so
// they are checked against the rules an API server applies to them.
func TestManifests(t *testing.T) {
	manifest, schema := crd(t)
	if manifest["apiVersion"] != "apiextensions.k8s.io/v1" || manifest["kind"] != "CustomResourceDefinition" {
		t.Errorf("not a CRD: %v %v", manifest["apiVersion"], manifest["kind"])
	}
	s := manifest["spec"].(map[string]any)
	names := s["names"].(map[string]any)
	if s["group"] != operator.Group || names["plural"] != operator.Resource || s["scope"] != "Namespaced" {
		t.Errorf("the CRD and the operator disagree: group %v, plural %v, scope %v", s["group"], names["plural"], s["scope"])
	}
	if want := operator.Resource + "." + operator.Group; manifest["metadata"].(map[string]any)["name"] != want {
		t.Errorf("a CRD is named <plural>.<group>: %v, want %s", manifest["metadata"].(map[string]any)["name"], want)
	}
	version := s["versions"].([]any)[0].(map[string]any)
	if version["name"] != operator.Version || version["served"] != true || version["storage"] != true {
		t.Errorf("the version of the CRD: %v", version)
	}
	if _, ok := version["subresources"].(map[string]any)["status"]; !ok {
		t.Error("the operator patches the status subresource, which the CRD does not have")
	}
	// A structural schema (required of apiextensions.k8s.io/v1): every
	// node says its type, and the keywords the API server forbids are absent.
	var walk func(path string, node map[string]any)
	walk = func(path string, node map[string]any) {
		if _, ok := node["type"].(string); !ok {
			t.Errorf("%s: a structural schema names the type of every node", path)
		}
		for _, forbidden := range []string{"$ref", "definitions", "dependencies", "patternProperties", "id", "$schema", "additionalItems", "uniqueItems"} {
			if _, has := node[forbidden]; has {
				t.Errorf("%s: %s is not allowed in the schema of a CRD", path, forbidden)
			}
		}
		_, hasProps := node["properties"]
		if _, hasAdditional := node["additionalProperties"]; hasProps && hasAdditional {
			t.Errorf("%s: properties and additionalProperties exclude each other", path)
		}
		props, _ := node["properties"].(map[string]any)
		for _, r := range asList(node["required"]) {
			if _, ok := props[r.(string)]; !ok && node["x-kubernetes-preserve-unknown-fields"] != true {
				t.Errorf("%s: required field %v is not a property", path, r)
			}
		}
		for name, child := range props {
			walk(path+"."+name, child.(map[string]any))
		}
		if items, ok := node["items"].(map[string]any); ok {
			walk(path+"[]", items)
		} else if node["type"] == "array" {
			t.Errorf("%s: an array names its items", path)
		}
	}
	walk("", schema)
	if md := schema["properties"].(map[string]any)["metadata"].(map[string]any); len(md) != 1 {
		t.Errorf("metadata may only say that it is an object: %v", md)
	}
	// The printer columns point at fields the schema has.
	for _, c := range version["additionalPrinterColumns"].([]any) {
		node := schema
		path := c.(map[string]any)["jsonPath"].(string)
		if strings.HasPrefix(path, ".metadata.") {
			continue // every object has it
		}
		for _, part := range strings.Split(strings.TrimPrefix(path, "."), ".") {
			props, _ := node["properties"].(map[string]any)
			next, ok := props[part].(map[string]any)
			if !ok {
				t.Errorf("printer column %s points at nothing", path)
				break
			}
			node = next
		}
	}
	// Everything the operator writes to a status, the schema admits.
	statusProps := schema["properties"].(map[string]any)["status"].(map[string]any)["properties"].(map[string]any)
	raw, _ := json.Marshal(operator.Status{ObservedGeneration: 1, Phase: "x", PolicyID: "x", Version: 1, Bundle: "x", Review: 1, Message: "x", Conditions: []operator.Condition{{}}})
	var fields map[string]any
	json.Unmarshal(raw, &fields)
	for name := range fields {
		if _, ok := statusProps[name]; !ok {
			t.Errorf("the operator writes status.%s, which the CRD would prune", name)
		}
	}
	phases := fmt.Sprint(statusProps["phase"].(map[string]any)["enum"])
	for _, p := range []string{operator.PhasePublished, operator.PhaseInReview, operator.PhaseRefused, operator.PhaseError} {
		if !strings.Contains(phases, p) {
			t.Errorf("phase %s is not in the CRD: %s", p, phases)
		}
	}

	// The example object is admitted by the schema.
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	if err := c.AddResource("urn:crd", schema); err != nil {
		t.Fatal(err)
	}
	compiled, err := c.Compile("urn:crd")
	if err != nil {
		t.Fatal(err)
	}
	example := decode(t, "../deploy/kubernetes/example-policy.yaml")[0]
	if err := compiled.Validate(example); err != nil {
		t.Errorf("the example object: %v", err)
	}
	if example["apiVersion"] != operator.Group+"/"+operator.Version || example["kind"] != "Policy" {
		t.Errorf("the example object is not of the CRD: %v %v", example["apiVersion"], example["kind"])
	}

	// The deployment: the role covers what the operator calls, and the
	// settings are options that exist.
	kinds := map[string]map[string]any{}
	for _, doc := range decode(t, "../deploy/kubernetes/operator.yaml") {
		kinds[doc["kind"].(string)] = doc
	}
	for _, kind := range []string{"ServiceAccount", "Role", "RoleBinding", "Deployment"} {
		if kinds[kind] == nil {
			t.Fatalf("operator.yaml has no %s", kind)
		}
	}
	allowed := map[string]bool{}
	for _, r := range kinds["Role"]["rules"].([]any) {
		rule := r.(map[string]any)
		for _, g := range rule["apiGroups"].([]any) {
			for _, res := range rule["resources"].([]any) {
				for _, v := range rule["verbs"].([]any) {
					allowed[fmt.Sprintf("%v/%v/%v", g, res, v)] = true
				}
			}
		}
	}
	for _, need := range []string{"policies/list", "policies/watch", "policies/status/patch"} {
		if !allowed[operator.Group+"/"+need] {
			t.Errorf("the role does not allow %s, which the operator calls", need)
		}
	}
	for rule := range allowed {
		if !strings.HasPrefix(rule, operator.Group+"/policies") {
			t.Errorf("the role allows %s, which the operator does not need", rule)
		}
	}
	options, err := config.Options()
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, o := range options {
		if o.Component == config.Operator {
			known[config.EnvName(o.Path)] = true
			known[config.EnvName(o.Path)+"_FILE"] = true
		}
	}
	container := kinds["Deployment"]["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	for _, e := range container["env"].([]any) {
		if name := e.(map[string]any)["name"].(string); !known[name] {
			t.Errorf("the deployment sets %s, which is not an option of the operator", name)
		}
	}
	if kinds["Deployment"]["spec"].(map[string]any)["replicas"] != json.Number("1") {
		t.Errorf("there is no leader election: one replica, not %v", kinds["Deployment"]["spec"].(map[string]any)["replicas"])
	}
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// decode reads the documents of a YAML file.
func decode(t *testing.T, file string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, part := range strings.Split("\n"+string(raw), "\n---") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		doc, err := spec.Decode(file+".yaml", []byte(part))
		if err != nil {
			t.Fatal(err)
		}
		if m, ok := doc.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// The order in which objects are created does not matter in the end: a
// policy that refers to one that is not there yet is refused, and a later
// pass publishes it.
func TestOperatorPublishesAReferenceOnceItsTargetExists(t *testing.T) {
	w := start(t, []string{"PM_STUDIO_AUTH_TOKEN=" + studioToken}, studioToken)
	gate := `document:
  id: release-gate
  scope: { kind: deployment }
  inputSchema:
    type: object
    required: [hourUtc]
    properties:
      hourUtc: { type: integer, minimum: 0, maximum: 23 }
  language: cel@1
  outcomeType: { kind: enum, values: [HOLD] }
  body:
    kind: ruleSet
    combinator: first-match
    rules:
      - { kind: policy, id: freeze, policy: maintenance-window, use: rules }
  default: none
  onIndeterminate: { outcome: HOLD, reason: "Cannot tell, holding" }
  mode: enforce
`
	w.apply("policies", "gate", gate)
	st := w.eventually("the reference to nothing to be refused", "policies", "gate", func(st operator.Status) bool { return st.Phase == operator.PhaseRefused })
	if !strings.Contains(st.Message, "maintenance-window") {
		t.Errorf("the status names what is missing: %+v", st)
	}
	w.apply("policies", "window", window("maintenance-window", 22))
	w.eventually("the target", "policies", "window", published(1))
	w.eventually("the policy that refers to it, at a later pass", "policies", "gate", published(1))
}
