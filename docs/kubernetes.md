# Kubernetes: policies as cluster objects

A policy can be kept in a cluster as a `Policy` object. The operator brings every such object into Studio and writes to the object what became of it (FR-6.8, [ADR-039](adr/039-kubernetes-operator.md)).

```yaml
apiVersion: policymanager.bassemzohdy.github.io/v1alpha1
kind: Policy
metadata:
  name: maintenance-window
  namespace: policies
spec:
  document:            # the policy document, as Studio takes it, without a version
    id: maintenance-window
    scope: { kind: deployment }
    # ...
  tests:               # optional: the test cases saved with the policy
    - name: night is frozen
      input: { hourUtc: 23 }
      expect: { status: FIRED, outcome: HOLD }
```

```
$ kubectl -n policies get policies
NAME                 POLICY               PHASE       VERSION   AGE
maintenance-window   maintenance-window   Published   3         2d
```

## What the operator is

A client of two APIs. It lists and watches `Policy` objects, asks Studio to publish what each says through the same calls a person's publish makes, and patches the status of the object. It evaluates nothing, signs nothing, holds no state, and serves nothing but `/healthz` and `/readyz`.

Decisions do not pass through it and do not depend on it. Verdict gets its bundles from Studio as always. If the operator is down, objects are not brought into Studio until it is back; nothing that is already published changes.

## Install

```bash
kubectl apply -f deploy/kubernetes/crd.yaml
```

```bash
kubectl create namespace policies
```

```bash
kubectl -n policies create secret generic policy-studio --from-literal=token=<a Studio token>
```

Set the address of Studio and the image in `deploy/kubernetes/operator.yaml` (build the image with `docker build -f operator/Dockerfile -t policy-manager/operator .`), then:

```bash
kubectl apply -f deploy/kubernetes/operator.yaml
```

```bash
kubectl apply -f deploy/kubernetes/example-policy.yaml
```

The token belongs to an identity in Studio that may write and publish (the roles `author` and `publisher`).

Every setting is an option of the `operator` section of the configuration ([configuration.md](configuration.md#operator)), given to the pod as `PM_OPERATOR_*` variables.

## The status

| `status.phase` | Meaning | `Ready` |
|---|---|---|
| `Published` | Studio's latest version of the policy is what the object says. `status.version` is that version. | `True` |
| `InReview` | Studio stored a request to publish and waits for a reviewer (`status.review`). Nothing is live yet. | `False` |
| `Refused` | The object cannot be published as it is: Studio found the policy invalid, a test case fails, another object owns the policy id, or the document carries a version. `status.message` says which. | `False` |
| `Error` | Studio could not be asked. The operator tries again, with growing pauses. | `False` |

`status.observedGeneration` is the generation of the object the status is about. Wait for a change to arrive with:

```bash
kubectl -n policies wait --for=condition=Ready policy/maintenance-window --timeout=60s
```

## The same gates as a person

- Studio validates the document and runs the saved test cases. The CRD checks only that there is a document with a well-formed id; it does not know the policy format.
- **Where Studio requires a review, the object is `InReview` until a person approves in Studio.** The reviewer sees the operator's identity and the note `Kubernetes Policy <namespace>/<name>, generation <n>`. The operator cannot approve its own request.
- Every publish is in Studio's audit log with that note.

**Whoever may create or change a `Policy` object in a watched namespace can ask Studio to publish, with the operator's identity.** So:

- The shipped manifest watches one namespace, with a `Role`. Give write access to that namespace as carefully as you would give the `publisher` role in Studio.
- Watching every namespace (`kubernetes.namespace` empty) needs a `ClusterRole` that you write yourself, and makes every namespace's writers publishers. The operator warns at startup.
- If that is more trust than you want to give the cluster, require review in Studio.

## How objects and policies relate

- **The policy id is `spec.document.id`**, not the name of the object. The Kubernetes namespace means nothing to Studio; Studio's namespace is `spec.document.namespace`.
- **One policy has one object.** When two objects name the same policy id, the older one owns it and the other is `Refused`, so that two objects never take turns publishing. When the owner is deleted, the other takes over.
- **The cluster is the source.** At every pass (`operator.resync`, 5 minutes by default) the operator compares each object with Studio. A change made in Studio's editor to a policy that an object defines is replaced by the object's document, as a new version.
- **Deleting an object retires nothing.** The policy stays in Studio and stays active. Studio has no operation to retire a policy.
- **The first environment only.** Like every publish, the operator's makes the version active in Studio's first environment. Promotion is done in Studio or with `pm promote`.
- A policy that refers to another policy is refused until the other is published; the next pass tries again, so the order in which objects are created does not matter in the end.

## Limits

- **One replica.** There is no leader election. Two replicas would each ask Studio for the same thing; Studio answers the second that nothing changed, but this is not a tested way to run it.
- No Kubernetes `Event` objects are written and there are no metrics. The status and the log are what there is.
- No admission webhook: a `kubectl apply` of an invalid policy succeeds, and the object then becomes `Refused`. Check policies before applying with `pm validate` and `pm test`.
- No Helm chart.
- Shared outcome types and profiles are not objects; a policy that names a shared outcome type must carry the definition.
- The API version is `v1alpha1`: the shape of the object may still change. The group name follows the repository's address and is the owner's to settle before a first release.

## What was verified, and what was not

Verified by tests in this repository (`go test ./operator/`):

- Against a stand-in for the API server: publish on create and change, the status and its condition, nothing written when nothing changed, refusals, two objects for one policy, a change made in Studio, Studio being away, the rotation of the service account token, a watch that has to start over, deletion, one watched namespace, and review.
- **Against a real `kube-apiserver` (v1.37.4) with etcd**, when `PM_TEST_KUBE_APISERVER` and `PM_TEST_ETCD` name the binaries (CI does): Kubernetes accepts the CRD as a structural schema and every object of `operator.yaml` with strict field validation; it refuses objects the schema should refuse; the operator, authenticated as its service account and with only the `Role` of the manifest, publishes the example, sees generations as Kubernetes counts them, and is denied everything outside that role; `kubectl get` would print the columns above.

Not verified:

- **The operator has never run as a pod.** No image was built (there is no Docker here), so the `Deployment`, its probes, its security context and the mounted token were accepted by the API server as manifests and never run by a kubelet. In-cluster discovery of the API server (`KUBERNETES_SERVICE_HOST`, the mounted CA and token) is implemented and was exercised only with the same files given explicitly.
- Kubernetes versions other than 1.37.
- Behaviour with thousands of objects, and across an API server restart or a network partition.
- Managed clusters with their own admission policies (Pod Security levels, image policies).
