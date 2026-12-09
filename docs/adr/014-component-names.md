# ADR-014: Component names

- Status: Proposed
- Date: 2026-12-09
- Decision ID: D10
- Related: ADR-002
- Settled by: TODO P0-8

## Context

The README uses working names: **Studio** (control plane), **Verdict** (decision runtime), **Core** (shared evaluation library) and **Registry** (storage). Names appear in package names, container images, API paths and documentation, so they are cheap to change now and expensive later.

## Options

| Option | Notes |
|---|---|
| Keep Studio, Verdict, Core, Registry | Short and easy to say. These are common words, so they may collide with existing products and packages. |
| Descriptive names (policy-studio, policy-runtime, policy-core) | Clear and unlikely to collide, a little longer. |
| Prefixed artifact names (`policy-manager-studio`, `policy-manager-verdict`) with the short names kept in prose | Avoids collisions in packages and images while keeping the short names in documentation. |

## Decision (proposed, not yet decided)

Recommend the **third option**. Keep Studio, Verdict, Core and Registry as the names used in documentation and conversation. Prefix every published artifact (images, packages, binaries, Helm charts) with `policy-manager-`, so no artifact name depends on the short words being unique. A final brand, if one is wanted, can be chosen later without touching the architecture.

Before publishing any image or package, check that the chosen artifact names are free.

## Consequences

- Artifact names are longer than the names used in prose.
- The README and ADRs keep using the short names.

## To confirm

- Keep the short names for documentation, with prefixed artifact names.
