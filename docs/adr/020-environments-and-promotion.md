# ADR-020: Environments and promotion

- Status: Proposed (written 2026-12-11 under FEAT-005.8; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D16
- Related: ADR-005, ADR-012, ADR-018, ADR-019, FR-2.8, FR-2.11, FR-2.13, FR-3.1, FR-3.2, FR-3.6, FR-7.7
- Settled by: FEAT-005.8

## Context

Until now Studio had one bundle: every publish rebuilt it from the latest version of every policy, and every Verdict took it. FR-2.11 asks for environments, for example dev, staging and prod, and promotion between them. The requirement leaves open what an environment is in the Registry, what a promotion moves, and how a runtime gets the bundle of its environment and no other.

Forces:

- What runs in prod must be what was tried before it: the same policy version, not a new build from a draft.
- A version is immutable (ADR-005), so a promotion has nothing to copy or rebuild.
- A runtime must not start deciding with the bundle of another environment because an address or a file was mixed up.
- One Studio and one Registry should serve all environments; running a Studio per environment would need an export and import path that does not exist.

## Decision

**Environments are an ordered list in Studio's configuration**: `studio.environments`, for example `dev,staging,prod`. The default is one environment named `default`, which behaves as before. The list is configuration and not Registry data because it describes the deployment, and so that it cannot be changed through the API by someone who can publish.

**An environment is a set of active versions.** For each environment the Registry records which version of each policy is active there, as an append-only list of deployments; the newest deployment of a policy in an environment is its active version. A policy that was never deployed to an environment is not in it.

**A publish makes the new version active in the first environment** and rebuilds that environment's bundle. No other environment changes.

**A promotion makes one published version of one policy active in one environment** and rebuilds that environment's bundle; the other policies there keep their versions. Rules:

- Into the first environment any published version may go. That puts the first environment back to an earlier version without creating a new one.
- Into a later environment only a version that was, at some time, active in the environment before it. So prod cannot be given a version that skipped staging, and prod can be put back at once to a version it ran before.
- Promoting the version that is already active changes nothing and records nothing.

A promotion needs the `publish` permission (ADR-019) and is written to the audit log with the environment, the version and the bundle.

**Each environment has its own bundle.** The manifest names the environment, so the bundles of two environments differ even with the same policies. The policy file inside is the stored version's bytes: the manifest entry of a promoted policy carries the same hash in every environment it reaches.

**A runtime names its environment.** `verdict.sync.environment` makes Verdict ask the bundle endpoint with `?environment=<name>`, and makes it accept only a bundle whose manifest names that environment, from the endpoint or from a bundle file. The signature (ADR-018) covers the manifest, so a signed bundle of dev cannot be passed off as prod's. A Studio with several environments refuses a request that names none. Verdict's setting is optional, so that a single-environment setup needs no change.

**Saved test cases are not run again at promotion.** They gate the publish. The version is immutable, and test cases changed afterwards belong to the next version.

**A Registry from before environments** is prepared at Studio's first start: the latest version of every policy becomes active in the first environment, its bundle is built, and one audit entry records it. Bundles stored before that are kept and no longer served.

**Custom profiles** (FR-7.7) are stored in the Registry and managed through the API by holders of the new `configure` permission, which only `admin` has. They are listed with the built-in profiles and those of the profiles directory, whose ids they cannot take. A profile only pre-fills a new policy, so it is not tied to an environment.

## Options considered

| Option | Why not |
| --- | --- |
| Promote a whole bundle | Couples unrelated policies: one policy that is not ready blocks every other one |
| A Studio and Registry per environment, with export and import | Needs a transport for versions between Registries; nothing guarantees the imported bytes are the tested ones without more signing work |
| Rebuild from the draft or re-publish per environment | Version numbers would differ per environment and the promoted thing would not be the tested thing |
| Environments as Registry data, created through the API | A publisher could add an environment to route around the order; the list rarely changes |
| Require the version to be active *now* in the environment before | Blocks an immediate rollback in prod once staging has moved on |
| A bundle endpoint per environment with its own key | Useful, and possible later; one key keeps the first step small |

## Consequences

- `studio.environment` is replaced by `studio.environments`. The old name stops startup with a message, as every unknown setting does.
- The bundle hash in a version's record is the bundle of the first environment at publish.
- Removing an environment from the list hides it; its deployments stay in the Registry and return if the name is added again.
- One bundle key opens every environment's bundle. A runtime of dev that holds the key can read prod's policies. Since TASK-011 an environment can have keys of its own (`studio.interfaces.bundles.environmentKeys`), and then takes no other.
- Whoever may publish may also promote to the last environment. A separate permission for promotion to production is an open point for the review workflow in Phase 3.
- A policy cannot be removed from an environment yet; there is no policy deletion at all so far.
- Percentage rollout and instant rollback to the previous bundle (FR-3.6) remain Phase 3; this record gives them the per-environment bundle to work on.
