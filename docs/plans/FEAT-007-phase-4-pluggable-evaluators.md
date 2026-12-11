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

## Tasks

Decomposed 2026-12-11 into FEAT-007.1 to FEAT-007.7 in `TODO.md`:

1. The leaf in the policy model: contract, registry, node, timeout, circuit breaker, trace.
2. External engines over HTTP: a generic evaluator protocol, OPA/Rego and DMN.
3. Classifier leaf.
4. Agent leaf, with the rule that it enforces only after a reviewed promotion.
5. Adapters: Envoy ext_authz and the agent-gateway guardrail webhook.
6. Embeddable library mode.
7. Exit scenario.

DMN is reached as a decision service over HTTP, like OPA. No DMN engine is built in.

Done 2026-12-11. The exit scenario is `e2e/phase4_test.go`.

## Out of scope

New condition languages (ADR-009 decided CEL; alternatives stay behind the engine registry). Promotion workflows (Phase 3).

## Decisions

- Agent leaves are shadow or advisory only in this phase; enforcement requires a reviewed promotion (ADR-004, original plan).

## Open questions

- Settled by ADR-032: a classifier leaf keeps the trace shape of a rule and adds `scores` to its node.
