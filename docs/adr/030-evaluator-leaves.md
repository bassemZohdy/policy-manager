# ADR-030: An evaluator leaf is a child of a rule set, with its timeout and circuit breaker in the policy

- Status: Proposed (written 2026-12-11 under FEAT-007.1; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D26
- Related: ADR-004, ADR-007, ADR-013, ADR-015, ADR-023, ADR-028, FR-1.11, FR-4.10, FR-6.4, NFR-12
- Settled by: FEAT-007.1

## Context

ADR-015 said that external engines, classifiers and agents take part in a policy as evaluator leaves behind one interface, and left the shape of the leaf to Phase 4. A leaf differs from a rule in three ways: it can be slow, it can be unavailable, and it may not be deterministic.

Forces:

- A failure must never read as an allow (NFR-12), and a decision must not wait for an evaluator without bound.
- Operational configuration must not change a decision (ADR-007). How long a leaf may take, and when it is no longer called, change decisions.
- A policy must be valid or invalid where it is written, but Studio does not have the evaluators a runtime has.
- An agent must not be the only thing that decides (FR-6.4).

## Options considered

**Where a leaf can be**

1. As the whole body. The policy would then say nothing about a leaf that does not decide other than its default.
2. Called from a condition, as a function. Conditions would stop being deterministic and free of I/O (ADR-004).
3. **As a child of a rule set, where a rule or a reference can be.** Chosen. The combinator already says what an `F`, `N` or `I` of a child means, and the order of the children says when the leaf is asked at all.

**Where the timeout and the circuit breaker are set**

1. In the configuration of the runtime, with the address of the evaluator. Two runtimes with the same bundle could then answer differently for the same input and the same evaluator behaviour.
2. **In the policy, per leaf; the timeout is required.** Chosen. Only where the evaluator runs and how it is reached stays in configuration.

**A runtime that does not have the evaluator**

1. Load the bundle and answer INDETERMINATE for that leaf. Safe, but the failure shows up one request at a time.
2. **Refuse the bundle and keep the one in use.** Chosen for Verdict, as for any bundle it cannot load.

## Decision

- A leaf node is `{ kind: evaluator, id, evaluator, type, timeout, params?, breaker?, priority? }`, as a child of a rule set. `type` is `engine`, `classifier` or `agent` and is stated in the policy, so the rules for a type are checked where the evaluator is not present.
- The evaluator contract is `core/evaluator`: capabilities (name, type, deterministic, version) and `Evaluate(ctx, request) (result, error)`. The request carries the policy, version, node id, the input and the leaf's `params`. The result is `FIRED` with an outcome, reason and obligations, or `NOT_APPLICABLE`.
- An error, a panic or an answer that is not a result is INDETERMINATE with the cause `EVALUATOR_ERROR`; no answer within `timeout` is `EVALUATOR_TIMEOUT`, and Core stops waiting also when the evaluator ignores the deadline; an open circuit or a leaf with no evaluator bound is `EVALUATOR_UNAVAILABLE`. The reason of each is a fixed text: what an evaluator said when it failed goes to the trace message, not to the caller's reason.
- The circuit breaker opens after `breaker.failures` failures in a row (default 5) for `breaker.cooldown` (default 10s), then lets one call through. Its state is per leaf and per loaded bundle.
- The outcome a leaf returns is checked against the policy's outcome type; one that does not fit is `INVALID_OUTCOME`.
- Compile with a list of evaluators (Verdict always has one, possibly empty): a name that is not in it is `EVALUATOR_NOT_FOUND`, one of another type `EVALUATOR_TYPE`. Compile without one (Studio by default): the leaf is checked for form only and is `EVALUATOR_UNAVAILABLE` when evaluated.
- A policy with an agent leaf is refused in mode `enforce` (`AGENT_MODE`). The reviewed way to enforce is FEAT-007.4.
- The trace node of a leaf carries `evaluator` and `evaluatorType`.

## Consequences

- The policy document, the output schema, the gRPC trace message and the set of causes grow; all additions are optional fields or new enum values. A caller that switches on the cause sees three new ones.
- A decision with a leaf is as reproducible as its evaluator. The determinism guarantee (ADR-004) holds for a policy without leaves, and for one with leaves given the same answers.
- A Verdict must be given its evaluators before a bundle that needs them is published to its environment, or it stays on the bundle it has and reports the refusal.
- The circuit breaker makes a decision depend on earlier calls of the same runtime. This is deliberate and visible: the cause says that the circuit was open.
- The timeout is part of a published version, so changing it is a new version with its review and audit entry.

## Open points

- Studio test runs and saved test cases of a policy with leaves need a way to state what each leaf answers; today the leaf is not available there.
- Replay of a decision with a leaf asks the evaluator again. Recording a leaf's answer in the decision record, so that replay can use it, is not built.
- Whether a namespace can limit which evaluators its policies may name (ADR-024).
- The 30s upper bound for `timeout` is a guess for agents; a decision endpoint has its own, usually shorter, request timeout.
