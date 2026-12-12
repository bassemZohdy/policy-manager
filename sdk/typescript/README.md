# Policy Manager SDK for TypeScript and JavaScript

A client of Verdict's HTTP decision interface. No dependencies: it uses `fetch`, so it runs on Node.js 18 and later, Deno, Bun and browsers.

The package is not published to a registry. Build and install it from a checkout:

```bash
cd sdk/typescript && npm ci && npm pack
```

```ts
import { Client, PolicyManagerError } from "policy-manager";

const pm = new Client("https://verdict.internal:8181", { apiKey: process.env.VERDICT_API_KEY });

let d;
try {
  d = await pm.decide({ policy: "refund-approval", input: { amount: 40 } });
} catch (e) {
  // No decision. Do not refund.
  throw e;
}
if (d.is("APPROVE") && !d.advisory) {
  // refund, and carry out d.obligations
}
```

## Errors are never decisions

`decide` resolves to a `Decision` or rejects with `PolicyManagerError`. A failed connection, a timeout, a refused key, an unknown policy and an answer that is not a decision all reject. The error has `code` (a code of the runtime's error model, or `TRANSPORT` or `BAD_RESPONSE`), `message`, and `status` (the HTTP status, 0 when there was no answer). A request that is not one (a policy that is not a string, a version that is not an integer) rejects with `TypeError` before anything is sent.

A decision is not always a yes. `d.status` is `FIRED`, `NOT_APPLICABLE`, `INDETERMINATE` or `ESCALATE`; `d.outcome` is `undefined` unless it is `FIRED`. `d.is(v)` is true only for a fired decision with that outcome, compared as JSON values.

**A `Decision` is an object, so `if (d)` is always true, also for a denial.** JavaScript gives no way to refuse that. Always write `d.is(...)`.

Other fields: `d.reason`, `d.obligations`, `d.trace` (the whole trace), and `d.policy`, `d.version`, `d.mode`, `d.bundle`, `d.fired`, `d.advisory`.

## Batches

```ts
const results = await pm.decideBatch([
  { policy: "refund-approval", input: { amount: 40 } },
  { policy: "refund-approval", input: { amount: 4000 }, version: 3 },
]);
for (const r of results) {
  if (r instanceof PolicyManagerError) continue; // no decision for this one
  // r is a Decision
}
```

The call rejects when the whole request failed. Otherwise each entry is a `Decision` or a `PolicyManagerError`, in the order of the requests. The runtime must have its batch endpoint enabled.

## Options

`new Client(baseUrl, { apiKey, timeoutMs, fetch })`

- `timeoutMs` is for one call, the reading of the answer included. Default 2000.
- `fetch` replaces the global `fetch`, for a custom agent or TLS configuration.

Limits to know about:

- Redirects are not followed, and nothing is retried. At most 16 MiB of an answer is read.
- Numbers are JavaScript numbers: an integer beyond 2^53 in an input or an outcome loses precision. Send such values as strings.
- In a browser the runtime must allow the page's origin, and the key is visible to whoever uses the page. Calling a runtime from a browser is rarely the right design.

## Tests

```bash
npm ci && npm run typecheck   # the types
npm test                      # needs Node.js 22.18 or later: the tests import the TypeScript source
go test -count=1 -v ./sdk/    # the conformance harness, from the repository
```
