# ADR-036: A bundle mirror passes requests through and serves what it kept when the upstream is away

- Status: Proposed (written 2026-12-11 under FEAT-008.1; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D32
- Related: ADR-005, ADR-007, ADR-018, ADR-020, ADR-021, ADR-022, ADR-026, ADR-027, FR-3.4, FR-3.7, FR-2.12, NFR-4
- Settled by: FEAT-008.1

## Context

FR-3.7 asks for distribution to several regions through relays or mirrors. Runtimes pull bundles from Studio's bundle endpoint, are notified over SSE, report themselves on every pull, and ship decision records to the same place. Studio chooses the bundle per instance during a rollout (ADR-027).

Forces:

- A region must keep working while it cannot reach Studio, including runtimes that start during that time.
- A relay is one more machine in the path of what decides. It must not be able to change a decision.
- The rollout, the fleet view and the decision store must not stop at the mirror.
- No new protocol for runtimes: a Verdict should not know whether it talks to Studio or to a mirror.

## Options considered

1. **Object storage or a CDN as the mirror.** Studio writes each bundle to a bucket that is replicated. Simple and proven, but a static file cannot choose a bundle per instance, carries no notification, and takes no reports. Remains possible outside the product with `sync.bundleFile`.
2. **A caching copy that polls Studio and serves one bundle per environment.** Works offline, but breaks rollouts (every instance behind it gets the same bundle) and hides the fleet.
3. **A Verdict that serves its own bundle to others.** Mixes two roles in the process that decides, and has the same rollout problem.
4. **A relay that asks upstream for every request and falls back to what it kept.** Chosen.

## Decision

- A third component, `mirror`, configured like the others (ADR-007), serves `GET /v1/bundles/latest`, `GET /v1/bundles/events` and `POST /v1/decisions` with the contracts of Studio.
- While the upstream answers, each bundle request is asked upstream with the headers the runtime describes itself with and the mirror's own key. The answer is handed on unchanged, signature included, and kept.
- While the upstream cannot be asked, the mirror answers from what it kept: an instance gets what the upstream last chose for it; an unknown instance that has a bundle keeps it; an unknown instance with nothing gets the stable bundle, which is what the upstream answers the mirror's own poll. Such answers carry `X-Bundle-Mirror: stale`.
- The stable bundle of each environment is polled, announced to listening runtimes when it changes, and written to `cache.dir` when one is set. Events of the upstream's stream are passed on as they arrive.
- Decision records are passed on and never stored in the mirror.
- The mirror holds no signing key. With `upstream.trustedKeys` it keeps only bundles with a valid signature; runtimes verify for themselves either way.
- The mirror serves only the environments it is configured for, with its own keys for runtimes, which can be per environment.
- A refused key upstream is treated like an unreachable upstream: the mirror keeps serving and logs it.

## Consequences

- A region needs to reach only its mirror. Rollouts, the fleet view and the decision store work through it.
- During an outage a region stays on the bundles it has. Changes, including a rollback, do not arrive until the link is back; that is inherent, and `/readyz` and the log say that the upstream is away.
- A mirror that is cut off for long serves old bundles to fresh starts. The sequence check of ADR-022 protects runtimes that have seen something newer, not those that have not.
- An upstream key that was withdrawn on purpose does not stop a mirror from serving what it already has. To withdraw a bundle from a region, publish a new one or stop the mirror.
- Every bundle request costs one request upstream while the link is up. The mirror saves latency and gives independence; it does not reduce Studio's request count. A mirror that answers from its copy without asking would, at the price of rollouts through it.
- What the mirror remembers about instances is in memory. After its restart during an outage, an instance of a rollout share that starts fresh gets the stable bundle.
- A third binary and image to build, deploy and watch. It has no metrics endpoint yet.

## Open points for the owner

1. Whether the mirror should answer from its copy for a short time without asking upstream, to take load off Studio, and how that meets rollouts.
2. Whether decision records should be buffered in the mirror during an outage.
3. A metrics endpoint for the mirror, and a place for mirrors in the fleet view.
4. Whether to add the mirror to the Compose quickstart.
