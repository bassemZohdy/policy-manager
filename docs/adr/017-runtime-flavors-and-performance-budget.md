# ADR-017: Runtime flavors and performance budget

- Status: Proposed (reviewed 2026-12-11 under TASK-009; acceptance is the owner's decision)
- Date: 2026-12-09
- Decision ID: D13
- Related: ADR-003, ADR-008, ADR-009, ADR-015, ADR-016, NFR-1, NFR-2, NFR-14, NFR-15, README section 5.10
- Review task: TASK-009
- The idea comes from the owner: a general-purpose flavor (Go with CEL) and an authorization flavor (Rust with Cedar), motivated by performance. This record proposes how to keep that option open without building two runtimes up front. It was reviewed against the cedar-go spike and the Phase 1 benchmark, and the review changed decisions 3 and 4; see Review.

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

**3. Cedar is an evaluator inside the Go runtime, not a second runtime.** A Cedar policy set is a whole decision with its own combinator (forbid overrides permit, deny when nothing permits), so it plugs in as an evaluator leaf of ADR-015 (`cedar@1`, Phase 4), not as the condition language of a `when`. It is for authorization-shaped policies with an ALLOW or DENY outcome only. cedar-go is the implementation: the spike found it mature and conformant enough for evaluation (`bench/cedar-spike.md`). A Cedar evaluator may be registered only when its adapter:
- turns any Cedar evaluation error into INDETERMINATE and applies `onIndeterminate` (ADR-011). Cedar itself skips a failing policy and still answers, so a failing `forbid` yields Allow; the spike reproduced this,
- defines how the decision input becomes a Cedar request, and refuses inputs Cedar cannot hold (numbers with decimals, null),
- passes language vectors for `cedar@1` that include the two points above.

Cedar is not the generic condition language, because its shape does not fit guardrails or business rules. Cedar's provable analysis is not part of cedar-go. If it is wanted, it is an authoring-time check that Studio or CI runs with the Cedar tooling, outside the decision path.

**4. The trigger for a second runtime is measured, not assumed.** A second runtime (for example Rust) is considered only when at least one of these two conditions holds:
- **Performance.** The Go runtime misses the p99 targets of section 5.10 after profiling, and the profile points at the runtime itself (for example garbage-collection pauses) and not at expression evaluation, serialization, policy lookup, logging or the network hop.
- **Capability.** A capability required on the decision path cannot be met by an engine or evaluator inside the Go runtime. A capability needed only when authoring, such as policy analysis, does not count: it can run as a tool.

The benchmark is the evidence, and its results are recorded in `bench/BASELINE.md`. As of the first baseline (2026-12-11) neither condition holds.

## Review (2026-12-11, TASK-009)

Evidence: the cedar-go spike (`bench/cedar-spike.md`) and the Phase 1 benchmark (`bench/BASELINE.md`).

- **Decision 1 stands.** Phase 1 was built as one Go runtime with the engine interface in place.
- **Decision 2 stands.** The conformance gate and the differential runner that enforce it exist and refuse a deliberately broken engine.
- **Decision 3 was corrected.** The original text made Cedar a condition language. The spike showed it is an evaluator: it has its own combinator and returns a whole decision. The spike also found a fail-open in Cedar's error handling that the adapter must close, and that cedar-go carries no policy analysis. cedar-go passes the corpus of the reference implementation (746,329 checks) and gave the same decisions as `cel@1` on the example authorization policy.
- **Decision 4 was made unambiguous.** The original text said "both of these hold" and then joined the two conditions with "or". They are alternatives: either one is enough. The capability condition now covers the decision path only.
- **Neither condition holds today.** Performance: 10- and 100-rule policies meet every target. The 1,000-rule worst case misses the in-process targets, and the profile attributes 65 to 68 % of CPU time to expression evaluation in cel-go (a fifth of all CPU time to its cost accounting) and 3 to 4 % to the garbage collector. cedar-go, also written in Go, evaluates 1,000 policies in 81 µs, so the language is not what limits that case. Capability: Cedar runs inside the Go runtime.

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
- Cedar as an evaluator leaf in Phase 4, served by cedar-go, for authorization-shaped policies, with the three adapter requirements of decision 3.
- That flavors share one contract, one bundle and one set of conformance vectors.
- The two trigger conditions for a second runtime, as alternatives, and that an authoring-time capability is not a trigger.
- Whether Cedar analysis as an authoring-time check is wanted at all; nothing is planned for it yet.
