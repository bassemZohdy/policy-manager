# ADR-035: The in-process library is the decision service with Verdict's bundle checks

- Status: Proposed (written 2026-12-11 under FEAT-007.6; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D31
- Related: ADR-002, ADR-005, ADR-016, ADR-018, ADR-020, ADR-022, ADR-023, ADR-030, ADR-034, FR-4.11, NFR-1
- Settled by: FEAT-007.6

## Context

FR-4.11 asks for an embeddable library mode, which ADR-016 placed in Phase 4. The decision service (`core/service`) already answers requests without a transport, and Verdict's listeners are adapters on it. What a program needs on top is a supported way to get a bundle into it safely.

Forces:

- A library must not be a second runtime with its own behaviour. One implementation decides (ADR-002).
- A bundle that Verdict would refuse must not decide in a library.
- A library should not start goroutines, open sockets or read configuration files on its own.

## Options considered

1. Document `core/service` and `core/bundle` as the library. The caller would have to repeat the signature, environment and sequence checks, and would get them wrong.
2. Make Verdict startable without listeners and call that the library. It brings configuration files, sync loops and logging into the host program.
3. **A small package over the decision service that owns loading.** Chosen.

## Decision

- Package `embedded`: `New(Options)`, `Load(raw, signature)`, `LoadFile(path)`, `Decide(Request)`, `DecideJSON(body)`, `Bundle()`, `Unload()`.
- `Load` makes the checks Verdict makes, in the same order: signature before the archive is opened, the bundle's own integrity and compilation, known evaluators, environment, and not older than the active bundle where signatures are checked.
- A decision is the output contract. `Decision.Allowed()` is the yes/no rule of the adapters (ADR-034), which moved into the decision service so that Verdict and the library share it.
- A request that cannot be answered is an error with a code of the error model, never a decision.
- The library does nothing in the background. Getting bundles, the decision log, metrics and authentication belong to the host program. `Options.Decisions` hands over a record of every evaluation, redacted as the policy says, shadow versions included.
- Options are Go values, not a configuration file: the host program has its own configuration (ADR-007 covers the two processes).
- The package passes every transport-neutral conformance vector through its public API, and that test is part of the check.

## Consequences

- A Go program gets decisions in microseconds without a second process (about 2 µs for a one-rule policy on the development machine, not a benchmark result).
- The bundle checks exist twice, in Verdict's sync and in the library. They are a few lines each and each side has tests, but a new check has to be added in both.
- A host program that does not set `Decisions` has no decision log, and shadow mode tells it nothing.
- Go only. Other languages are served by Verdict or the SDKs of Phase 5.
- The program takes the module's dependencies.

## Open points for the owner

1. Whether the library should offer bundle sync (polling the bundle endpoint) as an optional helper.
2. Whether to move the bundle checks into one shared function, at the cost of Verdict's setting names in its error messages.
3. Whether the package name and API are to be kept stable from here.
