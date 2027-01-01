# Troubleshooting

This page says where to look when a cluster, an etcd cluster, a control plane, or a node pool does not become ready, and
what to do about the failures that users meet most often. It assumes that you know the parts that
[Concepts](concepts.md) describes, and that the operator is installed as [Installing the operator](installation.md)
says.

> [!NOTE]
> The latest release, [v0.2.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.2.0), has whole clusters (`Cluster`), etcd clusters (`Etcd`), control planes
> (`ControlPlane`), and node pools (`NodePool`). The first release, [v0.1.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.1.0), had etcd clusters only. Where v0.1.0 is
> different for an etcd cluster, the page says so.

The commands on this page work on Linux and macOS. They use shell variables for the namespace and the names of your
objects. Set them to your own values first. The values below are those of the samples in
[`config/samples`](../../config/samples):

```sh
NS=kubernetesimal-test
ETCD=etcd-sample
CP=controlplane-sample
POOL=nodepool-sample
CLUSTER=cluster-sample
```

For the parts of a `Cluster` object, the `Etcd` and the `ControlPlane` object have the name of the cluster, and each
node pool is named `<cluster>-<pool>`: set `ETCD="$CLUSTER"`, `CP="$CLUSTER"`, and `POOL="$CLUSTER-workers"` for the
sample.

## Where to look

Look in this order: the conditions of the object that you created, then the objects that the operator created for
it, then the events, and last the log of the operator.

### The conditions of your objects

Every object that you create has conditions in `status.conditions`. Each condition has a `type`, a `status` (`True`
or `False`), a `reason`, which is one word that you can search for on this page, and a `message`, which says more.
This command prints them, one line each:

```sh
kubectl -n "$NS" get etcd "$ETCD" \
  -o jsonpath='{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.reason}{"\t"}{.message}{"\n"}{end}'
```

Use `cluster "$CLUSTER"`, `controlplane "$CP"`, or `nodepool "$POOL"` instead of `etcd "$ETCD"` for the other kinds.
`kubectl describe` shows the conditions too, together with the events of the object.

| Kind | Conditions | `True` when |
|---|---|---|
| `Cluster` | `Available` | The API server of the cluster answers: `Available` of its `ControlPlane` object is `True`. |
| | `Ready` | The cluster is as the `Cluster` object describes it and can run workloads. Look at it first: see [A cluster](#a-cluster-the-cluster-kind). |
| | `NameConflict` | As for `Etcd`. |
| | `EtcdVersionUpToDate` | The etcd cluster runs `spec.etcd.version`: `VersionUpToDate` of its `Etcd` object is `True` for that version. See [The version of etcd of a `Cluster` object](concepts.md#the-version-of-etcd-of-a-cluster-object). |
| | `CertificatesUpToDate` | No certificate that the operator replaces is overdue, as the conditions of its `Etcd` and its `ControlPlane` object say. See [A certificate is not replaced](#a-certificate-is-not-replaced-certificatesuptodate). |
| | `EtcdMembersHealthy` | The etcd cluster has the members that `spec.etcd.replicas` asks for, all of them ready, and `MembersHealthy` of its `Etcd` object is `True`. See [A member of etcd is missing or does not answer](#a-member-of-etcd-is-missing-or-does-not-answer-etcdmembershealthy). |
| | `EtcdDatabaseSizeWithinLimit` | `DatabaseSizeWithinLimit` of its `Etcd` object is `True`. See [The database of etcd comes near its limit](#the-database-of-etcd-comes-near-its-limit-databasesizewithinlimit). |
| `Etcd` | `Ready` | etcd answers its health check. |
| | `MembersHealthy` | Every member is in the member list of etcd and answers. |
| | `NameConflict` | An object that the operator wants to create is in the way. See [NameConflict](#an-object-is-in-the-way-nameconflict). The condition exists only once that has happened. |
| | `CertificatesUpToDate` | No certificate that the operator replaces is overdue. See [A certificate is not replaced](#a-certificate-is-not-replaced-certificatesuptodate). |
| | `DatabaseSizeWithinLimit` | The database of etcd is below the warning size of every member, and no space alarm is raised. See [The database of etcd comes near its limit](#the-database-of-etcd-comes-near-its-limit-databasesizewithinlimit). The condition exists once a member has answered. |
| `ControlPlane` | `Available` | The API server answers that it is ready. |
| | `AddonsReady` | kube-proxy runs on every node of the workload cluster, and so does Cilium with `spec.network.plugin: Cilium`, and cluster DNS answers. It exists once `Available` has been `True`. |
| | `TunnelReady` | The konnectivity agent runs on every node. It exists once `Available` has been `True`. |
| | `NameConflict` | As for `Etcd`. |
| | `EtcdClientCertificateUpToDate` | The etcd client certificate of the API server is not overdue. See [A certificate is not replaced](#a-certificate-is-not-replaced-certificatesuptodate). |
| `NodePool` | `Ready` | The pool has the number of nodes that you asked for, all of them ready, and none is being removed. |
| | `BootImageUpToDate` | Every node boots from `spec.bootImage` and is ready. |
| | `NameConflict` | As for `Etcd`. |

The API reference describes the conditions of each kind and all their reasons:
[`Cluster`](api-reference.md#clusterstatus), [`Etcd`](api-reference.md#etcdstatus),
[`ControlPlane`](api-reference.md#controlplanestatus), and [`NodePool`](api-reference.md#nodepoolstatus).

An `Etcd` object also has `status.phase`: `Creating`, `Running`, `Deleting`, or `Error`. `kubectl get` shows the
conditions `Available` and `Ready` of a `Cluster` object, the phase of an `Etcd` object, the condition `Available` of a
`ControlPlane` object, and `BootImageUpToDate` and the number of ready nodes of a `NodePool` object.

### The objects that the operator creates

When the condition of your object does not say enough, look one layer down. These objects are not part of the
interface of the operator and may change in a later release, so only read them; do not create or change them.

- **`EtcdNode`**, one for each member of an etcd cluster, named `<etcd>-...`. Its condition
  `Provisioned` says whether the operator could set up etcd in the virtual machine, and why not. Its condition `Ready`
  says whether the member is ready, and why not, also before the member has been set up.

  ```sh
  kubectl -n "$NS" get etcdnodes
  kubectl -n "$NS" describe etcdnode <member>
  ```

- **`WorkerNode`**, one for each node of a node pool, named `<pool>-...`. Its conditions say how far the node got:
  `ImageChecked` (the check of the image), `Joined` (`kubeadm join`), `Ready` (the `Node` object of the workload
  cluster), and `Draining` while the node is being removed.

  ```sh
  kubectl -n "$NS" get workernodes
  kubectl -n "$NS" describe workernode <node>
  ```

- **VirtualMachineInstances** of KubeVirt, one for each member and each node, with the same name as the `EtcdNode` or
  the `WorkerNode`. A virtual machine that does not reach the phase `Running` did not start.

  ```sh
  kubectl -n "$NS" get virtualmachineinstances
  ```

- **Pods** of the control plane, in the namespace of the `ControlPlane` object. They have the label
  `app.kubernetes.io/instance` with the name of the `ControlPlane` object, and belong to the Deployments
  `<name>-apiserver`, `<name>-controller-manager`, and `<name>-scheduler`.

  ```sh
  kubectl -n "$NS" get pods -l "app.kubernetes.io/instance=$CP"
  ```

The API reference describes the conditions of [`EtcdNode`](api-reference.md#etcdnodestatus) and
[`WorkerNode`](api-reference.md#workernodestatus) objects too.

### Events

The operator itself records events of the type `Warning` for your object: `NameConflict`, and for a `Cluster` object
also `ChildWriteRejected` (see [A change is not applied](#a-change-is-not-applied-childwriterejected)), `EtcdLost`, and
`ControlPlaneLost` (see [The etcd cluster or the control plane is
lost](#the-etcd-cluster-or-the-control-plane-is-lost-etcdlost-controlplanelost)), and for an `Etcd` object also
`MemberUnschedulable` (see [The virtual machine of an etcd member cannot be
scheduled](#the-virtual-machine-of-an-etcd-member-cannot-be-scheduled-memberunschedulable)), `DatabaseNearLimit`, and
`DatabaseQuotaExceeded` (see [The database of etcd comes near its
limit](#the-database-of-etcd-comes-near-its-limit-databasesizewithinlimit)). Most other events that help come from
Kubernetes and KubeVirt: the kubelet records that an image cannot be pulled, and KubeVirt records what happens to a
virtual machine. They are recorded for the Pods of KubeVirt, named `virt-launcher-<virtual machine>-...`, and for the
VirtualMachineInstances. List the warnings of the namespace, the newest last:

```sh
kubectl -n "$NS" get events --field-selector type=Warning --sort-by=.lastTimestamp
```

Events are kept for one hour by default, so look soon after the problem starts.

### The log of the operator

The operator logs what it does, and every error, to the standard output of its Pod. Search it for the name of your
object, or of the member or node:

```sh
kubectl -n kubernetesimal logs deployment/kubernetesimal-controller-manager -c manager --since=1h | grep "$ETCD"
```

Add `--previous` to read the log of the container before its last restart. An error that makes the operator try
again later is logged as a line with `Reconciler error`, together with the name of the object and the error. The
operator logs as text by default; [Configure the operator](installation.md#configure-the-operator) says how to log
as JSON.

### The workload cluster

Some failures are seen only inside the workload cluster, for example a node that is `NotReady`. To run `kubectl`
against it, use the administrator's kubeconfig in the Secret `<name>-kubeconfig` of the control plane. Its server is
reachable only inside the management cluster, so forward a local port to it, as
[Getting started](getting-started.md#get-the-kubeconfig) shows. The function `wk` below runs `kubectl` against the
workload cluster in bash and zsh:

```sh
kubectl -n "$NS" get secret "$CP-kubeconfig" -o jsonpath='{.data.value}' | base64 -d > "$CP.kubeconfig"
kubectl -n "$NS" port-forward "service/$CP-apiserver" 6443:6443 &
wk() { kubectl --kubeconfig "$CP.kubeconfig" --server https://127.0.0.1:6443 --tls-server-name "$CP-apiserver.$NS.svc" "$@"; }
wk get nodes
```

The kubeconfig gives full access to the workload cluster. Keep the file private, and delete it when you are done.

## A cluster: the `Cluster` kind

A `Cluster` object has no virtual machines or Pods of its own. The operator creates its parts from it, the `Etcd`
object `<cluster>`, the `ControlPlane` object `<cluster>`, and one `NodePool` object `<cluster>-<pool>` for each entry
of `spec.nodePools`, and reports their state in the conditions of the `Cluster` object. So a failure of a cluster is
nearly always a failure of one of its parts, and this page describes it in the section of that layer. The conditions
of the `Cluster` object say which part to look at.

### What `Ready` says

Look at `Ready` of the `Cluster` object first:

```sh
kubectl -n "$NS" get cluster "$CLUSTER" \
  -o jsonpath='{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.reason}{"\t"}{.message}{"\n"}{end}'
```

While it is `False`, its reason names the part that holds the cluster up, and its message names the object to look
at next and says why, in one of these forms:

```text
The Etcd object cluster-sample does not exist yet.
The ControlPlane object cluster-sample exists and is not owned by the Cluster object.
The NodePool object cluster-sample-workers is being deleted.
The ControlPlane object cluster-sample has not reported on its latest spec yet.
The condition AddonsReady of the ControlPlane object cluster-sample is False with the reason NetworkPluginNotReady.
```

The last form gives the reason of the condition of the part, and not its message: read the message on the part
itself. Search this page for that reason. When two things are wrong, `Ready` shows the first one in the order of this
table:

| Reason of `Ready` | What it means | Where to look next |
|---|---|---|
| `Deleting` | The `Cluster` object is being deleted. | [A deletion does not finish](#a-deletion-of-a-cluster-does-not-finish-deleting). |
| `EtcdLost`, `ControlPlaneLost` | The `Etcd` or the `ControlPlane` object of the cluster was deleted or taken away, and the operator does not create it again. | [The etcd cluster or the control plane is lost](#the-etcd-cluster-or-the-control-plane-is-lost-etcdlost-controlplanelost). |
| `ChildWriteRejected` | The API server of the management cluster refused what the operator wrote to a part. | [A change is not applied](#a-change-is-not-applied-childwriterejected). |
| `EtcdNotReady` | `Ready` of the `Etcd` object `<cluster>` is not `True`, or is about an older `spec`. | The conditions of the `Etcd` object and of its `EtcdNode` objects, and [An etcd member is not set up](#an-etcd-member-is-not-set-up-provisioningfailed). |
| `ControlPlaneNotAvailable` | `Available` of the `ControlPlane` object `<cluster>` is not `True`, or is about an older `spec`. `Available` of the `Cluster` object has the same reason. | The conditions of the `ControlPlane` object and its Pods. While the etcd cluster is not ready, the reason is `EtcdNotReady` instead. |
| `AddonsNotReady` | `AddonsReady` of the `ControlPlane` object is not `True`, or is about an older `spec`, and its reason is not `NoNodes`. | The message of `AddonsReady` of the `ControlPlane` object. With `spec.network.plugin: None`, see [Nodes do not become ready](#nodes-do-not-become-ready-the-network-plugin). |
| `TunnelNotReady` | `TunnelReady` of the `ControlPlane` object is not `True`, or is about an older `spec`, and its reason is not `NoNodes`. | [`kubectl logs` and `exec` fail](#kubectl-logs-and-exec-fail-tunnelready). |
| `NodePoolNotReady` | A node pool of `spec.nodePools` does not exist yet, is not owned by the `Cluster` object, or its `Ready` is not `True` or is about an older `spec`. The message is about the first such pool in the order of `spec.nodePools`. | The conditions of the `NodePool` object that the message names: [an image](#an-image-cannot-be-pulled), [`ImageCheckFailed`](#the-node-image-fails-its-check-imagecheckfailed), [`WaitingForControlPlaneVersion`](#a-node-waits-for-its-control-plane-waitingforcontrolplaneversion), [`JoinFailed`](#a-node-does-not-join-joinfailed), or [the network plugin](#nodes-do-not-become-ready-the-network-plugin). |
| `NodePoolBeingRemoved` | A pool that you removed from `spec.nodePools` is still there, while its nodes are drained and removed. The message gives the reason of its `Ready`. | With the reason `DrainBlocked`, [A drain does not finish](#a-drain-does-not-finish-drainblocked). |
| `NoNodes` | Everything else is ready, and `AddonsReady` or `TunnelReady` of the `ControlPlane` object has the reason `NoNodes`: the workload cluster has no node. | Add an entry to `spec.nodePools`, or give a pool more than zero `replicas`. |

`Ready` is `True` with the reason `ClusterReady` when none of these holds. `Available` is `True` with the reason
`ControlPlaneAvailable` while `Available` of the `ControlPlane` object is `True`, unless the `Cluster` object is being
deleted or a part is lost. It can be `True` while `Ready` is `False`, such as while nodes join.

What to keep in mind when you read the conditions:

- **They can be up to a minute old.** After you change the `Cluster` object, compare `observedGeneration` of `Ready`
  with `metadata.generation` of the object before you trust it.
- **`Ready` says no more than the parts do.** `Ready` of an `Etcd` object stays `True` while its members are
  replaced, so `Ready` of the `Cluster` object does not show that a change of `spec.etcd` has finished. Look at
  `EtcdVersionUpToDate` of the `Cluster` object for a change of `spec.etcd.version`, as
  [The version of etcd of a `Cluster` object](concepts.md#the-version-of-etcd-of-a-cluster-object) says.
- **An upgrade of the Kubernetes version shows in its own condition.** `KubernetesVersionUpToDate` of the `Cluster`
  object says where the control plane is, and `Ready` is `False` with `NodePoolNotReady` while the nodes wait for it
  or are replaced, as [Upgrading a `Cluster` object](concepts.md#upgrading-a-cluster-object) says.
- **A cluster without nodes is never `Ready`**, also when you declared no node pool on purpose. `Available` says
  whether its API server answers.
- **Change the `Cluster` object, not its parts.** A field of a part that the `Cluster` object sets, such as
  `spec.replicas` of the `Etcd` object or `spec.bootImage` of a node pool, is put back within a minute, and
  `kubectl scale` of the `Etcd` object is undone too. A `NodePool` object that you create yourself and that names the
  control plane of the cluster is not counted in `Ready`.

An object with the name of a part that the `Cluster` object did not create is a name conflict:
[NameConflict](#an-object-is-in-the-way-nameconflict) says what you see and what to do.

### The etcd cluster or the control plane is lost: `EtcdLost`, `ControlPlaneLost`

**What you see.** `Available` and `Ready` of the `Cluster` object are `False` with the reason `EtcdLost` or
`ControlPlaneLost`, and the message says how the object is lost, for example:

```text
The Etcd object cluster-sample is lost: it does not exist anymore.
```

The other forms end with `it exists and is not owned by the Cluster object` and `it is being deleted`. The operator
also records an event of the type `Warning` with the same reason for the `Cluster` object when the loss begins, with a
note such as `The Etcd object cluster-sample is lost.`:

```sh
kubectl -n "$NS" get events --field-selector reason=EtcdLost
kubectl -n "$NS" get events --field-selector reason=ControlPlaneLost
```

**Why.** The `Etcd` or the `ControlPlane` object of the cluster was deleted directly, someone removed the owner
reference to the `Cluster` object from it, or it was deleted and created again by someone other than the operator.
The operator remembers that it created them in `status.initialization` of the `Cluster` object, and from then on
treats each one that is gone, not owned, or being deleted as lost, also after it restarts.

**What the operator does, and does not do.**

- It does not create the lost object again, however long it is lost. A new `Etcd` object would hold an empty etcd
  cluster, and a new `ControlPlane` object would have new certificate authorities that no node and no kubeconfig
  matches: neither would be the same cluster.
- It neither deletes nor changes the other parts because of the loss, and keeps them as the `Cluster` object says.
  What they do then is what their layers do: while the etcd cluster is lost, the replicas of the control plane keep
  running, and its API server does not answer; while the control plane is lost, the nodes keep running without an API
  server.
- The reason stays as long as the `Cluster` object exists.

**What to do.** A lost etcd cluster or control plane cannot be brought back. Delete the `Cluster` object and create it
again: the operator then creates a new cluster, with empty data and new certificate authorities, and the old
administrator's kubeconfig no longer works. The deletion completes also while a part is lost, and also when a part
was never ready. The objects of the old workload cluster are gone with it.

An `Etcd` or a `ControlPlane` object that you create under the name of the lost one does not end the loss. The
`Cluster` object does not take it over, so the reason stays, and `NameConflict` names the object as well. The
operator does not stop the remaining parts from using it either: while the control plane is lost, a `ControlPlane`
object that names the `Etcd` object of the cluster gets an API server on its data, and while the etcd cluster is lost,
the control plane of the cluster uses an `Etcd` object that someone creates under its name.

Do not remove `status.initialization` from a `Cluster` object, and do not restore a `Cluster` object from a backup
without its status while one of its parts is missing. Without that record, the operator takes a missing `Etcd` or
`ControlPlane` object for one that it never created, and creates it: an empty etcd cluster, or a control plane with new
authorities. `kubectl apply`, `kubectl replace`, and `kubectl edit` keep the status.

A node pool that you delete directly is not lost: the operator creates it again within a minute after it is gone,
with new nodes, and `Ready` is `False` with the reason `NodePoolNotReady` meanwhile.

### A deletion of a cluster does not finish: `Deleting`

**What you see.** The `Cluster` object stays after `kubectl delete`. `Available` is `False` with the reason
`Deleting`, and `Ready` is `False` with the reason `Deleting` and a message that names every part that is left, for
example:

```text
The Cluster object is being deleted, and these children are left: Etcd cluster-sample, NodePool cluster-sample-workers.
```

**Why.** The operator requests the deletion of all parts at once, the control plane no later than the node pools,
and removes the `Cluster` object only once all of its parts are gone. Each part is deleted as its layer deletes
it: an `Etcd` or a `NodePool` object is gone only after its virtual machines are gone, and a `ControlPlane` object
after its Pods, its Service, and its Secrets. The nodes are not drained, and a drain that had begun, such as for a pool
that you removed before, is given up: a PodDisruptionBudget does not hold the deletion up. Neither does a lost part
or a name conflict. What does hold it up:

- The API server of the management cluster refuses the deletion of a part, for example because of a policy or an
  admission webhook. Only an event of the type `Warning` with the reason `ChildWriteRejected` says so, with the answer
  of the API server; `Ready` keeps the reason `Deleting`. Events are kept for a limited time, so look soon:

  ```sh
  kubectl -n "$NS" get events --field-selector reason=ChildWriteRejected
  ```

- A part does not finish its own deletion. Its condition and the objects below it say why, for example a
  VirtualMachineInstance that KubeVirt does not remove.
- The operator does not run.

**What to do.**

1. Read the message of `Ready`, and look at each part that it names: `kubectl -n "$NS" describe <kind> <name>`, and
   the VirtualMachineInstances and Pods of that part, as [Where to look](#the-objects-that-the-operator-creates) says.
2. If the deletion of a part is refused, change the policy, the webhook, or the quota that refuses it. The operator
   tries again by itself.
3. Check that the operator runs, and read its log for the name of the cluster.

Delete a `Cluster` object with a plain `kubectl delete`. A deletion in the foreground (`--cascade=foreground`) is not
supported: Kubernetes then deletes what the parts own at once, without waiting for the order of the operator. Objects
with the name of a part that the `Cluster` object does not own, and `NodePool` objects that you created yourself for
the cluster, are not deleted with it, and the deletion does not wait for them. Such a `NodePool` object keeps its nodes
until you delete it.

## Common failures

Each section says what you see, why it happens, and what to do. The examples of messages are written the way the
operator writes them, with the names of the samples. Your names and addresses differ.

### An image cannot be pulled

Images are pulled in four places, and each shows the failure in another condition.

**The boot image of an etcd member.** When the containerDisk of `spec.bootImage` of an `Etcd` object cannot be
pulled, the virtual machine of the member does not start. You see:

- the `Etcd` object stays in the phase `Creating`, with `Ready` `False` and the reason `HealthCheckFailed`. Its
  status does not say why;
- the `EtcdNode` of the member has `Provisioned` `False`, with the reason `ProvisioningFailed` and the message
  `waiting for a VirtualMachineInstance become running`;
- the VirtualMachineInstance of the member is not `Running`, and the events of its `virt-launcher` Pod have the
  reason `Failed` or `BackOff`, with `ErrImagePull` or `ImagePullBackOff`.

v0.1.0 boots etcd members only from a PersistentVolumeClaim, so this does not happen with it.

**The boot image of a node.** When the containerDisk of `spec.bootImage` of a `NodePool` object cannot be pulled, the
virtual machine of the node does not start. You see:

- `Ready` of the `NodePool` object `False` with the reason `NodeNotReady`, for example
  `1 nodes are not ready: nodepool-sample-6b7c9d8f5-x2k4q`;
- `BootImageUpToDate` `False` with the reason `NewNodeNotReady`, for example
  `the node nodepool-sample-6b7c9d8f5-x2k4q boots from spec.bootImage and is not ready`;
- the `WorkerNode` has `Ready` `False` with the message `the image of the node has not been checked yet`;
- the same events as for an etcd member.

During a replacement, no old node is removed while the new one is not ready, so the node pool keeps running on its old
nodes.

**The images of the control plane.** The Pods of the control plane pull `kube-apiserver`, `kube-controller-manager`,
and `kube-scheduler` from `registry.k8s.io`, with the tag of `spec.version`. When they cannot, `Available` of the
`ControlPlane` object stays `False` with the reason `APIServerNotReady`, and a message that says that the request for
`/readyz` failed, `status.readyReplicas` stays `0`, and the Pods of the control plane wait with `ErrImagePull` or
`ImagePullBackOff`.
During a change of `spec.version`, `Available` stays `True` instead: the replicas of the old version keep serving, and
`VersionUpToDate` has the reason `NotProgressing` after ten minutes, with a message that names the component and how
many of its replicas run the new version.

**The images of the add-ons.** The nodes of the workload cluster pull the images of kube-proxy, CoreDNS, and the
konnectivity agent, and with `spec.network.plugin: Cilium` those of Cilium from `quay.io`. When they cannot,
`AddonsReady` or `TunnelReady` of the `ControlPlane` object is `False`, and the message names the nodes and the reason
of the container, for example, with the reason `KubeProxyNotReady`:

```text
1 of 2 nodes have no ready Pod of the DaemonSet kube-proxy: nodepool-sample-6b7c9d8f5-x2k4q: the container kube-proxy waits with the reason ImagePullBackOff
```

**Why.** The name of the image is wrong, the image does not exist for that digest or tag, the nodes cannot reach the
registry, or the registry needs credentials. A containerDisk is pulled with the credentials that the nodes of the
management cluster have; you cannot set a pull Secret.

**What to do.**

1. Read the events to see which image fails, and why.
2. Check that the image can be pulled from a node of the management cluster, or of the workload cluster for the
   add-ons.
3. Fix the cause. When it was the network or the registry, the image is pulled again by itself, and the virtual
   machine or the Pod starts without any change to your object. When the image name itself is wrong:
   - for an `Etcd` or a `NodePool` object, set `spec.bootImage` ([`Etcd`](api-reference.md#etcdspecbootimage),
     [`NodePool`](api-reference.md#nodepoolspecbootimage)) to a correct image. The operator then replaces the
     members or the nodes that boot from the wrong one;
   - for a `ControlPlane` object, change [`spec.version`](api-reference.md#controlplanespec) to a version that
     exists. While a change of the version is held because a new replica does not start, the condition
     `VersionUpToDate` has the reason `NotProgressing`, and the replicas of the old version keep serving. A change
     back to `status.version`, the version that the control plane is at, is always accepted then. A new control
     plane, which has no `status.version` yet, accepts only another patch version: if no patch version of its minor
     version exists, delete the object and create it again with a version that exists.

### An etcd member is not set up: `ProvisioningFailed`

**What you see.** The `Etcd` object stays in the phase `Creating`, or `Ready` or `MembersHealthy` is `False`. The
`EtcdNode` of a member stays in the phase `Creating`, with `Provisioned` `False` and the reason `ProvisioningFailed`.
The message says what failed. When the set-up script failed in the virtual machine, the message ends with what the
script printed last, for example when the virtual machine could not resolve the name of GitHub:

```text
unable to complete a command: Process exited with status 28: curl: (28) Resolving timed out after 10000 milliseconds
```

Until a member has been set up once, the condition `Ready` of its `EtcdNode` is `False` with the reason
`HealthCheckFailed` and the message `the etcd member has not been set up yet`. It says only that the set-up has not
succeeded; `Provisioned` is the condition that says why.

**Why.** The operator sets up etcd in each virtual machine over SSH. Common causes:

- The virtual machine cannot download etcd from `github.com`: no access to the internet, a name that does not
  resolve, or a proxy. The download is needed unless the boot image already contains etcd of the version of
  `spec.version`.
- The boot image lacks a tool that the set-up needs, such as `curl`, `tar`, or `sha256sum`. See
  [the requirements on an image](../specs/etcd/spec.md#requirements-on-an-image).
- The SSH server of the virtual machine does not answer yet, or does not accept the operator's user. The message then
  begins with `waiting for an SSH port of an etcd member prepared`. v0.1.0 logs in as the user `fedora`, so with
  v0.1.0 an image without that user fails here, see [v0.1.0 and boot images](installation.md#v010-and-boot-images).

**What to do.**

1. Fix the cause, for example the access of the virtual machines to the internet, or use a boot image that
   contains etcd.
2. Wait for the operator to try again. It does so by itself, at most five minutes after the attempt that failed
   ended, for as long as the member exists. It waits longer after each failure in a row, within seconds at first and
   five minutes once the set-up has failed for a while. One attempt can take up to ten minutes before it fails, for
   example while a download hangs. v0.1.0 waits up to about 17 minutes between two attempts.
   The message of `Provisioned` often stays the same from one failed attempt to the next, so it does not show whether
   a new attempt was made. The log of the operator does: each attempt that fails adds a line `Reconciler error` with
   the name of the `EtcdNode`.
3. To have the operator try again at once, restart it. A restart replaces and removes no member, and every member
   that is not set up yet is tried again right after the operator starts:

   ```sh
   kubectl -n kubernetesimal rollout restart deployment kubernetesimal-controller-manager
   kubectl -n kubernetesimal rollout status deployment kubernetesimal-controller-manager --timeout=5m
   ```

### The node image fails its check: `ImageCheckFailed`

**What you see.** `BootImageUpToDate` of the `NodePool` object is `False` with the reason `ImageCheckFailed`. The
message names the node and each check that failed, for example:

```text
the node nodepool-sample-6b7c9d8f5-x2k4q failed the check of its image: the image failed the check: kubelet: kubelet --version reports Kubernetes v1.35.2, and the control plane at v1.37.0 accepts v1.37 and v1.36; kubeadm: kubeadm version reports v1.35.2, and the control plane at v1.37.0 accepts v1.37 and v1.36
```

`Ready` of the `NodePool` object is `False` with the reason `NodeNotReady`. The `WorkerNode` has `ImageChecked`
`False` with the reason `ImageCheckFailed`, and `Ready` `False` with the message
`the node failed the check of its image`.

**Why.** Before a node joins, the operator checks in its virtual machine that `/sys/fs/cgroup` is cgroup v2, that
containerd answers on `/run/containerd/containerd.sock`, and that `kubelet --version` and `kubeadm version` each
report a version of the form `vMAJOR.MINOR.PATCH` of the minor version that the control plane is at
(`status.version` of the `ControlPlane` object) or of the minor version before it. The patch version is not compared.
The checks are named `cgroup`, `containerd`, `kubelet`, and `kubeadm` in the message. The most common cause is an image
for a Kubernetes version that is two or more minor versions behind the control plane. An image of a later minor
version does not fail: see [A node waits for its control plane](#a-node-waits-for-its-control-plane-waitingforcontrolplaneversion).

A node that fails the check does not join, and is kept so that you can look into its virtual machine. The operator
creates no other node from the same image, and during a replacement it removes no old node. A node that has failed
stays failed when the version of the control plane changes afterwards.

**What to do.** Set [`spec.bootImage`](api-reference.md#nodepoolspecbootimage) of the `NodePool` object to an image
that meets [the contract of a node image](../specs/nodepool/spec.md#the-contract-of-a-node-image) for the version of
the control plane, such as an image of `ghcr.io/kkohtaka/kubernetesimal/node-image` whose tag begins with that version.
The operator then removes the node that failed and creates new ones. The check is not run again on a node that has
failed it, so changing something inside its virtual machine does not help.

### A node waits for its control plane: `WaitingForControlPlaneVersion`

**What you see.** `Ready` and `BootImageUpToDate` of the `NodePool` object are `False` with the reason
`WaitingForControlPlaneVersion`. The message names the node, the versions that its kubelet and kubeadm report, and
the version that the control plane is at, for example:

```text
the node nodepool-sample-6b7c9d8f5-x2k4q waits for the control plane: the kubelet reports v1.38.0 and kubeadm reports v1.38.0, and the control plane is at v1.37.0
```

The `WorkerNode` has `ImageChecked` `False` with the reason `WaitingForControlPlaneVersion`.

**Why.** The kubelet or kubeadm of the image is of a later minor version than `status.version` of the `ControlPlane`
object, which Kubernetes does not allow, or the control plane has not reported a version yet. This is expected while
you upgrade a cluster and have changed `spec.bootImage` before the control plane has reached the new version. During
a replacement, the old nodes keep running and stay ready while the new node waits.

**What to do.** Nothing, if the control plane is moving to the version of the image: within two minutes after
`status.version` of the `ControlPlane` object shows a version that accepts the node, the operator checks the node
again and joins it. Otherwise, change the version of the control plane, or set `spec.bootImage` back to an image of
the version that the control plane is at. A node that waits keeps its virtual machine, which uses memory of the
management cluster, until one of the two happens.

### A node does not join: `JoinFailed`

**What you see.** `Ready` of the `NodePool` object is `False` with the reason `JoinFailed`. The message names the node
and the last line that `kubeadm join` printed on its standard error, for example:

```text
the last attempt to join the node nodepool-sample-6b7c9d8f5-x2k4q failed: kubeadm join failed: error execution phase preflight: couldn't validate the identity of the API Server: ...
```

When `kubeadm join` succeeded but the `Node` object did not appear in the workload cluster, the message ends with
`kubeadm join succeeded, and the Node object did not appear within 5m0s`. The `WorkerNode` has `Joined` `False` with
the reason `JoinFailed` and the same last line.

**Why.** The node joins the workload cluster through the Service `<name>-apiserver` of the control plane, with a
bootstrap token that the operator creates for it. Common causes:

- The node cannot resolve or reach the Service of the API server. The nodes resolve the names of Services of the
  management cluster with their own name servers.
- The control plane had just become available, and the objects that a join needs were not written into the workload
  cluster yet. The next attempt then succeeds.
- The kubelet in the virtual machine does not start, so the `Node` object does not appear.

**What to do.** The operator tries again by itself, 30 seconds after the first failure and then with a delay that
doubles up to 5 minutes, for as long as the node exists. It does not remove a node because its join failed. If the
same message comes back:

1. Check that the `ControlPlane` object is `Available`, and that a Pod of the management cluster can reach the
   Service `<name>-apiserver` on port 6443.
2. Read the whole output of `kubeadm join` and the log of the kubelet inside the virtual machine of the node. The
   operator logs in as the user `kubernetesimal`, with the private key in the Secret `<pool>-ssh-keypair`. The virtual
   machine is on the Pod network of the management cluster.

### Nodes do not become ready: the network plugin

**What you see.** The nodes join, but they do not become ready:

- `Ready` of the `NodePool` object is `False` with the reason `NodeNotReady`, for example
  `2 nodes are not ready: nodepool-sample-6b7c9d8f5-x2k4q, nodepool-sample-6b7c9d8f5-z7m2p`, and the `WorkerNode`
  objects have `Ready` `False` with the message `the Node is not ready`;
- in the workload cluster, `wk get nodes` shows the nodes as `NotReady`, and the condition `Ready` of a node names
  `NetworkPluginNotReady`;
- with `spec.network.plugin: Cilium`, `AddonsReady` of the `ControlPlane` object is `False` with the reason
  `NetworkPluginNotReady`, and its message names the nodes without a ready Pod of the DaemonSet `cilium`, or says
  that no Pod of the Deployment `cilium-operator` is ready, and why, for example:

  ```text
  1 of 2 nodes have no ready Pod of the DaemonSet cilium: nodepool-sample-6b7c9d8f5-x2k4q: the container cilium-agent waits with the reason ImagePullBackOff
  ```

- with `spec.network.plugin: None`, `AddonsReady` is `False` with the reason `ClusterDNSNotReady`, and its message
  ends with `No node is ready, so a network plugin may be missing`;
- for a `Cluster` object, `Ready` is `False` with the reason `AddonsNotReady`, or `NodePoolNotReady` when a node
  pool is the first part that is not ready, and its message names the condition of the part and its reason. With
  `spec.network.plugin: None` of the `Cluster` object, the message also says that a plugin is missing, until one runs
  on the nodes, for example:

  ```text
  The condition AddonsReady of the ControlPlane object cluster-sample is False with the reason ClusterDNSNotReady. The spec.network.plugin of the Cluster object is None, so the nodes become ready only once a network plugin is installed in the workload cluster.
  ```

When you change `spec.bootImage`, the replacement stops at the first new node, because it waits for that node to be
ready.

**Why.** With `Cilium`, the agent of Cilium does not run or is not ready on the node. The usual causes are an image
that the nodes cannot pull from `quay.io`, a node without the memory or the disk that Cilium needs, and a network
between the nodes that does not carry the tunnel of Cilium, UDP port 8472, or its health checks, TCP port 4240 and
ICMP. The Cilium operator has one replica: while it does not run, a new node gets no network. With `None`, no network
plugin runs, because the operator installs none: you install it. This holds for a `Cluster` object with `None` too;
with `Cilium`, the operator installs Cilium for a `Cluster` object as for a `ControlPlane` object.

**What to do.** With `Cilium`, look at the Pods of Cilium and their events:

```sh
wk -n kube-system get pods -l k8s-app=cilium -o wide
wk -n kube-system get pods -l io.cilium/app=operator -o wide
wk -n kube-system describe pods -l k8s-app=cilium
```

When an image cannot be pulled, see [An image cannot be pulled](#an-image-cannot-be-pulled). Do not change the
objects of Cilium: the operator writes them again within a minute.

With `None`, install a network plugin in the workload cluster with the administrator's kubeconfig. It has to give
each Pod an address from the range of its node (`spec.podCIDR` of the `Node`, a /24 of `spec.network.podCIDR`), and
connect Pods across nodes over a network that routes only the addresses of the nodes, for example with a VXLAN
tunnel. No plugin of your own is tested. The nodes become ready once it runs on them, and the conditions follow within
a minute, those of a `Cluster` object too. `spec.network.plugin` cannot be changed, of a `ControlPlane` object or of a
`Cluster` object: to get Cilium instead, create the cluster again.

### A drain does not finish: `DrainBlocked`

**What you see.** A node that is being removed stays. `Ready` of the `NodePool` object, and `BootImageUpToDate`
during a replacement, are `False` with the reason `DrainBlocked`. The message names the node, the Pods whose eviction
was refused, and what the API server of the workload cluster answered, for example:

```text
the drain of the node nodepool-sample-6b7c9d8f5-x2k4q is blocked: the eviction of the Pods default/web-5d8f7c9b4-q8w2n on the node nodepool-sample-6b7c9d8f5-x2k4q was refused: Cannot evict pod as it would violate the pod's disruption budget.
```

The `WorkerNode` has `Draining` `True` with the reason `DrainBlocked`. When you removed the pool from
`spec.nodePools` of a `Cluster` object, `Ready` of the `Cluster` object is `False` with the reason
`NodePoolBeingRemoved`, and its message ends with `its condition Ready is False with the reason DrainBlocked`.

**Why.** Before the operator removes a node, it marks the node unschedulable and evicts its Pods. It respects
PodDisruptionBudgets, and an eviction that a PodDisruptionBudget does not allow is refused. The operator tries again,
and there is no time limit. A replacement, a scale-down, and the deletion of the `NodePool` object all wait for it.

**What to do.** Find the PodDisruptionBudget that protects the Pods, and make room for the eviction:

```sh
wk get poddisruptionbudgets --all-namespaces
```

For example, add replicas to the application so that one Pod can go, or change or delete the PodDisruptionBudget for
the time of the change. A PodDisruptionBudget whose `ALLOWED DISRUPTIONS` stays `0` blocks the drain for good. The
operator goes on by itself once the eviction is allowed.

### A certificate is not replaced: `CertificatesUpToDate`

**What you see.** A `Cluster` object has the condition `CertificatesUpToDate` `False`, with the reason
`EtcdCertificatesOverdue` or `ControlPlaneCertificateOverdue`, and its message names the child to read. That child has
the condition: an `Etcd` object has `CertificatesUpToDate` `False`, with the reason `MemberCertificatesOverdue` or
`ClientCertificateOverdue`, or a `ControlPlane` object has `EtcdClientCertificateUpToDate` `False`, with the reason
`CertificateOverdue`. The message of the child names the certificates and when the first of them expires, for
example:

```text
the certificates of the member etcd-sample-7c9f4-abcde have not been replaced: the first of them expires at 2027-12-29T09:00:00Z; the operator keeps trying, and its log has the cause
```

The operator also records an event of the type `Warning` with the reason `CertificatesOverdue` for the `Etcd` object,
or `CertificateOverdue` for the `ControlPlane` object, when the condition becomes `False`, and none for the `Cluster`
object. `Ready`, `MembersHealthy`, and `Available` stay as they are: the cluster works until the certificate expires.
`CertificatesUpToDate` of a `Cluster` object is also `False` with the reason `NotReported` for a short while after
the cluster is created, before its children have reported, and with `Deleting`, `EtcdLost`, or `ControlPlaneLost`
as `Ready` is. These are not about a certificate: look at the reason before you raise an alarm.

**Why.** The operator replaces the certificates of an etcd cluster, of its members, and the etcd client certificate of
the API server once less than a third of their validity is left (the flag `--etcd-certificate-validity`, 365 days by
default). A replacement takes a minute. The condition becomes `False` when a certificate is still in use an hour after
that, or a twelfth of the validity when that is less: with the default validity, about 121 days before it expires.
The replacement of the certificates of a member goes over SSH into its virtual machine, so an SSH server that does not
answer or a command that fails keeps them from being replaced. A Secret that the API server does not let the operator
update keeps the client certificates from being replaced.

**What to do.**

- Read the log of the operator for the cause. Search for the name in the message.
- For a member, check that its virtual machine runs and that its SSH server answers. The operator keeps trying, and
  the condition becomes `True` within five minutes after the certificates are installed.
- If the member cannot be repaired, replace it: a change of the `Etcd` object that replaces its members, such as a new
  `spec.version`, gives the new members new certificates.
- For a control plane, check that its `Etcd` object exists and is ready, and that nothing rejects the update of the
  Secret `<name>-apiserver-etcd-client`.

`status.certificatesExpirationTime` of an `Etcd` object, and `status.etcdClientCertificateExpirationTime` of a
`ControlPlane` object, say when the first certificate that the operator replaces expires.
`status.certificatesExpirationTime` of a `Cluster` object is the earlier of the two. They stay true while the operator
does not run, when the conditions are no longer kept up to date, so a monitoring system can compare them with the
clock. `CertificatesUpToDate` of a `Cluster` object counts only the certificates of the etcd layer: the authorities
and the other certificates of the control plane are valid for ten years, and nothing reports them.

### A member of etcd is missing or does not answer: `EtcdMembersHealthy`

**What you see.** A `Cluster` object has the condition `EtcdMembersHealthy` `False`, while `Ready` and `Available`
can be `True`: an etcd cluster of three members serves while two of them answer, and it does not survive the loss of
another one. The reason says what is wrong:

| Reason | What it means |
|---|---|
| `MemberMissing` | A member that the operator runs is not in the member list of etcd, such as one whose virtual machine does not start. |
| `MemberNotAnswering` | A member in the member list does not answer. |
| `MemberUnexpected` | The member list has a member that the operator does not run. |
| `MemberListUnavailable` | etcd did not give its member list, as while no member answers. `Ready` is `False` then too. |
| `TooFewMembers` | Fewer members are ready than `spec.etcd.replicas` asks for, as while the members of a new cluster still start. |

The first four are the reason of the condition `MembersHealthy` of the `Etcd` object `<cluster>`, and its message
names the member. With `TooFewMembers`, compare `status.readyReplicas` of the `Etcd` object with
`spec.etcd.replicas`. The condition is also `False` with `NotReported` for a short while after the cluster is
created, and with `Deleting` or `EtcdLost` as `Ready` is. The operator records no event for the `Cluster` object when
the condition changes.

**Why.** The condition is also `False`, with `MemberMissing`, `MemberUnexpected`, or `MemberNotAnswering`, for the
minutes in which a member is added, replaced, or removed: after a change of `spec.etcd.replicas`,
`spec.etcd.version`, `spec.etcd.bootImage`, or `spec.etcd.dataDisk`, a new member is not in the member list until
it has joined. A replacement that goes well turns the condition `True` again after each
member; a member that never comes leaves it `False`. So an alert on the condition needs to wait longer than a member
takes to join, and `lastTransitionTime` says how long it has been `False`.

**What to do.**

- Read `MembersHealthy` of the `Etcd` object, whose message names the member, and then `Ready` of the `EtcdNode`
  object of that member, which says why it is not ready. See also
  [An etcd member is not set up](#an-etcd-member-is-not-set-up-provisioningfailed).
- A virtual machine that does not fit in the management cluster is reported: see
  [The virtual machine of an etcd member cannot be
  scheduled](#the-virtual-machine-of-an-etcd-member-cannot-be-scheduled-memberunschedulable).
- `True` means that every member that was asked for is there and answers, not that the cluster survives the loss of a
  member: a cluster of one member does not.

### The virtual machine of an etcd member cannot be scheduled: `MemberUnschedulable`

**What you see.** The `Etcd` object has an event of the type `Warning` with the reason `MemberUnschedulable`, which
names the member, for example:

```text
The virtual machine of the etcd member etcd-sample-7c9f4-abcde cannot be scheduled, as when the management cluster has no room for a virtual machine of the size of the members. No member is removed meanwhile. The change goes on once the virtual machine can be scheduled or the specification is changed.
```

The condition `Ready` of the `EtcdNode` object of that member is `False`, with the reason `HealthCheckFailed` and the
message `the virtual machine of the etcd member cannot be scheduled`. `MembersHealthy` of the `Etcd` object, and
`EtcdMembersHealthy` of a `Cluster` object, are `False` with `MemberMissing`. The operator records the event within a
minute after the virtual machine is found not to fit, and again every 30 minutes for as long as it does not fit, so
the event is there whenever you look, although events are kept for one hour.

**Why.** The scheduler of the management cluster cannot place the Pod of the virtual machine,
`virt-launcher-<member>-...`, usually for lack of memory or CPU on its nodes. KubeVirt copies the condition
`PodScheduled` `False` with the reason `Unschedulable` from that Pod onto the VirtualMachineInstance, and the operator
reads it there. A virtual machine that merely has not started yet is not reported.

This happens to a new member: in a new cluster, after `spec.replicas` was raised, or in a change that replaces the
members, such as a new `spec.version`, `spec.bootImage`, or `spec.virtualMachine` (for a `Cluster` object, the same
fields under `spec.etcd`). The operator removes no member while it waits, and adds no
further one, so the cluster keeps the members that are ready, and its quorum.

**What to do.**

- Find out why the Pod does not fit: `kubectl -n "$NS" describe pod virt-launcher-<member>-...` gives the text of the
  scheduler, such as `Insufficient memory`.
- Make room in the management cluster, by adding a node or removing other workloads. The virtual machine starts, and
  the change goes on by itself; nothing needs to change in the `Etcd` object.
- Or change the specification back. The operator deletes the virtual machine that does not fit, and keeps every
  member that was ready.

### The database of etcd comes near its limit: `DatabaseSizeWithinLimit`

**What you see.** The `Etcd` object has the condition `DatabaseSizeWithinLimit` `False`, and an event of the type
`Warning` that names the same members:

| Reason of the condition | Reason of the event | What it means |
|---|---|---|
| `NearLimit` | `DatabaseNearLimit` | The database size in use of a member has reached its warning size, a fifth of its memory. While the condition stays `False`, the message names every member at or above nine tenths of its warning size. |
| `QuotaExceeded` | `DatabaseQuotaExceeded` | etcd has raised its space alarm (`NOSPACE`): the database file of a member has reached its quota. The cluster accepts only reads and deletes until the alarm is disarmed, so the workload cluster cannot create or change objects. |

For example:

```text
the database of the members etcd-sample-7c9f4-abcde, etcd-sample-7c9f4-fghij, and etcd-sample-7c9f4-klmno is near the warning size of 429496729 bytes in use: at or above it, or at or above nine tenths of it while the condition is False; the cluster may stop answering when the database grows further; spec.virtualMachine.memory gives the members more memory
```

`Ready`, `MembersHealthy`, and the phase stay as they are: with `NearLimit`, the cluster still serves. The condition
becomes `True` again within five minutes after the size in use of every member is below nine tenths of its warning
size and no alarm is raised.

A `Cluster` object shows the same in its condition `EtcdDatabaseSizeWithinLimit`, up to a minute later: `False` with
the reason `NearLimit` or `QuotaExceeded` of its `Etcd` object, whose message names the members, and `True` with
`WithinLimit`. Its `Ready` and `Available` stay as they are, and the operator records no event for the `Cluster`
object. The condition is also `False` with `NotReported` until the first member of a new cluster has answered, and
with `Deleting` or `EtcdLost` as `Ready` is, so an alert on it has to look at the reason.

**Why.** The workload cluster stores more than members of this memory serve well: see [How much data an etcd cluster
holds](concepts.md#how-much-data-an-etcd-cluster-holds). The space alarm comes when the database file reaches the
quota of etcd, 2 GiB for a member of up to `4Gi`, as after many writes without a defragmentation, or after a change to
a smaller size that lowered the quota.

**What to do with `NearLimit`.**

- Find what takes the space in the workload cluster, such as many or large ConfigMaps, Secrets, or custom
  resources, and delete what is not needed. The API server compacts every five minutes, and the size in use falls
  then.
- Or give the members more memory with `spec.virtualMachine.memory` (`spec.etcd.virtualMachine.memory` of a
  `Cluster` object). That replaces every member, one at a time, and needs room for one more virtual machine of the
  new size: see [Choosing the size of the members](concepts.md#choosing-the-size-of-the-members).

**What to do with `QuotaExceeded`.** The way out of the space alarm is the one that etcd describes in its
[maintenance guide](https://etcd.io/docs/v3.7/op-guide/maintenance/): free space, defragment, and disarm.
Run each `etcdctl` command with the Pod of [How much data an etcd cluster
holds](concepts.md#how-much-data-an-etcd-cluster-holds), with its arguments in place of
`endpoint, status, --cluster, --write-out=table`.

1. Delete objects in the workload cluster that are not needed. Deletes are accepted while the alarm is raised. Wait
   five minutes for the API server to compact.
2. Defragment the members with `defrag, --cluster`, which takes one after the other, and check with `endpoint, status,
   --cluster, --write-out=table` that `DB SIZE` has fallen below the quota. A defragmentation blocks the member while
   it runs and needs memory: do it only once the size in use is well below the warning size.
3. Disarm the alarm with `alarm, disarm`, and check with `alarm, list` that no alarm is left.

The condition says `NearLimit` or `WithinLimit` within five minutes afterwards. For a management cluster whose own
etcd is the `Etcd` object, nothing can be written to its API server while the alarm is raised, so keep a copy of the
Secrets `ca-<name>` and `api-client-<name>` beforehand to run `etcdctl` from elsewhere.

### An object is in the way: `NameConflict`

**What you see.** A `Cluster`, `Etcd`, `ControlPlane`, or `NodePool` object has the condition `NameConflict` `True`,
with the reason `ObjectNotOwned`. The message names the kind and the name of the object in the way, for example:

```text
the Secret kubernetesimal-test/controlplane-sample-kubeconfig exists and is not owned by the operator
```

The operator also records an event of the type `Warning` with the reason `NameConflict` for your object. To list such
events in a namespace:

```sh
kubectl -n "$NS" get events --field-selector reason=NameConflict
```

The `EtcdNode` and `WorkerNode` objects have the same condition when the object in the way belongs to one member or
one node. For a `Cluster` object, the object in the way is an `Etcd`, a `ControlPlane`, or a `NodePool` object with the
name of one of its parts, for example `the Etcd kubernetesimal-test/cluster-sample exists and is not owned by the
operator`. The condition names the first one, in the order `Etcd`, `ControlPlane`, and then the pools of
`spec.nodePools`.

**Why.** The operator creates Secrets, Services, virtual machines, and other objects under names that it derives from
the name of your object, such as the Secret `<name>-kubeconfig` of a control plane or the Secret `ssh-keypair-<name>`
of an etcd cluster. When an object with such a name already exists and the operator does not own it, the operator
leaves it as it is, does not use it, and does not go on past it. For a `Cluster` object, it creates no part in its
place, and no part that would name it: while the `Etcd` object is in the way, no `ControlPlane` and no `NodePool`
object, and while the `ControlPlane` object is in the way, no `NodePool` object. A `NodePool` object in the way holds
up only its own pool. Such an object may have been created by hand, by another tool, or be left over from an earlier
object of the same name.

**What to do.**

- If you do not need the object in the way, delete it. Within a minute, the operator creates its own object in its
  place and goes on, and the condition becomes `False` with the reason `NoConflict`. For a `Cluster` object, it does
  not create an `Etcd` or a `ControlPlane` object that is lost, see
  [The etcd cluster or the control plane is lost](#the-etcd-cluster-or-the-control-plane-is-lost-etcdlost-controlplanelost).
- If you need it, delete your object and create it again under another name.

Do not add an owner reference to the object in the way by hand to make the operator take it: the operator would then
use what it holds, such as keys that it did not create.

### A change is not applied: `ChildWriteRejected`

**What you see.** A `Cluster` object has the condition `Ready` `False` with the reason `ChildWriteRejected`. The
message names what the operator could not do (`create`, `update`, or `delete`), the kind and the name of the object
that it creates for the cluster, and the answer of the API server, for example:

```text
The update of the Etcd object sample was rejected: Etcd.kubernetesimal.kkohtaka.org "sample" is invalid:
spec.version: Invalid value: lowers the minor version: the cluster is at 3.7.5. No change of this object is
applied until the update is accepted.
```

A `Cluster` object rejects such a change of `spec.etcd.version` itself, by its `status.etcdVersion`. The example
above happens only when that copy is behind: in the minute after an update of etcd has finished, or while the
operator does not run. The same holds for `spec.version`, which the `Cluster` object judges by its `status.version`, a
copy of that of the `ControlPlane` object: a change back to the minor version before, made in the minute after the
control plane has reached the new version, is accepted for the `Cluster` object and rejected for the `ControlPlane`
object with `lowers the minor version: the control plane is at ...`. The control plane keeps its version and no
replica is replaced; the node pools get the images of the same update.

The operator also records an event of the type `Warning` with the reason `ChildWriteRejected` for the `Cluster`
object when this begins, and when it comes to be about another object:

```sh
kubectl -n "$NS" get events --field-selector reason=ChildWriteRejected
```

**Why.** A `Cluster` object is accepted when it is valid by itself, and the operator then writes its `Etcd`,
`ControlPlane`, and `NodePool` objects from it. The API server can still refuse such a write: a rule of the kind of
that object that depends on its current state, such as a `spec.etcd.version` that the etcd cluster cannot go to from
the version that it is at, or a policy, a webhook, or a quota of your management cluster. `kubectl apply` of the
`Cluster` object reports success all the same, and the condition shows the refusal up to a minute later.

The operator writes each of these objects as a whole. While the update of one of them is refused, **none of your
changes reaches that object**, also those that would be accepted alone, and a direct change of that object is not
put back. The other objects of the cluster get your changes as usual. The text of the API server names the field of
that object, such as `spec.version` of the `Etcd` object, and not the field of the `Cluster` object that it comes
from.

**What to do.**

- Correct the `Cluster` object, for example change `spec.etcd.version` back. Within a minute the operator writes the
  object, with every change that was held up, and the reason goes away.
- If a policy, a webhook, or a quota of the management cluster refuses the write, change it. The operator tries
  again at least once a minute, without a change of the `Cluster` object.

A refusal that ends by itself, such as one of a quota that is raised meanwhile, is reported all the same. A write that
fails for a while, because the API server or a webhook does not answer, is not reported on the `Cluster` object: it
shows only in the log of the operator, and the operator tries again.

### Address ranges overlap

The Service range (`spec.network.serviceCIDR`) and the Pod range (`spec.network.podCIDR`) of a control plane
([API reference](api-reference.md#controlplanespecnetwork)) must overlap neither each other nor the Services, the Pods, and
the nodes of the management cluster.

**What you see.**

- **The two ranges of the control plane overlap each other.** The API server rejects the `ControlPlane` object when
  you create it, with the message `spec.network.podCIDR overlaps spec.network.serviceCIDR`.
- **A range contains an address that the operator uses.** The operator checks the address of its own Pod, the
  address of the Service `kubernetes` in the namespace `default` of the management cluster, and the name servers of
  its Pod. When a range contains one of them, `AddonsReady` and `TunnelReady` of the `ControlPlane` object are
  `False` with the reason `AddressRangeOverlap`, and no add-on is installed in the workload cluster. The message names
  the address and the field, for example:

  ```text
  the management address 10.96.0.10 is in spec.network.serviceCIDR 10.96.0.0/16, so no add-on is installed
  ```

- **A range overlaps the management cluster elsewhere.** The operator does not see this. The workload cluster then
  does not work: with an overlapping Service range, for example, cluster DNS takes the address of the name server of
  the management cluster, and the nodes stop resolving names. Nodes may fail to join, Pods may not reach each other,
  and no condition names the cause.

**What to do.** Find the ranges of the management cluster:

```sh
kubectl get servicecidrs
kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}{"\t"}{.spec.podCIDRs}{"\n"}{end}'
kubectl get nodes -o wide
```

The first command lists the Service ranges. The second lists the Pod ranges of the nodes, where the network plugin
uses them; Calico, for example, uses its IP pools instead (`kubectl get ippools`). The third shows the addresses of
the nodes.

`spec.network.serviceCIDR` and `spec.network.podCIDR` cannot be changed. Delete the `NodePool` objects and the
`ControlPlane` object, and create them again with ranges that overlap none of those. The objects of the workload
cluster stay in etcd when the control plane is deleted, and they hold addresses of the old ranges, so create a new
`Etcd` object for the new control plane too.

## Known limitations

The operator does not handle some situations by itself yet. The specifications list all of them; the sections below
are those where you can do something.

### A member without a data disk does not come back

**What you see.** An etcd member stays not ready after its virtual machine was deleted or failed. The condition
`Ready` of its `EtcdNode` is `False` with the reason `HealthCheckFailed` and the message
`the etcd member has not been set up in its current virtual machine`, or, while its virtual machine does not exist,
`the virtual machine of the etcd member is gone`. `MembersHealthy` of the `Etcd` object is `False`.

**Why.** Without [`spec.dataDisk`](api-reference.md#etcdspecdatadisk), the data of a member is on the boot disk of
its virtual machine, and goes with it. The operator creates a deleted virtual machine again, but does not set the
member up in it, and leaves a failed one as it is. It does not replace the member either. The boot disk also has
little room for data: on the reference image, less than 200 MB.

**What to do.** Set `spec.dataDisk` on the `Etcd` object. The operator then replaces every member, one at a time,
with a new member that has a disk of its own. A member with a data disk whose virtual machine is deleted or fails
comes back with its data. Set `spec.dataDisk` when you create an `Etcd` object whose data you want to keep.

This helps only while most members are still ready. When the only member, or most of the members, lost their data,
the cluster has lost its quorum and its data, and the operator cannot bring it back: it makes no backup. Setting
`spec.dataDisk` then does not finish. `Ready` of the `Etcd` object stays `False`. The new member cannot join, so its
`EtcdNode` has `Provisioned` `False` with the reason `ProvisioningFailed`, and a message that begins with
`waiting for the etcd cluster to add the member` and says which call to etcd failed. The old members are not
removed, because no member is ready. What is left is to create a new `Etcd` object. A control plane cannot be moved to
another etcd cluster, and the objects of its workload cluster are lost with the data. So delete its `NodePool` objects
and the `ControlPlane` object, and create them again, naming the new `Etcd` object. The old `Etcd` object can be
deleted even though its members do not answer.

### A write fails while a member of etcd is removed

**What you see.** While the operator replaces or removes the members of an etcd cluster, a request to the API server
of its control plane that writes, such as `kubectl create`, `apply`, or `patch`, fails with a server error. The
message is one of etcd:

- `rpc error: code = Unknown desc = raft proposal dropped`, at once
- `etcdserver: request timed out`, about seven seconds after the request was sent

It happens in the moment in which the leadership of the etcd cluster moves, which the operator asks for before it
removes the member that leads. That is once in a change of an `Etcd` object of three or more members, when the change
removes the member that leads, as a replacement of every member always does, and not at all when it does not. When
you change the object again while its members are being replaced, it can be twice. The requests that fail in one move
were sent within less than a second, so a client that writes once a second has at most one failed request. A request
that reads, such as `kubectl get`, does not fail.

When the cluster has fewer than three voting members at the removal of a member, the member that is removed
counted, as at a decrease from two members to one or at the replacement of a cluster of one member, and when a member
is removed while another member does not answer, writes can fail at every removal of a member, with the messages of
the next paragraph. A decrease from three members to two is not such a case: the cluster has three voting members
when the member is removed.

**In v0.2.0 and earlier**, writes fail at the removal of any member, not only in the moment of the move, and with more
messages:

- `rpc error: code = Unknown desc = raft: stopped`
- `rpc error: code = Unknown desc = raft proposal dropped`
- `rpc error: code = Unavailable desc = error reading from server: EOF`, or the same with
  `connection reset by peer`
- `etcdserver: request timed out`, about seven seconds after the request was sent

In a measurement with three members and one replica of the API server, on a busy machine, the requests that failed at
one removal were sent within about one second, and within three seconds at the longest, and writes failed at about
half of the removals: 9 of 20. A request that reads was not seen to fail. This holds for every change that removes a
member: a change of `spec.version`, `spec.bootImage`, `spec.dataDisk`, `spec.loginPasswordSecretKeySelector`, and a
decrease of `spec.replicas`, and the same fields of `spec.etcd` of a `Cluster` object. An increase of `spec.replicas`
removes no member, and no request failed during one.

**Why.** etcd drops the writes that are in flight while its leadership moves, and the API server does not try a write
again by itself. The operator moves the leadership once in a change, to a member that the change keeps, and waits for
such a member to be ready when it is not. Before it takes a member out of the cluster, it stops etcd in its virtual
machine, so that the API server connects to another member first. It stops etcd only when the cluster has three or
more voting members, the member that is removed counted, and the other voting members that answer are more than half
of all of them, since otherwise the cluster could not remove the member any more. An etcd that was stopped and not
removed, because the operator stopped running in between, starts again by itself after about two minutes.

The operator of v0.2.0 and earlier does neither: it removes the member while the API server still has connections
to it, and it can move the leadership once for each member that it removes.

**What to do.** Run the request again. Before you do, know that a write that failed can have been applied: in the
measurement of v0.2.0, 23 of 158 failed writes were, all of them among those that failed with
`error reading from server`. So a creation that you run again can answer `AlreadyExists`, and an update that names a
`resourceVersion` can answer with a conflict: read the object to see what is there. `kubectl apply` can be run again
as it is. A controller that tries again by itself needs nothing.

To keep a change away from writes that must not fail, make it at another time: the operator starts to replace the
members as soon as you change the object. With v0.2.0, upgrade the operator first: an upgrade removes no member.

### Requests time out every few minutes: a large etcd database

**What you see.** Requests to the workload cluster time out or fail for minutes at a time, every few minutes, also
with no load on it, and the controller manager and the scheduler of the workload cluster restart.

**Why.** The database of etcd is larger than its members can serve: about 500 MB in use with the members of 2 GiB
that the operator creates by default, and less while large objects are written.

The condition `DatabaseSizeWithinLimit` of the `Etcd` object is `False` with `NearLimit` before this happens (see
[The database of etcd comes near its limit](#the-database-of-etcd-comes-near-its-limit-databasesizewithinlimit)).

**What to do.** Read the size, and keep the database under that, as
[How much data an etcd cluster holds](concepts.md#how-much-data-an-etcd-cluster-holds) says, or give the members more
memory with `spec.virtualMachine`, as [Choosing the size of the members](concepts.md#choosing-the-size-of-the-members)
says. Do not defragment a member by hand to make room: that page says why.

### A node whose kubelet stopped is not replaced

**What you see.** A node stays `NotReady` in the workload cluster while its virtual machine runs. `Ready` of the
`NodePool` object is `False` with the reason `NodeNotReady` and names the node, and the `WorkerNode` has `Ready`
`False` with the message `the Node is not ready`.

**Why.** The operator replaces a node only when its virtual machine is lost, not when its `Node` object is not
ready.

**What to do.** If you cannot repair the node, delete its VirtualMachineInstance. It has the name of the
`WorkerNode`. Within a minute, the operator starts to remove the node: it drains the node, removes it, and creates a
new one in its place from the current `spec.bootImage`. It does not start the deleted virtual machine again:

```sh
kubectl -n "$NS" delete virtualmachineinstance <node>
```

### `kubectl logs` and `exec` fail: `TunnelReady`

**What you see.** In the workload cluster, `kubectl logs`, `exec`, and `port-forward` fail, and so do calls to
webhooks and to aggregated API servers. A webhook with the `failurePolicy` `Fail` rejects what it matches.
`TunnelReady` of the `ControlPlane` object is `False` with the reason `AgentsNotReady`, and the message names the
nodes without a ready agent, for example:

```text
1 of 2 nodes have no ready Pod of the DaemonSet konnectivity-agent: nodepool-sample-6b7c9d8f5-x2k4q: it has no Pod of the DaemonSet konnectivity-agent
```

With the reason `NoNodes`, the workload cluster has no node yet.

**Why.** The API server reaches the nodes only through a tunnel, which the agent `konnectivity-agent` on each node
opens. While no agent is connected, nothing of the workload cluster that the API server has to call can be reached.
The agents need the name servers of the nodes, the network of the management cluster, and the API server. They do
not need a network plugin.

**What to do.** Look at the Pods of the agent and their events. `wk logs` itself needs the tunnel, so use
`describe`:

```sh
wk -n kube-system get pods -l k8s-app=konnectivity-agent -o wide
wk -n kube-system describe pods -l k8s-app=konnectivity-agent
```

When an agent waits for its image, see [An image cannot be pulled](#an-image-cannot-be-pulled).

### A webhook or an aggregated API server cannot be reached through its Service

**What you see.** A call to a webhook of the workload cluster fails with `unsupported service type "ExternalName"` or
with `no endpoints available for service`, and a webhook with the `failurePolicy` `Fail` rejects what it matches. Or
an APIService has the condition `Available` `False`, and requests to its API are answered with the status 503.

**Why.** The API server calls a webhook or an aggregated API server at the address of a ready endpoint of its
Service, not at the address of the Service. A Service of the type `ExternalName` has no such endpoint, and neither
has a Service while none of its Pods is ready.

**What to do.** For a Service of the type `ExternalName`, use a Service of the type `ClusterIP` without a selector
instead, with an EndpointSlice that names the address. Otherwise, check that the Service has a ready endpoint, and
look at its Pods:

```sh
wk -n <namespace> get endpointslices -l kubernetes.io/service-name=<service> -o wide
```

### A node gets no Pod range: `CIDRNotAvailable`

**What you see.** A new node of the workload cluster gets no Pod range, and the controller manager of the workload
cluster records an event with the reason `CIDRNotAvailable` for it:

```sh
wk get events --all-namespaces --field-selector reason=CIDRNotAvailable
```

A network plugin that uses the ranges of the nodes, such as Cilium as the operator installs it, then does not work on
that node.

**Why.** Each node gets a range with the prefix length 24 from
[`spec.network.podCIDR`](api-reference.md#controlplanespecnetwork) of the control plane. A `spec.network.podCIDR` with
the prefix length `n` has room for 2^(24−n) nodes at a time: 4 for a /22, 256 for a /16.

**What to do.** Keep the number of nodes, of all node pools together, within that room. `spec.network.podCIDR` cannot be
changed: for more nodes, create the control plane again with a larger range, as
[Address ranges overlap](#address-ranges-overlap) says.

### Changes to CoreDNS, kube-proxy, and Cilium are undone

**What you see.** A change that you made to the ConfigMap `coredns`, `kube-proxy`, or `cilium-config` in the namespace
`kube-system` of the workload cluster, or to another object of these add-ons or of the tunnel, is gone after a minute.

**Why.** The operator writes the fields of the add-ons that it manages again within a minute after they change. Their
configuration cannot be set.

**What to do.** Do not change these objects. Pods of the workload cluster cannot resolve the names of the management
cluster, because CoreDNS answers for `cluster.local` itself; reach the management cluster by address instead.

### A node pool names a control plane that does not exist: `ControlPlaneNotFound`

**What you see.** `Ready` of the `NodePool` object is `False` with the reason `ControlPlaneNotFound` and the message
`the ControlPlane controlplane-sample does not exist`, and the pool has no node. With the reason
`ControlPlaneNotAvailable`, the control plane exists and is not available yet.

**Why.** Nothing checks the name in `spec.controlPlaneRef` of a `NodePool` object when you create it. The operator
creates no node until the control plane is available.

**What to do.** Create the `ControlPlane` object, or fix the name. `spec.controlPlaneRef` cannot be changed, so to fix
the name, delete the `NodePool` object and create it again. Nothing stops you from deleting a `ControlPlane` object
whose node pools still have nodes either: delete the node pools first.

### A boot image changed in its PersistentVolumeClaim

**What you see.** Some members or nodes run another image than the others.

**Why.** When the contents of the PersistentVolumeClaim of a boot image are overwritten in place, the operator does
not notice. For a node pool, the same holds when the claim is deleted and created again under the same name. It
replaces nothing, and members and nodes that are created afterwards boot the new contents.

**What to do.** Put a new image into a new claim with a new name, and set `spec.bootImage` to it. The operator then
replaces the members or the nodes.

### Objects that you should not delete

- **The Secrets of an etcd cluster or a control plane.** When you delete one that holds a key or a certificate, such
  as `ca-<etcd>` or `<controlplane>-ca`, the operator creates it again with new keys, which the members, the nodes,
  and the clients do not have, and the operator does not repair that.
- **The `Etcd` object of a control plane.** Nothing stops you from deleting it, or from making it smaller, while a
  control plane uses it. The control plane is only as available as its etcd cluster.

When you delete a `ControlPlane` object, the objects of its workload cluster stay in its etcd cluster. A new
`ControlPlane` object that names the same `Etcd` object serves them again, with new keys that they do not match. To
start a workload cluster empty, create a new `Etcd` object for it.

## If this page does not help

Search the [issues](https://github.com/kkohtaka/kubernetesimal/issues) for the reason and the message that you see,
and open a new issue if none fits. Say which version of the operator, of Kubernetes, and of KubeVirt you run, and add
the conditions of your objects, the warnings of the namespace, and the lines of the log of the operator about your
object. Remove anything private first: names of your hosts and addresses, and never paste a kubeconfig or the
contents of a Secret.

The [API reference](api-reference.md) lists every field of the kinds, with its default and its rules. The
specifications say exactly what the operator does and list its known limitations:
[etcd clusters](../specs/etcd/spec.md), [control planes](../specs/controlplane/spec.md),
[node pools](../specs/nodepool/spec.md), and [clusters](../specs/cluster/spec.md).
