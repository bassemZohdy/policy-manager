# ADR-027: A change reaches a share of an environment's runtimes first, and an environment is rolled back in one step

- Status: Proposed (written 2026-12-11 under FEAT-006.6; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D23
- Related: ADR-002, ADR-016, ADR-018, ADR-021, ADR-022, ADR-024, ADR-025, FR-2.12, FR-3.6, NFR-4
- Settled by: FEAT-006.6

## Context

A publish or a promotion builds one bundle for an environment, and every runtime of that environment takes it at its next poll or notification (ADR-016, ADR-018). FR-3.6 asks for a canary or percentage rollout and an instant rollback to the previous bundle.

Forces:

- Runtimes pull. Studio does not address a runtime; it answers the one that asks (ADR-002).
- A runtime refuses a bundle whose sequence is lower than the one it has (ADR-022). Serving the previous bundle again to a runtime that has the new one does nothing.
- Runtimes say who they are when they ask for a bundle (ADR-021), unless reporting is switched off.
- An environment has one set of active versions, and the audit log and the history of a policy are written from it.

## Options considered

1. **A canary environment.** Operators add an environment "canary" before "prod" and point some runtimes at it. It needs no code, and it is already possible. It is not a share of the same runtimes, and withdrawing it is a promotion of the old version, policy by policy.
2. **Verdict decides** whether it takes a bundle, from a share in the bundle manifest. The share is then signed and cannot be raised without building a new bundle, and old runtimes ignore it.
3. **Studio serves two bundles per environment during a rollout and chooses by instance id.** Chosen.

## Decision

**Where it applies.** `studio.distribution.rollout.initialShare` lists the environments that take changes in steps, as `environment=percent` entries (`prod=10`). Without the setting nothing changes.

**Start.** When a publish or a promotion builds a new bundle for a listed environment, and the environment had a bundle before, a rollout starts. It records the bundle from before (the *stable* bundle), the versions that were active then, the share, who started it and when. A change that arrives during a rollout joins it: the share gets the newer bundle, the stable bundle stays what it was.

**Who gets what.** Studio puts an instance in one of a hundred buckets: the first four bytes of the SHA-256 of its instance id, modulo 100. An instance whose bucket is below the share gets the current bundle, the others get the stable one. The same instances go first in every rollout, and raising the share only adds instances. A runtime that does not report an instance id gets the stable bundle until the rollout ends. The fleet view says for each runtime which side it is on and compares it with the bundle it is meant to have.

**Raise.** `POST /v1/environments/{environment}/rollout` with `{"share": n}` raises the share. 100 ends the rollout. The share cannot be lowered, because the runtimes that have the new bundle would not go back (ADR-022). Notification streams of the environment are told to look again, although the hash they were told about is the same.

**Roll back.** `POST /v1/environments/{environment}/rollback` makes the versions from before active again and builds a new bundle from them, with the next sequence, which every runtime gets at once. During a rollout, "before" is the stable state, and the rollout ends. Without a rollout, it is the state before the newest deployment to the environment: the policy it touched goes back to the version it had, or leaves the environment if that deployment brought it in. The content of the bundle is the content from before; its hash and sequence are new. A rollback that would leave the environment without a policy is refused.

**Who may.** Both need the permission `publish` without a namespace limit (ADR-024), because both change what a whole environment runs. Neither waits for a review (ADR-025): raising gives more runtimes a bundle that was already reviewed, and a rollback returns to versions that were active before and must not wait for a second person during an incident.

**Record.** The audit log has `rollout.start`, `rollout.raise`, `rollout.complete` and `environment.rollback`, each with the environment, the share and the bundle hashes; a rollback lists the versions it restored. The entry of the publish or promotion that started a rollout carries the share. These four entries name no policy.

## Consequences

- A rollback reaches every runtime as fast as any bundle does: within the poll interval, or about a second with notification (NFR-4). The end-to-end test runs eight runtimes, half of them notified and polling once an hour, through a share, a raise and a rollback.
- The share is a share of instance ids, not of traffic. With four runtimes and a share of 10 percent it may be that no runtime is in the share; the environment view counts the runtimes on each side so that this is seen.
- Instance ids should be stable. A runtime that restarts under a new id may fall on the other side of the share. It then starts with the stable bundle; if it saved the new bundle to a file and verifies signatures, it keeps the new one, refuses the stable one as older (ADR-022) and shows as failing in the fleet view until the rollout ends.
- During a rollout the environment's "active version" in Studio is the new one, although most runtimes still decide with the one before. The Runtimes page shows the rollout; the list of policies does not.
- Studio keeps every bundle it built, to be able to serve the stable one. They were kept before as well; now one of them is read again.
- A rollback without a rollout undoes one deployment. Calling it twice undoes the rollback. To go further back, promote the version wanted.
- With several Studio instances, the "look again" signal after a raise reaches the notification streams of the instance that handled the request. Runtimes connected to another instance follow at their next poll.
- Decisions shipped to the store (ADR-026) carry the version that answered, so the decisions of the share can be compared with the others while the rollout runs.

## Open points for the owner

- Whether raising the share should need its own permission, or a review in environments where promotion needs one.
- Whether a rollback should also write an entry to the history of each policy it changed. Today the history of the policy shows the active version, and the audit log of the environment says why it changed.
- Whether steps should advance on their own after a time without errors. Today every step is a person's decision.
- Whether the share should be settable per publish instead of per environment.
