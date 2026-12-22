# Kubernetesimal

[![main](https://github.com/kkohtaka/kubernetesimal/actions/workflows/main.yaml/badge.svg?event=push)](https://github.com/kkohtaka/kubernetesimal/actions/workflows/main.yaml)

Kubernetesimal is a Kubernetes operator that builds Kubernetes clusters on top of Kubernetes, out of
[KubeVirt](https://kubevirt.io) virtual machines.

Today it builds etcd clusters only. You describe an etcd cluster with one `Etcd` object, and the operator creates
the virtual machines, provisions etcd on them, and keeps the cluster at the size and version you asked for. Control
planes, worker nodes, and a single resource that creates a whole cluster are the goal, not the present. The
[roadmap](docs/roadmap.md) says how the project gets there.

## Status

The project is pre-release. No version has been released, so there is no container image or install manifest to
install yet, and this README has no install instructions. They follow the first release, which is part of
[M0](docs/roadmap.md#m0-revive-the-foundation) and waits for the specifications and tests of
[M1](docs/roadmap.md#m1-pin-down-the-etcd-layer): the manifests in the repository do not give a working
installation yet.

## What the operator needs

The [specification of etcd clusters](docs/specs/etcd/spec.md#what-an-etcd-cluster-needs-from-its-environment)
lists what the operator expects from the cluster it runs in. In short:

- KubeVirt is installed, and the cluster can run virtual machines.
- The network plugin delivers traffic between a Pod and a virtual machine that is attached to the Pod network with
  KubeVirt's bridge binding. Calico does; kindnet, the default of kind, does not. See
  [ADR 0003](docs/adr/0003-end-to-end-tests-on-hosted-runners.md).
- A PersistentVolumeClaim in the namespace of the `Etcd` object holds a bootable `amd64` disk image that runs
  cloud-init and an SSH server, such as a Fedora Cloud image. The virtual machines boot from copies of it.
- The virtual machines can download from `github.com`.

## How it is built

The custom resources, in the group `kubernetesimal.kkohtaka.org`, form the same hierarchy as Deployment, ReplicaSet,
and Pod:

`Etcd` → `EtcdNodeDeployment` → `EtcdNodeSet` → `EtcdNode`

`Etcd` is the kind users create. The operator creates the others: it issues the certificates of the cluster,
replaces members one at a time when the specification changes, and gives each member a KubeVirt
VirtualMachineInstance that it provisions over SSH.

## Documentation

- [Roadmap](docs/roadmap.md): the milestones from etcd clusters to whole Kubernetes clusters.
- [Specifications](docs/specs): what the operator does, as requirements that tests claim. Start with
  [etcd clusters](docs/specs/etcd/spec.md) and [installing the operator](docs/specs/install/spec.md).
- [Decision records](docs/adr/README.md): why the project is built the way it is.
- [Releasing](docs/releasing.md): how changes are described and how a version is released.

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

### End-to-end tests

The end-to-end tests run in a kind cluster with Calico and KubeVirt, and need hardware virtualization (`/dev/kvm`).
CI creates a new cluster for every run with [`hack/e2e/cluster.sh`](hack/e2e/cluster.sh). Optionally,
`make e2e-local` runs the same steps on a development machine, each run in a throwaway virtual machine of its own
that the owner's tool `e2e-vm` makes from a golden image with the cluster already in it, so that runs share nothing
and can go at the same time. `E2E_KEEP=1` keeps the virtual machine of a failed run. Without `e2e-vm`,
`E2E_LOCAL_KIND=1` uses a kind cluster of the machine's own Docker that is kept between runs, reset before each run,
and used by one run at a time. See [`hack/e2e/local.sh`](hack/e2e/local.sh).
