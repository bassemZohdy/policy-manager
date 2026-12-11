# ADR-028: Outcome types are shared by name and pinned at publish, a rule set can ask another policy, and escalate is a status of its own

- Status: Proposed (written 2026-12-11 under FEAT-006.7; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D9, D24
- Related: ADR-003, ADR-004, ADR-005, ADR-011, ADR-013, ADR-022, ADR-023, ADR-024, FR-1.9, FR-1.10, FR-4.3, FR-4.8
- Settled by: FEAT-006.7

## Context

Three additions to the policy model were left for Phase 3:

- FR-1.9: a shared registry of outcome types, so callers of different policies know what to expect. Until now every policy defined its own type inline (D9).
- FR-1.10: composing policies by reference, validated as acyclic.
- FR-4.8: `escalate` as a way to handle a decision that cannot be evaluated. The schema reserved the word and Core refused it.

Forces:

- A published version never changes and says by itself what it does (ADR-003, ADR-005). Verdict has no connection to the Registry at decision time (ADR-002).
- A decision is a function of the input and the bundle (ADR-004). The bundle hash in a decision record must be enough to say which rules ran.
- A failure must never read as an allow (NFR-12).

## Decision

### Shared outcome types

**Registry.** Studio keeps outcome types by name: `GET /v1/outcome-types` (permission `read`), `PUT` and `DELETE /v1/outcome-types/{id}` (permission `configure`). A type is a definition as in a policy document, a decision enum or a typed value, with an optional description. Changes are recorded in the audit log as `outcome-type.save` and `outcome-type.delete`.

**In a policy.** `outcomeType: { ref: <name> }`. A draft may give the name alone, or the name and a definition. When a draft is validated, tried or published, the registered definition is used; a definition in the draft that differs is reported (`OUTCOME_TYPE_REPLACED`, a warning), and a name that is not registered is an error (`OUTCOME_TYPE_NOT_FOUND`).

**Pinned at publish.** Studio writes the definition next to the name into the version it publishes. A published version keeps that definition: a later change to the shared type, or its removal, does not touch it. Verdict and the CLI read the definition in the document and need no registry.

**Migration (D9).** Inline types stay valid, so nothing has to migrate. A policy moves to a shared type when its author names one.

**Changing a type.** A type can be saved again or deleted at any time. Drafts take the new definition at their next check; published versions keep theirs until the policy is published again. Studio does not list or republish the policies that use a type.

### References

**Shape.** A child of a rule set can be `{ kind: policy, id, policy: <other id>, use: rules | answer }`, with `priority` under the priority combinator. The other policy gets the same input, validated against its own input schema. Its result stands where a rule's result would, so every combinator works on it without change.

**`use` is required.** `rules` takes what the other policy's rules decide; its `default` and `onIndeterminate` are not applied. `answer` takes what the other policy would answer a caller; an answer of `INDETERMINATE` or `ESCALATE` is indeterminate at the node. The first form is for layering ("the company rules, then ours"): a policy with a default always answers, so under `answer` the rules after the reference would never be reached. The second is for delegation ("whatever that policy says"). There is no default between the two, because the wrong one silently changes decisions.

**Which version.** A reference names a policy, not a version. It resolves to the version that answers callers in the same bundle. Promoting the other policy therefore changes what the referring policy decides, without a new version of the referring policy; the bundle hash in each decision identifies the combination. A policy that only has a shadow version there is not found.

**Checks.** Core refuses a reference to a policy that is missing (`REFERENCE_NOT_FOUND`) or invalid (`REFERENCE_INVALID`), a cycle (`REFERENCE_CYCLE`), a chain of more than five policies (`REFERENCE_TOO_DEEP`), two policies whose outcome type definitions differ (`REFERENCE_OUTCOME_TYPE`), a reference from an enforce policy to an advisory one (`REFERENCE_MODE`) and a reference that is the whole body (`REFERENCE_AS_BODY`). The rules of the other policy count toward the rule limit.

**In Studio.** A draft is checked against the versions active in the first environment. A policy refers to policies of its own namespace or to policies without a namespace (`REFERENCE_NAMESPACE`), so a team cannot make its decisions depend on rules it may not read, and a namespace cannot be bypassed by reference. Every change to an environment builds its bundle with references resolved; a change that would leave a policy with a reference that cannot be resolved, for example a rollback that removes the other policy, is refused with 409 and names the policy.

**Trace.** The node of a reference carries the other policy's id and version, whether its default or failure setting was applied, and the trace of its rules.

### Escalate

`onIndeterminate: escalate` answers a decision that cannot be evaluated with `status: ESCALATE`, no outcome, the reason "The policy could not be evaluated and asks for the decision to be escalated", and the cause in `trace.indeterminate`. It is a status, not an outcome, so it works for every outcome type and cannot collide with a decision named by a policy. Only `onIndeterminate` produces it.

A caller treats `ESCALATE` as "do not proceed; hand the decision on". A caller that does not know the status must treat it as it treats `INDETERMINATE`, which the absence of an outcome forces.

## Consequences

- `ESCALATE` is a new value of `status` in the output, on HTTP, gRPC and in the decision log. Callers that switch on the status need a branch for it.
- Verdicts must be upgraded before a policy with a reference, a named outcome type or `escalate` is published: an older Verdict refuses the whole bundle, because it refuses a document it cannot compile, and keeps the bundle it has.
- A policy with references is no longer self-contained. What it decides depends on another policy's active version. The trace and the bundle hash say which; the history of the referring policy alone does not.
- Promoting or rolling back a policy can change the decisions of the policies that refer to it. Studio does not yet show who refers to a policy before a promotion.
- Two policies that use the same shared type can pin different definitions if the type changed between their publishes. A reference between them is then refused until both are published again.
- The CLI resolves a reference among the policy files in the same directory, and needs the definition of a shared type written in the file.

## Open points for the owner

1. Whether a reference should be able to pin a version. It would make a referring version self-contained, and would stop a fix to the shared policy from reaching the policies that use it.
2. Whether references across namespaces should be allowed with an explicit grant.
3. Whether changing a shared type should need review, or list the policies that use it.
4. Whether `ESCALATE` should carry a target (a queue, a role). It carries none today; the policy id and the reason are what the caller has.
