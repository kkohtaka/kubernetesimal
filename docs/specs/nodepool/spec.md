---
status: draft
---

# Node pools

## Purpose

A user describes a group of worker nodes of a Kubernetes cluster with one `NodePool` object, and the operator runs
them as KubeVirt virtual machines that join the cluster. This specification says what the user can rely on.

It belongs to milestone M4 of the [roadmap](../../roadmap.md), whose goal is that worker nodes join and the cluster
passes Kubernetes conformance. It is written in parts. This first part covers what a node boots from: how a
`NodePool` object names its boot image, what an image has to contain to be used as a node image, and what happens
to the nodes when the image changes. The other parts of node pools, such as how many nodes a pool has, how a node
joins the cluster, and how a pool is deleted, are added to this specification by later revisions.

## Scope

The field `spec.bootImage` of the `NodePool` kind of the API group `kubernetesimal.kkohtaka.org`, version
`v1alpha1`, and everything a user can observe as a result of setting and changing it: the image that the virtual
machine of a node boots from, the check of that image before the node joins, the replacement of the nodes when the
image changes, the drain of a node before it is removed, and the condition `BootImageUpToDate` of the `NodePool`
object.

In this specification, the **management cluster** is the cluster the operator runs in, and the **workload cluster**
is the cluster that the nodes of a node pool join.

### Out of scope

- **The rest of the `NodePool` kind.** The number of nodes, how a node pool names its control plane, how a node
  joins the workload cluster, the network plugin, how a node pool is deleted, and the rest of its status are
  specified by later revisions of this specification. Until then, the `NodePool` kind is not served, and the
  requirements below cannot be implemented on their own. The [plan](plan.md#order-of-work) says how they are
  implemented together with those revisions.
- **The `Etcd` object.** It keeps `spec.imagePersistentVolumeClaimRef` for now. That it gets the same boot image
  field is decided here, and is specified by a revision of the [etcd specification](../etcd/spec.md). See
  [The boot image of etcd members](#the-boot-image-of-etcd-members).
- **The reference node image.** The image that this repository builds, signs, and publishes, and its name, are the
  subject of [#477](https://github.com/kkohtaka/kubernetesimal/issues/477). This specification states the contract
  that the reference image and every other node image meet.
- **Verifying signatures of images.** A containerDisk is pulled like any container image, so a policy of the
  management cluster can verify it. The operator does not ([ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md)).
- **Credentials for pulling a containerDisk.** The containerDisk is pulled with the credentials that the nodes of
  the management cluster have. Pull Secrets cannot be set.
- **Following a moving tag.** The operator never changes `spec.bootImage` by itself.
- **Upgrades of the Kubernetes version.** M6 specifies them, with the mechanism of this specification.
- **Everything under [Known limitations](#known-limitations).**

## Background

[ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md) decides that the requirements on an image are a
contract, that this repository publishes a reference node image as a containerDisk on `ghcr.io`, that images are
immutable, and that a changed image reaches running nodes by replacing them when the user changes the reference.

### Images are immutable

A node image does not change after it is published, and nodes do not update their packages in place. A new image is
a new reference in `spec.bootImage`:

- a containerDisk is referenced by digest, so the same reference always pulls the same image (NP-002);
- for a PersistentVolumeClaim, a new image is a new claim with a new name. Overwriting the contents of a claim in
  place is not supported, because nothing notices it (see [Known limitations](#known-limitations)).

When the reference changes, the operator replaces the nodes, as ETCD-060 does for the members of an etcd cluster,
and drains each node before it removes it.

### The contract of a node image

These are preconditions, not requirements on the operator. When an image does not meet them, the behavior is
unspecified, except for what the check of NP-020 detects. The contract names no distribution.

**Booting**

- The image is a bootable disk image for the `amd64` architecture that boots as a KubeVirt virtual machine with the
  firmware that KubeVirt uses by default and its disk on a `virtio` bus, and runs systemd.
- A containerDisk is a container image in the layout that KubeVirt expects of a containerDisk: one disk image, in
  `qcow2` or raw format, under `/disk/`. A PersistentVolumeClaim holds the disk image as KubeVirt expects of a
  PersistentVolumeClaim that a virtual machine boots from, and can be used by several virtual machines at the same
  time.
- cloud-init runs with the NoCloud data source and applies the cloud-config that the operator gives it, including
  creating a user, writing files, and running commands.
- An SSH server runs that supports Ed25519 host keys, and starts accepting connections only after cloud-init has
  installed the host keys that the cloud-config gives it.
- `sudo` is installed.

**Running a node**

- The kernel mounts the unified cgroup hierarchy (cgroup v2) at `/sys/fs/cgroup`, and no cgroup v1 hierarchy.
- Swap is off.
- The kernel modules `overlay` and `br_netfilter` are loaded at boot, and the sysctls `net.ipv4.ip_forward` and
  `net.bridge.bridge-nf-call-iptables` are `1`.
- containerd is installed as the systemd unit `containerd.service`, enabled, and serves the CRI on
  `/run/containerd/containerd.sock` with the `systemd` cgroup driver. Its version is one that the Kubernetes version
  of the workload cluster supports.
- `kubelet` and `kubeadm` are installed, and both report the Kubernetes version of the workload cluster, the
  `spec.version` of its control plane, exactly: the same major, minor, and patch version. The kubelet is installed
  as the systemd unit `kubelet.service`, enabled, as the packages of the Kubernetes project install it.
- `crictl` is installed, and `kubeadm join` passes its preflight checks on the image without errors.
- A node does not need to download anything to start and join the cluster.

### The boot image of etcd members

The issue that asked for this specification also asked whether `Etcd` gets the same boot source. The owner decided
on 2026-12-19 that it does, as a revision of the [etcd specification](../etcd/spec.md) in M2, together with the
revision that replaces the user `fedora` with a user that the operator creates (ADR 0009,
[#473](https://github.com/kkohtaka/kubernetesimal/issues/473)). That revision adds `spec.bootImage` of the same type
to `Etcd`, next to `spec.imagePersistentVolumeClaimRef`, which is kept until the API is promoted to `v1beta1`. The base image that etcd members boot is a containerDisk of
`quay.io/containerdisks` (ADR 0009), which the end-to-end tests and the sample today import into a
PersistentVolumeClaim first. With a containerDisk as the boot source that step goes away. Doing it in M2, not here,
keeps this specification free of changes to an implemented specification, and keeps the move of etcd members to the
Ubuntu base image a single change. The [plan](plan.md#decided-by-the-owner) records the options.

### Terms

- The **control plane of a node pool** is the `ControlPlane` object of the workload cluster. How a node pool names it
  is specified by a later revision.
- A **node** is one virtual machine of a node pool, together with the `Node` object under which it appears in the
  workload cluster once it has joined.
- The **image of a node** is the value of `spec.bootImage` from which the operator created the node.
- A node **boots from `spec.bootImage`** when its image is equal to the current `spec.bootImage`: the same kind of
  source, and the same reference.
- A node is **ready** when it has passed the check of NP-020 and its `Node` object in the workload cluster has the
  condition `Ready` with the status `True`.
- The **desired number of nodes** is the number of nodes that the node pool asks for. How it is set is specified by
  a later revision.
- An **old node** is a node that does not boot from `spec.bootImage`, and a **new node** is one that does.
- **Draining** a node is what NP-040 to NP-043 describe.

## Requirements

Unless a requirement says otherwise, "the node pool" is the one of a `NodePool` object, and all objects of the
management cluster are in the namespace of that object.

### The API

- **NP-001**: Creating or updating a `NodePool` object is rejected when `spec.bootImage` is missing, or does not set
  exactly one of `containerDisk` and `persistentVolumeClaim`. The error names the field `spec.bootImage`.
- **NP-002**: Creating or updating a `NodePool` object is rejected when `spec.bootImage.containerDisk.image` is not a
  container image reference by digest: a repository, optionally followed by `:` and a tag, followed by `@sha256:`
  and 64 lower-case hexadecimal digits, such as
  `ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261219@sha256:<64 digits>`. A reference by tag alone, such as
  `quay.io/containerdisks/ubuntu:26.04`, is rejected. The error names the field.
- **NP-003**: Creating or updating a `NodePool` object is rejected when `spec.bootImage.persistentVolumeClaim.name`
  is missing or empty. The error names the field.
- **NP-004**: Updating a `NodePool` object may change `spec.bootImage` to any value that NP-001 to NP-003 accept,
  including from one kind of source to the other.
- **NP-005**: The rejections of NP-001 to NP-003 also apply while the operator is not running.

### Booting

- **NP-010**: When `spec.bootImage` names a containerDisk, the virtual machine of a node boots from the image of that
  reference, pulled by its digest.
- **NP-011**: When `spec.bootImage` names a PersistentVolumeClaim, the virtual machine of a node boots from a copy of
  the image in that PersistentVolumeClaim. The operator does not write to that PersistentVolumeClaim, and several
  nodes use it at the same time.
- **NP-012**: What a node writes to its boot disk is not written back to the containerDisk or the
  PersistentVolumeClaim, and is lost when the node is removed.
- **NP-013**: While the PersistentVolumeClaim that `spec.bootImage` names does not exist, the operator creates no
  node from it. Within one minute after the PersistentVolumeClaim is created, the operator continues, without any
  change to the `NodePool` object.
- **NP-014**: Deleting the PersistentVolumeClaim that `spec.bootImage` names, or that the image of an old node names,
  does not stop, restart, or remove nodes that already exist.

### Checking the image

- **NP-020**: Before a node joins the workload cluster, the operator checks in its virtual machine that `/sys/fs/cgroup`
  is a cgroup v2 file system, that containerd answers on `/run/containerd/containerd.sock`, and that `kubelet
  --version` and `kubeadm version` report the `spec.version` of the control plane of the node pool. A node that
  fails any of these checks does not join the workload cluster and is not ready.
- **NP-021**: A node that fails the check of NP-020 is kept, so that its virtual machine can be inspected, until it
  is removed because `spec.bootImage` changes or for another reason that this specification names.
- **NP-022**: While a node from an image has failed the check of NP-020, the operator creates no further node from
  that image.

### Replacing nodes when the image changes

- **NP-030**: When `spec.bootImage` changes, the operator replaces every old node with a new one. When it has
  finished, the node pool has the desired number of nodes again, all of them new.
- **NP-031**: During the replacement the operator creates a new node and waits until it is ready before it starts to
  drain an old one. The node pool never has fewer ready nodes than the desired number because of the replacement,
  and never more than the desired number plus one nodes.
- **NP-032**: When a new node does not become ready, whether because its image cannot be pulled, its
  PersistentVolumeClaim does not exist, it fails the check of NP-020, or its `Node` never becomes ready, the operator
  removes no old node. The old nodes keep running until `spec.bootImage` changes again.
- **NP-033**: When `spec.bootImage` changes again while a replacement is in progress, the node pool ends up with the
  desired number of nodes that all boot from the latest `spec.bootImage`. A node from an intermediate image that is
  not ready yet is removed without waiting for it to become ready.
- **NP-034**: A node that boots from `spec.bootImage` is not replaced. In particular, when `spec.bootImage` is
  changed back to the image of nodes that still exist, those nodes are kept.
- **NP-035**: An update of a `NodePool` object that leaves `spec.bootImage` as it is, such as applying the same
  manifest again, replaces no node.
- **NP-036**: When the operator restarts during a replacement, it continues the replacement. Nodes that already boot
  from `spec.bootImage` are kept.

### Draining a node

These requirements apply whenever the operator removes a node that has joined the workload cluster, whether in a
replacement or for another reason that a later revision names.

- **NP-040**: Before the operator deletes the virtual machine of a node, it marks the `Node` object unschedulable, and
  evicts every Pod on the node through the Eviction API of the workload cluster, except Pods that a DaemonSet owns
  and static Pods. A Pod that a PodDisruptionBudget protects is evicted only when the PodDisruptionBudget allows it.
- **NP-041**: The operator deletes the virtual machine of a node only after every Pod that NP-040 evicts is gone from
  the node. When the `Node` object does not have the condition `Ready` with the status `True`, the operator deletes
  the virtual machine once every such Pod has been accepted for eviction, without waiting for the Pods to terminate.
- **NP-042**: When an eviction is refused, the operator tries again, and does not delete the virtual machine. There
  is no time limit: a node whose Pods cannot be evicted stays until they can, or until the user changes what blocks
  them.
- **NP-043**: After the virtual machine of a node is gone, the operator deletes its `Node` object from the workload
  cluster.

### Status

- **NP-050**: The condition `BootImageUpToDate` of the `NodePool` object is `True` when the node pool has the desired
  number of nodes, and every node boots from `spec.bootImage` and is ready. Otherwise it is `False`, with one of these
  reasons:

  | Reason | When |
  |---|---|
  | `PersistentVolumeClaimNotFound` | The PersistentVolumeClaim that `spec.bootImage` names does not exist. The message names it. |
  | `ImageCheckFailed` | A node from `spec.bootImage` has failed the check of NP-020. The message names the node and each check that failed. |
  | `DrainBlocked` | The last eviction of a Pod on a node that is being drained was refused. The message names the node and the Pods. |
  | `NewNodeNotReady` | A new node exists that is not ready, and none of the reasons above applies. The message names the node. |
  | `Replacing` | None of the reasons above applies. |

  When several of the first four reasons apply, the first one in the table is reported.
- **NP-051**: The condition `BootImageUpToDate` changes within one minute after what it reports changes.

## API changes

A new kind `NodePool` in `kubernetesimal.kkohtaka.org/v1alpha1`. This specification adds only the field below to
it; the later revisions of this specification add the rest of the kind and are listed there.

- `spec.bootImage` (required): the image that the virtual machines of the nodes boot from. Exactly one of:
  - `containerDisk.image` (string, required in `containerDisk`): a container image reference by digest, as NP-002
    says. At most 512 characters.
  - `persistentVolumeClaim.name` (string, required in `persistentVolumeClaim`, not empty): the name of a
    PersistentVolumeClaim in the namespace of the `NodePool` object. The type is the `LocalPersistentVolumeClaimReference`
    that `Etcd` already uses.
- `status.conditions` gets the condition type `BootImageUpToDate`, with the reasons of NP-050.

All validation is declarative: an OpenAPI pattern for the reference, and a CEL rule for "exactly one of". The type
of `spec.bootImage` is defined once, so that the revision of the etcd specification can add it to `Etcd` unchanged.

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: NodePool
spec:
  bootImage:
    containerDisk:
      image: ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261219@sha256:<64 digits>
---
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: NodePool
spec:
  bootImage:
    persistentVolumeClaim:
      name: node-image-v1-37-0-20261219
```

## Permission changes

None in the management cluster. The operator already creates VirtualMachineInstances and reads
PersistentVolumeClaims, and a containerDisk volume needs no other permission. Draining acts in the workload cluster,
through the credentials of its administrator that the operator holds for the control plane (CP-052). There it
updates and deletes `Node` objects, lists Pods, and creates evictions of Pods.

## Known limitations

These are true of the operator, are not requirements, and are not changed by this specification. Nobody should rely
on them staying this way.

- When the contents of a PersistentVolumeClaim are overwritten in place, or the claim is deleted and created again
  under the same name with other contents, the operator does not notice. No node is replaced, and nodes that are
  created afterwards boot the new contents, so the node pool runs two images. Use a new claim with a new name.
- The check of NP-020 covers only what it lists. An image that passes it and misses another item of the contract may
  still fail to join or to run Pods.
- A node pool whose user never changes `spec.bootImage` keeps running an old image. The operator does not warn about
  it.
- Nothing prevents a user from updating packages inside the virtual machine of a node. Such a node is outside what
  the operator and CI test.
- A drain has no time limit (NP-042), so a PodDisruptionBudget that never allows an eviction stops a replacement
  until the user changes it.

## Open questions

None. The decisions that were taken while drafting are listed in the [plan](plan.md#decisions), so that they can be
overruled.
