# Upgrading the Kubernetes version of a cluster

This page says how to move a cluster that the operator built to the next Kubernetes minor version, such as from
`v1.36.8` to `v1.37.0`: what you change, in which order the parts of the cluster move, what restarts, what is
rejected, and how to see that the upgrade is over. It describes the operator on the `main` branch. The latest release,
[v0.2.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.2.0), rejects every change of `spec.version` of
a control plane, so this page applies from the release after it.

An upgrade of the Kubernetes version of a cluster is not an upgrade of the operator. To install a newer release of the
operator, see [Upgrade the operator](installation.md#upgrade-the-operator). The two are separate steps: an upgrade of
the operator changes the Kubernetes version of no cluster, and a Kubernetes upgrade changes nothing that only a release
of the operator changes, such as the versions of CoreDNS, of the tunnel, and of Cilium.

The [specification of upgrades](../specs/upgrade/spec.md#upgrading-the-kubernetes-version-of-a-cluster) states all
of this as requirements (UPG-060 to UPG-069), and the specifications of
[control planes](../specs/controlplane/spec.md), [node pools](../specs/nodepool/spec.md), and
[clusters](../specs/cluster/spec.md) say how each layer carries out its part.

## What is tested

The operator is tested with one upgrade: from `v1.36.8` to `v1.37.0`, with the node images that
[Tested versions](tested-versions.md) lists. The end-to-end test `TestClusterUpgrade` creates a `Cluster` from the
[sample](../../config/samples/kubernetesimal_v1alpha1_cluster.yaml), with etcd `3.7.5` and Cilium, at `v1.36.8`, with
one etcd member, two nodes, and a Deployment of four Pods with a PodDisruptionBudget that allows one to
be unavailable. It changes `spec.version` and the image of the pool to `v1.37.0` in one update, and checks the order
and everything that this page says stays up. Then it runs the smoke subset of the conformance tests, and adds a pool of
the `v1.36.8` image to the upgraded cluster, whose node joins and is replaced when its virtual machine is lost. It runs
every week in the workflow `e2e-cluster-upgrade`. The upgrade of a control plane alone, from `v1.36.8` to `v1.37.0`,
is tested on every pull request (`TestControlPlaneVersionChange`).

The API accepts any change to the next minor version, but any other pair of versions is taken as it is: nothing
checks that the operator works with it.

## Before you upgrade

1. **Check that the cluster is settled.** `Ready` of the `Cluster` object is `True`, or, without a `Cluster` object,
   `Ready` of the `Etcd` and `NodePool` objects and `Available` of the `ControlPlane` object are `True`, and the column
   `READY` of the `ControlPlane` object equals `REPLICAS`:

   ```sh
   kubectl get clusters,etcds,controlplanes,nodepools -n <namespace>
   ```

2. **Change nothing else at the same time.** Do not update the version of etcd, and do not upgrade the operator,
   until the Kubernetes upgrade is over, and the other way round. Wait until members or nodes that are being replaced
   are done. Nothing stops or orders such changes, and they are not supported together with a Kubernetes upgrade.
3. **Check that etcd supports both versions.** The etcd cluster has to run a version of etcd that both Kubernetes
   versions support. `TestClusterUpgrade` runs both `v1.36.8` and `v1.37.0` on etcd `3.7.5`.
4. **Choose a node image of the new version** for every node pool. Its kubelet and kubeadm have to be of the new
   minor version; the patch version does not have to be that of `spec.version`. This repository publishes node images
   to `ghcr.io/kkohtaka/kubernetesimal/node-image` with tags of the form `<Kubernetes version>-<build date>`; name one
   by digest, such as one that [Tested versions](tested-versions.md) lists. To read the digest of a tag:

   ```sh
   docker buildx imagetools inspect ghcr.io/kkohtaka/kubernetesimal/node-image:<tag> --format '{{.Manifest.Digest}}'
   ```

5. **Check the images of the control plane.** The nodes of the management cluster have to pull `kube-apiserver`,
   `kube-controller-manager`, and `kube-scheduler` of the new version from `registry.k8s.io`, and the nodes of the
   workload cluster `kube-proxy`. Nothing checks that a version exists.
6. **Check your workloads.** Your Pods on every node are evicted when the node is replaced. A workload with a single
   replica and no PodDisruptionBudget is unavailable while its Pod starts on another node. A PodDisruptionBudget that
   allows no eviction at all blocks the upgrade until you change it.
7. **With a network plugin that you installed** (`spec.network.plugin` `None`), check that it supports the new
   version, and upgrade it yourself. With `Cilium`, the operator keeps the Cilium of its release, which
   [Tested versions](tested-versions.md) lists with the Kubernetes versions that it was tested with.
8. **Check the management cluster.** Each pool that is replaced runs one more node than its desired number while a new
   node starts, and up to two more while an old node is drained, so the management cluster needs room for those
   virtual machines.

## Upgrade a `Cluster` object

Change `spec.version` to the new version and the image of every entry of `spec.nodePools` to a node image of that
version, in one update. For example, in the manifest of the cluster:

```yaml
spec:
  version: v1.37.0                 # was v1.36.8
  nodePools:
    - name: workers
      replicas: 2
      bootImage:
        containerDisk:
          image: ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-<build date>@sha256:<digest>
```

```sh
kubectl apply -f cluster.yaml
```

Nothing else is needed: the operator passes both changes on at once and keeps the order that the
[next section](#the-order) describes. You do not have to wait between the two changes, and the order holds whichever
the operator applies first.

If you change `spec.version` alone, the control plane is upgraded and the nodes stay as they are, at the minor version
before. Kubernetes supports that, and a pool still adds and replaces nodes from its image. Change the images later to
replace the nodes.

## Upgrade the layers alone

Without a `Cluster` object, make two changes: `spec.version` of the `ControlPlane` object, and `spec.bootImage` of
every `NodePool` object that names it.

```sh
kubectl patch controlplane <name> --type=merge -p '{"spec":{"version":"v1.37.0"}}'
kubectl patch nodepool <pool> --type=merge \
  -p '{"spec":{"bootImage":{"containerDisk":{"image":"ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-<build date>@sha256:<digest>"}}}}'
```

You do not have to keep an order, and you do not have to wait between them: in either order, at the same time, or any
time apart, the cluster ends the same way, and no node of the new minor version joins before the control plane is at
that version. A pool whose image is still of the minor version before keeps working until you change it.

The `Etcd` object does not change. An update of the version of etcd is a step of its own, described in
[Updating the version of etcd](updating-etcd.md), with the order of the two.

## The order

The parts of the cluster move in the order that the
[version skew policy](https://kubernetes.io/releases/version-skew-policy/) of Kubernetes asks for:

1. **The control plane.** First the replicas of the API server, then those of the controller manager and the
   scheduler together, then the version in the workload cluster: the image of kube-proxy and `kubernetesVersion` of
   the ConfigMap `kubeadm-config`. `status.version` of the `ControlPlane` object becomes the new version once all three
   are done.
2. **The nodes.** A new node of the new image may boot while the control plane is upgraded, but it waits without
   joining until the control plane is at the new version, and joins within two minutes after that. Then the old nodes
   are replaced one at a time: a new node joins and becomes ready, an old node is made unschedulable and drained, and
   its virtual machine is deleted. No old node is made unschedulable before the control plane is at the new version
   and a new node of its pool is ready, and each pool has at least its desired number of ready nodes throughout.

In `TestClusterUpgrade` the control plane was at `v1.37.0` 1m45s after the update, and the upgrade of two nodes was
complete after 8m24s. On a control plane of up to three replicas, the upgrade of the control plane is complete within
ten minutes once the images can be pulled. The nodes have no bound, because a drain waits as long as a
PodDisruptionBudget blocks it.

## What restarts

| What | What happens |
|---|---|
| The API server, the controller manager, and the scheduler | Replaced one replica at a time. An old replica stops only after its replacement is ready. `Available` of the `ControlPlane` and the `Cluster` object stays `True`, and the API server answers every request on a new connection. |
| The konnectivity servers | Replaced together with the replicas of the API server that they run next to, with the same version as before. |
| kube-proxy | Replaced one node at a time, with the image of the new version. |
| Every node | Replaced by a node of the new image, in a new virtual machine. A node is never upgraded in place. |
| Your Pods | Not touched while the control plane is upgraded. While the nodes are replaced, a Pod leaves an old node only by the drain, through the Eviction API, which respects PodDisruptionBudgets. Pods of DaemonSets and static Pods are not evicted, and end with their node. A Deployment with a PodDisruptionBudget whose Pods can run on the new nodes never has fewer available Pods than its budget allows. |
| etcd | Not touched: no member is replaced, removed, or added, and the `Etcd` object is not changed. |
| CoreDNS, the agents of the tunnel, and Cilium | Not touched: they keep their versions and their configuration, and none of their Pods is replaced, except by the drain of its node. |

What you can notice all the same:

- **Open connections to the API server are closed** when its replicas are replaced. A watch, `kubectl exec`,
  `kubectl logs -f`, and `kubectl port-forward` end, and you start them again.
- **Calls through the tunnel can fail** while the replicas of the API server are replaced and while an old node is
  drained and removed: logs, `exec`, webhooks, and aggregated APIs of the workload cluster. In the experiment of
  [#738](https://github.com/kkohtaka/kubernetesimal/issues/738), 3 to 8 such requests ran into a time limit of five
  seconds in an upgrade of two nodes. Any replacement of nodes does this, not only an upgrade.

## See that the upgrade is over

With a `Cluster` object, the upgrade is over when `KubernetesVersionUpToDate` and `Ready` are both `True` for the
generation of your update. `KubernetesVersionUpToDate` is about the control plane only; `Ready` covers the nodes:

```sh
kubectl wait cluster/<name> --for=condition=KubernetesVersionUpToDate --timeout=30m
kubectl wait cluster/<name> --for=condition=Ready --timeout=60m
```

With the layers alone, it is over when `VersionUpToDate` of the `ControlPlane` object is `True`, and
`BootImageUpToDate` and `Ready` of every `NodePool` object are `True`:

```sh
kubectl wait controlplane/<name> --for=condition=VersionUpToDate --timeout=30m
kubectl wait nodepool/<pool> --for=condition=BootImageUpToDate --timeout=60m
```

Every `Node` of the workload cluster then reports the new version:

```sh
kubectl --kubeconfig <workload kubeconfig> get nodes
```

While the upgrade runs, the conditions say where it is:

| What happens | What shows it | What you can do |
|---|---|---|
| The control plane is being upgraded | `VersionUpToDate` of the `ControlPlane` object is `False` with `UpdatingAPIServer`, `UpdatingControllerManagerAndScheduler`, or `UpdatingWorkloadCluster`, and `status.version` is the old version. `KubernetesVersionUpToDate` of the `Cluster` object says the same. | Wait. |
| A part of the control plane has made no progress for ten minutes, such as when an image cannot be pulled | The reason `NotProgressing`, a message that names the part and the cause, and an event with the reason `VersionChangeNotProgressing` | Remove the cause, or change `spec.version` to a version that works, or back. See [An image cannot be pulled](troubleshooting.md#an-image-cannot-be-pulled). |
| A new node has booted and waits for the control plane | `BootImageUpToDate` and `Ready` of the `NodePool` object are `False` with `WaitingForControlPlaneVersion`; `Ready` of the `Cluster` object is `False` with `NodePoolNotReady` | Wait. See [A node waits for its control plane](troubleshooting.md#a-node-waits-for-its-control-plane-waitingforcontrolplaneversion). |
| The nodes are being replaced | `BootImageUpToDate` is `False` with `Replacing` or `NewNodeNotReady` | Wait. |
| A new node fails the check of its image, such as an image of the wrong version | `BootImageUpToDate` is `False` with `ImageCheckFailed`, and the message names the versions | Change the image. See [The node image fails its check](troubleshooting.md#the-node-image-fails-its-check-imagecheckfailed). |
| A drain is blocked by a PodDisruptionBudget | `DrainBlocked` | Change what blocks the eviction. See [A drain does not finish](troubleshooting.md#a-drain-does-not-finish-drainblocked). |

An upgrade that does not go on takes nothing away that works, and the operator does not undo it. While the control
plane does not reach the new version, no node of the new version joins, no old node is removed, and the workload
cluster runs as before. While a new node does not become ready, the old nodes stay. The upgrade goes on by itself once
the cause is gone. If the operator restarts, or is upgraded, during a Kubernetes upgrade, the new operator carries it
on to its end in the same order.

## What is rejected

The API server judges a change of `spec.version` against `status.version`, the version that the control plane is at,
and rejects it in the answer to `kubectl apply` or `kubectl patch`, naming the field `spec.version`:

| Change | Answer |
|---|---|
| To a version of the next minor version, such as from `v1.36.8` to `v1.37.0` or `v1.37.4` | Accepted. |
| To another patch version of the same minor version, higher or lower | Accepted. |
| To a minor version that skips one, such as from `v1.36.8` to `v1.38.0` | Rejected: the change skips a minor version. Upgrade one minor version at a time. |
| To a lower minor version, or another major version | Rejected: the change lowers the minor version. |
| To another minor version while `status.version` is not set yet, on a new object or for up to a minute after an upgrade of the operator | Rejected: the operator has not reported the version yet. Wait for `status.version`. |

A `Cluster` object applies the same rules, against its own `status.version`, which is a copy of that of its
`ControlPlane` object and can be up to a minute behind it. A change that the copy allows and the `ControlPlane` object
rejects is accepted for the `Cluster` object and reported in `Ready` with the reason `ChildWriteRejected`; see
[A change is not applied](troubleshooting.md#a-change-is-not-applied-childwriterejected).

A node image is not judged when you change it. A node whose kubelet or kubeadm is more than one minor version behind
the control plane, or of another major version, fails its check and does not join (`ImageCheckFailed`). A node ahead of
the control plane waits for it.

## Going back

While an upgrade of the control plane is in progress, `status.version` is still the old version, so a change of
`spec.version` back to it, or to another version of either minor version, is accepted, and the operator takes the
control plane there in the same order. Kubernetes documents no downgrade, so going back is for a version that does not
start, not for one that you merely want to leave. Once the control plane is at the new version, a lower minor version
is rejected, and it cannot be taken back.

One way to break the order remains. Every replica can run the new version up to a minute before `status.version`
shows it, and longer while the operator does not run. A change back to the earlier minor version in that time is still
accepted, and the operator carries it out, although nodes of the new minor version may have joined by then. Go back
only to end an upgrade of the control plane that does not go on, such as one whose condition `VersionUpToDate` has the
reason `NotProgressing`.

To go back with the nodes, change the image of the pool back: the nodes are replaced again, one at a time.

## Read more

- [Tested versions](tested-versions.md): the versions of Kubernetes, the node images, etcd, and the add-ons that each
  release of the operator was tested with.
- [Updating the Kubernetes version](concepts.md#updating-the-kubernetes-version) in Concepts: how the control plane
  changes its version, in more detail.
- [Upgrade the operator](installation.md#upgrade-the-operator), and
  [What an upgrade of the operator does to a cluster](../upgrade-effects.md).
- The known limitations of the [specification of upgrades](../specs/upgrade/spec.md#known-limitations).
