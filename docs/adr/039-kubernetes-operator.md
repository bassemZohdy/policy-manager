# ADR-039: A Kubernetes operator that is a client of Studio

- Status: Proposed (written 2026-12-11 under FEAT-008.5; acceptance is the owner's decision)
- Date: 2026-12-11
- Decision ID: D35
- Related: ADR-002, ADR-007, ADR-020, ADR-025, ADR-038, FR-2.15, FR-6.7, FR-6.8
- Settled by: FEAT-008.5

## Context

FR-6.8 asks for a Kubernetes CRD and an operator. Teams that run on Kubernetes keep configuration as objects, applied by their delivery tooling, and expect a status on each object. Studio remains where a policy becomes a version (ADR-038 took the same position for Git).

Forces:

- One path to a published version, with every gate on it.
- Write access to objects in a cluster is granted differently, and often more widely, than the right to publish policy.
- The usual Kubernetes client libraries are a large dependency tree for a program that needs three calls.
- The product's decision path must not depend on the cluster's control plane.

## Options considered

1. **Verdict reads Policy objects itself.** No Studio in the path: no validation gate, no test cases, no review, no signature, no versions. Rejected.
2. **An operator that builds and serves bundles.** A second control plane with a second signing key. Rejected for the same reason as a mirror that signs (ADR-036).
3. **An operator that asks Studio to publish, through Studio's API.** Chosen.
4. For the client: **client-go and controller-runtime**, or **the REST API directly**. The second was chosen: list, watch and a status patch on one resource, about 250 lines, no new dependency.

## Decision

- A namespaced custom resource `Policy` (`policymanager.bassemzohdy.github.io/v1alpha1`) carries a policy document and optionally its test cases. Its schema checks that there is a document with a well-formed id, and preserves the rest: Studio validates policies, the cluster stores them.
- The operator is a fourth configured component (`operator`, ADR-007). It lists and watches Policy objects in one namespace or in all, and for each calls `studioclient.Apply`, the same code as `pm sync`. It holds no state.
- The result is written to the status subresource: a phase (`Published`, `InReview`, `Refused`, `Error`), the version, the review, a message, and a `Ready` condition. The status is patched only when it changes.
- The policy id is the document's id. One policy has one object: the oldest object that names an id owns it, the others are refused.
- The cluster is the source for the policies it defines: a periodic pass compares every object with Studio and publishes the object's document again when Studio differs. The same pass notices approved reviews and retries what was refused.
- Deleting an object retires nothing.
- The operator's identity in Studio is an ordinary one. Review applies to it and it cannot approve its own requests.
- The shipped manifest watches one namespace with a namespaced role, one replica, no leader election.
- The Kubernetes API is called directly over HTTP: paged list, watch with bookmarks, merge patch of the status, the service account token read for every request.

## Consequences

- Nothing in the decision path changes, and nothing breaks when the operator is away.
- Who may write Policy objects in a watched namespace may publish, within what Studio's gates allow. This is stated in the guide and in a startup warning for the all-namespaces mode; review in Studio is the control for clusters where that is too much.
- An invalid policy is accepted by `kubectl apply` and refused a moment later in the status, because there is no admission webhook.
- Without client-go there is no informer cache, no leader election and no event recorder. The operator handles what it needs (resume, 410 Gone, backoff) itself, and that code is this project's to maintain.
- Two sources for one policy (an object and Studio's editor, or an object and a Git directory) fight, and the periodic pass makes the object win. One source per policy is the rule, as in ADR-038.

## Verification

Tested against an API server stand-in in the ordinary test run, and against a real kube-apiserver with etcd where the binaries are provided (CI). Not run as a pod: no image was built and no kubelet was involved. `docs/kubernetes.md` lists both.

## Open points for the owner

- The API group. It follows the repository's address; a group under a domain the project owns would be usual, and it cannot be changed after objects exist.
- Whether an admission webhook that validates with Core is wanted, so that an invalid policy is refused at `kubectl apply`.
- Whether deleting an object should do something in Studio once Studio can retire a policy.
- Whether to adopt client-go if leader election or events are wanted.
