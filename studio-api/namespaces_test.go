package studio

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/spec"
)

const namespacesFile = `
namespaces:
  - id: security
    description: Guardrails owned by the security team
    constraints:
      defaultOutcome: [DENY]
      indeterminateOutcome: [DENY]
      modes: [enforce, shadow]
  - id: pricing
`

func withNamespaces(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "namespaces.yaml")
	if err := os.WriteFile(file, []byte(namespacesFile), 0o600); err != nil {
		t.Fatal(err)
	}
	return "PM_STUDIO_NAMESPACES_FILE=" + file
}

// issuesOf validates a document and returns "CODE path" of every error.
func issuesOf(t *testing.T, c client, doc map[string]any) []string {
	t.Helper()
	s, m, _, _ := c.do("POST", "/v1/validate", map[string]any{"document": doc})
	if s != 200 {
		t.Fatalf("validate: %d %v", s, m)
	}
	out := []string{}
	for _, i := range m["issues"].([]any) {
		i := i.(map[string]any)
		if i["severity"] == "error" {
			out = append(out, fmt.Sprintf("%v %v", i["code"], i["path"]))
		}
	}
	return out
}

// FR-7.8: what a namespace requires is checked with every validation, and
// a policy that does not meet it cannot be published.
func TestNamespaceConstraintStopsAPublish(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, withNamespaces(t))
		doc := example(t, "guardrail-agent-tool.yaml") // default ALLOW, fail-closed (DENY)
		delete(doc, "version")
		doc["namespace"] = "security"
		if got := fmt.Sprint(issuesOf(t, c, doc)); got != "[NAMESPACE_CONSTRAINT /default/outcome]" {
			t.Fatalf("the wrong default must be an error: %s", got)
		}
		s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": doc})
		if s != 201 || m["validation"].(map[string]any)["valid"] != false {
			t.Fatalf("the draft is stored, and invalid: %d %v", s, m)
		}
		id := doc["id"].(string)
		s, m, _, _ = c.do("POST", "/v1/policies/"+id+"/publish", nil)
		if s != 422 || code(m) != CodeInvalid || !strings.Contains(fmt.Sprint(m), "namespace security requires the default outcome DENY") {
			t.Fatalf("publishing with the wrong default must be refused: %d %v", s, m)
		}
		if s, _, _, _ := c.do("GET", "/v1/bundles/latest", nil); s != 404 {
			t.Errorf("nothing was published, so there is no bundle: %d", s)
		}

		// Every way of not answering DENY when it matters.
		variant := func(change func(d map[string]any)) string {
			d := example(t, "guardrail-agent-tool.yaml")
			delete(d, "version")
			d["namespace"] = "security"
			d["default"] = map[string]any{"outcome": "DENY"}
			change(d)
			return fmt.Sprint(issuesOf(t, c, d))
		}
		for name, tc := range map[string]struct {
			change func(d map[string]any)
			want   string
		}{
			"meets everything":        {func(d map[string]any) {}, "[]"},
			"an explicit DENY":        {func(d map[string]any) { d["onIndeterminate"] = map[string]any{"outcome": "DENY"} }, "[]"},
			"shadow is allowed":       {func(d map[string]any) { d["mode"] = "shadow" }, "[]"},
			"fail-open":               {func(d map[string]any) { d["onIndeterminate"] = "fail-open" }, "[NAMESPACE_CONSTRAINT /onIndeterminate]"},
			"an explicit ALLOW":       {func(d map[string]any) { d["onIndeterminate"] = map[string]any{"outcome": "ALLOW"} }, "[NAMESPACE_CONSTRAINT /onIndeterminate]"},
			"error is not an outcome": {func(d map[string]any) { d["onIndeterminate"] = "error" }, "[NAMESPACE_CONSTRAINT /onIndeterminate]"},
			"advisory is not allowed": {func(d map[string]any) { d["mode"] = "advisory" }, "[NAMESPACE_CONSTRAINT /mode]"},
			"a namespace without any": {func(d map[string]any) { d["namespace"] = "pricing"; d["default"] = map[string]any{"outcome": "ALLOW"} }, "[]"},
			"no namespace":            {func(d map[string]any) { delete(d, "namespace"); d["default"] = map[string]any{"outcome": "ALLOW"} }, "[]"},
			"a namespace of nobody":   {func(d map[string]any) { d["namespace"] = "finance" }, "[UNKNOWN_NAMESPACE /namespace]"},
			"both constraints at once": {func(d map[string]any) {
				d["default"] = map[string]any{"outcome": "ALLOW"}
				d["onIndeterminate"] = "fail-open"
			}, "[NAMESPACE_CONSTRAINT /default/outcome NAMESPACE_CONSTRAINT /onIndeterminate]"},
		} {
			if got := variant(tc.change); got != tc.want {
				t.Errorf("%s: %s, want %s", name, got, tc.want)
			}
		}

		// Corrected, it publishes, and the namespace is in the summary
		// and in the bundle.
		_, m, _, _ = c.do("GET", "/v1/policies/"+id+"/draft", nil)
		fixed := m["document"].(map[string]any)
		fixed["default"] = map[string]any{"outcome": "DENY"}
		if s, m, _, _ := c.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": fixed, "revision": m["revision"]}); s != 200 || m["validation"].(map[string]any)["valid"] != true {
			t.Fatalf("save the corrected draft: %d %v", s, m)
		}
		if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil); s != 201 {
			t.Fatalf("publish the corrected draft: %d %v", s, m)
		}
		_, m, _, raw := c.do("GET", "/v1/policies/"+id, nil)
		if m["namespace"] != "security" {
			t.Errorf("summary: %v", m)
		}
		conforms(t, "summary", api+"PolicySummary", raw)
		if b := bundleOf(t, c, ""); b.status != 200 || b.versions[id] != 1 {
			t.Errorf("the bundle holds the policy: %+v", b)
		}

		// The namespace of a policy does not change.
		_, m, _, _ = c.do("GET", "/v1/policies/"+id+"/draft", nil)
		moved := m["document"].(map[string]any)
		for _, to := range []any{"pricing", nil} {
			if to == nil {
				delete(moved, "namespace")
			} else {
				moved["namespace"] = to
			}
			if s, m, _, _ := c.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": moved}); s != 400 || !strings.Contains(fmt.Sprint(m), "must stay 'security'") {
				t.Errorf("moving to %v: %d %v", to, s, m)
			}
		}

		// The list can be asked for one namespace.
		other := example(t, "authorization-records-access.yaml")
		delete(other, "version")
		if s, m, _, _ := c.do("POST", "/v1/policies", map[string]any{"document": other}); s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}
		for query, want := range map[string]int{"": 2, "?namespace=security": 1, "?namespace=pricing": 0, "?namespace=": 1} {
			if _, m, _, _ := c.do("GET", "/v1/policies"+query, nil); len(m["policies"].([]any)) != want {
				t.Errorf("list %q: %d policies, want %d", query, len(m["policies"].([]any)), want)
			}
		}
		s, m, _, raw = c.do("GET", "/v1/namespaces", nil)
		if s != 200 || len(m["namespaces"].([]any)) != 2 {
			t.Errorf("namespaces: %d %v", s, m)
		}
		conforms(t, "namespaces", "studio-api.openapi.yaml#/paths/~1v1~1namespaces/get/responses/200/content/application~1json/schema", raw)
	})
}

// A Studio without a namespaces file has none, and says so.
func TestNoNamespacesConfigured(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	doc["namespace"] = "security"
	s, m, _, _ := c.do("POST", "/v1/validate", map[string]any{"document": doc})
	if s != 200 || m["valid"] != false || !strings.Contains(fmt.Sprint(m), "studio.namespaces.file is not set") {
		t.Errorf("%d %v", s, m)
	}
	if s, m, _, _ := c.do("GET", "/v1/namespaces", nil); s != 200 || len(m["namespaces"].([]any)) != 0 {
		t.Errorf("namespaces: %d %v", s, m)
	}
}

func TestNamespacesFileIsChecked(t *testing.T) {
	for name, tc := range map[string]struct{ file, want string }{
		"listed twice":       {"namespaces:\n  - id: a\n  - id: a\n", `namespace "a" is listed twice`},
		"unknown constraint": {"namespaces:\n  - id: a\n    constraints: { owner: required }\n", "additional properties 'owner' not allowed"},
		"bad id":             {"namespaces:\n  - id: Not_An_Id\n", "does not match"},
		"not a list":         {"namespaces: security\n", "does not match"},
	} {
		if _, err := ParseNamespaces("namespaces.yaml", []byte(tc.file)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The example in the repository is a valid file.
	raw, err := spec.Files.ReadFile("examples/namespaces.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if list, err := ParseNamespaces("namespaces.yaml", raw); err != nil || len(list) != 2 {
		t.Errorf("spec/examples/namespaces.yaml: %v %v", list, err)
	}
	// A file that cannot be read stops Studio at startup.
	if _, err := newStudioErr(t, "PM_STUDIO_NAMESPACES_FILE=/does/not/exist.yaml"); err == nil || !strings.Contains(err.Error(), "namespaces.file") {
		t.Errorf("a missing file: %v", err)
	}
}

// FR-2.17: a role can be limited to one namespace. It then reaches the
// policies of that namespace and nothing that is shared.
func TestRoleLimitedToANamespace(t *testing.T) {
	iss, c := newOIDCStudio(t, withNamespaces(t))
	admin := c.as(iss, "ada", "admin")
	secAuthor := c.as(iss, "dana", "author@security")
	secPublisher := c.as(iss, "sam", "publisher@security", "viewer@pricing")
	secReviewer := c.as(iss, "rae", "reviewer@security")
	make := func(as client, file, id, namespace string) (int, map[string]any) {
		doc := example(t, file)
		delete(doc, "version")
		doc["id"] = id
		if namespace != "" {
			doc["namespace"] = namespace
		}
		doc["default"] = map[string]any{"outcome": "DENY"}
		s, m, _, _ := as.do("POST", "/v1/policies", map[string]any{"document": doc})
		return s, m
	}
	for id, namespace := range map[string]string{"price-rule": "pricing", "shared-rule": ""} {
		if s, m := make(secAuthor, "guardrail-agent-tool.yaml", id, namespace); s != 403 || code(m) != "FORBIDDEN" {
			t.Errorf("an author of security cannot create %s: %d %v", id, s, m)
		}
		if s, m := make(admin, "guardrail-agent-tool.yaml", id, namespace); s != 201 {
			t.Fatalf("admin creates %s: %d %v", id, s, m)
		}
	}
	if s, m := make(secAuthor, "guardrail-agent-tool.yaml", "sec-rule", "security"); s != 201 {
		t.Fatalf("an author of security creates a policy there: %d %v", s, m)
	}

	ids := func(as client) string {
		_, m, _, _ := as.do("GET", "/v1/policies", nil)
		out := []string{}
		for _, p := range m["policies"].([]any) {
			out = append(out, p.(map[string]any)["id"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := ids(admin); got != "price-rule,sec-rule,shared-rule" {
		t.Errorf("admin sees %s", got)
	}
	if got := ids(secAuthor); got != "sec-rule" {
		t.Errorf("the author of security sees %s", got)
	}
	if got := ids(secPublisher); got != "price-rule,sec-rule" {
		t.Errorf("the publisher of security who views pricing sees %s", got)
	}

	for name, tc := range map[string]struct {
		as           client
		method, path string
		body         any
		want         int
	}{
		"read in the namespace":              {secAuthor, "GET", "/v1/policies/sec-rule/draft", nil, 200},
		"read elsewhere":                     {secAuthor, "GET", "/v1/policies/price-rule/draft", nil, 403},
		"read a policy without a namespace":  {secAuthor, "GET", "/v1/policies/shared-rule", nil, 403},
		"write elsewhere":                    {secAuthor, "DELETE", "/v1/policies/price-rule/draft", nil, 403},
		"an author cannot publish":           {secAuthor, "POST", "/v1/policies/sec-rule/publish", nil, 403},
		"a viewer of pricing reads there":    {secPublisher, "GET", "/v1/policies/price-rule/draft", nil, 200},
		"a viewer of pricing cannot publish": {secPublisher, "POST", "/v1/policies/price-rule/publish", nil, 403},
		"publish in the namespace":           {secPublisher, "POST", "/v1/policies/sec-rule/publish", nil, 201},
		"the whole audit log":                {secReviewer, "GET", "/v1/audit", nil, 403},
		"the audit log of its policy":        {secReviewer, "GET", "/v1/audit?policy=sec-rule", nil, 200},
		"the audit log of another policy":    {secReviewer, "GET", "/v1/audit?policy=price-rule", nil, 403},
		"a policy that does not exist":       {secAuthor, "GET", "/v1/policies/no-such-policy", nil, 404},
		"validate stores nothing":            {secAuthor, "POST", "/v1/validate", map[string]any{"document": map[string]any{}}, 200},
		"the namespaces":                     {secAuthor, "GET", "/v1/namespaces", nil, 200},
	} {
		if s, m, _, _ := tc.as.do(tc.method, tc.path, tc.body); s != tc.want {
			t.Errorf("%s: %d, want %d: %v", name, s, tc.want, m)
		}
	}
	// Shared things need a role without a limit.
	if s, m, _, _ := c.as(iss, "al", "admin@security").do("DELETE", "/v1/profiles/guardrail", nil); s != 403 || !strings.Contains(fmt.Sprint(m), "without a namespace limit") {
		t.Errorf("an admin of one namespace cannot change profiles: %d %v", s, m)
	}

	// The session says what holds where.
	s, m, _, raw := secPublisher.do("GET", "/v1/session", nil)
	if s != 200 || fmt.Sprint(m["roles"]) != "[publisher@security viewer@pricing]" || fmt.Sprint(m["permissions"]) != "[]" ||
		fmt.Sprint(m["namespacePermissions"]) != "map[pricing:[read] security:[publish read]]" {
		t.Errorf("session: %d %v", s, m)
	}
	conforms(t, "session", api+"Session", raw)
	// Values that are not a role, or not a namespace, are ignored.
	if _, m, _, _ := c.as(iss, "x", "author@", "author@Not A Namespace", "owner@security", "viewer").do("GET", "/v1/session", nil); fmt.Sprint(m["roles"]) != "[viewer]" {
		t.Errorf("roles: %v", m["roles"])
	}
}

func appendFile(t *testing.T, file, text string) {
	t.Helper()
	f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}
