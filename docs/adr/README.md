# Architecture decision records

Decisions that shape Policy Manager, one file per decision. Requirements are in the [README](../../README.md) and tasks are in [TODO.md](../../TODO.md).

## Format

Every record has a status, a date, the related decision IDs from the README (D1 to D10) and four sections: Context, Decision, Consequences, Alternatives considered. Records that are still open end with a short list of what the owner has to confirm.

Files are named `NNN-short-title.md`. Numbers are never reused.

## Statuses

| Status | Meaning |
|---|---|
| Proposed | Options and a recommendation are written down, but nothing is decided. The record says what has to be confirmed. |
| Accepted | Decided. An accepted record is not rewritten. A change is a new record that supersedes it. |
| Superseded by ADR-NNN | Replaced by a later decision. |
| Deprecated | No longer relevant, with nothing replacing it. |

Accepting a record means changing its status and date in the same commit that carries the decision.

## Index

| ADR | Title | Status | Decision | Settled by |
|---|---|---|---|---|
| [001](001-record-architecture-decisions.md) | Record architecture decisions | Accepted | | |
| [002](002-control-plane-and-data-plane-separation.md) | Control plane and data plane separation | Accepted | | |
| [003](003-policy-contract-and-decision-enforcement-separation.md) | Policy contract, and decision separate from enforcement | Accepted | | |
| [004](004-deterministic-evaluation-and-agent-leaves.md) | Deterministic evaluation, agents as leaves only | Accepted | | |
| [005](005-immutable-bundles-and-pull-first-distribution.md) | Immutable bundles and pull-first distribution | Accepted | | |
| [006](006-configurable-default-posture.md) | Configurable default posture | Accepted | | TASK-001.3 |
| [007](007-externalized-configuration.md) | Externalized configuration | Accepted | | TASK-001.3 |
| [008](008-language-and-stack.md) | Language and stack | Accepted | D1 | TASK-001.2 |
| [009](009-expression-language.md) | Condition and expression language | Accepted | D2 | TASK-001.1 |
| [010](010-rule-and-policy-typing.md) | Rule and policy typing | Accepted | D3 | TASK-001.4 |
| [011](011-indeterminate-semantics.md) | INDETERMINATE semantics | Accepted | D4 | TASK-001.5 |
| [012](012-storage-and-bundle-format.md) | Storage and bundle format | Accepted | D5, D6 | TASK-001.6 |
| [013](013-nesting-depth.md) | Nesting depth | Accepted | D7 | TASK-001.7 |
| [014](014-component-names.md) | Component names | Accepted | D10 | TASK-001.8 |
| [015](015-pluggable-engines-and-ports.md) | Pluggable engines and ports | Accepted | D11 | TASK-001.9 |
| [016](016-decision-interfaces-and-feature-flags.md) | Interfaces and interface feature flags | Accepted | D12 | TASK-001.10 |
| [017](017-runtime-flavors-and-performance-budget.md) | Runtime flavors and performance budget | Proposed (reviewed 2026-12-11) | D13 | TASK-009 |
| [018](018-bundle-signing.md) | Bundle signing | Proposed (implemented 2026-12-11) | D14 | FEAT-005.6 |
| [019](019-authentication-and-roles.md) | Authentication modes and Studio roles | Proposed (implemented 2026-12-11) | D15 | FEAT-005.7 |
| [020](020-environments-and-promotion.md) | Environments and promotion | Proposed (implemented 2026-12-11) | D16 | FEAT-005.8 |
| [021](021-fleet-view-and-bundle-notification.md) | Fleet view from bundle requests, and how bundle notification works | Proposed (implemented 2026-12-11) | D17 | FEAT-005.9 |
| [022](022-bundle-sequence-and-rollback-protection.md) | A sequence in every bundle, and refusing bundles that are not newer | Proposed (implemented 2026-12-11) | D18 | TASK-010 |
| [023](023-shadow-and-advisory-modes.md) | Shadow and advisory modes | Proposed (implemented 2026-12-11) | D19 | FEAT-006.1 |
| [024](024-namespaces-and-namespace-constraints.md) | Namespaces, namespace constraints and roles limited to a namespace | Proposed (implemented 2026-12-11) | D20 | FEAT-006.2 |
| [025](025-review-and-approval.md) | Review and approval before publish or promotion | Proposed (implemented 2026-12-11) | D21 | FEAT-006.3 |
| [026](026-decision-store-and-explorer.md) | Decision records shipped to a store in Studio, with retention and an explorer | Proposed (implemented 2026-12-11) | D22 | FEAT-006.4 |
| [027](027-gradual-rollout-and-environment-rollback.md) | Gradual rollout to a share of an environment's runtimes, and rollback of an environment in one step | Proposed (implemented 2026-12-11) | D23 | FEAT-006.6 |
| [028](028-shared-outcome-types-references-and-escalate.md) | Shared outcome types, references between policies, and the status ESCALATE | Proposed (implemented 2026-12-11) | D9, D24 | FEAT-006.7 |
| [029](029-authzen-adapter.md) | The AuthZEN adapter: one configured policy per request, and a boolean from its answer | Proposed (implemented 2026-12-11) | D25 | FEAT-006.8 |
| [030](030-evaluator-leaves.md) | Evaluator leaves: a named evaluator as a child of a rule set, with its timeout and circuit breaker in the policy | Proposed (implemented 2026-12-11) | D26 | FEAT-007.1 |
| [031](031-evaluators-over-http.md) | Evaluators are reached over HTTP from an evaluators file: the evaluator protocol, OPA and DMN | Proposed (implemented 2026-12-11) | D27 | FEAT-007.2 |
| [032](032-classifier-leaves.md) | A classifier leaf returns scores, and thresholds in the policy decide | Proposed (implemented 2026-12-11) | D28 | FEAT-007.3 |
| [033](033-agent-leaves-and-reviewed-enforcement.md) | An agent leaf comes last, and enforces only in a version that records its review | Proposed (implemented 2026-12-11) | D29 | FEAT-007.4 |
| [034](034-ext-authz-and-guardrail-adapters.md) | Envoy ext_authz and a guardrail webhook as adapters, and advice never blocks through an adapter | Proposed (implemented 2026-12-11) | D30 | FEAT-007.5 |
| [035](035-in-process-library.md) | The in-process library is the decision service with Verdict's bundle checks | Proposed (implemented 2026-12-11) | D31 | FEAT-007.6 |
| [036](036-bundle-mirror.md) | A bundle mirror passes requests through and serves what it kept when the upstream is away | Proposed (implemented 2026-12-11) | D32 | FEAT-008.1 |
| [037](037-client-sdks.md) | Client SDKs are thin HTTP clients, held to one rule by a shared harness | Proposed (implemented 2026-12-11) | D33 | FEAT-008.2 |
| [038](038-gitops-sync.md) | Git is synchronised into Studio by a command the pipeline runs | Proposed (implemented 2026-12-11) | D34 | FEAT-008.4 |
| [039](039-kubernetes-operator.md) | A Kubernetes operator that is a client of Studio | Proposed (implemented 2026-12-11) | D35 | FEAT-008.5 |
| [040](040-feedback-analytics.md) | Feedback analytics are a report from the stored decisions, and an override is a note on one | Proposed (implemented 2026-12-11) | D36 | FEAT-008.6 |

D8 (authoring layer per purpose) and D9 (outcome-type registry) have no record yet. They matter later and are revisited when their phase starts.
