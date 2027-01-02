---
status: approved
---

# Upgrades: the operator, and the Kubernetes version of a cluster

## Purpose

Someone who runs clusters with kubernetesimal installs a newer release of the operator from time to time. The
clusters that the old release created have to go on running: a cluster must never have to be created again because
a newer kubernetesimal is installed ([#543](https://github.com/kkohtaka/kubernetesimal/issues/543)). This
specification says what holds while and after the operator is replaced by the next release, so that a user knows what
an upgrade does to their clusters before they apply it.

The same user upgrades the Kubernetes version of a cluster from time to time, by one minor version
([#739](https://github.com/kkohtaka/kubernetesimal/issues/739)). That is a change of the cluster and not of the
operator, and it touches every layer: the control plane first, then the nodes, which are replaced by nodes of the
new version ([ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md)). This specification says what the
user does, in which order the layers move, and what holds for the cluster while they do. The specifications of the
layers say how each layer carries its part out.

A cluster can also have nodes that the operator did not create, such as physical machines
([#919](https://github.com/kkohtaka/kubernetesimal/issues/919)). They cannot be replaced, and the operator does not
update them: their user does, in place, after the control plane
([ADR 0026](../../adr/0026-machines-that-the-operator-does-not-create.md)). This specification says what a Kubernetes
upgrade is in such a cluster: what the operator does for these machines, what it leaves to their user, and where the
user sees that a machine is behind.

## Scope

A **supported upgrade** of the operator, and the clusters that exist when it happens: `Cluster` objects, and `Etcd`,
`ControlPlane`, and `NodePool` objects that a user created without a `Cluster`.

- Which upgrades are supported.
- That virtual machines, members of etcd, and nodes are kept.
- What happens to the Pods of the control plane, and that the API server keeps answering while they are replaced.
- What happens to the add-ons of a workload cluster, as far as an upgrade is concerned.
- What happens while no operator runs, and when it starts again.
- What a release has to record about its upgrade.

And a **supported Kubernetes upgrade** of one cluster:

- What a user changes, with a `Cluster` object and with the layers alone.
- The order across the layers, and that it holds whichever object is changed first.
- What happens to the workloads, and that the API server keeps answering.
- What the status shows while an upgrade runs, and when it does not go on.
- What the upgrade is in a cluster with machines that the operator did not create: that it does not wait for them,
  what changes on them, what the operator does while their user updates them, and what it reports about a machine
  that is behind.
- That an upgrade of Kubernetes, an update of etcd, and an upgrade of the operator with its add-ons are separate
  steps.

### Out of scope

- **A Kubernetes upgrade that skips a minor version, and going back to an earlier minor version.** Both are
  rejected (CP-260, CP-261). The [version skew policy](https://kubernetes.io/releases/version-skew-policy/) of
  Kubernetes says that the API server does "not skip minor versions when upgrading", and documents no downgrade.
- **The operator upgrading a node in place.** A node of a node pool is never upgraded: it is replaced by a node of
  another image (ADR 0009, NP-030). An external machine cannot be replaced and is updated in place, by its user and
  not by the operator (D6 of [#907](https://github.com/kkohtaka/kubernetesimal/issues/907), ADR 0026, MACH-022). An
  operator that upgrades machines itself is [#931](https://github.com/kkohtaka/kubernetesimal/issues/931), a later
  option that nothing here needs.
- **The steps with which a user updates an external machine.** They are the user's, and the user documentation has
  them ([#929](https://github.com/kkohtaka/kubernetesimal/issues/929)): drain, the installation script with the new
  version, `kubeadm upgrade node`, the kubelet, and uncordon, as the experiment of
  [#912](https://github.com/kkohtaka/kubernetesimal/issues/912#issuecomment-8295723293) tried them. The version skew
  policy says "Before performing a minor version `kubelet` upgrade, drain pods from that node. In-place minor
  version `kubelet` upgrades are not supported", and those steps drain first. This specification says what the
  operator does meanwhile (UPG-074), and requires nothing of the steps themselves.
- **Nodes that neither a node pool nor an `ExternalNode` object describes,** such as a node that someone joined by
  hand with `kubeadm join`.
- **`ExternalNode` and `NodeDenial` objects in an upgrade of the operator.** The supported upgrade of the operator
  (UPG-001 to UPG-050) is specified for the four kinds of its scope. No release has stored an object of the two new
  kinds yet, so no previous release can hand one over. The
  [specification of machines](../machine/spec.md) says what a restart of the operator and a newer operator do to a
  machine (MACH-036, MACH-041, MACH-100). A revision of this specification takes the two kinds into the scope when
  the first release that has them becomes a previous release.
- **A network plugin that the user installed** (`spec.network.plugin` `None`). The user upgrades it, and checks that
  it supports the new Kubernetes version.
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

For machines that the operator does not create, the owner decided on 2027-01-02 (D6 of
[#907](https://github.com/kkohtaka/kubernetesimal/issues/907), recorded in
[ADR 0026](../../adr/0026-machines-that-the-operator-does-not-create.md)) that their user installs and updates
them, also for a change of the Kubernetes version, that the operator checks a machine before it joins and reports
its version, and that the control plane does not wait for such machines, because Kubernetes allows a kubelet to be
three minor versions older than the API server. The [specification of machines](../machine/spec.md) has the check
(MACH-030 to MACH-037) and the report (MACH-061 to MACH-063). The experiment of
[#912](https://github.com/kkohtaka/kubernetesimal/issues/912#issuecomment-8295723293) moved a joined node to the next
minor version in place by hand, and saw that the operator did not look at the node again and that nothing in the
management cluster showed its new version. The requirements UPG-070 to UPG-074 and the revised UPG-060 and UPG-062
say what this means for the upgrade of a cluster, and the [plan](plan.md#decisions-for-external-machines) records
the decisions.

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
- A **Kubernetes upgrade** of a cluster is a change of the Kubernetes version of its control plane to a version of
  the next minor version (a change of `spec.version` that CP-263 accepts), together with a change of the image of
  every node pool of the cluster to a node image whose kubelet and kubeadm are of that minor version. It **begins**
  with the first of these changes. It is **complete** when the control plane is at the new version (CP-061), every
  pool has the condition `BootImageUpToDate` `True` for its new image, and the cluster is settled. The external
  machines of the cluster are not part of it: it begins, and is complete, whatever version their kubelets run. In a
  cluster without a node pool it is the change of the version of the control plane alone.
- A **supported Kubernetes upgrade** is a Kubernetes upgrade of a settled cluster for which all of these hold: the
  two versions are the ones that the running release of the operator is tested with, which the Background of the
  [specification of control planes](../controlplane/spec.md#background) names; the preconditions of the
  specifications of the layers hold for both versions, among them that the images exist and that the etcd cluster
  runs a version of etcd that both Kubernetes versions support; with `Cilium`, the Cilium of the running release has
  passed the conformance run of this project with the new version (ADR 0017); and nothing else of the cluster is
  being changed when it begins: no update of the version of etcd, no replacement of members or nodes, no external
  machine that is being joined, removed, or updated by its user, and no upgrade of the operator that has not
  settled.
- The **machines** of a cluster are the virtual machines of its members of etcd and of the nodes of its node pools.
  This is the sense of UPG-010 to UPG-016 and of UPG-045, and it is not the sense of the
  [specification of machines](../machine/spec.md).
- An **external machine** of a cluster is what the specification of machines calls a machine: a computer that the
  operator did not create and that an `ExternalNode` object describes, here one whose object names the
  `ControlPlane` object of the cluster. Unless a requirement speaks of one that is to join, it has joined. Its
  **user** is whoever administers it. The user
  **updates** an external machine by changing the versions of the kubelet and of kubeadm on it, with everything that
  the steps of the user documentation do around that. An external machine is **behind** when its kubelet is of a
  lower minor version than the version that the control plane is at.
- The **add-ons** are the objects of the control plane in the workload cluster that run Pods there: kube-proxy,
  CoreDNS, the agents of the tunnel, and Cilium where the operator installs it.

## Requirements

Unless a requirement says otherwise, it holds for every supported upgrade of the operator, for every cluster that
exists when the upgrade begins, and for every form of a `Cluster`, `Etcd`, `ControlPlane`, and `NodePool` object that
the previous release accepts.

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
  Deployment, not only because of an upgrade. For a control plane with an external endpoint, which the
  [specification of control planes](../controlplane/spec.md) adds with its revision of
  [#916](https://github.com/kkohtaka/kubernetesimal/issues/916), the client of this requirement is the same client in
  a Pod of the management cluster, and it connects to the internal endpoint, the name
  `<name>-apiserver.<namespace>.svc` of the Service of CP-050 on port 6443, with the credentials of the
  administrator's kubeconfig, and not to the host that this kubeconfig names: the management cluster need not reach
  the external endpoint, and the operator itself uses the internal endpoint (CP-281). The clients that connect
  through the external endpoint are those of CP-284, not of this requirement.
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

- **UPG-045**: When the upgrade begins while a change of a cluster is in progress (a member of etcd or a node is being
  added, set up, replaced, or removed; a rolling update of members or nodes is under way; the Kubernetes version of a
  control plane is being changed (CP-264 holds throughout, as UPG-069 says); an object is being deleted), the new
  operator carries the change on to the end that the specifications of the layers give it. No machine is deleted or
  created beyond those that the change itself deletes or creates, and UPG-012 holds for every set that the change does
  not itself create.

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

### Upgrading the Kubernetes version of a cluster

These requirements are about another upgrade than the ones above: not a new release of the operator, but a new
Kubernetes version of one cluster, which its user asks for. They hold for every supported Kubernetes upgrade, as the
[Terms](#terms) define it. The requirements of the layers say how each part is carried out: CP-260 to CP-274 for
the control plane, NP-020 and NP-140 to NP-145 for the nodes of node pools, MACH-030 to MACH-037 and MACH-061 to
MACH-065 for external machines, and CLUSTER-170 to CLUSTER-178 for a `Cluster` object. The requirements here say
what holds for the cluster as a whole.

**What a user does.** With a `Cluster` object, one update: `spec.version` becomes the new version, and the
`bootImage` of every entry of `spec.nodePools` becomes a node image of the new version. With the layers alone, two
changes: `spec.version` of the `ControlPlane` object, and `spec.bootImage` of every `NodePool` object that names it.
The user does not have to keep an order, and does not have to wait between the two.

**What a user does for an external machine.** Nothing for the upgrade of the cluster, which is complete without it
(UPG-070). The machine stays at its version until its user updates it, on the machine itself, with the steps of the
user documentation ([#929](https://github.com/kkohtaka/kubernetesimal/issues/929)). The user does so after the
control plane is at the new version, because a kubelet must not be newer than the API server, one machine at a
time, and before the control plane is more than three minor versions ahead of the machine. No object of the
operator is changed for it.

- **UPG-060**: After one update of a `Cluster` object that changes `spec.version` to a version of the next minor
  version and the `bootImage` of every entry of `spec.nodePools` to a node image of that minor version, the upgrade
  becomes complete without anything else done by the user: the control plane is at `spec.version`, every pool has its
  desired number of nodes, all of them from the new image and ready, the `Node` object of every node of a node
  pool reports a version of the new minor version as `status.nodeInfo.kubeletVersion`, every node, the external
  machines among them, has a ready Pod of kube-proxy of `spec.version`, and the cluster is settled. The `Node`
  object of an external machine reports the version that it reported before (UPG-070).
- **UPG-061**: The same holds without a `Cluster` object, after `spec.version` of the `ControlPlane` object and
  `spec.bootImage` of each of its `NodePool` objects are changed in the same way: in either order, at the same time,
  or any time apart.
- **UPG-062**: From the time the upgrade begins until it is complete, no node of a node pool runs a kubelet of a
  higher minor version than a replica of the API server of its control plane that counts (CP-264), and the operator
  joins no external machine whose kubelet or kubeadm is of such a version (MACH-035): no `Node` object of the new minor
  version comes to exist in the workload cluster through the operator before the control plane is at the new
  version. This holds whichever object was changed first, and with a `Cluster` object, which passes both changes on
  at once (CLUSTER-175). It does not hold for an external machine that has joined and whose user installs a newer
  kubelet on it than the control plane runs: the operator does not prevent that, does not act on it (MACH-063), and
  reports it (UPG-072).
- **UPG-063**: The nodes are replaced after the control plane, one at a time: no node of a pool is made
  unschedulable, drained, or removed because of the upgrade before the control plane is at the new version and a
  new node of that pool is ready (NP-031, NP-141). At every moment of the upgrade each pool has at least its desired
  number of ready nodes.
- **UPG-064**: While the control plane is upgraded, no Pod of the workload cluster other than the Pods of kube-proxy
  is deleted, evicted, or restarted because of the upgrade, as UPG-030 says of an upgrade of the operator. While the
  nodes are replaced, a Pod is removed from an old node only by the drain of NP-040, through the Eviction API. So a
  Deployment of the workload cluster with a PodDisruptionBudget that had the available Pods that its budget asks for
  when the upgrade began, and whose Pods can run on the new nodes, never has fewer available Pods than its budget
  allows, from the time the upgrade begins until it is complete.
- **UPG-065**: From the time the upgrade begins until it is complete, the condition `Available` of the
  `ControlPlane` object, and of the `Cluster` object where there is one, stays `True`, and UPG-022 holds: no request
  of its client on a new connection fails.
- **UPG-066**: A cluster whose control plane is at the next minor version after that of its nodes, as between the
  two changes of UPG-061 or after an update of a `Cluster` object that changed only `spec.version`, is settled, and
  stays so without a time limit: its nodes stay `Ready`, its Pods keep running, and its pools change their size and
  replace a lost virtual machine with nodes of their image (NP-142, NP-143).
- **UPG-067**: An upgrade that does not go on takes nothing away that works, and the operator does not undo it.
  While the control plane does not come to be at the new version (CP-269), no node of the new minor version joins,
  no old node is removed, and the workload cluster runs as before the upgrade began. While a new node does not
  become ready, the old nodes stay (NP-032), and the control plane stays at the new version. In both cases the
  conditions of the table below say where the upgrade is, and the user ends the state by a change of the object that
  the condition is about.
- **UPG-068**: A Kubernetes upgrade changes the version of nothing else. No member of etcd is replaced, removed, or
  added because of it, and the `Etcd` object is not changed. CoreDNS, the agents of the tunnel, and Cilium keep their
  versions and their configuration, and none of their Pods is replaced because of it (CP-266). The konnectivity
  servers keep their version too, and are replaced only together with the replicas of the API server that they run
  next to. The versions of all of them change with a release of the operator only. In the other direction, an upgrade
  of the operator changes the Kubernetes version of no cluster: `spec.version` (UPG-003), `status.version`, and the
  version that each node runs are the same after it has settled as before it began.
- **UPG-069**: When the operator restarts, or is replaced by a supported upgrade of the operator, during a
  Kubernetes upgrade, UPG-062 to UPG-064 hold throughout, and the new operator carries the Kubernetes upgrade on to
  its end (UPG-045). UPG-070 to UPG-074 hold across a restart of the operator as well, during a Kubernetes upgrade
  and while a user updates an external machine: within one minute after the operator runs again, every
  `ExternalNode` object reports what it would report had the operator not restarted, and the operator has connected
  to no machine because of the restart (MACH-041).

UPG-070 to UPG-074 are about a cluster with external machines. They hold for a cluster whose nodes are all external
machines, for one that also has node pools, with a `Cluster` object and with the layers alone. They do not repeat
what the [specification of machines](../machine/spec.md) requires of one machine: they say what follows for the
upgrade of the cluster.

- **UPG-070**: External machines are not part of a Kubernetes upgrade. From the time the upgrade begins until it is
  complete, the operator changes one thing on an external machine because of it: the Pod of kube-proxy on the machine
  is replaced by one of `spec.version`, as on every node and one node at a time (CP-266, CP-195). Everything else
  stays: the `Node` object of the machine keeps its UID, its boot ID, and the `kubeletVersion` that it reported, and
  the operator does not make it unschedulable; no other Pod on the machine is deleted, evicted, or restarted because
  of the upgrade, as UPG-064 says of the time while the control plane is upgraded; and the operator does not connect
  to the machine (MACH-063). The upgrade becomes complete as UPG-060 and UPG-061 say with every external machine at
  the version that it had. In a cluster without a node pool, it is complete once the control plane is at the new
  version and every node has a ready Pod of kube-proxy of that version.
- **UPG-071**: A change of the Kubernetes version is neither rejected nor held back because of an external machine,
  whatever version its kubelet reports and whatever its condition `KubeletVersionSupported` says before the change
  or comes to say after it. This also holds for a change that leaves a machine more than three minor versions
  behind the control plane, and while a machine reports a version that is newer than the control plane. The rules
  of CP-260 to CP-263 and of CLUSTER-170 to CLUSTER-173 are the only ones that reject a change of `spec.version`.
  The parts of the control plane change in the order and within the times of CP-264 to CP-273, and the node pools
  replace their nodes as UPG-063 says. `status.version` of the `ControlPlane` and of the `Cluster` object and the
  conditions `VersionUpToDate`, `KubernetesVersionUpToDate`, and `BootImageUpToDate` are what they are in the same
  cluster without its external machines: none of them depends on an `ExternalNode` object or on the version that a
  `Node` object reports. The conditions `Available`, `AddonsReady`, and `Ready` look at an external machine as at
  every node of the workload cluster (CP-180, CLUSTER-072), and not at the version of its kubelet.
- **UPG-072**: During and after a Kubernetes upgrade, the `ExternalNode` object of each external machine says
  whether the machine is behind, with `status.kubeletVersion` and the condition `KubeletVersionSupported`
  (MACH-061, MACH-062), and the condition follows the version that the control plane is at (CP-061), not
  `spec.version`. While the control plane is being upgraded, the condition of a machine whose version does not
  change is what it was before. Within one minute after `status.version` of the `ControlPlane` object shows the
  new version, the condition of every external machine is judged against that version, and its message names both
  versions. So after an upgrade from `v1.36.8` to `v1.37.0`:
  - a machine at `v1.36.8`, and one at a version of `v1.35` or `v1.34`, has the condition `True` with the reason
    `Supported`, and keeps it for as long as neither version changes;
  - a machine at a version of `v1.33`, which had `Supported` before, has the condition `False` with the reason
    `TooOld`, from that minute on and not earlier;
  - a machine whose user installed `v1.37.0` before the control plane was at it has the condition `False` with the
    reason `NewerThanControlPlane` until that minute, and `True` with `Supported` afterwards.

  Within one minute after the kubelet of a machine that its user has updated reports its new version, the object
  shows that version and the condition that belongs to it.
- **UPG-073**: An external machine that is not ready holds back what a node that is not `Ready` holds back, and
  nothing else. The control plane comes to be at the new version all the same (UPG-071), and the node pools replace
  their nodes. The replacement of the Pods of kube-proxy stops, on every node, for as long as the machine has no
  ready Pod of kube-proxy (CP-196), so the upgrade is not complete, without a time limit: the condition
  `AddonsReady` of the `ControlPlane` object is `False` with `KubeProxyNotReady` and names the node of the machine
  (CP-181), `Ready` of the `Cluster` object is `False` with `AddonsNotReady`, and `Ready` of the `ExternalNode`
  object is `False` with `NodeNotReady` (MACH-110). The operator does not replace, reset, or
  remove the machine for it (MACH-065), and nothing that works is taken away. The upgrade goes on without a new
  write of the operator once the machine is ready again, or once its `ExternalNode` object is deleted and the
  machine is removed (MACH-071).
- **UPG-074**: While the user of an external machine updates it, the operator changes nothing on the machine and
  nothing of its `Node`. The user may make the `Node` unschedulable, evict its Pods, change the kubelet and
  kubeadm, run `kubeadm upgrade node`, restart the kubelet and containerd, reboot the machine, and make the `Node`
  schedulable again, in any order and any time apart. Meanwhile the operator leaves `spec.unschedulable` of the
  `Node` as the user set it (MACH-120), does not connect to the machine, does not check it again, does not join it
  again, and does not reset or remove it (MACH-023, MACH-036, MACH-065). It reports: `Ready` of the `ExternalNode`
  object is `False` with `NodeNotReady` while the `Node` is not `Ready`, and `True` again within one minute after
  the `Node` is; and the version as UPG-072 says. This holds whatever version the user installs, and when the
  update is abandoned halfway. No object of a node pool, and no other external machine, is changed because of it.

Where a user looks while a Kubernetes upgrade runs, and when it does not go on:

| What happens | What shows it | What the user can do |
|---|---|---|
| The change is rejected: it lowers the minor version or skips one | The answer of the API server names `spec.version` (CP-260, CP-261, CLUSTER-170, CLUSTER-171) | Change the version by one minor version. |
| The control plane is being upgraded | `VersionUpToDate` of the `ControlPlane` object is `False` with `UpdatingAPIServer`, `UpdatingControllerManagerAndScheduler`, or `UpdatingWorkloadCluster`, and `status.version` is the old version; `KubernetesVersionUpToDate` of the `Cluster` object says the same (CLUSTER-176) | Wait. |
| A part of the control plane has not gone on for ten minutes, such as when the image of the new version cannot be pulled | The reason `NotProgressing`, a message that names the part and the cause, and an event (CP-268) | Remove the cause, or change `spec.version` to a version that works, or back (CP-269). |
| A new node has booted and the control plane is not at its version yet | `BootImageUpToDate` and `Ready` of the `NodePool` object are `False` with `WaitingForControlPlaneVersion` (NP-050, NP-121); `Ready` of the `Cluster` object is `False` with `NodePoolNotReady` | Wait for the control plane, or look at its condition. |
| The nodes are being replaced | `BootImageUpToDate` is `False` with `Replacing` or `NewNodeNotReady` | Wait. |
| A new node does not pass the check of its image, such as an image of the wrong version | `BootImageUpToDate` is `False` with `ImageCheckFailed`, and the message names the versions (NP-144) | Change the image. |
| A drain is blocked by a PodDisruptionBudget | `DrainBlocked` (NP-050) | Change what blocks the eviction. |
| The upgrade is complete | `VersionUpToDate` is `True` with the generation of the change, `BootImageUpToDate` of every pool is `True`, and every `Node` of a node pool reports the new version | Update the external machines, if there are any. |
| An external machine is behind, by up to three minor versions | `kubectl get externalnodes` prints its version; `status.kubeletVersion` is the old version, and `KubeletVersionSupported` is `True` with `Supported` and a message that names both versions (UPG-072). Nothing in the `Cluster` or the `ControlPlane` object says it | Update the machine with the steps of the user documentation, before the next upgrade of the control plane leaves it more than three behind. |
| An external machine is more than three minor versions behind | `KubeletVersionSupported` is `False` with `TooOld` (UPG-072). The machine is not removed, and what its kubelet does is not specified | Update the machine, one minor version at a time. |
| An external machine runs a newer minor version than the control plane | `KubeletVersionSupported` is `False` with `NewerThanControlPlane` (UPG-072) | Upgrade the control plane, or install the version of the control plane on the machine. |
| An external machine is not ready, such as one that is switched off or being updated | `Ready` of the `ExternalNode` object is `False` with `NodeNotReady`; `AddonsReady` of the `ControlPlane` object is `False` with `KubeProxyNotReady` and names the node; `Ready` of the `Cluster` object is `False` with `AddonsNotReady` (UPG-073) | Bring the machine back, or delete its `ExternalNode` object. |
| An external machine that is to join has a newer version than the control plane, or one that is more than one minor version older | `Checked` of the `ExternalNode` object is `False` with `WaitingForControlPlaneVersion`, or with `CheckFailed` and the versions (MACH-033, MACH-035) | Wait for the control plane, or install a version that the control plane accepts. |

## API changes

None by this specification itself. UPG-070 to UPG-074 add no field, no condition, and no reason: what they report
is the `status.kubeletVersion` and the condition `KubeletVersionSupported` of the `ExternalNode` kind, which the
[specification of machines](../machine/spec.md#the-externalnode-kind) adds. The Kubernetes upgrade changes the `ControlPlane`, `NodePool`, and `Cluster`
kinds, and each specification lists its changes: `spec.version` of a `ControlPlane` and of a `Cluster` object can
change, both get a condition, and the conditions of a `NodePool` object get a reason
([control planes](../controlplane/spec.md#the-revision-of-issue-739-specversion-can-change-and-a-condition),
[clusters](../cluster/spec.md#the-kubernetes-version-cluster-170-to-cluster-178),
[node pools](../nodepool/spec.md#api-changes)).

The flags of `kube-apiserver` and the fields of the Pod template of its Deployment that UPG-022 and UPG-023 need are
not part of the API of the operator. They change the Deployment `<name>-apiserver` of every control plane once, with
the release that brings them, which rolls its Pods as UPG-020 allows.

## Permission changes

None. UPG-070 to UPG-074 need no permission beyond those of the
[specification of machines](../machine/spec.md#permission-changes).

## Known limitations

These are true of an upgrade, are not requirements, and nobody should rely on them staying this way.

Of a Kubernetes upgrade:

- One pair of versions is tested, from `v1.36.8` to `v1.37.0` today, on the small cluster of the end-to-end test
  ([#743](https://github.com/kkohtaka/kubernetesimal/issues/743)). The schema accepts every change by one minor
  version, and any other pair is taken as it is.
- The full conformance suite is run on an upgraded cluster once by hand
  ([#744](https://github.com/kkohtaka/kubernetesimal/issues/744)), and the end-to-end test runs the smoke subset.
- A call that the API server makes into the workload cluster through the tunnel can fail while the Pods of the API
  server are replaced, as in every roll, and while an old node is drained and removed: in the experiment of #738, 3
  to 8 requests through the tunnel ran into a time limit of five seconds per upgrade of two nodes. The cause was not
  found, and it is not specific to an upgrade: any replacement of nodes does it.
- Connections that are open are cut when the Pods of the API server are replaced, as the first limitation below
  says, and the Pods of a node are evicted when the node is replaced: a workload without a second replica and
  without a PodDisruptionBudget is unavailable while its Pod starts on another node.
- The operator does not move the cluster back when an upgrade does not go on (UPG-067), and a control plane that is
  at the new minor version cannot be taken back (CP-260).
- UPG-062 can be broken by a user in one way: in the minute in which `status.version` is behind, a change of
  `spec.version` back to the earlier minor version is still accepted, and the operator carries it out although
  nodes of the new minor version may have joined in that minute (see the known limitations of the
  [specification of control planes](../controlplane/spec.md#known-limitations)).
- An update of the version of etcd and a Kubernetes upgrade at the same time are not supported, and nothing stops
  or orders them. Neither is a Kubernetes upgrade during an upgrade of the operator that replaces add-ons: both
  replace Pods of `kube-system` on the nodes, each one node at a time for itself.
- How long an upgrade takes depends on the nodes: in the experiment of #738 the control plane took 59 to 81 seconds,
  and two nodes 380 to 604 seconds in all. There is no bound for the nodes, because a drain has none (NP-042).

Of a Kubernetes upgrade in a cluster with external machines:

- **Nothing moves an external machine to the new version.** It stays at its version until its user updates it, and
  the upgrade of the cluster is complete without it (UPG-070). A cluster whose nodes are all external machines is
  complete with every kubelet at the old version. The `ExternalNode` objects say so, and nothing in the `Cluster` or
  the `ControlPlane` object does.
- **Nothing warns before an upgrade of the control plane that it leaves a machine more than three minor versions
  behind, and nothing stops it** (UPG-071). The machine reports `TooOld` afterwards. What a kubelet outside the
  [version skew policy](https://kubernetes.io/releases/version-skew-policy/) does is not specified; the operator
  goes on running the add-ons on it, and its `Node` stays schedulable.
- **`Supported` says what the version skew policy of Kubernetes allows, not what this project has tried.** A node
  that is one minor version behind its control plane is tested, as a node of a node pool (UPG-066). A kubelet that
  is two or three minor versions behind was never run by this project, neither with the control plane nor with the
  add-ons of a release.
- **A machine that is more than one minor version behind cannot join, also not again.** After the join Kubernetes
  allows three minor versions, but the check before a join accepts one (MACH-030). A machine that is removed, or
  reset by hand, while it is two or three behind has to be updated before it joins again.
- **The steps of an update are the user's, and no test runs them.** They were tried once, by hand, on a virtual
  machine of a node pool with Ubuntu 26.04, from `v1.36.8` to `v1.37.0` and from `v1.37.0` to `v1.37.4` (#912). A
  move over more than one minor version, a move back, and another distribution were not tried. Until
  [#938](https://github.com/kkohtaka/kubernetesimal/issues/938) is merged, a second run of the installation script
  fails while its packages are held.
- **The operator does not check a machine after its update.** The check of MACH-030 is made once, before the join
  (MACH-036). After an update the operator knows the version that the kubelet reports and nothing else: not the
  version of kubeadm, not containerd, and not the `portmap` binary.
- **A user can install a newer kubelet than the control plane runs** on a machine that has joined, which Kubernetes
  does not support. The operator reports it and does nothing (UPG-062, UPG-072). What such a kubelet does was not
  tried (#912).
- **One external machine that is not ready keeps an upgrade from becoming complete,** because the Pods of
  kube-proxy are replaced one node at a time and the replacement stops at a node that is not `Ready` (UPG-073,
  CP-196). A node pool replaces a virtual machine that is lost; nobody replaces an external machine. The other
  nodes keep the kube-proxy of the version before until the machine is back or removed.
- **The drain of an update is the user's.** A PodDisruptionBudget holds for it only when the user evicts through
  the Eviction API, as `kubectl drain` does. What UPG-064 says of the drain of a node pool is about the operator.
- **An external machine that runs the Pods of the control plane, in a cluster that hosts itself (M8),** is updated
  by a drain that evicts them. They have no PodDisruptionBudget today. The
  [plan](plan.md#a-cluster-that-hosts-itself-and-the-way-back) says what M8 has to settle.

Of an upgrade of the operator:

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

## Differences from the current behavior

**The upgrade of the operator (UPG-001 to UPG-050, M6a): none.** The code meets every one of these requirements, and
each of them is claimed by a test that passes: the stored objects of the previous release in `test/envtest/upgrade`,
the subtests "Roll" of `TestControlPlane`, the replacement of the add-ons in `TestNodePool`, and `TestOperatorUpgrade`,
as the [plan](plan.md#how-each-requirement-is-tested) says. UPG-024 and UPG-032 came to be claimed last, with
[#887](https://github.com/kkohtaka/kubernetesimal/issues/887).

UPG-045 is verified for a change of members and of nodes in progress, and for a deletion, but not for a change of the
Kubernetes version of a control plane in progress: the previous release, v0.2.0, rejects every change of
`spec.version` of a `ControlPlane` object, so no upgrade from it can begin during one. The owner accepted this on
2027-01-01. The test follows when the previous release is the first one that allows the change
([#746](https://github.com/kkohtaka/kubernetesimal/issues/746)).

**The Kubernetes upgrade (UPG-060 to UPG-069, M6c): none.** These requirements were added on 2026-12-31 for
[#739](https://github.com/kkohtaka/kubernetesimal/issues/739), and the steps of the
[order of work](plan.md#order-of-work-for-the-kubernetes-upgrade) implemented them. The layers do their parts: the
control plane changes its version (CP-260 to CP-274, [#740](https://github.com/kkohtaka/kubernetesimal/issues/740)),
and the node pools run nodes of the minor version before and let a node ahead wait (NP-140 to NP-145,
[#741](https://github.com/kkohtaka/kubernetesimal/issues/741)). Since
[#742](https://github.com/kkohtaka/kubernetesimal/issues/742) a `Cluster` object accepts a change of `spec.version`
and has the condition `KubernetesVersionUpToDate`, and the tests "Layers" of the
[plan](plan.md#how-each-requirement-is-tested) claim UPG-061 to UPG-063 and UPG-066 to UPG-069 with the three
controllers together. Since [#743](https://github.com/kkohtaka/kubernetesimal/issues/743) `TestClusterUpgrade`
claims UPG-060, UPG-062 to UPG-066, and UPG-068 on an upgrade of a `Cluster` object from `v1.36.8` to `v1.37.0` with
real machines. It runs every week in the scheduled workflow `e2e-cluster-upgrade`, not on pull requests (D5 of
[#716](https://github.com/kkohtaka/kubernetesimal/issues/716), decided on 2027-01-01).

The full conformance suite of `v1.37.0` passed once on a cluster that was created at `v1.36.8` and upgraded by the
operator, with 462 tests passed and none failed
([#744](https://github.com/kkohtaka/kubernetesimal/issues/744)).

**A cluster with external machines (UPG-070 to UPG-074, and UPG-060 and UPG-062 as revised on 2027-01-02, M7):
everything that names an `ExternalNode` object.** The kind does not exist yet
([#922](https://github.com/kkohtaka/kubernetesimal/issues/922)), so nothing is reported about a machine that is
behind. The rest is how the operator behaves today towards a node that it did not create: it does not know such a
node, a change of the Kubernetes version neither waits for it nor is rejected for it, the Pod of kube-proxy on it is
replaced as on every node, and a node that is not `Ready` stops that replacement (CP-196). The experiment of #912
saw the operator leave a node alone while it was updated in place. No code of the upgrade changes for this
revision: the controllers of #922 and #923 meet UPG-070 to UPG-074, and the tests of the
[plan](plan.md#how-each-requirement-for-external-machines-is-tested) claim them once those controllers exist. The
tests that claim UPG-060 and UPG-062 stay as they are: they run clusters without external machines, where the
revised requirements say what they said before.

The specification stays `approved` for UPG-070 to UPG-074, and for UPG-045: the owner asked on
[#746](https://github.com/kkohtaka/kubernetesimal/issues/746) for a scenario of the stored objects that is stored in
the middle of a change of the Kubernetes version of a control plane, with a test of UPG-045 over it, once
`test/previous-release` names the first release that allows the change. That release does not exist yet. The same
stored objects are what the [plan](plan.md#how-each-requirement-is-tested-1) waits for to run UPG-069 across two
releases.

## Open questions

None that block the approval. For a cluster with external machines (UPG-070 to UPG-074, added on 2027-01-02 for
[#919](https://github.com/kkohtaka/kubernetesimal/issues/919)), the owner decided the base with D6 of #907 and
ADR 0026. Six points are new with this revision, and the
[plan](plan.md#for-the-owner-to-accept-by-merging-this-revision) lists each with a recommendation, the options that
were not taken, and their cost: merging this revision accepts them.

The requirements of a Kubernetes upgrade (UPG-060 to UPG-069, added on 2026-12-31 for
[#739](https://github.com/kkohtaka/kubernetesimal/issues/739)) rested on three questions, which the owner answered
on 2026-12-31, each as the draft recommended. The [plan](plan.md#decided-by-the-owner-on-2026-12-31) records the
answers with the options that were not taken and what each means for a user.

1. The patch version of a node does not have to be that of the control plane: only the minor version counts
   (NP-020).
2. A pool whose image is of the minor version before that of the control plane can still add and replace nodes,
   while the control plane is exactly one minor version ahead (NP-143, UPG-066).
3. Until an upgrade is complete, `spec.version` can be changed back; after that a lower minor version is rejected;
   a lower patch version of the same minor version is always accepted (CP-260, CP-263, CP-271).

For an upgrade of the operator, the owner answered the four questions of the draft on 2026-12-29, and
the [plan](plan.md#decisions) records the answers with the options that were not taken, and the decisions that were
taken while drafting. UPG-026 and UPG-033, the paragraph about a release that replaces the Cilium agents, and two
known limitations were revised on 2026-12-30 for [#728](https://github.com/kkohtaka/kubernetesimal/issues/728)
(decisions 21 to 24 of the plan).
