---
status: implemented
---

# Clusters

## Purpose

A user describes a whole Kubernetes cluster with one `Cluster` object: its etcd cluster, its control plane, and its
node pools. The operator creates an `Etcd` object, a `ControlPlane` object, and one `NodePool` object per pool from
it, keeps them as the `Cluster` object says, reports in one place whether the cluster is usable, and removes all of it
again. This specification says what the user can rely on.

It is the specification of milestone M5 of the [roadmap](../../roadmap.md), whose goal is that one resource creates a
whole cluster ([issue #649](https://github.com/kkohtaka/kubernetesimal/issues/649), tracked in
[#656](https://github.com/kkohtaka/kubernetesimal/issues/656)).

## Scope

The `Cluster` kind of the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, and everything a user can
observe as a result of creating, changing, and deleting one: its specification and status, the `Etcd`, `ControlPlane`,
and `NodePool` objects that the operator creates for it and their names, how a change of the `Cluster` object reaches
them, what happens when one of them is changed or deleted directly, what the `Cluster` object shows when the API
server rejects what the operator writes to one of them, what it shows of a certificate that is not replaced, of an
update of the version of etcd, of a database of etcd that comes near what its members can serve, and of a member of
the etcd cluster that is missing or does not answer, which changes
of the version of etcd it accepts, how a `Cluster` object is deleted,
and objects with the name of a child that the operator does not own.

In this specification, the **management cluster** is the cluster the operator runs in, and the **workload cluster**
is the cluster that a `Cluster` object describes.

### Out of scope

- **What the layers do.** How an etcd cluster is formed, how a control plane runs, and how a node joins are the
  subjects of the specifications of [etcd clusters](../etcd/spec.md), [control planes](../controlplane/spec.md), and
  [node pools](../nodepool/spec.md). This specification adds no requirement to them and changes none.
- **Installing the network plugin.** A `Cluster` object says which plugin its workload cluster gets
  (CLUSTER-110 to CLUSTER-114) and passes that on to its `ControlPlane` object. That the operator installs Cilium, and
  how, is what the specification of control planes says after its revision
  ([#675](https://github.com/kkohtaka/kubernetesimal/issues/675)).
- **The order of an upgrade of the Kubernetes version.** A `Cluster` object passes a change of `spec.version` and of
  the images of its pools on to its children (CLUSTER-175), and the layers keep the order: the
  [specification of control planes](../controlplane/spec.md) for the components (CP-264), that of
  [node pools](../nodepool/spec.md) for the nodes (NP-140), and the
  [specification of upgrades](../upgrade/spec.md) for the cluster as a whole.
- **Restoring a lost etcd cluster or control plane.** A lost one is reported and not created again (CLUSTER-061).
  M6 specifies a restore ([#599](https://github.com/kkohtaka/kubernetesimal/issues/599)).
- **Adopting existing objects.** An `Etcd`, `ControlPlane`, or `NodePool` object that exists is never taken over by a
  `Cluster` object (CLUSTER-100).
- **Settings that the layers lack.** A `Cluster` object has no setting that an `Etcd`, a `ControlPlane`, or a
  `NodePool` object does not have.
- **Going back to an earlier minor version of etcd, and skipping one.** The `Cluster` kind rejects both, as the
  `Etcd` kind does (CLUSTER-151, CLUSTER-152). The operator has no downgrade
  ([#804](https://github.com/kkohtaka/kubernetesimal/issues/804)).
- **Certificates that the operator does not replace.** The condition `CertificatesUpToDate` is about the
  certificates of the etcd layer, which the operator replaces (CLUSTER-142). The authorities and the other
  certificates of a control plane are valid for ten years and are not replaced
  ([#724](https://github.com/kkohtaka/kubernetesimal/issues/724)), and nothing reports them.
- **A pause, autoscaling, and a scale subresource.** The kind has none.
- **A copy of the kubeconfig.** The administrator's kubeconfig is the Secret `<cluster>-kubeconfig` of the
  `ControlPlane` object (CP-052). The `Cluster` object makes no other.
- **Deleting a `Cluster` object in the foreground.** See [Known limitations](#known-limitations).
- **Moving a `Cluster` object to another management cluster.** M8.
- **Cluster API.** Nothing of Cluster API is installed, imported, or required.
- **Everything under [Known limitations](#known-limitations).**

## Background

[ADR 0016](../../adr/0016-the-cluster-kind-and-what-it-owns.md) decides that a `Cluster` object contains the settings
of its layers and owns what it creates, that its children are deleted at the same time and without draining the nodes,
that a direct change of a child is put back, that a lost `Etcd` or `ControlPlane` object is not created again, that
the status has the conditions `Available`, `Ready`, and `NameConflict`, that existing objects are not adopted, and
that the `Cluster` object holds a finalizer and deletes its children with ordinary deletes. The network plugin is the
decision D2 of #656, which the owner took on 2026-12-28: a required field with the values `Cilium` and `None`
([#674](https://github.com/kkohtaka/kubernetesimal/issues/674) records it).

The `Etcd`, `ControlPlane`, and `NodePool` kinds stay usable on their own. A `Cluster` object is the way in for a user
who wants a whole cluster, and the three kinds are its parts.

### What a cluster needs from its environment

These are preconditions, not requirements. When one does not hold, the behavior is unspecified.

- Everything that the specifications of the three layers list as their preconditions: KubeVirt in the management
  cluster, the images of the etcd members and of the nodes, the network between the virtual machines and the Pods of
  the management cluster, and ranges of addresses that do not overlap those of the management cluster.
- `spec.etcd.version` is a version of etcd that the Kubernetes version of `spec.version` supports. Nothing checks it.
- The node image of every pool has a kubelet and a kubeadm of the minor version of `spec.version`, as the contract
  of a node image says, or, between the two steps of an upgrade, of the minor version before it. A pool whose image
  does not is reported by its `NodePool` object (NP-020, NP-140). Nothing in a `Cluster` object says which version
  an image has, and the operator does not compare `spec.version` with the images.
- Nobody removes or changes the owner reference of a child, and nobody deletes a `Cluster` object in the foreground.

### Terms

- A **cluster** is what one `Cluster` object describes. `<cluster>` is the name of that object.
- The **expected names** of a `Cluster` object are the `Etcd` object `<cluster>`, the `ControlPlane` object
  `<cluster>`, and, for each entry of `spec.nodePools` with the name `<pool>`, the `NodePool` object
  `<cluster>-<pool>`, all in the namespace of the `Cluster` object.
- An object is **owned by the `Cluster` object** when its `metadata.ownerReferences` has an entry with
  `controller: true` that names the `Cluster` object. That is the entry the operator sets when it creates the object.
  An object without such an entry, such as one that a user created, is not owned, whatever its name, labels, or
  contents.
- The **children** of a `Cluster` object are the `Etcd`, `ControlPlane`, and `NodePool` objects that it owns. Its
  **`Etcd` object** and its **`ControlPlane` object** are the owned ones with the expected names. Its **node pools**
  are all `NodePool` objects that it owns. A node pool is **declared** when `spec.nodePools` has an entry whose
  expected name is the name of the `NodePool` object.
- The **fields that the `Cluster` object sets** on a child are the ones in the table of CLUSTER-021.
- A condition of a child **is true** when the child exists, is owned, is not being deleted, and has that condition with
  the status `True`. It **is false** when the child exists, is owned, is not being deleted, and has that condition
  with the status `False`. It **is current** when its `observedGeneration` is the `metadata.generation` of the child.
- The **version that the control plane is at** is `status.version` of the `Cluster` object (CLUSTER-070), a copy of
  the `status.version` of its `ControlPlane` object: the Kubernetes version that every replica of its components
  runs (CP-061). The **minor version** of a version `vMAJOR.MINOR.PATCH` is `MAJOR.MINOR`.
- The **version that the etcd cluster is at** is `status.etcdVersion` of the `Cluster` object (CLUSTER-150), a copy
  of the `status.version` of its `Etcd` object: the lowest version that a member runs (ETCD-205).
- The **minimum patch versions** are those of ETCD-203: `3.5.32` for a change to `3.6`, and `3.6.11` for a change to
  `3.7`.
- The `Etcd` object or the `ControlPlane` object of a cluster is **lost** as CLUSTER-061 says.
- The **network plugin field** of a `ControlPlane` object is its `spec.network.plugin`, which says which network
  plugin its workload cluster gets (CP-200 of the specification of control planes).
- A **write** of a child is a request of the operator to the API server of the management cluster that creates a
  child, updates the `spec` of a child, or deletes a child. Each of the three is an **operation**.
- A write is **rejected** when the API server answers it with an HTTP status from 400 to 499, with these exceptions:
  401 (Unauthorized), 404 (Not Found), 408 (Request Timeout), 409 (Conflict, which includes "already exists"), 429
  (Too Many Requests), and the answer to an update that says that the object of that name has another
  `metadata.uid` than the one the operator had read. A rejection is an answer that the same request gets again,
  however often it is sent, until the `Cluster` object, the child, or the management cluster changes: a rule of the
  schema of the child that the request breaks (422), or an admission policy, an admission webhook, a quota, or a
  missing permission of the operator that refuses it (mostly 403 or 400).
- Every other write that does not succeed **fails for a while**: one of the exceptions above, an HTTP status from
  500 on, or no answer. Another attempt of the same request can succeed.
- A write is **still needed** while the child that it would create does not exist and the operator would create it,
  while the child that it would update differs from CLUSTER-021 in a field that the `Cluster` object sets, or while
  the `NodePool` object that it would delete exists and is not being deleted.

### What a user sees when something is wrong

This table is a summary of the requirements, not a requirement. The first place to look is always the condition
`Ready` of the `Cluster` object: its reason names the layer, and its message names the object whose conditions say
more.

| What is wrong | What the `Cluster` object shows | What the user does |
|---|---|---|
| The manifest breaks a rule of the schema | The API server rejects it and names the field (CLUSTER-001 to CLUSTER-012) | Correct the manifest. |
| An object with the name of a child exists and is not owned | `NameConflict` is `True` and names it, with a `Warning` event. The child is not created, and neither is a child that needs it (CLUSTER-100 to CLUSTER-103) | Delete or rename the object in the way, or create the cluster under another name. The operator goes on within one minute. |
| The etcd cluster does not become ready, or stops being ready | `Ready` is `False` with `EtcdNotReady` | Read the conditions of the `Etcd` object `<cluster>`. |
| The API server does not answer | `Available` is `False` with `ControlPlaneNotAvailable`, and `Ready` is `False` with the same reason | Read the conditions of the `ControlPlane` object `<cluster>`. |
| An add-on or the tunnel is not ready | `Ready` is `False` with `AddonsNotReady` or `TunnelNotReady` | Read the conditions `AddonsReady` and `TunnelReady` of the `ControlPlane` object. |
| A node does not boot, fails the check of its image, does not join, or does not become ready | `Ready` is `False` with `NodePoolNotReady`, and the message names the pool and its reason | Read the conditions of the `NodePool` object `<cluster>-<pool>`. |
| `spec.network.plugin` is `None` and no plugin is installed | `Ready` is `False` with `AddonsNotReady` or `NodePoolNotReady`, and the message says that a plugin has to be installed (CLUSTER-113) | Install a network plugin in the workload cluster. |
| The cluster has no node | `Ready` is `False` with `NoNodes`. `Available` is `True` | Declare a node pool, or join nodes in another way. |
| A pool that was removed from the `Cluster` object cannot be drained | `Ready` is `False` with `NodePoolBeingRemoved`, and the message names the pool and its reason, `DrainBlocked` | Change what blocks the eviction, as for a `NodePool` object (NP-042). |
| The `Etcd` or the `ControlPlane` object was deleted directly | `Ready` and `Available` are `False` with `EtcdLost` or `ControlPlaneLost`, with a `Warning` event. It is not created again (CLUSTER-061) | Delete the `Cluster` object and create it again. The cluster that comes is a new one, with empty data and new authorities. |
| A `NodePool` object was deleted directly | It is created again, with new nodes (CLUSTER-060). `Ready` is `False` with `NodePoolNotReady` meanwhile | Nothing. |
| A change of `spec.etcd.version` lowers the minor version of etcd, skips one, or starts below the minimum patch version | The API server rejects the change of the `Cluster` object, names the field `spec.etcd.version`, and says which version the etcd cluster is at (CLUSTER-151 to CLUSTER-154) | Choose a version that the message allows. In the first minutes of a cluster, wait until `status.etcdVersion` is there. |
| The version of etcd is being updated | `EtcdVersionUpToDate` is `False` with `MembersOfAnotherVersion` or `ClusterVersionNotReported`, and `status.etcdVersion` is the version from before. `Ready` stays as it is (CLUSTER-157, CLUSTER-158) | Wait. The update is complete when `EtcdVersionUpToDate` is `True` for the generation of the change. |
| `spec.etcd.version` was changed back when the update had just finished | `EtcdVersionUpToDate` is `False` with `ClusterVersionHigher`, or `Ready` is `False` with `ChildWriteRejected` (CLUSTER-156, CLUSTER-157) | Change `spec.etcd.version` to a version of the minor version that the etcd cluster reports. Nothing is lost meanwhile (ETCD-209). |
| A certificate of the etcd layer was not replaced in time | `CertificatesUpToDate` is `False` with `EtcdCertificatesOverdue` or `ControlPlaneCertificateOverdue`, and `status.certificatesExpirationTime` says when the first certificate expires. `Ready` stays as it is (CLUSTER-142 to CLUSTER-144) | Read the condition of the child that the message names, and the log of the operator, before that time. |
| The database of etcd comes near what the members can serve, or its quota is exceeded | `EtcdDatabaseSizeWithinLimit` is `False` with `NearLimit` or `QuotaExceeded`. `Ready` stays as it is (CLUSTER-161, CLUSTER-162) | Give the members more memory with `spec.etcd.virtualMachine.memory`, or delete data. Read the condition `DatabaseSizeWithinLimit` of the `Etcd` object, which names the members. |
| A member of the etcd cluster is missing or does not answer, such as one whose virtual machine does not start | `EtcdMembersHealthy` is `False` with `MemberMissing`, `MemberNotAnswering`, `MemberUnexpected`, or `TooFewMembers`. `Ready` stays as it is while a majority of the members answers (CLUSTER-163 to CLUSTER-165) | Read the condition `MembersHealthy` of the `Etcd` object `<cluster>`, which names the member, and then the condition `Ready` of the `EtcdNode` object of that member. The same shows for some minutes while a member is added or replaced: see the table under CLUSTER-165. |
| A new size of the etcd members, or any other new member, does not fit into the management cluster | `EtcdMembersHealthy` is `False` with `MemberMissing` for as long as the virtual machine cannot be scheduled (CLUSTER-163). The `Etcd` object has a `Warning` event with the reason `MemberUnschedulable`, and no member is removed (ETCD-229, ETCD-230) | Make room in the management cluster, or change `spec.etcd.virtualMachine` back. |
| The API server rejects a change of a child, such as a field that an admission policy of the management cluster refuses | `Ready` is `False` with `ChildWriteRejected`, with a `Warning` event. The message names the child and holds the message of the API server. No change of that child is applied meanwhile (CLUSTER-130 to CLUSTER-136) | Correct the `Cluster` object, or what refuses the write in the management cluster. The operator goes on within one minute. |
| A child was changed directly | The fields that the `Cluster` object sets are put back within one minute (CLUSTER-040) | Change the `Cluster` object instead. |
| The deletion of the `Cluster` object does not finish | `Ready` is `False` with `Deleting`, and the message names the children that are left (CLUSTER-092) | Read the conditions of those children. |

## Requirements

Unless a requirement says otherwise, "the cluster" is the one of a `Cluster` object named `<cluster>`, and all objects
are in the namespace of that object, in the management cluster. "Within one minute" bounds hold while the operator
runs and the API server of the management cluster accepts its writes.

### The API

- **CLUSTER-001**: Creating a `Cluster` object is rejected when its name is longer than 53 characters, or is not made
  of lower-case letters, digits, and hyphens only, beginning with a letter and ending with a letter or a digit. The
  error says which of the two it is. This is the rule of CP-008.
- **CLUSTER-002**: Creating or updating a `Cluster` object is rejected when `spec.version` is missing or is not of
  the form `vMAJOR.MINOR.PATCH`, such as `v1.37.0`, as CP-002 says. The error names the field `spec.version`. Until
  the revision of issue #739 every update that changed `spec.version` was rejected; CLUSTER-170 to CLUSTER-173 now
  say which changes of it are rejected.
- **CLUSTER-003**: Creating or updating a `Cluster` object is rejected when `spec.network.serviceCIDR` is missing or
  is not a network that CP-005 accepts, when `spec.network.podCIDR` is missing or is not a network that CP-110
  accepts, or when the two overlap as CP-111 says. Updating is rejected when it changes either of them. The error
  names the field.
- **CLUSTER-004**: Creating or updating a `Cluster` object is rejected when `spec.etcd.version` is missing, or is not
  a supported version of etcd as ETCD-130 defines it. `spec.etcd.version` has no default. The error names the field
  `spec.etcd.version`. An update may change it to another supported version that CLUSTER-151 to CLUSTER-155 allow
  from the version that the etcd cluster is at.
- **CLUSTER-005**: A `Cluster` object that is created without `spec.etcd.replicas` gets one member, and one that is
  created without `spec.controlPlane` or without `spec.controlPlane.replicas` gets one replica. Creating or updating
  is rejected when either number is less than one. The error names the field.
- **CLUSTER-006**: Creating or updating a `Cluster` object is rejected when `spec.etcd.bootImage` is missing, or is
  not a boot image that ETCD-007 and ETCD-008 accept: exactly one of `containerDisk` and `persistentVolumeClaim`, a
  containerDisk by digest, a PersistentVolumeClaim with a name. The error names the field. An update may change it
  to any such value.
- **CLUSTER-007**: Creating or updating a `Cluster` object is rejected when `spec.etcd.dataDisk` is set and is not a
  data disk that ETCD-170 accepts. The error names the field. `spec.etcd.dataDisk` and
  `spec.etcd.loginPasswordSecretKeySelector` are optional, and an update may set, change, or remove either.
- **CLUSTER-008**: A `Cluster` object may be created without `spec.nodePools`, and with an empty list. Creating or
  updating is rejected when the list has more than 32 entries, or two entries with the same `name`.
- **CLUSTER-009**: Creating or updating a `Cluster` object is rejected when the `name` of an entry of
  `spec.nodePools` is missing or empty, is not made of lower-case letters, digits, and hyphens only, beginning and
  ending with a letter or a digit, or when `<cluster>-<name>` is longer than 40 characters, the limit of NP-064. The
  error names the entry and says why.
- **CLUSTER-010**: An entry of `spec.nodePools` that is created without `replicas` gets one node. Creating or
  updating is rejected when `replicas` of an entry is less than zero; zero is accepted. It is rejected when
  `bootImage` of an entry is missing or is not a boot image that NP-001 to NP-003 accept. The error names the field.
  An update may change both.
- **CLUSTER-011**: Every `Cluster` object that CLUSTER-001 to CLUSTER-010 accept leads to children that the schemas
  of the `Etcd`, `ControlPlane`, and `NodePool` kinds accept, and every update of a `Cluster` object that they accept
  leads to updates of its children that those schemas accept. The only exceptions are a change of `spec.etcd.version`
  that ETCD-201 to ETCD-203 or ETCD-212 reject for the `Etcd` object while `status.etcdVersion` of the `Cluster`
  object is not the `status.version` of its `Etcd` object, and a change of `spec.version` that CP-260 to CP-262
  reject for the `ControlPlane` object while `status.version` of the `Cluster` object is not the `status.version` of
  its `ControlPlane` object: those rules compare with the status of the child, and the rules of the `Cluster` kind
  with a copy of it, which can be behind (CLUSTER-156, CLUSTER-174). Such a change is accepted for the `Cluster`
  object, and CLUSTER-130 to CLUSTER-136 say what happens then.
- **CLUSTER-012**: The defaults and the rejections of CLUSTER-001 to CLUSTER-010 also apply while the operator is
  not running. So do those of CLUSTER-170 to CLUSTER-172.
- **CLUSTER-160**: Creating or updating a `Cluster` object is rejected when `spec.etcd.virtualMachine` is set and is
  not a size that ETCD-224 accepts: `cpus` of less than one, or `memory` that is not a quantity, is not a whole
  number of bytes, or is less than `2Gi`. The error names the field. A `Cluster` object that has
  `spec.etcd.virtualMachine` without `cpus` gets `cpus: 1`, and one that has it without `memory` gets
  `memory: 2Gi`, as ETCD-224 says, and one without `spec.etcd.virtualMachine` is stored without it.
  `spec.etcd.virtualMachine` is optional, and an update may set, change, or remove it. The `Etcd` object gets it as
  CLUSTER-021 and CLUSTER-030 say, and replaces its members when the size of the members changes (ETCD-060,
  ETCD-228). The default and the rejections also apply while the operator is not running.

### Creating the children

- **CLUSTER-020**: For a `Cluster` object the operator creates the `Etcd` object `<cluster>`, the `ControlPlane`
  object `<cluster>`, and for each entry of `spec.nodePools` the `NodePool` object `<cluster>-<pool>`, each owned by
  the `Cluster` object. It does not wait for one child to become ready before it creates the next: within one minute
  after a `Cluster` object is created, all of its children exist, unless CLUSTER-101 holds one back.
- **CLUSTER-021**: Each child has, in the fields of this table, the value that the table gives, and the operator
  sets no other field of the `spec` of a child. Where the `Cluster` object does not set an optional field, the field
  of the child is absent.

  | Child | Field of the child | Value |
  |---|---|---|
  | `Etcd` | `spec.version` | `spec.etcd.version` |
  | `Etcd` | `spec.replicas` | `spec.etcd.replicas` |
  | `Etcd` | `spec.bootImage` | `spec.etcd.bootImage` |
  | `Etcd` | `spec.dataDisk` | `spec.etcd.dataDisk`, or absent |
  | `Etcd` | `spec.virtualMachine` | `spec.etcd.virtualMachine`, or absent (CLUSTER-160) |
  | `Etcd` | `spec.loginPasswordSecretKeySelector` | `spec.etcd.loginPasswordSecretKeySelector`, or absent |
  | `ControlPlane` | `spec.version` | `spec.version` |
  | `ControlPlane` | `spec.replicas` | `spec.controlPlane.replicas` |
  | `ControlPlane` | `spec.etcdRef.name` | `<cluster>` |
  | `ControlPlane` | `spec.network.serviceCIDR` | `spec.network.serviceCIDR` |
  | `ControlPlane` | `spec.network.podCIDR` | `spec.network.podCIDR` |
  | `ControlPlane` | `spec.network.plugin`, the network plugin field | `spec.network.plugin` (CLUSTER-112) |
  | `ControlPlane` | `spec.encryption` | `spec.controlPlane.encryption`, or absent (CLUSTER-140) |
  | `NodePool` | `spec.controlPlaneRef.name` | `<cluster>` |
  | `NodePool` | `spec.replicas` | `replicas` of the entry |
  | `NodePool` | `spec.bootImage` | `bootImage` of the entry |

- **CLUSTER-022**: The Secrets and the Services of the layers therefore carry the name of the cluster: the
  administrator's kubeconfig is the Secret `<cluster>-kubeconfig`, the cluster authority is the Secret `<cluster>-ca`,
  and the API server is reached at the Service `<cluster>-apiserver`, as the specification of control planes says of
  a `ControlPlane` object named `<cluster>`. The operator creates no Secret and no Service for a `Cluster` object
  itself.
- **CLUSTER-023**: Two `Cluster` objects with the same name in different namespaces do not affect each other, and
  neither do two `Cluster` objects with different names in one namespace whose expected names differ.

### Changing a cluster

- **CLUSTER-030**: Within one minute after a field of a `Cluster` object changes, the child that CLUSTER-021 names
  for it has the new value, unless the update of that child is rejected (CLUSTER-133) or fails for a while
  (CLUSTER-120). What the child then does, such as replacing members or nodes, is what the specification of its
  layer says.
- **CLUSTER-031**: An update of a `Cluster` object that changes no field of its `spec`, such as applying the same
  manifest again, changes no child: the `metadata.generation` of every child stays as it is.
- **CLUSTER-032**: Within one minute after an entry is added to `spec.nodePools`, the operator creates its `NodePool`
  object as CLUSTER-020 says. The other node pools are not changed by it.
- **CLUSTER-033**: Within one minute after an entry is removed from `spec.nodePools`, the operator deletes its
  `NodePool` object, with an ordinary delete. The nodes of that pool are drained and removed as NP-110 says, and a
  drain that is blocked holds the removal up (NP-113). The other node pools are not changed by it. An entry whose
  `name` is changed is a removed entry and an added one.
- **CLUSTER-034**: When an entry is added to `spec.nodePools` while a `NodePool` object of its expected name is still
  being deleted, the operator creates the new `NodePool` object within one minute after the old one is gone. It does
  not stop the deletion of the old one, and the new pool has none of the nodes of the old one.

### Direct changes of a child

- **CLUSTER-040**: Within one minute after something other than the operator changes or removes a field that the
  `Cluster` object sets on a child, or sets a field that CLUSTER-021 says is absent, the field has the value of
  CLUSTER-021 again, without any change to the `Cluster` object, unless the update of that child is rejected
  (CLUSTER-133) or fails for a while (CLUSTER-120).
- **CLUSTER-041**: The operator leaves every other field of a child as it is: `spec.controlPlaneEndpoint` of the
  `ControlPlane` object, which the operator writes for the control plane (CP-051), the status, the finalizers, the
  owner references that others set, and the labels and annotations of the child. In particular,
  `spec.controlPlaneEndpoint` is never changed or removed because a `Cluster` object is created, changed, or
  reconciled, and the Secret `<cluster>-kubeconfig` keeps its contents.

### Direct deletions of a child

- **CLUSTER-060**: When a declared node pool is deleted by something other than the operator, the operator creates a
  `NodePool` object of the same name again within one minute after the old one is gone, as CLUSTER-020 says. The new
  pool starts without nodes: the nodes of the old one were removed with it (NP-110).
- **CLUSTER-061**: The `Etcd` object of a cluster is **lost** when it has existed, as CLUSTER-062 records, and now
  either does not exist, is not owned by the `Cluster` object, or is being deleted while the `Cluster` object is
  not. The same holds for the `ControlPlane` object. The operator does not create a lost `Etcd` or `ControlPlane`
  object again, however long it is lost, and also after the operator restarts. It keeps the other children as this
  specification says.
- **CLUSTER-062**: `status.initialization.etcdCreated` is `true` from the first time that the operator has created
  the `Etcd` object of the cluster or has found one that the `Cluster` object owns, and
  `status.initialization.controlPlaneCreated` the same for the `ControlPlane` object. Before that, each is absent.
  Once set, neither is cleared or set to `false`, also while the object is lost and while the `Cluster` object is
  being deleted. A `Cluster` object whose status was emptied gets both again within one minute while the objects
  exist and are owned.
- **CLUSTER-063**: When the `Etcd` or the `ControlPlane` object becomes lost, the operator records an event of the
  type `Warning` for the `Cluster` object, with the reason `EtcdLost` or `ControlPlaneLost`, whose note names the
  object. The conditions report the loss as CLUSTER-071 and CLUSTER-072 say, for as long as the `Cluster` object
  exists.
- **CLUSTER-064**: While the `Etcd` object is lost, the `ControlPlane` object and the node pools are neither deleted
  nor changed because of it, and while the `ControlPlane` object is lost, the `Etcd` object and the node pools are
  neither deleted nor changed because of it. What they then do is what the specifications of their layers say: the
  replicas of the control plane keep running (CP-020), and the nodes keep running (NP-070).

### Status

- **CLUSTER-070**: `status.controlPlaneEndpoint` is the `spec.controlPlaneEndpoint` of the `ControlPlane` object of
  the cluster, and `status.version` is its `status.version`. Each is absent while the `ControlPlane` object does not
  exist, is not owned, or does not have the field.
- **CLUSTER-071**: The condition `Available` says whether the API server of the cluster answers. Its `status` and
  `reason` are those of the first case of this table, from the top, that applies.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `Deleting` | Deletion of the `Cluster` object has been requested. |
  | `False` | `EtcdLost` | The `Etcd` object is lost. The message names it. |
  | `False` | `ControlPlaneLost` | The `ControlPlane` object is lost. The message names it. |
  | `True` | `ControlPlaneAvailable` | The condition `Available` of the `ControlPlane` object is true. |
  | `False` | `ControlPlaneNotAvailable` | Anything else. The message is as CLUSTER-073 says. |

- **CLUSTER-072**: The condition `Ready` says whether the cluster is as the `Cluster` object describes it and can
  run workloads. Its `status` and `reason` are those of the first case of this table, from the top, that applies.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `Deleting` | Deletion of the `Cluster` object has been requested. The message is as CLUSTER-092 says. |
  | `False` | `EtcdLost` | The `Etcd` object is lost. The message names it. |
  | `False` | `ControlPlaneLost` | The `ControlPlane` object is lost. The message names it. |
  | `False` | `ChildWriteRejected` | A write of a child is reported as rejected, as CLUSTER-130 and CLUSTER-135 say. The message is as CLUSTER-131 says. |
  | `False` | `EtcdNotReady` | The condition `Ready` of the `Etcd` object is not both true and current. |
  | `False` | `ControlPlaneNotAvailable` | The condition `Available` of the `ControlPlane` object is not both true and current. |
  | `False` | `AddonsNotReady` | The condition `AddonsReady` of the `ControlPlane` object is not both true and current, and its reason is not `NoNodes`. |
  | `False` | `TunnelNotReady` | The condition `TunnelReady` of the `ControlPlane` object is not both true and current, and its reason is not `NoNodes`. |
  | `False` | `NodePoolNotReady` | The `NodePool` object of an entry of `spec.nodePools` does not exist or is not owned, or its condition `Ready` is not both true and current. The message is about the first such entry in the order of `spec.nodePools`. |
  | `False` | `NodePoolBeingRemoved` | A node pool of the cluster that is not declared still exists. The message is about the one whose name comes first in byte order. |
  | `False` | `NoNodes` | The condition `AddonsReady` or `TunnelReady` of the `ControlPlane` object is not both true and current. With the rows above, that is: the workload cluster has no node. |
  | `True` | `ClusterReady` | None of the above. |

- **CLUSTER-073**: When the reason of `Available` or `Ready` names a child, its message names the kind and the name
  of that child and says which of these holds: that the object does not exist yet; that an object of that name exists
  and is not owned; that the object is being deleted; that it has not reported on its latest `spec` yet, when the
  condition is not current; or, otherwise, the type and the `reason` of the condition of the child that the row is
  about. The message does not repeat the message of the child's condition, and holds nothing that differs between
  two reconciliations while the case and the `reason` of the child stay the same. The message of the reason
  `ChildWriteRejected` is not one of these: CLUSTER-131 says what it holds.
- **CLUSTER-074**: Every condition in `status.conditions` has a `type`, a `status` of `True` or `False`, a `reason`
  that is not empty, a `message`, a `lastTransitionTime` that changes only when the `status` of the condition
  changes, and an `observedGeneration` that is the `metadata.generation` of the `Cluster` object that the operator
  had read when it last set the condition. No two conditions have the same `type`. A `Cluster` object has the
  conditions `Available` and `Ready` within one minute after it is created.
- **CLUSTER-075**: `status.controlPlaneEndpoint`, `status.version`, and the conditions change within one minute
  after what they report changes: a condition or a field of a child, or the existence of a child.
- **CLUSTER-076**: The status holds nothing of the cluster other than what CLUSTER-062, CLUSTER-070, CLUSTER-144,
  CLUSTER-150, and the conditions say. Apart from `status.initialization` of a cluster with a lost `Etcd` or
  `ControlPlane` object, a status that is emptied is the same again within one minute, without any change to the
  `Cluster` object or to a child.
- **CLUSTER-077**: A `NodePool` object that names the `ControlPlane` object of the cluster and that the `Cluster`
  object does not own, such as one that a user created under another name, is not changed, not deleted, and not
  counted in `Ready` by the operator for the `Cluster` object. Its nodes are nodes of the workload cluster as the
  specification of node pools says.
- **CLUSTER-078**: When the operator cannot write the status of a `Cluster` object, it tries again until the write
  succeeds, and keeps running.

### A write of a child that is rejected

The terms **write**, **operation**, **rejected**, **fails for a while**, and **still needed** are defined under
[Terms](#terms). The example that led to these requirements: a cluster whose etcd cluster is at `3.7.5` gets
`spec.etcd.version: 3.6.18` and `spec.etcd.replicas: 3` in one change of its `Cluster` object. The `Cluster` kind
accepted it then, and the `Etcd` kind rejects the update of the `Etcd` object, because it lowers the minor version
(ETCD-201). With CLUSTER-151 the `Cluster` kind rejects that change itself, and the example is left only for the
moment in which `status.etcdVersion` is behind (CLUSTER-156).

- **CLUSTER-130**: Within one minute after a write of a child was rejected, the condition `Ready` of the `Cluster`
  object is `False` with the reason `ChildWriteRejected`, unless a row above it in the table of CLUSTER-072 applies.
  The condition `Available` and every other field of the status are not changed by a rejected write. When the writes
  of several children are rejected, the condition is about the first of them in this order: the `Etcd` object, the
  `ControlPlane` object, the node pools of the entries of `spec.nodePools` in their order, and then the node pools
  that are not declared, in the byte order of their names.
- **CLUSTER-131**: The message of `Ready` with the reason `ChildWriteRejected` names the operation, as one of the
  words `create`, `update`, and `delete`, and the kind and the name of the child, and holds the message of the
  answer of the API server to the latest rejected attempt, cut off after its first 1,024 characters. For an update it
  also says that no change of that child is applied until the update is accepted. The message holds nothing else
  that differs between two attempts.
- **CLUSTER-132**: When the write that CLUSTER-130 puts first comes to be rejected, and whenever that comes to be the
  write of another child, the operator records an event of the type `Warning` with the reason `ChildWriteRejected`
  for the `Cluster` object, whose note names the operation, the kind, and the name of the child and holds the message
  of the answer of the API server. It records no further event while the same write of the same child stays rejected,
  whatever the answers say. This also holds while the `Cluster` object is being deleted and the deletion of a child
  is rejected: the event is recorded, and the condition `Ready` stays as CLUSTER-092 says.
- **CLUSTER-133**: An update of a child that is rejected changes nothing of that child: every field of its `spec` and
  its `metadata.generation` stay as they were, also the fields whose new values the API server would have accepted
  alone. The operator does not send a part of the fields of CLUSTER-021 in place of all of them, and does not try
  which field the rejection is about. So while the update of a child is rejected, no other change of the `Cluster`
  object reaches that child (CLUSTER-030), and a direct change of that child is not put back (CLUSTER-040). The other
  children are created, updated, and deleted as this specification says (CLUSTER-120). While the creation of the
  `Etcd` object is rejected, the operator creates neither the `ControlPlane` object nor a `NodePool` object, and
  while the creation of the `ControlPlane` object is rejected, it creates no `NodePool` object.
- **CLUSTER-134**: While a write is rejected and still needed, the operator sends it again at least once a minute,
  with the values that the `Cluster` object has then, and within one minute after the `spec` of the `Cluster` object
  or the child changes. While neither changes, it sends the write no more often than once in 10 seconds, whatever the
  answers say. So a rejection ends without a change of the `Cluster` object when the cause is gone in another way,
  such as when the `Etcd` object comes to report its `status.version` (ETCD-212), or when a quota is raised.
- **CLUSTER-135**: The condition `Ready` has the reason `ChildWriteRejected` for a child from the rejected attempt
  until that write succeeds or is no longer needed, such as after `spec.etcd.version` is changed back. Within one
  minute after that, the condition is what the other rows of CLUSTER-072 say, or is about the next rejected write in
  the order of CLUSTER-130. An update that succeeds gives the child every value of CLUSTER-021, also the ones that
  were held up (CLUSTER-133). An attempt in between that fails for a while does not end the report. The operator
  records no event for the end.
- **CLUSTER-136**: A write that fails for a while is not reported as rejected: the condition `Ready` does not get
  the reason `ChildWriteRejected` for it, and no event of CLUSTER-132 is recorded. The operator tries again as
  CLUSTER-120 says.

### Deleting

- **CLUSTER-090**: When a `Cluster` object is deleted with an ordinary delete, the operator deletes its `Etcd`
  object, its `ControlPlane` object, and all of its node pools, each with an ordinary delete. The `Cluster` object is
  gone only after all of its children are gone. With them, the virtual machines, the Secrets, the Services, and the
  PersistentVolumeClaims of the data disks are gone, as ETCD-070, ETCD-180, CP-090, and NP-110 say.
- **CLUSTER-091**: The operator requests the deletion of all children without waiting for any of them: within one
  minute after the deletion of the `Cluster` object is requested, every child is being deleted or gone, also while
  one of them cannot finish its deletion. The operator requests the deletion of the `ControlPlane` object no later
  than that of a node pool.
- **CLUSTER-092**: While a `Cluster` object is being deleted, its condition `Ready` is `False` with the reason
  `Deleting`, and the message names the kind and the name of every child that still exists. The operator creates no
  child and changes no `spec` of a child, and a lost object and a name conflict do not hold the deletion up.
- **CLUSTER-093**: The nodes are not drained: deleting a `Cluster` object completes while a PodDisruptionBudget of
  the workload cluster allows no eviction of a Pod on its nodes. A drain of a node that had started before, such as
  for a pool that was being removed, is given up within one round of the drain after the `ControlPlane` object
  begins to be deleted, as NP-111 says.
- **CLUSTER-094**: Deleting a `Cluster` object completes when its etcd cluster was never ready, when its API server
  never answered, when a child was never created, and when its `Etcd` or `ControlPlane` object is lost.
- **CLUSTER-095**: Deleting a `Cluster` object does not delete and does not change an object that the `Cluster`
  object does not own: an object with an expected name (CLUSTER-103), and a `NodePool` object of CLUSTER-077. The
  deletion completes while such an object is still there.

### Objects with expected names that the operator does not own

- **CLUSTER-100**: When an `Etcd`, a `ControlPlane`, or a `NodePool` object with an expected name exists and is not
  owned by the `Cluster` object, the operator leaves it as it is: it does not update it, does not add an owner
  reference to it, and does not delete it. Its metadata, its specification, and its status stay as they are.
- **CLUSTER-101**: While an object with an expected name is not owned, the operator creates no child in its place
  and does not count the object in the status. While the `Etcd` object `<cluster>` is not owned, the operator
  creates neither the `ControlPlane` object nor a `NodePool` object, and while the `ControlPlane` object `<cluster>`
  is not owned, it creates no `NodePool` object, so that no child that the operator creates for the cluster names an
  object that is not the cluster's. A `NodePool` object that is not owned holds up only its own pool. Within one
  minute after the object is gone, the operator continues and creates a child of its own in its place, without any
  change to the `Cluster` object, unless the child is lost (CLUSTER-061).
- **CLUSTER-102**: While an object with an expected name is not owned, the condition `NameConflict` of the `Cluster`
  object is `True`, with the reason `ObjectNotOwned`, and its message names the kind and the name of the first such
  object, in the order `Etcd`, `ControlPlane`, and then the entries of `spec.nodePools`. When the condition becomes
  `True`, and whenever it comes to name another object, the operator records an event of the type `Warning` with the
  reason `NameConflict` for the `Cluster` object, whose note names the kind and the name of the object. Within one
  minute after no such object is left, the condition is `False`, with the reason `NoConflict`. A `Cluster` object for
  which the operator never found such an object has no condition `NameConflict`.
- **CLUSTER-103**: When a `Cluster` object is deleted, or an entry is removed from `spec.nodePools`, the operator
  does not delete an object with an expected name that the `Cluster` object does not own. The deletion completes
  while that object is still there, and the object stays as it is.

### The network plugin

- **CLUSTER-110**: Creating or updating a `Cluster` object is rejected when `spec.network.plugin` is missing, or is
  not one of `Cilium` and `None`. The field has no default. The error names the field `spec.network.plugin`.
- **CLUSTER-111**: Updating a `Cluster` object is rejected when it changes `spec.network.plugin`. The error names
  the field.
- **CLUSTER-112**: The `ControlPlane` object of the cluster has the value of `spec.network.plugin` in its network
  plugin field. The field is one that the `Cluster` object sets, so CLUSTER-040 puts it back.
- **CLUSTER-113**: While `spec.network.plugin` is `None`, and the reason of the condition `Ready` is
  `AddonsNotReady`, or is `NodePoolNotReady` for a pool whose condition `Ready` has the reason `NodeNotReady`, the
  message of `Ready` also says that `spec.network.plugin` is `None` and that the nodes become ready only once a
  network plugin is installed in the workload cluster. The operator installs no network plugin for such a cluster,
  and `Ready` becomes `True` as CLUSTER-072 says once the user has installed one.
- **CLUSTER-114**: The rejections of CLUSTER-110 and CLUSTER-111 also apply while the operator is not running.

### The encryption of the data in etcd

The API server of every control plane encrypts what it stores in the etcd cluster, as CP-210 to CP-249 of the
[specification of control planes](../controlplane/spec.md) say, also for the `ControlPlane` object of a cluster. A
`Cluster` object turns nothing of it on or off. The keys are in the Secret `encryption-config-<cluster>`, which
belongs to the `Etcd` object (CP-210): when a `Cluster` object is deleted, the Secret goes by its owner reference
once the `Etcd` object is gone, which can be a moment after the `Cluster` object is gone. The identifiers CLUSTER-130 to CLUSTER-139 are left to the revision
of issue #790.

- **CLUSTER-140**: Creating or updating a `Cluster` object is rejected when
  `spec.controlPlane.encryption.rotationInterval` or `spec.controlPlane.encryption.rotateKeysOlderThan` is a value
  that CP-230 rejects for the field of a `ControlPlane` object. The error names the field. This also applies while
  the operator is not running (CLUSTER-012). Both fields are optional and can be changed and removed, and a
  `Cluster` object without the first gets the default of CP-230 when `spec.controlPlane.encryption` is set. The
  `ControlPlane` object gets the values as CLUSTER-021 and CLUSTER-030 say: a user sets how often the encryption
  key of a cluster is rotated, and asks for a rotation at once, in the `Cluster` object (CP-231). The recovery keys
  of the backups are part of `spec.etcd.backup`, which BKP-006 of the
  [specification of backups](../backup/spec.md) passes on to the `Etcd` object with the rule of BKP-095.
- **CLUSTER-141**: A `Cluster` object has the condition `DataEncrypted`, which says what the condition
  `DataEncrypted` of its `ControlPlane` object says (CP-240). While that condition is current, the condition of the
  `Cluster` object has its `status` and its `reason`, and a message as CLUSTER-073 says. Otherwise it is `False`:
  with the reason `Deleting` once deletion of the `Cluster` object has been requested, with `ControlPlaneLost` while
  the `ControlPlane` object is lost, and with `NotReported` while the `ControlPlane` object does not exist yet, is
  not owned, or has no current condition `DataEncrypted`. CLUSTER-074 and CLUSTER-075 apply to it. The conditions
  `Available` and `Ready` do not depend on it: a cluster whose data is still being encrypted, as after an upgrade
  of the operator, is `Ready` when CLUSTER-072 says so.

### Certificates that are not replaced

The operator replaces the certificates of the etcd layer before they expire: those of the members, its own client
certificate (ETCD-192, ETCD-193), and the etcd client certificate of the API server (CP-024). When a replacement
does not succeed, the `Etcd` object and the `ControlPlane` object say so about four months before the certificate
expires (ETCD-216 to ETCD-223, CP-250, CP-251), while the cluster still works and `Ready` is `True`. These
requirements show the same on the `Cluster` object, in a condition of its own, as the owner decided on 2026-12-30.
The terms **is true** and **is false** of a condition of a child are defined under [Terms](#terms).

- **CLUSTER-142**: A `Cluster` object has the condition `CertificatesUpToDate` within one minute after it is
  created, and keeps it. It says what the condition `CertificatesUpToDate` of its `Etcd` object (ETCD-216) and the
  condition `EtcdClientCertificateUpToDate` of its `ControlPlane` object (CP-250) say. Its `status` and `reason` are
  those of the first case of this table, from the top, that applies.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `Deleting` | Deletion of the `Cluster` object has been requested. |
  | `False` | `EtcdCertificatesOverdue` | The condition `CertificatesUpToDate` of the `Etcd` object is false. |
  | `False` | `ControlPlaneCertificateOverdue` | The condition `EtcdClientCertificateUpToDate` of the `ControlPlane` object is false. |
  | `False` | `EtcdLost` | The `Etcd` object is lost. The message names it. |
  | `False` | `ControlPlaneLost` | The `ControlPlane` object is lost. The message names it. |
  | `False` | `NotReported` | The `Etcd` object or the `ControlPlane` object does not exist yet, is not owned, or does not have its condition. The message names the first of the two for which that is so and says which of the three it is. |
  | `True` | `UpToDate` | None of the above: both conditions are true. |

  The conditions of the children need not be current: whether a certificate is overdue does not depend on the
  `spec` of a child, so a change of the `Cluster` object does not turn the condition `False` for a moment.
  CLUSTER-074 and CLUSTER-075 apply to the condition.
- **CLUSTER-143**: The message of `CertificatesUpToDate` with the reason `EtcdCertificatesOverdue` or
  `ControlPlaneCertificateOverdue` names the kind and the name of the child, and the type and the `reason` of its
  condition, and says that the message of that condition names the certificates and the end of their validity. When
  both rows apply, the reason is `EtcdCertificatesOverdue` and the message names both children, the `Etcd` object
  first. The message does not repeat the message of a child's condition, and holds no time and nothing else that
  differs between two reconciliations while the cases and the reasons of the children stay the same.
- **CLUSTER-144**: `status.certificatesExpirationTime` is the earlier of `status.certificatesExpirationTime` of the
  `Etcd` object (ETCD-221) and `status.etcdClientCertificateExpirationTime` of the `ControlPlane` object (CP-251), as
  a time in the format of RFC 3339. A child that does not exist, is not owned, or does not have its field does not
  count, and the field is absent while neither counts. It follows within one minute when a field of a child that it
  is computed from changes, and when a child comes to count or stops counting. It does not change because time
  passes, and it stays, in the past, after the certificate has expired. It is not kept up to date while the
  `Cluster` object is being deleted.
- **CLUSTER-145**: A certificate that is overdue changes nothing else of a `Cluster` object: the conditions
  `Available` and `Ready` do not depend on the condition `CertificatesUpToDate`, so a cluster with an overdue
  certificate is `Ready` when CLUSTER-072 says so, and no child is changed because of it. The operator records no
  event for the `Cluster` object when the condition changes: the events are those of the children (ETCD-219,
  CP-250). When the operator is upgraded from a version that did not have CLUSTER-142 to CLUSTER-144, every
  `Cluster` object that exists has the condition within one minute after the new operator has started, and the
  field within one minute after a child has its own (ETCD-223), without a change of the `Cluster` object or of a
  child.

### Updating the version of etcd

A change of `spec.etcd.version` reaches the `Etcd` object (CLUSTER-021), which replaces every member (ETCD-060). The
`Etcd` kind accepts an update by one minor version at a time, from a minimum patch version on, and no way back once
the update is complete (ETCD-201 to ETCD-212). These requirements give the `Cluster` kind the same rules, so that a
change that cannot be carried out is refused when it is made, in the answer to `kubectl apply`, and they say what
the `Cluster` object shows of an update. The terms **version that the etcd cluster is at** and **minimum patch
versions** are defined under [Terms](#terms).

The rules compare a new `spec.etcd.version` with `status.etcdVersion`, not with the `spec.etcd.version` before the
update, for the reasons that the [specification of etcd clusters](../etcd/spec.md) gives for its own rules: a user
can go back while an update is in progress, and two updates in a row cannot skip a minor version.

- **CLUSTER-150**: `status.etcdVersion` is the `status.version` of the `Etcd` object of the cluster (ETCD-205). It
  is absent while the `Etcd` object does not exist, is not owned, or does not have the field. It shows a change of
  that field within one minute (CLUSTER-075).
- **CLUSTER-151**: Updating a `Cluster` object is rejected when it changes `spec.etcd.version` to a version whose
  minor version is lower than the minor version of the version that the etcd cluster is at, or whose major version
  is another one. The error names the field `spec.etcd.version`, and its message says that the change lowers the
  minor version and names the version that the etcd cluster is at. This is the rule of ETCD-201.
- **CLUSTER-152**: Updating a `Cluster` object is rejected when it changes `spec.etcd.version` to a version whose
  minor version is more than one above the minor version of the version that the etcd cluster is at, such as to
  `3.7.5` while `status.etcdVersion` is `3.5.37`. The error names the field `spec.etcd.version`, and its message
  says that the change skips a minor version and names the version that the etcd cluster is at. This is the rule of
  ETCD-202.
- **CLUSTER-153**: Updating a `Cluster` object is rejected when it changes `spec.etcd.version` to a version of the
  next minor version after that of the version that the etcd cluster is at, and the version that the etcd cluster
  is at is lower than the minimum patch version. The error names the field `spec.etcd.version`, and its message
  names the version that the etcd cluster is at and the minimum patch versions. This is the rule of ETCD-203.
- **CLUSTER-154**: While `status.etcdVersion` is not set, updating a `Cluster` object is rejected when it changes
  `spec.etcd.version` to a version of another minor or major version than the `spec.etcd.version` that the object
  has. The error names the field `spec.etcd.version`, and its message says that the operator has not reported the
  version of the etcd cluster in `status.etcdVersion` yet. A change to another patch version of the same minor
  version is accepted then. This is the rule of ETCD-212.
- **CLUSTER-155**: Every other change of `spec.etcd.version` to a supported version is accepted, as ETCD-204 says of
  an `Etcd` object: to a version of the minor version of the version that the etcd cluster is at, with a higher or
  a lower patch version, and to a version of the next minor version when the version that the etcd cluster is at is
  at least the minimum patch version. An update that leaves `spec.etcd.version` as it is, a write of the status,
  and the creation of an object are never rejected by CLUSTER-151 to CLUSTER-154, whatever `spec.etcd.version` and
  `status.etcdVersion` are. For every pair of supported versions and every `status.etcdVersion`, set or not, the
  `Cluster` kind accepts the change exactly when the `Etcd` kind accepts the same change of `spec.version` for an
  object whose `status.version` is that `status.etcdVersion`. CLUSTER-151 to CLUSTER-154 also apply while the
  operator is not running, with the `status.etcdVersion` that the object has then.
- **CLUSTER-156**: `status.etcdVersion` can be behind the `status.version` of the `Etcd` object, by up to a minute
  and for as long as the operator does not run. A change of `spec.etcd.version` that CLUSTER-151 to CLUSTER-155
  accept for that reason, and that ETCD-201 to ETCD-203 or ETCD-212 reject for the `Etcd` object, is accepted for
  the `Cluster` object and is then reported as a rejected write, as CLUSTER-130 to CLUSTER-136 say: the `Etcd`
  object keeps its `spec.version`, and no member is replaced. The operator does not change `spec.etcd.version`
  itself. Within one minute after the rejection, `status.etcdVersion` is the `status.version` of the `Etcd` object
  again, and from then on a change of `spec.etcd.version` to a version that the `Etcd` kind accepts is accepted for
  the `Cluster` object, and ends the report (CLUSTER-135).
- **CLUSTER-157**: A `Cluster` object has the condition `EtcdVersionUpToDate` within one minute after it is created,
  and keeps it. It says whether the etcd cluster runs `spec.etcd.version`. Its `status` and `reason` are those of
  the first case of this table, from the top, that applies.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `Deleting` | Deletion of the `Cluster` object has been requested. |
  | `False` | `EtcdLost` | The `Etcd` object is lost. The message names it. |
  | `False` | `VersionNotApplied` | The `Etcd` object exists and is owned, and its `spec.version` is not `spec.etcd.version`: the operator has not updated it yet, the update fails for a while, or it is rejected. The message names both versions, and says that the condition `Ready` reports a rejected update. |
  | `False` | `NotReported` | The `Etcd` object does not exist yet, is not owned, or its condition `VersionUpToDate` is absent or not current. The message is as CLUSTER-073 says. |
  | `False` | `ClusterVersionHigher`, `MembersOfAnotherVersion`, or `ClusterVersionNotReported` | The condition `VersionUpToDate` of the `Etcd` object is false with that reason (ETCD-113). The message is as CLUSTER-073 says. |
  | `True` | `UpToDate` | None of the above: the condition `VersionUpToDate` of the `Etcd` object is true and current (ETCD-206). |

  With the reason `ClusterVersionHigher`, the message also says that the operator does not take the etcd cluster
  back to an earlier minor version, and that `spec.etcd.version` of the `Cluster` object has to be changed to a
  version of the minor version that etcd reports, which the condition `VersionUpToDate` of the `Etcd` object names
  (ETCD-209). CLUSTER-074 and CLUSTER-075 apply to the condition. An update of the version of etcd of a cluster is
  complete when the condition is `True` with an `observedGeneration` of the `metadata.generation` that the change of
  `spec.etcd.version` gave the `Cluster` object; `status.etcdVersion` is then `spec.etcd.version` (ETCD-207).
- **CLUSTER-158**: The conditions `Available` and `Ready` do not depend on the condition `EtcdVersionUpToDate`.
  While the version of etcd is being updated, and while the `Etcd` object reports `ClusterVersionHigher`, `Ready`
  is what CLUSTER-072 says: it follows the condition `Ready` of the `Etcd` object, which does not turn `False`
  because members are replaced (ETCD-061). The operator records no event for the `Cluster` object when the condition
  `EtcdVersionUpToDate` changes, and changes no child because of it.
- **CLUSTER-159**: When the operator is upgraded from a version that did not have CLUSTER-150 to CLUSTER-158, every
  `Cluster` object that exists stays as it is and can still be updated: an update that leaves `spec.etcd.version` as
  it is is accepted, whatever version the object has, and a change of `spec.etcd.version` is judged by CLUSTER-151
  to CLUSTER-155. No child is changed because of the upgrade. Within one minute after the new operator has started,
  every `Cluster` object has the condition `EtcdVersionUpToDate`, and within one minute after its `Etcd` object has
  `status.version` (ETCD-211) it has `status.etcdVersion`. Until then CLUSTER-154 holds for it.

What a user sees of an update of a cluster from `3.6.18` to `3.7.5`, by CLUSTER-150 and CLUSTER-157:

| Moment | `status.etcdVersion` | `EtcdVersionUpToDate` |
|---|---|---|
| Before the change | `3.6.18` | `True`, `UpToDate` |
| The change is accepted, and the `Etcd` object does not have it yet | `3.6.18` | `False`, `VersionNotApplied` |
| The `Etcd` object has it and has not reported on it yet | `3.6.18` | `False`, `NotReported` |
| Members are being replaced | `3.6.18` | `False`, `MembersOfAnotherVersion` |
| The last old member is gone, and etcd has not raised its cluster version yet | `3.6.18` | `False`, `ClusterVersionNotReported` |
| etcd reports the cluster version `3.7.0` | `3.7.5` | `True`, `UpToDate` |

Each row of the `Cluster` object comes up to a minute after the same row of the `Etcd` object. Until the last row, a
change back to `3.6` is accepted (CLUSTER-155) and carried out (ETCD-208). From the last row on, it is rejected
(CLUSTER-151), or, in the minute in which `status.etcdVersion` is still `3.6.18`, accepted and reported
(CLUSTER-156).

### Upgrading the Kubernetes version

A user upgrades the Kubernetes version of a cluster with one update of the `Cluster` object, which changes
`spec.version` and the `bootImage` of every entry of `spec.nodePools` to an image of the new version. The
`ControlPlane` kind accepts a change of its `spec.version` within a minor version and to the next one, compared with
the version that the control plane is at (CP-260 to CP-263). These requirements give the `Cluster` kind the same
rules, so that a change that cannot be carried out is refused when it is made, and they say what the `Cluster`
object does with the change and what it shows of it. The order is not the `Cluster` object's: the control plane
moves its components in the order of CP-264, and a node pool whose image is ahead of its control plane waits for it
(NP-140, NP-141). The [specification of upgrades](../upgrade/spec.md) says what holds for the cluster as a whole
(UPG-060 to UPG-069). The term **version that the control plane is at** is defined under [Terms](#terms).

- **CLUSTER-170**: Updating a `Cluster` object is rejected when it changes `spec.version` to a version whose minor
  version is lower than the minor version of the version that the control plane is at, or whose major version is
  another one. The error names the field `spec.version`, and its message says that the change lowers the minor
  version and names the version that the control plane is at. This is the rule of CP-260.
- **CLUSTER-171**: Updating a `Cluster` object is rejected when it changes `spec.version` to a version whose minor
  version is more than one above the minor version of the version that the control plane is at, such as to `v1.38.0`
  while `status.version` is `v1.36.8`. The error names the field `spec.version`, and its message says that the change
  skips a minor version and names the version that the control plane is at. This is the rule of CP-261.
- **CLUSTER-172**: While `status.version` is not set, updating a `Cluster` object is rejected when it changes
  `spec.version` to a version of another minor or major version than the `spec.version` that the object has. The
  error names the field `spec.version`, and its message says that the operator has not reported the version of the
  control plane in `status.version` yet. A change to another patch version of the same minor version is accepted
  then. This is the rule of CP-262.
- **CLUSTER-173**: Every other change of `spec.version` to a version of the form of CLUSTER-002 is accepted, as
  CP-263 says of a `ControlPlane` object. An update that leaves `spec.version` as it is, a write of the status, and
  the creation of an object are never rejected by CLUSTER-170 to CLUSTER-172. For every pair of versions and every
  `status.version`, set or not, the `Cluster` kind accepts the change exactly when the `ControlPlane` kind accepts
  the same change of `spec.version` for an object with that `status.version`. An update may change `spec.version`
  and other fields, such as the `bootImage` of the entries of `spec.nodePools`, at the same time.
- **CLUSTER-174**: `status.version` can be behind the `status.version` of the `ControlPlane` object, by up to a
  minute and for as long as the operator does not run. A change of `spec.version` that CLUSTER-170 to CLUSTER-173
  accept for that reason, and that CP-260 to CP-262 reject for the `ControlPlane` object, is accepted for the
  `Cluster` object and is then reported as a rejected write, as CLUSTER-130 to CLUSTER-136 say: the `ControlPlane`
  object keeps its `spec.version`, and no replica is replaced. The other children get their values as CLUSTER-030
  says, so a pool whose image was changed in the same update gets the new image, and its new node waits for the
  control plane (NP-140). The operator does not change `spec.version` itself. Within one minute after the
  rejection, `status.version` is the `status.version` of the `ControlPlane` object again.
- **CLUSTER-175**: An update of a `Cluster` object that changes `spec.version` and the `bootImage` of entries of
  `spec.nodePools` reaches the `ControlPlane` object and the `NodePool` objects as CLUSTER-030 says, each within one
  minute, in no order, and without waiting for a child. The operator does not hold a value back from one child
  until another child is ready, and it changes no field of a child other than those of CLUSTER-021 for the upgrade.
  The cluster is then upgraded in the order that the layers keep: no node of the new minor version joins before the
  control plane is at the new version (NP-140), and no old node is removed before a new one is ready (NP-031). The
  same holds for an update that changes only `spec.version`, after which the nodes stay as they are (NP-142), and
  for one that changes only images.
- **CLUSTER-176**: A `Cluster` object has the condition `KubernetesVersionUpToDate` within one minute after it is
  created, and keeps it. It says whether the control plane runs `spec.version`. Its `status` and `reason` are those
  of the first case of this table, from the top, that applies.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `Deleting` | Deletion of the `Cluster` object has been requested. |
  | `False` | `ControlPlaneLost` | The `ControlPlane` object is lost. The message names it. |
  | `False` | `VersionNotApplied` | The `ControlPlane` object exists and is owned, and its `spec.version` is not `spec.version` of the `Cluster` object: the operator has not updated it yet, the update fails for a while, or it is rejected. The message names both versions, and says that the condition `Ready` reports a rejected update. |
  | `False` | `NotReported` | The `ControlPlane` object does not exist yet, is not owned, or its condition `VersionUpToDate` is absent or not current. The message is as CLUSTER-073 says. |
  | `False` | `NotProgressing`, `UpdatingAPIServer`, `UpdatingControllerManagerAndScheduler`, or `UpdatingWorkloadCluster` | The condition `VersionUpToDate` of the `ControlPlane` object is false with that reason (CP-267). The message is as CLUSTER-073 says. |
  | `True` | `UpToDate` | None of the above: the condition `VersionUpToDate` of the `ControlPlane` object is true and current. |

  CLUSTER-074 and CLUSTER-075 apply to the condition. The control plane of a cluster has been upgraded when the
  condition is `True` with an `observedGeneration` of the `metadata.generation` that the change of `spec.version`
  gave the `Cluster` object; `status.version` is then `spec.version`. The condition says nothing about the nodes.
- **CLUSTER-177**: The conditions `Available` and `Ready` do not depend on the condition
  `KubernetesVersionUpToDate`, and their tables do not change. While the control plane is upgraded, `Available`
  stays `True` (CP-270). `Ready` is what CLUSTER-072 says: it is `False` with the reason `NodePoolNotReady` while a
  pool waits for the control plane or replaces its nodes (NP-121), and with `AddonsNotReady` while a node has no
  ready Pod of kube-proxy. An upgrade of a cluster is complete when `KubernetesVersionUpToDate` and `Ready` are both
  `True` with an `observedGeneration` of the `metadata.generation` that the update gave the `Cluster` object. The
  operator records no event for the `Cluster` object when the condition `KubernetesVersionUpToDate` changes.
- **CLUSTER-178**: When the operator is upgraded from a version that did not have CLUSTER-170 to CLUSTER-177, every
  `Cluster` object that exists stays as it is and can still be updated: an update that leaves `spec.version` as it
  is is accepted, and a change of `spec.version` is judged by CLUSTER-170 to CLUSTER-173. No child is changed
  because of the upgrade. Within one minute after the new operator has started, every `Cluster` object has the
  condition `KubernetesVersionUpToDate`.

What a user sees of an upgrade of a cluster from `v1.36.8` to `v1.37.0` with one update, which also changes the
image of the one pool, by CLUSTER-070, CLUSTER-072, and CLUSTER-176:

| Moment | `status.version` | `KubernetesVersionUpToDate` | `Ready` |
|---|---|---|---|
| Before the update | `v1.36.8` | `True`, `UpToDate` | `True` |
| The update is accepted, and the children do not have it yet | `v1.36.8` | `False`, `VersionNotApplied` | `True`, or `False` because the conditions of the children are not current |
| The components of the control plane are replaced, and the first new node boots and waits | `v1.36.8` | `False`, `UpdatingAPIServer`, then `UpdatingControllerManagerAndScheduler`, then `UpdatingWorkloadCluster` | `False`, `NodePoolNotReady` |
| The control plane is at `v1.37.0`, and the nodes are replaced one at a time | `v1.37.0` | `True`, `UpToDate` | `False`, `NodePoolNotReady` or `AddonsNotReady` |
| Every node is new and ready | `v1.37.0` | `True`, `UpToDate` | `True` |

Each row of the `Cluster` object comes up to a minute after the same state of its children.

### The size of the database of etcd

The members of the etcd cluster have the size that `spec.etcd.virtualMachine` gives (CLUSTER-160), and their memory
limits the size of the database that the cluster can serve. The `Etcd` object warns when the database comes near
that, in its condition `DatabaseSizeWithinLimit` (ETCD-233), while the cluster still serves and `Ready` is `True`.
These requirements show the same on the `Cluster` object, in a condition of its own, as the conditions for
certificates and for the version of etcd do.

- **CLUSTER-161**: A `Cluster` object has the condition `EtcdDatabaseSizeWithinLimit` within one minute after it is
  created, and keeps it. It says what the condition `DatabaseSizeWithinLimit` of its `Etcd` object says. Its
  `status` and `reason` are those of the first case of this table, from the top, that applies.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `Deleting` | Deletion of the `Cluster` object has been requested. |
  | `False` | `EtcdLost` | The `Etcd` object is lost. The message names it. |
  | `False` | `NotReported` | The `Etcd` object does not exist yet, is not owned, or does not have the condition, as before its first member has answered. The message is as CLUSTER-073 says. |
  | `False` | `QuotaExceeded` or `NearLimit` | The condition `DatabaseSizeWithinLimit` of the `Etcd` object is false with that reason (ETCD-113). The message is as CLUSTER-073 says, and with `NearLimit` it also says that `spec.etcd.virtualMachine.memory` gives the members more memory. |
  | `True` | `WithinLimit` | None of the above: the condition `DatabaseSizeWithinLimit` of the `Etcd` object is true. |

  The condition of the `Etcd` object need not be current, as in CLUSTER-142: a change of the `Cluster` object does
  not turn the condition `False` for a moment. CLUSTER-074 and CLUSTER-075 apply to the condition.
- **CLUSTER-162**: The conditions `Available` and `Ready` do not depend on the condition
  `EtcdDatabaseSizeWithinLimit`: a cluster whose database is near the limit is `Ready` when CLUSTER-072 says so. The
  operator records no event for the `Cluster` object when the condition changes, since the events are those of the
  `Etcd` object (ETCD-236), and changes no child because of it. When the operator is upgraded from a version that
  did not have CLUSTER-161, every `Cluster` object that exists has the condition within one minute after the new
  operator has started, and it follows the condition of the `Etcd` object within one minute after that object has
  its own (ETCD-238), without a change of the `Cluster` object or of a child. No child is changed because of the
  upgrade: a `Cluster` object without `spec.etcd.virtualMachine` keeps an `Etcd` object without
  `spec.virtualMachine` (CLUSTER-021), whose members are kept (ETCD-232).

### The members of the etcd cluster

An etcd cluster of three members serves while two of them answer, and the condition `Ready` of its `Etcd` object is
`True` then (ETCD-041), so `Ready` of the `Cluster` object is too (CLUSTER-072). Such a cluster works, and it does
not survive the loss of another member. The `Etcd` object says that a member is missing or does not answer in its
condition `MembersHealthy` (ETCD-042), and how many members are ready in `status.readyReplicas` (ETCD-040). These
requirements show the same on the `Cluster` object, in a condition of its own, as the owner decided on 2026-12-30:
`Ready` and `Available` stay as they are, and the condition is not shared with the size of the database
(CLUSTER-161). The terms **is true** and **is false** of a condition of a child are defined under [Terms](#terms).

- **CLUSTER-163**: A `Cluster` object has the condition `EtcdMembersHealthy` within one minute after it is created,
  and keeps it. It says whether the etcd cluster has the members that `spec.etcd.replicas` asks for, and whether
  each of them answers. Its `status` and `reason` are those of the first case of this table, from the top, that
  applies.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `Deleting` | Deletion of the `Cluster` object has been requested. |
  | `False` | `EtcdLost` | The `Etcd` object is lost. The message names it. |
  | `False` | `NotReported` | The `Etcd` object does not exist yet, is not owned, or does not have the condition `MembersHealthy`. The message is as CLUSTER-073 says. |
  | `False` | `MemberListUnavailable`, `MemberUnexpected`, `MemberNotAnswering`, or `MemberMissing` | The condition `MembersHealthy` of the `Etcd` object is false. The reason is the reason of that condition (ETCD-113). |
  | `False` | `TooFewMembers` | The `status.readyReplicas` of the `Etcd` object is absent or is less than `spec.etcd.replicas` of the `Cluster` object. |
  | `True` | `MembersHealthy` | None of the above: the condition `MembersHealthy` of the `Etcd` object is true, and the etcd cluster has at least `spec.etcd.replicas` ready members. |

  The condition of the `Etcd` object need not be current, as in CLUSTER-142: a change of the `Cluster` object that
  adds, replaces, or removes no member does not turn the condition `False` for a moment. CLUSTER-074 and CLUSTER-075
  apply to the condition, and so it follows `status.readyReplicas` of the `Etcd` object as it follows a condition of
  it. A change that raises `spec.etcd.replicas` above the number of ready members that the etcd cluster has turns
  the condition `False` within one minute, and it is `True` again, with an `observedGeneration` of the
  `metadata.generation` that the change gave the `Cluster` object, only once the etcd cluster has that many ready
  members.
- **CLUSTER-164**: The message of `EtcdMembersHealthy` with a reason that is copied from the `Etcd` object names the
  kind and the name of the `Etcd` object and the type and the `reason` of its condition, and says that the message
  of that condition names the member. With `MemberMissing`, `MemberUnexpected`, and `MemberNotAnswering` it also
  says that the condition is `False` in the same way for the minutes in which a member is added, replaced, or
  removed, and that the condition `Ready` of the `EtcdNode` object of the member and the events of the `Etcd`
  object say why a member does not come. With `TooFewMembers` the message names the `Etcd` object and says that its
  `status.readyReplicas` is less than `spec.etcd.replicas` of the `Cluster` object. The message does not repeat the
  message of the condition of the `Etcd` object, and holds no name of a member, no number, and nothing else that
  differs between two reconciliations while the case and the `reason` of the `Etcd` object stay the same.
- **CLUSTER-165**: A member that is missing or does not answer changes nothing else of a `Cluster` object: the
  conditions `Available` and `Ready` do not depend on the condition `EtcdMembersHealthy`, so a cluster with such a
  member is `Ready` when CLUSTER-072 says so, and no child is changed because of the condition. The operator
  records no event for the `Cluster` object when the condition changes. When the operator is upgraded from a
  version that did not have CLUSTER-163, every `Cluster` object that exists has the condition within one minute
  after the new operator has started, with the `status` and the `reason` that the table gives for its `Etcd` object
  as it is then, without a change of the `Cluster` object or of a child. No child is changed and no member is
  added, replaced, or removed because of the upgrade.

What the condition shows, by CLUSTER-163, ETCD-042, and what the operator does with the members (ETCD-025, ETCD-050
to ETCD-053, ETCD-061, ETCD-229). The table is a summary, not a requirement. Each row comes up to a minute after
the same state of the `Etcd` object, which itself shows a member that stops answering within five minutes
(ETCD-048) and one that becomes ready within 30 seconds (ETCD-047).

| What happens | `EtcdMembersHealthy` |
|---|---|
| The cluster is new, and its `Etcd` object is not there or has not reported | `False`, `NotReported` |
| No member answers yet, or a majority of the members is gone | `False`, `MemberListUnavailable`. `Ready` is `False` with `EtcdNotReady` |
| The first members answer, and others are still to come, one at a time | `False`, with `TooFewMembers` or with a reason of the `Etcd` object |
| Every member that `spec.etcd.replicas` asks for is ready, is listed, and answers | `True`, `MembersHealthy` |
| A member stops answering, or its virtual machine is gone | `False`, `MemberNotAnswering` or `MemberMissing`, until the member answers again or is replaced |
| `spec.etcd.replicas` is raised | `False`, with `TooFewMembers` from the first minute and with a reason of the `Etcd` object while a member joins, until every member is ready |
| `spec.etcd.replicas` is lowered | `True`. It can be `False` with `MemberMissing` for the moments in which a member has left the member list and its object is not gone yet |
| Members are replaced, as by a change of `spec.etcd.version`, of the boot image, of the data disk, or of the size | `True` and `False` in turns: `False` with a reason of the `Etcd` object while the new member has not joined yet and while the old one is going, for each member. The etcd cluster has `spec.etcd.replicas` ready members throughout (ETCD-061) |
| The virtual machine of a new member cannot be scheduled, in a new cluster, after `spec.etcd.replicas` was raised, or in a replacement | `False`, `MemberMissing`, for as long as it cannot be scheduled. No member is removed meanwhile (ETCD-229) |
| The cluster has one member | `True` while that member answers. `False` with `MemberListUnavailable` while it does not, and `Ready` is `False` then |
| The `Etcd` object is deleted directly | `False`, `EtcdLost` |
| The `Cluster` object is being deleted | `False`, `Deleting` |

So a replacement that goes well and a member that never comes show the same for a while: the `Etcd` object compares
the member list of etcd with the members that the operator runs, and during a replacement there is a member that
the operator runs and that etcd does not list yet, as there is when a virtual machine does not start. What tells
them apart is time, and the `lastTransitionTime` of the condition has it: a replacement turns the condition `True`
again after each member, and a member that does not come leaves it `False`.

### Staying in operation

- **CLUSTER-120**: When the operator cannot create, update, or delete a child, it tries again until it succeeds. The
  operator keeps running, and the other children of the cluster and other `Cluster` objects are not held up.
- **CLUSTER-121**: When the operator restarts, and while it is not running, the children stay as they are. No child
  is created again, changed, or deleted because of the restart, and the layers keep running as their specifications
  say (ETCD-082, CP-074, NP-072).
- **CLUSTER-122**: A `Cluster` object whose children do not become ready, or whose deletion does not finish, does not
  hold up other `Cluster` objects, or `Etcd`, `ControlPlane`, and `NodePool` objects that no `Cluster` object owns.

## API changes

### The `Cluster` kind

A new kind, `Cluster`, in the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, namespaced, with the
plural `clusters` and a status subresource. No existing kind changes.

| Field | Type | Written by | Rules |
|---|---|---|---|
| `spec.version` | string | The user | Required. `vMAJOR.MINOR.PATCH` (CLUSTER-002). Until the revision of issue #739 it could not be changed; since then within a minor version and to the next one (CLUSTER-170 to CLUSTER-173). |
| `spec.network.serviceCIDR` | string | The user | Required. An IPv4 network with a prefix length from 12 to 28. Cannot be changed (CLUSTER-003). |
| `spec.network.podCIDR` | string | The user | Required. An IPv4 network with a prefix length from 8 to 22 that does not overlap `serviceCIDR`. Cannot be changed (CLUSTER-003). |
| `spec.network.plugin` | string | The user | Required, no default. `Cilium` or `None`. Cannot be changed (CLUSTER-110, CLUSTER-111). |
| `spec.etcd.version` | string | The user | Required, no default. A supported version of etcd (CLUSTER-004). Can be changed, **since the revision of issue #735 only** within a minor version and to the next one (CLUSTER-151 to CLUSTER-155). |
| `spec.etcd.replicas` | integer | The user | Default 1, minimum 1 (CLUSTER-005). |
| `spec.etcd.bootImage` | object | The user | Required. The `BootImage` type of `Etcd` and `NodePool` (CLUSTER-006). |
| `spec.etcd.dataDisk` | object | The user | Optional. The `DataDisk` type of `Etcd` (CLUSTER-007). |
| `spec.etcd.loginPasswordSecretKeySelector` | object | The user | Optional. A key of a Secret in the namespace, as for `Etcd` (ETCD-023). |
| `spec.etcd.virtualMachine.cpus`, `.memory` | integer, quantity | The user | **Added by the revision of issue #840.** Optional. The type of `spec.virtualMachine` of `Etcd`: default 1 and `2Gi` inside the object, at least 1 and `2Gi` (CLUSTER-160). |
| `spec.controlPlane.replicas` | integer | The user | Default 1, minimum 1. `spec.controlPlane` may be omitted (CLUSTER-005). |
| `spec.controlPlane.encryption.rotationInterval` | duration | The user | **Added by the revision of issue #794.** Optional. Default `2160h`, from `168h` to `8760h` (CLUSTER-140). |
| `spec.controlPlane.encryption.rotateKeysOlderThan` | time | The user | **Added by the revision of issue #794.** Optional, no default (CLUSTER-140). |
| `spec.nodePools` | list, a map keyed by `name` | The user | Optional. At most 32 entries (CLUSTER-008). |
| `spec.nodePools[].name` | string | The user | Required. A DNS label, and `<cluster>-<name>` has at most 40 characters (CLUSTER-009). |
| `spec.nodePools[].replicas` | integer | The user | Default 1, minimum 0 (CLUSTER-010). |
| `spec.nodePools[].bootImage` | object | The user | Required. The `BootImage` type (CLUSTER-010). |
| `status.controlPlaneEndpoint.host`, `.port` | string, integer | The operator | Absent until the `ControlPlane` object has its endpoint (CLUSTER-070). |
| `status.version` | string | The operator | The version that the control plane is at, a copy of the `status.version` of the `ControlPlane` object. Absent until that object has it (CLUSTER-070). |
| `status.etcdVersion` | string | The operator | **Added by the revision of issue #735.** The `status.version` of the `Etcd` object. Absent until that object has it (CLUSTER-150). |
| `status.certificatesExpirationTime` | time | The operator | **Added by the revision of issue #723.** The earliest end of the validity of a certificate of the etcd layer. Absent until a child has its field (CLUSTER-144). |
| `status.initialization.etcdCreated` | boolean | The operator | Absent until `true` (CLUSTER-062). |
| `status.initialization.controlPlaneCreated` | boolean | The operator | Absent until `true` (CLUSTER-062). |
| `status.conditions` | list of the standard condition type, a map keyed by `type` | The operator | `Available`, `Ready`, and `NameConflict` (CLUSTER-071, CLUSTER-072, CLUSTER-102); `DataEncrypted` (CLUSTER-141), added by the revision of issue #794; `CertificatesUpToDate` (CLUSTER-142), added by the revision of issue #723; `EtcdVersionUpToDate` (CLUSTER-157), added by the revision of issue #735; `EtcdDatabaseSizeWithinLimit` (CLUSTER-161), added by the revision of issue #840; `EtcdMembersHealthy` (CLUSTER-163), added by the revision of issue #835; and `KubernetesVersionUpToDate` (CLUSTER-176), added by the revision of issue #739. |

- The name of a `Cluster` object is limited as CLUSTER-001 says, by a rule in the schema. A cluster whose name has
  more than 38 characters can have no node pool, because no `<cluster>-<pool>` of 40 characters is left.
- All validation and the defaults are in the schema, as markers and CEL rules. There is no admission webhook.
- The settings of the layers are types of their own, `ClusterEtcdSpec`, `ClusterControlPlaneSpec`,
  `ClusterNodePoolSpec`, and `ClusterNetworkSpec`. Only `BootImage`, `DataDisk`, and the selector of a Secret key are
  shared with the layers.
- The kind has no scale subresource, no `status.phase`, and no short name.
- `kubectl get clusters` prints the columns `Version` (`spec.version`), `Available` and `Ready` (the status of the
  conditions), and `Age`.
- The condition types `Available`, `Ready`, and `NameConflict`, their reasons, and the reasons `EtcdLost`,
  `ControlPlaneLost`, and `NameConflict` of the events are part of the API.
- `spec.network.plugin` is added to an existing kind as a required field by #677. `make api-check` reports it, and
  that pull request records it in [`docs/api-breaking-changes.md`](../../api-breaking-changes.md). No release
  contains the `Cluster` kind before it.

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Cluster
metadata:
  name: sample
spec:
  version: v1.37.0
  network:
    serviceCIDR: 10.128.0.0/16
    podCIDR: 10.244.0.0/16
    plugin: Cilium
  etcd:
    version: 3.7.5
    replicas: 3
    bootImage:
      containerDisk:
        image: quay.io/containerdisks/ubuntu:26.04@sha256:<64 digits>
    dataDisk:
      size: 4Gi
  controlPlane:
    replicas: 2
  nodePools:
    - name: workers
      replicas: 2
      bootImage:
        containerDisk:
          image: ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261227@sha256:<64 digits>
```

### A rejected write (CLUSTER-130 to CLUSTER-136)

These requirements change the API of the `Cluster` kind as follows.

- **No field is added, changed, or removed,** in the `spec` or in the status. The schema of the kind, and with it
  the generated CRD, stays as it is: the reasons of the conditions are not part of the schema. `make api-check`
  reports nothing.
- **The condition `Ready` gets the reason `ChildWriteRejected`,** with the status `False` (CLUSTER-072,
  CLUSTER-130). It comes after `ControlPlaneLost` and before `EtcdNotReady`. A cluster whose child cannot be written
  is therefore not `Ready`, where it could be `Ready` before: a client that waits for `Ready` waits longer, and is
  right to.
- **No condition type is added.** `Available` and `NameConflict` keep their reasons.
- **An event of the type `Warning` with the reason `ChildWriteRejected`** is recorded for the `Cluster` object
  (CLUSTER-132). The reason is part of the API, like `EtcdLost`, `ControlPlaneLost`, and `NameConflict`.
- **The message of `Ready` with this reason holds a text of the API server** (CLUSTER-131), which the other messages
  of the kind do not (CLUSTER-073). A message as the API server gives it for the example above:

  ```
  The update of the Etcd object sample was rejected: Etcd.kubernetesimal.kkohtaka.org "sample" is invalid:
  spec.version: Invalid value: lowers the minor version: the cluster is at 3.7.5. No change of this object is
  applied until the update is accepted.
  ```

  The wording outside the text of the API server is not part of the requirements beyond what CLUSTER-131 says.
- **CLUSTER-011 gets an exception** for the changes of `spec.etcd.version` that the rules of the `Etcd` kind reject
  by the status of the `Etcd` object. No rule of the schema of the `Cluster` kind changes.

### The Kubernetes version (CLUSTER-170 to CLUSTER-178)

The revision of issue #739 changes the API of the `Cluster` kind as follows. No other kind changes by it; the
changes of the `ControlPlane` kind are in the
[specification of control planes](../controlplane/spec.md#the-revision-of-issue-739-specversion-can-change-and-a-condition).

- **`spec.version` can be changed.** The transition rule of the field goes, and three rules of the object take its
  place, each a copy of the rule of the `ControlPlane` kind, with `status.version` of the `Cluster` object in the
  place of that of the `ControlPlane` object (CLUSTER-170 to CLUSTER-172). This loosens a validation: every update
  that was accepted before is still accepted.
- **`status.version` keeps its type and its source,** the `status.version` of the `ControlPlane` object, and says
  what that field now says: the version that the control plane is at (CP-061).
- **A new condition type, `KubernetesVersionUpToDate`,** with the reasons `UpToDate`, `VersionNotApplied`,
  `NotReported`, `ControlPlaneLost`, `Deleting`, and the four reasons that it copies from the condition
  `VersionUpToDate` of the `ControlPlane` kind (CLUSTER-176). The conditions `Available` and `Ready` and their
  reasons do not change.
- No field is added, and no printer column changes.

### Certificates and the version of etcd (CLUSTER-142 to CLUSTER-159)

These requirements change the API of the `Cluster` kind as follows. No other kind changes.

**For issue #723 (CLUSTER-142 to CLUSTER-145):**

- **A condition type, `CertificatesUpToDate`,** with the reasons `UpToDate`, `EtcdCertificatesOverdue`,
  `ControlPlaneCertificateOverdue`, `EtcdLost`, `ControlPlaneLost`, `NotReported`, and `Deleting`. The type and the
  reasons are part of the API. Conditions are not part of the schema, so the generated CRD does not change for it.
- **A status field, `status.certificatesExpirationTime`,** optional, a time in the format of RFC 3339, written by
  the operator. `make api-check` reports an addition.
- No field of the `spec`, no rule, no event, and no printer column.

**For issue #735 (CLUSTER-150 to CLUSTER-159):**

- **A status field, `status.etcdVersion`,** optional, a string, written by the operator. `make api-check` reports an
  addition.
- **Four rules on the object,** which judge an update that changes `spec.etcd.version` against `status.etcdVersion`
  (CLUSTER-151 to CLUSTER-154). They are transition rules of the schema, as CEL rules on the object, because a rule
  has to see the `spec` and the status together. Their messages are those of the rules of the `Etcd` kind, with the
  field `spec.etcd.version` and the field `status.etcdVersion` in place of `spec.version` and `status.version`:

  ```
  The Cluster "sample" is invalid: spec.etcd.version: Invalid value: lowers the minor version: the etcd cluster is
  at 3.7.5
  ```

  **This tightens the validation of a kind that exists.** A change of `spec.etcd.version` that was accepted before,
  and then reported with `ChildWriteRejected` (CLUSTER-130), is rejected for the `Cluster` object. A stored object is
  never invalid by these rules: they judge only an update that changes the field (CLUSTER-155, CLUSTER-159).
  `make api-check` does not report rules, so the pull request records the tightening in
  [`docs/api-breaking-changes.md`](../../api-breaking-changes.md) by hand, as issue #735 did for the `Etcd` kind.
- **A condition type, `EtcdVersionUpToDate`,** with the reasons `UpToDate`, `ClusterVersionHigher`,
  `MembersOfAnotherVersion`, `ClusterVersionNotReported`, `VersionNotApplied`, `EtcdLost`, `NotReported`, and
  `Deleting`. The type and the reasons are part of the API.
- **The conditions `Available` and `Ready` keep their reasons,** and no row of their tables changes.
- No field of the `spec`, no event, and no printer column.

What is fixed once a release contains it, and what has to be in before the release that closes M5
([#662](https://github.com/kkohtaka/kubernetesimal/issues/662)), is in the
[plan](plan.md#what-has-to-be-in-before-the-release-that-closes-m5).

### The size of the etcd members (CLUSTER-160 to CLUSTER-162)

These requirements change the API of the `Cluster` kind as follows, for issue #840. The `Etcd` kind gets the field
that is copied in the same revision (ETCD-224); no other kind changes.

- **A field of the `spec`, `spec.etcd.virtualMachine`,** optional, an object with `cpus` (an integer, default 1,
  at least 1) and `memory` (a quantity, default `2Gi`, at least `2Gi`, a whole number of bytes). It is the type of
  `spec.virtualMachine` of the `Etcd` kind, shared as `BootImage` and `DataDisk` are, so that the two kinds accept
  the same values (CLUSTER-011). `make api-check` reports an addition.
- **A condition type, `EtcdDatabaseSizeWithinLimit`,** with the reasons `WithinLimit`, `NearLimit`,
  `QuotaExceeded`, `EtcdLost`, `NotReported`, and `Deleting`. The type and the reasons are part of the API.
  Conditions are not part of the schema, so the generated CRD does not change for it.
- **The conditions `Available` and `Ready` keep their reasons,** and no row of their tables changes.
- No field of the status, no rule on the object, no event, and no printer column.

The owner decided the names of the field and of the condition on 2026-12-30, with the same questions of the
[specification of etcd clusters](../etcd/spec.md#open-questions).

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Cluster
spec:
  etcd:
    version: 3.7.5
    replicas: 3
    bootImage:
      containerDisk:
        image: quay.io/containerdisks/ubuntu:26.04@sha256:<64 digits>
    dataDisk:
      size: 8Gi
    virtualMachine:      # optional: one virtual CPU and 2Gi when unset
      cpus: 2
      memory: 8Gi
```

### The members of the etcd cluster (CLUSTER-163 to CLUSTER-165)

These requirements change the API of the `Cluster` kind as follows, for issue #835. No other kind changes.

- **A condition type, `EtcdMembersHealthy`,** with the reasons `MembersHealthy`, `TooFewMembers`,
  `MemberListUnavailable`, `MemberUnexpected`, `MemberNotAnswering`, `MemberMissing`, `EtcdLost`, `NotReported`, and
  `Deleting`. `TooFewMembers` is new; the others are reasons of the `Etcd` kind (ETCD-113) or of the other
  conditions of the `Cluster` kind. The type and the reasons are part of the API. Conditions are not part of the
  schema, so the generated CRD changes only in the description of `status.conditions`, if the comment of the field
  comes to name the condition.
- **The conditions `Available` and `Ready` keep their reasons,** and no row of their tables changes.
- No field of the `spec` or of the status, no rule, no event, and no printer column.

```yaml
status:
  conditions:
    - type: EtcdMembersHealthy
      status: "False"
      reason: MemberMissing
      message: >-
        The condition MembersHealthy of the Etcd object sample is False with the reason MemberMissing, and its
        message names the member. ...
      observedGeneration: 1
      lastTransitionTime: "2026-12-30T09:00:00Z"
```

The wording of the message is not part of the API; CLUSTER-164 says what it holds.

### The children

The operator sets on every child an owner reference to the `Cluster` object with `controller: true`. The `Etcd`,
`ControlPlane`, and `NodePool` kinds do not change: no field, no rule, and no condition of theirs is added or
changed, and an object of these kinds that no `Cluster` object owns behaves as before.

## Permission changes

The operator gets these new permissions, in its ClusterRole:

| API group | Resources | Verbs | For |
|---|---|---|---|
| `kubernetesimal.kkohtaka.org` | `clusters` | `get`, `list`, `watch`, `patch`, `update` | Reading the objects and the finalizer. The operator does not create or delete `Cluster` objects. |
| `kubernetesimal.kkohtaka.org` | `clusters/status` | `get`, `patch`, `update` | The status. |
| `kubernetesimal.kkohtaka.org` | `clusters/finalizers` | `update` | Owner references that block deletion. |
| `kubernetesimal.kkohtaka.org` | `controlplanes`, `nodepools` | `create`, `delete`, in addition to the verbs it has | Creating and deleting the children. Until now the operator neither created nor deleted objects of these kinds. |

It already has every verb it needs on `etcds`, and on events. A `Cluster` object gives the operator no new
permission on Secrets, Services, virtual machines, or anything in a workload cluster: the operator reaches a workload
cluster only for a `ControlPlane` or a `NodePool` object, as their specifications say.

CLUSTER-130 to CLUSTER-136 need no new permission: the operator already writes the status of `Cluster` objects and
records events for them. CLUSTER-142 to CLUSTER-165 need none either: the operator already reads the `Etcd` and the
`ControlPlane` object of a cluster with their status, and writes the status of the `Cluster` object.

A user who may create `Cluster` objects in a namespace thereby has the operator create `Etcd`, `ControlPlane`, and
`NodePool` objects there, without needing permissions on those kinds.

## Known limitations

These are true of a cluster of this specification, are not requirements, and are not changed by it. Nobody should
rely on them staying this way.

**Upgrading the Kubernetes version**

- A `Cluster` object does not know the version of a node image. A user who changes `spec.version` and forgets the
  image of a pool gets a control plane of the new version and nodes of the old one, which keep working (NP-142,
  NP-143), and nothing in the `Cluster` object says that the nodes are behind: `KubernetesVersionUpToDate` and
  `Ready` are both `True`. The `Node` objects of the workload cluster show the version of each kubelet.
- A user who changes the image of a pool to the next minor version and leaves `spec.version` gets a virtual machine
  that waits (NP-140) and a `Ready` that is `False` with `NodePoolNotReady` until `spec.version` follows or the
  image is changed back.
- The rules of CLUSTER-170 to CLUSTER-172 compare with a copy of the status of the `ControlPlane` object, which
  can be behind (CLUSTER-174), as the rules for the version of etcd do.
- `Ready` is `False` for most of an upgrade (CLUSTER-177), because nodes are replaced. An alert on `Ready` fires
  during an upgrade; one on `Available` does not.
- The version of etcd and the Kubernetes version are two fields with rules of their own. Nothing stops a user from
  changing both in one update, and nothing orders the two changes or checks that the two versions fit. The
  [specification of upgrades](../upgrade/spec.md) asks for one at a time.

**Deleting**

- **A deletion in the foreground is not supported.** When a `Cluster` object is deleted with
  `kubectl delete --cascade=foreground`, or with the propagation policy `Foreground` through the API, the garbage
  collector of Kubernetes deletes the children in the foreground and then everything that they own at once, without
  waiting for the operator: the Secrets of the control plane go while its API server still runs, against CP-091, and
  references in the status of the `Etcd` object name objects that are gone, against ETCD-072. In the experiment
  nothing was left behind. The same gap exists for a layer that is deleted alone in the foreground
  ([#664](https://github.com/kkohtaka/kubernetesimal/issues/664)). A plain `kubectl delete` is in the background and
  keeps the order.
- Deleting a `Cluster` object does not drain its nodes (CLUSTER-093). A workload that needs a graceful end has to be
  ended before.
- The `Node` objects, the bootstrap tokens, and every other object of the workload cluster are not deleted one by
  one: they go with the etcd cluster.
- A `Cluster` object that is deleted with `--cascade=orphan` still has its children deleted, because the operator
  deletes them itself.
- A `NodePool` object of CLUSTER-077 stays when the `Cluster` object is deleted, with nodes of a cluster that no
  longer exists. Once it is deleted itself, NP-111 removes its nodes without a drain.

**A lost etcd cluster or control plane**

- A lost `Etcd` or `ControlPlane` object cannot be brought back in M5. The way out is to delete the `Cluster` object
  and to create it again, which gives a new cluster.
- **The fact that an `Etcd` or a `ControlPlane` object existed is kept only in the status** (CLUSTER-062). While the
  object exists, the fact can be rebuilt from it. When the object is lost **and** the status is lost too, such as
  when the `Cluster` object is restored from a backup that does not hold the status, or when someone who may write
  the status subresource removes the field, the operator takes the object for one that was never created and creates
  a new one: an etcd cluster with empty data, or a control plane with new authorities that no node and no kubeconfig
  matches. The status is not lost by `kubectl apply`, `kubectl replace`, or `kubectl edit` of the `Cluster` object.
- While the `ControlPlane` object of a cluster is lost, a `ControlPlane` object that a user created and that names
  the `Etcd` object of the cluster gets an API server on its data, as CP-023 says of the next one in line. While the
  `Etcd` object is lost, an `Etcd` object that someone creates under its name is used by the control plane that
  still exists, as CP-020 and CP-024 say. Neither is prevented.
- Removing the owner reference from a child makes it an object that is not owned: a name conflict, and for an `Etcd`
  or a `ControlPlane` object a loss.

**Function**

- `Ready` follows the conditions of the children, so it says no more than they do. The condition `Ready` of an
  `Etcd` object stays `True` while its members are replaced, so `Ready` of the `Cluster` object does not show that a
  change of `spec.etcd` has finished. For a change of `spec.etcd.version`, the condition `EtcdVersionUpToDate` shows
  it (CLUSTER-157). For a change of the boot image, of the data disk, of the size of the members, or of the number
  of members, nothing on the `Cluster` object says that it has finished: read the conditions of the `Etcd` object.
  `EtcdMembersHealthy` says that an increase of the number of members has finished (CLUSTER-163), and says of the
  other changes only that a member is missing at the moment, which is so in the middle of each of them.
- `EtcdDatabaseSizeWithinLimit` is `False` not only for a database near its limit: also for a cluster that is new,
  that is being deleted, or that has lost its `Etcd` object (CLUSTER-161). The reason says which. It warns from the
  size in use at a fifth of the memory of a member, a number that is measured for the default size and inferred for
  every other, and it comes up to six minutes after the database, five for the `Etcd` object (ETCD-234) and one
  for the copy. The limitations that the specification of etcd clusters states for its report hold here too.
- **A missing etcd member does not show in `Ready`.** The condition `Ready` of an `Etcd` object is `True` while a
  majority of its members are healthy, so `Ready` of the `Cluster` object becomes and stays `True` while a member
  is missing, also while the cluster is created and a member does not start, such as a virtual machine that does
  not fit into the management cluster. The condition `EtcdMembersHealthy` shows it (CLUSTER-163), so a user who
  wants every member waits for that condition and not for `Ready` alone. The condition
  `EtcdDatabaseSizeWithinLimit` is not about that, and does not change because a member is missing.
- **`EtcdMembersHealthy` is `False` during every change that adds or replaces a member,** for some minutes for each
  member, with the reasons that a member that never comes has (the table under CLUSTER-165). Nothing on the
  `Cluster` object tells the two apart but the time. An alert on the condition has to wait longer than a member
  takes to join, which this specification does not bound, or to be silenced for a change of `spec.etcd`. It is
  also `False` for a cluster that is new, that is being deleted, or that has lost its `Etcd` object, and the reason
  says which.
- `EtcdMembersHealthy` comes up to six minutes after a member has stopped answering, five for the `Etcd` object
  (ETCD-048) and one for the copy, and it is not kept up to date while the operator does not run. It does not name
  the member: the condition `MembersHealthy` of the `Etcd` object does. The `Cluster` object has no reason of its
  own for a virtual machine that cannot be scheduled: it shows `MemberMissing`, and the event of the `Etcd` object
  says why (ETCD-230). Only a virtual machine that the scheduler reports is reported there.
- `EtcdMembersHealthy` with `True` says that every member that was asked for is there and answers. It does not say
  that the etcd cluster survives the loss of a member: a cluster of one or of two members never does. While
  `spec.etcd.replicas` is lowered it can be `True` although members are still being removed.
- `CertificatesUpToDate` is `False` not only for an overdue certificate: also for a cluster that is new, that is
  being deleted, or that has lost a child (CLUSTER-142). The reason says which. An alert on the condition has to
  look at the reason, or to wait for the minutes that a new cluster takes.
- `CertificatesUpToDate` and `status.certificatesExpirationTime` are about the certificates that the operator
  replaces, which are those of the etcd layer. The authorities of the etcd cluster and of the control plane, and the
  other certificates of the control plane, are valid for ten years, are not replaced
  ([#724](https://github.com/kkohtaka/kubernetesimal/issues/724)), and are not counted. The limitations that the
  specifications of the layers state for their reports hold here too: a certificate that is due only because it is
  valid for too long is not reported, and the report does not say why a replacement fails.
- The conditions `CertificatesUpToDate` and `EtcdVersionUpToDate` are not kept up to date while the operator does
  not run. `status.certificatesExpirationTime` stays right then, because it does not depend on the time.
- The conditions that the `Cluster` object copies come after those of its children, by up to a minute.
- For up to a minute after a change of a `Cluster` object, `Ready` may still have the value from before. Compare its
  `observedGeneration` with `metadata.generation`.
- A cluster without a node is not `Ready` (the reason `NoNodes`), also when its `Cluster` object declares no node
  pool on purpose. `Available` says whether its API server answers.
- A pool that is deleted directly, or renamed in `spec.nodePools`, loses all of its nodes after a drain, and new
  nodes are created only afterwards (CLUSTER-034, CLUSTER-060).
- The `Etcd` kind has a scale subresource. `kubectl scale` of the `Etcd` object of a cluster is a direct change and
  is put back (CLUSTER-040).
- Two `Cluster` objects in one namespace can have the same expected name, such as the pool `b-c` of the cluster `a`
  and the pool `c` of the cluster `a-b`. The second one to come gets a name conflict. The same holds for the objects
  that the layers name after their own names.
- The `Cluster` object has nothing that the layers cannot set either: the size of the virtual machines of the nodes,
  labels and taints of nodes, the settings of the components.
- A direct change of a child lasts until the operator sees it, which is less than a minute, and may be acted on by
  the layer meanwhile: a changed `spec.bootImage` of a `NodePool` object may start a replacement that the operator
  then turns back.
- **The rules for `spec.etcd.version` compare with a copy.** `status.etcdVersion` comes up to a minute after the
  `status.version` of the `Etcd` object, which itself comes up to a minute after the cluster, and neither is written
  while the operator does not run. A change that arrives in that time can be accepted for the `Cluster` object
  although the `Etcd` kind rejects it, and is then reported and not carried out (CLUSTER-156); and it can be
  accepted by both although etcd has raised its cluster version, which the condition `EtcdVersionUpToDate` then
  reports with `ClusterVersionHigher` (CLUSTER-157, ETCD-209). In both cases nothing is lost, and the way out is to
  change `spec.etcd.version` again.
- **In the first minutes of a cluster, and for a moment after an upgrade of the operator, the minor version of etcd
  cannot be changed** (CLUSTER-154, CLUSTER-159): `status.etcdVersion` is not there before the first member of etcd
  answers. That is longer than for an `Etcd` object alone, by the minute that the copy takes.
- **The operator has no way back from a minor version of etcd** once an update is complete
  ([#804](https://github.com/kkohtaka/kubernetesimal/issues/804)), as the specification of etcd clusters says under
  its known limitations.

**A rejected write**

- The answer to `kubectl apply` of a `Cluster` object does not show that a child will reject the change. The
  rejection shows on the `Cluster` object up to a minute later (CLUSTER-130). A tool that applies manifests and
  looks only at the answer reports success.
- The rules of ETCD-201 to ETCD-203 and ETCD-212 are in the schema of the `Cluster` kind too (CLUSTER-151 to
  CLUSTER-154), where they compare with a copy of the `status.version` of the `Etcd` object. The copy can be behind,
  so a change of `spec.etcd.version` can be rejected by the `Etcd` kind all the same (CLUSTER-156). Every other rule
  of a child that compares with something that the `Cluster` object does not hold, and every admission policy of
  the management cluster, is still found only when the child is written.
- The text of the API server names the field of the child, such as `spec.version` of the `Etcd` object, and not the
  field of the `Cluster` object that it comes from. The table of CLUSTER-021 says which one that is.
- The operator does not know which field a rejection is about. One field that is rejected holds up every other
  change of the same child, and the putting back of a direct change of it (CLUSTER-133).
- A rejection that ends by itself after a short time is reported all the same, with an event, such as one by an
  admission policy that is removed a moment later. A change of the minor version of etcd in the first minute of a
  cluster is no longer such a case: the `Cluster` kind rejects it itself (CLUSTER-154).
- When the deletion of a child is rejected while the `Cluster` object is being deleted, only the event says why
  (CLUSTER-132), and events are kept for a limited time. The condition `Ready` names the children that are left
  (CLUSTER-092).
- A write that fails for a while shows only in the log of the operator, however long it fails (CLUSTER-136): an
  admission webhook that cannot be reached, an API server that is overloaded, credentials of the operator that are
  not accepted.
- A text of the API server that differs with every attempt, such as one of an admission webhook that puts the time
  into it, is written to the status with every attempt, at most once in 10 seconds (CLUSTER-134).

**Security**

- Whoever may create a `Cluster` object in a namespace gets virtual machines, Secrets with the keys of authorities,
  and an administrator's kubeconfig there through the operator. Everyone who may read Secrets in the namespace may
  read all of them, as the specifications of the layers say.

## Differences from the current behavior

The `Cluster` kind and its controller are in the code: issues #650 to #653 implemented CLUSTER-001 to CLUSTER-103
and CLUSTER-120 to CLUSTER-122, and issue #677 CLUSTER-110 to CLUSTER-114, and tests claim each of them. Issue #654
added the end-to-end test `TestCluster`, which applies the sample, with one etcd member instead of three since
issue #655. The [plan](plan.md#order-of-work) gives the order of the steps that are left.

The row of CLUSTER-021 for `spec.imagePersistentVolumeClaimRef` of the `Etcd` object, which said that the field is
always absent, was removed on 2026-12-29 for issue #769, when the field was removed from the `Etcd` kind (see the
[specification of etcd clusters](../etcd/spec.md)). The `Cluster` object never set it.
A row for the network plugin field, which said that the controller wrote `None` into every `ControlPlane` object
while the `Cluster` kind had no `spec.network.plugin`, was added on 2026-12-29 for step 3 of issue #676, and removed
for issue #677, which gave the `Cluster` kind the field.

CLUSTER-130 to CLUSTER-136, the row `ChildWriteRejected` of CLUSTER-072, and the changed sentences of CLUSTER-011,
CLUSTER-030, CLUSTER-040, and CLUSTER-073 were added on 2026-12-29 for
[issue #790](https://github.com/kkohtaka/kubernetesimal/issues/790), and the code meets them, as tests claim each of
them. The envtests bring about a rejection with the rule of ETCD-201, the example of the issue, with a
ValidatingAdmissionPolicy of the test, and with answers of the harness.

CLUSTER-140, CLUSTER-141, and the row of CLUSTER-021 for `spec.encryption` were added on 2026-12-29, and
CLUSTER-140 was rewritten on 2026-12-30 for the rotation on a schedule, before anything of it was implemented,
for issue #794, with the revision of the specification of control planes that has the API server encrypt the data
in etcd ([ADR 0021](../../adr/0021-encryption-of-the-data-in-etcd.md)). Today CLUSTER-140 and the row of CLUSTER-021
are in the code since pull request #888, and tests claim them: the `Cluster` kind has `spec.controlPlane.encryption`
with its rules and passes it on to its `ControlPlane` object. The rotation that the fields set does not exist yet.
CLUSTER-141 is in the code since the pull request of [issue #823](https://github.com/kkohtaka/kubernetesimal/issues/823),
and tests claim it: the `Cluster` object has the condition `DataEncrypted`, copied from its `ControlPlane` object, and
the end-to-end test `TestCluster` reads it once it is `True`. The reasons of the `ControlPlane` kind that it copies are
those that the operator sets today (CP-240 of the [specification of control planes](../controlplane/spec.md)).

CLUSTER-142 to CLUSTER-145 were added on 2026-12-30 for
[issue #723](https://github.com/kkohtaka/kubernetesimal/issues/723), and CLUSTER-150 to CLUSTER-159 for
[issue #735](https://github.com/kkohtaka/kubernetesimal/issues/735) (decision 99 of the
[plan of etcd clusters](../etcd/plan.md)), with the changed sentences of CLUSTER-004, CLUSTER-011, and CLUSTER-076.
Today:

- CLUSTER-142 to CLUSTER-145 are in the code since the pull request of issue #829, step 9 of the
  [order of work](plan.md#order-of-work-for-issues-723-and-735), and tests claim each of them: the `Cluster` kind
  has the condition `CertificatesUpToDate` and `status.certificatesExpirationTime`.
- CLUSTER-150 to CLUSTER-159 are in the code since pull request #848, step 10 of the
  [order of work](plan.md#order-of-work-for-issues-723-and-735), and tests claim each of them: the `Cluster` kind
  has `status.etcdVersion`, the four rules on `spec.etcd.version`, and the condition `EtcdVersionUpToDate`. The
  envtest of CLUSTER-130 with the example of issue #790 holds `status.etcdVersion` behind, as CLUSTER-156 says, since
  CLUSTER-151 rejects that example otherwise. `TestEtcdMinorUpgrade` of issue #736, step 11, claims CLUSTER-157 end
  to end.

CLUSTER-160 to CLUSTER-162 and the row of CLUSTER-021 for `spec.virtualMachine` were added on 2026-12-30 for
[issue #840](https://github.com/kkohtaka/kubernetesimal/issues/840), with the revision of the specification of etcd
clusters that lets a user choose the size of a member (ETCD-224 to ETCD-238). They are in the code, and tests claim
each of them: CLUSTER-160 and the row of CLUSTER-021 since issue #853, which gave the `Cluster` kind
`spec.etcd.virtualMachine` and copies it to its `Etcd` object, and CLUSTER-161 and CLUSTER-162 since issue #857,
which gave it the condition `EtcdDatabaseSizeWithinLimit`, copied from the condition `DatabaseSizeWithinLimit` of the
`Etcd` kind (issue #856). `TestCluster` claims CLUSTER-161 end to end.

CLUSTER-163 to CLUSTER-165 were added on 2026-12-30 for
[issue #835](https://github.com/kkohtaka/kubernetesimal/issues/835), with the changed rows of the table of what a
user sees and the changed known limitations. They are in the code since issue #835, and tests claim each of them:
the `Cluster` kind has the condition `EtcdMembersHealthy`, which it takes from the condition `MembersHealthy` and
`status.readyReplicas` of the `Etcd` kind (ETCD-040, ETCD-042, ETCD-113). The event of ETCD-230, which the messages
and the tables point to, is in the code since issue #855.

CLUSTER-170 to CLUSTER-178 were added, and CLUSTER-002, CLUSTER-011, CLUSTER-012, and the precondition about the
node images revised, on 2026-12-31 for [issue #739](https://github.com/kkohtaka/kubernetesimal/issues/739). They are
in the code since the pull request of [issue #742](https://github.com/kkohtaka/kubernetesimal/issues/742), and tests
claim each of them: the `Cluster` kind has the three rules on `spec.version` and the condition
`KubernetesVersionUpToDate`, and the tests "Layers" of the [plan of upgrades](../upgrade/plan.md) in
`test/envtest/clusters/layers` claim CLUSTER-174 to CLUSTER-177 with the controllers of the layers. The end-to-end
test `TestClusterUpgrade` of [issue #743](https://github.com/kkohtaka/kubernetesimal/issues/743) also claims
CLUSTER-176, on an upgrade of a `Cluster` from `v1.36.8` to `v1.37.0` with real machines. It runs every week in the
workflow `e2e-cluster-upgrade`, not on pull requests.

Every requirement is met by the code and claimed by a test that passes. The specification was set to `implemented`
on 2027-01-02 for [issue #823](https://github.com/kkohtaka/kubernetesimal/issues/823), which implemented CLUSTER-141,
the last requirement that was not: `make spec-check` shows a test for each requirement, and the tests of CLUSTER-141
pass in the unit tests, in envtest, and, end to end, in `TestCluster`. The other requirements were checked on
2027-01-01 for [#746](https://github.com/kkohtaka/kubernetesimal/issues/746), the issue that closes M6c, and
CLUSTER-161 and CLUSTER-162 since by [#856](https://github.com/kkohtaka/kubernetesimal/issues/856) and
[#857](https://github.com/kkohtaka/kubernetesimal/issues/857).

## Open questions

The revision for issue #739 has no question of its own for the owner. CLUSTER-170 to CLUSTER-173 follow the answer
that the owner gave on 2026-12-31 to the one question of the
[specification of control planes](../controlplane/spec.md#open-questions): `spec.version` can be changed back until
an upgrade is complete. The decisions that were taken while drafting are 91 to 96 of the
[plan](plan.md#the-revision-of-issue-739).

The revision for issue #835 had five questions for the owner. **The owner answered the first three on 2026-12-30,
each as it was recommended.** Questions 4 and 5 were shown to the owner as they are written here, and approved
with the revision on 2026-12-30. The
[plan](plan.md#the-revision-of-issue-835) records the answers with their reasons, their costs, and the alternatives
that were not taken (decisions 80 to 84). Before that, on the same day, the owner had decided that `Ready` and
`Available` stay as they are and that the `Cluster` object gets a condition of its own for a missing member, not
one shared with the size of the database (question 1 of the revision for issue #840 below, which is question 5 of
the specification of etcd clusters).

1. **The name of the condition** (CLUSTER-163). Decided: `EtcdMembersHealthy`, the name of the condition of the
   `Etcd` kind with `Etcd` before it, as `EtcdVersionUpToDate` and `EtcdDatabaseSizeWithinLimit` are named. Not
   taken: `EtcdMembersReady`, and a name for what the user fears, such as `EtcdRedundant`. The name cannot be
   changed once a release contains it.
2. **Whether the condition also counts the members** (the row `TooFewMembers` of CLUSTER-163). Decided: yes. `True`
   means that every member that `spec.etcd.replicas` asks for is ready, is listed, and answers. Not taken: the
   plain copy of the condition of the `Etcd` object, which can be `True` for some minutes with fewer members than
   were asked for.
3. **What the condition shows while members are replaced** (CLUSTER-163, CLUSTER-164, the table under
   CLUSTER-165). Decided: what the `Etcd` object shows, which is `False` for some minutes for each member, and the
   message and the known limitations say so. Not taken: `True` while the etcd cluster has `spec.etcd.replicas`
   ready members, and a reason of its own for a change in progress, which can come later as a revision of the
   specification of etcd clusters.
4. **What the `Cluster` object says of a member whose virtual machine cannot be scheduled** (ETCD-229, ETCD-230).
   Shown to the owner as it is written, and approved with the revision on 2026-12-30:
   `EtcdMembersHealthy` is `False` with `MemberMissing`, as for every member that does not come, and the event of the `Etcd` object says why. Not taken: a reason such as
   `MemberUnschedulable` on the `Cluster` object.
5. **Whether an event is recorded for the `Cluster` object** (CLUSTER-165).
   Shown to the owner as it is written, and approved with the revision on 2026-12-30: none, as for the other copied conditions. Not taken: a `Warning` event when the condition becomes
   `False`, which every replacement of a member would record too.

The revision for issue #840 had one question for the owner about the `Cluster` kind, and shared the names with the
[questions of the specification of etcd clusters](../etcd/spec.md#open-questions). **The owner decided on
2026-12-30,** and the [plan](plan.md#the-revision-of-issue-840) records it with the reasons, the cost, and the
alternative (decisions 76 to 79).

1. **What the `Cluster` object shows of a database near its limit, and whether that belongs with the missing
   member of [#835](https://github.com/kkohtaka/kubernetesimal/issues/835)** (CLUSTER-161, CLUSTER-162). It was
   shown to the owner as it was recommended, and the owner approved the revision with it: a condition of its own,
   `EtcdDatabaseSizeWithinLimit`, copied from the `Etcd` object, with `Ready` left as it is; and #835 adds a
   condition of its own in the same form, in its own revision. The cost is a seventh condition type on this kind,
   and an eighth with #835. Not taken: one condition for the state of the etcd cluster with a reason for each
   cause, which is one type, shows only the first of two causes, and cannot be specified without #835.
2. **The name of the field.** Decided, as it was recommended: `spec.etcd.virtualMachine` with `cpus` and `memory`,
   by the answer to question 1 of the specification of etcd clusters.

The owner answered the five questions of the revision for issue #790 on 2026-12-30, each as it was recommended, and
the [plan](plan.md#decided-by-the-owner-for-issue-790) records the answers with their reasons (decisions 46 to 49
and 52). The other decisions of the owner and the decisions that were taken while drafting are listed in the
[plan](plan.md#decisions) too, so that they can be overruled.

The revision for issues #723 and #735 had three questions that only the owner could answer. **The owner answered
them on 2026-12-30, each as it was recommended,** and the
[plan](plan.md#decided-by-the-owner-for-issues-723-and-735) records the answers with their reasons, their costs, and
the alternatives that were not taken (decisions 59 to 61). Each of them fixes a name or a behavior that cannot be
taken back once a release contains it.

1. **The name of the condition for certificates** (CLUSTER-142). Decided: `CertificatesUpToDate`, the name that the
   `Etcd` kind uses, meaning "no certificate that the operator replaces is overdue". Today those are the
   certificates of the etcd layer; when the operator comes to replace more (#724), the same condition covers them.
   Not taken: `EtcdCertificatesUpToDate`.
2. **Whether the `Cluster` object also has the time at which the first certificate expires** (CLUSTER-144). Decided:
   yes, `status.certificatesExpirationTime`, the earlier of the two fields of the children. Not taken: the condition
   alone.
3. **What an update of the version of etcd does to `Ready`** (CLUSTER-157, CLUSTER-158). Decided: nothing. The
   `Cluster` object gets a condition of its own, `EtcdVersionUpToDate`, copied from its `Etcd` object, and `Ready`
   stays as it is during an update and while the `Etcd` object reports `ClusterVersionHigher`. Not taken: a row of
   `Ready` for `ClusterVersionHigher`, and `Ready` `False` for the whole update. So nothing of this revision has to
   be in before the release that closes M5 (#662).

No question is open.
