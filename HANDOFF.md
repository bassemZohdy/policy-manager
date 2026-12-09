# Project handoff

Snapshot: 2026-12-09.

## Status

- TASK-001 and TASK-002 are complete and recorded in `CHANGELOG.md`.
- The repository skeleton and CI check exist. Conformance is deliberately
  disabled until TASK-003.4 supplies vectors. Specs and configuration schemas
  are not implemented yet.
- The development stack has a PostgreSQL Registry store and idle Verdict,
  Studio API and Studio UI placeholders; the placeholders do not serve traffic.
- TASK-003 covers the Phase 0 specs and vectors; TASK-003.1 is the first
  remaining child. TASK-009 tracks the proposed ADR-017 review and cedar-go
  spike. FEAT-004 and later phases remain pending.
- Remote main's Phase 1 gRPC unary amendment and proposed ADR-017 were
  reconciled with the local task tree. ADR-017 remains proposed.

## Working locally

Run `bash .todo/check.sh` from the repository root. Start the development
environment with `cd deploy && docker compose up -d`; see
`deploy/README.md` for configuration and shutdown. Ports bind to loopback by
default. The documented PostgreSQL password is for local development only.

The local check passed, Compose configuration validated, and an isolated
Compose stack started with PostgreSQL healthy. The full schema and conformance
checks remain pending; confirm the GitHub Actions result after pushing.
