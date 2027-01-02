# 0026. Machines that the operator does not create

- Status: accepted
- Date: 2027-01-02

## Context

M7 of the [roadmap](../roadmap.md) is stage 1 of self-hosting
([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)): physical machines that kubernetesimal does not create
join a cluster whose control plane it runs, and KubeVirt runs on them. In this record, the **management cluster** is the
cluster the operator runs in, the **workload cluster** the cluster it creates, and a **machine** a node that the
operator did not create and that joins from outside the management cluster, such as a physical machine. In CI a
virtual machine outside the management cluster stands in for it.

Today every node is a virtual machine of a node pool ([specification of node pools](../specs/nodepool/spec.md)). The
operator creates it from an immutable image, checks it over SSH before it joins (NP-020), joins it with a bootstrap
token (NP-081), drains it (NP-040 to NP-043) and deletes it. A virtual machine loses its disk when it is deleted
(NP-012), is never updated in place ([ADR 0009](0009-os-images-of-the-virtual-machines.md)), and is replaced for a new
version. None of that holds for a machine: it exists before the operator knows it, keeps its disk after it leaves,
and cannot be replaced.

This record decides how such a machine is shown in the API, how it joins, how it gets its credentials and loses them,
who installs and updates what it needs, and what the network has to carry. How the API server is reached from outside
the management cluster is the subject of
[ADR 0025](0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md).

### What the owner decided

The owner decided these on 2027-01-02, in the breakdown of M7
([#907](https://github.com/kkohtaka/kubernetesimal/issues/907)) and in two comments on it, after the experiments below:

- **D3:** one object per machine, and the operator checks, joins, and removes the machine over SSH. The object names
  the address, a Secret with the SSH key, the host key, and a `ControlPlane`, as a `NodePool` does. It is a new public
  kind and not a child of `Cluster`. The SSH key with root rights on the machine then lies in the management cluster;
  the owner was told.
- **D5:** a machine gets its credentials as a node of a node pool does: a bootstrap token of at most 15 minutes for that
  machine, and a client certificate that its kubelet renews. The user provides the SSH key. Replacing the authority
  stays [#724](https://github.com/kkohtaka/kubernetesimal/issues/724), outside M7.
- **How a machine is removed**
  ([comment](https://github.com/kkohtaka/kubernetesimal/issues/907#issuecomment-8296270660), corrected on 2027-01-02):
  the operator drains the machine, then writes a denial into the workload cluster that covers **every write** of its
  identity, then deletes its `Node`, and then resets the machine over SSH. The denial comes before the deletion, so a
  machine that cannot be reached is removed safely as well. It comes after the drain, because a kubelet has to write
  while it is drained. The validity of the certificates of kubelets does not change (CP-130). That the certificate
  authenticates until it expires, and reads what #911 lists, is a known limitation.
- **The name of a removed machine** can be used again. The denial ends then, and a certificate of that name that has not
  expired works again. This is a known limitation, and the user documentation
  ([#929](https://github.com/kkohtaka/kubernetesimal/issues/929)) says not to use the name of a machine again that was
  stolen or could not be reset.
- **D6:** the user installs and updates what a machine needs, also for a change of the Kubernetes version, with the
  contract of a node image and `hack/nodeimage/install.sh` published as the requirements (ADR 0009). The operator checks
  the machine before it joins and reports its version. The control plane does not wait for machines: Kubernetes allows
  a kubelet three minor versions behind. An operator that upgrades machines itself is
  [#931](https://github.com/kkohtaka/kubernetesimal/issues/931), outside the exit criteria.
  **`hack/nodeimage/install.sh` is changed so that a second run with another version works**
  ([#938](https://github.com/kkohtaka/kubernetesimal/issues/938)); that pull request goes to the owner before it is
  merged.
- **D7:** M7 guarantees and tests a cluster whose nodes are machines. From the API server everything goes through the
  tunnel, so a machine needs outgoing connections to the endpoint only, and the operator needs its SSH port. Machines
  and the virtual machines of node pools may join the same control plane; that every node reaches every other node in
  both directions is then a precondition that the operator neither checks nor reports, and the user documentation
  names the symptoms of a cluster that breaks it.
- Smaller choices of the breakdown, which the plan of the specification can overrule: the login user of a machine is
  the user's, with `sudo` without a password, and the operator uses no cloud-init on a machine (S3); the `Node` of a
  machine has the name of its object (S4); the user gives the host key, and the operator does not trust the key of the
  first connection (S5). The name of the kind is decided in the plan of
  [#918](https://github.com/kkohtaka/kubernetesimal/issues/918). As D4 of #907 says, the kind is born after the types of
  `v1beta1` and starts with `v1alpha1` alone.

### What the experiments measured

All three ran on 2027-01-01 and 2027-01-02 in throwaway virtual machines on the local dev machine, on `main` at
`f2a0a796`, with every step done by hand. Each number is one sample unless a count is given.

**[#909](https://github.com/kkohtaka/kubernetesimal/issues/909#issuecomment-8295046324), a machine outside the
management cluster.** With the changes of ADR 0025, a QEMU guest of the published node image joined with `kubeadm join`
and was `Ready` 20 to 35 seconds later. `logs`, `exec`, `port-forward`, a webhook, and an aggregated API server on a
machine that accepts no connection from the management cluster all worked through the tunnel. A machine and a virtual
machine of a pool did not reach each other's Pods until a route was added on the machine, and without it the cluster
DNS did not answer on the machine and 1 of 8 first calls of a webhook failed.

**[#911](https://github.com/kkohtaka/kubernetesimal/issues/911#issuecomment-8295153170), the credentials of a removed
node.**

| What | Result |
|---|---|
| The copied identity of a node after its `Node` was deleted, with nothing in its way | It created its `Node` again, reported it `Ready`, had all six Pods of the cluster bound to it within 85 s, and got the tokens of their ServiceAccounts. It renewed its certificate without anyone approving it, valid for another 365 days each time |
| A running kubelet after its `Node` was deleted | Did not register again in 3 minutes; after a restart of the kubelet the `Node` was back and `Ready` in 6 s |
| A policy that denies only `CREATE` of `nodes` and `certificatesigningrequests` for the name | Held, but the identity still got the tokens of the ServiceAccounts of Pods that stayed bound to the deleted `Node` for seconds to minutes |
| One ValidatingAdmissionPolicy with `failurePolicy: Fail` for every request of every `system:node:` user, one binding, and a ConfigMap whose keys are the names of removed machines | Denied every write of the identity from the first request after it was applied. Left: authenticating, a few reads (the lists of Services, CertificateSigningRequests, RuntimeClasses, CSIDrivers, the ConfigMap `kubelet-config`), SubjectAccessReviews, and TokenReviews. A node not in the ConfigMap joined as usual. Written with the administrator's kubeconfig alone |
| The same policy applied to a live node | The `Node` became `NotReady` after about 50 s, because its kubelet could not write. Its containers kept running |
| A name removed from the ConfigMap | The kubelet registered by itself within 5 s, and the `Node` was `Ready` 105 s later |
| `kubeadm reset --force` | 22 s. It removed every certificate and key of the kubelet and the tokens of the Pods. It left the configuration of CNI, every rule of iptables, the interfaces, BPF programs and files of Cilium, two Pod sandboxes it could not stop, and the enabled unit of the kubelet. The machine joined again with all of that in place in 9 s |
| Certificates of kubelets valid for 25 minutes | Renewed in time without a restart. A kubelet that was stopped for longer than the validity did not come back and has to be joined again |

**[#912](https://github.com/kkohtaka/kubernetesimal/issues/912#issuecomment-8295723293), a joined node moved to the
next minor version in place.** Drain, `install.sh v1.37.0`, `kubeadm upgrade node`, a restart of the kubelet, and
uncordon moved a node from v1.36.8 to v1.37.0, and from v1.37.0 to v1.37.4, with Pods, Cilium, the tunnel, and the
cluster DNS working afterwards and after a reboot. The second run of `install.sh` failed at first, because the script
holds its packages, and passed after `apt-mark unhold`; #938 changes that. The script also writes
`/etc/containerd/config.toml` again and restarts the kubelet before `kubeadm upgrade node`. The operator did not look
at the node again and did not replace it (NP-142), and nothing in the management cluster showed the new version: only
`status.nodeInfo.kubeletVersion` of the `Node` did.

## Options

### 1. How a machine joins and is shown in the API (D3)

- **(a) One object per machine, and the operator checks, joins, and removes it over SSH.** The check before the join,
  the drain, the removal, and the check of `portmap` (#852) have a place, and the operator can upgrade a machine later
  (#931). The SSH key with root rights on the machine lies in a Secret of the management cluster.
- **(b) No object; the user runs `kubeadm join`.** No work, and no check, no drain, no removal, and no place for the
  check of #852.
- **(c) An object with a command that the user runs on the machine.** No SSH, and no check before the join, no reset on
  leaving, and no way for the operator to upgrade the machine later.
- **(d) An agent on the machine.** The largest, and the agent that exists for Cluster API has had no release since 2023
  ([ADR 0007](0007-cluster-api-conformance.md)).

### 2. How a machine loses its credentials (D5)

- **(a) Drain, a denial of every write of its identity, delete the `Node`, reset.** The denial ends the writes at once,
  whatever the validity of the certificate, and holds for a machine that cannot be reached.
- **(b) Drain, delete the `Node`, reset, and nothing else.** The identity can register again and renew itself without
  end (#911), and a machine that cannot be reset keeps it.
- **(c) Deny only the registration and the renewal.** The identity still gets the tokens of ServiceAccounts for the
  minutes in which Pods stay bound to its name (#911).
- **(d) The denial before the drain.** A live kubelet cannot write under the denial, and its `Node` became `NotReady`
  (#911), so the drain would not end cleanly.
- **(e) Shorter certificates of kubelets (a revision of CP-130).** It shortens only the reads that the denial leaves.
  `--cluster-signing-duration` shortens the certificates of all three signers of CP-130, and a machine that is off for
  longer than the validity has to be joined again, which nothing does for a node that has joined.
- **(f) Wait for the rotation of the authorities (#724).** The only thing that ends the reads, and M7 would wait for a
  decision of M8.

### 3. Who installs and updates a machine (D6)

- **(a) The user, with the published contract and `install.sh`; the operator checks before the join and reports the
  version.** The operator stays free of any distribution. ADR 0009 says that "guests do not update their packages in
  place": that stays true of virtual machines, and a machine is updated in place by its user.
- **(b) The operator installs over SSH.** It ties the operator to one distribution, which the contract avoids, and adds
  ways for a join to fail.
- **(c) The operator upgrades machines in place now.** Likely needed for M8, and more than M7 needs (#931).

### 4. Machines and node pools in one cluster (D7)

The options are those of ADR 0025, option 8: allowed with a precondition that is not checked (decided), forbidden (no
schema can forbid it, because nodes join independently), reported (the operator would have to probe the network
between nodes), or made to work everywhere (a second network for the virtual machines of a pool, and a new API).

### 5. How long the drain of a machine that does not answer lasts

The drain comes before the denial, so a drain that does not end would keep the identity of a machine that is gone, or
stolen, free to write. The drain of a node pool has no time limit for a refused eviction (NP-042), and for a `Node` that
is not `Ready` it does not wait for the Pods to terminate once they are accepted for eviction (NP-041). A Pod on a node
that is unreachable is deleted by Kubernetes itself after the toleration of `node.kubernetes.io/unreachable`, five
minutes by default, whatever a PodDisruptionBudget says.

- **(a) As a node pool: no limit.** A PodDisruptionBudget that refuses an eviction keeps a dead machine's identity
  without a denial for as long as it refuses.
- **(b) No limit while the `Node` is `Ready`; a bound while it is not.** While the kubelet is alive and writes, the
  drain is a drain, and the user sees what blocks it. Once the `Node` is not `Ready` (the kubelet no longer writes, so
  the denial costs nothing that works), the operator writes the denial when every Pod has been accepted for eviction or
  a bound has passed, whichever comes first. A machine that comes back before the bound is `Ready` again and drained as
  usual.
- **(c) One bound for every machine,** such as the `nodeDrainTimeout` of Cluster API. A live machine would lose Pods
  that a PodDisruptionBudget protects.
- **(d) A bound that the user sets on the object.** One more field for a case that (b) covers without it.

### 6. What the denial is, and who keeps it

- **(a) One ValidatingAdmissionPolicy and one binding in the workload cluster for all machines, with a ConfigMap of the
  denied names as the parameter,** as #911 tried. Three objects whatever the number of machines.
- **(b) One policy and one binding for each removed machine,** each matching its own user name. A broken one affects
  only that name, but the number of objects grows with every machine that was ever removed, and the API server
  evaluates every one for every request of a kubelet.
- **(c) `failurePolicy: Ignore`.** A policy that cannot be evaluated lets the identity write: it fails open.

With `failurePolicy: Fail`, a policy that cannot be evaluated denies the writes of **every** kubelet, because the match
condition is every `system:node:` user. The expression of #911 is written so that a missing or empty parameter
allows (`parameterNotFoundAction: Allow`, `!has(params.data)`), which keeps a deleted ConfigMap from failing closed, and
turns it into a denial that is lifted until it is written again.

Where the list of denied names is kept is a separate question, because the object of a machine is gone after its
removal, and the administrator of the workload cluster can delete the ConfigMap there:

- **(i) Only in the ConfigMap of the workload cluster.** Once it is deleted, the operator no longer knows which names it
  denied, and cannot write it again.
- **(ii) In the management cluster too, in an object next to the `ControlPlane` and owned by it,** from which the
  operator writes the ConfigMap again within a minute after it is changed or deleted, as CP-190 does for the add-ons.
  It is spec, not status, so a move carries it over (ADR 0016, ADR 0024).
- **(iii) The object of the machine stays, in a removed state, until the name is used again.** The user cannot delete
  the object of a machine that is gone, and a new machine of the same name would have to take over an old object.

### 7. When the denial of a name ends

- **(a) When an object of that name is created.** The old certificate works from then on, also while the new machine
  is checked, waits for the control plane, or never joins.
- **(b) Just before the new machine joins,** after its check has passed and its bootstrap token exists. The window in
  which an old certificate works without a new machine behind the name is the time of one `kubeadm join`.
- **(c) Only after every certificate of the name has expired,** at most 365 days after the denial. It keeps the name
  safe, and it is what the owner did not take: the name can be used again.

### 8. When the reset over SSH fails

The denial is in place before the reset, so the cluster is safe either way. What is at stake is what the user knows
about the machine: after a failed reset it still holds the certificate and the key of its kubelet, and after a
successful one it still holds what `kubeadm reset` leaves (#911).

- **(a) The object stays until the reset succeeds.** A stolen machine, or one that was thrown away, never lets its
  object go, and the user has to remove a finalizer by hand, which NP-111 avoids for virtual machines that do not
  answer.
- **(b) The operator tries for a bounded time, and the object then goes away; the record of the denied name says that
  the machine was not reset.** The user sees it after the object is gone, in the same place that keeps the denial, and
  the user documentation says what such a machine still holds.
- **(c) The object goes away at once, with an Event.** An Event expires within an hour, and tells a user who was not
  looking nothing.

### 9. Whether a machine is looked at again after it joined

D6 says that the operator reports the version of a machine, and #912 showed that the management cluster knows nothing
of the version once the user changed it.

- **(a) Never, as NP-142 says of node pools.** The version is then reported as it was at the join, and a user who
  installs a kubelet newer than the control plane, which Kubernetes does not support, gets no sign of it.
- **(b) The operator reads the version from `status.nodeInfo.kubeletVersion` of the `Node`, reports it, and says in a
  condition when it is outside what Kubernetes supports** (newer than the control plane, or more than three minor
  versions behind). It changes nothing on the machine and removes nothing.
- **(c) The operator acts on it,** such as by making the `Node` unschedulable or checking the machine again over SSH.
  It takes the update away from the user, against D6.

## Decision

### Decided by the owner

1. **Option 1 (a): one object per machine, checked, joined, and removed over SSH (D3).**
2. **Option 2 (a): drain, a denial of every write of the identity, delete the `Node`, reset (D5 and the comment).**
   CP-130 does not change. The certificate authenticates until it expires and reads what #911 lists: a known
   limitation.
3. **The name of a removed machine can be used again,** and the denial ends then: a known limitation.
4. **Option 3 (a): the user installs and updates a machine (D6),** and `install.sh` is changed so that a second run
   works (#938).
5. **D7, as ADR 0025 records it.**

### Proposed, for the owner to accept by merging this record

6. **Option 5 (b): no time limit while the `Node` is `Ready`, and a bound of a few minutes once it is not.**
   - **Reason:** the drain needs a live kubelet and is then worth waiting for, as NP-042 does. A kubelet that no longer
     writes loses nothing to the denial, and the denial is what protects the cluster from a machine that is gone.
   - **What the user sees meanwhile:** a condition of the object that says the machine is being drained, which Pods
     have not been evicted and why, and, once the `Node` is not `Ready`, when the denial will be written.
   - **Cost:** a Pod that a PodDisruptionBudget protects can be left without an eviction on a machine that is not
     `Ready`; Kubernetes deletes such Pods itself after five minutes in any case.
   - **Left to #918:** the length of the bound, counted from the moment the `Node` is not `Ready` (which took about
     50 seconds after the kubelet stopped writing in #911). Five minutes, the default after which Kubernetes deletes
     the Pods of an unreachable node itself, is the natural choice.
7. **Options 6 (a) and (ii): one policy and one binding for all machines of a workload cluster, with a ConfigMap of the
   denied names, and the list kept in the management cluster as well, from which the operator writes them again.**
   - **Reason:** three objects in the workload cluster whatever the number of machines; a list that survives the
     deletion of the ConfigMap, and the removal of the object of the machine; and a record that moves with the
     `ControlPlane`.
   - **Failure mode:** with `failurePolicy: Fail`, a policy that cannot be evaluated stops the writes of every kubelet
     of the cluster. The expression is written so that a missing parameter allows, so a deleted ConfigMap lifts every
     denial until the operator writes it again, within a minute, instead of stopping every kubelet.
   - **Who restores it:** the operator, within one minute after the policy, the binding, or the ConfigMap is changed or
     deleted, from the list in the management cluster, as CP-190 does for the add-ons. The objects are new entries for
     the list of what the operator writes into a workload cluster (CP-191, and a list of the new kind as NP-089).
   - **Cost:** an object in the management cluster that holds what cannot be rebuilt, which is why it is spec and not
     status; and a write path that matches every request of every kubelet.
   - **Left to #918:** the names and the form of the objects, which controller writes them and under which field
     manager, and whether the operator waits until every replica of the API server enforces a new denial before it
     deletes the `Node` (#911 ran one replica, where it was immediate). A `Node` of a node pool can have the name of a
     denied machine; the specification says how names of the two kinds are kept apart.
8. **Option 7 (b): the denial of a name ends just before a new machine of that name joins.**
   - **Reason:** the window in which an old certificate works without a new machine behind it is the time of one
     join, and a new object that fails its check or is deleted before it joins never lifts the denial.
   - **What protects the time between:** the denial itself, for as long as no machine of that name joins. After the
     join nothing tells the old certificate from the new one; that is the known limitation of decision 3. The API
     server reports the fingerprint of a certificate, but the operator does not know the fingerprints of renewed
     certificates, and a rule on it was not tried.
9. **Option 8 (b): a bounded number of attempts of the reset, after which the object goes away, and the record of the
   denied name says that the machine was not reset.**
   - **Reason:** the denial already protects the cluster, and a removal that waits for a machine that may never answer
     is what NP-111 avoids for virtual machines.
   - **What the user is told:** in the list of decision 7, which outlives the object, that the machine was not reset and
     still holds the certificate and the key of its kubelet; and in the user documentation (#929), what a reset leaves
     even when it succeeds (#911): the configuration of CNI, the rules of iptables, the state of Cilium, and the unit of
     the kubelet. Those do not stop the machine from joining the same cluster again.
   - **Left to #918:** the number of attempts, and whether the operator cleans up more than `kubeadm reset` does.
10. **Option 9 (b): the operator reads the version of a machine from its `Node` after the join, reports it, and names in
    a condition a version outside what Kubernetes supports, without acting on it.**
    - **Reason:** D6 asks the operator to report the version, and the `Node` is the only place that knows it (#912). A
      report leaves the update to the user.
    - **Cost:** a read of the `Node` of each machine, which the operator does for readiness anyway.
    - **Left to [#919](https://github.com/kkohtaka/kubernetesimal/issues/919):** what the report means for a change of
      the Kubernetes version of a `Cluster`, such as whether an upgrade refuses to start while a machine is more than
      two minor versions behind. The check of `portmap` and of the rest of NP-020 stays before the join only, as NP-142
      says for node pools.

The reasons for the whole, in the order of their weight:

1. **A machine that leaves keeps its disk.** Everything that protects the cluster from it has to hold without the
   machine's cooperation: the denial is written in the workload cluster, before the `Node` goes, and whether or not the
   machine answers.
2. **The operator stays out of what is the user's.** The user owns the machine, its operating system, and its updates;
   the operator checks, joins, removes, and reports, over SSH, with what the contract of ADR 0009 names.
3. **The node pools already do most of it.** The check, the bootstrap token, the drain, and the reports are those of
   the node pools, and #924 may share them.

### ADR 0024 and ADR 0009

[ADR 0024](0024-independent-of-cluster-api.md) named "the choice in M7 of how physical machines join" as a reason to
look at Cluster API again. This record looked: Cluster API has no maintained provider for hosts that already exist, as
ADR 0024 found, and the new kind follows the conventions of ADR 0007 (its status can be rebuilt, ownership is the owner
reference, keys are Secrets next to it), so a later layer stays as thin as ADR 0024 says. ADR 0024 stands.

ADR 0009 stands for virtual machines: their images are immutable and their guests do not update in place. A machine is
the case that ADR 0009 named for M7: the contract, with the installation script, is the requirement on it, and its user
updates it in place.

## Consequences

### For the specifications

- **#918, machines:** the kind, its check, its join, and its removal in the order of decision 2, with what decisions 6
  to 10 leave to it. Its preconditions: the operator reaches the SSH port of the machine, the machine reaches the
  endpoint of ADR 0025, and, in a mixed cluster, every node reaches every other node. Its known limitations: the SSH key
  with root rights lies in a Secret of the management cluster that everyone who reads Secrets in the namespace can
  read; the certificate of a removed machine authenticates until it expires; a name used again lets an old certificate
  write; and a reset leaves what #911 lists.
- **#919, upgrades:** machines are not part of the upgrade of a `Cluster`, and the specification says what decision 10
  means for it.
- **The specification of control planes:** CP-130 stays. The objects of the denial are written into the workload
  cluster under the rules of the kind that writes them, which CP-191 leaves to each kind.
- **The user documentation (#929):** the requirements on a machine, how to update it (drain, `install.sh`, `kubeadm
  upgrade node`, the kubelet, uncordon, in the order that #912 tested), the symptoms of a mixed cluster, and not to use
  the name of a machine again that was stolen or could not be reset.

### For stage 2 and the way back

- **The object of a machine, its Secrets, and the list of denied names** are spec and Secrets with owner references, so
  a move carries them, in both directions. The operator reaches machines over SSH from wherever it runs; in stage 2 that
  is a Pod on one of the machines.
- **Decisions 6, 8, 9, and 10 name nothing of a management cluster:** the bound of the drain, the moment of the join,
  the record of a reset, and the version on the `Node` are the same wherever the operator runs, before and after a
  move.
- **In stage 2 the SSH key with root rights on every machine lies in the cluster that those machines form.** Whoever
  reads Secrets in its namespace there gets root on every machine, as in stage 1, but without a second cluster between.
  Where keys live is left to the record before M8.
- **In stage 2 the denial matches the kubelets that run the control plane.** A policy that cannot be evaluated stops
  their writes too: running containers keep running, but nothing new starts until it is fixed. The record before M8
  looks at it together with the start after a power loss.
- **Keeping CP-130 helps stage 2:** with certificates of 365 days, a machine that was off for a long outage comes back
  without a new join. With a short validity it would not (#911).
- **Removing or updating a machine that runs the control plane** needs PodDisruptionBudgets for its Pods, which the plan
  of the specification of upgrades already names; and an operator that upgrades machines (#931) may become necessary.
  The breakdown of M8 decides.

### What becomes harder

- Machines are a second way to have nodes, with a drain, a removal, and a report of their own, next to node pools.
- The operator writes into the workload cluster an admission policy that matches every kubelet, and a mistake in it
  is a fault of the whole cluster.
- A machine that leaves keeps what the reset leaves, or everything, if it could not be reset, and the user has to deal
  with it.
