# Feedback analytics

Studio reports what the rules of a policy did in the decisions the runtimes recorded, where a shadow version would have answered differently, and which decisions a person overrode (FR-5.6, [ADR-040](adr/040-feedback-analytics.md)).

It is a report. It changes no policy, draft, test case or deployment. To act on it, edit the policy and publish it; validation, the saved test cases and review apply as to every change.

## What it needs

- The decision store: `studio.decisions.enabled` on Studio and `verdict.decisionLog.ship.enabled` on the runtimes. The report reaches back as far as `studio.decisions.retention`.
- The permission `audit`, because decision records hold request inputs. A role limited to a namespace reads the analytics of the policies of that namespace.
- Runtimes of this version or later for exact counts. See "Older runtimes" below.

## In the UI

Open a policy and choose the tab **Analytics**. Choose a period and, if wanted, one version.

- **What the rules did**: one row per rule, in the order of the policy.
- **Shadow versions**: how often a shadow version said something else than the caller got, and from which answer to which.
- **Overridden by a person**: the overridden decisions of the period.

To record an override, open **Decisions**, find the decision, choose **Trace**, then **Record an override**. Say why, and what the person decided if that is known.

## What the counts mean

| Count | Meaning |
| --- | --- |
| Decided | Decisions whose answer came from this rule: alone, or put together with other rules by a sum or a collecting table. |
| Fired | Decisions in which the rule's condition held. |
| Overruled | Decisions in which the rule fired and other rules gave the answer. Under deny-overrides, a rule that allows while another denies is overruled. |
| Could not be evaluated | Decisions in which the rule was INDETERMINATE. |
| Overridden by a person | Decisions this rule decided for which an override is recorded. |

A reference to another policy and an evaluator leaf count as the rule they are in this policy.

**Never decided** names rules of the listed version that decided nothing in the period. Such a rule may be unreachable, superseded by a rule before it, or waiting for a case that has not come up. The report does not tell these apart.

Without a version filter the decisions of every version are counted, and the rules listed are those of the latest published version. A rule that was added lately has had less time to decide; the report says how many decisions each version made.

Decisions answered by the default, by `onIndeterminate`, or not answered are counted separately and under no rule.

## The API

```bash
curl -H "Authorization: Bearer $TOKEN" \
  "$STUDIO/v1/policies/agent-tool-guardrail/analytics?environment=prod&from=2026-12-04T00:00:00Z"
```

`environment`, `version`, `from` and `to` are optional. One report reads the newest 50,000 decisions that match and sets `truncated` when there were more.

```bash
curl -X PUT -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"outcome": "ALLOW", "reason": "The partner is under contract"}' \
  "$STUDIO/v1/decisions/9f2c1a7b3d4e5f60-17/override"
```

`reason` is required. `outcome` is what the person decided. `person` names who overrode when another identity records it for them. Recording again replaces the record; `DELETE` on the same path removes it. Both are written to the audit log (`decision.override`, `decision.override.remove`).

The schemas are in [spec/studio-api.openapi.yaml](../spec/studio-api.openapi.yaml): `Analytics`, `RuleStats`, `Override`.

## Limits

- **Older runtimes.** Which rule decided is written on the decision record by the runtime (`decidedBy`). A record without it is attributed when exactly one rule fired. When several fired, it is counted under `unattributed` and under no rule.
- **An override is found by hand.** A caller does not receive the id of a decision, so the override is recorded by someone who finds the decision in Studio by its time, policy and input.
- **An override goes with its decision.** When the retention removes a decision, its override is removed too. No totals are kept beyond the retention.
- **A shadow record cannot be overridden.** No caller received it.
- **The report is computed when asked.** It reads the records; with many decisions, narrow the period.
