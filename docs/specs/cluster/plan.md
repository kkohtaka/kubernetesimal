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

### Decided by the owner for issue #790

Drafted on 2026-12-29 with CLUSTER-130 to CLUSTER-136 for
[issue #790](https://github.com/kkohtaka/kubernetesimal/issues/790). Decisions 46 to 49 and 52 were the five open
questions of the draft. The owner answered them on 2026-12-30, each as it was recommended, and approved the
specification as drafted: a report alone and the rules for `spec.etcd.version` later (46), nothing of a child
changed while its update is rejected (47), the one reason `ChildWriteRejected` of `Ready` (48), the wide rule for
what counts as rejected (49), and the implementation before the release that closes M5 (52). Decisions 50 and 51
were taken while drafting.

46. **The `Cluster` object reports a rejected write of any child, and the rules for `spec.etcd.version` stay a later
    revision (open question 1).** The issue asks to weigh three ways.
    - **(a) A report on the `Cluster` object, taken.** It covers every rejection, whatever causes it: the rules of
      ETCD-201 to ETCD-203 and ETCD-212, a rule that a later revision gives a child, an admission policy or a
      webhook of the management cluster, a quota on the kinds of the children, a permission that the operator lacks.
      It costs no field and no rule: one reason, one event, and the code that tells a rejection from a failure for a
      while. What it does not give: the answer to `kubectl apply` still says that the change was accepted, and the
      user learns otherwise up to a minute later.
    - **(b) The same rules in the `Cluster` kind (decision 99 of the plan of etcd clusters), alone.** The change is
      refused at once, with the field of the `Cluster` object in the error. It covers the four rules and nothing
      else. It costs a status field, `status.etcdVersion`, because a rule sees only its own object; four rules that
      have to stay equal to those of the `Etcd` kind, with a test that compares them; the same lock as ETCD-212
      while the copy is not there, which is longer than for the `Etcd` object, because the copy comes after the
      original; and an answer to what an upgrade of the operator does with `Cluster` objects without the field. And
      it is not enough: the copy can be behind the `Etcd` object, which is itself up to a minute behind the cluster,
      so a change that the `Cluster` kind accepts can still be rejected for the `Etcd` object, and without (a) that
      is the silence of the issue again.
    - **(c) Both.** What (b) costs, for a refusal that comes a minute earlier in the cases that the copy catches.
    - **Why (a) alone now.** (a) is needed under every choice, so it is not lost work, and (b) can be added later
      without changing (a): a rule can be added to a kind compatibly as long as no release has objects that it
      would make invalid, and decision 99 already says that the revision is a pull request of its own. What speaks
      for (b) soon after: a tool of the GitOps kind shows a `Cluster` object as applied while its change is refused.
47. **Nothing of a child is changed while its update is rejected (open question 2, CLUSTER-133).** The operator
    writes a child as one object, and that stays. The other ways were to send the fields one by one and keep what
    is accepted, or to leave out the field that the answer names. Both make the cluster something that no manifest
    described: in the example of the issue, three members of etcd of a version that the user meant to leave. Both
    also guess: a rule can span fields (exactly one source of a boot image, the two ranges that must not overlap),
    an answer can name several fields or none (an admission webhook), and a field that is accepted alone can be
    wrong without the one that was refused. The cost is the one that the issue names: one refused field holds up
    the rest of that child, and a direct change of that child is not put back meanwhile. The message says so, so
    that the user does not wait for the rest.
48. **One reason of `Ready`, `ChildWriteRejected`, before the reasons of the layers, and no new condition type (open
    question 3).** `Ready` says whether the cluster is as the `Cluster` object describes it, and a cluster whose
    child refuses the description is not. Today `Ready` can stay `True` in that state: the `Etcd` object was not
    changed, so its condition is true and current. The row comes after the losses, which no write can repair, and
    before the layers, whose conditions are about a `spec` that the child does not have. One reason for the three
    kinds, because the message names the kind; the reasons `EtcdLost` and `ControlPlaneLost` are per kind because
    only those two kinds can be lost. A condition type of its own was the other way, as for decision 12: one more
    type to promote in M6, for a `kubectl wait` that hardly anyone needs.
49. **Rejected is every answer with an HTTP status from 400 to 499 but 401, 404, 408, 409, and 429 (open question
    4).** The task was to report only what another attempt cannot change. The API server tells that by the class
    of the status: 4xx says that the request is at fault, 5xx and no answer that the server is. The five exceptions
    are the 4xx answers that are about the moment and not about the request: credentials that are being renewed
    (401), an object that is gone since it was read (404), a timeout (408), a conflict with another writer or an
    object that exists (409), and too many requests (429). The answer to an apply whose UID does not match is 422
    and means "replaced since it was read", so it is an exception too (`isUIDMismatch` in the code). An admission
    webhook that cannot be reached answers 500 and is a failure for a while. "Cannot change" is meant for the same
    request against the same state: a rejection can still end without the user, when the state of the child
    changes (ETCD-212), which is why the operator keeps trying (CLUSTER-134). A narrower rule, 422 alone, would
    leave a quota and a policy in the log.
50. **The message holds the text of the API server (CLUSTER-131), against decision 16.** Decision 16 keeps texts of
    the layers out of the messages, because they can change with every attempt and would be written each time. The
    goal of the issue is that the user sees why, without the log, and the why is that text. The texts of the rules
    of our own kinds are built from the state of the object and stay the same while it does. For a text that does
    change, CLUSTER-134 bounds the attempts, and with them the writes of the status, to one in 10 seconds. The text
    is cut after 1,024 characters, which is what the note of an event holds.
51. **The report lasts until the write succeeds or is no longer needed, and the operator keeps trying
    (CLUSTER-134, CLUSTER-135).** It does not end when a later attempt fails for a while, so that `Ready` does not
    turn `True` in between. It ends without an event: the condition shows it. One event when the report begins and
    one when it comes to name another child, as for `NameConflict` (CLUSTER-102), and none for a text that changes.
52. **Part of M5 (open question 5):** the implementation comes before the release that closes M5 (#662), which
    would otherwise ship the state of the issue with #735.

### Decided for issue #790: the rest

53. **All three operations count: create, update, and delete.** The issue is about an update. A creation can be
    refused by a quota or a policy, and then the cluster never comes, with nothing on the `Cluster` object but
    "does not exist yet". A deletion of a removed pool can be refused the same way. One rule for the three is
    simpler than three.
54. **While the `Cluster` object is being deleted, a rejected deletion of a child gives the event and not the
    reason (CLUSTER-132).** `Deleting` stays the first row, as CLUSTER-092 says, and its message already names the
    child that is left. Adding the text to it would change CLUSTER-092 for a case that needs an admission policy
    against deleting.
55. **While the creation of the `Etcd` object is rejected, no `ControlPlane` and no `NodePool` object is created
    (CLUSTER-133).** That is what the code does for any `Etcd` object that is not there (`present` in
    `doReconcile`), and what CLUSTER-101 says for a name that is taken. It is written down here because the state
    now lasts and is reported.
56. **CLUSTER-011 gets an exception and is not otherwise changed.** With ETCD-201 to ETCD-203 and ETCD-212 it was no
    longer true as written: those rules are part of the schema of the `Etcd` kind. The table-driven test of
    CLUSTER-011 changes no version of etcd across a minor version, so it does not see it.
57. **The row `EtcdRestoring` of BKP-074 comes before `ChildWriteRejected`.** BKP-074 says "after
    `ControlPlaneLost`", and so does this revision. A restore changes no `spec` (BKP-075), so the two do not meet
    often; when they do, the restore is the stronger reason. The specification of backups is not revised here; its
    implementation takes the order from this decision.
58. **A rejection is not logged as an error with every attempt.** It is logged once when it begins, at the level of
    the other messages of the controller, and the round ends with a `RequeueError`.

### Decided by the owner for issues #723 and #735

Drafted on 2026-12-30 with CLUSTER-142 to CLUSTER-145 for
[issue #723](https://github.com/kkohtaka/kubernetesimal/issues/723) and CLUSTER-150 to CLUSTER-159 for
[issue #735](https://github.com/kkohtaka/kubernetesimal/issues/735). What is decided already: the `Cluster` object
gets a condition of its own for certificates and `Ready` stays as it is (the owner, 2026-12-30, decision 111 of the
[plan of etcd clusters](../etcd/plan.md)); and the `Cluster` kind gets the four rules of the `Etcd` kind, with a
copy of the status to compare with (decision 99 there, and decision 46 here). Decisions 59 to 61 were the three open
questions of the draft. **The owner answered them on 2026-12-30, each as it was recommended:** the name
`CertificatesUpToDate` (59), the field `status.certificatesExpirationTime` (60), and `Ready` left as it is by an
update of the version of etcd, with the condition `EtcdVersionUpToDate` (61). Each keeps what it cost and what else
was possible, as it was put to the owner.

59. **The condition for certificates is named `CertificatesUpToDate` (open question 1, CLUSTER-142).**
    - **Decided: `CertificatesUpToDate`,** defined as "no certificate that the operator replaces is overdue".
      It is the name of the condition of the `Etcd` kind, so a user who knows one knows the other. Today the
      operator replaces the certificates of the etcd layer and no others. When it comes to replace the certificates
      of the control plane (#724), their report joins the same condition, as one more row, and the `Cluster` object
      still has one condition for "a certificate needs you".
    - **What it costs.** The name promises more than the condition holds today. A `Cluster` object has authorities
      and certificates of the control plane that are valid for ten years and that nothing reports, and a user can
      read `True` as "all certificates of my cluster are fine". The specification says so under Known limitations.
      Decision 110 of the plan of etcd clusters avoided exactly this for the `ControlPlane` kind, with the name
      `EtcdClientCertificateUpToDate`, because that kind holds the other certificates itself.
    - **Not taken: `EtcdCertificatesUpToDate`.** It says what is counted today, and reads well next to
      `EtcdVersionUpToDate`. When #724 comes, the `Cluster` object then needs a second condition for the other
      certificates, or a condition named after etcd that counts more than etcd.
    - **Why it was the owner's.** A condition type of a released kind cannot be renamed: clients wait for it by
      name. The name is fixed by the first release that contains it.
60. **The `Cluster` object has the time at which the first certificate expires (open question 2, CLUSTER-144).**
    The task left this to be weighed.
    - **Decided: yes,** `status.certificatesExpirationTime`, the earlier of the two fields of the children.
      The condition says that something is overdue, and the field says by when it has to be repaired. It is the one
      part of the report that stays right while the operator does not run, which is when the condition is stale
      (decision 107 of the plan of etcd clusters, and its table of what is seen when). A user with many clusters
      reads one field of one kind, instead of two fields with two names on two kinds. The owner chose "a condition,
      an event, and a field" for the `Etcd` kind (decision 103 there), and the field is the cheap part here: it is
      a copy, written when a certificate is replaced, a few times a year for each cluster.
    - **What it costs.** One more field in a status that decision 5 keeps small, for good: a field of a released
      kind is not removed before `v1beta1`, and `v1beta1` copies the schema (D8 of #716). CLUSTER-076 gets a longer
      list. The field is the earlier of what the children report, so it says no more than they do: while one child
      has not reported, it is the time of the other alone.
    - **Not taken: the condition alone.** The message names the child, and the user reads the time there.
      The field can be added later, compatibly, when someone asks for it; it cannot be taken away later.
61. **An update of the version of etcd does not change `Ready`, and shows in a condition of its own (open
    question 3, CLUSTER-157, CLUSTER-158).** Decision 99 of the plan of etcd clusters asks what the `Cluster`
    object shows while an update is in progress and when its `Etcd` object reports `ClusterVersionHigher`.
    - **Decided: a condition `EtcdVersionUpToDate`, copied from `VersionUpToDate` of the `Etcd` object, and
      `Ready` as it is.** During an update the etcd cluster stays ready (ETCD-061) and, with three members or more,
      the API server answers every request (ETCD-210), so the cluster can run workloads, which is what `Ready` says.
      With `ClusterVersionHigher` nothing is lost and nothing stops either (ETCD-209). The condition gives
      `kubectl wait` something to wait for, and the status has the version that the etcd cluster is at. It is the
      same choice that the owner made for certificates on 2026-12-30: a condition of its own, and a cluster that
      works stays `Ready`. It adds nothing to `Ready`, so it can come after the release that closes M5.
    - **What it costs.** A sixth condition type on the main kind (`Available`, `Ready`, `NameConflict`,
      `DataEncrypted`, and the two of this revision). A tool that shows `Ready` alone shows a cluster as fine while
      its `Cluster` object asks for a version that will never be reached (`ClusterVersionHigher`), where the same
      mistake a minute later is `Ready` `False` with `ChildWriteRejected`. That state needs both copies to be
      behind, so it is rare.
    - **Not taken, (a): a row of `Ready` for `ClusterVersionHigher` alone,** after `ChildWriteRejected`, with a
      reason such as `EtcdVersionNotReachable`. The two ways in which a change back comes too late then look alike.
      A cluster that serves is then not `Ready`, which is what the owner did not want for certificates.
    - **Not taken, (b): `Ready` is `False` for the whole update,** with a reason such as `EtcdVersionUpdating`.
      `kubectl wait --for=condition=Ready` then waits for the end of an update. It breaks what "settled" means in
      the specification of upgrades for a cluster in an update, and it is not what a change of the boot image or of
      the number of members does, which also replace members.
    - **Why it was the owner's, and why then.** Both alternatives change when a cluster is `Ready`. After the
      release that closes M5 that is a change of behavior for clusters that a release reported as `Ready`, so either
      of them would have had to be in before that release. What was decided does not have to be.

### Decided while drafting for issues #723 and #735

Smaller choices between behaviors that a user can observe. The owner can overrule each of them.

62. **The condition for certificates has reasons of its own, which name the child, and does not copy the reason of
    a child (CLUSTER-142).** CLUSTER-141 copies the reason, because it has one source. Here there are two, and
    their reasons would be hard to tell apart on the `Cluster` object: `ClientCertificateOverdue` of the `Etcd`
    object is the client certificate of the operator, and `CertificateOverdue` of the `ControlPlane` object is the
    etcd client certificate of the API server. `EtcdCertificatesOverdue` and `ControlPlaneCertificateOverdue` say
    which object to read, as the reasons of `Ready` do, and the message has the reason of the child.
63. **An overdue certificate comes before a lost child, and the conditions of the children need not be current
    (CLUSTER-142).** A child that still exists and reports an overdue certificate is to be heard whatever happened
    to the other child; the loss itself is in `Available` and `Ready`. Decision 33 asks for a current condition
    where a condition depends on the `spec` of the child. Whether a certificate is overdue does not, and the
    conditions of an `Etcd` object are brought up to date by its prober, some time after a change. Asking for
    current conditions would turn `CertificatesUpToDate` to `False` and back with every change of `spec.etcd` or
    of the control plane, on a condition that people set alerts on. `EtcdVersionUpToDate` does ask for it
    (decision 67): it is about the `spec`.
64. **While a child has not reported, both conditions are `False` with `NotReported`, as CLUSTER-141 has it.**
    CLUSTER-074 allows `True` and `False` only. `True` would say that all is well while nobody has looked. An
    absent condition, as for `NameConflict`, makes `kubectl wait` fail in another way and gives a client two
    states to handle. The cost: `False` is not always an alarm, so an alert has to look at the reason or wait a
    few minutes after a cluster is created. The specification says so under Known limitations.
65. **No event for the `Cluster` object, and no message of a child in the message (CLUSTER-143, CLUSTER-145,
    CLUSTER-158).** The children record the events (ETCD-219, CP-250), with the names of the certificates, and a
    second event for the same thing would only repeat them. CLUSTER-141 records none either. The messages follow
    decision 16. The messages of ETCD-218 and of CP-250 are stable and could be copied; they are not, so that the
    two conditions of this revision and `DataEncrypted` follow one rule. Both can be added later.
66. **The copy is `status.etcdVersion`, the `status.version` of the `Etcd` object as it is (CLUSTER-150).** The
    name stands next to `status.version`, which is the version of Kubernetes that the control plane reports, and
    decision 46 already used it. `status.etcd.version` would mirror `spec.etcd.version` and leave room for more
    fields of the etcd cluster; no other is planned, and a nested object is one more thing that is absent or empty
    in a rule. The operator copies and computes nothing: what the version means is ETCD-205 alone.
67. **`EtcdVersionUpToDate` is `True` only when the `Etcd` object has the version of the `Cluster` object and
    reports on it (CLUSTER-157).** The condition of the `Etcd` object is about its own `spec.version`. Between the
    change of the `Cluster` object and the update of the `Etcd` object, and for as long as that update is
    rejected, the `Etcd` object is up to date with a version that the `Cluster` object no longer asks for. The
    reason `VersionNotApplied` covers that, and `NotReported` the time until the prober has seen the new `spec`.
    So "the update is complete" is one check on the `Cluster` object, as ETCD-206 is on the `Etcd` object.
68. **The rules are those of the `Etcd` kind, and the same answer is a requirement (CLUSTER-155).** Four CEL rules
    on the object, with `spec.etcd.version` and `status.etcdVersion` in place of `spec.version` and
    `status.version`. They cannot share code with the rules of the `Etcd` kind: markers are text. So CLUSTER-155
    states that both kinds give the same answer for the same versions, and one table-driven test runs every case
    against both. The minimum patch versions stand in two rules, and that test is what keeps them equal.
69. **A copy that is behind is reported, not prevented (CLUSTER-156).** A rule of a schema sees its own object
    only. Reading the `Etcd` object when a `Cluster` object is updated needs an admission webhook, which the
    operator does not have, and the `status.version` of the `Etcd` object is itself up to a minute behind the
    cluster (ETCD-209). CLUSTER-130 to CLUSTER-136 exist for a rejected write since #805, and this revision uses
    them as they are: no second report, and no change of those requirements.
70. **While the copy is not there, only the patch version can change (CLUSTER-154).** It is ETCD-212, for the
    reason given there: the `spec.etcd.version` before the update cannot stand in for the version that the cluster
    is at. On a `Cluster` object the lock lasts a little longer than on an `Etcd` object alone, because the copy
    comes after the original. A cluster whose etcd cluster never answers cannot change its minor version; it can
    be deleted.
71. **No printer column.** `kubectl get clusters` keeps `Version`, `Available`, `Ready`, and `Age`. A column is
    part of what a user sees, and the owner has not asked for one (decision 112 of the plan of etcd clusters).
72. **No record under `docs/adr`.** Decision 99 of the plan of etcd clusters says why for the rules: a rule can be
    loosened and a status field left unused. The conditions are copies. What cannot be undone after a release are
    the names, which decisions 59 to 61 put before the owner.
73. **The numbers.** CLUSTER-142 to CLUSTER-145 for certificates and CLUSTER-150 to CLUSTER-159 for the version of
    etcd. CLUSTER-140 and CLUSTER-141 are taken by the revision of issue #794. CLUSTER-137 to CLUSTER-139 and
    CLUSTER-146 to CLUSTER-149 stay free.
74. **Three sentences of requirements that exist are changed:** CLUSTER-004 (an update may change the version as
    the new rules allow), CLUSTER-011 (the exception is now only the copy that is behind), and CLUSTER-076 (the
    two new fields of the status). CLUSTER-130 to CLUSTER-136 are not changed. The example in the text before
    them, and one row of the table of what a user sees, are, because the `Cluster` kind now rejects that example
    itself.
75. **A restore gets no row in the new conditions.** BKP-074 gives `Available` and `Ready` the reason
    `EtcdRestoring`. The two conditions of this revision copy what the children say during a restore, whatever
    that is. The specification of backups is not revised here.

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
- **Removing a field that has to be absent** (decision 17): when the `Etcd` object has `spec.dataDisk` or
  `spec.loginPasswordSecretKeySelector` and CLUSTER-021 says absent, the operator sends one JSON merge patch that
  sets those fields to `null` and the other fields of CLUSTER-021 to their values. It has to be one request: a
  `bootImage` whose source a user changed is valid only with exactly one source, so setting one and removing the
  other in two requests would be rejected. (Until issue #769 removed `spec.imagePersistentVolumeClaimRef` from
  `Etcd`, the same held for that field and `bootImage`.) The same patch covers a field that the operator itself set with `Create` and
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

### A rejected write (CLUSTER-130 to CLUSTER-136)

All of it is in `controllers/cluster`. No type and no generated file changes but two constants in
`api/v1alpha1/cluster_types.go`: `ClusterReasonChildWriteRejected` and `ClusterEventReasonChildWriteRejected`, both
`"ChildWriteRejected"`.

- **Telling a rejection from a failure for a while** is one pure function of the error of a write, `rejection(err)`,
  in a new file `controllers/cluster/rejection.go`: it reads the HTTP status of an `apierrors.APIStatus` and applies
  the rule of decision 49, with `isUIDMismatch` for the apply. An error that is no answer of the API server is a
  failure for a while. `create`, `update`, and `deleteRemovedPools` already turn 404 and 409 into a `RequeueError`
  before; they now return a rejection as a value of its own type, `*rejectedError`, with the operation, the kind,
  the name, and the text, that `doReconcile` collects in the order of CLUSTER-130.
- **The condition.** `children` of `status.go` gets the first rejection of the round, and `readyCondition` gets the
  row after `leadingRow`. The message is built in one place from the operation, the kind, the name, and the text
  cut to 1,024 characters.
- **Lasting through a failure for a while (CLUSTER-135).** When a round has no rejection of its own, the condition
  that was read has the reason `ChildWriteRejected`, and the write of the child that it names was tried in this
  round and failed for a while, the round keeps the condition as it was read. The status is the memory, so it holds
  across a restart of the operator. When the write succeeded or was not needed, the row does not apply.
- **Not sending more often than once in 10 seconds (CLUSTER-134).** The reconciler remembers in memory, for each
  child by its UID (for a creation, by its kind and name), the last rejection: what was sent, as a hash of the
  desired `spec`, the `resourceVersion` of the child that was read, the time, and the rejection. A round that would
  send the same to the same within 10 seconds does not send, and takes the remembered rejection for its status. A
  change of the `spec` of the `Cluster` object changes the hash, and a change of the child its `resourceVersion`,
  so both are sent at once. The record is forgotten with the `Cluster` object, like the records of the events. After
  a restart the record is empty and the first round sends.
- **Sending at least once a minute (CLUSTER-134).** A round with a rejection ends with a `RequeueError` of 30
  seconds, as a round with a name conflict does. The watches of the `Cluster` object and of the children start a
  round on a change as before.
- **The event (CLUSTER-132)** goes through a `lastreport.Record` of its own, with the operation, the kind, and the
  name as what is compared, and the text only in the note, so that a text that changes records nothing. `finalize`
  uses the same function for a rejected deletion.
- **No loop.** The controller starts a round when the status of its `Cluster` object changes (`statusChanged`). A
  rejection whose text differs with every attempt would otherwise write the status, start a round, send the write,
  and write the status again, as fast as the API server answers. The record of the last rejection ends that: the
  round that the write of the status starts does not send.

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
| CLUSTER-020, CLUSTER-021 | envtest, end-to-end | The children, their owner references, and every field of the table, for a cluster with and without the optional fields, with a name of 53 characters, and with a pool whose name fills the 40. `TestCluster` applies the sample, with one etcd member instead of three (#655), and finds the children. |
| CLUSTER-022 | envtest, end-to-end | The Secrets `<cluster>-kubeconfig` and `<cluster>-ca` and the Service `<cluster>-apiserver` exist, and no Secret or Service is owned by the `Cluster` object. `TestCluster` uses the kubeconfig. |
| CLUSTER-023 | envtest | Two clusters of one name in two namespaces, and two in one namespace. |
| CLUSTER-030, CLUSTER-031 | envtest | Each field of the table changed on the `Cluster` object; the same manifest applied again leaves every `metadata.generation`. |
| CLUSTER-032 to CLUSTER-034 | envtest | An entry added, removed, and renamed, and added again while the old `NodePool` object is held by a finalizer of the test. The drain of the removed pool is the fake's. |
| CLUSTER-040, CLUSTER-041 | envtest, end-to-end | Each field of the table changed or removed with another field manager, `spec.dataDisk` set on the child, `kubectl scale` of the `Etcd` object; a label, an annotation, and `spec.controlPlaneEndpoint` are left, and the kubeconfig keeps its contents. `TestCluster` changes the replicas of a pool directly and sees them put back. |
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
| CLUSTER-130, CLUSTER-131 | unit, envtest | A unit test for the row and its place in the table, for the message of each operation, for a text of more than 1,024 characters, and for the order of several rejections. An envtest in `test/envtest/clusters` has the API server itself reject an update: a ValidatingAdmissionPolicy of the test refuses one value of a field of the `Etcd` kind, the `Cluster` object gets that value together with another change, and `Ready` turns `False` with the reason, the child, and the text of the policy, while `Available` stays. Once the rules of ETCD-201 are in the code (#735), the example of the issue is a second case. |
| CLUSTER-132 | envtest | The event with its reason and note, one event across several attempts, a second one when another child comes first, and the event for a deletion that the policy refuses while the `Cluster` object is being deleted, with `Ready` as CLUSTER-092 says. |
| CLUSTER-133 | envtest | In the envtest of CLUSTER-130: the `Etcd` object keeps every field and its `metadata.generation`, a direct change of another field of it stays, a change of a node pool in the same update of the `Cluster` object arrives, and with a policy against creating `Etcd` objects no `ControlPlane` and no `NodePool` object is created. |
| CLUSTER-134 | envtest, unit | `harness.Writes` counts the attempts and refuses with a rejection whose text differs each time: no more than one attempt in 10 seconds while nothing changes, one within the bound after a change of the `Cluster` object and after a change of the child, and one within a minute otherwise. The record of the last rejection is a unit test with a clock of the test. |
| CLUSTER-135 | envtest | The value is changed back, and the policy is removed, each in a case of its own: `Ready` leaves the reason, the held changes arrive, and no event is recorded. A rejection followed by a failure for a while (`harness.Writes`) keeps the reason. |
| CLUSTER-136 | unit, envtest | A table of answers for `rejection`: every status of the definition, the five exceptions, the UID that does not match, 500, 503, and an error that is no answer. An envtest refuses a write with 500 and with 409 and finds neither the reason nor an event. |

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
   `TestConformance` in `hack/e2e/shards`. Adds the end-to-end claims of the table. Since #655, it applies the
   sample with one etcd member instead of three: with three, the Pods requested 97 % of the memory of the node on a
   hosted runner. Whichever of steps 5, 6, and 7
   is merged last finds every requirement claimed and sets `status: implemented`.

8. **A rejected write (issue #790),** after step 5, which it builds on, and independent of steps 6 and 7. First
   the revision of this specification (its pull request is the approval). Then one pull request, tests first:
   `harness.Writes` learns to refuse with an answer that a test chooses, the unit tests, and the envtests of the
   table, committed before the code; then `rejection.go`, the row, the record, the event, the two constants,
   `make api-reference` if the reference lists reasons, a section "A change is not applied" in
   `docs/user/troubleshooting.md`, and a change file of the kind `Added`. Claims CLUSTER-130 to CLUSTER-136. No
   change under `config/crd/` or `config/rbac/` is expected, and the pull request says so. When #735 is merged
   first, the case of ETCD-201 is part of it; otherwise #735 adds it.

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

9. **CLUSTER-011 and the rules of ETCD-201 to ETCD-203 and ETCD-212 (issue #790).** The rules are in the schema of
   the `Etcd` kind, so "every update that the `Cluster` kind accepts leads to updates that the schemas of the
   children accept" stopped being true with them. Decision 56 adds the exception.
10. **BKP-074 and the new row (issue #790).** Both are "after `ControlPlaneLost`". Decision 57 gives the order, and
    the specification of backups can say so when it is revised next.
11. **"The `Cluster` kind does not exist in the code"** under "Differences from the current behavior" of the
    specification was out of date, because steps 2 to 5 are merged. The revision for issue #790 corrected it.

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

- **For issue #790: nothing was run.** The revision was written from the issue and from the code of
  `controllers/cluster` at 18a0165. That `Ready` can stay `True` while an update is rejected is read from
  `readyCondition`, not seen: the experiment of the issue reports the log and the `Etcd` object, not the condition.
- **That the API server of envtest serves ValidatingAdmissionPolicy** as the tests of step 8 need. If it does not,
  `harness.Writes` refuses with an answer built by the test, and the example of ETCD-201 is the case with a real
  API server.
- **The HTTP statuses that admission webhooks and policies of real clusters answer with.** The rule of decision 49
  is from the documentation of the API conventions, not from a survey.
- **The length and the form of the texts of the API server** for the rules of the children, beyond the examples in
  the specification of etcd clusters.

## Risks

| Risk | What is done about it |
|---|---|
| The same rule in `Cluster` and in a child drifts apart | CLUSTER-011 and its table-driven test, and the comparison of the two enumerations. |
| `Ready` hangs on a condition of a child that is not current | Decision 33 was read from the code of the three layers. The message says which child has not reported. An envtest changes each child and waits for `Ready`. |
| A user loses data by deleting a `Cluster` object | Deleting does not drain, by decision of the owner. The user documentation of #658 and #661 says so. |
| The fact that a child existed is lost with the status | Decision 11. The limitation is stated, and option (b) there can be added compatibly. |
| A build of `main` between the steps has half a kind | No release before step 6 (decision 45). Each change file says what the kind does so far. |
| The messages of the layers are not stable | The `Cluster` object does not copy them (decision 16). |
| A text of the API server that changes with every attempt makes the controller write the status and start a round without end | The record of the last rejection and CLUSTER-134, with an envtest that counts the attempts. |
| A failure for a while is taken for a rejection, or the other way round | The rule is one function with a table of answers as its test (CLUSTER-136). Taken for a rejection, a write is still sent again at least once a minute, so nothing is given up. |
| `Ready` turns `False` for clusters that were `True` | Only where a child differs from its `Cluster` object and cannot be written. The change file says so. |

## The revision of issue #794

The specification of control planes has the API server encrypt the data in etcd
([its plan](../controlplane/plan.md#the-revision-of-issue-794), decisions 134, 143, and 148 there). Two things reach the
`Cluster` kind, and both were decided while drafting, for the owner to look at:

- **The fields pass through** (CLUSTER-140). The interval of the rotation and the time that asks for a rotation
  at once are fields of the `spec`, so that the `Cluster` object can set them like every other field of a child: an annotation of the `ControlPlane` object
  would be put back by CLUSTER-040 or be outside the `Cluster` object. `ClusterControlPlane` gets
  `Encryption *ControlPlaneEncryption`, the type of the `ControlPlane` kind, with the same CEL rules, and the
  function that builds the `ControlPlane` object copies it. The recovery keys of the backups need nothing here:
  they are a field of the backup settings, which the `Cluster` kind shares with the `Etcd` kind (BKP-006).
- **The condition is copied, and `Ready` does not wait for it** (CLUSTER-141). An upgrade of the operator has to
  settle within ten minutes (UPG-026), and the rewrite of the data of a larger cluster takes longer. A user of a
  `Cluster` object reads one condition there instead of looking for the child. It is a fourth condition type; the
  reasons are those of CP-240 and three of this kind (`Deleting`, `ControlPlaneLost`, `NotReported`).

| Requirements | Test | Notes |
|---|---|---|
| CLUSTER-140 | envtest | Schema tests with no manager running, and the field of the `ControlPlane` object after a change and after a direct change of the child. |
| CLUSTER-141 | envtest | Each case, with a `ControlPlane` object whose status the test writes. `TestCluster` reads the condition once it is `True`. |

It is implemented with step 2 (the field) and step 4 (the condition) of the
[order of work](../controlplane/plan.md#order-of-work-for-the-revision-of-issue-794) of the control plane. The
revision of issue #790, which is open at the same time, uses CLUSTER-130 to CLUSTER-136.

## The revision of issues #723 and #735

Two things that the `Cluster` object lacked, in one revision because both change the same file: what it shows of a
certificate that is not replaced (CLUSTER-142 to CLUSTER-145, issue #723), and the rules and the report for an update
of the version of etcd (CLUSTER-150 to CLUSTER-159, issue #735, decision 99 of the
[plan of etcd clusters](../etcd/plan.md)). The decisions are 59 to 75
[above](#decided-by-the-owner-for-issues-723-and-735). Nothing was run for this revision: it was written from the
specifications of the layers and from the code of `api/v1alpha1` and `controllers/cluster` at ff90c44.

### Design

All of it is in `api/v1alpha1/cluster_types.go` and `controllers/cluster`. The controller still needs nothing
outside the API server of the management cluster: it reads the status of the `Etcd` and of the `ControlPlane`
object, which it reads already, and it watches both (`Owns`), so a change of a condition or of a field of a child
starts a round.

- **The types.** `ClusterStatus` gets `EtcdVersion *string` (`etcdVersion`) and
  `CertificatesExpirationTime *metav1.Time` (`certificatesExpirationTime`), both optional. The condition types
  `CertificatesUpToDate` and `EtcdVersionUpToDate` and their reasons are constants in the same file. The reasons
  that `EtcdVersionUpToDate` copies are the constants of the `Etcd` kind.
- **The rules** are four `XValidation` markers on the `Cluster` type, next to the rule for the names of the pools,
  each a copy of the rule of the `Etcd` type in `api/v1alpha1/etcd_types.go` with `self.spec.etcd.version`,
  `oldSelf.spec.etcd.version`, and `self.status.etcdVersion`, and `fieldPath=".spec.etcd.version"`. They stand on
  the object because they need the `spec` and the status. A write of the status leaves `spec.etcd.version` as it
  is, so the first clause of each rule accepts it (CLUSTER-155). `spec.etcd.version` is always a supported version
  (CLUSTER-004), so the clause of ETCD-212 for a version that is not of the form `MAJOR.MINOR.PATCH` is not needed.
- **The status.** `statusFields` of `controllers/cluster/status.go` returns the two new fields with the two that
  it returns today. Two pure functions, `certificatesCondition` and `etcdVersionCondition`, stand next to
  `availableCondition` and `readyCondition` and are called from `setStatus`. `etcdVersionCondition` compares
  `spec.etcd.version` with the `spec.version` of the `Etcd` object that was read. `check` gets a variant that does
  not ask for a current condition, for decision 63. The condition `DataEncrypted` of CLUSTER-141 is a third
  function of the same shape, from step 4 of the order of work of the encryption (#823); whichever comes second
  finds the helper.
- **Writing.** The status is applied by the one field manager as today, and only when it differs. The new fields
  are part of the applied configuration from the first round of the new operator on, which is what gives an object
  of the previous release its fields (CLUSTER-145, CLUSTER-159).
- **No event, no new watch, no permission, no flag.**

### How the requirements of this revision are tested

The schema tests are in `api/v1alpha1`, with no manager running. The envtests are in `test/envtest/clusters`, on
the harness that runs every controller with fakes, so the conditions of the children are written by the real
controllers of the layers.

| Requirement | Kind of test | How |
|---|---|---|
| CLUSTER-142, CLUSTER-143 | unit, envtest | A unit test for every row, the order of the rows, the message of each, and the message with both children overdue. Envtests bring about an overdue certificate of each child with the means of the envtests of ETCD-217 and CP-250 (a short validity, and a replacement that the fakes make fail), and find the condition, its reason, and that it becomes `True` again. A change of `spec.etcd.replicas` while the condition is `True` leaves its `lastTransitionTime`. |
| CLUSTER-144 | unit, envtest | Unit: the earlier of two times, one alone, and none. Envtest: the field follows a replacement of a certificate of each child, and is the same after the clock of the test has passed the time. |
| CLUSTER-145 | envtest | With an overdue certificate: `Available` and `Ready` are `True`, no event is recorded for the `Cluster` object, and no `metadata.generation` of a child changes. For the upgrade: the test removes the condition and the field from the status with another field manager, as an object of the previous release has it, restarts the manager, and finds both again without a change of a generation. |
| CLUSTER-150 | envtest | The field follows the `status.version` of the `Etcd` object, is absent before the fake etcd answers, and is absent for an `Etcd` object of the name that is not owned. |
| CLUSTER-151 to CLUSTER-155 | envtest | Schema tests, with no manager running, in the shape of `api/v1alpha1/etcd_version_update_schema_test.go`: the test writes `status.etcdVersion` through the status subresource and then updates `spec.etcd.version`. One table of changes, each from every supported minor version and with the status set and not set, is run against a `Cluster` object and against an `Etcd` object with the same versions, and the two answers are compared, with the field and the text of each error. Every write of the status and every update that leaves the version are accepted. |
| CLUSTER-156 | envtest | `harness.Writes` refuses the writes of the status of the `Cluster` object, so that `status.etcdVersion` stays at `3.6.18` while the fake etcd and the `Etcd` object come to `3.7.5`. A change back to `3.6.18` is then accepted for the `Cluster` object, the update of the `Etcd` object is rejected by ETCD-201, and once the writes pass again `Ready` reports `ChildWriteRejected` with the text of the rule and `status.etcdVersion` is `3.7.5`. A change to `3.7.5` is accepted and ends the report. This replaces the case of `test/envtest/clusters/rejection_test.go` that changes a `Cluster` object from `3.7.5` to `3.6.18`, which CLUSTER-151 now rejects; that test keeps its claims of CLUSTER-130 to CLUSTER-135 in the new form. |
| CLUSTER-157, CLUSTER-158 | unit, envtest, end-to-end | A unit test for every row and its message. An envtest takes a cluster of three members from `3.6.18` to `3.7.5` with the fake etcd and reads the rows of the table of the specification in their order, with `Ready` `True` wherever the condition `Ready` of the `Etcd` object is current, and no event; a second one brings about `ClusterVersionHigher` with the fake. End to end, `TestEtcdMinorUpgrade` of issue #736 changes `spec.etcd.version` of a `Cluster` object, waits for `EtcdVersionUpToDate` with the generation of the change, reads `status.etcdVersion`, and finds a change back rejected with the message of CLUSTER-151. |
| CLUSTER-159 | envtest | As for CLUSTER-145: the status of an object of the previous release, a restart of the manager, an update that changes nothing, and a change of the minor version that is rejected until the field is there. |

Every requirement can be verified automatically.

### What has to be in before the release that closes M5

From the release that closes M5 ([#662](https://github.com/kkohtaka/kubernetesimal/issues/662)) on, a change of
`v1alpha1` is compatible or waits for `v1beta1` (ADR 0019, D2 of #716): an object that the release stored has to
work with the next one. Measured by that:

| Part | What it is | Has to be in before #662? | What is fixed once a release contains it |
|---|---|---|---|
| The condition `CertificatesUpToDate` (CLUSTER-142, CLUSTER-143, CLUSTER-145) | A new condition type. `Ready` is not changed. | **No.** An addition. | The name of the type and of its reasons (decision 59). |
| `status.certificatesExpirationTime` (CLUSTER-144) | A new optional field of the status. | **No.** An addition. | The field: it is not removed before `v1beta1`, which copies the schema (decision 60). |
| `status.etcdVersion` (CLUSTER-150) | A new optional field of the status. | **No.** An addition. | The field. |
| The four rules (CLUSTER-151 to CLUSTER-155) | A tightened validation of a kind that exists. | **No, by the reading that the owner agreed to for the `Etcd` kind** (decision 98 of the plan of etcd clusters): they are transition rules, every stored object is read and an update that changes nothing is accepted (UPG-002, CLUSTER-159), and what they reject was never carried out before either, but refused for the `Etcd` object and reported. **It is cheaper before:** after the release, the rules take away a change that a release accepted, the entry in `docs/api-breaking-changes.md` is about a released kind, and the release ships the known limitation that `kubectl apply` accepts what is then refused. | The rules can be loosened later, not tightened further without the same question. |
| The condition `EtcdVersionUpToDate` (CLUSTER-157, CLUSTER-158), as decided | A new condition type. `Ready` is not changed. | **No.** An addition. | The name of the type and of its reasons. |
| The same, by an alternative of decision 61, which the owner did not take | A new row of `Ready`. | It would have had to be: after the release it changes when a cluster that a release reported as `Ready` is `Ready`. | The row. |

So nothing of the revision as the owner decided it has to wait for or to hurry before #662. Two things speak for doing
step 10 before it all the same: the tightening is then no change of a released kind, and the release does not ship the
limitation. Step 9 cannot come before the second pull request of #723, which is not in M5.

### Order of work for issues #723 and #735

The steps continue the [order of work](#order-of-work) above. Each is one pull request, tests first, and leaves
the tests passing. Both change `api/v1alpha1/cluster_types.go` and `controllers/cluster/status.go`, as step 4 of
the order of work of the encryption does (#823, CLUSTER-141), so the three are worked on one after the other, in
any order.

9. **The report of certificates ([#829](https://github.com/kkohtaka/kubernetesimal/issues/829)).** After this revision
   is approved, and after the second pull request of #723, which gives the children their conditions and fields. The
   unit tests and the envtests of the table, committed before the code; then the field, the constants, the two
   functions of the status, `make manifests generate api-reference`, a section in `docs/user/troubleshooting.md`, the
   sentences of the specifications of etcd clusters and of control planes that say that the `Cluster` object shows
   nothing, and a change file of the kind `Added`. Claims CLUSTER-142 to CLUSTER-145. Lists the changes under `api/`
   and `config/crd/`.
10. **The rules and the report of an update of etcd ([#735](https://github.com/kkohtaka/kubernetesimal/issues/735)).**
    After this revision is approved. The `Etcd` side of that issue is merged (#800), so this is what is left of it.
    The schema tests with the table for both kinds, the unit tests, and the envtests, committed before the code; then
    the field, the four rules, the constants, the functions of the status, the changed case of `rejection_test.go`,
    `make manifests generate api-reference`, the entry in `docs/api-breaking-changes.md`, written by hand because
    `make api-check` does not compare rules, `docs/user`, and a change file of the kind `Changed`. Claims CLUSTER-150
    to CLUSTER-159, the end-to-end claim excepted. Lists the changes under `api/` and `config/crd/`, and says that
    `config/rbac/` does not change.
11. **End to end (#736).** `TestEtcdMinorUpgrade` adds the end-to-end claim of CLUSTER-157. No issue of its own.

The specification stays `approved` until the last requirement is claimed.

### Not verified by this revision

- **Nothing was run.** That the conditions of an `Etcd` object are not current for a while after a change of its
  `spec`, which decision 63 rests on, is read from the prober and from decision 33, not measured.
- **The conditions and the fields of the children that are copied** are approved and not implemented (ETCD-216 to
  ETCD-223, CP-250, CP-251). Step 9 builds on what the second pull request of #723 brings.
- **The cost of four more CEL rules** on the `Cluster` kind against the budget of the API server for the rules of
  one definition. The `Etcd` kind carries the same four. The schema tests of step 10 show it when the CRD is
  installed.
- **That `harness.Writes` can hold the status of a `Cluster` object back** while the controllers of the layers go
  on, as the envtest of CLUSTER-156 needs. It refuses writes of the status for CLUSTER-078 today.
- **What the conditions of the children say during a restore** (decision 75).

### Risks of this revision

| Risk | What is done about it |
|---|---|
| The rules of the two kinds drift apart, or a release adds a minor version of etcd to one table of minimum patch versions only | CLUSTER-155 states the same answer as a requirement, and one table-driven test runs every case against both kinds. |
| A user is locked out of a change of the version that would be right, because the copy is wrong | The copy is rebuilt from the `Etcd` object within a minute (CLUSTER-076), a change within the minor version is always accepted, and with the copy in place the `Cluster` kind accepts what the `Etcd` kind accepts (CLUSTER-155). |
| A change is accepted and never carried out | CLUSTER-156 and CLUSTER-157: `Ready` with `ChildWriteRejected`, or `EtcdVersionUpToDate` with `ClusterVersionHigher`. Decision 61 is about the second. |
| `CertificatesUpToDate` is read as "every certificate" | Decision 59 names the cost, and the known limitation says it to users. |
| An alert fires on `False` with `NotReported` or `Deleting` | The known limitation says to look at the reason. Decision 64 has the alternatives. |
| Six condition types on the main kind | Three of them are copies with one rule (decisions 62 to 65). The promotion to `v1beta1` copies the schema and adds no work for them. |

## The revision of issue #840

The `Etcd` kind gets a size for its members and a warning when the database comes near what they can serve
(ETCD-224 to ETCD-238, decisions 116 to 131 of the [plan of etcd clusters](../etcd/plan.md)). The `Cluster` kind
passes the size on and shows the warning: CLUSTER-160 to CLUSTER-162 and one row of CLUSTER-021. Nothing was run
for this revision.

### Decisions of this revision

**Decided by the owner on 2026-12-30.** The owner answered the question of the names as it was recommended,
which is decision 76. Decision 77, the one open question of this revision, and decisions 78 and 79 were shown to
the owner as they are written, and the owner approved the revision with them. Decision 77 keeps what it cost and
what else was possible, as it was put to the owner.

76. **The `Cluster` object has the field as a whole, of the type of the `Etcd` kind (CLUSTER-160, CLUSTER-021).**
    `spec.etcd.virtualMachine` is copied to `spec.virtualMachine` of the `Etcd` object, or left absent, as
    `spec.etcd.dataDisk` is. The type is shared, so both kinds accept the same values and CLUSTER-011 holds
    without a second set of rules. The defaults inside the object are applied by the API server to the `Cluster`
    object, and the copy carries them. A `Cluster` object without the field has an `Etcd` object without it, which
    is what keeps the members of the clusters that exist (ETCD-232). The names follow the owner's answer
    of 2026-12-30 to open question 1 of the
    specification of etcd clusters.
77. **The warning shows in a condition of its own, `EtcdDatabaseSizeWithinLimit`, and not in one condition together
    with a missing member (CLUSTER-161).** The open question of this revision. Shown to the owner as it is written, and approved with the revision on 2026-12-30.
    - **Decided: a condition of its own, and one more for #835.** It is what the owner decided for
      certificates and for the version of etcd (decisions 59 to 61): a cluster that works stays `Ready`, and what
      needs the user has a condition that can be waited for and alerted on by its type. A database near its limit
      and a missing member differ in what the user does (more memory or less data, against a look at a virtual
      machine), in how fast (days, against now), and in how long the state lasts. In one condition with a table of
      reasons, the first row hides the second, so a cluster with a missing member would not show that its database
      is near the limit, or the other way around.
    - **What it costs.** A seventh condition type on the kind, and an eighth with #835, each a copy with one rule.
      A user who lists the conditions reads a longer list.
    - **Not taken: one condition for the state of the etcd cluster,** such as `EtcdHealthy`, with a reason for each
      cause. It keeps the list short and gives a dashboard one thing to show. Its reasons would have to be decided
      together with #835, which is not specified yet, and a later cause would have to fit under the same name.
    - **Why it was the owner's.** A condition type of a released kind cannot be renamed or split.
    #835 is not written here.
78. **The rows of the condition (CLUSTER-161).** `Deleting` and `EtcdLost` first, as in CLUSTER-157. `NotReported`
    covers an `Etcd` object without the condition, which is the state of every new cluster until its first member
    answers (decision 128 of the plan of etcd clusters); a known limitation says that an alert has to look at the
    reason. The reasons `NearLimit`, `QuotaExceeded`, and `WithinLimit` are copied, because there is one source.
    The condition of the `Etcd` object need not be current, as in CLUSTER-142 (decision 63): its `status` does not
    change because the `spec` of the `Etcd` object changed, only when its members did.
79. **No event, no field, no row of `Ready`, and the numbers (CLUSTER-162).** The events are those of the `Etcd`
    object. A size that does not fit into the management cluster shows on the `Etcd` object only (ETCD-230): what
    the `Cluster` object shows of a member that does not start is the question of #835. The requirements take
    CLUSTER-160 to CLUSTER-162; CLUSTER-146 to CLUSTER-149 stay free. No record under `docs/adr`, as decision 72
    says for the other copied conditions.

### Design of this revision

All of it is in `api/v1alpha1/cluster_types.go` and `controllers/cluster`.

- **The type.** `ClusterEtcdSpec` gets `VirtualMachine *VirtualMachine` (`virtualMachine`), the type that the plan
  of etcd clusters adds. The constants of the condition type `EtcdDatabaseSizeWithinLimit` are in the same file;
  the reasons that it copies are those of the `Etcd` kind.
- **The child.** The function that builds the `spec` of the `Etcd` object copies the field, or leaves it absent,
  with the other fields of CLUSTER-021. A direct change of it on the `Etcd` object is put back (CLUSTER-040) by
  the comparison that exists.
- **The status.** One more pure function, `etcdDatabaseSizeCondition`, next to `certificatesCondition` and
  `etcdVersionCondition`, with the variant of `check` that does not ask for a current condition (decision 63).
- **No event, no new watch, no permission, no flag.** The controller watches the `Etcd` object already.

What the implementation changes under `api/` and `config/crd/`: the field in `ClusterEtcdSpec` with the generated
deep copy and apply configuration, and the definition of `clusters` with the field, its defaults, and its two
rules. `make api-check` reports an addition. Under `config/rbac/`: nothing.

### How the requirements of this revision are tested

| Requirement | Kind of test | How |
|---|---|---|
| CLUSTER-160 | envtest | Schema tests with no manager running, on one table that is run against a `Cluster` object and against an `Etcd` object with the same values, as for CLUSTER-151 to CLUSTER-155: every rejection with its field, the defaults inside the object, and an object without the field. |
| CLUSTER-021, CLUSTER-030, CLUSTER-040 | envtest | The existing tests of the fields of a child get the row: the `Etcd` object has the field or lacks it, follows a change within a minute, and a direct change of it is put back. A `Cluster` object without the field has an `Etcd` object without it. |
| CLUSTER-161 | unit, envtest, end-to-end | A unit test for every row and its message. An envtest has the fake etcd report a size above the warning size and an alarm, and finds the condition, its reason, and that it becomes `True` again; a change of `spec.etcd.replicas` while it is `True` leaves its `lastTransitionTime`. End to end, `TestCluster` finds the condition `True` on its cluster. |
| CLUSTER-162 | envtest | With the condition `False`: `Available` and `Ready` are `True`, no event is recorded for the `Cluster` object, and no `metadata.generation` of a child changes. For the upgrade: the condition is removed from the status with another field manager, the manager is restarted, and the condition is back without a change of a generation, for a `Cluster` object without `spec.etcd.virtualMachine` whose `Etcd` object stays without the field. |

Every requirement can be verified automatically.

### Order of work for issue #840

The steps continue those [above](#order-of-work-for-issues-723-and-735), and are steps 1 and 5 of the order of work
of issue #840 in the [plan of etcd clusters](../etcd/plan.md#order-of-work). Their issues are created once this
revision is approved.

12. **The condition `EtcdDatabaseSizeWithinLimit`.** After the step that gives the `Etcd` object its condition
    (step 4 there). The unit tests and the envtests of the table, committed before the code; then the constants,
    the function of the status, a section in `docs/user/troubleshooting.md`, and a change file of the kind `Added`.
    Claims CLUSTER-161 and CLUSTER-162. Changes nothing under `api/` but constants, and nothing under
    `config/crd/` and `config/rbac/`. Small: one function and its tests, since steps 9 and 10 brought the
    helper for a copied condition.

The field (CLUSTER-160 and the row of CLUSTER-021) is not a step of its own: it is part of step 1 of the plan of
etcd clusters, because a size on the `Etcd` kind that a `Cluster` object cannot set would leave the main way in
without it, and because the two kinds share the type and the table of the schema test.

### Not verified by this revision

- **Nothing was run.** What the plan of etcd clusters lists as
  [measured and inferred](../etcd/plan.md#what-was-measured-and-what-is-inferred-issue-840) holds here too.
- **The cost of the two CEL rules of the shared type** in the definition of `clusters`, next to the rules that it
  has and the four that step 10 added. The schema tests show it when the definition is installed.
- **A restore** (BKP-074): what the condition of the `Etcd` object says during one is copied as it is, as
  decision 75 says for the other conditions.

