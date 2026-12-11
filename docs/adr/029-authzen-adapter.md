# ADR-029: The AuthZEN adapter maps a request to one configured policy and its answer to a boolean

- Status: Proposed (written 2026-12-11 under FEAT-006.8; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D25
- Related: ADR-003, ADR-016, ADR-023, ADR-028, FR-4.6, FR-8.4, FR-8.9, FR-8.14, NFR-12
- Settled by: FEAT-006.8

## Context

ADR-016 placed the OpenID AuthZEN access evaluation API in Phase 3 as an adapter: a mapping on top of the decision service, behind its own flag, off by default. Two things were left open: how a request that names no policy finds one, and how an output with an outcome of any type, a reason, obligations and a trace becomes the boolean AuthZEN returns.

Forces:

- An AuthZEN request has a subject, a resource, an action and a context. It has no policy id.
- The answer is `{ "decision": true|false }` with a free-form `context`.
- A failure must never read as an allow (NFR-12).
- Operational configuration must not change a decision (ADR-007). The mapping decides which policy answers and how its answer is read, so it is close to that line.

## Options considered

**Finding the policy**

1. A policy id in the request, for example in `context`. The enforcement point would then need to know Policy Manager, which the adapter exists to avoid.
2. One route per policy (`/access/v1/{policy}/evaluation`). Not the standard's routes.
3. **Configuration: one policy, and optionally policies by resource type.** Chosen.

**Reading the answer**

1. A configured list of outcomes that count as yes. One more setting that can be wrong, and wrong in the dangerous direction.
2. **The policy says it: yes is the `open` decision of its outcome type, or the value `true`.** Chosen. The author already declared which decision is the permissive one.

## Decision

- `verdict.interfaces.http.adapters.authzen` switches the adapter on. It serves `POST /access/v1/evaluation` and, when `endpoints.batch` is also on, `POST /access/v1/evaluations`, on the HTTP decision listener with its authentication, limits and timeout. With the flag off the routes do not exist.
- `verdict.interfaces.http.authzen.policy` names the policy that answers; `authzen.policies` names policies by resource type and takes precedence. Starting with the adapter on and neither set is refused. A request with no policy mapped gets `POLICY_NOT_FOUND`.
- The input of the policy is the request: `subject`, `resource`, `action`, and `context` when present. The adapter checks what the standard requires of these and leaves the rest to the policy's input schema.
- `decision` is true when the policy answers `FIRED` with the open decision of its outcome type, or with the boolean `true`. Every other answer is false: another outcome, `NOT_APPLICABLE`, `INDETERMINATE`, `ESCALATE`, and a policy that only has a shadow version.
- The answer's `context` carries `status`, `policy`, `version`, `mode`, and when present `outcome`, `reason` and `obligations`.
- A request that cannot be answered gets an error of the one error model and its HTTP status, not a decision.
- Evaluations: top-level members are defaults for each entry, the three `evaluations_semantic` values are supported, and an entry that cannot be answered is false with the error in its context.
- Decisions are counted and logged under the interface name `authzen`.

The mapping does not change what a policy decides: the same input on `/v1/decide` gives the output the boolean is derived from, by a rule that is fixed and part of the contract (`spec/authzen.md`). What is configured is which policy is asked.

## Consequences

- Any enforcement point that speaks AuthZEN can use a policy written for it. The policy has to be written for the AuthZEN input shape.
- Outcomes other than the open decision, obligations, the difference between no and no answer, advisory mode and the trace do not reach a standard enforcement point. `spec/authzen.md` lists each. A policy whose yes depends on an obligation must not be mapped.
- A decision enum without `open` can never say yes through the adapter.
- The metadata document and the search APIs are not served.
- The adapter was written from the specification text and is not verified against the working group's interoperability suite.
- Evaluations are run one after the other, not against one bundle as `/v1/decide/batch` does.

## Open points for the owner

1. Whether to map by more than the resource type (action name, subject type).
2. Whether to serve the metadata document, which needs the external URL of the runtime as a new setting.
3. Whether an advisory policy should be refused by the adapter instead of documented as unsuitable. Settled differently by ADR-034: an advisory policy answers `true` and its word is in `context.advice`.
4. Running the interoperability suite before the adapter is called conformant.
