# ADR-024: Namespaces, namespace constraints and roles limited to a namespace

- Status: Proposed (written 2026-12-11 under FEAT-006.2; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D20
- Related: ADR-006, ADR-011, ADR-019, ADR-023, FR-2.14, FR-2.17, FR-7.8
- Settled by: FEAT-006.2

## Context

Studio so far has one flat set of policies, and a role holds everywhere. FR-2.17 asks for namespaces that separate teams or units, and FR-7.8 for constraints per namespace that are enforced at publish, with the example that a security namespace requires a default of DENY and DENY on failure.

Forces:

- Callers ask Verdict for a policy by id. Introducing namespaces must not change the decision API or the ids in use.
- What a namespace requires has to be visible to the author while writing, and not only as a refusal at publish.
- A constraint such as "DENY on failure" is about what the policy does, and `fail-closed` and `{ outcome: DENY }` do the same thing for a policy whose closed outcome is DENY.
- Roles come from the identity provider's token (ADR-019). Studio stores no users.
- Configuration values are scalars; structured operator content (profiles) already lives in files.

## Options considered

1. **Namespace as a prefix of the id** (`security/email-guardrail`). Makes the namespace part of the name callers use, and changes every path and pattern that carries an id.
2. **Namespace as a property stored next to the policy**, outside the document. Could be changed without a new version, and would not travel in the bundle.
3. **Namespace as a field of the policy document, fixed at creation.** Chosen.

## Decision

**A policy may name a namespace** in the optional field `namespace`. Policy ids stay unique across the Registry, and the decision API does not change. The namespace is set when the policy is created and cannot change afterwards: a draft whose namespace differs from the policy's is refused. A policy without the field belongs to no namespace. The field travels in the bundle and does not affect a decision.

**Namespaces are declared by the operator** in the file named by `studio.namespaces.file` (`spec/namespaces.schema.json`), read at startup. A policy that names a namespace which is not declared is invalid (`UNKNOWN_NAMESPACE`).

**A namespace may carry constraints**, checked with every validation of a policy of that namespace. A violation is an error with the code `NAMESPACE_CONSTRAINT`, so the draft is invalid, the author sees why in the editor, and a publish is refused like any publish of an invalid draft.

- `defaultOutcome`: the policy must have a default, with one of the listed outcomes.
- `indeterminateOutcome`: when the policy cannot be evaluated it must answer one of the listed outcomes. `fail-closed` and `fail-open` count as the outcome they stand for; `error` and `escalate` give no outcome and do not satisfy it.
- `modes`: the modes a policy may be published in.

**A role can be limited to one namespace**, written `role@namespace` in the roles claim. It gives the role's permissions for the policies of that namespace only:

- operations on one policy need the permission in that policy's namespace; creating a policy needs `write` in the namespace the document names;
- the policy list holds what the caller may read;
- what is shared needs a role without a limit: profiles (`configure`), the whole audit log (the log of one policy is readable with `audit` in its namespace), and policies without a namespace;
- validating or test-running a document, which stores nothing, and reading the namespaces, environments and runtimes need the permission in any namespace.

The session reports what holds everywhere (`permissions`) and what holds per namespace (`namespacePermissions`).

## Consequences

- Constraints are checked when a version is published, not when it is promoted. A version published before a constraint was added can still be promoted. Tightening a constraint therefore applies to the next version of each policy.
- Moving a policy to another namespace is not possible. The way is a new policy.
- A namespace removed from the file leaves its policies invalid until the file names it again; their published versions keep working.
- The shared token and mode none act as admin everywhere, as before.
- The environments and the fleet view show counts and runtimes of all namespaces to anyone with `read` somewhere. They carry no policy content.
- Runtimes of earlier builds reject a policy document with the new field, so Verdicts are upgraded before a policy with a namespace is published.

## Open points for the owner

- Whether constraints should also be checked at promotion.
- Whether a Studio should be able to require that every policy has a namespace.
- Whether constraints beyond these three are wanted first (allowed languages, required owner, required test cases).
