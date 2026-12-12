# ADR-032: A classifier leaf returns scores, and thresholds in the policy decide

- Status: Proposed (written 2026-12-11 under FEAT-007.3; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D28
- Related: ADR-007, ADR-013, ADR-030, ADR-031, FR-6.3, FR-5.2, NFR-12
- Settled by: FEAT-007.3

## Context

FR-6.3 asks for a classifier leaf for content guardrails. A classifier gives a score for a label; someone has to say from which score a text is refused. The plan left open whether such a guardrail needs another trace shape.

Forces:

- The threshold changes decisions, so it must not be in the classifier or in configuration (ADR-007).
- A guardrail must not pass a text because the classifier said nothing about it (NFR-12).
- A classifier needs the text, not the rest of the input.

## Options considered

1. The classifier service applies thresholds and returns an outcome, as any evaluator can since ADR-030. The threshold is then outside the policy and its versions.
2. Scores become input fields that later rules test with conditions. Flexible, but a leaf would change what a condition sees, and conditions depend on the input alone (ADR-004).
3. **The leaf carries the thresholds: a list of label, threshold and outcome, read in order.** Chosen.

## Decision

- A leaf of type `classifier` can have `classify: { text, labels: [{ label, atLeast, then }] }`. `text` names the input field with the text. `atLeast` is above 0 and at most 1. `then` has a fixed outcome, a reason and obligations.
- Core sends the evaluator the text and the distinct labels, not the input, and expects a score from 0 to 1 for each.
- The first entry whose score is at least its threshold fires. None: the leaf does not apply.
- A text that is absent or empty is not sent and the leaf does not apply. A text that is not a string is INDETERMINATE (`INVALID_INPUT`).
- A label without a score, or a score outside 0 to 1, is a failure of the evaluator (`EVALUATOR_ERROR`) and counts for the circuit breaker.
- The trace node keeps the shape of a rule and adds `scores` for the labels asked about, whether or not a threshold was reached.
- Without `classify` a classifier leaf answers with an outcome itself (ADR-030). `classify` on another type is `CLASSIFY_TYPE`.

## Consequences

- A threshold is reviewed, versioned and audited like any other part of a policy, and one classifier serves policies with different thresholds.
- Scores are in the trace and therefore in the decision log; redaction paths (FR-5.2) do not reach into the trace.
- Only one text per leaf. A policy that screens two fields has two leaves and two calls.
- The outcome of a label is fixed; it cannot be computed from the score.
- Absent text passes the leaf. A policy that must have the text makes the field required in its input schema, which makes its absence INDETERMINATE.

## Open points

- A mapping onto the API of a specific model server; today a classifier speaks the evaluator protocol (ADR-031).
- Combining labels (for example two scores together) in one entry.
- Whether the text sent to a classifier should honour the policy's redaction paths.
