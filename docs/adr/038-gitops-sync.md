# ADR-038: Git is synchronised into Studio by a command the pipeline runs

- Status: Proposed (written 2026-12-11 under FEAT-008.4; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D34
- Related: ADR-002, ADR-019, ADR-020, ADR-025, ADR-033, FR-2.7, FR-2.15, FR-6.1, FR-6.7
- Settled by: FEAT-008.4

## Context

FR-6.7 asks for policies as code, synchronised from Git. Studio is where a policy becomes a version: it validates, runs the saved test cases, applies namespace constraints and review, signs and distributes. The command line can already publish one file.

Forces:

- There must be one path to a published version. A second path that skips a gate is the one that will be used.
- Git hosting differs per organisation, and credentials to read repositories are a liability to hold.
- A pipeline run can stop half way, and is run again. Running again must be safe.
- Deleting a file is easy to do by accident.

## Options considered

1. **Studio pulls from Git.** Studio is given a repository and a credential, and polls or receives webhooks. Git would be reached from the control plane, Studio would need a second identity model (who is the author of what Git says?), and every Git host needs its own handling.
2. **Git as Studio's store.** Versions become commits. It replaces the registry, the audit log and the review model with Git's, which do not carry what they carry (immutable versions with bundle hashes, rollouts, reviews tied to revisions).
3. **A command that the pipeline runs, using Studio's API.** Chosen.

## Decision

- `pm sync DIRECTORY` reads every policy file under the directory, validates and tests all of them locally, compares each with Studio, and publishes the ones that differ through the same API calls a person's publish makes. Nothing is sent when any file is invalid or fails a test case.
- It is idempotent: a policy that Studio has published as the file says is not touched, and a run that finds nothing to do writes nothing. A draft that waits for review is not asked for again; a changed file replaces the draft, which makes the old request lapse.
- The pipeline is an identity like any other. Review, where required, applies to it, and it cannot approve what it asked for.
- The Git commit is the note of each publish: it is shown to the reviewer and written to the audit entry. Studio's publish now records the comment also when no review is needed.
- A policy that is in Studio and not in the directory is reported, never retired.
- Policies are published in the order of their references, one after another, without a transaction across them.
- The client code is package `studioclient`, shared with the command line's publish and with the Kubernetes operator (FR-6.8).

## Consequences

- Studio never holds a Git credential and does not know that Git exists. Any system that can run a command can be the source.
- Synchronisation happens when the pipeline runs, not continuously. A change made in Studio's editor to a policy that Git also holds stays until the next run, and is then replaced.
- Two reviews (the pull request, and Studio's where required) unless the organisation turns one off. That is left as their decision.
- A run that fails in the middle leaves some policies published. The next run completes it.
- Promotion beyond the first environment is not part of the synchronisation.

## Open points for the owner

- Whether a retire operation is wanted in Studio, and with it a `--prune` that the directory could drive.
- Whether sync should also carry shared outcome types and profiles.
- Whether a signed commit or a verified pipeline identity should be something Studio can require of a publish.
