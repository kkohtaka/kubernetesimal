# Concepts

Kubernetesimal is a Kubernetes operator that builds Kubernetes clusters on top of Kubernetes. It runs the parts of a
new cluster as [KubeVirt](https://kubevirt.io) virtual machines and as Pods in the cluster where it is installed. This
page explains the parts and how they fit together. It does not tell you how to install the operator or how to
create a cluster step by step.

> **Which version this page describes.** This page describes the operator as it is on the `main` branch. The latest
> release, [v0.2.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.2.0), has the kinds `Cluster`, `Etcd`, `ControlPlane`, and `NodePool`. The first release,
> [v0.1.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.1.0), had only the `Etcd` kind. Where v0.1.0 differs in a way that matters, this page says so.

## Two clusters

Two Kubernetes clusters take part, and this documentation keeps their names apart:

- The **management cluster** is the cluster where you install the operator and KubeVirt. You create the objects of
  the operator here, with your usual `kubectl` and kubeconfig. The virtual machines and the Pods of the new cluster
  run here too.
- The **workload cluster** is the new cluster that the operator builds. It has its own API server, its own nodes, and
  its own kubeconfig. Your applications run here.

The workload cluster does not run on separate hardware. Everything it is made of runs inside the management cluster:
its etcd members and its nodes as virtual machines, and its API server, controller manager, and scheduler as Pods.

## One object for a whole cluster: the `Cluster` kind

A `Cluster` object is the way in to a whole workload cluster. It holds the settings of the three layers that the rest
of this page describes, in one manifest: the Kubernetes version, the address ranges, and the network plugin of the
cluster, the settings of its etcd cluster, of its control plane, and of each of its node pools. The operator creates
the three kinds from it. They are the parts of the cluster:

```text
Cluster <cluster>
├── Etcd <cluster>
├── ControlPlane <cluster>        names the Etcd in spec.etcdRef
└── NodePool <cluster>-<pool>     one for each entry of spec.nodePools, names the ControlPlane in spec.controlPlaneRef
```

Because the control plane has the name of the cluster, its Secrets and its Service have it too: the administrator's
kubeconfig is in the Secret `<cluster>-kubeconfig`, as for any `ControlPlane` object. The `Cluster` object makes no
copy of it. The [sample](../../config/samples/kubernetesimal_v1alpha1_cluster.yaml) describes a cluster of three etcd
members, two replicas of the control plane, and one pool of two nodes, with Cilium as its network plugin, and the
[API reference](api-reference.md#cluster) lists every field.

`spec.network.plugin` is required and cannot be changed. With `Cilium`, the operator installs Cilium in the workload
cluster, as for a `ControlPlane` object with that plugin. With `None`, it installs none, and the nodes become ready
only once you have installed one in the workload cluster; until then the condition `Ready` of the `Cluster` object
says so.

How a `Cluster` object keeps its parts:

- **You change the `Cluster` object, not its parts.** A change of the `Cluster` object reaches the part that it is
  about, and that part acts on it as its layer does: a new boot image of a pool, for example, replaces the nodes one
  at a time. If you change a field of a part that the `Cluster` object sets, the operator puts it back within about a
  minute.
- **Adding and removing pools.** Adding an entry to `spec.nodePools` creates a node pool, and removing one deletes
  it, with its nodes drained as for any `NodePool` object.
- **A deleted part.** A node pool that you delete directly is created again, with new nodes. An `Etcd` or a
  `ControlPlane` object that you delete directly is not created again: a new one would have empty data or new
  certificate authorities, and would not be the same cluster. The `Cluster` object reports the loss, and the way out
  is to delete it and create it again, which gives a new cluster.
- **One place to look.** The condition `Available` of the `Cluster` object says whether the API server answers, and
  the condition `Ready` whether the whole cluster can run workloads. While `Ready` is `False`, its reason names the
  layer that holds it up, and its message names the object whose conditions say more.
- **Existing objects are not taken over.** If an `Etcd`, `ControlPlane`, or `NodePool` object with one of these names
  already exists and the `Cluster` object did not create it, the operator leaves it alone, does not go on with the
  parts that depend on it, and sets the condition `NameConflict` of the `Cluster` object.
- **Deleting a `Cluster` object deletes all of its parts at the same time**, and the nodes are not drained: the cluster
  is going away, so there is nowhere to move its Pods. With the parts go the virtual machines, the Secrets, and the
  data of etcd. The `Cluster` object is gone only after all of its parts.

The three kinds stay usable on their own. An etcd cluster without a control plane, for example, is still made with
an `Etcd` object alone. A `NodePool` object that you create yourself and that names the control plane of a `Cluster`
object adds nodes to that cluster, but the `Cluster` object does not own it, does not delete it, and does not count
it in `Ready`.

What a `Cluster` object cannot do: it has no setting that the three kinds lack, and it has fewer. Its network plugin
cannot be changed after it is created. Its Kubernetes version can, by one minor version at a time, together with the
images of its pools in the same update ([Updating the Kubernetes version](#updating-the-kubernetes-version)). The design is recorded in
[ADR 0016](../adr/0016-the-cluster-kind-and-what-it-owns.md), and exactly what the operator is to do is in the
[specification of clusters](../specs/cluster/spec.md).

## Three layers

A workload cluster is made of objects of three kinds in the management cluster. Each kind is one layer, and each layer
builds on the one below it. A `Cluster` object creates them for you, and you can also create them yourself.

```text
NodePool  ──controlPlaneRef──▶  ControlPlane  ──etcdRef──▶  Etcd
(worker nodes)                  (API server, controller       (the etcd cluster that
                                 manager, scheduler)            stores the cluster state)
```

All three are in the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`. An object names the layer below it
by name, and both must be in the same namespace. The [API reference](api-reference.md) lists every field of the
kinds, with its default and the rules that it must follow.

### etcd: the `Etcd` kind

An `Etcd` object describes an etcd cluster: the etcd version, the number of members, and the image that the members
boot from. The operator creates one virtual machine for each member, sets up etcd in it over SSH, and keeps the
cluster at the size and version you asked for. When you change the version, the image, or the size of the virtual
machines, the operator replaces the members one at a time, adding a new member before it removes an old one, so the
cluster keeps its data.

The operator also creates what clients need to reach etcd: a certificate authority, a client certificate, and a
Service with the name of the `Etcd` object. With `spec.dataDisk`, each member keeps its data on a
PersistentVolumeClaim of its own, so that a member whose virtual machine is gone comes back with its data.

An etcd cluster is useful on its own, and you can use one without a control plane.

### The control plane: the `ControlPlane` kind

A `ControlPlane` object describes the control plane of the workload cluster: the Kubernetes version, the number of
replicas, the `Etcd` object that stores the state of the cluster, and the address ranges of the Services and the
Pods of the workload cluster. The operator runs kube-apiserver, kube-controller-manager, and kube-scheduler as Pods in
the management cluster, creates their certificates and keys, and publishes a kubeconfig for administrators in the
Secret `<name>-kubeconfig`.

The control plane waits until its etcd cluster is ready. The etcd version must be one that the Kubernetes version
supports. An `Etcd` object has no default version, so choose one that the Kubernetes version supports: the operator
is tested with Kubernetes `v1.37.0`, which needs etcd `3.5.24` or later, and the sample sets `3.7.5`.

Only one control plane can use an etcd cluster. If two `ControlPlane` objects name the same `Etcd` object, only the
one that was created first gets an API server.

The API server of a control plane that the operator creates encrypts everything that it stores in etcd, with a
`secretbox` key that the operator creates before the first replica starts. The key is in the Secret
`encryption-config-<etcd>`, which belongs to the `Etcd` object: it stays when the `ControlPlane` object is deleted, a
new control plane on the same `Etcd` object uses it, and it is deleted with the `Etcd` object. Without it the data in
etcd cannot be read, so do not delete or change it. Once every replica has loaded the key, the operator checks every
value in etcd, and when each one is encrypted with the key, it stops the API server from reading plain values. It does
not rewrite plain values yet, so a control plane whose etcd cluster held data before it keeps reading plain values.
The condition `DataEncrypted` of the `ControlPlane` object, and of its `Cluster` object, says how far this has come:
`False` with the reason `LoadingConfiguration` while a replica has not loaded the configuration and
`RewritingPlainData` while the operator checks the values, and `True` with the reason `Encrypted` once no replica
reads plain values and the check found every value encrypted with the key, which for a new control plane takes a few
minutes after it becomes available. The message names the replicas that have not loaded the configuration, and
`status.encryption` names the keys and says when the last check ended and how many values it found that are not
encrypted with the key. The operator records the event `DataEncrypted` when the data is encrypted, and the event
`EncryptionStalled` when a replica has held the configuration back for five minutes. Nothing else of the control
plane waits for the condition. The operator does not rotate the key yet, and the data of a control plane that an
earlier release created is not encrypted yet: its condition stays `False` with the reason `LoadingConfiguration`.
Going back to an earlier release of the operator is not supported, as
[Installation](installation.md) says, and here it breaks the control plane: the earlier operator takes the key away from
the API server, which then cannot read the data that is already encrypted.

`status.version` is the version that the control plane is at: the version that every replica of the three components
runs, once the operator has told the workload cluster that version too, in the image of kube-proxy and in the
ConfigMap `kubeadm-config`. It is absent until that has happened for the first time. From then on the condition
`VersionUpToDate` is `True` with the reason `UpToDate` while every replica runs `spec.version` and the workload cluster
names it. You change the version with `spec.version`, as
[Updating the Kubernetes version](#updating-the-kubernetes-version) says.

### Node pools: the `NodePool` kind

A `NodePool` object describes a group of worker nodes of the workload cluster: the `ControlPlane` object whose
cluster they join, the number of nodes, and the image that they boot from. The operator creates one virtual machine
for each node, checks the image, and joins the node to the workload cluster with `kubeadm join`. You do not run the
join yourself.

When you lower the number of nodes, or change the image, the operator drains a node before it removes it: it marks
the node unschedulable and evicts its Pods, and it respects PodDisruptionBudgets. A change of the image replaces the
nodes one at a time, a new node before each old one is drained.

A workload cluster can have several node pools, or none. Each `NodePool` object is one group of nodes, independent of
the others.

### Kinds you do not create

The operator also uses kinds of its own: `EtcdNodeDeployment`, `EtcdNodeSet`, and `EtcdNode` under an `Etcd` object,
and `WorkerNodeDeployment`, `WorkerNodeSet`, and `WorkerNode` under a `NodePool` object. They work like Deployment,
ReplicaSet, and Pod. They are how the operator is built, not part of its interface, and they may change. Do not
create or change them. You may read them to find out what is happening, for example the condition `Ready` of an
`EtcdNode` says why a member is not ready.

## What runs where

| Part of the workload cluster | Runs as | Where |
|---|---|---|
| etcd members | KubeVirt virtual machines, one for each member | Management cluster |
| kube-apiserver | Pods, one for each replica, with a konnectivity server next to each one | Management cluster |
| kube-controller-manager | Pods, one for each replica | Management cluster |
| kube-scheduler | Pods, one for each replica | Management cluster |
| Worker nodes (kubelet, containerd) | KubeVirt virtual machines, one for each node | Management cluster |
| kube-proxy, CoreDNS, konnectivity agents | Pods that the operator writes into the workload cluster | On the worker nodes |
| The network plugin | Cilium, which the operator writes into the workload cluster, or whatever you install with `None` | On the worker nodes |
| Your applications | Pods | On the worker nodes |

The control plane runs as Pods because it needs no operating system of its own, starts in seconds, and keeps every
signing key in Secrets of the management cluster. etcd stays in virtual machines. The reasons are in
[ADR 0006](../adr/0006-control-plane-as-pods-in-the-management-cluster.md).

When there are two or more replicas of a component, the management cluster places them on different nodes where it
can, so that the control plane keeps serving when one replica is lost.

An etcd member gets the number of virtual CPUs and the memory of `spec.virtualMachine` of its `Etcd` object, and one
CPU and 2 GiB of memory without it (see [Choosing the size of the members](#choosing-the-size-of-the-members)). Each
virtual machine of a node gets 2 GiB of memory and one CPU, and that size cannot be set.

## How the parts reach each other

The virtual machines are attached to the Pod network of the management cluster. This is why the network plugin of
the management cluster must carry KubeVirt's bridge binding (see
[ADR 0003](../adr/0003-end-to-end-tests-on-hosted-runners.md)).

- **The API server reaches etcd** through the Service of the `Etcd` object, with a client certificate of its own.
- **The nodes reach the API server** through the Service `<name>-apiserver` of the control plane. It is a `ClusterIP`
  Service: it is reachable from inside the management cluster only. The administrator's kubeconfig points at it, so
  from outside the management cluster you need a way in, such as `kubectl port-forward`. The operator does not offer
  a way to reach the API server from outside the management cluster yet.
- **The API server reaches the workload cluster** through a tunnel, [konnectivity](https://kubernetes.io/docs/tasks/extend-kubernetes/setup-konnectivity/).
  The API server runs in the management cluster, not on a node of the workload cluster, so it cannot reach the Pods,
  the Services, and the kubelets of the workload cluster directly. A konnectivity agent on each node connects to the
  konnectivity servers next to the API server, and every connection of the API server into the workload cluster goes
  through it. `kubectl logs`, `kubectl exec`, `kubectl port-forward`, webhooks, and aggregated API servers of the
  workload cluster need the tunnel. The API server calls a webhook or an aggregated API server at the address of a
  ready endpoint of its Service, usually a Pod, not at the address of the Service. So these calls do not wait for
  kube-proxy, and a Service of the type `ExternalName` does not work for them.
- **The operator reaches the virtual machines** over SSH, to set up etcd in a member and to check and join a node.

## What the operator installs in the workload cluster, and what you install

Once the API server answers, the operator writes these into the workload cluster:

- what `kubeadm join` needs, so that nodes can join;
- kube-proxy, at the Kubernetes version of the control plane;
- CoreDNS, as cluster DNS;
- the konnectivity agents;
- with `spec.network.plugin: Cilium`, the network plugin [Cilium](https://cilium.io) `v1.20.6`.

Their versions and settings are fixed by the release of the operator. If you change or delete them, the operator
writes them again within about a minute.

**The network plugin is a setting of the control plane,** `spec.network.plugin`, and cannot be changed after the
`ControlPlane` object is created
([ADR 0017](../adr/0017-cilium-as-the-network-plugin-that-the-operator-installs.md)). With `Cilium`, the operator
installs Cilium and you install nothing: nodes become ready once the agent of Cilium runs on them, Pods on different
nodes reach each other through a VXLAN tunnel between the nodes, traffic from a Pod to an address outside the cluster
leaves with the address of its node, and NetworkPolicies are enforced. The nodes pull the images of Cilium from
`quay.io`. Cilium runs as the DaemonSet `cilium` and the Deployment `cilium-operator` of `kube-system`, and costs each
node about 180 to 260 MiB of memory and 1.2 GB of disk more than flannel, which the operator was tested with before.
Hubble, the proxy of layer 7, the replacement of kube-proxy, encryption, and BGP are switched off, and the
configuration in the ConfigMap `cilium-config` cannot be changed. The condition `AddonsReady` of the control plane has
the reason `NetworkPluginNotReady` while a node has no ready agent of Cilium or the Cilium operator is not ready, and
its message names the nodes and why.

With `None`, the operator installs no network plugin and you install one with the administrator's kubeconfig, as you
would on any cluster. Until it runs, nodes join but do not become ready, CoreDNS is not ready, and Pods other than
those on the network of the node do not run. The plugin has to give each Pod an address from the range of its node,
and connect Pods across nodes over a network that routes only the addresses of the nodes, for example with a VXLAN
tunnel. No plugin of your own is tested.

## Boot images

The virtual machines boot from a disk image that you name in the object: `spec.bootImage` of an `Etcd` object and of
a `NodePool` object. The operator does not build the image and does not install software into it, apart from etcd in
an etcd member when the image does not contain it. It relies on the image to bring what it needs.

### How you name an image

An image is one of two kinds of source:

- a **containerDisk**: a container image that holds the disk image, in the layout that KubeVirt expects, named by
  digest (`...@sha256:...`). A reference by tag alone is rejected. The nodes of the management cluster pull it with
  the credentials that they have; you cannot set a pull Secret.
- a **PersistentVolumeClaim** in the namespace of the object, which holds the disk image. Each virtual machine boots
  from a copy, so the operator never writes to the claim, and several virtual machines use it at the same time.

Images do not change after they are published. To give the virtual machines a new image, name a new image: a new
digest, or a new claim with a new name. The operator then replaces the members or the nodes one at a time. If you
overwrite the contents of a claim in place, the operator does not notice, and new virtual machines boot the new
contents next to old ones that run the old contents.

> **v0.1.0:** an `Etcd` object of v0.1.0 has no `spec.bootImage`. It names a PersistentVolumeClaim with
> `spec.imagePersistentVolumeClaimRef`, which v0.2.0 no longer has: see
> [v0.1.0 and boot images](installation.md#v010-and-boot-images) for what to do before an upgrade. v0.1.0 also creates no
> login user of its own: it logs in as the default user `fedora` of the image, such as a Fedora Cloud image.

### What every image needs

The exact lists are in the specifications. In short, an image of either kind:

- boots on `amd64` as a KubeVirt virtual machine with virtio disks, and runs systemd;
- runs cloud-init with the NoCloud data source. The operator gives each virtual machine a cloud-config through it;
- has an SSH server that supports Ed25519 host keys and accepts connections only after cloud-init has installed the
  host keys that the operator generated;
- has `sudo` and `bash`.

The operator creates its own login user, `kubernetesimal`, through cloud-init, and logs in over SSH as that user
only. The image must not already have a user with that name. The operator accepts a virtual machine only when its SSH
server presents the host key that the operator generated for it.

### Images of etcd members

On top of the list above, an image of an etcd member needs a few standard tools, such as `base64`, `install`,
`mktemp`, and `mv`. Unless the image already contains etcd of the version that the `Etcd` object asks for, the
virtual machine downloads etcd from the releases of etcd on GitHub and checks it against a checksum that the operator
knows, so it also needs `curl`, `tar`, and `sha256sum`, and access to GitHub. With `spec.dataDisk`, it needs the tools
to format and mount an ext4 file system. It needs no container runtime.

The reference image, which the samples and the tests of this project use, is Ubuntu 26.04 LTS from the containerDisk
`quay.io/containerdisks/ubuntu:26.04` of the KubeVirt project, pinned by digest. A Fedora image is tested every week
too. Any other image works if it meets the
[requirements on an image](../specs/etcd/spec.md#requirements-on-an-image).

### Images of nodes

An image of a node is a complete Kubernetes node that has not joined a cluster yet. On top of the list above, it
needs cgroup v2, swap off, the kernel modules and settings that Kubernetes networking needs, containerd, `crictl`, and
a kubelet and kubeadm of the minor version that the control plane is at, or of the minor version before it. The patch
version does not have to be that of the control plane: a control plane at `v1.37.0` accepts nodes of `v1.37.4` and of
`v1.36.8`. A node downloads nothing to start and join.

Before a node joins, the operator checks a part of this in the virtual machine: cgroup v2, that containerd answers,
and the versions of the kubelet and kubeadm, which it compares with `status.version` of the `ControlPlane` object, the
version that the control plane is at. A node that fails the check does not join and is kept so that you can look into
it, and the condition `BootImageUpToDate` of the `NodePool` object names what failed. The check does not cover
everything, so an image that passes it can still fail later.

A node whose kubelet or kubeadm is of a later minor version than the control plane does not fail: it waits, without
joining, until the control plane is at that version, and then joins within two minutes. While a node waits, `Ready` and
`BootImageUpToDate` of the `NodePool` object are `False` with the reason `WaitingForControlPlaneVersion`, and during a
replacement the old nodes keep running. So you can change `spec.bootImage` to an image of the next minor version before
you change the version of the control plane, at the same time, or after it. Nodes that have joined are not checked
again: when the control plane moves to the next minor version, they stay, and a pool whose image is of the minor
version before still adds and replaces nodes from it.

This repository builds a node image every week, signs it, and publishes it as a containerDisk to
`ghcr.io/kkohtaka/kubernetesimal/node-image`, with a tag of the form `<Kubernetes version>-<build date>`. The
[sample node pool](../../config/samples/kubernetesimal_v1alpha1_nodepool.yaml) names one by digest. You can build your
own image if it meets the [contract of a node image](../specs/nodepool/spec.md#the-contract-of-a-node-image). The
operator never moves a node pool to a newer image by itself: you change `spec.bootImage`.

The decision on images is in [ADR 0009](../adr/0009-os-images-of-the-virtual-machines.md).

## Updating the Kubernetes version

[Upgrading the Kubernetes version of a cluster](upgrading-kubernetes.md) has the steps of an upgrade by one minor
version, with what to check before it and what restarts. This section explains how the version changes.

You update the Kubernetes version of a control plane by changing `spec.version` of the `ControlPlane` object. The API
server judges the change against `status.version`, the version that the control plane is at:

- A change of the patch version, up or down, is accepted.
- An update goes one minor version at a time, to any version of the next minor version: from `v1.37.2` to `v1.38.0`,
  for example. A change that skips a minor version, or changes the major version, is rejected.
- A change to a lower minor version is rejected once an update is complete. While an update is in progress, a change
  back to the version of `status.version` is accepted, and so is a change to another version of either minor version:
  the operator takes the control plane there in the same order. Kubernetes documents no downgrade, so going back
  is for a version that does not start, not for one that you merely want to leave.
- While `status.version` is not set, only the patch version can change: on a new object until every replica runs
  its version, and for up to a minute after an upgrade of the operator.

The operator changes one part after the other, in the order that the
[version skew policy](https://kubernetes.io/releases/version-skew-policy/) of Kubernetes asks for: first the replicas
of the API server, then those of the controller manager and the scheduler together, then the version in the workload
cluster, which is the image of kube-proxy and `kubernetesVersion` in the ConfigMap `kubeadm-config` that kubeadm join
reads. A change that lowers the version goes the other way. The replicas of each component are replaced one at a time,
and an old replica is stopped only after its replacement is ready, so the control plane stays available. Nothing
else that the operator writes into the workload cluster changes, and the nodes keep their version: Kubernetes allows a
kubelet to be up to three minor versions older than the API server.

An update is complete when the condition `VersionUpToDate` is `True`, and `status.version` is then `spec.version`:

```sh
kubectl wait controlplane/<name> --for=condition=VersionUpToDate --timeout=30m
```

While it is `False`, its reason names the part that the change is at: `UpdatingAPIServer`,
`UpdatingControllerManagerAndScheduler`, or `UpdatingWorkloadCluster`, and its message says how many replicas of the
part run `spec.version`. When the part has made no progress for ten minutes, the reason is `NotProgressing`, and the
operator records an event with the reason `VersionChangeNotProgressing`. The usual cause is a version whose image
cannot be pulled: nothing checks that a version exists. The replicas of the old version keep serving, and the change
waits without a time limit; see [An image cannot be pulled](troubleshooting.md#an-image-cannot-be-pulled).

### Upgrading a `Cluster` object

To upgrade a cluster to the next minor version, change `spec.version` of the `Cluster` object and the `bootImage` of
every entry of `spec.nodePools` to a node image of the new version, in one update. The `Cluster` object judges the
change of `spec.version` by the same rules as a `ControlPlane` object, against its own `status.version`, so a change
that the control plane cannot carry out is rejected in the answer to `kubectl apply`. It passes both changes on to its
children at once, and the layers keep the order: the control plane is upgraded first, as above; a node of the new image
boots while the control plane is upgraded, waits without joining until the control plane is at the new version, and
then joins; and the old nodes are drained and removed one at a time, each after a new node is ready. You do not have
to wait between the two changes, and the same order holds if you change the `ControlPlane` and `NodePool` objects of
the layers yourself, in either order. A change of `spec.version` alone upgrades the control plane and keeps the nodes,
which then run the minor version before; Kubernetes supports that, and a pool still adds and replaces nodes from its
image.

The condition `KubernetesVersionUpToDate` of the `Cluster` object shows the control plane: `False` with the reason of
`VersionUpToDate` of the `ControlPlane` object while it is upgraded, and `True` with the reason `UpToDate` once it runs
`spec.version`, when `status.version` is `spec.version`. It says nothing about the nodes: `Ready` is `False` with the
reason `NodePoolNotReady` while a new node waits or the nodes are replaced. `Available` stays `True`. The upgrade is
complete when `KubernetesVersionUpToDate` and `Ready` are both `True` for the generation of your update:

```sh
kubectl wait cluster/<name> --for=condition=KubernetesVersionUpToDate --timeout=30m
kubectl wait cluster/<name> --for=condition=Ready --timeout=60m
```

`status.version` of the `Cluster` object is a copy of that of the `ControlPlane` object, and can be up to a minute
behind it. A change back that the copy allows and the `ControlPlane` object does not is accepted for the `Cluster`
object and reported in `Ready` with the reason `ChildWriteRejected`; see
[A change is not applied](troubleshooting.md#a-change-is-not-applied-childwriterejected).

## Updating the version of etcd

[Updating the version of etcd](updating-etcd.md) has the steps of an update, with what to check before it and its
order with a Kubernetes upgrade and an upgrade of the operator. This section explains how the version changes.

You update etcd by changing `spec.version` of the `Etcd` object. The operator replaces the members one at a time, as
for any other change. The API server judges the change against `status.version`, the version that the cluster is at:
the lowest version that a member runs, which the operator writes while etcd reports a cluster version of the same
minor version.

While the operator replaces the members, a request to the API server that writes can fail with a server error in the
moment in which the leadership of etcd moves, once in a change of a cluster of three or more members, and a write
that failed can have been applied all the same. Reads do not fail. This is so for every change that removes a member,
not only for an update of the version, and in v0.2.0 and earlier writes can fail at the removal of every member: see
[A write fails while a member of etcd is removed](troubleshooting.md#a-write-fails-while-a-member-of-etcd-is-removed).

- A change of the patch version, up or down, is accepted.
- An update goes one minor version at a time: from `3.5` to `3.6`, and from `3.6` to `3.7`. A change that skips a
  minor version is rejected.
- Before an update to the next minor version, every member has to run at least `3.5.32` before `3.6`, and `3.6.11`
  before `3.7`, which the upgrade guides of etcd ask for. Update the patch version first, and wait for it to complete.
- A change to a lower minor version is rejected once an update is complete: the operator does not support
  downgrades. etcd has a procedure for one, which restarts the members in place with the older binary, but the
  operator changes a version only by replacing members, and a new member of an earlier minor version does not start
  in the cluster. While an update is in progress, a change back to the minor version of `status.version` is
  accepted, and replaces the new members again.
- While `status.version` is not set, only the patch version can change: on a new object until its first member
  answers, and for up to a minute after an upgrade of the operator. An object that was created with the wrong minor
  version and never comes up is deleted and created again.

An update is complete when the condition `VersionUpToDate` is `True`, with the `observedGeneration` of the change:

```sh
kubectl wait etcd/<name> --for=condition=VersionUpToDate --timeout=30m
```

While it is `False`, its reason says why: `MembersOfAnotherVersion` while members are being replaced,
`ClusterVersionNotReported` while etcd has not raised its cluster version or cannot be reached, and
`ClusterVersionHigher` when `spec.version` is of a lower minor version than etcd, which the operator can never reach:
change `spec.version` to a version of the minor version that the message names. The operator takes no backup of etcd
before an update.

### The version of etcd of a `Cluster` object

A `Cluster` object follows the same rules for `spec.etcd.version`, judged against its `status.etcdVersion`: a copy of
`status.version` of its `Etcd` object, which the operator writes within a minute after that changes. A change that the
`Etcd` kind would reject is rejected in the answer to `kubectl apply`, with an error on `spec.etcd.version` that names
the version that the etcd cluster is at. While `status.etcdVersion` is not set, in the first minutes of a new cluster
and for up to a minute after an upgrade of the operator, only the patch version can change.

The condition `EtcdVersionUpToDate` of the `Cluster` object says whether the etcd cluster runs `spec.etcd.version`.
An update is complete when it is `True` with the `observedGeneration` of the change, and `status.etcdVersion` is then
`spec.etcd.version`:

```sh
kubectl wait cluster/<name> --for=condition=EtcdVersionUpToDate --timeout=30m
```

While it is `False`, its reason says why: `VersionNotApplied` until the `Etcd` object has the new version,
`NotReported` until the `Etcd` object has reported on it, and then the reason of `VersionUpToDate` of the `Etcd`
object, `MembersOfAnotherVersion`, `ClusterVersionNotReported`, or `ClusterVersionHigher`. The condition `Ready`
does not change because of an update: the etcd cluster stays ready while its members are replaced.

The copy can be up to a minute behind, and stays behind while the operator does not run. A change back to a lower
minor version made right when an update has finished can still be accepted for the `Cluster` object then. The `Etcd`
kind rejects it, the `Etcd` object keeps its version, and `Ready` of the `Cluster` object becomes `False` with the
reason `ChildWriteRejected` (see [A change is not
applied](troubleshooting.md#a-change-is-not-applied-childwriterejected)). Change `spec.etcd.version` to a version of
the minor version that the etcd cluster reports.

## How much data an etcd cluster holds

Unless you choose a larger size, every etcd member is a virtual machine of one CPU and 2 GiB of memory. That is less
than the smallest machine that the [hardware recommendations of etcd](https://etcd.io/docs/v3.7/op-guide/hardware/)
describe, and it limits how much the workload cluster can store. **With members of this size, keep the database of
etcd under about 500 MB in use.** Expect trouble before that while objects of 100 kB or more are written in bulk, such
as large ConfigMaps or Secrets.

The numbers come from an experiment in one environment, an etcd cluster of three members in a kind cluster in a
virtual machine, and most of them from one run each
([#795](https://github.com/kkohtaka/kubernetesimal/issues/795) has them all):

- Up to about 500 MB of small objects, no request failed, also while objects were written again for 11 minutes at
  20 a second, and while the API servers were replaced. At about 1 GB the cluster was not available in any of five
  runs. Between the two, it depended on the size of the objects and on how fragmented the database was.
- With 500 MB of objects of 100 kB that had just been written, a few requests failed.
- What limits it is the memory of a member, not its CPU. Once the database no longer fits into memory beside the rest
  of etcd, every compaction reads it from the disk, and the API server asks for one every five minutes.

**What you see when the database is too large.** Every few minutes, for minutes at a time, requests to the workload
cluster time out or fail, also with no load on it. The controller manager and the scheduler of the workload cluster
restart. Between the compactions the cluster answers again. The quota of etcd, 2 GB by default, is not reached first,
so etcd raises no alarm.

**How to read the size.** The operator warns you when the database comes near what the members can serve (see
[The warning](#the-warning-databasesizewithinlimit)), but does not report the size itself. The API server of the workload cluster reports the size
of the database file of the member that it is connected to, as the metric `apiserver_storage_size_bytes`. The file
is at least as large as the data in use, and larger after objects were deleted:

```sh
wk get --raw /metrics | grep '^apiserver_storage_size_bytes'
```

```text
apiserver_storage_size_bytes{storage_cluster_id="etcd-0"} 708608
```

`wk` is the function of [Getting started](getting-started.md#get-the-kubeconfig). etcd itself reports both sizes of
every member. This Pod asks it with the client certificate of the `Etcd` object, in the Secret `api-client-<name>`, and
with the certificate of its authority in the Secret `ca-<name>`, of which it mounts only the certificate:

```sh
NS=kubernetesimal-test ETCD=etcd-sample   # the namespace and the name of your Etcd object
cat <<EOF | kubectl apply -f -
apiVersion: v1
kind: Pod
metadata:
  name: etcd-size
  namespace: $NS
spec:
  restartPolicy: Never
  containers:
  - name: etcdctl
    image: quay.io/coreos/etcd:v3.7.5
    command: [etcdctl, --endpoints=https://$ETCD.$NS.svc:2379, --cacert=/ca/tls.crt, --cert=/client/tls.crt,
      --key=/client/tls.key, endpoint, status, --cluster, --write-out=table]
    volumeMounts:
    - {name: ca, mountPath: /ca, readOnly: true}
    - {name: client, mountPath: /client, readOnly: true}
  volumes:
  - name: ca
    secret:
      secretName: ca-$ETCD
      items: [{key: tls.crt, path: tls.crt}]
  - name: client
    secret:
      secretName: api-client-$ETCD
EOF
kubectl -n "$NS" wait pod etcd-size --for=jsonpath='{.status.phase}'=Succeeded --timeout=3m
kubectl -n "$NS" logs etcd-size
kubectl -n "$NS" delete pod etcd-size
```

The column `IN USE` is the size that counts, and `DB SIZE` the size of the file. In this cut of the table, the
columns after `QUOTA` are left out, and the addresses are examples:

```text
│         ENDPOINT         │        ID        │ VERSION │ STORAGE VERSION │ DB SIZE │ IN USE │ PERCENTAGE NOT IN USE │ QUOTA  │
│ https://192.0.2.109:2379 │ a3c3e234f035a2cb │   3.7.5 │           3.7.0 │  1.3 MB │ 1.2 MB │                    1% │ 2.1 GB │
│ https://192.0.2.121:2379 │ ee45936132b68bd9 │   3.7.5 │           3.7.0 │  1.2 MB │ 1.2 MB │                    0% │ 2.1 GB │
│ https://192.0.2.117:2379 │ fe4528cc97cd9f62 │   3.7.5 │           3.7.0 │  1.2 MB │ 1.2 MB │                    0% │ 2.1 GB │
```

For a `Cluster` object, the `Etcd` object has the name of the cluster. The client certificate gives full access to
etcd, so delete the Pod when you are done.

**Do not defragment a member by hand** unless the database is well under 500 MB. The operator never defragments. A
defragmentation blocks the member for as long as it runs: 23 s at 500 MB of small objects, and one to three and a half
minutes at 750 to 800 MB, while most requests that reach that member fail. With 500 MB of objects of 100 kB, etcd ran
out of memory and was killed, both times it was tried.

**The API server needs memory too.** Each replica of the API server of the workload cluster used about four times the
size of the database in memory: about 2.2 GB at 500 MB, and 3.9 GB at 1 GB. Its Pods request 256 MiB and have no
limit, so the management cluster has to have that memory free on the nodes where they run.

### The warning: `DatabaseSizeWithinLimit`

The condition `DatabaseSizeWithinLimit` of an `Etcd` object says whether the database of etcd is within what its
members can serve. The operator asks every member for the size of its database in use about every three minutes, and
the condition follows a change within five minutes:

- `False` with the reason `NearLimit` when the size in use of a member reaches its **warning size**: a fifth of the
  memory of the member, at most about 6.9 GB. That is about 430 MB for the default `2Gi`, 644 MB for `3Gi`, and
  1.7 GB for `8Gi`. For the default size it is below the 500 MB above, and for every size it leaves the member
  room to grow, so that you are told while the cluster still serves. It stays `False`
  until the size in use of every member is below nine tenths of its warning size, so that it does not change with
  every compaction.
- `False` with the reason `QuotaExceeded` when etcd has raised its space alarm: the database file has reached the
  quota, and the cluster accepts only reads and deletes.
- `True` with the reason `WithinLimit` otherwise.

The message names the members and, with `NearLimit`, their warning size. While the condition is `False` with
`NearLimit`, it names every member at or above nine tenths of its warning size, also one that has not reached the
warning size itself, because each of them keeps the condition `False`. The operator also records an event of the
type `Warning` for the `Etcd` object, with the reason `DatabaseNearLimit` or `DatabaseQuotaExceeded`, when the
condition becomes `False`, when its reason changes, and when it names another member. Each member is judged by the
memory that it was created with, so during a change of the size the old members keep the warning size of the old
memory.

The condition appears once a member that the operator has set up answers, and while no member answers it keeps what
it said last. The operator changes nothing because of it: it adds or removes no member, changes no size, and never
compacts, defragments, or disarms an alarm. What to do when it is `False` is in [The database of etcd comes near its
limit](troubleshooting.md#the-database-of-etcd-comes-near-its-limit-databasesizewithinlimit).

```sh
kubectl -n "$NS" get etcd "$ETCD" -o jsonpath='{.status.conditions[?(@.type=="DatabaseSizeWithinLimit")]}'
```

### Choosing the size of the members

`spec.virtualMachine` of an `Etcd` object sets the size of the virtual machine of every member: `cpus`, the number of
virtual CPUs, and `memory`, the memory of the guest. A `Cluster` object has the same field as
`spec.etcd.virtualMachine`, which it copies to its `Etcd` object.

```yaml
spec:
  virtualMachine:
    cpus: 2
    memory: 4Gi
```

- The smallest size, and the size without the field, is one virtual CPU and `2Gi`. Fewer CPUs, less memory, and a
  memory that is not a whole number of bytes are rejected. There is no largest size. A field that you leave out of
  `spec.virtualMachine` gets its default, one CPU or `2Gi`.
- The management cluster reserves the whole memory for each virtual machine, so it needs that much memory free on a
  node for every member. Of the CPU it reserves a tenth of a CPU for each virtual CPU, as KubeVirt does by default.
- What limits the database is the memory of a member. With members of `3Gi`, 500 MB of objects of 100 kB were served
  without a failed request in the experiment of #795, where members of `2Gi` let a few requests fail. That the limit
  grows with the memory in proportion is expected but was not measured, and neither was a member with more CPUs.
- The quota of etcd follows the memory upwards. A member of more than `4Gi` gets half of its memory as its quota, and
  at most 8 GiB, so `5Gi` gets 2.5 GiB and `16Gi` or more gets 8 GiB. A member of up to `4Gi` keeps etcd's default of
  2 GiB. A member gets its quota when it is created, so a change of the size reaches the quota through the members
  that replace the old ones.

**A change of the size replaces every member**, one at a time, as a change of the version does: the operator adds a
member of the new size, waits until it is ready, and only then removes an old member. During the change, the
management cluster needs room for one more virtual machine of the new size. A smaller size is accepted as well; make
sure that the database fits.

When the management cluster has no room for the virtual machine of a new member, the operator removes no member and
adds no other, and the cluster keeps working with the members that it has. It records the event
`MemberUnschedulable` for the `Etcd` object (see [The virtual machine of an etcd member cannot be
scheduled](troubleshooting.md#the-virtual-machine-of-an-etcd-member-cannot-be-scheduled-memberunschedulable)). The
change goes on by itself once there is room. To give up on it, change `spec.virtualMachine` back: the virtual machine
that is waiting is deleted, and no member is removed.

Writing the default size out, as `cpus: 1` and `memory: 2Gi`, or the same memory another way, such as `2048Mi`,
replaces no member, and neither does removing the field when it had the default size. An upgrade of the operator from
a release without the field keeps the members as they are.

## Creating and deleting the layers

A `Cluster` object creates and deletes the three objects for you, as
[above](#one-object-for-a-whole-cluster-the-cluster-kind) says. You can also create them yourself: an `Etcd` object, a
`ControlPlane` object that names it, and a `NodePool` object that names the control plane. You can create them at the
same time. A control plane waits until its etcd cluster is ready, and a node pool creates no nodes until its control
plane is available.

Objects that you created yourself are deleted layer by layer, and no layer deletes the one below it:

- Deleting a `NodePool` object drains and removes its nodes. If the control plane is not available while the node
  pool is being deleted, the operator deletes the virtual machines without draining them.
- Deleting a `ControlPlane` object stops its components and deletes its Service and Secrets. It does not touch the
  `Etcd` object, and the objects of the workload cluster stay in etcd. A new control plane on the same `Etcd` object
  serves those objects again, but with new certificate authorities that nothing in them matches. To start from an
  empty cluster, create a new `Etcd` object.
- Deleting an `Etcd` object deletes its virtual machines, its Service, and its Secrets, and with them the data of the
  cluster. Nothing stops you from deleting an `Etcd` object that a control plane still uses.

Delete these objects with a plain `kubectl delete`, which deletes in the background. A deletion in the foreground,
with `--cascade=foreground`, is not supported: Kubernetes then deletes the Secrets and the Services of a layer at once,
while its virtual machines or Pods still run, instead of in the order of the operator.

## Read more

- The [API reference](api-reference.md) lists every field of the kinds, generated from the API. It describes the
  `main` branch; v0.1.0 has the kind `Etcd` only, and v0.2.0 has all four kinds that you create.
- [Troubleshooting](troubleshooting.md) says where to look when an object does not become ready, and what to do
  about common failures.
- The specifications say exactly what the operator does, as requirements:
  [etcd clusters](../specs/etcd/spec.md), [control planes](../specs/controlplane/spec.md),
  [node pools](../specs/nodepool/spec.md), and [clusters](../specs/cluster/spec.md), whose encryption of the data in
  etcd the operator has only in part yet, as [above](#the-control-plane-the-controlplane-kind) says. Each one also
  lists its known limitations.
- The [roadmap](../roadmap.md) says what comes next.
