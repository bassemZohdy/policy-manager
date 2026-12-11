# cedar-go spike

Spike for ADR-017 (decision D13), run per TODO **TASK-009**. Date: 2026-12-11.
Host: linux/amd64, 4 virtual cores, Go 1.26. Subject:
`github.com/cedar-policy/cedar-go` v1.9.4.

ADR-017 proposes to treat Cedar as a language inside the Go runtime, served by
cedar-go, instead of building a second runtime for it, and asks that cedar-go's
maturity and conformance be checked first. This is that check.

Harness: `bench/cedar-spike/` (its own Go module, so cedar-go is not a
dependency of the product). Rerun the measured sections with
`cd bench/cedar-spike && go run .`.

## Summary

| Question | Finding |
|---|---|
| Is cedar-go mature enough to depend on? | Yes for evaluation. Stable v1 API for two years, regular releases, Apache-2.0, and it passes the corpus of the reference implementation. |
| Does it conform to Cedar? | Its embedded corpus from the Rust implementation passes completely: 746,329 checks, none failed or skipped. |
| Does it give the same decisions as `cel@1` for an authorization policy? | Yes: 6 of 6 inputs on the `records-access` example. |
| Does it bring Cedar's provable analysis? | **No.** cedar-go has no analysis. Its schema validator is experimental. Analysis exists only in the Rust tooling. |
| Does Cedar fit the condition-engine plug point (`language` of a `when`)? | **No.** A Cedar policy set is a whole decision with its own combinator, not a boolean expression. It fits the evaluator-leaf plug point of ADR-015 (Phase 4). |
| Does Cedar fit the policy contract unchanged? | Only for ALLOW or DENY outcomes. Four gaps need an adapter, listed below; one of them is a fail-open if left unhandled. |
| Is it fast? | Yes: 81 µs at the median for 1,000 policies, all evaluated. |

## Maturity

Facts read from the module and the Go module proxy:

| | |
|---|---|
| Version examined | v1.9.4, published 2026-11-23 |
| First stable release | v1.0.0, published 2024-11-13 |
| Releases | 43 tagged versions; v1.5.0 in February 2026, v1.9.0 in October 2026; one retraction (v1.2.0, "published prematurely") |
| License | Apache-2.0 |
| Dependencies | `go-json-experiment/json`, `golang.org/x/exp` |
| Maintainer | The `cedar-policy` organization, which also publishes the Rust reference implementation |
| Own tests | All 24 packages pass on this host |

What it includes, from its README: the core authorizer, JSON marshalling, all
core and extension types, schema parsing, and the integration test suite.

What it does not include: the schema validator (experimental support only, in
`x/exp/schema`), partial evaluation, policy templates, the formatter, the
command-line tools. It contains no policy analysis of any kind.

## Conformance with Cedar

cedar-go embeds the corpus generated from the Rust reference implementation
(five archives of policies, entities, requests and expected decisions) and its
build runs it nightly. On this host `go test -run TestCorpus` in a copy of the
module reported 746,329 passing checks and no failure or skip, in 16 seconds.

That is conformance with the Cedar language. Conformance with *this project's*
vectors is a different matter, covered under "Fit" below.

## Measured results

## 1. Same decisions as the reference language

The `records-access` example policy written in both languages, same inputs.

| Input | cel@1 | Cedar (adapter) | Same outcome | Cedar policies that decided |
|---|---|---|---|---|
| `{"action":"read","user":"dana","resource":{"owner":"dana"}}` | ALLOW | ALLOW | true | owner-can-read |
| `{"action":"read","user":"sam","roles":["auditor"],"resource":{"owner":"dana"}}` | ALLOW | ALLOW | true | auditor-can-read |
| `{"action":"read","user":"sam","roles":["clerk"],"resource":{"owner":"dana"}}` | DENY | DENY | true |  |
| `{"action":"read","user":"sam","resource":{"owner":"dana"}}` | DENY | DENY | true |  |
| `{"action":"write","user":"dana","resource":{"owner":"dana"}}` | DENY | DENY | true |  |
| `{"action":"delete","user":"sam","roles":["auditor"],"resource":{"owner":"dana"}}` | DENY | DENY | true |  |

6 of 6 inputs give the same outcome.

## 2. A policy that cannot be evaluated

A permit-all policy with a forbid that reads `context.amount`, and an input without `amount`:

- Cedar's own decision: **Allow**. The failing forbid is skipped and reported in the diagnostics: `block-large-transfers: record does not have the attribute `amount``
- Through the adapter: status **INDETERMINATE**, outcome **DENY** (fail-closed).

## 3. What of the output contract a Cedar engine can fill

- Reason: read from a `@reason` annotation of the deciding policy: "Auditors may read every record".
- Trace: Cedar reports only the policies that decided (auditor-can-read). Policies that did not apply are not listed, so the trace is shorter than for cel@1, which lists every evaluated rule.
- Outcome: Allow or Deny only. An enum with other values (MODIFY), a typed value outcome, and obligations have no Cedar form; obligations could travel in annotations, by convention only.

## 4. Inputs without a Cedar value

- `{"amount": 2.5}`: refused. 2.5: Cedar has no floating-point number (only Long and a 4-digit decimal extension).
- `{"note": null}`: refused. null: Cedar has no null value.
- `{"tags": ["a", "b", "a"]}`: accepted as `{"tags":["b", "a"]}`. A JSON array becomes a set: order and duplicates are lost.

## 5. Speed of cedar-go

One goroutine, 3 s per size. Only the last policy matches, so every policy is evaluated. This is the authorizer alone: no input validation, no request decoding, no trace.

| Policies | p50 | p99 | p99.9 | Decisions/s |
|---|---|---|---|---|
| 10 | 1.1 µs | 4.6 µs | 34.9 µs | 686190 |
| 100 | 7.7 µs | 30.7 µs | 132.6 µs | 109089 |
| 1000 | 81.3 µs | 218.3 µs | 837.6 µs | 10912 |

For comparison, the Phase 1 baseline (`BASELINE.md`) measured the whole
decision path with cel-go at 2.51 ms for 1,000 rules on the same machine. The
two figures are not like for like: the baseline includes input validation, a
trace entry per rule and cel-go's cost accounting, and this one is the bare
authorizer. What the comparison does show is that a tree-walking evaluator
written in Go handles 1,000 policies in well under 0.2 ms, so Go itself is not
what limits the 1,000-rule case.

## Fit with the policy contract

**Where Cedar plugs in.** ADR-015 has two plug points: a condition engine
(the `language` of each `when` expression) and an evaluator leaf (a body kind
that produces a whole result, Phase 4). Cedar's unit is a set of `permit` and
`forbid` policies that already contains its own combinator (forbid overrides
permit, deny when nothing permits). Wrapping one `when` in a Cedar policy is
possible but gains nothing over CEL and loses numbers with decimals and null.
Cedar therefore belongs at the evaluator-leaf plug point: a body that holds a
Cedar policy set and returns ALLOW or DENY.

**Gaps an adapter has to close.** Each was reproduced above.

| Gap | Cedar's behavior | What the adapter must do |
|---|---|---|
| Evaluation errors | A policy that fails is skipped and reported in diagnostics; the decision is still returned. A failing `forbid` therefore yields Allow. | Treat any diagnostic error as INDETERMINATE and apply `onIndeterminate` (ADR-011). Without this the engine fails open. |
| Input shape | A request is principal, action, resource and context, with entities. | Define the mapping. Passing the whole input as `context` works for any input and needs no per-policy entity model, at the price of not using Cedar's entity hierarchy. |
| Input values | No floating-point numbers and no null; a JSON array becomes a set. | Refuse such inputs as INVALID_INPUT, or restrict the input schema of a Cedar policy at publish time. |
| Output | Allow or Deny, and the policies that decided. No reason, no obligations, no entry for policies that did not apply. | Reasons from annotations by convention; a shorter trace; outcome types other than a two-value enum are refused at publish time. |

**Conformance vectors.** The neutral policy vectors cannot be rendered into
Cedar as they are: they exercise combinators, defaults, value outcomes and
obligations that Cedar does not have. A Cedar evaluator needs its own language
vectors, including the error-to-INDETERMINATE mapping above, plus the subset of
policy vectors that concerns envelopes, defaults and failure modes around a
leaf.

## Conclusions for ADR-017

1. **cedar-go is suitable** as the implementation of a Cedar evaluator inside
   the Go runtime. No second runtime is needed to run Cedar policies.
2. **Decision 3 needs one correction:** Cedar is an evaluator leaf for
   authorization-shaped policies, not a condition language. That places the
   work in Phase 4 (FEAT-007) with the other evaluator leaves.
3. **Cedar's analysis does not come with cedar-go.** If provable analysis is
   wanted, it is an authoring-time check that Studio or CI can run with the
   Rust tooling, outside the decision path. It is a reason to call a tool, not
   a reason for a second Verdict runtime.
4. **The error mapping is a safety requirement**, not a detail: it must be a
   conformance vector before a Cedar evaluator can be registered.

Not covered by this spike: Cedar entity hierarchies and the `in` operator
against real entity data, schema validation with the experimental validator,
behavior under concurrent load, and memory use.
