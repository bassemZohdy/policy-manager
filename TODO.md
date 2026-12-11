# Active Backlog

## 🌳 Task Tree

- [ ] **TASK-010** · P2 · mid · Rollback protection for bundles: a signed, increasing sequence that Verdict remembers
  - Done when: a Verdict that has activated a bundle rejects an older bundle signed for the same environment, from the endpoint and from the bundle file, also after a restart, and an ADR records the scheme; `bash .todo/check.sh`
  - Links: Ref: docs/security-review.md (finding 1), docs/adr/018-bundle-signing.md
- [ ] **TASK-011** · P2 · low · A bundle key per environment
  - Done when: a key configured for one environment is refused for the bundle, the notification stream and the fleet reports of another; `bash .todo/check.sh`
  - Links: Ref: docs/security-review.md (finding 12), docs/adr/020-environments-and-promotion.md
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
