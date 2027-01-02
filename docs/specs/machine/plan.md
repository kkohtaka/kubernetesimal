# Plan for the specification of machines that the operator does not create

This plan belongs to the [specification of machines](spec.md). It is based on
[ADR 0026](../../adr/0026-machines-that-the-operator-does-not-create.md), on the breakdown of M7
([#907](https://github.com/kkohtaka/kubernetesimal/issues/907)) and its issue
[#918](https://github.com/kkohtaka/kubernetesimal/issues/918), on
[ADR 0025](../../adr/0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md), on the results of the
experiments [#909](https://github.com/kkohtaka/kubernetesimal/issues/909#issuecomment-8295046324),
[#911](https://github.com/kkohtaka/kubernetesimal/issues/911#issuecomment-8295153170), and
[#912](https://github.com/kkohtaka/kubernetesimal/issues/912#issuecomment-8295723293), and on the
[specification of node pools](../nodepool/spec.md) and its code, which machines reuse.

Nothing of it was run. Every statement about Kubernetes that no experiment measured is listed under
[Not verified](#not-verified).

## Decisions

### Decided by the owner

These are recorded as requirements and not reopened here.

1. **One object per machine; the operator checks, joins, and removes it over SSH, with a key that the user provides
   and that lies in a Secret of the management cluster** (D3 of #907; ADR 0026, decision 1). MACH-020 to MACH-026.
2. **A machine gets its credentials as a node of a node pool does:** a bootstrap token of at most 15 minutes for
   that machine, and a certificate that its kubelet renews (D5). CP-130 does not change. MACH-051 to MACH-054.
3. **The order of a removal: drain, a denial of every write of the identity, deletion of the `Node`, reset** (the
   owner's comment on #907, corrected; ADR 0026, decision 2). MACH-071.
4. **The name of a removed machine can be used again, and the denial ends just before the new machine joins** (ADR
   0026, decisions 3 and 8). MACH-059.
5. **The user installs and updates a machine; the operator checks it before the join and reports its version** (D6;
   ADR 0026, decisions 4 and 10). MACH-022, MACH-030, MACH-061 to MACH-063.
6. **Machines and node pools may mix; that every node reaches every other node is a precondition that the operator
   neither checks nor reports** (D7). The preconditions of the specification.
7. **The drain has no time limit while the `Node` is `Ready`, and a bound once it is not** (ADR 0026, decision 6).
   MACH-073, MACH-074.
8. **The denial is one policy, one binding, and one ConfigMap of names in the workload cluster, for all machines;
   the list is kept in the management cluster too, and the operator writes the three objects again within a
   minute** (ADR 0026, decision 7). MACH-091 to MACH-095.
9. **The reset is tried a bounded number of times, the object then goes away, and the record of the denied name
   says that the machine was not reset** (ADR 0026, decision 9). MACH-079, MACH-080.
10. **The kind is born after the types of `v1beta1` and starts with `v1alpha1` alone** (D4).

### The smaller choices of the breakdown

S1 to S5 of #907 are kept as the breakdown made them. The owner can overrule each here.

11. **S1: a new specification in a directory of its own, with a new prefix.** `docs/specs/machine`, prefix `MACH`.
    The prefix names the subject, not the kind, so that it survives another name of the kind.
12. **S2: the kind is not a child of `Cluster`.** It names a `ControlPlane`, as a `NodePool` that a user created
    does (CLUSTER-077). Whether a `Cluster` reports its machines is for #917.
13. **S3: the login user is the user's, with `sudo` without a password, and the operator uses no cloud-init.**
    `spec.ssh.user`, MACH-020, MACH-022.
14. **S4: the `Node` of a machine has the name of its object.** MACH-050. The host name of the machine is not
    touched: `kubeadm join --node-name` is enough.
15. **S5: the user gives the host key, and the operator does not trust the key of the first connection.**
    `spec.ssh.hostKey`, MACH-021.

### New: proposed here, for the owner to accept by merging

Each of these is a choice between behaviors that a user can observe, and ADR 0026 or the issue left it to this
specification. The recommendation is what the specification says. The numbers are those of the description of the
pull request.

**N1. The name of the kind: `ExternalNode`.**

- **(a, recommended) `ExternalNode`.** It says what the object gives the user, a node of the cluster, and what is
  different about it: the operator did not create its machine. It pairs with the external endpoint of ADR 0025, and
  #907 already calls the test `TestExternalNode`. It avoids `Node` alone and `Machine`, as `WorkerNode` does.
- (b) `StaticNode`: true in both stages, but "static" also means static Pods in Kubernetes.
- (c) `Host`: short, and it collides in speech with "host key", "host name", and a cluster that "hosts itself".
- (d) `PhysicalNode` or `BareMetalNode`: false in CI, and for a user whose machine is a virtual machine from
  elsewhere.
- (e) `ExternalMachine`: every infrastructure provider of Cluster API has a `<Provider>Machine`, so the name would
  promise a contract that the kind does not meet (ADR 0024).
- **Cost of (a):** in stage 2 the machines are the cluster itself, and "external" then reads as "not created by
  the operator" only. A kind cannot be renamed without a new kind and a migration of its objects.

**N2. The bound of the drain once the `Node` is not `Ready`: five minutes** (MACH-074), counted from the
`lastTransitionTime` of the condition `Ready` of the `Node`.

- **(a, recommended) Five minutes.** It is the default toleration of `node.kubernetes.io/unreachable`, after which
  Kubernetes deletes the Pods of such a node itself, whatever a PodDisruptionBudget says. So the bound takes away
  no protection that the Pods still had. Counting from the `Node` and not from a clock of the operator makes the
  bound the same after a restart and after a move.
- (b) One minute: the denial comes sooner, and a machine that only lost its network for two minutes is denied while
  it is being removed, with Pods that a PodDisruptionBudget still protected.
- (c) A field on the object: one more field for a number that nobody has asked to change (ADR 0026, option 5 (d)).
- **Cost:** a machine that is gone keeps its identity free to write for up to five minutes more than its Pods need,
  about six minutes after its kubelet stopped (#911 saw `NotReady` after about 50 seconds).

**N3. The reset: at most five attempts, and nothing beyond `kubeadm reset --force`** (MACH-079, MACH-080).

- **(a, recommended) Five attempts, 30 seconds to five minutes apart, three minutes each; the object is gone within
  30 minutes.** A reset took 22 seconds in #911. Five attempts outlast a reboot and a short loss of the network,
  and a machine that is gone for good does not keep its object for more than half an hour.
- (b) One attempt: a machine that reboots at that moment is left with its certificate for no reason.
- (c) Attempts for a day: the object of a stolen machine stays for a day, and a user who waits for it to go does not
  know whether something is wrong.
- **No cleanup beyond `kubeadm reset`.** Removing the configuration of CNI, the rules of iptables, and the state of
  Cilium would tie the operator to one network plugin and to what the user runs on the machine besides Kubernetes,
  against D6. #911 showed that a machine joins the same cluster again with all of it in place. The known
  limitations name what is left.
- **Cost:** a machine that was off for 30 minutes during its removal is not reset, and the user does it by hand,
  told by `spec.removal.reset: NotReset` and an event.

**N4. The form of the denial: a second kind, `NodeDenial`, one object per denied name, with a controller of its
own** (MACH-090 to MACH-103).

ADR 0026 decided that the list of denied names is kept in the management cluster, "in an object next to the
`ControlPlane` and owned by it", as specification and not status, and left the form to this specification.

- **(a, recommended) One `NodeDenial` object per name, `<node>.<control plane>`, owned by the `ControlPlane`.**
  - It has a status, so the user sees whether the workload cluster enforces the denial (`Enforced`), which a removal
    waits for (MACH-077).
  - Each removal creates one object. No two removals write the same list.
  - `kubectl get nodedenials` shows the denied names, since when, and whether the machine was reset.
  - Deleting the object is how a denial ends, for the operator (MACH-059) and for a user, and creating one is how a
    user denies a name without a removal (N7).
  - It is a typed part of the API, with its rules in the schema.
- (b) A ConfigMap `<control plane>-node-denials` in the management cluster, owned by the `ControlPlane`, with a key
  per name. No new kind and no change of the API. It has no status, so nothing says whether a denial is enforced,
  and a removal would have to look into the workload cluster itself. Its values are an interface without a schema.
  The operator needs permissions on ConfigMaps of the management cluster, which it does not have today.
- (c) One object of a new kind per control plane, with a list of names in its specification. Typed, with a status,
  and every removal changes the same list.
- (d) A list in the specification of `ControlPlane`: an existing kind changes, in both versions, and the `Cluster`
  controller has to leave a field of its child alone that it does not write.
- **Cost of (a):** a second new kind, where #907 planned one ("What M7 adds to the API"), with its
  CustomResourceDefinition and permissions; and the number of objects grows with every machine that was ever
  removed and whose name was not used again. They are small, and lie in the management cluster: the workload
  cluster still has three objects whatever their number (MACH-101).
- **The names in the workload cluster:** the policy and the binding `kubernetesimal-node-denial`, and the ConfigMap
  `kubernetesimal-node-denials` of `kube-system`. #911 used `removed-machine`; the prefix says whose they are, and
  "denial" is also right for a name that a user denied.
- **Who writes them:** the controller of `NodeDenial`, in `controllers/nodedenial`, under the field manager
  `kubernetesimal-nodedenial-reconciler`. Not the controller of control planes: the list of CP-191 would have to
  change, in a specification that #916 is revising, and every cluster would get the policy. Not the controller of
  machines: a denial outlives the last `ExternalNode` object, and someone has to put the three objects back then.
- **The operator writes the three objects only while a control plane has a denial, and deletes them with the last
  one** (MACH-097). So a cluster from which no machine was ever removed, which is every cluster of today, never
  carries a policy that fails closed. One case keeps the objects without a `NodeDenial` object: a `ControlPlane`
  object that is deleted while its `Etcd` object is kept, and a new one on the same etcd cluster (CP-092, CP-023).
  The specification names it under its known limitations, with how the user ends it. The other answer is a
  requirement: the operator looks into the workload cluster of every control plane that becomes available without
  a `NodeDenial` object, and deletes objects of the denial that carry its field manager. It costs a request to every
  workload cluster, and a controller of denials that also works for control planes that have none. It is not taken
  here, because the old identities no longer authenticate under the new authority, and the first `NodeDenial` object
  of the new control plane clears the names.

**N5. Whether the operator waits for every replica of the API server: no. It sees the denial once, and looks for
the `Node` again at the end** (MACH-077, MACH-081, MACH-093).

- **(a, recommended) The operator asks the workload cluster, as the identity and without changing anything, whether
  a write is denied, and deletes the `Node` once it has seen one denial. Before the object goes away, at least the
  time of the reset later, it deletes the `Node` again when it is back.**
  - What a replica that is behind can add is one thing: a `Node` that the identity creates again after the deletion.
    MACH-081 removes it. Everything else that the identity can do in that moment it could do a moment earlier, when
    it was still a node of the cluster.
  - It names no replica, so it holds whatever the form of the control plane is, in stage 2 as well.
- (b) Ask each replica: the operator would have to address each Pod of the API server, which ties the removal to
  the control plane running as Pods that the operator reaches (ADR 0006), the thing that M8 changes.
- (c) Wait a fixed time after writing: it proves nothing, and is either too short or slows every removal.
- (d) Do not look at all: the first policy of a cluster takes a moment before the API server enforces it, and a
  `Node` deleted in that moment is back after a restart of the kubelet (#911).
- **Cost:** the operator **impersonates a node identity** in the workload cluster, for a request with
  `dryRun: All` (MACH-121). The administrator's credential may do that already; the operator has not used it so
  far. And a replica that is behind for longer than a removal takes is not noticed.

**N6. How names of machines and of nodes of node pools are kept apart: the operator does not join a machine while a
`Node` of its name exists that it did not join, and marks the `Node` of a machine with a label** (MACH-056 to
MACH-058). Node pools do not change.

- **(a, recommended) A check at the join, and a mark.** An `ExternalNode` object whose name is that of a node of a
  pool, or of a node that someone joined by hand, reports `NodeNameTaken` and touches nothing. Without this it would
  count that `Node` as its own, and its removal would drain, deny, and delete a node of a pool. The mark, the label
  `kubernetesimal.kkohtaka.org/external-node`, is how the operator knows its `Node` again when the status is gone
  (rule 2 of ADR 0025), and lets a user select the machines with `kubectl get nodes -l`.
- **The other direction needs nothing.** The name of a node of a pool is `<pool>-<hash>-<five random characters>`,
  so it meets a denied name only when a machine was given exactly such a name. Then the node does not join, and its
  kubelet is denied with the message of the policy (a known limitation).
- (b) A rule in the schema on the name of an `ExternalNode`: a schema cannot see the objects of another kind.
- (c) The `Node` of a machine gets another name than its object, such as with a prefix: against S4, and a user who
  looks for the machine in `kubectl get nodes` has to know the rule.
- (d) A node pool does not create a node with a denied name: a revision of the specification of node pools and of
  its ported controllers, for a case that takes intent.
- **Cost:** one more write into the workload cluster, a label on the `Node`; and a `Node` that registers again
  without the mark while the status is gone too is reported as `NodeNameTaken` until the user marks or deletes it.

**N7. A machine whose identity is in the wrong hands: the user creates a `NodeDenial` for its name. No field.**
(MACH-076, MACH-096; the owner's comment on #918.)

Whoever holds the identity can keep the `Node` `Ready`, and the drain then has no time limit (decision 7). A
PodDisruptionBudget that refuses an eviction is one way for it to last; a copied identity without a kubelet behind
it is another, because nothing ever confirms that a Pod has stopped.

- **(a, recommended) The user creates a `NodeDenial` object for the name, and deletes the `ExternalNode` object.**
  The denial stops every write of the identity at once, without waiting for anything. The removal then does not
  wait for the drain: it evicts once and goes on within a minute (MACH-076), and Kubernetes deletes the Pods of the
  node that is no longer `Ready` itself. Because the user made the denial, the operator never lifts it, so the name
  of a stolen machine is not given to another machine by accident (MACH-059), which the user documentation would
  otherwise only ask for.
  - **Cost:** none beyond N4, and it needs N4 (a) or another form that a user may write. The user has to know the
    name of the object, `<node>.<control plane>`, which the schema tells them when they get it wrong.
- (b) Nothing new: the user removes what blocks the eviction, or deletes the Pods with `--force`, and the denial
  follows. It works for a PodDisruptionBudget. For a copied identity the user has to force every Pod away by hand
  while the identity keeps writing.
- (c) A field on `ExternalNode`, such as `spec.removal.drain: Skip`: explicit, and it ends with the object, so it
  does nothing for a name after the removal, and it is one more field of a public kind for a case that (a) covers.
- (d) An annotation, as Cluster API has for skipping a drain: not in the schema, and easy to miss in a review.
- **Also decided with it:** a `NodeDenial` works for any node name, that of a node of a pool among them. #911 noted
  that a copied identity of a pool node has the same problem today; this gives the user a way without a change to
  node pools.

**N8. A removal waits for a control plane that is not available, without a time limit** (MACH-082), where a node
pool deletes its virtual machines without a drain (NP-111).

- **(a, recommended) Wait.** A control plane that is not available now can be back later, with the identity of the
  machine free to write. The owner put the denial before the deletion so that a removal is safe without the
  machine; it is only safe with the control plane. The condition says what the removal waits for and how to end it.
- (b) As NP-111: reset the machine and let the object go. A machine that does not answer then keeps an identity
  that nothing denies.
- **Cost:** an object that does not go away while its control plane is broken. Deleting the `ControlPlane` object
  ends the wait (MACH-083).

**N9. The check refuses a machine that already holds the configuration of a kubelet, and the operator never resets
a machine that it has not begun to join** (MACH-032).

- **(a, recommended) Refuse.** A wrong address, or two objects with the same address, would otherwise reset a live
  node, of this cluster or of another. The user runs `kubeadm reset` on a machine that is meant to join.
- (b) Reset before every first join: it makes a machine with leftovers join without a step by hand, and turns a
  typing mistake into the loss of a node.
- **Cost:** a machine whose removal could not reset it (N3) needs a reset by hand before it joins again.

### Decided while drafting

Smaller choices, the owner's to overrule in the review of this pull request.

16. **`spec.ssh` holds everything of the connection:** `address`, `port`, `user`, `privateKeySecretRef`, and
    `hostKey`. The address is the one the operator dials, not the address of the node: the kubelet finds that
    itself.
17. **Everything in `spec.ssh` can be changed; `spec.controlPlaneRef` cannot** (MACH-003, MACH-009). An address
    changes with a network, a key is rotated, a host key changes with a new installation. The host key is what
    proves the machine, so a change of the address is safe. A machine moves to another cluster by a removal and a
    new object.
18. **The host key is one Ed25519 key** (MACH-008). The contract of a node image already asks for one, and the
    code that checks host keys of virtual machines handles exactly that. Other types can be allowed later without
    breaking an object.
19. **The Secret of the SSH key is the user's: never written, never owned, read at every connection** (MACH-020).
    One key for a rack is one Secret that many objects name, and an owner reference would delete it with the
    first of them. ADR 0026 says that a move carries "Secrets with owner references"; this Secret has none, and a
    move finds it through the field that names it. The record before M8 has to know that.
20. **The versions at the join are those of NP-020:** the minor version of the control plane or the one before it.
    Kubernetes allows a kubelet three minor versions behind, and MACH-062 reports by that rule after the join; but a
    join needs kubeadm too, and the project tests a join only one minor version apart (NP-143).
21. **A failed check is not final** (MACH-034), unlike NP-021. An image does not change; a machine is fixed in
    place by its user, and the operator has to see that without a change of the object.
22. **A machine that has joined stays joined, and the operator does not join it again** (MACH-064). A kubelet whose
    `Node` was deleted registers again when it restarts (#911). A machine that was installed anew is a removal and
    a new object.
23. **No connection after the join** (MACH-023). D6 leaves the machine to its user. The cost is a broken key that
    shows only at the removal, which is a known limitation.
24. **Four conditions:** `Ready`, which sums up and says what to fix first; `Checked` and `Joined`, which are facts
    that stay; and `KubeletVersionSupported`. No `NameConflict`: the object creates nothing under an expected name
    in the management cluster, and the `Node` of the same name has its own reason.
25. **A machine that the operator never began to join is removed without touching it** (MACH-070), and one whose
    join was begun gets the whole order, also when no `Node` exists: its kubelet may already hold a certificate.
26. **An existing denial is used, not replaced** (MACH-077), and only a denial of a removal is lifted for a join
    (MACH-059).
27. **Events:** `MachineNotReset` and `NodeDenialRestored` (MACH-080, MACH-094). Both say something that a
    condition cannot say after its object is gone or does not have at all.
28. **The status keeps three fields that are not an interface** (`joinAttempts`, `resetAttempts`,
    `bootstrapTokenID`). They are counters and the name of a token: losing them costs attempts.

## What a user sees when it fails, a restart in the middle, and a cluster that hosts itself

Asked of every group of requirements. "Stage 2" is a cluster that hosts itself
([#403](https://github.com/kkohtaka/kubernetesimal/issues/403), M8), and "the way back" the move to a management
cluster again.

| Group | What the user sees when it fails | When the operator restarts in the middle | Stage 2 and the way back |
|---|---|---|---|
| The API (MACH-001 to MACH-010) | The API server rejects the object and names the field. | Nothing: the rules are in the schema. | The same schema wherever the objects are. |
| Reaching the machine (MACH-020 to MACH-026) | `Ready` is `False` with `SSHKeyNotFound`, `HostKeyMismatch`, or `Unreachable`, and what the connection reported. | A connection is not state. The next look connects again. | The operator reaches machines over SSH from wherever it runs; in stage 2 from a Pod on one of them, which needs the machines to reach each other's SSH port. The Secret moves with the objects (decision 19). |
| The check (MACH-030 to MACH-037) | `Checked` and `Ready` are `False` with `CheckFailed` and the name of each failed check, or `WaitingForControlPlaneVersion` with the versions. | The check changes nothing on the machine and runs again. A result that was written stays. | Nothing of a management cluster is in it. After a move the status is empty and the `Node` carries the mark, so the machine is not checked again (MACH-058). |
| Waiting (MACH-040, MACH-041) | `Ready` is `False` with `ControlPlaneNotFound` or `ControlPlaneNotAvailable`. | Machines that run keep running. | In stage 2 the control plane runs on the machines. While it is down the operator is down too, and continues when both are back. |
| The join (MACH-050 to MACH-059) | `Joined` and `Ready` are `False` with `JoinFailed` and the last line of kubeadm, `NodeNameTaken`, or `NodeDenied`. | A join that was interrupted counts as failed at the next attempt, which resets first. A token that is lost expires. A machine whose kubelet registered is found by its `Node`. | The endpoint is the same before and after a move (ADR 0025). The mark is in the cluster's own etcd and moves with it. |
| After the join (MACH-060 to MACH-065) | `Ready` with `NodeNotReady` or `NodeNotFound`; `KubeletVersionSupported` with the two versions. | Everything is read from the `Node`. | The same. In stage 2 a version that is too new is the version of a machine that runs the control plane; what follows is for #919 and M8. |
| The removal (MACH-070 to MACH-086) | `Ready` is `False` with `DrainBlocked` and the Pods, `Draining`, `WaitingForDenial`, `Resetting` with the attempt, or `ControlPlaneNotAvailable` with the way out. Afterwards `spec.removal.reset` of the denial and an event. | Each step is found again from what exists: the `Node` and its Pods, the `NodeDenial` object, the `Node` being gone, and the count of attempts in the status (MACH-084). With the status gone as well, up to five more attempts are made. | The bound of the drain is read from the `Node`, not from a clock of the operator. Removing the machine that runs the operator evicts it, and it continues from another machine; a cluster of one machine cannot remove it (a known limitation). Removing a machine that runs the control plane needs PodDisruptionBudgets for its Pods, which is M8's. |
| The denial (MACH-090 to MACH-103) | `Enforced` is `False` with `NotEnforced`, `ControlPlaneNotAvailable`, or `ControlPlaneNotFound`; an event `NodeDenialRestored` when someone removed an object of the denial. | The objects of the denial are objects of the workload cluster and hold without the operator. It writes them again from the `NodeDenial` objects. | The `NodeDenial` objects are specification with an owner reference, so a move carries them, in both directions, and the three objects stay in the cluster's etcd. **In stage 2 the policy matches the kubelets that run the control plane:** a policy that cannot be evaluated stops their writes too (ADR 0026). MACH-095 and MACH-097 keep that to clusters that have a denial, and to a broken policy, not a missing list. |

## Design

### The API

Two files under `api/v1alpha1`, after the types of `v1beta1` exist (F3 of M6e), with `v1alpha1` alone:

```go
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 63 && self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')",message="the name must be a DNS label of at most 63 characters"
type ExternalNode struct { ... }

type ExternalNodeSpec struct {
    // +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.controlPlaneRef cannot be changed"
    ControlPlaneRef LocalControlPlaneReference `json:"controlPlaneRef"`
    SSH             ExternalNodeSSH            `json:"ssh"`
}

type ExternalNodeSSH struct {
    // +kubebuilder:validation:MinLength=1
    // +kubebuilder:validation:MaxLength=253
    // +kubebuilder:validation:XValidation:rule="isIP(self) || self.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$')",message="must be an IP address or a DNS name"
    Address string `json:"address"`
    // +kubebuilder:default=22
    // +kubebuilder:validation:Minimum=1
    // +kubebuilder:validation:Maximum=65535
    // +optional
    Port int32 `json:"port,omitempty"`
    // +kubebuilder:validation:Pattern=`^[a-z_][a-z0-9_-]{0,31}$`
    User string `json:"user"`
    PrivateKeySecretRef LocalSecretReference `json:"privateKeySecretRef"`
    // +kubebuilder:validation:Pattern=`^ssh-ed25519 [A-Za-z0-9+/]{68}$`
    HostKey string `json:"hostKey"`
}

type ExternalNodeStatus struct {
    // +optional
    KubeletVersion string `json:"kubeletVersion,omitempty"`
    // +optional
    JoinAttempts int32 `json:"joinAttempts,omitempty"`
    // +optional
    ResetAttempts int32 `json:"resetAttempts,omitempty"`
    // +optional
    BootstrapTokenID string `json:"bootstrapTokenID,omitempty"`
    // +listType=map
    // +listMapKey=type
    // +optional
    Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="self.metadata.name == self.spec.nodeName + '.' + self.spec.controlPlaneRef.name",message="the name must be <spec.nodeName>.<spec.controlPlaneRef.name>"
type NodeDenial struct { ... }

// +kubebuilder:validation:XValidation:rule="has(self.removal) == has(oldSelf.removal)",message="spec.removal cannot be added or removed"
type NodeDenialSpec struct {
    // +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.controlPlaneRef cannot be changed"
    ControlPlaneRef LocalControlPlaneReference `json:"controlPlaneRef"`
    // +kubebuilder:validation:MaxLength=63
    // +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
    // +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.nodeName cannot be changed"
    NodeName string `json:"nodeName"`
    // +optional
    Removal *NodeDenialRemoval `json:"removal,omitempty"`
}

type NodeDenialRemoval struct {
    // +kubebuilder:validation:Enum=NotReset;Reset
    Reset string `json:"reset"`
}
```

`LocalSecretReference` is a new type with a `name` of `MinLength=1`, unless one that fits exists by then. The
printer columns of [API changes](spec.md#api-changes) are markers. An Ed25519 public key in the wire format is 51
bytes, which is 68 characters of base64 without padding. `isIP` needs the CEL library of Kubernetes 1.31 in the
management cluster; if the oldest supported management cluster lacks it, the rule becomes two patterns.

### The controller of machines, `controllers/externalnode`

One reconciler for `ExternalNode`, with the fields of the `WorkerNode` reconciler: the client, an `APIReader`, the
`CommandRunner`, and `WorkloadClients`. It holds a finalizer on the object. It watches `ExternalNode` objects, the
`NodeDenial` objects (mapped by `spec.nodeName` and the control plane), the `ControlPlane` objects (mapped to the
machines that name them), and the Secrets that an object names (through an index on
`spec.ssh.privateKeySecretRef.name`). It watches nothing in the workload cluster and polls the `Node` every 30
seconds, as the node controller does.

While the object is not being deleted, in this order, each step returning a `RequeueError` while it waits:

1. **The control plane.** `nodepool.GetControlPlane`, or what #924 makes of it. Not available: report and stop.
2. **Joined?** `Joined` is `True` in the status, or the `Node` exists with the mark: go to step 7.
3. **The check**, unless `Checked` is `True`. Read the Secret, render the script, run it with `sudo -n bash`. The
   script is the one of node pools without the wait for cloud-init, with two checks in front: `sudo -n true`, and
   `test ! -e /etc/kubernetes/kubelet.conf`. The verdict on the versions is `judgeImageCheck` as it is. A failure
   or an error of the connection requeues after 30 seconds, doubling up to five minutes (MACH-025, MACH-034).
4. **The name.** Unless the operator has begun to join (`joinAttempts > 0`): a `Node` of the name without the mark is
   `NodeNameTaken`; a `NodeDenial` of the name without `spec.removal` is `NodeDenied`.
5. **The token and the denial.** Create the bootstrap token and record its ID. An attempt begins here: add one to
   `joinAttempts` and write the status before anything else, so that a removal from here on writes a denial again.
   Then, when a `NodeDenial` of the name with `spec.removal` exists, delete it and wait until it is gone.
6. **The join.** The script of node pools, through `sudo`. It resets first when this is not the first attempt. A
   failure requeues as NP-085, and the next look begins a new attempt at step 5.
7. **After the join.** Set `Joined`, delete the token, put the mark on the `Node` with a patch of that label alone,
   read the condition `Ready` and `status.nodeInfo.kubeletVersion` of the `Node`, and compare the version with
   `status.version` of the control plane.

While the object is being deleted:

1. No join was begun (`joinAttempts == 0`, `Joined` not `True`, and no `Node` with the mark): delete the token if
   the control plane is available, and release the finalizer.
2. The `ControlPlane` is gone or being deleted: go to step 6. It is not available: wait.
3. **The drain.** `controller/drain`, one round per look, every 10 seconds. A denial of the name that stands: one
   round, and on. The `Node` not `Ready`: on when nothing is left that was not accepted, or when the
   `lastTransitionTime` is five minutes old.
4. **The denial.** Create the `NodeDenial` if none of the name exists. Wait until it stands.
5. **The `Node`.** Delete it, and the token.
6. **The reset.** `sudo -n kubeadm reset --force` with a time limit of three minutes, counted in
   `status.resetAttempts`, which is written before each attempt. On success patch `spec.removal.reset` of a
   `NodeDenial` of the name that has `spec.removal`. After five failures record the events.
7. **The end.** When the control plane is available, delete a `Node` of the name that exists again. Release the
   finalizer.

The status is written with server-side apply under `kubernetesimal-externalnode-reconciler`, as the other kinds
with conditions do (`controller/conditions`).

### The controller of denials, `controllers/nodedenial`

One reconciler that is asked for a `NodeDenial` and works for its control plane: every request is mapped to the
control plane, so that one pass writes the whole ConfigMap. It holds a finalizer on each `NodeDenial`. It gets
`WorkloadClients` like the others.

One pass, for one control plane, at least every 30 seconds while a `NodeDenial` of it exists:

1. List the `NodeDenial` objects of the control plane. Those that are not being deleted are the names.
2. The control plane is gone or being deleted: release the finalizers of those being deleted, report
   `ControlPlaneNotFound`, stop. Not available: report, requeue.
3. No name is left: delete the binding, the policy, and the ConfigMap, then release the finalizers.
4. Otherwise apply the ConfigMap with exactly the names as keys, then the policy, then the binding, each with
   server-side apply and forced ownership under `kubernetesimal-nodedenial-reconciler`. A key that the manager no
   longer applies is removed by the apply; keys of others stay (MACH-094). Then release the finalizers of the
   objects that are being deleted.
5. When an apply changed an object while a `NodeDenial` of the control plane was `Enforced` before, record
   `NodeDenialRestored`.
6. **The look** (MACH-093), for each `NodeDenial` that is not `Enforced`, and for all of them after step 5: a
   client that impersonates `system:node:<name>` in `system:nodes` creates an Event in `default` with
   `dryRun: All`. An answer that carries the message of the policy is the denial. Anything else, also a success, is
   `NotEnforced` with what came back.

The impersonating client is built from the same configuration as the others, with `rest.ImpersonationConfig`; the
seam `workloadclient` gets a method for it, so that envtest can hand out a client of its second API server.

### What is written into the workload cluster

| Object | Written by | Field manager | When |
|---|---|---|---|
| Secret `kube-system/bootstrap-token-<id>` | `controllers/externalnode` | `kubernetesimal-externalnode-reconciler` | Created per attempt, deleted after the join or the removal |
| `Node` `<name>`: the label `kubernetesimal.kkohtaka.org/external-node`, `spec.unschedulable`, deletion | `controllers/externalnode` | the same | After the join; at the drain; after the denial |
| Evictions of Pods on `<name>` | `controllers/externalnode` | the same | At the drain |
| ValidatingAdmissionPolicy and ValidatingAdmissionPolicyBinding `kubernetesimal-node-denial`, ConfigMap `kube-system/kubernetesimal-node-denials` | `controllers/nodedenial` | `kubernetesimal-nodedenial-reconciler` | While a `NodeDenial` of the control plane exists |
| An Event of `default`, with `dryRun: All`, as `system:node:<name>` | `controllers/nodedenial` | the same | To see a denial; stores nothing |

### What machines share with node pools

Named here for [#924](https://github.com/kkohtaka/kubernetesimal/issues/924). Whether it is extracted first, and
into which package, is decided there and not in this plan.

| What | Where it is today | What a machine needs of it |
|---|---|---|
| The script of the check, and the verdict on the versions | `controllers/workernode/templates/check-image.sh.tmpl`, `judgeImageCheck`, `parseVersion`, `failedChecks` in `imagecheck.go` | The same checks without the wait for cloud-init, with `sudo` and `kubelet-config` in front |
| The script of the join, the bootstrap token, the hash of the authority | `join.sh.tmpl`, `newBootstrapToken`, `deleteBootstrapToken`, `caCertHash`, `joinDelay`, `lastLine` in `join.go` | The same, with another `description` of the token, and run through `sudo` |
| The state of the control plane | `nodepool.GetControlPlane` | The same |
| The client of the workload cluster | `Reconciler.workloadClient`, `workloadclient.Interface` | The same, and an impersonating client for `controllers/nodedenial` |
| The drain | `controller/drain`, already shared | A round that reports which Pods were accepted, which it does, and the bound of MACH-074, which is the caller's |
| The deletion of the `Node` | `deleteWorkloadNode` in `removal.go` | The same |
| Commands over SSH | `CommandRunner`, `ssh.Runner` | The same interface; a time limit per command for the reset |

Not shared: everything about virtual machines, cloud-init, and the generated host keys (`controllers/internal/guest`),
and the Deployment and Set kinds.

## How each requirement is tested

envtest means the suites under `test/envtest` with a second API server as the workload cluster and a fake
`CommandRunner`, as the node pools have. That API server is a real one, so it evaluates the policy.

| Requirements | How |
|---|---|
| MACH-001 to MACH-010, MACH-090 | envtest, against the CustomResourceDefinitions, without a controller running (MACH-010). |
| MACH-020 to MACH-026 | envtest with the fake runner: which user, key, and host key each call got; no call after the join (MACH-023); the errors of the runner for `Unreachable` and `HostKeyMismatch`. A unit test of `ssh.Runner` already shows that it does not authenticate to a server with another key (MACH-021). |
| MACH-030 to MACH-037 | Unit tests of the script against a fake root directory for each check, and of the verdict; envtest for the conditions, the retry, and that a passed machine is not checked again. |
| MACH-040, MACH-041 | envtest: a control plane that is not available, and a restart of the manager. |
| MACH-050 to MACH-059 | envtest: the token in the second API server, the arguments of the script, the retry, a `Node` without the mark, the mark, an emptied status, a denial of each kind before the join. |
| MACH-060 to MACH-065 | envtest: the test writes the status of the `Node`. A unit test of the comparison of versions. |
| MACH-070 to MACH-086 | envtest: Pods and a PodDisruptionBudget in the second API server; the test sets the condition `Ready` of the `Node` and its `lastTransitionTime`, so the bound of five minutes needs no waiting; the fake runner fails the reset. A restart of the manager between the steps (MACH-084). |
| MACH-091 to MACH-103 | envtest: the three objects, and requests that the test makes as `system:node:<name>` by impersonation, for a denied name and for another (MACH-092). The second API server of envtest has to authorize such a request; the suite gives the group `system:nodes` a rule for that, or starts the API server with `--authorization-mode=Node,RBAC`. Deleting and changing each object (MACH-094, MACH-095). |
| MACH-110 to MACH-115 | envtest, one case per reason, in the order of the tables. |
| MACH-120 to MACH-123 | envtest: the `managedFields` of what was written, and that nothing else in the second API server changed. |
| End to end | `TestExternalNode` of #926 claims, with a real machine: MACH-030, MACH-051, MACH-060, MACH-061 for the join; MACH-071, MACH-078, MACH-079, and MACH-092 for the removal, with the copied identity of the stand-in as #911 did; and MACH-059 by joining the same name again. |

Not verified automatically: the preconditions, and that a real kubelet is stopped by the policy on every replica of
the API server, which the run by hand of #928 can repeat with two replicas.

## Order of work

After F3 of M6e, and after #852 and #916 are implemented. Each step leaves the tests passing, and the specification
stays `approved` until the last one.

1. **The types of both kinds, the CustomResourceDefinitions, and the permissions** (#922). Tests of MACH-001 to
   MACH-010 and MACH-090. This is the pull request whose manifests the owner reviews.
2. **Reaching, checking, and joining** (#922): `controllers/externalnode` without a removal. MACH-020 to MACH-065
   except the lifting of a denial, and MACH-110, MACH-112 to MACH-115, MACH-120.
3. **The controller of denials** (#923): `controllers/nodedenial`. MACH-091 to MACH-103, MACH-121.
4. **The removal, and the denial at the join** (#923): MACH-059, MACH-070 to MACH-086, MACH-111, MACH-122, MACH-123.
5. **The end-to-end test** (#926), and the user documentation (#929): the requirements on a machine, how to remove
   one, what a reset leaves, and what to do about a stolen machine (N7).

#924 comes before step 2 if it is decided to extract first.

## Risks

- **The policy is a fault of the whole cluster when it is wrong.** The expression is small and is tested against a
  real API server in envtest, for a denied name, another name, a missing ConfigMap, and an empty one.
- **The first enforcement of a new policy takes a moment.** The look of MACH-093 waits for it. How long it takes
  with the API server of the project was not measured beyond "the same second" with one replica (#911).
- **A second kind that users may write.** A user can deny a node that works. The object says what it does in its
  name, and deleting it undoes it within a minute.
- **The status is lost together with a `Node` that registered again without the mark** (N6). It takes a move or a
  restore at the moment a kubelet restarted after its `Node` was deleted by hand.
- **A status that is lost between the lifting of a denial and the join** leaves a name without a denial and an
  object that does not know that it began to join. It takes a move within those seconds.

## Not verified

- **Nothing was run for this specification.** The policy is the one of #911 with other names and a
  `messageExpression`; that expression, and the ConfigMap with values, were not tried.
- That a request with `dryRun: All` as an impersonated node identity is denied by the policy as a real request is.
  The documentation of Kubernetes says that admission runs for dry-run requests; it was not tried here.
- That an apply of the ConfigMap by one field manager removes the keys that it no longer applies and leaves those
  of others. This is how server-side apply is documented to treat a map.
- What `hack/crdcompat`, and the check of M6e that both versions have the same schema, do with a kind that has one
  version (#907 names this too).
- That `isIP` is available in the CEL of every management cluster that the project supports.
- What `kubeadm join` prints, and whether it fails, when the kubelet of the joining node is denied by the policy:
  #911 saw the kubelet log the message and not register, on a node that had been joined before.
- A `ControlPlane` object that is deleted and created again on the same etcd cluster, with objects of the denial
  left in it. That the new authority rejects the old certificates is from the specification of control planes.
- More than one replica of the API server, a machine outside the Pod network together with a removal, and the
  operator doing any of it: #911 made every step by hand with one replica.
- `kubeadm reset --force` through `sudo` as another user than `kubernetesimal`, and on a distribution other than
  Ubuntu 26.04.
