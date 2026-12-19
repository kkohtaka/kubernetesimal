# Plan for the node pool specification

This plan belongs to the [specification of node pools](spec.md). It covers the part that the specification has so
far: the boot image of a node, the check of the image, the replacement of nodes when the image changes, and the
drain. It is based on [ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md), the
[etcd specification](../etcd/spec.md) and its code, which this part reuses, and the
[control plane specification](../controlplane/spec.md).

## Decisions

### Decided by the owner

1. **A new specification, written in parts.** Decided by the owner on 2026-12-19, as proposed. The issue asks for
   this part in the specification of node pools, which did not exist yet. Writing the whole of node pools first would hold up the boot image, which the experiment
   of [#476](https://github.com/kkohtaka/kubernetesimal/issues/476) and the image pipeline of
   [#477](https://github.com/kkohtaka/kubernetesimal/issues/477) depend on. So `docs/specs/nodepool/spec.md` starts
   with the boot image, and the rest of node pools is added to it by later revisions, with requirements numbered
   after these. The kind is called `NodePool`, after the words of the roadmap. Like `Etcd`, it is the only kind that
   users create; the Deployment, Set, and Node kinds under it are internal.
2. **`Etcd` gets the same boot source, in a revision of the etcd specification in M2.** Decided by the owner on
   2026-12-19: option A, added by the revision of the etcd specification that replaces the user `fedora`
   ([#473](https://github.com/kkohtaka/kubernetesimal/issues/473)), and `spec.imagePersistentVolumeClaimRef` is kept
   until `v1beta1`. The issue asked to decide whether `Etcd` gets it. The options were:
   - **(A, decided) Yes, in M2.** The revision that replaces the user `fedora` (ADR 0009) adds `spec.bootImage` of
     the same type to `Etcd`. `spec.imagePersistentVolumeClaimRef` stays, as the other way to say the same, and the
     two are mutually exclusive, until the promotion to `v1beta1` in M6 removes it. The base image of etcd members
     is the Ubuntu containerDisk of `quay.io/containerdisks`, pinned by digest, so the import into a
     PersistentVolumeClaim that the end-to-end tests and the sample do today goes away. The change is one
     revision, and the end-to-end tests move to the Ubuntu base image once.
   - **(B, rejected) Yes, in this specification.** It would revise an implemented specification and change the
     `Etcd` API in a pull request about node pools, and the end-to-end tests would switch their boot source now and
     their base image again in M2.
   - **(C, rejected) No.** `Etcd` keeps only the PersistentVolumeClaim, and every user of an etcd cluster keeps
     importing the containerDisk first. Two ways to name an image in one API.

### Decided while drafting

These were decided while drafting. Each one is a choice between behaviors that a user can observe, so each one is
the owner's to overrule before the specification is approved.

3. **One field, `spec.bootImage`, with exactly one of two sources (NP-001).** A union rather than two optional
   fields at the top level, so that a third source, such as a DataVolume or an image of an immutable operating
   system, can be added without a new top-level field. `bootImage` rather than `image`, so that it is not mistaken
   for a container image of a component. The names inside follow KubeVirt (`containerDisk.image`) and this API
   (`persistentVolumeClaim.name`, the existing `LocalPersistentVolumeClaimReference`).
4. **A containerDisk only by digest (NP-002).** ADR 0009 says that images are immutable and that a containerDisk is
   referenced by digest. A tag in front of the digest is allowed, because it tells a reader which version the digest
   is, and Dependabot can update a reference of the form `name:tag@sha256:...`. The container runtime pulls by the
   digest and ignores the tag.
5. **The reference may change, including its kind (NP-004).** "Immutable" is about the image behind a reference,
   not about the field: changing the field is how a user rolls out a new image.
6. **A PersistentVolumeClaim keeps working as it does for etcd (NP-011).** The virtual machine boots from an
   ephemeral volume on top of the claim, as ETCD-022 does. No DataVolume, and no copy that outlives the node.
7. **The operator checks the image before a node joins (NP-020 to NP-022).** ADR 0009 warns that a contract and a
   reference image drift apart unless something tests the contract. The check makes the core of the contract
   visible where it matters, on the image the user actually chose: a node with the wrong kubelet does not join, and
   the condition says why, instead of a `Node` that never becomes ready. It checks only what is cheap to check over
   SSH and is the most likely mistake: cgroup v2, containerd, and the versions of the kubelet and kubeadm.
8. **The kubelet and kubeadm match the version of the control plane exactly.** The issue says "of the Kubernetes
   version of the cluster". `spec.version` of a control plane cannot change before M6 (CP-006), so an exact match
   cannot strand a running node pool. M6, which upgrades the control plane first and the node image afterwards, has
   to relax the check to the version skew that Kubernetes allows. That is a revision of NP-020 in M6.
9. **A failed node is kept, and no second one is made from the same image (NP-021, NP-022).** It can be inspected,
   and a broken image does not fill the management cluster with virtual machines.
10. **Replacement adds before it removes, one node at a time (NP-031).** Surge one, unavailable zero, as ETCD-061
    does for etcd and as the defaults of a Deployment nearly do. A replacement then never lowers the capacity of the
    workload cluster, and a broken image stops at one node (NP-032), which ADR 0009 asks for. A faster rollout with a
    configurable surge can be added later.
11. **Draining evicts through the Eviction API, waits without a time limit, and skips DaemonSet and static Pods
    (NP-040 to NP-042).** This is what `kubectl drain --ignore-daemonsets --delete-emptydir-data` does, and the
    default of Cluster API, whose `nodeDrainTimeout` is unset by default. Pods that no controller owns are evicted
    too: they would be lost with the node anyway. A time limit trades a stuck rollout for a broken
    PodDisruptionBudget, which is the user's to decide, so it can be added as a field when someone asks for it.
12. **A node that is not ready is not waited on (NP-041).** Its kubelet may never confirm that a Pod has stopped,
    so waiting for Pods to terminate would stop the replacement of exactly the node that most needs it. Evicting it
    still respects PodDisruptionBudgets. This is what Cluster API does for unreachable nodes.
13. **One condition, `BootImageUpToDate` (NP-050).** It says whether the pool runs the image the user asked for, and
    if not, why. The rest of the status of a node pool comes with the revisions that add the rest of the kind. The
    condition follows the shape of the conditions of the control plane (CP-064).

## Design

### The API (NP-001 to NP-005)

A new file `api/v1alpha1/bootimage_types.go` holds the type, so that `Etcd` can use it later:

```go
// BootImage names the disk image that a virtual machine boots from. Exactly one source is set.
// +kubebuilder:validation:XValidation:rule="[has(self.containerDisk), has(self.persistentVolumeClaim)].filter(x, x).size() == 1",message="exactly one of containerDisk and persistentVolumeClaim must be set"
type BootImage struct {
    // +optional
    ContainerDisk *ContainerDiskSource `json:"containerDisk,omitempty"`
    // +optional
    PersistentVolumeClaim *LocalPersistentVolumeClaimReference `json:"persistentVolumeClaim,omitempty"`
}

type ContainerDiskSource struct {
    // +kubebuilder:validation:MaxLength=512
    // +kubebuilder:validation:Pattern=`^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[0-9a-f]{64}$`
    Image string `json:"image"`
}
```

`LocalPersistentVolumeClaimReference` already requires a non-empty name (ETCD-004), which gives NP-003. The
`NodePool` type is added with `spec.bootImage` required and `status.conditions`. The kind is registered and served
only together with the revision that adds the rest of it (see [Order of work](#order-of-work)), so that no
half-working kind is released. All validation is in the CRD, which gives NP-005.

### Booting (NP-010 to NP-014)

The internal kinds of node pools carry the `BootImage` down to the internal node object, as the etcd kinds carry
`ImagePersistentVolumeClaimRef` today. `k8s/vmi` gets `WithContainerDiskVolumeSource(image string)`, next to
`WithEphemeralVolumeSource`, and the node controller picks one by the source. A containerDisk volume is ephemeral
by nature, and a PersistentVolumeClaim is used as an ephemeral volume, which gives NP-011 and NP-012. A missing
claim is detected before the virtual machine is created, and the controller watches PersistentVolumeClaims, mapped
to the node pools that name them, for NP-013. An ephemeral volume keeps reading the claim as the backing image
of its overlay while the virtual machine runs, so the claim is in use by the Pod of the virtual machine, and the
protection of claims in use by Kubernetes keeps a deleted claim in `Terminating` until the last such Pod is gone.
That gives NP-014; the end-to-end test makes sure of it.

### Checking the image (NP-020 to NP-022)

After cloud-init has finished and before `kubeadm join`, the node controller runs one script over SSH, as the etcd
node controller runs its scripts today:

```sh
test "$(stat -fc %T /sys/fs/cgroup)" = cgroup2fs
crictl --runtime-endpoint unix:///run/containerd/containerd.sock version
kubelet --version        # "Kubernetes v1.37.0"
kubeadm version -o short # "v1.37.0"
```

The script prints one line per failed check. A failure is recorded on the internal node object and is final for
that node. The Set controller does not create another node from a template whose node has failed, which gives
NP-022. The internal node keeps its virtual machine (NP-021).

### Replacing nodes (NP-030 to NP-036)

The Deployment and Set controllers of node pools are ported from the etcd ones, which are ported from the upstream
Deployment and ReplicaSet controllers. The boot image is part of the template, so a changed image is a new Set, and
changing it back finds the existing Set again (NP-034, NP-035). The strategy is a rolling update with a surge of one
and no unavailable node (NP-031). A new node that never becomes ready stops the rollout (NP-032). The progress is
kept in the objects, not in memory, which gives NP-036. The waiting for a ready node is the readiness of the `Node`
object, read from the workload cluster with the administrator's kubeconfig.

### Draining (NP-040 to NP-043)

A small package `controller/drain` drains one node through a client of the workload cluster: cordon, list the Pods
of the node, filter out DaemonSet Pods (by owner reference) and static Pods (by the annotation
`kubernetes.io/config.mirror`), create an eviction for each, and report the Pods that are left and the ones whose
eviction was refused. It runs once per reconcile, and the controller requeues with a `RequeueError` until nothing
is left. `k8s.io/kubectl/pkg/drain` would do the same, but pulls in a large dependency for a loop of a few dozen
lines. The internal node object holds a finalizer that deletes its virtual machine only after the drain has
finished (NP-041), and the `Node` object after the virtual machine is gone (NP-043).

### Status (NP-050, NP-051)

The `NodePool` controller sets `BootImageUpToDate` from the Sets and internal nodes it owns, in the order of the
table. It watches the internal objects and requeues the drain within 30 seconds, which keeps NP-051 within a minute.

## How each requirement is tested

| Requirement | Test | How |
|---|---|---|
| NP-001 to NP-005 | envtest | Create and update `NodePool` objects with each invalid value, and check the error and the field. With no manager running, which gives NP-005. Accept a tag with a digest, a registry with a port, and a change of the kind of source (NP-004). |
| NP-010, NP-011 | envtest | The VirtualMachineInstance of a node has a containerDisk volume with exactly the reference, or an ephemeral volume on the claim, as its boot disk. |
| NP-010 | end-to-end | A node pool boots from the published node image (#477) by digest, and the node joins. |
| NP-011, NP-014 | end-to-end | Two nodes boot from the same claim; the claim is unchanged afterwards. Deleting the claim leaves the nodes running. |
| NP-012 | end-to-end | A file written on a node is gone on the node that replaces it, and the claim does not contain it. |
| NP-013 | envtest | No VirtualMachineInstance while the claim is missing; one within a minute after creating it. |
| NP-020, NP-021, NP-022 | end-to-end | A node pool on the stock Ubuntu containerDisk, which has no kubelet, gets one node that does not join, is kept, and is reported as `ImageCheckFailed`. No second virtual machine appears. |
| NP-020 | unit | The output of the script is parsed into the failed checks, for each check. |
| NP-030 to NP-036 | envtest | With a fake that marks a node ready, change the image and follow the nodes: one new before each old one goes, at most N+1, a stuck new node stops the rollout, a second change, a change back, a re-apply, and a restart of the manager. |
| NP-030, NP-031, NP-040 | end-to-end | Change the image of a node pool of two nodes from one published image to another, with a Deployment and a PodDisruptionBudget of `minAvailable: 1` on it. The Deployment never has fewer than one available Pod, and both nodes are replaced. |
| NP-040 to NP-043 | unit | The drain package against a fake clientset: which Pods are evicted, a refused eviction (429) keeps the virtual machine, a node that is not ready is not waited on, and the `Node` object is deleted last. |
| NP-050, NP-051 | envtest | Each reason of the table, and the order between them. |

Envtest has no kubelet and no KubeVirt, so the readiness of nodes and the check of the image are faked there
through the same seams as the etcd tests use, and the end-to-end tests show them for real.

## Order of work

The requirements of this part cannot be implemented on their own: a node pool needs nodes that join, and that is
the next revision of this specification. The order is:

1. Approve this part (this pull request).
2. The experiment of #476 and the image pipeline of #477, which need this part's contract but no code.
3. The revision of this specification that adds the rest of node pools: the number of nodes, the control plane
   reference, joining, and deletion.
4. Implement both together, test first: the `BootImage` type and its validation (NP-001 to NP-005) first, since
   they are self-contained, then the internal kinds and the booting, the check, the replacement, and the drain,
   each step leaving the tests passing.
5. The revision of the etcd specification in M2 adds `spec.bootImage` to `Etcd` (decision 2).

## Risks

- **Pulling a node image on a hosted runner may be slow.** The image is expected to be large. #476 measures it
  before the end-to-end tests depend on it.
- **The pattern of NP-002 may reject a valid reference.** It follows the grammar of the reference of the
  distribution project, simplified. The envtest cases include a registry with a port and a nested repository.
- **A drain without a time limit can stall a rollout forever.** NP-050 makes it visible as `DrainBlocked`.
