# 0007. Conformance to Cluster API is decided before M4, and kept possible until then

- Status: proposed
- Date: 2026-12-13

## Context

Kubernetesimal has its own API and its own controllers for everything it builds. The roadmap continues that way:
M3 adds resources for the control plane, M4 adds node pools, M5 adds a `Cluster` resource that owns all of it, and
M8 moves resources between clusters ([roadmap](../roadmap.md)).

[Cluster API](https://cluster-api.sigs.k8s.io) is the project of SIG Cluster Lifecycle that defines such an API for
any infrastructure. It has a `Cluster` resource, Machines and MachineDeployments, a command that moves resources
between management clusters, and contracts that let separate providers supply the parts. The question is whether
kubernetesimal should be one of those providers, and if so, when.

The question has to be asked now for two reasons. M2 redesigns the PKI, and Cluster API has conventions for the
Secrets that hold certificates and kubeconfigs. M3 defines the API of the control plane, and Cluster API has a
contract for exactly that resource.

In this record, the **management cluster** is the cluster the operator runs in, and the **workload cluster** is the
cluster it creates.

### What Cluster API asks of a provider

The facts below were read from the documentation of Cluster API v1.15.0, released on 2026-12-08, and from the
repositories of the providers, on 2026-12-13.

- A `Cluster` refers to an infrastructure cluster, such as a `KubevirtCluster`, and to a control plane. Worker
  machines are MachineDeployments, and each machine is made by an infrastructure provider and set up by a bootstrap
  provider. The provider types are infrastructure, bootstrap, control plane, IPAM, add-on, and runtime extension.
  There is no provider type for etcd.
- The current contract version is `v1beta2`. Compatibility with the `v1beta1` contract is planned to end with
  v1.16 in April 2027.
- The contract of a [control plane provider][control-plane-contract] has few mandatory rules: the resource is
  namespaced, it reports `status.initialization.controlPlaneInitialized`, and the provider keeps a Secret
  `<cluster>-kubeconfig` of the type `cluster.x-k8s.io/secret`, with the kubeconfig under the key `value` and a
  label that names the cluster. A client certificate in that kubeconfig has to be short-lived and renewed.
- The other rules are optional. A provider that supplies the endpoint of the API server writes it to
  `spec.controlPlaneEndpoint`. A provider that manages certificates stores them as Secrets `<cluster>-ca`,
  `<cluster>-etcd`, `<cluster>-proxy`, and `<cluster>-sa`, with the same type and label, and the certificate and
  key under `tls.crt` and `tls.key`. The rules about Machines apply only to a control plane whose instances are
  Machines. The rules for `clusterctl` are needed only to be installed and moved by it.
- For etcd that the control plane provider does not run, the kubeadm providers expect a Secret `<cluster>-etcd` with
  the certificate of the authority and a Secret `<cluster>-apiserver-etcd-client` with a client certificate and key.
  Their documentation says that Cluster API cannot manage any aspect of such an etcd cluster.
- `clusterctl move` moves the `Cluster` and what is linked to it to another management cluster, and pauses
  reconciliation in the source first. Its documentation says that it was designed for moving from a temporary
  bootstrap cluster, that this is the only case its end-to-end tests verify, and that the status of objects is never
  restored, so a status must be something a controller can rebuild.

### The providers this record refers to

- [cluster-api-provider-kubevirt](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt) makes machines
  out of KubeVirt virtual machines. Its API is `v1alpha1`. Its last release is v0.11.2, from March 2026, which
  declares the `v1beta2` contract, and its repository had commits in December 2026. Its FAQ names two things a user
  has to handle: the network plugin of the workload cluster can conflict with the one of the management cluster, and
  a virtual machine gets another address when it restarts unless the network plugin keeps addresses stable.
- [Kamaji](https://github.com/clastix/kamaji) runs control planes as Pods in a management cluster. It has its own
  API, and a control plane provider for Cluster API in a
  [separate repository](https://github.com/clastix/cluster-api-control-plane-provider-kamaji), whose last release is
  v0.22.0, from November 2026. That provider lists cluster-api-provider-kubevirt as supported. The combination
  needs the `KubevirtCluster` to be marked as managed by Kamaji, because the KubeVirt provider otherwise creates a
  load balancer for control plane machines that do not exist. Worker machines join with the kubeadm bootstrap
  provider. Kamaji keeps the data of its control planes in a datastore that is given to it, which can be an etcd
  cluster.
- For machines that already exist, the list of providers has Bring Your Own Host, whose last release is from
  November 2023, and others such as Metal3, which provisions bare metal and is active.
- etcdadm, the tool the etcd layer uses today, is archived upstream. A Cluster API controller that was built on it
  has no release on GitHub.

### What kubernetesimal has

- The etcd layer, specified and tested: etcd in KubeVirt virtual machines, with a certificate authority per `Etcd`
  object in the Secret `ca-<name>`, a client certificate in `api-client-<name>`, both with `tls.crt` and `tls.key`,
  and references to them in the status of the `Etcd` object
  ([etcd specification](../specs/etcd/spec.md), ETCD-010 to ETCD-013).
- No release yet. Names of Secrets and fields of the API can still change without breaking a user.
- A proposal, not yet decided, that the control plane of M3 runs as Pods in the management cluster and that the
  Pods are not part of the contract of the M3 resources
  ([ADR 0006, proposed in #406](https://github.com/kkohtaka/kubernetesimal/pull/406)).
- The final goal of self-hosting ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)), which needs
  physical machines as nodes in M7 and moving resources in both directions in M8.
- End-to-end tests on GitHub-hosted runners with four cores and about 16 GiB of memory. With three etcd members
  running, 11.4 GiB are available ([ADR 0003](0003-end-to-end-tests-on-hosted-runners.md), and a run on `main` on
  2026-12-13).

## Options

### A. Stay independent

Kubernetesimal keeps its own API for everything, as the roadmap says today, and takes nothing from Cluster API.

- **M2:** The PKI is designed freely. Secrets keep names derived from the `Etcd` object.
- **M3:** The resources of the control plane have whatever shape their specification gives them.
- **M4:** Kubernetesimal builds node pools, how nodes join, and what the guests need for it.
- **M5:** Kubernetesimal defines its own `Cluster`.
- **M7 and M8:** Kubernetesimal builds how machines it did not create join, and how resources move between clusters.
- **End-to-end tests:** Only what kubernetesimal needs is installed. This is the smallest setup.
- The project depends on no contract that changes under it, and every part can be shaped for the self-hosting goal.
- Everything Cluster API already has is built again: Machines, a `Cluster`, moving, and later what users expect
  around them, such as autoscaling and templates of clusters. Users of Cluster API cannot use kubernetesimal without
  leaving their tools.

### B. Become a control plane provider, from M3 on

The resource of M3 implements the contract of a control plane provider. A workload cluster is a Cluster API
`Cluster`. Worker machines are MachineDeployments of cluster-api-provider-kubevirt, set up by the kubeadm bootstrap
provider.

- **M2:** The PKI follows the conventions: Secrets named after the cluster, with the type and label of Cluster API.
  The etcd authority becomes `<cluster>-etcd`. Since no etcd provider type exists, the `Etcd` object is created and
  owned by the control plane resource, or stays outside of what Cluster API sees.
- **M3:** The specification of M3 is written against the contract. Its end-to-end tests install the core of Cluster
  API, because a control plane resource acts for a `Cluster` that owns it. The control plane also has to offer what
  `kubeadm join` reads from a cluster, since that is how the worker machines of M4 join.
- **M4:** Node pools are not built. The Deployment, Set, and Node structure stays specific to etcd. Kubernetesimal
  takes on the limits of the KubeVirt provider instead: an API at `v1alpha1`, its images, and its handling of
  addresses and network plugins.
- **M5:** The milestone mostly goes away, because `Cluster` exists. One cluster is then about six objects, or one
  with a ClusterClass, which needs a template resource from the control plane provider.
- **M7:** Physical machines join through an infrastructure provider for existing hosts. Which one is open: the
  obvious candidate has had no release since 2023.
- **M8:** `clusterctl move` moves the resources. It does not move a running control plane: when the objects leave
  the management cluster, the Pods there go away, and the cluster they served has to host them itself. That is the
  hard part of M8, and it stays to be solved. Moving back to a management cluster is outside what `clusterctl move`
  is tested for.
- **End-to-end tests:** The core of Cluster API, the kubeadm bootstrap provider, and the KubeVirt provider are
  installed in every run, from M3 or M4 on. Their cost in memory and time on the runner was not measured. Worker
  machines are virtual machines either way.
- Users get the tools of Cluster API. Kubernetesimal builds less from M4 on.
- The project takes on a contract that moves: one contract version is ending while this is written. It also has to
  support a matrix of versions of Cluster API and of two other providers.
- With this option kubernetesimal offers what Kamaji with the KubeVirt provider offers today, except for etcd in
  virtual machines and the self-hosting goal. That is a reason to ask what the project is for before choosing it.

### C. Something partial

Three variants were considered.

**C1. Conform later, and keep the way open.** Kubernetesimal stays independent in M2 and M3, but takes over the
conventions of Cluster API where they cost nothing, so that a control plane provider can be added later as a thin
layer. Whether to add it is decided before M4 starts, with a working control plane to try it on. Kamaji is built
this way: its own API, and the provider for Cluster API in a separate repository.

- **M2:** One Secret per authority, with the certificate and key under `tls.crt` and `tls.key`, as today. The
  design does not rely on the names of the Secrets being derived from the `Etcd` object, so that Secrets named
  after a cluster can be added or adopted later.
- **M3:** The resources of the control plane have the fields the contract asks for, under the names it uses: the
  endpoint, the version, the replicas, and a signal that the control plane accepts requests. The administrator's
  kubeconfig is a Secret with the kubeconfig under one key. Nothing of Cluster API is installed or imported.
- **M4:** Depends on the decision. If kubernetesimal conforms, M4 is as in option B. If not, as in option A.
- **M5, M7, M8:** As in option B or A, by the same decision.
- **End-to-end tests:** As in option A until the decision.
- Everywhere: the status of a resource holds only what a controller can rebuild, because both `clusterctl move`
  and any move of M8 need that.

**C2. Provide only the etcd layer.** Kubernetesimal narrows to etcd clusters in virtual machines, offered as
external etcd to control planes that others run, such as the kubeadm control plane provider or Kamaji. M3 to M8 are
dropped. The only convention to meet is the pair of Secrets for external etcd. This gives up the goal of the
roadmap and of #403, so it is listed for completeness.

**C3. Conform in M5 only.** Kubernetesimal builds M3 and M4 on its own and maps its own `Cluster` to Cluster API
afterwards. This decides after the node pools of M4 are built, which is the largest part that Cluster API would
have replaced.

| | A. Independent | B. Provider from M3 | C1. Decide before M4 |
|---|---|---|---|
| M2 PKI | Free | Names, type, and label of Cluster API | Format of Cluster API, names left open |
| M3 control plane | Free | Written against the contract | Fields named as in the contract |
| M4 node pools | Built | Replaced by the KubeVirt provider | By the decision |
| M5 `Cluster` | Built | Replaced by Cluster API's | By the decision |
| M7 physical machines | Built | A provider for existing hosts, open | By the decision |
| M8 moving resources | Built | `clusterctl move`, plus the control plane | By the decision |
| End-to-end tests | Smallest | Three more providers installed, not measured | Smallest until the decision |
| Dependencies | None | Cluster API, two providers, kubeadm | None until the decision |

## Decision

Proposed: **option C1**. Kubernetesimal does not become a Cluster API provider in M2 or M3. It takes over the
conventions listed under C1, and the question of conforming is decided in a new record before M4 starts, after an
experiment that runs the control plane of M3 as a control plane provider with cluster-api-provider-kubevirt on a
hosted runner. The owner decides, and merging this record with the status `accepted` is the decision.

The reasons, in the order of their weight:

1. **What Cluster API would replace starts in M4, not in M3.** Its Machines replace the node pools of M4, its
   `Cluster` replaces the one of M5, and `clusterctl move` covers part of M8. For M2 and M3 it replaces nothing: it
   has no provider type for etcd, and a control plane provider still has to build the control plane. So the decision
   is needed before M4, and deciding it earlier buys nothing.
2. **The contract is small enough to meet later.** Its mandatory rules are a namespaced resource, one field of
   status, and one Secret. It does not ask for Machines, so a control plane as Pods fits. If M3 names its fields
   as the contract does, adding the provider later is a thin layer, as Kamaji shows.
3. **Conforming in M3 puts three dependencies under a milestone that has one capability to show.** The end-to-end
   test of M3 is `kubectl get namespaces` against an API server. With option B it would need the core of Cluster
   API from the start, and a contract version that is ending while this is written.
4. **The decision can then rest on measurements.** What the providers cost on the runner, whether worker machines
   of the KubeVirt provider reach a control plane as Pods on the network the operator uses, and what the control
   plane has to offer for `kubeadm join` are things an experiment answers and reading does not.
5. **Staying independent forever is the expensive path.** Option A builds Machines, a `Cluster`, and moving alone.
   That may still be right for the self-hosting goal, but it should be chosen knowing the cost, not by default.

As things stand, the evidence leans towards conforming at M4: most of what M4 and M5 plan exists in Cluster API,
and what is particular to kubernetesimal is etcd in virtual machines, the control plane on top of it, and
self-hosting. This lean is not part of the proposal. It is what the experiment before M4 is meant to confirm or
refute.

### How this fits ADR 0006

ADR 0006 is proposed, not decided. This record does not depend on its outcome, but the two interact.

- **Pods in the management cluster fit Cluster API.** The contract does not require the control plane to be made of
  Machines, and two listed control plane providers run control planes as Pods. Nothing in ADR 0006 closes the way
  to option B.
- **The contract is a contract without Pods.** ADR 0006 says that the M3 resources expose what a client needs (the
  address of the API server, the certificate of the authority, and Secrets with credentials) and do not name
  Deployments or Pods. The contract of a control plane provider asks for the same things and nothing about where
  the control plane runs. Taking its field names makes that statement of ADR 0006 concrete.
- **One detail differs.** ADR 0006 says that the address of the API server is a field of the status. The contract
  puts it in `spec.controlPlaneEndpoint`, which the provider writes. If both records are accepted, the
  specification of M3 follows the contract here, and the sentence in ADR 0006 is read as "a field of the resource,
  not derived from a Pod".
- **A second form in virtual machines would also fit.** If the record planned for the start of M7 adds a control
  plane in virtual machines, the optional rules about Machines apply to that form only.
- **Node pools.** ADR 0006 says that the node pools of M4 reuse the structure of the etcd layer. That holds only
  if kubernetesimal does not conform. The tunnel that ADR 0006 adds in M4 is needed either way.
- **The PKI.** ADR 0006 keeps the authority of etcd separate from the authorities of the workload cluster, gives
  kube-apiserver its own client certificate, and keeps every private key that signs in a Secret of the management
  cluster. Cluster API's conventions have the same structure under other names.

## Consequences

### For M2

- The PKI keeps one Secret per authority and per key pair, with `tls.crt` and `tls.key`. This is what the etcd
  layer does today, and what Cluster API reads.
- The names of the Secrets stay as they are. The design of M2 keeps them in one place, so that Secrets named after
  a cluster can be added or adopted without redesigning the PKI. Renaming them is an incompatible change that is
  cheap only before the first release, so the record before M4 should not come long after it.
- The type and the label that Cluster API puts on its Secrets are not added. They belong to a `Cluster` that does
  not exist yet.
- Certificates of clients are short-lived and renewed. M2 plans rotation already, and the contract asks for it.

### For M3

- The specification of M3 names its fields after the contract where it has the same thing to say: the endpoint of
  the API server, the Kubernetes version, the number of replicas, and a signal that the control plane accepts
  requests. It can add what it needs beyond that.
- The administrator's kubeconfig is a Secret with the whole kubeconfig under one key.
- The resources are namespaced, and their status holds nothing that cannot be rebuilt from the specification, the
  Secrets, and the cluster.
- Nothing of Cluster API is installed, imported, or required to use kubernetesimal.

### For later milestones

- The roadmap gets an open decision, needed before M4 starts: whether kubernetesimal conforms to Cluster API. The
  experiment that prepares it is part of the end of M3.
- If the decision is to conform, M4 and M5 are replanned around the KubeVirt provider and Cluster API's `Cluster`,
  the provider is a layer over the M3 resources, and the record for M7 chooses how physical machines join within
  Cluster API.
- If the decision is to stay independent, the roadmap stands as it is, and the conventions taken over in M2 and M3
  have cost nothing.
- Moving a running control plane into the cluster it serves, and back, is not solved by Cluster API. It stays with
  the record planned for the start of M7 in either case.

### What becomes harder

- M3 is specified with one eye on a contract that kubernetesimal does not implement yet. A field may be named for a
  future that does not come.
- The decision is taken twice: this record defers it, and the next one makes it. If the experiment is skipped, the
  project drifts into option A by building M4.
- Until the decision, users of Cluster API cannot use kubernetesimal from their tools.

[control-plane-contract]: https://cluster-api.sigs.k8s.io/developer/providers/contracts/control-plane
