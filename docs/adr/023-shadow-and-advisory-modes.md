# ADR-023: Shadow and advisory modes

- Status: Proposed (written 2026-12-11 under FEAT-006.1; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D19
- Related: ADR-005, ADR-006, ADR-016, ADR-020, FR-4.9, FR-5.1, FR-2.11, FR-2.13, FR-6.4
- Settled by: FEAT-006.1

## Context

The policy model has had the field `mode` since Phase 0, with `enforce` as the only accepted value. FR-4.9 asks for two more: a way to run a policy on live traffic before it decides anything, and a way to give an answer that the caller is not expected to enforce. Phase 4 depends on both: an agent leaf may only run in one of them (FR-6.4).

Forces:

- The usual case is not a new policy but a new version of a policy that already enforces. Callers ask for a policy by id. While the new version is watched, they must keep getting the answer of the version that enforces.
- A bundle is immutable and complete (ADR-005). Verdict decides from the bundle alone, with Studio down. Whatever "the version that still answers" means, it has to be in the bundle.
- The mode is part of the policy document, so it is part of the published version, which never changes. Changing the mode is therefore a publish, with an audit entry, and later with a review (FEAT-006.3).
- The decision log is where a trial is read, and what-if replay (FEAT-006.5) builds on it. A record of a shadow evaluation has to be told apart from the record of an answer, and has to say whether the two agreed.
- A caller must never mistake a shadow result for a verdict. The safest way is that it never receives one.

## Options considered

1. **Mode as a deployment setting**, outside the policy document, changed per environment. Flexible, but the mode would no longer be covered by the version, the bundle hash would not say what a runtime enforces, and a change of mode would not be a publish.
2. **Shadow as a separate policy id** next to the enforcing one. Needs nothing new in the runtime, but callers would have to ask for both, and the comparison would be made by hand.
3. **Mode in the version; the bundle holds the enforcing version next to the shadow one.** Chosen.

## Decision

**`mode` is one of `enforce`, `shadow` and `advisory`**, and belongs to the published version.

**Shadow: evaluated and logged, never returned.**

- A bundle may hold several versions of a policy. The version that answers a request without a version is the highest one that is not in shadow mode. Every shadow version of that policy in the bundle is evaluated on the same input, after the answer is computed, and its result is only logged.
- Studio builds the bundle so that this works: when the active version of a policy in an environment is in shadow mode, the bundle also holds the last version that was active in that environment and was not in shadow mode. Publishing or promoting a shadow version therefore changes what is logged and not what is answered. Publishing the same rules as `enforce` is the switch; it is a new version and an audit entry like any other.
- A policy that has only shadow versions, or a request that names a shadow version, is answered with a placeholder: status `NOT_APPLICABLE`, no outcome, no obligations, `trace.mode: shadow`, an empty `trace.evaluated`, and a reason that says the policy is in shadow mode. It carries nothing of what the policy computed. The request is still validated, and errors of the error model are returned as always.
- A shadow evaluation that is INDETERMINATE is logged as that. It never reaches the caller, so `onIndeterminate` of the shadow version affects only its own record.

**Advisory: answered in full, marked as not binding.**

- An advisory version answers like an enforcing one, and `trace.mode` is `advisory`. The contract with the caller is that an advisory outcome is shown or recorded and not enforced. Verdict cannot check what a caller does; the mode is the declaration.
- It is logged as the decision it is.

**Decision log.** A record of a shadow evaluation has `shadow: true` and the shadow version's full output. When another version answered the caller, it also has `answered` with that version, its status and outcome, and `differs`, which is true when status or outcome are not equal. The placeholder answer is not logged: the shadow record is the decision. The metric `verdict_shadow_decisions_total{policy,result}` counts shadow evaluations by `same`, `differs` and `no-verdict`.

**Studio.** The audit entries of a publish and a promotion carry the mode. The API reports the mode of every version, and for an environment whose active version is a shadow, the version that answers. A test run shows what the document decides whatever its mode, because the author is trying the rules.

## Consequences

- FR-4.9 as first written says that the results of both modes are "logged but not returned as the verdict". For advisory this record reads it as: returned, and marked as not a verdict. An advisory result that is not returned would be the same as shadow. The requirement text is changed to say so.
- Shadow evaluation costs one more evaluation per shadow version on the decision path of that policy. It runs after the answer is computed and before it is sent; it does not change the answer and it does add to the latency. NFR-1 is measured on enforcing policies.
- A caller that pins a version gets that version only. Shadow versions run next to the answering version of unpinned requests.
- Rolling back from a trial is publishing or promoting the enforcing version again: the bundle then holds it alone.
- Promotion order (ADR-020) is unchanged: a shadow version moves through the environments like any version, and in each one the version that enforced there keeps answering.
- Two versions of one policy in a bundle is no longer a special case of tests. The manifest format does not change, and runtimes of earlier builds reject a shadow policy as `UNSUPPORTED_MODE`, so Verdicts are upgraded before a shadow version is published.

## Open points for the owner

- Whether an advisory result should also be withheld from callers that do not ask for it explicitly.
- Whether a shadow evaluation should run after the response is sent, to keep it off the latency of the answer. It would need a bound on the work queued.
- Whether going from `shadow` or `advisory` to `enforce` must always be reviewed (FR-6.4 asks for it for agent leaves). FEAT-006.3 adds review; this record does not require it.
