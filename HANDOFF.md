# Project handoff

Snapshot: 2026-12-11.

## Status

- TASK-001, TASK-002 and TASK-003 are complete and recorded in `CHANGELOG.md`.
  The Phase 0 contracts are in `spec/` and `config/`; CI validates them and
  runs the conformance suite as its own job.
- TASK-003 was reviewed by an independent automated pass, and its findings
  were fixed. The owner has not reviewed the specs yet.
- Phase 1 (FEAT-004) is in progress:
  - Done: the evaluation core (`core/`), bundles (`core/bundle`), the engine
    interface with the reference cel-go engine and the scripted test engine,
    the registry behind the conformance gate, and the differential runner.
  - In progress: Verdict (`verdict/`). The runtime, both decision interfaces
    (HTTP and gRPC), the operations interface, bundle sync with
    last-known-good, metrics and the decision log are built and tested. The
    container image (`verdict/Dockerfile`) is written but has not been built,
    because the development container has no Docker daemon.
  - Not started: Studio API, Studio UI, the Compose demo, end-to-end and
    benchmark work.
- TASK-009 (ADR-017 review and cedar-go spike) is pending. ADR-017 remains
  proposed.
- `deploy/compose.yaml` still holds the Phase 0 placeholders for Verdict and
  Studio.

## Working locally

Run `bash .todo/check.sh` from the repository root: backlog lint, all Go
tests and spec validation. Useful narrower runs:

```
go test ./spec/                        # contracts are well-formed
go test ./core/conformance/ -v         # both vector layers on the built-in engines
go test ./verdict/ -v                  # Verdict, including vectors through HTTP and gRPC
go run ./config/cmd/configdoc          # regenerate docs/configuration.md
```

Run Verdict from source with `go run ./verdict/cmd/verdict`; it needs
`PM_VERDICT_SYNC_URL` and reports not-ready until a bundle endpoint serves
one. Regenerating `spec/decisionpb` needs `protoc` with the Go plugins; the
command is at the top of `spec/decision-api.proto`.

## Decisions taken while writing the specs, for the owner to confirm

- The policy document carries its rules under `body`, and `outcomeType` is
  an object (`kind: enum` or `kind: value`). The README examples follow this.
- Trace entries carry a `status` per rule instead of `fired`, and the trace
  has `onIndeterminateApplied` and `indeterminate`.
- The prefix `PM_` is reserved: an unknown `PM_*` environment variable stops
  startup. The Phase 0 Compose file uses `PM_REGISTRY_DB_*` on the host for
  interpolation only; these must not be passed into the components.
- The operations interface has no authentication in Phase 1. On a
  non-loopback address it logs a warning instead of requiring the
  acknowledgment that ADR-016 asks of decision interfaces.
