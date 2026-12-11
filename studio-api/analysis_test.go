package studio

import (
	"testing"
)

// TestAnalysisWarnings: Studio reports rules that cannot do what was meant
// before publish (FR-2.10), as warnings, which never block a publish.
func TestAnalysisWarnings(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	base := func(body map[string]any) map[string]any {
		return map[string]any{
			"id": "tool-access", "scope": map[string]any{"kind": "agent-action"}, "language": "cel@1", "mode": "enforce",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"tool": map[string]any{"type": "string"}}},
			"outcomeType": map[string]any{"kind": "enum", "values": []any{"ALLOW", "DENY"}, "closed": "DENY", "open": "ALLOW"},
			"default":     map[string]any{"outcome": "ALLOW"}, "onIndeterminate": map[string]any{"outcome": "DENY"},
			"body": body,
		}
	}
	rule := func(id, when, outcome string) map[string]any {
		return map[string]any{"id": id, "when": when, "then": map[string]any{"outcome": outcome}}
	}
	row := func(id, when, outcome string) map[string]any {
		return map[string]any{"id": id, "when": map[string]any{"tool": when}, "then": map[string]any{"outcome": outcome}}
	}
	table := func(rows ...any) map[string]any {
		return map[string]any{"kind": "table", "hitPolicy": "unique", "columns": []any{map[string]any{"id": "tool"}}, "rows": rows}
	}
	cases := []struct {
		name string
		doc  map[string]any
		code string
		path string
	}{
		{"unreachable rule", base(map[string]any{"kind": "ruleSet", "combinator": "first-match", "rules": []any{
			rule("deny-delete", `input.tool == "delete_all"`, "DENY"), rule("allow-delete", `input.tool == "delete_all"`, "ALLOW")}}), "UNREACHABLE_RULE", "/body/rules/1"},
		{"rule that never matches", base(rule("never", `input.tool == "a" && input.tool == "b"`, "DENY")), "RULE_NEVER_MATCHES", "/body/when"},
		{"overlap", base(table(row("search", `input.tool == "search"`, "ALLOW"), row("read", `input.tool in ["search", "read"]`, "ALLOW"))), "OVERLAP", "/body/rows/1"},
		{"conflict", base(table(row("search", `input.tool == "search"`, "ALLOW"), row("read", `input.tool in ["search", "read"]`, "DENY"))), "CONFLICT", "/body/rows/1"},
	}
	for _, tc := range cases {
		s, m, _, raw := c.do("POST", "/v1/validate", map[string]any{"document": tc.doc})
		if s != 200 || m["valid"] != true {
			t.Fatalf("%s: a warning must leave the policy valid: %d %s", tc.name, s, raw)
		}
		conforms(t, tc.name, api+"Validation", raw)
		issues, _ := m["issues"].([]any)
		if len(issues) != 1 {
			t.Fatalf("%s: want one finding, got %s", tc.name, raw)
		}
		got := issues[0].(map[string]any)
		if got["severity"] != "warning" || got["code"] != tc.code || got["path"] != tc.path {
			t.Errorf("%s: got %v, want warning %s at %s", tc.name, got, tc.code, tc.path)
		}
	}

	// A draft with a warning is saved with it, and still publishes.
	s, m, _, raw := c.do("POST", "/v1/policies", map[string]any{"document": cases[0].doc})
	if s != 201 || m["validation"].(map[string]any)["valid"] != true || len(m["validation"].(map[string]any)["issues"].([]any)) != 1 {
		t.Fatalf("create: %d %s", s, raw)
	}
	if s, _, _, raw := c.do("POST", "/v1/policies/tool-access/publish", nil); s != 201 {
		t.Fatalf("a warning must not block a publish: %d %s", s, raw)
	}
}
