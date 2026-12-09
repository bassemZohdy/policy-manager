# ADR-004: Deterministic evaluation, agents as leaves only

- Status: Accepted
- Date: 2026-12-09
- Related: ADR-003, ADR-009, ADR-011, NFR-6, FR-1.7, FR-6.4

## Context

Replay, audit and a stable guarantee that the same input gives the same result all depend on deterministic evaluation. At the same time, some useful evaluators are not deterministic: AI agents and probabilistic classifiers.

## Decision

- Conditions are pure functions of the input. No I/O, no clock, no randomness, no mutable state. Time and other context a policy needs arrive in the input, or in a context block that is recorded in the decision log, so a decision can be replayed.
- Combinators are deterministic. Those used for nesting are associative with `NOT_APPLICABLE` as the identity, so regrouping children does not change the result. Strategies that are not associative on outcomes, such as majority or weighted scoring, accumulate an associative quantity (counts or sums) and apply the threshold once, at the root.
- Non-deterministic evaluators can only be **leaves**. They start in shadow or advisory mode. Promotion to enforce is a reviewed change and is recorded in the audit log.
- Deterministic leaves are evaluated first. With a short-circuiting combinator the agent is called only when they have not already decided.
- Every decision records what is needed to replay it: input, bundle hash, trace, and the identity and version of any evaluator that answered.

## Consequences

- Replay and what-if analysis (Phase 3) work for deterministic policies. For an agent leaf, replay needs the recorded agent output.
- Callers have to supply the facts a policy needs. A condition cannot fetch or enrich data.
- The expression language must make side effects impossible (ADR-009).
- Non-determinism enters the system only at named leaves, and the trace shows exactly where.

## Alternatives considered

- **Allow time and similar functions inside conditions.** More convenient, but it breaks replay.
- **Let an agent be the root evaluator.** It removes the guarantees this record exists to protect.
- **Apply learned changes to rules automatically.** Changes always go through review. Nothing is applied automatically (FR-5.6).
