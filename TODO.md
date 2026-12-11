# Active Backlog

## 🌳 Task Tree

- [ ] **FEAT-006** · P2 · mid · Phase 3 governance and lifecycle: rollout, review, decision data and namespaces
  - Done when: a policy runs in shadow mode, compares against live traffic, promotes through review, rolls out gradually and rolls back with a full audit trail, and a namespace constraint blocks a publish with the wrong default; `bash .todo/check.sh`
  - Links: Ref: docs/plans/FEAT-006-phase-3-governance-and-lifecycle.md · Depends: FEAT-005
  - [x] **FEAT-006.1** · high · Modes shadow and advisory: evaluated and logged, never returned as the verdict; the change to enforce is a recorded publish (FR-4.9)
    - Done when: a shadow policy is evaluated on every request and its result is in the decision log and not in the answer, an advisory result is returned marked as not binding, on both built-in engines and through HTTP and gRPC; `bash .todo/check.sh`
  - [/] **FEAT-006.2** · mid · Namespaces and namespace constraints checked at publish (FR-2.17, FR-7.8)
    - Done when: a policy belongs to a namespace, roles can be limited to one, and a publish into a namespace that requires default DENY and a DENY on failure is refused for a policy that has neither; `bash .todo/check.sh`
  - [ ] **FEAT-006.3** · high · Review and approval before publish or promotion (FR-2.15)
    - Done when: with review required, a publish and a promotion wait for the approval of a second person with the review permission, the author cannot approve their own change, and request, approval and refusal are in the audit log; `bash .todo/check.sh`
    - Links: Depends: FEAT-006.2
  - [ ] **FEAT-006.4** · high · Decision data: log shipping to a store with retention, and a decision log explorer with the trace of each decision (FR-5.4, FR-2.16)
    - Done when: decisions of a running Verdict reach a store without blocking a decision, records older than the retention are removed, and the UI filters them by policy, outcome and time and shows one decision's trace; `bash .todo/check.sh`
  - [ ] **FEAT-006.5** · mid · What-if: replay stored inputs against another version and compare the outputs (FR-5.5)
    - Done when: the stored inputs of a policy are replayed against a draft or a version and the answer lists the decisions that would change, used to compare a shadow policy with live traffic; `bash .todo/check.sh`
    - Links: Depends: FEAT-006.1, FEAT-006.4
  - [ ] **FEAT-006.6** · high · Gradual rollout and instant rollback to the previous bundle (FR-3.6)
    - Done when: a new bundle reaches a set share of an environment's runtimes first, the share is raised or the rollout is withdrawn in one step, and every runtime is back on the previous bundle within the propagation target; `bash .todo/check.sh`
    - Links: Depends: FEAT-006.3
  - [ ] **FEAT-006.7** · mid · Model growth: outcome-type registry, policy composition by reference validated as acyclic, and escalate on INDETERMINATE (FR-1.9, FR-1.10, FR-4.8)
    - Done when: a policy names a shared outcome type, a policy that refers to another is evaluated with the other's result and a cycle is refused at publish, and escalate returns a distinct status that callers can act on, with conformance vectors for each; `bash .todo/check.sh`
  - [ ] **FEAT-006.8** · mid · OpenID AuthZEN 1.0 access evaluation adapter behind its own flag (FR-8.14)
    - Done when: with the flag on, an AuthZEN evaluation request gets the boolean decision of the mapped policy, with the flag off the route does not exist, and what the mapping loses is documented; `bash .todo/check.sh`
  - [ ] **FEAT-006.9** · low · Operational settings that change without a restart, starting with the log level (FR-7.9)
    - Done when: the log level of a running Verdict and Studio changes on a signal or a file change, the change is logged, and a setting that cannot change at run time says so; `bash .todo/check.sh`
  - [ ] **FEAT-006.10** · mid · Phase 3 exit scenario, end to end
    - Done when: one test introduces a policy in shadow mode, compares it against recorded traffic, promotes it through review, rolls it out gradually and rolls it back with every step in the audit log, and a namespace constraint stops a publish with the wrong default; `bash .todo/check.sh`
    - Links: Depends: FEAT-006.1, FEAT-006.2, FEAT-006.3, FEAT-006.4, FEAT-006.5, FEAT-006.6
- [ ] **FEAT-007** · P2 · mid · Phase 4 pluggable evaluators: leaves, external engines, classifier and agent
  - Done when: a policy mixing deterministic rules and an agent leaf runs in shadow mode with full traces, and the agent can never become enforcing without a reviewed promotion; `bash .todo/check.sh`
  - Links: Ref: docs/plans/FEAT-007-phase-4-pluggable-evaluators.md · Depends: FEAT-006
  - State: next: decompose
- [ ] **FEAT-008** · P2 · mid · Phase 5 scale and ecosystem: distribution, SDKs, GitOps, Kubernetes
  - Done when: the five ecosystem deliverables in the plan doc exist, validated against the conformance vectors where applicable; `bash .todo/check.sh`
  - Links: Ref: docs/plans/FEAT-008-phase-5-scale-and-ecosystem.md · Depends: FEAT-007
  - State: next: decompose
