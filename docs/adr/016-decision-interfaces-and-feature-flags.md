# ADR-016: Interfaces and interface feature flags

- Status: Accepted
- Date: 2026-12-09
- Decision ID: D12
- Related: ADR-002, ADR-003, ADR-004, ADR-005, ADR-007, ADR-015, FR-3.4, FR-4.1, FR-4.5 to FR-4.7, FR-4.11, FR-6.5, FR-8.1 to FR-8.14, NFR-1, NFR-7, NFR-13, NFR-15
- Settled by: TASK-001.10
- Amended by the owner on 2026-12-09: gRPC moves from Phase 2 to Phase 1 as a second transport over the same contract, because most service-to-service callers and agent frameworks that call guardrails expect gRPC. HTTP and JSON stays the reference interface and gRPC stays off by default. This is an adoption argument, not a performance one, so the benchmark still decides whether gRPC earns its place on speed.

## Context

Different callers reach a policy platform in different ways: services, agent frameworks, API gateways and service meshes, and people through a UI. Each interface adds code, an open port, a security surface and a benchmark to maintain, so none should be added without a reason. Whatever is chosen must keep Verdict independent of Studio on the decision path (ADR-002), keep decision and enforcement separate (ADR-003), and never let a deployment choice change what a decision means (ADR-007, NFR-13).

There are four surfaces with different needs, and they are evaluated separately:

| Surface | Used by | Needs |
|---|---|---|
| **Decision interface** (Verdict) | Services, gateways, agents' enforcement points | Low latency, wide reach, stable contract |
| **Operations interface** (Verdict) | Orchestrators, monitoring | Health, readiness, metrics |
| **Studio API** | Studio UI, CLI, CI | Rich management operations, browser-friendly |
| **Bundle distribution** (Studio to Verdict) | Verdict instances | Pull of an immutable bundle, later a change notification |

## Evaluation of the decision interface

Ratings are judgements from the design, not measurements. The latency column is a hypothesis that the Phase 1 benchmark checks (NFR-15).

| Option | Latency | Caller reach | Tooling | Contract and evolution | Operations | Build and run cost | Result |
|---|---|---|---|---|---|---|---|
| HTTP/1.1 and JSON | Good | Strong: any language, curl, agent frameworks | Strong | Strong: OpenAPI, and JSON Schema is already used for policies | Strong: every proxy, balancer and mesh | Low | **Adopt, Phase 1, reference interface** |
| gRPC (HTTP/2, protobuf) | Good | Fair: generated clients, browsers need a proxy | Good | Fair: typed envelope, but the input is dynamic per policy | Good: needs HTTP/2-aware balancing, native in Envoy | Medium | **Adopt, Phase 1 (unary decide), second transport over the same contract, off by default** |
| WebSocket | Good once connected | Fair | Weak | Weak: correlation and backpressure must be invented | Weak: long-lived connections, rebalancing, token rotation | High | Not adopted |
| Custom TCP protocol | Best | Weak: every caller needs an SDK | Weak | Weak: own versioning | Weak | High | Not adopted |
| Unix domain socket carrying HTTP or gRPC | Best | Local callers only | Good | Same as the protocol it carries | Good for sidecars, no network exposure | Low | **Adopt as a transport option, Phase 2** |
| GraphQL | Fair | Fair | Good | Fair | Fair | Medium | Not adopted: it is a query language for fetching graphs, and a decision is one call with a fixed answer shape |
| Message bus (request-reply or async) | Weak: broker hop | Fair | Fair | Fair | A broker on the decision path breaks ADR-002 and NFR-3 | Medium | Not on the decision path. Decision logs already use a port (ADR-015). Async batch is parked |
| In-process library | Best | One language per build | Fair | Fair | The caller owns bundle sync | High for several languages | **Adopt later, Phase 4 (FR-4.11)** |
| MCP tool for agents | Fair | Agent frameworks | Fair | Fair | Fair | Low | Not adopted for decisions: a tool the agent chooses to call is not enforcement (ADR-003). Parked as a possible authoring surface |
| OpenID AuthZEN 1.0 access evaluation (Final, January 2026: HTTPS and JSON, a boolean `decision`, optional batch) | As HTTP | Standard enforcement points | Good | Fixed shape, lossy: no `NOT_APPLICABLE`, `INDETERMINATE` or obligations except through optional context | As HTTP | Low (adapter) | **Adopt as an adapter, Phase 3, off by default** |
| Envoy ext_authz | As gRPC | Gateways and meshes | Good | Fixed check protocol | Strong in Envoy | Low to medium (adapter) | **Adopt as an adapter, Phase 4, off by default** |

What drives the result:
- **Reach decides the reference interface.** HTTP and JSON works for every caller on the list with no client library, which matters for a generic platform whose callers are not known in advance. It also matches the JSON-based policy model.
- **Transport is not the dominant cost.** The expected costs are building and validating the input, tracing and logging, and these are the same on any transport. gRPC does not remove them, because the input is defined per policy by its JSON Schema, so protobuf can only carry it as a dynamic structure. The benefits of gRPC are multiplexing, streaming, generated clients and native gateway support, not a faster evaluation. That is why HTTP stays the reference interface. gRPC is adopted in Phase 1 for adoption: service-to-service callers and agent frameworks that call guardrails commonly expect it. Its performance is still measured against HTTP in the Phase 1 benchmark, and it is reported, not assumed.
- **A custom protocol or WebSocket gains nothing over HTTP/2 keep-alive** for request and response traffic, and costs an SDK per language.
- **Standards come as adapters, not as the contract.** AuthZEN and Envoy shapes are fixed and cannot carry the full output contract, so they are mappings on top of the same service.
- **Sockets are a transport, not a protocol.** A Unix domain socket under HTTP or gRPC gives sidecar deployments a listener with no network exposure and the lowest latency, without a new protocol.

## Other surfaces

- **Operations interface:** HTTP only (`/healthz`, `/readyz`, `/metrics`), on its own listener so that it can be kept off the network that callers use.
- **Studio API:** REST and JSON with OpenAPI, and nothing else. The UI and the CLI are clients of it. gRPC adds nothing for a browser-driven management API.
- **Bundle distribution:** HTTP pull with conditional requests (ADR-005). For change notification (FR-3.4) the options were SSE, long-poll, webhook, WebSocket, gRPC stream and a message bus. **SSE is adopted**: one-way, plain HTTP, reconnects by itself, passes through proxies, and carries only the new bundle hash while Verdict still pulls the bundle. Long-poll is the simplest fallback if a proxy blocks SSE. A webhook would give Verdict an inbound listener it does not otherwise need. WebSocket, gRPC streams and a bus add machinery for a one-way signal. Polling stays the fallback.

## Decision

**1. Interfaces are adapters over one transport-neutral service.** Verdict and Studio each have a service layer that takes a request and returns a response or an error, with no knowledge of any protocol. Each interface is a thin adapter that translates to and from it. There is no decision logic in an adapter, so every interface returns the same output contract for the same request and bundle.

**2. One error model, mapped per transport.** A returned decision is a success, including `NOT_APPLICABLE` and `INDETERMINATE`. Errors are only for a request that cannot be answered.

| Situation | HTTP | gRPC |
|---|---|---|
| Decision returned, any status | 200 | OK |
| Malformed request | 400 | INVALID_ARGUMENT |
| Missing or bad credentials | 401 | UNAUTHENTICATED |
| Unknown policy or version | 404 | NOT_FOUND |
| Request over the size limit | 413 | RESOURCE_EXHAUSTED |
| No bundle loaded | 503 | UNAVAILABLE |
| Endpoint disabled on an enabled listener | 404 with its own error code | UNIMPLEMENTED |

An error never reads as an allow (NFR-12).

**3. What is built, and when.**

| Surface | Phase 1 | Later |
|---|---|---|
| Decision | HTTP and JSON (reference), gRPC unary decide, off by default | gRPC batch and Unix socket listeners (Phase 2), AuthZEN adapter (Phase 3), Envoy ext_authz adapter (Phase 4), in-process library (Phase 4) |
| Operations | HTTP on a separate listener | |
| Studio API | REST and OpenAPI | CLI as a client (Phase 2) |
| Distribution | HTTP pull | SSE notification (Phase 2) |

**4. Interface feature flags are operational configuration (ADR-007).**
- Each interface, each optional endpoint and each adapter has an `enabled` switch in the external configuration, with the same precedence, schema validation and `_FILE` rules as any other option.
- **Defaults are minimal.** Only the reference HTTP interface and the operations interface are on by default. Everything else is off until someone turns it on.
- **A disabled interface is not bound.** No port is open and no route exists. An optional endpoint disabled on an enabled listener answers with the endpoint-disabled error in the table above.
- **Nothing is ignored silently.** Startup fails with a clear message when a flag is unknown, when an enabled interface is not available in this build or phase, or when no decision interface is enabled.
- **Flags never change a decision.** They control availability, binding, limits and authentication only. This is tested: the conformance vectors run end to end through every enabled interface, and instances with different interface settings must return identical outputs (NFR-13).
- **Each interface has its own options:** listen address (`host:port`, or `unix:/path` from Phase 2), TLS, request size limit, timeouts and authentication mode.
- **Authentication** has the modes `none` and a static API key in Phase 1, and mTLS and JWT in Phase 2. The mode `none` on a non-loopback address needs an explicit acknowledgment option, and the effective-configuration log warns about it. Secrets come from environment variables or files and are never logged.
- **The interface is recorded.** Metrics and decision-log records carry the interface that served the request, so use of each interface is visible.
- **Flags are read at startup in Phase 1.** Changing them at runtime belongs to the hot-reload work in Phase 3 (FR-7.9).
- Names below are illustrative until the configuration schema is written (TASK-003.3):

```yaml
verdict:
  interfaces:
    management:                     # health, readiness, metrics
      enabled: true
      listen: "0.0.0.0:9090"
    http:                           # decision API, the reference interface
      enabled: true
      listen: "0.0.0.0:8080"        # or "unix:/run/verdict/http.sock" (Phase 2)
      maxRequestBytes: 1048576
      requestTimeout: 2s
      auth:
        mode: apiKey                # none | apiKey (Phase 1), mtls | jwt (Phase 2)
        apiKeyFile: /run/secrets/verdict-api-key
      endpoints:
        decide: true
        batch: false                # Phase 2
      adapters:
        authzen: false              # Phase 3
    grpc:                           # Phase 1, off by default
      enabled: false
      listen: "0.0.0.0:9000"
      adapters:
        extAuthz: false             # Phase 4
  sync:
    push:
      enabled: false                # Phase 2, SSE notification

studio:
  interfaces:
    api:     { enabled: true }      # REST and OpenAPI
    ui:      { enabled: true }      # false runs Studio headless
    bundles: { enabled: true }      # bundle endpoint for Verdict, may have its own listener
  distribution:
    push:
      sse: { enabled: false }       # Phase 2
```

| Flag | Component | Default | Phase |
|---|---|---|---|
| `interfaces.http.enabled` | Verdict | true | 1 |
| `interfaces.http.endpoints.decide` | Verdict | true | 1 |
| `interfaces.http.endpoints.batch` | Verdict | false | 2 |
| `interfaces.http.adapters.authzen` | Verdict | false | 3 |
| `interfaces.grpc.enabled` | Verdict | false | 1 |
| `interfaces.grpc.adapters.extAuthz` | Verdict | false | 4 |
| `interfaces.management.enabled` | Verdict | true | 1 |
| `sync.push.enabled` | Verdict | false | 2 |
| `interfaces.api.enabled` | Studio | true | 1 |
| `interfaces.ui.enabled` | Studio | true | 1 |
| `interfaces.bundles.enabled` | Studio | true | 1 |
| `distribution.push.sse.enabled` | Studio | false | 2 |

Both notification flags became available with FEAT-005.9; how the stream works is in [ADR-021](021-fleet-view-and-bundle-notification.md).

**5. A new interface is admitted by a gate**, like an engine (ADR-015). It must pass the conformance vectors end to end, map errors as in the table, carry the interface label in metrics and logs, and be benchmarked against the reference interface. gRPC has to show its figures against HTTP in the Phase 1 benchmark (FEAT-004.7) before Phase 1 closes.

## Consequences

- Phase 1 has two decision interfaces (HTTP and gRPC, with gRPC off by default) and one operations interface to build, test and secure. The seam for the others exists from the start, so gRPC is an adapter and a proto file, not a redesign, and it adds a protobuf toolchain and a second error mapping to Phase 1.
- The decision contract is written once, in the OpenAPI file and the output schema, and the other interfaces are derived from it. The protobuf definition of the envelope is added in Phase 1 and is checked against the same vectors.
- Every enabled interface is attack surface, which is why the defaults are minimal and unauthenticated access to a non-loopback address needs an explicit acknowledgment.
- The vectors have to run through a transport, so the vector format must not assume HTTP.
- Interface flags are a new kind of option that operators will want to change at runtime. Phase 1 keeps them at startup to keep the failure modes simple.

## Alternatives considered

- **Build all the interfaces in Phase 1.** More reach early, but each one needs its own tests, security review and benchmark, and nothing yet shows which ones are needed.
- **gRPC as the primary interface.** Wins on streaming and gateway support, but costs every caller a generated client and does not reduce the dominant costs. Not adopted: HTTP and JSON stays the reference contract, and gRPC is a second transport over it.
- **gRPC in Phase 2, after a benchmark.** The original proposal. It kept Phase 1 smaller, but delays the interface that many service and agent callers expect. Replaced by the Phase 1 adoption above.
- **A runtime feature-flag service (OpenFeature or a vendor).** Adds a dependency and runtime variability, conflicts with self-hosting (NFR-11), and is not needed: these flags change rarely and are not user-targeted.
- **Interface flags inside the bundle.** The set of open ports is a property of an instance, not of a policy. Putting it in the bundle would couple a publish to network exposure.
- **Compile-time selection with build tags only.** Needs a rebuild per variant, which conflicts with ADR-007. Build tags can still remove an interface from a build, and the startup check then reports it clearly.

## Confirmation (2026-12-09)

- The requirement was already confirmed by the owner: support interfaces that match the requirements (API, gRPC, sockets), evaluate all options before adding any, go with the most suitable, and make the selected interface options switchable through external configuration feature flags. The evaluation, choice and mechanism above are accepted as proposed (TASK-001.10), consistent with README FR-8.1 to FR-8.14 and NFR-15.
- HTTP and JSON as the reference interface; the owner subsequently amended gRPC unary decide to Phase 1, off by default and benchmarked against HTTP.
- The set of options not adopted — WebSocket, custom TCP protocol, GraphQL, a message bus on the decision path and an MCP tool for decisions: confirmed.
- Unix domain sockets as a listener option for HTTP and gRPC, not a separate protocol: confirmed.
- SSE for bundle-change notification, with polling as the fallback: confirmed.
- AuthZEN in Phase 3 and Envoy ext_authz in Phase 4, both as adapters that are off by default: confirmed.
- Minimal defaults, startup-only flags in Phase 1, and the failure rules for unknown, unavailable or missing interfaces: confirmed.
- Authentication modes in Phase 1 (`none` with an acknowledgment, and API key), bringing part of the Phase 2 security work forward for the decide API: confirmed. The same modes apply to gRPC, with the key sent as call metadata.
