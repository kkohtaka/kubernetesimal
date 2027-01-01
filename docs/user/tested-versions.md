# Tested versions

This page lists the image versions that each release of the operator was tested with: Kubernetes, the node images,
etcd, and the add-ons that the operator installs in a workload cluster, and, in a second table, the boot images of the
members of etcd and the management cluster that the end-to-end tests ran on.

Each row of a release is taken from the Git tag of that release: the pinned images of `hack/e2e`, the versions of the
end-to-end tests in `test/e2e`, the samples in `config/samples`, and the add-ons in `controllers/controlplane`. Where a
value cannot be established from the tag, the row says so. The row "Unreleased" is the `main` branch, and becomes the
row of the next release.

Other versions may work, but the operator takes them as they are: nothing checks that it works with them. The
[specification of control planes](../specs/controlplane/spec.md#background) says which versions the build that it
describes is tested with, and [Upgrading the Kubernetes version of a cluster](upgrading-kubernetes.md) says how a
cluster moves from one Kubernetes version to the next.

## Kubernetes, node images, etcd, and add-ons

| Release | Kubernetes | Node images | etcd | Add-ons |
|---|---|---|---|---|
| Unreleased | `v1.37.0`, and the upgrade from `v1.36.8` to `v1.37.0` | `ghcr.io/kkohtaka/kubernetesimal/node-image:`<br>`v1.37.0-20261225@sha256:9c3a0749b9de6150735699e0da536aba11f2b18e1e0a6e5699ea9cd03bef3bbf`<br>`v1.37.0-20261227@sha256:d16d4ab825ef604cb42b0d7e7a1af926ce7ac779ff7715958169eaa6284d1a69`<br>`v1.36.8-20261230@sha256:4eeaeca77b83169acd25aca347465729498087c5dc80666206a62607ffa2971c` | `3.7.5` under a control plane, and a change to `3.7.4`<br>`3.5.6` alone, and the update to `3.5.7`<br>The update from `3.6.18` to `3.7.5` under a control plane | kube-proxy: the Kubernetes version<br>CoreDNS `v1.14.6`<br>konnectivity `v0.37.3`<br>Cilium `v1.20.6`:<br>`cilium@sha256:1c74d06a0214bb81b427a4b1f975834664348aad8519b0a1b070b90a0db6fee7`<br>`operator-generic@sha256:f921e4fa5085f5b9f4d58778e41abe523c67ddc06903968c28554506fb37ad6c` |
| [v0.2.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.2.0) | `v1.37.0`. v0.2.0 rejects every change of `spec.version` of a control plane, so no upgrade was tested. | `ghcr.io/kkohtaka/kubernetesimal/node-image:`<br>`v1.37.0-20261225@sha256:9c3a0749b9de6150735699e0da536aba11f2b18e1e0a6e5699ea9cd03bef3bbf`<br>`v1.37.0-20261227@sha256:d16d4ab825ef604cb42b0d7e7a1af926ce7ac779ff7715958169eaa6284d1a69` | `3.7.5` under a control plane<br>`3.5.6` alone, and the update to `3.5.7` | kube-proxy: the Kubernetes version<br>CoreDNS `v1.14.6`<br>konnectivity `v0.37.3`<br>Cilium `v1.20.6`:<br>`cilium@sha256:1c74d06a0214bb81b427a4b1f975834664348aad8519b0a1b070b90a0db6fee7`<br>`operator-generic@sha256:f921e4fa5085f5b9f4d58778e41abe523c67ddc06903968c28554506fb37ad6c` |
| [v0.1.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.1.0) | None. v0.1.0 has only the `Etcd` kind and builds no Kubernetes cluster. | None: v0.1.0 has no node pools. | `3.5.6`, and the update to `3.5.7` | None. |

The images of the add-ons come from `registry.k8s.io/kube-proxy`, `registry.k8s.io/coredns/coredns`,
`registry.k8s.io/kas-network-proxy/proxy-server` and `proxy-agent`, and `quay.io/cilium`. Only kube-proxy follows the
Kubernetes version of a cluster. The others change with a release of the operator only, and a Kubernetes upgrade keeps
them.

The node images are published by this repository and named by tag and digest. In the row "Unreleased", the image of
`v1.36.8` is the one that the end-to-end test of the upgrade starts from, and the one that joins a control plane of
`v1.37.0` as a node of the minor version before.

## Boot images of etcd members, and the management cluster

| Release | Boot images of etcd members | Management cluster |
|---|---|---|
| Unreleased | `quay.io/containerdisks/ubuntu:26.04@sha256:9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a`<br>Every week also `quay.io/containerdisks/fedora:45@sha256:4e905e6cdb66b93a82af98192452988c7f6777e67b7b2fdfd67598301ea4d759` | kind `v0.33.0` with `kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5`<br>KubeVirt `v1.10.0`, CDI `v1.66.1`, Calico `v3.33.1` |
| [v0.2.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.2.0) | `quay.io/containerdisks/ubuntu:26.04@sha256:9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a`<br>Every week also `quay.io/containerdisks/fedora:45@sha256:4e905e6cdb66b93a82af98192452988c7f6777e67b7b2fdfd67598301ea4d759` | kind `v0.33.0` with `kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5`<br>KubeVirt `v1.10.0`, CDI `v1.66.1`, Calico `v3.33.1` |
| [v0.1.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.1.0) | Fedora Cloud Base 37, `Fedora-Cloud-Base-37-1.7.x86_64.qcow2`, imported by URL from `archives.fedoraproject.org`. The tag pins no digest or checksum of it, so the exact image cannot be established. | kind `v0.33.0` with `kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5`<br>KubeVirt `v1.10.0`, CDI `v1.66.1`, Calico `v3.33.1` |

What the operator needs of the management cluster is in [Installing the operator](installation.md#what-the-operator-needs).
