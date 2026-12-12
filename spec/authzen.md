# The OpenID AuthZEN adapter

Verdict can answer the access evaluation API of the OpenID AuthZEN
Authorization API 1.0, so that an enforcement point that speaks AuthZEN can
use a policy without code written for Policy Manager (FR-8.14, ADR-029).
The adapter is a mapping on top of the decision service (ADR-016). It adds
no way to decide: the same policy, asked through `/v1/decide` with the same
input, gives the output the adapter's answer is made from.

It is off by default. With `verdict.interfaces.http.adapters.authzen` on,
the HTTP decision listener also serves:

| Route | |
|---|---|
| `POST /access/v1/evaluation` | One evaluation. |
| `POST /access/v1/evaluations` | Several in one call. Also needs `verdict.interfaces.http.endpoints.batch`. |

With the flag off neither route exists. Authentication, TLS, the size
limit and the request timeout are those of the listener.

## Request to input

An AuthZEN request names no policy, so the configuration does:

- `verdict.interfaces.http.authzen.policies` maps resource types to
  policies (`account=account-access,document=document-access`).
- `verdict.interfaces.http.authzen.policy` answers every other request.

A request whose resource type has no policy gets `POLICY_NOT_FOUND`.

The input of the policy is the request, unchanged:

```json
{
  "subject":  { "type": "user", "id": "alice@example.com", "properties": { "department": "sales" } },
  "resource": { "type": "account", "id": "123", "properties": { "owner": "alice@example.com" } },
  "action":   { "name": "can_read" },
  "context":  { "time": "2026-12-11T10:00:00Z" }
}
```

`context` is absent from the input when the request has none. The policy's
`inputSchema` describes what it needs from these four members, and a
request that does not match it is an indeterminate decision like any
other. The adapter itself checks only what the standard requires: `subject`
and `resource` with a `type` and an `id`, `action` with a `name`.

## Output to decision

| The policy answers | `decision` |
|---|---|
| `FIRED` with the `open` decision of its outcome type | `true` |
| `FIRED` with the value `true` (a boolean outcome type) | `true` |
| `FIRED` with any other outcome | `false` |
| `NOT_APPLICABLE`, `INDETERMINATE`, `ESCALATE` | `false` |
| A policy that only has a shadow version | `false` |
| An advisory policy, whatever it says | `true` |

A decision enum without an `open` value never gives `true`. A default that
returns the open decision is a yes like a rule that does.

The `context` of the answer carries what the boolean cannot: `status`,
`policy`, `version`, `mode`, and when present `outcome`, `reason` and
`obligations`.

A request that cannot be answered (not valid, not authenticated, no policy
mapped, no bundle) gets an error of the one error model with its HTTP
status, never a `decision`. An enforcement point must treat every answer
that is not a 200 with `decision: true` as a no.

## Several evaluations

`subject`, `resource`, `action` and `context` at the top level are the
defaults of every entry of `evaluations`; an entry replaces a member as a
whole. `options.evaluations_semantic`:

| Value | Answer |
|---|---|
| `execute_all` (default) | One decision per entry, in order. |
| `deny_on_first_deny` | The decisions up to and including the first `false`. |
| `permit_on_first_permit` | The decisions up to and including the first `true`. |

Every entry is checked before any is evaluated: a request with an entry
that is not valid is refused whole. An entry that is valid and cannot be
answered is `false` with the error in its `context`. At most
`verdict.limits.maxBatchItems` entries are accepted. Unlike
`/v1/decide/batch`, entries are evaluated one after the other and a bundle
that arrives in between applies to the entries after it.

## What the mapping loses

- **Everything but yes and no.** A third decision (`STEP_UP`, `MODIFY`, a
  computed limit) becomes `false`. The outcome is in `context.outcome`,
  which a standard enforcement point does not read.
- **Obligations.** They are in `context.obligations`. Nothing in AuthZEN
  makes an enforcement point carry them out, so a policy whose yes depends
  on an obligation ("allow, and mask the account number") must not be used
  through this adapter.
- **The difference between no and no answer.** `NOT_APPLICABLE`,
  `INDETERMINATE` and `ESCALATE` are all `false`. `context.status` tells
  them apart.
- **Advice.** An advisory policy does not bind, and an enforcement point
  enforces the boolean, so its `decision` is always `true`.
  `context.mode` says `advisory`, `context.advisory` is `true` and
  `context.advice` is the boolean the policy would have answered had it
  been enforcing. A standard enforcement point does not read them
  (ADR-034, which changed this: before, the boolean was the advice).
- **The trace and the bundle hash.** They are not in the answer. They are
  in the decision record, which the adapter writes like every interface,
  with `interface: authzen`.
- **A version.** The adapter always asks the active version.

## What is not implemented

The metadata document (`/.well-known/authzen-configuration`) and the search
APIs for subjects, resources and actions are not served: a policy is a
function of its input and cannot list the inputs it would allow.

The adapter was written from the text of the specification and is covered
by tests in this repository (`verdict/authzen_test.go`). It has not been
run against the interoperability suite of the AuthZEN working group.
