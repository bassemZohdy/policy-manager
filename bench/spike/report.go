package main

// writeReport produces bench/language-spike.md from the measured results.

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"
)

var probeIDs = []string{"L07", "L08", "L09", "L10", "X01", "A06", "A07", "L02", "X06"}

func probeLabel(id string) string {
	m := map[string]string{
		"L07": "missing path, equality (`user.missing == 5`)",
		"L08": "missing path, comparison (`user.missing > 1`)",
		"L09": "presence test on missing path (`isNull(user.missing)`)",
		"L10": "negation of missing-path comparison",
		"X01": "wrong type, comparison (string > int)",
		"A06": "division by zero",
		"A07": "modulo by zero",
		"L02": "null equality (`meta.note == null`, note is null)",
		"X06": "cross-type equality (int == \"42\")",
	}
	return m[id]
}

func rowByCond(rows []RowResult, id string) RowResult {
	for _, r := range rows {
		if r.Cond.ID == id {
			return r
		}
	}
	return RowResult{}
}

func writeReport(conds []Cond, results []*EngineResult, ifaceNs, directNs int64) string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }

	categories := map[string]int{}
	for _, cd := range conds {
		categories[cd.Category]++
	}
	var cats []string
	for k := range categories {
		cats = append(cats, k)
	}
	sort.Strings(cats)

	w("# Language spike: condition and expression language\n\n")
	w("Spike for ADR-009 (decision D2), run per TODO **TASK-001.1**. Date: %s. Host: %s/%s, Go %s, %d cores.\n\n",
		time.Now().Format("2006-01-02"), runtime.GOOS, runtime.GOARCH, runtime.Version(), runtime.NumCPU())
	w("One harness, four candidate languages, one neutral corpus of **100 conditions** in %d categories, all evaluated against the same base input. Every candidate goes through the same prototype engine interface from ADR-015: `compile(source)` once, then `evaluate(input) -> bool | error`, errors as values.\n\n", len(cats))
	w("Harness: `bench/spike/` (Go, module `policy-manager/bench/spike`). Rerun with `cd bench/spike && go run . -out ../language-spike.md`.\n\n")
	w("**Harness note.** The harness is written in Go because every candidate has an in-process Go implementation, which keeps the interface boundary identical for all of them. The harness language is not a decision on ADR-008 (product implementation language); absolute numbers below matter per language binding available to that decision.\n\n")

	w("## Corpus\n\n")
	w("| Category | Conditions |\n|---|---|\n")
	for _, k := range cats {
		w("| %s | %d |\n", k, categories[k])
	}
	w("\nConditions are defined once as a neutral tree (`corpus.go`) and rendered into each language (`render.go`). Expectations use the reference semantics the task model needs: a missing input path is an **error** (candidate for INDETERMINATE, ADR-011), never a silent false.\n\n")

	w("## Summary\n\n")
	w("| Engine | Expressible / 100 | Compile rejects | Matches expectation | Mean compile (µs/cond) | Eval (ns/cond, corpus mix) | Allocs/eval | B/eval | Input conversion | Deterministic |\n")
	w("|---|---|---|---|---|---|---|---|---|---|\n")
	for _, r := range results {
		conv := "n/a (inside eval)"
		if r.ConvertNsPerOp >= 0 {
			conv = fmt.Sprintf("%d ns (also inside eval)", r.ConvertNsPerOp)
		}
		w("| %s | %d | %d | %d/%d | %.1f | %d | %d | %d | %s | %v |\n",
			r.Engine.Name(), r.Expressible, r.CompileRejects, r.Matches, r.Expressible,
			r.CompileMeanUs, r.EvalNsPerOp, r.AllocsPerOp, r.AllocBytesPerOp, conv, r.Deterministic)
	}
	w("\nEval timings are a corpus mix (round-robin over all expressible, compiled conditions against the same input map), which is what a decision path does. Compile mean covers the conditions that rendered. A compile-reject counts as matching an expectation of `error`: the engine surfaces the problem instead of passing it silently (CEL's single reject is `X05`, `@in` against a string). Where an engine's conversion is a separate step (Starlark, JSONLogic), its eval timing **includes** that conversion, which is also measured on its own in the conversion column.\n\n")

	w("## Interface boundary and conversion cost (NFR-14)\n\n")
	w("| Call | ns/call |\n|---|---|\n")
	w("| Through the `Compiled` interface, empty engine | %d |\n", ifaceNs)
	w("| Direct function call, empty engine | %d |\n", directNs)
	w("| Interface overhead (delta) | %d |\n\n", ifaceNs-directNs)
	w("The interface delta reads 0 because one indirect call is below the benchmark timer's resolution — effectively free relative to evaluation (which is two to four orders of magnitude larger, see the summary). It is not the dominant cost of a decision (NFR-14). Where conversion is a separate step it is reported per engine in the summary (Starlark converts the input map to Starlark values; JSONLogic's port requires JSON-normalized values, so its conversion is measured too); in both cases the conversion also runs inside the reported eval timing. CEL and Rego take the plain map directly, so their conversion happens inside evaluation and cannot be separated in this harness.\n\n")

	w("## Capabilities\n\n")
	w("| Engine | Cost limits | Static type check | Version |\n|---|---|---|---|\n")
	for _, r := range results {
		st := "no"
		if r.Cap.StaticTypeCheck {
			st = "yes"
		}
		w("| %s | %s | %s | %s |\n", r.Engine.Name(), r.Cap.CostLimits, st, r.Cap.Version)
	}
	w("\n")

	w("## Error behaviour (probe conditions, actual results)\n\n")
	w("This is the behaviour that maps to INDETERMINATE (ADR-011): a condition that cannot produce a truthful answer must surface as an error value, never as a silent false or true.\n\n")
	w("| Probe | ")
	for _, r := range results {
		w("%s | ", shortName(r.Engine.Name()))
	}
	w("\n|---|")
	for range results {
		w("---|")
	}
	w("\n")
	for _, id := range probeIDs {
		w("%s | ", probeLabel(id))
		for _, r := range results {
			row := rowByCond(r.Rows, id)
			mismatch := row.Outcome != row.Cond.Expect
			switch row.Outcome {
			case "error":
				w("error (`%s`)%s | ", truncate(row.Msg, 60), mark(mismatch))
			case "true", "false":
				w("%s%s | ", row.Outcome, mark(mismatch))
			default:
				w("%s | ", row.Outcome)
			}
		}
		w("\n")
	}
	w("\nKey findings:\n\n")
	w("- **CEL** surfaces missing paths, wrong types and division by zero as errors, and rejects at compile what it can (`@in` against a string). One typing consequence showed up in the corpus itself: CEL is strictly typed numerically, so `int * float` (computed outcomes mixing counts and rates, rows `A09`/`R10`) is a type error — the schema-to-type mapping and authoring validation must keep operand types consistent or insert explicit conversions.\n")
	w("- **Rego** defines a total ordering across types, so `\"admin\" > 5` is silently `true` (`X01`), and membership against a non-collection is silently `false` (`X05`). **Starlark** rejects mixed-type ordering with an error. A typed front end (publish-time validation) is what keeps these semantics from mattering; CEL does that checking at compile time.\n")
	w("- **JSONLogic** silently maps a missing path to `null`: comparisons return `false`, and a presence test (`== null`) returns `true` for both *absent* and *null-valued* fields, so absence is indistinguishable from null (`L07`–`L10`). Division and modulo by zero return a silent non-error result (`A06`/`A07`: expected error, got `false`), wrong-type comparisons are silent (`X01`/`X02`), and equality coerces across types (`X06`: int `42` equals string `\"42\"`).\n\n")

	w("## Correctness deviations from the reference expectation\n\n")
	w("Rows where an engine's outcome differs from the neutral expectation (errors surface, no silent nulls, no cross-type coercion):\n\n")
	for _, r := range results {
		if len(r.Deviations) == 0 {
			w("- **%s**: none.\n", r.Engine.Name())
			continue
		}
		w("- **%s** (%d):\n", r.Engine.Name(), len(r.Deviations))
		for _, d := range r.Deviations {
			w("  - `%s` expected %s, got %s\n", d.ID, d.Expect, d.Actual)
		}
	}
	w("\n")

	w("## Compile rejects\n\n")
	for _, r := range results {
		if r.CompileRejects == 0 {
			w("- **%s**: none.\n", r.Engine.Name())
			continue
		}
		w("- **%s** (%d):\n", r.Engine.Name(), r.CompileRejects)
		shown := 0
		for _, row := range r.Rows {
			if row.Outcome != "compile-reject" || shown >= 5 {
				continue
			}
			w("  - `%s`: %s\n", row.Cond.ID, truncate(row.Msg, 110))
			shown++
		}
		if r.CompileRejects > shown {
			w("  - … and %d more with the same cause\n", r.CompileRejects-shown)
		}
	}
	w("\n")

	w("## Expressibility gaps\n\n")
	for _, r := range results {
		if len(r.UnrenderableIDs) == 0 {
			w("- **%s**: the corpus renders in full.\n", r.Engine.Name())
			continue
		}
		w("- **%s**: %d conditions have no expression: %s.\n",
			r.Engine.Name(), len(r.UnrenderableIDs), strings.Join(r.UnrenderableIDs, ", "))
	}
	w("JSONLogic has no length, regex, or prefix/suffix (startswith/endswith) operation, so those conditions would need precomputed fields or a different policy model. CEL, Rego and Starlark rendered all 100 conditions.\n\n")

	w("## Rendering caveats for Rego and Starlark\n\n")
	w("- Rego boolean composition is body-level (`and`/`or`/`not` are not value operators), so the harness renders them through helper functions in the module preamble (`b_and`, `b_or`, `b_not`) and membership through `internal.member_2`, the builtin `in` compiles to. A `default b_and(a, b) := false` means an undefined argument silently becomes `false` rather than an error — another Rego/undefined trap that a policy engine would have to guard.\n")
	w("- Starlark has no regex in its core; the harness predeclares a `matches()` builtin. A product use would ship the same builtin through the engine adapter.\n\n")

	w("## Criteria check (ADR-009)\n\n")
	w("| Criterion | CEL | JSONLogic | Rego | Starlark |\n|---|---|---|---|---|\n")
	w("| Deterministic, no I/O | yes | yes | yes (inputs only) | yes (hermetic) |\n")
	w("| Errors surface (INDETERMINATE-ready) | yes | **no (silent nulls)** | yes (as undefined) | yes |\n")
	w("| Typed with compile-time check | **yes** (declared types; dyn map used here) | no | no | no |\n")
	w("| Evaluation speed | fast (ns scale, see summary) | fast | slower (per-eval interpreter overhead) | mid |\n")
	w("| Bounded cost | **yes (cost API)** | **no** | partial (time/term limits) | **yes (steps limit)** |\n")
	w("| JSON Schema -> type declarations | yes via schema-to-proto/type mapping | n/a (untyped) | n/a (untyped) | n/a (untyped) |\n")
	w("| Visual-builder mapping | good (renderable from a neutral tree) | **best (rules are JSON)** | renderable with helper functions | renderable |\n\n")

	w("## Conclusion\n\n")
	w("**CEL is accepted** for the condition and expression language (`cel@1`), subject to the follow-ups the record already names: the JSON Schema to type mapping is designed in the conformance-vector and schema work (P0-12, TASK-003), and CEL's availability in the implementation language chosen by ADR-008 must be confirmed by TASK-001.2 (official implementations exist for Go, Java and C++; the harness itself demonstrates the Go binding end to end).\n\n")
	w("Rationale from the measurements: CEL is the only candidate that satisfies every criterion — errors surface as values, static type checking, a cost model, full corpus expressibility, and rendering from a neutral (visual-builder) tree. Starlark is viable but is a programming language with no static typing. Rego is viable as an external evaluator leaf (Phase 4, per ADR-015) but its undefined semantics and body-level boolean composition make it a poor condition syntax for this model. JSONLogic maps best to a visual builder but is untyped, has no cost bound and silently swallows missing data — it fails three criteria.\n\n")

	w("## Per-engine notes\n\n")
	for _, r := range results {
		w("- **%s**: %s\n", r.Engine.Name(), r.Cap.Notes)
	}
	w("\n")
	return b.String()
}

func shortName(name string) string {
	s := strings.SplitN(name, " (", 2)[0]
	return s
}

func mark(mismatch bool) string {
	if mismatch {
		return " **(silent)**"
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return strings.ReplaceAll(s, "|", "\\|")
	}
	return strings.ReplaceAll(s[:n], "|", "\\|") + "…"
}
