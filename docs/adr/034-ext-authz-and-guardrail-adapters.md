# ADR-034: Envoy ext_authz and a guardrail webhook as adapters, and advice never blocks through an adapter

- Status: Proposed (written 2026-12-11 under FEAT-007.5; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D30
- Related: ADR-006, ADR-016, ADR-029, ADR-032, FR-6.5, FR-8.14, FR-2.7
- Settled by: FEAT-007.5

## Context

FR-6.5 and FR-8.14 ask for two more ways to reach a policy without code written for Policy Manager: Envoy's external authorization, and a webhook an agent gateway calls before it passes on a prompt, an answer or a tool call. ADR-016 fixed that such adapters are mappings on the decision service, each behind its own flag and off by default. ADR-029 made the first one (AuthZEN).

Forces:

- An adapter's caller enforces what it is told. It cannot read mode, status or obligations unless its protocol has a place for them.
- ext_authz is a defined protocol. The guardrail call is not: gateway products each have their own hook.
- ADR-029 left open what an adapter does with an advisory policy and answered with the policy's word, so mapping an advisory policy enforced it.

## Options considered

**ext_authz: which policy answers**

1. One policy for the listener. A proxy with several routes needs several listeners.
2. A policy chosen from the path or host by configuration in Verdict. A second routing table next to Envoy's.
3. **The route names the policy in a context extension, with one configured default.** Chosen. Routing stays in Envoy.

**ext_authz: dependency**

1. Generate the service from a copy of Envoy's protocol files. Several dozen files to copy and keep.
2. **Depend on `github.com/envoyproxy/go-control-plane/envoy`.** Chosen. It is the published Go form of the protocol. It brings newer versions of gRPC and protobuf.

**Guardrail: shape**

1. Implement one gateway product's hook. Ties the adapter to a product that cannot be run here.
2. **A small contract of our own: `stage` plus whatever the gateway sends, answered with `allow` or `block`.** Chosen. Each gateway needs a hook of a few lines.

**Advisory policies through an adapter**

1. Answer with the policy's word (ADR-029 as written). An advisory policy then blocks, which is what advisory mode exists to avoid.
2. Refuse to map an advisory policy. A policy could not be tried on real traffic through the interface it is written for.
3. **Answer yes, and pass the policy's word along as advice where the protocol has a place.** Chosen, for all three adapters.

## Decision

- `verdict.interfaces.grpc.adapters.extAuthz` serves `envoy.service.auth.v3.Authorization/Check` on the gRPC decision listener. The policy is the context extension `policy`, otherwise `interfaces.grpc.extAuthz.policy`. The input is `request`, `source`, `destination` and `context` as Envoy sends them. The answer is OK or denied, with the decision in dynamic metadata under `policy_manager` (`spec/ext-authz.md`).
- `verdict.interfaces.http.adapters.guardrail` serves `POST /guardrail/v1/check` on the HTTP decision listener. The policy is chosen by `stage` (`interfaces.http.guardrail.policies`, `.policy`), the input is the request, and the answer is `action: allow` or `block` with the reason and the obligations (`spec/guardrail-webhook.md`). Starting with the flag on and no policy is a configuration error.
- One rule for every adapter: yes is `FIRED` with the open decision of the outcome type or the value `true`; everything else is no, including no answer, an escalation and a policy that has only a shadow version. A check that cannot be evaluated is never yes.
- An advisory policy answers yes through every adapter. What it would have answered is passed along: `context.advice` in AuthZEN, `advice` in the dynamic metadata of ext_authz, `advice` in the guardrail answer. This changes the AuthZEN adapter of ADR-029, where the boolean was the advice.
- Decisions are counted and logged under the interface names `ext_authz` and `guardrail`.
- With this the last option reserved for a later phase is available; the mechanism that refuses reserved options stays for future ones.

## Consequences

- An Envoy route or an agent gateway can use a policy with configuration only.
- A third decision, obligations in ext_authz, header changes, streamed text and the trace do not reach the caller. Each contract lists what is lost.
- An advisory policy can be tried through an adapter without blocking anyone. Someone who relied on the AuthZEN adapter to enforce an advisory policy now gets `true`; the policy must be in mode enforce to bind.
- The records of these interfaces hold request headers, prompts and tool arguments. Policies used through them should set `log.redact`.
- The module now depends on Envoy's Go protocol package, and gRPC, protobuf and the `golang.org/x` modules moved to newer versions with it.
- The ext_authz adapter was tested with a client built from the protocol, not behind a running Envoy. The guardrail webhook was not connected to a gateway product.

## Open points for the owner

1. Whether ext_authz should be able to add headers to the request from obligations (for example the subject it resolved).
2. Whether the guardrail contract should follow a specific gateway's hook once one is chosen.
3. Whether to run both behind real counterparts in CI.
4. Whether the HTTP form of ext_authz is wanted.
