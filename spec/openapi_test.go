package spec

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// openAPIDocs are the OpenAPI documents this package checks.
var openAPIDocs = []string{"decision-api.openapi.yaml", "studio-api.openapi.yaml"}

func loadOpenAPI(t *testing.T, name string) map[string]any {
	t.Helper()
	doc, err := ReadDoc(name)
	if err != nil {
		t.Fatal(err)
	}
	return doc.(map[string]any)
}

// TestOpenAPIDocumentsAreValid validates each document against the OpenAPI
// 3.1 schema published by the OpenAPI Initiative (vendored in third_party).
func TestOpenAPIDocumentsAreValid(t *testing.T) {
	meta, err := Schema("third_party/openapi-3.1.schema.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range openAPIDocs {
		if err := meta.Validate(loadOpenAPI(t, name)); err != nil {
			t.Errorf("%s is not a valid OpenAPI 3.1 document: %v", name, err)
		}
	}
}

func pointerGet(doc any, pointer string) (any, bool) {
	cur := doc
	if pointer == "" {
		return cur, true
	}
	for _, tok := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
		if u, err := url.PathUnescape(tok); err == nil {
			tok = u
		}
		switch c := cur.(type) {
		case map[string]any:
			v, ok := c[tok]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(c) {
				return nil, false
			}
			cur = c[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

func walk(v any, pointer string, fn func(pointer string, obj map[string]any)) {
	switch c := v.(type) {
	case map[string]any:
		fn(pointer, c)
		keys := make([]string, 0, len(c))
		for k := range c {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			esc := strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
			walk(c[k], pointer+"/"+esc, fn)
		}
	case []any:
		for i, e := range c {
			walk(e, pointer+"/"+strconv.Itoa(i), fn)
		}
	}
}

// TestOpenAPIRefsResolve checks every $ref: an internal pointer must exist,
// and a file reference must name a contract file in this directory.
func TestOpenAPIRefsResolve(t *testing.T) {
	for _, name := range openAPIDocs {
		doc := loadOpenAPI(t, name)
		walk(doc, "", func(p string, obj map[string]any) {
			if strings.Contains(p, "/examples/") || strings.HasSuffix(p, "/example") {
				return
			}
			ref, ok := obj["$ref"].(string)
			if !ok {
				return
			}
			file, frag, _ := strings.Cut(ref, "#")
			target := any(doc)
			if file != "" {
				other, err := ReadDoc(file)
				if err != nil {
					t.Errorf("%s%s: $ref %q: %v", name, p, ref, err)
					return
				}
				target = other
			}
			if _, ok := pointerGet(target, frag); !ok {
				t.Errorf("%s%s: $ref %q does not resolve", name, p, ref)
			}
		})
	}
}

// TestOpenAPIExamplesMatchTheirSchemas validates every media-type example
// against the schema declared next to it, so the documented samples cannot
// drift from the contract.
func TestOpenAPIExamplesMatchTheirSchemas(t *testing.T) {
	for _, name := range openAPIDocs {
		doc := loadOpenAPI(t, name)
		checked := 0
		walk(doc, "", func(p string, obj map[string]any) {
			if strings.Contains(p, "/examples/") {
				return
			}
			examples, ok := obj["examples"].(map[string]any)
			if _, hasSchema := obj["schema"]; !ok || !hasSchema {
				return
			}
			s, err := Schema(name + "#" + p + "/schema")
			if err != nil {
				t.Errorf("%s%s: %v", name, p, err)
				return
			}
			for exName, ex := range examples {
				value, ok := ex.(map[string]any)["value"]
				if !ok {
					continue
				}
				checked++
				if err := s.Validate(value); err != nil {
					t.Errorf("%s%s example %q does not match its schema: %v", name, p, exName, err)
				}
			}
		})
		if checked == 0 {
			t.Errorf("%s has no examples to check", name)
		}
	}
}

type errorEntry struct {
	Code, Situation, Scope, GRPC string
	HTTP                         int
}

func loadErrorModel(t *testing.T) []errorEntry {
	t.Helper()
	doc, err := ReadDoc("error-model.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var out []errorEntry
	for _, e := range doc.(map[string]any)["errors"].([]any) {
		m := e.(map[string]any)
		status, err := strconv.Atoi(fmt.Sprint(m["http"]))
		if err != nil {
			t.Fatalf("error-model.yaml: bad http status for %v", m["code"])
		}
		out = append(out, errorEntry{
			Code: m["code"].(string), Situation: m["situation"].(string),
			Scope: m["scope"].(string), GRPC: m["grpc"].(string), HTTP: status,
		})
	}
	return out
}

// TestErrorModel checks the error model (TASK-003.2): the seven situations
// of ADR-016 are covered with the HTTP and gRPC codes the ADR fixes, the
// code list equals the enum in error.schema.json, and every decision or
// interface error is a documented response of POST /v1/decide.
func TestErrorModel(t *testing.T) {
	model := loadErrorModel(t)
	byCode := map[string]errorEntry{}
	for _, e := range model {
		if _, dup := byCode[e.Code]; dup {
			t.Errorf("duplicate error code %s", e.Code)
		}
		byCode[e.Code] = e
	}
	required := []errorEntry{
		{Code: "POLICY_NOT_FOUND", HTTP: 404, GRPC: "NOT_FOUND"},
		{Code: "VERSION_NOT_FOUND", HTTP: 404, GRPC: "NOT_FOUND"},
		{Code: "NO_BUNDLE", HTTP: 503, GRPC: "UNAVAILABLE"},
		{Code: "MALFORMED_REQUEST", HTTP: 400, GRPC: "INVALID_ARGUMENT"},
		{Code: "REQUEST_TOO_LARGE", HTTP: 413, GRPC: "RESOURCE_EXHAUSTED"},
		{Code: "UNAUTHENTICATED", HTTP: 401, GRPC: "UNAUTHENTICATED"},
		{Code: "ENDPOINT_DISABLED", HTTP: 404, GRPC: "UNIMPLEMENTED"},
	}
	for _, want := range required {
		got, ok := byCode[want.Code]
		if !ok {
			t.Errorf("error model lacks %s", want.Code)
			continue
		}
		if got.HTTP != want.HTTP || got.GRPC != want.GRPC {
			t.Errorf("%s maps to HTTP %d / gRPC %s, ADR-016 says %d / %s", want.Code, got.HTTP, got.GRPC, want.HTTP, want.GRPC)
		}
	}

	schemaDoc, err := ReadDoc(ErrorSchema)
	if err != nil {
		t.Fatal(err)
	}
	enum, _ := pointerGet(schemaDoc, "/properties/error/properties/code/enum")
	inSchema := map[string]bool{}
	for _, c := range enum.([]any) {
		inSchema[c.(string)] = true
		if _, ok := byCode[c.(string)]; !ok {
			t.Errorf("error.schema.json lists %s, which error-model.yaml does not map", c)
		}
	}
	for code := range byCode {
		if !inSchema[code] {
			t.Errorf("error-model.yaml maps %s, which error.schema.json does not list", code)
		}
	}

	api := loadOpenAPI(t, "decision-api.openapi.yaml")
	responses, ok := pointerGet(api, "/paths/~1v1~1decide/post/responses")
	if !ok {
		t.Fatal("decision API has no POST /v1/decide responses")
	}
	for _, e := range model {
		if e.Scope != "decision" && e.Scope != "interface" {
			continue
		}
		if _, ok := responses.(map[string]any)[strconv.Itoa(e.HTTP)]; !ok {
			t.Errorf("POST /v1/decide does not document HTTP %d for %s", e.HTTP, e.Code)
		}
	}
	for _, p := range []string{"/v1/decide", "/healthz", "/readyz", "/metrics"} {
		if _, ok := api["paths"].(map[string]any)[p]; !ok {
			t.Errorf("decision API lacks path %s", p)
		}
	}
}

// TestStudioAPICoversThePhase1UI reviews the Studio API against the
// Phase 1 UI tasks (TASK-003.5, FEAT-004.5): every operation the UI needs
// exists, and the bundle endpoint supports conditional requests.
func TestStudioAPICoversThePhase1UI(t *testing.T) {
	api := loadOpenAPI(t, "studio-api.openapi.yaml")
	ops := map[string]string{}
	for p, item := range api["paths"].(map[string]any) {
		for method, op := range item.(map[string]any) {
			if m, ok := op.(map[string]any); ok {
				if id, ok := m["operationId"].(string); ok {
					ops[id] = strings.ToUpper(method) + " " + p
				}
			}
		}
	}
	need := map[string]string{
		"listPolicies":     "policy list",
		"createPolicy":     "new policy",
		"listProfiles":     "editor from profiles",
		"getDraft":         "editor",
		"saveDraft":        "editor",
		"deleteDraft":      "draft CRUD",
		"validateDocument": "live validation and schema editor",
		"testRun":          "test console",
		"publishDraft":     "publish",
		"listVersions":     "history",
		"getVersion":       "history",
		"getPolicy":        "policy page",
		"getLatestBundle":  "bundle endpoint",
	}
	for id, why := range need {
		if _, ok := ops[id]; !ok {
			t.Errorf("the Studio API lacks the operation %s (%s)", id, why)
		}
	}
	bundle, _ := pointerGet(api, "/paths/~1v1~1bundles~1latest/get")
	responses := bundle.(map[string]any)["responses"].(map[string]any)
	if _, ok := responses["304"]; !ok {
		t.Error("the bundle endpoint must document 304 Not Modified")
	}
	if _, ok := pointerGet(responses, "/200/headers/ETag"); !ok {
		t.Error("the bundle endpoint must return an ETag")
	}
	if _, ok := pointerGet(api, "/paths/~1v1~1policies~1{id}~1publish/post/responses/422"); !ok {
		t.Error("publishing an invalid draft must be documented as refused (422)")
	}
	// Every error status used is one the error model maps.
	statuses := map[int]bool{}
	for _, e := range loadErrorModel(t) {
		statuses[e.HTTP] = true
	}
	walk(api["paths"], "", func(p string, obj map[string]any) {
		if !strings.HasSuffix(p, "/responses") {
			return
		}
		for code := range obj {
			n, err := strconv.Atoi(code)
			if err == nil && n >= 400 && !statuses[n] {
				t.Errorf("%s documents HTTP %d, which error-model.yaml does not map", p, n)
			}
		}
	})
}

// TestStudioOperationsNameAPermission: every operation of the management
// API that needs credentials names one permission of roles.yaml, and every
// permission and role there is used (FR-2.14, ADR-019).
func TestStudioOperationsNameAPermission(t *testing.T) {
	doc, err := ReadDoc("roles.yaml")
	if err != nil {
		t.Fatal(err)
	}
	roles := doc.(map[string]any)
	permissions := map[string]bool{}
	for _, p := range roles["permissions"].([]any) {
		permissions[p.(map[string]any)["id"].(string)] = false
	}
	for _, r := range roles["roles"].([]any) {
		m := r.(map[string]any)
		if len(m["permissions"].([]any)) == 0 {
			t.Errorf("role %s holds no permission", m["id"])
		}
		for _, p := range m["permissions"].([]any) {
			if _, ok := permissions[p.(string)]; !ok {
				t.Errorf("role %s holds the unknown permission %q", m["id"], p)
			}
		}
	}
	// These need valid credentials and nothing more.
	anyIdentity := map[string]bool{"getSession": true}
	api := loadOpenAPI(t, "studio-api.openapi.yaml")
	for p, item := range api["paths"].(map[string]any) {
		for method, raw := range item.(map[string]any) {
			op, ok := raw.(map[string]any)
			if !ok || op["operationId"] == nil {
				continue
			}
			id := op["operationId"].(string)
			perm, has := op["x-permission"].(string)
			_, ownSecurity := op["security"]
			switch {
			case ownSecurity && has:
				t.Errorf("%s (%s %s) is outside the management API's authentication and must not name a permission", id, method, p)
			case ownSecurity || anyIdentity[id]:
			case !has:
				t.Errorf("%s (%s %s) names no x-permission", id, method, p)
			default:
				if _, ok := permissions[perm]; !ok {
					t.Errorf("%s names the unknown permission %q", id, perm)
				}
				permissions[perm] = true
				if _, ok := pointerGet(op, "/responses/403"); !ok {
					t.Errorf("%s needs a permission and must document 403", id)
				}
			}
		}
	}
	for p, used := range permissions {
		if !used {
			t.Errorf("no operation needs the permission %q", p)
		}
	}
}
