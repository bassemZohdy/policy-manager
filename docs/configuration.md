# Configuration reference

<!-- Generated from config/config.schema.json by `go run ./config/cmd/configdoc`. Do not edit. -->

Every operational setting of Verdict, Studio, the bundle mirror and the Kubernetes operator (ADR-007, FR-7.1 to FR-7.6). Nothing on this page can change a
decision: settings that can (defaults, failure modes, combinators, outcome types, the condition language) live in
the policy and travel in the bundle.

## Precedence

From lowest to highest. A higher source replaces a lower one, option by option.

1. Built-in defaults, listed below.
2. A config file in YAML or JSON, named by `--config <path>` or `PM_CONFIG_FILE`. Its top-level keys are `verdict`,
   `studio`, `mirror` and `operator`; each component reads its own section.
3. Environment variables.
4. Command-line flags, `--<option path>=<value>`, for example `--verdict.sync.interval=30s`.

## Environment variable names

The name is derived from the option path: the prefix `PM_`, dots become underscores, camelCase words are split,
everything is upper case. `verdict.sync.interval` is `PM_VERDICT_SYNC_INTERVAL` and
`verdict.interfaces.http.maxRequestBytes` is `PM_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES`.

A secret can also be read from a file: append `_FILE` to its variable and set it to a path, for example
`PM_VERDICT_INTERFACES_HTTP_AUTH_API_KEY_FILE=/run/secrets/verdict-api-key`. Setting both forms is an error.

## Validation

The effective configuration is validated at startup against `config/config.schema.json`. An unknown option, file key,
`PM_*` variable or flag, a value of the wrong type, a missing required option, or an option of a
later phase that is switched on stops the process with a message that names the option. Nothing is ignored
silently: the whole config file is checked, including the sections of the other components, and the prefix
`PM_` is reserved, so a variable with that prefix that names no option of any component is an error. Two
interfaces cannot share a listen address. The effective configuration is logged at startup with secrets masked.

Durations are a number and a unit: `ms`, `s`, `m` or `h`. Listen addresses are `host:port`.

## Verdict

| Option | Environment variable | Type | Default | Secret | Description |
|---|---|---|---|---|---|
| `verdict.decisionLog.includeInput` | `PM_VERDICT_DECISION_LOG_INCLUDE_INPUT` | boolean | `true` | no | Whether a record carries the request input. |
| `verdict.decisionLog.ship.batchSize` | `PM_VERDICT_DECISION_LOG_SHIP_BATCH_SIZE` | integer | `200` | no | Most records in one request. A request also stays under 512 KiB. |
| `verdict.decisionLog.ship.enabled` | `PM_VERDICT_DECISION_LOG_SHIP_ENABLED` | boolean | `false` | no | Send every decision record to the decision store of Studio as well, in batches and off the decision path. Records wait in a bounded buffer; when the store is slow or away the oldest batch is tried again and what does not fit is dropped and counted (verdict_decision_ship_dropped_total), so a decision and the local log never wait. The request uses sync.apiKey and sync.environment. Needs decisions.enabled on Studio. |
| `verdict.decisionLog.ship.interval` | `PM_VERDICT_DECISION_LOG_SHIP_INTERVAL` | duration | `2s` | no | Longest time a record waits for a batch to fill before it is sent. |
| `verdict.decisionLog.ship.url` | `PM_VERDICT_DECISION_LOG_SHIP_URL` | string | empty | no | URL records are sent to. Empty derives it from sync.url by replacing the final /bundles/latest with /decisions, which is right for Studio. |
| `verdict.decisionLog.sink` | `PM_VERDICT_DECISION_LOG_SINK` | `stdout`, `discard` | `stdout` | no | Where decision records go. stdout writes JSON lines. |
| `verdict.engines.cel.implementation` | `PM_VERDICT_ENGINES_CEL_IMPLEMENTATION` | `cel-go` | `cel-go` | no | Implementation of cel@1. |
| `verdict.evaluators.file` | `PM_VERDICT_EVALUATORS_FILE` | string | empty | no | File that lists the evaluators this Verdict can ask for the evaluator leaves of its policies, and where each is (YAML or JSON, spec/evaluators.schema.json; FR-6.2, ADR-031). Read once at startup. Empty: no evaluators, and a bundle with an evaluator leaf is refused. The file cannot change a decision: which evaluator a leaf asks and how long it waits are in the policy. |
| `verdict.interfaces.grpc.adapters.extAuthz` | `PM_VERDICT_INTERFACES_GRPC_ADAPTERS_EXT_AUTHZ` | boolean | `false` | no | Serve the Envoy external authorization service, envoy.service.auth.v3.Authorization, on this interface (FR-6.5, FR-8.14, ADR-034). Each check is evaluated by the policy its route names in the context extension policy, or by extAuthz.policy, and answered with OK or denied. When false the service does not exist. |
| `verdict.interfaces.grpc.auth.allowUnauthenticatedNonLoopback` | `PM_VERDICT_INTERFACES_GRPC_AUTH_ALLOW_UNAUTHENTICATED_NON_LOOPBACK` | boolean | `false` | no | Acknowledges serving with mode none on a non-loopback address (FR-8.6). The effective-configuration log warns about it. |
| `verdict.interfaces.grpc.auth.apiKey` | `PM_VERDICT_INTERFACES_GRPC_AUTH_API_KEY` | string | empty | yes | The static API key. Required when mode is apiKey. |
| `verdict.interfaces.grpc.auth.jwt.audience` | `PM_VERDICT_INTERFACES_GRPC_AUTH_JWT_AUDIENCE` | string | empty | no | The value the aud claim must contain. Required when mode is jwt. Use a value that names this Verdict, so that tokens issued for other services are refused. |
| `verdict.interfaces.grpc.auth.jwt.issuer` | `PM_VERDICT_INTERFACES_GRPC_AUTH_JWT_ISSUER` | string | empty | no | The exact iss claim accepted. Required when mode is jwt. Unless jwksUrl or jwksFile is set, the signing keys are found through OpenID Connect discovery at <issuer>/.well-known/openid-configuration. |
| `verdict.interfaces.grpc.auth.jwt.jwksFile` | `PM_VERDICT_INTERFACES_GRPC_AUTH_JWT_JWKS_FILE` | string | empty | no | File with the issuer's key set (JWKS). Read once at startup; no network access is needed and a key rotation needs a restart. Takes precedence over jwksUrl. |
| `verdict.interfaces.grpc.auth.jwt.jwksUrl` | `PM_VERDICT_INTERFACES_GRPC_AUTH_JWT_JWKS_URL` | string | empty | no | URL of the issuer's key set (JWKS), for an issuer without discovery. |
| `verdict.interfaces.grpc.auth.mode` | `PM_VERDICT_INTERFACES_GRPC_AUTH_MODE` | `none`, `apiKey`, `mtls`, `jwt` | `none` | no | Authentication mode of this interface (FR-8.6, ADR-019). apiKey expects Authorization: Bearer <key>. jwt expects Authorization: Bearer <JSON Web Token> from the issuer described under jwt. mtls needs TLS on this listener and accepts only clients whose certificate chains to mtls.clientCaFile. |
| `verdict.interfaces.grpc.auth.mtls.clientCaFile` | `PM_VERDICT_INTERFACES_GRPC_AUTH_MTLS_CLIENT_CA_FILE` | string | empty | no | PEM file with the certificate authorities that sign client certificates. Required when mode is mtls. Every client with a valid certificate from one of them is accepted; use a CA dedicated to callers of this Verdict. |
| `verdict.interfaces.grpc.enabled` | `PM_VERDICT_INTERFACES_GRPC_ENABLED` | boolean | `false` | no | Serve the gRPC decision interface. |
| `verdict.interfaces.grpc.endpoints.batch` | `PM_VERDICT_INTERFACES_GRPC_ENDPOINTS_BATCH` | boolean | `false` | no | Serve the DecideBatch method (FR-4.6, FR-8.11). Unary Decide is always served when the gRPC interface is enabled. |
| `verdict.interfaces.grpc.extAuthz.policy` | `PM_VERDICT_INTERFACES_GRPC_EXT_AUTHZ_POLICY` | string | empty | no | The policy that answers a check whose route names none. Its input is what Envoy says about the request: request, source, destination and context. Empty: a check without the context extension policy is denied. |
| `verdict.interfaces.grpc.listen` | `PM_VERDICT_INTERFACES_GRPC_LISTEN` | string | `127.0.0.1:9000` | no | Listen address as host:port, or unix:/path for a Unix domain socket (FR-8.12). |
| `verdict.interfaces.grpc.maxRequestBytes` | `PM_VERDICT_INTERFACES_GRPC_MAX_REQUEST_BYTES` | integer | `1048576` | no | Largest request message accepted. |
| `verdict.interfaces.grpc.requestTimeout` | `PM_VERDICT_INTERFACES_GRPC_REQUEST_TIMEOUT` | duration | `2s` | no | Time limit for one request. |
| `verdict.interfaces.grpc.tls.certFile` | `PM_VERDICT_INTERFACES_GRPC_TLS_CERT_FILE` | string | empty | no | PEM certificate chain. Required when TLS is enabled. |
| `verdict.interfaces.grpc.tls.enabled` | `PM_VERDICT_INTERFACES_GRPC_TLS_ENABLED` | boolean | `false` | no | Serve TLS on this listener. |
| `verdict.interfaces.grpc.tls.keyFile` | `PM_VERDICT_INTERFACES_GRPC_TLS_KEY_FILE` | string | empty | no | PEM private key. Required when TLS is enabled. |
| `verdict.interfaces.http.adapters.authzen` | `PM_VERDICT_INTERFACES_HTTP_ADAPTERS_AUTHZEN` | boolean | `false` | no | Serve the OpenID AuthZEN access evaluation API on this interface: POST /access/v1/evaluation, and POST /access/v1/evaluations when endpoints.batch is on (FR-8.14, ADR-029). Each request is evaluated by the policy that interfaces.http.authzen maps it to, and answered with a boolean. When false the routes do not exist. |
| `verdict.interfaces.http.adapters.guardrail` | `PM_VERDICT_INTERFACES_HTTP_ADAPTERS_GUARDRAIL` | boolean | `false` | no | Serve the guardrail webhook on this interface: POST /guardrail/v1/check (FR-6.5, ADR-034, spec/guardrail-webhook.md). An agent gateway sends what it is about to pass on, and the policy that interfaces.http.guardrail maps the stage to answers allow or block. When false the route does not exist. |
| `verdict.interfaces.http.auth.allowUnauthenticatedNonLoopback` | `PM_VERDICT_INTERFACES_HTTP_AUTH_ALLOW_UNAUTHENTICATED_NON_LOOPBACK` | boolean | `false` | no | Acknowledges serving with mode none on a non-loopback address (FR-8.6). The effective-configuration log warns about it. |
| `verdict.interfaces.http.auth.apiKey` | `PM_VERDICT_INTERFACES_HTTP_AUTH_API_KEY` | string | empty | yes | The static API key. Required when mode is apiKey. |
| `verdict.interfaces.http.auth.jwt.audience` | `PM_VERDICT_INTERFACES_HTTP_AUTH_JWT_AUDIENCE` | string | empty | no | The value the aud claim must contain. Required when mode is jwt. Use a value that names this Verdict, so that tokens issued for other services are refused. |
| `verdict.interfaces.http.auth.jwt.issuer` | `PM_VERDICT_INTERFACES_HTTP_AUTH_JWT_ISSUER` | string | empty | no | The exact iss claim accepted. Required when mode is jwt. Unless jwksUrl or jwksFile is set, the signing keys are found through OpenID Connect discovery at <issuer>/.well-known/openid-configuration. |
| `verdict.interfaces.http.auth.jwt.jwksFile` | `PM_VERDICT_INTERFACES_HTTP_AUTH_JWT_JWKS_FILE` | string | empty | no | File with the issuer's key set (JWKS). Read once at startup; no network access is needed and a key rotation needs a restart. Takes precedence over jwksUrl. |
| `verdict.interfaces.http.auth.jwt.jwksUrl` | `PM_VERDICT_INTERFACES_HTTP_AUTH_JWT_JWKS_URL` | string | empty | no | URL of the issuer's key set (JWKS), for an issuer without discovery. |
| `verdict.interfaces.http.auth.mode` | `PM_VERDICT_INTERFACES_HTTP_AUTH_MODE` | `none`, `apiKey`, `mtls`, `jwt` | `none` | no | Authentication mode of this interface (FR-8.6, ADR-019). apiKey expects Authorization: Bearer <key>. jwt expects Authorization: Bearer <JSON Web Token> from the issuer described under jwt. mtls needs TLS on this listener and accepts only clients whose certificate chains to mtls.clientCaFile. |
| `verdict.interfaces.http.auth.mtls.clientCaFile` | `PM_VERDICT_INTERFACES_HTTP_AUTH_MTLS_CLIENT_CA_FILE` | string | empty | no | PEM file with the certificate authorities that sign client certificates. Required when mode is mtls. Every client with a valid certificate from one of them is accepted; use a CA dedicated to callers of this Verdict. |
| `verdict.interfaces.http.authzen.policies` | `PM_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICIES` | string | empty | no | Policies by resource type, as type=policy entries separated by commas, for example account=account-access,document=document-access. A request whose resource type is not listed goes to authzen.policy. |
| `verdict.interfaces.http.authzen.policy` | `PM_VERDICT_INTERFACES_HTTP_AUTHZEN_POLICY` | string | empty | no | The policy that answers AuthZEN requests. Its input is the request: subject, resource, action and context. The decision is true when the policy answers with the open decision of its outcome type, or with the value true; anything else is false. |
| `verdict.interfaces.http.enabled` | `PM_VERDICT_INTERFACES_HTTP_ENABLED` | boolean | `true` | no | Serve the HTTP decision interface. |
| `verdict.interfaces.http.endpoints.batch` | `PM_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH` | boolean | `false` | no | Serve POST /v1/decide/batch: several requests in one call, each answered as a single decide would (FR-4.6). |
| `verdict.interfaces.http.endpoints.decide` | `PM_VERDICT_INTERFACES_HTTP_ENDPOINTS_DECIDE` | boolean | `true` | no | POST /v1/decide. When false the route answers ENDPOINT_DISABLED. |
| `verdict.interfaces.http.guardrail.policies` | `PM_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICIES` | string | empty | no | Policies by stage, as stage=policy entries separated by commas, for example input=prompt-guardrail,tool_call=tool-guardrail. A check whose stage is not listed goes to guardrail.policy. |
| `verdict.interfaces.http.guardrail.policy` | `PM_VERDICT_INTERFACES_HTTP_GUARDRAIL_POLICY` | string | empty | no | The policy that answers checks. Its input is the request the gateway sent. |
| `verdict.interfaces.http.listen` | `PM_VERDICT_INTERFACES_HTTP_LISTEN` | string | `127.0.0.1:8080` | no | Listen address as host:port, or unix:/path for a Unix domain socket (FR-8.12). |
| `verdict.interfaces.http.maxRequestBytes` | `PM_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES` | integer | `1048576` | no | Largest request body accepted. |
| `verdict.interfaces.http.requestTimeout` | `PM_VERDICT_INTERFACES_HTTP_REQUEST_TIMEOUT` | duration | `2s` | no | Time limit for one request. |
| `verdict.interfaces.http.tls.certFile` | `PM_VERDICT_INTERFACES_HTTP_TLS_CERT_FILE` | string | empty | no | PEM certificate chain. Required when TLS is enabled. |
| `verdict.interfaces.http.tls.enabled` | `PM_VERDICT_INTERFACES_HTTP_TLS_ENABLED` | boolean | `false` | no | Serve TLS on this listener. |
| `verdict.interfaces.http.tls.keyFile` | `PM_VERDICT_INTERFACES_HTTP_TLS_KEY_FILE` | string | empty | no | PEM private key. Required when TLS is enabled. |
| `verdict.interfaces.management.enabled` | `PM_VERDICT_INTERFACES_MANAGEMENT_ENABLED` | boolean | `true` | no | Serve the operations interface. |
| `verdict.interfaces.management.listen` | `PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN` | string | `127.0.0.1:9090` | no | Listen address as host:port, or unix:/path for a Unix domain socket (FR-8.12). |
| `verdict.interfaces.socketMode` | `PM_VERDICT_INTERFACES_SOCKET_MODE` | string | `0660` | no | File mode of the socket when a listen address is a Unix domain socket (unix:/path, FR-8.12). The mode decides which local users may connect. A mode that lets every local user connect (a last digit other than 0) counts as a non-loopback address: without authentication it needs the acknowledgment. |
| `verdict.limits.maxBatchItems` | `PM_VERDICT_LIMITS_MAX_BATCH_ITEMS` | integer | `100` | no | Largest number of requests in one batch. A larger batch is refused as a malformed request. |
| `verdict.limits.maxBundleBytes` | `PM_VERDICT_LIMITS_MAX_BUNDLE_BYTES` | integer | `67108864` | no | Largest bundle Verdict downloads. |
| `verdict.limits.maxRulesPerPolicy` | `PM_VERDICT_LIMITS_MAX_RULES_PER_POLICY` | integer | `1000` | no | A bundle with a larger policy is rejected and the bundle in use stays active. |
| `verdict.log.format` | `PM_VERDICT_LOG_FORMAT` | `json`, `text` | `json` | no | Log line format. |
| `verdict.log.level` | `PM_VERDICT_LOG_LEVEL` | `debug`, `info`, `warn`, `error` | `info` | no | Lowest level that is logged. Changes in a running process: send it SIGHUP or change the config file, and the configuration is read again (FR-7.9). Every other option keeps the value the process started with until a restart, and a reload logs each one that differs. |
| `verdict.sync.acceptOlderBundles` | `PM_VERDICT_SYNC_ACCEPT_OLDER_BUNDLES` | boolean | `false` | no | Accept a bundle that is older than the active one (ADR-022). By default a Verdict that verifies signatures (trustedKeys) refuses a bundle whose sequence is not higher than that of its active bundle, so that a copy of an old bundle, which still carries a valid signature, cannot bring back rules that were withdrawn. Set this to true only for the time it takes to recover after the Registry was restored from a backup or replaced, when its bundles start again from a lower sequence. Without trustedKeys the sequence is not checked, because an unsigned bundle can claim any. |
| `verdict.sync.apiKey` | `PM_VERDICT_SYNC_API_KEY` | string | empty | yes | API key sent to the bundle endpoint as a bearer token. Empty sends none. |
| `verdict.sync.bundleFile` | `PM_VERDICT_SYNC_BUNDLE_FILE` | string | empty | no | Path of a bundle file to start from (FR-3.5). Verdict loads it at startup, before the first poll, so it can answer while the bundle endpoint is unreachable or when there is none. The file goes through the same checks as a downloaded bundle. With a url, a missing or invalid file is logged and Verdict waits for the first poll; without a url it stops startup. |
| `verdict.sync.environment` | `PM_VERDICT_SYNC_ENVIRONMENT` | string | empty | no | The environment this Verdict belongs to (FR-2.11, ADR-020). When set, Verdict asks the bundle endpoint for that environment's bundle and accepts only a bundle built for it, from the endpoint or from bundleFile; a bundle of another environment is rejected and the active bundle stays. Empty asks for no environment, which works with a Studio that has one, and accepts any. |
| `verdict.sync.interval` | `PM_VERDICT_SYNC_INTERVAL` | duration | `10s` | no | Time between two polls. |
| `verdict.sync.push.enabled` | `PM_VERDICT_SYNC_PUSH_ENABLED` | boolean | `false` | no | Listen for bundle-change notifications over SSE (FR-3.4, FR-8.13), so a new bundle is pulled at once and not at the next poll. A notification carries only the bundle hash; the bundle is still pulled from sync.url and checked as always. Polling at sync.interval continues, so a lost notification stream only delays an update. Needs sync.url, and distribution.push.sse.enabled on Studio. |
| `verdict.sync.push.idleTimeout` | `PM_VERDICT_SYNC_PUSH_IDLE_TIMEOUT` | duration | `45s` | no | A stream that delivers nothing for this long, not even a keep-alive, is closed and opened again. Keep it above Studio's distribution.push.sse.keepAlive. |
| `verdict.sync.push.url` | `PM_VERDICT_SYNC_PUSH_URL` | string | empty | no | URL of the notification stream. Empty derives it from sync.url by replacing the final /latest with /events, which is right for Studio. |
| `verdict.sync.report.enabled` | `PM_VERDICT_SYNC_REPORT_ENABLED` | boolean | `true` | no | Send this instance's state with every bundle request, for Studio's fleet view (FR-2.12, ADR-021): the instance id, the active bundle hash, the start time, the poll interval and the last sync error. Nothing about decisions is sent. |
| `verdict.sync.report.instanceId` | `PM_VERDICT_SYNC_REPORT_INSTANCE_ID` | string | empty | no | The name of this instance in the fleet view. Empty uses the host name, which is the pod name on Kubernetes. |
| `verdict.sync.saveBundle` | `PM_VERDICT_SYNC_SAVE_BUNDLE` | boolean | `false` | no | Write every bundle activated from the bundle endpoint to bundleFile, so the next start has the last good bundle even if the endpoint is down. Needs bundleFile and url, and a location Verdict can write to. |
| `verdict.sync.timeout` | `PM_VERDICT_SYNC_TIMEOUT` | duration | `5s` | no | Timeout of one poll. |
| `verdict.sync.trustedKeys` | `PM_VERDICT_SYNC_TRUSTED_KEYS` | string | empty | no | Public keys whose bundle signatures Verdict accepts (FR-3.3, ADR-018), separated by commas or white space, each as ed25519:<base64 of the 32-byte key>. When the list is not empty, a bundle from the endpoint or from bundleFile is accepted only with a valid signature by one of these keys; anything else is rejected and the active bundle stays. Empty accepts unsigned bundles, and the startup log says so. List two keys while rotating. |
| `verdict.sync.url` | `PM_VERDICT_SYNC_URL` | string | empty | no | URL of the bundle endpoint, for example http://studio-api:8081/v1/bundles/latest. Required unless bundleFile is set; empty means Verdict never contacts a bundle endpoint and serves only the bundle file. |

## Studio

| Option | Environment variable | Type | Default | Secret | Description |
|---|---|---|---|---|---|
| `studio.auth.allowUnauthenticatedNonLoopback` | `PM_STUDIO_AUTH_ALLOW_UNAUTHENTICATED_NON_LOOPBACK` | boolean | `false` | no | Acknowledges running with mode none on a non-loopback address (FR-8.6). |
| `studio.auth.mode` | `PM_STUDIO_AUTH_MODE` | `token`, `oidc`, `none` | `token` | no | token expects Authorization: Bearer <token> on every API call; the holder may do everything, and the mode is meant for development and automation on a trusted network. oidc expects a JSON Web Token from the identity provider described under oidc and allows what the roles in the token allow. none needs no credentials. |
| `studio.auth.oidc.actorClaim` | `PM_STUDIO_AUTH_OIDC_ACTOR_CLAIM` | string | `sub` | no | Claim recorded as the actor in the audit log. When the token lacks it, sub is used. |
| `studio.auth.oidc.audience` | `PM_STUDIO_AUTH_OIDC_AUDIENCE` | string | empty | no | The value the aud claim must contain. Required when mode is oidc. For sign-in through the UI this is the client id, because the UI presents the ID token. |
| `studio.auth.oidc.clientId` | `PM_STUDIO_AUTH_OIDC_CLIENT_ID` | string | empty | no | Client id the UI signs in with: authorization code flow with PKCE, where Studio redeems the code at the provider's token endpoint, so the provider needs no cross-origin setup. Register <Studio URL>/ as the redirect URI. Needs the provider's discovery document. Empty: the UI cannot start a sign-in and the API is for callers that bring their own token. |
| `studio.auth.oidc.clientSecret` | `PM_STUDIO_AUTH_OIDC_CLIENT_SECRET` | string | empty | yes | Client secret, only for a provider that demands one from this client. PKCE protects the flow without it. |
| `studio.auth.oidc.issuer` | `PM_STUDIO_AUTH_OIDC_ISSUER` | string | empty | no | The provider's issuer identifier, exactly as in the iss claim. Required when mode is oidc. Unless jwksUrl or jwksFile is set, the signing keys are found through discovery at <issuer>/.well-known/openid-configuration. |
| `studio.auth.oidc.jwksFile` | `PM_STUDIO_AUTH_OIDC_JWKS_FILE` | string | empty | no | File with the provider's key set (JWKS). Read once at startup. Takes precedence over jwksUrl. |
| `studio.auth.oidc.jwksUrl` | `PM_STUDIO_AUTH_OIDC_JWKS_URL` | string | empty | no | URL of the provider's key set (JWKS), for a provider without discovery. |
| `studio.auth.oidc.rolesClaim` | `PM_STUDIO_AUTH_OIDC_ROLES_CLAIM` | string | `roles` | no | Claim that lists the user's Studio roles: viewer, author, reviewer, publisher, admin. A JSON array of strings or one string separated by spaces or commas; a dotted path reaches into nested claims (realm_access.roles). Other values in the claim are ignored, and a user with none of the five roles may do nothing. |
| `studio.auth.oidc.scopes` | `PM_STUDIO_AUTH_OIDC_SCOPES` | string | `openid profile` | no | Scopes the UI asks for, separated by spaces. |
| `studio.auth.token` | `PM_STUDIO_AUTH_TOKEN` | string | empty | yes | The shared token. Required when mode is token. |
| `studio.decisions.enabled` | `PM_STUDIO_DECISIONS_ENABLED` | boolean | `false` | no | Take decision records from runtimes (verdict.decisionLog.ship) and keep them in the Registry store, where the decision explorer of the UI and GET /v1/decisions read them. A record holds the request input unless the runtime leaves it out (verdict.decisionLog.includeInput) or the policy redacts it (log.redact). Records arrive on the bundle endpoint's key, so this needs interfaces.bundles.enabled. |
| `studio.decisions.retention` | `PM_STUDIO_DECISIONS_RETENTION` | duration | `720h` | no | How long a decision record is kept, counted from the time of the decision. Older records are removed in the background. |
| `studio.distribution.push.sse.enabled` | `PM_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED` | boolean | `false` | no | Offer bundle-change notifications over SSE at GET /v1/bundles/events (FR-3.4, FR-8.13). The stream is part of the bundle endpoint: it needs interfaces.bundles.enabled and takes the same API key. An event carries only an environment name and its bundle hash. |
| `studio.distribution.push.sse.keepAlive` | `PM_STUDIO_DISTRIBUTION_PUSH_SSE_KEEP_ALIVE` | duration | `15s` | no | Time between keep-alive comments on an idle notification stream. Keep it below the idle timeout of every proxy in between and below verdict.sync.push.idleTimeout. |
| `studio.distribution.push.sse.maxStreams` | `PM_STUDIO_DISTRIBUTION_PUSH_SSE_MAX_STREAMS` | integer | `1000` | no | Largest number of notification streams open at once, over all environments. One more is refused with OVERLOADED (HTTP 503) and that Verdict keeps polling, so the limit delays updates and never loses one. Set it above the number of Verdict instances. |
| `studio.distribution.rollout.initialShare` | `PM_STUDIO_DISTRIBUTION_ROLLOUT_INITIAL_SHARE` | string | empty | no | The environments that take a change in steps, as environment=percent entries separated by commas, for example prod=10. A publish or a promotion into such an environment first reaches that percent of its runtimes; the others keep the bundle from before until the share is raised to 100 in the UI or with POST /v1/environments/{environment}/rollout, or the environment is rolled back. Which runtimes go first follows from their instance id (verdict.sync.report.instanceId), and a runtime that does not report one waits for the rollout to end. An environment that is not listed gives every change to all its runtimes at once. |
| `studio.engines.cel.implementation` | `PM_STUDIO_ENGINES_CEL_IMPLEMENTATION` | `cel-go` | `cel-go` | no | Implementation of cel@1. |
| `studio.environments` | `PM_STUDIO_ENVIRONMENTS` | string | `default` | no | The environments of this Studio in promotion order, separated by commas, for example dev,staging,prod (FR-2.11, ADR-020). A publish makes the new version active in the first one; a promotion moves a version to a later one, and only a version that was active in the one before. Each environment has its own bundle, which a Verdict asks for with verdict.sync.environment. Removing a name hides that environment and keeps its history. |
| `studio.evaluators.file` | `PM_STUDIO_EVALUATORS_FILE` | string | empty | no | File that lists the evaluators this Studio can ask when it validates and test-runs a policy with evaluator leaves (YAML or JSON, spec/evaluators.schema.json; FR-6.2, ADR-031). Read once at startup. With a file, a leaf that names an evaluator not listed in it is an error; without one, leaves are checked for their form only and are not available in a test run. |
| `studio.interfaces.api.enabled` | `PM_STUDIO_INTERFACES_API_ENABLED` | boolean | `true` | no | Serve the management REST API. |
| `studio.interfaces.bundles.apiKey` | `PM_STUDIO_INTERFACES_BUNDLES_API_KEY` | string | empty | yes | API key Verdict must send as a bearer token. At least 16 characters. Empty leaves the bundle endpoint open, which on a non-loopback address needs studio.auth.allowUnauthenticatedNonLoopback. |
| `studio.interfaces.bundles.enabled` | `PM_STUDIO_INTERFACES_BUNDLES_ENABLED` | boolean | `true` | no | Serve the bundle endpoint that Verdict pulls from. |
| `studio.interfaces.bundles.environmentKeys` | `PM_STUDIO_INTERFACES_BUNDLES_ENVIRONMENT_KEYS` | string | empty | yes | API keys that are each good for one environment only, as environment=key entries separated by commas or white space, for example dev=...,prod=... (ADR-020). An environment listed here accepts only its own keys for its bundle, its notification stream and its fleet reports; apiKey is then not accepted for it, and still serves the environments not listed. List an environment twice to rotate its key. Each key has at least 16 characters. Without apiKey, every environment needs an entry. |
| `studio.interfaces.listen` | `PM_STUDIO_INTERFACES_LISTEN` | string | `127.0.0.1:8081` | no | Listen address of Studio as host:port, or unix:/path for a Unix domain socket. |
| `studio.interfaces.maxRequestBytes` | `PM_STUDIO_INTERFACES_MAX_REQUEST_BYTES` | integer | `1048576` | no | Largest request body accepted. |
| `studio.interfaces.requestTimeout` | `PM_STUDIO_INTERFACES_REQUEST_TIMEOUT` | duration | `10s` | no | Time limit for one request. |
| `studio.interfaces.socketMode` | `PM_STUDIO_INTERFACES_SOCKET_MODE` | string | `0660` | no | File mode of the socket when a listen address is a Unix domain socket (unix:/path, FR-8.12). The mode decides which local users may connect. A mode that lets every local user connect (a last digit other than 0) counts as a non-loopback address: without authentication it needs the acknowledgment. |
| `studio.interfaces.tls.certFile` | `PM_STUDIO_INTERFACES_TLS_CERT_FILE` | string | empty | no | PEM certificate chain. Required when TLS is enabled. |
| `studio.interfaces.tls.enabled` | `PM_STUDIO_INTERFACES_TLS_ENABLED` | boolean | `false` | no | Serve TLS on this listener. |
| `studio.interfaces.tls.keyFile` | `PM_STUDIO_INTERFACES_TLS_KEY_FILE` | string | empty | no | PEM private key. Required when TLS is enabled. |
| `studio.interfaces.ui.dir` | `PM_STUDIO_INTERFACES_UI_DIR` | string | empty | no | Directory with the built UI files. Empty serves the files built into the binary. |
| `studio.interfaces.ui.enabled` | `PM_STUDIO_INTERFACES_UI_ENABLED` | boolean | `true` | no | Serve the web UI. false runs Studio headless. |
| `studio.limits.maxPolicyBytes` | `PM_STUDIO_LIMITS_MAX_POLICY_BYTES` | integer | `262144` | no | Largest policy document accepted. |
| `studio.limits.maxRulesPerPolicy` | `PM_STUDIO_LIMITS_MAX_RULES_PER_POLICY` | integer | `1000` | no | A draft with more rules fails validation. |
| `studio.log.format` | `PM_STUDIO_LOG_FORMAT` | `json`, `text` | `json` | no | Log line format. |
| `studio.log.level` | `PM_STUDIO_LOG_LEVEL` | `debug`, `info`, `warn`, `error` | `info` | no | Lowest level that is logged. Changes in a running process: send it SIGHUP or change the config file, and the configuration is read again (FR-7.9). Every other option keeps the value the process started with until a restart, and a reload logs each one that differs. |
| `studio.namespaces.file` | `PM_STUDIO_NAMESPACES_FILE` | string | empty | no | File that lists the namespaces of this Studio and what each requires of its policies (YAML or JSON, spec/namespaces.schema.json; FR-2.17, FR-7.8, ADR-024). Read once at startup. Empty: no namespaces, and a policy cannot name one. |
| `studio.profiles.dir` | `PM_STUDIO_PROFILES_DIR` | string | empty | no | Directory with additional purpose profiles (*.yaml). The built-in profiles are always available; a file with the same id replaces a built-in one. |
| `studio.registry.databaseUrl` | `PM_STUDIO_REGISTRY_DATABASE_URL` | string | empty | yes | PostgreSQL connection URL. Required when store is postgres. |
| `studio.registry.maxConnections` | `PM_STUDIO_REGISTRY_MAX_CONNECTIONS` | integer | `10` | no | Size of the database connection pool. |
| `studio.registry.store` | `PM_STUDIO_REGISTRY_STORE` | `postgres`, `memory` | `postgres` | no | Adapter of the Registry repository. memory keeps nothing across restarts and is for tests and demos. |
| `studio.review.required` | `PM_STUDIO_REVIEW_REQUIRED` | boolean | `false` | no | Every publish and every promotion waits for the approval of a second person with the review permission (FR-2.15, ADR-025): the request is stored, and approving it performs the change. The one who asked, and for a publish whoever wrote the draft, cannot approve. Needs auth.mode oidc, so that people can be told apart. A namespace can require review for itself in the namespaces file. |
| `studio.signing.privateKey` | `PM_STUDIO_SIGNING_PRIVATE_KEY` | string | empty | yes | Ed25519 private key in PKCS#8 PEM. When set, the bundle endpoint signs every bundle it serves and sends the signature in the X-Bundle-Signature header. Normally given as a file through PM_STUDIO_SIGNING_PRIVATE_KEY_FILE. Empty serves unsigned bundles. The startup log shows the matching public key, which is what verdict.sync.trustedKeys takes. |

## Mirror

| Option | Environment variable | Type | Default | Secret | Description |
|---|---|---|---|---|---|
| `mirror.cache.dir` | `PM_MIRROR_CACHE_DIR` | string | empty | no | Directory where the mirror writes the last bundle of each environment with its signature, so that it can serve after a restart while the upstream is unreachable. Empty: bundles are kept in memory only. |
| `mirror.cache.maxBundles` | `PM_MIRROR_CACHE_MAX_BUNDLES` | integer | `8` | no | Most bundles kept in memory for one environment. More than one are in use during a gradual rollout. |
| `mirror.environments` | `PM_MIRROR_ENVIRONMENTS` | string | empty | no | The environments this mirror serves, separated by commas, for example prod or staging,prod. A request for another environment is refused. Empty: the mirror serves requests that name no environment, for an upstream that has only one. |
| `mirror.interfaces.allowUnauthenticatedNonLoopback` | `PM_MIRROR_INTERFACES_ALLOW_UNAUTHENTICATED_NON_LOOPBACK` | boolean | `false` | no | Acknowledge serving bundles without a key on a non-loopback address. |
| `mirror.interfaces.apiKey` | `PM_MIRROR_INTERFACES_API_KEY` | string | empty | yes | API key runtimes send as a bearer token (verdict.sync.apiKey). At least 16 characters. Empty: no key is asked for, which is refused on a non-loopback address unless acknowledged. |
| `mirror.interfaces.decisions.forward` | `PM_MIRROR_INTERFACES_DECISIONS_FORWARD` | boolean | `true` | no | Pass POST /v1/decisions on to the upstream, so that a runtime needs to reach only the mirror. Nothing is kept: while the upstream cannot be reached the runtime gets an error and sends the records again later. When false the route does not exist. |
| `mirror.interfaces.environmentKeys` | `PM_MIRROR_INTERFACES_ENVIRONMENT_KEYS` | string | empty | yes | Keys per environment, as environment=key entries separated by commas or white space. An environment listed here accepts only its own keys; one that is not listed accepts apiKey. List an environment twice to rotate its key. |
| `mirror.interfaces.events.enabled` | `PM_MIRROR_INTERFACES_EVENTS_ENABLED` | boolean | `true` | no | Serve the notification stream. |
| `mirror.interfaces.events.keepAlive` | `PM_MIRROR_INTERFACES_EVENTS_KEEP_ALIVE` | duration | `15s` | no | Time between keep-alive comments on an idle stream. |
| `mirror.interfaces.events.maxStreams` | `PM_MIRROR_INTERFACES_EVENTS_MAX_STREAMS` | integer | `1000` | no | Most streams open at once. One more is refused, and that runtime keeps polling. |
| `mirror.interfaces.listen` | `PM_MIRROR_INTERFACES_LISTEN` | string | `127.0.0.1:8083` | no | Listen address. |
| `mirror.interfaces.maxRequestBytes` | `PM_MIRROR_INTERFACES_MAX_REQUEST_BYTES` | integer | `1048576` | no | Largest request body accepted: a batch of decision records to pass on. |
| `mirror.interfaces.tls.certFile` | `PM_MIRROR_INTERFACES_TLS_CERT_FILE` | string | empty | no | PEM certificate chain. Required when TLS is enabled. |
| `mirror.interfaces.tls.enabled` | `PM_MIRROR_INTERFACES_TLS_ENABLED` | boolean | `false` | no | Serve TLS on this listener. |
| `mirror.interfaces.tls.keyFile` | `PM_MIRROR_INTERFACES_TLS_KEY_FILE` | string | empty | no | PEM private key. Required when TLS is enabled. |
| `mirror.limits.maxBundleBytes` | `PM_MIRROR_LIMITS_MAX_BUNDLE_BYTES` | integer | `67108864` | no | Largest bundle the mirror takes from the upstream. |
| `mirror.log.format` | `PM_MIRROR_LOG_FORMAT` | `json`, `text` | `json` | no | Log line format. |
| `mirror.log.level` | `PM_MIRROR_LOG_LEVEL` | `debug`, `info`, `warn`, `error` | `info` | no | Lowest level that is logged. Changes in a running process: send it SIGHUP or change the config file, and the configuration is read again (FR-7.9). Every other option keeps the value the process started with until a restart, and a reload logs each one that differs. |
| `mirror.upstream.apiKey` | `PM_MIRROR_UPSTREAM_API_KEY` | string | empty | yes | API key sent to the upstream as a bearer token. Empty sends none. |
| `mirror.upstream.environmentKeys` | `PM_MIRROR_UPSTREAM_ENVIRONMENT_KEYS` | string | empty | yes | Upstream keys per environment, as environment=key entries separated by commas or white space, for an upstream that has a key per environment. An environment without an entry uses apiKey. |
| `mirror.upstream.events` | `PM_MIRROR_UPSTREAM_EVENTS` | boolean | `true` | no | Listen to the notification stream of the upstream and pass its events on at once. When the upstream has no stream, the mirror notices a change at its next poll. |
| `mirror.upstream.interval` | `PM_MIRROR_UPSTREAM_INTERVAL` | duration | `10s` | no | Time between two polls of the upstream for each environment. The mirror also asks the upstream every time a runtime asks the mirror. |
| `mirror.upstream.timeout` | `PM_MIRROR_UPSTREAM_TIMEOUT` | duration | `5s` | no | Timeout of one request to the upstream. When it passes, the mirror answers from what it has. |
| `mirror.upstream.trustedKeys` | `PM_MIRROR_UPSTREAM_TRUSTED_KEYS` | string | empty | no | Public keys whose bundle signatures the mirror accepts (ADR-018), in the form of verdict.sync.trustedKeys. When the list is not empty, the mirror keeps and serves only bundles with a valid signature. Empty: the mirror does not check, and the runtimes do. Either way a runtime checks for itself. |
| `mirror.upstream.url` | `PM_MIRROR_UPSTREAM_URL` | string | empty | no | Base URL of the upstream, for example https://studio.example.com:8081. The mirror calls /v1/bundles/latest, /v1/bundles/events and /v1/decisions under it. Required. |

## Operator

| Option | Environment variable | Type | Default | Secret | Description |
|---|---|---|---|---|---|
| `operator.interfaces.listen` | `PM_OPERATOR_INTERFACES_LISTEN` | string | `127.0.0.1:8084` | no | Address of /healthz and /readyz. They carry no data and need no key. |
| `operator.kubernetes.apiServer` | `PM_OPERATOR_KUBERNETES_API_SERVER` | string | empty | no | Base URL of the Kubernetes API server. Empty: the address every pod is given (KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT). |
| `operator.kubernetes.caFile` | `PM_OPERATOR_KUBERNETES_CA_FILE` | string | `/var/run/secrets/kubernetes.io/serviceaccount/ca.crt` | no | File with the certificate authority of the API server. Empty: the certificate authorities of the system. |
| `operator.kubernetes.namespace` | `PM_OPERATOR_KUBERNETES_NAMESPACE` | string | empty | no | The Kubernetes namespace whose Policy objects are brought into Studio. Empty: every namespace, which needs a ClusterRole. Whoever may create a Policy object in a watched namespace can ask Studio to publish with the operator's identity, so watch only namespaces whose writers you would give that right. |
| `operator.kubernetes.tokenFile` | `PM_OPERATOR_KUBERNETES_TOKEN_FILE` | string | `/var/run/secrets/kubernetes.io/serviceaccount/token` | no | File with the service account token. It is read again for every request, because the cluster replaces it. Empty sends no token. |
| `operator.log.format` | `PM_OPERATOR_LOG_FORMAT` | `json`, `text` | `json` | no | Log line format. |
| `operator.log.level` | `PM_OPERATOR_LOG_LEVEL` | `debug`, `info`, `warn`, `error` | `info` | no | Lowest level that is logged. Changes in a running process: send it SIGHUP or change the config file, and the configuration is read again (FR-7.9). Every other option keeps the value the process started with until a restart, and a reload logs each one that differs. |
| `operator.resync` | `PM_OPERATOR_RESYNC` | duration | `5m` | no | Time between two passes over every Policy object. A pass notices what no event announces: a review that was approved, a policy that was changed in Studio, a Studio that was away. |
| `operator.studio.timeout` | `PM_OPERATOR_STUDIO_TIMEOUT` | duration | `10s` | no | Timeout of one request to Studio. |
| `operator.studio.token` | `PM_OPERATOR_STUDIO_TOKEN` | string | empty | yes | Token sent to Studio as a bearer token. The identity behind it needs to write and to publish (the roles author and publisher); where Studio requires review, what the operator sends waits for a reviewer like anything else. |
| `operator.studio.url` | `PM_OPERATOR_STUDIO_URL` | string | empty | no | Base URL of Studio's management API, for example https://studio.example.com:8080. Required. |

## Purpose profiles

Profiles are authoring configuration: data, not code (FR-7.7). The built-in profiles are the files in
`config/profiles/`, validated against `config/profile.schema.json`. `studio.profiles.dir` names a directory with
more `*.yaml` files; adding a file there adds a profile with no code change. A profile pre-fills a new policy, and
the policy then carries the values itself. Nothing is inherited from a profile at runtime.
