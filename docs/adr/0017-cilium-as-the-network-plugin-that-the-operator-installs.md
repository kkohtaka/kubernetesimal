# 0017. The operator installs Cilium as the network plugin of a workload cluster, or none

- Status: accepted
- Date: 2026-12-28

## Context

Without a network plugin no node of a workload cluster becomes ready. Since M4 the operator installs kube-proxy,
CoreDNS, and the agents of the tunnel with the control plane, and the user installs the network plugin (D8 of
[#495](https://github.com/kkohtaka/kubernetesimal/issues/495)). The
[specification of control planes](../specs/controlplane/spec.md) names it as a precondition, "a network plugin that
the user installs", and says that the operator is tested with flannel `v0.29.0`. D8 left to M5 whether one resource
for a whole cluster includes a plugin.

M5 of the [roadmap](../roadmap.md) asks for one `Cluster` resource that creates a whole cluster, and its first exit
criterion is that one manifest creates a working cluster. With a plugin that the user installs, a `Cluster` is not
ready until the user acts in the workload cluster. This is D2 of the breakdown of M5
([#656](https://github.com/kkohtaka/kubernetesimal/issues/656)). The breakdown recommended that the operator installs
flannel. The owner asked first whether Cilium could be that plugin, and an experiment answered on 2026-12-28.

### What the operator does today

Read from the specification and from the code on 2026-12-28.

- **The add-on objects** are kube-proxy and CoreDNS (CP-160, CP-161) and the agents of the tunnel (CP-173). The
  operator builds them in Go as apply configurations (`controllers/controlplane/addons.go`) and writes them into the
  workload cluster with server-side apply, under the field manager of its reconciler, forcing ownership. It writes
  them again within one minute after one is deleted or a field that it writes is changed, and leaves the fields that
  it does not write (CP-190). None of them is read from a file.
- **CP-190 writes and never deletes.** CP-191 lets the operator delete only the objects of the control plane in the
  workload cluster. When a `ControlPlane` is deleted, the add-on objects stay in the etcd cluster (CP-192).
- **`AddonsReady`** (CP-180) reports kube-proxy on every node and one ready Pod of CoreDNS. When no node is ready, its
  message says that a network plugin may be missing (CP-181). It reports nothing else about a plugin.
- **Versions.** kube-proxy has the version of `spec.version`. CoreDNS and the konnectivity components keep the
  versions that a release of the operator pins, whatever `spec.version` is.
- **Addresses.** The controller manager gives each node a `/24` of `spec.podCIDR` in its `Node` object (CP-114).
- **Releases.** The only release, v0.1.0, has `Etcd` and neither `ControlPlane` nor `NodePool`.

### What the experiment measured

One person ran everything on 2026-12-28, each configuration once or twice. The numbers vary from run to run, and no
number here is a mean.

**Conditions.** A virtual machine of 8 vCPU and 16 GiB as the host. In it a management cluster on kind (Kubernetes
v1.37.0) with Calico v3.33.1 (IP-in-IP) and KubeVirt v1.10.0, as the end-to-end tests have it, and the operator built
from `main` at aec29cc5. On it a cluster of the operator: an `Etcd` of one member (3.7.5), a `ControlPlane` of two
replicas (v1.37.0), and a `NodePool` of two nodes of the node image (Ubuntu 26.04.1, kernel 7.0.0-48, 1 vCPU,
1.85 GiB of allocatable memory). The plugin was installed once the control plane was available, with `helm` and
`kubectl`, and the node pool was created after it.

**Versions.** Cilium 1.20.6 from the chart `cilium-1.20.6.tgz` (SHA-256 `f7039072…750d46a`), the stable release of
that day, with the images pinned by digest. flannel `v0.29.0`, the manifest that the tests pin, with the backend
`vxlan`.

**The values of Cilium.** "Kept" is the form that this record decides:

```yaml
routingMode: tunnel
tunnelProtocol: vxlan
ipam: {mode: kubernetes}
kubeProxyReplacement: false
envoy: {enabled: false}
l7Proxy: false
hubble: {enabled: false}
operator: {replicas: 1}
```

The first four lines alone are "the defaults" below: Envoy, Hubble, and two replicas of the Cilium operator stay.
`ipam.mode: kubernetes` is needed: the default mode of Cilium hands out addresses from `10.0.0.0/8`, whatever
`spec.podCIDR` says.

| | Cilium 1.20.6 | flannel `v0.29.0` |
|---|---|---|
| Works on a cluster of the operator | Yes, at the first try, with the four lines. The MTU was found by itself | Yes, unchanged |
| From the registration of a node to `Ready` | 90 s | 20 s |
| From the registration to `AddonsReady` `True` | 119 s | 33 s |
| Pulling the image of the agent, on the nodes | 37 to 66 s, 256 MB | 6 to 8 s, 36 MB |
| Largest packet that passes between Pods on two nodes (NIC of the guest: 1480) | 1430 bytes | 1430 bytes |
| Smoke subset of the conformance tests, 38 tests | 38 of 38 in four runs: the defaults, the form kept, and twice with Cilium in place of kube-proxy | 37 of 38, then 38 of 38 |
| Available memory of a node, idle | 1166 and 1242 MiB | 1395 and 1424 MiB |
| Lowest available memory of a node during the smoke subset | 797 and 991 MiB (the form kept: 848 and 1022) | 915 to 954 MiB |
| Memory of the plugin on a node, its cgroup | Agent 280 to 403 MiB, up to 438 under the smoke subset; Cilium operator 30 to 42 | 8 to 9 MiB, up to 29 |
| CPU of the plugin on a node of 1 vCPU | 22 to 27 ms a second idle, 43 to 101 under the smoke subset | 9 to 12 ms a second |
| Images, compressed | 257 MB, and 37 MB for the Cilium operator | 36 MB and 6 MB |
| Disk of a node | 1.55 GB of images, 2.3 GB free on `/` | 0.28 to 0.36 GB of images, 3.9 to 4.0 GB free |
| A NetworkPolicy that allows one client | Enforced, on the same node and on another | Accepted and not enforced |
| What is installed | 18 objects, 45 KB (25 objects and 69 KB with the defaults), and ten CustomResourceDefinitions that the Cilium operator creates at run time | 6 objects, 4.5 KB |

How to read the table:

- The memory of the cgroup includes the page cache and the maps of eBPF and moved a lot; the anonymous memory of the
  agent was 79 to 93 MiB. The agent of the form kept was measured right after a restart (185 to 245 MiB), which is
  not the same condition. The script that took the samples used about 48 ms of CPU a second itself.
- With the defaults, Envoy adds a DaemonSet (12 to 27 MiB idle, an image of 92 MB) and Hubble two Secrets.
- The time to `Ready` is mostly the pull of the image, on a host where images were not cached. It was not measured
  with the image present.
- The one failure with flannel was a test of admission webhooks that got "connection refused" from the address of
  its Service. It passed when run alone, and it failed once more in a run with Cilium on a management cluster with
  Cilium (37 of 38). It does not look like a matter of the plugin.

**Cilium in place of kube-proxy** worked too, and passed the smoke subset with and without kube-proxy next to it. But
the operator put a deleted DaemonSet `kube-proxy` back after 12 seconds, as CP-190 says, and `AddonsReady` is `False`
while a node has no Pod of it. The rules of iptables that kube-proxy wrote stayed on the nodes after its Pods were
gone.

**A management cluster with Cilium.** A second management cluster on kind ran Cilium 1.20.6 with native routing and
in place of kube-proxy, with KubeVirt v1.10.0. A Pod reached the SSH port of a virtual machine on the same node and
on another, and a virtual machine reached Pods, with the bridge binding and with masquerade. A virtual machine
reached no Service and no cluster DNS, until `socketLB.hostNamespaceOnly: true` was set and the agents were
restarted. Before that, the members of an `Etcd` were not set up, because their virtual machines resolved no name.
After it, an `Etcd` of three members, a `ControlPlane`, and a `NodePool` of three nodes became ready, with Cilium in
the form kept in the workload cluster: Cilium on top of Cilium.

**What an installer of Cilium has to handle:**

- The chart does not restart the agents when only their ConfigMap changes (`rollOutCiliumPods: false`). The setting
  above had no effect until they were restarted.
- The form kept rendered to the same bytes each time. The defaults did not: Hubble's certificates are generated at
  each rendering.
- Cilium supports an upgrade from one minor version to the next only.
- No value depends on the cluster: with `ipam.mode: kubernetes` Cilium reads the range of each node from its `Node`
  object.
- The node image needed no change: its kernel and its modules have what Cilium asks for.

**Kubernetes versions.** Cilium adds a new Kubernetes minor to the versions that it tests with its own next minor,
not with a patch release: 1.20.0 and 1.20.6 both name 1.33 to 1.36. For Kubernetes 1.30 to 1.36 that was 55 to 224
days after the release of the Kubernetes minor. v1.37, released on 2026-08-26, is not in the range of a released
Cilium on 2026-12-28, 124 days later. The experiment ran on v1.37.0 and saw no warning and no failure. flannel has
no such list, uses only the core API, and has a release about every month.

## Options

**Who installs the plugin** (D2 of #656):

1. **The user, as today.** No work. A `Cluster` is not ready until the user acts, getting started keeps a step that
   applies a manifest of a third party, and "one manifest" means one manifest for the management cluster.
2. **The operator installs flannel, or none** (`Flannel` and `None`), the recommendation of the breakdown. The
   cheapest plugin to own: 6 objects, a few MiB a node, 20 s to `Ready`, and nothing to wait for with a new
   Kubernetes minor. It needs one value of the cluster, `spec.podCIDR`. No NetworkPolicy, and another plugin than
   the one of the cluster that is to host kubernetesimal.
3. **The operator installs Cilium, or none** (`Cilium` and `None`). The price is in the table: per node about 180 to
   260 MiB of memory, 1.2 GB of disk, and 70 s; three times the objects; upgrades one minor at a time; and a range of
   tested Kubernetes versions that lags behind Kubernetes. It gives NetworkPolicy and the same plugin in the clusters
   that kubernetesimal makes as in the one that hosts it.
4. **Both** (`Cilium`, `Flannel`, and `None`). Two add-ons to pin, to upgrade, and to run the conformance tests with,
   for a choice that `None` already leaves to the user.
5. **A general way to apply any manifest to the workload cluster,** like ClusterResourceSet of Cluster API. The
   largest: order, updates, deletion, and permissions have to be designed from nothing. The Cluster API Add-on
   Provider for Helm does this, and needs the layer of Cluster API, which kubernetesimal does not have (D1 of #495).

**How the operator installs Cilium:**

- A. **Manifests rendered from the pinned chart, kept in the operator.** `helm template` runs when the version is
  changed, not in the operator. 18 objects and 45 KB in the form kept. They are written like the other add-ons
  (CP-190), and the operator gets no new dependency. The operator has to do itself what Helm does at an upgrade:
  remove objects that are gone, and restart the agents.
- B. **The Helm SDK in the operator,** with the chart embedded. Measured on `main`: 47 more modules in `go.mod`
  (`k8s.io/kubectl`, `cli-runtime`, `apiserver`, oras, kustomize, among others), and a manager binary of 79 MiB
  instead of 72 MiB. Helm keeps the state of a release in Secrets of the workload cluster and does not put back what
  a user changed, so it is a second mechanism next to CP-190. The versions of the Kubernetes libraries of the
  operator would follow those of Helm.
- C. **An operator of Cilium.** There is none that is maintained: `cilium/cilium-olm` is archived, the Cilium
  operator does not install the agents, and `cilium install` uses the Helm SDK.

**kube-proxy:** keep the one of the operator, or let Cilium replace it. Replacing it works, and needs a revision of
the specification: CP-160 writes kube-proxy always, `AddonsReady` requires it (CP-180), CP-190 puts it back, and the
Background assumes that no second kube-proxy runs. Something has to remove the old rules from the nodes of a cluster
that changes over.

**Kubernetes versions:** wait until a release of Cilium names a Kubernetes minor as tested, which was 55 to 224 days;
or move when kubernetesimal's own conformance run passes.

## Decision

The owner decided on 2026-12-28.

1. **A `ControlPlane` has a required field for the network plugin, without a default, with the values `Cilium` and
   `None`** (option 3). With `Cilium` the operator installs Cilium. With `None` the user installs a plugin of their
   own, flannel included. `Flannel` as a third value was offered and not taken. The reason: kubernetesimal aims at
   hosting itself ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)), the owner's host cluster runs
   Cilium, and the clusters that kubernetesimal makes should use the same plugin. This replaces the recommendation of
   the breakdown, `Flannel` and `None`.
2. **Kubernetesimal does not wait until Cilium officially supports a Kubernetes minor version.** It moves to a new
   minor when its own full conformance run passes with it. The known price: outside the range that Cilium tests, a
   fix by Cilium may come late. v1.37 is outside that range today.

The form that the owner was shown with these questions, and that the specification is drafted from:

- **Option A:** manifests rendered from the pinned chart and kept in the operator, written as add-on objects.
- **The values kept above:** VXLAN, addresses from the range of each node, no Envoy, no Hubble, one replica of the
  Cilium operator.
- **The kube-proxy of the operator stays.** CP-160, the reason `KubeProxyNotReady` of CP-180, and CP-190 do not
  change. Replacing kube-proxy can be a revision of its own later.
- **The `Cluster` kind passes the value on** to the `ControlPlane` that it creates
  ([ADR 0016](0016-the-cluster-kind-and-what-it-owns.md)). With `None`, a `Cluster` stays not
  ready until the user installs a plugin, on purpose.
- **No release before the field and the installation are on `main`,** because `ControlPlane` gets a required field.

The name of the field, whether it can be changed, and whether `AddonsReady` reports the plugin are for the revision of
the specification ([#675](https://github.com/kkohtaka/kubernetesimal/issues/675)).

## Consequences

- **The API.** `ControlPlane` gets a required field, and `Cluster` one. No release contains either kind, so no user
  is broken, as long as no release is made in between. `make api-check` still reports it against `main`, and
  `docs/api-breaking-changes.md` records it.
- **The specification of control planes is revised** (#675): the precondition "a network plugin that the user
  installs" and the limitation that nodes become ready only once the user acts hold for `None` only; the objects of
  Cilium join the add-on objects; the permissions of its ServiceAccounts in the workload cluster are listed. New
  preconditions for `Cilium`: the nodes pull its images from `quay.io`, their kernel has what Cilium needs, they have
  the memory and the disk, and the network between the nodes carries its tunnel (UDP 8472) and its health checks
  (TCP 4240 and ICMP).
- **The operator needs what CP-190 does not have:** removing an object that a new version no longer has, and
  restarting the agents when their configuration changes. The CustomResourceDefinitions that the Cilium operator
  creates are not the operator's. The rendering has to be reproducible from the pinned chart, the pinned images, and
  the values, so that a change of version is read as a diff of manifests
  ([#676](https://github.com/kkohtaka/kubernetesimal/issues/676)).
- **A node needs more.** Of the 1.85 GiB of a node of the experiment, about 180 to 260 MiB go to the plugin, and
  1.2 GB of its disk. A node takes about a minute longer to become ready where its images are not cached.
- **Kubernetes versions.** The scheduled full conformance run
  ([ADR 0011](0011-scheduled-conformance-run-on-a-self-hosted-runner.md)) becomes the gate for a new minor, so it
  has to run with the Cilium that the operator installs. Kubernetesimal may ship a combination that Cilium does not
  list as tested, and says so in its documentation.
- **M6, upgrades.** A release of the operator may move Cilium by at most one minor, and a user who skips releases of
  the operator may skip a minor of Cilium, which Cilium does not support. The order of an upgrade (#543) has to take
  this in, with what Cilium asks for before an upgrade. An upgrade of Kubernetes and one of Cilium are two steps.
- **M7, physical machines and KubeVirt on the cluster.** Physical machines that join have to meet what Cilium needs
  of a kernel; the node image does. With the kube-proxy of the operator kept, the traffic of a virtual machine to a
  Service goes through the rules of kube-proxy, so `socketLB.hostNamespaceOnly` should not be needed. That is
  reasoned from the experiment on the management cluster, not tested. The setting is needed only where Cilium
  replaces kube-proxy, and a later revision that replaces kube-proxy has to set it for KubeVirt.
- **M8, self-hosting.** The cluster that hosts kubernetesimal can then run the Cilium that the operator installs.
  Cilium in a workload cluster on top of Cilium in the management cluster worked. A management cluster whose Cilium
  replaces kube-proxy needs `socketLB.hostNamespaceOnly: true`, or the operator cannot set up etcd members; the
  installation page for users should say so. The nodes pull the images of Cilium from outside, which "nothing is
  downloaded at boot" of M8 has to cover.
- **The tests.** The end-to-end tests install flannel today. The owner decided on 2026-12-28 that all of them move to
  `Cilium` and that flannel leaves the repository, with #676. Keeping flannel in the test of node pools, as a test of
  `None`, was offered and not taken.
- **flannel stays possible** through `None`, without a test of kubernetesimal behind it: envtest shows only that the
  operator then installs no plugin.

### Not tested

- The operator writing the manifests of Cilium: `helm` and `kubectl` applied them.
- The full conformance suite with Cilium. Only the smoke subset ran.
- An upgrade of Cilium (1.19 to 1.20, 1.20 to 1.21, a patch) and a rollback.
- A cached image, load over hours or days, throughput and latency, more than three nodes.
- KubeVirt on a cluster that kubernetesimal built, with any plugin, and KubeVirt with Cilium in place of kube-proxy
  there.
- A management cluster with NetworkPolicies that close UDP 8472 or TCP 4240 between the virtual machines.
- Geneve, IPv6, native routing in the workload cluster, Hubble relay and its UI, the connectivity test of
  `cilium-cli`.
- The largest packet with Cilium on top of Cilium, where the NIC of the guest has 1500 bytes.
- An `Etcd` on a management cluster with flannel.
- The owner's host cluster: it was neither read nor changed. This record knows of it only that it runs Cilium.
