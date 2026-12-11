# Policy Manager

A generic, configurable policy platform. Authors build policies in a web control panel, the platform compiles them into immutable bundles, and a low-latency decision runtime applies them. The same model serves guardrails, authorization, business rules, routing and any other "input in, decision out" need.

**Status: the Phase 1 MVP is built. Studio, its web UI and Verdict run, and one command starts them with three demo policies: see the [quickstart](deploy/README.md). The first benchmark baseline is in [bench/BASELINE.md](bench/BASELINE.md). Phase 2 is built: offline start, batch decide, more combinators, decision tables, saved test cases, version diff and rollback, the audit log, log redaction, signed bundles, JWT and mTLS for the decision interfaces, OIDC sign-in with roles for Studio, environments with promotion, custom profiles in the Registry, bundle notification over SSE, the fleet view, Unix socket listeners, static analysis warnings, the visual condition builder and decision table editor, a [security review](docs/security-review.md) with its fixes, and the [`pm` command line](cli/README.md) are built. Phases 3 to 5 are built as well: governance and lifecycle, pluggable evaluators, and the ecosystem around Studio and Verdict (a bundle mirror, client SDKs, GitOps, a Kubernetes operator and feedback analytics; see [docs/ecosystem.md](docs/ecosystem.md), which also lists what was never verified).** The contracts are in [spec/](spec/README.md), the configuration reference in [docs/configuration.md](docs/configuration.md). See [TODO.md](TODO.md) for the task plan, [docs/adr](docs/adr/README.md) for decisions and [CHANGELOG.md](CHANGELOG.md) for changes.

Tests: `bash .todo/check.sh` (backlog lint, Go tests, spec validation)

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
1. A false condition is not an implicit "deny" or "allow". `NOT_APPLICABLE` means the rule had nothing to say. What happens when no rule fires is configured explicitly on every policy through its `default`: DENY for security rules (default-deny), typically ALLOW for a guardrail, a defined value or none for a business rule.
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

The short names are used in prose; published artifacts carry the `policy-manager-` prefix (ADR-014, accepted 2026-12-09, names verified free on the registries checked that day).

**Architecture principles**
- **Verdict is independent of Studio at decision time.** It starts from its last-known-good bundle (or a local bundle file) and keeps serving if Studio is unreachable.
- **Bundles are immutable and content-addressed.** Every decision is attributable to exactly one bundle hash.
- **Hot swap is atomic.** A new bundle is validated first, then swapped in one step. A bad bundle is rejected and the old one stays active.
- **Evaluation is in-memory.** No network or database call on the decision path for rule and table policies.
- **Pull first.** Verdict polls with conditional requests. Push notification is added later to shorten propagation delay, with polling kept as the fallback.
- **One evaluation core, one conformance suite.** Shared test vectors guard behaviour across components and any future SDKs.
- **Everything is configured from outside.** Components read operational settings from environment variables and config files, and no environment-specific value is built into an image. Anything that can change a decision result (defaults, failure modes, combinators, outcome types) lives in the policy and travels in its bundle, never in deployment configuration, so two instances running the same bundle always decide the same way.
- **Engines and dependencies are pluggable.** Condition engines, evaluators and every external dependency sit behind a port with a test implementation, and any implementation has to pass the shared conformance vectors before it can be selected. This is how different implementations are tested and validated against each other.
- **Interfaces are adapters, switched by configuration.** Every way of calling Verdict or Studio is a thin adapter over one transport-neutral service, and each can be turned on or off through external feature flags. Only the reference interface is on by default, and no flag can change a decision.

### Extension points

| Port | Purpose | Implementations |
|---|---|---|
| Condition engine | Compiles and evaluates conditions in a condition language | Reference engine, scripted test engine, alternative implementations |
| Evaluator leaf | General evaluator for external engines, classifiers and agents (Phase 4) | OPA, DMN, classifier, agent |
| Input validator | Validates input against `inputSchema` | JSON Schema implementation, test double |
| Bundle source | Where Verdict gets bundles | HTTP polling, local file, push (Phase 2) |
| Decision sink | Where decision records go | stdout, buffered shipper, in-memory |
| Registry repository | Where Studio stores policies | PostgreSQL, in-memory |

Two ideas keep this safe:
- **Language versus implementation.** The language is what authors write, and each policy declares it. The implementation is the software that runs that language. Only implementations that pass the language's conformance vectors can be selected, so choosing one is operational configuration and cannot change a decision.
- **Conformance is the gate.** Policy vectors and per-language vectors run against any engine, and a differential runner compares two implementations on the same inputs.

The details are in ADR-015.

### Interfaces

Several ways to call the system were evaluated before any was chosen (ADR-016): HTTP and JSON, gRPC, WebSocket, a custom socket protocol, Unix domain sockets, GraphQL, a message bus, an in-process library, an MCP tool, and the AuthZEN and Envoy ext_authz standards. The choice follows reach first, and treats the transport as a small part of the latency.

| Surface | Phase 1 | Later | Not adopted |
|---|---|---|---|
| **Decision** (Verdict) | HTTP and JSON, the reference interface; gRPC unary decide (off by default) | gRPC batch and Unix socket listeners (2), OpenID AuthZEN adapter (3), Envoy ext_authz adapter (4), in-process library (4) | WebSocket, custom TCP protocol, GraphQL, message bus on the decision path, MCP tool |
| **Operations** (Verdict) | HTTP on a separate listener: health, readiness, metrics | | |
| **Studio API** | REST and OpenAPI | CLI as a client (2) | gRPC |
| **Bundle distribution** | HTTP pull | SSE change notification (2) | WebSocket, webhook |

Each interface, optional endpoint and adapter has an on/off flag in the external configuration, along with its own options (listen address, TLS, limits, authentication). A disabled interface is not bound, an unknown or unavailable one stops startup with a clear message, and no flag changes a decision (FR-8.1 to FR-8.14).

---

## 4. Policy definition model

A policy is a declarative document (YAML or JSON) validated against a published JSON Schema. The version is assigned by Studio on publish and is immutable.

| Field | Purpose |
|---|---|
| `id`, `description`, `owner` | Identity and ownership |
| `scope` | What the policy applies to, so callers know when to ask it |
| `inputSchema` | The facts it needs (JSON Schema) |
| `outcomeType` | `{ kind: enum, values, closed?, open? }` for a decision enum such as ALLOW/DENY/MODIFY, or `{ kind: value, schema }` for a typed value |
| `language` | The condition language and version, for example `cel@1`. Pre-filled by profiles. Verdict refuses a bundle that needs a language it does not support |
| `body` | A rule, a rule set with a combinator, a decision table, or an evaluator leaf (Phase 1: flat — one level of combinator over leaves, ADR-013) |
| `default` | Required and explicit. The outcome when no rule fires, or `none` to return NOT_APPLICABLE. Configurable per policy, for example DENY for security rules |
| `onIndeterminate` | `{ outcome: <value> }`, `error`, or `escalate`. For decision-enum outcome types, `fail-closed` and `fail-open` are aliases |
| `mode` | `enforce`, `shadow` (evaluate and log only) or `advisory` (answer, not binding) |

The schema is [spec/policy.schema.json](spec/policy.schema.json) and the semantics are in [spec/policy.md](spec/policy.md). The two examples below are shortened from [spec/examples/valid](spec/examples/valid), which CI validates.

```yaml
id: agent-tool-guardrail
description: Block risky tool calls made by agents
scope: { kind: agent-action }
inputSchema:
  type: object
  required: [tool]
  properties:
    tool: { type: string }
    recipientDomain: { type: string }
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY, MODIFY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: deny-overrides
  rules:
    - id: block-external-email
      when: input.tool == "send_email" && input.recipientDomain != "example.org"
      then:
        outcome: DENY
        reason: External email is not allowed
        obligations: [{ type: log }]
default: { outcome: ALLOW }
onIndeterminate: fail-closed     # alias for { outcome: DENY }, the closed value
mode: enforce
```

A security policy uses the same model with a different default. Nothing is allowed unless a rule says so:

```yaml
id: records-access
description: Who may read a record
scope: { kind: data-access }
inputSchema:
  type: object
  required: [action, user, resource]
  properties:
    action: { type: string }
    user: { type: string }
    resource: { type: object, required: [owner], properties: { owner: { type: string } } }
language: cel@1
outcomeType: { kind: enum, values: [ALLOW, DENY], closed: DENY, open: ALLOW }
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - id: owner-can-read
      when: input.action == "read" && input.user == input.resource.owner
      then: { outcome: ALLOW }
default: { outcome: DENY, reason: No rule allows this access }
onIndeterminate: fail-closed
mode: enforce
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
    "defaultApplied": false,
    "onIndeterminateApplied": false,
    "evaluated": [{ "rule": "block-external-email", "status": "FIRED" }]
  }
}
```

`status` is `FIRED`, `NOT_APPLICABLE` or `INDETERMINATE`. `outcome` is present only when `FIRED`. `trace.defaultApplied` is true when no rule fired and the policy's `default` produced the result, so an audit can tell a rule that denied from a default that denied. `trace.onIndeterminateApplied` says the same for a result produced by `onIndeterminate`, and `trace.indeterminate` then names the cause. Each entry of `trace.evaluated` carries the status of one rule. The schema is [spec/output.schema.json](spec/output.schema.json).

### Purposes are profiles, not different systems

| | Guardrail | Authorization | Business rule |
|---|---|---|---|
| Outcome | ALLOW / DENY / MODIFY | PERMIT / DENY | typed value (fee, tier, route) |
| Combinator | deny-overrides | deny-overrides | first-match, priority or sum |
| Default | ALLOW | DENY | a defined value |
| Indeterminate | `{ outcome: DENY }` | `{ outcome: DENY }` | escalate |
| Typical body | rules, classifier leaf | rules, external engine | decision table |

Profiles are presets stored as configuration data, not code (FR-7.7). They pre-fill a new policy, including its default, and the policy then carries those values explicitly. A profile is never inherited at runtime, so what a policy does is always visible in the policy itself.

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
| FR-1.2 | Fields: id, description, owner, scope, inputSchema, outcomeType, language, body, default, onIndeterminate, mode. In phase 1 only `enforce` mode exists. | 1 |
| FR-1.3 | A rule is a condition plus an outcome (fixed or computed from the input). Evaluation yields FIRED, NOT_APPLICABLE or INDETERMINATE. | 1 |
| FR-1.4 | Rule sets with combinators. Phase 1: deny-overrides and first-match. Phase 2: permit-overrides, priority, sum, max ([spec/policy.md](spec/policy.md)). | 1, 2 |
| FR-1.5 | Outcomes are typed: an enum or a typed JSON value declared inline. | 1 |
| FR-1.6 | The output carries a reason and a list of obligations. | 1 |
| FR-1.7 | Conditions are deterministic. No I/O, clock or randomness. Time and other context arrive as input. | 1 |
| FR-1.8 | Decision tables with hit policies (unique, first, priority, collect). More than one matching row under `unique` is `INDETERMINATE`, never a silent pick ([spec/policy.md](spec/policy.md)). | 2 |
| FR-1.9 | Shared outcome-type registry so callers know what to expect. A policy names a shared type; a published version carries the definition it was published with (ADR-028). | 3 |
| FR-1.10 | Policy composition by reference, validated as acyclic. A rule set can ask another policy and says whether it takes the result of its rules or its answer (ADR-028). | 3 |
| FR-1.11 | Evaluator leaves: external engine, classifier, agent. A rule set can ask an evaluator the runtime knows by name; the trace says which one answered, and a runtime without it refuses the bundle (ADR-030). | 4 |
| FR-1.12 | The default is a required, explicit field: an outcome, or `none` to return NOT_APPLICABLE. A false condition never implies allow or deny. Security policies set DENY. The output records whether the default was applied. | 1 |

### 5.2 Studio (control panel)

| ID | Requirement | Phase |
|---|---|---|
| FR-2.1 | List, search, create, edit and delete (drafts) policies. | 1 |
| FR-2.2 | Edit through a structured form and a raw YAML/JSON view, with live schema validation. | 1 |
| FR-2.3 | Define and edit the input schema and outcome type. | 1 |
| FR-2.4 | Test console: run sample inputs against a draft and show the output and trace. | 1 |
| FR-2.5 | Publish creates an immutable version and a bundle. Version history is visible. | 1 |
| FR-2.6 | Minimal local authentication, clearly marked as non-production. | 1 |
| FR-2.7 | Saved test cases with expected outputs, all run before publish. A draft that fails one is not published. | 2 |
| FR-2.8 | Version diff and rollback. A rollback is a new version with the content of an earlier one, published through the same checks. | 2 |
| FR-2.9 | Visual rule builder and decision table editor. Conditions that compare a field with a value are built from controls; anything else stays an expression. | 2 |
| FR-2.10 | Static analysis warnings: gaps, overlaps, unreachable rules, conflicts (codes and limits in [spec/policy.md](spec/policy.md)). | 2 |
| FR-2.11 | Environments (for example dev, staging, prod) and promotion between them ([ADR-020](docs/adr/020-environments-and-promotion.md)). | 2 |
| FR-2.12 | Fleet view: runtime instances, active bundle, last sync, health ([ADR-021](docs/adr/021-fleet-view-and-bundle-notification.md)). | 2 |
| FR-2.13 | Audit log of every change: who, what, when. Entries are written with the change and cannot be edited or removed. | 2 |
| FR-2.14 | OIDC authentication and RBAC (author, reviewer, publisher, viewer, admin). What each role may do is the table in `spec/roles.yaml` ([ADR-019](docs/adr/019-authentication-and-roles.md)). | 2 |
| FR-2.15 | Review and approval workflow before publish or promotion. | 3 |
| FR-2.16 | Decision log explorer with filters and a per-decision trace view. | 3 |
| FR-2.17 | Namespaces to separate teams or organisational units. | 3 |

### 5.3 Distribution

| ID | Requirement | Phase |
|---|---|---|
| FR-3.1 | Publishing compiles the active policies of an environment into an immutable, content-addressed bundle. | 1 |
| FR-3.2 | Verdict polls for the latest bundle with conditional requests, validates it, swaps it atomically and keeps the last-known-good bundle. | 1 |
| FR-3.3 | Bundles are signed and Verdict verifies signatures. An unsigned or wrongly signed bundle is rejected and the active bundle stays ([ADR-018](docs/adr/018-bundle-signing.md)). | 2 |
| FR-3.4 | Notification of new bundles over SSE (FR-8.13), with polling as fallback. | 2 |
| FR-3.5 | Verdict can start from a local bundle file (Studio down at boot, air-gapped). | 2 |
| FR-3.6 | Canary or percentage rollout and instant rollback to the previous bundle: a change first reaches a share of an environment's runtimes, the share is raised in one step, and a rollback gives every runtime the versions from before ([ADR-027](docs/adr/027-gradual-rollout-and-environment-rollback.md)). | 3 |
| FR-3.7 | Multi-region distribution through relays or mirrors. The `mirror` component serves Studio's bundle endpoint to the runtimes of a region, passes rollouts, notifications, fleet reports and decision records through, and serves the bundles it kept while Studio cannot be reached ([docs/mirror.md](docs/mirror.md), ADR-036). | 5 |

### 5.4 Decision runtime (Verdict)

| ID | Requirement | Phase |
|---|---|---|
| FR-4.1 | `POST /v1/decide` takes a policy id (optional version) and an input, and returns the output contract. | 1 |
| FR-4.2 | Input is validated against `inputSchema`. Invalid input yields INDETERMINATE with a reason, never a silent allow. | 1 |
| FR-4.3 | `onIndeterminate` is applied at the policy root: `{ outcome }` or `error` in Phase 1, `escalate` in Phase 3 (FR-4.8). For decision-enum outcome types, `fail-closed` and `fail-open` are accepted aliases against the declared closed/open values; they are not valid for typed values. Intermediate `INDETERMINATE` children follow the combinator's rules (ADR-011). | 1, 3 |
| FR-4.4 | Evaluation is in memory, with no network or database call on the decision path for rule and table policies. | 1 |
| FR-4.5 | Health, readiness and metrics endpoints. Ready only after the first bundle is loaded. | 1 |
| FR-4.6 | Batch decide. | 2 |
| FR-4.7 | gRPC decision interface, specified in FR-8.11. | 1 |
| FR-4.8 | `escalate` handling for INDETERMINATE: `onIndeterminate: escalate` answers with the status `ESCALATE` and no outcome (ADR-028). | 3 |
| FR-4.9 | Modes `shadow` and `advisory`. A shadow result is logged and never returned; the version that enforces keeps answering. An advisory result is returned and marked as not binding (ADR-023). | 3 |
| FR-4.10 | Per-evaluator timeout and circuit breaker for external leaves. Both are part of the policy; a leaf that does not answer is INDETERMINATE (ADR-030). | 4 |
| FR-4.11 | Embeddable in-process library mode. Package `embedded`: a Go program loads a bundle, with the checks Verdict makes, and decides with function calls ([docs/embedding.md](docs/embedding.md), ADR-035). | 4 |

### 5.5 Decision log and audit

| ID | Requirement | Phase |
|---|---|---|
| FR-5.1 | Every decision emits a structured record: an id, timestamp, policy, version, bundle hash, input, output, trace, latency, caller identity. Phase 1 writes JSON lines to stdout. | 1 |
| FR-5.2 | Logging is asynchronous and never blocks a decision. A bounded buffer drops and counts overflow. | 2 |
| FR-5.3 | Per-policy field redaction or masking in logs: `log.redact` in the policy ([spec/policy.md](spec/policy.md)). | 2 |
| FR-5.4 | Log shipping to a store, with retention settings. | 3 |
| FR-5.5 | Replay: re-run historical inputs against another policy version (what-if). | 3 |
| FR-5.6 | Feedback analytics: rules that fire often, conflict, or are overridden by humans, feeding reviewed changes. Changes are never applied automatically. Studio reports, from the stored decisions of a policy, how often each rule decided and which never did, where shadow versions disagreed and which decisions a person overrode; an override is a note recorded on a stored decision ([docs/analytics.md](docs/analytics.md), ADR-040). | 5 |

### 5.6 Evaluators and integration

| ID | Requirement | Phase |
|---|---|---|
| FR-6.1 | CLI for validate, test, publish and diff, for use in CI ([cli/README.md](cli/README.md)). | 2 |
| FR-6.2 | External engine leaves: OPA/Rego and DMN. Reached over HTTP from the runtime's evaluators file: an OPA server through its Data API, a DMN decision service through the Camunda 7 REST call, and any service that speaks the evaluator protocol ([spec/evaluator-protocol.md](spec/evaluator-protocol.md), ADR-031). | 4 |
| FR-6.3 | Classifier leaf for content guardrails. A classifier leaf sends one text of the input, gets a score per label, and the thresholds in the policy decide; the scores are in the trace (ADR-032). | 4 |
| FR-6.4 | Agent leaf, shadow or advisory only. Promotion to enforce is reviewed. Deterministic leaves run first so the agent is called only when they have not already decided. An agent leaf is last in a first-match rule set; a version enforces only with the record of the review that approved it, which Studio requires for such a publish even where review is otherwise off (ADR-033). | 4 |
| FR-6.5 | Adapters: Envoy ext_authz and an agent-gateway guardrail webhook. Each is a mapping on the decision service behind its own flag; an advisory policy never blocks through an adapter ([spec/ext-authz.md](spec/ext-authz.md), [spec/guardrail-webhook.md](spec/guardrail-webhook.md), ADR-034). | 4 |
| FR-6.6 | SDKs for common languages. Thin clients of the HTTP decision interface for Go, Python, TypeScript and Java, with one rule (only a decision is a decision) and one harness that runs the conformance vectors through each ([sdk/README.md](sdk/README.md), ADR-037). | 5 |
| FR-6.7 | GitOps: policies as code synchronised from Git. `pm sync DIRECTORY` validates and tests every policy file of a checkout, shows what differs from Studio, and publishes what differs through Studio's API, with the commit as the note; run again, it changes nothing ([docs/gitops.md](docs/gitops.md), ADR-038). | 5 |
| FR-6.8 | Kubernetes CRD and operator. A `Policy` custom resource and an operator that asks Studio to publish what each object says, through Studio's API and gates, and writes the result to the object's status ([docs/kubernetes.md](docs/kubernetes.md), ADR-039). | 5 |
| FR-6.9 | Condition engines implement a documented engine interface: compile once, evaluate thread-safely and without side effects, return errors as values, report capabilities. | 1 |
| FR-6.10 | Conformance gate: an implementation is registered for a language version only if it passes that language's conformance vectors (policy vectors and language vectors). | 1 |
| FR-6.11 | A policy declares its condition language and version. Verdict refuses a bundle that needs an unsupported language, keeps the bundle it has, and reports the reason. | 1 |
| FR-6.12 | Which implementation of a language runs is operational configuration and never changes a decision. | 1 |
| FR-6.13 | Every external dependency (input validator, bundle source, decision sink, Registry repository, evaluator) sits behind a port that has an in-memory or test implementation. | 1 |
| FR-6.14 | A differential runner executes the same policies and inputs through two implementations and reports any difference in output or trace. | 1 |
| FR-6.15 | A scripted test engine returns preset results for named conditions, so combinators, defaults and INDETERMINATE can be tested without a real language. | 1 |

### 5.7 Configuration

The whole solution is externally configurable. Operational settings come from outside the artifact. Settings that change what a decision means stay inside the policy, so they are versioned, reviewed and traced.

| ID | Requirement | Phase |
|---|---|---|
| FR-7.1 | Every component is configured only through externalized configuration: environment variables and config files, with a documented precedence (defaults, then file, then environment, then command-line flags). No environment-specific value is built into an image or hard-coded. | 1 |
| FR-7.2 | Configuration is validated against a schema at startup. Invalid or missing required configuration stops the process with a clear message. | 1 |
| FR-7.3 | A configuration reference lists every option with its type, default and whether it is a secret. | 1 |
| FR-7.4 | Secrets come from environment variables, mounted files or a secret store. They never appear in policies, bundles or logs. | 1 |
| FR-7.5 | Settings that can change a decision result (defaults, failure modes, combinators, outcome types) live in the policy and travel in the bundle. They are never read from deployment configuration. | 1 |
| FR-7.6 | The effective configuration, with secrets masked, is logged at startup. | 1 |
| FR-7.7 | Purpose profiles (guardrail, authorization, business rule) are configuration data, not code. Built-in profiles ship as files and pre-fill new policies, including the default. Custom profiles can be added without a code change. | 1 (built-in), 2 (custom) |
| FR-7.8 | Namespace constraints are configurable and enforced at publish, for example "the security namespace requires default DENY and `onIndeterminate: { outcome: DENY }`". | 3 |
| FR-7.9 | Selected operational settings, such as log level, can change without a restart. The log level of Verdict and Studio follows the configuration on SIGHUP and when the config file changes; every other setting keeps its value until a restart, and a reload logs each one that differs. | 3 |

### 5.8 Interfaces

Every interface is an adapter over one transport-neutral service, and each one can be switched on or off by external configuration (ADR-016). Flags control availability only, never what a decision means.

| ID | Requirement | Phase |
|---|---|---|
| FR-8.1 | Each interface of Verdict and Studio is a thin adapter over one transport-neutral service. Adapters hold no decision logic, so every interface returns the same output contract for the same request and bundle. | 1 |
| FR-8.2 | The HTTP and JSON decision interface is the reference interface. Its contract is an OpenAPI file and the output schema in `/spec`. One error model is mapped to each transport. A returned decision, including `NOT_APPLICABLE` and `INDETERMINATE`, is a success and never an error. | 1 |
| FR-8.3 | Every interface, optional endpoint and adapter is enabled, disabled and tuned through external configuration (interface feature flags). A disabled interface is not bound: no port open and no route. Only the reference HTTP interface and the operations interface are on by default. Flags are read at startup, and runtime changes belong to FR-7.9. | 1 |
| FR-8.4 | Startup fails with a clear message when a flag is unknown, when an enabled interface is not available in the build, or when no decision interface is enabled. Nothing is silently ignored. | 1 |
| FR-8.5 | Each interface has its own options: listen address, TLS, request size limit, timeouts and authentication mode. | 1 |
| FR-8.6 | Authentication modes per interface: `none` and a static API key in Phase 1, mTLS and JWT in Phase 2. The mode `none` on a non-loopback address needs an explicit acknowledgment option, and the effective-configuration log warns about it. | 1 (none, API key), 2 (mTLS, JWT) |
| FR-8.7 | Health, readiness and metrics (FR-4.5) are served by a separate operations interface, with its own listener and switch. | 1 |
| FR-8.8 | Interface flags and options change availability, binding, limits and authentication only. The conformance vectors run end to end through every enabled interface, and an interface that fails them is not released. | 1 |
| FR-8.9 | Metrics and decision-log records carry the interface that served the request. | 1 |
| FR-8.10 | The Studio API is REST and JSON with OpenAPI. The API, the UI and the bundle endpoint have separate switches, so Studio can run headless or serve only bundles. | 1 |
| FR-8.11 | gRPC decision interface with the same contract, with the input as a dynamic structure. Unary decide in Phase 1 and batch in Phase 2 (FR-4.6). Off by default. Benchmarked against the reference interface. | 1, 2 |
| FR-8.12 | Unix domain socket listener for HTTP and gRPC, for sidecar deployments. | 2 |
| FR-8.13 | Bundle-change notification over SSE that carries only the new bundle hash. Verdict still pulls the bundle, and polling stays the fallback. Switchable on both sides. | 2 |
| FR-8.14 | Standards adapters, each behind its own flag and off by default: OpenID AuthZEN 1.0 access evaluation (Phase 3; the mapping and what it loses are in [spec/authzen.md](spec/authzen.md), ADR-029) and Envoy ext_authz (Phase 4; [spec/ext-authz.md](spec/ext-authz.md), ADR-034). | 3, 4 |

### 5.9 Non-functional requirements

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
| NFR-13 | Configurability | All operational behaviour is controlled by external configuration without a rebuild. Two instances with different operational settings, running the same bundle, produce identical decisions. |
| NFR-14 | Plug-in boundary cost | The cost of the engine interface and of converting input is measured and reported per engine, separately from evaluation. The interface must not be the dominant cost of a decision. |
| NFR-15 | Interface overhead | The cost of each interface adapter (transport, framing, serialization) is measured per interface and reported separately from evaluation. NFR-1 holds on the reference interface, and a new interface is benchmarked against it before release. |

### 5.10 Performance targets

These figures refine NFR-1, NFR-2, NFR-14 and NFR-15. They are hypotheses to validate with the Phase 1 benchmark (FEAT-004.7), not measured facts. The benchmark records its hardware and settings in `bench/BASELINE.md`, and any target that the baseline shows to be wrong is adjusted here.

**Scope.** The targets apply to rule and table policies that use static conditions. A decision that includes an AI agent leaf (ADR-004) is far slower by nature, so it follows a separate path with its own targets, set when that evaluator is built.

| Level | Metric | Target |
|---|---|---|
| In-process evaluation (one decision, one core) | p50 latency | under 0.2 ms |
| | p99 latency | under 1 ms |
| | Throughput | 5,000 to 20,000 decisions per second per core, depending on policy size |
| Verdict endpoint (reference interface, includes serialization and the network hop) | Added latency | p99 under 5 ms, p99.9 under 10 ms |
| | Throughput | 10,000 requests per second per instance as the starting point, then scale out by adding instances |
| Reliability under load | Error rate | under 0.01 % of requests |
| | Bundle reload | New bundle activates without dropping or failing in-flight requests (NFR-5) |

**How to measure.**
- Use the benchmark in `/bench`, on named reference hardware, with policies of 10, 100 and 1,000 rules and every registered engine.
- Report latency percentiles from a histogram, never averages, and run long enough to include garbage collection and bundle reloads.
- Report the interface cost and the input-conversion cost separately from evaluation (NFR-14, NFR-15).

**Baseline (2026-12-11).** The first run is recorded in [bench/BASELINE.md](bench/BASELINE.md). Policies of 10 and 100 rules meet every target, both interfaces meet the added-latency targets at every size, and no request failed during bundle reloads. A 1,000-rule policy evaluated to its last rule misses the in-process targets (p50 2.51 ms) and the throughput targets. The profile puts the cost in expression evaluation, not in the runtime, so the trigger below is not met. Evaluating every rule of a 1,000-rule policy cannot reach 0.2 ms in any implementation measured, so the targets for large policies need either the rule indexing of Phase 5 or a figure stated per rule evaluated. The targets in the table are left as proposed until the owner decides.

**Trigger to revisit the Verdict implementation language** (recorded in ADR-017, decision D13). If the chosen language misses the p99 targets above after profiling, the decision in ADR-008 is revisited. Profile first, because the bottleneck may be serialization, policy lookup or logging, which a different language does not fix. A second Verdict runtime, for example in Rust, is considered only if the profile points at the runtime itself, or if a capability required on the decision path cannot be provided inside the existing runtime. It must keep the same policy contract, input and decision shape, and engine interface (ADR-015), so that a second runtime is an added implementation and not a second product.

---

## 6. Decision API

```
POST /v1/decide
{
  "policy": "agent-tool-guardrail",
  "version": 7,                     // optional, defaults to the active version
  "input": { "agent": "support-bot", "tool": "send_email", "recipientDomain": "external.com" }
}
```

The response is the output contract from section 4. The request and response shapes are fixed in [spec/decision-api.openapi.yaml](spec/decision-api.openapi.yaml), the errors in [spec/error-model.yaml](spec/error-model.yaml), and both are covered by the conformance vectors in [spec/conformance](spec/conformance/README.md).

The same contract is offered through other interfaces as they are added (gRPC, Unix socket listeners, standards adapters), as described in the Interfaces section of section 3 and in FR-8.1 to FR-8.14. A decision of any status is a successful response on every interface. Errors are for requests that cannot be answered, such as an unknown policy.

---

## 7. Roadmap

Build the smallest end-to-end loop first, prove it works, then add capability. Detailed tasks are in [TODO.md](TODO.md).

| Phase | Theme | What it delivers |
|---|---|---|
| **0** | Foundations | Decisions and specs before code: implementation language, expression language, policy schema, output contract, conformance vectors, repo skeleton and CI. |
| **1** | MVP: prove the loop | Define, test, publish, decide. Minimal Studio, Verdict with hot-swapped bundles, rule and rule-set policies with explicit configurable defaults, externalized configuration, pluggable engines behind a conformance gate, an HTTP decision interface, a gRPC decision interface (off by default) and a separate operations interface switched by feature flags, decision logs, Docker Compose, a benchmark baseline. |
| **2** | Production core | Authentication and RBAC, signed bundles, environments, audit log, decision tables, static analysis, saved tests, push updates, fleet view, CLI, gRPC batch and Unix socket interfaces. |
| **3** | Governance and lifecycle | Shadow and advisory modes, review and approval, decision-log store and explorer, replay and what-if, outcome-type registry, policy composition, canary rollout, namespaces, AuthZEN adapter. |
| **4** | Pluggable evaluators | External engines, classifiers and agents as leaves with timeouts and circuit breakers. Gateway adapters and embeddable library. |
| **5** | Scale and ecosystem | Multi-region distribution, SDKs, GitOps, Kubernetes operator, feedback analytics. |

### Phase 1 exit criteria

Phase 1 is valid when all of these hold:
1. A policy created in the Studio UI can be tested, published, picked up by Verdict within the poll interval, and answer decision requests correctly with a trace.
2. Stopping Studio does not affect a running Verdict, which keeps answering from its last-known-good bundle. A Verdict started while Studio is down reports not-ready, because offline start from a local bundle file is planned for Phase 2 (FR-3.5).
3. Three policies for different purposes run on the same engine with no code change: a guardrail (enum outcome, deny-overrides, default ALLOW), a business rule (computed outcome, first-match) and a security rule whose default is DENY, which denies when no rule matches and says so in the trace.
4. An invalid input yields INDETERMINATE and the configured failure mode, never a silent allow.
5. A benchmark exists and has recorded a latency and throughput baseline against NFR-1 and NFR-2.
6. The conformance vectors pass on the shared core, used by both Studio and Verdict.
7. Studio and Verdict run entirely from environment variables and config files. An invalid configuration stops startup with a clear message. Two Verdict instances with different operational settings give identical decisions for the same bundle.
8. The same policy vectors pass on the reference engine and on the scripted engine through the engine interface. The differential runner reports differences for a deliberately broken engine. Studio and Verdict unit tests run with in-memory implementations of every port.
9. Verdict starts with only the HTTP decision interface and the operations interface enabled by default. A configuration that names an unknown flag, enables an interface the build does not have, or disables every decision interface stops startup with a clear message. A disabled interface has no open port. The conformance vectors pass end to end through HTTP and through gRPC when it is enabled, and two Verdict instances with different interface settings give identical decisions.

---

## 8. Open decisions

D1 to D7 and D10 to D12 are settled and their records in [docs/adr](docs/adr/README.md) are accepted. D13 has been reviewed and remains proposed until the owner accepts it. D8 and D9 only matter later, so they are revisited when their phase starts.

| # | Decision | Notes |
|---|---|---|
| D1 | Implementation language(s) for core, Verdict and Studio | Accepted 2026-12-09: Go for Core, Verdict and Studio API; TypeScript with a component framework for Studio UI ([ADR-008](docs/adr/008-language-and-stack.md), on the [expression-language spike](bench/language-spike.md) and ADR-009). Java is the recorded fallback. |
| D2 | Condition and expression language | Accepted 2026-12-09: CEL (`cel@1`), spiked in [bench/language-spike.md](bench/language-spike.md). Availability confirmed for Go by ADR-008. |
| D3 | One Rule type with Policy as a root wrapper, or separate types | Accepted 2026-12-09: one `Rule` type (`Input -> Output`); a policy is a named, scoped, versioned root rule plus metadata (schemas, `default`, failure mode, mode) ([ADR-010](docs/adr/010-rule-and-policy-typing.md)). Nesting depth is ADR-013. |
| D4 | INDETERMINATE semantics | Accepted 2026-12-09: it is a state; each combinator defines how `INDETERMINATE` children combine (propagation is the safe default; deny-overrides and first-match tables in [ADR-011](docs/adr/011-indeterminate-semantics.md)); `onIndeterminate` (`{ outcome }`, `error`, `escalate`, with `fail-closed`/`fail-open` aliases for decision enums only) maps the final state at the root. |
| D5 | Storage for the Registry | Accepted 2026-12-09: PostgreSQL from the start (append-only versions, audit table), behind a repository interface ([ADR-012](docs/adr/012-storage-and-bundle-format.md)). |
| D6 | Bundle format and signing | Accepted 2026-12-09: deterministic archive (`manifest.json` + `policies/<id>@<version>.json`, SHA-256 identified), OCI wrapper later; signing deferred to Phase 2, scheme chosen then ([ADR-012](docs/adr/012-storage-and-bundle-format.md)). |
| D7 | Nested policies | Accepted 2026-12-09: two levels in Phase 1 (one level of combinator over leaf rules; node schema admits deeper trees additively), composition by reference from Phase 3 ([ADR-013](docs/adr/013-nesting-depth.md)). |
| D8 | Authoring layer per purpose | The core model stays generic, but business users may need decision tables or domain-specific views compiled down to it. |
| D9 | Outcome-type registry | Inline types in phase 1, shared registry in phase 3. Proposed 2026-12-11 with D24 ([ADR-028](docs/adr/028-shared-outcome-types-references-and-escalate.md)): a policy names a shared type and may keep an inline one, so nothing has to migrate. |
| D10 | Component names | Accepted 2026-12-09: Studio, Verdict, Core and Registry in prose; `policy-manager-` prefix on every published artifact, names checked free on the probed registries 2026-12-09, re-check before first publish ([ADR-014](docs/adr/014-component-names.md)). |
| D11 | Engine and port abstraction | Accepted 2026-12-09: two plug points (condition engine, evaluator leaf) in one registry; language declared in the policy, implementation chosen operationally behind a two-layer conformance gate; differential runner; ports with test implementations ([ADR-015](docs/adr/015-pluggable-engines-and-ports.md)). |
| D12 | Interfaces and interface feature flags | Accepted 2026-12-09 and amended: HTTP/JSON reference and optional gRPC unary in Phase 1, gRPC batch and Unix sockets Phase 2, AuthZEN Phase 3, Envoy ext_authz Phase 4, SSE notification Phase 2; externally configured flags and minimal defaults ([ADR-016](docs/adr/016-decision-interfaces-and-feature-flags.md)). |
| D13 | Runtime flavors and performance budget | Proposed, reviewed 2026-12-11 and awaiting the owner's acceptance: one Verdict runtime; Cedar as an evaluator leaf served by cedar-go inside it (Phase 4), for authorization-shaped policies; a second runtime only if the profile of a missed p99 target points at the runtime itself, or a decision-path capability cannot be met inside it. Neither holds as of the first baseline ([ADR-017](docs/adr/017-runtime-flavors-and-performance-budget.md)). |
| D14 | Bundle signing | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: a detached Ed25519 signature over the bundle hash, sent beside the bundle; Studio signs when it serves, Verdict verifies against the public keys it is configured to trust; no rollback protection yet ([ADR-018](docs/adr/018-bundle-signing.md)). |
| D15 | Authentication modes and Studio roles | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: JWT and mTLS on the decision interfaces; OIDC tokens for Studio with roles read from a claim and enforced from `spec/roles.yaml`; the UI signs in with the authorization code flow and PKCE, Studio redeeming the code. |
| D16 | Environments and promotion | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: an ordered list of environments in Studio's configuration; a publish makes a version active in the first one, a promotion moves a published version to a later one in order; one bundle per environment, and a Verdict accepts only the bundle of its own. |
| D17 | Fleet view and bundle notification | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: Verdict describes itself in the bundle request it already sends and Studio shows the fleet from that; the SSE notification is a hint that triggers the ordinary pull, with polling always on; Unix sockets are a form of listen address ([ADR-021](docs/adr/021-fleet-view-and-bundle-notification.md)). |
| D18 | Rollback protection for bundles | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: every bundle carries a signed sequence per environment, and a Verdict that verifies signatures refuses a bundle that is not newer than its active one ([ADR-022](docs/adr/022-bundle-sequence-and-rollback-protection.md)). |
| D19 | Shadow and advisory modes | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: the mode belongs to the version; a shadow version is evaluated and logged next to the version that keeps answering, and an advisory version answers with its result marked as not binding ([ADR-023](docs/adr/023-shadow-and-advisory-modes.md)). |
| D20 | Namespaces and their constraints | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: a policy names a namespace in a field fixed at creation, namespaces and what they require are declared in a file and checked with every validation, and a role can be limited to one namespace as `role@namespace` ([ADR-024](docs/adr/024-namespaces-and-namespace-constraints.md)). |
| D21 | Review and approval | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: where review is required, a publish or a promotion is a request that the approval of a second person carries out; the approver is neither the one who asked nor an author of the draft ([ADR-025](docs/adr/025-review-and-approval.md)). |
| D22 | Decision store and explorer | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: Verdict ships decision records in batches to Studio, off the decision path and best effort; Studio keeps them in the Registry store for a retention and shows them with filters and the trace of each ([ADR-026](docs/adr/026-decision-store-and-explorer.md)). |
| D23 | Gradual rollout and rollback | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: in environments listed in `studio.distribution.rollout.initialShare` a change first reaches a share of the runtimes, chosen by instance id; the share is raised in one step, and an environment is rolled back in one step to the versions from before, in a new bundle every runtime accepts ([ADR-027](docs/adr/027-gradual-rollout-and-environment-rollback.md)). |
| D24 | Shared outcome types, references and escalate | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: outcome types are registered in Studio and pinned into a version at publish; a rule set can ask another policy, with a required choice between the result of its rules and its answer, resolved to the answering version in the same bundle and refused when cyclic; `onIndeterminate: escalate` answers with the new status `ESCALATE` ([ADR-028](docs/adr/028-shared-outcome-types-references-and-escalate.md)). |
| D25 | AuthZEN adapter | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: with its flag on, Verdict answers AuthZEN access evaluation requests with the policy the configuration maps them to; the decision is true for the open decision of the policy's outcome type or the value true, and false for everything else ([ADR-029](docs/adr/029-authzen-adapter.md)). |
| D26 | Evaluator leaves | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: a leaf is a child of a rule set that names an evaluator, its type and a required timeout; failure, timeout and an open circuit are INDETERMINATE; the timeout and the circuit breaker are part of the policy, where the evaluator runs is configuration ([ADR-030](docs/adr/030-evaluator-leaves.md)). |
| D27 | Evaluators over HTTP | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: evaluators are not built in but reached over HTTP; an evaluators file per runtime says where each is; OPA and DMN are mappings on their own REST APIs, and the leaf's params name the document or decision ([ADR-031](docs/adr/031-evaluators-over-http.md)). |
| D28 | Classifier leaves | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: the classifier returns scores and the policy's thresholds decide; only the text is sent; a missing score is a failure; the trace node carries the scores ([ADR-032](docs/adr/032-classifier-leaves.md)). |
| D29 | Agent leaves | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: an agent leaf comes after everything deterministic in a first-match rule set; a policy with one enforces only in a version that carries the record of a review by a second person, and each such version is reviewed again ([ADR-033](docs/adr/033-agent-leaves-and-reviewed-enforcement.md)). |
| D30 | ext_authz and guardrail adapters | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: with its flag on, Verdict is an Envoy external authorization service on the gRPC listener and answers a guardrail webhook on the HTTP listener; through every adapter an advisory policy answers yes and its word is passed along as advice, which changes the AuthZEN adapter ([ADR-034](docs/adr/034-ext-authz-and-guardrail-adapters.md)). |
| D31 | In-process library | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: package `embedded` is the decision service with Verdict's bundle checks and nothing in the background; bundle sync, the decision log and metrics belong to the host program ([ADR-035](docs/adr/035-in-process-library.md)). |
| D32 | Bundle mirror | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: a relay that asks Studio for every bundle request while it can, so that rollouts and the fleet view work through it, and answers from what it kept while it cannot; it holds no signing key ([ADR-036](docs/adr/036-bundle-mirror.md)). |
| D33 | Client SDKs | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: hand-written thin HTTP clients without dependencies, in which a failure is always an error and never a decision, all tested by one harness against a running Verdict ([ADR-037](docs/adr/037-client-sdks.md)). |
| D34 | GitOps | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: Git is brought into Studio by a command that the pipeline runs and that uses the same API and gates as a person; Studio does not read Git, and nothing is retired because a file is gone ([ADR-038](docs/adr/038-gitops-sync.md)). |
| D35 | Kubernetes operator | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: a `Policy` custom resource whose operator is a client of Studio's API and of nothing else; it holds no state and is not in the decision path, and it calls the Kubernetes API directly instead of through client-go ([ADR-039](docs/adr/039-kubernetes-operator.md)). |
| D36 | Feedback analytics | Proposed 2026-12-11, implemented and awaiting the owner's acceptance: a report computed from the stored decisions, exact because the evaluator names the rules that decided beside the output and outside the output contract; an override is a note on a stored decision; nothing changes a policy by itself ([ADR-040](docs/adr/040-feedback-analytics.md)). |

Where each decision is recorded:

| Decision | Record |
|---|---|
| D1 | ADR-008 |
| D2 | ADR-009 |
| D3 | ADR-010 |
| D4 | ADR-011 |
| D5, D6 | ADR-012 |
| D7 | ADR-013 |
| D10 | ADR-014 |
| D11 | ADR-015 |
| D12 | ADR-016 |
| D13 | ADR-017 |
| D14 | ADR-018 |
| D15 | ADR-019 |
| D16 | ADR-020 |
| D17 | ADR-021 |
| D18 | ADR-022 |
| D19 | ADR-023 |
| D20 | ADR-024 |
| D21 | ADR-025 |
| D22 | ADR-026 |
| D23 | ADR-027 |
| D9, D24 | ADR-028 |
| D25 | ADR-029 |
| D26 | ADR-030 |
| D27 | ADR-031 |
| D28 | ADR-032 |
| D29 | ADR-033 |
| D30 | ADR-034 |
| D31 | ADR-035 |
| D32 | ADR-036 |
| D33 | ADR-037 |
| D34 | ADR-038 |
| D35 | ADR-039 |
| D36 | ADR-040 |

ADR-001 to ADR-005 record decisions already taken in this document (process, plane separation, policy contract, determinism, bundles). ADR-006 (configurable default posture, section 2), ADR-007 (externalized configuration, section 5.7), ADR-015 (pluggable engines and ports, section 5.6) and ADR-016 (interfaces and interface feature flags, section 5.8) record requirements stated in sections 2, 5.7, 5.6 and 5.8 and were accepted 2026-12-09 (ADR-006 and ADR-007 under TASK-001.3, ADR-015 under TASK-001.9, ADR-016 under TASK-001.10).
ADR-017 (runtime flavors and performance budget, section 5.10) remains proposed.

---

## 9. Repository layout

Per D1 (ADR-008); created by TASK-002.1.

```
/spec          policy JSON Schema, output contract, decision API, engine interface, conformance vectors
/core          evaluation core shared by Studio and Verdict: engines, registry, bundles, decision service, conformance runner
/verdict       decision runtime: HTTP and gRPC interfaces, bundle sync, metrics, decision log
/studio-api    control-plane backend: management API, Registry, bundle endpoint; serves the built UI
/studio-ui     web interface sources (built into studio-api/ui/dist)
/e2e           Studio and Verdict tested together
/cli           the pm command line: validate, test, diff, publish
/bench         benchmark harness and baseline results
/config        configuration schema and loader, example files and built-in purpose profiles
/deploy        Docker Compose quickstart and the demo policies; later Helm and manifests
/docs/adr      decision records
/docs          configuration reference (generated from the configuration schema)
```

---

## 10. License

MIT. See [LICENSE](LICENSE).
