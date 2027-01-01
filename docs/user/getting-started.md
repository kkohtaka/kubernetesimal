# Getting started

This page creates a whole Kubernetes cluster from one `Cluster` object, gets its kubeconfig, looks at its nodes, and
deletes it. It takes about a quarter of an hour once the operator runs. [Concepts](concepts.md) explains what the
operator builds, and [Troubleshooting](troubleshooting.md) helps when a step does not finish.

> [!NOTE]
> The `Cluster` kind is in the releases from [v0.2.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.2.0)
> on. On every pull request, an end-to-end test applies the same manifest to the operator of the `main` branch, with
> one etcd member instead of three, so that it fits on the machine of the test.

The cluster where you install the operator is called the **management cluster**, and the cluster that the operator
builds the **workload cluster**, as in [Concepts](concepts.md#two-clusters).

## What you need

- **A management cluster** that has what [Installing the operator](installation.md#what-the-operator-needs) lists:
  KubeVirt on nodes with hardware virtualization, a network plugin that carries KubeVirt's bridge binding, and access
  to the internet. [Install the operator](#install-the-operator) below creates one with kind on your machine.
- **Memory for five virtual machines.** The cluster of this page has three etcd members and two nodes, each a virtual
  machine of 2 GiB. With what KubeVirt adds to each, the five request about 11.5 GiB in the management cluster, and
  its control plane, KubeVirt, Calico, and the operator about 4 GiB more. A kind cluster whose node has 16 GiB to
  allocate is just enough: in one of two tries the third etcd member did not fit until a few hundred MiB were freed.
  Use a machine with more memory than that. [All members are running](#all-members-are-running) says how to tell.
- **A storage class** that provisions `ReadWriteOnce` volumes, or a default one: every etcd member keeps its data on a
  volume of 4 GiB. kind has one.
- **`kubectl`**, and bash or zsh for the function `wk` below.

## Install the operator

On a management cluster that you have, install the release v0.2.0 or a later one as
[Installing the operator](installation.md#install-the-operator) says, and go on with
[Create the cluster](#create-the-cluster).

Without a management cluster, or to try the `main` branch, use a checkout of this repository. These two steps create
a kind cluster named `e2e` with Calico and KubeVirt, with the script that the end-to-end tests use, and install the
operator built from the checkout in it. They need Linux with hardware virtualization (`/dev/kvm`), Docker, `kubectl`,
and `curl`. To run a release on that kind cluster instead, do step 1, which also builds an image that the release
does not use, and then install the release as [Installing the operator](installation.md#install-the-operator) says
in place of step 2.

1. Create the kind cluster, and build the operator image and load it into the cluster. Building and loading the image
   took about two minutes; creating the kind cluster, Calico, and KubeVirt the first time takes longer, mostly to
   download their images.

   ```sh
   git clone https://github.com/kkohtaka/kubernetesimal.git
   cd kubernetesimal
   hack/e2e/cluster.sh
   kubectl config use-context kind-e2e
   ```

2. Install the operator with that image, and wait until it is available, which took a few seconds:

   ```sh
   kubectl apply -k hack/e2e
   kubectl -n kubernetesimal wait deployment kubernetesimal-controller-manager --for=condition=Available --timeout=5m
   ```

## Create the cluster

The manifest is the [sample](../../config/samples/kubernetesimal_v1alpha1_cluster.yaml)
`config/samples/kubernetesimal_v1alpha1_cluster.yaml`. It describes the cluster `cluster-sample` in the namespace
`kubernetesimal-test`: Kubernetes `v1.37.0`, an etcd cluster of three members, two replicas of the control plane, one
pool of two nodes, and Cilium as its network plugin. Its comments say what each field means, and the
[API reference](api-reference.md#cluster) lists every field.

1. Create the namespace, and the `Cluster` object:

   ```sh
   kubectl create namespace kubernetesimal-test
   kubectl apply -f https://raw.githubusercontent.com/kkohtaka/kubernetesimal/v0.2.0/config/samples/kubernetesimal_v1alpha1_cluster.yaml
   ```

   This is the sample of the release v0.2.0. With the operator built from a checkout, apply the sample of that
   checkout instead: `kubectl apply -f config/samples/kubernetesimal_v1alpha1_cluster.yaml`.

   That is the only object you create. The operator creates the `Etcd` object `cluster-sample`, the `ControlPlane`
   object `cluster-sample`, and the `NodePool` object `cluster-sample-workers` from it, and those create the virtual
   machines and Pods of the cluster.

2. Wait until the cluster is ready. It took six and a half to nine minutes in three tries:

   ```sh
   kubectl -n kubernetesimal-test wait cluster cluster-sample --for=condition=Ready --timeout=30m
   kubectl -n kubernetesimal-test get cluster cluster-sample
   ```

   ```text
   NAME             VERSION   AVAILABLE   READY   AGE
   cluster-sample   v1.37.0   True        True    6m39s
   ```

   `Available` says that the API server of the workload cluster answers, and `Ready` that the whole cluster can run
   workloads: etcd, the control plane with its add-ons, and every node. While you wait, the reason of `Ready` names the
   part that the cluster waits for. They come in this order. The times, since the `Cluster` object was created, are
   those of the slower try:

   ```sh
   kubectl -n kubernetesimal-test get cluster cluster-sample \
     -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}{": "}{.status.conditions[?(@.type=="Ready")].message}{"\n"}'
   ```

   | Reason of `Ready` | What the cluster waits for | Until |
   |---|---|---|
   | `EtcdNotReady` | the etcd members boot, and etcd is set up in them | about 2.5 min |
   | `ControlPlaneNotAvailable` | the Pods of the control plane start | about 3 min |
   | `NodePoolNotReady`, `AddonsNotReady` | the nodes boot and join, and Cilium and CoreDNS start on them | about 8.5 min |
   | `ClusterReady` | nothing: `Ready` is `True` | |

   If the reason stays the same for much longer, [What `Ready` says](troubleshooting.md#what-ready-says) tells you
   where to look next.

### All members are running

`Ready` of the cluster becomes `True` as soon as a majority of the etcd members are healthy, so a member that never
starts does not hold it up. The condition `EtcdMembersHealthy` of the `Cluster` object becomes `True` only once every
etcd member is ready and answers, so wait for it too:

```sh
kubectl -n kubernetesimal-test wait cluster cluster-sample --for=condition=EtcdMembersHealthy --timeout=15m
```

Check that every virtual machine runs:

```sh
kubectl -n kubernetesimal-test get virtualmachineinstances
```

```text
NAME                                      AGE     PHASE     IP             NODENAME            READY
cluster-sample-5cf658485d-cbfdq           2m40s   Running   192.0.2.83     e2e-control-plane   True
cluster-sample-5cf658485d-hs5nf           6m28s   Running   192.0.2.126    e2e-control-plane   True
cluster-sample-5cf658485d-kg5tx           4m42s   Running   192.0.2.89     e2e-control-plane   True
cluster-sample-workers-67957b5867-64857   4m25s   Running   192.0.2.67     e2e-control-plane   True
cluster-sample-workers-67957b5867-6wm5w   4m25s   Running   192.0.2.70     e2e-control-plane   True
```

Your names and addresses differ. The etcd members start one after another, so the last one may still be starting
when `Ready` becomes `True`. A virtual machine that stays in the phase `Scheduling` does not fit in the management
cluster, usually for lack of memory: its Pod `virt-launcher-<name>-...` stays `Pending`, and
`kubectl -n kubernetesimal-test describe pod` of that Pod says why. While a member is missing, the `Etcd` object
`cluster-sample` stays in the phase `Creating`, and the condition `EtcdMembersHealthy` of the `Cluster` object, like
`MembersHealthy` of the `Etcd` object, is `False` with the reason `MemberMissing`. The Pod is scheduled once the management cluster has room for it.

## Get the kubeconfig

The operator publishes the administrator's kubeconfig of the workload cluster in the Secret
`cluster-sample-kubeconfig`, the name of the cluster followed by `-kubeconfig`. Its server is the Service
`cluster-sample-apiserver`, which is reachable only inside the management cluster, so forward a local port to it and
tell `kubectl` the name that the certificate of the API server is valid for. The function `wk` runs `kubectl` against
the workload cluster in bash and zsh:

```sh
kubectl -n kubernetesimal-test get secret cluster-sample-kubeconfig -o jsonpath='{.data.value}' \
  | base64 -d > cluster-sample.kubeconfig
kubectl -n kubernetesimal-test port-forward service/cluster-sample-apiserver 6443:6443 &
wk() { kubectl --kubeconfig cluster-sample.kubeconfig --server https://127.0.0.1:6443 \
  --tls-server-name cluster-sample-apiserver.kubernetesimal-test.svc "$@"; }
```

The kubeconfig gives full access to the workload cluster. Keep the file private, and delete it when you are done. A
Pod of the management cluster reaches the server of the kubeconfig directly, and needs no flags.

## Look at the nodes

```sh
wk get nodes
```

```text
NAME                                      STATUS   ROLES    AGE     VERSION
cluster-sample-workers-67957b5867-brqn2   Ready    <none>   5m28s   v1.37.0
cluster-sample-workers-67957b5867-vkhjb   Ready    <none>   5m28s   v1.37.0
```

The workload cluster has the two nodes of the pool and no node for its control plane, which runs as Pods in the
management cluster. What the operator installed runs on the nodes, in `kube-system`:

```sh
wk -n kube-system get pods
```

```text
NAME                               READY   STATUS    RESTARTS   AGE
cilium-9ccx8                       1/1     Running   0          5m28s
cilium-operator-84cd96488d-4bp2h   1/1     Running   0          8m33s
cilium-w7jmj                       1/1     Running   0          5m27s
coredns-7fb7fbf6b5-gwvnr           1/1     Running   0          8m33s
coredns-7fb7fbf6b5-kntl8           1/1     Running   0          8m33s
konnectivity-agent-2czvj           1/1     Running   0          5m28s
konnectivity-agent-4n68j           1/1     Running   0          5m28s
kube-proxy-82w79                   1/1     Running   0          5m28s
kube-proxy-k8p8k                   1/1     Running   0          5m28s
```

The cluster is yours now: `wk` runs any `kubectl` command against it.

### The network plugin

The sample sets `spec.network.plugin: Cilium`, so the operator installs Cilium and you install nothing. For that, the
nodes pull the images of Cilium from `quay.io`, their kernel has what Cilium 1.20 asks for (the node image of the
sample has it), each node has about 180 to 260 MiB of memory and 1.2 GB of disk to spare for it, and the network
between the nodes carries the tunnel of Cilium (UDP port 8472) and its health checks (TCP port 4240 and ICMP echo).
The [specification of control planes](../specs/controlplane/spec.md#what-a-workload-cluster-needs-from-its-environment)
lists these in full. With `spec.network.plugin: None`, the operator installs no plugin: the nodes join but do not
become ready, and `Ready` of the cluster stays `False`, until you install a plugin of your own with the kubeconfig.
The field has no default and cannot be changed after the cluster is created. See
[Concepts](concepts.md#what-the-operator-installs-in-the-workload-cluster-and-what-you-install).

## Delete the cluster

Stop the port forward, and delete the `Cluster` object. It took a little over a minute:

```sh
kill %1
kubectl -n kubernetesimal-test delete cluster cluster-sample --timeout=30m
```

> [!WARNING]
> Deleting a `Cluster` object deletes the whole workload cluster and its data. Nothing of it can be brought back.

The operator deletes the etcd cluster, the control plane, and the node pool at the same time, without draining the
nodes, and the `Cluster` object is gone only after them: their virtual machines, Pods, and Secrets, and the volumes
of the etcd members. Afterwards nothing of the cluster is left in the namespace:

```sh
kubectl -n kubernetesimal-test get etcd,controlplane,nodepool,virtualmachineinstances,persistentvolumeclaims,secrets
```

```text
No resources found in kubernetesimal-test namespace.
```

Delete the namespace, the kubeconfig file, and, if you made it for this page, the kind cluster:

```sh
kubectl delete namespace kubernetesimal-test
rm cluster-sample.kubeconfig
bin/kind delete cluster --name e2e
```

To keep the management cluster but remove the operator, see
[Uninstall the operator](installation.md#uninstall-the-operator).

## Next

- [Concepts](concepts.md): the parts of a cluster, what runs where, and how a `Cluster` object keeps its parts, for
  example when you change the number of nodes or their image.
- [Upgrading the Kubernetes version of a cluster](upgrading-kubernetes.md): move a cluster to the next minor version,
  and [Tested versions](tested-versions.md): the versions that each release was tested with.
- [Updating the version of etcd](updating-etcd.md): move the etcd cluster of a cluster to the next minor version.
- [Troubleshooting](troubleshooting.md): where to look when a cluster does not become ready.
- [API reference](api-reference.md#cluster): every field of a `Cluster` object.
- The `Etcd`, `ControlPlane`, and `NodePool` kinds can also be used on their own, without a `Cluster` object. Their
  samples are in [`config/samples`](../../config/samples), and [Concepts](concepts.md#three-layers) describes them.
