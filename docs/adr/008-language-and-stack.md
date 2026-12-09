# ADR-008: Language and stack

- Status: Proposed
- Date: 2026-12-09
- Decision ID: D1
- Related: ADR-002, ADR-009, NFR-1, NFR-2, NFR-10
- Settled by: TODO P0-2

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

## Decision (proposed, not yet decided)

Recommend **A**.
- CEL has an official, mature Go implementation, and official Java and C++ implementations.
- Go produces small static binaries with fast startup, which suits a sidecar or a small service.
- Studio API and Verdict can import the same Core library directly.
- OPA is written in Go and embeds as a Go library, which makes the Phase 4 leaf simpler. Common DMN engines are Java, which would need a separate integration in any case.

**B is the strongest alternative**, and the better choice if maintainer familiarity outweighs footprint. CEL has an official Java implementation and the Java ecosystem has DMN engines. JVM startup time and GC behaviour need attention to meet NFR-1, and a native-image build is an option to evaluate.

C offers the best raw performance but has a less mature expression-language ecosystem and a higher cost to build and maintain. D is the fastest to start but is the weakest on latency predictability and on CEL maturity.

The final choice should follow the expression-language spike (TODO P0-3) and the owner's preference between A and B.

## Consequences

- Fixes the repository layout, build and CI for every component.
- Determines how Studio shares Core (a library, WASM, or a call to a service).
- A change later is expensive, so decide before any code is written. The language-neutral conformance vectors in ADR-015 reduce that cost: a second implementation of Core in another language can be validated against the same vectors without sharing code.

## To confirm

- Preference between A and B.
- Whether Studio API should share the language of Core and Verdict.
