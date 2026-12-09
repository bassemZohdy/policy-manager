# ADR-013: Nesting depth

- Status: Proposed
- Date: 2026-12-09
- Decision ID: D7
- Related: ADR-004, ADR-010, ADR-011, FR-1.4, FR-1.10
- Settled by: TODO P0-7

## Context

If a rule and a policy have the same shape (ADR-010), nesting is possible at two levels: combinators nested inside a single policy, and one policy referring to another. Both are powerful. Both add cost to validation, tracing, the UI and the analysis of gaps and overlaps. Phase 1 should prove the loop, not the full model.

## Options

| Option | Within one policy | Between policies |
|---|---|---|
| A | A single combinator over leaf rules (two levels) | By reference, from Phase 3 |
| B | A full tree of combinators | By reference, from Phase 3 |
| C | A full tree | By reference from the start |

## Decision (proposed, not yet decided)

Recommend **A** for Phase 1, with a schema that does not need to change when nesting is added.
- The Phase 1 body is a combinator over a list of leaf rules.
- The schema describes the body as a node with a `kind` and a list of child nodes, so allowing deeper trees later is an additive change.
- The trace is already a tree, with one level in Phase 1.
- When nesting is enabled, the validator rejects cycles (references have to form a DAG) and enforces a maximum depth.

## Consequences

- Phase 1 is easier to build, test and explain.
- Policies that need a combinator inside a combinator have to be flattened until a later phase.
- A schema version bump is not needed to introduce deeper trees, if the node model is built as described.

## To confirm

- A flat body (one combinator over leaves) in Phase 1.
- Composition by reference stays in Phase 3.
