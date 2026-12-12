# The guardrail webhook

Verdict can answer an agent gateway that asks, before it passes something
on, whether it may: a prompt on its way to a model, an answer on its way
back, a tool call (FR-6.5, ADR-034). There is no one standard for this
call, so the adapter defines a small one that a gateway's webhook or
callback hook can be pointed at. It is a mapping on top of the decision
service (ADR-016).

It is off by default. With `verdict.interfaces.http.adapters.guardrail` on,
the HTTP decision listener also serves `POST /guardrail/v1/check`. With the
flag off the route does not exist. Authentication, TLS, the size limit and
the request timeout are those of the listener.

## Request

```json
{
  "stage": "tool_call",
  "text": "…",
  "tool": { "name": "send_email", "arguments": { "to": "someone@example.com" } },
  "user": { "id": "u-17" },
  "session": "s-204"
}
```

Only `stage` is required: a string that says where in the exchange the
gateway is. `input`, `output` and `tool_call` are the usual values; any
other string is accepted. Everything else is up to the gateway and the
policy.

Which policy answers:

- `verdict.interfaces.http.guardrail.policies` maps stages to policies
  (`input=prompt-guardrail,tool_call=tool-guardrail`);
- `verdict.interfaces.http.guardrail.policy` answers every other stage.

The input of the policy is the request, unchanged. The policy's
`inputSchema` says what it needs, and a request that does not match it is
an indeterminate decision like any other. A classifier leaf (ADR-032) is
the usual way to judge `text`.

## Answer

```json
{
  "action": "block",
  "reason": "The text contains a private key",
  "obligations": [ { "type": "redact" } ],
  "decision": { "status": "FIRED", "policy": "prompt-guardrail", "version": 4, "mode": "enforce", "outcome": "DENY" }
}
```

| The policy answers | `action` |
|---|---|
| `FIRED` with the `open` decision of its outcome type, or the value `true` | `allow` |
| `FIRED` with any other outcome | `block` |
| `NOT_APPLICABLE`, `INDETERMINATE`, `ESCALATE` | `block` |
| A policy that only has a shadow version | `block` |
| An advisory policy, whatever it says | `allow` |

`reason` and `obligations` are those of the policy. For an advisory policy
they are not at the top: the answer is `"action": "allow"` with

```json
"advice": { "action": "block", "reason": "…", "obligations": [ … ] }
```

which is what the policy would have answered had it been enforcing. A
gateway may log or show it; it must not block on it.

The status is 200 whenever there is an action. A check that cannot be
answered gets an error of the one error model (`error.schema.json`) and a
status that is not 200, never an action: `MALFORMED_REQUEST` (400, no
`stage`, not a JSON object), `POLICY_NOT_FOUND` (404, no policy for the
stage or the policy is not in the bundle), `NO_BUNDLE` (503), `TIMEOUT`
(504). **A gateway must treat everything but a 200 with `"action":
"allow"` as block.**

## What the mapping loses

- **Everything but allow and block.** A third decision (`STEP_UP`,
  `MODIFY`) is `block`. The outcome is in `decision.outcome`.
- **Obligations are told, not carried out.** A policy can answer "allow,
  and redact the card number" only when the gateway acts on
  `obligations`. Verdict does not change the text.
- **Streams.** A check is one request with one answer. A gateway that
  streams an answer has to check it whole, or in the pieces it chooses.
- **The trace and the bundle hash.** They are in the decision record,
  which the adapter writes like every interface, with `interface:
  guardrail`.
- **A version.** The adapter always asks the active version.

## Decision records hold the request

The record of a check holds its input, which is the prompt, the answer or
the tool arguments. Use `log.redact` in the policy for what must not be
kept, or leave inputs out of the records
(`verdict.decisionLog.includeInput`).

## What is not verified

The adapter is tested as an HTTP service. It has not been connected to a
particular gateway product; each needs a hook that sends this request and
reads this answer.
