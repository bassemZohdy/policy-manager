# ADR-006: Configurable default posture

- Status: Accepted
- Date: 2026-12-09
- Related: ADR-003, ADR-007, ADR-011, FR-1.12, FR-7.7, FR-7.8
- Settled by: TASK-001.3

## Context

A rule whose condition is false has nothing to say. Treating that as "deny" is right for a security rule and wrong for a guardrail, where no match normally means "allow", and for a business rule, where it means "use the standard value". The platform must not hide either choice inside the engine.

## Decision

1. A rule whose condition is false returns `NOT_APPLICABLE`. The platform never turns that into an implicit allow or deny.
2. Every policy declares `default`. It is required and explicit: `{ outcome, reason? }`, or `none`. A policy without it fails validation. `none` makes the policy return `NOT_APPLICABLE` when nothing fires, and leaves the decision to the caller.
3. When the default produces the result, the output is `FIRED` with the default's outcome and `trace.defaultApplied: true`. An audit can then tell a rule that denied from a default that denied.
4. Profiles pre-fill the default when a policy is created: authorization and security presets use DENY, guardrails use ALLOW, business rules ask the author for a value. Profiles are configuration data (ADR-007). The values are copied into the policy, not inherited at runtime, so the policy shows what it does.
5. From Phase 3, namespace constraints can require specific defaults and failure modes, for example "the security namespace requires default DENY and fail-closed". They are enforced when a policy is published.
6. An unknown policy or version, or no bundle loaded, is an explicit error. It is not configurable into an allow. Enforcement adapters decide how to treat that error under their own fail-open or fail-closed setting.

## Consequences

- Authors state the default every time. Profile presets keep that cheap.
- Default-deny is visible in the policy, in its version history and in every trace.
- Because the default is part of the policy, changing it is a published, reviewed change (ADR-007).
- Policies with typed outcomes (a fee, a route) need a meaningful default or `none`. ADR-011 covers how failures map for those.

## Alternatives considered

- **A global default posture in runtime configuration.** Rejected. It changes decision results from outside the bundle, so two instances with the same bundle could decide differently (ADR-007).
- **Implicit default-deny everywhere.** Wrong for guardrails and business rules.
- **Implicit default-allow.** Unsafe for security rules.
- **Defaults inherited from the profile at runtime.** Hides behaviour that is not visible in the policy.
- **A setting that turns an unknown policy id into an allow.** Rejected. A mistyped policy id would silently allow everything.

## Confirmation (2026-12-09)

- The requirement was already confirmed by the owner: what happens when no rule fires must be configurable, and security rules need default-deny. The mechanism above is accepted as proposed (TASK-001.3), consistent with README FR-1.12.
- `default` is required rather than optional with a profile fallback; a policy without it fails validation.
- A default result is reported as `FIRED` with `trace.defaultApplied: true`, rather than as a separate status.
- An unknown policy or version, or no bundle loaded, stays a non-configurable explicit error.
