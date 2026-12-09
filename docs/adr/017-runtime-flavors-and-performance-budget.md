# ADR-017: Runtime flavors and performance budget

- Status: Proposed
- Date: 2026-12-09
- Decision ID: D13
- Related: ADR-003, ADR-008, ADR-009, ADR-015, ADR-016, NFR-1, NFR-2, NFR-14, NFR-15, README section 5.10
- Review task: TASK-009
- The idea comes from the owner: a general-purpose flavor (Go with CEL) and an authorization flavor (Rust with Cedar), motivated by performance. This record proposes how to keep that option open without building two runtimes up front, and stays Proposed until it is reviewed.

## Context

Verdict has to keep decisions fast and predictable (NFR-1, NFR-2). Go is the recommended language (ADR-008) and CEL the leading expression language (ADR-009). Rust gives the lowest and most predictable tail latency, because it has no garbage collector. Cedar is an authorization policy language with built-in analysis, so it can prove properties of a rule set, but its shape is fixed: permit or forbid for a principal, an action and a resource. It fits authorization well and fits guardrails and business rules poorly.

Two separate runtimes would mean two data planes to build, test, secure, patch and operate. The larger risk is drift: if the policy definition, the decision shape or the interface differ slightly between them, the platform quietly becomes two products.

The repository already has the pieces to avoid that. The contract is written once (ADR-003). Engines and languages are pluggable and gated by shared conformance vectors (ADR-015). Interfaces are adapters over one service (ADR-016). A second implementation of Core in another language can be validated against the same vectors without sharing code (ADR-008, Consequences).

## Decision (proposed)

**1. One Verdict runtime first.** Build the recommended stack of ADR-008 (Go with CEL) as the only runtime, with the engine interface of ADR-015 in place from the first commit.

**2. A flavor is an implementation, not a product.** Any later runtime or engine must:
- accept the same policy envelope, bundle (ADR-005, ADR-012), decision input and output contract (ADR-003) and interfaces (ADR-016),
- pass the same conformance vectors, in both layers (ADR-015),
- be benchmarked against the performance targets in README section 5.10 before it is released,
- use the same Studio and the same bundle, so that choosing a flavor is operational configuration and never changes a decision (ADR-007, NFR-13).

**3. Cedar is a language first, not a runtime.** Cedar is treated as another language (`cedar@1`) that a policy can declare, run by a registered engine, for authorization-shaped policies only. A Go implementation of Cedar (cedar-go) exists and is the first thing to evaluate, so that no second runtime is needed for it. Its maturity and conformance have to be checked in the spike before relying on it. Cedar is not the generic condition language, because its shape does not fit guardrails or business rules.

**4. The trigger for a second runtime is measured, not assumed.** A second runtime (for example Rust) is considered only when both of these hold:
- the Go runtime misses the p99 targets of section 5.10 after profiling, and the profile points at the runtime itself (for example garbage-collection pauses) and not at serialization, policy lookup, logging or the network hop, or
- a required capability, such as Cedar's provable analysis, cannot be met by an engine inside the Go runtime.

Until then the benchmark of FEAT-004.7 is the evidence, and its results are recorded in `bench/BASELINE.md`.

## Consequences

- Phase 1 has one runtime to build and operate, and the seam for a second one already exists.
- The performance targets are hypotheses with a named review point, so the language decision (ADR-008) can be revisited with data instead of preference.
- A second runtime later is an addition that has to pass the existing gates. It is not a rewrite, and it is not a fork of the product.
- Every flavor must have the same observable behavior, so the conformance vectors are the main protection against drift and need to stay language-neutral.

## Alternatives considered

- **Two runtimes from the start (Go with CEL, Rust with Cedar).** Matches each engine to what it does best, but doubles build, test, security and operations work before any measurement shows a need, and invites drift.
- **Rust for Core and Verdict (ADR-008 option C).** Best raw performance, but a less mature CEL ecosystem and a higher build and maintenance cost. Kept as the fallback behind the trigger above.
- **Go only, with no review point.** Simplest, but leaves no rule for when to reconsider if the benchmark shows a problem.
- **Cedar as the primary language.** Gives provable analysis, but is too narrow for a generic policy platform.

## To confirm

- One runtime first, with the second only behind the trigger in decision 4.
- Cedar as a language with its own engine for authorization-shaped policies, and the cedar-go spike before any commitment.
- That flavors share one contract, one bundle and one set of conformance vectors.
- The two trigger conditions for a second runtime.
