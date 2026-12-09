# FEAT-005 · Phase 2: production core

## Goal

Harden the Phase 1 MVP into a production core: authentication, environments, auditability, richer policy forms, authoring quality and a CLI, meeting the non-functional targets in tests.

Exit (from the README roadmap): meets NFR-3 to NFR-5 and NFR-7 in tests, a policy change can be reviewed in a pull request through the CLI, and a security review of the control plane and bundle path is done.

## Scope

Epics from the original phased plan (Phase 2), each to be decomposed into leaf tasks when the phase starts:

- **Security.** OIDC authentication and RBAC for Studio (FR-2.14). mTLS and JWT authentication for the decide API, building on the Phase 1 modes (FR-8.6). Signed bundles with verification in Verdict (FR-3.3), with its own ADR for the signing scheme.
- **Environments and promotion.** Dev, staging, prod, with promotion between them (FR-2.11). Bundles per environment.
- **Auditability.** Audit log of all Studio changes (FR-2.13). Asynchronous, non-blocking decision logging with a bounded buffer (FR-5.2). Per-policy redaction (FR-5.3).
- **More policy forms.** Decision tables with hit policies (FR-1.8). Remaining combinators: permit-overrides, priority, sum, max (FR-1.4).
- **Authoring quality.** Saved test cases run before publish (FR-2.7). Static analysis for gaps, overlaps, unreachable rules and conflicts (FR-2.10). Version diff and rollback (FR-2.8). Visual rule builder and table editor (FR-2.9).
- **Configuration.** Custom purpose profiles added through Studio and stored in the Registry (FR-7.7).
- **Operations.** SSE notification of new bundles with polling fallback (FR-3.4, FR-8.13). Offline start from a local bundle file (FR-3.5). Fleet view (FR-2.12). Batch decide (FR-4.6).
- **Interfaces.** gRPC decision interface with unary and batch calls, off by default, with a protobuf envelope checked against the same conformance vectors, and a benchmark against HTTP before it is released (FR-4.7, FR-8.11, NFR-15). Unix domain socket listeners for HTTP and gRPC (FR-8.12).
- **Tooling.** CLI for validate, test, publish and diff, for CI (FR-6.1).

## Out of scope

Shadow and advisory modes, rollout and review workflows (Phase 3). External evaluator leaves (Phase 4). SDKs and GitOps (Phase 5).

## Decisions

- The bundle signing scheme needs its own ADR before the signed-bundle work starts.

## Open questions

- The gRPC interface is benchmarked against HTTP before release (NFR-15); if the benchmark shows no benefit, release behind the default-off flag and revisit.
