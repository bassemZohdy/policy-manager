# Active Backlog

## 🌳 Task Tree

- [ ] **FEAT-007** · P2 · mid · Phase 4 pluggable evaluators: leaves, external engines, classifier and agent
  - Done when: a policy mixing deterministic rules and an agent leaf runs in shadow mode with full traces, and the agent can never become enforcing without a reviewed promotion; `bash .todo/check.sh`
  - Links: Ref: docs/plans/FEAT-007-phase-4-pluggable-evaluators.md · Depends: FEAT-006
  - [x] **FEAT-007.1** · high · Evaluator leaves in the policy model: the leaf contract and registry, the leaf node, a timeout and circuit breaker per leaf, and the evaluator in the trace (FR-1.11, FR-4.10)
    - Done when: a policy with a leaf node calls a registered evaluator and the trace names it, a timeout or an open circuit is INDETERMINATE and handled by the combinator, a bundle that needs an evaluator the runtime does not have is refused, and vectors with a scripted evaluator pass on both built-in engines; `bash .todo/check.sh`
  - [x] **FEAT-007.2** · mid · External engine leaves over HTTP: a generic evaluator protocol, OPA/Rego and DMN (FR-6.2)
    - Done when: a leaf answered by an OPA server and a leaf answered by a DMN decision service take part in a decision with their result in the trace, where the evaluators live is operational configuration, and an unreachable one is INDETERMINATE within its timeout; `bash .todo/check.sh`
    - Links: Depends: FEAT-007.1
  - [x] **FEAT-007.3** · mid · Classifier leaf for content guardrails (FR-6.3)
    - Done when: a guardrail policy decides from the labels and scores a classifier returns for a text in the input, with the scores in the trace and a threshold that is part of the policy; `bash .todo/check.sh`
    - Links: Depends: FEAT-007.2
  - [/] **FEAT-007.4** · high · Agent leaf: shadow or advisory only, deterministic leaves first, enforce only through a reviewed promotion (FR-6.4)
    - Done when: an agent leaf is called only when no deterministic rule before it decided, a policy with one is refused in mode enforce unless a review approved exactly that, and the trace shows that an agent answered; `bash .todo/check.sh`
    - Links: Depends: FEAT-007.2
  - [ ] **FEAT-007.5** · mid · Adapters: Envoy ext_authz and an agent-gateway guardrail webhook, each behind its own flag (FR-6.5, FR-8.14)
    - Done when: with its flag on each adapter answers a request of its protocol from the mapped policy, with the flag off it is not served, and what each mapping loses is documented; `bash .todo/check.sh`
  - [ ] **FEAT-007.6** · mid · Embeddable in-process library mode (FR-4.11)
    - Done when: a Go program loads a bundle and decides through a documented package without a listener, passes the transport-neutral conformance vectors, and its API is covered by an example test; `bash .todo/check.sh`
  - [ ] **FEAT-007.7** · mid · Phase 4 exit scenario, end to end
    - Done when: one test runs a policy that mixes deterministic rules and an agent leaf in shadow mode with a trace that says which evaluator answered, and shows that it cannot become enforcing without a reviewed promotion; `bash .todo/check.sh`
    - Links: Depends: FEAT-007.1, FEAT-007.4
- [ ] **FEAT-008** · P2 · mid · Phase 5 scale and ecosystem: distribution, SDKs, GitOps, Kubernetes
  - Done when: the five ecosystem deliverables in the plan doc exist, validated against the conformance vectors where applicable; `bash .todo/check.sh`
  - Links: Ref: docs/plans/FEAT-008-phase-5-scale-and-ecosystem.md · Depends: FEAT-007
  - State: next: decompose
