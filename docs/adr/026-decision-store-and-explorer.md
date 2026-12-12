# ADR-026: Decision records are shipped to a store in Studio, kept for a retention, and explored there

- Status: Proposed (written 2026-12-11 under FEAT-006.4; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D22
- Related: ADR-002, ADR-012, ADR-015, ADR-021, ADR-023, ADR-024, FR-2.16, FR-5.1, FR-5.2, FR-5.3, FR-5.4, FR-5.5
- Settled by: FEAT-006.4, FEAT-006.5

## Context

Verdict writes one record per decision to stdout (FR-5.1), asynchronously and with redaction (FR-5.2, FR-5.3). FR-5.4 asks for shipping to a store with retention, FR-2.16 for an explorer with filters and the trace of each decision, and FR-5.5 (what-if) will replay stored inputs.

Forces:

- A decision must never wait for logging, and Verdict must keep answering while Studio is away (ADR-002).
- The quickstart is Studio, Verdict and PostgreSQL. A feature that needs another system to try is a feature few try.
- Decision records are many, and they hold request inputs.
- Runtimes already talk to Studio with a key per environment, and tell it who they are (ADR-021).

## Options considered

1. **Leave shipping to a log collector** that reads stdout, and build the explorer on an external store. No code in Verdict, but nothing to explore out of the box, and the what-if replay would depend on a system we do not choose.
2. **Verdict writes to the store itself** (a database or object storage). Gives the data plane credentials and a dependency it does not have today.
3. **Verdict ships batches over HTTP to Studio, which stores them behind its store port.** Chosen.

## Decision

**Verdict can ship its decision records to Studio, which keeps them in the Registry store for a configured retention and shows them in the UI.** Both sides are off by default.

Verdict (`verdict.decisionLog.ship`):

- The shipper is a second decision sink behind the decision log's writer. Records reach it off the decision path and already redacted, and stdout keeps working as before.
- It has its own bounded buffer of 10,000 records. Records are sent in batches (`batchSize`, at most 512 KiB, at least every `interval`) to `POST /v1/decisions`, with the key and the environment of bundle synchronization and the instance id.
- A batch the store cannot take now is tried again with growing pauses of up to 30 seconds, while new records wait in the buffer; what does not fit is dropped and counted. A batch the store refuses as malformed is dropped. At shutdown each buffered batch gets one attempt, and none after the first that fails.
- Every record now carries an `id`, unique per record, so that the store takes a record once however often it is sent.
- Metrics: `verdict_decision_shipped_total`, `verdict_decision_ship_dropped_total{reason}`, `verdict_decision_ship_failures_total`.

Studio (`studio.decisions`):

- `POST /v1/decisions` belongs to the bundle endpoint: the same switch, key and environment rules. Each record is checked and bounded by itself; a bad one is counted as rejected and the rest of the batch is stored. The record is kept as sent, next to the columns that are filtered on.
- The store is a part of the store port, written outside the Registry's update lock like the fleet, so shipping never waits for a publish. PostgreSQL keeps one row per record in `pm_decisions`; the in-memory store keeps the newest 100,000.
- Records older than `retention` (30 days by default), counted from the time of the decision, are removed in the background.
- `GET /v1/decisions` lists summaries newest first, filtered by policy, environment, status, outcome, shadow, differs and time, and pages with `before`. `GET /v1/decisions/{id}` returns one with its input, output and trace. The UI has a Decisions page on top of both.
- Reading needs the permission `audit`, because records hold request inputs. A role limited to a namespace reads the decisions of the policies of that namespace, one policy at a time.

What-if replay (FR-5.5, FEAT-006.5) reads from this store:

- `POST /v1/policies/{id}/replay` evaluates a version, the saved draft or an unsaved document against the inputs of the newest stored decisions of the policy (1,000 by default, 5,000 at most) and reports those whose status or outcome would differ from what the caller received. It runs in Studio with the Core that Verdict runs, and stores nothing.
- The comparison is with the answers that were given, so the records of shadow versions are left out. Replaying a shadow version is how it is compared with live traffic beyond what Verdict logged at the time.
- A decision without a recorded input, or with a redacted value in its input or outcome, cannot be replayed faithfully and is counted as skipped.
- It needs the permission `audit`, like reading the decisions.

## Consequences

- The explorer works with the three processes of the quickstart, and the what-if replay (FR-5.5) has its inputs in a known place.
- Shipping is best effort by design. During an outage of Studio longer than the buffer holds, records are lost from the store; they are still on stdout. The store is for exploring and comparing, and it is not an audit trail of every decision.
- PostgreSQL is not a log store. One row per decision is fine for thousands of decisions a second for days, not for sustained high volume for months. The retention bounds the table; the port (ADR-015) is where another store would go.
- Whoever holds a bundle key can write records for its environment, as it can already write fleet reports. The records are bounded in size and in age, and not in number.
- Inputs reach Studio's database. `verdict.decisionLog.includeInput: false` and the policy's `log.redact` keep data out, as they do for stdout.
- Removing a record after the retention is a hard delete. Backups keep it as long as backups are kept.

## Open points for the owner

- Whether reading decisions should have a permission of its own instead of sharing `audit`.
- Whether a limit on the number of stored records, or sampling in Verdict, is wanted before production use.
- Whether a second store adapter (object storage or a column store) is in scope for Phase 3 or later.
