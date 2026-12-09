package main

// Neutral condition corpus: 100 conditions described once, rendered into each
// candidate language by render.go. All rows evaluate against the same base
// input. Expectation is the reference semantics (errors surface, no silent
// nulls), which is what the task model needs for INDETERMINATE (ADR-011).

import "fmt"

type Node struct {
	Op   string `json:"op,omitempty"`
	Path string `json:"path,omitempty"`
	Lit  any    `json:"lit,omitempty"`
	Args []Node `json:"args,omitempty"`
}

type Cond struct {
	ID       string
	Category string
	Expr     Node
	Expect   string // "true", "false", "error"
}

func lit(v any) Node                { return Node{Op: "lit", Lit: v} }
func p(p string) Node               { return Node{Op: "path", Path: p} }
func cmp(op string, a, b Node) Node { return Node{Op: op, Args: []Node{a, b}} }
func arith(op string, a, b Node) Node {
	return Node{Op: op, Args: []Node{a, b}}
}
func logic(op string, args ...Node) Node { return Node{Op: op, Args: args} }
func not(a Node) Node                    { return Node{Op: "not", Args: []Node{a}} }
func has(path string) Node               { return Node{Op: "has", Path: path} }
func isNull(path string) Node            { return Node{Op: "isNull", Path: path} }
func lenEq(path string, n int) Node      { return Node{Op: "lenEq", Path: path, Lit: n} }
func inList(a Node, b any) Node {
	if n, ok := b.(Node); ok {
		return Node{Op: "in", Args: []Node{a, n}}
	}
	return Node{Op: "in", Args: []Node{a, lit(b)}}
}
func contains(s, sub Node) Node   { return Node{Op: "contains", Args: []Node{s, sub}} }
func startsWith(s, pre Node) Node { return Node{Op: "startsWith", Args: []Node{s, pre}} }
func endsWith(s, suf Node) Node   { return Node{Op: "endsWith", Args: []Node{s, suf}} }
func matches(s, re Node) Node     { return Node{Op: "matches", Args: []Node{s, re}} }

func c(id, cat string, expect string, expr Node) Cond {
	return Cond{ID: id, Category: cat, Expr: expr, Expect: expect}
}

func baseInput() map[string]any {
	return map[string]any{
		"user": map[string]any{
			"id":         "u-1",
			"age":        42,
			"role":       "admin",
			"email":      "ada@example.org",
			"domain":     "example.org",
			"active":     true,
			"verified":   false,
			"suspended":  false,
			"features":   []any{"export", "audit"},
			"created_at": 1700000000,
		},
		"action": "delete",
		"resource": map[string]any{
			"type":        "record",
			"owner":       "u-1",
			"sensitivity": "high",
			"tags":        []any{"phi", "pii"},
			"updated_at":  1700000100,
		},
		"quota": map[string]any{
			"used":  200,
			"limit": 1000,
			"rate":  0.05,
		},
		"meta": map[string]any{
			"note":       nil,
			"tags":       []any{"a", "b", "c"},
			"request_id": "r-1",
		},
	}
}

// user.mfa, user.missing and meta.extra are deliberately absent.

func BuildCorpus() []Cond {
	var conds []Cond
	age := p("user.age")
	add := func(cond Cond) { conds = append(conds, cond) }

	// F1 numeric comparisons (6)
	add(c("N01", "numeric comparison", "true", cmp("eq", age, lit(42))))
	add(c("N02", "numeric comparison", "false", cmp("ne", age, lit(42))))
	add(c("N03", "numeric comparison", "true", cmp("gt", age, lit(40))))
	add(c("N04", "numeric comparison", "true", cmp("gte", age, lit(42))))
	add(c("N05", "numeric comparison", "false", cmp("lt", age, lit(40))))
	add(c("N06", "numeric comparison", "true", cmp("lte", age, lit(42))))

	// F2 strings (10)
	email := p("user.email")
	add(c("S01", "string", "true", cmp("eq", p("user.role"), lit("admin"))))
	add(c("S02", "string", "false", cmp("ne", p("user.role"), lit("admin"))))
	add(c("S03", "string", "true", cmp("eq", email, lit("ada@example.org"))))
	add(c("S04", "string", "true", contains(email, lit("@example"))))
	add(c("S05", "string", "true", startsWith(email, lit("ada"))))
	add(c("S06", "string", "true", endsWith(email, lit(".org"))))
	add(c("S07", "string", "true", matches(email, lit("^ada@.*\\.org$"))))
	add(c("S08", "string", "true", lenEq("user.email", 15)))
	add(c("S09", "string", "false", contains(email, lit("@gmail"))))
	add(c("S10", "string", "true", cmp("eq", p("user.domain"), lit("example.org"))))

	// F3 membership (5)
	add(c("M01", "membership", "true", inList(p("user.role"), []any{"admin", "editor"})))
	add(c("M02", "membership", "false", inList(p("action"), []any{"read", "write"})))
	add(c("M03", "membership", "true", inList(p("user.domain"), []any{"example.org", "other.org"})))
	add(c("M04", "membership", "true", inList(lit("audit"), p("user.features"))))
	add(c("M05", "membership", "false", inList(lit("sso"), p("user.features"))))

	// F4 boolean logic (10)
	add(c("B01", "boolean logic", "true", logic("and", cmp("eq", p("user.role"), lit("admin")), cmp("eq", p("action"), lit("delete")))))
	add(c("B02", "boolean logic", "false", logic("and", cmp("eq", p("user.role"), lit("admin")), cmp("eq", p("action"), lit("read")))))
	add(c("B03", "boolean logic", "true", logic("or", cmp("eq", p("user.role"), lit("viewer")), cmp("eq", p("action"), lit("delete")))))
	add(c("B04", "boolean logic", "false", logic("or", cmp("eq", p("user.role"), lit("viewer")), cmp("eq", p("action"), lit("read")))))
	add(c("B05", "boolean logic", "true", not(cmp("eq", p("user.verified"), lit(true)))))
	add(c("B06", "boolean logic", "false", not(cmp("eq", p("user.active"), lit(true)))))
	add(c("B07", "boolean logic", "true", logic("and", logic("or", cmp("eq", p("user.role"), lit("admin")), cmp("eq", p("user.role"), lit("editor"))), p("user.active"))))
	add(c("B08", "boolean logic", "true", logic("and", cmp("eq", p("user.role"), lit("admin")), not(p("user.verified")))))
	add(c("B09", "boolean logic", "true", logic("or", cmp("eq", p("user.role"), lit("admin")), cmp("gt", age, lit(65)))))
	add(c("B10", "boolean logic", "true", not(logic("and", p("user.active"), p("user.verified")))))

	// F5 null and missing (10)
	add(c("L01", "null and missing", "true", isNull("meta.note")))
	add(c("L02", "null and missing", "true", cmp("eq", p("meta.note"), lit(nil))))
	add(c("L03", "null and missing", "false", cmp("eq", age, lit(nil))))
	add(c("L04", "null and missing", "false", isNull("user.suspended")))
	add(c("L05", "null and missing", "false", has("user.mfa")))
	add(c("L06", "null and missing", "true", has("user.age")))
	add(c("L07", "null and missing", "error", cmp("eq", p("user.missing"), lit(5))))
	add(c("L08", "null and missing", "error", cmp("gt", p("user.missing"), lit(1))))
	add(c("L09", "null and missing", "error", isNull("user.missing")))
	add(c("L10", "null and missing", "error", not(cmp("eq", p("user.missing"), lit(5)))))

	// F6 arithmetic (10)
	add(c("A01", "arithmetic", "true", cmp("gt", arith("add", p("quota.used"), lit(5)), lit(100))))
	add(c("A02", "arithmetic", "false", cmp("lt", arith("sub", p("quota.limit"), p("quota.used")), lit(0))))
	add(c("A03", "arithmetic", "true", cmp("eq", arith("mul", age, lit(2)), lit(84))))
	add(c("A04", "arithmetic", "true", cmp("eq", arith("div", p("quota.used"), lit(2)), lit(100))))
	add(c("A05", "arithmetic", "true", cmp("eq", arith("mod", age, lit(10)), lit(2))))
	add(c("A06", "arithmetic", "error", cmp("eq", arith("div", p("quota.used"), lit(0)), lit(0))))
	add(c("A07", "arithmetic", "error", cmp("eq", arith("mod", age, lit(0)), lit(0))))
	add(c("A08", "arithmetic", "false", cmp("gte", p("quota.used"), p("quota.limit"))))
	add(c("A09", "arithmetic", "true", cmp("gt", arith("mul", p("quota.used"), p("quota.rate")), lit(5))))
	add(c("A10", "arithmetic", "true", cmp("eq", p("quota.rate"), lit(0.05))))

	// F7 nested paths (6)
	add(c("P01", "nested paths", "true", cmp("eq", p("resource.owner"), p("user.id"))))
	add(c("P02", "nested paths", "true", cmp("eq", p("resource.sensitivity"), lit("high"))))
	add(c("P03", "nested paths", "true", inList(lit("pii"), p("resource.tags"))))
	add(c("P04", "nested paths", "true", lenEq("meta.tags", 3)))
	add(c("P05", "nested paths", "true", cmp("eq", p("resource.type"), lit("record"))))
	add(c("P06", "nested paths", "false", isNull("meta.request_id")))

	// F8 timestamps (5)
	add(c("T01", "timestamps", "true", cmp("gt", p("user.created_at"), lit(1600000000))))
	add(c("T02", "timestamps", "false", cmp("lt", p("resource.updated_at"), p("user.created_at"))))
	add(c("T03", "timestamps", "true", cmp("gte", p("user.created_at"), lit(1700000000))))
	add(c("T04", "timestamps", "true", cmp("ne", p("user.created_at"), p("resource.updated_at"))))
	add(c("T05", "timestamps", "true", cmp("eq", p("resource.updated_at"), lit(1700000100))))

	// F9 features and booleans (7)
	add(c("F01", "features", "true", cmp("eq", p("user.active"), lit(true))))
	add(c("F02", "features", "true", cmp("eq", p("user.suspended"), lit(false))))
	add(c("F03", "features", "false", not(p("user.active"))))
	add(c("F04", "features", "true", lenEq("user.features", 2)))
	add(c("F05", "features", "false", inList(lit("write"), p("user.features"))))
	add(c("F06", "features", "true", cmp("eq", p("user.verified"), lit(false))))
	add(c("F07", "features", "true", cmp("gt", age, lit(18))))

	// F10 type mismatches (6)
	add(c("X01", "type mismatch", "error", cmp("gt", p("user.role"), lit(5))))
	add(c("X02", "type mismatch", "error", contains(age, lit("x"))))
	add(c("X03", "type mismatch", "error", lenEq("user.age", 1)))
	add(c("X04", "type mismatch", "error", matches(age, lit("^a"))))
	add(c("X05", "type mismatch", "error", Node{Op: "in", Args: []Node{age, lit("notalist")}}))
	add(c("X06", "type mismatch", "false", cmp("eq", age, lit("42"))))

	// F11 boundaries and combinations (25)
	add(c("R01", "boundaries", "true", cmp("eq", p("quota.used"), lit(200))))
	add(c("R02", "boundaries", "true", cmp("gte", p("quota.rate"), lit(0.05))))
	add(c("R03", "boundaries", "true", cmp("lt", age, lit(100))))
	add(c("R04", "boundaries", "true", cmp("ne", p("user.domain"), lit("unknown.org"))))
	add(c("R05", "boundaries", "false", has("meta.extra")))
	add(c("R06", "boundaries", "true", contains(p("user.role"), lit("adm"))))
	add(c("R07", "boundaries", "true", inList(age, []any{42, 43})))
	add(c("R08", "boundaries", "true", not(has("user.mfa"))))
	add(c("R09", "boundaries", "true", logic("and", isNull("meta.note"), not(p("user.suspended")))))
	add(c("R10", "boundaries", "true", cmp("eq", arith("mul", p("quota.rate"), lit(100)), lit(5))))
	add(c("R11", "boundaries", "true", startsWith(p("user.domain"), lit("example"))))
	add(c("R12", "boundaries", "true", cmp("eq", p("action"), lit("delete"))))
	add(c("R13", "boundaries", "false", logic("and", cmp("lt", age, lit(18)), logic("or", cmp("gt", age, lit(65)), cmp("eq", p("user.role"), lit("admin"))))))
	add(c("R14", "boundaries", "true", logic("or", has("user.mfa"), has("user.age"))))
	add(c("R15", "boundaries", "false", cmp("eq", p("resource.sensitivity"), lit("low"))))
	add(c("R16", "boundaries", "true", logic("and", inList(p("user.role"), []any{"admin", "editor"}), cmp("ne", p("user.domain"), lit("unknown.org")))))
	add(c("R17", "boundaries", "true", cmp("gt", arith("sub", p("quota.limit"), p("quota.used")), lit(500))))
	add(c("R18", "boundaries", "true", not(matches(email, lit("\\.cn$")))))
	add(c("R19", "boundaries", "true", cmp("lt", arith("mul", p("quota.used"), lit(3)), p("quota.limit"))))
	add(c("R20", "boundaries", "true", logic("and", has("resource.owner"), cmp("eq", p("resource.owner"), p("user.id")))))
	add(c("R21", "boundaries", "true", logic("and", startsWith(email, lit("ada")), endsWith(email, lit(".org")))))
	add(c("R22", "boundaries", "true", cmp("eq", arith("mod", p("quota.used"), lit(100)), lit(0))))
	add(c("R23", "boundaries", "true", logic("or", isNull("meta.note"), has("user.mfa"))))
	add(c("R24", "boundaries", "true", logic("and", cmp("eq", p("user.domain"), lit("example.org")), cmp("ne", p("resource.sensitivity"), lit("low")))))
	add(c("R25", "boundaries", "true", lenEq("resource.tags", 2)))

	if len(conds) != 100 {
		panic(fmt.Sprintf("corpus must be exactly 100 conditions, got %d", len(conds)))
	}
	return conds
}
