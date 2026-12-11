# spec

Contracts for the platform. Everything here is the source of truth that CI
validates; the components check their behaviour against it.

| Path | Contents |
|---|---|
| `policy.schema.json` | Policy JSON Schema |
| `policy.md` | Semantic rules, input value model, evaluation semantics, the language `cel@1` |
| `examples/valid/`, `examples/invalid/` | Policy samples used by tests. `invalid/expect.yaml` says what each invalid sample must fail on |
| `output.schema.json` | The output contract |
| `decide-request.schema.json` | The transport-neutral decide request |
| `test-cases.schema.json` | Saved test cases of a policy: inputs with the parts of the output the author expects (FR-2.7) |
| `decide-batch-request.schema.json`, `decide-batch-response.schema.json` | The batch envelope: several requests in one call, one result each, in order (FR-4.6) |
| `error.schema.json`, `error-model.yaml` | The one error model and its mapping to HTTP and gRPC |
| `roles.yaml` | The roles of Studio and the permissions each holds; every operation of the Studio API names the permission it needs in `x-permission` (ADR-019) |
| `decision-api.openapi.yaml` | OpenAPI for `/v1/decide`, `/v1/decide/batch`, the AuthZEN adapter routes, the guardrail webhook, `/healthz`, `/readyz`, `/metrics` |
| `ext-authz.md` | The Envoy ext_authz adapter: the input a check becomes, the answer, and what the mapping loses (FR-6.5, FR-8.14) |
| `guardrail-webhook.md` | The guardrail webhook for agent gateways: request, answer, and what the mapping loses (FR-6.5) |
| `authzen.md` | The OpenID AuthZEN adapter: how a request is mapped to a policy and a boolean, and what the mapping loses (FR-8.14) |
| `evaluators.schema.json`, `evaluator-protocol.md`, `examples/evaluators.yaml` | The evaluators file of a runtime, and how an evaluator is asked over HTTP: the evaluator protocol, OPA and DMN (FR-6.2) |
| `decision-api.proto`, `decisionpb/` | The gRPC envelope of the same decision contract, and its generated Go code |
| `studio-api.openapi.yaml` | OpenAPI for the Studio API and the bundle endpoint |
| `engine-interface.md` | Compile/evaluate contract, capabilities, registry and conformance-gate rules |
| `conformance/` | Conformance vectors in two layers, with their format in `conformance/README.md` |
| `third_party/` | The OpenAPI 3.1 schema published by the OpenAPI Initiative (Apache-2.0), used to validate the OpenAPI documents |

The operational configuration schema, its examples and the built-in
profiles are in `/config`; the generated reference is
`docs/configuration.md`.

## Validation

`bash .todo/check.sh` runs all of it:

- `go test ./spec/`: every schema compiles; valid examples pass and invalid
  ones fail for the stated layer, including a policy with no `default`; the
  OpenAPI documents are valid OpenAPI 3.1, their references resolve and
  their examples match their schemas; the error model covers every required
  situation with the HTTP and gRPC codes of ADR-016; the vectors are
  well-formed, at least 50 are transport-neutral, and every required
  coverage tag has a case.
- `go test ./core/...`: Core rejects every invalid example for the intended
  reason, and the reference engine and the scripted engine pass the
  vectors.
- `go test ./config/`: configuration samples validate, the reference is
  current, and profiles load from files alone.
- `bash spec/validate.sh`: every JSON and YAML file under `spec/` and
  `config/` parses.
