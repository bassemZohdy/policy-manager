# ADR-007: Externalized configuration

- Status: Accepted
- Date: 2026-12-09
- Related: ADR-002, ADR-005, ADR-006, FR-7.1 to FR-7.9, NFR-10, NFR-13
- Settled by: TASK-001.3

## Context

Components must run in different environments from the same images, with no rebuild. At the same time, some settings change what a decision means. If those were taken from the environment of each Verdict instance, two instances running the same bundle could decide differently, which breaks determinism (ADR-004) and attribution of decisions to a bundle (ADR-005).

## Decision

Configuration is split into three kinds, by what it can affect.

**1. Operational configuration: how a component runs.**
- Supplied through environment variables and config files, with this precedence from lowest to highest: built-in defaults, config file, environment variables, command-line flags.
- Environment variable names are derived from the option path, for example `verdict.sync.interval` becomes `PM_VERDICT_SYNC_INTERVAL` (the exact option list is fixed by the configuration schema, TASK-003.3).
- Validated against a schema at startup. Missing or invalid configuration stops the process with a clear message.
- Secrets come from environment variables, mounted files (a `_FILE` suffix convention) or a secret store. They never appear in policies, bundles or logs.
- The effective configuration is logged at startup with secrets masked.
- Every option is documented in `docs/configuration.md`, generated from the schema, with its type, default and whether it is a secret.
- Images contain no environment-specific values and run as a non-root user with an arbitrary UID.
- Examples: listen address, bundle source and poll interval, credentials, TLS, log level and destination, safety limits (maximum input size, maximum rules per policy), enabled evaluator types, which implementation of a condition language runs (only implementations that pass the language's conformance vectors can be selected, so the choice cannot change a decision), the adapter used for each port (ADR-015), which interfaces, endpoints and adapters are enabled and their options, as interface feature flags (ADR-016), database connection, authentication provider.
- Safety limits reject a request with an explicit error. They never change what a decision is. A per-evaluator timeout that turns into `INDETERMINATE` does change a decision, so it is semantic configuration and belongs in the policy (Phase 4). An operational ceiling above it may still exist and returns an explicit error.
- Most settings apply at start. Selected ones, such as log level, can reload without a restart (Phase 3).

**2. Semantic configuration: anything that can change a decision result.**
- Defaults (ADR-006), failure modes, combinators, outcome types, thresholds, mode, and the condition language and version a policy uses (ADR-015).
- These live in the policy and travel in the bundle: versioned, reviewed, hashed and traced.
- They are never read from Verdict's environment or config files.
- Rule of thumb: if changing it can change an output for the same input, it belongs in the bundle.

**3. Authoring configuration: how Studio helps authors.**
- Purpose profiles (guardrail, authorization, business rule), namespace constraints and validation rules are data, not code.
- Built-in profiles ship as files with Studio. From Phase 2, custom profiles can be added without a code change.

## Consequences

- Changing a default or a failure mode is a publish, which is audited and can be reviewed, not an edit by an operator on a running instance. This is intentional.
- Two instances with the same bundle give the same decisions whatever their operational settings (NFR-13).
- The configuration schema becomes a maintained artifact, and the reference document is generated from it so it cannot drift.
- New purposes can be supported by adding a profile file instead of changing code.

## Alternatives considered

- **One flat configuration for everything, including decision semantics.** Breaks determinism and bypasses review.
- **Verdict reading its configuration from Studio at runtime.** Couples Verdict to Studio on the decision path (ADR-002).
- **Environment variables only.** Poor fit for structured configuration such as profiles and limits.

## Confirmation (2026-12-09)

- The requirement was already confirmed by the owner: the whole solution must be externally configurable. The mechanism above — the three-way split and its rules — is accepted as proposed (TASK-001.3), consistent with README FR-7.1 to FR-7.9 and NFR-13.
- Environment variable names are derived from the option path with the `PM_` prefix (for example `verdict.sync.interval` becomes `PM_VERDICT_SYNC_INTERVAL`). The exact option list is fixed by the configuration schema (TASK-003.3); the derivation scheme is settled here.
- Hot reload of selected settings is not needed earlier than Phase 3 (FR-7.9); most settings apply at start, as the Decision states.
- Studio's authoring configuration lives only in files in Phase 1 (built-in profiles ship as files, FR-7.7); Registry storage for custom profiles is added in Phase 2.
