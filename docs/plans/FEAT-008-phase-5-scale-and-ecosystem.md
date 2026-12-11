# FEAT-008 · Phase 5: scale and ecosystem

## Goal

Scale the distribution path and grow the ecosystem: multi-region, SDKs, GitOps and Kubernetes integration.

## Scope

Epics, each to be decomposed when the phase starts:

- Multi-region distribution through relays or mirrors (FR-3.7).
- SDKs for common languages, tested against the conformance vectors (FR-6.6).
- GitOps synchronisation of policies as code (FR-6.7).
- Kubernetes CRD and operator (FR-6.8).
- Feedback analytics feeding reviewed changes, never applied automatically (FR-5.6).

## Tasks

Decomposed 2026-12-11 into FEAT-008.1 to FEAT-008.7 in `TODO.md`:

1. A bundle mirror that serves the bundle endpoint from an upstream Studio.
2. The SDK conformance harness, with the Go and Python SDKs.
3. The TypeScript and Java SDKs.
4. GitOps: a checkout of policies synchronised into Studio by one command.
5. A Kubernetes Policy resource and an operator that brings it into Studio.
6. Feedback analytics from stored decisions, and a record of human overrides.
7. A guide that puts the five together.

Done 2026-12-11. The guide that puts the five together is `docs/ecosystem.md`.

SDKs are clients of Verdict's HTTP decision interface. The in-process library (ADR-035) stays Go only. The operator and GitOps publish through Studio's API, so every gate of Studio applies to them.

## Out of scope

New governance or evaluator capabilities (Phases 3 and 4).

## Decisions

ADR-036 (mirror), ADR-037 (SDKs), ADR-038 (GitOps), ADR-039 (operator) and ADR-040 (analytics), all Proposed.

## Open questions

- Settled for this phase: Go, Python, TypeScript and Java. Each SDK is validated against the conformance vectors, so the vector format's stability matters.
