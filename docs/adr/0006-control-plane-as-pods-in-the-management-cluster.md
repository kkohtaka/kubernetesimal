# 0006. The control plane runs as Pods in the management cluster

- Status: proposed
- Date: 2026-12-13

## Context

M3 adds kube-apiserver, kube-controller-manager, and kube-scheduler on top of an `Etcd` object
([roadmap](../roadmap.md#m3-control-plane)). Where they run has to be decided before M2, because M2 redesigns the
PKI, and what the PKI has to deliver, and to where, depends on it
([#298](https://github.com/kkohtaka/kubernetesimal/issues/298)).

In this record, the **management cluster** is the cluster the operator runs in, and the **workload cluster** is the
cluster it creates.

### What exists today

- etcd runs in KubeVirt virtual machines. The operator creates a virtual machine per member, hands it its
  credentials through cloud-init, and sets etcd up over SSH. The layer has a specification, envtest tests, and
  end-to-end tests ([etcd specification](../specs/etcd/spec.md)).
- The certificate authority of an `Etcd` object is the Secret `ca-<name>` in the management cluster. Its private key
  is copied into every virtual machine, because the tool in the guest issues the certificates of the member there.
  M2 exists to end that: its exit criterion is that no virtual machine holds the private key.
- A client reaches the cluster through the Service `<name>.<namespace>.svc`, and verifies the members against the
  authority under that name (ETCD-016, ETCD-017). The Secret `api-client-<name>` holds a client certificate
  (ETCD-011). A Pod in the management cluster can use all three as they are, as the operator does.
- The virtual machines are attached to the Pod network of the management cluster. A virtual machine has the address
  of its Pod, so Pods and virtual machines of the management cluster reach each other directly.

### What the self-hosting goal asks for

The final goal ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)) has two stages.

- Stage 1 (M7) is a hosted control plane: the management cluster runs etcd and the control plane, and physical
  machines join as worker nodes.
- Stage 2 (M8) moves the operator into the workload cluster, which then runs its own control plane, and removes the
  management cluster. A cluster in that state has to start again after all machines lose power.

The issue asks that this decision keeps both stages possible, or says how the control plane moves from one to the
other. The roadmap already lists that move as a separate decision, needed at the start of M7.

### What end-to-end tests can afford

End-to-end tests run on GitHub-hosted runners with four cores and about 16 GiB of memory
([ADR 0003](0003-end-to-end-tests-on-hosted-runners.md)). In a run on `main` on 2026-12-13, with three etcd members
running, the node of the kind cluster used 4.5 GiB and had 11.4 GiB available. An etcd virtual machine requests
1024M. The job took 26 minutes of the 60 it is allowed.

M3 puts a control plane on top of that, which has to survive the loss of a replica, and M4 adds worker nodes that
run a subset of the conformance tests for every pull request.

## Options

### 1. Pods in the management cluster

The control plane of a workload cluster is a set of Deployments in the management cluster, next to the `Etcd` object,
as hosted control planes are built. etcd stays in virtual machines.

- The certificates and keys of the control plane are Secrets that are mounted into the Pods. Nothing of the control
  plane has to be delivered into a guest. This includes the keys that kube-controller-manager needs in order to sign:
  the private key of the cluster's certificate authority and the service account key. They stay in the management
  cluster.
- kube-apiserver reaches etcd the way the operator does today: through the Service, verified by the name the members
  already carry, with a client certificate from the same authority. The etcd layer needs no change for it.
- Starting, restarting, and replacing a replica is the work of the management cluster. Surviving the loss of a
  replica is a Deployment with two replicas, and a version upgrade is a new image.
- A replica starts in seconds and costs the memory of its processes, without a guest operating system around them.
- It is the form stage 1 of the self-hosting goal needs.
- The API server is not part of the network of the workload cluster. Worker nodes have to reach it, and it has to
  reach kubelets, and the webhooks and aggregated API servers that run as Pods in the workload cluster. Node pools of
  virtual machines (M4) are on the Pod network of the management cluster, so nodes and the API server reach each
  other directly. Pods and Services of the workload cluster are not reachable from the API server without a tunnel
  such as konnectivity, and the conformance tests exercise webhooks and an aggregated API server. So M4 has to add
  the tunnel. Physical machines (M7) also need the API server to be exposed outside the management cluster.
- The Deployment, Set, and Node structure of the etcd layer is not reused for the control plane.
- A cluster built this way does not look like one that kubeadm built: the control plane is not a set of nodes, and
  `kubectl get nodes` shows workers only.

### 2. Virtual machines

The control plane runs in virtual machines like etcd does, managed through the same Deployment, Set, and Node
structure. Each machine runs the three components, and usually a kubelet, so that it is a node of the workload
cluster.

- The cluster is self-contained and conventional. The API server is on the network of the workload cluster, so no
  tunnel is needed.
- The structure of the etcd layer is reused, and so is what M2 builds for delivering certificates into guests.
- The operator has to install, configure, and upgrade the components inside the guests, over SSH or with a tool such
  as kubeadm. The etcd layer shows what that costs: the tool that does it there is downloaded into every guest
  and no longer maintained, and M2 starts by replacing it.
- kube-controller-manager signs certificates and service account tokens, so the guests need the private keys for
  that. This is the situation M2 removes for etcd. Avoiding it means running the signing in the operator instead,
  which is more to build.
- It is heavy for end-to-end tests. kubeadm asks for 2 GiB of memory and two CPUs for a control plane machine. Two
  machines, the least that survive the loss of one, take 4 GiB of the 11.4 GiB that are available, on four cores
  that already run three etcd machines, before M4 adds worker nodes. Each machine also takes about a minute to boot
  and be set up, in a job that is already at 26 minutes.
- It is not the form stage 1 needs. M7 would have to add Pods anyway, or run stage 1 with virtual machines in the
  management cluster.

### 3. Both, from M3 on

The API of M3 lets the user choose, and the operator implements both.

- Each use gets the fitting form.
- It is two implementations, each with its own specification, tests, and end-to-end tests on the same runner, at the
  moment when the project has no control plane at all. Nothing before M8 needs the second form.

### 4. Pods in M3, with the place left open in the API

Option 1 is what is built. The specification of M3 keeps the place where the control plane runs out of the contract
that other resources rely on, so that a second form can be added later without breaking that contract. Whether a
second form is needed, and which one, is decided by the record the roadmap already plans for the start of M7.

- It costs the same as option 1 now.
- It does not promise that the second form is cheap. It only keeps the door open.

| | 1. Pods | 2. Virtual machines | 3. Both | 4. Pods, place left open |
|---|---|---|---|---|
| Keys that sign stay out of guests | Yes | No, or signing moves into the operator | As option 2 | Yes |
| Change to the etcd layer | None | None | None | None |
| Memory in end-to-end tests | The processes only | At least 4 GiB | Both, in separate tests | The processes only |
| Work inside guests | None | Install, configure, upgrade | As option 2 | None |
| Tunnel from the API server to the workload cluster | Needed in M4 | Not needed | Needed for Pods | Needed in M4 |
| Stage 1 of self-hosting | Fits | Does not fit | Fits | Fits |
| Stage 2 of self-hosting | Open | Open | Open | Open, and planned for |

## Decision

Proposed: **option 4**. The control plane runs as Pods in the management cluster, etcd stays in virtual machines,
and the API of M3 does not make the Pods part of its contract. The owner decides, and merging this record with the
status `accepted` is the decision.

The reasons, in the order of their weight:

1. **The PKI of M2 gets smaller and its exit criterion stays true.** With Pods, the only certificates that ever have
   to enter a guest are the serving and peer certificates of an etcd member. Every key that signs stays in a Secret
   of the management cluster. With virtual machines, M3 would bring the private key of a certificate authority back
   into guests one milestone after M2 removed it, or would need a signing service in the operator.
2. **It is what stage 1 of the self-hosting goal needs.** M7 says that the control plane runs where the management
   cluster can host it. Building virtual machines first would mean building Pods later anyway.
3. **It fits the runner.** The control plane then costs the memory of its processes and starts in seconds, which
   leaves the runner's memory and time to the worker nodes of M4. Those have to be virtual machines whatever is
   decided here.
4. **The operator does not have to manage software inside more guests.** Installing, configuring, and upgrading
   components over SSH is work that a Deployment replaces completely.

**etcd stays in virtual machines.** The decision does not force the question, because the control plane depends on
the `Etcd` API, not on what is behind it: a Service, the certificate of an authority, and a client certificate. The
layer is specified and tested, M2 is planned for it, its structure is what the node pools of M4 reuse, and stage 2
wants etcd on the workload cluster's own machines. Running etcd as Pods would be a second implementation behind the
same API. It can be proposed later without touching the control plane, and nothing needs it now.

**Why not both now.** The second form has no user before M8, and what it should be is not clear yet. In stage 2 the
operator runs in the workload cluster, so that cluster is its own management cluster, and "Pods in the management
cluster" then means Pods in the cluster they control. Starting again after a power loss needs something outside that
circle whichever form is used, such as a static Pod on a physical machine, and virtual machines on the cluster's own
KubeVirt add KubeVirt to what has to start first. Deciding this belongs to the record that the roadmap plans for the
start of M7, with a working stage 1 to learn from.

## Consequences

### For M2

- The operator issues the certificates of etcd members itself, in the management cluster, and delivers to a virtual
  machine only its own serving and peer certificates and their keys. That is the whole of what M2 has to deliver into
  guests. A general mechanism for control plane certificates in guests is not needed.
- Rotation in M2 has two cases only: a Secret that Pods and the operator read, and the certificates of an etcd
  member inside its virtual machine.
- The authority of an `Etcd` object stays its own, separate from the authorities of the workload cluster that M3
  adds. Issuing another client certificate from it has to be a small step, because kube-apiserver should get its own
  instead of sharing the operator's.
- The names that members carry (ETCD-016) are already the names a Pod in the management cluster dials. M2 does not
  have to add names for the control plane.
- The design refers to authorities and keys as Secrets next to the resources that use them, in whatever cluster the
  operator runs in. It must not assume that this cluster is a different one from the workload cluster forever,
  because stage 2 moves them into the cluster they protect (#403).
- The other work of M2 (replacing etcdadm, persistent disks, standard conditions) does not depend on this decision.

### For M3

- The specification of M3 describes resources whose controllers create Deployments, Services, and Secrets in the
  management cluster. It needs no provisioning over SSH and no new kind of virtual machine.
- The operator creates the authorities of the workload cluster (cluster, front proxy), the service account key pair,
  the certificates of the components, and their kubeconfigs, as Secrets, and mounts them. The administrator's
  kubeconfig is one more Secret.
- Surviving the loss of a replica is at least two replicas of each component, with the leader election the
  components already have. The end-to-end test of the exit criterion deletes a Pod.
- The contract of the new resources is what a client needs: the address of the API server, the certificate of the
  authority, and Secrets with credentials. It does not name Deployments or Pods, and the address is a field of the
  status, not derived from a Pod. This is what leaves the place open for a later form.
- The API server is reached through a Service of the management cluster. That is enough for the exit criteria of M3
  and for the virtual machines of M4. Exposing it outside the management cluster is specified when M7 needs it.
- The operator needs permission to manage Deployments. That is a permission change, which the pull requests of M3
  call out.

### For later milestones

- M4 adds a tunnel from the API server to the workload cluster, such as konnectivity, because the conformance tests
  need the API server to reach webhooks and aggregated API servers there. This is the main cost of the decision,
  and M4 gets larger by it.
- The control plane is not a set of nodes. The node pools of M4 are the only nodes, and what conformance expects of
  a cluster without control plane nodes has to be checked when the conformance tool is chosen.
- Upgrades in M6 are simpler for the control plane (a new image, rolled out by a Deployment) and unchanged for etcd.
- The Deployment, Set, and Node structure stays specific to machines: etcd members now, node pools in M4. It is not
  generalized for the control plane.
- The second form for stage 2, and the move between the two, stay open. The record planned for the start of M7
  decides them.

### What becomes harder

- A workload cluster cannot exist without a management cluster that runs its control plane, until stage 2. A user
  who wants a self-contained cluster of virtual machines does not get one from M3.
- A failure of the management cluster's network or scheduler is now a failure of the workload cluster's control
  plane, not only of the machines under it.
- If the owner later prefers virtual machines, the controllers of M3 are replaced, not adapted. The PKI of M2 and
  the contract of the M3 resources are what carries over.
