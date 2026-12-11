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

**5. Stop**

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
