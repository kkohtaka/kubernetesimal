# Kubernetesimal

[![main](https://github.com/kkohtaka/kubernetesimal/actions/workflows/main.yaml/badge.svg?event=push)](https://github.com/kkohtaka/kubernetesimal/actions/workflows/main.yaml)

Kubernetesimal is a Kubernetes operator that builds Kubernetes clusters on top of Kubernetes, out of
[KubeVirt](https://kubevirt.io) virtual machines.

Today it builds etcd clusters, control planes, and worker nodes. You describe an etcd cluster with one `Etcd` object,
and the operator creates the virtual machines, provisions etcd on them, and keeps the cluster at the size and version
you asked for. You describe a control plane with one `ControlPlane` object that names an `Etcd` object, and the
operator runs kube-apiserver, kube-controller-manager, and kube-scheduler for it as Pods, and publishes a kubeconfig
for administrators. You describe a group of worker nodes with one `NodePool` object that names a `ControlPlane`
object, and the operator boots them as virtual machines from a node image and joins them to the cluster of that
control plane. A cluster built this way passed the full Kubernetes conformance suite, all 462 tests. A single
resource that creates a whole cluster is the next goal, not the present. The [roadmap](docs/roadmap.md) says how the
project gets there.

## Status

The project is pre-release. Version [v0.1.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.1.0) has
etcd clusters only; control planes and node pools come with the next version. Until then,
[Try a cluster with nodes](#try-a-cluster-with-nodes) builds the operator from a checkout.

## What the operator needs

[Installing the operator](docs/user/installation.md#what-the-operator-needs) lists what the operator needs from the
cluster it runs in, the management cluster. In short: KubeVirt on nodes with hardware virtualization, a network plugin
that delivers traffic to virtual machines on KubeVirt's bridge binding (Calico does, kindnet does not), 2 GiB of memory
for every virtual machine, and address ranges of each workload cluster that overlap none of the management cluster.
The steps below set all of this up in a kind cluster.

<a id="try-a-control-plane"></a>

## Try a cluster with nodes

These steps create a kind cluster on your machine, install the operator built from this checkout, create a cluster
from the `Etcd`, `ControlPlane`, and `NodePool` samples in [`config/samples`](config/samples), and run a Pod on its
nodes. They need Linux with hardware virtualization (`/dev/kvm`), Docker, `kubectl`, and `curl`, and about 14 GiB of
memory: 10 GiB for the kind cluster and three etcd virtual machines, and 2 GiB for each of the two nodes.

1. Create a kind cluster named `e2e` with Calico and KubeVirt, and build the operator image and load it into the
   cluster. This is the script that the end-to-end tests use.

   ```sh
   hack/e2e/cluster.sh
   kubectl config use-context kind-e2e
   ```

2. Install the operator with that image.

   ```sh
   kubectl apply -k hack/e2e
   kubectl -n kubernetesimal wait deployment kubernetesimal-controller-manager --for=condition=Available --timeout=5m
   ```

3. Create the namespace of the samples, and the Secret of the login password of the etcd virtual machines. The
   virtual machines boot from the containerDisk of the reference image that the sample names.

   ```sh
   kubectl create namespace kubernetesimal-test
   kubectl -n kubernetesimal-test create secret generic etcd-sample-password --from-literal=password=change-me
   ```

4. Create the etcd cluster and the control plane. The control plane waits until the etcd cluster is ready, and is
   usually available within a few minutes.

   ```sh
   kubectl apply -f config/samples/kubernetesimal_v1alpha1_etcd.yaml \
     -f config/samples/kubernetesimal_v1alpha1_controlplane.yaml
   kubectl -n kubernetesimal-test wait controlplane controlplane-sample --for=condition=Available --timeout=30m
   kubectl -n kubernetesimal-test get controlplane controlplane-sample
   ```

5. Run `kubectl` against the workload cluster with the administrator's kubeconfig, which the operator publishes in
   the Secret `controlplane-sample-kubeconfig`. Its server is the Service `controlplane-sample-apiserver`, which is
   reachable only inside the management cluster, so forward a local port to it and tell `kubectl` the name that the
   certificate of the API server is valid for. The function `wk` does that in bash and zsh.

   ```sh
   kubectl -n kubernetesimal-test get secret controlplane-sample-kubeconfig -o jsonpath='{.data.value}' \
     | base64 -d > controlplane-sample.kubeconfig
   kubectl -n kubernetesimal-test port-forward service/controlplane-sample-apiserver 6443:6443 &
   wk() { kubectl --kubeconfig controlplane-sample.kubeconfig --server https://127.0.0.1:6443 \
     --tls-server-name controlplane-sample-apiserver.kubernetesimal-test.svc "$@"; }
   wk get namespaces
   ```

   A Pod of the management cluster reaches the server of the kubeconfig directly, and needs no flags.

6. Install a network plugin in the workload cluster. The operator does not install one, and nodes do not become ready
   without it. The operator is tested with flannel `v0.29.0`, whose default range of Pod addresses is the
   `spec.network.podCIDR` of the sample control plane.

   ```sh
   wk apply -f https://github.com/flannel-io/flannel/releases/download/v0.29.0/kube-flannel.yml
   ```

7. Create a node pool of two nodes. Their virtual machines boot from the node image that this repository publishes,
   which the sample names by digest; pulling it takes a few minutes. Each node joins the workload cluster and becomes
   ready once the network plugin runs on it.

   ```sh
   kubectl apply -f config/samples/kubernetesimal_v1alpha1_nodepool.yaml
   kubectl -n kubernetesimal-test wait nodepool nodepool-sample --for=condition=Ready --timeout=30m
   wk get nodes
   ```

   Changing `spec.replicas` adds nodes, or drains and removes them one at a time. Changing `spec.bootImage` replaces
   the nodes, one new node before each old one is drained, and the condition `BootImageUpToDate` says how far it is.

8. Run a Pod on the nodes, and read its log. The log comes from the kubelet of the node through the tunnel that the
   operator runs from the API server into the workload cluster.

   ```sh
   wk run hello --image=nginx:1.29
   wk wait pod hello --for=condition=Ready --timeout=5m
   wk get pod hello -o wide
   wk logs hello
   ```

To clean up, stop the port forward and delete the kind cluster with `bin/kind delete cluster --name e2e`. To remove
only the cluster that the operator built: deleting the `NodePool` object drains and removes its nodes, deleting the
`ControlPlane` object removes the control plane and leaves the `Etcd` object and its data, and deleting the `Etcd`
object removes the etcd cluster.

[Concepts](docs/user/concepts.md) explains what the operator built here and what runs where, and
[Troubleshooting](docs/user/troubleshooting.md) helps when a step does not finish.

## How it is built

The custom resources, in the group `kubernetesimal.kkohtaka.org`, form the same hierarchy as Deployment, ReplicaSet,
and Pod:

`Etcd` → `EtcdNodeDeployment` → `EtcdNodeSet` → `EtcdNode`

`Etcd` is the kind users create. The operator creates the others: it issues the certificates of the cluster,
replaces members one at a time when the specification changes, and gives each member a KubeVirt
VirtualMachineInstance that it provisions over SSH.

`ControlPlane` is a kind users create too. It names an `Etcd` object, and the operator issues the certificates and
keys of the control plane, runs each component as Pods, exposes the API server with the Service
`<name>-apiserver`, and publishes the administrator's kubeconfig in the Secret `<name>-kubeconfig`. See
[ADR 0006](docs/adr/0006-control-plane-as-pods-in-the-management-cluster.md). It also installs kube-proxy, CoreDNS,
and the agents of a konnectivity tunnel in the workload cluster.

`NodePool` is the third kind users create. It names a `ControlPlane` object, and its nodes form the same hierarchy as
those of etcd:

`NodePool` → `WorkerNodeDeployment` → `WorkerNodeSet` → `WorkerNode`

The operator boots each node in a virtual machine, checks its image, joins it to the workload cluster with
`kubeadm join`, and drains it before it removes it. [Concepts](docs/user/concepts.md) describes the layers and what
runs where.

## Documentation

- [Installing the operator](docs/user/installation.md), [Concepts](docs/user/concepts.md),
  [Troubleshooting](docs/user/troubleshooting.md), and the [API reference](docs/user/api-reference.md): the pages for
  users.
- [Roadmap](docs/roadmap.md): the milestones from etcd clusters to whole Kubernetes clusters.
- [Specifications](docs/specs): what the operator does, as requirements that tests claim. Start with
  [etcd clusters](docs/specs/etcd/spec.md), [control planes](docs/specs/controlplane/spec.md),
  [node pools](docs/specs/nodepool/spec.md), and [installing the operator](docs/specs/install/spec.md).
- [Decision records](docs/adr/README.md): why the project is built the way it is.
- [Releasing](docs/releasing.md): how changes are described and how a version is released.
- [Upgrading Kubernetes](docs/upgrading-kubernetes.md): how the project moves to a new Kubernetes minor version.

## Contributing

Most of the code is written by AI agents, and humans do not review implementation code line by line
([ADR 0001](docs/adr/0001-specification-driven-development.md)). They review specifications, changes to the API and
to permissions, and the evidence that the specification is met. Behavior therefore changes specification first.

Before you change anything, read [`docs/specs/README.md`](docs/specs/README.md), which describes the workflow, and
[`CLAUDE.md`](CLAUDE.md), which holds the rules every change follows and the commands that check them.

### Worktrees

The tools that the `Makefile` installs go into `bin/`, each in a directory that names its version, so that several
worktrees can share one `bin/`. With Orca, [`orca.yaml`](orca.yaml) makes
`bin/` in every new worktree a link to the `bin/` of the main checkout, but only when that directory exists: run
`mkdir bin` once in the main checkout. `make test` writes its coverage profile to `coverage/cover.out`.

### Tests in CI

`make test` tests every package at once. CI splits the packages into four shards that run side by side, each with
`make test-shard SHARD=<n>`, and the job "Run tests" gathers them with `make test-merge`
([ADR 0015](docs/adr/0015-parallel-jobs-for-the-slow-checks-of-pull-requests.md)). The shards are dealt by
[`hack/testshard`](hack/testshard/main.go), so a new package needs no edit.

### End-to-end tests

The end-to-end tests run in a kind cluster with Calico and KubeVirt, and need hardware virtualization (`/dev/kvm`).
CI runs them in the shards of [`hack/e2e/shards`](hack/e2e/shards), and creates a new cluster for every shard with
[`hack/e2e/cluster.sh`](hack/e2e/cluster.sh). Every end-to-end test function is in exactly one group of that file, and
`make test` fails for one that is not. Optionally, `make e2e-local` runs every group on one cluster on a development
machine, each run in a throwaway virtual machine of its own
that the owner's tool `e2e-vm` makes from a golden image with the cluster already in it, so that runs share nothing
and can go at the same time. `E2E_KEEP=1` keeps the virtual machine of a failed run. Without `e2e-vm`,
`E2E_LOCAL_KIND=1` uses a kind cluster of the machine's own Docker that is kept between runs, reset before each run,
and used by one run at a time. See [`hack/e2e/local.sh`](hack/e2e/local.sh).

The etcd virtual machines boot from the reference image, Ubuntu 26.04, pinned in
[`hack/e2e/boot-image/Dockerfile`](hack/e2e/boot-image/Dockerfile). To check that the contract on an image is not
only as true as that one image ([ADR 0009](docs/adr/0009-os-images-of-the-virtual-machines.md)), a scheduled workflow
runs the same tests against a second image, Fedora 45, pinned in
[`hack/e2e/boot-image-fedora/Dockerfile`](hack/e2e/boot-image-fedora/Dockerfile). `E2E_BOOT_IMAGE=fedora` selects it,
for example `make e2e-local E2E_BOOT_IMAGE=fedora`. Pull requests test only the reference image.
