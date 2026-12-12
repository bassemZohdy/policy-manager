# Active Backlog

## 🌳 Task Tree

- [ ] **TASK-012** · P1 · low · Bring the "not verified" lists up to date with the first CI run on main
  - Done when: HANDOFF.md, docs/ecosystem.md and the README status no longer say that CI and the Compose quickstart were never run, and still list what remains unverified; `bash .todo/check.sh`
- [ ] **TASK-013** · P2 · low · CI builds and starts the mirror and operator images
  - Done when: a CI job builds the images of the mirror and the operator from their Dockerfiles, starts each container far enough to answer its health endpoint or fail on its missing upstream with the documented message, and checks that each runs as a non-root user; `bash .todo/check.sh`
- [ ] **TASK-014** · P2 · mid · OpenTelemetry tracing for Verdict and Studio (NFR-9)
  - Done when: with tracing switched on by configuration, a decision and a publish each produce a span that carries the incoming trace context, exported over OTLP to a collector stand-in in a test; with it off nothing is exported and no decision changes; `bash .todo/check.sh`
- [ ] **TASK-015** · P2 · high · Rule indexing so that large policies meet the latency targets (NFR-1, NFR-2)
  - Done when: a policy of 1,000 rules whose conditions compare input fields with constants is decided without evaluating every rule, every conformance vector still passes with identical outputs and traces, and bench/BASELINE.md records the new figures next to the old; `bash .todo/check.sh`
- [ ] **TASK-016** · P2 · mid · Stand-in answers for evaluator leaves in Studio test runs, saved test cases and replay (ADR-030 open point)
  - Done when: a test run, a saved test case and a replay of a policy with an evaluator leaf can name the answer the leaf gives, so that such a policy is testable in Studio without the evaluator; `bash .todo/check.sh`
- [ ] **TASK-017** · P2 · mid · The operator runs as a pod in a CI cluster
  - Done when: a CI job starts a local cluster, installs the manifests of deploy/kubernetes with the built image, and a created Policy object reaches the status Published against a Studio in the cluster; `bash .todo/check.sh`
  - Links: Depends: TASK-013
