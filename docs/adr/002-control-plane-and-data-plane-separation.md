# ADR-002: Control plane and data plane separation

- Status: Accepted
- Date: 2026-12-09
- Related: ADR-005, NFR-3, NFR-4, NFR-5

## Context

Authoring needs a web interface, validation, storage, versioning and a publishing workflow. Applying policies needs low latency, high availability and as few dependencies as possible. A failure or slowdown in authoring must not affect decisions.

## Decision

- Two components with different jobs. **Studio** is the control plane: web UI, management API and Registry. **Verdict** is the data plane: a small, stateless decision runtime.
- A shared **Core** library holds the evaluation logic. Studio uses it for validation and the test console, and Verdict uses it to decide. A conformance suite of shared test vectors keeps both identical.
- Verdict holds policies in memory, loaded from bundles (ADR-005). It never calls Studio, the Registry or a database on the decision path for rule and table policies.
- Verdict keeps working when Studio is down. It continues from its last-known-good bundle. Starting from a local bundle file when Studio is unreachable is added in Phase 2.

## Consequences

- Policy changes reach Verdict with a delay (NFR-4) instead of instantly. Rollout is eventually consistent.
- Two deployable components to build and operate, and a shared library to keep disciplined.
- Verdict scales horizontally because it is stateless.
- What an author sees in the Studio test console is what Verdict returns, because both run the same Core against the same vectors.

## Alternatives considered

- **One service with the UI and the decision API together.** Simpler to build. It couples decision availability and latency to the authoring workload, which this project wants to avoid.
- **Verdict reads policies from the database on each request.** Always current, but it adds a network hop and a dependency on the decision path.
- **Embedded library only, no runtime service.** Useful for some callers and planned as a later mode (FR-4.11), but it gives no central place to apply policies for callers that cannot embed it.
