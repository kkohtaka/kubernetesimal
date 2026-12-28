# 0016. The `Cluster` kind contains the settings of its layers and owns what it creates

- Status: proposed
- Date: 2026-12-28

## Context

M5 of the [roadmap](../roadmap.md) asks for one resource that creates a whole cluster: "A `Cluster` resource that
owns etcd, the control plane, and the node pools." Its first exit criterion is that one manifest creates a working
cluster in an end-to-end test.

Today a user writes three kinds of objects and links them by name: an `Etcd`, a `ControlPlane` whose `spec.etcdRef`
names the `Etcd`, and one `NodePool` per pool whose `spec.controlPlaneRef` names the `ControlPlane`
([etcd](../specs/etcd/spec.md), [control planes](../specs/controlplane/spec.md),
[node pools](../specs/nodepool/spec.md)). Each layer has its own controller, its own conditions, and its own rules for
deletion.

Kubernetesimal defines a `Cluster` kind of its own because it does not conform to Cluster API. ADR 0007 left that
question to the start of M4, and the owner answered it on 2026-12-22, as D1 of
[#495](https://github.com/kkohtaka/kubernetesimal/issues/495): kubernetesimal stays independent and builds its own
node pools, and a Cluster API provider can be added later as a thin layer over `ControlPlane`. The reasons are in
the decision comment on [#452](https://github.com/kkohtaka/kubernetesimal/issues/452), and the measurements in
[#451](https://github.com/kkohtaka/kubernetesimal/issues/451). Both issues are still open in M3, for the owner.

### What the layers already do

This record leans on these requirements, as the specifications state them on 2026-12-28. Where it says how the code
behaves, that was read from the code on the same day.

- **Names.** A `ControlPlane` name has at most 53 characters and begins with a lower-case letter (CP-008). A
  `NodePool` name has at most 40 characters (NP-064). An `Etcd` name has no limit of its own.
- **Deleting a node pool.** A deleted `NodePool` drains all of its nodes at the same time (NP-110), and a drain that a
  PodDisruptionBudget blocks holds up the deletion (NP-113). While the control plane is not available, the virtual
  machines are deleted without a drain (NP-111). A control plane that is being deleted counts as not available
  (the terms of the node pool specification). The code checks this again in every round of the removal of a node,
  so a drain that has started stops once the deletion of the `ControlPlane` has started.
- **Deleting a control plane** neither needs nor changes its etcd cluster (CP-092).
- **Deleting an etcd cluster** does not depend on its members (ETCD-071), and removes the PersistentVolumeClaims of
  the data disks before the `Etcd` object is gone (ETCD-180).
- **Objects that the operator does not own.** Each layer leaves an object with an expected name that it does not own
  as it is, uses nothing of it, and goes no further while it is there (ETCD-100 to ETCD-104, CP-100 to CP-104,
  NP-130 to NP-134). Owning means an owner reference with `controller: true`.
- **One etcd cluster, one control plane.** Of the `ControlPlane` objects that name the same `Etcd` object, only the
  one that was created first gets an API server (CP-023).
- **A field of a child that the operator writes.** The control plane controller writes
  `spec.controlPlaneEndpoint` of a `ControlPlane` itself, with server-side apply, forcing ownership of that one
  field.
- **Defaults.** The default `spec.version` of an `Etcd` is 3.5.1, older than what Kubernetes v1.37 needs.

### Why now

The owner adopted the decisions below on 2026-12-28, as D1, D3 to D6, and D9 of the breakdown of M5
([#656](https://github.com/kkohtaka/kubernetesimal/issues/656)). The specification of the kind
([#649](https://github.com/kkohtaka/kubernetesimal/issues/649)) comes next, and every later issue of the kind builds
on it. This record writes the decisions down with the options that were not taken.

Who installs the network plugin, D2 of #656, is still open. It is not part of this record and gets a record of its
own once it is decided.

## Options

### 1. Does a `Cluster` contain the settings of its layers, or name existing objects?

- **(a) It contains them.** `spec.etcd`, `spec.controlPlane`, and `spec.nodePools[]` hold the settings, and the
  operator creates the children. One object is one cluster.
- **(b) It names objects that the user creates**, as a `ControlPlane` names its `Etcd`. The `Cluster` adds little
  beyond a combined status, and a cluster is still three manifests or more: the first exit criterion of M5 is not
  met.
- **(c) It names a template**, as a ClusterClass of Cluster API does. This is a second API on top of the first, with
  the questions of how a change of a template reaches the clusters made from it, and it is more than M5 needs.

### 2. How is a `Cluster` deleted?

- **(a) All three kinds of children at the same time, without draining.** Because the `ControlPlane` is being
  deleted, the node pools take the path of NP-111.
- **(b) In order: the node pools with a drain, then the control plane, then etcd.** A drain moves Pods to other nodes
  of a cluster that is going away, which helps nobody, and a PodDisruptionBudget that allows no eviction holds up the
  deletion of the whole cluster for as long as it exists (NP-113). Each step also waits for the one before.
- **(c) All at the same time, with a drain.** The node pool specification does not allow it: with the control plane
  being deleted, NP-111 deletes the virtual machines without a drain. It would mean revising NP-111 for a drain that
  serves no purpose.

### 3. What happens when a user changes or deletes a child directly?

- **(a) The operator puts back what it writes, creates a deleted `NodePool` again, and does not create a lost `Etcd`
  or `ControlPlane` again.**
- **(b) It creates every child again.** A new `Etcd` has empty data, and a new `ControlPlane` has new authorities:
  the nodes and every kubeconfig stop working, and what comes back is another cluster under the same name.
- **(c) It creates the children once and leaves them alone.** A child can then drift away from the `Cluster` without
  anyone noticing, and what the `Cluster` says is no longer true.

### 4. What does the status of a `Cluster` say?

- **(a) Summary conditions:** whether the API server answers, whether everything is ready and if not which layer
  holds it up, and whether a name is taken.
- **(b) Copies of the status of the children.** The status grows with every field of a layer, says the same thing
  twice, and has to be rebuilt after a move of M8, where the status is not carried over (ADR 0007).

### 5. Are existing objects adopted, and can the layers still be used alone?

- **(a) Not adopted, and the layers stay usable on their own.**
- **(b) An existing object with the name of a child is adopted.** This breaks the rule that each layer follows
  (ETCD-100, CP-100, NP-130), and takes over an object of unknown origin: an `Etcd` with the data of another cluster
  would become the etcd cluster of this one.
- **(c) The three kinds become internal parts of `Cluster`.** `Etcd` is in the only release, v0.1.0, so its users
  would lose it. It also closes the way to a node pool that joins a cluster from outside (M7) and to a Cluster API
  layer over `ControlPlane`.

### 6. The name of the kind

- **(a) `Cluster`,** the word of the roadmap.
- **(b) Another name, such as `KubernetesCluster`.** It avoids that `kubectl get cluster` is ambiguous on a
  management cluster that also has Cluster API. That situation does not exist today, and the full name of the
  resource answers it when it does.

## Decision

Option (a) of each question.

1. **A `Cluster` contains the settings of its layers, and the operator creates the children.** The `Etcd` and the
   `ControlPlane` have the name of the `Cluster`, and a `NodePool` is named `<cluster>-<pool>`. `spec.etcd.version`
   is required and has no default, because the default of `Etcd` is too old for the Kubernetes version that the
   operator is tested with. A `Cluster` may have no node pool. A child is owned through an owner reference with
   `controller: true`, as everywhere else in the operator.
2. **On deletion the three kinds of children are deleted at the same time, and the nodes are not drained.** The
   `Cluster` is gone only after all of its children are gone.
3. **A direct change of a child is put back; a direct deletion is answered by kind.** The operator writes the fields
   that it sets on a child again, with server-side apply, within one minute, and leaves the fields that it does not
   write, such as `spec.controlPlaneEndpoint` of a `ControlPlane`. It creates a `NodePool` again that was deleted
   directly. It does not create an `Etcd` or a `ControlPlane` again that is gone after it had existed, and reports
   the loss in a condition, whose name and reason the specification sets: a new one would not be the same cluster,
   and leaving the gap is where a restore of M6 ([#599](https://github.com/kkohtaka/kubernetesimal/issues/599)) can
   come in.
4. **The status has the conditions `Available`, `Ready`, and `NameConflict`.** `Available` says that the API server
   answers. `Ready` says that etcd is ready, the control plane is available with its add-ons and its tunnel ready,
   and every node pool is ready, and while it is `False` it names the first layer that holds it up. `NameConflict`
   says that an object with the name of a child exists and is not owned. Beyond the conditions the status stays
   small, such as the endpoint of the control plane and the version, and holds nothing that cannot be rebuilt.
5. **An existing object with the name of a child is not adopted:** `NameConflict` becomes `True`, and the operator
   does not go on for that child. **`Etcd`, `ControlPlane`, and `NodePool` stay usable on their own.** The
   documentation presents `Cluster` as the way in, and the three kinds as its parts.
6. **The kind is named `Cluster`.**

The reasons, in the order of their weight:

1. **One object is what M5 is for.** Only option 1 (a) gives a cluster from one manifest. The children are the
   layers that exist, specified and tested, so the `Cluster` adds a controller that writes three kinds of objects,
   and no new way of running etcd, a control plane, or nodes.
2. **The children already know how to go away on their own.** CP-092, ETCD-071, ETCD-180, and NP-111 each say that
   the deletion of one layer does not wait for another. Deleting all of them at once uses that, and draining the
   nodes of a cluster that is being deleted protects nothing.
3. **A cluster is its data and its authorities.** Creating a lost `Etcd` or `ControlPlane` again would look like a
   repair and hand over another cluster. A `NodePool` holds no state that a new one lacks, so creating it again is a
   repair.
4. **Each layer already reports its state.** The `Cluster` says whether the whole is usable and where it is held up,
   and points to the child for the details. A status that holds nothing else can be rebuilt after a move.
5. **The rule of not adopting is the rule of every layer.** The `Cluster` follows it instead of making an exception,
   and keeping the layers public keeps the paths of M7 and of a Cluster API layer open.

**What is not proven.** The deletion of decision 2 rests on the specifications and on reading the code. Nothing has
deleted the three kinds at the same time yet. Experiment E1 of #656 does that in the environment of the end-to-end
tests, with a PodDisruptionBudget that allows no eviction, and in a second run with the `Etcd` deleted 30 seconds
before the others. It is to confirm decision 2 before the specification of the kind (#649) is drafted. If it
speaks against it, this record changes and the owner decides again.

## Consequences

### For the specification of the kind (#649)

- It sets the fields. Following S3 of #656, the embedded settings are types of their own and share only `BootImage`
  and `DataDisk` with the layers. It contains no setting that the layers lack.
- **Names.** The names of the children are fixed by the name of the `Cluster`, so the limits of the layers apply to
  it: at most 53 characters, beginning with a lower-case letter, as for a `ControlPlane`, and a pool whose
  `<cluster>-<pool>` is longer than the 40 characters of a `NodePool` is rejected (S6 of #656).
- **Names of Secrets.** Because the `ControlPlane` has the name of the `Cluster`, its Secrets are `<cluster>-ca`,
  `<cluster>-proxy`, `<cluster>-sa`, and `<cluster>-kubeconfig`, the names that Cluster API uses (ADR 0007). The
  authority of etcd stays in `ca-<cluster>`, the name of the etcd layer, and not in Cluster API's `<cluster>-etcd`,
  and the Secrets carry neither the type nor the label of Cluster API.
- **Deletion.** Because a `Cluster` is gone only after its children, the operator holds it with a finalizer, deletes
  the children itself, and waits for them. The owner references alone would let the garbage collector remove the
  `Cluster` first. By the specifications of the layers, a deletion leaves nothing behind in the management cluster,
  and the `Node` objects and bootstrap tokens of NP-111 stay in a workload cluster that no longer exists. E1 checks
  the first half.
- **Remembering that a child existed.** Decision 3 needs to tell an `Etcd` or a `ControlPlane` that is lost from one
  that was never created. Once the child is gone, the management cluster holds no trace of it that the operator owns,
  so the fact has to be kept on the `Cluster` object itself. Kept in the status, it would be the one thing there that
  cannot be rebuilt from the children, against decision 4, and a move does not carry the status over (ADR 0007).
  Kept in the metadata, such as an annotation, it is carried over, but a user can remove it. The specification
  chooses, and says what happens when the fact is lost.
- **Two writers of the `spec` of a `ControlPlane`.** The `Cluster` controller applies the fields it sets, and the
  control plane controller applies `spec.controlPlaneEndpoint`. Experiment E2 of #656 checks in envtest that the two
  field managers do not conflict.
- **Rejections of a child.** What a child rejects, such as a changed `version`, `serviceCIDR`, or `podCIDR`, the
  `Cluster` rejects with the same rule (S5 of #656), so that an update of a child does not keep failing without a
  sign on the `Cluster`.
- **A deleted `NodePool` comes back empty.** A direct deletion drains and removes all of its nodes (NP-110), and the
  operator creates the pool again once the old object is gone. Removing a pool from `spec.nodePools` deletes it the
  same way, without creating it again (S7 of #656).

### For users

- One object gives a cluster. Whether its nodes become ready without a further step depends on D2.
- Deleting a `Cluster` does not drain its nodes. A workload that needs a graceful end has to be ended before.
- A `NodePool` that a user creates and that names the control plane of a `Cluster` keeps working as the node pool
  specification says. The `Cluster` does not own it, does not count it in its status, and does not delete it. It
  stays when the `Cluster` is deleted, and once it is deleted itself, NP-111 removes its nodes without a drain.
- A `ControlPlane` that a user creates and that names the `Etcd` of a `Cluster` gets no API server while the
  `Cluster`'s own control plane exists, as CP-023 says. A user who wants different parts uses the three kinds
  directly.

### What is left to later milestones

- **M6 (day-2 operations, `v1beta1`).** The Kubernetes version of a `Cluster` cannot be changed in M5 (S8 of #656),
  and the order of an upgrade is decided with the upgrades. A lost etcd cluster or control plane stays lost until a
  restore brings it back. `Cluster` is one more kind to promote, which is why its fields stay minimal.
- **M7 (an existing cluster).** A `Cluster` may have no node pool, and the three kinds stay usable alone, so
  machines that the operator does not create can join a control plane that a `Cluster` owns. How such machines are
  described is decided there.
- **M8 (self-hosting, [#403](https://github.com/kkohtaka/kubernetesimal/issues/403)).** Ownership is the owner
  reference alone, and the status holds nothing that cannot be rebuilt, so a move rewrites owner references. Where
  the fact that a child existed is kept decides whether it survives a move. The `Cluster` has no pause in M5 (S11 of
  #656). One can be added compatibly if the move needs it.
- **Cluster API.** A Cluster API layer would sit on `ControlPlane`, as D1 of #495 says, independent of this kind.
  On a management cluster that has both, `kubectl get cluster` is ambiguous, and the full name of the resource is
  used.

### What becomes harder

- There are four public kinds instead of three, and two ways to make a cluster. The documentation has to say which
  one to use.
- Every setting of a layer that the `Cluster` passes on exists twice in the API, and each rule on it twice in the
  schema. A table-driven test of the schema keeps them from drifting apart (#650).
- A deleted `Cluster` takes its workloads down without a drain. That is the intent, but it is an easy way to lose
  them.
