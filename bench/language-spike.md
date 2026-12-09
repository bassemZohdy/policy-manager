# Language spike: condition and expression language

Spike for ADR-009 (decision D2), run per TODO **TASK-001.1**. Date: 2026-12-09. Host: darwin/arm64, Go go1.26.4, 10 cores.

One harness, four candidate languages, one neutral corpus of **100 conditions** in 11 categories, all evaluated against the same base input. Every candidate goes through the same prototype engine interface from ADR-015: `compile(source)` once, then `evaluate(input) -> bool | error`, errors as values.

Harness: `bench/spike/` (Go, module `policy-manager/bench/spike`). Rerun with `cd bench/spike && go run . -out ../language-spike.md`.

**Harness note.** The harness is written in Go because every candidate has an in-process Go implementation, which keeps the interface boundary identical for all of them. The harness language is not a decision on ADR-008 (product implementation language); absolute numbers below matter per language binding available to that decision.

## Corpus

| Category | Conditions |
|---|---|
| arithmetic | 10 |
| boolean logic | 10 |
| boundaries | 25 |
| features | 7 |
| membership | 5 |
| nested paths | 6 |
| null and missing | 10 |
| numeric comparison | 6 |
| string | 10 |
| timestamps | 5 |
| type mismatch | 6 |

Conditions are defined once as a neutral tree (`corpus.go`) and rendered into each language (`render.go`). Expectations use the reference semantics the task model needs: a missing input path is an **error** (candidate for INDETERMINATE, ADR-011), never a silent false.

## Summary

| Engine | Expressible / 100 | Compile rejects | Matches expectation | Mean compile (µs/cond) | Eval (ns/cond, corpus mix) | Allocs/eval | B/eval | Input conversion | Deterministic |
|---|---|---|---|---|---|---|---|---|---|
| CEL (cel-go) | 100 | 1 | 98/100 | 100.5 | 236 | 3 | 440 | n/a (inside eval) | true |
| Starlark (starlark-go) | 100 | 0 | 100/100 | 6.0 | 2070 | 62 | 4949 | 1644 ns (also inside eval) | true |
| Rego (OPA, in-process) | 100 | 0 | 98/100 | 184.6 | 8147 | 183 | 11676 | n/a (inside eval) | true |
| JSONLogic (PaesslerAG) | 88 | 0 | 79/88 | 1.6 | 1609 | 26 | 2343 | 1020 ns (also inside eval) | true |

Eval timings are a corpus mix (round-robin over all expressible, compiled conditions against the same input map), which is what a decision path does. Compile mean covers the conditions that rendered. A compile-reject counts as matching an expectation of `error`: the engine surfaces the problem instead of passing it silently (CEL's single reject is `X05`, `@in` against a string). Where an engine's conversion is a separate step (Starlark, JSONLogic), its eval timing **includes** that conversion, which is also measured on its own in the conversion column.

## Interface boundary and conversion cost (NFR-14)

| Call | ns/call |
|---|---|
| Through the `Compiled` interface, empty engine | 0 |
| Direct function call, empty engine | 0 |
| Interface overhead (delta) | 0 |

The interface delta reads 0 because one indirect call is below the benchmark timer's resolution — effectively free relative to evaluation (which is two to four orders of magnitude larger, see the summary). It is not the dominant cost of a decision (NFR-14). Where conversion is a separate step it is reported per engine in the summary (Starlark converts the input map to Starlark values; JSONLogic's port requires JSON-normalized values, so its conversion is measured too); in both cases the conversion also runs inside the reported eval timing. CEL and Rego take the plain map directly, so their conversion happens inside evaluation and cannot be separated in this harness.

## Capabilities

| Engine | Cost limits | Static type check | Version |
|---|---|---|---|
| CEL (cel-go) | yes: cost estimation API and a cost budget on the program | yes | cel-go 0.30.0 |
| Starlark (starlark-go) | yes: thread.SetMaxExecutionSteps (used here, 1M steps per evaluation) and memory limits | no | go.starlark.net 0.0.0-20261204002516-d911e04ae551 |
| Rego (OPA, in-process) | partial: evaluation time limit and term size limit, no per-condition cost model | no | open-policy-agent/opa 1.23.0 |
| JSONLogic (PaesslerAG) | none: no compile step, no cost model, evaluation terminates by construction but unbounded rules can nest deeply | no | diegoholiveira/jsonlogic 3.11.3 |

## Error behaviour (probe conditions, actual results)

This is the behaviour that maps to INDETERMINATE (ADR-011): a condition that cannot produce a truthful answer must surface as an error value, never as a silent false or true.

| Probe | CEL | Starlark | Rego | JSONLogic | 
|---|---|---|---|---|
missing path, equality (`user.missing == 5`) | error (`no such key: missing`) | error (`key "missing" not in dict`) | error (`undefined result`) | false **(silent)** | 
missing path, comparison (`user.missing > 1`) | error (`no such key: missing`) | error (`key "missing" not in dict`) | error (`undefined result`) | false **(silent)** | 
presence test on missing path (`isNull(user.missing)`) | error (`no such key: missing`) | error (`key "missing" not in dict`) | error (`undefined result`) | true **(silent)** | 
negation of missing-path comparison | error (`no such key: missing`) | error (`key "missing" not in dict`) | error (`undefined result`) | true **(silent)** | 
wrong type, comparison (string > int) | error (`no such overload`) | error (`string > int not implemented`) | true **(silent)** | false **(silent)** | 
division by zero | error (`division by zero`) | error (`floating-point division by zero`) | error (`undefined result`) | false **(silent)** | 
modulo by zero | error (`modulus by zero`) | error (`integer modulo by zero`) | error (`undefined result`) | false **(silent)** | 
null equality (`meta.note == null`, note is null) | true | true | true | true | 
cross-type equality (int == "42") | false | false | false | true **(silent)** | 

Key findings:

- **CEL** surfaces missing paths, wrong types and division by zero as errors, and rejects at compile what it can (`@in` against a string). One typing consequence showed up in the corpus itself: CEL is strictly typed numerically, so `int * float` (computed outcomes mixing counts and rates, rows `A09`/`R10`) is a type error — the schema-to-type mapping and authoring validation must keep operand types consistent or insert explicit conversions.
- **Rego** defines a total ordering across types, so `"admin" > 5` is silently `true` (`X01`), and membership against a non-collection is silently `false` (`X05`). **Starlark** rejects mixed-type ordering with an error. A typed front end (publish-time validation) is what keeps these semantics from mattering; CEL does that checking at compile time.
- **JSONLogic** silently maps a missing path to `null`: comparisons return `false`, and a presence test (`== null`) returns `true` for both *absent* and *null-valued* fields, so absence is indistinguishable from null (`L07`–`L10`). Division and modulo by zero return a silent non-error result (`A06`/`A07`: expected error, got `false`), wrong-type comparisons are silent (`X01`/`X02`), and equality coerces across types (`X06`: int `42` equals string `"42"`).

## Correctness deviations from the reference expectation

Rows where an engine's outcome differs from the neutral expectation (errors surface, no silent nulls, no cross-type coercion):

- **CEL (cel-go)** (2):
  - `A09` expected true, got error
  - `R10` expected true, got error
- **Starlark (starlark-go)**: none.
- **Rego (OPA, in-process)** (2):
  - `X01` expected error, got true
  - `X05` expected error, got false
- **JSONLogic (PaesslerAG)** (9):
  - `L07` expected error, got false
  - `L08` expected error, got false
  - `L09` expected error, got true
  - `L10` expected error, got true
  - `A06` expected error, got false
  - `A07` expected error, got false
  - `X01` expected error, got false
  - `X02` expected error, got false
  - `X06` expected false, got true

## Compile rejects

- **CEL (cel-go)** (1):
  - `X05`: compile: ERROR: <input>:1:17: found no matching overload for '@in' applied to '(dyn, string)'
- **Starlark (starlark-go)**: none.
- **Rego (OPA, in-process)**: none.
- **JSONLogic (PaesslerAG)**: none.

## Expressibility gaps

- **CEL (cel-go)**: the corpus renders in full.
- **Starlark (starlark-go)**: the corpus renders in full.
- **Rego (OPA, in-process)**: the corpus renders in full.
- **JSONLogic (PaesslerAG)**: 12 conditions have no expression: S05, S06, S07, S08, P04, F04, X03, X04, R11, R18, R21, R25.
JSONLogic has no length, regex, or prefix/suffix (startswith/endswith) operation, so those conditions would need precomputed fields or a different policy model. CEL, Rego and Starlark rendered all 100 conditions.

## Rendering caveats for Rego and Starlark

- Rego boolean composition is body-level (`and`/`or`/`not` are not value operators), so the harness renders them through helper functions in the module preamble (`b_and`, `b_or`, `b_not`) and membership through `internal.member_2`, the builtin `in` compiles to. A `default b_and(a, b) := false` means an undefined argument silently becomes `false` rather than an error — another Rego/undefined trap that a policy engine would have to guard.
- Starlark has no regex in its core; the harness predeclares a `matches()` builtin. A product use would ship the same builtin through the engine adapter.

## Criteria check (ADR-009)

| Criterion | CEL | JSONLogic | Rego | Starlark |
|---|---|---|---|---|
| Deterministic, no I/O | yes | yes | yes (inputs only) | yes (hermetic) |
| Errors surface (INDETERMINATE-ready) | yes | **no (silent nulls)** | yes (as undefined) | yes |
| Typed with compile-time check | **yes** (declared types; dyn map used here) | no | no | no |
| Evaluation speed | fast (ns scale, see summary) | fast | slower (per-eval interpreter overhead) | mid |
| Bounded cost | **yes (cost API)** | **no** | partial (time/term limits) | **yes (steps limit)** |
| JSON Schema -> type declarations | yes via schema-to-proto/type mapping | n/a (untyped) | n/a (untyped) | n/a (untyped) |
| Visual-builder mapping | good (renderable from a neutral tree) | **best (rules are JSON)** | renderable with helper functions | renderable |

## Conclusion

**CEL is accepted** for the condition and expression language (`cel@1`), subject to the follow-ups the record already names: the JSON Schema to type mapping is designed in the conformance-vector and schema work (P0-12, TASK-003), and CEL's availability in the implementation language chosen by ADR-008 must be confirmed by TASK-001.2 (official implementations exist for Go, Java and C++; the harness itself demonstrates the Go binding end to end).

Rationale from the measurements: CEL is the only candidate that satisfies every criterion — errors surface as values, static type checking, a cost model, full corpus expressibility, and rendering from a neutral (visual-builder) tree. Starlark is viable but is a programming language with no static typing. Rego is viable as an external evaluator leaf (Phase 4, per ADR-015) but its undefined semantics and body-level boolean composition make it a poor condition syntax for this model. JSONLogic maps best to a visual builder but is untyped, has no cost bound and silently swallows missing data — it fails three criteria.

## Per-engine notes

- **CEL (cel-go)**: static type check runs against declared types; the spike declares input as map(string, dyn), so field-level typing is dynamic here. Schema-to-proto/type mapping is available and is the follow-up design work (P0-12).
- **Starlark (starlark-go)**: hermetic and deterministic, but a full programming language; regex support is not in the core (the harness predeclares a matches() builtin).
- **Rego (OPA, in-process)**: a full policy language with its own evaluator. Boolean composition is body-level, so and/or/not render through helper functions in the module preamble; membership renders through internal.member_2. Missing input paths produce 'undefined', which the harness maps to ErrUndefined — Rego cannot distinguish undefined from false in a plain comparison.
- **JSONLogic (PaesslerAG)**: rules are JSON, so they map 1:1 from a visual builder, but the language is untyped and silently maps missing paths to null; string regex, length and startswith/endswith have no expression (capability gaps in the corpus).

