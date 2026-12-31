# 0024. Kubernetesimal stays independent of Cluster API

- Status: accepted
- Date: 2026-12-22, written down on 2026-12-31

## Context

[ADR 0007](0007-cluster-api-conformance.md) asked whether kubernetesimal becomes a provider of
[Cluster API](https://cluster-api.sigs.k8s.io). It did not answer: it kept the way open through M2 and M3 by taking
over conventions that cost nothing, and it put the answer into a new record before the start of M4, after an
experiment. This is that record.

The owner decided on 2026-12-22, as decision D1 of the breakdown of M4
([#495](https://github.com/kkohtaka/kubernetesimal/issues/495)). The decision and its reasons are in a
[comment on #452](https://github.com/kkohtaka/kubernetesimal/issues/452#issuecomment-7952631994). The record was
written nine days later, on 2026-12-31. It therefore has two parts that are kept apart:

- [Context](#context), [Options](#options), and [Decision](#decision) give the decision as it was taken, with what
  was known on 2026-12-22.
- [What is true on 2026-12-31](#what-is-true-on-2026-12-31) says what changed since, in this repository and in the
  projects the decision refers to.

The terms are those of ADR 0007: the **management cluster** is the cluster the operator runs in, and the **workload
cluster** is the cluster it creates.

### The experiment

The experiment is [#451](https://github.com/kkohtaka/kubernetesimal/issues/451), and its
[result](https://github.com/kkohtaka/kubernetesimal/issues/451#issuecomment-7934163940) has every number below.

- **What ran.** A `ControlPlane` of two replicas on an `Etcd` of three members, behind a Cluster API `Cluster`, with
  a MachineDeployment of one worker machine. The versions were Cluster API v1.15.1 (the core and the kubeadm
  bootstrap provider), cluster-api-provider-kubevirt v0.11.2, cert-manager v1.21.3, and Kubernetes v1.37.4.
- **Where.** In a virtual machine on the local dev machine, with 8 vCPUs and 16 GiB of memory, and the kind cluster
  of the end-to-end tests in it. ADR 0007 asked for a hosted runner, which has 4 cores and about 16 GiB. The
  experiment did not run there, because the bot cannot push workflows, and the result argues that the numbers of a
  runner would not change the decision.
- **The code.** A throwaway branch, `kkohtaka-ccbot/capi-probe-adapter`, that was never meant to be merged. A script
  outside the operator, the adapter, did what a provider would do.

**The result: a thin adapter was enough.** The worker machine joined with `kubeadm join`, its Node registered and got
its client certificate, and its Machine reached the phase `Running`. The Node stayed `NotReady` because the workload
cluster had no network plugin, which was not part of the experiment.

The three questions that ADR 0007 gave the experiment:

1. **What do the providers cost?**

   | Provider | Time to install | Memory, idle |
   |---|---|---|
   | cert-manager, which the others need for their webhooks | 21 s | 101 MiB |
   | The core of Cluster API | 9 s | 34 MiB |
   | The kubeadm bootstrap provider | 8 s | 25 MiB |
   | cluster-api-provider-kubevirt | 11 s | 15 MiB |
   | **Total** | **49 s** | **175 MiB** |

   With a cluster and one machine, the total stayed at 175 MiB. The memory available on the host fell by 620 MiB
   when the providers were installed. A run with three node machines leaves about 9 GiB on a runner
   ([#476](https://github.com/kkohtaka/kubernetesimal/issues/476)), so the cost is small. The worker's Node
   registered 145 s after the objects were applied, almost all of it pulling the image and booting the machine;
   `kubeadm join` itself took about 3 s.

2. **Does a machine of the KubeVirt provider reach a control plane that runs as Pods?** Yes, on the Pod network with
   the bridge binding, which the operator uses for its own machines. The guest resolved the name of the Service of
   the API server, and kubeadm validated the certificate against it.

3. **What does the control plane have to offer for `kubeadm join`?** Bootstrap token authentication in the API
   server, the bootstrap signer and the token cleaner in the controller manager, a controller manager that signs the
   certificates of kubelets with the cluster authority, and, in the workload cluster, the ConfigMaps and the RBAC
   objects that `kubeadm init` normally uploads. **A worker of kubernetesimal's own node pool needs exactly the
   same.** None of it depends on the answer to this record.

Two more findings carried weight:

- **The core of Cluster API accepted `ControlPlane` as it is.** It needed one contract label on the CRD and one
  ClusterRole. It read the endpoint, the replicas, the version, the initialization signal, and the condition
  `Available` as the contract describes them. No field had to be renamed, so the names that M3 chose after ADR 0007
  paid off. Not yet there for full conformance: the other replica counts and the `scale` subresource, which the
  contract asks of a control plane with replicas, `status.versions`, which it prefers to `status.version`, the type
  and the label of its Secrets, and an `Etcd` object that the control plane creates itself.
- **The released KubeVirt provider followed the `v1beta1` contract.** The CRDs of v0.11.2 carried no label for the
  `v1beta2` contract, and its infrastructure cluster reported `status.ready`, not
  `status.initialization.provisioned`. It worked with Cluster API v1.15 through the compatibility with `v1beta1`
  contracts, which Cluster API planned to end around April 2027. v0.11.2 was from March 2026, the last release then.

## Options

They are the options of ADR 0007, where each is described in full. Here is how they stood on 2026-12-22, with M3
built and the experiment done.

- **A. Stay independent, and take nothing from Cluster API.** Kubernetesimal builds node pools, a `Cluster`, and
  moving on its own. It depends on no contract. What M2 and M3 took over from Cluster API costs nothing, but nothing
  keeps it in place either.
- **B. Become a control plane provider now, for M4.** Worker machines are MachineDeployments of
  cluster-api-provider-kubevirt, and M4 builds no node pools. The experiment showed that this works and is cheap to
  run. It makes M4 depend on a provider that had not moved to the current contract in a release and had not released
  for nine months, and on a matrix of versions of Cluster API and two more providers. ADR 0007 leaned this way
  before the experiment.
- **C2. Provide only the etcd layer.** It gives up the goal of the roadmap and was listed in ADR 0007 for
  completeness. Nothing in the experiment speaks for it.
- **C3. Build M4 and M5 independently, and keep a Cluster API provider possible as a layer on top.** As option A for
  what is built now, but the conventions of ADR 0007 stay, and the provider is a thin layer over `ControlPlane` in
  the way of [Kamaji](https://github.com/clastix/kamaji), which has its own API and a provider in a separate
  repository. ADR 0007 described C3 as conforming in M5 and held against it that the node pools would be built
  first. The experiment changed that: see the second reason below.

Option C1 of ADR 0007 was to decide later. This record is that decision, so C1 is no longer an option.

## Decision

**Option C3, decided by the owner on 2026-12-22.**

- **In M4, kubernetesimal builds its own node pools.** Nothing of Cluster API is installed or required.
- **A Cluster API provider can be added later as a thin layer over `ControlPlane`,** as Kamaji does with its
  provider, and not before M5 is done. This record does not plan that layer and puts it into no milestone.
- **The contract fields that are cheap and backwards compatible wait for that layer:** the replica counts, the
  `scale` subresource, `status.versions`, and the contract label of the CRD.

The reasons, as the owner adopted them:

1. **The dependency is the risk, not the cost.** The providers cost 175 MiB and 49 s. But the released
   cluster-api-provider-kubevirt followed the `v1beta1` contract, which Cluster API planned to drop around April
   2027, and its last release was from March 2026. With option B, M4 would rest on it.
2. **Cluster API saves less than ADR 0007 expected.** A worker joined through Cluster API needs exactly what a
   worker of kubernetesimal's own node pool needs from the control plane. What conforming would save is the layer of
   machines, and this repository already has one, specified and tested, for etcd.
3. **It does not solve what is particular here.** Physical machines in M7 have no maintained provider for hosts that
   already exist, and moving a running control plane in M8 is outside what `clusterctl move` does (ADR 0007).
4. **The door stays open cheaply.** The core of Cluster API accepted `ControlPlane` with one label and one
   ClusterRole, and no field had to be renamed.

ADR 0007 said that the evidence leaned towards conforming at M4, and that the experiment was meant to confirm or
refute that. The experiment refuted the lean on the point that mattered: conforming was possible and cheap to run,
but it saved less and depended on more than expected.

## Consequences

- **Kubernetesimal builds Machines and a `Cluster` alone.** This is the cost that ADR 0007 names for staying
  independent: node pools, a `Cluster` kind, moving resources, and later what users expect around them, such as
  autoscaling and templates of clusters.
- **Users of Cluster API cannot use kubernetesimal from their tools** until the layer exists, and nothing promises
  that it will.
- **The conventions of ADR 0007 stay.** The fields of `ControlPlane` keep the names of the contract, the Secrets keep
  the format that Cluster API reads, and the status of a resource holds only what a controller can rebuild. They are
  what makes the layer thin. A change that breaks one of them makes the layer more expensive and should say so.
- **The breakdown of M4 followed from it.** Only the node pool issues of #495 exist because of this decision. The
  rest of M4, such as the signer of kubelet certificates and the objects that `kubeadm join` reads, would have been
  the same under option B.
- **ADR 0006 holds as written:** the node pools reuse the structure of the etcd layer.
- **ADR 0007 is not superseded.** It decided to defer, and this record makes the decision it deferred. Its status
  stays `accepted`.
- **To change this decision, write a new record.** A reason to look at it again would be a release of
  cluster-api-provider-kubevirt that follows the `v1beta2` contract, someone who wants the layer, or the choice in M7
  of how physical machines join. This record plans none of that work.

### What is true on 2026-12-31

In this repository:

- **M4 and M5 are done, and v0.2.0 is published.** The node pools exist (`NodePool` and its internal kinds, ported
  from the etcd layer), and so does a `Cluster` kind of kubernetesimal's own
  ([ADR 0016](0016-the-cluster-kind-and-what-it-owns.md)). The largest part that Cluster API would have replaced is
  built. So the decision now costs what is still to build, not what M4 and M5 were.
- **The layer is not planned.** The decision put it after M5, and M5 is done. No milestone of the
  [roadmap](../roadmap.md) and no issue holds it. It stays a possibility.
- **The fields that wait for the layer are still not there:** `ControlPlane` has no `scale` subresource, no
  `status.versions`, and no contract label on its CRD. The specifications of control planes, node pools, and
  clusters each say that nothing of Cluster API is installed, imported, or required.
- **A release exists now.** ADR 0007 noted that renaming Secrets or fields is cheap only before the first release.
  From v0.2.0 on, such a change is an incompatible change that the upgrade guarantee of
  [ADR 0019](0019-in-place-upgrades-of-the-operator.md) covers. The layer was shown to need no rename, but the type
  of the Secrets, which the contract asks for and which cannot be changed on an existing Secret, would now have to be
  met with copies.

In Cluster API and its KubeVirt provider, read on 2026-12-31:

- **The end of `v1beta1` is unchanged.** [Versions](https://cluster-api.sigs.k8s.io/reference/versions) says that
  the `v1beta1` contract is deprecated since v1.11 and that "in v1.16, April 2027 compatibility with the v1beta1
  contract will be considered EOL", and the same for serving the `v1beta1` API version. The
  [migration guide from v1.14 to v1.15](https://cluster-api.sigs.k8s.io/reference/releases/migrations/v1.14-to-v1.15)
  calls both dates tentative. The current contract is `v1beta2`. The
  [last release](https://github.com/kubernetes-sigs/cluster-api/releases) is still v1.15.1, the version of the
  experiment, and no v1.16 exists.
- **The contract of a control plane is unchanged in what this record uses.** The
  [contract](https://cluster-api.sigs.k8s.io/developer/providers/contracts/control-plane) still prefers
  `status.versions`, says that support for `status.version` "will be removed in the next Cluster API contract
  version", and asks for the replica counts and the `scale` subresource of a control plane that has a notion of
  replicas.
- **The KubeVirt provider has still not released.** Its
  [last release](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt/releases) is v0.11.2, from
  2026-03-03. That part of the first reason holds.
- **Its main branch is further than its release, and the decision did not know it.** The experiment measured the
  release. On the main branch of
  [cluster-api-provider-kubevirt](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt):
  - the CRDs carry the label of the `v1beta2` contract since pull request
    [#418](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt/pull/418), merged on 2026-12-15, a week
    before the decision;
  - `KubevirtCluster` and `KubevirtMachine` have `status.initialization.provisioned` next to `status.ready`
    (`api/v1alpha1`);
  - it builds against Cluster API v1.13.4 (`go.mod`), and the pull request that moves it to v1.15.0,
    [#430](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt/pull/430), is open;
  - the issue that asks for the `v1beta2` contract,
    [#390](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt/issues/390), is open.

  So support of the `v1beta2` contract is on the main branch of the provider, in no release, and not tried here:
  whether the main branch follows the contract with Cluster API v1.15 is not known. But the statement of the first
  reason that the provider "still follows the `v1beta1` contract" is true of its release and no longer of its source.
  **This weakens the first reason in part:** the risk that the provider is left behind when `v1beta1` ends is smaller
  than it looked on 2026-12-22. What remains of that reason is a provider with an API at `v1alpha1`, no release for
  ten months, and the matrix of versions. The other three reasons do not depend on it.
- **Kamaji's provider is unchanged.** The
  [last release](https://github.com/clastix/cluster-api-control-plane-provider-kamaji/releases) of its control plane
  provider is still v0.22.0, from November 2026.
