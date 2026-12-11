# Run Policy Manager on one machine

One command starts the whole system with three demo policies loaded. You need
Docker with Compose and nothing else. From a fresh clone to a first decision
takes under ten minutes, most of it the first image build.

## Quickstart

**1. Start everything**

```bash
cd deploy
```

```bash
docker compose up -d --build
```

This starts the Registry database, Studio, Verdict, and a loader that publishes
the demo policies once and exits.

**2. Watch the demo policies decide**

```bash
docker compose run --rm demo try
```

It sends ten requests to Verdict and prints each decision, ending with
`10 of 10 demo requests answered as expected`. The requests are in
[`demo/requests.yaml`](demo/requests.yaml).

**3. Ask for a decision yourself**

```bash
curl -s http://127.0.0.1:8080/v1/decide \
  -H "Authorization: Bearer dev-only-verdict-api-key" \
  -H "Content-Type: application/json" \
  -d '{"policy":"records-access","input":{"action":"read","user":"dana","resource":{"owner":"sam"}}}'
```

The answer is `DENY` with the reason `No rule allows this access`, and a trace
showing that no rule applied and the default was used.

**4. Change a policy and see it take effect**

Open <http://127.0.0.1:8081> and sign in with the token `dev-only-studio-token`.
Open `records-access`, add or change a rule, try it in the **Test** tab, then
choose **Save and publish**. Verdict picks up the new version within two
seconds; repeat step 3 to see the new answer and the new version in the trace.

**5. Look at the decisions**

In Studio choose **Decisions**. Every request of steps 2 and 3 is there a few
seconds after it was answered. Filter by policy, outcome or time, and choose
**Trace** on a row to see the input, the answer and the rules that were
evaluated. The demo keeps decisions for seven days
(`PM_DEMO_DECISION_RETENTION`).

**6. Stop**

```bash
docker compose down
```

Add `-v` to also delete the database volume.

## The three demo policies

All three run on the same engine. They differ only in their content, which is
data in [`demo/policies`](demo/policies):

| Policy | Purpose | What it shows |
| --- | --- | --- |
| `records-access` | Security rule | Nothing is allowed unless a rule says so: the default is `DENY`, and a failure also denies |
| `agent-tool-guardrail` | Guardrail | A deny wins over any other match; what no rule mentions is allowed; an unreadable input fails closed |
| `transfer-fee` | Business rule | The answer is a number computed from the input, not an allow or deny |

The loader only publishes policies Studio does not have yet, so your edits
survive a restart. To get the originals back, run `docker compose down -v` and
start again.

## What runs

| Service | Address on your machine | What it is |
| --- | --- | --- |
| `studio` | <http://127.0.0.1:8081> | Web UI, management API, and the bundle endpoint Verdict reads |
| `verdict` | <http://127.0.0.1:8080> | Decision API (`POST /v1/decide`) |
| `verdict` | <http://127.0.0.1:9090> | `/healthz`, `/readyz`, `/metrics` |
| `registry-db` | `127.0.0.1:5432` | PostgreSQL holding policies and their versions |
| `seed` | none | Publishes the demo policies, then exits |

Studio and Verdict run as a non-root user from images with no shell, on a
read-only file system. Verdict keeps answering from its last good bundle while
Studio is stopped: try `docker compose stop studio` and repeat step 3.

Useful commands:

```bash
docker compose ps
```

```bash
docker compose logs -f verdict
```

## Settings

Copy the template to change anything; Compose reads `.env` from this folder.

```bash
cp .env.example .env
```

| Variable | Default | Purpose |
| --- | --- | --- |
| `PM_DEV_BIND_ADDRESS` | `127.0.0.1` | Host address the published ports bind to |
| `PM_STUDIO_HTTP_PORT` | `8081` | Host port for Studio |
| `PM_VERDICT_HTTP_PORT` | `8080` | Host port for Verdict decisions |
| `PM_VERDICT_MANAGEMENT_PORT` | `9090` | Host port for Verdict health and metrics |
| `PM_REGISTRY_DB_PORT` | `5432` | Host port for PostgreSQL |
| `PM_REGISTRY_DB_USER` | `policy_manager` | PostgreSQL user |
| `PM_REGISTRY_DB_PASSWORD` | `dev-only-registry-db-password` | PostgreSQL password (letters, digits, `-`, `_`) |
| `PM_REGISTRY_DB_NAME` | `policy_manager` | Database name |
| `PM_DEMO_STUDIO_TOKEN` | `dev-only-studio-token` | Sign-in token for the Studio UI and API |
| `PM_DEMO_BUNDLE_KEY` | `dev-only-bundle-key` | Key Verdict presents to Studio for bundles |
| `PM_DEMO_VERDICT_API_KEY` | `dev-only-verdict-api-key` | Key callers present to Verdict |
| `PM_DEMO_SYNC_INTERVAL` | `2s` | How often Verdict asks Studio for a new bundle |

These names belong to this Compose file. Inside the containers the components
read only their own `PM_STUDIO_*` and `PM_VERDICT_*` settings, listed in
[`docs/configuration.md`](../docs/configuration.md).

**The defaults are not secrets.** They are published in this repository so the
quickstart needs no setup. Ports bind to loopback for that reason. Before you
change `PM_DEV_BIND_ADDRESS` or run this anywhere other people can reach, set
your own password, token and keys, and note that this file serves plain HTTP
and that Verdict's health and metrics port has no authentication.

## Changing the log level without a restart

Verdict and Studio read their configuration again when they get `SIGHUP`,
and when their config file changes (they look every five seconds). The log
level is then the one the configuration gives, and the change is logged:

```bash
kill -HUP "$(pidof verdict)"                          # a process on this machine
docker compose -f deploy/compose.yaml kill -s HUP verdict   # the Compose demo
```

A level given in an environment variable is fixed for the life of the
process, because the environment of a running process does not change; put
`log.level` in a config file to change it later. Every other setting keeps
the value the process started with. A reload logs a warning for each one
that differs, and a configuration that is not valid changes nothing.

## Signed bundles

The quickstart serves unsigned bundles. To have Verdict accept only bundles
your Studio signed ([ADR-018](../docs/adr/018-bundle-signing.md)):

1. Make a key pair. The private key goes to the file; the public key is
   printed.

   ```bash
   go run ./cli/cmd/pm keygen --out studio-signing.pem
   ```

2. Give Studio the private key as a file:
   `PM_STUDIO_SIGNING_PRIVATE_KEY_FILE=/path/to/studio-signing.pem`.
3. Give every Verdict the printed public key:
   `PM_VERDICT_SYNC_TRUSTED_KEYS=ed25519:...`.

Both components say in their startup log whether signing and verification are
on. With a trusted key set, Verdict rejects an unsigned or wrongly signed
bundle and keeps deciding with the one it has; the rejection is logged and
counted as a `rejected` sync in the metrics. A bundle loaded from a file needs its
signature next to it, in `<bundle file>.sig`.

To rotate, list the old and the new public key in
`PM_VERDICT_SYNC_TRUSTED_KEYS`, switch Studio to the new private key, then
remove the old public key.

A Verdict that verifies signatures also refuses a bundle that is older than
the one it has ([ADR-022](../docs/adr/022-bundle-sequence-and-rollback-protection.md)),
so a copy of an old bundle cannot bring back rules that were withdrawn. To
keep that across restarts, let Verdict save its bundle
(`PM_VERDICT_SYNC_BUNDLE_FILE` with `PM_VERDICT_SYNC_SAVE_BUNDLE=true`).
After restoring the Registry from a backup, set
`PM_VERDICT_SYNC_ACCEPT_OLDER_BUNDLES=true` until every Verdict has the
restored bundle, then remove it. When upgrading from a build without bundle
sequences, upgrade the Verdicts before Studio: an older Verdict does not
read the bundles the new Studio builds.

## Rolling a change out in steps

By default a publish or a promotion reaches every runtime of the
environment. To let a change reach a share first, list the environment
with its first share:

```bash
PM_STUDIO_DISTRIBUTION_ROLLOUT_INITIAL_SHARE=prod=10
```

A change to `prod` then goes to 10 percent of its runtimes, chosen by
their instance id (`PM_VERDICT_SYNC_REPORT_INSTANCE_ID`, by default the
host name); the others keep the bundle they have. The Runtimes page of
Studio shows the rollout, with one button to raise the share, one to give
the bundle to all, and one to roll back. The same steps over the API:

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d '{"share": 50}' "$STUDIO/v1/environments/prod/rollout"
```

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" "$STUDIO/v1/environments/prod/rollback"
```

A rollback makes the versions from before active again and gives them to
every runtime in a new bundle, within the poll interval or about a second
with notification. Without a rollout in progress it undoes the newest
change to the environment. Both steps need the permission `publish`
without a namespace limit and are in the audit log
([ADR-027](../docs/adr/027-gradual-rollout-and-environment-rollback.md)).
Keep instance ids stable across restarts, and note that a runtime with
reporting switched off waits for the end of a rollout.

## Environments

The quickstart has one environment. To keep, say, dev and prod apart
([ADR-020](../docs/adr/020-environments-and-promotion.md)):

1. Give Studio the list, in promotion order: `PM_STUDIO_ENVIRONMENTS=dev,prod`.
2. Tell each Verdict which one it belongs to:
   `PM_VERDICT_SYNC_ENVIRONMENT=dev` or `=prod`. The bundle URL stays the same.

A publish then reaches the Verdicts of dev only. To move a version on, use
"Promote to prod" in the History tab of the policy, or:

```bash
go run ./cli/cmd/pm promote --policy maintenance-window --version 3 --to prod
```

Studio refuses a version that was never active in the environment before, and
a Verdict refuses a bundle built for another environment. To put prod back to
an earlier version, promote that version again.

One bundle key opens the bundle of every environment. To give an environment
a key that is good for nothing else, list it in
`PM_STUDIO_INTERFACES_BUNDLES_ENVIRONMENT_KEYS` (or the `_FILE` form), for
example `dev=<key of dev>,prod=<key of prod>`, and give each Verdict the key
of its environment in `PM_VERDICT_SYNC_API_KEY`. An environment listed there
no longer takes the general key. To rotate, list the environment twice, with
the old and the new key, move the Verdicts, then remove the old entry.

## Faster updates, the fleet view and Unix sockets

By default a Verdict learns of a new bundle at its next poll, every 10
seconds. To have it pull at once
([ADR-021](../docs/adr/021-fleet-view-and-bundle-notification.md)):

1. On Studio: `PM_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED=true`.
2. On each Verdict: `PM_VERDICT_SYNC_PUSH_ENABLED=true`.

Verdict then keeps a notification stream open to Studio and still polls, so
a lost stream only costs time. `verdict_bundle_push_connected` on
`/metrics` says whether the stream is open. A proxy in between must pass a
long-lived response without buffering it.

The **Runtimes** page of Studio lists every Verdict that asked for a bundle
in the last day: its environment, the bundle it runs, when it last asked and
whether its last synchronization failed. Verdict sends this with its bundle
request; `PM_VERDICT_SYNC_REPORT_ENABLED=false` switches it off, and
`PM_VERDICT_SYNC_REPORT_INSTANCE_ID` names the instance (default: the host
name). The same list is at `GET /v1/runtimes`.

For a sidecar, Verdict can listen on a Unix domain socket instead of a port:

```bash
PM_VERDICT_INTERFACES_HTTP_LISTEN=unix:/run/verdict/http.sock
PM_VERDICT_INTERFACES_SOCKET_MODE=0660
curl --unix-socket /run/verdict/http.sock http://verdict/v1/decide -d '{"policy":"maintenance-window","input":{}}'
```

The file mode decides which local users may call. The same form works for
the gRPC and management interfaces and for Studio.

## Sign-in and roles

The quickstart uses one shared token for Studio and one API key for Verdict.
Both are for trying things out: every holder of the token is `admin`, and the
audit log cannot tell people apart. For real use
([ADR-019](../docs/adr/019-authentication-and-roles.md)):

**Studio with your identity provider (OpenID Connect).**

| Setting | Value |
| --- | --- |
| `PM_STUDIO_AUTH_MODE` | `oidc` |
| `PM_STUDIO_AUTH_OIDC_ISSUER` | The provider's issuer URL, exactly as in its tokens |
| `PM_STUDIO_AUTH_OIDC_AUDIENCE` | The client id you registered for Studio |
| `PM_STUDIO_AUTH_OIDC_CLIENT_ID` | The same client id; lets the UI start a sign-in |
| `PM_STUDIO_AUTH_OIDC_ROLES_CLAIM` | The claim that lists roles, `roles` by default (`realm_access.roles` for Keycloak realm roles) |
| `PM_STUDIO_AUTH_OIDC_ACTOR_CLAIM` | The claim shown in the audit log, `sub` by default (`preferred_username` or `email` read better) |

At the provider: register a public client with the authorization code flow and
PKCE, the redirect URI `<Studio URL>/`, and put the roles into the ID token.
Give each person one or more of `viewer`, `author`, `reviewer`, `publisher`,
`admin`; [`spec/roles.yaml`](../spec/roles.yaml) says what each may do. A
person with none of them can sign in and do nothing. Browsers only sign in
over HTTPS or on `localhost`.

Scripts and the `pm` command line send a token of the same provider as
`POLICY_STUDIO_TOKEN`.

**Verdict with tokens.** Per interface (`HTTP` or `GRPC`): set
`PM_VERDICT_INTERFACES_HTTP_AUTH_MODE=jwt`, `..._AUTH_JWT_ISSUER` and
`..._AUTH_JWT_AUDIENCE`. Callers send `Authorization: Bearer <token>`. Choose
an audience that names this Verdict, so tokens issued for other services are
refused. `..._AUTH_JWT_JWKS_FILE` reads the keys from a file when Verdict
cannot reach the issuer.

**Verdict with client certificates.** Set `..._TLS_ENABLED=true` with
`..._TLS_CERT_FILE` and `..._TLS_KEY_FILE`, then `..._AUTH_MODE=mtls` and
`..._AUTH_MTLS_CLIENT_CA_FILE`. Every client certificate signed by that CA is
accepted, so use a CA that signs certificates for Verdict's callers only.

## Without Docker

The same demo runs from source with Go installed. Start Studio
(`go run ./studio-api/cmd/studio`) and Verdict (`go run ./verdict/cmd/verdict`)
with the `PM_STUDIO_*` and `PM_VERDICT_*` settings shown in `compose.yaml`, then,
from the repository root:

```bash
DEMO_STUDIO_TOKEN=<token> go run ./deploy/demo/cmd/pmdemo seed -studio http://127.0.0.1:8081
```

```bash
DEMO_VERDICT_API_KEY=<key> go run ./deploy/demo/cmd/pmdemo try -verdict http://127.0.0.1:8080
```
