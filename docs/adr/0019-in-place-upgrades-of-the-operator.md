# 0019. In-place upgrades of the operator

- Status: accepted
- Date: 2026-12-29

## Context

A user moves to a newer release of kubernetesimal by applying its `install.yaml` over the old one
([ADR 0002](0002-releases.md), `docs/user/installation.md`). The Pod of the operator is replaced, and the new operator
takes over every `Cluster`, `Etcd`, `ControlPlane`, and `NodePool` that the old one created. Nothing has promised so
far what happens to those clusters. The installation specification puts upgrading out of scope, and the user
documentation says that moving the operator with existing objects is not guaranteed. The specifications have
requirements for single past changes only: the members of an etcd cluster are kept when the operator is upgraded from
a version without `spec.bootImage` (ETCD-068), from a version that used etcdadm (ETCD-160), and from a version without
`spec.dataDisk` (ETCD-181).

Running a cluster for a long time needs more: a cluster must never have to be created again because a newer
kubernetesimal is installed ([#543](https://github.com/kkohtaka/kubernetesimal/issues/543)). The breakdown of M6
([#716](https://github.com/kkohtaka/kubernetesimal/issues/716)) makes this its first part, M6a, and asked the owner two
questions before anything is specified:

- **From which release is an upgrade guaranteed, and across how many releases?** The only release today is `v0.1.0`,
  which has the `Etcd` kind alone. The release that closes M5
  ([#662](https://github.com/kkohtaka/kubernetesimal/issues/662)) is the first one with the `Cluster` kind.
- **What may an upgrade restart?** The operator creates three kinds of things that run: virtual machines (the members
  of etcd and the nodes), the Pods of the control plane in the management cluster
  ([ADR 0006](0006-control-plane-as-pods-in-the-management-cluster.md)), and the add-ons in the workload cluster
  (kube-proxy, CoreDNS, the agents of the tunnel, and Cilium with
  [ADR 0017](0017-cilium-as-the-network-plugin-that-the-operator-installs.md)). A release that changes what the
  operator writes for one of them changes it in every cluster that exists.
  [#690](https://github.com/kkohtaka/kubernetesimal/issues/690) measured one such case: a release that changes only
  the ConfigMap of kube-proxy leaves the running kube-proxy with its old configuration.

The owner decided both on 2026-12-29 (D2 and D3 of #716). The experiment of
[#718](https://github.com/kkohtaka/kubernetesimal/issues/718) then replaced the operator under running clusters and
measured what happens today. This record writes down the decisions, the options that were not taken, and the
measurement.

## Options

### From which release, and how far (D2)

1. **From `v0.1.0`, the first release.** Every user of any release is covered. `v0.1.0` has none of the kinds that
   make up a cluster, so an end-to-end test from it can show that an etcd cluster is kept and nothing about a
   `Cluster`. The `ControlPlane`, `NodePool`, and `Cluster` kinds, which no release contains yet, could not be changed
   incompatibly any more before they are released once. The requirements for past changes (ETCD-068, ETCD-160,
   ETCD-181) and the code that keeps them would stay for as long as `v0.1.0` is supported.
2. **From any release to any later release.** A user upgrades once, whatever they run. The pairs of releases to test
   grow with every release, and one end-to-end test cannot cover them. Every change of what the operator writes would
   have to be handled from every older shape for good. A release of the operator may move Cilium by one minor version,
   and Cilium does not support skipping one (ADR 0017), so a user who skips releases of the operator could skip a
   minor version of Cilium.
3. **From the release that closes M5 to the next minor release only, one at a time.** One pair of releases is tested
   by every pull request: the previous release and the current build. Code that handles an older shape can be removed
   one minor release later. A user who is several releases behind applies each minor release in turn.

### What an upgrade may restart (D3)

1. **Nothing restarts.** No virtual machine, no Pod of the control plane, and no Pod of an add-on is replaced because
   of an upgrade. This is the least disturbance. A release could then never change an argument of the API server or
   the version of an add-on for a cluster that exists: a fix would reach only clusters that are created afterwards,
   and every cluster would stay as the release that created it left it. In the experiment, every upgrade to the head
   of `main` changed the arguments of the API server.
2. **The Pods of the control plane may roll, and the user restarts the add-ons** (the second option of #690). The
   operator writes the new configuration, and the release notes give the command that restarts the add-on. Nothing in
   the workload cluster restarts unless the user says so. Until then the cluster is in a mixed state, which #690 and
   #718 both measured: the nodes that exist run the old configuration, and a node that is added later runs the new
   one. Every release that changes a configuration needs a manual step, and a user who misses it keeps the old
   behavior without a sign of it.
3. **Virtual machines are never created again; the Pods of the control plane may roll; the add-ons may be replaced,
   one node at a time, also when only their configuration changed** (the first option of #690). A release takes
   effect in every cluster without a manual step. Each node restarts its add-ons once per release that changes them.

Replacing virtual machines because of an upgrade was not an option. A member of etcd or a node is replaced by a
rolling update that takes minutes for each machine, moves data or drains workloads, and needs room for one more
machine. Nobody who applies a manifest of the operator expects that.

## Decision

The owner decided on 2026-12-29:

- **D2: option 3.** Upgrades of the operator are guaranteed from the release that closes M5 (#662) to the next minor
  release only, one at a time. No release is skipped, and no end-to-end test starts from `v0.1.0`.
- **D3: option 3.** An upgrade of the operator never creates a virtual machine again. The Pods of the control plane
  may roll. The add-ons (kube-proxy, CoreDNS, Cilium, the tunnel) may be replaced one node at a time, also when only
  their configuration changed.

The specification of upgrades, `docs/specs/upgrade`
([#726](https://github.com/kkohtaka/kubernetesimal/issues/726)), turns both into requirements. This record does not
specify them.

### What the experiment measured

The experiment of #718 ran on 2026-12-29 in one throwaway virtual machine with the kind cluster
of the end-to-end tests. Each run let a cluster settle on an old build, applied the manifests of the head of `main`
(`cb773074`) with `kubectl apply`, and compared before and after. The full result is
[the comment on #718](https://github.com/kkohtaka/kubernetesimal/issues/718#issuecomment-8178948145).

| | Run 1 | Run 2 | Run 3 | Run 4 |
|---|---|---|---|---|
| Old build | `v0.1.0` | `58bbe8e4` (2026-12-26) | `e2e29516` (2026-12-28) | `e04c8801` (2026-12-29) |
| Objects | `Etcd`, 3 members | `Etcd` (3 members), `ControlPlane` (2 replicas) | the same, and a `NodePool` (2 nodes) with a Deployment of 4 Pods | one `Cluster`: 3 members, 2 replicas, 2 nodes, and the Deployment |
| VirtualMachineInstances with the same UID | 3 of 3 | 3 of 3 | 5 of 5 | 5 of 5 |
| `EtcdNode` objects, same name and UID | 3 of 3 | 3 of 3 | 3 of 3 | 3 of 3 |
| `WorkerNode` objects, same name and UID | – | – | 2 of 2 | 2 of 2 |
| `Node` objects, same name, UID, and boot ID | – | – | 2 of 2 | 2 of 2 |
| Pods of the workload cluster with a new UID or a restart | – | – | 0 of 12 | 0 of 12 |
| Rolls of the API server Deployment | – | 1 | 1 | 1 |
| Rolls of the controller manager and the scheduler | – | 0 | 0 | 0 |
| Failed requests of a client that asks about once a second | 0 of 435 | 0 of 216 | 0 of 176 | 0 of 292 |
| Failed requests of a client that asks 2.3 times a second on new connections | – | – | – | 2 of 601 |
| Time without a holder of the leader election Lease | 16.2 s | 18.6 s | 17.4 s | 20.6 s |
| From `kubectl apply` to the last old Pod of the API server stopped | – | 64 s | 77 s | 109 s |

What it shows for the decision:

- **D3 held in every run.** No virtual machine was created again, no member and no node was replaced, and no Pod of
  the workload restarted. The only things that were replaced were the Pod of the operator and, once per run and one
  at a time, the two Pods of the API server, because the new build writes more arguments.
- **The roll of the API server is not free today.** Two requests were refused in the second in which the last old Pod
  stopped: the container closes its port at once, while the Service still sends connections to it for a moment. A
  client that asks once a second usually misses the window.
- **The add-ons are not replaced yet.** In run 4 the ConfigMap of kube-proxy changed and the DaemonSet did not, so the
  nodes kept the old configuration and a node that was added later got the new one. This is the mixed state that D3
  ends.
- **Nothing guards that the virtual machines stay.** Both Deployment controllers find the set of a template by
  comparing templates. A release that writes a different template for the members of etcd or for the nodes of a pool,
  for example a new field with a value, replaces every member or node. No release tried did that, and no general
  requirement or test forbids it.
- **Certificates may be replaced because of an upgrade.** In run 2 the old build had issued certificates for longer
  than the new build allows, and the new operator replaced the certificates of all three members within two seconds.
  No request failed.

What has to be fixed or decided so that D3 keeps holding is listed in
[#730](https://github.com/kkohtaka/kubernetesimal/issues/730).

## Consequences

- **After the release that closes M5, a change of `v1alpha1` is compatible or waits for `v1beta1`.** An object that
  the previous release stored has to work with the next one. Until that release, the `ControlPlane`, `NodePool`, and
  `Cluster` kinds can still change freely, which is why the API is reviewed before it
  ([#717](https://github.com/kkohtaka/kubernetesimal/issues/717)).
- **A change that takes effect only inside a virtual machine does not reach a cluster that exists by the upgrade.**
  What a release changes in the setup of a member or of a node, for example a file that the operator writes into the
  guest or a command that it runs at the first boot, applies to machines that are created afterwards. A cluster that
  exists gets it with the next replacement that the user starts: a change of ETCD-060 for the members of etcd, and a
  change of the image for the nodes of a pool. ETCD-160 already does this for the members that etcdadm set up. Until
  then, a cluster can have machines of two shapes, and the operator has to work with both.
- **The operator has to write the same templates as the previous release** for the members of etcd and for the nodes
  of a pool, for the objects that the previous release stored. A change that has to alter a template needs a way to
  keep the machines that exist. The specification of upgrades states the rule, and a test in envtest with the stored
  objects of the previous release checks it for every pull request
  ([#729](https://github.com/kkohtaka/kubernetesimal/issues/729)).
- **The Pods of the control plane roll with many releases,** so a roll must not fail a request. The API server has to
  stop in a way that lets its Service take it out first (#730), and the specification says for which number of
  replicas the promise holds.
- **The add-ons restart on every node when a release changes them,** one node at a time. The operator has to replace
  them when only their configuration changed
  ([#727](https://github.com/kkohtaka/kubernetesimal/issues/727), #690), and to remove what a new release no longer
  creates. A user sees Pods of `kube-system` restart after an upgrade of the operator.
- **A user who is more than one minor release behind upgrades in steps,** and waits for the clusters to settle
  between two steps. A skipped release is not supported, and nothing detects it today.
- **The release notes carry part of the promise.** A release says which Pods of the control plane and which add-ons
  it replaces, what it leaves behind that can be deleted by hand, which of its changes reach a cluster only with the
  next replacement of its machines, and what a user has to do before or after the upgrade. The specification of
  upgrades says what exactly is required, and `docs/user` gets a page on upgrading
  ([#732](https://github.com/kkohtaka/kubernetesimal/issues/732)).
- **One pair of releases is tested.** The end-to-end test `TestOperatorUpgrade`
  ([#731](https://github.com/kkohtaka/kubernetesimal/issues/731)) installs the previous release, creates a `Cluster`,
  and applies the current build. The previous release is pinned in the repository and moves with every release. The
  test cannot exist before the release that closes M5 does.
- **Requirements for single past changes can be retired.** ETCD-068, ETCD-160, and ETCD-181 describe upgrades from
  builds older than the first guaranteed release. They stay until a revision of the etcd specification removes them;
  this record does not.
- **Upgrades from `v0.1.0` are outside the promise.** In run 1 an etcd cluster of `v0.1.0` was kept, and the etcd
  specification still requires it, but no end-to-end test will show it again.

### Not verified

The experiment did not cover the following, and the decision does not rest on them:

- A long-lived connection or a watch across the roll of the API server, and traffic inside the workload cluster
  during the upgrade.
- A control plane of one replica, more than one cluster, and a management cluster of more than one node.
- An upgrade while something is in progress: a member being set up, a node joining, a rollout, or a certificate that
  is due.
- A roll of all three Deployments of the control plane at once.
- Cilium, which the operator does not install yet, and an image and an `install.yaml` as a release publishes them:
  the builds were made from commits and loaded into kind.
- Whether etcd restarted when the certificates of run 2 were replaced.
