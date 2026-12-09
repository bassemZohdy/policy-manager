# ADR-010: Rule and policy typing

- Status: Accepted
- Date: 2026-12-09
- Decision ID: D3
- Related: ADR-003, ADR-011, ADR-013, FR-1.3, FR-1.4
- Settled by: TASK-001.4

## Context

A rule maps an input to an optional outcome. A policy also maps an input to an output, but adds a combination of rules, a default, scope and versioning. Because the two have the same shape, a combination of rules can itself be used wherever a rule is expected. The question is whether the model should say so, with one type, or keep them as separate types.

## Options

**A. One type, `Rule`.** A rule is `Input -> Output`. A leaf is a condition rule or an evaluator. A composite is a combinator over child rules. A *policy* is a root rule plus metadata: id, version, scope, schemas, default, failure mode and mode.

**B. Separate types** (rule, policy, policy set), as in XACML.

| | A. One type | B. Separate types |
|---|---|---|
| Concepts to learn | Fewer | More |
| Nesting | Natural, same type at every level | Fixed levels |
| Schema | A `body` node that is a union of node kinds | One schema per type |
| Traces | A tree of nodes | Three kinds of node |
| Familiarity | Less common | Matches existing standards |

## Decision

**Option A: one type, `Rule`; a `Policy` is a root rule plus metadata.**

- It keeps the model small and makes nesting and later composition by reference straightforward.
- It matches the contract-first definition in ADR-003: a policy is defined by input and output, not by how its body is built.
- A policy stays a distinct, named, versioned and scoped thing, because it is the root rule plus metadata.

**B (separate types, as in XACML) is rejected:** more concepts to learn, fixed nesting levels, and three kinds of trace node, in exchange for familiarity with existing standards. A's costs — a union-typed `body` schema node and tree traces — are accepted in the Consequences below.

## Consequences

- The JSON Schema has a `body` node with a union of kinds: condition rule, rule set (combinator), table, evaluator.
- Traces are trees, and the UI has to render trees.
- How deep nesting may go in Phase 1 is a separate decision (ADR-013).

## Confirmation (2026-12-09)

- Single type with `Policy` as a root wrapper, as recommended: accepted (TASK-001.4), consistent with README §2 ("composites are rules too") and decision D3.
- Nesting depth in Phase 1 stays a separate decision (ADR-013, TASK-001.7).
