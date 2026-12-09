# ADR-005: Immutable bundles and pull-first distribution

- Status: Accepted
- Date: 2026-12-09
- Related: ADR-002, ADR-012, FR-3.1 to FR-3.7, NFR-4, NFR-5, NFR-12

## Context

Policies are authored in Studio and applied in Verdict (ADR-002). Verdict has to receive policy changes safely, never run a half-updated or broken policy set, and be able to explain which policy version produced any decision.

## Decision

- Publishing compiles the policies of an environment into one **bundle**. A bundle is immutable and content-addressed, and carries a manifest listing policy ids, versions and the hash of the build.
- Verdict **pulls** the active bundle with conditional requests. It validates the bundle completely (hash, and every policy compiles) and then swaps it in one atomic step. On any failure it keeps the bundle it has and reports the failure in metrics and logs.
- Verdict keeps its last-known-good bundle in memory. A Verdict started while Studio is unreachable is not ready until it has loaded a bundle. Starting from a local bundle file is added in Phase 2.
- Push notification (SSE, long-poll or webhook) is added in Phase 2 to shorten propagation delay. Polling stays as the fallback and as the source of truth.
- Every decision log entry carries the bundle hash.

## Consequences

- Rollout is eventually consistent, within the bounds of NFR-4.
- Rollback is re-activating a previous bundle.
- A decision can always be attributed to exactly one bundle.
- The bundle format has to produce the same hash for the same contents (ADR-012).
- Studio has to store and serve bundles.

## Alternatives considered

- **Verdict queries the Registry on each request.** Rejected in ADR-002.
- **Push only.** Faster, but a missed message leaves an instance stale with no way to notice, so polling is kept as the baseline.
- **Updating policies one at a time.** Instances could run a mixed, never-tested combination of policy versions.
