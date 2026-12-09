# ADR-008: Language and stack

- Status: Accepted
- Date: 2026-12-09
- Decision ID: D1
- Related: ADR-002, ADR-009, ADR-015, NFR-1, NFR-2, NFR-10
- Settled by: TASK-001.2

## Context

Verdict needs predictable low latency, a small footprint and fast startup, and has to run as a non-root container with an arbitrary UID. Core is shared by Studio and Verdict (ADR-002), so the language choice decides how easily that sharing works. The expression language (ADR-009) must have a good implementation in the chosen language. Phase 4 embeds external engines (OPA, DMN), and the effort to do that depends on the language. Familiarity of the people who will maintain it affects speed.

## Options

| | Core, Verdict, Studio API | Studio UI |
|---|---|---|
| A | Go | TypeScript with a component framework |
| B | Java (for example Spring Boot or Quarkus) | TypeScript |
| C | Rust for Core and Verdict, another language for Studio API | TypeScript |
| D | TypeScript (Node) everywhere | TypeScript |

## Criteria

p99 latency predictability, footprint and startup time, maturity of the expression-language implementation (ADR-009), ease of sharing Core between Studio and Verdict, ecosystem for later evaluator leaves, familiarity of the maintainers.

## Decision

**Option A: Go for Core, Verdict and the Studio API; TypeScript with a component framework for the Studio UI.**

Decided on the expression-language spike (`bench/language-spike.md`, ADR-009) and the criteria:

- **Expression language (ADR-009).** CEL, the accepted condition language, has an official, mature Go implementation, and the spike ran it end to end through the engine interface: fastest evaluation of the four candidates (236 ns/condition in the spike corpus mix), full corpus expressibility, errors surfacing as values.
- **Latency and footprint (NFR-1, NFR-2, NFR-10).** Go produces small static binaries with fast startup, which suits Verdict as a sidecar or small service running as a non-root container with an arbitrary UID.
- **Sharing Core (ADR-002).** Studio API and Verdict import the same Core library directly.
- **Evaluator leaves (Phase 4).** OPA is written in Go and embeds as a Go library, which makes the Rego leaf simple. Common DMN engines are Java and would need a separate integration under any option.

**B (Java) is the recorded fallback.** The one criterion the spike cannot measure is maintainer familiarity: if the team that will maintain this is decisively more productive in Java, B remains viable — CEL has an official Java implementation, the Java ecosystem has DMN engines, and a native-image build is the option to evaluate for JVM startup and GC behaviour against NFR-1. The language-neutral conformance vectors (ADR-015) keep a later move cheap: a second Core implementation validates against the same vectors without shared code. Studio API shares Go with Core and Verdict (a library import, not a service call); the Studio UI stays TypeScript regardless.

**C and D rejected.** C (Rust) offers the best raw performance but has a less mature expression-language ecosystem and a higher cost to build and maintain. D (TypeScript/Node everywhere) is the fastest to start but is the weakest on latency predictability and on CEL maturity.

## Consequences

- Fixes the repository layout, build and CI for every component (TASK-002.1).
- Studio shares Core as a Go library import; the Studio UI communicates with the Studio API over HTTP.
- A change later is expensive, so decide before any code is written. The language-neutral conformance vectors in ADR-015 reduce that cost: a second implementation of Core in another language can be validated against the same vectors without sharing code.

## Confirmation (2026-12-09)

- The choice follows the expression-language spike (TASK-001.1, `bench/language-spike.md`).
- Preference between A and B: A, per the record's own recommendation — the repository carries no Java-familiarity signal, and the spike plus criteria favour A. B stays the recorded fallback above.
