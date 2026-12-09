# ADR-011: INDETERMINATE semantics

- Status: Accepted
- Date: 2026-12-09
- Decision ID: D4
- Related: ADR-004, ADR-006, ADR-009, FR-4.2, FR-4.3, FR-4.8
- Settled by: TASK-001.5

## Context

An evaluation can fail to produce an answer: the input is missing or invalid, a condition raises an error, or an evaluator times out. That is neither "the rule did not match" nor a decision. It has to be a visible state, and the way it travels through combinators decides whether a failing rule makes a policy fail closed or silently fail open.

## Options

1. **Always propagate.** Any `INDETERMINATE` child makes the parent `INDETERMINATE`. Safe, but one failing rule disables the whole policy, even when another rule already denied.
2. **Skip as `NOT_APPLICABLE`.** Easy, but a failing deny rule is ignored. That is an accidental fail-open.
3. **Combinator-specific rules**, as XACML does. Each combinator says how `INDETERMINATE` children are treated.

## Decision

**Option 3: combinator-specific `INDETERMINATE` handling, with propagation as the safe default.** Notation: `F(x)` is `FIRED` with outcome x, `N` is `NOT_APPLICABLE`, `I` is `INDETERMINATE`.

Options 1 and 2 are rejected for the reasons in Options above: always-propagate lets one failing rule disable a policy that another rule already decided, and skip-as-`NOT_APPLICABLE` silently ignores a failing deny rule (an accidental fail-open).

**deny-overrides**

| Children | Result |
|---|---|
| any `F(DENY)` | `F(DENY)`, even if other children are `I` |
| no `F(DENY)`, any `I` | `I` |
| no `F(DENY)`, no `I`, some other `F(x)` | the outcome that ranks highest in the combinator's order |
| all `N` | `N` |

This is a maximum over the order `F(DENY)` > `I` > other `F(x)` > `N`. That operation is associative and commutative with `N` as identity, so nesting is safe (ADR-004).

**first-match** (ordered)

| First child that is not `N` | Result |
|---|---|
| `F(x)` | `F(x)` |
| `I` | `I`, and evaluation stops, because it cannot be known whether the child would have matched |
| none | `N` |

This is also associative, with `N` as identity.

**At the policy root**
- Final `N`: apply the policy's `default` (ADR-006).
- Final `I`: apply `onIndeterminate`.

**`onIndeterminate`** is one of:
- `{ outcome: <value> }`, return that outcome;
- `error`, return status `INDETERMINATE` to the caller;
- `escalate`, return `INDETERMINATE` with an escalation obligation (Phase 3).

For policies whose outcome type is a decision enum, `fail-closed` and `fail-open` are accepted as aliases. The outcome type declares which value is closed (for example DENY) and which is open (for example ALLOW). They are not valid for typed values such as a fee, where there is no closed or open value. README §4 and FR-4.3 are worded to this (TASK-001.5).

A combinator may offer an explicit `onChildIndeterminate: skip` option. It is off by default, and the validator warns when it is used.

Invalid input, a missing required field and an expression error all produce `I`. None of them is ever turned into `N` or into an allow.

## Consequences

- Conformance vectors cover every row of the tables above (TASK-003.4).
- Each new combinator has to define its `I` behaviour and be checked for associativity.
- Traces show which child was indeterminate and why.

## Confirmation (2026-12-09)

- Combinator-specific handling confirmed, with propagation as the safe default: each combinator defines its `I` rows (deny-overrides and first-match tables above are accepted as written); a combinator that defines none propagates `I`.
- `onIndeterminate` forms confirmed: `{ outcome: <value> }`, `error`, or `escalate` (handling in Phase 3, FR-4.8), with `fail-closed` and `fail-open` as aliases for decision-enum outcome types only, against the closed/open values the outcome type declares. The aliases are not valid for typed values.
- `onChildIndeterminate: skip` exists in the first version as an explicit per-combinator option only: off by default, and the validator warns when it is used. It is never the default behaviour of deny-overrides or first-match.
