# Plan for the node pool specification

This plan belongs to the [specification of node pools](spec.md). It covers both parts of it: the first, about the
boot image of a node, the check of the image, the replacement of nodes when the image changes, and the drain; and the
second ([issue #521](https://github.com/kkohtaka/kubernetesimal/issues/521)), about the rest of the `NodePool` kind.
It is based on [ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md), the decisions of the breakdown of M4
in [issue #495](https://github.com/kkohtaka/kubernetesimal/issues/495), the [etcd specification](../etcd/spec.md) and
its code, which node pools reuse, the [control plane specification](../controlplane/spec.md), and the experiments of
issues #451 and #508, which joined workers by hand.

## Decisions

### Decided by the owner

1. **A new specification, written in parts.** Decided by the owner on 2026-12-19, as proposed. The issue asks for
   this part in the specification of node pools, which did not exist yet. Writing the whole of node pools first would hold up the boot image, which the experiment
   of [#476](https://github.com/kkohtaka/kubernetesimal/issues/476) and the image pipeline of
   [#477](https://github.com/kkohtaka/kubernetesimal/issues/477) depend on. So `docs/specs/nodepool/spec.md` starts
   with the boot image, and the rest of node pools is added to it by later revisions, with requirements numbered
   after these. The kind is called `NodePool`, after the words of the roadmap. Like `Etcd`, it is the only kind that
   users create; the Deployment, Set, and Node kinds under it are internal (decision 21 names them).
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

### Decided while drafting the first part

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
   to relax the check to the version skew that Kubernetes allows. That is a revision of NP-020 in M6. The revision of
   issue #739 is that revision: see [below](#the-revision-of-issue-739).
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
    if not, why. The condition follows the shape of the conditions of the control plane (CP-064). The second part
    adds the rest of the status (decision 31).

### Decided by the owner for M4

On 2026-12-22 the owner adopted the sixteen decisions of the breakdown of M4 in issue #495, as recommended. Five of
them shape the second part, and are repeated here with what follows from them.

14. **#495 D1: kubernetesimal builds its own node pools in M4.** Nothing of Cluster API is installed or required. The
    fields of the Cluster API contract that are cheap and backwards compatible, such as the scale subresource, wait
    for a later layer, so the kind has none.
15. **#495 D3: a node joins with `kubeadm join` and a short-lived bootstrap token that the operator creates, and the
    operator runs the check of NP-020 and the join over SSH.** The roadmap's "nodes that join the cluster by
    themselves" means "without the user". NP-080 to NP-087 specify it. The control plane already offers what the
    join needs (CP-110 to CP-156, issue #512).
16. **#495 D14: the internal kinds get controllers ported from the etcd ones.** This plan confirms it after reading
    the code, and sizes the duplication in [Porting the etcd controllers](#porting-the-etcd-controllers). It does not
    argue for extracting the shared logic first, so issue #522 is not needed for M4 (decision 34).
17. **#495 D15: the first part is approved together with the second.** The pull request of issue #521 sets the
    specification to `approved`, and merging it approves both parts.
18. **#495 D16: the exact match of versions in NP-020 stays.** See decision 8.

### Decided while drafting the second part

These are the owner's to overrule in the review of this pull request, like the ones of the first part. Decision
numbers continue after the owner's decisions of M4.

**The API**

19. **`spec.replicas` defaults to one and may be zero (NP-060, NP-061).** One, as for `Etcd` and `ControlPlane`, so
    that the smallest manifest gives a working pool. Zero is allowed, unlike for those two, because a pool without
    nodes harms nothing, and keeping the object while it has no nodes keeps its image and its place. No maximum: the
    ranges of Pod addresses (CP-114) and the resources of the management cluster limit it first.
20. **`spec.controlPlaneRef.name`, in the same namespace, that cannot be changed (NP-062, NP-063).** The shape of
    `spec.etcdRef` of `ControlPlane` (CP-004, CP-006). Moving the nodes of a pool to another cluster would mean
    replacing all of them with no way to drain into the old cluster, so it is a new `NodePool` object instead.
21. **The internal kinds are `WorkerNodeDeployment`, `WorkerNodeSet`, and `WorkerNode`.** The etcd pattern,
    `<Prefix>NodeDeployment`, `<Prefix>NodeSet`, and `<Prefix>Node`, with a prefix that avoids `Node` alone, which
    is the kind of Kubernetes, and `Machine`, which is the kind of Cluster API and would make `kubectl get machines`
    ambiguous in a management cluster that also runs Cluster API. `NodePoolNode` was the other candidate, and reads
    worse. Only the operator creates them, so their names are not part of what users rely on, but `kubectl get`
    shows them.
22. **The name of a `NodePool` object has at most 40 characters and is a DNS label (NP-064).** The name of a node is
    the host name of its virtual machine and the name of its `Node` object (NP-080), which has to be a DNS label of
    at most 63 characters. The ported Set controller names a node `<name>-<hash>-<suffix>`, where the hash of the
    template has at most 10 characters and the suffix 5, which leaves 46 for the name. 40 leaves room for a change of
    that scheme. The rule is in the schema, as CP-008 is for control planes.

**Joining**

23. **The operator waits for an available control plane before it creates a node (NP-070).** The check of NP-020
    needs `spec.version` of the control plane, and the join needs its API server and the objects for joining
    (CP-154). Creating virtual machines that cannot join would only use memory. Nodes that exist stay when the
    control plane becomes unavailable, because a workload cluster whose API server is down for a while still runs its
    Pods on them.
24. **One bootstrap token per node, valid for 15 minutes, deleted once the node has joined (NP-081 to NP-083).** A
    token per node limits what a leaked token can do to the time one join takes, and its `description` says whose it
    is. kubeadm's default of 24 hours is for a human who copies the command; the operator creates the token right
    before it runs the join, and a join, including the TLS bootstrap of the kubelet, took less than a minute in
    #508. 15 minutes leaves room for a slow pull of the images of the first Pods. The token is created in the
    workload cluster, so the cloud-init data in the management cluster never holds it.
25. **The node pins the cluster authority (NP-084).** `kubeadm join` gets `--discovery-token-ca-cert-hash` with the
    hash of the public key of the certificate in `<name>-ca` of the control plane, which the operator reads from the
    management cluster. Discovery then does not trust whoever answers at the endpoint first. This is what kubeadm
    asks for, and why `--discovery-token-unsafe-skip-ca-verification` is not used.
26. **A failed join is retried without a limit, and is not final (NP-085, NP-102).** Unlike a failed check of the
    image, which is a property of the image, a failed join is usually a matter of time: the objects for joining that
    are not written yet (CP-154), a control plane that was down for a moment. The retry starts from a clean node
    with `kubeadm reset --force`. The reason `JoinFailed` makes a join that keeps failing visible.
27. **The node pool reuses the login user and the host keys of etcd members (NP-086 to NP-088).** The same user,
    `kubernetesimal`, the same cloud-config, and the same check of the host key as ETCD-090 to ETCD-093 and
    ETCD-120 to ETCD-122, so that nodes and members are reached the same way. No login password: a password field
    can be added later if someone asks for it, as `Etcd` has one.
28. **The operator reaches the SSH server of a node at the address of its virtual machine, not through a Service.**
    The virtual machines are on the Pod network, which the operator's Pod reaches (precondition). The etcd layer has
    a Service of the type `NodePort` per member because etcd needs a stable name for its peers. A node needs none, so
    a node pool creates no Service, and no SSH port is opened on the nodes of the management cluster.
29. **The node pool's writes into the workload cluster are listed (NP-089).** CP-191, from the revision of issue #513
    ([pull request #556](https://github.com/kkohtaka/kubernetesimal/pull/556)), limits what reconciling a
    `ControlPlane` object writes into the workload cluster, by the field manager
    `kubernetesimal-controlplane-reconciler`, and leaves what another kind writes there to that kind's
    specification. CP-154 does the same for what other kinds do while `Available` is `False`. NP-089 is that list
    for node pools, made under a field manager of their own, and NP-070 says that nothing is written while the
    control plane is not available, so that both specifications together say everything the operator writes
    there.

**The size, lost virtual machines, and deletion**

30. **Scaling up creates all missing nodes at once, and scaling down removes one node at a time (NP-090, NP-091).**
    The etcd Set adds one member at a time because etcd changes its membership one member at a time. Nodes join
    independently, so waiting for each to become ready would make a pool of N nodes take N boots, and would tie
    scaling up to the network plugin, which the user may install only after the first nodes have joined (#495 D8). A
    broken image is still stopped: by NP-022 after the first failed check. Scaling down drains, and draining one node
    at a time keeps the number of Pods that are evicted at the same time small and the order predictable, as
    `kubectl drain` of one node at a time would.
31. **Status: `replicas`, `readyReplicas`, and the condition `Ready` (NP-120, NP-121).** The two counts are what
    `Etcd` and `ControlPlane` have, and what `kubectl get` shows. `Ready` has the reasons in the order a user would
    fix them: first the control plane, then a join, then a drain, then the nodes. `observedGeneration` is on each
    condition rather than in the status, as for `ControlPlane`. `availableReplicas` and `upToDateReplicas` of Cluster
    API wait with the rest of its contract (D1).
32. **A lost virtual machine is replaced, not started again (NP-100 to NP-102).** The boot disk of a node is
    ephemeral (NP-012), so a virtual machine started again would boot the image without the kubelet's credentials
    and without the state of the join, and could not come back as the same `Node`. A new node is the only clean way.
    The operator uses VirtualMachineInstances, which KubeVirt never restarts, so a stopped one (`Succeeded` or
    `Failed`) is as lost as a deleted one. A node whose virtual machine runs and whose `Node` is not ready is left
    alone: deciding when that is permanent is remediation, which Cluster API leaves to a separate
    `MachineHealthCheck`, and which can be added later.
33. **Deleting a pool drains its nodes at the same time, and does not depend on the workload cluster (NP-110, NP-111).**
    A pool that is deleted takes all of its nodes away anyway, so there is no capacity left to protect by going one
    at a time, and a deletion of N nodes one after the other would take N drains. A drain still respects
    PodDisruptionBudgets (NP-113). When the control plane is not available, there is no workload cluster to drain
    into, so the operator deletes the virtual machines as ETCD-071 does for etcd members, and the deletion completes,
    as CP-092 asks of control planes.

**Porting**

34. **Port the etcd controllers, and do not extract shared logic first (D14, issue #522).** See
    [Porting the etcd controllers](#porting-the-etcd-controllers). The owner can overrule it, and #522 then comes
    before #524.

## Design

### The API (NP-001 to NP-005, NP-060 to NP-065)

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

`LocalPersistentVolumeClaimReference` already requires a non-empty name (ETCD-004), which gives NP-003.
`api/v1alpha1/nodepool_types.go` holds the kind:

```go
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 40 && self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')",message="the name must be a DNS label of at most 40 characters"
type NodePool struct { ... }

type NodePoolSpec struct {
    // +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.controlPlaneRef cannot be changed"
    ControlPlaneRef LocalControlPlaneReference `json:"controlPlaneRef"`
    // +kubebuilder:default=1
    // +kubebuilder:validation:Minimum=0
    // +optional
    Replicas *int32 `json:"replicas,omitempty"`
    BootImage BootImage `json:"bootImage"`
}

type NodePoolStatus struct {
    // +optional
    Replicas int32 `json:"replicas,omitempty"`
    // +optional
    ReadyReplicas int32 `json:"readyReplicas,omitempty"`
    // +listType=map
    // +listMapKey=type
    // +optional
    Conditions []metav1.Condition `json:"conditions,omitempty"`
}
```

`LocalControlPlaneReference` has a `name` with `MinLength=1`, like the reference of `spec.etcdRef`, and reuses that
type if it fits. All validation is in the CRD, which gives NP-005 and NP-065. The printer columns of
[API changes](spec.md#api-changes) are markers on the type.

### The internal kinds

The internal kinds follow the etcd ones field by field, without what only etcd needs:

- `WorkerNodeDeployment`: `spec.replicas`, `spec.revisionHistoryLimit`, `spec.template` (a `WorkerNodeTemplateSpec`),
  and the rollout status of `EtcdNodeDeployment`, with the strategy fixed to a surge of one.
- `WorkerNodeSet`: `spec.replicas`, `spec.template`, and the counts of `EtcdNodeSet`.
- `WorkerNode`: `spec.bootImage`, `spec.controlPlaneRef`, `spec.sshPrivateKeyRef`, and `spec.sshPublicKeyRef`;
  `status.virtualMachineInstanceRef`, `status.userDataRef`, `status.conditions` with the types `ImageChecked`
  (with the failed checks in the message), `Joined`, `Ready`, `Draining`, and `NameConflict`, and
  `status.nodeName`. There is no `AsFirstNode`, no peer Service, and no certificate of etcd.

The template holds `bootImage` and `controlPlaneRef`. A change of `bootImage` is a new template hash, so a new Set,
which is how the replacement of the first part works. `spec.replicas` is not in the template, so changing it scales
the current Set without a new one (NP-090, NP-035).

### Porting the etcd controllers

Sizes in lines of Go without tests, on `main` at the time of writing:

| Code | Lines | What a port does with it |
|---|---|---|
| `controllers/etcdnodedeployment` | 1165 | Copied and renamed. `stepRollout` and `mayRemoveFrom` change: no first-member rule, no rule that a ready member must remain, scaling up without waiting for readiness (decision 30), and the order of removal of NP-092. The revision and hash bookkeeping (about 600 lines) stays as it is. |
| `controllers/etcdnodeset` | 479 | Copied and renamed. `reconcileEtcdNodes` creates all missing nodes at once, unless a node of the Set has failed the check of NP-020 (NP-022), and `pickEtcdNodeToDelete` gets the order of NP-092. |
| `k8s/etcdnode`, `k8s/etcdnodeset`, `k8s/etcdnodedeployment` | 557 | Copied and renamed, with the options of the new fields. |
| `api/v1alpha1` internal types | 518 | New types, smaller than the etcd ones. |
| `controllers/etcdnode` | 1965 | Not copied. The node controller is new: boot, check, join, drain. It shares the virtual machine, the cloud-init data, the login user, and the host key with etcd members (`vmi.go`, `hostkey.go`, `templates/cloud-init.tmpl`, about 600 lines), which move to a shared package `controllers/internal/guest` under the existing etcd tests before the node controller uses them. |

So the port duplicates about 2200 lines, of which about 1200 are the same code with other names: the revision
bookkeeping of the Deployment controller, the expectations and the owner lookups of the Set controller, and the
helpers of `k8s/`. Extracting them first (#522) would mean making that code generic over three pairs of API types
before the second user exists, and parameterizing exactly the parts that differ, the rules of `stepRollout` and of
the Set. The parts that differ are the ones that matter for correctness, and keeping them as two readable copies is
safer than one abstraction with switches. The guest code is different: it is the same behavior for members and
nodes, so it is shared from the start. Whether the duplicated bookkeeping is worth extracting is better judged after
M4, when both copies have tests; issue #522 can be closed, or kept for then.

### Booting (NP-010 to NP-014)

The internal kinds carry the `BootImage` down to the `WorkerNode`, as the etcd kinds carry
`ImagePersistentVolumeClaimRef` today. `k8s/vmi` gets `WithContainerDiskVolumeSource(image string)`, next to
`WithEphemeralVolumeSource`, and the node controller picks one by the source. A containerDisk volume is ephemeral
by nature, and a PersistentVolumeClaim is used as an ephemeral volume, which gives NP-011 and NP-012. A missing
claim is detected before the virtual machine is created, and the controller watches PersistentVolumeClaims, mapped
to the node pools that name them, for NP-013. An ephemeral volume keeps reading the claim as the backing image
of its overlay while the virtual machine runs, so the claim is in use by the Pod of the virtual machine, and the
protection of claims in use by Kubernetes keeps a deleted claim in `Terminating` until the last such Pod is gone.
That gives NP-014; the end-to-end test makes sure of it.

The VirtualMachineInstance of a node is named after the `WorkerNode`, `<name>-<hash>-<suffix>` (NP-080), and gets the
cloud-config with `hostname` set to that name, the login user (NP-086), and the host key (NP-087).

### Waiting for the control plane (NP-070 to NP-072)

The `NodePool` controller reads the `ControlPlane` object and watches it, mapped to the node pools that name it. While
it is not available, the controller sets the Deployment to the number of nodes that exist, so that the Set creates
nothing, and the node controller neither joins nor drains. Because nothing is kept in memory, a restart changes
nothing (NP-072). Each node is a reconcile of its own, with the same limit of concurrent reconciles as the etcd nodes,
so a pool whose virtual machines do not answer holds up only its own reconciles (NP-071).

### Joining (NP-080 to NP-089)

The node controller, after the check of NP-020:

1. Reads the administrator's kubeconfig of the control plane and the certificate of `<name>-ca`, and builds a client
   of the workload cluster through the seam `WorkloadClients` of the control plane controller (issue #517), so that
   envtest can give it a second API server.
2. Creates `kube-system/bootstrap-token-<id>` with a random `<id>` and secret, the keys of NP-082, and
   `expiration` 15 minutes ahead, and records `<id>` in the status of the `WorkerNode`.
3. Runs over SSH, as the login user:

   ```sh
   sudo kubeadm reset --force          # only when an earlier attempt ran
   sudo kubeadm join <host>:<port> \
     --token <id>.<secret> \
     --discovery-token-ca-cert-hash sha256:<hash of the public key of the cluster authority> \
     --node-name <node>
   ```

4. Sets `Joined` once the `Node` object of that name exists, and deletes the token (NP-083). A failed run sets
   `Joined` to `False` with the last line of the standard error, and requeues with a `RequeueError` after 30 seconds,
   doubling up to 5 minutes (NP-085). The token of a failed attempt is deleted before the next one, or expires.

The node is ready when `ImageChecked` and the `Node`'s `Ready` are `True`. The node controller watches nothing in the
workload cluster; it polls the `Node` every 30 seconds while it waits, which keeps NP-123 within a minute.

The token is passed on the command line, not through the cloud-init data, so that the Secret `<node>-userdata` holds
no credential of the workload cluster.

### Changing the size (NP-090 to NP-094)

The `NodePool` controller writes `spec.replicas` to the Deployment. The ported Deployment controller scales the new
Set up to the desired number at once, keeps the bound of desired plus one only while old Sets have nodes (NP-094),
and scales down one node at a time: it lowers a Set by one only when no node of any Set is being removed. The Set
picks the node to remove by NP-092. Removing a node is deleting its `WorkerNode`, whose finalizer drains and deletes
the virtual machine (NP-040 to NP-043).

### A lost virtual machine (NP-100 to NP-102)

The node controller watches the VirtualMachineInstances it owns. When the one of a node is gone or has the phase
`Succeeded` or `Failed`, it sets the condition `Ready` of the `WorkerNode` to `False` with the reason `VMLost`, and
the Set deletes such a `WorkerNode` before anything else and creates a new one, as it does for a node that is too
many. The finalizer then drains the `Node` as one that is not ready (NP-041) and deletes it. The node controller never
creates the VirtualMachineInstance of a `WorkerNode` a second time: it records in the status that it created it, and
a missing one after that is lost.

### Draining (NP-040 to NP-043)

A small package `controller/drain` drains one node through a client of the workload cluster: cordon, list the Pods
of the node, filter out DaemonSet Pods (by owner reference) and static Pods (by the annotation
`kubernetes.io/config.mirror`), create an eviction for each, and report the Pods that are left and the ones whose
eviction was refused. It runs once per reconcile, and the controller requeues with a `RequeueError` until nothing
is left. `k8s.io/kubectl/pkg/drain` would do the same, but pulls in a large dependency for a loop of a few dozen
lines. The `WorkerNode` holds a finalizer that deletes its virtual machine only after the drain has finished
(NP-041), and the `Node` object after the virtual machine is gone (NP-043).

### Deleting (NP-110 to NP-113)

The `NodePool` object has a finalizer. On deletion, the controller deletes the Deployment, which deletes all Sets and
all `WorkerNode` objects at once through the owner references, and waits until the `WorkerNode` objects are gone, then
deletes the Secret `<name>-ssh-keypair` if it owns it. Each `WorkerNode` drains in its own finalizer, so the drains run
at the same time (NP-110). A `WorkerNode` whose control plane is not available skips the drain, the deletion of the
`Node`, and the deletion of its token (NP-111). The finalizers of the etcd kinds work the same way.

### Status (NP-050, NP-051, NP-120 to NP-124)

The `NodePool` controller sets `status.replicas`, `status.readyReplicas`, `Ready`, and `BootImageUpToDate` from the
Sets and `WorkerNode` objects it owns, in the order of the tables, and writes them with server-side apply, retrying
on failure (NP-124), as the etcd controller does (ETCD-110). It watches the internal objects and the `ControlPlane`
object, and the node controller requeues waits and drains within 30 seconds, which keeps NP-051 and NP-123 within a
minute.

### Objects with expected names (NP-130 to NP-134)

The same helpers as ETCD-100 to ETCD-104: `k8s/object` creates only when the name is free, a found object that the
expected owner does not control is reported, and the condition `NameConflict` and its event come from
`controller/conditions`. The `WorkerNode` reports a conflict of its objects in its status, and the `NodePool`
controller lifts it into its condition.

## How each requirement is tested

"envtest" is a test that runs the reconcilers against the API server of envtest, with the seams the etcd tests use:
a `CommandRunner` instead of SSH, which records the commands and answers them, VirtualMachineInstances whose phase and
readiness the test sets, and `WorkloadClients` that point at a second envtest API server as the workload cluster,
where the test creates and marks `Node` objects. "end-to-end" is a new `TestNodePool` in `test/e2e`, on the kind
cluster with KubeVirt of [ADR 0003](../../adr/0003-end-to-end-tests-on-hosted-runners.md), with an `Etcd` object of
one member, a `ControlPlane` object at the version of the node image (D16), flannel installed by the test, and a
`NodePool` of two nodes of the published node image (#477), as D13 sizes it.

| Requirement | Test | How |
|---|---|---|
| NP-001 to NP-005 | envtest | Create and update `NodePool` objects with each invalid value, and check the error and the field. With no manager running, which gives NP-005. Accept a tag with a digest, a registry with a port, and a change of the kind of source (NP-004). |
| NP-060 to NP-065 | envtest | The default, zero and a negative number, a missing and an empty reference, a change of the reference, names of 40 and 41 characters and with upper-case letters. With no manager running, which gives NP-065. |
| NP-010, NP-011 | envtest | The VirtualMachineInstance of a node has a containerDisk volume with exactly the reference, or an ephemeral volume on the claim, as its boot disk. |
| NP-010 | end-to-end | A node pool boots from the published node image (#477) by digest, and the node joins. |
| NP-011, NP-014 | end-to-end | Two nodes boot from the same claim; the claim is unchanged afterwards. Deleting the claim leaves the nodes running. |
| NP-012 | end-to-end | A file written on a node is gone on the node that replaces it, and the claim does not contain it. |
| NP-013 | envtest | No VirtualMachineInstance while the claim is missing; one within a minute after creating it. |
| NP-020, NP-021, NP-022 | end-to-end | A node pool on the stock Ubuntu containerDisk, which has no kubelet, gets one node that does not join, is kept, and is reported as `ImageCheckFailed`. No second virtual machine appears. |
| NP-020 | unit | The output of the script is parsed into the failed checks, for each check. |
| NP-022 | envtest | With the `CommandRunner` failing the check, a pool of one is scaled to three after its node failed, and gets no further node. |
| NP-030 to NP-036 | envtest | With nodes marked ready in the workload cluster, change the image and follow the nodes: one new before each old one goes, at most N+1, a stuck new node stops the rollout, a second change, a change back, a re-apply, and a restart of the manager. |
| NP-030, NP-031, NP-040 | end-to-end | Change the image of a node pool of two nodes from one published image to another, with a Deployment and a PodDisruptionBudget of `minAvailable: 1` on it. The Deployment never has fewer than one available Pod, and both nodes are replaced. |
| NP-040 to NP-043 | unit | The drain package against a fake clientset: which Pods are evicted, a refused eviction (429) keeps the virtual machine, a node that is not ready is not waited on, and the `Node` object is deleted last. |
| NP-050, NP-051 | envtest | Each reason of the table, and the order between them. |
| NP-070 | envtest | No VirtualMachineInstance while the `ControlPlane` object is missing and while `Available` is `False`; one within a minute after it becomes `True`. A node that exists stays when `Available` becomes `False`, is not joined meanwhile, and the second API server gets no write from the node pool meanwhile. |
| NP-071 | envtest | A pool whose `CommandRunner` hangs, and a second pool that gets its nodes ready meanwhile. |
| NP-072 | envtest | Restart the manager with a pool at its size: no `WorkerNode` and no VirtualMachineInstance is created or deleted. |
| NP-080 | envtest | The names of the VirtualMachineInstances, the `hostname` in the cloud-config, and `--node-name` in the join command, for a name of 40 characters. |
| NP-081, NP-082, NP-084 | envtest | The join command that the `CommandRunner` records comes after the check, runs as the login user, has the token of a bootstrap token Secret in the workload cluster with exactly the keys of NP-082, and the hash of the public key of `<name>-ca`. |
| NP-083 | envtest | The token Secret is gone within a minute after the test creates the `Node` object. |
| NP-085 | envtest | A failing join is run again after 30 seconds or more, with `kubeadm reset --force` first, and the node is neither removed nor reported as `ImageCheckFailed`. |
| NP-081, NP-083 | end-to-end | The nodes join, and no bootstrap token of the operator is left in `kube-system` afterwards. |
| NP-086, NP-087 | envtest and end-to-end | envtest checks the cloud-config and the host key check against a `CommandRunner` that presents another key. End-to-end logs in as the login user with the key, fails to log in as the default user of the image and with a password, and compares the host key with the Secret. |
| NP-088 | envtest | The Secret's type, keys, and that it does not change after a reconcile. |
| NP-089 | envtest | Lists every object of the second API server after a join, a scale-down, and a deletion, and checks the managed fields of the node pool's field manager against the list, and that none of these writes is under `kubernetesimal-controlplane-reconciler`. |
| NP-090 to NP-094 | envtest | Scale up from one to three: two `WorkerNode` objects appear before either is ready. Scale down from three to one with nodes in each state: the order of NP-092, one at a time, each drained. Zero and back. A change of `spec.replicas` during a replacement. A re-apply. |
| NP-090, NP-091 | end-to-end | Scale the pool from two to three and back to two: a third `Node` becomes ready, and then one is drained and removed. This is the exit criterion of M4. |
| NP-100, NP-101, NP-102 | envtest | Delete a VirtualMachineInstance, and set another to `Failed`: each node is removed, its `Node` object deleted, and a new one created. A `Node` that is not ready with a running virtual machine is left. |
| NP-100 | end-to-end | Delete the VirtualMachineInstance of a joined node: a new node becomes ready, and the old `Node` object is gone. |
| NP-110 to NP-113 | envtest | Delete a pool of three: all three drained at the same time, the Secrets and tokens gone, the object gone last. Delete one whose `ControlPlane` is gone, and one whose drain is blocked by a refused eviction. The `ControlPlane` and `Etcd` objects unchanged. |
| NP-110 | end-to-end | Delete the pool: its `Node` objects and virtual machines are gone, and the `ControlPlane` stays `Available`. |
| NP-120 to NP-124 | envtest | The counts and each reason of `Ready` with its order, the fields of the conditions, and a write of the status that fails once. |
| NP-130 to NP-134 | envtest | For each expected name, an object that the test created first: left as it is, not used, no progress, the condition and the event, and the deletion leaves it. |

Envtest has no kubelet and no KubeVirt, so the readiness of nodes, the check of the image, and the join are faked
there through the seams above, and the end-to-end tests show them for real.

## Order of work

Each step is one issue of #495, test first, and leaves the tests passing. The kinds are not installed until step 6:
their CRDs are generated into `config/crd/bases`, which envtest reads, but they are added to
`config/crd/kustomization.yaml`, and the manager starts their controllers, only once a pool can be created, scaled,
replaced, and deleted, so that no build of `main` installs a kind that half works. Until then, nothing changes for
users, and the pull requests get the label `skip-changelog`.

1. **The specification (#521, this pull request).** Both parts become `approved`.
2. **The `NodePool` kind (#523).** `BootImage`, `NodePool`, their markers, and the generated CRD. Claims NP-001 to
   NP-005 and NP-060 to NP-065.
3. **The internal kinds, and a pool at its size (#524).** The ported Deployment and Set controllers, the `NodePool`
   controller up to the Deployment, a node controller that creates the virtual machine, and the status. Claims
   NP-010, NP-011, NP-013, NP-070 to NP-072, NP-088, NP-090, NP-120 to NP-124, and NP-130 to NP-134, with readiness
   faked.
4. **Create a node: boot, check, join (#525),** after #517 (the objects for joining and `WorkloadClients`) and #496
   (the login user). The move of the guest code to `controllers/internal/guest` comes first, as a commit without a
   change of behavior. Claims NP-020 to NP-022 (envtest and unit), NP-080 to NP-087, and NP-089 for the join. Its
   pull request also joins a node by hand on the local dev machine, and says so.
5. **Drain, and scale down (#526).** `controller/drain` and the finalizer. Claims NP-040 to NP-043, NP-091 to NP-094,
   NP-100 to NP-102, and NP-089 for the drain.
6. **Replace the nodes when the image changes (#527), and delete a node pool (#528),** in either order, both after
   step 5. #527 claims NP-030 to NP-036, NP-050, and NP-051; #528 claims NP-110 to NP-113. The second of the two to
   be merged adds the CRDs to `config/crd/kustomization.yaml`, starts the controllers in the manager, adds the RBAC
   rules of [Permission changes](spec.md#permission-changes) through the markers, adds a sample, and comes with the
   change file that announces node pools.
7. **The end-to-end tests of node pools (#529),** after #513's add-ons (#518, #519) and step 6. `TestNodePool` and
   its job, which the owner adds under `.github/`. Claims the end-to-end rows of the table, among them NP-012, NP-014, and NP-021, which no other step claims. After
   this step every requirement is claimed, and the specification becomes `implemented`.
8. **The revision of the etcd specification in M2** adds `spec.bootImage` to `Etcd` (decision 2). It is independent
   of the steps above.

## Risks

- **Pulling a node image on a hosted runner may be slow.** The image is expected to be large. #476 measures it
  before the end-to-end tests depend on it.
- **The pattern of NP-002 may reject a valid reference.** It follows the grammar of the reference of the
  distribution project, simplified. The envtest cases include a registry with a port and a nested repository.
- **A drain without a time limit can stall a rollout forever.** NP-050 and NP-121 make it visible as `DrainBlocked`.
- **Two copies of the rollout code can drift.** A fix in one has to be checked against the other. The pull requests
  that touch either name the other in their description until #522 is decided after M4.
- **The end-to-end job of node pools needs more memory than the others.** Two nodes of 2 GiB, one etcd member, and a
  control plane of two replicas left about 7.4 GiB free in #508, so the job fits on a hosted runner, with little room
  for a third node during the scale-up test. If it does not fit, the test scales from one to two instead.

## The revision of issue #739

The revision of [issue #739](https://github.com/kkohtaka/kubernetesimal/issues/739) replaces the exact match of
versions of NP-020, which decision 8 had foreseen, and adds NP-140 to NP-145. It was written from the experiment of
[#738](https://github.com/kkohtaka/kubernetesimal/issues/738#issuecomment-8184019683), which ran the check as it is
and, in one run, a check that accepts the minor version before. The
[plan of upgrades](../upgrade/plan.md#upgrades-of-the-kubernetes-version-739) has the facts, sorted into documented,
seen, and inferred, and the decisions that cross the layers. Nothing was run for this revision.

### Decisions of the revision of issue #739

Decided by the owner on 2026-12-31, each as recommended, with the options that were not taken in the
[plan of upgrades](../upgrade/plan.md#decided-by-the-owner-on-2026-12-31):

35. **The patch version of a node does not have to be that of the control plane** (NP-020): only the minor version
    counts. It is decision 28 there, and it replaces D16 of #495 (decisions 8 and 18).
36. **A pool whose image is of the minor version before that of the control plane can still add and replace nodes,
    while the control plane is exactly one minor version ahead** (NP-143). It is decision 29 there. A test has to
    join such a node for every pair of versions.

Decided while drafting, for the owner to overrule:

37. **A node whose version is ahead waits, and so does a node that is checked before the control plane has reported
    a version** (NP-140, decision 33 of the plan of upgrades). It is not failed, so NP-021 and NP-022 leave it
    alone, and it is checked again by itself.
38. **The check compares with `status.version` of the control plane at the time of the check, and a node is checked
    until it passes or fails, and then never again** (NP-142, NP-144). A node that has joined is not judged a second
    time when the control plane moves: Kubernetes lets its kubelet stay behind.
39. **A node that has failed stays failed,** also when the control plane changes and when the operator is upgraded
    (NP-144, NP-145). The user changes the image, as today. Not taken: judging failed nodes again whenever the
    version of the control plane changes, which would make a failure something that comes and goes.
40. **The kubelet and kubeadm are each compared with the control plane, not with each other** (NP-020). The contract
    asks for one version in an image; an image with two is outside it, and joins when both are accepted.
41. **One reason, `WaitingForControlPlaneVersion`, in both conditions** (NP-050, NP-121). In `Ready` too, because
    the `Ready` of a `Cluster` object names the reason of the `Ready` of its pool (CLUSTER-073).
42. **Two minutes from the control plane to the join** (NP-140): up to a minute until the pool notices, as for
    NP-070, and the time of one check in the virtual machine.
43. **The specification is `approved` again** until #741 has implemented the revision, because `make spec-check`
    asks for a test of every requirement of an `implemented` one.

### Design of the revision of issue #739

In `controllers/workernode` and `controllers/nodepool`. The public API gets two reasons and no field.

- **The script** (`templates/check-image.sh.tmpl`) no longer gets the expected version. It checks the cgroup and
  containerd as today, and prints what `kubelet --version` and `kubeadm version -o short` report, one line each in
  a fixed form, on its standard output. It still writes to nothing and can run again.
- **The judgment** is a pure function in `imagecheck.go`: from the `status.version` of the `ControlPlane` object and
  the two reported versions to one of pass, wait, and fail with the message of NP-144. The reconciler reads
  `cp.Status.Version` where it reads `cp.Spec.Version` today.
- **The internal kind.** The condition `ImageChecked` of a `WorkerNode` object gets a third state: `False` with the
  reason `WaitingForControlPlaneVersion`, next to `ImageCheckPassed` and `ImageCheckFailed`.
  `HasFailedImageCheck` stays true for `ImageCheckFailed` only, so the set controller, which holds back further
  nodes after a failure (NP-022), treats a node that waits as a node that is not ready yet. Nothing of the template
  of a node changes, so the release creates no new set (UPG-012).
- **Checking again.** A node that waits is reconciled again as a node that waits for an available control plane is
  (NP-070): with a `RequeueError`, and on a change of the `ControlPlane` object.
- **The conditions of the `NodePool` object** get the new rows, from the condition of the `WorkerNode` objects.
- **The ported controllers.** The WorkerNodeDeployment and WorkerNodeSet controllers do not change. The etcd side
  has no check of an image, so there is no other copy to compare with.

### How the requirements of the revision of issue #739 are tested

"envtest" is the harness of the node pool tests, with the fake `CommandRunner`, which here answers the check with
versions that the test chooses, and a `ControlPlane` object whose status the test writes.

| Requirement | Kind of test | How |
|---|---|---|
| NP-020, NP-144 | unit, envtest, end-to-end | Unit: the judgment for a table of versions of the control plane, of the kubelet, and of kubeadm, with the text of each failure; the script against stub binaries. envtest: a node of the same minor version with another patch passes and joins; a node two minor versions behind fails, with the versions in the message of `ImageCheckFailed`, and stays failed after the status of the control plane changes. End to end, the existing tests of node pools. |
| NP-140 | envtest | A node of the next minor version does not join and is not failed; a second node is created from the same image; after the test raises `status.version`, the fake records `kubeadm join` within two minutes. The same for a control plane without `status.version`. |
| NP-141 | envtest, end-to-end | envtest: the image is changed before the version, at the same time, and after it; no old node is removed while the new one waits, and the pool ends with new nodes only. End to end, `TestClusterUpgrade` (#743). |
| NP-142 | envtest | The status of the control plane is raised by a minor version: the fake records no check and no drain, and the nodes stay. |
| NP-143 | envtest, end-to-end | envtest: with the control plane one minor version ahead, a scale-up and a lost virtual machine. End to end, a node of the `v1.36.8` image on a control plane at `v1.37.0`, as the plan of upgrades says for UPG-066. |
| NP-145 | envtest | `WorkerNode` objects with the conditions that the release before wrote, passed and failed; a restart of the manager; the fake records no check. |
| NP-050, NP-121 | unit, envtest | A unit test of each new row and its place in the order; the envtest of NP-140 reads both conditions. |

Every requirement can be verified automatically.

### Order of work for issue #741

One pull request, or two in this order. Each writes its tests first.

1. **The check reports, and the operator judges** (NP-020, NP-142 to NP-144): the script, the judgment with its
   unit tests, and the envtests. A node whose version is ahead still fails after this step, with the new message.
2. **The node that waits** (NP-140, NP-141, NP-145, NP-050, NP-121): the third state of `ImageChecked`, the rows of
   the conditions, and the envtests of the three orders. A change file: a node pool accepts nodes of the minor
   version before that of its control plane, and waits for a control plane that is behind its image.

The specification is `implemented` again with the step that claims the last of NP-140 to NP-145. Until #740 is
merged, `spec.version` of a control plane cannot change, so the second step is seen only with an image that is
ahead of a control plane.

### Not verified by the revision of issue #739

- **That `kubeadm join` of the version before reads the `kubeadm-config` and the `kubelet-config` of every later
  control plane.** Seen once, for `v1.36.8` on `v1.37.0`.
- **The output of `kubelet --version` and `kubeadm version -o short` for versions other than those two.**
- **A node of a later patch version than its control plane.** Kubernetes has no rule about it; nothing here ran it.

## The revision of issue #852

The revision of [issue #852](https://github.com/kkohtaka/kubernetesimal/issues/852) makes the check before a node
joins look for the CNI plugin `portmap` when the control plane has `Cilium`, and names the CNI plugins in the
contract of a node image (NP-020, NP-140, NP-146 to NP-148). It follows from
[ADR 0022](../../adr/0022-host-ports-with-cilium-through-the-portmap-plugin.md), which measured that a node without
the binary starts no Pod at all, also none without a host port, while it stays `Ready` and `AddonsReady` stays
`True`. Nothing was run for this revision.

### Decisions of the revision of issue #852

Decided by the owner on 2027-01-02, decision D10 of the breakdown of M7:

44. **The check looks for `portmap` in `/opt/cni/bin` with `Cilium`, and not with `None`** (NP-146, NP-147). With
    `None` the plugin of the user may not need it.
45. **The contract of a node image names the CNI plugins that the package `kubernetes-cni` installs.**
46. **A node that has passed the check is not checked again after an upgrade of the operator** (NP-148), the same
    rule as NP-145.

Decided while drafting, for the owner to overrule:

47. **Present means a regular file, or a link to one, that `root` can execute** (the terms). That is what the
    runtime needs to call it. Not taken: running `portmap` with `CNI_COMMAND=VERSION` and comparing the versions of
    the CNI specification that it supports, which would be a second program the check runs in the guest, with its own
    output to parse, for a case that ADR 0022 did not see; the known limitations say so.
48. **Only `portmap`, not every plugin of the package.** The operator chains no other plugin, and Cilium brings its
    own `cilium-cni`. The contract names the package so that an image that misses another plugin is outside it, as
    with every item the check does not cover.
49. **A missing binary fails, it does not wait** (NP-146, NP-140). A node that waits is checked again until it
    passes, so a node without the binary would wait forever, and the user would not see why. It fails with the other
    failures, in one message.
50. **No new reason.** The failure is one more check in the message of `ImageCheckFailed`, as the cgroup and
    containerd are. The public API does not change.
51. **The specification is `approved` again** until the implementation of issue #852 is merged, as decision 43 says
    for the revision of issue #739.

### Design of the revision of issue #852

In `controllers/workernode` only. No kind, field, reason, default, validation, or permission changes, and
`make api-check` has nothing to report.

- **The script** (`templates/check-image.sh.tmpl`) gets one value, whether to look for `portmap`. When it is set,
  the script tests `/opt/cni/bin/portmap` with `test -f` and `test -x`, as `root`, and on failure writes one line
  `image-check-failed: portmap: /opt/cni/bin/portmap is not an executable file, and the network plugin Cilium
  needs it` to its standard error and exits with 1, as the other checks do. When it is not set, the script has no
  such test. It still writes to nothing and can run again.
- **The reconciler** renders the script with the value set when `spec.network.plugin` of the `ControlPlane` object
  that it already reads is `Cilium`. The judgment does not change: a failed check on the standard error makes the
  node fail, before versions are compared (NP-140), because `judgeImageCheck` already puts every failed check first.
- **The upgrade of the operator** (NP-148) needs no code: `reconcileImageCheck` returns at once for a node whose
  condition `ImageChecked` has a result, and a node that waits has none.
- **The fake image** (`test/fakeimage`) gets a field for the binary, and the bash stand-in for `test` that answers
  for `/opt/cni/bin/portmap` and hands every other call to the builtin. `Good` has the binary, and `Stock` does not.
- **The specification of control planes.** Its known limitation that says that nothing looks for the plugin, and
  its precondition of the nodes, are brought in line with NP-146 in the same pull request as the code, once it is
  true. No requirement there changes.
- **The ported controllers** do not change. The etcd side has no check of an image.

### How the requirements of the revision of issue #852 are tested

"envtest" is the harness of the node pool tests, with the fake `CommandRunner` that runs the script on a fake image.

| Requirement | Kind of test | How |
|---|---|---|
| NP-146 | unit, envtest, end-to-end | Unit: the script on a fake image without the binary, with a binary that cannot be executed, and with a directory in its place fails the check `portmap`, with the path in the message; with the binary it passes; without the binary and with versions ahead, or with no version of the control plane, it fails. envtest: with a control plane of `Cilium`, a node of an image without the binary does not join, is kept, no second node is created from its image, and `BootImageUpToDate` is `ImageCheckFailed` with the message of NP-146; in a replacement, the old nodes stay. End to end: the node of the stock Ubuntu image, which has no `/opt/cni/bin/portmap`, fails with the check `portmap` in the message, and the nodes of the node image, which have it, pass and join. |
| NP-147 | unit, envtest | Unit: with `None`, the script that is rendered does not mention `/opt/cni/bin`, and an image without the binary passes. envtest: with a control plane of `None`, a node of an image without the binary joins. |
| NP-148 | envtest | `WorkerNode` objects whose `ImageChecked` says passed, on an image without the binary, and a control plane of `Cilium`; a restart of the manager; the fake records no check, no drain, and no deletion. A failed node stays failed. A node that waits, on an image without the binary, fails once the control plane reports a version. |
| NP-020, NP-140 | unit, envtest | The existing tests, with the fake image of `Good` now having the binary, and the cases of NP-146 that combine versions ahead with a missing binary. |

Every requirement can be verified automatically. No end-to-end test makes a real node image without the binary:
the stock image stands in for it, and the envtests cover the rest.

### Order of work for issue #852

One pull request. Its tests come first, in their own commit: the fake image, the unit tests of the script, and the
envtests. Then the script and the reconciler, the specification of control planes brought in line, the
specification `implemented` again, and a change file: with `Cilium`, a node without `/opt/cni/bin/portmap` no longer
joins, and its `NodePool` object says why.

### Not verified by the revision of issue #852

- **A real node image without the binary.** The stock image has no Kubernetes at all; a node image that has the
  kubelet but not `portmap` was not built.
- **Physical machines.** They join in M7, later than this check.
