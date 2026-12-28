# Plan for the cluster specification

This plan belongs to the [specification of clusters](spec.md). It is based on
[ADR 0016](../../adr/0016-the-cluster-kind-and-what-it-owns.md), the decisions of the breakdown of M5 in
[issue #656](https://github.com/kkohtaka/kubernetesimal/issues/656), the results of its experiments E1 and E2
([comment on #649](https://github.com/kkohtaka/kubernetesimal/issues/649)), the specifications of
[etcd clusters](../etcd/spec.md), [control planes](../controlplane/spec.md), and [node pools](../nodepool/spec.md),
and their code as it was on `main` on 2026-12-28.

## Decisions

### Decided by the owner

Adopted on 2026-12-28 in #656, and recorded by ADR 0016. They are listed so that the owner can still overrule them in
the review of this specification.

1. **A `Cluster` object contains the settings of its layers, and the operator creates the children (D1).** The `Etcd`
   and the `ControlPlane` object have the name of the `Cluster` object, and a `NodePool` object is named
   `<cluster>-<pool>`. `spec.etcd.version` is required and has no default. The replica counts default as in the
   layers, a boot image stays required, and a cluster may have no node pool. CLUSTER-004 to CLUSTER-010,
   CLUSTER-020 to CLUSTER-022.
2. **The network plugin is a required field without a default, with the values `Cilium` and `None`, passed on to the
   `ControlPlane` object (D2).** With `Cilium` the operator installs it, which the specification of control planes
   says after #675. With `None`, `Ready` stays `False` until the user has installed a plugin. CLUSTER-110 to
   CLUSTER-114. As #649 asks, these requirements are a step of their own (step 6 of the
   [order of work](#order-of-work)), so that the other steps do not wait for #675.
3. **On deletion the three kinds of children are deleted at the same time, and the nodes are not drained (D3).** The
   `Cluster` object is gone only after its children. A child is owned through an owner reference with
   `controller: true`. CLUSTER-090 to CLUSTER-095.
4. **A direct change of a child is put back within one minute, and the fields that the `Cluster` object does not
   write are left. A `NodePool` object that is deleted directly is created again; an `Etcd` or a `ControlPlane`
   object that is gone after it had existed is not, and a condition reports it (D4).** CLUSTER-040, CLUSTER-041,
   CLUSTER-060 to CLUSTER-064.
5. **Two summary conditions and `NameConflict` (D5).** `Available`: the API server answers. `Ready`: etcd is ready,
   the control plane is available with its add-ons and its tunnel ready, and every node pool is ready; while `False`
   it names the first layer that holds it up. The status stays small and holds nothing that cannot be rebuilt.
   CLUSTER-070 to CLUSTER-078, CLUSTER-102.
6. **Existing objects are not adopted, and the three kinds stay usable on their own (D6).** CLUSTER-100 to
   CLUSTER-103, CLUSTER-077.
7. **`TestCluster` is the end-to-end test of the kind, in the shard of `TestConformance` (D7).** Step 7.
8. **The kind is named `Cluster` (D9).**
9. **This specification is new files only and starts before M4 is closed; the specifications of control planes and
   of node pools are not revised here (D10).** What this draft found in them is under
   [What this draft found in the layers](#what-this-draft-found-in-the-layers).
10. **The `Cluster` object keeps owner references on its children, holds a finalizer of its own, and deletes its
    children with ordinary deletes; a deletion in the foreground is not supported (decision 7 of ADR 0016, accepted
    with it on 2026-12-28).** CLUSTER-090, and the first of the [known limitations](spec.md#known-limitations).

### Decided while drafting, for the owner to look at

These are choices between behaviors that a user can observe, and the ones where another answer was close. Each says
what was chosen, what it costs, and what else was possible.

11. **The fact that an `Etcd` or a `ControlPlane` object existed is kept in the status, as
    `status.initialization.etcdCreated` and `status.initialization.controlPlaneCreated` (CLUSTER-062).** ADR 0016
    left the place open between the status and the metadata.
    - **Why the status.** The same pattern exists twice: `status.initialization.becameReady` of an `Etcd` object
      (ETCD-114) and `status.initialization.controlPlaneInitialized` of a `ControlPlane` object (CP-063), both "set
      once, never cleared". The status is written through its own subresource, so `kubectl apply`, `kubectl replace`,
      `kubectl edit`, and a GitOps tool that replaces the object do not touch it. An annotation is removed by
      `kubectl replace -f` of a manifest that does not carry it, which is an everyday command; then the operator
      would create an empty etcd cluster under a `Cluster` object that nobody meant to change.
    - **It can be rebuilt while it matters least.** While the object exists and is owned, the fact follows from it
      (CLUSTER-062, last sentence), which is what #653 asks and what ADR 0007 asks of a status. The only thing in the
      status that cannot be rebuilt is the fact about an object that is already lost.
    - **What happens when the fact is lost:** only when the object is lost and the status is lost too. The operator
      then takes the object for one that was never created and creates a new one: an etcd cluster with empty data, or
      a control plane with new authorities. The specification says so under Known limitations, and does not hide it.
      With a new `Etcd` object next to the old control plane, the API server does not reach it at first, because its
      client certificate is of the old authority (CP-015); CP-024 replaces that certificate once it is due, and from
      then on the control plane serves the empty etcd cluster.
    - **What it costs.** A move of M8 does not carry the status over (ADR 0007). A move therefore has to refuse a
      `Cluster` object with a lost child, or carry the two fields. A move needs a pause anyway (S11 of #656): without
      one, the operator of the target would create new children for a `Cluster` object that arrives before its
      children, whatever the place of the fact.
    - **What else was possible.** (a) An annotation on the `Cluster` object: survives a move and a restore from a
      backup, lost by `kubectl replace` and by anyone who edits metadata. (b) Both, and the object counts as having
      existed when either says so: the safest, at the price of a second place that users see and may copy to another
      `Cluster` object with a manifest. (c) A finalizer-like marker in `metadata.finalizers`: survives everything
      but blocks the deletion of the `Cluster` object while the operator is away, and is a misuse of the field.
      (d) Inferring the fact from the other children, such as "a `ControlPlane` object that was initialized proves
      that the `Etcd` object existed": covers one direction only, and was left out to keep the rule one sentence.
      Option (b) is the one to take if the owner weighs a restore from a backup higher than a small API.
12. **A loss is reported by reasons of `Ready` and `Available`, `EtcdLost` and `ControlPlaneLost`, and by a `Warning`
    event, not by a fourth condition (CLUSTER-063, CLUSTER-071, CLUSTER-072).** D5 fixed three condition types, and
    a lost layer is the strongest reason why a cluster is neither available nor ready, so it is the first row after
    `Deleting`. The cost: `kubectl wait --for=condition=...` cannot wait for a loss alone. The other way was a
    condition `ChildLost`, one more type in the API to promote in M6.
13. **`Ready` names the layers from the bottom up, except that "no node" is asked last (CLUSTER-072).** The order is
    etcd, the API server, the add-ons, the tunnel, the node pools, and a failure below explains the ones above. The
    exception: `AddonsReady` and `TunnelReady` of a control plane are `False` with the reason `NoNodes` until the
    first node has joined (CP-180). Asked in their place, they would hide why no node has joined, such as a failed
    join or a failed check of the image, which only the `NodePool` object knows. So a `NoNodes` is skipped, the node
    pools are asked, and `NoNodes` is reported only when every declared pool is ready. The cost is a table that is
    not strictly by layer. The other ways: strictly bottom-up (a pool that cannot join shows as `AddonsNotReady`),
    or the node pools before the add-ons (a network plugin that does not start shows as `NodePoolNotReady` with
    `NodeNotReady`, although the control plane knows the cause).
14. **A cluster without a node is not `Ready` (the reason `NoNodes`), also when it declares no pool.** D5 says that
    `Ready` needs the add-ons and the tunnel ready, and a control plane reports neither as ready without a node. D1
    says that a cluster may have no pool. Both hold: such a cluster is created, is `Available`, and is not `Ready`,
    because it can run no workload. Nodes that join in another way, through a `NodePool` object that a user creates
    (CLUSTER-077) or from outside in M7, make it `Ready`. The other way was to call a cluster without declared nodes
    `Ready` once its API server answers, which makes `Ready` mean two things. The cost of the choice: `kubectl wait`
    for `Ready` never returns for a cluster that has no node on purpose.
15. **With `None` and no plugin, `Ready` is `False` with the reason of the layer that waits, `AddonsNotReady` or
    `NodePoolNotReady`, and the message adds that a plugin has to be installed (CLUSTER-113).** The operator cannot
    see whether a plugin of the user's is installed: it knows no plugin but its own. It sees that cluster DNS is not
    ready (CP-181 already says that a plugin may be missing) or that nodes are not ready, so a reason of its own,
    such as `NetworkPluginNotInstalled`, would claim more than the operator knows, and would also be reported when a
    node is not ready for another cause. Until the first node has joined, the reason is the pool's, and the hint
    appears only once a node exists and is not ready.
16. **The message of `Ready` and `Available` names the child, its condition, and the reason of that condition, and
    does not repeat the child's message (CLUSTER-073).** #652 asks for both "the reason and the message of that
    layer" and "no message contains an error text that changes from one attempt to the next". The two do not go
    together: the message of `Available` of a `ControlPlane` object contains the text of the error of the request
    (`controllers/controlplane/status.go`), and of the conditions that are summed up here only `Ready` of an `Etcd`
    object has a message that is promised to stay the same (ETCD-041, since 2026-12-28). A copy of the others could
    change with every attempt and be written each time. The cost: one more `kubectl describe`, of the object that
    the message names. The other way: copy the message, and accept the writes, or first make the messages of the
    layers stable.
17. **Where the `Cluster` object does not set an optional field, the operator removes it from the child
    (CLUSTER-021, CLUSTER-040).** D4 says that the fields which the operator writes are put back "with server-side
    apply". Server-side apply alone does not remove a field that another manager set: a user could add
    `spec.dataDisk` to the `Etcd` object of a cluster whose `Cluster` object has none, the members would be replaced
    (ETCD-060), and the `Cluster` object would describe a cluster that does not exist. E2 found that the operator
    writes nothing into the `spec` of an `Etcd` or a `NodePool` object, so the `Cluster` object can own those wholly.
    The cost is one more way of writing, see [Writing a child](#writing-a-child).
18. **While the name of the `Etcd` object is taken, the operator creates neither the `ControlPlane` object nor a
    `NodePool` object; while the name of the `ControlPlane` object is taken, no `NodePool` object (CLUSTER-101).**
    ADR 0016 says that the operator "does not go on for that child". That alone is not enough: a `ControlPlane`
    object that the operator creates names the `Etcd` object by name, so it would start an API server on the etcd
    cluster of a stranger (CP-020), and the nodes of a pool would join the control plane of a stranger. The cost: one
    conflict holds up the whole cluster, not one child.
19. **`spec.network.plugin` cannot be changed (CLUSTER-111), and its name is `plugin`.** #675 fixes the name and the
    rule of the field of the `ControlPlane` kind, and is not written yet. The breakdown recommends that it cannot be
    changed. If #675 decides otherwise, CLUSTER-111 is revised with it, before #677. The specification therefore
    names the field of the `ControlPlane` kind only as "the network plugin field".

### Decided while drafting: the smaller choices of the breakdown

S1 to S12 of #656 apply and are taken as they are. S13 (the numbers of the decision records) and S14 (the tracking
issue of the documentation) are not about this specification.

20. **S1.** The specification is `docs/specs/cluster`, with the prefix `CLUSTER`.
21. **S2.** `Cluster` is namespaced, and its children are in its namespace.
22. **S3.** The embedded settings are types of their own (`ClusterEtcdSpec`, `ClusterControlPlaneSpec`,
    `ClusterNodePoolSpec`, `ClusterNetworkSpec`). Only `BootImage`, `DataDisk`, and the selector of a Secret key are
    shared: `ControlPlaneSpec` has the required `etcdRef` and the `controlPlaneEndpoint` that the operator writes,
    and `EtcdSpec` has the default of 3.5.1 and `imagePersistentVolumeClaimRef`.
23. **S4.** `spec.etcd` has `bootImage` only. The operator keeps `imagePersistentVolumeClaimRef` of the child absent
    (CLUSTER-021).
24. **S5.** What a child rejects, the `Cluster` object rejects with the same rule (CLUSTER-002 to CLUSTER-010), and
    CLUSTER-011 states the property that the table-driven test of #650 checks. The supported versions of etcd are an
    enumeration in the schema of `Etcd`, and are repeated in the schema of `Cluster`.
25. **S6.** The name of a `Cluster` object follows CP-008, and `<cluster>-<pool>` has at most the 40 characters of
    NP-064. A consequence that the specification states: a cluster whose name has more than 38 characters can have
    no pool.
26. **S7.** `spec.nodePools` is a list with the key `name`. Removing an entry deletes its `NodePool` object, with
    the drain of NP-110 (CLUSTER-033).
27. **S8.** `spec.version` cannot be changed.
28. **S9.** The status is written with server-side apply and the field manager
    `kubernetesimal-cluster-reconciler`.
29. **S10.** No copy of the kubeconfig (CLUSTER-022).
30. **S11.** No scale subresource, no pause, no autoscaling.
31. **S12.** `spec.etcd.loginPasswordSecretKeySelector` is optional and passed on. The sample does not set it.

### Decided while drafting: the rest

32. **The children are created at once, in the order `Etcd`, `ControlPlane`, node pools, and none waits for another
    to become ready (CLUSTER-020).** The layers wait for each other themselves (CP-020, NP-070), so the `Cluster`
    controller needs no order of its own and no state between steps.
33. **A condition of a child counts for `Ready` only when it is current (CLUSTER-072).** Its `observedGeneration`
    has to be the `metadata.generation` of the child. Otherwise `Ready` could stay `True` for a moment after a change
    that the child has not seen, such as more replicas of a pool. Each layer sets its conditions with the generation
    it read (`controllers/etcd/prober.go`, `controllers/controlplane/status.go`, `controllers/nodepool/reconciler.go`).
    `Available` does not ask for it: whether the API server answers does not depend on the `spec`.
34. **An `Etcd` or a `ControlPlane` object is lost as soon as it is being deleted, not only once it is gone
    (CLUSTER-061),** because a deletion cannot be taken back, and the user learns of it while the virtual machines
    still exist. A child whose owner reference was removed is not owned, and counts the same way.
35. **A lost object does not stop the rest.** The other children are kept and still follow the `Cluster` object
    (CLUSTER-064), and the deletion of the `Cluster` object completes (CLUSTER-094).
36. **A pool that was removed keeps `Ready` `False`, with `NodePoolBeingRemoved`, until its `NodePool` object is
    gone (CLUSTER-072).** The cluster is not yet what the `Cluster` object describes, and a blocked drain would
    otherwise show nowhere on the `Cluster` object.
37. **A pool that is created again waits for the old `NodePool` object to be gone (CLUSTER-034, CLUSTER-060).** The
    name is taken until then.
38. **What the layers let a user change, the `Cluster` object lets a user change:** `spec.etcd.version`,
    `spec.etcd.replicas`, the boot images, the data disk, the login password, and the replica counts.
39. **`spec.controlPlane` may be omitted,** because its only field has a default.
40. **At most 32 node pools (CLUSTER-008).** A rule of the schema that compares each pool name with the name of the
    object needs a bound for the list. 32 is more than the tests use and can be raised compatibly.
41. **The status has the endpoint and the version of the control plane and no counts of replicas or nodes
    (CLUSTER-070).** The counts are in the children.
42. **The children get no label that names their cluster.** Owning is the owner reference alone (ADR 0016, option 7
    (b) not taken), and a label would look like a second way to own.
43. **On deletion, the `ControlPlane` object is asked to go no later than a node pool (CLUSTER-091),** so that the
    node pools find their control plane being deleted and take the path of NP-111 from their first round on. Run 3
    of E1 shows that the other order also completes, within one round of the drain.
44. **The finalizer is the one of the operator,** `kubernetesimal.kkohtaka.org/finalizer`, as on the other kinds
    (`controller/finalizer`). Its name is not part of the specification.
45. **The kind is installed from the first step on,** as #650 to #653 say, each step with a change file. A build of
    `main` between the steps has a `Cluster` kind that does less than this specification says. No release is made
    before step 6 (#656, "What M5 needs from M4 first").

## What the experiments found

E1 and E2 of #656 were run on 2026-12-28 with an operator built from `main` at 9eb862e. The full record is the
comment on #649, and ADR 0016 has the table of the runs.

- **E1, deleting the three kinds at the same time.** In five runs, in three orders, by `kubectl` and through an owner
  that stood in for the `Cluster` object, everything was gone after 35 to 64 seconds, nothing was left behind, and no
  node was drained, or a drain that had started and was blocked was given up 5 seconds after the `ControlPlane`
  object began to be deleted. No order is needed (decision 3). Deleted in the foreground, the children lost their
  Secrets before their components (decision 10). The operator logged four errors, none repeated, when it wrote to a
  workload cluster whose etcd cluster was gone.
- **E2, two writers of the `spec` of a `ControlPlane` object.** A second field manager that never applies
  `spec.controlPlaneEndpoint` does not conflict with the control plane controller, with or without forcing, and the
  endpoint stays. The operator writes nothing into the `spec` of an `Etcd` or a `NodePool` object.
- **Not tried:** the `Cluster` controller itself, an etcd cluster of three members, several node pools, more than
  two nodes, a drain that is progressing, a restart of the operator during a deletion, and the Fedora image.

## Design

### The API (CLUSTER-001 to CLUSTER-012, CLUSTER-110, CLUSTER-111)

`api/v1alpha1/cluster_types.go`, a new file. No existing type changes.

```go
type ClusterSpec struct {
	// +kubebuilder:validation:Pattern=`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.version cannot be changed"
	Version string `json:"version"`
	Network ClusterNetworkSpec `json:"network"`
	Etcd ClusterEtcdSpec `json:"etcd"`
	// +kubebuilder:default={}
	// +optional
	ControlPlane ClusterControlPlaneSpec `json:"controlPlane,omitempty"`
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=32
	// +optional
	NodePools []ClusterNodePoolSpec `json:"nodePools,omitempty"`
}

type ClusterNetworkSpec struct {
	ServiceCIDR string `json:"serviceCIDR"` // the markers of ControlPlaneSpec.ServiceCIDR
	PodCIDR     string `json:"podCIDR"`     // the markers of ControlPlaneSpec.PodCIDR
	// Added by step 6: +kubebuilder:validation:Enum=Cilium;None, and "cannot be changed".
	Plugin ClusterNetworkPlugin `json:"plugin"`
}

type ClusterEtcdSpec struct {
	Version   string     `json:"version"` // required; the Pattern and the Enum of EtcdSpec.Version, no default
	Replicas  *int32     `json:"replicas,omitempty"` // default 1, minimum 1
	BootImage BootImage  `json:"bootImage"`
	DataDisk  *DataDisk  `json:"dataDisk,omitempty"`
	LoginPasswordSecretKeySelector *corev1.SecretKeySelector `json:"loginPasswordSecretKeySelector,omitempty"`
}

type ClusterControlPlaneSpec struct {
	Replicas *int32 `json:"replicas,omitempty"` // default 1, minimum 1
}

type ClusterNodePoolSpec struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=38
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name      string    `json:"name"`
	Replicas  *int32    `json:"replicas,omitempty"` // default 1, minimum 0
	BootImage BootImage `json:"bootImage"`
}

type ClusterStatus struct {
	ControlPlaneEndpoint *APIEndpoint                 `json:"controlPlaneEndpoint,omitempty"`
	Version              *string                      `json:"version,omitempty"`
	Initialization       *ClusterInitializationStatus `json:"initialization,omitempty"`
	Conditions           []metav1.Condition           `json:"conditions,omitempty"` // a map keyed by type
}

type ClusterInitializationStatus struct {
	EtcdCreated         *bool `json:"etcdCreated,omitempty"`
	ControlPlaneCreated *bool `json:"controlPlaneCreated,omitempty"`
}
```

- Rules on the object, as for `ControlPlane`: the name has at most 53 characters and the pattern of CP-008; the two
  ranges do not overlap (the rule of `ControlPlaneSpec`, on `ClusterNetworkSpec`); and, for the pools,
  `!has(self.spec.nodePools) || self.spec.nodePools.all(p, size(self.metadata.name) + size(p.name) < 40)`, with a
  `messageExpression` that names the first pool that is too long.
- `BootImage` and `DataDisk` carry their own rules, so CLUSTER-006, CLUSTER-007, and CLUSTER-010 need no new rule.
  The rule of `DataDisk` names `spec.dataDisk.size` in its message, which reads oddly under `spec.etcd`; the message
  is the shared type's and is left.
- The enumeration of the supported versions of etcd is a marker on `EtcdSpec.Version`, and markers cannot share a
  constant. `ClusterEtcdSpec.Version` repeats it, and a test compares the two enumerations in the generated CRDs, so
  that a release that adds a version to one and not to the other fails.
- The condition types and reasons are constants in the same file, as for the other kinds.
- Printer columns: `Version`, `Available`, `Ready`, `Age`. `+kubebuilder:ac:generate=true`, for the apply
  configuration of the status.
- One sample, `config/samples/kubernetesimal_v1alpha1_cluster.yaml`, with the images of the samples of the layers.
  It gets `plugin: Cilium` in step 6.

### The controller (`controllers/cluster`)

One reconciler for `Cluster` objects, registered through `controllers/wiring` like the others. It imports no other
controller. It needs nothing outside the API server of the management cluster: no etcd client, no API server client,
no workload client, and no command runner. Everything it knows of a layer it reads from the status of the child.

It watches `Cluster` objects, and the `Etcd`, `ControlPlane`, and `NodePool` objects that a `Cluster` object owns
(`Owns`). For CLUSTER-101, it also maps an `Etcd`, a `ControlPlane`, or a `NodePool` object that is not owned to the
`Cluster` objects of its namespace whose expected names contain its name, so that the operator continues when the
object in the way is gone. A reconciliation that ends with a conflict is also tried again after 30 seconds.

One round, for a `Cluster` object that is not being deleted:

1. Set the finalizer.
2. Read the `Etcd` object, the `ControlPlane` object, and the `NodePool` objects of the namespace that the `Cluster`
   object owns. An object that the cache does not show is read again from the API server before the operator
   concludes that it is missing: the cache may not show an object that was created a moment ago, and a conclusion
   from the cache alone would report a loss that is none, or try to create a child twice.
3. For the `Etcd` object: owned and present, write it and note that it existed; lost, leave it; a stranger under its
   name, note the conflict; absent and never created, create it and note that it existed.
4. For the `ControlPlane` object the same, and it is created only while the `Etcd` object is present and owned.
5. For each entry of `spec.nodePools` the same without the note, and a `NodePool` object is created only while the
   `ControlPlane` object is present and owned. An owned `NodePool` object that no entry declares is deleted.
6. Compute the status from what was read and written, and apply it.

The reconciler follows the shape of the others: it takes a copy of the `spec` and of the status, returns the new
status, and the caller applies it, also when a step failed, so that a conflict or a loss is reported while a write
of a child keeps failing (CLUSTER-078, CLUSTER-120). A wait is a `RequeueError`.

### Writing a child

- **Creating** is a `Create`, never an apply. A `Create` fails when an object of the name exists, so a stranger that
  appeared since the last read cannot be taken over (CLUSTER-100). An apply would write over it and add the owner
  reference.
- **Updating** is a server-side apply with the field manager `kubernetesimal-cluster-reconciler`, forcing ownership,
  of the fields of CLUSTER-021 and nothing else, and only when the child differs from them, so that CLUSTER-031
  holds without a request. The applied configuration of a `ControlPlane` object never contains
  `spec.controlPlaneEndpoint` (E2, CLUSTER-041). The apply carries the UID of the object that was read; step 3 of the
  order of work shows in a test that an apply with the UID of another object is refused, and uses the
  `resourceVersion` instead if it is not.
- **Removing a field that has to be absent** (decision 17): when the `Etcd` object has `spec.dataDisk`,
  `spec.loginPasswordSecretKeySelector`, or `spec.imagePersistentVolumeClaimRef` and CLUSTER-021 says absent, the
  operator sends one JSON merge patch that sets those fields to `null` and the other fields of CLUSTER-021 to their
  values. It has to be one request: an `Etcd` object that a user moved from `bootImage` to
  `imagePersistentVolumeClaimRef` is valid only with exactly one of the two, so setting one and removing the other
  in two requests would be rejected. The same patch covers a field that the operator itself set with `Create` and
  that the `Cluster` object no longer has, which server-side apply would leave, because the manager of the `Create`
  still owns it. A `ControlPlane` and a `NodePool` object have no field of CLUSTER-021 that can be absent.

### Status (CLUSTER-062, CLUSTER-070 to CLUSTER-078, CLUSTER-102)

Written with server-side apply and the field manager `kubernetesimal-cluster-reconciler`, through
`controller/conditions`, and only when it differs from what was read. One writer owns the whole status, so there is
no second field manager as for the kinds with a prober.

The conditions are pure functions of the `Cluster` object and of what was read of the children, in
`controllers/cluster/status.go`, so each row of the tables of CLUSTER-071 and CLUSTER-072 is a unit test, and the
envtests show the rows end to end. The messages are built from the kind, the name, the type, and the reason only
(CLUSTER-073).

`status.initialization` is applied with the values that were read, turned to `true` by step 3 or 4 of the round, and
never with `false` or absent once it was read as `true`. The events of CLUSTER-063 and CLUSTER-102 are recorded when
the reason or the named object changes, as the layers do for `NameConflict`.

### Deleting (CLUSTER-090 to CLUSTER-095)

For a `Cluster` object that is being deleted and has the finalizer: delete the `ControlPlane` object, the `Etcd`
object, and every owned `NodePool` object that is not being deleted yet, in that order within one round, each with
an ordinary delete and the UID that was read as a precondition. Nothing is created and nothing is written to a
`spec`. While an owned child exists, apply the status with the reason `Deleting` and the names of what is left, and
wait: the watch of the children starts the next round. When none is left, remove the finalizer. An object that is
not owned is not looked at.

The `Cluster` controller does nothing in the workload cluster and removes no finalizer of a child: each layer
deletes itself as its specification says. When the finalizer of a `Cluster` object is removed by hand, or the
operator is uninstalled, the garbage collector deletes the children in the background through their owner
references, which kept the order of the layers in run 5 of E1.

### Permissions

RBAC markers on the reconciler, which `make manifests` turns into `config/rbac/role.yaml`: the rows of
[Permission changes](spec.md#permission-changes). The verbs `create` and `delete` on `controlplanes` and `nodepools`
are new for the operator, and are called out in the pull request of step 3.

## How each requirement is tested

The envtests are in a new suite, `test/envtest/clusters`, on the harness of `test/envtest/harness`, which runs every
controller of the operator with fakes for etcd, the API servers, the workload clusters, and the virtual machines. So
the children of a `Cluster` object become ready in envtest, and the conditions are shown with the real controllers
of the layers. The schema tests are in `api/v1alpha1`, with no manager running. `TestCluster` is the end-to-end test
of #654.

| Requirement | Kind of test | How |
|---|---|---|
| CLUSTER-001 to CLUSTER-010, CLUSTER-012 | envtest | Schema tests in `api/v1alpha1`, with no manager running, which gives CLUSTER-012: each rejection with the field in the error, each default, and each update that is and is not allowed. |
| CLUSTER-011 | envtest | A table of `Cluster` specifications, valid and invalid one rule at a time. For each, the test creates the `Cluster` object and the children that CLUSTER-021 gives, and both are accepted or both rejected; the same for updates. A second test compares the enumerations of the etcd versions in the two CRDs. From step 3 on, the children of the table are built by the functions of the controller. |
| CLUSTER-020, CLUSTER-021 | envtest, end-to-end | The children, their owner references, and every field of the table, for a cluster with and without the optional fields, with a name of 53 characters, and with a pool whose name fills the 40. `TestCluster` applies the sample and finds the children. |
| CLUSTER-022 | envtest, end-to-end | The Secrets `<cluster>-kubeconfig` and `<cluster>-ca` and the Service `<cluster>-apiserver` exist, and no Secret or Service is owned by the `Cluster` object. `TestCluster` uses the kubeconfig. |
| CLUSTER-023 | envtest | Two clusters of one name in two namespaces, and two in one namespace. |
| CLUSTER-030, CLUSTER-031 | envtest | Each field of the table changed on the `Cluster` object; the same manifest applied again leaves every `metadata.generation`. |
| CLUSTER-032 to CLUSTER-034 | envtest | An entry added, removed, and renamed, and added again while the old `NodePool` object is held by a finalizer of the test. The drain of the removed pool is the fake's. |
| CLUSTER-040, CLUSTER-041 | envtest, end-to-end | Each field of the table changed or removed with another field manager, `spec.dataDisk` and `spec.imagePersistentVolumeClaimRef` set on the child, `kubectl scale` of the `Etcd` object; a label, an annotation, and `spec.controlPlaneEndpoint` are left, and the kubeconfig keeps its contents. `TestCluster` changes the replicas of a pool directly and sees them put back. |
| CLUSTER-060 | envtest | A `NodePool` object deleted directly comes back with a new UID, after the old one is gone. |
| CLUSTER-061 to CLUSTER-064 | envtest, unit | The `Etcd` and the `ControlPlane` object deleted directly, each held by a finalizer of the test first: lost while being deleted and when gone, not created again after a restart of the manager, the event, the other children untouched. The status emptied while the children exist, and the fields come back. A child whose owner reference was removed. |
| CLUSTER-070, CLUSTER-075, CLUSTER-076 | envtest | The fields follow the `ControlPlane` object; the status emptied with the status subresource is the same again. |
| CLUSTER-071, CLUSTER-072, CLUSTER-073 | unit, envtest, end-to-end | A unit test for every row and its message. Envtests bring about each row with the fakes: etcd not healthy, the API server not answering, an add-on not ready, an agent not ready, a node that does not join, a pool that is removed, no node, and a condition that is not current. `TestCluster` waits for `Ready` without changing the `Cluster` object. |
| CLUSTER-074, CLUSTER-078 | envtest | The fields of the conditions, `lastTransitionTime` across a change of reason, and a write of the status that the harness refuses (`harness.Writes`) and then lets through, as for the other kinds. |
| CLUSTER-077 | envtest | A `NodePool` object of the user that names the control plane: not changed, not counted, and still there after the `Cluster` object is deleted. |
| CLUSTER-090 to CLUSTER-092 | envtest, end-to-end | Finalizers of the test hold each child in turn: all are being deleted within the bound, the `Cluster` object stays, and the message names what is left. `TestCluster` deletes the `Cluster` object and finds the children, the virtual machines, the Secrets, and the PersistentVolumeClaims gone before it. |
| CLUSTER-093 | envtest, end-to-end | The fake workload cluster refuses every eviction, and the deletion completes; a pool that is being removed with a blocked drain when the `Cluster` object is deleted. `TestCluster` deletes with a PodDisruptionBudget of `maxUnavailable: 0`, as E1 did. |
| CLUSTER-094 | envtest | A `Cluster` object deleted before etcd is ready, before the API server answers, while a conflict holds a child back, and with a lost child. |
| CLUSTER-095, CLUSTER-103 | envtest | A stranger under each expected name, and a `NodePool` object of the user, are the same after the deletion and after an entry is removed. |
| CLUSTER-100 to CLUSTER-102 | envtest | A stranger under each expected name before the `Cluster` object is created: untouched, no child that names it, the condition, the event, and the operator continues after it is gone. Two strangers, and the order of the message. A cluster that never had one has no condition. |
| CLUSTER-110, CLUSTER-111, CLUSTER-114 | envtest | Schema tests, with no manager running. |
| CLUSTER-112 | envtest, end-to-end | The field of the `ControlPlane` object, and put back after a direct change. `TestCluster` applies the sample with `Cilium` and installs nothing. |
| CLUSTER-113 | unit, envtest | The message with `None`, for each of the two reasons and for a reason that does not get the hint; `Ready` becomes `True` once the fake reports the nodes ready. No end-to-end test: a cluster with a plugin of the user's is what `TestNodePool` covers, as #676 proposes. |
| CLUSTER-120 to CLUSTER-122 | envtest | The harness refuses the write of one child (`harness.Writes`, extended to the kinds of the children): the others are written, and another `Cluster` object is not held up. The manager is restarted: no generation and no UID of a child changes. |

Every requirement can be verified automatically. What no test shows is under [Not verified](#not-verified).

## Order of work

Each step is one pull request of one issue of #656, test first, and leaves the tests passing. #651 is two pull
requests, steps 3 and 4. The specification stays `approved` until the last requirement is claimed.

1. **The specification (#649, this pull request).** `status: approved` by its merge.
2. **The kind (#650).** `api/v1alpha1/cluster_types.go` without `spec.network.plugin`, the generated CRD and deep
   copies, the CRD in `config/crd/kustomization.yaml`, the sample, and the schema tests. Claims CLUSTER-001 to
   CLUSTER-012. `make api-check` reports additions only. Lists the changes under `api/` and `config/crd/`. A change
   file.
3. **Create the children (#651, first pull request).** `controllers/cluster`, registered through
   `controllers/wiring`: the round up to the creation of the children, the conflict, and a status that has
   `NameConflict` only. Until step 5, an `Etcd` or a `ControlPlane` object that is deleted directly is created
   again. Claims CLUSTER-020 to CLUSTER-023, CLUSTER-100
   to CLUSTER-102, and CLUSTER-120 to CLUSTER-122 for creation. Lists the changes under `config/rbac/`. A change
   file.
4. **Changes, direct changes, and the pools (#651, second pull request).** Claims CLUSTER-030 to CLUSTER-034,
   CLUSTER-040, CLUSTER-041, CLUSTER-060, CLUSTER-077 for "not changed", and CLUSTER-103 for a removed entry. A
   change file.
5. **Status and conditions (#652),** then **deletion and a lost child (#653),** in that order, because both change
   the same package. #652 claims CLUSTER-070 to CLUSTER-078. #653 claims CLUSTER-061 to CLUSTER-064, CLUSTER-090 to
   CLUSTER-095, and the rest of CLUSTER-103, and adds `status.initialization` and the finalizer. The rows `EtcdLost`,
   `ControlPlaneLost`, and `Deleting` of the tables are #653's, the others #652's. A change file each.
6. **The network plugin (#677),** after step 3 and after #676 gave the `ControlPlane` kind its field.
   `spec.network.plugin`, the row of CLUSTER-021, the hint of CLUSTER-113, and `plugin: Cilium` in the sample. Claims
   CLUSTER-110 to CLUSTER-114. `make api-check` reports the new required field, and the pull request records it in
   `docs/api-breaking-changes.md`. If #675 gave the field another rule than "cannot be changed", this specification
   is revised first. A change file. Steps 2 to 5 do not wait for it.
7. **The end-to-end test (#654),** after steps 5 and 6, #529, and #530. `TestCluster`, in the group of
   `TestConformance` in `hack/e2e/shards`. Adds the end-to-end claims of the table. Whichever of steps 5, 6, and 7
   is merged last finds every requirement claimed and sets `status: implemented`.

## What this draft found in the layers

The specifications of the layers are not revised here (decision 9). These are the places where they, the issues, or
ADR 0016 do not fit this draft as they are written. None of them holds up the implementation.

1. **NP-113 and NP-111.** A node pool that is being deleted with a blocked drain, whose control plane then begins to
   be deleted, falls under both: NP-113 says that the deletion waits, NP-111 that no node is drained. The code
   follows NP-111 (run 3 of E1), and CLUSTER-093 relies on it. ADR 0016 already asks for "except as NP-111 says" in
   NP-113.
2. **Sentences of the layers that a `Cluster` object makes untrue.** The specification of control planes says under
   Out of scope that the user creates the `Etcd` object and installs the network plugin, and that a kind for a whole
   cluster "belongs to M5". Its table of permissions says that the operator does not create or delete `ControlPlane`
   objects, and the one of node pools says the same of `NodePool` objects. With this specification the operator
   does, for a `Cluster` object. No requirement of the layers is touched. #675 can correct the first, and the next
   revision of the node pool specification the second.
3. **#652 asks for two things that exclude each other:** the message of the layer in the message of `Ready`, and no
   text that changes between attempts. Decision 16 takes the second.
4. **D5 and D1 of #656 together** make a cluster without a node pool one that is never `Ready`. Decision 14 keeps
   both and says so.
5. **"Put back with server-side apply" (D4, decision 3 of ADR 0016)** does not cover a field that a user adds to a
   child and that the `Cluster` object leaves unset. Decision 17.
6. **"Does not go on for that child" (decision 5 of ADR 0016)** is not enough for the `Etcd` and the `ControlPlane`
   object, whose dependents name them. Decision 18.
7. **CP-023 and a lost control plane.** A `ControlPlane` object of a user that names the `Etcd` object of a cluster
   is next in line when the cluster's own control plane is lost, and then serves the data of the cluster with new
   authorities. CP-023 says so on purpose for the layers used alone. Stated under Known limitations.
8. **No limit on the name of an `Etcd` object.** The etcd specification has none, and a `Cluster` object brings
   names of up to 53 characters. The code labels objects with the name, and a label holds 63 characters, so the
   length fits, but no test of the etcd layer uses a name that long. Step 3 adds one for a cluster.

## Not verified

- **The `Cluster` controller.** It does not exist. E1 deleted children by hand and through a ConfigMap, and E2 used
  a second field manager in a test.
- **That the layers bring their conditions up to date after every change of their `spec`** within the minute that
  CLUSTER-075 allows. It was read from the code, not tested across the layers. Where a layer is late, `Ready` says
  that the child has not reported yet.
- **A `Create` followed by applies of the same manager,** and the merge patch that removes a field. The design
  follows what Kubernetes documents for managed fields. Step 3 and step 4 show it in envtest.
- **An apply with a UID as a precondition.** See [Writing a child](#writing-a-child).
- **Whether a deletion in the foreground can be made harmless** for a `Cluster` object, such as by owner references
  without `blockOwnerDeletion`. It was not tried, and #664 is the place for it.
- **A deletion with an etcd cluster of three members, several node pools, a drain that is progressing, or a restart
  of the operator in the middle.** E1 did not try them. The envtests of step 5 cover several pools and a restart
  with fakes.
- **The requirements on the network plugin against the specification of control planes,** which #675 has not
  written.
- **That `TestCluster` fits into the shard of `TestConformance`** on a hosted runner (#531).

## Risks

| Risk | What is done about it |
|---|---|
| The same rule in `Cluster` and in a child drifts apart | CLUSTER-011 and its table-driven test, and the comparison of the two enumerations. |
| `Ready` hangs on a condition of a child that is not current | Decision 33 was read from the code of the three layers. The message says which child has not reported. An envtest changes each child and waits for `Ready`. |
| A user loses data by deleting a `Cluster` object | Deleting does not drain, by decision of the owner. The user documentation of #658 and #661 says so. |
| The fact that a child existed is lost with the status | Decision 11. The limitation is stated, and option (b) there can be added compatibly. |
| A build of `main` between the steps has half a kind | No release before step 6 (decision 45). Each change file says what the kind does so far. |
| The messages of the layers are not stable | The `Cluster` object does not copy them (decision 16). |
