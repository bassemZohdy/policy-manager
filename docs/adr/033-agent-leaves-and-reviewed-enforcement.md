# ADR-033: An agent leaf comes last, and enforces only in a version that records its review

- Status: Proposed (written 2026-12-11 under FEAT-007.4; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D29
- Related: ADR-004, ADR-023, ADR-025, ADR-030, FR-6.4, FR-2.15, FR-4.9, NFR-12
- Settled by: FEAT-007.4

## Context

FR-6.4: an agent leaf is shadow or advisory only, promotion to enforce is reviewed, and deterministic leaves run first so the agent is called only when they have not decided. ADR-030 refused every policy with an agent leaf in mode enforce and left the reviewed way open.

Forces:

- A runtime must be able to tell an approved enforcing agent from one that was not approved, from the bundle alone.
- Review in Studio can be switched off (ADR-025). The rule for agents must not depend on that switch.
- "Called only when the rules did not decide" must be a property of the policy, not of how a combinator happens to be implemented.

## Options considered

**Order**

1. Core evaluates deterministic children first under every combinator and skips the agent when the result is settled. What "settled" means differs per combinator and would change the trace order.
2. **An agent leaf is allowed only in a first-match rule set, with nothing but agent leaves after it.** Chosen. First-match already stops at the first child that decides.

**Enforcing**

1. A setting of the runtime that allows enforcing agents. Operational configuration would change decisions (ADR-007).
2. Studio keeps the approval in its own records and the runtime trusts the bundle. A runtime, the CLI and a reader of the policy could not see that it was approved.
3. **The published version carries the record of the review, and Core refuses an enforcing agent without it.** Chosen.

## Decision

- `AGENT_ORDER`: an agent leaf is a child of a first-match rule set, and only agent leaves follow it.
- A policy with an agent leaf and mode enforce is valid only with `agentEnforcement: { requestedBy, approvedBy, review? }`, two different people (`AGENT_MODE`, `AGENT_APPROVAL`). The record on any other policy is an error.
- Studio adds the record when a review of the publish is approved. A publish of such a draft always becomes a review, also where review is not required, and is refused where Studio cannot tell people apart (not `auth.mode oidc`). The rules of ADR-025 apply: not the requester, not an author of the draft.
- A draft never carries the record: Studio removes it when a draft starts from a version and refuses to publish a draft that has it. Every enforcing version is therefore reviewed on its own.
- With `core.Options.AgentReviewPending`, used where policies are written, an enforcing agent without the record is the warning `AGENT_NEEDS_REVIEW`, so the draft can be saved, tested and sent for review. Runtimes and the CLI do not set it.
- The review, the audit entries of the request and of the publish, and the reviews page say that the change lets an agent enforce.
- Promotion of an approved version to another environment follows the ordinary rules; the approval is of the version.

## Consequences

- Shadow and advisory stay the way to try an agent; going to enforce is a visible, recorded step by two people.
- Core checks the form of the record, not who wrote it. Someone who builds and signs a bundle outside Studio can write the record. The bundle signature is the boundary of that trust.
- An agent cannot be used under deny-overrides or the other combinators, and cannot be followed by a rule.
- A policy that refers to a policy with an agent leaf follows the reference rules of ADR-028; an enforcing policy cannot refer to an advisory one.
- A small edit of an enforcing policy with an agent needs a new review.

## Open points

- Whether an approval should expire, or be tied to the evaluator's reported version.
- Whether a namespace may forbid enforcing agents altogether (ADR-024).
- A built-in way to call a model as an agent; today an agent is a service that speaks the evaluator protocol.
