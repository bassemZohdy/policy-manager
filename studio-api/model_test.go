package studio

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/spec"
)

// guard is a small guardrail policy with the given id and extra rules.
func guard(t *testing.T, id string, change func(doc map[string]any)) map[string]any {
	t.Helper()
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	doc["id"] = id
	if change != nil {
		change(doc)
	}
	return doc
}

// save stores a document as the draft of its policy, new or not, and
// returns the status and the validation issues as "CODE path".
func save(t *testing.T, c client, doc map[string]any) (int, []string) {
	t.Helper()
	id := doc["id"].(string)
	path, method, body := "/v1/policies", "POST", map[string]any{"document": doc}
	if s, m, _, _ := c.do("GET", "/v1/policies/"+id+"/draft", nil); s == 200 {
		path, method, body["revision"] = "/v1/policies/"+id+"/draft", "PUT", m["revision"]
	}
	s, m, _, raw := c.do(method, path, body)
	if s != 200 && s != 201 {
		t.Fatalf("save %s: %d %s", id, s, raw)
	}
	var issues []string
	for _, i := range m["validation"].(map[string]any)["issues"].([]any) {
		i := i.(map[string]any)
		issues = append(issues, fmt.Sprintf("%v %v", i["code"], i["path"]))
	}
	return s, issues
}

func publishIt(t *testing.T, c client, id string) (int, map[string]any) {
	t.Helper()
	s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/publish", nil)
	return s, m
}

func mustPublish(t *testing.T, c client, doc map[string]any) int {
	t.Helper()
	if _, issues := save(t, c, doc); strings.Contains(strings.Join(issues, "\n"), "REFERENCE") || strings.Contains(strings.Join(issues, "\n"), "OUTCOME_TYPE_NOT") {
		t.Fatalf("%s: %v", doc["id"], issues)
	}
	s, m := publishIt(t, c, doc["id"].(string))
	if s != 201 {
		t.Fatalf("publish %s: %d %v", doc["id"], s, m)
	}
	return int(m["version"].(float64))
}

func refTo(id, policy string) map[string]any {
	return map[string]any{"id": id, "kind": "policy", "policy": policy, "use": "rules"}
}

func addRule(doc map[string]any, rule map[string]any) {
	body := doc["body"].(map[string]any)
	body["rules"] = append(body["rules"].([]any), rule)
}

// FR-1.9, ADR-028: an outcome type has a name, a policy names it, and a
// published version carries the definition it was published with.
func TestSharedOutcomeTypes(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store)
		decision := map[string]any{"description": "Allow, deny or change", "kind": "enum", "values": []string{"ALLOW", "DENY", "MODIFY"}, "closed": "DENY", "open": "ALLOW"}
		s, m, _, raw := c.do("PUT", "/v1/outcome-types/decision", decision)
		if s != 200 || m["name"] != "decision" {
			t.Fatalf("put: %d %s", s, raw)
		}
		conforms(t, "outcome type", api+"OutcomeType", raw)
		if s, _, _, raw := c.do("PUT", "/v1/outcome-types/fee", map[string]any{"name": "fee", "kind": "value", "schema": map[string]any{"type": "number", "minimum": 0}}); s != 200 {
			t.Fatalf("put fee: %d %s", s, raw)
		}
		for name, tc := range map[string]struct {
			path string
			body map[string]any
			want string
		}{
			"a name that is no id":          {"/v1/outcome-types/Not-A-Name", decision, "lower-case"},
			"a name that differs":           {"/v1/outcome-types/other", map[string]any{"name": "decision", "kind": "enum", "values": []string{"A"}}, "the address says"},
			"no kind":                       {"/v1/outcome-types/x", map[string]any{"values": []string{"A"}}, "kind is"},
			"an enum without values":        {"/v1/outcome-types/x", map[string]any{"kind": "enum"}, "not valid"},
			"a value written in lower case": {"/v1/outcome-types/x", map[string]any{"kind": "enum", "values": []string{"allow"}}, "not valid"},
			"closed that is no value":       {"/v1/outcome-types/x", map[string]any{"kind": "enum", "values": []string{"A", "B"}, "closed": "C"}, "closed value C"},
			"closed equal to open":          {"/v1/outcome-types/x", map[string]any{"kind": "enum", "values": []string{"A", "B"}, "closed": "A", "open": "A"}, "different values"},
			"an enum with a schema":         {"/v1/outcome-types/x", map[string]any{"kind": "enum", "values": []string{"A"}, "schema": map[string]any{"type": "string"}}, "an enum has"},
			"a value without a schema":      {"/v1/outcome-types/x", map[string]any{"kind": "value"}, "not valid"},
			"a schema that is none":         {"/v1/outcome-types/x", map[string]any{"kind": "value", "schema": map[string]any{"type": "no-such-type"}}, "not a valid JSON Schema"},
			"a schema that points away":     {"/v1/outcome-types/x", map[string]any{"kind": "value", "schema": map[string]any{"$ref": "https://example.org/x.json"}}, "not a valid JSON Schema"},
			"a field nobody knows":          {"/v1/outcome-types/x", map[string]any{"kind": "enum", "values": []string{"A"}, "extra": 1}, "not valid"},
		} {
			s, m, _, raw := c.do("PUT", tc.path, tc.body)
			if s != 400 || !strings.Contains(fmt.Sprint(m), tc.want) {
				t.Errorf("%s: %d %s", name, s, raw)
			}
			conforms(t, name, spec.ErrorSchema, raw)
		}
		_, m, _, raw = c.do("GET", "/v1/outcome-types", nil)
		conforms(t, "outcome types", "studio-api.openapi.yaml#/paths/~1v1~1outcome-types/get/responses/200/content/application~1json/schema", raw)
		if list := m["outcomeTypes"].([]any); len(list) != 2 || list[0].(map[string]any)["name"] != "decision" || list[1].(map[string]any)["name"] != "fee" {
			t.Fatalf("list: %s", raw)
		}

		// A draft names the type; fail-closed and deny-overrides read the
		// definition they do not see in the document.
		named := guard(t, "named", func(doc map[string]any) {
			doc["outcomeType"] = map[string]any{"ref": "decision"}
			doc["onIndeterminate"] = "fail-closed"
		})
		if _, issues := save(t, c, named); len(issues) != 0 {
			t.Fatalf("a draft that names a shared type: %v", issues)
		}
		s, m, _, _ = c.do("POST", "/v1/test-run", map[string]any{"document": named, "input": map[string]any{"tool": "send_email", "recipientDomain": "elsewhere.org"}})
		if s != 200 || m["output"].(map[string]any)["outcome"] != "DENY" {
			t.Fatalf("test run with a named type: %d %v", s, m)
		}
		unknown := guard(t, "unknown-type", func(doc map[string]any) { doc["outcomeType"] = map[string]any{"ref": "nothing"} })
		if _, issues := save(t, c, unknown); fmt.Sprint(issues) != "[OUTCOME_TYPE_NOT_FOUND /outcomeType/ref]" {
			t.Fatalf("a draft that names an unknown type: %v", issues)
		}
		if s, m := publishIt(t, c, "unknown-type"); s != 422 {
			t.Fatalf("publishing it: %d %v", s, m)
		}
		wrong := guard(t, "wrong-outcome", func(doc map[string]any) {
			doc["outcomeType"] = map[string]any{"ref": "decision"}
			doc["default"] = map[string]any{"outcome": "MAYBE"}
		})
		if _, issues := save(t, c, wrong); fmt.Sprint(issues) != "[INVALID_OUTCOME /default/outcome]" {
			t.Fatalf("an outcome the shared type does not have: %v", issues)
		}

		// Publishing writes the definition next to the name.
		if v := mustPublish(t, c, named); v != 1 {
			t.Fatalf("version %d", v)
		}
		pinned := func(version int) string {
			t.Helper()
			_, m, _, _ := c.do("GET", fmt.Sprintf("/v1/policies/named/versions/%d", version), nil)
			return string(mustJSON(t, m["document"].(map[string]any)["outcomeType"]))
		}
		want1 := `{"closed":"DENY","kind":"enum","open":"ALLOW","ref":"decision","values":["ALLOW","DENY","MODIFY"]}`
		if got := pinned(1); got != want1 {
			t.Fatalf("version 1 carries %s", got)
		}

		// The shared type changes. Version 1 keeps what it was published
		// with, and so does the bundle; the next publish takes the new one.
		decision["values"] = []string{"ALLOW", "DENY", "MODIFY", "REVIEW"}
		if s, _, _, raw := c.do("PUT", "/v1/outcome-types/decision", decision); s != 200 {
			t.Fatalf("replace: %d %s", s, raw)
		}
		if got := pinned(1); got != want1 {
			t.Fatalf("version 1 changed with the shared type: %s", got)
		}
		// The draft made from version 1 still has the old definition
		// written in it: the shared type is used, and the author is told.
		_, m, _, _ = c.do("GET", "/v1/policies/named/draft", nil)
		again := m["document"].(map[string]any)
		again["default"] = map[string]any{"outcome": "REVIEW"}
		delete(again, "version")
		if _, issues := save(t, c, again); fmt.Sprint(issues) != "[OUTCOME_TYPE_REPLACED /outcomeType]" {
			t.Fatalf("a draft with an older definition: %v", issues)
		}
		if v := mustPublish(t, c, again); v != 2 {
			t.Fatalf("version %d", v)
		}
		if got := pinned(2); got != `{"closed":"DENY","kind":"enum","open":"ALLOW","ref":"decision","values":["ALLOW","DENY","MODIFY","REVIEW"]}` {
			t.Fatalf("version 2 carries %s", got)
		}
		if b := bundleOf(t, c, ""); b.status != 200 || b.versions["named"] != 2 {
			t.Fatalf("the bundle with pinned types: %d %v", b.status, b.versions)
		}

		// Removing the type leaves the versions alone and stops drafts
		// that only name it.
		if s, _, _, _ := c.do("DELETE", "/v1/outcome-types/decision", nil); s != 204 {
			t.Fatalf("delete: %d", s)
		}
		if s, _, _, _ := c.do("DELETE", "/v1/outcome-types/decision", nil); s != 404 {
			t.Fatalf("delete again: %d", s)
		}
		if _, issues := save(t, c, named); fmt.Sprint(issues) != "[OUTCOME_TYPE_NOT_FOUND /outcomeType/ref]" {
			t.Fatalf("a draft that names a removed type: %v", issues)
		}
		s, m, _, _ = c.do("POST", "/v1/test-run", map[string]any{"document": mustVersion(t, c, "named", 2), "input": map[string]any{"tool": "search"}})
		if s != 200 || m["output"].(map[string]any)["outcome"] != "REVIEW" {
			t.Fatalf("a version outlives its shared type: %d %v", s, m)
		}

		_, m, _, _ = c.do("GET", "/v1/audit?limit=100", nil)
		var actions []string
		for _, e := range m["entries"].([]any) {
			if a := e.(map[string]any)["action"].(string); strings.HasPrefix(a, "outcome-type.") {
				actions = append([]string{a + " " + fmt.Sprint(e.(map[string]any)["details"].(map[string]any)["outcomeType"])}, actions...)
			}
		}
		if got := strings.Join(actions, ", "); got != "outcome-type.save decision, outcome-type.save fee, outcome-type.save decision, outcome-type.delete decision" {
			t.Fatalf("audit: %s", got)
		}
	})
}

func mustVersion(t *testing.T, c client, id string, version int) map[string]any {
	t.Helper()
	s, m, _, raw := c.do("GET", fmt.Sprintf("/v1/policies/%s/versions/%d", id, version), nil)
	if s != 200 {
		t.Fatalf("version %s@%d: %d %s", id, version, s, raw)
	}
	return m["document"].(map[string]any)
}

// Shared outcome types are configuration: reading needs 'read', changing
// needs 'configure' without a namespace limit.
func TestOutcomeTypesNeedConfigure(t *testing.T) {
	iss, c := newOIDCStudio(t, withNamespaces(t))
	body := map[string]any{"kind": "enum", "values": []string{"YES", "NO"}}
	for who, as := range map[string]client{"an author": c.as(iss, "dana", "author"), "a publisher": c.as(iss, "pat", "publisher"), "an admin of one namespace": c.as(iss, "al", "admin@security")} {
		if s, m, _, _ := as.do("PUT", "/v1/outcome-types/answer", body); s != 403 {
			t.Errorf("%s stores a type: %d %v", who, s, m)
		}
		if s, m, _, _ := as.do("DELETE", "/v1/outcome-types/answer", nil); s != 403 {
			t.Errorf("%s removes a type: %d %v", who, s, m)
		}
	}
	if s, m, _, _ := c.as(iss, "ada", "admin").do("PUT", "/v1/outcome-types/answer", body); s != 200 {
		t.Fatalf("an admin stores a type: %d %v", s, m)
	}
	if s, m, _, _ := c.as(iss, "dana", "author@security").do("GET", "/v1/outcome-types", nil); s != 200 || len(m["outcomeTypes"].([]any)) != 1 {
		t.Fatalf("an author of a namespace reads the types: %d %v", s, m)
	}
}

// FR-1.10: a policy refers to another policy, is evaluated with the
// other's result, and what cannot run together is refused.
func TestReferencesBetweenPolicies(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		_, c := newStudio(t, store, "PM_STUDIO_ENVIRONMENTS=dev,prod")
		email := map[string]any{"tool": "send_email", "recipientDomain": "elsewhere.org"}
		team := guard(t, "team", func(doc map[string]any) {
			doc["body"].(map[string]any)["rules"] = []any{
				refTo("company", "company-rules"),
				map[string]any{"id": "search-is-fine", "when": `input.tool == "search"`, "then": map[string]any{"outcome": "ALLOW", "reason": "Search is fine"}},
			}
		})

		// The other policy is not there yet.
		if _, issues := save(t, c, team); fmt.Sprint(issues) != "[REFERENCE_NOT_FOUND /body/rules/0/policy]" {
			t.Fatalf("a reference to a policy that does not exist: %v", issues)
		}
		if s, m := publishIt(t, c, "team"); s != 422 || !strings.Contains(fmt.Sprint(m), "published to the same environment first") {
			t.Fatalf("publishing it: %d %v", s, m)
		}
		// A draft of the other policy is not enough.
		company := guard(t, "company-rules", nil)
		save(t, c, company)
		if _, issues := save(t, c, team); fmt.Sprint(issues) != "[REFERENCE_NOT_FOUND /body/rules/0/policy]" {
			t.Fatalf("a reference to a policy that is only a draft: %v", issues)
		}
		mustPublish(t, c, company)
		if _, issues := save(t, c, team); len(issues) != 0 {
			t.Fatalf("a reference to a published policy: %v", issues)
		}

		// The test run evaluates the other policy and shows it.
		s, m, _, raw := c.do("POST", "/v1/test-run", map[string]any{"document": team, "input": email})
		out, _ := m["output"].(map[string]any)
		if s != 200 || out["outcome"] != "DENY" || out["reason"] != "External email is not allowed" {
			t.Fatalf("test run: %d %s", s, raw)
		}
		conforms(t, "an output with a reference", spec.OutputSchema, mustJSON(t, out))
		node := out["trace"].(map[string]any)["evaluated"].([]any)[0].(map[string]any)
		if node["rule"] != "company" || node["policy"] != "company-rules" || node["version"] != float64(1) || node["status"] != "FIRED" || len(node["evaluated"].([]any)) == 0 {
			t.Fatalf("the trace of a reference: %v", node)
		}
		if len(out["obligations"].([]any)) != 1 {
			t.Fatalf("the obligations of the other policy come along: %v", out["obligations"])
		}
		mustPublish(t, c, team)

		// A cycle is refused, at validation and at publish.
		back := guard(t, "company-rules", func(doc map[string]any) { addRule(doc, refTo("back", "team")) })
		if _, issues := save(t, c, back); fmt.Sprint(issues) != "[REFERENCE_CYCLE /body/rules/2/policy]" {
			t.Fatalf("a cycle: %v", issues)
		}
		s, m = publishIt(t, c, "company-rules")
		if s != 422 || !strings.Contains(fmt.Sprint(m), "company-rules refers to team refers to company-rules") {
			t.Fatalf("publishing a cycle: %d %v", s, m)
		}
		itself := guard(t, "company-rules", func(doc map[string]any) { addRule(doc, refTo("me", "company-rules")) })
		if _, issues := save(t, c, itself); fmt.Sprint(issues) != "[REFERENCE_CYCLE /body/rules/2/policy]" {
			t.Fatalf("a policy that refers to itself: %v", issues)
		}

		// The other policy cannot change its outcome type under the
		// policies that refer to it.
		other := guard(t, "company-rules", func(doc map[string]any) {
			doc["outcomeType"].(map[string]any)["values"] = []any{"ALLOW", "DENY", "MODIFY", "REVIEW"}
		})
		save(t, c, other)
		s, m = publishIt(t, c, "company-rules")
		if s != 409 || !strings.Contains(fmt.Sprint(m), "cannot run together") || !strings.Contains(fmt.Sprint(m), "different outcome type") {
			t.Fatalf("changing the outcome type under a reference: %d %v", s, m)
		}
		conforms(t, "conflict", spec.ErrorSchema, mustJSON(t, m))
		// A policy with another outcome type cannot be referred to.
		fee := example(t, "business-rule-transfer-fee.yaml")
		delete(fee, "version")
		mustPublish(t, c, fee)
		mixed := guard(t, "mixed", func(doc map[string]any) { addRule(doc, refTo("fee", fee["id"].(string))) })
		if _, issues := save(t, c, mixed); fmt.Sprint(issues) != "[REFERENCE_OUTCOME_TYPE /body/rules/2/policy]" {
			t.Fatalf("a reference to a policy with another outcome type: %v", issues)
		}
		// Advice does not become a verdict by reference.
		advice := guard(t, "advice", func(doc map[string]any) { doc["mode"] = "advisory" })
		mustPublish(t, c, advice)
		enforcing := guard(t, "enforcing", func(doc map[string]any) { addRule(doc, refTo("hint", "advice")) })
		if _, issues := save(t, c, enforcing); fmt.Sprint(issues) != "[REFERENCE_MODE /body/rules/2/policy]" {
			t.Fatalf("an enforcing policy that refers to an advisory one: %v", issues)
		}

		// A promotion needs the other policy in the target environment.
		s, m, _, _ = c.do("POST", "/v1/policies/team/promote", map[string]any{"version": 1, "environment": "prod"})
		if s != 409 || !strings.Contains(fmt.Sprint(m), "company-rules is not active here") {
			t.Fatalf("promoting a policy before the one it refers to: %d %v", s, m)
		}
		for _, id := range []string{"company-rules", "team"} {
			if s, m, _, _ := c.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 1, "environment": "prod"}); s != 200 {
				t.Fatalf("promote %s: %d %v", id, s, m)
			}
		}
		// The bundle Verdict gets holds both, and loads.
		if b := bundleOf(t, c, "prod"); b.status != 200 || b.versions["team"] != 1 || b.versions["company-rules"] != 1 {
			t.Fatalf("the bundle of prod: %d %v", b.status, b.versions)
		}

		// A new version of the other policy changes what the referring
		// policy decides, without a new version of it.
		stricter := guard(t, "company-rules", func(doc map[string]any) {
			addRule(doc, map[string]any{"id": "no-search", "when": `input.tool == "search"`, "then": map[string]any{"outcome": "DENY", "reason": "Search is off"}})
		})
		if v := mustPublish(t, c, stricter); v != 2 {
			t.Fatalf("version %d", v)
		}
		s, m, _, _ = c.do("POST", "/v1/test-run", map[string]any{"document": mustVersion(t, c, "team", 1), "input": map[string]any{"tool": "search"}})
		out = m["output"].(map[string]any)
		if s != 200 || out["outcome"] != "DENY" || out["trace"].(map[string]any)["evaluated"].([]any)[0].(map[string]any)["version"] != float64(2) {
			t.Fatalf("after a new version of the other policy: %d %v", s, out)
		}
	})
}

// A policy refers to policies of its own namespace and to policies
// without one (ADR-024).
func TestReferencesStayInTheNamespace(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore(), withNamespaces(t))
	inNamespace := func(id, ns string, refs ...string) map[string]any {
		return guard(t, id, func(doc map[string]any) {
			if ns != "" {
				doc["namespace"] = ns
			}
			doc["default"] = map[string]any{"outcome": "DENY"}
			doc["onIndeterminate"] = map[string]any{"outcome": "DENY"}
			for _, r := range refs {
				addRule(doc, refTo("uses-"+r, r))
			}
		})
	}
	mustPublish(t, c, inNamespace("shared", ""))
	mustPublish(t, c, inNamespace("sec-base", "security"))
	mustPublish(t, c, inNamespace("price-base", "pricing"))
	for name, tc := range map[string]struct {
		doc  map[string]any
		want string
	}{
		"its own namespace and a shared policy": {inNamespace("sec-team", "security", "sec-base", "shared"), "[]"},
		"another namespace":                     {inNamespace("sec-other", "security", "price-base"), "[REFERENCE_NAMESPACE /body]"},
		"a shared policy to a namespace":        {inNamespace("shared-two", "", "sec-base"), "[REFERENCE_NAMESPACE /body]"},
	} {
		if _, issues := save(t, c, tc.doc); fmt.Sprint(issues) != tc.want {
			t.Errorf("%s: %v, want %s", name, issues, tc.want)
		}
	}
}

// FR-4.8: escalate is a status of its own, in the test run and in saved
// test cases.
func TestEscalate(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	doc := guard(t, "escalating", func(doc map[string]any) { doc["onIndeterminate"] = "escalate" })
	if _, issues := save(t, c, doc); len(issues) != 0 {
		t.Fatalf("escalate: %v", issues)
	}
	s, m, _, raw := c.do("POST", "/v1/test-run", map[string]any{"document": doc, "input": map[string]any{"tool": 42}})
	out, _ := m["output"].(map[string]any)
	if s != 200 || out["status"] != "ESCALATE" || out["outcome"] != nil || !strings.Contains(fmt.Sprint(out["reason"]), "escalated") {
		t.Fatalf("test run: %d %s", s, raw)
	}
	conforms(t, "an escalated output", spec.OutputSchema, mustJSON(t, out))
	if out["trace"].(map[string]any)["indeterminate"].(map[string]any)["cause"] != "INVALID_INPUT" {
		t.Fatalf("the cause is kept: %v", out["trace"])
	}
	cases := map[string]any{"tests": []any{
		map[string]any{"name": "a broken request is escalated", "input": map[string]any{"tool": 42}, "expect": map[string]any{"status": "ESCALATE"}},
		map[string]any{"name": "a good request is decided", "input": map[string]any{"tool": "search"}, "expect": map[string]any{"status": "FIRED", "outcome": "ALLOW"}},
	}}
	if s, m, _, _ := c.do("PUT", "/v1/policies/escalating/tests", cases); s != 200 {
		t.Fatalf("saving the cases: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/policies/escalating/tests/run", nil); s != 200 || m["passed"] != true {
		t.Fatalf("running the cases: %d %v", s, m)
	}
	if s, m := publishIt(t, c, "escalating"); s != 201 {
		t.Fatalf("publish: %d %v", s, m)
	}
	// A namespace that requires an outcome when a policy cannot be
	// evaluated does not accept escalate.
	_, ns := newStudio(t, NewMemoryStore(), withNamespaces(t))
	strict := guard(t, "strict", func(doc map[string]any) {
		doc["namespace"] = "security"
		doc["default"] = map[string]any{"outcome": "DENY"}
		doc["onIndeterminate"] = "escalate"
	})
	if _, issues := save(t, ns, strict); fmt.Sprint(issues) != "[NAMESPACE_CONSTRAINT /onIndeterminate]" {
		t.Fatalf("escalate in a namespace that requires DENY: %v", issues)
	}
}
