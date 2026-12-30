# 0022. With Cilium, host ports are served by the chained `portmap` plugin

- Status: accepted
- Date: 2026-12-30

## Context

[ADR 0017](0017-cilium-as-the-network-plugin-that-the-operator-installs.md) decided that the operator installs Cilium
in a workload cluster, with the kube-proxy of the operator kept (`kubeProxyReplacement: false`). It listed the full
conformance suite with Cilium under "Not tested". The first full run with the Cilium of the operator passed 461 of 462
tests, and the one that failed was the test of `hostPort`
([result](https://github.com/kkohtaka/kubernetesimal/issues/655#issuecomment-8219549119),
[issue #850](https://github.com/kkohtaka/kubernetesimal/issues/850)):

`[sig-network] HostPort validates that there is no conflict between pods with same hostPort but different hostIP and
protocol [LinuxOnly] [Conformance]`

The cause was read from the configuration then. It is measured now.

### What was measured

One person ran everything on 2026-12-30, once, in one throwaway virtual machine of 16 GiB and 8 vCPUs on the local dev
machine: a management cluster on kind (Kubernetes v1.37.0, Calico, KubeVirt), the operator built from `main` at
db04175a, and one `Cluster` object as `TestConformance` creates it: one etcd member, a control plane of two replicas
(v1.37.0), two nodes of the node image `v1.37.0-20261227` (Ubuntu 26.04.1, kernel 7.0.0-48, 1 vCPU), and Cilium
1.20.6. The numbers are single samples.

**The cause, on `main`.** The test alone (`E2E_CONFORMANCE_FOCUS`) failed again, in 56 seconds. On both nodes, with a
Pod that has `hostPort: 18080` running:

- `/etc/cni/net.d` holds one file, `05-cilium.conflist`, with one plugin, `cilium-cni`.
- The `nat` table of iptables has no rule for the port and no chain of a host port, and nothing listens on the port.
- `cilium-dbg status --verbose` says `KubeProxyReplacement: False`, `CNI Chaining: none`, and `HostPort: Disabled`.
- A connection to the port fails from the node itself, at its own address and at `127.0.0.1`, and from the other
  node. A NodePort of the same Pods answers.
- `/opt/cni/bin/portmap` is there, version 1.9.1, from the package `kubernetes-cni`, which the package of the kubelet
  depends on. Nothing calls it.

So nothing on a node handles a host port: the reading of the configuration was right. Cilium 1.20 has two ways to
serve host ports, [its replacement of kube-proxy](https://docs.cilium.io/en/v1.20/network/kubernetes/kubeproxy-free/)
and, without it,
[chaining with the `portmap` plugin](https://docs.cilium.io/en/v1.20/installation/cni-chaining-portmap/), and the
operator turns on neither.

**The ways.** Each was tried by building the operator with another rendering of the chart (`make cilium-manifests`
with one more value, not committed) and replacing the operator of the running cluster, so that the cluster changed
over as with a release. The same cluster ran `main`, then A, `main` again, B, and A again. On it ran, on each node:
a Pod with a host port, a client that asked a Service by its name once a second, a client that kept one TCP
connection open through the address of a Service, and a server behind a NetworkPolicy with one client that it allows
and one that it does not.

| | `main` | A: `cni.chainingMode: portmap` | B: `kubeProxyReplacement: true`, next to kube-proxy |
|---|---|---|---|
| The HostPort test alone | failed (56 s) | passed (28 s) | passed (21 s) |
| The smoke subset, 39 tests | not run here | 39 of 39 (3 min 57 s) | 39 of 39 (3 min 36 s); with the HostPort test added, 40 of 40 (4 min 0 s) |
| The rendered objects | 16 | the same 16; `cilium-config` gets `cni-chaining-mode: portmap` and `enable-host-legacy-routing: "true"` and loses `dnsproxy-enable-transparent-mode`; the checksum in both Pod templates | the same 16; `kube-proxy-replacement: "true"` and an empty `kube-proxy-replacement-healthz-bind-address`; the checksum in both Pod templates |
| Permissions in the workload cluster | | unchanged | unchanged |
| What serves the port | nothing | rules of iptables that `portmap` writes when a Pod is created | eBPF of the agent, as a service of the kind `HostPort` |
| The node image | | needs `/opt/cni/bin/portmap`; it has it | needs nothing more |
| Changing over: both agents replaced after the operator started | | 66 s | 66 s |
| Requests to a Service, one a second on each node, during the change | | none failed | none failed |
| An open TCP connection through a Service | | kept, on both nodes | cut on both nodes, 11 and 25 seconds after the last agent was ready |
| A Pod with a host port that ran before the change | | not reachable until it is created again | reachable without a restart |
| NetworkPolicy after the change | enforced | enforced: both clients without the label kept out on both nodes, both with it connect | the same |
| Anonymous memory of the agent, two nodes | 89 and 91 MiB | 91 and 96 MiB; 91 and 84 after the smoke subset | 113 and 102 MiB; 102 and 102 after the smoke subset |
| Services | kube-proxy | kube-proxy | both: Cilium reports ClusterIP, NodePort, LoadBalancer, externalIPs, and HostPort as its own, with the socket load balancer on, and the 111 rules of kube-proxy stay |

How to read the table:

- The memory of the cgroup of the agent moved between 114 and 330 MiB with the page cache and the time since its
  start, in all three forms, so only the anonymous memory is compared. The agents of A and B had just started.
- In A, `enable-host-legacy-routing: "true"` changes nothing: without the replacement of kube-proxy the agent already
  reports `Host: Legacy`. `dnsproxy-enable-transparent-mode` belongs to the proxy of DNS, which is off (`l7Proxy:
  false`).
- The times of the smoke subset differ by less than two runs of the same form usually do.

**More about A.**

- A node without `/opt/cni/bin/portmap` starts no Pod at all, except Pods on the network of the node: with the file
  moved away on one node, a Pod without any host port stayed in `ContainerCreating` with `failed to find plugin
  "portmap" in path [/opt/cni/bin]`. The node stayed `Ready`, its agent ready, and `AddonsReady` `True`. With the file
  back, the Pods started within 40 seconds.
- Going back from A to `main` cut nothing either, and left the rules of `portmap` on the nodes. When the Pod was
  created again after that, the rules still pointed at the address of the Pod that was gone, and stayed.
- Going from B to A cut no connection and failed no request. The Pods with a host port were unreachable again until
  they were created again.

**More about B.** A SYN packet sent from a Pod through a raw socket, which the socket load balancer does not see, to
the address of a Service was answered on both nodes. That stands in for a virtual machine in a Pod, whose connections
the socket load balancer does not see either. It is not a virtual machine.

**No smaller way exists.** The agent of 1.20.6 has no flag that turns on host ports alone (`cilium-agent --help`), and
the chart has no such value: it is the replacement of kube-proxy as a whole, or `portmap`.

## Options

1. **A. Chain `portmap`** (`cni.chainingMode: portmap`), kube-proxy unchanged. Cilium documents it for exactly this
   form. One value, three keys of one ConfigMap, no new object, no permission. Nothing that works today changes:
   Services stay with kube-proxy alone, and a cluster that exists changes over without a failed request or a cut
   connection. The price: a node has to bring the `portmap` binary, and one that does not starts no Pod, with nothing
   in the status that says why; host ports are rules of iptables, a second mechanism next to eBPF; a Pod with a host
   port that already runs has to be created again; and leaving the form again leaves rules behind.
2. **B. The replacement of kube-proxy next to the kube-proxy of the operator.** One value, no binary on the node, and
   Pods that already run get their host ports without a restart. The price: two implementations of Services on every
   node at once, which Cilium describes as working and warns about for a cluster that carries traffic, and which cut
   every open connection through a Service here; `AddonsReady` would report a kube-proxy that no longer carries the
   Services alone; about 10 to 20 MiB more memory of the agent; and the socket load balancer is on in every Pod, which
   is the setting that kept virtual machines from Services in the experiment of ADR 0017, there without kube-proxy.
3. **Replace kube-proxy entirely.** Host ports come with it. ADR 0017 names it a revision of its own: CP-160, CP-180,
   and CP-190 change, the rules of kube-proxy have to leave the nodes of a cluster that changes over, and the agents
   need another way to the API server than the Service `kubernetes`. Not tried here.
4. **Leave host ports unsupported** and name it as a known limitation. The full conformance suite never passes, which
   M5 asks for.

## Decision

The owner decided on 2026-12-30, on the measurements above:

1. **Option 1, A:** Cilium chains the `portmap` plugin (`cni.chainingMode: portmap`), and the kube-proxy of the
   operator stays as it is. B was not taken.
2. **The `portmap` binary on a node is a precondition of the specification, and nothing checks it in M5.** A check
   is [issue #852](https://github.com/kkohtaka/kubernetesimal/issues/852), for M7, when physical machines join.
3. **The smoke subset of the conformance tests gets the HostPort test,** with the implementation.

The reason for A is that it adds host ports and changes nothing else. ADR 0017 kept the kube-proxy of the operator as
the one implementation of Services, and A keeps that; B gives it up in fact, while the specification and the status
still say otherwise, and does so with the one measured harm of this experiment, the cut connections. What A costs is a
file on the node that the node image already has, and that every node built from the packages of the Kubernetes
project has.

When a later revision replaces kube-proxy (option 3), chaining is dropped again, and host ports become Cilium's own.
That revision has to deal with the rules of `portmap` on the nodes, as it has to deal with those of kube-proxy.

## Consequences

- **The specification of control planes is revised** ([#850](https://github.com/kkohtaka/kubernetesimal/issues/850)):
  the ConfigMap `cilium-config` gets the key (CP-203), host ports become requirements (CP-252, CP-253), and the
  `portmap` binary becomes a precondition of the nodes with `Cilium`.
- **A release with this change replaces the Pods of the agents once** in every workload cluster with `Cilium`, one
  node at a time (CP-207, CP-195). No release contains `ControlPlane` yet.
- **A node image has to keep `portmap`.** Nothing checks it: the check of a node before it joins (NP-020) does not
  look for it, and the contract of a node image does not name it. A node without it joins, stays `Ready`, and starts
  no new Pod. Issue #852 adds a check for M7.
- **A Pod with a host port that ran before the change is not reachable until it is created again.** No release
  contains `ControlPlane` yet, so this concerns only clusters built from `main`.
- **The smoke subset of the conformance tests gets the HostPort test,** so that a pull request shows such a gap. It
  took 21 to 28 seconds alone and added nothing measurable to the subset.
- **KubeVirt on a cluster of kubernetesimal (M7, M8).** Nothing changes against ADR 0017: the traffic of a virtual
  machine to a Service goes through the rules of kube-proxy, and the socket load balancer stays off, so
  `socketLB.hostNamespaceOnly` is still not needed. A host port of a Pod of KubeVirt would be one more rule of
  iptables. None of this was run with a virtual machine.

### Not tested

- KubeVirt on the workload cluster, in any form. The raw packet under B is a stand-in.
- A or B on a new cluster from the start: each was reached by changing a running cluster over. The agents were
  replaced with their image already on the node.
- The full conformance suite with A or B. The HostPort test and the smoke subset ran.
- More than two nodes, load, and how long a rule of `portmap` takes to appear with many Pods.
- A NetworkPolicy on a Pod with a host port: whether a connection through the host port is let in or kept out.
- SCTP, IPv6, and a host port inside the range of NodePorts.
- A node that is restarted with A: whether the rules come back with its Pods.
- B with `socketLB.hostNamespaceOnly: true`.
