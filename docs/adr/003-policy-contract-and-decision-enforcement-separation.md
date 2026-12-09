# ADR-003: Policy contract, and decision separate from enforcement

- Status: Accepted
- Date: 2026-12-09
- Related: ADR-004, ADR-010, FR-1.1 to FR-1.7

## Context

The goal is one model that serves guardrails, authorization, business rules, routing and scoring. These purposes differ in how a decision is computed and in what a decision looks like, but not in the shape of the question: facts go in, a decision comes out.

## Decision

- A **policy is defined by its contract**: a versioned, scoped definition that maps a typed input to a typed output. How the output is computed is an implementation of the policy's body, not part of its definition.
- The body can be a single rule, a rule set with a combinator, a decision table, external code or an engine, or an agent.
- The output has one shape for every purpose: `status` (`FIRED`, `NOT_APPLICABLE` or `INDETERMINATE`), `outcome` (when fired), `reason`, `obligations` and `trace`.
- **The platform decides and the caller enforces.** A policy has no side effects. Obligations in the output are instructions to the caller (log this, ask for approval, redact this field), never actions the platform performs.
- A purpose is a profile: a preset over the configurable fields (outcome type, combinator, default, failure mode). It is not a different kind of policy.

## Consequences

- Decisions are safe to replay and audit, because evaluating a policy changes nothing.
- Integrations (gateway adapters, SDKs) own enforcement. Each needs its own adapter.
- Typed outcomes need a schema so callers know what to expect. Inline types come first, a shared registry later (D9).
- The body type decides how much can be checked before running a policy (ADR-004 covers the non-deterministic bodies).

## Alternatives considered

- **The engine enforces, for example by calling APIs.** Convenient, but it mixes decision and action, makes replay unsafe and widens the platform's permissions.
- **A separate engine per purpose.** Each would be simpler, but it brings back the scattered authoring, deployment and audit this project is meant to remove.
- **Boolean decisions only.** Too narrow for MODIFY, computed values, routing and obligations.
