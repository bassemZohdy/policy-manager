# ADR-001: Record architecture decisions

- Status: Accepted
- Date: 2026-12-09
- Related: all records

## Context

Phase 0 depends on a number of open decisions, and the implementation will be done over many sessions by people and tools that do not share memory. The reasoning behind a decision has to live in the repository, next to the code, or it is lost.

## Decision

- Keep architecture decision records in `docs/adr/` as Markdown, one decision per file, named `NNN-short-title.md`.
- Use the format described in [README.md](README.md): status, date, related decision IDs, Context, Decision, Consequences, Alternatives considered.
- Statuses are Proposed, Accepted, Superseded by ADR-NNN and Deprecated.
- A Proposed record for an open decision lists its options, the criteria, a recommendation, and what the owner has to confirm. It does not claim the decision is made.
- An Accepted record is not rewritten. If the decision changes, write a new record that supersedes it.
- Keep the index in `docs/adr/README.md` up to date in the same commit as any change to a record.

## Consequences

- A small amount of writing per decision.
- Every open question from the README has a place where the options and the outcome are recorded.
- A reviewer, or a new session, can see why something is the way it is.

## Alternatives considered

- Decisions only in the README. It would grow without bound and mix requirements with reasoning.
- A wiki or issue tracker. The reasoning would live apart from the code and could drift or disappear.
