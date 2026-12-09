# ADR-012: Storage and bundle format

- Status: Accepted
- Date: 2026-12-09
- Decision IDs: D5, D6
- Related: ADR-002, ADR-005, FR-3.1 to FR-3.3
- Settled by: TASK-001.6

## Context

Studio needs a store for policies, versions, bundles and the audit log. Published versions must be immutable. Bundles must be reproducible, so building the same inputs twice gives the same hash (ADR-005), and the format has to leave room for signing in Phase 2.

## Options: Registry storage

| Option | Notes |
|---|---|
| **PostgreSQL** | Needed in production anyway. Transactions, constraints and append-only version tables suit immutability and audit. |
| SQLite | Easiest for local development. A migration to something else is needed later. |
| Git repository as the store | Natural for GitOps, but awkward for a UI workflow, concurrent editing and audit queries. GitOps is planned as a sync in Phase 5. |

## Options: bundle format

| Option | Notes |
|---|---|
| **Deterministic archive** | A tar.gz with sorted entries, zeroed timestamps and owners, and fixed compression settings. Contains `manifest.json` and the compiled policy files. |
| Single JSON document | Simplest, but harder to extend and to stream. |
| OCI artifact | Distribution through a container registry and signing with ecosystem tooling are attractive. More machinery for Phase 1. |

## Decision

- **Registry (D5):** PostgreSQL behind a repository interface, from Phase 1 (SQLite and Git-as-store rejected per the Options table, above). Policy versions are append-only rows. Updates to a published version are rejected. An audit table records changes.
- **Bundle (D6):** a deterministic archive, identified by the SHA-256 of its bytes (single-JSON rejected per the Options table; bare OCI rejected for Phase 1, OCI remains a later wrapper).
  - `manifest.json` holds the schema version, the environment, the policy ids and versions, and the hash of each file.
  - `policies/<id>@<version>.json` holds the normalized, compiled form of each policy.
  - The manifest is designed so the archive can later be wrapped as an OCI artifact.
- **Signing** is deferred to Phase 2. Likely a detached signature over the bundle hash. The scheme (for example plain public-key signatures or a Sigstore-style flow) is chosen in its own record then.

## Consequences

- PostgreSQL is a dependency of Studio in Compose and in production.
- Deterministic archive building needs a test: building twice from the same inputs gives the same hash (FEAT-004.2).
- Bundles can be stored in the database as binary data at first, because they are small. An object store can replace that later.

## Confirmation (2026-12-09)

- PostgreSQL from the start (D5), rather than SQLite first: accepted (TASK-001.6), behind the repository interface so tests use in-memory implementations.
- The deterministic archive format (D6), with OCI as a later wrapper: accepted. Signing stays deferred to Phase 2 (FR-3.3), scheme chosen in its own record then.
