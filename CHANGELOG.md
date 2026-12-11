# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). The project has no releases yet, so everything is listed under Unreleased, with dates in YYYY-MM-DD.

## [Unreleased]

### Added

- Requirements and plan (2026-12-09)
  - `README.md` with the vision, core concepts, architecture (Studio, Verdict, Core, Registry), policy definition model and output contract, functional and non-functional requirements, decision API sketch, phased roadmap, open decisions and proposed repository layout.
  - `TODO.md` with the phased task plan: Phases 0 and 1 broken into tasks, Phases 2 to 5 as epics.
- Performance targets (2026-12-09)
  - `README.md` section 5.10: proposed latency, throughput and reliability targets for in-process evaluation and for the Verdict endpoint, how to measure them, and the trigger for revisiting the implementation language.
  - `TODO.md`: the benchmark task (P1-G3) compares its baseline with these targets.
- gRPC in Phase 1 (2026-12-09)
  - ADR-016 amended at the owner's request: gRPC unary decide moves from Phase 2 to Phase 1 as a second transport over the same contract, off by default, with HTTP and JSON staying the reference interface. `README.md` (FR-4.7, FR-8.11, roadmap, exit criterion 9) and `TODO.md` (task P1-J8, Phase 2 epic) are updated to match. The benchmark (P1-G3) still reports gRPC against HTTP.
- ADR-017 runtime flavors and performance budget (2026-12-09)
  - Proposed: one Verdict runtime first, flavors as implementations behind one contract, Cedar as a language, and the conditions for a second runtime. `README.md` gets open decision D13, and `TODO.md` gets the review task P0-19.
- Architecture decision records in `docs/adr/` (2026-12-09)
  - Index with format and statuses.
  - Accepted: ADR-001 record architecture decisions, ADR-002 control plane and data plane separation, ADR-003 policy contract and decision separate from enforcement, ADR-004 deterministic evaluation with agents as leaves only, ADR-005 immutable bundles and pull-first distribution.
  - Proposed: ADR-006 configurable default posture, ADR-007 externalized configuration, ADR-008 language and stack, ADR-009 expression language, ADR-010 rule and policy typing, ADR-011 INDETERMINATE semantics, ADR-012 storage and bundle format, ADR-013 nesting depth, ADR-014 component names.
- Configurable policy defaults (2026-12-09)
  - Requirement FR-1.12: `default` is required and explicit, an outcome or `none`, so security rules can be default-deny.
  - `trace.defaultApplied` in the output contract, so an audit can tell a rule's deny from a default deny.
  - Example security policy with default DENY, and a security rule among the three Phase 1 demo policies.
- Externalized configuration (2026-12-09)
  - Requirements FR-7.1 to FR-7.9 and NFR-13, and the split between operational, semantic and authoring configuration (ADR-007).
  - Phase 0 tasks for the configuration schema and built-in profiles (P0-11).
  - Phase 1 work package H for the configuration loader, the generated configuration reference, profiles, and checks that operational settings never change decisions (P1-H1 to P1-H5).
  - Phase 1 tasks for the profiles endpoint (P1-D8) and the default-posture end-to-end test (P1-G5).
- Pluggable engines and ports (2026-12-09)
  - ADR-015 (proposed): two plug points (condition engine and evaluator leaf) in one registry, language versus implementation, a conformance gate, two vector layers, a differential runner, ports with test implementations, and a scripted test engine.
  - Requirements FR-6.9 to FR-6.15 and NFR-14, the `language` field of a policy, the extension-points section and decision D11 in the README.
  - Phase 0 tasks for finalizing ADR-015 (P0-16) and for the engine interface spec (P0-17).
- Interfaces and interface feature flags (2026-12-09)
  - ADR-016 (proposed): evaluation of eleven interface options for the decision path (HTTP and JSON, gRPC, WebSocket, custom TCP, Unix sockets, GraphQL, message bus, in-process library, MCP tool, AuthZEN, Envoy ext_authz) and of the operations, Studio and bundle-distribution surfaces. HTTP and JSON is the reference interface in Phase 1, gRPC and Unix socket listeners follow in Phase 2, standards adapters in Phases 3 and 4.
  - Requirements FR-8.1 to FR-8.14 (new section 5.8 Interfaces), NFR-15, decision D12, an Interfaces overview in the architecture section, and Phase 1 exit criterion 9.
  - External feature flags for every interface, optional endpoint and adapter, with minimal defaults, startup failure rules for unknown or unavailable interfaces, per-interface options and authentication modes.
  - Phase 0 task P0-18, and Phase 1 work package J for the transport-neutral decision service, flags, operations listener, authentication modes, interface conformance, interface labels and Studio switches (P1-J1 to P1-J7).
  - Phase 1 work package I for the engine interface, scripted engine, reference engine adapter, conformance runner and gate, differential runner, ports with test implementations, and the `language` field (P1-I1 to P1-I7).
- `CHANGELOG.md` (2026-12-09)

### Changed

- **TASK-009** (docs): ADR-017 reviewed against a cedar-go spike and the Phase 1 benchmark. `bench/cedar-spike/` and `bench/cedar-spike.md`: cedar-go v1.9.4 passes the corpus of the Cedar reference implementation (746,329 checks), gives the same decisions as `cel@1` on the example authorization policy, and evaluates 1,000 policies in 81 µs; it has no policy analysis, and Cedar skips a failing policy and still answers, which an adapter must turn into INDETERMINATE. The ADR was corrected in two places: Cedar is an evaluator leaf (Phase 4) and not a condition language, and the two conditions for a second runtime are alternatives (the original text said "both" and "or"), with the capability condition limited to the decision path. Neither condition holds as of the first baseline. README section 5.10 and decision D13 say the same. The ADR stays Proposed: accepting it is the owner's decision. Validated: `bash .todo/check.sh`; `go run .` in `bench/cedar-spike`. Docs: updated docs/adr/017-runtime-flavors-and-performance-budget.md, docs/adr/README.md, README.md, bench/README.md, bench/cedar-spike.md, HANDOFF.md.
- **FEAT-004** (feat): Phase 1 MVP, the loop proven end to end. `core/` evaluates policies behind the engine interface (reference cel-go engine, scripted test engine, registry behind the conformance gate, differential runner) and builds and loads content-addressed bundles. `verdict/` is the decision runtime: one transport-neutral service with HTTP and gRPC adapters, interface flags and startup rules, an operations listener, bundle sync with last-known-good, metrics and an asynchronous decision log. `studio-api/` is the control plane: Registry with immutable versions on PostgreSQL or in memory, drafts, validation, test run, publish, the bundle endpoint with ETag, and token authentication. `studio-ui/` is the web UI (form editor with live validation, test panel, publish, history), built into the Studio binary. `deploy/` starts everything with one Compose command and loads three demo policies (a default-deny security rule, a guardrail, a business rule) that run on the same engine. `e2e/` tests the two components together, including Studio stopped, a damaged bundle rejected, and the default posture; the conformance vectors pass in process, through HTTP and gRPC, and through Studio's test run. `bench/` holds the benchmark harness and `bench/BASELINE.md`: 10- and 100-rule policies meet every target of README section 5.10 and no request failed during bundle reloads; a 1,000-rule policy evaluated to its last rule misses the in-process and throughput targets, with the cost in expression evaluation and not in the runtime. Not verified in the development container, which has no Docker daemon: the container images and the Compose quickstart, which the new CI jobs build and run. Validated: `bash .todo/check.sh`, `npm run check` and `npm run e2e` in `studio-ui/`. Docs: updated README.md, deploy/README.md, studio-ui/README.md, bench/README.md, bench/BASELINE.md, docs/configuration.md, spec/README.md, HANDOFF.md. Includes: FEAT-004.1, FEAT-004.2, FEAT-004.3, FEAT-004.4, FEAT-004.5, FEAT-004.6, FEAT-004.7, FEAT-004.8, FEAT-004.9, FEAT-004.10.
- **TASK-003** (feat): Phase 0 specifications and conformance vectors. `spec/` holds the policy JSON Schema with valid and invalid examples (`default` required), the output contract, the decide request and error schemas, the one error model with its HTTP and gRPC mapping, OpenAPI contracts for the decision API and the Studio API, the engine interface, and two layers of conformance vectors (100 transport-neutral policy cases, 157 `cel@1` language cases) with coverage tags checked by CI. `config/` holds the configuration schema, the loader, three built-in purpose profiles and the generated `docs/configuration.md`. The six deliverables were reviewed by an independent automated review pass (not yet by the owner); its findings were fixed: configuration that was silently ignored, an open bundle endpoint without acknowledgment, ambiguities in `spec/policy.md` (deny-overrides rank, input schema subset, number typing), condition typing now fixed by language vectors, and missing vectors for `skip`, version pinning and null outcomes. Validated: `bash .todo/check.sh`. Docs: updated README.md, spec/README.md, docs/configuration.md, HANDOFF.md. Includes: TASK-003.1, TASK-003.2, TASK-003.3, TASK-003.4, TASK-003.5, TASK-003.6.
- **TASK-002** (chore): Repository skeleton, CI and local development environment. Validated: `bash .todo/check.sh`. Docs: updated README.md, deploy/README.md. Includes: TASK-002.1, TASK-002.2.
- **TASK-001** (chore): Phase 0 decisions finalized — ADR-006 to ADR-016 all Accepted (2026-12-09). Validated: `grep -c "^- Status: Accepted" docs/adr/00[6-9]-*.md docs/adr/01[0-6]-*.md`. Docs: updated README.md, docs/adr/README.md, docs/adr/006-016, bench/language-spike.md and bench/spike/. Includes: TASK-001.1, TASK-001.2, TASK-001.3, TASK-001.4, TASK-001.5, TASK-001.6, TASK-001.7, TASK-001.8, TASK-001.9, TASK-001.10.
- README: a false condition is no longer described as simply "not a deny". What happens when no rule fires is configured explicitly on every policy through its `default` (2026-12-09).
- README: Phase 1 exit criteria now require three demo policies, including a default-deny security rule, and fully externalized configuration (2026-12-09).
- README: the open-decisions section links each decision to its record, and the repository layout adds `config/` and the generated configuration reference (2026-12-09).
- TODO: Phase 0 decision tasks now finalize the proposed ADRs instead of creating them, and the Phase 0 spec and skeleton tasks were renumbered (2026-12-09).
- TODO: the Phase 1 container task takes all settings from the shared configuration loader (2026-12-09).
- ADR-007, ADR-008 and ADR-009 reference ADR-015. The language a policy uses is semantic configuration, the implementation that runs it is operational, and the expression-language spike now runs every candidate through the engine interface with a neutral corpus (2026-12-09).
- TODO: Phase 1 exit criteria, the benchmark task and the conformance-vector task now cover engines and the two vector layers, and the Phase 4 leaf interface joins the same registry (2026-12-09).
- FR-3.4 now names SSE as the bundle-change notification, carrying only the bundle hash, and FR-4.7 refers to FR-8.11. The non-functional requirements section is now 5.9 (2026-12-09).
- ADR-007 lists interface feature flags as operational configuration. TODO: the decision-API spec, configuration schema and conformance-vector tasks cover interfaces, the Phase 1 scope includes a static API key for Verdict, the benchmark runs per interface, and the Phase 2 to 4 epics carry gRPC, Unix sockets, the AuthZEN adapter and the Envoy adapter (2026-12-09).
