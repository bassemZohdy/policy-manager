# ADR-040: Feedback analytics are a report from the stored decisions, and an override is a note on one

- Status: Proposed (written 2026-12-11 under FEAT-008.6; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D36
- Related: ADR-004, ADR-011, ADR-019, ADR-023, ADR-024, ADR-026, FR-2.16, FR-5.4, FR-5.5, FR-5.6
- Settled by: FEAT-008.6

## Context

FR-5.6 asks for feedback analytics: rules that fire often, that conflict, or whose decisions people override, feeding reviewed changes, and never applied automatically. Studio already keeps the decision records the runtimes send (ADR-026), with the trace of each.

Forces:

- The trace lists the rules that were evaluated and which fired. It does not say which rule gave the answer: under deny-overrides, max, sum or a collecting table several rules fire, and the outcome of a rule can be an expression, so a reader cannot work it out afterwards.
- The trace is part of the output contract, compared by the conformance vectors and carried by the gRPC interface and four SDKs.
- Studio does not see what happens after a decision. That a person decided otherwise is known to the person or to the system they work in.
- Records hold request inputs. Who may read them is settled (ADR-019, ADR-024).
- A system that changes policies from statistics would be a second way to change a policy, without an author.

## Options considered

1. **Work out the deciding rule from the trace.** Exact only for first-match. Wrong or unknown for the other combinators.
2. **Add the deciding rule to the trace.** Exact, and a change of the output contract, the vectors, the gRPC message and every SDK for something callers do not need.
3. **Let the evaluator name the deciding rules beside the output, and the decision log record it.** Chosen.

For overrides: a field on the decision record (records are written once and never changed), a separate feedback service, or a note kept beside the decision. The note was chosen.

## Decision

- The evaluator names the rules an outcome comes from (`core.Output.DecidedBy`): the one rule that decided, or every rule a sum or a collecting table put together. It is empty when the default or onIndeterminate answered. It is not in the output contract and not sent to a caller. Verdict writes it on the decision record as `decidedBy`.
- `GET /v1/policies/{id}/analytics` reports on the stored decisions of a policy, optionally of one environment, one version and a period: per rule how often it was reached, fired, decided, fired while other rules gave the answer, and could not be evaluated; the rules of the version that never decided; how often and how shadow versions said something else than the caller got; and the overridden decisions. It reads the newest 50,000 matching decisions and says when there were more.
- A record without `decidedBy` (written by an older runtime) is attributed when exactly one rule fired, and counted as unattributed otherwise. Nothing is guessed.
- An override is a note on a stored decision: `PUT /v1/decisions/{decision}/override` with a reason, optionally what the person decided and for whom it is recorded. One per decision, replaceable, removable, written to the audit log, removed with the decision when the retention ends. The record of a shadow version cannot be overridden.
- Both need the permission `audit`, with the namespace limits of the decision store. Whoever may read a decision may write the note on it.
- Nothing in this changes a policy, a draft, a test case or a deployment. The report is read by a person, who changes the policy the way every change is made, through validation, tests and review.

## Consequences

- The counts are exact for records of runtimes from this version on, for every combinator.
- Analytics cover what Studio stores: they need the decision store and reach back as far as its retention. There is no aggregate kept beyond it.
- A report is computed when asked, by reading records. With PostgreSQL that is a scan of the policy's records in the period, bounded by the limit. No counters are maintained.
- "Never decided" is about the decisions of the period. A rule that guards a rare case is listed until the case comes up; the report says so and decides nothing.
- A decision is identified by the id of its record. Callers do not get that id today, so an override is recorded by someone who finds the decision in Studio, by its time, policy and input.
- `decidedBy` is one more field of the decision record, which has no published schema.

## Open points for the owner

- Whether a decision should carry an id the caller receives, so that a case system can record an override without a person looking the decision up.
- Whether recording an override should have a permission of its own instead of `audit`.
- Whether aggregates should outlive the retention of the records.
- Whether `decidedBy` belongs in the trace after all, as a change of the output contract.
