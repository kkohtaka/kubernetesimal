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
control plane. A single resource that creates a whole cluster, and a cluster that passes Kubernetes conformance, are
the goal, not the present. The [roadmap](docs/roadmap.md) says how the project gets there.

## Status

The project is pre-release. Version [v0.1.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.1.0) has
etcd clusters only; control planes and node pools come with the next version. Until then, [Try a control plane](#try-a-control-plane)
builds the operator from a checkout.

## What the operator needs

The [specification of etcd clusters](docs/specs/etcd/spec.md#what-an-etcd-cluster-needs-from-its-environment)
lists what the operator expects from the cluster it runs in. In short:

- KubeVirt is installed, and the cluster can run virtual machines.
- The network plugin delivers traffic between a Pod and a virtual machine that is attached to the Pod network with
  KubeVirt's bridge binding. Calico does; kindnet, the default of kind, does not. See
  [ADR 0003](docs/adr/0003-end-to-end-tests-on-hosted-runners.md).
- A bootable `amd64` disk image that meets the
  [requirements on an image](docs/specs/etcd/spec.md#requirements-on-an-image): it runs systemd, cloud-init, and an
  SSH server, and has `sudo`, `bash`, and `curl`. The virtual machines boot from copies of it. `spec.bootImage` of
  the `Etcd` object names it, either as a containerDisk by digest, which the nodes can pull, or as a
  PersistentVolumeClaim in the namespace of the `Etcd` object:

  ```yaml
  spec:
    bootImage:
      containerDisk:
        image: quay.io/containerdisks/ubuntu:26.04@sha256:9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a
  ```

  `spec.imagePersistentVolumeClaimRef` still names a PersistentVolumeClaim as before, until the API becomes
  `v1beta1`; an `Etcd` object sets exactly one of the two fields. The reference image, which the end-to-end tests and
  the sample use, is Ubuntu 26.04 LTS from the containerDisk `quay.io/containerdisks/ubuntu:26.04` of the KubeVirt
  project, pinned by digest.
- Each virtual machine requests 2 GiB of memory.
- Optionally, a storage class that provisions `ReadWriteOnce` volumes for the data of the members. With
  `spec.dataDisk`, every member keeps the data of etcd on a PersistentVolumeClaim of its own, `data-<member>`, instead
  of the boot disk of its virtual machine, which goes with the machine. Without `storageClassName`, the default storage
  class of the cluster applies. A member with a data disk comes back with its data when its virtual machine is deleted
  or fails; one without is not set up again. Setting, changing, or removing the field replaces every member, and the
  claim of a member is deleted when the member is removed:

  ```yaml
  spec:
    dataDisk:
      size: 4Gi
      storageClassName: standard   # optional
  ```
- The virtual machines can download from `github.com`.

For a control plane, the [specification of control planes](docs/specs/controlplane/spec.md#what-a-control-plane-needs-from-its-environment)
adds:

- The nodes can pull `kube-apiserver`, `kube-controller-manager`, and `kube-scheduler` from `registry.k8s.io`, with
  the tag of the Kubernetes version. The operator is tested with `v1.37.0`.
- The `Etcd` object runs an etcd version that this Kubernetes version supports, such as `3.7.5`. The default of an
  `Etcd` object, `3.5.1`, is too old for it.
- The Service range and the Pod range of the control plane overlap neither each other nor the Services, the Pods, and
  the nodes of the cluster the operator runs in.

## Try a control plane

These steps create a kind cluster on your machine, install the operator built from this checkout, create an `Etcd`
object and a `ControlPlane` object from [`config/samples`](config/samples), and run `kubectl` against the API server
that the operator runs. They need Linux with hardware virtualization (`/dev/kvm`), Docker, `kubectl`, and `curl`, and
about 10 GiB of memory for the three etcd virtual machines and the cluster, and 2 GiB more for each node of the node
pool of the last steps.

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

5. Run `kubectl` against the control plane with the administrator's kubeconfig, which the operator publishes in the
   Secret `controlplane-sample-kubeconfig`. Its server is the Service `controlplane-sample-apiserver`, which is
   reachable only inside the cluster, so forward a local port to it and tell `kubectl` the name that the certificate
   of the API server is valid for.

   ```sh
   kubectl -n kubernetesimal-test get secret controlplane-sample-kubeconfig -o jsonpath='{.data.value}' \
     | base64 -d > controlplane-sample.kubeconfig
   kubectl -n kubernetesimal-test port-forward service/controlplane-sample-apiserver 6443:6443 &
   kubectl --kubeconfig controlplane-sample.kubeconfig --server https://127.0.0.1:6443 \
     --tls-server-name controlplane-sample-apiserver.kubernetesimal-test.svc get namespaces
   ```

   A Pod of the cluster reaches the server of the kubeconfig directly, and needs no flags.

6. Install a network plugin in the workload cluster. The operator does not install one, and nodes do not become ready
   without it. The range of Pod addresses of the sample control plane is the one of flannel's default configuration.

   ```sh
   kubectl --kubeconfig controlplane-sample.kubeconfig --server https://127.0.0.1:6443 \
     --tls-server-name controlplane-sample-apiserver.kubernetesimal-test.svc \
     apply -f https://github.com/flannel-io/flannel/releases/download/v0.29.0/kube-flannel.yml
   ```

7. Create a node pool of two nodes. Their virtual machines boot from the node image that this repository publishes,
   which the sample names by digest; pulling it takes a few minutes. Each node joins the workload cluster and becomes
   ready once flannel runs on it.

   ```sh
   kubectl apply -f config/samples/kubernetesimal_v1alpha1_nodepool.yaml
   kubectl -n kubernetesimal-test wait nodepool nodepool-sample --for=condition=Ready --timeout=30m
   kubectl --kubeconfig controlplane-sample.kubeconfig --server https://127.0.0.1:6443 \
     --tls-server-name controlplane-sample-apiserver.kubernetesimal-test.svc get nodes
   ```

   Changing `spec.replicas` adds nodes, or drains and removes them one at a time. Changing `spec.bootImage` replaces
   the nodes, one new node before each old one is drained, and the condition `BootImageUpToDate` says how far it is.

To clean up, stop the port forward and delete the cluster with `bin/kind delete cluster --name e2e`. Deleting the
`NodePool` object drains and removes its nodes. Deleting the `ControlPlane` object removes the control plane and
leaves the `Etcd` object and its data; deleting the `Etcd` object removes the etcd cluster.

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
[ADR 0006](docs/adr/0006-control-plane-as-pods-in-the-management-cluster.md).

## Documentation

- [Roadmap](docs/roadmap.md): the milestones from etcd clusters to whole Kubernetes clusters.
- [Specifications](docs/specs): what the operator does, as requirements that tests claim. Start with
  [etcd clusters](docs/specs/etcd/spec.md), [control planes](docs/specs/controlplane/spec.md), and
  [installing the operator](docs/specs/install/spec.md).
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
