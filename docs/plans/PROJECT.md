# Project plan

The active backlog lives in [TODO.md](../../TODO.md). Phase 0 and Phase 1 are planned directly in the TODO.md task tree. Phases 2 to 5 are governed by their root plan docs:

- [FEAT-005 · Phase 2: production core](FEAT-005-phase-2-production-core.md)
- [FEAT-006 · Phase 3: governance and lifecycle](FEAT-006-phase-3-governance-and-lifecycle.md)
- [FEAT-007 · Phase 4: pluggable evaluators](FEAT-007-phase-4-pluggable-evaluators.md)
- [FEAT-008 · Phase 5: scale and ecosystem](FEAT-008-phase-5-scale-and-ecosystem.md)

## Revisions

- 2026-12-09 · migrated the phased plan from TODO.legacy.md into the task tree: phases 2 to 5 became roots FEAT-005 to FEAT-008 with plan docs, the parking lot moved here, TODO.legacy.md removed.

## Parking lot

Ideas and risks to revisit, not scheduled.

- Authoring layers per purpose (decision tables for business analysts, Rego for engineers) compiled to the generic model (D8).
- Outcome-type registry and its migration path from inline types (D9).
- Whether classifier-based guardrails need a different trace shape than rule-based ones.
- Evaluating a visual editor library versus building one in-house.
- Policy testing guidance: coverage metrics for rules and table rows.
- Rate limiting and quotas on the decide API.
- Asynchronous decide over a message bus for batch and audit workloads, never on the interactive decision path (ADR-016).
- An MCP interface for authoring policies from agents. Not for decisions, because a tool the agent chooses to call is not enforcement (ADR-003, ADR-016).
- Whether interface flags need runtime reload before Phase 3.
