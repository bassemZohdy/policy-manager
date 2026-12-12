# Scale and ecosystem: how the parts fit

Phase 5 added five parts around Studio and Verdict. None of them decides anything, and none of them is a second way to change a policy. This guide says what each is for, how they connect, and what has not been verified.

| Part | What it is for | Guide | Decision record |
| --- | --- | --- | --- |
| Bundle mirror | Runtimes in another region get bundles from a relay near them, and keep getting the last one while Studio is away. | [mirror.md](mirror.md) | [ADR-036](adr/036-bundle-mirror.md) |
| Client SDKs | An application asks a Verdict for a decision from Go, Python, TypeScript or Java. | [sdk/README.md](../sdk/README.md) | [ADR-037](adr/037-client-sdks.md) |
| GitOps | A directory of policies in Git is published by the pipeline with `pm sync`. | [gitops.md](gitops.md) | [ADR-038](adr/038-gitops-sync.md) |
| Kubernetes operator | A `Policy` object in a cluster is published, and its status says what became of it. | [kubernetes.md](kubernetes.md) | [ADR-039](adr/039-kubernetes-operator.md) |
| Feedback analytics | Studio reports what the rules did, where shadow versions disagreed, and what people overrode. | [analytics.md](analytics.md) | [ADR-040](adr/040-feedback-analytics.md) |

All five decision records are Proposed: they describe what was built and wait for the owner's acceptance.

## The picture

```
 Git ── pm sync ──┐
                  ├──▶ Studio API ──▶ validation, tests, constraints, review ──▶ version ──▶ signed bundle
 Policy object ───┘        ▲                                                                    │
   (operator)              │                                                              ┌─────┴─────┐
 Editor (UI) ──────────────┘                                                              ▼           ▼
                                                                                       Verdict      mirror ──▶ Verdict
 Application ── SDK ──▶ Verdict                                                           │           (another region)
                                                                                          │
 Studio ◀── decision records (direct, or passed on by the mirror) ───────────────────────┘
   └── analytics: a report for the people who write policies
```

## Three ways in, one path to a version

A policy reaches Studio from the editor, from Git, or from a Kubernetes object. All three use Studio's management API, so each change is validated, runs the saved test cases, meets the constraints of its namespace, and waits for review where review is required. The pipeline and the operator are identities with roles like any person, and neither can approve what it asked for.

Choose one source per policy. `pm sync` and the operator both replace a draft that somebody saved in the editor, and say so. Neither retires a policy because a file or an object is gone. Both publish to the first environment only; promotion is a separate step with its own review.

Use `pm sync` when policies live in a repository and a pipeline runs on merge. Use the operator when a team keeps a policy next to the workload it guards and wants the result in `kubectl get policies`. They share one client package (`studioclient`) and behave the same way towards Studio.

## Two ways out to a runtime

A Verdict syncs from Studio, or from a mirror that syncs from Studio. The bundle is the same signed bundle either way; the mirror holds no signing key and cannot change it. Rollouts, change notifications, fleet reports and decision records pass through the mirror. While Studio is away the mirror serves the last bundle it kept, and decision records wait in the runtimes.

## One way to ask

An SDK sends a request to a Verdict over HTTP and returns the decision or an error, never both. It does not evaluate, cache or retry. All four SDKs run the policy conformance vectors against a running Verdict in one harness (`sdk/harness_test.go`). To decide inside a Go process without a network call, use the in-process library ([embedding.md](embedding.md)).

## The way back

Runtimes send decision records to Studio. From these, Studio shows single decisions, replays their inputs against another version, and reports per rule how often it decided. A person can record on a decision that somebody decided otherwise. The report is read by the people who write the policy. It changes nothing: a change goes in through one of the three ways above.

Analytics need decision records, so a region behind a mirror must leave the mirror's forwarding of records on, or ship records to Studio directly.

## Configuration at a glance

| Component | Prefix | Guide |
| --- | --- | --- |
| Studio | `PM_STUDIO_*` | [configuration.md](configuration.md) |
| Verdict | `PM_VERDICT_*` | [configuration.md](configuration.md) |
| Mirror | `PM_MIRROR_*` | [configuration.md](configuration.md), [mirror.md](mirror.md) |
| Operator | `PM_OPERATOR_*` | [configuration.md](configuration.md), [kubernetes.md](kubernetes.md) |

`pm sync` takes the address of Studio and a token from its flags and environment ([cli/README.md](../cli/README.md)). The SDKs take the address of a Verdict and an optional API key in code.

## What was verified

`bash .todo/check.sh` runs all of the following. Some need a tool to be present and are skipped without it; CI provides them.

- Mirror: with a real Studio and real Verdicts in one process, and against a steerable upstream.
- SDKs: each SDK's own tests, and the conformance vectors through every SDK against a running Verdict (`PM_SDK_REQUIRE=all` makes a missing toolchain a failure).
- GitOps: `pm sync` against a real Studio, including a publish that goes through review, and the commit as the note.
- Operator: against a stand-in for the API server, and against a real `kube-apiserver` 1.37 with etcd when `PM_TEST_KUBE_APISERVER` and `PM_TEST_ETCD` name the binaries.
- Analytics: with the memory store and PostgreSQL, and in the browser test of the UI against a real Verdict that ships its records.

## What was not verified

- **No container image was built or run.** There was no Docker daemon where this was developed. The Dockerfiles of the mirror and the operator are checked for form only, and the Compose quickstart was not started.
- **The CI workflow has not been seen running.** It was written and extended alongside the code, including the `kubernetes` job.
- **The operator has never run as a pod**, and only Kubernetes 1.37 was tested.
- **The mirror has not run across regions**, behind a load balancer, or with a long outage of Studio.
- **No SDK is published to a package registry.** Names such as the Java package `io.github.bassemzohdy.policymanager` and the CRD group `policymanager.bassemzohdy.github.io` are proposals.
- **Analytics were not run on a large store.** A report reads up to 50,000 records when asked; its cost on PostgreSQL with months of decisions was not measured.
- **Records of older runtimes** do not name the rule that decided; the report attributes them only when one rule fired.

## Open points for the owner

Each decision record ends with its own list. The ones that affect how the parts fit:

- Whether Studio should have an operation to retire a policy, which `pm sync` and the operator could then drive.
- Whether a decision should carry an id that the caller receives, so that a system outside Studio can record an override.
- Whether and where to publish the SDKs, and under which names.
- Whether the operator needs leader election for more than one replica.
