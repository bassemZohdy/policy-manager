# The Envoy ext_authz adapter

Verdict can be the external authorization service of an Envoy proxy, so
that a policy answers for a route without code written for Policy Manager
(FR-6.5, FR-8.14, ADR-034). The adapter is a mapping on top of the decision
service (ADR-016): the same policy, asked through `/v1/decide` with the
same input, gives the output the adapter's answer is made from.

It is off by default. With `verdict.interfaces.grpc.enabled` and
`verdict.interfaces.grpc.adapters.extAuthz` on, the gRPC decision listener
also serves `envoy.service.auth.v3.Authorization/Check`. With the flag off
the service does not exist (`UNIMPLEMENTED`). Authentication, TLS and the
request timeout are those of the listener. Only the gRPC form of ext_authz
is served, not the HTTP form.

## Check to input

Which policy answers:

1. the context extension `policy` of the route, when it has one;
2. otherwise `verdict.interfaces.grpc.extAuthz.policy`.

A check with neither is denied.

The input of the policy is what Envoy says about the request:

```json
{
  "request": {
    "id": "8f1c…", "method": "GET", "path": "/orders/7?expand=lines", "host": "orders.internal",
    "scheme": "https", "query": "expand=lines", "protocol": "HTTP/2", "size": 0,
    "headers": { ":authority": "orders.internal", "x-role": "admin" },
    "body": "…"
  },
  "source":      { "address": "10.0.0.7", "port": 51000, "principal": "spiffe://cluster/ns/web/sa/frontend", "service": "" },
  "destination": { "address": "10.0.1.3", "port": 8443, "principal": "", "service": "" },
  "context":     { "policy": "api-access", "tier": "public" }
}
```

- Header names are lower case. A rule that reads a header that may be
  absent has to check for it first (`"x-role" in input.request.headers`),
  or the decision is indeterminate and the request is denied.
- `body` is present only when the Envoy filter is configured to send it
  (`with_request_body`), and only as text.
- `context` holds the context extensions of the route, all strings.
- `certificate` is present on a peer when Envoy sends it.

Envoy does not verify a token for the adapter. A policy that needs the
caller's identity reads what an earlier filter established (a header the
JWT filter set, the peer's principal), not a raw `authorization` header.

## Output to answer

| The policy answers | Answer | HTTP status the client sees |
|---|---|---|
| `FIRED` with the `open` decision of its outcome type, or the value `true` | OK | the upstream's |
| `FIRED` with any other outcome | denied, `PERMISSION_DENIED` | 403, the reason as the body |
| `NOT_APPLICABLE`, `INDETERMINATE`, `ESCALATE` | denied, `PERMISSION_DENIED` | 403 |
| A policy that only has a shadow version | denied, `PERMISSION_DENIED` | 403 |
| An advisory policy, whatever it says | OK | the upstream's |
| No policy is mapped, or the mapped policy is not in the bundle | denied, `NOT_FOUND` | 403 |
| No bundle is loaded, or the check could not be evaluated in time | denied, `UNAVAILABLE` | 503 |

A check that cannot be evaluated is never OK. What Envoy does when Verdict
cannot be reached at all is Envoy's `failure_mode_allow`; leave it off for
a policy that protects something.

Every answer carries dynamic metadata under the namespace
`policy_manager`: `policy`, `version`, `mode`, `status`, `bundle`, and
`outcome` and `reason` when there are any. For an advisory policy it also
has `advisory: true` and `advice: allow` or `deny`, which is what the
policy would have answered had it been enforcing. An access log or a later
filter can read it.

## What the mapping loses

- **Everything but yes and no.** A third decision (`STEP_UP`, a computed
  limit) is a denial. The outcome is in the dynamic metadata.
- **Obligations.** They are not sent. Envoy has nowhere to carry them out,
  so a policy whose yes depends on an obligation must not be used through
  this adapter. They are in the decision record.
- **The difference between no and no answer.** Both are 403 to the client;
  `status` in the dynamic metadata tells them apart.
- **Header changes.** The adapter adds, changes and removes no header, on
  the request or the response.
- **The trace.** It is in the decision record, which the adapter writes
  like every interface, with `interface: ext_authz`.
- **A version.** The adapter always asks the active version.

## Decision records hold the request

The record of a check holds its input: the path, the headers and the body
if Envoy sends it. Keep credentials out of it, either in the Envoy filter
(`allowed_headers`, no `with_request_body`), with `log.redact` in the
policy, or by leaving inputs out of the records
(`verdict.decisionLog.includeInput`).

## Envoy configuration

```yaml
http_filters:
  - name: envoy.filters.http.ext_authz
    typed_config:
      "@type": type.googleapis.com/envoy.extensions.filters.http.ext_authz.v3.ExtAuthz
      transport_api_version: V3
      failure_mode_allow: false
      grpc_service:
        envoy_grpc: { cluster_name: verdict }
        timeout: 0.25s
        initial_metadata:
          - { key: authorization, value: "Bearer <the listener's API key>" }
```

and per route, to name a policy:

```yaml
typed_per_filter_config:
  envoy.filters.http.ext_authz:
    "@type": type.googleapis.com/envoy.extensions.filters.http.ext_authz.v3.ExtAuthzPerRoute
    check_settings:
      context_extensions: { policy: orders-access }
```

## What is not verified

The adapter is tested with a gRPC client built from Envoy's published
protocol definitions, not behind a running Envoy.
