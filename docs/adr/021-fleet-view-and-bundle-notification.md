# ADR-021: Fleet view from bundle requests, and how bundle notification works

- Status: Proposed (written 2026-12-11 under FEAT-005.9; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D17
- Related: ADR-002, ADR-005, ADR-016, ADR-018, ADR-020, FR-2.12, FR-3.2, FR-3.4, FR-8.12, FR-8.13
- Settled by: FEAT-005.9

## Context

ADR-016 chose server-sent events for bundle notification and Unix domain sockets as a transport option, and left the details to Phase 2. FR-2.12 asks for a fleet view: runtime instances, active bundle, last sync, health. Nothing so far tells Studio that a Verdict exists.

Forces:

- The data plane must keep working with Studio down (ADR-002). Nothing added here may become something a decision waits for.
- A notification must not become a second way for policy to reach a runtime. Everything a runtime activates has to pass the same checks: hash, signature, environment, compilation.
- Studio should not need to reach into the network of the runtimes. Verdict already calls Studio; a call in the other direction would need addresses, credentials and firewall rules that do not exist.
- Several Studio instances may share one Registry (ADR-012). A publish through one must be announced to runtimes connected to another.

## Decision

**The fleet view is fed by the bundle request.** Verdict adds headers to the request it already sends: its instance name, the hash of its active bundle, its start time, its poll interval, its last synchronization error and the state of its notification stream. Studio keeps the latest report per instance and shows it at `GET /v1/runtimes` and on the Runtimes page.

- No new connection, port, credential or direction of traffic. Whoever may fetch the bundle may report.
- Reporting is on by default and switched off with `verdict.sync.report.enabled`. The instance name is the host name unless `verdict.sync.report.instanceId` is set.
- Nothing about decisions, inputs or callers is sent.
- After activating a new bundle Verdict asks once more at once, so that Studio learns the new state without waiting for the next poll. The answer is a 304.
- The state shown is derived by Studio: `silent` after three poll intervals (at least 30 seconds) without a request, `failing` when the last synchronization failed, `behind` when the bundle is not the environment's current one, otherwise `healthy`.
- Reports are not Registry content. They are overwritten with each request, written outside the Registry's serialized updates, forgotten a day after the last request, and bounded to 2,000 instances.
- The reported values are claims by a holder of the bundle key. They are validated, bounded in length, shown as text and used for nothing else. The fleet view is an operations aid, not an inventory to base security decisions on.

**Notification is a hint; the pull is unchanged.** `GET /v1/bundles/events` is a server-sent event stream. An event carries an environment name and a bundle hash. Verdict compares the hash with its active bundle and, when they differ, runs the ordinary conditional pull a moment later. What is activated is decided by that pull alone.

- The stream belongs to the bundle endpoint: the same switch, the same key, the same environment rules, and its own switch on each side (`studio.distribution.push.sse.enabled`, `verdict.sync.push.enabled`), both off by default.
- The first event of a stream is the current bundle, so a runtime that reconnects misses nothing.
- Polling continues at `sync.interval` whether the stream is open or not. A lost stream therefore delays an update by at most the poll interval, and Verdict reopens the stream with a growing, randomized pause of up to 30 seconds.
- Studio sends a keep-alive comment every 15 seconds (configurable). Verdict gives up a stream that is silent for 45 seconds, which finds connections that died without a close.
- A Studio instance announces its own publishes and promotions at once, and looks at the Registry every second, for the environments that have a stream open, to find the changes made through other instances. This needs nothing beyond the store port.
- A notified pull waits a random time of up to 250 ms, so a fleet does not ask in the same instant.

**Unix domain sockets are a form of listen address.** `listen: unix:/path` works for Verdict's HTTP, gRPC and management interfaces and for Studio. `interfaces.socketMode` sets the file mode, by default 0660. A socket counts as a loopback address for the rule that an unauthenticated interface needs an acknowledgment, because the file mode decides who can connect. A socket file left by a process that is gone is replaced; one that answers stops the start.

## Options considered

| Option | Why not |
| --- | --- |
| A report endpoint that Verdict posts to | A second request and a second failure path for the same information |
| Studio scrapes each Verdict's management interface | Studio would need every runtime's address and network access to it; wrong direction |
| Fleet from Prometheus | Asks every installation for a metrics stack before the Runtimes page shows anything; the metrics stay available for those who have one |
| Send the bundle, or a diff, over the stream | A second delivery path to secure and test; the pull is already conditional and cheap |
| PostgreSQL LISTEN/NOTIFY between Studio instances | Faster than a one-second look, but adds a store-specific path and a dedicated connection; can replace the periodic look later without changing the contract |
| Stop polling while the stream is open | Saves little, and a stream that is open but stuck would stop updates |
| Keep reports in Studio's memory | With several Studio instances each would see a part of the fleet |

## Consequences

- With notification, a publish reaches a runtime in well under a second in the end-to-end test; without it, within the poll interval. The acceptance bound is 5 seconds.
- Every open stream holds a connection and a goroutine in Studio. There is no limit on their number yet; that belongs to the security review (FEAT-005.11).
- The fleet view shows runtimes that poll a Studio. A Verdict that only reads a bundle file is not in it.
- With a long poll interval and no notification, the view is as old as the interval.
- A proxy between Verdict and Studio must pass a long-lived response without buffering. Studio sends `X-Accel-Buffering: no`; where a proxy still buffers, the runtime falls back to polling by itself.
- gRPC clients that honour proxy environment variables may need to be told not to use the proxy for a `unix:` target.
