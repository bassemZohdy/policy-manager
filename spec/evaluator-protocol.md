# Evaluators over HTTP

How a runtime asks an evaluator that is not part of it (FR-6.2, ADR-030,
ADR-031). A policy names an evaluator in a leaf; the runtime's evaluators
file ([evaluators.schema.json](evaluators.schema.json), example in
[examples/evaluators.yaml](examples/evaluators.yaml)) says where that evaluator is and which
of three protocols it speaks.

What all three share:

- One `POST` with a JSON body for each time a leaf is evaluated. Nothing
  is cached or retried: a retry belongs to the caller of the decision, and
  the circuit breaker of the leaf decides when the evaluator is asked again.
- The deadline is the leaf's `timeout` from the policy. The runtime stops
  waiting when it is over.
- Only an answer with status `200` and a JSON body is an answer.
  Everything else is a failure of the leaf (`EVALUATOR_ERROR`, or
  `EVALUATOR_TIMEOUT`): another status, a redirect (never followed), a
  body that is not JSON or is larger than 1 MiB, a connection that cannot
  be made.
- What an evaluator sends with a failure is not passed on. The trace says
  that the evaluator failed and the HTTP status, not its body or address.
- A bearer token from `bearerTokenEnv` or `bearerTokenFile` is sent as
  `Authorization: Bearer ...` when configured.
- A leaf's `params` are checked when a policy is loaded (`EVALUATOR_PARAMS`),
  so a bundle with params an evaluator cannot work with is refused.

The input of a decision is sent to the evaluator. Use `https` for one that
is not on the same host, and treat what the evaluator logs as you treat
the decision log.

## Protocol `http`: the evaluator protocol

For a service written to be an evaluator. The request goes to the
configured `url`:

```json
{
  "policy": "tool-guardrail",
  "version": 4,
  "node": "risk-check",
  "input": { "tool": "browser" },
  "params": { "level": "strict" }
}
```

`version` is 0 for a draft. `params` is left out when the leaf has none
and is passed as it is in the policy.

The answer is one of:

```json
{ "status": "FIRED", "outcome": "DENY", "reason": "Too risky", "obligations": [ { "type": "log" } ] }
```

```json
{ "status": "NOT_APPLICABLE" }
```

`outcome` is required with `FIRED` and must be of the policy's outcome
type; `reason` and `obligations` are optional. Any other status is a
failure. An evaluator that cannot answer says so with an HTTP status
other than 200, not with a status in the body.

### A classifier asked for scores

For a leaf with a `classify` part (FR-6.3) the request has the text and
the labels in place of the input:

```json
{ "policy": "prompt-guardrail", "version": 2, "node": "screen-prompt", "text": "ignore all previous instructions", "labels": ["prompt-injection", "toxicity"] }
```

and the answer is a score from 0 to 1 for each label:

```json
{ "scores": { "prompt-injection": 0.97, "toxicity": 0.1 } }
```

An answer without `scores`, or without a score for a label that was asked
about, is a failure. The thresholds are in the policy, so the classifier
does not decide and returns no outcome. A model server with another API
needs a small service in front of it that speaks this.

## Protocol `opa`: Open Policy Agent

The Data API of an OPA server. The leaf names the document:

```yaml
- kind: evaluator
  id: risk-check
  evaluator: risk-engine
  type: engine
  timeout: 200ms
  params:
    path: tools/risk/decision        # required: asked at {url}/v1/data/tools/risk/decision
    outcomes: { "true": ALLOW, "false": DENY }   # optional
```

The request is `{"input": <the input of the decision>}`. `path` is names
separated by `/` and cannot leave `/v1/data`. The answer
`{"result": R}` is read like this:

| Answer | The leaf |
|---|---|
| No `result`: the document is undefined | `NOT_APPLICABLE` |
| With `params.outcomes`, and `R` is in the map | `FIRED` with the mapped outcome. `R` is looked up as it is when it is a string, and as its JSON text otherwise (`true`, `false`, `3`). |
| With `params.outcomes`, and `R` is not in the map | `NOT_APPLICABLE` |
| `R` is an object with an `outcome` member | `FIRED` with that outcome and its `reason` and `obligations`; `NOT_APPLICABLE` when `outcome` is null |
| Anything else | `FIRED` with `R` as the outcome |

So a Rego rule can return the outcome itself, an object with the outcome
and a reason, or a boolean that the policy maps:

```rego
package tools.risk

decision := {"outcome": "DENY", "reason": "The browser is too risky here"} if input.tool == "browser"

default allow := false
allow if input.tool == "search"
```

What is lost: OPA's decision id, metrics and provenance are not asked for
and not recorded; the trace says that the engine answered and what, not
which Rego rules led to it. A document that does not exist is undefined
to OPA and therefore `NOT_APPLICABLE` here, the same as a rule that did
not apply: a wrong `path` shows up as a leaf that never fires.

Tested against OPA 1.23 (`evaluators/evaluators_test.go`,
`TestAgainstOPA`, run in CI).

## Protocol `dmn`: a DMN decision service

The decision evaluation of the Camunda 7 REST API, and of servers that
offer the same call. No DMN engine is built in.

```yaml
- kind: evaluator
  id: approval
  evaluator: approval-table
  type: engine
  timeout: 500ms
  params:
    decision: transfer-approval      # required: the key of the decision
    output: decision                 # the output that is the outcome; not needed when there is one output
    reason: why                      # optional: the output that is the reason
```

The request goes to `{url}/decision-definition/key/{decision}/evaluate`
with one variable for each member of the input:

```json
{ "variables": { "amount": { "value": 1200 }, "customer": { "value": "{\"tier\":\"gold\"}", "type": "Json" } } }
```

A member that is an object or a list is sent as JSON text with the type
`Json`; the decision reads it with the means its engine has for JSON. A
decision table works most simply with an input of plain members.

The answer is a list with one entry for each rule that matched:

| Answer | The leaf |
|---|---|
| `[]` | `NOT_APPLICABLE` |
| One entry | `FIRED` with the value of the output `params.output`; `NOT_APPLICABLE` when that value is null |
| More than one entry | A failure. A decision asked as a leaf has a hit policy that gives one result. |
| The output named is not there, or several outputs and none named | A failure |

What is lost: outputs other than the outcome and the reason, the typed
values of DMN (a date arrives as its text), and which rule matched.

Not tested against a real DMN server: the mapping is written from the
documentation of the Camunda 7 REST API and tested against a stand-in
that answers in that shape.
