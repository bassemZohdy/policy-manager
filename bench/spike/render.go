package main

// Renderers: neutral condition tree -> candidate language source.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

func splitPath(p string) []string {
	return strings.Split(p, ".")
}

// ---------- CEL ----------

func celLit(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(t)
	case int:
		return strconv.Itoa(t)
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64)
	case string:
		return strconv.Quote(t)
	case []any:
		parts := make([]string, len(t))
		for i, e := range t {
			parts[i] = celLit(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		panic(fmt.Sprintf("cel lit %T", v))
	}
}

func celPath(p string) string {
	return "input." + p
}

func celRender(n Node) string {
	arg := func(i int) string { return celRender(n.Args[i]) }
	switch n.Op {
	case "lit":
		return celLit(n.Lit)
	case "path":
		return celPath(n.Path)
	case "eq", "ne", "gt", "gte", "lt", "lte":
		return "(" + arg(0) + " " + map[string]string{"eq": "==", "ne": "!=", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[n.Op] + " " + arg(1) + ")"
	case "and", "or":
		op := "&&"
		if n.Op == "or" {
			op = "||"
		}
		parts := make([]string, len(n.Args))
		for i := range n.Args {
			parts[i] = arg(i)
		}
		return "(" + strings.Join(parts, " "+op+" ") + ")"
	case "not":
		return "!(" + arg(0) + ")"
	case "contains", "startsWith", "endsWith", "matches":
		m := map[string]string{"contains": ".contains", "startsWith": ".startsWith", "endsWith": ".endsWith", "matches": ".matches"}
		return "(" + arg(0) + m[n.Op] + "(" + arg(1) + "))"
	case "has":
		return "has(input." + n.Path + ")"
	case "isNull":
		return "(" + celPath(n.Path) + " == null)"
	case "lenEq":
		return "(size(" + celPath(n.Path) + ") == " + celLit(n.Lit) + ")"
	case "in":
		return "(" + arg(0) + " in " + arg(1) + ")"
	case "add", "sub", "mul", "div", "mod":
		return "(" + arg(0) + " " + map[string]string{"add": "+", "sub": "-", "mul": "*", "div": "/", "mod": "%"}[n.Op] + " " + arg(1) + ")"
	default:
		panic("cel op " + n.Op)
	}
}

// ---------- Rego ----------

// Boolean composition in Rego is body-level, so and/or/not render through
// helper functions in the module preamble; membership renders through
// internal.member_2, which is the builtin `in` compiles to.
const regoModule = `package spike

default b_and(a, b) := false
b_and(a, b) := true if {
	a == true
	b == true
}

default b_or(a, b) := false
b_or(a, b) := true if {
	a == true
}
b_or(a, b) := true if {
	b == true
}

b_not(a) := true if {
	a == false
}
b_not(a) := false if {
	a == true
}
`

func regoLit(v any) string { return celLit(v) } // same literal syntax

func regoPath(p string) string { return "input." + p }

func regoRender(n Node) string {
	arg := func(i int) string { return regoRender(n.Args[i]) }
	switch n.Op {
	case "lit":
		return regoLit(n.Lit)
	case "path":
		return regoPath(n.Path)
	case "eq", "ne", "gt", "gte", "lt", "lte":
		return "(" + arg(0) + " " + map[string]string{"eq": "==", "ne": "!=", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[n.Op] + " " + arg(1) + ")"
	case "and":
		return "data.spike.b_and(" + arg(0) + ", " + arg(1) + ")"
	case "or":
		return "data.spike.b_or(" + arg(0) + ", " + arg(1) + ")"
	case "not":
		return "data.spike.b_not(" + arg(0) + ")"
	case "contains":
		return "contains(" + arg(0) + ", " + arg(1) + ")"
	case "startsWith":
		return "startswith(" + arg(0) + ", " + arg(1) + ")"
	case "endsWith":
		return "endswith(" + arg(0) + ", " + arg(1) + ")"
	case "matches":
		return "regex.match(" + arg(1) + ", " + arg(0) + ")"
	case "has":
		parts := splitPath(n.Path)
		if len(parts) != 2 {
			panic("rego has supports depth-2 paths only: " + n.Path)
		}
		return `internal.member_2("` + parts[1] + `", object.keys(` + regoPath(parts[0]) + `))`
	case "isNull":
		return "(" + regoPath(n.Path) + " == null)"
	case "lenEq":
		return "(count(" + regoPath(n.Path) + ") == " + regoLit(n.Lit) + ")"
	case "in":
		return "internal.member_2(" + arg(0) + ", " + arg(1) + ")"
	case "add", "sub", "mul", "div", "mod":
		return "(" + arg(0) + " " + map[string]string{"add": "+", "sub": "-", "mul": "*", "div": "/", "mod": "%"}[n.Op] + " " + arg(1) + ")"
	default:
		panic("rego op " + n.Op)
	}
}

// ---------- Starlark ----------

func starlarkLit(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case bool:
		if t {
			return "True"
		}
		return "False"
	case int, int64:
		return fmt.Sprintf("%d", t)
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64)
	case string:
		return strconv.Quote(t)
	case []any:
		parts := make([]string, len(t))
		for i, e := range t {
			parts[i] = starlarkLit(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		panic(fmt.Sprintf("starlark lit %T", v))
	}
}

func starlarkPath(p string) string {
	parts := splitPath(p)
	out := "input"
	for _, k := range parts {
		out += "[" + strconv.Quote(k) + "]"
	}
	return out
}

func starlarkRender(n Node) string {
	arg := func(i int) string { return starlarkRender(n.Args[i]) }
	switch n.Op {
	case "lit":
		return starlarkLit(n.Lit)
	case "path":
		return starlarkPath(n.Path)
	case "eq", "ne", "gt", "gte", "lt", "lte":
		return "(" + arg(0) + " " + map[string]string{"eq": "==", "ne": "!=", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[n.Op] + " " + arg(1) + ")"
	case "and", "or":
		op := n.Op
		parts := make([]string, len(n.Args))
		for i := range n.Args {
			parts[i] = arg(i)
		}
		return "(" + strings.Join(parts, " "+op+" ") + ")"
	case "not":
		return "(not (" + arg(0) + "))"
	case "contains":
		return "((" + arg(1) + ") in (" + arg(0) + "))"
	case "startsWith":
		return "(" + arg(0) + ".startswith(" + arg(1) + "))"
	case "endsWith":
		return "(" + arg(0) + ".endswith(" + arg(1) + "))"
	case "matches":
		return "matches(" + arg(0) + ", " + arg(1) + ")"
	case "has":
		parts := splitPath(n.Path)
		if len(parts) != 2 {
			panic("starlark has supports depth-2 paths only: " + n.Path)
		}
		return "(" + strconv.Quote(parts[1]) + " in " + starlarkPath(parts[0]) + ")"
	case "isNull":
		return "(" + starlarkPath(n.Path) + " == None)"
	case "lenEq":
		return "(len(" + starlarkPath(n.Path) + ") == " + starlarkLit(n.Lit) + ")"
	case "in":
		return "(" + arg(0) + " in " + arg(1) + ")"
	case "add", "sub", "mul", "div", "mod":
		return "(" + arg(0) + " " + map[string]string{"add": "+", "sub": "-", "mul": "*", "div": "/", "mod": "%"}[n.Op] + " " + arg(1) + ")"
	default:
		panic("starlark op " + n.Op)
	}
}

func starlarkSource(n Node) string {
	return "def _cond(input):\n    return " + starlarkRender(n) + "\n"
}

// ---------- JSONLogic ----------

// jsonlRender returns the JSONLogic rule as a JSON string; ok is false when
// the neutral condition has no JSONLogic expression for an operation.
func jsonlRender(n Node) (string, bool) {
	m, ok := jsonlNode(n)
	if !ok {
		return "", false
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(b), true
}

func jsonlNode(n Node) (any, bool) {
	arg := func(i int) (any, bool) { return jsonlNode(n.Args[i]) }
	pair := func(op string) (any, bool) {
		a, ok1 := arg(0)
		b, ok2 := arg(1)
		if !ok1 || !ok2 {
			return nil, false
		}
		return map[string]any{op: []any{a, b}}, true
	}
	switch n.Op {
	case "lit":
		return n.Lit, true
	case "path":
		return map[string]any{"var": n.Path}, true
	case "eq":
		return pair("==")
	case "ne":
		return pair("!=")
	case "gt":
		return pair(">")
	case "gte":
		return pair(">=")
	case "lt":
		return pair("<")
	case "lte":
		return pair("<=")
	case "and", "or":
		var items []any
		for i := range n.Args {
			a, ok := arg(i)
			if !ok {
				return nil, false
			}
			items = append(items, a)
		}
		return map[string]any{n.Op: items}, true
	case "not":
		a, ok := arg(0)
		if !ok {
			return nil, false
		}
		return map[string]any{"!": a}, true
	case "contains":
		a, ok1 := arg(0)
		b, ok2 := arg(1)
		if !ok1 || !ok2 {
			return nil, false
		}
		return map[string]any{"in": []any{b, a}}, true
	case "startsWith", "endsWith", "matches", "lenEq":
		return nil, false
	case "has":
		return map[string]any{"!=": []any{map[string]any{"var": n.Path}, nil}}, true
	case "isNull":
		return map[string]any{"==": []any{map[string]any{"var": n.Path}, nil}}, true
	case "in":
		return pair("in")
	case "add":
		return pair("+")
	case "sub":
		return pair("-")
	case "mul":
		return pair("*")
	case "div":
		return pair("/")
	case "mod":
		return pair("%")
	default:
		panic("jsonlogic op " + n.Op)
	}
}
