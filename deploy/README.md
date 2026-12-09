# Deploy — Phase 0 development environment

Docker Compose environment for local development (TASK-002.2). At this stage:

- `registry-db` is the real PostgreSQL store for the Registry (ADR-012,
  accessed later behind the repository interface).
- `verdict`, `studio-api`, and `studio-ui` are **placeholders** — idle
  containers standing in for components whose images do not exist yet. The real
  images replace them per FEAT-004.3, FEAT-004.4, and FEAT-004.5. They do
  not listen on their published ports yet; their configuration is not defined.

Everything is configured only through environment variables with the `PM_`
prefix (ADR-007); no environment-specific value is committed.

## Start / stop

```
cd deploy
docker compose up -d      # one command to start everything
PM_STUDIO_UI_HTTP_PORT=3100 docker compose up -d   # if host port 3000 is taken (likewise PM_VERDICT_HTTP_PORT / PM_STUDIO_API_HTTP_PORT / PM_REGISTRY_DB_PORT)
docker compose down       # stop and remove containers (volume persists)
docker compose down -v    # also delete the registry-db data volume
```

## Inspect

```
docker compose ps         # container status (registry-db shows healthy)
docker compose logs -f    # all logs; add a service name to follow one
```

## Environment variables

Create `.env` from the template (Compose picks it up automatically):

```
cp .env.example .env
```

| Variable | Default | Purpose |
| --- | --- | --- |
| `PM_DEV_BIND_ADDRESS` | `127.0.0.1` | Host address for published ports |
| `PM_REGISTRY_DB_USER` | `policy_manager` | PostgreSQL user |
| `PM_REGISTRY_DB_PASSWORD` | `dev-only-registry-db-password` | PostgreSQL password |
| `PM_REGISTRY_DB_NAME` | `policy_manager` | Database name |
| `PM_REGISTRY_DB_PORT` | `5432` | Host port for PostgreSQL |
| `PM_VERDICT_HTTP_PORT` | `8080` | Host port for Verdict (placeholder) |
| `PM_STUDIO_API_HTTP_PORT` | `8081` | Host port for Studio API (placeholder) |
| `PM_STUDIO_UI_HTTP_PORT` | `3000` | Host port for Studio UI (placeholder) |

**Dev-only password warning:** the default `PM_REGISTRY_DB_PASSWORD` exists so
`docker compose up -d` works with zero setup on a developer machine. It is not
a secret and must never be used outside local development — override it from
your environment (or a real secret store) anywhere else. Real secrets are never
written into `compose.yaml`; `.env` is git-ignored for the same reason.
Ports bind to loopback by default. Changing `PM_DEV_BIND_ADDRESS` can expose the
database to other machines; use appropriate credentials and access controls.

Validate the rendered configuration at any time:

```
docker compose config -q     # exit 0 = valid after interpolation
```