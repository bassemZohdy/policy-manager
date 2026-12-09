# FEAT-007 · Phase 4: pluggable evaluators

## Goal

Open evaluation beyond deterministic rules: external engines, classifiers and agents as evaluator leaves behind the ADR-015 leaf interface, with agents never enforcing without a reviewed promotion.

Exit (from the original phased plan): a policy mixing deterministic rules and an agent leaf runs in shadow mode with full traces showing which evaluator answered, and the agent can never become enforcing without a reviewed promotion.

## Scope

Epics, each to be decomposed when the phase starts:

- **Leaf interface.** A stable contract for evaluator leaves, registered in the same registry as condition engines (ADR-015), with per-evaluator timeout and circuit breaker (FR-4.10, FR-1.11). The timeout that maps to INDETERMINATE is part of the policy, not of deployment configuration (ADR-007).
- **External engines.** OPA/Rego and DMN leaves (FR-6.2).
- **Classifier leaf** for content guardrails (FR-6.3).
- **Agent leaf**, shadow or advisory only, with deterministic leaves ordered first (FR-6.4).
- **Adapters.** Envoy ext_authz, behind its own flag (FR-8.14), and an agent-gateway guardrail webhook (FR-6.5).
- **Embeddable library** mode (FR-4.11).

## Out of scope

New condition languages (ADR-009 decided CEL; alternatives stay behind the engine registry). Promotion workflows (Phase 3).

## Decisions

- Agent leaves are shadow or advisory only in this phase; enforcement requires a reviewed promotion (ADR-004, original plan).

## Open questions

- Whether classifier-based guardrails need a different trace shape than rule-based ones (parking lot).
