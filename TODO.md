# Active Backlog

## 🌳 Task Tree

- [ ] **FEAT-008** · P2 · mid · Phase 5 scale and ecosystem: distribution, SDKs, GitOps, Kubernetes
  - Done when: the five ecosystem deliverables in the plan doc exist, validated against the conformance vectors where applicable; `bash .todo/check.sh`
  - Links: Ref: docs/plans/FEAT-008-phase-5-scale-and-ecosystem.md
  - [/] **FEAT-008.1** · high · Bundle mirror for another region: a relay that serves the bundle endpoint from an upstream Studio (FR-3.7)
    - Done when: a Verdict that syncs from a mirror gets the same signed bundle as one that syncs from Studio, learns of a change without waiting for its poll, keeps getting the last bundle while the upstream is unreachable, and the mirror cannot change what a runtime accepts; `bash .todo/check.sh`
  - [ ] **FEAT-008.2** · high · SDK conformance harness, and the Go and Python SDKs (FR-6.6)
    - Done when: a harness runs the policy conformance vectors through an SDK against a running Verdict, the Go and Python SDKs pass it, and each has a documented decide call that never reads an error as an allow; `bash .todo/check.sh`
  - [ ] **FEAT-008.3** · mid · TypeScript and Java SDKs (FR-6.6)
    - Done when: both pass the SDK conformance harness and are documented like the first two; `bash .todo/check.sh`
    - Links: Depends: FEAT-008.2
  - [ ] **FEAT-008.4** · mid · GitOps: a directory of policies in Git is synchronised into Studio (FR-6.7)
    - Done when: one command validates and tests every policy in a checkout, shows what would change, publishes what changed through the same gates as the UI with the commit as the note, and changes nothing when run again; `bash .todo/check.sh`
  - [ ] **FEAT-008.5** · mid · Kubernetes: a Policy custom resource and an operator that brings it into Studio (FR-6.8)
    - Done when: the CRD validates as a Kubernetes manifest, the operator publishes a created or changed Policy object and writes the result to its status, tested against an API server stand-in, and what is not verified on a real cluster is stated; `bash .todo/check.sh`
    - Links: Depends: FEAT-008.4
  - [ ] **FEAT-008.6** · mid · Feedback analytics: what rules did, where shadow versions disagree, and what people overrode (FR-5.6)
    - Done when: Studio answers, from the stored decisions of a period, how often each rule of a policy decided and which never did, takes a record that a person overrode a decision, shows both in the UI, and changes no policy by itself; `bash .todo/check.sh`
  - [ ] **FEAT-008.7** · low · Phase 5 close: the ecosystem deliverables documented together
    - Done when: one guide says how the mirror, the SDKs, GitOps, the operator and the analytics fit together and what was not verified, and FEAT-008 is recorded in the changelog; `bash .todo/check.sh`
    - Links: Depends: FEAT-008.1, FEAT-008.2, FEAT-008.3, FEAT-008.4, FEAT-008.5, FEAT-008.6
