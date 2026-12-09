# TODO

Task plan for Policy Manager. Requirements live in [README.md](README.md). Requirement IDs (FR-x.y, NFR-n) and decision IDs (D1 to D12) refer to it. Decisions are recorded in [docs/adr](docs/adr/README.md) and referred to as ADR-nnn.

**How to use this file**
- Work top to bottom. Each task has an ID, and a task is done only when its acceptance criteria hold.
- Phases 0 and 1 are broken down into tasks. Phases 2 to 5 are epics, to be broken down when the phase starts.
- Do not start a phase before the previous phase's exit criteria are met.
- Decision records already exist as files. ADR-001 to ADR-005 are accepted. The others are proposals, and a Phase 0 task turns each one into a decision.
- Packaging, tests and docs are part of every task, not a separate phase.

---

## Phase 0: Foundations

Goal: settle the decisions and specs that everything else depends on, so Phase 1 is only implementation.

### Decisions

Each task finalizes one proposed ADR: read its options and "To confirm" list, decide, set the status to Accepted with the date, and update the ADR index and the open-decisions table in the README. If the decision differs from the recommendation, rewrite the Decision section to match before accepting.

- [ ] **P0-1 ADR-006 and ADR-007: default posture and externalized configuration.** Review the proposed mechanism: required explicit `default`, `trace.defaultApplied`, profiles as copied presets, unknown policy stays an error, and the split between operational, semantic and authoring configuration. Acceptance: both records accepted or amended, and README requirements FR-1.12 and FR-7.1 to FR-7.9 consistent with them.
- [ ] **P0-2 ADR-008 language and stack (D1).** Decide between the options. Depends on the spike in P0-3 for the expression-language implementation.
- [ ] **P0-3 ADR-009 expression language (D2).** Run the spike described in the record: 100 conditions, time per evaluation, memory, error behaviour, cost limits, JSON Schema to type mapping, visual-builder fit. Prototype the engine interface from ADR-015 and run every candidate through it, using a neutral corpus of conditions rendered into each language's syntax so timings compare like with like, and report the interface and input-conversion cost separately from evaluation. Acceptance: spike results committed under `docs/adr/` or `bench/`, record accepted.
- [ ] **P0-4 ADR-010 rule and policy typing (D3).**
- [ ] **P0-5 ADR-011 INDETERMINATE semantics (D4).** Confirm the truth tables, the `onIndeterminate` forms and the aliases for decision enums. Depends on P0-3 for how expression errors surface. Align the README wording of `fail-closed` and `fail-open`.
- [ ] **P0-6 ADR-012 storage and bundle format (D5, D6).**
- [ ] **P0-7 ADR-013 nesting depth (D7).** Depends on P0-4.
- [ ] **P0-8 ADR-014 component names (D10).** Check that the chosen artifact names are free before anything is published.
- [ ] **P0-16 ADR-015 engine and port abstraction (D11).** Review the two plug points, language versus implementation, the conformance gate, the two vector layers, the differential runner and the compile-time-registration limit. P0-3 prototypes the interface, and this task finalizes it. Acceptance: record accepted or amended, and README requirements FR-6.9 to FR-6.15 and NFR-14 consistent with it.
- [ ] **P0-18 ADR-016 interfaces and interface feature flags (D12).** Review the evaluation of decision interfaces and the options not adopted, HTTP and JSON as the reference interface, gRPC unary decide in Phase 1 as a second transport (off by default, benchmarked against HTTP), Unix sockets as a transport option, SSE for bundle-change notification, AuthZEN and Envoy adapters, minimal defaults, the startup failure rules, and the Phase 1 authentication modes. Acceptance: record accepted or amended, and README requirements FR-8.1 to FR-8.14 and NFR-15 consistent with it.
- [ ] **P0-19 ADR-017 runtime flavors and performance budget (D13).** Review one Verdict runtime first with the engine interface from the start, flavors as implementations behind one contract and one set of conformance vectors, Cedar as a language for authorization-shaped policies (evaluate cedar-go in the P0-3 spike), and the two conditions that justify a second runtime. Acceptance: record accepted or amended, and README section 5.10 and open decision D13 consistent with it.

### Specs

- [ ] **P0-9 Policy JSON Schema.** `spec/policy.schema.json` for the Phase 1 policy document (FR-1.1 to FR-1.7, FR-1.12). `default` is required and accepts an outcome or `none`. The body is a node model that allows deeper trees later (ADR-013). `onIndeterminate` follows ADR-011. Acceptance: valid and invalid sample documents under `spec/examples/` pass or fail as expected in CI, including a policy with no `default`.
- [ ] **P0-10 Output contract and decide API.** `spec/output.schema.json` and an OpenAPI file for `/v1/decide`, `/healthz`, `/readyz`, `/metrics`. The trace includes `defaultApplied`. Include the error model for unknown policy, unknown version, no bundle loaded, malformed request, rejected oversize input, bad credentials and a disabled endpoint, and its mapping to HTTP status codes and to gRPC status codes (ADR-016). A returned decision of any status is a success. Acceptance: examples validate against the schemas.
- [ ] **P0-11 Configuration schema and built-in profiles (FR-7.1 to FR-7.3, FR-7.7).** Write the schema of operational options for Studio and Verdict (type, default, secret flag), the precedence rules and the environment-variable naming from ADR-007. Include the interface feature flags and per-interface options from ADR-016 (enabled, listen address, TLS, limits, authentication mode), with their defaults and the phase each becomes available. Define the profile file format and write the three built-in profiles in `config/profiles/`: guardrail (default ALLOW), authorization (default DENY, fail-closed), business rule (default asks the author). Include a script that generates `docs/configuration.md` from the schema. Acceptance: sample config files validate, the generated reference lists every option, and a fourth profile file can be added without any code change.
- [ ] **P0-12 Conformance vectors.** `spec/vectors/` with at least 50 cases, each: policy, input, expected output. Two layers. Policy vectors cover combinators, defaults, INDETERMINATE and the output contract, and describe conditions neutrally so a generator can render them in each language. Language vectors, one set per language, cover numbers and overflow, missing and null values, strings and Unicode, timestamps and error behaviour. Cover: FIRED, NOT_APPLICABLE, INDETERMINATE (missing field, wrong type, expression error), default ALLOW applied, default DENY applied with `defaultApplied` true, default `none` giving NOT_APPLICABLE, a fired rule winning over the default, every row of the ADR-011 truth tables, each Phase 1 combinator, computed outcomes, `onIndeterminate` forms, and determinism on repeated runs. The vector format does not assume any transport, so the same files run directly against the core and end to end through any interface (FR-8.8). Acceptance: file format documented, vectors reviewed.
- [ ] **P0-13 Studio API contract.** OpenAPI for policies (CRUD on drafts), validate, test-run, publish, version list, profiles, and the bundle endpoint used by Verdict (with ETag). Acceptance: reviewed against the Studio UI tasks in Phase 1.
- [ ] **P0-17 Engine interface spec (FR-6.9 to FR-6.15).** `spec/engine-interface.md`: the compile and evaluate contract, capabilities, errors as values, thread-safety and determinism requirements, the plain value model, language and version naming, the registry, the rules of the conformance gate, and the formats of the conformance runner and the differential runner. Acceptance: reviewed, and consistent with ADR-015.

### Skeleton

- [ ] **P0-14 Repo skeleton.** Directory layout from README section 9 (including `config/` and `docs/`), formatter and linter, build scripts, a CI workflow running lint, unit tests, spec and configuration-schema validation, and the conformance suite (initially failing, clearly marked pending). Acceptance: CI is green except the pending conformance job.
- [ ] **P0-15 Dev environment.** A Docker Compose file starting the Registry store and placeholders for Studio and Verdict, configured only through environment variables and config files. Acceptance: one command starts it.

### Exit criteria

ADR-006 to ADR-016 accepted, specs reviewed, vectors and configuration schema in place, CI running, and Phase 1 can start with no open question on language, expression language, storage, semantics, defaults or configuration.

---

## Phase 1: MVP, prove the loop

Goal: define, test, publish and decide, end to end, with the smallest feature set that proves the model and the architecture. Scope: single rules and rule sets, deny-overrides and first-match, enum and computed outcomes, explicit configurable defaults, enforce mode only, pull-based distribution, minimal Studio, externalized configuration, pluggable engines behind a conformance gate, an HTTP decision interface and a separate operations interface switched by feature flags, stdout decision logs.

Out of scope for this phase: authentication beyond a local single user for Studio and a static API key for Verdict, other decision interfaces beyond HTTP and gRPC unary decide (gRPC batch, sockets, standards adapters), signing, environments, decision tables, shadow mode, custom profiles, external evaluators.

### A. Evaluation core

- [ ] **P1-A1 Policy loader and validator.** Parse a policy document, validate against the JSON Schema, and check semantic rules: unique rule ids, conditions compile, outcomes match `outcomeType`, referenced inputs exist in `inputSchema`, and `default` is present (an outcome or `none`). Acceptance: every invalid example under `spec/examples/` is rejected with a clear message and location, including a missing `default`.
- [ ] **P1-A2 Condition evaluation.** Compile conditions once at load time through the engine interface (P1-I1) and evaluate against an input. No access to clock, randomness or I/O. Acceptance: expression errors become INDETERMINATE, never exceptions that escape.
- [ ] **P1-A3 Rule evaluation.** Return FIRED with outcome, NOT_APPLICABLE or INDETERMINATE, with computed outcomes supported. Acceptance: matches vectors for single rules.
- [ ] **P1-A4 Combinators.** Implement deny-overrides and first-match, following ADR-011. Acceptance: matches all combinator vectors, plus a property test that regrouping nested deny-overrides does not change the result.
- [ ] **P1-A5 Policy evaluation.** Input validation against `inputSchema`, default handling (an outcome, or `none`), `onIndeterminate` per ADR-011, and the full output contract including reason, obligations and a trace with `defaultApplied`. Acceptance: all conformance vectors pass, and a default result is distinguishable from a rule result in the trace.
- [ ] **P1-A6 Determinism check.** A test that runs every vector many times and in parallel and asserts identical output. Acceptance: green in CI.

### B. Bundles

- [ ] **P1-B1 Bundle builder.** Compile the active policies into one immutable, content-addressed bundle with a manifest (ADR-012). Acceptance: building the same inputs twice gives the same hash.
- [ ] **P1-B2 Bundle loader.** Load a bundle, verify its hash, compile all policies, and fail the whole load if any policy is invalid. Acceptance: a corrupted or invalid bundle is rejected with a reason and does not change any state.

### C. Verdict (decision runtime)

- [ ] **P1-C1 Decide endpoint.** `POST /v1/decide` as the HTTP adapter over the decision service (P1-J1), per the OpenAPI spec, with optional version, request validation and the error model. Unknown policy or version is an explicit error. Acceptance: contract tests pass against the spec.
- [ ] **P1-C2 Bundle sync.** Poll Studio for the active bundle with conditional requests, load it, swap atomically, keep the last-known-good bundle, expose the active bundle hash. Acceptance: a bad bundle is rejected and the old one keeps serving, verified by a test.
- [ ] **P1-C3 Health and readiness.** `/healthz` always up if the process is alive. `/readyz` ready only after the first bundle is loaded. Acceptance: tests for both states.
- [ ] **P1-C4 Metrics.** Request latency histogram, decisions by policy and status, defaults applied, active bundle version, bundle load failures, sync age. Acceptance: visible on `/metrics`.
- [ ] **P1-C5 Decision log.** One structured JSON line per decision with timestamp, policy, version, bundle hash, input, output, trace, latency. Acceptance: fields documented and present, one line per decision.
- [ ] **P1-C6 Container image.** Runs as a non-root user with an arbitrary UID, contains no environment-specific values, takes all settings through P1-H1. Acceptance: the image starts under a random UID.

### D. Studio API

- [ ] **P1-D1 Registry.** Store policies, drafts, versions and bundles behind a repository interface (ADR-012). Acceptance: published versions are immutable, verified by a test that rejects updates.
- [ ] **P1-D2 Policy CRUD on drafts.** Create, read, update, delete (drafts only), list, search by id and description.
- [ ] **P1-D3 Validate endpoint.** Run the P1-A1 validator on a draft and return structured errors for the UI.
- [ ] **P1-D4 Test-run endpoint.** Evaluate a draft against a supplied input using the shared core and return output and trace. Acceptance: result identical to Verdict for the same policy and input, checked by running the conformance vectors through both.
- [ ] **P1-D5 Publish.** Validate, assign the next version, store it immutable, rebuild the bundle (P1-B1), update the active bundle pointer. Acceptance: publishing an invalid draft is refused and changes nothing.
- [ ] **P1-D6 Bundle endpoint.** Serve the active bundle with ETag and conditional GET for Verdict. Acceptance: unchanged bundle returns 304.
- [ ] **P1-D7 Minimal auth.** A single local admin credential from configuration, clearly marked non-production in the README and in logs on startup.
- [ ] **P1-D8 Profiles endpoint.** List the profiles loaded by P1-H3 and return the pre-filled policy skeleton for a chosen profile.

### E. Studio UI

- [ ] **P1-E1 Policy list.** List and search policies with status and latest version.
- [ ] **P1-E2 Policy editor.** Create a policy from a profile, which pre-fills outcome type, combinator, default and failure mode. A form for fields, rules, combinator, default (an outcome or `none`) and failure mode, plus a raw YAML/JSON view that stays in sync. Live validation errors with locations. Acceptance: a policy can be created from scratch using only the UI, and the pre-filled default is visible and editable.
- [ ] **P1-E3 Schema editor.** Edit the input schema and outcome type.
- [ ] **P1-E4 Test console.** Enter an input, run it against the draft, see the output and trace, including which rules fired and whether the default was applied. Acceptance: matches the test-run endpoint.
- [ ] **P1-E5 Publish and history.** Publish button with validation feedback, version history list, view a past version read-only.

### F. Packaging and demo

- [ ] **P1-F1 Docker Compose.** Registry store, Studio API and UI, and Verdict, started with one command and configured only through environment variables and config files.
- [ ] **P1-F2 Demo policies.** Ship three policies: a guardrail (ALLOW/DENY, deny-overrides, default ALLOW, fail-closed), a business rule (computed fee, first-match, defined default), and a security rule (ALLOW/DENY, first-match, default DENY). Acceptance: all three run on the same engine with no code change, and a request matching no security rule returns DENY with `defaultApplied` true.
- [ ] **P1-F3 Quickstart.** A README section that takes a new reader from `docker compose up` to a decision answered, in under 10 minutes.

### G. Validation

- [ ] **P1-G1 End-to-end test.** Automated: create policy through the API, test, publish, wait for Verdict to pick it up, decide, assert output. Run in CI.
- [ ] **P1-G2 Resilience tests.** Stop Studio, confirm Verdict keeps answering. Publish a bad bundle, confirm it is rejected and the old one keeps serving. Start Verdict with Studio down, confirm not-ready.
- [ ] **P1-G3 Benchmark.** A harness in `/bench` that measures latency and throughput through each enabled Verdict interface and in-process (NFR-15), with policies of 10, 100 and 1,000 rules, for every registered engine, reporting the interface and input-conversion cost separately from evaluation (NFR-14). Record the baseline in `bench/BASELINE.md` with hardware and settings. Compare with NFR-1, NFR-2 and the performance targets in README section 5.10, and adjust targets in the README if the baseline shows they were wrong. If the p99 targets are missed after profiling, record the profile and revisit ADR-008.
- [ ] **P1-G4 Conformance in both components.** The shared vectors run against Studio's test-run and Verdict's decide, in CI.
- [ ] **P1-G5 Default posture end to end.** Publish the security policy, send a request that matches no rule, and assert DENY with `defaultApplied` true. Publish a new version with a different default and assert that the behaviour changes only after publish. Acceptance: automated in CI.

### H. Configuration

- [ ] **P1-H1 Configuration loader.** One shared module used by Studio and Verdict: precedence (defaults, file, environment, flags), environment-variable naming from ADR-007, `_FILE` support for secrets, schema validation at startup, fail fast with a clear message, and the effective configuration logged with secrets masked. Acceptance: tests for precedence, for a missing required option stopping startup, and for secrets never appearing in the log.
- [ ] **P1-H2 Configuration reference.** `docs/configuration.md` generated from the schema from P0-11. Acceptance: CI fails when the generated file is out of date.
- [ ] **P1-H3 Built-in profiles.** Studio loads profiles from `config/profiles/` at startup. Acceptance: adding a fourth profile file makes it appear in the API and UI with no code change.
- [ ] **P1-H4 Operational settings never change decisions.** Run the whole conformance suite against Verdict instances with different operational settings (log level, poll interval, safety limits within bounds, log destination) and assert identical outputs. Acceptance: automated in CI, covering NFR-13.
- [ ] **P1-H5 No hard-coded environment values.** A CI check that fails if an image or a source file contains an environment-specific value (hostnames, URLs, credentials) outside the example configuration. Acceptance: check runs in CI.

### I. Engines and ports

- [ ] **P1-I1 Engine interface and registry.** Implement the interface from `spec/engine-interface.md` in Core: compile once, thread-safe evaluation with errors as values, capabilities, and a registry keyed by language and version. Acceptance: Core unit tests run against the scripted engine only.
- [ ] **P1-I2 Scripted test engine.** Returns preset true, false or error results for named conditions. Acceptance: every policy vector passes with it, with no real language involved.
- [ ] **P1-I3 Reference engine adapter.** The language chosen in ADR-009 (CEL if accepted), including conversion of input into the engine's values and mapping of runtime errors to INDETERMINATE. Acceptance: passes the policy vectors rendered in its syntax and its own language vectors.
- [ ] **P1-I4 Conformance runner and gate.** Runs the vectors for a given language and implementation. Registering an implementation for a language version fails unless it passes. Acceptance: a deliberately broken implementation cannot be registered, and CI runs every registered implementation.
- [ ] **P1-I5 Differential runner.** Runs the same policies and inputs through two implementations and reports any difference in output or trace. Acceptance: reports differences for a deliberately broken engine and none for a clean pair.
- [ ] **P1-I6 Ports with test implementations.** Input validator, bundle source (HTTP and local file), decision sink (stdout and in-memory), and Registry repository (PostgreSQL and in-memory). The adapter for each port is chosen through configuration. Acceptance: Studio and Verdict unit tests run using only in-memory implementations, with no network and no database.
- [ ] **P1-I7 Language in the policy.** Validate the `language` field. Verdict refuses a bundle that needs an unsupported language, keeps the bundle it has, and reports the reason. Acceptance: a test covers the refusal and the kept bundle.

### J. Interfaces and feature flags

- [ ] **P1-J1 Transport-neutral decision service.** A service layer in Verdict that takes a decision request and returns a response or an error, with no knowledge of HTTP. The HTTP adapter (P1-C1) only translates. Acceptance: the same requests give identical results when called on the service directly and through HTTP, and a test or lint rule shows there is no decision logic in the adapter.
- [ ] **P1-J2 Interface flags and startup rules.** Add the interface options from P0-11 to the configuration schema: enabled switches, listen address, TLS, request size limit, timeouts. Defaults: HTTP and the operations interface on, everything else off. Startup fails with a clear message for an unknown flag, for an enabled interface that does not exist in the build, and for no decision interface enabled. Acceptance: one test for each failure, and a test that a disabled interface has no open port.
- [ ] **P1-J3 Operations listener.** Serve `/healthz`, `/readyz` and `/metrics` (P1-C3, P1-C4) from their own listener with their own switch. Acceptance: with the operations interface disabled the endpoints are unreachable, and they are not served on the decision listener.
- [ ] **P1-J4 Authentication modes.** `none` and a static API key from a file or environment variable. `none` on a non-loopback address needs the explicit acknowledgment option, and the effective-configuration log warns about it. Acceptance: a missing or wrong key gets the unauthenticated error, `none` without acknowledgment on a public address stops startup, and the key never appears in logs.
- [ ] **P1-J5 Interface conformance.** Run the conformance vectors end to end through every enabled interface, comparing the full output with the direct core result, and run them again with different interface settings (listen address, limits, authentication on and off). Acceptance: automated in CI, identical outputs (FR-8.8, NFR-13), and a new interface cannot be added to the CI matrix without passing.
- [ ] **P1-J6 Interface label.** Metrics and decision-log records carry the interface that served the request (FR-8.9). Acceptance: visible in both.
- [ ] **P1-J7 Studio switches.** Separate switches for the Studio API, the UI and the bundle endpoint. Acceptance: with the UI disabled Studio serves no UI route, with the bundle endpoint disabled Verdict cannot pull and reports a sync error while still serving its last-known-good bundle.
- [ ] **P1-J8 gRPC decision interface.** A gRPC adapter over the decision service (P1-J1) with a unary decide call, the protobuf envelope carrying the input as a dynamic structure, the error mapping of ADR-016, the `none` and API-key authentication modes (key as call metadata), the interface label (P1-J6), and a switch that is off by default. Acceptance: the conformance vectors (P1-J5) pass through gRPC with identical output, a disabled gRPC interface has no open port, and P1-G3 reports gRPC against HTTP.

### Exit criteria

The nine Phase 1 exit criteria in the README, plus: all tasks above checked, CI green, quickstart verified by someone who has not seen the project.

---

## Phase 2: Production core

Break down when Phase 1 is complete. Epics:

- [ ] **Security.** OIDC authentication and RBAC for Studio (FR-2.14). mTLS and JWT authentication for the decide API, building on the Phase 1 modes (FR-8.6). Signed bundles with verification in Verdict (FR-3.3), with its own ADR for the signing scheme.
- [ ] **Environments and promotion.** Dev, staging, prod, with promotion between them (FR-2.11). Bundles per environment.
- [ ] **Auditability.** Audit log of all Studio changes (FR-2.13). Asynchronous, non-blocking decision logging with a bounded buffer (FR-5.2). Per-policy redaction (FR-5.3).
- [ ] **More policy forms.** Decision tables with hit policies (FR-1.8). Remaining combinators: permit-overrides, priority, sum, max (FR-1.4).
- [ ] **Authoring quality.** Saved test cases run before publish (FR-2.7). Static analysis for gaps, overlaps, unreachable rules and conflicts (FR-2.10). Version diff and rollback (FR-2.8). Visual rule builder and table editor (FR-2.9).
- [ ] **Configuration.** Custom purpose profiles added through Studio and stored in the Registry (FR-7.7).
- [ ] **Operations.** SSE notification of new bundles with polling fallback (FR-3.4, FR-8.13). Offline start from a local bundle file (FR-3.5). Fleet view (FR-2.12). Batch decide (FR-4.6).
- [ ] **Interfaces.** gRPC batch call (the unary call ships in Phase 1, P1-J8), with the protobuf envelope still checked against the same conformance vectors (FR-8.11, NFR-15). Unix domain socket listeners for HTTP and gRPC (FR-8.12).
- [ ] **Tooling.** CLI for validate, test, publish and diff, for CI (FR-6.1).

Exit: meets NFR-3 to NFR-5 and NFR-7 in tests, a policy change can be reviewed in a pull request through the CLI, and a security review of the control plane and bundle path is done.

---

## Phase 3: Governance and lifecycle

- [ ] **Safe rollout.** Shadow and advisory modes (FR-4.9). Promotion from shadow to enforce as a recorded change. Canary or percentage rollout and instant rollback (FR-3.6).
- [ ] **Review.** Approval workflow before publish or promotion (FR-2.15).
- [ ] **Decision data.** Log shipping to a store with retention (FR-5.4). Decision log explorer with per-decision traces (FR-2.16).
- [ ] **What-if.** Replay historical inputs against another version and compare outputs (FR-5.5).
- [ ] **Model growth.** Outcome-type registry (FR-1.9). Policy composition by reference, validated as acyclic (FR-1.10). `escalate` handling (FR-4.8).
- [ ] **Organisation.** Namespaces for teams or units (FR-2.17). Namespace constraints enforced at publish, for example default DENY and fail-closed for a security namespace (FR-7.8).
- [ ] **Operations.** Hot reload of selected operational settings (FR-7.9), including interface flags where it is safe to bind and unbind a listener.
- [ ] **Standards.** OpenID AuthZEN 1.0 access evaluation adapter, mapping the boolean `decision` to the output contract and documenting what is lost, behind its own flag (FR-8.14).

Exit: a policy can be introduced in shadow mode, compared against live traffic, promoted through review, rolled out gradually and rolled back, all with a full audit trail, and a namespace constraint can stop a policy with the wrong default from being published.

---

## Phase 4: Pluggable evaluators

- [ ] **Leaf interface.** A stable contract for evaluator leaves, registered in the same registry as condition engines (ADR-015), with per-evaluator timeout and circuit breaker (FR-4.10, FR-1.11). The timeout that maps to INDETERMINATE is part of the policy, not of deployment configuration (ADR-007).
- [ ] **External engines.** OPA/Rego and DMN leaves (FR-6.2).
- [ ] **Classifier leaf** for content guardrails (FR-6.3).
- [ ] **Agent leaf**, shadow or advisory only, with deterministic leaves ordered first (FR-6.4).
- [ ] **Adapters.** Envoy ext_authz, behind its own flag (FR-8.14), and an agent-gateway guardrail webhook (FR-6.5).
- [ ] **Embeddable library** mode (FR-4.11).

Exit: a policy mixing deterministic rules and an agent leaf runs in shadow mode with full traces showing which evaluator answered, and the agent can never become enforcing without a reviewed promotion.

---

## Phase 5: Scale and ecosystem

- [ ] Multi-region distribution through relays or mirrors (FR-3.7).
- [ ] SDKs for common languages, tested against the conformance vectors (FR-6.6).
- [ ] GitOps synchronisation of policies as code (FR-6.7).
- [ ] Kubernetes CRD and operator (FR-6.8).
- [ ] Feedback analytics feeding reviewed changes, never applied automatically (FR-5.6).

---

## Parking lot

Ideas and risks to revisit, not scheduled.

- Authoring layers per purpose (decision tables for business analysts, Rego for engineers) compiled to the generic model (D8).
- Outcome-type registry and its migration path from inline types (D9).
- Whether classifier-based guardrails need a different trace shape than rule-based ones.
- Evaluating a visual editor library versus building one in-house.
- Policy testing guidance: coverage metrics for rules and table rows.
- Rate limiting and quotas on the decide API.
- Asynchronous decide over a message bus for batch and audit workloads, never on the interactive decision path (ADR-016).
- An MCP interface for authoring policies from agents. Not for decisions, because a tool the agent chooses to call is not enforcement (ADR-003, ADR-016).
- Whether interface flags need runtime reload before Phase 3.
