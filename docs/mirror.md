# The bundle mirror

A mirror serves the bundle endpoint of Studio to the runtimes of a region
(FR-3.7, ADR-036). The runtimes sync from the mirror next to them, and
keep getting bundles when the link to Studio is slow or down.

```
Studio ──(bundles, events)──▶ mirror ──▶ Verdict, Verdict, …   (region A)
   ▲                            │
   └──(fleet reports, decision records)
```

A mirror is a relay. It evaluates nothing, signs nothing and has no
signing key. Run one or more per region; they do not know of each other.
A mirror can have another mirror as its upstream.

## Set-up

The mirror (`mirror/cmd/mirror`, image `mirror/Dockerfile`):

```yaml
mirror:
  upstream:
    url: https://studio.example.com:8081    # the base URL, without a path
    trustedKeys: ed25519:…                  # the public keys of Studio
  environments: prod
  interfaces:
    listen: 0.0.0.0:8083
  cache:
    dir: /var/lib/policy-mirror
```

with the keys from the environment or from files:
`PM_MIRROR_UPSTREAM_API_KEY` is the key of Studio's bundle endpoint,
`PM_MIRROR_INTERFACES_API_KEY` is the key the runtimes of the region use.
They should differ: a runtime then holds no key of Studio.

A Verdict of the region:

```yaml
verdict:
  sync:
    url: http://mirror.region-a:8083/v1/bundles/latest
    environment: prod
    trustedKeys: ed25519:…                  # the same public keys of Studio
    push:
      enabled: true
      url: http://mirror.region-a:8083/v1/bundles/events
  decisionLog:
    ship:
      enabled: true
      url: http://mirror.region-a:8083/v1/decisions
```

with the mirror's key as `PM_VERDICT_SYNC_API_KEY`. Every option is in
[configuration.md](configuration.md#mirror).

## What a mirror does with a request

**While Studio answers**, every request of a runtime is asked upstream,
with what the runtime says about itself (its instance id, its bundle, its
last error) and the mirror's key. So:

- Studio decides which bundle an instance gets. A gradual rollout
  (ADR-027) works through a mirror exactly as without one.
- The fleet view of Studio shows the runtimes behind a mirror.
- The answer is handed on unchanged: the bundle, its hash and its
  signature. The mirror keeps a copy.

**While Studio cannot be asked** (no connection, a timeout, an error
status, a refused key), the mirror answers from what it kept, and marks
the answer with the header `X-Bundle-Mirror: stale`:

| The runtime | gets |
|---|---|
| is an instance the mirror has served | the bundle Studio last chose for it |
| is unknown to the mirror and has a bundle | "not modified": it keeps what it has |
| is unknown and has nothing (a fresh start) | the stable bundle: what Studio gives an instance outside every rollout |
| asks for an environment the mirror has no bundle of | `503 UPSTREAM_UNAVAILABLE` |

Nobody is moved to a bundle Studio did not choose for it. With
`cache.dir` the stable bundle of each environment is also on disk, so a
mirror that restarts during an outage can still serve fresh starts.

"Nothing has been deployed" and "no such environment" are answers of
Studio and are passed on as they are.

## Notifications

`GET /v1/bundles/events` on the mirror is the same stream Studio serves
(FR-3.4). The mirror listens to Studio's stream and passes every event on
at once; a runtime then asks for its bundle, through the mirror. When
Studio's stream is off or broken, the mirror notices a change at its own
poll (`upstream.interval`) and announces it then.

## Decision records

`POST /v1/decisions` is passed on to Studio. The mirror keeps nothing:
when Studio cannot be reached the runtime gets an error and sends the
batch again later, as it does without a mirror. Records therefore wait in
the runtimes during an outage, within the limits of their buffers.
`interfaces.decisions.forward: false` removes the route, for runtimes that
ship straight to Studio or not at all.

## What a mirror cannot do

- **Change a bundle.** A runtime with `sync.trustedKeys` verifies Studio's
  signature over the bytes it receives. A mirror that altered them, or one
  that was replaced by something else, is refused, and the runtime keeps
  its bundle.
- **Bring back an old bundle.** A signed bundle carries a sequence, and a
  runtime refuses one that is not newer than what it has (ADR-022). A
  mirror that was cut off for a long time serves old bundles to runtimes
  that start fresh; that is what a mirror is for, and it is also the limit
  of the protection: a runtime that has never seen the newer bundle
  accepts the old one.
- **Hide a bundle for ever.** It can, like any network path, not deliver.
  The fleet view shows a runtime that is behind, as long as its reports
  get through.

Without `trustedKeys` on the runtimes none of this holds: they accept
what the mirror sends. `upstream.trustedKeys` on the mirror is a second
check, not a replacement: with it the mirror keeps and serves only signed
bundles, so a broken upstream cannot fill its cache.

## Keys and environments

- `mirror.environments` lists what the mirror serves. A request for
  another environment is refused, whatever Studio has.
- `interfaces.environmentKeys` gives an environment its own key, as in
  Studio: a runtime of `dev` cannot fetch the bundle of `prod` from the
  same mirror. `upstream.environmentKeys` is for a Studio that has a key
  per environment.
- The mirror holds upstream keys for every environment it serves. Where
  that is too much in one place, run a mirror per environment.

## Operations

- `GET /healthz`: the process runs.
- `GET /readyz`: 200 when the mirror has a bundle for every environment,
  503 otherwise. The body says for each environment which bundle is the
  stable one and whether the upstream is `reachable`.
- The log says when the upstream stops answering and when it answers
  again, and every new stable bundle. The log level follows a reload
  (SIGHUP), like the other components.
- There is no `/metrics` yet.

## What is not verified

The mirror is tested with a real Studio and real Verdicts in one process
(`e2e/mirror_test.go`) and against a steerable upstream
(`mirror/mirror_test.go`). It has not been run across regions, behind a
load balancer, or as the image built from `mirror/Dockerfile`.
