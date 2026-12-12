# ADR-022: A sequence in every bundle, and refusing bundles that are not newer

- Status: Proposed (written 2026-12-11 under TASK-010; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D18
- Related: ADR-005, ADR-012, ADR-018, ADR-020, FR-3.1, FR-3.3, FR-3.5, NFR-7, NFR-12
- Settled by: TASK-010

## Context

A bundle signature (ADR-018) says that Studio built these bytes for this environment. It does not say when. Every bundle that was ever signed stays validly signed, so whoever can answer for the bundle address, or write the bundle file a Verdict starts from, can hand a Verdict an old bundle and bring back a rule that was corrected or withdrawn. The security review of Phase 2 recorded this as its one open medium finding (`docs/security-review.md`, finding 1).

Forces:

- Verdict must keep working with Studio down, and must be able to start from a file (ADR-002, FR-3.5). Protection cannot depend on asking Studio what is current.
- A bundle is identified by the hash of its bytes, and what orders bundles has to be covered by the signature. Anything outside the bytes can be changed by the same attacker.
- A rollback done by a person is legitimate: Studio publishes the old content as a new version, and that has to reach the runtimes.
- A Registry can be restored from a backup or replaced. Its bundles then start again from an earlier point, and runtimes must not be stuck for ever.
- Runtimes of the previous build must keep reading the bundles that tools build without Studio (tests, the benchmark, conformance).

## Options considered

1. **Leave it to TLS and file permissions.** No change. The signature then protects against a forged bundle and not against a replayed one, which is not what an operator expects from "signed bundles".
2. **A build time in the manifest, and refuse older.** Needs no state in Studio, but depends on the clock of every Studio instance, and two bundles built within one clock step have no order.
3. **A sequence in the manifest, per environment, assigned by Studio.** Chosen. Order is exact and independent of clocks.
4. **Expiry: bundles valid for a limited time, re-signed periodically.** Bounds how old a replay can be without any state in Verdict, but makes Verdict depend on Studio staying up to keep its bundle valid, against ADR-002.

## Decision

**Every bundle that Studio builds carries a sequence**, a positive integer in `manifest.json`. Within one environment each new bundle has the sequence of the previous one plus one, whatever caused it: a publish, a promotion, or a rollback that is published. Studio reads the previous sequence from the environment's current bundle, inside the transaction that stores the new one, so the Registry needs no new table or column and several Studio instances cannot assign the same number.

- The sequence is part of the bundle bytes. It changes the hash and is covered by the signature.
- A manifest with a sequence has `schemaVersion: 2`. A bundle built without one is written as version 1, byte for byte as before. This build reads both; a Verdict of an earlier build refuses version 2 and says which versions it reads.

**A Verdict that verifies signatures refuses a bundle that is not newer than its active one.** After the signature, the content and the environment are checked, a bundle whose sequence is not higher than that of the active bundle is rejected like any other bad bundle: the active bundle stays, the rejection is counted and logged, and the fleet view shows it. A bundle without a sequence is older than any bundle with one. The active bundle offered again is not a replay.

- Only where `sync.trustedKeys` is set. Without a signature a bundle can claim any sequence, so checking it would protect nothing and would only get in the way of development setups that restart with an empty Registry.
- What Verdict remembers is its active bundle. Across a restart that memory is the bundle file: with `sync.saveBundle` the last activated bundle is the first one loaded at the next start, and the bundle endpoint cannot go below it. Without a saved bundle a restarted Verdict takes whatever verified bundle it is given first.
- `sync.acceptOlderBundles` switches the check off. It is for the time after a Registry was restored or replaced, and is meant to be set back.
- The active sequence is shown by `/readyz` and the metric `verdict_bundle_sequence`.

## Consequences

- A replayed bundle is refused by every Verdict that has seen a newer one and verifies signatures. This is tested with a real Studio, a real Verdict and a replaying proxy between them (`e2e.TestReplayedBundleIsRefused`), and from the file and across a restart (`verdict.TestOlderBundleIsRefused`).
- Not covered: a Verdict that never saw the newer bundle (a new instance, or one restarted without a saved bundle) accepts the old one; so does a Verdict whose bundle file an attacker can replace before a start. Closing that needs either storage the attacker cannot write or a freshness statement from Studio, which is option 4 with its cost. Serving bundles over TLS and protecting the bundle file remain necessary.
- Building the same policies twice no longer gives the same bundle in Studio, because the sequence differs. `bundle.Build` without a sequence is still reproducible, and that is what the reproducibility test covers. Publishing content that was active before gives a new bundle with a new hash.
- Restoring a Registry from a backup needs one extra step on runtimes that verify signatures: `sync.acceptOlderBundles` until they have the restored bundle, or removing the saved bundle and restarting.
- Rolling out: Verdicts are upgraded before Studio, because an earlier Verdict does not read manifest version 2.

## To confirm

- Whether the check should also apply without trusted keys. It was left out because it adds no protection there.
- Whether a restored Registry should continue from the highest sequence it ever issued, which would need that number stored outside the backup.
