# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). The project has no releases yet, so everything is listed under Unreleased, with dates in YYYY-MM-DD.

## [Unreleased]

### Added

- Requirements and plan (2026-12-09)
  - `README.md` with the vision, core concepts, architecture (Studio, Verdict, Core, Registry), policy definition model and output contract, functional and non-functional requirements, decision API sketch, phased roadmap, open decisions and proposed repository layout.
  - `TODO.md` with the phased task plan: Phases 0 and 1 broken into tasks, Phases 2 to 5 as epics.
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
  - Phase 1 work package I for the engine interface, scripted engine, reference engine adapter, conformance runner and gate, differential runner, ports with test implementations, and the `language` field (P1-I1 to P1-I7).
- `CHANGELOG.md` (2026-12-09)

### Changed

- README: a false condition is no longer described as simply "not a deny". What happens when no rule fires is configured explicitly on every policy through its `default` (2026-12-09).
- README: Phase 1 exit criteria now require three demo policies, including a default-deny security rule, and fully externalized configuration (2026-12-09).
- README: the open-decisions section links each decision to its record, and the repository layout adds `config/` and the generated configuration reference (2026-12-09).
- TODO: Phase 0 decision tasks now finalize the proposed ADRs instead of creating them, and the Phase 0 spec and skeleton tasks were renumbered (2026-12-09).
- TODO: the Phase 1 container task takes all settings from the shared configuration loader (2026-12-09).
- ADR-007, ADR-008 and ADR-009 reference ADR-015. The language a policy uses is semantic configuration, the implementation that runs it is operational, and the expression-language spike now runs every candidate through the engine interface with a neutral corpus (2026-12-09).
- TODO: Phase 1 exit criteria, the benchmark task and the conformance-vector task now cover engines and the two vector layers, and the Phase 4 leaf interface joins the same registry (2026-12-09).
