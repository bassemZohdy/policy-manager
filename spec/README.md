# spec

Contracts for the platform: policy JSON Schema, output contract, decision API,
engine-interface spec and conformance vectors. Everything here is the source
of truth CI validates; components check their behavior against it.

## Layout (planned)

| Path | Contents |
|---|---|
| `policy.schema.json` | Policy JSON Schema |
| `examples/` | Valid and invalid policy samples used by tests |
| `output.schema.json` | Decision output contract schema |
| `decision-api.openapi.(yaml\|json)` | OpenAPI for `/v1/decide`, `/healthz`, `/readyz`, `/metrics` with the error model |
| `engine-interface.md` | Compile/evaluate contract, capabilities, conformance-gate rules |
| `conformance/` | Transport-neutral conformance vectors |

## Pending work

No schemas are committed yet; `validate.sh` currently only checks that what
exists parses. The specs land in Phase 0:

- **TASK-003.1** — policy JSON Schema with valid/invalid examples under `spec/examples/`, `default` required.
- **TASK-003.2** — output contract and decide API: `spec/output.schema.json` and the OpenAPI document.
- **TASK-003.3** — configuration schema, precedence, option list and built-in profiles (files under `config/`).
- **TASK-003.4** — conformance vectors, two layers, at least 50 transport-neutral cases.

## Validation

`bash spec/validate.sh` (also run by `bash .todo/check.sh` and CI): every
`*.json` under `spec/` and `config/` must parse when a JSON parser is
available; `*.yaml`/`*.yml` under `spec/` and `config/` must parse when a
YAML parser is available.