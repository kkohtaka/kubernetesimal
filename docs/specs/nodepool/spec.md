---
status: approved
---

# Node pools

## Purpose

A user describes a group of worker nodes of a Kubernetes cluster with one `NodePool` object, and the operator runs
them as KubeVirt virtual machines that join the cluster. This specification says what the user can rely on.

It belongs to milestone M4 of the [roadmap](../../roadmap.md), whose goal is that worker nodes join and the cluster
passes Kubernetes conformance. It was written in two parts. The first part covers what a node boots from: how a
`NodePool` object names its boot image, what an image has to contain to be used as a node image, and what happens
to the nodes when the image changes. The second part
([issue #521](https://github.com/kkohtaka/kubernetesimal/issues/521)) covers the rest of the kind: how many nodes a
pool has, how it names its control plane, how a node joins, how the size changes, what happens to a node whose
virtual machine is lost, how a pool is deleted, the rest of its status, and objects with expected names that the
operator does not own. The two parts are approved together.

Milestone M6 revises it for upgrades of the Kubernetes version
([issue #739](https://github.com/kkohtaka/kubernetesimal/issues/739)): a node no longer has to have the exact
version of its control plane. Nodes of the minor version before that of the control plane keep running and can
still be added, and a node whose version is ahead of its control plane waits until the control plane has arrived,
so that an upgrade replaces the nodes only after the control plane. What an upgrade of a whole cluster is, is in the
[specification of upgrades](../upgrade/spec.md). Since this revision the specification is `approved` again, until
[issue #741](https://github.com/kkohtaka/kubernetesimal/issues/741) has implemented it.

Milestone M7 revises it for the CNI plugin `portmap`
([issue #852](https://github.com/kkohtaka/kubernetesimal/issues/852)). With `Cilium` as the network plugin of the
control plane, Cilium chains `portmap` to serve host ports, and a node without its binary starts no Pod, while it stays
`Ready` and nothing says why ([ADR 0022](../../adr/0022-host-ports-with-cilium-through-the-portmap-plugin.md)).
Physical machines that join in M7 may not have the binary, so the check before a node joins looks for it (NP-146 to
NP-148), and the contract of a node image names the CNI plugins. Since this revision the specification is `approved`
again, until the implementation of issue #852 is merged.

## Scope

The `NodePool` kind of the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, and everything a user can
observe as a result of creating, changing, and deleting one: its specification and status, the virtual machines of
its nodes and the image they boot from, the check of that image, how a node joins the workload cluster, the
replacement of the nodes when the image changes, changing the number of nodes, the drain of a node before it is
removed, the replacement of a node whose virtual machine is lost, deleting a node pool, and the objects that the
operator creates for a node pool in the management cluster and in the workload cluster.

In this specification, the **management cluster** is the cluster the operator runs in, and the **workload cluster**
is the cluster that the nodes of a node pool join.

### Out of scope

- **The network plugin.** The user installs it in the workload cluster (#495 D8). Until a network plugin runs there,
  nodes join but do not become ready, see [Known limitations](#known-limitations). kube-proxy, cluster DNS, and the
  tunnel are the control plane's ([specification of control planes](../controlplane/spec.md)).
- **The `Etcd` object.** That it gets the same boot image field is decided here, and is specified by a revision of
  the [etcd specification](../etcd/spec.md). See [The boot image of etcd members](#the-boot-image-of-etcd-members).
- **The reference node image.** The image that this repository builds, signs, and publishes, and its name, are the
  subject of [#477](https://github.com/kkohtaka/kubernetesimal/issues/477). This specification states the contract
  that the reference image and every other node image meet.
- **Verifying signatures of images.** A containerDisk is pulled like any container image, so a policy of the
  management cluster can verify it. The operator does not ([ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md)).
- **Credentials for pulling a containerDisk.** The containerDisk is pulled with the credentials that the nodes of
  the management cluster have. Pull Secrets cannot be set.
- **Following a moving tag.** The operator never changes `spec.bootImage` by itself.
- **Upgrades of the Kubernetes version as a whole.** The [specification of upgrades](../upgrade/spec.md) says what
  a user does and in which order the layers move, and the
  [specification of control planes](../controlplane/spec.md) how the version of a control plane changes (CP-260 to
  CP-274). This specification says which nodes join a control plane of which version (NP-020, NP-140 to NP-145).
- **Nodes that are more than one minor version behind their control plane.** Kubernetes allows a kubelet to be up
  to three minor versions older than the API server. The operator adds only nodes of the minor version of the
  control plane and of the one before it (NP-020).
- **Settings of the nodes.** The size of the virtual machines, labels and taints of the `Node` objects, settings of
  the kubelet other than those of the control plane (CP-152), a login password, and placement of the virtual machines
  on the nodes of the management cluster cannot be set.
- **Remediation of unhealthy nodes.** A node whose virtual machine runs is not replaced because its `Node` object is
  not ready (NP-102).
- **Autoscaling.** The number of nodes is the one in `spec.replicas`. The kind has no scale subresource (#495 D1).
- **Cluster API.** Nothing of Cluster API is installed, imported, or required (#495 D1).
- **Everything under [Known limitations](#known-limitations).**

## Background

[ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md) decides that the requirements on an image are a
contract, that this repository publishes a reference node image as a containerDisk on `ghcr.io`, that images are
immutable, and that a changed image reaches running nodes by replacing them when the user changes the reference.

The owner decided on 2026-12-22, in the breakdown of M4 ([#495](https://github.com/kkohtaka/kubernetesimal/issues/495)),
that kubernetesimal builds its own node pools without Cluster API (D1), that a node joins with `kubeadm join` and a
short-lived bootstrap token that the operator creates, run by the operator over SSH after the check of the image
(D3), that the internal kinds get controllers ported from the etcd ones (D14), and that the kubelet and kubeadm of a
node match the version of the control plane exactly (D16). The revision of issue #739 replaces D16, which decision 8
of the [plan](plan.md#decisions) had foreseen: the
[version skew policy](https://kubernetes.io/releases/version-skew-policy/) of Kubernetes says that a kubelet "must
not be newer than `kube-apiserver`" and "may be up to three minor versions older", states every rule in minor
versions, and has no rule about patch versions. The experiment of
[#738](https://github.com/kkohtaka/kubernetesimal/issues/738#issuecomment-8184019683) showed what the exact match
does to an upgrade: with the control plane at the new version, a pool of the old image could not add a node, and
with the image changed first, the first new node failed the check for good and the pool stayed stuck after the
control plane had arrived. The control plane offers a joining node what the
[specification of control planes](../controlplane/spec.md) says in CP-110 to CP-156: bootstrap tokens, the signing
of the certificates of kubelets, ranges of Pod addresses, and the objects that `kubeadm join` reads.

### What a node pool needs from its environment

These are preconditions, not requirements. When one does not hold, the behavior is unspecified.

- KubeVirt runs in the management cluster, and its virtual machines are attached to the Pod network of the
  management cluster, as the virtual machines of etcd members are.
- The virtual machines of the nodes resolve the names of the Services of the management cluster through the name
  servers that the Pod network gives them, and reach the Service of the API server of the control plane (CP-050).
  The Pods of the management cluster, the operator's among them, reach the virtual machines on port 22.
- The `spec.podCIDR` and `spec.serviceCIDR` of the control plane overlap neither the Pod nor the Service addresses of
  the management cluster. Issue #508 found that a workload cluster whose ranges overlap those of the management
  cluster does not work.
- The node image meets [the contract of a node image](#the-contract-of-a-node-image).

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
  creating a user, setting the host name, writing files, and running commands.
- An SSH server runs that supports Ed25519 host keys, and starts accepting connections only after cloud-init has
  installed the host keys that the cloud-config gives it.
- `sudo` and `bash` are installed.

**Running a node**

- The kernel mounts the unified cgroup hierarchy (cgroup v2) at `/sys/fs/cgroup`, and no cgroup v1 hierarchy.
- Swap is off.
- The kernel modules `overlay` and `br_netfilter` are loaded at boot, and the sysctls `net.ipv4.ip_forward` and
  `net.bridge.bridge-nf-call-iptables` are `1`.
- containerd is installed as the systemd unit `containerd.service`, enabled, and serves the CRI on
  `/run/containerd/containerd.sock` with the `systemd` cgroup driver. Its version is one that the Kubernetes version
  of the workload cluster supports.
- `kubelet` and `kubeadm` are installed, and both report the same Kubernetes version. Its minor version is the one
  of the version that the control plane of the workload cluster is at, or the one before it; its patch version need
  not be that of the control plane (NP-020). An image whose version is one minor version ahead of the control plane
  is used once the control plane has arrived (NP-140). The kubelet is installed as the systemd unit
  `kubelet.service`, enabled, as the packages of the Kubernetes project install it.
- `crictl` is installed, and `kubeadm join` passes its preflight checks on the image without errors.
- The CNI plugins that the package `kubernetes-cni` of the Kubernetes project installs are in `/opt/cni/bin`, as that
  package installs them, in a version that supports version `1.0.0` of the CNI specification. The package of the
  kubelet of the Kubernetes project depends on it, so an image that installs the kubelet from those packages has them.
  Among them is `portmap`, which Cilium chains when the network plugin of the control plane is `Cilium` (CP-203), and
  which the check of NP-146 looks for then.
- A node does not need to download anything to start and join the cluster.

### The boot image of etcd members

The issue that asked for this specification also asked whether `Etcd` gets the same boot source. The owner decided
on 2026-12-19 that it does, as a revision of the [etcd specification](../etcd/spec.md) in M2, together with the
revision that replaces the user `fedora` with a user that the operator creates (ADR 0009,
[#473](https://github.com/kkohtaka/kubernetesimal/issues/473)). That revision adds `spec.bootImage` of the same type
to `Etcd`, next to `spec.imagePersistentVolumeClaimRef`, which was to be kept until the API is promoted to `v1beta1`;
the owner decided on 2026-12-29 to remove it before the release that closes M5 instead (issue #769). The base image that etcd members boot is a containerDisk of
`quay.io/containerdisks` (ADR 0009), which the end-to-end tests and the sample today import into a
PersistentVolumeClaim first. With a containerDisk as the boot source that step goes away. Doing it in M2, not here,
keeps this specification free of changes to an implemented specification, and keeps the move of etcd members to the
Ubuntu base image a single change. The [plan](plan.md#decided-by-the-owner) records the options.

### Terms

- The **control plane of a node pool** is the `ControlPlane` object that `spec.controlPlaneRef` names, in the
  namespace of the `NodePool` object, and the workload cluster is the one that its API server serves. The control
  plane is **available** when that object exists, is not being deleted, and has the condition `Available` with the
  status `True` (CP-062).
- The **version that the control plane is at** is the `status.version` of that `ControlPlane` object (CP-061): the
  Kubernetes version that every replica of its components runs. During a change of `spec.version` it stays the
  earlier version until the change is complete. The **minor version** of a version `vMAJOR.MINOR.PATCH` is
  `MAJOR.MINOR`.
- The **network plugin of the control plane** is `spec.network.plugin` of the `ControlPlane` object, `Cilium` or
  `None`. It cannot be changed (CP-201).
- The **`portmap` binary** of a node is `/opt/cni/bin/portmap` in its virtual machine. It is **present** when that
  path is a regular file, or a symbolic link that leads to one, whose mode lets `root` execute it.
- The **versions of a node** are what `kubelet --version` and `kubeadm version` report in its virtual machine.
- A node **waits for the control plane** as NP-140 says. Such a node has neither passed nor failed the check of
  NP-020.
- The **administrator's kubeconfig** is the one of the control plane (CP-052). It is the only credential with which
  the operator acts in the workload cluster.
- A **node** is one virtual machine of a node pool, together with the `Node` object under which it appears in the
  workload cluster once it has joined. The **name of a node** is the name of its VirtualMachineInstance.
- A node **has joined** once a `Node` object with the name of the node exists in the workload cluster.
- A node **exists** from the moment the operator starts to create its objects, the Secrets of NP-087 and its
  VirtualMachineInstance, until it is removed. A node is
  **being removed** from the moment the operator starts to drain it, or to delete its virtual machine when no drain
  is needed, until its virtual machine is gone. The **number of nodes** of a node pool counts the nodes that exist and
  are not being removed.
- The **image of a node** is the value of `spec.bootImage` from which the operator created the node.
- A node **boots from `spec.bootImage`** when its image is equal to the current `spec.bootImage`: the same kind of
  source, and the same reference.
- A node is **ready** when it has passed the check of NP-020 and its `Node` object in the workload cluster has the
  condition `Ready` with the status `True`.
- The **desired number of nodes** is `spec.replicas`.
- An **old node** is a node that does not boot from `spec.bootImage`, and a **new node** is one that does.
- **Draining** a node is what NP-040 to NP-043 describe.
- The virtual machine of a node is **lost** when its VirtualMachineInstance no longer exists, or has the phase
  `Succeeded` or `Failed`, while the operator is not removing the node.
- The **joining group** is the group `system:bootstrappers:kubeadm:default-node-token`, and a **bootstrap token** is
  a Secret of the workload cluster as the [specification of control planes](../controlplane/spec.md#terms) defines
  both.
- The **login user** is the user `kubernetesimal` that the operator creates in the virtual machine of a node, as
  ETCD-120 does for etcd members.
- The **objects with expected names** of a node pool are the objects that the operator creates in the management
  cluster under a name that is derived from the name of the `NodePool` object or of a node: the Secret
  `<name>-ssh-keypair`, and for each node its VirtualMachineInstance `<node>`, the Secret `<node>-userdata` that holds
  its cloud-init data, and the Secret `<node>-ssh-host-keypair`, where `<name>` is the name of the `NodePool` object
  and `<node>` the name of the node. The objects of the internal kinds are not among them, see
  [API changes](#api-changes).
- An object is **owned by the operator** when its `metadata.ownerReferences` has an entry with `controller: true` that
  names the `NodePool` object, for the Secret `<name>-ssh-keypair`, or the internal `WorkerNode` object of the node,
  for the objects of a node. These are the entries that the operator sets when it creates the objects. An object
  without such an entry, such as one that a user created, is not owned by the operator, whatever its labels or
  contents.

## Requirements

Unless a requirement says otherwise, "the node pool" is the one of a `NodePool` object named `<name>`, all objects of
the management cluster are in the namespace of that object, and "the workload cluster" is the one of its control
plane.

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
- **NP-060**: A `NodePool` object that is created without `spec.replicas` gets one replica.
- **NP-061**: Creating or updating a `NodePool` object is rejected when `spec.replicas` is less than zero. Zero is
  accepted. The error names the field `spec.replicas`.
- **NP-062**: Creating or updating a `NodePool` object is rejected when `spec.controlPlaneRef.name` is missing or
  empty. The error names the field.
- **NP-063**: Updating a `NodePool` object is rejected when it changes `spec.controlPlaneRef`. The error names the
  field.
- **NP-064**: Creating a `NodePool` object is rejected when its name is longer than 40 characters, or is not made of
  lower-case letters, digits, and `-`, starting and ending with a letter or a digit. The error says why.
- **NP-065**: The default of NP-060 and the rejections of NP-061 to NP-064 also apply while the operator is not
  running.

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
  --version` and `kubeadm version` each report a version that the control plane accepts: a version of the form
  `vMAJOR.MINOR.PATCH` with the major version of the version that the control plane is at, and with its minor
  version or the one before it, such as `v1.37.4` and `v1.36.8` for a control plane at `v1.37.0`. The patch version
  is not compared. When the network plugin of the control plane is `Cilium`, the check also looks for the `portmap`
  binary as NP-146 says. A node fails the check when `/sys/fs/cgroup` or containerd is not as required, when its
  kubelet or its kubeadm reports nothing, something of another form, another major version, or a minor version that
  is more than one below that of the control plane, or when NP-146 says that it fails. A node that fails the check
  does not join the workload cluster and is not ready. A node whose versions are ahead of the control plane does not
  fail: it waits (NP-140).
- **NP-021**: A node that fails the check of NP-020 is kept, so that its virtual machine can be inspected, until it
  is removed because `spec.bootImage` changes or for another reason that this specification names.
- **NP-022**: While a node from an image has failed the check of NP-020, the operator creates no further node from
  that image.
- **NP-140**: A node waits for the control plane when `/sys/fs/cgroup` and containerd are as NP-020 requires, it
  does not fail the check of the `portmap` binary of NP-146, its
  kubelet and its kubeadm each report a version of the form and the major version that NP-020 requires and of a
  minor version that is not more than one below that of the control plane, and at least one of the two reports a
  higher minor version than the version that the control plane is at. A node also waits when it is checked while
  the `ControlPlane` object has no `status.version`. A node that waits does not join and is not ready, and it has
  not failed: NP-021 and NP-022 do not apply to it, and its virtual machine keeps running. There is no time limit.
  Within two minutes after the control plane has come to be at a version that accepts the node, the operator has
  checked the node again and begun to join it as NP-081 says, without any change to the `NodePool` object.
- **NP-141**: While a new node of a replacement waits for the control plane, the operator removes no old node, as
  NP-032 says of every new node that is not ready: the old nodes keep running and stay ready, and the pool keeps
  the desired number of ready nodes. Once the new node has joined and is ready, the replacement goes on as NP-031
  says. So `spec.bootImage` can be changed to an image of the next minor version before the `spec.version` of the
  control plane is changed, in the same moment, or afterwards, and the pool ends up the same way each time: with the
  desired number of nodes, all new, and with no node of the new minor version joined before the control plane was
  at that version.
- **NP-142**: A node that has passed the check of NP-020 is not checked again, and is not removed, replaced, or made
  unschedulable because the version of its control plane changes. Nodes of the minor version before that of the
  control plane stay in the workload cluster and stay ready when the control plane comes to be at the next minor
  version, for as long as `spec.bootImage` stays as it is.
- **NP-143**: A node pool whose `spec.bootImage` has the versions of the minor version before that of the control
  plane keeps working as this specification says: the operator creates nodes from that image when the number of
  nodes is less than the desired number (NP-090) and when a virtual machine is lost (NP-100), and those nodes pass
  the check of NP-020 and join.
- **NP-144**: The check of NP-020 compares with the version that the control plane is at when the node is checked,
  not with `spec.version` of the `ControlPlane` object. The message of the reason `ImageCheckFailed` (NP-050) says,
  for the kubelet and for kubeadm, the version that it reported and the minor versions that the control plane
  accepted when the node was checked. A node that has failed stays failed when the version of the control plane
  changes afterwards, until it is removed as NP-021 says.
- **NP-145**: When the operator is upgraded from a version that checked for the exact version of the control plane,
  every node that exists keeps the result that it has: a node that has passed is not checked again, and no node is
  removed, replaced, or created because of the upgrade. A node that had failed stays failed until `spec.bootImage`
  changes (NP-021), also when the new check would let it wait or pass.
- **NP-146**: When the network plugin of the control plane is `Cilium`, a node whose `portmap` binary is not present
  fails the check of NP-020, also when everything else that NP-020 checks is as required, and also when its versions
  are ahead of the control plane or the control plane has no `status.version`: it does not wait. Such a node does not
  join and is not ready, is kept as NP-021 says, and holds back further nodes from its image as NP-022 says. The
  condition `BootImageUpToDate` of the `NodePool` object is `False` with the reason `ImageCheckFailed` (NP-050), whose
  message names the node and, among the checks that failed, the check `portmap`, with the path
  `/opt/cni/bin/portmap`, and says that the network plugin `Cilium` needs it. During a replacement the old nodes
  keep running (NP-032). A node whose `portmap` binary is present passes this part of the check.
- **NP-147**: When the network plugin of the control plane is `None`, the check of NP-020 does not look at
  `/opt/cni/bin`. A node without the `portmap` binary passes the check when everything else that NP-020 checks is as
  required, and joins.
- **NP-148**: When the operator is upgraded from a version whose check did not look for the `portmap` binary, every
  node that has passed the check keeps that result: it is not checked again, and it is not removed, replaced, or made
  unschedulable because of the upgrade, also when its `portmap` binary is not present. A node that had failed stays
  failed until it is removed as NP-021 says. A node that waits for the control plane (NP-140) has not passed: when
  it is checked again after the upgrade, the check looks for the binary as NP-146 says.

### Replacing nodes when the image changes

- **NP-030**: When `spec.bootImage` changes, the operator replaces every old node with a new one. When it has
  finished, the node pool has the desired number of nodes again, all of them new.
- **NP-031**: During the replacement the operator creates a new node and waits until it is ready before it starts to
  drain an old one. The node pool never has fewer ready nodes than the desired number because of the replacement,
  and never more than the desired number plus one nodes. A node that is being removed is not counted among them, so
  that while an old node is drained, up to two virtual machines more than the desired number may exist.
- **NP-032**: When a new node does not become ready, whether because its image cannot be pulled, its
  PersistentVolumeClaim does not exist, it fails the check of NP-020, it waits for the control plane (NP-140), or its
  `Node` never becomes ready, the operator removes no old node. The old nodes keep running until `spec.bootImage`
  changes again.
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

These requirements apply whenever the operator removes a node that has joined the workload cluster: in a
replacement, when the number of nodes is decreased (NP-091), when the virtual machine of a node is lost (NP-101), and
when the node pool is deleted (NP-110), except where NP-111 says otherwise.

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

### Status of the boot image

- **NP-050**: The condition `BootImageUpToDate` of the `NodePool` object is `True`, with the reason `NodesUpToDate`,
  when the node pool has the desired number of nodes, and every node boots from `spec.bootImage` and is ready.
  Otherwise it is `False`, with one of these reasons:

  | Reason | When |
  |---|---|
  | `PersistentVolumeClaimNotFound` | The PersistentVolumeClaim that `spec.bootImage` names does not exist. The message names it. |
  | `ImageCheckFailed` | A node from `spec.bootImage` has failed the check of NP-020. The message names the node and each check that failed. |
  | `WaitingForControlPlaneVersion` | A node from `spec.bootImage` waits for the control plane (NP-140). The message names the node, the versions that its kubelet and its kubeadm report, and the version that the control plane is at, or says that the control plane has reported none yet. |
  | `DrainBlocked` | The last eviction of a Pod on a node that is being drained was refused. The message names the node and the Pods. |
  | `NewNodeNotReady` | A new node exists that is not ready, and none of the reasons above applies. The message names the node. |
  | `Replacing` | None of the reasons above applies. |

  When several of the first five reasons apply, the first one in the table is reported. While the `NodePool` object
  is being deleted, the desired number is zero, as NP-121 says, so that the condition follows the nodes that are left
  while they are removed.
- **NP-051**: The condition `BootImageUpToDate` changes within one minute after what it reports changes.

### Waiting for the control plane

- **NP-070**: While the control plane of the node pool is not available, the operator creates no node, and removes no
  node that has joined, except when the `NodePool` object is being deleted (NP-111). Nodes that exist keep running,
  and nodes that have not joined yet do not join. Meanwhile the operator writes nothing into the workload cluster for
  the node pool, which is what this specification says for node pools in the place of the last sentence of CP-154.
  Within one minute after the control plane becomes available, the operator continues, without any change to the
  `NodePool` object.
- **NP-071**: A node pool whose control plane is not available, or whose virtual machines do not answer, does not
  hold up other node pools, `Etcd` objects, or `ControlPlane` objects. A node pool that is created while another one
  is in that state gets its nodes as it would otherwise.
- **NP-072**: When the operator restarts, and while it is not running, the nodes keep running. No node is removed,
  replaced, or created again because of the restart.

### Joining

- **NP-080**: The name of a node starts with `<name>-`, has at most 63 characters, and is made of lower-case letters,
  digits, and `-`. No two nodes that exist at the same time in a namespace have the same name. The node joins the
  workload cluster under its name: its `Node` object has the name of the node, and the host name of its virtual
  machine is the name of the node.
- **NP-081**: The operator joins a node only after the node has passed the check of NP-020 and while the control plane
  is available. It joins it by running `kubeadm join` in the virtual machine of the node, over SSH as the login user,
  with a bootstrap token that it has created in the workload cluster for that node alone.
- **NP-082**: The bootstrap token of NP-081 has `usage-bootstrap-authentication` and `usage-bootstrap-signing` set to
  `true`, `auth-extra-groups` set to the joining group and to no other group, a `description` that names the
  namespace and the name of the `NodePool` object and the name of the node, and an `expiration` that is at most
  15 minutes after the token was created. No bootstrap token that the operator creates has another usage, another
  group, or a later expiration.
- **NP-083**: Within one minute after a node has joined, the operator deletes the bootstrap token that it created for
  the node. A bootstrap token of a node that has not joined is deleted at the latest when it expires (CP-123), and the
  operator creates a new one for the next attempt.
- **NP-084**: A node joins only an API server whose certificate the cluster authority of its control plane signed: the
  node trusts the certificate in `cluster-info` (CP-150) only when it is the certificate of that authority. A node
  whose `cluster-info` names another authority does not join, and the operator treats that as a failed join
  (NP-085).
- **NP-085**: When `kubeadm join` fails, the operator tries again, after at least 30 seconds and at most 5 minutes,
  for as long as the node exists. Before each attempt after the first, it undoes in the virtual machine what the
  previous attempt changed, as `kubeadm reset` does. A failed join does not make the node fail the check of NP-020,
  and the operator removes no node because its join failed.
- **NP-086**: The virtual machine of every node has the login user, created by cloud-init from the cloud-config that
  the operator gives the virtual machine. The public key in `ssh-publickey` of the Secret `<name>-ssh-keypair` is the
  only key in the authorized keys of the login user, the login user can run any command as `root` with `sudo` without
  being asked for a password, and no other user is set up by the cloud-config. The SSH server does not accept
  passwords. The operator logs in to the virtual machine of a node as the login user, and as no other user.
- **NP-087**: The SSH server of the virtual machine of a node presents an Ed25519 host key that the operator generated
  for that node before it created the virtual machine, and whose public key is in `ssh-publickey` of the Secret
  `<node>-ssh-host-keypair`. No two nodes have the same host key, and no node has the host key of an etcd member. The
  operator runs a command in the virtual machine of a node only when the SSH server it reached has proven that it
  holds that host key. A node whose SSH server presents another key is not checked and does not join, and the
  operator tries again.
- **NP-088**: The operator creates the Secret `<name>-ssh-keypair` of the type `kubernetes.io/ssh-auth`, with an
  Ed25519 private key in `ssh-privatekey` and its public key in the format of an `authorized_keys` line in
  `ssh-publickey`. Once it exists, the operator does not change its contents.
- **NP-089**: For a node pool, the operator writes into the workload cluster only these: it creates and deletes the
  Secrets of the bootstrap tokens of NP-081 to NP-083 in the namespace `kube-system`, it sets `spec.unschedulable` of
  `Node` objects of its nodes (NP-040), it creates evictions of Pods on its nodes (NP-040), and it deletes `Node`
  objects of its nodes (NP-043, NP-101). It changes no other object and no other field there, and none of a node that
  is not one of its own. The operator makes these writes under a field manager other than
  `kubernetesimal-controlplane-reconciler`, so they are not among the writes of reconciling a `ControlPlane` object
  that CP-191 limits, and NP-089 is the list that CP-191 leaves to this specification.

### Changing the size

- **NP-090**: When the number of nodes is less than the desired number, the operator creates nodes until the node
  pool has that many, without waiting for the nodes it creates to become ready. Nodes that exist are kept. An update
  of the `NodePool` object that leaves `spec.replicas` as it is, such as applying the same manifest again, creates and
  removes no node.
- **NP-091**: When the number of nodes is greater than the desired number, the operator removes nodes until the node
  pool has that many. It removes them one at a time, drains each one that has joined (NP-040 to NP-043), and starts
  removing the next only after the virtual machine of the previous one is gone.
- **NP-092**: Of the nodes that NP-091 may remove, the operator removes first a node that is not ready, then an old
  node, then the node that was created last.
- **NP-093**: When `spec.replicas` is set to zero, the operator removes every node as NP-091 says. The `NodePool`
  object stays, and nodes are created again when `spec.replicas` is increased.
- **NP-094**: When `spec.replicas` changes during a replacement, the node pool ends up with the new desired number of
  nodes, all of them new. The operator creates no node that would make the node pool have more than the desired
  number plus one nodes.

### A node whose virtual machine is lost

- **NP-100**: Within one minute after the virtual machine of a node is lost, the operator starts to remove the node,
  unless NP-070 holds it back. It does not start the virtual machine again. While the node is being removed, the
  operator creates a new node in its place as NP-090 says, from the current `spec.bootImage`.
- **NP-101**: When a node whose virtual machine is lost has joined, the operator drains it as NP-040 and NP-041 say
  of a node that is not ready, and then deletes its `Node` object. When it has not joined, the operator removes it
  without a drain.
- **NP-102**: The operator does not remove or replace a node whose virtual machine runs only because its `Node`
  object is not ready, or because its join keeps failing.

### Deleting a node pool

- **NP-110**: When a `NodePool` object is deleted, the operator removes all of its nodes, draining every node that has
  joined as NP-040 to NP-043 say, and deletes the Secrets `<name>-ssh-keypair`, `<node>-userdata`, and
  `<node>-ssh-host-keypair` and the bootstrap tokens of NP-081 that still exist. It drains the nodes at the same time, not one after the other. The `NodePool` object is gone only
  after the virtual machines of all of its nodes are gone. An object that the operator does not own is not deleted,
  as NP-134 says.
- **NP-111**: While the `NodePool` object is being deleted and its control plane is not available, the operator
  deletes the virtual machines of the nodes without draining them, and does not delete their `Node` objects or the
  bootstrap tokens. The deletion completes when the `ControlPlane` object never existed, is gone, or is being deleted,
  when its API server does not answer, and when the virtual machines do not answer.
- **NP-112**: Deleting a `NodePool` object neither changes its `ControlPlane` object nor the `Etcd` object of that
  control plane, and changes nothing in the workload cluster other than what NP-110 names.
- **NP-113**: While the drain of a node is blocked as NP-042 says, the deletion of the `NodePool` object waits for it.

### Status

- **NP-120**: `status.replicas` is the number of nodes, and `status.readyReplicas` the number of those nodes that are
  ready.
- **NP-121**: The condition `Ready` of the `NodePool` object is `False` while one of the reasons of the table below
  applies, with the first reason of the table that applies, also when every node is ready. When none of them applies,
  which means that the control plane is available, that no node is being removed, and that the number of nodes and
  the number of ready nodes are both equal to the desired number, `Ready` is `True` with the reason `NodesReady`. While the
  `NodePool` object is being deleted, the desired number is zero, so that the reason is `ScalingDown` and not
  `ScalingUp` once all of its nodes are being removed.

  | Reason | When |
  |---|---|
  | `ControlPlaneNotFound` | The `ControlPlane` object does not exist, or is being deleted. The message names it. |
  | `ControlPlaneNotAvailable` | The `ControlPlane` object exists, and its condition `Available` is not `True`. The message names it. |
  | `WaitingForControlPlaneVersion` | A node waits for the control plane (NP-140). The message names up to ten such nodes, their versions, and the version that the control plane is at. |
  | `JoinFailed` | The last attempt to join a node that has not joined yet failed. The message names the node and the last line of what `kubeadm join` printed on its standard error. |
  | `DrainBlocked` | As NP-050 says. |
  | `NodeNotReady` | A node exists that is not ready. The message names up to ten such nodes. |
  | `ScalingUp` | The number of nodes is less than the desired number. |
  | `ScalingDown` | The number of nodes is greater than the desired number, or a node is being removed, such as in a replacement or after its virtual machine was lost. |

- **NP-122**: Every condition in `status.conditions` has a `type`, a `status` of `True` or `False`, a `reason`, a
  `message`, a `lastTransitionTime` that changes only when the `status` changes, and an `observedGeneration` that is
  the `metadata.generation` of the `NodePool` object that the operator acted on, as CP-064 says of the conditions of a
  control plane.
- **NP-123**: `status.replicas`, `status.readyReplicas`, and the condition `Ready` change within one minute after what
  they report changes.
- **NP-124**: When the operator cannot write the status of a `NodePool` object, it tries again until the write
  succeeds, and keeps running.

### Objects with expected names that the operator does not own

- **NP-130**: When an object with an expected name exists and is not owned by the operator, the operator leaves it as
  it is: it does not update it, does not add an owner reference to it, and does not delete it. Its metadata, its
  specification, and its data stay as they are.
- **NP-131**: The operator does not use an object with an expected name that it does not own. It gives no virtual
  machine the contents of such a Secret, logs in with no key from it, runs no command in a virtual machine that it
  does not own, and does not count such a virtual machine as a node.
- **NP-132**: While an object with an expected name is not owned by the operator, the operator makes no progress past
  it. While the Secret `<name>-ssh-keypair` is not owned, the operator creates, replaces, and joins no node. While the
  Secret `<node>-userdata` or `<node>-ssh-host-keypair` of a node is not owned, the operator creates no virtual machine
  for that node. While the virtual machine of a node is not owned, the node is not checked and does not join. Within
  one minute after the object is gone, the operator continues and creates an object of its own in its place, without
  any change to the `NodePool` object.
- **NP-133**: While an object with an expected name is not owned by the operator, the condition `NameConflict` of the
  `NodePool` object is `True`, with the reason `ObjectNotOwned`, and its message names the kind and the name of that
  object. When the condition becomes `True`, and whenever it comes to name another object, the operator records an
  event of the type `Warning` with the reason `NameConflict` for the `NodePool` object, whose note names the kind and
  the name of the object. Within one minute after no such object is left, the condition is `False`, with the reason
  `NoConflict`. A `NodePool` object for which the operator never found such an object has no condition
  `NameConflict`.
- **NP-134**: When a `NodePool` object is deleted or a node is removed, the operator does not delete an object with an
  expected name that it does not own. The deletion or the removal completes while that object is still there, and
  the object stays as it is.

## API changes

### The `NodePool` kind

A new kind, `NodePool`, in the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, namespaced, with the
plural `nodepools` and a status subresource. It is the only kind of node pools that users create.

| Field | Type | Written by | Rules |
|---|---|---|---|
| `spec.bootImage` | object | The user | Required. Exactly one of `containerDisk` and `persistentVolumeClaim` (NP-001). Can be changed (NP-004). |
| `spec.bootImage.containerDisk.image` | string | The user | Required in `containerDisk`. A reference by digest (NP-002). At most 512 characters. |
| `spec.bootImage.persistentVolumeClaim.name` | string | The user | Required in `persistentVolumeClaim`, not empty (NP-003). The `LocalPersistentVolumeClaimReference` that `Etcd` already uses. |
| `spec.replicas` | integer | The user | Default 1, minimum 0 (NP-060, NP-061). |
| `spec.controlPlaneRef.name` | string | The user | Required, not empty (NP-062). Names a `ControlPlane` object in the same namespace. Cannot be changed (NP-063). |
| `status.replicas` | integer | The operator | NP-120. |
| `status.readyReplicas` | integer | The operator | NP-120. |
| `status.conditions` | list of the standard condition type, a map keyed by `type` | The operator | `Ready`, `BootImageUpToDate`, and `NameConflict` (NP-050, NP-121, NP-133). |

- The name of a `NodePool` object is limited as NP-064 says, by a rule in the schema.
- All validation and the default are in the schema, as markers and CEL rules. There is no admission webhook. The type
  of `spec.bootImage` is defined once, so that the revision of the etcd specification can add it to `Etcd` unchanged.
- The kind has no scale subresource and no `status.phase`.
- `kubectl get nodepools` prints the columns `ControlPlane` (`spec.controlPlaneRef.name`), `Replicas`
  (`spec.replicas`), `Ready` (`status.readyReplicas`), `BootImageUpToDate` (the status of the condition), and `Age`.
- The condition types `Ready`, `BootImageUpToDate`, and `NameConflict` and their reasons are part of the API.

**The revision of issue #739** adds the reason `WaitingForControlPlaneVersion` to the conditions `Ready` (NP-121) and
`BootImageUpToDate` (NP-050), and changes the text of the message of `ImageCheckFailed` (NP-144). No kind, field,
default, or validation changes, and `make api-check` has nothing to report. The internal kind `WorkerNode` gets what
the operator needs to remember that a node waits; the [plan](plan.md#the-revision-of-issue-739) has it.

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: NodePool
metadata:
  name: workers
spec:
  controlPlaneRef:
    name: cluster
  replicas: 2
  bootImage:
    containerDisk:
      image: ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261219@sha256:<64 digits>
---
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: NodePool
metadata:
  name: workers-from-a-claim
spec:
  controlPlaneRef:
    name: cluster
  bootImage:
    persistentVolumeClaim:
      name: node-image-v1-37-0-20261219
```

### The internal kinds

Three new kinds in the same group and version, namespaced, with status subresources, which only the operator
creates: `WorkerNodeDeployment`, `WorkerNodeSet`, and `WorkerNode`, with the plurals `workernodedeployments`,
`workernodesets`, and `workernodes`. A `NodePool` object owns one `WorkerNodeDeployment`, which owns
`WorkerNodeSet` objects, which own `WorkerNode` objects, one per node, as `Etcd` owns `EtcdNodeDeployment`,
`EtcdNodeSet`, and `EtcdNode`. The names avoid `Node`, the kind of Kubernetes, and `Machine`, the kind of Cluster
API. They are internal, as the etcd ones are: their fields, and the names of their objects, are how the operator is
built, not an interface, and may change without being recorded as a break of the API. Their schemas are in the
[plan](plan.md#the-internal-kinds).

No existing kind changes. The specification of control planes does not change: the operator reads a `ControlPlane`
object, its Secrets `<name>-ca` and `<name>-kubeconfig`, and its status, as that specification defines them.

## Permission changes

The operator gets these new permissions, in its ClusterRole:

| API group | Resources | Verbs | For |
|---|---|---|---|
| `kubernetesimal.kkohtaka.org` | `nodepools` | `get`, `list`, `watch`, `patch`, `update` | Reading the objects and the finalizer. The operator does not create or delete `NodePool` objects. |
| `kubernetesimal.kkohtaka.org` | `nodepools/status` | `get`, `patch`, `update` | The status. |
| `kubernetesimal.kkohtaka.org` | `nodepools/finalizers` | `update` | Owner references that block deletion. |
| `kubernetesimal.kkohtaka.org` | `workernodedeployments`, `workernodesets`, `workernodes` | `create`, `delete`, `get`, `list`, `patch`, `update`, `watch` | The internal kinds. |
| `kubernetesimal.kkohtaka.org` | `workernodedeployments/status`, `workernodesets/status`, `workernodes/status` | `get`, `patch`, `update` | Their status. |
| `kubernetesimal.kkohtaka.org` | `workernodedeployments/finalizers`, `workernodesets/finalizers`, `workernodes/finalizers` | `update` | Owner references that block deletion. |

It uses permissions that it already has for VirtualMachineInstances, Secrets, PersistentVolumeClaims,
`ControlPlane` objects, and events. A containerDisk volume needs no other permission. It gets no permission on Pods,
nodes, or evictions of the management cluster.

In the workload cluster, the operator acts with the administrator's kubeconfig, whose certificate is in the group
`system:masters`, so no RBAC rule of the workload cluster is needed for it, and none limits it. What it does there
for a node pool is what NP-089 lists: it reads `Node` objects and lists the Pods of a node, creates and deletes the
Secrets of bootstrap tokens in `kube-system`, updates and deletes the `Node` objects of its nodes, and creates
evictions of Pods. The bootstrap tokens grant the joining group what CP-150 to CP-153 give it, for at most 15 minutes
each (NP-082).

## Known limitations

These are true of the operator, are not requirements, and are not changed by this specification. Nobody should rely
on them staying this way.

**Function**

- Nodes join but do not become ready until the user installs a network plugin in the workload cluster (#495 D8). Until
  then, a replacement (NP-031) does not get past the first new node, the condition `Ready` is `False` with the reason
  `NodeNotReady`, and scaling down removes nodes that are not ready first (NP-092).
- When the contents of a PersistentVolumeClaim are overwritten in place, or the claim is deleted and created again
  under the same name with other contents, the operator does not notice. No node is replaced, and nodes that are
  created afterwards boot the new contents, so the node pool runs two images. Use a new claim with a new name.
- A node pool does not know the version of an image before a node has booted from it. A pool whose image is ahead
  of its control plane therefore creates a virtual machine that waits (NP-140): one in a replacement, and as many
  as are missing when the pool is created or made larger. They use memory and addresses of the management cluster
  until the control plane arrives or `spec.bootImage` is changed.
- The patch version of a node is not compared with that of the control plane (NP-020). Kubernetes has no rule
  about it, and a node can run a later patch version than its control plane.
- Adding a node of the minor version before that of the control plane (NP-143) relies on `kubeadm join` of that
  version reading what the operator writes for the newer control plane. The
  [documentation of kubeadm](https://kubernetes.io/docs/setup/production-environment/tools/kubeadm/create-cluster-kubeadm/#version-skew-policy)
  names a kubeadm that is as new as the control plane or one minor version newer, not one that is older. The
  experiment of #738 saw a node of `v1.36.8` join a control plane of `v1.37.0` once, and the end-to-end test of the
  upgrade repeats it for the versions that the project moves to.
- Nodes that are two minor versions behind their control plane, after two changes of the version of the control
  plane without a change of the image, keep running, which Kubernetes allows, but the pool can add no node from that
  image: a new node fails the check (NP-020), and a node whose virtual machine is lost is not replaced by a working
  one until `spec.bootImage` is changed.
- Nothing in the status of a `NodePool` object says which Kubernetes version its nodes run. The `Node` objects of
  the workload cluster do (`status.nodeInfo.kubeletVersion`).
- The check of NP-020 covers only what it lists. An image that passes it and misses another item of the contract may
  still fail to join or to run Pods.
- The check of the `portmap` binary (NP-146) looks only at the file: that it is there and can be executed. It does not
  run it, and does not compare its version with the version `1.0.0` of the CNI specification, so a binary that is
  there but does not work passes, and its Pods stay in `ContainerCreating` as ADR 0022 measured. The other CNI plugins
  of the contract are not looked for, because the operator chains none of them.
- A node is checked once, before it joins (NP-142). When its `portmap` binary goes away afterwards, such as by a
  change inside its virtual machine, nothing reports it. So do nodes that joined before the operator looked for the
  binary (NP-148).
- With the network plugin `None`, nothing checks what the plugin of the user needs of the node (NP-147).
- A node pool whose user never changes `spec.bootImage` keeps running an old image. The operator does not warn about
  it.
- Nothing prevents a user from updating packages inside the virtual machine of a node. Such a node is outside what
  the operator and CI test.
- A drain has no time limit (NP-042), so a PodDisruptionBudget that never allows an eviction stops a replacement, a
  scale-down, or the deletion of a node pool until the user changes it.
- The virtual machines have 2 GiB of memory and the one CPU that KubeVirt gives by default, as the virtual machines of
  etcd members do. The size cannot be set.
- A node whose kubelet stops while its virtual machine runs stays as it is (NP-102). Delete its
  VirtualMachineInstance to have it replaced (NP-100).
- Two node pools that name the same control plane are two independent groups of nodes of the same workload cluster.
  Nothing stops a user from creating a `NodePool` object that names a `ControlPlane` object that does not exist yet,
  or from deleting the `ControlPlane` object of a node pool that still has nodes.
- `Node` objects carry no label that names their node pool.

**Security**

- The private key of `<name>-ssh-keypair` logs in as `root` to every node of the pool, and the private host keys are
  readable in the Secrets `<node>-ssh-host-keypair` and `<node>-userdata`. Everyone who may read Secrets in the
  namespace may read them.
- A bootstrap token is in the cloud-init data of no node, but it is on the command line of `kubeadm join` in the
  virtual machine for as long as the join runs, and in the workload cluster until it is deleted or expires
  (NP-083). Whoever holds it can register a node under any name that is not taken yet (CP-120).
- The virtual machines are on the Pod network of the management cluster, so every Pod there can reach their SSH
  server and their kubelet, not only through the tunnel of CP-175.

**Deleting**

- **A deletion in the foreground is not supported.** When a `NodePool` object, or an object that owns it, is deleted
  with `kubectl delete --cascade=foreground`, or with the propagation policy `Foreground` through the API, the garbage
  collector of Kubernetes deletes the objects that the `NodePool` object owns without waiting for the operator. The
  Secret `<name>-ssh-keypair`, which the operator deletes only after the virtual machines of all nodes are gone, goes
  at once, while the nodes are still being drained, so the order of NP-110 does not hold. In a test with two nodes on
  2026-12-29, the nodes were still drained and removed, the `NodePool` object went only after their virtual
  machines, nothing was left behind, and the operator logged no error. The nodes had no Pods to evict. A plain
  `kubectl delete` is in the background and keeps the order.

## Differences from the current behavior

The code meets every requirement above except NP-146 to NP-148, and each of the others is claimed by a test that
passes. Today the check of NP-020 does not look at `/opt/cni/bin` with either network plugin, so with `Cilium` a node
without the `portmap` binary passes, joins, becomes `Ready`, and starts no Pod except those on the network of the
node. The revision of issue #852 adds that case and changes nothing else.

Issues #523 to #529 implemented the specification in the order of the [plan](plan.md#order-of-work). It became
`implemented` on 2026-12-28, when the end-to-end test of node pools came to claim NP-012 and NP-014, the last
requirements that no test claimed (issue #529).

NP-031 and NP-050 were revised on 2026-12-27 for issue #527, when the owner decided that a node that is being
removed is not counted in the limit of NP-031, so that up to two virtual machines more than the desired number may
exist while an old node is drained, and that the reason of `BootImageUpToDate` when it is `True` is `NodesUpToDate`.

NP-121 was revised on 2026-12-27 for issue #527, when the owner decided that the desired number of a `NodePool`
object that is being deleted is zero, so that `Ready` does not say `ScalingUp` while all of its nodes are being
removed.

NP-050 was revised on 2026-12-28 after the hand check of pull request #630, when the owner decided that the desired
number of a `NodePool` object that is being deleted is zero for `BootImageUpToDate` too, as for `Ready`, so that the
condition does not keep the value it had before the deletion while the nodes are removed.

The known limitation about a deletion in the foreground was added on 2026-12-29 for issue #664, from a deletion of
each of the three layers alone in the foreground in the environment of the end-to-end tests.

NP-020, NP-032, NP-050, NP-121, and the contract of a node image were revised, and NP-140 to NP-145 added, on
2026-12-31 for issue #739, from the experiment of issue #738. The specification went back to `approved` with it,
and became `implemented` again on 2026-12-31 with issue #741. Since issue #743, the end-to-end test
`TestClusterUpgrade` also claims NP-141 and NP-143 with real machines: it upgrades a `Cluster` from `v1.36.8` to
`v1.37.0`, and then joins a node of the `v1.36.8` image to the control plane of `v1.37.0` and replaces it when its
virtual machine is lost. It runs every week in the workflow `e2e-cluster-upgrade`, not on pull requests.

NP-020, NP-140, and the contract of a node image were revised, and NP-146 to NP-148 added, on 2027-01-02 for issue
#852, when the owner decided (decision D10 of the breakdown of M7) that the check before a node joins looks for the
`portmap` binary with `Cilium`, and not with `None`, that the contract of a node image names the CNI plugins that
the package `kubernetes-cni` installs, and that a node that has passed the check is not checked again after an
upgrade of the operator, as NP-145 says of the versions. The specification went back to `approved` with it.

## Open questions

None. The owner decided the scope of the revision of issue #852 on 2027-01-02, and the decisions that were taken
while drafting it are in the [plan](plan.md#the-revision-of-issue-852), for the owner to overrule. The owner
answered the two questions of the revision of issue #739 on 2026-12-31, each as the draft recommended, and the
[plan](plan.md#the-revision-of-issue-739) records the answers with the options that were not taken:

1. **The patch version of a node does not have to be that of the control plane** (NP-020): only the minor version
   is compared. Not taken: the exact patch version for a node of the minor version of the control plane, and a
   patch version that is not higher than that of the control plane.
2. **A pool may add nodes of the minor version before that of the control plane** (NP-143), when it is made larger
   and when a virtual machine is lost, for as long as the control plane is exactly one minor version ahead. A test
   joins such a node for every pair of versions that the project moves to. Not taken: such a pool keeps its nodes
   and adds none until its image is changed.

The decisions of the owner and the decisions that were taken while drafting are
listed in the [plan](plan.md#decisions), so that they can be overruled.
