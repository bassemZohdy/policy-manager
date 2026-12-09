# ADR-013: Nesting depth

- Status: Accepted
- Date: 2026-12-09
- Decision ID: D7
- Related: ADR-004, ADR-010, ADR-011, FR-1.4, FR-1.10
- Settled by: TASK-001.7

## Context

If a rule and a policy have the same shape (ADR-010), nesting is possible at two levels: combinators nested inside a single policy, and one policy referring to another. Both are powerful. Both add cost to validation, tracing, the UI and the analysis of gaps and overlaps. Phase 1 should prove the loop, not the full model.

## Options

| Option | Within one policy | Between policies |
|---|---|---|
| A | A single combinator over leaf rules (two levels) | By reference, from Phase 3 |
| B | A full tree of combinators | By reference, from Phase 3 |
| C | A full tree | By reference from the start |

## Decision

**Option A for Phase 1: a flat body (one level of combinator over leaf rules), with a schema that does not need to change when nesting is added.** Options B and C (full tree in Phase 1, with or without by-reference composition from the start) are rejected for Phase 1: the loop must be proved before the full model, both add validation, tracing, UI and analysis cost now for no Phase 1 exit criterion, and by-reference composition ships in Phase 3 (FR-1.10).
- The Phase 1 body is a combinator over a list of leaf rules.
- The schema describes the body as a node with a `kind` and a list of child nodes, so allowing deeper trees later is an additive change.
- The trace is already a tree, with one level in Phase 1.
- When nesting is enabled, the validator rejects cycles (references have to form a DAG) and enforces a maximum depth.

## Consequences

- Phase 1 is easier to build, test and explain.
- Policies that need a combinator inside a combinator have to be flattened until a later phase.
- A schema version bump is not needed to introduce deeper trees, if the node model is built as described.

## Confirmation (2026-12-09)

- A flat body (one level of combinator over leaves) in Phase 1: accepted (TASK-001.7), consistent with ADR-010 — the one-`Rule`-type model is unchanged; the Phase 1 depth limit is a validation restriction (the schema admits depth, the validator enforces the flat profile), and the node schema (`kind` + child nodes) makes deeper trees an additive change with no schema version bump.
- Composition by reference stays in Phase 3 (FR-1.10), validated as acyclic (a DAG) with a maximum depth enforced when nesting is enabled.
