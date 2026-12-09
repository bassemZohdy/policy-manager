# ADR-009: Condition and expression language

- Status: Proposed
- Date: 2026-12-09
- Decision ID: D2
- Related: ADR-004, ADR-008, ADR-011, FR-1.3, FR-1.7
- Settled by: TODO P0-3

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

## Decision (proposed, not yet decided)

Recommend **CEL**, subject to a spike. The spike (TODO P0-3) should:
- run every candidate through the engine interface from ADR-015, using a neutral corpus of conditions rendered into each language's syntax, so timings compare like with like;
- evaluate 100 conditions against sample inputs and record time per evaluation, memory and compile time, and report the cost of the interface boundary and of converting input separately from evaluation;
- confirm how a missing field or a runtime error surfaces, so it maps cleanly to `INDETERMINATE` (ADR-011);
- check support for limiting evaluation cost;
- check that `inputSchema` (JSON Schema) can be mapped to the language's type declarations;
- check that common comparisons can be generated from a visual builder.

If CEL fails a criterion, the next candidate is evaluated against the same spike.

## Consequences

- The condition syntax in the README examples is illustrative and becomes CEL-like if this is accepted.
- A mapping from JSON Schema to the expression language's types has to be designed and tested.
- Runtime evaluation errors become `INDETERMINATE` results, never exceptions that escape.
- The language chosen here is the first one behind the engine interface. ADR-015 keeps alternatives, and other implementations of the same language, pluggable and comparable.

## To confirm

- Spike results meet the criteria.
- CEL is available in the language chosen in ADR-008.
