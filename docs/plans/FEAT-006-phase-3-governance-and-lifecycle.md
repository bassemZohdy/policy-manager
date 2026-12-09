# FEAT-006 · Phase 3: governance and lifecycle

## Goal

Make policy changes governable: safe rollout, human review, decision data with retention and replay, richer model constructs, and organisational constraints.

Exit (from the original phased plan): a policy can be introduced in shadow mode, compared against live traffic, promoted through review, rolled out gradually and rolled back, all with a full audit trail, and a namespace constraint can stop a policy with the wrong default from being published.

## Scope

Epics, each to be decomposed when the phase starts:

- **Safe rollout.** Shadow and advisory modes (FR-4.9). Promotion from shadow to enforce as a recorded change. Canary or percentage rollout and instant rollback (FR-3.6).
- **Review.** Approval workflow before publish or promotion (FR-2.15).
- **Decision data.** Log shipping to a store with retention (FR-5.4). Decision log explorer with per-decision traces (FR-2.16).
- **What-if.** Replay historical inputs against another version and compare outputs (FR-5.5).
- **Model growth.** Outcome-type registry (FR-1.9). Policy composition by reference, validated as acyclic (FR-1.10). `escalate` handling (FR-4.8).
- **Organisation.** Namespaces for teams or units (FR-2.17). Namespace constraints enforced at publish, for example default DENY and fail-closed for a security namespace (FR-7.8).
- **Operations.** Hot reload of selected operational settings (FR-7.9), including interface flags where it is safe to bind and unbind a listener.
- **Standards.** OpenID AuthZEN 1.0 access evaluation adapter, mapping the boolean `decision` to the output contract and documenting what is lost, behind its own flag (FR-8.14).

## Out of scope

External evaluator leaves beyond the AuthZEN adapter (Phase 4). Fleet-scale distribution (Phase 5).

## Decisions

None recorded yet.

## Open questions

- Whether interface flags need runtime reload in this phase or can wait (parking lot).
- The outcome-type registry's migration path from inline types (D9).
