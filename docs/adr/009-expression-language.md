# ADR-009: Condition and expression language

- Status: Accepted
- Date: 2026-12-09
- Decision ID: D2
- Related: ADR-004, ADR-008, ADR-011, FR-1.3, FR-1.7
- Settled by: TASK-001.1
- Spiked: bench/language-spike.md (2026-12-09)

## Context

Conditions and computed outcomes need a small language. It has to be deterministic with no side effects (ADR-004), fast to evaluate, typed so authoring mistakes are caught at publish time, and bounded so a policy cannot run away. It must also be readable by authors and mappable from a visual rule builder in Phase 2.

## Options

| Option | Notes |
|---|---|
| **CEL** (Common Expression Language) | Designed for safe, fast evaluation, non-Turing-complete, with static type checking at compile time. Official implementations exist for Go, Java and C++. |
| **JSONLogic** | Rules encoded as JSON, many ports. Easy to map from a visual builder, but untyped and awkward for anything non-trivial. |
| **Rego** | A full policy language with its own evaluator. Better used as an external evaluator leaf in Phase 4 than as the condition syntax of this model. |
| **Starlark** | Deterministic and hermetic, but a programming language. More power than needed and harder to analyze statically. |
| **Custom DSL** | Full control and a perfect fit, at a high cost to design, document and maintain. |

## Criteria

Deterministic and free of I/O, typed with a compile-time check, evaluation speed, bounded cost, implementation available in the language chosen in ADR-008, readability for authors, mappable from a visual builder.

## Decision

**CEL** (`cel@1`) is the condition and expression language, decided on the spike results in `bench/language-spike.md` (100-condition neutral corpus run through the ADR-015 engine interface, CEL against JSONLogic, Rego and Starlark).

What the spike verified, per the requirements below:

- Errors surface as values: missing paths, wrong types and division by zero are errors in CEL, so they map cleanly to `INDETERMINATE` (ADR-011). JSONLogic was rejected here: it silently maps missing paths to `null` and coerces across types.
- Bounded cost: CEL has a cost estimation API and program cost budget. Starlark has a steps limit; Rego only partial limits; JSONLogic none.
- Typed with compile-time checking: CEL checks against declared types. The spike used a `map(string, dyn)` declaration, so field-level typing was dynamic; wrong-type conditions surfaced as evaluation errors and one (`@in` against a string) was rejected at compile. The JSON Schema to CEL type mapping is design work in the conformance-vector and schema tasks (P0-12).
- Fast: 100–250 ns per condition evaluation in the corpus mix through the interface, with the interface call itself below timer resolution (NFR-14). Strict numeric typing showed up as a finding: `int * float` is an error, so the schema-to-type mapping must keep operand types consistent or insert explicit conversions.
- Authoring: all 100 conditions rendered from the neutral (visual-builder-shaped) tree into CEL syntax.

Alternatives stay recorded under Options, with their spike findings: JSONLogic fails error-surfacing, cost bounds and typing; Rego fails as a condition syntax (undefined semantics, body-level boolean composition, total ordering across types) but remains the candidate for external evaluator leaves in Phase 4 (ADR-015); Starlark passes most criteria but is a programming language with no static typing.

## Consequences

- The condition syntax in the README examples is illustrative and becomes CEL (`cel@1`).
- A mapping from JSON Schema to the expression language's types has to be designed and tested (P0-12).
- Runtime evaluation errors become `INDETERMINATE` results, never exceptions that escape.
- The language chosen here is the first one behind the engine interface. ADR-015 keeps alternatives, and other implementations of the same language, pluggable and comparable.
- CEL's availability in the implementation language chosen by ADR-008 must be confirmed there: official implementations exist for Go, Java and C++, and the spike itself demonstrates the Go binding end to end.

## Confirmation (2026-12-09)

- Spike results meet the criteria: see `bench/language-spike.md`.
- CEL is available in the language chosen in ADR-008: confirmed for the Go binding by this spike; the final check for the product stack happens when ADR-008 is decided (TASK-001.2).
