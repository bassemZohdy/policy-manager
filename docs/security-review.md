# Security review of the control plane and the bundle path

- Date: 2026-12-11
- Scope: Studio (management API, sign-in, web UI, Registry, bundle endpoint, notification stream, fleet view), the bundle path (build, sign, serve, pull, verify, activate) and Verdict's listeners and authentication, as they are at the end of Phase 2 (FEAT-005).
- Method: the code was read end to end by two passes, one of them independent of the people and sessions that wrote it. Every finding below was confirmed in the code before it was listed, and every fix has a test that fails without it. No penetration test was run and no external tool scanned the code.
- Not covered: the container images and the Compose quickstart (never built in the development environment), the CI workflow, dependencies (no vulnerability database was reachable), and a real identity provider (sign-in is tested against an issuer that runs inside the tests).

## Result

No finding lets a caller without credentials read or change policies in a Studio that has authentication switched on, and none lets a bundle that fails verification become active. The findings are about missing limits, defaults that are open until configured, and one design gap (rollback protection). Of the thirteen, nine were fixed with this review and two shortly after it, one is mitigated with a warning and one is accepted with the reason; seven smaller observations are recorded without a change.

## Findings

Severity is the reviewer's judgment: **medium** needs a position on the network or a mistake by the operator, **low** needs credentials or has a small effect.

| # | Severity | Finding | Status |
|---|---|---|---|
| 1 | medium | **No rollback protection for bundles.** A signature covers the bundle bytes, and nothing in a bundle says that it is newer than another. Whoever can answer for `sync.url`, or write `sync.bundleFile`, can replay an older bundle signed for the same environment, and so bring back a rule that was withdrawn. | Fixed after the review (TASK-010, ADR-022): every bundle carries a signed sequence, and a Verdict that verifies signatures refuses one that is not newer than its active bundle (`e2e.TestReplayedBundleIsRefused`, `verdict.TestOlderBundleIsRefused`). A Verdict that never saw the newer bundle still accepts the old one, so TLS and a protected bundle file stay necessary. |
| 2 | medium | **Verification is off until configured.** With `sync.trustedKeys` empty Verdict accepts unsigned bundles, and `sync.url` may be plain HTTP. | Mitigated: Verdict warns at startup when a bundle address is plain HTTP without trusted keys, and when the bundle key would be sent unencrypted (`config.TestPlainHTTPBundleAddressWarns`). Requiring signatures by default is the owner's decision, with ADR-018. |
| 3 | medium | **Requests from another site.** In `auth.mode: none` a web page open in the same browser could create and publish a policy with a form post to `127.0.0.1`, and read the API through a name it points at `127.0.0.1` (DNS rebinding). | Fixed: a request body must be `application/json`; a state-changing request that a browser marks as coming from another site is refused in every mode; without authentication on a loopback address, Studio answers only requests addressed to a loopback name (`studio.TestRequestsFromAnotherSiteAreRefused`). |
| 4 | medium | **Verdict held connections without limit.** Its HTTP servers had only a header timeout, so a client could keep connections open, or send a body one byte at a time, without credentials. | Fixed: read, write and idle timeouts on both HTTP servers; gRPC closes idle connections and bounds streams per connection (`verdict.TestStalledRequestIsCutOff`). The gRPC limits have no test of their own. |
| 5 | low | **Internal errors reached the caller.** A database error text (host, user, statement) was returned in the response and was not logged. | Fixed: the caller gets `INTERNAL` without detail and the Studio log gets the cause (`studio.TestInternalErrorsKeepTheirDetail`). |
| 6 | low | **A bundle key of any length was accepted.** | Fixed: at least 16 characters, like the other shared secrets (invalid example `studio-short-bundle-key`). |
| 7 | low | **A Unix socket always counted as local.** With `socketMode: "0666"` and no authentication, every local user was an administrator, with no acknowledgment asked. | Fixed: a socket mode that lets every local user connect needs authentication or the same acknowledgment as a network address (invalid example `open-socket`). Between creating the socket and setting its mode the process umask applies; with the usual umask only the owner can connect in that moment. |
| 8 | low | **Invented instances could keep real ones out of the fleet view.** Once 2,000 instance ids were recorded, a new instance was not shown for a day. | Fixed: a full fleet gives up its oldest record, and a real instance reports again at its next poll (`studio.TestFleetStoreContract`). |
| 9 | low | **Unbounded unpacking after the archive.** Data that follows the archive inside the compressed stream was unpacked without counting against the size limit. Reachable only where bundles are not verified, because the signature is checked first. | Fixed (`bundle.TestDataAfterTheArchiveCountsAgainstTheLimit`). |
| 10 | low | **A slow issuer could hold up every caller.** A token with an unknown key id started a key download while holding the verifier's lock, so one such token per minute could delay all authentication by up to the download timeout. | Fixed: one download at a time, outside the lock (`authn.TestSlowIssuerDoesNotHoldUpKnownKeys`). |
| 11 | low | **No limit on open notification streams.** | Fixed: `studio.distribution.push.sse.maxStreams`, default 1,000; one more is refused with `OVERLOADED` and that Verdict keeps polling (`studio.TestNotificationStreamLimit`). |
| 12 | low | **One bundle key for every environment.** A Verdict of `dev` can pull the bundle of `prod` with the same key. | Fixed after the review (TASK-011): `studio.interfaces.bundles.environmentKeys` gives an environment keys of its own, and it then takes no other (`studio.TestBundleKeyPerEnvironment`). The general key still opens every environment that has none. |
| 13 | low | **Any holder of the bundle key writes fleet reports.** The fleet view shows what an instance says about itself. | Accepted (ADR-021): the fleet view is information for operators and decides nothing. Values are checked and bounded, and finding 8 bounds what invented reports can do. |

Recorded without a change:

- **Shared token mode makes every holder an administrator**, and the audit log cannot tell people apart. Studio says so at startup; `auth.mode: oidc` is the answer (ADR-019).
- **A token of the issuer with the right audience is accepted**, whatever it was issued for (`typ` and `azp` are not checked). The audience is the control; an issuer that puts the same audience on tokens for other uses defeats it.
- **The session token is kept in the browser's session storage**, and Studio has no server-side sign-out: a token is valid until it expires. The content security policy forbids inline and foreign scripts.
- **mTLS accepts every certificate of the configured authority.** There is no list of allowed subjects; use an authority that issues only to callers.
- **A promotion needs only the `publish` permission**, for every environment. Per-environment roles are part of Phase 3 (review workflow).
- **`/readyz` shows the last sync error without authentication**, which can name the bundle address. The operations interface listens on loopback by default, and Verdict warns when it does not.
- **No `Strict-Transport-Security` header** when Studio serves TLS itself. Deployments that terminate TLS at a proxy set it there.

## What was checked and found sound

- Every route of the management API passes through one function that authenticates and checks a permission from `spec/roles.yaml`; only sign-in and `/healthz` are public. `studio.TestRolesPerEndpoint` checks every operation of the OpenAPI contract against the role table.
- Shared secrets are compared in constant time. A missing or short token stops startup; it never turns into no authentication.
- JWT verification: asymmetric algorithms only, the key type must fit the algorithm, exact issuer, audience and expiry required, RSA keys of at least 2,048 bits, key downloads rate-limited and size-limited.
- Sign-in: authorization code flow with PKCE, `state` checked in the browser and `nonce` on the server, and the token endpoint comes from the issuer's own discovery document.
- Bundles: the signature is verified before anything is parsed; with trusted keys an unsigned bundle is rejected; the hash in a response header is only an additional check; file names and hashes are bound to the manifest; nothing is written to disk while loading; a bundle for another environment is rejected.
- The Registry is reached only with parameterized statements, and versions, deployments and audit entries cannot be changed or deleted, by a database trigger.
- Request bodies are limited on every interface, and Verdict authenticates before it reads a body.
- The configuration is logged with secrets masked, and no credential reaches a log, the audit log, the decision log or a metric label.
- The web UI is served with a content security policy without inline scripts, cannot be framed, and static files cannot be reached outside their directory. No cross-origin headers are sent.

## The four requirements and the tests that verify them

| Requirement | Verified by |
|---|---|
| **NFR-3 Availability.** Verdict does not depend on Studio at decision time. | `e2e.TestTheLoop` stops Studio and Verdict keeps deciding with the same bundle; a Verdict started while Studio is down is not ready. `verdict.TestBundleSyncAndLastKnownGood`: an unreachable or failing source leaves the active bundle in use. `verdict.TestStartFromBundleFile`: a start with no reachable Studio. |
| **NFR-4 Propagation.** Active within 30 s with polling, within 5 s with push. | `e2e.TestNotificationAndPollingFallback` measures both against a real Studio and Verdict: with the stream, well under 5 s; with the stream cut, within the poll interval. `config.TestDefaultPollingMeetsThePropagationTarget`: the default interval plus the time one poll may take is within 30 s. Both are measured on one host; a deployment adds its own network. |
| **NFR-5 Consistency.** Activation is atomic, and each decision belongs to exactly one bundle. | `verdict.TestAtomicSwapUnderLoad`: under continuous swaps no request fails and every answer matches the bundle it names. `verdict.TestBatchUsesOneBundleDuringSwaps`: all results of a batch come from one bundle. `bundle.TestBadBundlesAreRejectedWhole` and `e2e.TestBadBundleIsRejected`: a bad bundle changes nothing. |
| **NFR-7 Security.** Authenticated decision API; signed bundles; least-privilege roles; secrets never stored in policies or logs. | Decision API: `verdict.TestHTTPErrorsAndAuthentication`, `TestJWTAuthentication`, `TestMTLSAuthentication`, `TestAuthenticationStartupRules`, `TestInterfaceConformanceJWTAndMTLS`. Signed bundles: `e2e.TestSignedBundles` (a swapped body and a stripped signature are both rejected), `verdict.TestSignedBundleFile`, `sign.TestSignAndVerify`. Roles: `studio.TestRolesPerEndpoint` (every operation against the role table), `TestRolesInTheAuthoringLoop`, and the browser test `signin.e2e.mjs`. Secrets: `e2e.TestSecretsStayOutOfLogsAndBundles` (every secret of both components, debug logging, refused credentials; nothing in either log, the decision log, the audit log, the bundle or its headers), `verdict.TestSecretsAreMaskedInTheStartupLog`, `config.TestValidExamples`. A policy has no field for a credential; an author who types one into a rule is not detected. |
