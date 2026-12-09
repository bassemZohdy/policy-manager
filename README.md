# Policy Manager

A generic, configurable policy platform. Authors build policies in a web control panel, the platform compiles them into immutable bundles, and a low-latency decision runtime applies them. The same model serves guardrails, authorization, business rules, routing and any other "input in, decision out" need.

**Status: planning.** This repository currently holds requirements and a phased plan only. See [TODO.md](TODO.md) for the task plan.

---

## 1. Problem and goals

Policies end up scattered: `if` statements in services, rules in a gateway, a separate engine for authorization, another for business rules. Each has its own authoring model, deployment path and audit story.

Policy Manager gives one definition of a policy and one way to author, deploy, apply and audit it, with the purpose expressed through configuration, not through a different kind of system.

**Goals**
- One policy model reusable across purposes (guardrails, authorization, business rules, routing, scoring).
- A web control panel to build, test, version and publish policies.
- A decision runtime with low, predictable latency that keeps working when the control panel is down.
- Deterministic, replayable, auditable decisions.
- Start small and prove the end-to-end loop first, then add capability in phases.

**Non-goals**
- Not a workflow or process engine. A policy decides, it never performs side effects.
- Not an enforcement point. The caller enforces the returned decision.
- Not a general-purpose programming platform. Policy conditions are deliberately limited.
- Not an identity provider or a secrets manager.

---

## 2. Core concepts

| Term | Definition |
|---|---|
| **Input** | The facts available for evaluation (user, resource, context), validated against a schema. |
| **Condition** | A predicate over the input that returns true or false. |
| **Rule** | A condition plus an outcome. It maps an input to an optional outcome: fired with a value, or not applicable. |
| **Outcome** | The value a rule declares and returns when its condition holds. Either a fixed value or computed from the input. Its type is declared by the policy (an enum such as ALLOW/DENY/MODIFY, or a typed value such as a fee or a route). |
| **Output** | The result of one evaluation. Always one of `FIRED` (with an outcome), `NOT_APPLICABLE`, or `INDETERMINATE` (input missing or invalid, or evaluation failed). |
| **Combinator** | An associative operation that reduces the outputs of several rules into one, with `NOT_APPLICABLE` as its identity. Examples: deny-overrides, permit-overrides, first-match, priority, sum, max. |
| **Policy** | A versioned, scoped definition that maps a typed input to a typed output. Its body can be a single rule, a rule set with a combinator, a decision table, external code or engine, or an agent. How it computes the output is an implementation detail of the body, not part of the definition. |
| **Bundle** | An immutable, content-addressed artifact holding the compiled policies for one environment. It is the unit of deployment. |
| **Decision vs enforcement** | The platform decides. The calling system enforces what it is told. This keeps policies free of side effects and safe to replay. |

Three rules of thumb behind the model:
1. A false condition is not a "deny". `NOT_APPLICABLE` means the rule had nothing to say, and the policy's default decides what happens next.
2. Composites are rules too. Combining rules produces something with the same shape as a rule, so policies can be nested.
3. Anything non-deterministic (an AI agent, a classifier) is a leaf evaluator only. Combinators stay deterministic, so non-determinism enters at known, traceable points.

---

## 3. Architecture

Two planes, kept strictly separate: a control plane for authoring and distribution, and a data plane for decisions.

```
            CONTROL PLANE                                   DATA PLANE

   +---------------------------+                  +---------------------------+
   |  Studio UI (web)          |                  |  Caller (service, agent,  |
   |  build, test, publish     |                  |  gateway)                 |
   +-------------+-------------+                  +-------------+-------------+
                 |                                              |  POST /v1/decide
   +-------------v-------------+   bundle (pull,   +-------------v-------------+
   |  Studio API               |   later push)     |  Verdict (decision        |
   |  registry, versions,      +------------------>|  runtime)                 |
   |  validation, bundle build |                   |  in-memory evaluation     |
   +-------------+-------------+                   +-------------+-------------+
                 |                                              |
   +-------------v-------------+                   +-------------v-------------+
   |  Registry store           |                   |  Decision log             |
   |  policies, versions,      |<------------------+  (structured, async)      |
   |  audit                    |   decision logs   +---------------------------+
   +---------------------------+   (later phase)
```

| Component | Role |
|---|---|
| **Studio** | The control plane. A web UI and a management API for authoring, validating, testing, versioning and publishing policies, and later for review, fleet status and decision-log exploration. |
| **Verdict** | The data plane. A small, stateless, low-latency service that loads bundles into memory and answers decision requests. It never calls Studio on the decision path. |
| **Core** | The evaluation library shared by Studio (for validation and the test console) and Verdict. One implementation guarantees that what you test is what runs. |
| **Registry** | Storage for policies, versions, bundles and the audit log. |

The names are proposals and are cheap to change before code exists.

**Architecture principles**
- **Verdict is independent of Studio at decision time.** It starts from its last-known-good bundle (or a local bundle file) and keeps serving if Studio is unreachable.
- **Bundles are immutable and content-addressed.** Every decision is attributable to exactly one bundle hash.
- **Hot swap is atomic.** A new bundle is validated first, then swapped in one step. A bad bundle is rejected and the old one stays active.
- **Evaluation is in-memory.** No network or database call on the decision path for rule and table policies.
- **Pull first.** Verdict polls with conditional requests. Push notification is added later to shorten propagation delay, with polling kept as the fallback.
- **One evaluation core, one conformance suite.** Shared test vectors guard behaviour across components and any future SDKs.

---

## 4. Policy definition model

A policy is a declarative document (YAML or JSON) validated against a published JSON Schema. The version is assigned by Studio on publish and is immutable.

| Field | Purpose |
|---|---|
| `id`, `description`, `owner` | Identity and ownership |
| `scope` | What the policy applies to, so callers know when to ask it |
| `inputSchema` | The facts it needs (JSON Schema) |
| `outcomeType` | An enum (ALLOW/DENY/MODIFY) or a typed value |
| `body` | A rule, a rule set with a combinator, a decision table, or an evaluator leaf |
| `default` | The outcome when no rule fires, or none |
| `onIndeterminate` | `fail-closed`, `fail-open`, or `escalate` |
| `mode` | `enforce`, `shadow` (evaluate and log only) or `advisory` |

Illustrative example. The condition syntax is a placeholder until the expression language is chosen in Phase 0.

```yaml
id: agent-tool-guardrail
description: Block risky tool calls made by agents
scope: { kind: agent-action }
inputSchema: ref://schemas/agent-action
outcomeType: Decision            # ALLOW | DENY | MODIFY
combinator: deny-overrides
default: { outcome: ALLOW }
onIndeterminate: fail-closed
mode: enforce
rules:
  - id: block-external-email
    when: input.tool == "send_email" && input.recipientDomain != "example.org"
    then:
      outcome: DENY
      reason: External email is not allowed
      obligations: [{ type: log }]
```

### Output contract (identical for every purpose)

```json
{
  "status": "FIRED",
  "outcome": "DENY",
  "reason": "External email is not allowed",
  "obligations": [{ "type": "log" }],
  "trace": {
    "policy": "agent-tool-guardrail",
    "version": 7,
    "bundle": "sha256:...",
    "mode": "enforce",
    "evaluated": [{ "rule": "block-external-email", "fired": true }]
  }
}
```

`status` is `FIRED`, `NOT_APPLICABLE` or `INDETERMINATE`. `outcome` is present only when `FIRED`.

### Purposes are profiles, not different systems

| | Guardrail | Authorization | Business rule |
|---|---|---|---|
| Outcome | ALLOW / DENY / MODIFY | PERMIT / DENY | typed value (fee, tier, route) |
| Combinator | deny-overrides | deny-overrides | first-match, priority or sum |
| Default | ALLOW | DENY | a defined value |
| Indeterminate | fail-closed | fail-closed | escalate |
| Typical body | rules, classifier leaf | rules, external engine | decision table |

### Body forms

| Form | Description | Analyzable before running |
|---|---|---|
| Single rule | One condition and one outcome | Yes |
| Rule set | Several rules plus a combinator | Yes |
| Decision table | Rows of match conditions and results, with a hit policy (unique, first, priority, collect) | Yes (gaps, overlaps) |
| External code or engine | OPA/Rego, DMN, custom function | No, test and log only |
| Agent | AI evaluator | No, non-deterministic |

Governance depends on the form. Rule sets and tables get static checks. Agents start in shadow or advisory mode, and promotion to enforce is a reviewed change.

---

## 5. Requirements

Each requirement has the phase in which it is planned. Phases are described in section 7.

### 5.1 Policy model

| ID | Requirement | Phase |
|---|---|---|
| FR-1.1 | A policy is a declarative document validated against a published JSON Schema. | 1 |
| FR-1.2 | Fields: id, description, owner, scope, inputSchema, outcomeType, body, default, onIndeterminate, mode. In phase 1 only `enforce` mode exists. | 1 |
| FR-1.3 | A rule is a condition plus an outcome (fixed or computed from the input). Evaluation yields FIRED, NOT_APPLICABLE or INDETERMINATE. | 1 |
| FR-1.4 | Rule sets with combinators. Phase 1: deny-overrides and first-match. Later: permit-overrides, priority, sum, max. | 1, 2 |
| FR-1.5 | Outcomes are typed: an enum or a typed JSON value declared inline. | 1 |
| FR-1.6 | The output carries a reason and a list of obligations. | 1 |
| FR-1.7 | Conditions are deterministic. No I/O, clock or randomness. Time and other context arrive as input. | 1 |
| FR-1.8 | Decision tables with hit policies (unique, first, priority, collect). | 2 |
| FR-1.9 | Shared outcome-type registry so callers know what to expect. | 3 |
| FR-1.10 | Policy composition by reference, validated as acyclic. | 3 |
| FR-1.11 | Evaluator leaves: external engine, classifier, agent. | 4 |

### 5.2 Studio (control panel)

| ID | Requirement | Phase |
|---|---|---|
| FR-2.1 | List, search, create, edit and delete (drafts) policies. | 1 |
| FR-2.2 | Edit through a structured form and a raw YAML/JSON view, with live schema validation. | 1 |
| FR-2.3 | Define and edit the input schema and outcome type. | 1 |
| FR-2.4 | Test console: run sample inputs against a draft and show the output and trace. | 1 |
| FR-2.5 | Publish creates an immutable version and a bundle. Version history is visible. | 1 |
| FR-2.6 | Minimal local authentication, clearly marked as non-production. | 1 |
| FR-2.7 | Saved test cases with expected outputs, all run before publish. | 2 |
| FR-2.8 | Version diff and rollback. | 2 |
| FR-2.9 | Visual rule builder and decision table editor. | 2 |
| FR-2.10 | Static analysis warnings: gaps, overlaps, unreachable rules, conflicts. | 2 |
| FR-2.11 | Environments (for example dev, staging, prod) and promotion between them. | 2 |
| FR-2.12 | Fleet view: runtime instances, active bundle, last sync, health. | 2 |
| FR-2.13 | Audit log of every change: who, what, when. | 2 |
| FR-2.14 | OIDC authentication and RBAC (author, reviewer, publisher, viewer, admin). | 2 |
| FR-2.15 | Review and approval workflow before publish or promotion. | 3 |
| FR-2.16 | Decision log explorer with filters and a per-decision trace view. | 3 |
| FR-2.17 | Namespaces to separate teams or organisational units. | 3 |

### 5.3 Distribution

| ID | Requirement | Phase |
|---|---|---|
| FR-3.1 | Publishing compiles the active policies of an environment into an immutable, content-addressed bundle. | 1 |
| FR-3.2 | Verdict polls for the latest bundle with conditional requests, validates it, swaps it atomically and keeps the last-known-good bundle. | 1 |
| FR-3.3 | Bundles are signed and Verdict verifies signatures. | 2 |
| FR-3.4 | Push notification of new bundles (SSE, long-poll or webhook), with polling as fallback. | 2 |
| FR-3.5 | Verdict can start from a local bundle file (Studio down at boot, air-gapped). | 2 |
| FR-3.6 | Canary or percentage rollout and instant rollback to the previous bundle. | 3 |
| FR-3.7 | Multi-region distribution through relays or mirrors. | 5 |

### 5.4 Decision runtime (Verdict)

| ID | Requirement | Phase |
|---|---|---|
| FR-4.1 | `POST /v1/decide` takes a policy id (optional version) and an input, and returns the output contract. | 1 |
| FR-4.2 | Input is validated against `inputSchema`. Invalid input yields INDETERMINATE with a reason, never a silent allow. | 1 |
| FR-4.3 | `onIndeterminate` (fail-closed or fail-open) is applied at the policy root. | 1 |
| FR-4.4 | Evaluation is in memory, with no network or database call on the decision path for rule and table policies. | 1 |
| FR-4.5 | Health, readiness and metrics endpoints. Ready only after the first bundle is loaded. | 1 |
| FR-4.6 | Batch decide. | 2 |
| FR-4.7 | gRPC API. | 2 |
| FR-4.8 | `escalate` handling for INDETERMINATE. | 3 |
| FR-4.9 | Modes `shadow` and `advisory`: results are logged but not returned as the verdict. | 3 |
| FR-4.10 | Per-evaluator timeout and circuit breaker for external leaves. | 4 |
| FR-4.11 | Embeddable in-process library mode. | 4 |

### 5.5 Decision log and audit

| ID | Requirement | Phase |
|---|---|---|
| FR-5.1 | Every decision emits a structured record: timestamp, policy, version, bundle hash, input, output, trace, latency, caller identity. Phase 1 writes JSON lines to stdout. | 1 |
| FR-5.2 | Logging is asynchronous and never blocks a decision. A bounded buffer drops and counts overflow. | 2 |
| FR-5.3 | Per-policy field redaction or masking in logs. | 2 |
| FR-5.4 | Log shipping to a store, with retention settings. | 3 |
| FR-5.5 | Replay: re-run historical inputs against another policy version (what-if). | 3 |
| FR-5.6 | Feedback analytics: rules that fire often, conflict, or are overridden by humans, feeding reviewed changes. Changes are never applied automatically. | 5 |

### 5.6 Evaluators and integration

| ID | Requirement | Phase |
|---|---|---|
| FR-6.1 | CLI for validate, test, publish and diff, for use in CI. | 2 |
| FR-6.2 | External engine leaves: OPA/Rego and DMN. | 4 |
| FR-6.3 | Classifier leaf for content guardrails. | 4 |
| FR-6.4 | Agent leaf, shadow or advisory only. Promotion to enforce is reviewed. Deterministic leaves run first so the agent is called only when they have not already decided. | 4 |
| FR-6.5 | Adapters: Envoy ext_authz and an agent-gateway guardrail webhook. | 4 |
| FR-6.6 | SDKs for common languages. | 5 |
| FR-6.7 | GitOps: policies as code synchronised from Git. | 5 |
| FR-6.8 | Kubernetes CRD and operator. | 5 |

### 5.7 Non-functional requirements

Numeric targets are initial proposals. They are validated against a benchmark in Phase 1 and then adjusted or confirmed.

| ID | Requirement | Target |
|---|---|---|
| NFR-1 | Decision latency (rule and table policies, reference hardware) | p99 under 5 ms at the Verdict endpoint, under 1 ms for in-process evaluation |
| NFR-2 | Throughput | At least 10,000 decisions per second per instance on 2 vCPU |
| NFR-3 | Availability | Verdict does not depend on Studio at decision time. A Studio outage has no effect on decisions. |
| NFR-4 | Propagation | New bundle active on all instances within 30 s with polling, within 5 s with push |
| NFR-5 | Consistency | Bundle activation is atomic per instance. Each decision is attributable to exactly one bundle version. |
| NFR-6 | Determinism | The same input and bundle always produce the same output for deterministic policies. |
| NFR-7 | Security | Authenticated decision API. Signed bundles. Least-privilege Studio roles. Secrets never stored in policies or logs. |
| NFR-8 | Privacy | Decision logs can contain personal data, so redaction, retention and access controls are configurable. |
| NFR-9 | Observability | Latency histograms, decision counts by policy and status, bundle version and load errors as metrics. OpenTelemetry tracing. Structured logs. |
| NFR-10 | Portability | Container images. Runs on Kubernetes, including as a non-root user with an arbitrary UID. No cloud-vendor lock-in. |
| NFR-11 | Self-hosting | No external SaaS dependency and no telemetry sent out of the deployment. |
| NFR-12 | Safe failure | An invalid bundle is rejected and the previous one stays active. Unknown policy or missing bundle yields an explicit error, never an implicit allow. |

---

## 6. Decision API (sketch)

```
POST /v1/decide
{
  "policy": "agent-tool-guardrail",
  "version": 7,                     // optional, defaults to the active version
  "input": { "agent": "support-bot", "tool": "send_email", "recipientDomain": "external.com" }
}
```

The response is the output contract from section 4. The final request and response shapes are fixed in Phase 0 (spec) and covered by the conformance vectors.

---

## 7. Roadmap

Build the smallest end-to-end loop first, prove it works, then add capability. Detailed tasks are in [TODO.md](TODO.md).

| Phase | Theme | What it delivers |
|---|---|---|
| **0** | Foundations | Decisions and specs before code: implementation language, expression language, policy schema, output contract, conformance vectors, repo skeleton and CI. |
| **1** | MVP: prove the loop | Define, test, publish, decide. Minimal Studio, Verdict with hot-swapped bundles, rule and rule-set policies, decision logs, Docker Compose, a benchmark baseline. |
| **2** | Production core | Authentication and RBAC, signed bundles, environments, audit log, decision tables, static analysis, saved tests, push updates, fleet view, CLI, gRPC. |
| **3** | Governance and lifecycle | Shadow and advisory modes, review and approval, decision-log store and explorer, replay and what-if, outcome-type registry, policy composition, canary rollout, namespaces. |
| **4** | Pluggable evaluators | External engines, classifiers and agents as leaves with timeouts and circuit breakers. Gateway adapters and embeddable library. |
| **5** | Scale and ecosystem | Multi-region distribution, SDKs, GitOps, Kubernetes operator, feedback analytics. |

### Phase 1 exit criteria

Phase 1 is valid when all of these hold:
1. A policy created in the Studio UI can be tested, published, picked up by Verdict within the poll interval, and answer decision requests correctly with a trace.
2. Stopping Studio does not affect a running Verdict, which keeps answering from its last-known-good bundle. A Verdict started while Studio is down reports not-ready, because offline start from a local bundle file is planned for Phase 2 (FR-3.5).
3. Two policies for different purposes run on the same engine with no code change: a guardrail (enum outcome, deny-overrides) and a business rule (computed outcome, first-match).
4. An invalid input yields INDETERMINATE and the configured failure mode, never a silent allow.
5. A benchmark exists and has recorded a latency and throughput baseline against NFR-1 and NFR-2.
6. The conformance vectors pass on the shared core, used by both Studio and Verdict.

---

## 8. Open decisions

D1 to D7 and D10 are settled in Phase 0 and each becomes a short decision record under `docs/adr/`. D8 and D9 only matter later, so they are revisited when their phase starts (D8 is in the parking lot of [TODO.md](TODO.md), D9 belongs to Phase 3).

| # | Decision | Notes |
|---|---|---|
| D1 | Implementation language(s) for core, Verdict and Studio | Verdict needs predictable low latency and a small footprint. Studio can use a different stack if the core is reusable (library or WASM). |
| D2 | Condition and expression language | Must be deterministic, non-Turing-complete, typed and fast. CEL is the leading candidate, subject to availability in the chosen language. |
| D3 | One Rule type with Policy as a root wrapper, or separate types | Leaning to one type. A policy is a named, scoped, versioned root rule with a default. |
| D4 | INDETERMINATE semantics | Proposed: it is a state, it propagates to the parent, the combinator defines whether children errors are skipped or fail the composite, and `onIndeterminate` maps the final state at the root. |
| D5 | Storage for the Registry | PostgreSQL is proposed from the start to avoid a later migration. A repository interface keeps this swappable. |
| D6 | Bundle format and signing | Content-addressed archive, signature scheme to be chosen. |
| D7 | Nested policies | Full tree from the start, or two levels (rules inside policies) until phase 3. |
| D8 | Authoring layer per purpose | The core model stays generic, but business users may need decision tables or domain-specific views compiled down to it. |
| D9 | Outcome-type registry | Inline types in phase 1, shared registry in phase 3. Confirm the migration path early. |
| D10 | Component names | Studio and Verdict are placeholders. |

---

## 9. Proposed repository layout

Subject to D1.

```
/spec          policy JSON Schema, output contract, conformance vectors
/core          evaluation core shared by Studio and Verdict
/verdict       decision runtime
/studio-api    control-plane backend
/studio-ui     web interface
/bench         benchmark harness and baseline results
/deploy        Docker Compose, later Helm and manifests
/docs/adr      decision records
```

---

## 10. License

MIT. See [LICENSE](LICENSE).
