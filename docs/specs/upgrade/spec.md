---
status: approved
---

# Upgrading the operator

## Purpose

Someone who runs clusters with kubernetesimal installs a newer release of the operator from time to time. The
clusters that the old release created have to go on running: a cluster must never have to be created again because
a newer kubernetesimal is installed ([#543](https://github.com/kkohtaka/kubernetesimal/issues/543)). This
specification says what holds while and after the operator is replaced by the next release, so that a user knows what
an upgrade does to their clusters before they apply it.

## Scope

A **supported upgrade** of the operator, and the clusters that exist when it happens: `Cluster` objects, and `Etcd`,
`ControlPlane`, and `NodePool` objects that a user created without a `Cluster`.

- Which upgrades are supported.
- That virtual machines, members of etcd, and nodes are kept.
- What happens to the Pods of the control plane, and that the API server keeps answering while they are replaced.
- What happens to the add-ons of a workload cluster, as far as an upgrade is concerned.
- What happens while no operator runs, and when it starts again.
- What a release has to record about its upgrade.

### Out of scope

- **Upgrades of the Kubernetes version of a cluster.**
  [#739](https://github.com/kkohtaka/kubernetesimal/issues/739) adds them to this specification.
- **Updates of the etcd version of a cluster.** The [specification of etcd clusters](../etcd/spec.md) has them
  (ETCD-060), and [#734](https://github.com/kkohtaka/kubernetesimal/issues/734) revises it for minor versions.
- **How the operator replaces the Pods of an add-on whose configuration changed.** The
  [specification of control planes](../controlplane/spec.md) gets that requirement with
  [#727](https://github.com/kkohtaka/kubernetesimal/issues/727). This specification says only what an upgrade as a
  whole may and may not do to the add-ons.
- **An upgrade that skips a minor release, and going back to an older release.** Neither is supported, the operator
  does not detect them, and this specification requires nothing of them.
- **An upgrade from a release older than the first supported one,** such as `v0.1.0`. The requirements of the etcd
  specification for single past changes (ETCD-068, ETCD-069, ETCD-123, ETCD-160, ETCD-181) stay as they are.
- **The promotion of the API to `v1beta1`** and the conversion of stored objects. That is M6e.
- **Upgrading what the operator needs:** the management cluster, KubeVirt, and its network plugin.
- **Uninstalling the operator.**
- **Running more than one replica of the operator,** as the [installation specification](../install/spec.md) says.

## Background

The owner decided two things on 2026-12-29, which
[ADR 0019](../../adr/0019-in-place-upgrades-of-the-operator.md) records with the options that were not taken:

- Upgrades of the operator are guaranteed from the release that closes M5
  ([#662](https://github.com/kkohtaka/kubernetesimal/issues/662)) to the next minor release only, one at a time.
- An upgrade of the operator never creates a virtual machine again. The Pods of the control plane may roll. The
  add-ons (kube-proxy, CoreDNS, Cilium, the tunnel) may be replaced one node at a time, also when only their
  configuration changed.

The experiment of [#718](https://github.com/kkohtaka/kubernetesimal/issues/718) replaced the operator under running
clusters four times. No virtual machine was created again, no member and no node was replaced, and no Pod of the
workload restarted. It also found what does not hold by itself, listed in
[#730](https://github.com/kkohtaka/kubernetesimal/issues/730): a request can fail in the second in which a Pod of the
API server stops; nothing guards that a new build writes the same template for the members and the nodes; the add-ons
keep an old configuration; no operator acts for 16 to 21 seconds; and certificates can become due on every member at
once. The [plan](plan.md#what-the-experiment-found) says what this specification does about each.

### Terms

- A **release** is a version `vX.Y.Z` that the project published ([ADR 0002](../../adr/0002-releases.md)). Its
  **minor release** is `X.Y`. Below `1.0.0` the minor version is the one that an incompatible change raises.
- The **first supported release** is the release that closes M5.
- A **supported upgrade** applies the manifests of a release, the **new release**, to a management cluster in which
  the operator of another release, the **previous release**, is installed and running, as INST-001 says, where the
  previous release is the first supported release or a later one, and either
  - the previous release is the latest patch release of its minor release, and the new release is any release of the
    next minor release, or
  - both are of the same minor release, and the new release is the later one.

  In the tests of this repository the new release is the build under test, and the previous release is the latest
  release that the repository names as such.
- The **upgrade begins** when the manifests are applied. It **has settled** when the Pod of the new operator is
  ready, no Pod of the operator of the previous release exists, and every object of the scope has the conditions that
  it had before the upgrade began.
- A cluster is **settled** when the condition `Ready` of its `Cluster` object is `True`, or, without a `Cluster`
  object, when `Ready` of its `Etcd` and `NodePool` objects and `Available` of its `ControlPlane` object are `True`
  and `status.readyReplicas` of the `ControlPlane` object equals its `spec.replicas`.
- Something happens **because of the upgrade** when it would not have happened had the operator of the previous
  release kept running and no object changed.
- The **machines** of a cluster are the virtual machines of its members of etcd and of its nodes.
- The **add-ons** are the objects of the control plane in the workload cluster that run Pods there: kube-proxy,
  CoreDNS, the agents of the tunnel, and Cilium where the operator installs it.

## Requirements

Unless a requirement says otherwise, it holds for every supported upgrade, for every cluster that exists when the
upgrade begins, and for every form of a `Cluster`, `Etcd`, `ControlPlane`, and `NodePool` object that the previous
release accepts.

### Applying the new release

- **UPG-001**: Applying the manifests of the new release over those of the previous release succeeds, and within
  five minutes the Deployment of the operator reports that it is available with a Pod of the new release only. The
  namespace, the name of the Deployment, and the names of the CustomResourceDefinitions are those of the previous
  release.
- **UPG-002**: Every object of the kinds of the operator that the previous release stored is read without an error
  after the upgrade, and an update of it that changes nothing is accepted. This holds for the four kinds of the scope
  and for the internal kinds (`EtcdNodeDeployment`, `EtcdNodeSet`, `EtcdNode`, `WorkerNodeDeployment`,
  `WorkerNodeSet`, `WorkerNode`).
- **UPG-003**: The new operator writes no field of the `spec` of a `Cluster`, `Etcd`, `ControlPlane`, or `NodePool`
  object because of the upgrade. Every field of the `spec` that the previous release stored reads with the same value
  after the upgrade has settled, and `metadata.generation` of the object is the same.
- **UPG-004**: At no time do the operator of the previous release and that of the new release both change objects:
  the Lease of the leader election of the operator names one holder at a time, and a Pod of the operator changes
  nothing before it holds the Lease.

### Machines are kept

- **UPG-010**: No virtual machine is deleted or created because of the upgrade. For a settled cluster, the
  VirtualMachineInstance objects of the cluster are the same after the upgrade has settled as before it began: the
  same names with the same UIDs, and no other. No VirtualMachineInstance of the cluster is restarted, migrated, or
  changed in its `spec` because of the upgrade.
- **UPG-011**: No member of etcd and no node is replaced, removed, or added because of the upgrade. For a settled
  cluster, the `EtcdNode` and `WorkerNode` objects are the same after the upgrade has settled as before it began, by
  name and UID; the member list of etcd holds the same member identifiers; and the `Node` objects of the workload
  cluster are the same by name, UID, and boot ID.
- **UPG-012**: The new operator creates no `EtcdNodeSet` and no `WorkerNodeSet` because of the upgrade, and changes
  the number of replicas of none. The set that held the machines of an `Etcd` or a `NodePool` object before the
  upgrade holds them afterwards, under the same name. This holds for an object with every optional field of the
  previous release set, and for one with none of them set.
- **UPG-013**: UPG-012 does not depend on the name of a set or on the hash in its labels. A set that the previous
  release created under a name that the new operator would not choose for the same template is still the set of that
  template: the new operator uses it, and creates no other.
- **UPG-014**: When the number of members of an `Etcd` object or of nodes of a `NodePool` object is changed after the
  upgrade, the machines that exist are kept, as the specifications of the layers say, and a machine that is added
  joins the set that exists. No new set is created for it.
- **UPG-015**: The new operator runs no command in a virtual machine of a member that is set up or of a node that
  has joined, and changes no file in it, because of the upgrade. The one exception is the replacement of certificates
  that are due (UPG-043).
- **UPG-016**: What a release changes in the way a machine is set up, or in the template of the machines, reaches a
  machine that exists only when that machine is replaced by a change of the user that the specifications of the
  layers say replaces machines: a change of ETCD-060 for the members of etcd, and a change of the image for the nodes
  of a node pool. After such a change has completed, every machine of the object is set up as the new release sets
  machines up. Until then, the new operator carries out everything that the specifications of the layers require on
  the machines as the previous release set them up: scaling, the replacement of a lost machine, the replacement of
  certificates, draining, and deletion.

### The control plane

- **UPG-020**: The upgrade changes the Deployment of the API server, of the controller manager, or of the scheduler
  of a control plane only when the new release writes another Pod template for it than the previous release, and then
  at most once. A Deployment whose Pod template the new release writes as the previous release did keeps its
  generation, and none of its Pods is replaced or restarted.
- **UPG-021**: A Deployment of the control plane that changes replaces its Pods one at a time, and stops an old Pod
  only after the new Pod that takes its place is ready: at every moment the number of ready Pods of each component is
  at least `spec.replicas`.
- **UPG-022**: While the Pods of the API server are replaced, no request on a new connection fails. A client in a Pod
  of the management cluster that opens a new connection to the endpoint at least five times a second, each time asking
  for a list of Namespaces with the administrator's kubeconfig and waiting at most five seconds for the answer,
  succeeds every time, from before the upgrade begins until it has settled. This holds for a control plane of one
  replica and for one of more, and whenever the Pods of the API server are replaced one at a time by a change of their
  Deployment, not only because of an upgrade.
- **UPG-023**: A Pod of the API server that is asked to stop keeps answering new requests until the Service of the
  control plane no longer sends connections to it, and completes the requests that it has accepted, apart from
  requests that do not end by themselves, such as a watch. A client whose watch ends this way gets no error other than
  the end of the stream. A new watch from the resource version that it last saw either starts from that version, so
  that it delivers every change after it, or is refused with `410` and the reason `Expired` ("too old resource
  version") by a Pod of the API server whose cache begins at a later version than the one the watch last saw. No other
  refusal is allowed. After that refusal, a list and a new watch from the resource version of the list succeed, as
  after a compaction of etcd: the [API concepts of Kubernetes](https://kubernetes.io/docs/reference/using-api/api-concepts/#410-gone-responses)
  say that every client has to tolerate `410 Gone` and list again, and the watches of client-go do so.
- **UPG-024**: While the Pods of the controller manager or of the scheduler are replaced, another Pod of the component
  holds the Lease of CP-042 within one minute after the Pod that held it stops.
- **UPG-025**: The upgrade changes neither the endpoint of a control plane nor the contents of a Secret that
  CP-010 to CP-017 name or of the Secret `<name>-kubeconfig`, apart from certificates that are due (UPG-043). A
  kubeconfig that was read before the upgrade began works after it has settled, and a service account token that the
  API server issued before the upgrade began is accepted after it has settled.
- **UPG-026**: For a settled cluster, the condition `Available` of the `ControlPlane` object, and of the `Cluster`
  object where there is one, stays `True` from the time the upgrade begins. The upgrade has settled within ten
  minutes after it begins, or, where the Pods of an add-on are replaced because of the upgrade, within the time of
  UPG-033: the cluster is settled again, and `status.readyReplicas` of the `ControlPlane` object equals
  `spec.replicas`.

### The workload cluster

- **UPG-030**: No Pod of the workload cluster other than the Pods of the add-ons is deleted, evicted, or restarted
  because of the upgrade: each keeps its UID, and no container of it counts another restart. No node is cordoned or
  drained because of the upgrade.
- **UPG-031**: The Pods of an add-on are replaced because of the upgrade only when the new release writes another
  Pod template or another configuration for the add-on than the previous release. The Pods of an add-on that the new
  release writes as the previous release did keep their UIDs.
- **UPG-032**: Where the Pods of an add-on are replaced because of the upgrade, an add-on that runs one Pod on every
  node has at most one node at a time on which its Pod is not ready, and an add-on that runs as a Deployment of more
  than one replica has at least one ready Pod at every moment.
- **UPG-033**: Once the upgrade has settled, and within 15 minutes after it begins for a cluster of up to ten nodes,
  every Pod of every add-on runs the image and the configuration that the new release writes: no node runs an add-on
  as the previous release configured it while another node runs it as the new release does.
- **UPG-034**: An object that the previous release wrote for a cluster and that the new release no longer writes, in
  the management cluster as an object that a `Cluster`, `Etcd`, `ControlPlane`, or `NodePool` object owns, or in the
  workload cluster as an object of the control plane there (CP-191), is deleted by the new operator within ten minutes
  after the upgrade begins, unless the record of UPG-050 names it as left behind. A Secret and a
  PersistentVolumeClaim are never deleted this way: the record names them as left behind.

### While no operator runs

- **UPG-040**: While no Pod of the operator runs, or none holds the Lease of UPG-004, a settled cluster keeps
  working: the API server answers, the members of etcd serve, the nodes stay `Ready`, and the Pods of the workload
  cluster keep running and are reached through their Services. Nothing of a cluster is changed during that time.
- **UPG-041**: Within 60 seconds after the Pod of the new operator is ready, it holds the Lease of UPG-004 and
  reconciles the objects of the scope.
- **UPG-042**: A change that was made to an object of the scope while no operator acted, and a machine or a replica
  that was lost during that time, is handled by the new operator as the specifications of the layers say, within their
  times counted from the moment at which the new operator holds the Lease.
- **UPG-043**: A certificate that became due while no operator acted, or that is due for the new operator because the
  new release has another validity than the previous release, is replaced as the specifications of the layers say
  (ETCD-192 to ETCD-198, CP-024, CP-054), within their times counted from the moment at which the new operator holds
  the Lease: without a restart of etcd or of a replica of the API server, and without a failed request as ETCD-195
  says. The certificates of all members of an etcd cluster may be replaced at the same time.

### An upgrade during a change

- **UPG-045**: When the upgrade begins while a change of a cluster is in progress (a member of etcd or a node is
  being added, set up, replaced, or removed; a rolling update of members or nodes is under way; an object is being
  deleted), the new operator carries the change on to the end that the specifications of the layers give it. No
  machine is deleted or created beyond those that the change itself deletes or creates, and UPG-012 holds for every
  set that the change does not itself create.

### What a release records

- **UPG-050**: The repository holds a record, `docs/upgrade-effects.md`, of what the build under test does to a
  settled cluster of the previous release because of an upgrade: which Deployments of the control plane get another
  Pod template, which add-ons are replaced, which objects are deleted and which are left behind, and which
  certificates become due. A test that reconciles the objects that the previous release stored fails when the build
  does one of these and the record does not name it, and when the record names one that the build does not do.

The notes of a release are written from that record: they say, in the words of a user, which Pods of the control
plane and which add-ons the upgrade replaces, what is left behind and can be deleted by hand, which changes reach a
cluster only when its machines are replaced (UPG-016), whether certificates are replaced at once because a validity
changed (UPG-043), and what a user has to do before or after the upgrade. No test can show that the notes say so. The
author of a change that alters the record adds it to the change file, and the review of the pull request checks it.

For a release that replaces the Cilium agents, the record and the notes also say what the experiment of
[#728](https://github.com/kkohtaka/kubernetesimal/issues/728) found, and the test of UPG-050 does not check it:

- A release that replaces the Cilium agents, by another version or another configuration: a NetworkPolicy that is
  created or changed during the upgrade is enforced late on the node whose agent is being replaced, and the
  NetworkPolicies that exist stay enforced (CP-206).
- A release that changes the version of Cilium, besides: the agents and the Cilium operator are both replaced;
  Cilium, not the operator, changes the CustomResourceDefinitions of `cilium.io`, and they stay changed when an older
  release of the operator is installed again; and the permissions of the ServiceAccounts of Cilium change, where
  they do.
- A release that moves the minor version of Cilium, besides: users who created CiliumNetworkPolicies validate them
  before they upgrade the operator, because the operator does not run the pre-flight check of Cilium (a known
  limitation of the [specification of control planes](../controlplane/spec.md#known-limitations)), and do what the
  upgrade notes of that version of Cilium ask of objects that users may have created.

## API changes

None. No kind, field, default, or validation changes.

The flags of `kube-apiserver` and the fields of the Pod template of its Deployment that UPG-022 and UPG-023 need are
not part of the API of the operator. They change the Deployment `<name>-apiserver` of every control plane once, with
the release that brings them, which rolls its Pods as UPG-020 allows.

## Permission changes

None.

## Known limitations

These are true of an upgrade, are not requirements, and nobody should rely on them staying this way.

- A connection to the API server that is open while its Pods are replaced is closed: a watch, `kubectl exec`,
  `kubectl logs -f`, and a port forward end, and the client has to start them again. kubelets, controllers, and
  `kubectl` do so by themselves where they can.
- A call that the API server makes into the workload cluster through the tunnel (logs, `exec`, webhooks, and
  aggregated APIs) can fail for a short time while the Pods of the API server are replaced, because the agents of the
  tunnel have to connect to the new Pods first. How long was not measured.
- Nothing detects an upgrade that skips a minor release, or a move back to an older release. What happens then is not
  specified, and it may replace machines.
- While no operator acts, nothing is repaired and no certificate is replaced. A certificate is replaced once less than
  a third of its validity is left, so a cluster that was settled when the operator stopped has no certificate of the
  etcd layer that expires within a third of the validity, 121 days by default. The other certificates have longer
  times (CP-054).
- The times of UPG-026 and UPG-033 were measured for a cluster of three members, two replicas, and two nodes. A
  cluster with more than ten nodes takes longer in proportion, because the add-ons are replaced one node at a time.
  The 15 minutes of UPG-033 for ten nodes are inferred, not measured: in the experiment of #728 the Cilium agents of
  two nodes were ready 105 and 117 seconds after the operator wrote when the nodes pulled the new image, which makes
  9 to 11 minutes for ten nodes, and longer with a slower registry.
- A release that changes the version of Cilium pulls the new image on each node while that node has no agent, and
  does not validate the CiliumNetworkPolicies of a user first: the operator does not run the pre-flight check of
  Cilium. The [specification of control planes](../controlplane/spec.md#known-limitations) says what that means.
- The requirements hold for a management cluster that works. An upgrade of the operator at the same time as an
  upgrade of the management cluster or of KubeVirt is not covered.

## Open questions

None. The owner answered the four questions of the draft on 2026-12-29, and the [plan](plan.md#decisions) records
the answers with the options that were not taken, and the decisions that were taken while drafting. UPG-026 and
UPG-033, the paragraph about a release that replaces the Cilium agents, and two known limitations were revised on
2026-12-30 for [#728](https://github.com/kkohtaka/kubernetesimal/issues/728) (decisions 21 to 24 of the plan).
