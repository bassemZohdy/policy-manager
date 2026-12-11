# Active Backlog

## 🌳 Task Tree

- [/] **TASK-009** · P0 · mid · Review ADR-017 runtime flavors, performance budget and Cedar
  - Done when: ADR-017 reviewed, including a cedar-go maturity and conformance spike and the two conditions for a second runtime, with README section 5.10 and D13 consistent; `bash .todo/check.sh`
  - Links: Ref: docs/adr/017-runtime-flavors-and-performance-budget.md · Depends: TASK-001
  - State: next: decompose
- [ ] **FEAT-005** · P1 · mid · Phase 2 production core: security, environments, auditability, authoring quality and CLI
  - Done when: NFR-3 to NFR-5 and NFR-7 verified in tests, a policy change reviews in a pull request through the CLI, and the security review of the control plane and bundle path is done; `bash .todo/check.sh`
  - Links: Ref: docs/plans/FEAT-005-phase-2-production-core.md · Depends: FEAT-004
  - State: next: decompose
- [ ] **FEAT-006** · P2 · mid · Phase 3 governance and lifecycle: rollout, review, decision data and namespaces
  - Done when: a policy runs in shadow mode, compares against live traffic, promotes through review, rolls out gradually and rolls back with a full audit trail, and a namespace constraint blocks a publish with the wrong default; `bash .todo/check.sh`
  - Links: Ref: docs/plans/FEAT-006-phase-3-governance-and-lifecycle.md · Depends: FEAT-005
  - State: next: decompose
- [ ] **FEAT-007** · P2 · mid · Phase 4 pluggable evaluators: leaves, external engines, classifier and agent
  - Done when: a policy mixing deterministic rules and an agent leaf runs in shadow mode with full traces, and the agent can never become enforcing without a reviewed promotion; `bash .todo/check.sh`
  - Links: Ref: docs/plans/FEAT-007-phase-4-pluggable-evaluators.md · Depends: FEAT-006
  - State: next: decompose
- [ ] **FEAT-008** · P2 · mid · Phase 5 scale and ecosystem: distribution, SDKs, GitOps, Kubernetes
  - Done when: the five ecosystem deliverables in the plan doc exist, validated against the conformance vectors where applicable; `bash .todo/check.sh`
  - Links: Ref: docs/plans/FEAT-008-phase-5-scale-and-ecosystem.md · Depends: FEAT-007
  - State: next: decompose
