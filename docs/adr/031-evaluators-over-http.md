# ADR-031: Evaluators are reached over HTTP, from an evaluators file of the runtime

- Status: Proposed (written 2026-12-11 under FEAT-007.2; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D27
- Related: ADR-007, ADR-015, ADR-030, FR-6.2, FR-1.11, FR-4.10, NFR-12
- Settled by: FEAT-007.2

## Context

ADR-030 made the evaluator leaf part of the policy model and left open how a runtime gets its evaluators. FR-6.2 asks for OPA/Rego and DMN.

Forces:

- Verdict is one small binary. An embedded Rego engine and an embedded DMN engine would each be a large dependency, and DMN has no maintained engine in Go.
- Organisations that have Rego or DMN usually have a server for it, with its own deployment of policies and tables.
- Where an evaluator is must not be in the policy (ADR-007); what is asked must be.
- The input of a decision leaves the runtime when a leaf is asked, and the leaf's `params` come from a policy author, not from the operator.

## Options considered

1. **Embed OPA as a library and a DMN engine.** One process, no network. Rego modules and DMN tables would then have to travel in the bundle and be versioned by Studio: a second and third authoring system inside this one.
2. **Reach every evaluator over HTTP; map OPA and DMN onto the REST APIs they already have; define one small protocol for services written to be evaluators.** Chosen.
3. Only the own protocol, and an adapter process in front of OPA and DMN. Every user of OPA would deploy the same adapter.

## Decision

- A runtime reads its evaluators from the file named by `verdict.evaluators.file` or `studio.evaluators.file` (`spec/evaluators.schema.json`): for each a name, a type, a protocol, an address, and optionally where a bearer token is found. It is read once at startup; a file that cannot be read stops the start.
- Three protocols, described in `spec/evaluator-protocol.md`: `http` (the evaluator protocol: the request of the leaf in, a result out), `opa` (the Data API) and `dmn` (the decision evaluation call of the Camunda 7 REST API).
- For OPA and DMN the leaf's `params` name what is asked (`path`, `decision`) and how the answer is read (`outcomes`, `output`, `reason`). They are part of the policy, so two runtimes with the same bundle ask the same thing.
- An evaluator can check a leaf's `params` when a policy is loaded (`EVALUATOR_PARAMS`). A name a policy gives is put into the address below a fixed prefix and can contain nothing but names separated by `/`.
- One request per evaluation, no retry and no cache. Redirects are not followed. An answer is at most 1 MiB. Only status 200 with JSON is an answer.
- A failure reaches the trace as a fixed text and the HTTP status. The address of the evaluator and the body it sent do not.
- With an evaluators file Studio is as strict about leaves as a Verdict and asks the evaluators in test runs; without one it checks the form of a leaf only (ADR-030).

## Consequences

- A decision with a leaf costs a network call, and the evaluator's availability becomes part of the policy's; the timeout and the circuit breaker of ADR-030 bound that.
- The input of the decision is sent to the evaluator. Redaction (FR-5.2) applies to the decision log, not to this call.
- Rego modules and DMN tables are versioned where they are deployed, not in Studio. The bundle hash in a decision does not cover them: the same bundle can decide differently after the engine's own policies change. The trace says that an engine answered.
- A Verdict in a place without network to its evaluators cannot serve policies with leaves.
- Changing an address or a token needs a restart.

## Open points

- The DMN mapping is written from the Camunda 7 REST documentation and tested against a stand-in, not against a real server. The OPA mapping is tested against OPA 1.23.
- Recording what the engine itself had deployed (for example OPA's bundle revision) in the trace.
- mTLS to an evaluator, and custom CA certificates beyond those of the system.
- Embedding OPA as a library behind the same contract, for runtimes without a network path to a server.
- Reloading the evaluators file without a restart.
