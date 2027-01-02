# Plan for the control plane specification

This plan belongs to the [specification of control planes](spec.md). It says how the requirements are going to be
met and tested. It is based on [ADR 0006](../../adr/0006-control-plane-as-pods-in-the-management-cluster.md),
[ADR 0007](../../adr/0007-cluster-api-conformance.md), the breakdown of milestone M3 into the issues #437 to #452,
and a reading of the etcd layer. No control plane was run when it was written. Issue #438 ran the components by
hand afterwards, with the arguments of this plan, and its results are in
[What a control plane costs on the runner](#what-a-control-plane-costs-on-the-runner).

The revision of M4 ([issue #512](https://github.com/kkohtaka/kubernetesimal/issues/512)), which lets nodes join, is
based on the decisions of the breakdown of M4 in issue #495 and on the experiment of issue #451, in which a worker
machine joined a control plane of this plan with `kubeadm join` once the changes of
[The revision of M4](#the-revision-of-m4) were made by hand on a throwaway branch. Its design is in that section, its
tests are in the table of [How each requirement is tested](#how-each-requirement-is-tested), and its steps are in
[Order of work for M4](#order-of-work-for-m4).

The second revision of M4 ([issue #513](https://github.com/kkohtaka/kubernetesimal/issues/513)), which adds
kube-proxy, cluster DNS, and the tunnel, is based on the decisions D8 and D10 of issue #495 and on the experiment of
issue #508, in which two workers of the node image of issue #476 joined a control plane of this plan, and became
ready and talked to each other once kube-proxy, CoreDNS, flannel, and konnectivity were installed by hand on the
throwaway branch `kkohtaka-ccbot/throwaway-worker-ready-probe`. Its design is in
[The revision of issue #513](#the-revision-of-issue-513), and its steps are in
[Order of work for M4](#order-of-work-for-m4).

The revision of M5 ([issue #675](https://github.com/kkohtaka/kubernetesimal/issues/675)), in which a `ControlPlane`
says which network plugin its workload cluster gets and the operator installs Cilium, is based on D2 of the breakdown
of M5 in issue #656, on [ADR 0017](../../adr/0017-cilium-as-the-network-plugin-that-the-operator-installs.md) and its
experiment of 2026-12-28, on what issue #676 says an installer has to handle, and on the manifests that this draft
rendered on 2026-12-29 from the pinned chart of Cilium with the values of
[The objects of Cilium](#the-objects-of-cilium-cp-203-cp-207). Its design is in
[The revision of issue #675](#the-revision-of-issue-675), what it did not verify is in
[Not verified by the revision of issue #675](#not-verified-by-the-revision-of-issue-675), and its steps are the last
section, [Order of work for issue #676](#order-of-work-for-issue-676).

The revision of M6 ([issue #727](https://github.com/kkohtaka/kubernetesimal/issues/727)), in which a change of the
configuration of an add-on replaces its Pods, is based on D3 of the breakdown of M6 in issue #716, on
[ADR 0019](../../adr/0019-in-place-upgrades-of-the-operator.md), on the requirements UPG-030 to UPG-034 of the
[specification of upgrades](../upgrade/spec.md), on the measurement of issue #690, and on a reading of
`controllers/controlplane` and of the values of the pinned chart of Cilium on 2026-12-29. No cluster was run and
nothing was rendered for it. Its design is in [The revision of issue #727](#the-revision-of-issue-727), what it did
not verify is in [Not verified by the revision of issue #727](#not-verified-by-the-revision-of-issue-727), and its
steps are in [Order of work for issue #690](#order-of-work-for-issue-690).

The second revision of M6 ([issue #794](https://github.com/kkohtaka/kubernetesimal/issues/794)), in which the API
server encrypts the data in etcd, is based on decision 4 of
[ADR 0020](../../adr/0020-backups-of-etcd-and-restoring-a-cluster.md), on
[ADR 0021](../../adr/0021-encryption-of-the-data-in-etcd.md), on the experiment of issue #778, whose
[result](https://github.com/kkohtaka/kubernetesimal/issues/778#issuecomment-8189761222) has the orders that are
safe and what breaks, on what the [plan of backups](../backup/plan.md#what-the-encryption-at-rest-needs) asks of it,
and on a reading of `controllers/controlplane` on 2026-12-29. Nothing was run for it. Its decisions are 115 to 140,
its design is in [The revision of issue #794](#the-revision-of-issue-794), and its tests, what it did not verify,
its risks, and its steps are the last sections.

The revision of [issue #850](https://github.com/kkohtaka/kubernetesimal/issues/850), which makes a host port of a Pod
reachable with `Cilium`, is based on the first full conformance run with the Cilium of the operator, in which the
test of host ports failed, and on the experiment of
[ADR 0022](../../adr/0022-host-ports-with-cilium-through-the-portmap-plugin.md) of 2026-12-30, which confirmed the
cause on a cluster of the operator, changed that cluster over to two forms of Cilium and back, and ran the test of
host ports and the smoke subset with each. Its decisions are 169 to 174, its design is in
[The revision of issue #850](#the-revision-of-issue-850), and its tests, what it did not verify, its risks, and its
steps are the last sections. The owner decided its three questions on 2026-12-30 (decisions 169, 171, and 173).

The revision of M7 ([issue #916](https://github.com/kkohtaka/kubernetesimal/issues/916)), which gives a control plane
an external endpoint, is based on the decisions D1, D2, D4, and D7 of the breakdown of M7 in
[#907](https://github.com/kkohtaka/kubernetesimal/issues/907) and its comments, on
[ADR 0025](../../adr/0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md), on the experiment of
[#909](https://github.com/kkohtaka/kubernetesimal/issues/909#issuecomment-8295046324), in which a machine outside the
management cluster joined a control plane once the changes of this revision were made by environment variables on a
throwaway branch and by hand, on the [specification of machines](../machine/spec.md), and on a reading of
`controllers/controlplane`, `workloadclient`, and `k8s/service` on 2027-01-02. Nothing was run for it. Its decisions
are 191 to 214, its design is in [The revision of issue #916](#the-revision-of-issue-916), and its tests, what holds
across a move, what the other specifications need, what it did not verify, its risks, and its steps are the last
sections.

## Decisions

Each one is a choice between behaviors that a user can observe, so each one is the owner's to overrule before the
specification is approved.

### Decided by the owner

On 2026-12-18 the owner accepted the recommended option of each of the thirteen questions of issue #437. They are
repeated here with what follows from them in the specification.

1. **D1: M3 starts on the etcd layer as it is.** The unbuilt work of M2 (replacing etcdadm, the authority's key out of
   the guests, rotation, persistent disks) moves to before M4. The control plane depends on the contract of the
   `Etcd` kind only: its condition `Ready`, its cluster Service, and its authority. The roadmap has to say so. That
   edit is not part of the pull request of this specification, which holds only these two documents, see decision 37.
2. **D2: one kind, `ControlPlane`,** for all three components.
3. **D3: the fields** `spec.version`, `spec.replicas`, `spec.controlPlaneEndpoint`, `spec.etcdRef`,
   `spec.serviceCIDR`, `status.initialization.controlPlaneInitialized`, `status.version`, `status.readyReplicas`, and
   `status.conditions`, and no others. The version is written with a leading `v`, as the contract of Cluster API
   writes it, although the `Etcd` kind writes `3.5.1` without one.
4. **D4: the user creates the `Etcd` object,** and `spec.etcdRef` names it. The control plane does not own it.
5. **D5: the operator signs the API server's etcd client certificate itself,** with the authority that
   `status.caPrivateKeyRef` of the `Etcd` object names (CP-015). The etcd specification does not change. When the
   PKI is redesigned, the `Etcd` controller should become the only issuer of its authority.
6. **D6: any version of the form `vMAJOR.MINOR.PATCH` is accepted,** there is no default, the operator is tested with
   `v1.37.0`, and `spec.version` cannot be changed until M6 specifies upgrades (CP-002, CP-006).
7. **D7: the administrator's certificate is valid for one year and renewed in M3** (CP-052, CP-054). The authorities
   and the certificates of the components wait for M6. Since 2026-12-29 they wait for a later milestone: the owner
   moved their rotation out of M6 (decision 104).
8. **D8: the Secrets have the names of Cluster API,** `<name>-ca`, `<name>-proxy`, `<name>-sa`,
   `<name>-kubeconfig` with the key `value`, and `<name>-apiserver-etcd-client`, without its Secret type and label.
   The Service is `<name>-apiserver`, because the cluster Service of an `Etcd` object is `<name>`.
9. **D9: `spec.replicas` defaults to one, and any number from one is accepted** (CP-001, CP-003). The end-to-end test
   uses two.
10. **D10: the Service is of the type `ClusterIP` only** (CP-050).
11. **D11: the keys in the etcd cluster are left when a `ControlPlane` object is deleted** (CP-092), which is a known
    limitation, and CP-023 keeps two control planes off one `Etcd` object.
12. **D12: the end-to-end test uses an `Etcd` object of one member,** unless issue #438 shows room for three. It
    does, so the end-to-end test uses three members, see
    [What a control plane costs on the runner](#what-a-control-plane-costs-on-the-runner).
13. **D13: the labels `specification` and `needs-owner` exist.** Nothing in the specification follows from it.

### Decided while drafting

**The API**

14. **The status names no Secrets.** The etcd layer names its Secrets in the status (ETCD-013). The `ControlPlane`
    kind does not: D3 lists the fields of the status and has no references, the names of the Secrets are fixed by the
    specification as Cluster API fixes them, and every reference would be a field to keep compatible and to keep true
    during a deletion (ETCD-072). Issue #441 says that the Secrets are named in the status. That sentence is not
    followed. If the owner prefers references, they are added as optional fields without breaking anything.
15. **`spec.serviceCIDR` is required and has no default (CP-005).** The usual default, `10.96.0.0/12`, is also the
    usual range of the management cluster, and the nodes of M4 are on the network of the management cluster and
    reach the API server through one of its Services. A default would make the overlap the normal case. A default
    can be added later without breaking anyone, and cannot be removed.
16. **The range is IPv4 only, with a prefix length from 12 to 28 (CP-005).** kube-apiserver accepts no IPv4 range
    larger than a /12. The upper bound leaves 14 addresses, enough for the Service `kubernetes`, cluster DNS, and a
    few more. IPv6 and dual-stack are left out.
17. **`spec.etcdRef` and `spec.serviceCIDR` cannot be changed (CP-006),** like `spec.version`. Another etcd cluster
    is another workload cluster, and another range invalidates the serving certificate of CP-013 and the addresses of
    every Service that exists.
18. **The name of a `ControlPlane` object is a DNS label of at most 53 characters that begins with a letter
    (CP-008).** The Service `<name>-apiserver` has to be a valid Service name of at most 63 characters, and without
    the rule a longer name would be accepted and then never get a Service. This is a requirement more than the range
    CP-001 to CP-007 that issue #439 cites, see decision 36.
19. **The kind has no scale subresource, no `status.replicas`, and no `status.phase`.** D3 does not list them. The
    contract of Cluster API asks a control plane that has `spec.replicas` for more replica counts and for the scale
    subresource. The experiment of issue #451 shows what an adapter needs, and they can be added then.

**Credentials**

20. **The Secrets of the components have fixed names (CP-013, CP-014, CP-016, CP-017):** `<name>-apiserver-tls`,
    `<name>-front-proxy-client`, `<name>-controller-manager`, and `<name>-scheduler`. Cluster API has no names for
    them, because its control planes keep them on the disks of machines. They are named in the specification so that
    the rules for objects with expected names (CP-100 to CP-104) cover them, and so that the tests of the Secrets
    compare against a specified object. The names are chosen so that none of the nine suffixes is the end of
    another: `<name>-controller-manager-kubeconfig` would be both the kubeconfig of the controller manager of `a`
    and the administrator's kubeconfig of a control plane called `a-controller-manager`.
21. **Types and keys.** Certificates are Secrets of the type `kubernetes.io/tls` with `tls.crt` and `tls.key`, as in
    the etcd layer and as Cluster API reads them. Kubeconfigs are `Opaque` with the key `value`. The service account
    key pair is `Opaque` with the public key under `tls.crt` and the private key under `tls.key`, the keys Cluster
    API uses, and not `kubernetes.io/tls`, because it holds no certificate.
22. **Validity (CP-010 to CP-017, CP-052, CP-054).** The authorities and the certificates of the components are valid
    for ten years, as in the etcd layer, because nothing renews them yet and a shorter time would be a date on which
    every control plane stops. Their rotation was planned for M6 when this was decided, and the owner moved it out of M6
    on 2026-12-29 (decision 104, issue #724). The administrator's certificate is valid for 365 days and is replaced when
    fewer than 180 days are left, so that a kubeconfig read from the Secret at any time is good for at least 180 days.
    The bound of ten minutes in CP-054 is the time the operator may take to notice.
23. **The administrator is `kubernetes-admin` in the group `system:masters` (CP-052),** as in the kubeconfig that
    Cluster API's own control plane provider publishes. The alternative that kubeadm moved to, a group that a
    ClusterRoleBinding gives the role `cluster-admin`, needs the operator to write into the workload cluster, which
    it does not do in M3. The cost is a known limitation: RBAC cannot restrict this certificate.
24. **Each certificate has a random serial number (CP-018).** The etcd layer gives all certificates the same one,
    which is one of its known limitations.
25. **The cluster domain is `cluster.local`, and the issuer of service account tokens is
    `https://kubernetes.default.svc.cluster.local` (CP-013, CP-033),** what kubeadm uses by default. The issuer cannot
    be changed later without invalidating tokens, so it is the common one.
26. **Authentication and authorization are those of a default kubeadm cluster (CP-032):** client certificates of the
    cluster authority, service account tokens, requests without credentials treated as `system:anonymous`, and the
    authorization modes `Node` and `RBAC`. Requests without credentials are not turned off, because a node of M4
    reads public information that way when it joins.
27. **Replaced in M4 by decisions 40 and 48.** In M3, the controller manager signed nothing and the API server had
    no certificate for kubelets: the controller manager got neither the private key of the cluster authority nor the
    one of the service accounts, although ADR 0006 foresees both, because nothing in M3 could test what it does with
    them. M3 enforced it with the envtest "mounts no private key of an authority into the controller manager or the
    scheduler". In M4 the controller manager gets both keys (CP-130, CP-132, CP-133), the API server gets a client
    certificate for kubelets (CP-140, CP-142), and CP-132 replaces that envtest. Its part about the scheduler stays.
    The front proxy authority and its client certificate were created in M3, as the roadmap asks, and CP-034 is how
    they can be observed without an aggregated API server.
28. **A user cannot bring an authority.** Cluster API lets a user create `<name>-ca` before the cluster. Here such a
    Secret is an object with an expected name that the operator does not own, and it stops the control plane with the
    condition `NameConflict` (CP-102, CP-103), as the owner decided for the etcd layer in issue #385.
29. **A Secret that is deleted is created again with new keys,** as in the etcd layer. It is listed as a known
    limitation. Refusing to create an authority again once the control plane has been initialized would be safer,
    and belongs with the rotation of the authorities, which is not part of M6 any more (decision 104, issue #724).

**Waiting for etcd**

30. **The operator waits for the condition `Ready` of the `Etcd` object once, before it starts the first replica,
    and never stops a control plane because of its etcd cluster afterwards (CP-020).** An API server whose etcd
    cluster is down fails its own health check, and the condition `Available` reports that. The authorities do not
    wait, so that their Secrets exist as early as possible.
31. **The oldest `ControlPlane` object has the etcd cluster (CP-023).** Who has it is computed from the objects on
    every pass. Nothing is written to the `Etcd` object, so D4 and D5 hold, and nothing has to be released when a
    control plane goes away. A control plane that runs is never displaced, because every other one is younger.
32. **The API server reaches etcd by the name of the cluster Service (CP-021),** `<etcd>.<namespace>.svc`, the name
    that members carry in their certificates (ETCD-016) and under which the operator itself verifies them (ETCD-017).

**Reaching the control plane**

33. **The endpoint is a name, `<name>-apiserver.<namespace>.svc`, and the port is 6443 (CP-051).** The cluster
    address of the Service changes when the Service is created again, and the name does not, so the certificates and
    the kubeconfigs survive that (CP-055). It is the same reasoning as decision 11 of the etcd plan. The name does
    not contain the cluster domain of the management cluster, which the operator does not know.
34. **The operator writes `spec.controlPlaneEndpoint` back when someone changes it (CP-055).** The schema cannot tell
    the operator from a user, and cannot compute the name, because a rule of the schema does not see the namespace.

**Status**

35. **Two conditions, `Available` and `NameConflict`, with the reasons of CP-064.** `Available` is about the API
    server alone (CP-062): the controller manager and the scheduler show in `status.readyReplicas`.
    `status.readyReplicas` is the smallest count of the three components (CP-060), because D3 has one number and a
    control plane is only as complete as its weakest component. `status.version` is what the API server reports
    (CP-061), not a copy of `spec.version`. The request of CP-062 is made with the administrator's kubeconfig, so the
    operator needs no credential of its own in the workload cluster. The bounds of CP-065, CP-070, and CP-071 are
    chosen from the intervals in the design below and from the defaults of Kubernetes' leader election, and are meant
    to be loose.

**Requirements beyond those the issues cite**

36. **Three requirements have numbers that no issue of M3 cites yet.** The numbers that the issues #439 to #450 cite
    mean what those issues take them to mean. Added are CP-008 (the name, decision 18), CP-035 (the address range
    of Services, which `spec.serviceCIDR` would otherwise have no requirement for), and CP-074 (the control plane
    keeps running when the operator restarts, as ETCD-082). The [order of work](#order-of-work) gives each to an
    issue: CP-008 to #439, CP-035 to #443 and #447, and CP-074 to #445.
37. **The roadmap is not changed here.** D1 asks that the roadmap says that M3 starts before the work of M2 is done.
    Issue #437 limits this pull request to the two documents, so that edit needs a pull request of its own, or goes
    into the one of issue #450, which updates the roadmap anyway.

**Other**

38. **Deleting stops the components before it deletes what they use (CP-091),** and waits for the replicas to be
    gone, as ETCD-070 waits for the virtual machines.
39. **Replicas are spread over nodes as a preference, not a rule (CP-072).** A rule would leave the second replica
    unscheduled on the single node of the end-to-end tests.

### Decided by the owner for M4

On 2026-12-22 the owner adopted the sixteen decisions of the breakdown of M4 in issue #495, as recommended. Four of
them shape this revision, and are repeated here with what follows from them.

40. **#495 D2: the controller manager signs the certificates of kubelets,** with the private key of the cluster
    authority mounted into its Pods from the Secret `<name>-ca`, as ADR 0006 foresees. The key stays in the management
    cluster, so no virtual machine holds it, and the exit criterion of M2 ("no virtual machine holds the CA private
    key") is untouched. The service account key is mounted as well. The scheduler still gets no key. This replaces
    decision 27 (CP-130, CP-132, CP-133). In #451 the join went through only after the controller manager got the key.
41. **#495 D3: a node joins with `kubeadm join` and a short-lived bootstrap token that the operator creates.** The
    control plane accepts bootstrap tokens, signs `cluster-info` with them, and removes them once they expire
    (CP-120 to CP-123), and it publishes what `kubeadm join` reads (CP-150 to CP-153). Creating the token, and running
    `kubeadm join` over SSH after the check of NP-020, are the node pool's, and belong to the specification of node
    pools (issue #521).
42. **#495 D9: `spec.podCIDR` is required, has no default, cannot be changed, and must not overlap
    `spec.serviceCIDR`** (CP-110 to CP-113). A new required field breaks existing `ControlPlane` objects. That is
    free only because no release has the kind yet, and #495 says that no release is made before the field is merged.
    The change is recorded in `docs/api-breaking-changes.md` when `make api-check` asks for it, in the pull request
    of issue #516.
43. **#495 D16: the end-to-end tests create the control plane at the version of the node image.** The tag of the node
    image carries the full Kubernetes version, and NP-020 checks that its kubelet and kubeadm have exactly the
    `spec.version` of the control plane. So "tested with `v1.37.0`" in the specification becomes "tested with the
    version of the node image", which stays `v1.37.0` until the end-to-end tests boot a node image. The management
    cluster of the end-to-end tests keeps its own version, which need not be the same.

### Decided while drafting the revision of M4

**The Pod network range**

44. **`spec.podCIDR` is IPv4 with a prefix length from 8 to 22, and every node gets a /24 (CP-110, CP-114).** A /24
    per node is the default of kube-controller-manager and of kubeadm, and gives a node room for 254 Pods, more than
    the 110 a kubelet runs by default. The controller manager refuses a cluster range that is more than 16 bits larger
    than the range of a node, which gives the lower bound of 8. The upper bound of 22 leaves room for four nodes, the
    least that the end-to-end tests and a small cluster need. The size of the range of a node cannot be set. A field
    for it can be added later without breaking anyone.
45. **"Overlap" means that one network contains the network address of the other (CP-111),** which for two networks in
    CIDR notation is the same as sharing any address, and is what a CEL rule can compute with the CIDR library.
    Overlap with the ranges of the management cluster cannot be checked by the schema, and stays a precondition.

**Bootstrap tokens and signing**

46. **The controller manager signs for all three signers of Kubernetes that can be requested
    (CP-130):** `kubernetes.io/kube-apiserver-client-kubelet` for the client certificates of kubelets,
    `kubernetes.io/kubelet-serving` for their serving certificates, and `kubernetes.io/kube-apiserver-client` for other
    clients, which is what `--cluster-signing-cert-file` and `--cluster-signing-key-file` do, as in a kubeadm cluster.
    `kubernetes.io/legacy-unknown` cannot be requested through `certificates.k8s.io/v1`. The certificates are valid
    for 365 days, the default of the controller manager. The kubelet renews its own before they expire
    (`rotateCertificates` of CP-152).
47. **Only the client certificates of kubelets are approved automatically (CP-131),** by the rules of a kubeadm
    cluster: the first one for a bootstrap token of the joining group, and the renewals for the node itself. Serving
    certificates of kubelets are not approved automatically, because Kubernetes has no approver that checks the
    addresses in them, and kubeadm leaves them to the kubelet's own self-signed certificate. The API server therefore
    does not verify kubelets, which is a known limitation, as in a default kubeadm cluster.
48. **The API server's client certificate for kubelets has the common name `kube-apiserver-kubelet-client` and no
    organization, and a ClusterRoleBinding gives that user `system:kubelet-api-admin` (CP-140, CP-153).** kubeadm puts
    the same certificate into a group that has `cluster-admin`, and before Kubernetes 1.29 into `system:masters`. The
    API server only needs the API of kubelets, which `system:kubelet-api-admin` is. Until the binding of CP-153
    exists, kubelets answer the API server with 403, which only matters once nodes exist, and nodes cannot join
    before the objects of CP-150 to CP-153 exist either.
49. **The bounds of CP-122 and CP-123 are one and two minutes.** The bootstrap signer reacts to changes, and the
    token cleaner checks a token when it expires. The bounds are meant to be loose, like those of decision 35.

**Objects in the workload cluster**

50. **The objects for joining have the names that kubeadm gives them (CP-150 to CP-153),** so that `kubeadm join`
    finds them and a reader who knows kubeadm clusters recognizes them. The one binding that kubeadm does not have,
    for the client certificate of decision 48, has the prefix `kubernetesimal:`.
51. **The documents of `kubeadm-config` and `kubelet-config` hold only the fields that the specification lists
    (CP-151, CP-152),** those that #451 needed and those that make a kubelet of a node match the control plane. Every
    other field gets the default of kubeadm and of the kubelet. `cgroupDriver: systemd` is what the contract of the
    node image asks for. The cluster DNS address is the tenth address of `spec.serviceCIDR`, the convention of kubeadm
    (`10.96.0.10`), and the revision of issue #513 gives the Service of cluster DNS that address. A /28, the smallest
    range that CP-005 allows, has it.
52. **The operator writes the objects for joining once the API server answers, and keeps their fields for joining
    (CP-154).** An object of the workload cluster cannot have an owner reference to an object of the management
    cluster, so the rules of CP-100 to CP-104 do not fit there. An object for joining that someone created first is
    taken over, as kubeadm overwrites it on `kubeadm init phase upload-config`, and fields that others add are kept,
    so that the keys of the bootstrap signer (CP-122) and labels survive. Reconciling a `ControlPlane` object writes
    nothing while the API server does not answer, so a workload cluster that is down never holds up the control plane.
    What other kinds, such as node pools, do then is for their own specifications to say (decision 73).
53. **The status says nothing about the objects for joining.** A node that starts to join before they exist fails
    discovery and is retried by the node pool, and the next pass of the operator writes them. A condition can be added
    later without breaking anyone, if the specification of node pools needs one. CP-155, now CP-191 (decision 73),
    makes the set of objects the
    operator touches checkable from the workload cluster, through `metadata.managedFields`.
54. **Deleting a `ControlPlane` object does not reach into the workload cluster (CP-156),** for the reasons of
    CP-092: a deletion must complete when the API server never answered.

**Reaching kubelets**

55. **The API server prefers the internal address of a node, then the external one, then its host name (CP-142),**
    the order kubeadm sets. The API server runs in the management cluster, which cannot resolve the host names of the
    nodes of a workload cluster, and the default order of kube-apiserver puts the host name first.

**Numbers**

56. **The requirements of M4 are numbered from CP-110 on, in blocks of ten, and no existing requirement changes.**
    The tests of M3 claim CP-005 to CP-007, CP-019, and CP-090 with the meaning they have. So the rules for
    `spec.podCIDR` are CP-110 to CP-113 rather than additions to CP-005 to CP-007, and CP-141 extends the rules of
    CP-018, CP-019, CP-090, CP-091, and CP-100 to CP-104 to the new Secret rather than editing them.

### Decided by the owner for the revision of issue #513

Two of the decisions that the owner adopted for issue #495 on 2026-12-22 shape this revision.

57. **#495 D8: the operator installs kube-proxy, CoreDNS, and the konnectivity agents with the control plane, and the
    user installs the network plugin** (CP-160, CP-161, CP-173). The tests and the conformance run pin one plugin.
    Issue #508 confirmed flannel: with the backend `vxlan` it works unchanged inside virtual machines that are bridged
    to the Pod network of the management cluster, and works out its MTU by itself (1430 under the 1480 of the guest's
    interface). `host-gw` cannot work there, because each guest has a `/32` address and no shared link. So the pinned
    plugin is flannel `v0.29.0` with `vxlan` and `Network` set to `spec.podCIDR`. Whether a kind for a whole cluster
    installs a plugin is M5's.
58. **#495 D10: the tunnel is konnectivity, with the server next to each API server and agents in the workload
    cluster** (CP-170 to CP-175). Issue #508 confirmed it: with the server as a sidecar of each API server Pod and the
    agents on the network of the nodes, the API server reached kubelets, Pods, Services, and a webhook. Without a
    tunnel it reached kubelets only.

### Decided while drafting the revision of issue #513

**What is installed**

59. **Only kube-proxy follows `spec.version`. CoreDNS and konnectivity have versions fixed by the release of the
    operator** (the table of the add-ons in the specification). kube-proxy has an image for every Kubernetes version,
    and kubeadm installs the one of the cluster. kubeadm installs the CoreDNS of its own version, `v1.14.6` for
    `v1.37.4` (`CoreDNSVersion` in `cmd/kubeadm/app/constants`), and konnectivity releases `v0.N` for Kubernetes
    `1.N`; `v0.37.3` is its latest release, the one that #508 ran. The operator is tested with one Kubernetes version
    (decision 43), so a table per version would hold one row. The table lives in the Background of the specification,
    not in a requirement, so that an update of a version is a maintenance change with a change file, not a revision
    of a requirement. It does not become a field: the out of scope of settings holds.
60. **The add-on objects have the names that kubeadm and the konnectivity documentation give them** (CP-160, CP-161,
    CP-173), so that tools and readers who know a kubeadm cluster find them, as decision 50 does for the objects for
    joining. The objects that neither has, for the identity of the konnectivity server and the Leases, get the prefix
    `kubernetesimal:`. kubeadm's Role `kube-proxy`, which lets the joining group read the ConfigMap `kube-proxy`, is
    left out: `kubeadm join` of a worker does not read it.
61. **kube-proxy runs in the mode `iptables`** (CP-160), the default of kube-proxy on Linux and of kubeadm, and what
    #508 ran. The node image has `iptables` and `conntrack`, which the kubelet needs anyway.
62. **CoreDNS gets two replicas and the Corefile of kubeadm** (CP-161): `errors`, `health`, `ready`, `kubernetes` for
    `cluster.local in-addr.arpa ip6.arpa`, `prometheus :9153`, `forward . /etc/resolv.conf`, `cache 30`, `loop`,
    `reload`, and `loadbalance`. The upstream is the resolver of the node, which is the DNS of the management cluster,
    so names outside the workload cluster resolve as they do on the node.
63. **The Service of cluster DNS takes the DNS address**, the tenth address of `spec.serviceCIDR` (CP-161), which
    decision 51 already wrote into `clusterDNS` of `kubelet-config`.

**The tunnel**

64. **The konnectivity server is a sidecar of each API server Pod, which talks to it over a Unix socket in a shared
    `emptyDir`, with gRPC** (CP-171). The egress selection `cluster` of the API server goes to it; `controlplane` and
    `etcd` stay direct. The egress selector of Kubernetes does not separate kubelets from Pods and Services, so the
    kubelets go through the tunnel too, which #508 saw. That is a known limitation, and the condition `TunnelReady`
    makes it visible.
65. **The agents reach the servers on port 8132 of the API server's Service, by the endpoint name, from the network of
    the node** (CP-171, CP-173). On the Pod network an agent would ask CoreDNS of the workload cluster, which answers
    `NXDOMAIN` for the names of the management cluster, since both use `cluster.local` (#508). On the network of the
    node it uses the node's resolver. That also keeps the agents independent of kube-proxy, cluster DNS, and the
    network plugin, so that a broken plugin does not take the tunnel down with it. The agents could use the address of
    the Service instead, which was not tried, and would tie them to the address of one Service.
66. **The servers present the API server's own certificate to agents** (CP-171), which already names the endpoint, and
    agents verify it with the `ca.crt` of their ServiceAccount, the cluster authority. No new authority and no new
    serving certificate is needed.
67. **The servers authenticate agents by their projected token, with an identity of their own** (CP-170, CP-172).
    #508 used the administrator's kubeconfig for the TokenReview; the specification gives the servers a client
    certificate of the cluster authority with the common name `system:konnectivity-server`, which the konnectivity
    documentation uses, bound to `system:auth-delegator`.
68. **The number of servers is counted through Leases, so that a change of `spec.replicas` restarts no API server**
    (CP-174). `--server-count` of the server is a static flag, and an agent stops dialing once it holds as many
    connections as the server says. Setting it to `spec.replicas` would change the Pod template of the API server
    whenever `spec.replicas` changes, which rolls every replica and breaks CP-080. konnectivity `v0.37.3` has the
    alternative: each server keeps a Lease in `kube-system` of the workload cluster (`--enable-lease-controller`), and
    each agent counts them (`--count-server-leases`). That is why the server needs Leases (CP-172) and the agent may
    read them (CP-173). #508 did not try it; see [Risks](#risks).
69. **An agent names the address of its node** (`--agent-identifiers=ipv4=$(HOST_IP)`, CP-173), so that the
    strategy `destHost` of the server sends a connection to a kubelet through the agent of that node, and
    `default` sends the rest through any agent.

**Status**

70. **The operator checks the ranges against the management addresses, and installs no add-on while one is inside a
    range** (CP-163). #508 found that a range that overlaps the management cluster's does not just fail, it deadlocks:
    with the Service range of kind's default, cluster DNS took the address of the management cluster's DNS, the nodes
    lost their resolver, and CoreDNS never started. The operator cannot read the ranges of the management cluster in
    general, but it sees three addresses that are inside them, and those catch exactly that case and the case of a Pod
    range equal to the management cluster's. The objects for joining are still written, so that nodes join and the
    condition explains why nothing else happens. The other options were a precondition only, which leaves the user
    with a cluster that silently does not work, and a rejection in the schema, which cannot see the management
    cluster. **This is a choice between behaviors that the owner may want to overrule.**
71. **Two conditions, `AddonsReady` and `TunnelReady`, rather than one** (CP-180), because they fail for different
    reasons and are fixed by different people: a missing network plugin leaves `AddonsReady` `False`, and a node that
    cannot reach the management cluster leaves `TunnelReady` `False`. They appear once `Available` has been `True`,
    when the operator first writes into the workload cluster, so that a control plane of M3 that never answered does
    not grow conditions it cannot fill. They do not feed `Available`, which stays the answer of `/readyz` (CP-062).
    #508 asked that the reason why agents do not connect be visible without the tunnel: CP-181 puts the waiting reason
    of their containers into the message, read from the API server, which does not need the tunnel.
72. **`NoNodes` is its own reason**, so that a workload cluster without nodes, the normal state before a node pool
    exists, does not look like a failure of kube-proxy or of the tunnel. **`ClusterDNSNotReady` means that no replica
    of `coredns` is ready**, not fewer than two: one ready replica answers every query at the DNS address, so cluster
    DNS works, and the second replica is for availability. CP-162 waits for both replicas only so that its test does
    not race a replica that is still starting.

**Numbers**

73. **The requirements of this revision are numbered from CP-160 on, and CP-155 is struck through rather than
    edited.** CP-155 said that the operator writes nothing but the objects for joining, which the add-ons make false.
    No test claimed it, so CP-191 replaces it, and #517 claims CP-191 for the objects that exist at that time.
    CP-191 is limited to what reconciling a `ControlPlane` object writes, identified by its field manager: node pools
    also write into the workload cluster, and what they write is for the specification of node pools to say. The last
    sentence of CP-154 is limited in the same way: while `Available` is `False`, reconciling a `ControlPlane` object
    writes nothing into the workload cluster, and what other kinds do then is for their specifications to say. It
    meant the control plane all along, and no test claims CP-154 yet. No other requirement changes: CP-170 extends
    the rules of the Secrets to the new Secret as CP-141 does, CP-180 adds conditions without changing the table of
    CP-064, and CP-192 extends CP-156.

### Decided while drafting the revision of issue #504

The revision of the etcd specification for issue #504 revised CP-015 and CP-019 and added CP-024, so that the etcd
client certificate of the API server is replaced before it expires, as decision D6 of #495 adopted. Its decisions,
57 to 74 of the [etcd plan](../etcd/plan.md#decisions), cover these requirements too, in particular decision 69: the
API server picks up the new certificate from its Secret volume without a restart, and CP-024 does not wait for the
`Etcd` object to be ready. Its design is in
[Rotating certificates](../etcd/plan.md#rotating-certificates-etcd-190-to-etcd-198-cp-024) of that plan, and #505
implements it.

### Decided by the owner for issue #637

CP-024 was revised on 2026-12-28 together with ETCD-195, by decision 76 of the [etcd plan](../etcd/plan.md#decisions):
an election of a new leader of the etcd cluster that the replacement did not cause may fail requests to the API
server. The end-to-end client of CP-024 creates a Namespace every three seconds and waits ten seconds for each answer,
so its failed requests must lie within twelve seconds. The test decides it with the same function as for ETCD-195.

### Decided by the owner for issue #627

CP-024 was revised again on 2026-12-29 together with ETCD-195, by the revised decision 76 of the
[etcd plan](../etcd/plan.md#decisions): a request to the API server may fail while a member of the etcd cluster cannot
write to its disk or while the etcd cluster has no leader, and for no other reason. The limit of twelve seconds and the
changed raft term of issue #637 are gone. The test decides each failed request of the client of CP-024 with the same
function and the same journals of etcd as for ETCD-195, for the ten seconds that the client waits for an answer.

### Decided while drafting the revision of issue #723

The revision of the etcd specification for issue #723 added CP-250 and CP-251, so that an etcd client certificate of
the API server that is not replaced is seen on the `ControlPlane` object before it expires. Its decisions, 103 to
114 of the [etcd plan](../etcd/plan.md#decisions), cover these requirements too, in particular decision 110: the
`ControlPlane` object reports the certificate, because the `Etcd` object does not know the control planes that use
it. The design and the tests are in
[Reporting a certificate that is not replaced](../etcd/plan.md#reporting-a-certificate-that-is-not-replaced-etcd-216-to-etcd-223-cp-250-cp-251)
of that plan. The owner decided on 2026-12-30 what is reported and after which time, and approved the names and
that the `ControlPlane` object reports this certificate, as the etcd specification records it.

### Decided while drafting the revision of issue #640

CP-036 was added on 2026-12-28 for issue #640, after the first full conformance run (ADR 0012, issue #533) found that
the test `ServiceAccountIssuerDiscovery should support OIDC discovery of service account issuer` fails: without
`--service-account-jwks-uri`, kube-apiserver builds the `jwks_uri` of the discovery document from its advertised
address, which is the address of its Pod ([The components](#the-components), ADR 0006), and the certificate of
CP-013 does not name it.

74. **The `jwks_uri` is `https://kubernetes.default.svc.cluster.local/openid/v1/jwks`** (CP-036): the issuer of
    decision 25 with the path that kube-apiserver serves the keys at. Issue #509 showed that the conformance test
    passes with it. It names the Service `kubernetes` on port 443, which every Pod of the workload cluster reaches
    (CP-162), which kube-proxy forwards to a replica on port 6443, and which CP-013 names already, so no certificate
    changes. The other candidates were the endpoint `https://<name>-apiserver.<namespace>.svc:6443`, which a Pod of
    the workload cluster cannot resolve because CoreDNS answers for `cluster.local` itself (Known limitations of the
    specification), and the address of the Service `kubernetes`, which is a name of CP-013 too, but changes with
    `spec.serviceCIDR` and is not what other clusters publish.
75. **A client outside the workload cluster is not served by the URL, and that is a known limitation, not a
    requirement.** The issuer of CP-033 has the same name and the same limitation since M3. Making tokens verifiable
    from outside needs an issuer and a `jwks_uri` that are reachable from there, which would change the issuer of
    every existing cluster, invalidate the tokens that were issued, and need a certificate for an external name. The
    specification leaves that out, as it leaves out the external reach of the API server (CP-050).
76. **The flag is one more argument of the API server,** so an update of the operator to a version with it changes
    the Pod template of the Deployment `<name>-apiserver` of every existing control plane once, and the management
    cluster replaces its Pods by the rolling update that every change of the components causes (Known limitations of
    the specification). The Deployment surges by one and keeps every replica until its replacement is ready
    (`maxSurge` 1, `maxUnavailable` 0), so the number of ready replicas never drops below `spec.replicas`, and the
    connections to a replica that stops are closed, which with one replica interrupts its clients for as long as they
    take to connect again. The controller manager and the scheduler do not change. Nothing else changes either: no
    Secret, no certificate, no key, and no token that was issued before.

### Decided by the owner for issue #666

Issue #666 measured why a call of the API server to an admission webhook of the workload cluster is refused for about
a second after its Service was created. kube-proxy runs at most one sync of the rules of its node a second by default
(`iptables.minSyncPeriod`), and CP-160 set no other value, so each node wrote the rules of a new Service at its own
time, up to about 1.35 seconds after its kube-proxy had the Service and its ready endpoint. Until then a connection to
the address of the Service from that node is refused, when the node has the REJECT rule of a Service without
endpoints, or times out, when it has no rule yet. The API server dials an address of a Service through any agent
(CP-175), so each call sees the rules of one node, and a readiness check that got through one node proves nothing of
the other. In 8 smoke runs of the conformance tests with the logs of every dial, 124 of 282 dials of the API server to
the addresses of Services failed, each while the node of its agent had not yet written the rules of the Service, and
none after.

77. **kube-proxy waits at least 100 milliseconds between two syncs** (CP-160, `iptables.minSyncPeriod` is `100ms`),
    and the moment in which a new Service does not work through every node is a known limitation of the
    specification. The owner chose this, option 2 of the three that issue #666 measured, between 2026-12-28 and
    2026-12-29:
    1. **`--enable-aggregator-routing=true` on the API server**, which dials the address of a ready endpoint instead
       of the address of the Service. It removes the cause: in 8 smoke runs none of 1,492 dials to webhooks and the
       aggregated API server failed, and in the small reproduction the first call reached the webhook 133 to 299 ms
       after the Service was created. It was not taken, because a webhook or an APIService whose Service has the type
       `ExternalName` then fails, and CP-175 and its end-to-end test reach them through such Services, which keep
       working.
    2. **A lower `minSyncPeriod`.** With `100ms` set by hand, the time from kube-proxy having the Service and its
       endpoint to the rules had a median of 0.154 s, a 90th percentile of 0.324 s, and a maximum of 1.047 s, when a
       sync took 339 and 604 ms on a node of 1 vCPU during the parallel tests. 24 of 184 dials failed, against 124 of
       282 at the default. It narrows the window and does not close it, and each change of a Service then causes a
       sync, up to ten a second, which costs CPU on the nodes.
    3. **Another choice of agent** for the addresses of Services, such as one agent with the strategy `defaultRoute`,
       which gives one path that a readiness check then proves, but stops every webhook when that node goes away. Not
       measured.

    Running a failed conformance test again, or leaving the webhook tests to the scheduled full run, changes what a
    pull request proves and does not remove the cause in the cluster.
78. **The value is not `0`.** kube-proxy replaces a `minSyncPeriod` of 0 with one second, its default, so `0s` would
    not sync after every change but keep the window as it is. 100 ms is the value that issue #666 measured.
79. **Replaced by decisions 103 and 105, for issue #727.** Until then, a running kube-proxy kept the value it
    started with: an update of the operator wrote the new ConfigMap `kube-proxy` within a minute (CP-190), and the
    kubelet updated the file in the Pods, but kube-proxy watches its configuration file only for writes and renames,
    and the kubelet replaces the files of a ConfigMap volume by swapping a symbolic link, so kube-proxy neither read
    it again nor exited, and the Pod template of the DaemonSet did not change, so the DaemonSet did not roll either.
    Measured on one cluster upgraded from the operator before decision 77: the file had `100ms`, `/configz` of
    kube-proxy on both nodes still said `1s`, and the reproduction of issue #666 still took 1.3 to 2.1 seconds, until
    `kubectl -n kube-system rollout restart daemonset kube-proxy` in the workload cluster, which the operator leaves
    as it is. The owner had decided not to roll kube-proxy then, because no release contained the `ControlPlane` kind,
    and issue #690 kept the question for M6. With CP-193 the operator changes the Pod template with the
    configuration, and nobody has to restart kube-proxy.

### Decided by the owner for issue #666, a second time

With `iptables.minSyncPeriod` at `100ms` (decision 77), the conformance job of pull requests still failed in 2 of its
first 5 runs, both on a pull request that changes no code of the operator. One of them was an `AdmissionWebhook` test
whose call was refused by the address of the new Service, the failure that decision 77 made rarer and did not remove.

80. **The API server connects to a ready endpoint of the Service of a webhook or an aggregated API server**
    (`--enable-aggregator-routing=true`, CP-176), instead of the address of the Service. The owner chose option 1 of
    decision 77 on 2026-12-28, and accepted its cost: a webhook or an APIService whose Service has the type
    `ExternalName` no longer works, which is a known limitation of the specification. The end-to-end test of CP-175
    and CP-176 without nodes reaches its webhook and its aggregated API server, which are Pods of the management
    cluster, through Services of the type `ClusterIP` without a selector, with an EndpointSlice of its own that names
    the address of the Pod, instead of Services of the type `ExternalName`.
81. **The flag covers every path of these calls.** In Kubernetes `v1.37.0`, the flag selects the resolver of the
    Services of the API server (`buildServiceResolver` in `cmd/kube-apiserver/app/server.go`), and the same resolver
    is used by the admission webhooks, by the proxy of the aggregator, and by the check of the availability of an
    APIService, which connects to the discovery of the aggregated API server. The check also requires a ready endpoint
    when the Service has the type `ClusterIP`, with or without the flag. `services/proxy` and `pods/proxy` already
    connected to an endpoint or a Pod, and do not change.
82. **The agents need nothing new.** An agent already connects to the address of a Pod for `pods/proxy` (CP-175),
    from the network of its node, which reaches the Pods of every node through the network plugin. An address of a
    Pod is not the address of a node, unless the Pod runs on the network of its node, so the konnectivity servers send
    it through any agent, as before, and kube-proxy of that node no longer plays a part.
83. **kube-proxy goes back to its default of one second between two syncs** (CP-160 sets no
    `iptables.minSyncPeriod`), which overrules decisions 77 and 78. The owner decided this on 2026-12-28, together
    with decision 80. The only reason for `100ms` was the calls of the API server to the addresses of Services, which
    decision 80 removes. What is left is a Pod of the workload cluster that reaches a new Service, which waits for the
    rules of its own node, as in any cluster with the default of kube-proxy and of kubeadm. The cost of up to ten syncs
    a second on nodes of 1 vCPU was never measured. A cluster that was created with `100ms` gets the default in its
    ConfigMap `kube-proxy` within a minute after the update of the operator (CP-190), and its running kube-proxy keeps
    `100ms` until its Pods are started again, as decision 79 says. No release contains `100ms`, so the change file of
    decision 77 is removed rather than reversed by another.

### Decided by the owner for the revision of issue #675

The owner decided D2 of the breakdown of M5 (issue #656) on 2026-12-28, and
[ADR 0017](../../adr/0017-cilium-as-the-network-plugin-that-the-operator-installs.md) records it. This revision takes
it in as it is.

84. **A required field without a default, with the values `Cilium` and `None`** (CP-200, CP-203, CP-204). With
    `Cilium` the operator installs Cilium; with `None` the user installs a plugin of their own, flannel included.
    `Flannel` as a third value was offered and not taken.
85. **The form of the installation** (CP-203): manifests rendered from the pinned chart of Cilium and kept in the
    operator, written like the other add-on objects (CP-190); VXLAN, addresses from the range of each node
    (`ipam.mode: kubernetes`, CP-114), the kube-proxy of the operator kept, no Envoy, no Hubble, and one replica of
    the Cilium operator. CP-160, the reason `KubeProxyNotReady` of CP-180, and CP-190 stay as they are.
86. **Kubernetes versions are gated by kubernetesimal's own full conformance run,** not by the range that Cilium tests
    (the Background of the specification).
87. **Every end-to-end test moves to `Cilium`, and flannel leaves the repository; `None` is verified in envtest only**
    (issue #676). No test shows that a cluster works with a plugin that the user installs, and the specification
    says so under Out of scope and Known limitations.
88. **A `ControlPlane` groups its network settings under `spec.network`, as a `Cluster` does** (CP-005, CP-006,
    CP-110 to CP-114, CP-200 to CP-202, and every requirement that names the ranges): `spec.network.serviceCIDR`,
    `spec.network.podCIDR`, and `spec.network.plugin`. `spec.serviceCIDR` and `spec.podCIDR` leave the top level of
    `spec`. The owner decided this on 2026-12-29 for the review of the API before the release that closes M5 (issue
    #717); no release contains `ControlPlane`, so no compatibility is kept. The draft had proposed a flat
    `spec.networkPlugin` next to the two ranges, which would have kept every existing manifest of a `ControlPlane`
    valid and left the paths of a `ControlPlane` and a `Cluster` different. With the decision, the rows of the table
    of CLUSTER-021 map each field to the same path, and the specification of clusters says so. The move of the two
    ranges is a pull request of its own, before #676 adds the plugin (see
    [Order of work for issue #676](#order-of-work-for-issue-676)).

### Decided while drafting the revision of issue #675

Each of these is a choice that the owner may overrule. "Not taken" names the options that were not taken and what
they would have cost, the cost that a user notices first.

**The field**

89. **The field cannot be changed** (CP-201), as `spec.version` and the two ranges cannot, as the breakdown
    recommended, and as CLUSTER-111 already says of the field of a `Cluster`, so CLUSTER-110 to CLUSTER-114 need no
    revision. A rule in the schema (`self == oldSelf`) rejects a change also while the operator is
    not running (CP-202). Not taken:
    - **`None` to `Cilium` allowed.** Cilium would remove the configuration of the user's plugin from
      `/etc/cni/net.d` (`cni-exclusive`), but the DaemonSet of that plugin would keep running and writing it back, and
      the operator does not know that plugin, so it cannot remove it. Pods that run keep the addresses of the old
      plugin until they are replaced. The user notices a cluster in which two plugins fight.
    - **`Cilium` to `None` allowed.** The operator would delete the objects of Cilium, but the programs of eBPF, the
      configuration in `/etc/cni/net.d`, the binary in `/opt/cni/bin`, the routes, and the interface of the tunnel stay
      on each node until the node is replaced, and Pods lose their network. The user notices a cluster whose Pods stop
      talking to each other.
    - **Both, with the nodes replaced by the operator.** Correct, but needs an order between control planes and node
      pools that M6 decides for upgrades, and much more than M5 asks for.
    The cost of the choice: a user who wants another plugin creates a new cluster.

**The status**

90. **`AddonsReady` reports Cilium, with the reason `NetworkPluginNotReady`** (CP-180), as the breakdown recommended,
    so that the condition `Ready` of a `Cluster` names a plugin that does not start (D5 of #656; CLUSTER-072 maps any
    reason of `AddonsReady` but `NoNodes` to `AddonsNotReady`, so the specification of clusters needs no revision).
    The row comes after `KubeProxyNotReady` and before `ClusterDNSNotReady`: the agents reach the API server through
    the Service `kubernetes`, which needs kube-proxy on their node, and cluster DNS needs the network of Cilium, so each
    row explains the ones below it. It counts the Cilium operator too, because without it the CustomResourceDefinitions
    of CP-209 are not created and the agents of a new cluster do not start. Not taken:
    - **Only kube-proxy and cluster DNS, as today.** A Cilium that does not start shows as `ClusterDNSNotReady`, whose
      message says that a plugin "may be missing", which is wrong for a plugin that the operator installs. The user
      looks in the wrong place.
    - **A condition of its own, `NetworkPluginReady`.** Clearer for a `ControlPlane` alone, but one more type in the
      API, and a `Cluster` would not report it until its specification is revised (D5 names only `AddonsReady` and
      `TunnelReady`).
    - **The agents only, without the Cilium operator.** No flapping of `AddonsReady` while the one replica of the
      Cilium operator moves to another node, but a Cilium operator that never starts, such as for an image that cannot
      be pulled, would leave the condition `True` while a new node never gets its network.
91. **The message of `ClusterDNSNotReady` says that a plugin may be missing only with `None`** (CP-181). With `Cilium`
    the row `NetworkPluginNotReady` comes first and names the cause, and the hint would be wrong.

**The rendering**

92. **One more value than the form: `tls.secretSync.enabled: false`** (CP-203). The chart defaults it to `true`, for
    the interception of TLS by Envoy, which this form does not run. With it on, the Cilium operator gets `get`,
    `list`, and `watch` on every Secret of the workload cluster, and `create`, `update`, `patch`, and `delete` on the
    Secrets of `cilium-secrets`, through a Role and a RoleBinding of its own. With it off, both go, the rendering has
    16 objects and 43.8 KB instead of 18 and 44.7 KB, and the key `enable-policy-secrets-sync` leaves `cilium-config`.
    Not taken: the rendering exactly as the experiment of ADR 0017 ran it, whose only cost is a Cilium operator that
    may read every Secret. **The experiment did not run with this value** (see
    [Not verified](#not-verified-by-the-revision-of-issue-675)); the end-to-end tests of #676 do. **This changes the
    permissions that the owner reviews, so it is the first decision to look at.**
93. **The Pods of Cilium are replaced when its configuration changes, through the chart's own values
    `rollOutCiliumPods: true` and `operator.rollOutPods: true`** (CP-207). They put the SHA-256 checksum of the
    rendered ConfigMap `cilium-config` into an annotation of both Pod templates, at rendering time, so the checksum is
    part of the reviewed manifests, and the operator computes nothing. A field that a user changes in `cilium-config`
    is put back (CP-190), and the annotation does not change for it. Not taken:
    - **The operator restarts the Pods itself,** such as with a time stamp in the Pod template, as `kubectl rollout
      restart` does: it needs to remember what it wrote, and a restart of the operator could restart Cilium.
    - **A checksum that the operator computes from what it writes:** the same effect, more code, and a checksum that
      the reviewer does not see in the manifests.
    - **Nothing, as for kube-proxy** (decision 79, and #690 for M6): a release that changes the configuration of
      Cilium would have no effect until the user restarts the agents, which #676 found in the experiment. The user
      notices a setting that does nothing. kube-proxy stays as decision 79 says; this revision does not change it.
94. **`upgradeCompatibility: "1.20"` in the values,** the minor version of the first Cilium that a release of the
    operator installs, never moved afterwards. The upgrade guide of Cilium asks for the version that was first
    installed, so that a later chart keeps the defaults of that version. Today it renders the same bytes as without
    it. Not taken: leaving it out, which is the same today, and lets the defaults of a later chart change behind the
    values that the plan sets.
95. **The values together** are the eight lines of the form and the four of decisions 92 to 94:

    ```yaml
    routingMode: tunnel
    tunnelProtocol: vxlan
    ipam: {mode: kubernetes}
    kubeProxyReplacement: false
    envoy: {enabled: false}
    l7Proxy: false
    hubble: {enabled: false}
    operator: {replicas: 1, rollOutPods: true}
    tls: {secretSync: {enabled: false}}
    rollOutCiliumPods: true
    upgradeCompatibility: "1.20"
    ```

    Rendered with `helm template cilium <chart> --namespace kube-system --kube-version 1.37.0`, from
    `cilium-1.20.6.tgz` with the SHA-256 checksum of the Background, they gave the same bytes in each of two runs on
    2026-12-29: the 16 objects of CP-203, 44,124 bytes, with the images by digest. No value depends on the cluster.
96. **The rendered manifests are a file in the repository, made by a make target, and embedded into the operator**
    (see [The objects of Cilium](#the-objects-of-cilium-cp-203-cp-207)). A change of version or of a value is a pull
    request whose diff is the diff of the manifests. A test checks that the file parses into the objects of CP-203.
    The workflow `cilium-manifests` checks that the file is what the target renders: on a pull request that changes
    the rendering, `hack/cilium/`, the list of retired add-on objects, the `Makefile`, `go.mod`, `go.sum`, or the
    workflow itself, it puts back the rendering of the base branch, runs the target, and fails when the rendering or
    the list differs from the pull request, so that it also finds a retired object of Cilium that the pull request did
    not list. It fails too when the pull request removes a line of the list. It does not find a line that the list
    does not need, nor a missing line for an add-on object built in Go, which is added by hand. It is not a required
    check, because a filter on paths would leave it pending on every other pull request. The owner decided it on
    2026-12-29, after #676 proposed it. Not taken:
    - **The Helm SDK in the operator** (option B of ADR 0017): rejected by that record.
    - **Rendering at build time** (`go generate` in the image build): the reviewed manifests would not be in the
      repository.

**What the installer has to handle**

97. **"At most one minor version of Cilium per release" is a rule of the Background, not a requirement.** It is what
    releases of the operator do, not what a running operator does, so no test can claim it. The release that moves
    Cilium says so in its change file, as for every version of the table (decision 59). The user who skips a release
    is told under Known limitations. Not taken: a requirement that the operator refuses to write a Cilium two minors
    ahead of the one in the workload cluster, which needs the operator to read the version of a running Cilium, and
    leaves a cluster without the add-ons of the new release until the user does what M6 has not specified yet.
    Decision 161 adds what the experiment of issue #728 found for the release that moves the minor version.
98. **Objects that a new release no longer writes are deleted from a list that the make target keeps** (CP-208). When
    the target renders a new version, it compares the new rendering with the file it replaces and adds each object that
    is gone, by kind, namespace, and name, to a list of retired add-on objects in the repository, which only grows. The
    operator deletes each object of that list that exists and has an entry of its field manager, with the add-on
    objects that are written for that plugin. The same list holds the retired objects of kube-proxy, CoreDNS, and the
    agents, should a release drop one. The list grows by at most a few names a minor version, and a user who skips
    releases still gets the deletions. Not taken:
    - **A label on every add-on object, and a deletion of every object of that label that is not written,** as
      `kubectl apply --prune` does: needs a list of kinds anyway, and deletes an object that a user labeled by copying.
    - **A record in the workload cluster of what was written,** such as a ConfigMap: state that a user can delete, and
      that is lost with it.
    - **Every object with an entry of the field manager that is not written:** lists every kind of the workload
      cluster on every pass.
    The entry of the field manager is the guard: an object that the operator never wrote is left, also when its name
    is on the list (CP-208), as is a retired object that a user took over by removing that entry.
99. **The objects that Cilium creates are Cilium's** (CP-191, CP-209), as the Leases of the konnectivity servers are,
    and so are the writes of Cilium into other objects: the Cilium operator patches the annotations of `cilium-config`,
    the taints and the conditions of nodes, and deletes Pods that run without its network. The operator writes and
    deletes none of them, also not on a change of the version of Cilium, which may need its CustomResourceDefinitions
    in a newer version: Cilium updates them itself (`update` on them, in the table of permissions).
100. **NetworkPolicies are enforced, and the specification says so** (CP-206). The experiment of ADR 0017 showed it,
     and it is what a user gains with Cilium over flannel. A requirement makes the documentation true and keeps a
     later change of the form from losing it silently. Its end-to-end test costs a few seconds in `TestNodePool`. Not
     taken: leaving it to what Cilium does, which the documentation then could not promise.
101. **The numbers.** The new requirements are CP-200 to CP-209, a block of their own after CP-192. CP-180, CP-181, and
     CP-191 are revised in place rather than struck through: each keeps what it said and adds the case of Cilium, so
     their tests are extended, not replaced. The requirements that name the ranges (CP-005, CP-006, CP-013, CP-035,
     CP-110 to CP-114, CP-151, CP-152, CP-160, CP-163, and the DNS address of the Terms) change only the path of the
     field, by decision 88, and keep their numbers and their tests. No other requirement changes. CP-162 keeps its
     words: with `Cilium` its precondition is met by CP-205.
102. **No experiment was run for this revision.** The facts it relies on were checked against the documentation and
     the chart of Cilium `1.20.6`, and against the experiment of ADR 0017. The ones that only a running cluster can
     show are under [Not verified](#not-verified-by-the-revision-of-issue-675), and the end-to-end tests of #676 show
     them.

### Decided by the owner for the revision of issue #727

103. **An upgrade of the operator may replace the add-ons (kube-proxy, CoreDNS, Cilium, the tunnel) one node at a
     time, also when only their configuration changed** (CP-193 to CP-196). The owner decided this on 2026-12-29 as D3
     of the breakdown of M6 (issue #716), which is option 1 of issue #690, and
     [ADR 0019](../../adr/0019-in-place-upgrades-of-the-operator.md) records it with the options that were not taken.
     It replaces decision 79. The specification of upgrades says what an upgrade as a whole may do to the add-ons
     (UPG-031 to UPG-034); this revision says how the operator gets there, for an upgrade and for every other change
     of what it writes.
104. **The rotation of the certificate authorities of a control plane is not part of M6** (D7 of issue #716, decided
     by the owner on 2026-12-29; issue #724, which has no milestone on purpose). The scope of the specification and
     decisions 7, 22, and 29 said M6, and say so no more. Nothing else of them changes: the authorities are valid for
     ten years, and a deleted Secret is created again with new keys.

### Decided while drafting the revision of issue #727

Each of these is a choice that the owner may overrule.

105. **The Pod template says which configuration it belongs to** (CP-193). For kube-proxy, CoreDNS, and the agents of
     the tunnel, the operator puts a checksum of the data that it writes into the ConfigMap into an annotation of the
     Pod template, as the chart of Cilium does for `cilium-config` (decision 93). The checksum is computed from what
     the operator writes, not from what the workload cluster holds, so the operator remembers nothing: the same data
     give the same Pod template, after a restart and in every release. The ConfigMap is written before the DaemonSet
     or the Deployment that reads it, and when that write fails, the DaemonSet or the Deployment is not written in
     that pass, so that no Pod of the new Pod template starts with the old data. Not taken:
     - **The operator deletes the Pods itself, one node at a time.** It would need an order, a memory of where it
       stopped, and the right to delete Pods of the workload cluster, which CP-191 does not give it. A DaemonSet and
       a Deployment already do this.
     - **A new ConfigMap for each configuration, with the checksum in its name.** Every change would leave a retired
       ConfigMap to delete (CP-208), and the names that kubeadm gives them, which decision 60 keeps, would go.
     - **A time stamp in the Pod template,** as `kubectl rollout restart` writes it: a restart of the operator could
       restart every add-on.
106. **CoreDNS is replaced too,** although its `reload` plugin reads a changed Corefile by itself. D3 names CoreDNS,
     one rule for every add-on is simpler to state and to test, and `reload` does not apply every change, such as a
     change of the addresses that CoreDNS listens on. A changed Corefile is therefore read twice: by the Pods that
     run, within about a minute, and by the Pods that replace them.
107. **"Whatever causes the change" means: the rule is on the data that the operator writes** (CP-193). Today only a
     release of the operator changes those data, because everything of a `ControlPlane` object that they are made
     from (the name, the endpoint, `spec.version`, and the two ranges) cannot be changed. The change of the Kubernetes
     version (issue #739) will be the first change of a user that changes them, and CP-193 and CP-194 then hold for it
     without a revision. A change that someone makes to the ConfigMap in the workload cluster is not such a cause: the
     operator puts the data back and replaces no Pod, as decision 93 and CP-207 already say of Cilium. The cost is a
     known limitation: a Pod that started in the minute in between keeps the changed data. Not taken: replacing the
     Pods whenever the operator puts data back. The operator would have to know which data the running Pods started
     with, and anyone who may edit a ConfigMap of `kube-system` could restart an add-on on every node.
108. **One node at a time is `maxUnavailable: 1` and `maxSurge: 0` of each DaemonSet, written by the operator**
     (CP-195, CP-196). The DaemonSets `kube-proxy` and `konnectivity-agent` have these values today as the defaults of
     Kubernetes. The operator writes them from now on, so that they are fields of the add-ons and a change by someone
     else is put back. No surge, because the Pods run on the network of the node and two of them cannot hold the same
     ports. **For Cilium this changes the rendering of decision 95:** the chart replaces the agents two nodes at a
     time by default (`updateStrategy.rollingUpdate.maxUnavailable: 2` in the `values.yaml` of `cilium-1.20.6.tgz`),
     which issue #675 took as it was and named as a known limitation. D3 and UPG-032, which the owner approved after
     that revision, say one node at a time for every add-on that runs on every node, Cilium included, so the values
     get one more line:

     ```yaml
     updateStrategy: {rollingUpdate: {maxUnavailable: 1}}
     ```

     Only the field `spec.updateStrategy.rollingUpdate.maxUnavailable` of the DaemonSet `cilium` should differ in the
     rendering; the list of the objects, the permissions, the images, and the checksum of `cilium-config` stay. **This
     revision did not render it** (see
     [Not verified](#not-verified-by-the-revision-of-issue-727)). The Deployment `coredns` already keeps one of its
     two Pods (`maxUnavailable: 1`). The Cilium operator has one replica and is replaced with an interruption, which
     is the known limitation that it had. The cost of the choice: one node that is not ready stops the replacement on
     all the others, which is a known limitation now. Not taken: two nodes at a time for Cilium only, which is
     faster, survives one broken node, and contradicts UPG-032.

     Corrected on 2026-12-29 for issue #690: with that line alone, the rendering has no `maxSurge`, so the operator
     does not write it, and a `maxSurge` that someone else sets on the DaemonSet `cilium` stays, which CP-195 does not
     allow ("the operator writes what this takes as fields of the add-ons"). The line is therefore
     `updateStrategy: {rollingUpdate: {maxUnavailable: 1, maxSurge: 0}}`. Issue #676 rendered `maxUnavailable: 1`, and
     the rendering of issue #690 differs from that one only in `maxSurge: 0` of the DaemonSet `cilium`, which the
     owner confirms in the review of its pull request.
109. **The time is 15 minutes for up to ten nodes** (CP-194), the numbers of UPG-033, counted from the write of the
     operator. UPG-033 counts from the beginning of an upgrade, so for exactly ten nodes it is the stricter of the
     two, by the time that the new operator takes to start; the tests have two nodes. The draft of this revision said
     ten minutes, a minute for each node, without a measurement. The owner made it 15 for issue #728, after the
     Cilium agents were measured (decision 158). A minute for each node is still generous for kube-proxy and the
     agents of the tunnel, whose images are already on the node when only the configuration changes; they were not
     measured. The bound holds for a workload cluster whose nodes and add-ons were ready when the operator wrote,
     because otherwise CP-196 stops the replacement.
110. **The annotation of a restart is kept without code** (CP-197). The operator writes the add-on objects with
     server-side apply and owns only the fields that it writes; `kubectl.kubernetes.io/restartedAt` belongs to the
     field manager of `kubectl`, and the checksum of decision 105 is another key. Issue #690 measured that the
     operator leaves it. The requirement keeps a later change, such as an apply that replaces the whole map of
     annotations, from losing it.
111. **The first release with CP-193 replaces kube-proxy, CoreDNS, and the agents of the tunnel once in every cluster
     that exists,** also where no configuration changes, because their Pod templates get the annotation. UPG-031
     allows it (the release writes another Pod template), the record of UPG-050 names it, and it ends the mixed state
     that #690 and #718 measured, in which the nodes of one cluster run two configurations. Not taken: writing the
     annotation only once the data differ from those of the release before, which needs the operator to know what
     that release wrote.
112. **What UPG-034 needs in this specification is CP-208, with two additions.** UPG-034 requires that an object of
     the control plane in the workload cluster that a new release no longer writes is deleted, and that a Secret and
     a PersistentVolumeClaim never are. CP-208 already deletes retired add-on objects, within a minute after the
     release starts and only where the operator's field manager has an entry, which is every object that the release
     before wrote. The additions:
     - **CP-208 never deletes a Secret or a PersistentVolumeClaim.** The operator writes neither into a workload
       cluster today, and the rendering of Cilium has none (decision 92 removed the only ones). A later version that
       adds one and drops it again leaves it behind, and the record of UPG-050 names it.
     - **An object for joining can be retired too** (the Terms). Without that, a release that stops writing an object
       of CP-150 to CP-153, such as a ClusterRoleBinding, could not delete it under CP-191, and UPG-034 would ask for
       it. The list of decision 98 holds such an object like any other.

     Nothing is added for the management cluster. The objects with expected names are deleted with the `ControlPlane`
     object (CP-090), and what runs the components is not an interface of this specification (its Out of scope). A
     release that stops writing one of them is held by UPG-034 itself, with the test of the stored objects of issue
     #729, and needs no requirement here.
113. **The numbers.** The new requirements are CP-193 to CP-197, next to CP-190 as issue #727 asks, in a section of
     their own. CP-207 keeps its words, so the tests of issue #676 for it stay as they are, and CP-193 says the same
     of the other add-ons. CP-208 and the term of a retired add-on object are revised in place: each keeps what it
     said and adds a case, so their tests are extended, not replaced.
114. **No experiment was run for this revision,** and no manifest was rendered: other work used the host for
     end-to-end tests. What the revision relies on is what a DaemonSet and a Deployment of Kubernetes do with a new
     Pod template, the measurement of issue #690, and the `values.yaml` of the pinned chart, whose checksum was
     checked.

### Decided by the owner for the revision of issue #794

115. **All resources are encrypted (`*.*`), in M6 and before backups, and the writer of a backup does not encrypt
     it.** The owner decided this on 2026-12-29 (decision 4 of
     [ADR 0020](../../adr/0020-backups-of-etcd-and-restoring-a-cluster.md), issue #794). Not taken: Secrets only,
     which leaves ConfigMaps, the specifications of Pods, and custom resources plain in etcd and in a backup. The
     experiment of issue #778 found no cost of all resources over Secrets only in a request; what it changes is the
     size of the rewrite.

The next three were asked of the owner with the first draft, and **answered on 2026-12-30.** The answers are
decisions 141 to 144.

116. **The provider and the place of the keys: `secretbox`, with keys that the operator creates and keeps in a
     Secret of the management cluster.** It is the only provider with a key in the configuration that the
     documentation of Kubernetes neither discourages (`aescbc`) nor ties to a number of writes (`aesgcm`:
     200,000, which the two Leases of the leader elections alone reach in days). The owner did not accept the
     first draft, in which the Secret was the only place of the keys, because a management cluster that runs on
     itself could not be restored. Decision 141 is the answer.
117. **Clusters that exist: every cluster is encrypted, also one that exists, after the upgrade of the operator,
     with no field that turns it off** (CP-215). The specification of backups builds on "no release has backups
     without encryption", and one state is specified and tested. The price is that the first release with it
     replaces the Pods of every API server once and writes every object of every workload cluster once, without
     being asked. Not taken: a field such as `spec.encryption.enabled`, with plain backups where it is off and the
     steps in reverse, which nothing has tried; and new clusters only, which leaves the clusters of the first
     supported release plain for good.
118. **The rotation:** the first draft recommended a rotation only on request. The owner chose a rotation on a
     schedule: decisions 143 and 144.

### Decided by the coordinator of the work for the revision of issue #794

These were decided on 2026-12-29 by the coordinator of the work, after the experiment, and are recorded as such.
The owner reviews them with the specification and can overrule them.

119. **The automatic reload is on.** The operator changes the Secret one step at a time and goes on only when every
     replica reports the hash of the file that the operator wrote, and a key is never used for writing before every
     replica can read with it (CP-213, CP-214). Not taken: a rollout for every step, which stalls by itself on a
     wrong key but needs three rollouts to turn the encryption on and three for every rotation, against UPG-020.
120. **After the rewrite and the check, `identity` is taken out,** so that plain data is refused (CP-224). Not
     taken: `identity` as the last provider for good, which would serve a value that someone wrote past the API
     server. The coordinator added that a restore of a plain snapshot cannot happen before, because no release has
     backups without encryption. **That does not hold by itself:** see decision 131, which makes it hold.
121. **Events are encrypted like everything else** (CP-212, CP-221). Not taken: an `identity` entry for Events,
     because their migration did not end in the experiment. The operator rewrites them as it rewrites every other
     resource (decision 125).
122. ~~**A read key is kept for as long as a backup that is kept names it** (CP-233, BKP-033).~~ Replaced by
     decision 146 on 2026-12-30. A scan of a snapshot also finds old revisions and free pages, so the list of a
     backup may name more keys than a restore of it needs. That was safe while a key was rotated only on request.
     With a rotation every 90 days and no defragmentation, every backup would go on naming every earlier key, and
     no key would ever be dropped.
123. **A restore compares the names of the keys of the backup with those of the Secret before it replaces data,**
     because readiness does not show a missing key. It is the reason `EncryptionKeyMissing` of BKP-051, written
     in the same pull request as this revision.
124. **The operator does not defragment.** The known limitations say what stays plain in the database file, and
     until when a snapshot can hold it: until etcd has used the freed pages again, for which there is no limit, or
     until the user defragments the member that the snapshot is taken from.

### Decided while drafting the revision of issue #794

Each of these is a choice that the owner may overrule.

125. **The operator rewrites the data itself, and does not use `StorageVersionMigration`** (CP-221, CP-222). The
     experiment recommended migrations for everything but Events. Against that:
     - **The pace.** A migration writes as fast as the controller manager can. It was a migration of 456 MB that
       was followed by two minutes of failed requests, and nothing can slow one down. The promise that no request
       fails (UPG-022, CP-225) needs a bound, and only a writer that the operator controls has one.
     - **Events.** Their two migrations did not end in 70 minutes, so the operator would rewrite Events itself in
       any case. One way for all resources is one thing to specify and to test.
     - **The Kubernetes version.** `storagemigration.k8s.io/v1` was served by `v1.37.0`. `spec.version` can be any
       version, and the operator would depend on the group and on the controller manager for a step that it must
       not skip.
     - **Objects in the workload cluster.** About 64 objects that a user sees, can delete, and that would join the
       objects of CP-191.
     - **A migration that succeeded is no evidence** (seen), so the check is needed either way.

     How: for every resource that discovery lists with the verbs `list` and `patch`, the operator lists the names
     (as `PartialObjectMetadata`, in pages of 500) and sends each object a JSON merge patch with the body `{}`. The
     API server compares the object with what is stored and writes it again only when the stored value was not
     written with the first provider, which is what `kubectl replace` relied on in the experiment and what a
     migration relies on. A patch that changes nothing cannot overwrite a change that someone else made in between,
     as a `replace` of an object that was read earlier can. ~~That an empty patch stores a stale value again was
     **not tried**; the first step of the implementation tries it and stops if it does not hold.~~

     **Corrected on 2026-12-30, after the experiment of issue #820** (decisions 164 and 165). It was tried, and it
     holds: an empty patch stored every stale value again, plain or of an old key, for every resource of the
     cluster, and no current one. What does not hold is "every resource that discovery lists": discovery lists
     Events twice, as `events` of `v1` and of `events.k8s.io/v1`, and both are the same objects. So the resources
     are chosen like this: those that discovery lists with the verbs `list` and `patch`, without the subresources,
     and without `events` of `events.k8s.io`. Events are rewritten through `v1` only.
126. ~~**A rotation is asked for with a number, `spec.encryption.keyGeneration`,** that can only grow.~~ Replaced by
     decision 148 on 2026-12-30: with a rotation on a schedule, a number that the operator passes by itself is no
     longer a desired state that a manifest can hold. Still not taken: an annotation, which is an action written
     as a mark that the operator would have to remove, with no validation and no place in the `Cluster` kind; and
     a kind of its own, as a restore has, because a rotation needs no history of objects and has nothing to fail
     with for good.
127. **The name of a key ends in 16 hexadecimal digits of the SHA-256 of the key** (CP-211). What stands before
     them was a generation in the first draft and is the creation time since decision 150. The experiment asks that a name is never used twice, and found that a key under the name of
     another one fails with a message that names neither. With the fingerprint in the name, a name is never used
     for two keys, and the comparisons of names that the operator and a restore make (CP-233, CP-236, BKP-051) are
     comparisons of keys. The operator can also tell that a Secret which a user brings back holds the keys that it
     claims (CP-238). The marker in etcd and the list of a backup then hold 64 bits of a hash of a random key of
     256 bits, from which the key cannot be found.
128. **A lost Secret is never replaced by a new key, and a copy of the user's is taken over** (CP-235 to CP-238).
     For the other Secrets, a deleted one is created again with new keys (decision 29). Here that would be the
     worst outcome: the replicas that still run would load a configuration with a key that reads nothing, and
     write with it. So the operator creates a key only for an etcd cluster in which it finds no encrypted value,
     and otherwise waits and reports. What a user does: keep a copy of the Secret outside the management cluster,
     and after a loss create it again from the copy, without owner references. The Secret is named after the
     `Etcd` object and owned by it (decision 140), and the same rules hold for it. Taking over an object that the
     operator did not create is against CP-100 and CP-101, so it is narrow: only while keys are needed, only a
     Secret without any owner, and only when it holds every needed key under the name of its fingerprint. For an etcd
     cluster without an encrypted value no key is needed, and no Secret is taken over, so nobody can plant a key
     that they know for a new cluster. Without a copy the data is lost, and the specification says so plainly.
129. ~~**The keys are deleted with the `ControlPlane` object.**~~ Replaced by decision 140: the coordinator of the
     work decided that the keys live as long as the data.
130. **The check is a read of etcd by the operator, at a bounded pace** (CP-220). It uses the etcd client that the
     operator has and the certificate of CP-015, which it creates and which already may read everything. It reads
     in pages, by key, from `/registry/` on, without holding a revision: once every replica writes with the write
     key, a value can only change from stale to current, so a value that the check passed cannot become stale
     behind it. The number of keys of a page follows the size of the values of the page before, so that a page
     stays near 4 MiB, the first page asks for 10 keys, and the client refuses an answer above 32 MiB, after which
     the page is asked for again with half the keys. A value of etcd is at most 1.5 MiB by default. The pace of
     4 MiB a second is a fraction of what the experiment read unpaced (480 MB in 15.6 s at best), and reads
     27 MB in 7 s, 480 MB in 2 minutes, and the 2 GiB of the default quota in 9 minutes. Not taken: a Job, as a
     backup uses, which needs an image and a permission for a read that fits into pages; and the metrics of the
     API server, which count what a replica reads and writes, not what lies in etcd unread.
131. **No backup is taken before the data is encrypted** (BKP-094). The coordinator's sentence under decision 120
     assumes that every backup holds only encrypted values. A release with backups also upgrades clusters whose
     data is plain, and rewrites them in the background for minutes to an hour. A backup that is taken in that
     time holds plain values, BKP-033 cannot show it, and a restore of it after `identity` is gone gives lists that
     fail (seen in the experiment). So the operator creates no Job for a backup while a control plane has the etcd
     cluster and its condition `DataEncrypted` is not `True`. Every complete backup of a cluster with a control
     plane then needs keys only, and no way back to `identity` has to exist. Not taken: a mark in the backup that
     says "may hold plain values" and a restore that puts `identity` back, which is a second path through the
     steps for a window of an hour in the life of a cluster.
132. **The pace of the rewrite is one update at a time, at most 20 stored objects and 128 KiB a second**
     (CP-222). The experiment gives two points: 41 to 88 objects of 1 KiB a second failed no request, with etcd at
     60 % of its one CPU; 6 objects of 100 kB a second (0.63 MB a second) were followed by a compaction of 81 s and
     failed requests. The bound is half of the first and a fifth of the second. What it buys for a large database
     is that the revisions which a compaction of the API server has to remove, every five minutes, stay below
     about 38 MiB, where the experiment had written about 260 MB when the compaction of 81 s began, and that the
     database grows by little more than that instead of doubling. The size of an object is taken from the answer to its patch, so the operator learns
     it only after the write and waits afterwards. An update that stored nothing (the same `resourceVersion` in
     the answer) costs nothing of the bound, so a rewrite that starts again passes quickly over what is done. The
     numbers are fixed, not settings, and **were not tried**.

     **Made exact on 2026-12-30, after the experiment of issue #820:** "the same `resourceVersion`" is compared
     with the one that the list gave for the object, which is all that the operator has. An object that someone
     else wrote between the list and the update comes back with another `resourceVersion` although the update
     stored nothing (seen once, with a Lease that its holder had renewed). It is then counted as stored and
     costs a wait. The other way round cannot happen: an update that stored the object always changes its
     `resourceVersion`. So CP-222 holds as it is written, and a rewrite over objects that change all the time is a
     little slower than the bound.
133. **The replicas are found through the EndpointSlices of the Service `<name>-apiserver`** (CP-214), which list
     every Pod that has an address, also one that is not ready and one that is stopping, with the name of the Pod.
     The operator has the permission, and gets none on Pods. It compares their number with `status.replicas` of
     the Deployment, so that a Pod without an address yet holds a step back too. A Pod that is stopping counts: it
     can still write for more than a minute (UPG-023), and one that never loaded the write key would write a stale
     value after a check. The operator asks each Pod for `/metrics` at its address, with the administrator's
     certificate, verifying the certificate of CP-013 under the endpoint name, and reads the one metric from the
     stream.

     **Corrected on 2026-12-30, after the experiment of issue #820.** The decision stands: the EndpointSlice listed
     each of six stopping Pods, with its name, until 2 to 16 ms after its containers were reported as terminated.
     What changes is the comparison. `status.replicas` of a Deployment counts the Pods that are not terminating,
     so the operator compares it with the number of endpoints whose condition `terminating` is not true, and not
     with the number of all endpoints: with all of them, a stopping Pod would hide a new Pod that has no address
     yet. The endpoints that are terminating are asked as well, and each holds a step back like every other
     replica. `status.terminatingReplicas` is not used: it is a beta field. Seen with it: a stopping Pod refuses
     new connections ten seconds after its deletion (`--shutdown-delay-duration`) and runs for a minute more, so
     it cannot be asked for that minute and holds the next change back until it is gone, as CP-214 says. A new Pod
     was in no slice for 0.8 to 2.0 s, until it had an address, and `status.replicas` counted it from its creation.
134. **One condition, `DataEncrypted`, and nothing waits for it** (CP-240, CP-245). It is `True` when no replica
     serves plain data, also during a rotation, whose steps are reasons of `True`: the data is encrypted then,
     with an older key. `Available` of a `ControlPlane` and `Ready` of a `Cluster` do not depend on it, because an
     upgrade has to settle within ten minutes (UPG-026) and the rewrite of a larger cluster takes longer. The
     `Cluster` kind copies the condition (CLUSTER-141). Not taken: a row in the table of `Ready` of a `Cluster`,
     which would make every cluster not ready after the upgrade of the operator.
135. **A new control plane starts in the form `WriteKey`, and one that exists in the form `ReadKey`** (CP-213,
     CP-215, CP-216). A new control plane has no replica that could lack the key, so the first step of the order is
     not needed. It still starts with `identity` and is checked like every other, because its etcd cluster may
     hold plain values from before: a user can create a `ControlPlane` object for an `Etcd` object that has data.
     For an empty etcd cluster that costs one read of little and one reload, about a minute.
136. **The step is in the Secret, not in the status.** The form of the configuration says which step a control
     plane is in, and it is what the replicas load, so the two cannot disagree. The status holds what was observed
     (CP-242). When the status is lost, the operator checks again, which costs a read and is always safe. What is
     remembered nowhere is the progress of a rewrite, and it does not have to be (CP-221).
137. **An `Etcd` object without a control plane gets nothing** (CP-246). Nobody encrypts its data, the operator
     does not read it, and it has no condition for it. ADR 0020 already says that its backups are plain.
138. **An object that cannot be rewritten is reported and tried again, and nothing is deleted for it** (CP-223,
     CP-226). The step that takes a way of reading away waits for as long as it takes. Not taken: taking
     `identity` out when only a few values are left, which would make those objects fail every list of their
     resource.

### Asked and decided after the first draft of the revision of issue #794

139. **A backup while a value cannot be encrypted: none is taken.** Asked of the owner on 2026-12-29 and answered
     on 2026-12-30. While the update of an object keeps being rejected, `DataEncrypted` stays `False` with
     `PlainDataLeft` for as long as the cause lasts, and by decision 131 no backup is taken (BKP-094). The backup
     waits with `DataNotEncrypted`, and the condition `BackedUp` of the `Etcd` object is `False` with the same
     reason and names the control plane and its reason (BKP-046), so a user who looks for the missing backup finds
     the object that is in the way. The cost: one object of the workload cluster can keep a cluster without new
     backups, until its user acts. Not taken: a backup that is marked as one that holds plain data, and whose
     restore puts `identity` back. Plain data would reach the storage, and the steps of CP-213 would get a way back
     from `Encrypted` to `WriteKey` that nothing has tried.
140. **The keys live as long as the data, not as long as the `ControlPlane` object** (CP-210, CP-239). Decided by the
     coordinator of the work on 2026-12-29, against decision 129 of the first draft. The data of a deleted
     `ControlPlane` object stays in the etcd cluster (CP-092), and creating a `ControlPlane` object for the same
     `Etcd` object brings it back today. With keys that went with the `ControlPlane` object, that deletion would
     lose the data and every stored backup for good. So the Secret is `encryption-config-<etcd>`, with the owner
     reference of the `Etcd` object; the controller of the `ControlPlane` writes it; it stays when the
     `ControlPlane` object is deleted; and it goes with the `Etcd` object, whose data goes then too. What follows:
     - **CP-023.** Only the control plane that has the etcd cluster touches the Secret. A `ControlPlane` object
       that waits with `EtcdInUse` reads nothing of it, and when it comes to have the etcd cluster it goes on from
       the form that the Secret holds, whatever step the earlier control plane had reached. Every form can be
       started from: a control plane without replicas has none that could lack a key.
     - **CP-100 to CP-103.** "Owned by the operator" means, for this one Secret, the controller owner reference of
       the `Etcd` object, by name and UID. A Secret of that name without it is in the way as every other object
       with an expected name is, with the condition `NameConflict`, unless CP-238 takes it over.
     - **CP-235 to CP-238.** A new `ControlPlane` object has an empty status, so what it needs comes from a check
       before its first replica starts. A Secret that an earlier control plane left is then validated against what
       is in etcd like every other: a key that is missing is `KeysMissing`, and no replica starts. The check costs
       a read of the etcd cluster, which is little for a new one. A Secret that a user brings back gets the owner
       reference of the `Etcd` object.
     - **Deleting a `Cluster` object.** The children are deleted at once (CLUSTER-091). The Secret is not deleted
       with the `ControlPlane` object and goes by its owner reference once the `Etcd` object is gone, so it can
       outlive the `Cluster` object by the moment that the garbage collection of the management cluster takes.
       Nothing is left behind.
     - **Another name of the `ControlPlane` object.** The name of the Secret has only the name of the `Etcd`
       object, so the new control plane finds it. Everything else of a control plane is named after the
       `ControlPlane` object and is new: the authorities, the service account key, the kubeconfigs, and the
       endpoint. The known limitations now say what that means for tokens and nodes; before, they said only "new
       authorities and keys that nothing in those objects matches".
     - **The `Etcd` object is deleted alone.** The Secret goes with it while replicas may still run. That was
       already a cluster without its data. An `Etcd` object of the same name that is created afterwards holds
       values that the replicas write with the key that they loaded, so the control plane reports `KeysMissing`
       until it is deleted and created again.
     - **The etcd layer.** Its controller neither reads nor writes the Secret. The owner reference needs the
       permission on `etcds/finalizers`, which the operator has. The etcd specification gets a sentence under
       ETCD-070 (listed below, not written here).
     - **After the `Etcd` object is gone,** the snapshots that stay in the storage (BKP-045) can be read by nobody.
       A restore into another object is not part of M6 (ADR 0020), and it will need the keys from the user, as it
       needs the authorities.

### Decided on 2026-12-30 for the revision of issue #794

**By the owner:**

141. **The keys are in the Secret of the management cluster, and a copy of them, wrapped with a public recovery
     key of the user, is stored with every backup** (CP-210, BKP-095 to BKP-097). A cluster works without anything
     outside it, and a user who has lost the management cluster still has the keys, as far as they have a private
     recovery key and the storage. Not taken:
     - **`kms` v2 with an external key service.** The key never leaves the service. It needs a plugin next to
       every replica and a service that nothing here provides, and a management cluster that runs on itself then
       needs that service before its own API server can start. It can be added later, as another provider.
     - **Keys outside only, in a Secret that the user supplies.** Every user would have to make, keep, and rotate
       keys by hand before a cluster can be created, and the operator could not rotate on a schedule.
142. **A public recovery key is required for backups** (BKP-095). In the owner's words, a backup that cannot be
     restored after the loss of the management cluster must not be made. The backup settings need at least one
     recovery key and may have several. An `Etcd` object without backup settings needs none, and its data is
     encrypted all the same. Not taken: an optional field, which the draft had proposed.
143. **The key is rotated every 90 days by default, and the interval can be set from 7 to 365 days** (CP-230,
     CP-231).
144. **No setting turns the rotation off.** One can be added later. **This comes back to the owner** if issue #795
     finds that rewriting a large database is not safe: every rotation rewrites every object, and nothing but a
     longer interval, at most 365 days, makes it rarer. See the [risks](#risks-of-the-revision-of-issue-794).

**By the coordinator of the work,** recorded as such, for the owner to overrule:

145. **Every backup carries all the keys of the configuration of that moment, and a new key becomes the write key
     only after a complete backup holds it** (BKP-097, CP-248). So the keys of every value in the etcd cluster are
     in the storage before the first value is written with them, and the loss of the management cluster right
     after a rotation loses nothing that a backup could have saved. For an `Etcd` object without backup settings,
     or without an `interval`, there is nothing to wait for and the rotation does not wait. Where backups are
     scheduled and keep failing, the rotation waits for as long as it takes: the replicas go on writing with the
     earlier key, the condition `DataEncrypted` stays `True` with the reason `WaitingForBackup`, and an event says
     so after a day (CP-249).
146. **Which keys have to be kept is decided by the exact list that the operator records when a backup starts**
     (BKP-096, CP-233), in place of decision 122. The scan of the file (BKP-033) is for display only.
     [Why no key is dropped too early](#why-no-key-is-dropped-too-early) has the argument.
147. **ADR 0021 says which part of decision 5 of ADR 0020 it replaces, and the bundle is a list of Secrets with a
     version from the start** (BKP-097). ADR 0020 said that a backup holds the snapshot and nothing else, and named
     the keys of the encryption among what it does not hold. A backup now holds a second object. M8 can add the
     authorities and the service account key to the list without another format.
148. **A rotation at once is asked for with a field that holds a time,** `spec.encryption.rotateKeysOlderThan`
     (CP-231): "a write key that was created before this time is rotated". It is a desired state that a manifest
     can hold, applying it again asks for nothing, and the `Cluster` kind can pass it on.
149. **The operator wraps the bundle, and the Job never gets a key in plain form** (BKP-097, BKP-023). The Job has
     the credentials of the storage and runs an image that a flag names. It stays unable to read a value of the
     cluster.

**While drafting,** each for the owner to overrule:

150. **The name of a key is `<time>-<fingerprint>`** (CP-211), with the creation time in place of the generation
     of decision 127. The age of the write key is what the schedule and `rotateKeysOlderThan` compare, and with
     the time in the name it survives the loss of the status and comes back with a recovery bundle. Names of one
     configuration sort by age, and CP-211 keeps a new key later than every other, also when the clock went back.
151. **The bundle is encrypted with [age](https://age-encryption.org/v1), with the library `filippo.io/age`, to
     post-quantum recipients only** (BKP-095). Checked on 2026-12-30 in the repository of the project
     ([FiloSottile/age](https://github.com/FiloSottile/age)):
     - **State and license.** BSD-3-Clause. The repository is maintained and not archived. The latest release is
       [v1.4.0](https://github.com/FiloSottile/age/releases/tag/v1.4.0) of 2026-12-01. Its `go.mod` asks for Go
       1.25 and brings `filippo.io/edwards25519`, `filippo.io/hpke`, `filippo.io/nistec`, and `golang.org/x/crypto`,
       `x/sys`, and `x/term`. This repository uses Go 1.27.
     - **Post-quantum recipients.** [v1.3.0](https://github.com/FiloSottile/age/releases/tag/v1.3.0) of 2025-12-27
       added native ones: HPKE with a hybrid of ML-KEM-768 and X25519, recipients that begin with `age1pq1` and
       are about 1,960 characters long, and identities that begin with `AGE-SECRET-KEY-PQ-1`. In v1.4.0,
       `age-keygen` makes such keys by default, the program warns about the earlier kind, the functions that parse
       and generate the earlier kind are deprecated, and `ParsePostQuantumRecipients` "returns an error if any of
       the recipients is not post-quantum". The README says that "future versions of age will block encrypting
       with legacy non-PQ keys" ([age-encryption.org/pq-warning](https://age-encryption.org/pq-warning)).
     - **Several recipients.** The README: "Files can be encrypted to multiple recipients ... Every recipient will
       be able to decrypt the file." The documentation of `age.Encrypt(dst io.Writer, recipients ...Recipient)`:
       "Encrypt encrypts a file to one or more recipients. Every recipient will be able to decrypt the file."
       v1.3.2 refuses a header of more than 2 MiB or 1,024 recipients; eight recovery keys are about 10 KiB of
       header.

     So the library is suitable. The earlier kind of recipient is not accepted, because a bundle that someone
     records today could be decrypted by whoever breaks X25519 later, and a bundle guards every Secret of a
     cluster for as long as a backup is kept. **This was the one open question of the revision, and the owner
     answered it on 2026-12-30: only post-quantum recipients are accepted, as drafted**
     ([specification of backups](../backup/spec.md#open-questions)). Not taken: also the earlier kind of
     recipient, which keys on hardware tokens need; a format of the operator's own, or a key that the user wraps
     by hand; `gpg`, with its formats and its key rings; and a wrapping key in a key service, which is the `kms`
     of decision 141 by another way.
152. **The retired keys are recorded in the Secret, next to the keys** (CP-210, CP-233), in an annotation. A
     backup reads the keys and which of them are retired in one read, and the record survives the `ControlPlane`
     object as the keys do (decision 140). Not taken: the status of the `ControlPlane` object as the only record,
     which a backup would read apart from the keys and which goes with the object.
153. **The time of the automatic rotation is spread over a tenth of the interval** (CP-231): between 90 and 99 days
     with the default. The offset is derived from the name of the write key, so it is the same after a restart
     and needs no field. Without it, the clusters that one upgrade of the operator encrypts would all rewrite
     their data in the same minute, every 90 days.
154. **A backup is taken at once for a new key, and a backup during which the write key changed is failed**
     (BKP-098, BKP-096). The first keeps a rotation from waiting for up to an interval of the backups, which can
     be 30 days. The second is what makes the list of BKP-096 exact without a lock between two controllers:
     CP-247 already holds a rotation back while a backup runs, and the check at the end catches what gets past it.
155. **The Job writes the bundle to the storage; the operator hands it over as a Secret that holds only the
     encrypted bundle** (BKP-097). The Job already has the credentials, the upload, and the check by reading
     back. Not taken: the operator writes the bundle itself, which would make it a writer to a storage that it
     only reads and deletes from; and a ConfigMap, for which the operator has no permission and which says nothing
     different to whoever may read both.
156. **What holds a rotation back** (CP-247): a rewrite or a check that has not ended or is stalled, a replica
     that has not loaded the configuration, replicas that are being replaced, an etcd cluster that is not ready or
     under restore, the check after a restore, and a backup that runs. Each is a moment at which one more change
     of every object, or of the configuration, would be on top of another. A rotation that is held back is not
     skipped: it begins when nothing holds it back, and an event tells after a day (CP-249).

### Decided by the owner for the revision of issue #728

The experiment of issue #728 moved the Cilium that the operator installed from 1.19.12 to 1.20.6 four times and back
three times, on two nodes, by replacing the operator with a build that has the other rendering. Its result is a
comment of that issue, and it marks what the documentation of Cilium says, what was seen, and what is inferred. The
owner decided three things on it on 2026-12-30. The numbers of the three decisions below are from that comment.

157. **The operator does not run the pre-flight check of Cilium** (option (a) of point 3 of the result). The
     [upgrade guide of Cilium](https://docs.cilium.io/en/v1.20/operations/upgrade/#running-pre-flight-check-required) titles the
     check "Required": a DaemonSet that pulls the new image on every node, "to reduce the downtime of the agent and
     to prevent ErrImagePull errors during upgrade", and a Deployment that validates the CiliumNetworkPolicies that
     exist ([CNP Validation](https://docs.cilium.io/en/v1.20/operations/upgrade/#cnp-validation)). The operator writes all add-on
     objects in one pass (CP-190), has no step before that pass, and waits for nothing. Seen: no failure of the
     experiment came from the longer time without an agent, and a check that was run by hand validated nothing,
     because the cluster had no CiliumNetworkPolicy. The specification says under Known limitations that the check is
     not run, and the notes of a release that moves the minor version of Cilium tell users who created
     CiliumNetworkPolicies to validate them before they upgrade the operator. Not taken:
     - **(b) The operator pulls the image first:** a DaemonSet with the new image, a wait until it is ready on every
       node, then the write. A new step with a wait in the reconciler.
     - **(c) The whole pre-flight check by the operator,** validation included: more objects and permissions in the
       workload cluster, and a rule for what the operator does when the validation fails.
158. **The bound of CP-194 and UPG-033 is 15 minutes for up to ten nodes, instead of ten** (point 2 of the result).
     The operator does not pull the image before the rollout. Seen, on two nodes of 1 vCPU: a node was without a
     ready agent for 50 to 65 seconds when it pulled the new image (the pull took 37 to 40 seconds, for 257 MB as
     the node reports it), and for 15 to 28 seconds when the image was there; from the write of the operator until
     both agents were ready it took 105 and 117 seconds with a pull, and 35 to 57 seconds without. Inferred for ten
     nodes, one node at a time (CP-195), not measured: 9 to 11 minutes with a pull, 3 to 5 minutes without, and
     longer with a slower registry. Ten minutes do not hold for certain; 15 leave about four minutes over what is
     inferred. Not taken: pulling the image first (option (b) of decision 157); an exception to the bound for a
     release that changes the image of Cilium; a precondition that the nodes pull the image within a given time.
159. **CP-206 gets an exception** (point 1 of the result): on a node whose agent is being replaced, a NetworkPolicy
     that is created or changed meanwhile is enforced only some time after the new agent is ready. NetworkPolicies
     that exist stay enforced. The notes of a release that replaces the agents say it too. Seen: a NetworkPolicy
     that was created a few seconds after the agent of a node was stopped was enforced on that node after 29, 37,
     and 45 seconds, which was 17, 22, and 28 seconds after its new agent was ready, and on the node with a running
     agent after 2 seconds each time; the third time the agent was deleted by hand, without a change of version. All
     three had the image on the node. Inferred, not measured: with a pull of the image before it, it takes longer
     than the minute that CP-206 gave it. A Pod that a NetworkPolicy which existed kept out tried 1,347 times during
     the seven rollouts, from the same node and from the other, and never got through. The guide documents both
     under [Upgrade Impact](https://docs.cilium.io/en/v1.20/operations/upgrade/#upgrade-impact): "Existing policy will remain effective
     but implementation of new policy rules will be postponed to after the upgrade has been completed on a particular
     node". Not taken: leaving CP-206 as it was and naming this as a known limitation only.

### Decided while drafting the revision of issue #728

Each of these is a choice that the owner may overrule. None of them is part of the three decisions above.

160. **The exception of CP-206 has an end: one minute after the new agent is ready.** The owner decided "some time
     after the new agent is ready", which no test can fail. The requirement keeps the minute and counts it from the
     readiness of the new Pod of the DaemonSet `cilium` for a NetworkPolicy that falls under the exception. Seen: 17
     to 28 seconds, in three tries. The exception is for the node whose agent is being replaced by the DaemonSet, as
     the owner said it; an agent that restarts for another reason has the image on its node, and the 45 seconds of
     the third try are within the minute as it was. The experiment created NetworkPolicies during a rollout and
     changed none; the requirement says "created or changed", as the owner did and as the guide says of "new policy
     rules". Not taken: no bound at all, which leaves a NetworkPolicy that is never enforced on that node within the
     requirement.
161. **Two more rules for the release that moves the minor version of Cilium,** next to decision 97, and like it
     rules of the Background and not requirements, because they are about what a release does and no test of a
     running operator can claim them (points 4 and 5 of the result):
     - **The release before it pins the latest patch release of the minor version that is left.** The guide
       recommends to ["upgrade to the latest patch release for a Cilium release series
       first"](https://docs.cilium.io/en/v1.20/operations/upgrade/#step-1-upgrade-to-latest-patch-version). The operator
       writes one version for each release and cannot make that step itself within one release, so it holds only
       when the release before already has that patch. With the rule of the specification of upgrades that a
       supported upgrade to the next minor release starts from the latest patch release of the operator, a user
       then comes from that patch of Cilium. When Cilium publishes a later patch of the old minor version after
       that release of the operator, a patch release of the operator pins it first.
     - **The [upgrade notes of the version](https://docs.cilium.io/en/v1.20/operations/upgrade/#current-release-upgrade-notes) are
       read also for what concerns objects that users may have created,** not only for the values that the operator
       sets. Of the six actions that the notes of 1.20 require, none touches a feature that the values of the
       operator switch on, and two concern objects of users: CiliumNetworkPolicies with `kafka`, `l7`, or `l7proto`
       rules, and egress rules that combine `toServices` with `toPorts`. What the notes ask of such a user goes into
       the notes of the release of the operator.
     - **What the notes of that release and the record of UPG-050 name** is in the
       [specification of upgrades](../upgrade/spec.md#what-a-release-records) and decision 24 of
       [its plan](../upgrade/plan.md#decisions): that the agents and the Cilium operator are replaced, that Cilium
       changes its CustomResourceDefinitions and they stay changed, that the permissions of the ServiceAccounts of
       Cilium change, the late enforcement of decision 159, and the validation of decision 157.

     Nothing is added for the order of the agents and the Cilium operator (the guide gives none, and the one write
     of the operator worked in both directions), for `upgradeCompatibility` (decision 94; both charts render the
     same bytes with `"1.19"` and with `"1.20"`), or for objects that are left (the two renderings have the same 16
     objects, so CP-208 had nothing to delete and was not exercised).
162. **The new parts of CP-206 get no test with this revision.** A test of them has to replace the agents while
     clients run, which no test does: the end-to-end test of issue #690 changes the configuration of kube-proxy, and
     the data of `cilium-config` cannot be changed through a `ControlPlane` object. The experiment of issue #728 is
     the evidence until `TestOperatorUpgrade` (issue #731) runs with a release that changes Cilium. The table of
     [the tests](#how-each-requirement-is-tested) and the Differences from the current behavior of the specification
     say so. Not taken: a seam that changes `cilium-config` in an end-to-end test, which is a decision for the owner
     if the part is to be shown before such a release.
163. **Nothing was run for this revision.** It relies on the experiment of issue #728 and on the upgrade guide of
     Cilium 1.20, which was read again for the quotations above on 2026-12-29. What that experiment did not try
     stays unknown and is listed [below](#not-verified-by-the-revision-of-issue-728).

### Decided for the result of issue #820

The experiment of issue #820 was step 1 of the [order of work](#order-of-work-for-the-revision-of-issue-794): it
tried what this plan had assumed and nobody had tried, on a control plane of the operator from `main` with three
members of etcd and two replicas, without a node. Its result is
[a comment of that issue](https://github.com/kkohtaka/kubernetesimal/issues/820#issuecomment-8209778434), and it
marks what the documentation of Kubernetes says, what its code does, what was seen, and what is inferred. Four of
its five points hold as decisions 119, 133, 151, and 152 assumed. The first holds for every resource but one.

**By the owner, on 2026-12-30:**

164. **The rewrite patches Events through `v1` only, a resource that discovery lists in two groups is patched
     once, and the specification names the exception** (option (a) of the result; CP-221). What was seen: an
     update that changes nothing, sent to an Event through the API group that its `metadata.managedFields` do not
     name, removes those entries and stores the Event, also when its value is current (9 of 9, in both
     directions; a second update changes nothing). Sent through the group that the entries name, it is like an
     update of every other object (12 stale Events stored again with their entries, 2 current ones not stored).
     A rewrite through both groups, as decision 125 read, wrote every Event twice and left none with
     `managedFields` (8 of 8). The cause was read in the code and not traced: the field manager cannot convert
     the fields of an Event of one group into the other's and drops such an entry without an error
     (`merge.Updater` of `sigs.k8s.io/structured-merge-diff`). Every Event that the cluster of the experiment had
     written itself named `v1`: 36 of the controller manager and 19 of the scheduler. Not taken:
     - **(b) The group is chosen for each Event from its `managedFields`.** No Event would lose an entry, except
       one with entries of both groups. The list of Events would have to carry `managedFields`, and the rewrite
       would get a rule for one resource, with its tests.
     - **(c) Events are not rewritten and left to expire.** Nothing of an Event would change. The check would find
       stale Events for up to an hour (`--event-ttl`), so turning the encryption on and every rotation would take
       at least that long, against decision 121.

**While drafting,** each for the owner to overrule:

165. **The operator knows of one resource in two groups, by name: `events` of `events.k8s.io` is left out.**
     Discovery does not say that two resources are the same objects. A rule that finds it out, by the same name
     and kind in two groups, would also match unrelated custom resources (`clusters` exists in many groups), and
     one that compares the UIDs of the objects needs every UID of a pass in memory. In `v1.37.0` no other
     resource is listed twice, so the list has one entry, CP-221 names Events and not a general rule, and the
     known limitations say what happens to a resource that the operator does not know: two updates for each
     object, of which the second stores nothing unless the resource is like Events.
166. **CP-221 now lists `metadata.managedFields` among what a rewrite leaves as it is.** The requirement did not
     name them, and the exception is an exception to that. It held in the experiment for every object but the
     Events of decision 164: 434 and 487 objects of 65 resources, with entries of `kubectl`, of server-side apply,
     and of the components.
167. **The end-to-end test of the rewrite moves to the test of node pools,** which has nodes, kube-proxy, and
     Cilium, and already has a rotation for CP-223 and CP-226. The experiment had no node, so it did not see
     through which group kubelets, kube-proxy, and Cilium write their Events, nor a rewrite of objects that the
     agents of Cilium write all the time. The test records, for each component that wrote an Event, the API
     versions of the entries, so that the first run answers it, and it creates one Event through each group
     itself, so that the exception is shown whatever the components do. See
     [the tests](#how-each-requirement-of-the-revision-of-issue-794-is-tested).
168. **A rewritten Event lives an hour from the rewrite,** because the API server gives the key of an Event a new
     lease of `--event-ttl` with every write (seen: a lease of 3,660 s). Nothing is done about it: with a rotation
     every 90 days it is an hour for each Event that is there then. The known limitations say so.

### Decided by the owner for the revision of issue #850

The owner decided 169, 171, and 173 on 2026-12-30, on the measurements of
[ADR 0022](../../adr/0022-host-ports-with-cilium-through-the-portmap-plugin.md), which records the decision. 170,
172, and 174 were decided while drafting, and the owner may overrule them.

169. **Host ports come from the CNI plugin `portmap`, which Cilium chains, and kube-proxy stays as it is** (CP-203,
     CP-252, CP-253). It is the way that Cilium documents for a Cilium that does not replace
     kube-proxy, it adds host ports and changes nothing else, and it keeps decision 85: the kube-proxy of the
     operator is the one implementation of Services. A cluster that was changed over failed no request and cut no
     connection. Not taken:
     - **The replacement of kube-proxy by Cilium next to the kube-proxy of the operator**
       (`kubeProxyReplacement: true`). It passed the same tests, needs nothing on the node, and gave a Pod that
       already ran its host port without a restart. But two implementations of Services then work on every node,
       while CP-160, CP-180, and the Background still describe one; both open connections through a Service were cut
       when the cluster changed over; the agent took about 10 to 20 MiB more; and the socket load balancer is on in
       every Pod, the setting that kept virtual machines from Services in the experiment of ADR 0017. The user
       notices connections that break when the operator is upgraded.
     - **Replacing kube-proxy entirely.** Host ports come with it, and it is where self-hosting may lead, but it is
       a revision of its own (ADR 0017): CP-160, CP-180, and CP-190 change, the rules of kube-proxy have to leave
       the nodes, and the agents need another way to the API server. The user would wait for host ports, and for a
       full conformance run that passes, until then.
     - **No host ports,** named as a known limitation. The full conformance suite, which M5 asks for, never passes.
     - **Host ports alone, by a setting of Cilium.** There is none in 1.20.6: neither a flag of the agent nor a value
       of the chart.
170. **The values get one more line** (CP-203), after those of decisions 95 and 108:

     ```yaml
     cni: {chainingMode: portmap}
     ```

     Rendered as decision 95 says, it gives the same 16 objects. The ConfigMap `cilium-config` gets
     `cni-chaining-mode: portmap` and `enable-host-legacy-routing: "true"` and loses
     `dnsproxy-enable-transparent-mode`, and the checksum in the two Pod templates changes; nothing else differs, so
     no permission changes and no object is retired. The chart sets the second key in every chaining mode; the agent
     already routes that way without the replacement of kube-proxy (`Host: Legacy` before and after). The third
     belongs to the proxy of DNS, which is off. CP-203 names only `cni-chaining-mode`, the key that a user sees
     the effect of. The agent then writes `/etc/cni/net.d/05-cilium.conflist` with two plugins, `cilium-cni` and
     `portmap`, and stays the only network plugin (`cni-exclusive` is unchanged).
171. **The `portmap` plugin on a node is a precondition, and nothing checks it in M5.** The owner approved the way
     of decision 169 with the binary written into the specification as a precondition. A check is
     [issue #852](https://github.com/kkohtaka/kubernetesimal/issues/852), for M7. The node image has it through the package of the kubelet, and so has every node that is built from the packages of the
     Kubernetes project. Not taken:
     - **The check of NP-020 looks for `/opt/cni/bin/portmap`, and the contract of a node image names it,** a
       revision of the specification of node pools. A node without it then fails before it joins, with
       `ImageCheckFailed` and the name of the check, instead of joining and starting no Pod. It is the better
       behavior, and costs a revision of a second specification and a check that is true only with `Cilium`, which
       a node pool reads from its control plane. Issue #852 takes it up for M7, when physical machines join,
       whose images the project does not build.
     - **Only the contract names it.** Costs a sentence, and catches nothing.
     - **The operator installs the plugin,** such as with an init container of a DaemonSet. One more thing to pin
       and to update, for a file that is there.
172. **The operator restarts no Pod for a host port** (CP-197). A Pod with a host port that ran before the change is
     reached once the user creates it again, and the known limitations say so. No release contains `ControlPlane`,
     so only clusters built from `main` are concerned. Not taken: the operator deleting such Pods, which CP-191 and
     CP-197 forbid.
173. **The smoke subset of the conformance tests gets the test of host ports,** as its 40th test, with the
     implementation. `hack/conformance/smoke-tests` is a guardrail file, and the owner's decision is the word that
     changes it. The test is
     `[Conformance]` and neither `[Serial]`, `[Slow]`, nor `[Disruptive]`, so the check of the list accepts it. It
     took 21 and 28 seconds alone, and the subset with it 4 min 0 s, where the subset without it took 3 min 36 s and
     3 min 57 s. Not taken: leaving the subset as it is, so that only the scheduled full run, once a week, shows a
     host port that stopped working, as it did for this issue.
174. **CP-252 and CP-253 are verified end to end, in the test of node pools,** next to CP-205 and CP-206, with Pods
     of the test's own and not through the conformance test, whose result claims no requirement. The conformance
     test of host ports is the second evidence, in the smoke subset (decision 173) and in the full run.

### Decided by the owner for the revision of issue #739

The revision of [issue #739](https://github.com/kkohtaka/kubernetesimal/issues/739) lets `spec.version` change. It
was written from the experiment of
[#738](https://github.com/kkohtaka/kubernetesimal/issues/738#issuecomment-8184019683) and from the documentation of
Kubernetes, and the [plan of upgrades](../upgrade/plan.md#upgrades-of-the-kubernetes-version-739) has the facts,
sorted into documented, seen, and inferred, and the decisions that cross the layers.

175. **`spec.version` may be changed back while a change is in progress, and a patch version lowered** (CP-263,
     CP-271). Decided by the owner on 2026-12-31, as recommended: until the change is complete the version can be
     changed back, after that a lower minor version is rejected (CP-260), and a lower patch version of the same minor
     version is always accepted. It is decision 30 of the [plan of
     upgrades](../upgrade/plan.md#decided-by-the-owner-on-2026-12-31), which has the options that were not taken. The
     owner decided it knowing that going back after an API server of the new version has served is not covered by the
     documentation of Kubernetes and was not tried: the specification has it as a known limitation, and the end-to-end
     test goes back before the first new API server is ready ([the
     tests](#how-each-requirement-of-the-revision-of-issue-739-is-tested)).

### Decided while drafting the revision of issue #739

Each of these is a choice that the owner may overrule.

176. **The rules compare with `status.version`, and there is no minimum patch version** (CP-260 to CP-263). As
     ETCD-201 to ETCD-204, without ETCD-203: Kubernetes advises to be "on the most recent patch version" before an
     upgrade and requires none.
177. **`status.version` is the version that every replica runs, and is raised last** (CP-061, decision 32 of the plan
     of upgrades). It is raised only after the workload cluster names the new version, so that whoever waits for it,
     a node pool today, finds everything ready. It is not written for a `gitVersion` with a suffix, which no rule
     could compare.
178. **Which replicas count** (the Terms, CP-264). A replica of the API server counts while it exists, also while it
     stops, as in CP-214, and the operator finds it through the EndpointSlices of the Service. A replica of the
     controller manager or of the scheduler counts until it is asked to stop, because that is what the objects that
     run them report, and the operator has no permission on Pods. A stopping replica of those two has given up its
     Lease. Not taken: a permission on Pods (decision 185).
179. **The order is a rule about versions** (CP-264, decision 34 of the plan of upgrades), and it compares whole
     versions, the patch version too. A change of the patch version then takes the same path as a change of the
     minor version, so there is one path to test.
180. **The controller manager and the scheduler move together** (CP-265). Kubernetes requires no order between
     them.
181. **kube-proxy and `kubeadm-config` change in one write, after the controller manager and the scheduler, and
     nothing waits for the Pods of kube-proxy** (CP-266). kubeadm upgrades the add-ons last too. If `status.version`
     waited for kube-proxy on every node, a node that is not ready would hold back the replacement of the nodes that
     may be what repairs it.
182. **One condition, `VersionUpToDate`, with a reason for each part** (CP-267). The name is that of the `Etcd`
     kind. `Available`, `AddonsReady`, and `TunnelReady` keep their tables.
183. **A change that does not go on is reported after ten minutes, with the reason `NotProgressing` and an event**
     (CP-268). Ten minutes is the time that a Deployment of Kubernetes waits by default before it reports the same,
     and several times what a part took in the experiment. A reason of its own, not only a message, so that an alert
     can tell "is being changed" from "is stuck".
184. **The operator does not go back by itself** (CP-269). The old replicas serve, so nothing is lost by waiting,
     and a version that the user asked for is not the operator's to change.
185. **The message names no cause inside a Pod** (CP-268, decision 40 of the plan of upgrades).
186. **A part that is not done holds the later ones without a time limit** (CP-269). The experiment showed what the
     alternative does: with the scheduler changed although the API server had not rolled, nothing was scheduled for
     more than four minutes.
187. **Ten minutes for a change of up to three replicas** (CP-273). Inferred, not measured for three; a known
     limitation says so.
188. **CP-030, CP-061, CP-065, CP-151, and the row of kube-proxy are revised in place,** and CP-006 loses
     `spec.version`. Their numbers stay, and the tests that claim them change with #740.
189. **No printer column changes.** `Version` stays `spec.version`. The condition is not a column either: five
     columns are there.
190. **The release that brings the revision replaces no replica** (CP-274). It writes the Pod templates of the
     components as before, so UPG-020 holds, and it keeps the `status.version` that it finds.

### Decided by the owner for the revision of issue #916

The owner decided these on 2027-01-02, in the breakdown of M7
([#907](https://github.com/kkohtaka/kubernetesimal/issues/907)), in its
[comment](https://github.com/kkohtaka/kubernetesimal/issues/907#issuecomment-8295519406) after the result of #909,
and by accepting [ADR 0025](../../adr/0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md), which has
the options that were not taken and what was measured. The revision records them as requirements and does not open
them again.

191. **Four things stay the same when a cluster moves into itself, and on the way back** (D1, decision 1 of ADR
     0025): the endpoint, which depends on neither the DNS nor the Pod addresses of a management cluster; a status
     that can be rebuilt, ownership by the owner reference alone, and keys as Secrets next to their objects; no key
     that signs on a machine; and a machine that is not assumed to reach the Pod network, the Services, or the DNS of
     the management cluster. How the control plane moves is decided before M8.
     [What holds across a move](#what-holds-across-a-move-and-on-the-way-back) checks each requirement against it.
192. **The user gives the external endpoint when the object is created, and it cannot be changed later. Without the
     field nothing changes** (D2; CP-277, CP-279), also across an upgrade of the operator (ADR 0019).
193. **The API server is exposed with a Service of the type `LoadBalancer` only** (CP-280). `NodePort` is not built
     in M7.
194. **The operator writes where the Service `kubernetes` points:** the API server runs with
     `--endpoint-reconciler-type=none`, and the operator writes one EndpointSlice with the address and the port of
     the endpoint, which is the endpoint when it is an address and the address in the status of the Service when it
     is a name (decision 5 of ADR 0025; CP-282, CP-283).
195. **The serving certificate gets the endpoint as the user gave it, and nothing else** (decision 6; CP-013). CP-019
     stays as it is, because the endpoint never changes.
196. **The operator keeps reaching a control plane by the internal name,** for the check that sets `Available` and
     for every write into the workload cluster (decision 7; CP-062, CP-281).
197. **An endpoint is not added to a control plane that was created without one** (decision 8; CP-277).
198. **The field that the user writes is a new optional field, and `spec.controlPlaneEndpoint` stays the
     operator's,** which writes the external endpoint into it (decision 9; CP-051). The name and the form of the new
     field were left to this revision (decision 201).
199. **A cluster of machines and virtual machines of node pools keeps the precondition that every node reaches every
     other node, which the operator neither forbids, checks, nor reports** (D7; the Background and the known
     limitations).
200. **Everything that changes `api/` comes after the types of `v1beta1`, and an addition to an existing kind goes
     into both versions at once** (D4). The specification can be approved before that.

### Proposed for the revision of issue #916

ADR 0025 leaves these to this revision. Each has a recommendation, which the specification is written with, the
options that were not recommended, and the cost. They are the open questions of the specification, and the owner
decides each.

201. **The name and the form of the field: `spec.externalEndpoint`, an object with the one field `host`, a DNS name or
     an IPv4 address** (CP-275). The ports are 6443 and 8132 on that host.
     - *Why:* ADR 0025 and #907 call it the external endpoint throughout. An object can get a field later, such as a
       port, without changing what exists; a bare string cannot. #909 tried no external port other than 6443 on a
       load balancer, so a port would be a promise that nothing measured.
     - *Not recommended:* (a) `spec.externalEndpoint` of the type of `spec.controlPlaneEndpoint`, with `host` and
       `port`: a second value to validate, to put into the certificate's users, and to test, for a port that the
       load balancer would have to map and that was not tried; the tunnel would need its own. (b) A string,
       `spec.externalHost`: the shortest, and closed to any later setting. (c) Another name, such as
       `spec.endpoint` or `spec.apiServer.externalHost`: `endpoint` next to `controlPlaneEndpoint` does not say
       which the user writes.
     - *Cost:* the name and the form are promised with `v1beta1`. The same field comes to the `Cluster` kind (#917).
202. **How the operator asks for the address: it sets `spec.loadBalancerIP` of the Service when the host is an
     address, and the API gets no field for annotations or for a class** (CP-280).
     - *Why:* it needs no API, and MetalLB documents that it "respects the `spec.loadBalancerIP` parameter" and that
       the assignment fails with a warning event when it does not own the address or another Service has it (read in
       its usage page at `v0.15.2` on 2027-01-02). A user whose implementation wants an annotation sets it on the
       Service, which the operator leaves (CP-280).
     - *Not recommended:* (a) a field of the API whose annotations, and class, the operator copies to the Service:
       it fits every implementation and also a name (a pool, a record of external-dns), at the cost of two free-form
       fields on `ControlPlane` and on `Cluster` that the operator cannot check, and of an address that the user
       writes twice. MetalLB refuses a Service that has both the field and its annotation, so the operator could
       not do both. It can be added later without changing what exists. (b) Nothing: the user annotates the Service
       after the operator created it, and meanwhile the implementation has given it another address.
     - *Cost:* Kubernetes marks `spec.loadBalancerIP` as deprecated since 1.24: "its meaning varies across
       implementations", and it "will be ignored if the cloud-provider does not support the feature" (read in
       `k8s.io/api` on 2027-01-02). With an implementation that ignores it, the control plane reports
       `AddressMismatch`, and the user annotates the Service or uses a name as the host.
203. **The administrator's kubeconfig names the external endpoint, and there is one** (CP-052, CP-053).
     - *Why:* CP-052 already says that its server is the endpoint, which is what the contract of Cluster API means
       by the kubeconfig of a cluster, and a user of a cluster that is reached from outside wants a kubeconfig that
       works from outside. Nothing that a user is given then names the management cluster (CP-285), which is what
       lets it stay valid after a move.
     - *Not recommended:* (a) the internal endpoint: CP-053 stays as it is, and every user outside edits the server
       by hand; after a move the name means nothing. (b) Two kubeconfigs, in two Secrets or two keys: each is an
       object or a key to renew (CP-054), to keep compatible, and to explain.
     - *Cost:* CP-053 holds inside the management cluster only where it reaches the endpoint. Every controller of the
       operator that builds a client from this Secret has to take the credentials from it and the server from the
       internal name (decision 196), which is a change of `workloadclient` for all of them, in #920.
204. **A fault of the load balancer is shown by a condition of its own, `ExternalEndpointReady`, only on objects with
     an external endpoint, and nothing waits for it** (CP-286, CP-287).
     - *Why:* decision 196 takes the path from outside out of `Available`, so without another signal a control
       plane without a load balancer looks healthy. An object without the field gets no condition, which keeps it
       as it is (decision 192).
     - *Not recommended:* (a) a reason of `Available`: against decision 196, and it would stop what waits for
       `Available`. (b) An event alone: gone after an hour. (c) A field of the status with the address: the message
       of the condition names it, and the Service shows it.
     - *Cost:* one more condition type and five reasons to keep compatible. It reports what the Service says and
       nothing of the network, so `True` does not mean that a machine reaches the endpoint. The `Cluster` kind has to
       say what it does with it (#917).
205. **The operator never follows the load balancer** (CP-283, CP-287). With an address as the host, it writes that
     address into the certificate, the endpoint, and the EndpointSlice at once, whatever the Service reports, and
     reports a load balancer with another address as `AddressMismatch`. With a name as the host, only the
     EndpointSlice waits for the address of the load balancer, because a name gives no address to write.
     - *Why:* the endpoint is what the user gave and what every kubelet remembers (decision 192). An operator that
       wrote the address that the load balancer happened to get would put an address into the workload cluster
       that no certificate names.
     - *Not recommended:* (a) holding back the replicas or `Available` until the load balancer is ready: a control
       plane would then depend on the user's network (against decision 196). (b) For a name, resolving it: the
       management cluster need not resolve it (decision 196).
     - *Cost:* with a name as the host and no address of the load balancer, the Service `kubernetes` has no
       destination, so a node that joins does not become ready, and only `ExternalEndpointReady` says why.
206. **The node ports of the Service are left as the management cluster allocates them** (CP-280).
     - *Why:* #909 ran this way, and an implementation of load balancers that forwards to node ports works only
       with them.
     - *Not recommended:* `allocateLoadBalancerNodePorts: false`: the API server would not answer on the nodes of
       the management cluster, and an implementation that needs node ports would not work; which one the
       end-to-end tests use is decided in #925.
     - *Cost:* the API server and the tunnel answer on a port of every node of the management cluster. Nothing
       promises these ports, so they are not the `NodePort` of decision 193, but they are an exposure that the owner
       should know of.
207. **A new promise: no request through the Service `kubernetes`, or from outside at the endpoint, fails while the
     API server is rolled** (CP-284).
     - *Why:* ADR 0025 names it: UPG-022 looks at a client at the endpoint, and #909 found the failures in the
       clients of the Service `kubernetes`, 36 of 401 and 58 of 405 with the advertised address and none of 980 with
       the EndpointSlice. Without a requirement nothing keeps a later change from bringing them back.
     - *Not recommended:* leaving it to UPG-022: it has a client in a Pod of the management cluster, which with an
       external endpoint may not reach the endpoint at all (decision 203).
     - *Cost:* the promise rests on the implementation of load balancers too, so it is made for the one that the
       operator is tested with. It was measured with two replicas, not with one.
208. **The precondition that Pods of the management cluster reach the kubelet port of the nodes is removed, for
     every control plane.**
     - *Why:* CP-171 sends every connection to a kubelet through the tunnel, and #909 ran `logs`, `exec`,
       `port-forward`, a webhook, and an aggregated API server with every new connection from the management
       cluster dropped on the machine, and counted no packet to the kubelet port.
     - *Not recommended:* keeping it for control planes without an external endpoint: it would state a need that
       the code does not have.
     - *Cost:* none known. It was measured on a machine, not on a virtual machine of a node pool, where the path is
       the same tunnel.

### Decided while drafting the revision of issue #916

Each of these is a choice that the owner may overrule.

209. **What a host may be** (CP-275, CP-276). An IPv4 address or a lower-case DNS name, checked in the schema. An
     address inside the ranges of the workload cluster is rejected, because the nodes would route it to themselves.
     Not checked: that a name is not one of the management cluster, such as the internal name. A rule of the schema
     cannot read the namespace of the object, and a user who gives such a name gets an endpoint that works only
     inside, which the preconditions exclude.
210. **The EndpointSlice is named `kubernetes`, and is written with the objects for joining** (CP-282, CP-283). It is
     the name under which an API server writes its own, so one that an earlier API server or a restore left is
     written over and not doubled. It is not an add-on object: CP-163 does not hold it back, since nothing on a node
     works without it.
211. **The Service has `externalTrafficPolicy` `Cluster`, no class, and no source ranges, and the operator leaves the
     labels and the annotations of others** (CP-280). `Cluster` is what #909 ran with, and the source address of a
     client is of no use to the API server. Leaving what others set is what the operator does today.
212. **The kubeconfigs of the controller manager, the scheduler, and the konnectivity server keep the internal
     endpoint** (CP-285). They are used in the management cluster only, and CP-016, CP-017, and CP-170 name that
     server.
213. **No field of the status and no printer column.** The address of the load balancer is in the Service and in the
     message of the condition (CP-287). `kubectl get controlplanes` has six columns already.
214. **An event for `NoIPv4Address` and `AddressMismatch` only** (CP-287). `LoadBalancerPending` is what every new
     object shows for a moment, and the implementation of load balancers records its own events on the Service.

## Design

### The API (CP-001 to CP-008)

`api/v1alpha1/controlplane_types.go`:

```go
type ControlPlaneSpec struct {
	Version              string             `json:"version"`
	Replicas             *int32             `json:"replicas,omitempty"`
	EtcdRef              LocalEtcdReference `json:"etcdRef"`
	ServiceCIDR          string             `json:"serviceCIDR"`
	ControlPlaneEndpoint *APIEndpoint       `json:"controlPlaneEndpoint,omitempty"`
}

type LocalEtcdReference struct {
	Name string `json:"name"`
}

type APIEndpoint struct {
	Host string `json:"host"`
	Port int32  `json:"port"`
}

type ControlPlaneStatus struct {
	Initialization *ControlPlaneInitializationStatus `json:"initialization,omitempty"`
	Version        *string                           `json:"version,omitempty"`
	ReadyReplicas  int32                             `json:"readyReplicas,omitempty"`
	Conditions     []metav1.Condition                `json:"conditions,omitempty"`
}

type ControlPlaneInitializationStatus struct {
	ControlPlaneInitialized *bool `json:"controlPlaneInitialized,omitempty"`
}
```

- `spec.version`: a pattern like the one of `Etcd`, with a leading `v`.
- `spec.replicas`: `+kubebuilder:default=1` and `+kubebuilder:validation:Minimum=1`.
- `spec.etcdRef.name`: `MinLength=1`, and `LocalEtcdReference` is `+structType=atomic` like
  `LocalPersistentVolumeClaimReference`.
- `spec.serviceCIDR`: a CEL rule with the CIDR library of Kubernetes, `isCIDR(self) && cidr(self).ip().family() == 4
  && cidr(self).prefixLength() >= 12 && cidr(self).prefixLength() <= 28 && cidr(self).masked() == cidr(self)`.
- `spec.version`, `spec.etcdRef`, and `spec.serviceCIDR`: a transition rule `self == oldSelf` on each field, so that
  the error names the field.
- The name: two CEL rules on the root of the schema, which may read `self.metadata.name`, one for the length and
  one for the form, each with its own message.
- `status.conditions`: `+listType=map` and `+listMapKey=type`.
- `+kubebuilder:ac:generate=true`, so that `make generate` generates the apply configuration, as for `Etcd`.
- Print columns as the specification lists them.

The schema tests are like `etcd_schema_test.go`: they run against the API server of envtest without a controller,
which is what shows CP-007. `make api-check` has nothing to compare a new kind with.

### The `pki` package

Issue #440 adds what the control plane needs, without changing what the functions of the etcd layer do:

- a server certificate from an authority, with a common name, DNS names, and IP addresses,
- a client certificate from an authority, with a common name and organizations,
- options for the validity and for the clock, and a random serial number of 128 bits for the new functions,
- a key pair without a certificate, as a private key and a public key in PEM,
- a kubeconfig from a server URL, the certificate of an authority, and a client certificate and key.

Keys are RSA with 4096 bits, the default of the package (`DefaultKeySize`), as the package issues them today.

### The reconciler (`controllers/controlplane`)

One controller with one reconciler. It takes a copy of the specification and the status, returns the new status, and
the caller writes it, as the other reconcilers do. It watches `ControlPlane` objects, the Deployments, Services, and
Secrets that they own, and `Etcd` objects, which a field index on `spec.etcdRef.name` maps to the `ControlPlane`
objects that name them. A change or the deletion of a `ControlPlane` object also enqueues the others with the same
`spec.etcdRef`, for CP-023.

A pass does these steps in order. A step that cannot go on returns a `RequeueError`, and the steps after it do not
run. The status is computed and written after every pass.

1. Add the finalizer. When the object is being deleted, run the [deletion](#deleting-cp-090-to-cp-092) and stop.
2. Create the Secrets that need nothing but the object: `<name>-ca`, `<name>-proxy`, `<name>-sa`,
   `<name>-apiserver-tls`, `<name>-front-proxy-client`, `<name>-controller-manager`, `<name>-scheduler`. Each is
   created only when it does not exist, with `k8s/secret.CreateOnlyIfNotExist` and the `ControlPlane` object as its
   controller owner (CP-019, CP-100). The names in the certificate of CP-013 and the server in the kubeconfigs follow
   from the name, the namespace, and `spec.serviceCIDR`, so they do not wait for the Service.
3. Create the Service `<name>-apiserver`, and write `spec.controlPlaneEndpoint` with a server-side apply of that one
   field under the field manager `kubernetesimal-controlplane-reconciler`, forcing ownership. A user who changes the
   field takes it over, and the next apply takes it back (CP-055).
4. Create the Secret `<name>-kubeconfig`, and replace its client certificate when it is due
   ([renewal](#the-administrators-kubeconfig-cp-052-cp-054)).
5. Decide whether this object has the etcd cluster (CP-023): list the `ControlPlane` objects of the namespace with
   the same `spec.etcdRef.name`, and compare creation time and name. If another one has it, stop.
6. Unless the Deployment of the API server already exists: read the `Etcd` object, and stop while it is missing,
   not `Ready`, or without `serviceRef`, `caCertificateRef`, or `caPrivateKeyRef` in its status (CP-020).
7. Create the Secret `<name>-apiserver-etcd-client`, signed with the key that `caPrivateKeyRef` names (CP-015). The
   operator reads that Secret and writes nothing to it.
8. Create or update the three Deployments.
9. Ask the API server for `/readyz` and `/version` ([status](#status-cp-060-to-cp-066)).

While the object exists, every pass ends with a requeue after ten seconds, which is what repeats the request of
step 9 and notices that a certificate is due. The controller has more than one worker, and the request has a timeout
of five seconds, so a control plane that does not answer does not hold up the others.

### The components

Three Deployments, `<name>-apiserver`, `<name>-controller-manager`, and `<name>-scheduler`, each with `spec.replicas`
replicas, owned by the `ControlPlane` object. Their names are not part of the specification. Each one:

- runs the image `registry.k8s.io/<component>:<spec.version>`,
- mounts its Secrets as files, and gets no key in an argument or an environment variable,
- has a rolling update with a surge of one and nothing unavailable, so a change of the template never takes a ready
  replica away before its replacement is ready,
- prefers nodes that run no other replica of the same component, with a preferred Pod anti-affinity on the host name
  (CP-072),
- has a readiness probe on the component's own health endpoint (`/readyz` on port 6443 for the API server, `/healthz`
  on 10257 for the controller manager and on 10259 for the scheduler),
- does not mount a service account token of the management cluster, runs as a user that is not root with a read-only
  root file system, drops all capabilities, and gets the requests for CPU and memory of
  [What a control plane costs on the runner](#what-a-control-plane-costs-on-the-runner). The API server adds back
  `NET_BIND_SERVICE`: its binary in the image carries that file capability, and without it in the bounding set the
  binary cannot be executed at all (`exec /usr/local/bin/kube-apiserver: operation not permitted`), although port
  6443 does not need it. The Secrets are mounted with mode `0440` and an `fsGroup`, so that the user can read them.

**kube-apiserver** gets, among the arguments that every API server needs:

| Argument | Value | Requirement |
|---|---|---|
| `--etcd-servers` | `https://<etcd>.<namespace>.svc:2379` | CP-021 |
| `--etcd-cafile` | `tls.crt` of the Secret that `caCertificateRef` of the `Etcd` object names, mounted without its `tls.key` | CP-021 |
| `--etcd-certfile`, `--etcd-keyfile` | `<name>-apiserver-etcd-client` | CP-015, CP-021 |
| `--tls-cert-file`, `--tls-private-key-file` | `<name>-apiserver-tls` | CP-031 |
| `--client-ca-file` | `tls.crt` of `<name>-ca` | CP-032, CP-034 |
| `--service-account-key-file`, `--service-account-signing-key-file`, `--service-account-issuer` | `<name>-sa`, and the issuer of decision 25 | CP-033 |
| `--service-account-jwks-uri` | `https://kubernetes.default.svc.cluster.local/openid/v1/jwks`, by decision 74 | CP-036 |
| `--requestheader-client-ca-file`, `--requestheader-allowed-names`, `--proxy-client-cert-file`, `--proxy-client-key-file` | `tls.crt` of `<name>-proxy`, `front-proxy-client`, `<name>-front-proxy-client` | CP-034 |
| `--service-cluster-ip-range` | `spec.serviceCIDR` | CP-035 |
| `--authorization-mode` | `Node,RBAC` | CP-032 |
| `--secure-port`, `--advertise-address` | 6443, and the address of the Pod | CP-050 |

The Secret of the etcd authority is mounted with only its `tls.crt`, so the private key of that authority does not
enter a Pod. The same holds for `<name>-ca` and `<name>-proxy` in every Pod: in M3 no component gets the private key
of an authority (decision 27).

**kube-controller-manager** gets `--kubeconfig`, `--authentication-kubeconfig`, and `--authorization-kubeconfig`
from `<name>-controller-manager`, `--root-ca-file` from `tls.crt` of `<name>-ca` (CP-040), `--leader-elect`
(CP-042), and `--use-service-account-credentials`. **kube-scheduler** gets the same three kubeconfig arguments from
`<name>-scheduler` and `--leader-elect`. Both generate the certificate of their own health endpoint in an `emptyDir`.

The Secrets never change once they exist (CP-019), except the etcd client certificate, which CP-024 replaces and the
API server reads again for every connection to etcd, and the administrator's kubeconfig is not mounted anywhere, so no
change of a Secret has to restart a Pod.

### The Service and the endpoint (CP-050, CP-051, CP-055)

`k8s/service` reconciles the Service `<name>-apiserver`: `ClusterIP`, port `https` 6443, selecting the Pods of the
API server by labels that carry the name of the `ControlPlane` object. A replica that is not ready gets no
connections, by the readiness probe.

### The administrator's kubeconfig (CP-052, CP-054)

The Secret is created like the others. On every pass the reconciler parses the client certificate in it, and when
fewer than 180 days are left on the reconciler's clock, it issues a new certificate and key and updates the Secret.
The clock is an interface that `main.go` fills with the real one. This is the only Secret the operator ever updates.
The cluster, the user, and the context of the kubeconfig are named after the `ControlPlane` object.

### Status (CP-060 to CP-066)

The reconciler is the only writer of the status. It writes with server-side apply under the field manager
`kubernetesimal-controlplane-reconciler`, sends every field it owns on each apply, and returns a failed write from
`Reconcile` so that it is retried with backoff (CP-066), with `WithStatusError` as the etcd reconcilers do. A second
writer, like the prober of the etcd layer, is not needed: nothing in a pass blocks for long.

- `readyReplicas`: the smallest `status.readyReplicas` of the three Deployments, and zero while one is missing or
  not owned (CP-060, CP-101).
- `Available`, `version`, and `initialization.controlPlaneInitialized`: from a client behind a small interface, with
  two calls, ready and version. The real one makes HTTPS requests to the endpoint with a `tls.Config` whose pool
  holds only the cluster authority, whose `ServerName` is the endpoint name, and whose client certificate is the one
  of `<name>-kubeconfig`. `controlPlaneInitialized` is sent as `true` on every apply once it has been set, so that it
  is never removed (CP-063).
- The reasons of CP-064 are constants in `api/v1alpha1`. `NameConflict` is written with the helper pattern of the
  `Etcd` kind, and appears only once a conflict was found (CP-103).

### Deleting (CP-090 to CP-092)

The finalizer runs the steps of CP-091. Each step deletes its objects, waits until they are gone, and only then lets
the next step start. The Deployments are deleted in the foreground, so a Deployment is gone only when its Pods are,
and the operator needs no permission on Pods to wait for them. No step reads the `Etcd` object or talks to the API
server of the workload cluster. An object that the `ControlPlane` object does not control counts as gone and is not
deleted (CP-104), with `finalizer.FinalizeObject` as in the etcd layer.

### Objects with expected names that the operator does not own (CP-100 to CP-104)

The helpers of `k8s/secret` and `k8s/service` already return `k8s/object.NotOwnedError`. `k8s/deployment` is new and
does the same. The reconciler turns the error into a `RequeueError` with a delay of five seconds, sets the condition
`NameConflict`, and records the event as the `Etcd` reconciler does, including its memory of the conflict that the
last event was recorded for. Because the steps run in order and stop at the first error, an object that is in the way
stops everything after it: a conflict on a Secret of step 2 means no Deployment is created or updated.

### Seams for tests

- **The API server client** of the status, replaced by a fake that decides what the reconciler sees and records the
  `tls.Config` of each call.
- **The clock** of the renewal.
- **The management cluster.** envtest runs no controllers of its own, so a Deployment gets no Pods and no status,
  and nothing finishes a deletion in the foreground. The tests play that part, as they play KubeVirt for the etcd
  layer: they write `status.readyReplicas` of a Deployment, and remove the finalizer `foregroundDeletion` when a test
  lets a deletion go on.
- **The `Etcd` object.** The tests of the control plane do not run the etcd controllers. They create an `Etcd`
  object, the Secret of its authority, and write its status themselves, so that the control plane is tested against
  the contract of the `Etcd` kind and nothing behind it.

### The revision of M4

#### The API (CP-110 to CP-113)

`ControlPlaneSpec` gets one field, after `ServiceCIDR`:

```go
	PodCIDR string `json:"podCIDR"`
```

- A CEL rule on the field like the one of `spec.serviceCIDR`, with the prefix length from 8 to 22 (CP-110).
- A transition rule `self == oldSelf` on the field (CP-112).
- A CEL rule on `spec` with `fieldPath: .podCIDR`, so that the error names `spec.podCIDR` (CP-111):
  `!isCIDR(self.podCIDR) || !isCIDR(self.serviceCIDR) || !(cidr(self.podCIDR).containsIP(cidr(self.serviceCIDR).ip())
  || cidr(self.serviceCIDR).containsIP(cidr(self.podCIDR).ip()))`. The guards leave a malformed value to the rules of
  CP-005 and CP-110, so that the user sees one error for it, not two.
- The sample, the README, the end-to-end tests, and every envtest that creates a `ControlPlane` object set
  `spec.podCIDR`. The end-to-end tests use `10.244.0.0/16`, the range of flannel's default configuration (#495 D8),
  next to the `spec.serviceCIDR` they use today. `hack/e2e` checks that neither overlaps the ranges of the kind
  cluster.

#### The `pki` package (CP-140)

`pki.IssueClientCertificate` issues a client certificate from an authority with a common name and organizations,
with a random serial number and the validity of the options. That is all the certificate of CP-140 needs, so no new
function is needed. Issue #514 adds a unit test that issues it with the common name `kube-apiserver-kubelet-client`
and no organization from a test authority, and checks it as CP-140 describes. If the reviewer of #514 finds the test
redundant with `TestIssueClientCertificate`, #514 is closed without a pull request, and #515 issues the certificate
with the existing function.

#### The reconciler

- **Step 2** of the pass also creates `<name>-apiserver-kubelet-client`, with the cluster authority, the common name
  `kube-apiserver-kubelet-client`, no organization, and ten years, like `<name>-front-proxy-client` (CP-140,
  CP-141). It joins the list of expected names, so that the name conflicts, the deletion, and the check of the
  serial numbers cover it without new code paths.
- **A new step 10**, after the request of step 9: when the condition `Available` that this pass computes is `True`,
  apply the objects for joining to the workload cluster ([below](#the-objects-for-joining-cp-150-to-cp-156)). A
  failure of this step is logged and retried on the next pass. It changes no condition and does not stop the steps
  before it, which have already run (CP-154).
- The deletion is unchanged: it never builds a client of the workload cluster (CP-156).

#### The components (CP-114, CP-120 to CP-123, CP-130 to CP-133, CP-142)

**kube-apiserver** gets these arguments more:

| Argument | Value | Requirement |
|---|---|---|
| `--enable-bootstrap-token-auth` | `true` | CP-120, CP-121 |
| `--kubelet-client-certificate`, `--kubelet-client-key` | `<name>-apiserver-kubelet-client` | CP-142 |
| `--kubelet-preferred-address-types` | `InternalIP,ExternalIP,Hostname` | CP-142 |

`--authorization-mode=Node,RBAC` and the admission plugin `NodeRestriction` are already set, and nodes need both.

**kube-controller-manager** gets these arguments more, and the Secrets `<name>-ca` and `<name>-sa` are mounted into
its Pods with their private keys, `<name>-ca` with `tls.crt` and `tls.key`, `<name>-sa` with `tls.key`:

| Argument | Value | Requirement |
|---|---|---|
| `--controllers` | `*,bootstrapsigner,tokencleaner` | CP-122, CP-123 |
| `--cluster-signing-cert-file`, `--cluster-signing-key-file` | `tls.crt` and `tls.key` of `<name>-ca` | CP-130, CP-131 |
| `--service-account-private-key-file` | `tls.key` of `<name>-sa` | CP-133 |
| `--allocate-node-cidrs`, `--cluster-cidr`, `--node-cidr-mask-size` | `true`, `spec.podCIDR`, `24` | CP-114 |
| `--service-cluster-ip-range` | `spec.serviceCIDR` | CP-114, so that no node range is taken from the range of Services |
| `--cluster-name` | the name of the `ControlPlane` object | None. Names the cluster in what the controller manager logs and creates, as kubeadm does. |

The automatic approval of CP-131 is the controller `csrapproving` of the controller manager, which is on by default,
and checks the permissions that the ClusterRoleBindings of CP-153 give. The automatic approval therefore needs both
#515 and #517.

**kube-scheduler** does not change. CP-132 is checked on the Pod templates of all three Deployments: which Secrets
they mount, with which keys, and that no argument or environment variable holds a key.

A change of the Pod template of the API server and the controller manager rolls their replicas, one at a time with
the rolling update of [The components](#the-components). Control planes of earlier builds get the new arguments on
the first pass after the update of the operator.

#### The objects for joining (CP-150 to CP-156)

- **The client.** A new seam, `WorkloadClients`, returns a controller-runtime client of the workload cluster of a
  `ControlPlane` object. The real one builds it from the Secret `<name>-kubeconfig`, which the reconciler already
  reads for the requests of step 9, and caches it by the namespace, the name, and the `resourceVersion` of that
  Secret, so that a renewed certificate (CP-054) builds a new client. It has a timeout of five seconds per request,
  like the requests of step 9.
- **The objects.** A function of `controllers/controlplane` returns the apply configurations of the fifteen objects
  from the name, the namespace, the endpoint, `spec.version`, `spec.serviceCIDR`, `spec.podCIDR`, and the
  certificate of the cluster authority: three ConfigMaps, three Roles and their RoleBindings, the ClusterRole
  `kubeadm:get-nodes`, and five ClusterRoleBindings. The two YAML documents are rendered from the typed structs of
  `k8s.io/kubelet/config/v1beta1` and of a local struct with the fields of `kubeadm.k8s.io/v1beta4` that CP-151
  lists, because the kubeadm module is not meant to be imported.
- **The write.** Each object is applied with server-side apply under the field manager
  `kubernetesimal-controlplane-reconciler`, forcing ownership, on every pass while `Available` is `True`. The apply
  configuration holds only the fields for joining, so the keys `jws-kubeconfig-<id>`, which the bootstrap signer of
  the workload cluster writes under its own field manager, and labels and annotations of others stay (CP-154). An
  apply that changes nothing does not write to etcd, so applying every ten seconds costs fifteen requests and no
  writes. Watching the workload cluster would notice a change sooner, and is not needed for the bound of one minute.
- **Nothing else.** The function is the only place that builds objects for the workload cluster, and the managed
  fields of the field manager are what CP-191 is checked against (CP-155 before decision 73).

#### Seams for tests of M4

- **The workload cluster in envtest** is the API server of envtest itself. A fake `WorkloadClients` returns a client
  of it, so the tests read the objects for joining where the operator wrote them, delete and change them, and check
  what comes back. The controllers of a workload cluster do not run there, so envtest shows the objects, not what
  the bootstrap signer, the token cleaner, or the approver do with them.
- **The controller manager and the API server** run only in the end-to-end test. There `TestControlPlane` grows the
  checks of [the table](#how-each-requirement-is-tested), from the client Pod that it already has, with `kubectl`,
  `openssl`, and `curl`:
  - bootstrap tokens: creates a bootstrap token Secret in the joining group, asks for a self subject review with it,
    and repeats with the tokens of CP-121;
  - `cluster-info`: reads it without credentials, and verifies the signature of CP-122 in the test with
    `k8s.io/cluster-bootstrap/token/jws`, the library that `kubeadm join` uses;
  - the join without a node: runs `kubeadm join --dry-run --ignore-preflight-errors=all` in a Pod with the kubeadm
    binary of `spec.version`, with the bootstrap token and the hash of the cluster authority, so that the discovery,
    the signature, and the reading of `kubeadm-config` and `kubelet-config` are exercised by kubeadm itself;
  - signing: creates CertificateSigningRequests with keys made in the Pod: one for the client certificate of a
    kubelet with the bootstrap token, which is approved and signed by itself, a renewal with the certificate that came
    out of it, and one of each other signer, which stays unapproved until the test approves it;
  - service account tokens: creates a ServiceAccount and a Secret for it, and uses the token;
  - node ranges: creates three `Node` objects without a kubelet, reads their `spec.podCIDR`, deletes them;
  - kubelets: runs a stand-in kubelet, a Pod of the management cluster with `openssl s_server`, that requests a client
    certificate and prints its subject and issuer. The test creates a `Node` object whose `InternalIP` is the address
    of that Pod, with a `Hostname` address before it and the kubelet port of the stand-in, binds a Pod to it, and asks
    the API server for that Pod's logs. The stand-in shows that the API server connected to the internal address and
    presented the certificate of CP-140.
  The real join of a virtual machine is the end-to-end test of node pools (issue #529), and the one by hand in the
  pull request of issue #517.

### The revision of issue #513

#### The add-on objects (CP-160, CP-161, CP-172, CP-173, CP-190 to CP-192)

- **The objects.** A function of `controllers/controlplane`, next to the one of the objects for joining, returns the
  apply configurations of the add-on objects from the name, the namespace, the endpoint, `spec.version`,
  `spec.serviceCIDR`, `spec.podCIDR`, and the versions of the table of the add-ons, which are constants of that
  package:
  - kube-proxy: the ServiceAccount, the ClusterRoleBinding `kubeadm:node-proxier`, the ConfigMap `kube-proxy` with
    `config.conf` (a `KubeProxyConfiguration` of `kubeproxy.config.k8s.io/v1alpha1` with `mode: iptables`,
    `clusterCIDR`, and `clientConnection.kubeconfig`) and `kubeconfig.conf` (the endpoint, the `ca.crt` and the token
    of the ServiceAccount mounted by the kubelet), and the DaemonSet, as kubeadm renders them, with
    `priorityClassName: system-node-critical`, `hostNetwork: true`, privileged, and tolerations of every taint. The
    configuration is rendered from the typed struct of `k8s.io/kube-proxy/config/v1alpha1`.
  - CoreDNS: the ServiceAccount, the ClusterRole and the ClusterRoleBinding `system:coredns`, the ConfigMap with the
    Corefile of decision 62, the Deployment with two replicas, a preferred anti-affinity on the host name,
    `priorityClassName: system-cluster-critical`, the readiness probe on `:8181/ready`, and the tolerations of
    kubeadm, and the Service `kube-dns` with the DNS address.
  - The agents: the ServiceAccount, the Role and the RoleBinding `kubernetesimal:konnectivity-agent`, a ConfigMap
    `konnectivity-agent` with a kubeconfig for listing Leases (the endpoint, the `ca.crt` and the token of the
    ServiceAccount), and the DaemonSet with `hostNetwork: true`, `dnsPolicy: Default`, tolerations of every taint,
    `priorityClassName: system-node-critical`, a projected token of the audience `system:konnectivity-server`, a
    readiness probe on `/readyz` of the health port, and the arguments `--proxy-server-host=<endpoint host>`,
    `--proxy-server-port=8132`, `--ca-cert` from the ServiceAccount, `--agent-identifiers=ipv4=$(HOST_IP)`,
    `--count-server-leases`, `--lease-namespace=kube-system`, the label of the servers' Leases, and `--kubeconfig`.
    The kubeconfig names the endpoint rather than the Service `kubernetes`, so that the agent does not need
    kube-proxy on its node to list Leases.
  - The identity of the servers: the ClusterRoleBinding, the Role, and the RoleBinding
    `kubernetesimal:konnectivity-server`.
- **The write.** Step 10 of the pass applies the add-on objects after the objects for joining, with the same field
  manager and forcing ownership, unless the check of CP-163 finds a management address in a range. That is about
  thirty more applies every ten seconds, none of which writes to etcd when nothing changed. The apply configuration
  holds every field that the operator sets, so a field that the API server defaults, such as `spec.template` defaults
  of a DaemonSet, stays out of the operator's managed fields and does not fight with the defaulting.
- **The check of CP-163.** A new seam, `ManagementAddresses`, returns the three addresses: the address of the
  operator's Pod from an environment variable `POD_IP` that the Deployment of the operator sets from `status.podIP`
  (a change of `config/manager`), `KUBERNETES_SERVICE_HOST`, and the `nameserver` lines of `/etc/resolv.conf`. An
  address that cannot be read is left out, and the check uses the others.
- **CP-191** is checked as CP-155 would have been: the function above and the one of the objects for joining are the
  only places that build objects for the workload cluster, and the test lists every object with the operator's field
  manager.

#### The konnectivity server (CP-170, CP-171, CP-174)

- **Step 2** of the pass also creates `<name>-konnectivity-server`, like `<name>-controller-manager`, with the common
  name `system:konnectivity-server`. It joins the list of expected names.
- **The Pod template of the API server** gets the sidecar `konnectivity-server` with the image of the table of the
  add-ons, an `emptyDir` for the socket that both containers mount, and the Secrets `<name>-apiserver-tls` and
  `<name>-konnectivity-server`. Its arguments: `--uds-name` in the shared directory, `--delete-existing-uds-file`,
  `--cluster-cert` and `--cluster-key` from `<name>-apiserver-tls`, `--mode=grpc`, `--server-port=0`,
  `--agent-port=8132`, `--admin-port` and `--health-port` on loopback ports, `--agent-namespace=kube-system`,
  `--agent-service-account=konnectivity-agent`, `--authentication-audience=system:konnectivity-server`,
  `--kubeconfig` from `<name>-konnectivity-server`, `--enable-lease-controller`, `--lease-namespace=kube-system`, the
  label of the Leases, `--server-count=1` (the agents count the Leases instead), and
  `--proxy-strategies=destHost,default`. It has a liveness probe on `/healthz` and no readiness probe, so that the
  readiness of the Pod stays the API server's (CP-171). It runs with the security settings of
  [The components](#the-components) and requests `10m` of CPU and `32Mi` of memory; #508 measured 8 MiB.
- **kube-apiserver** gets `--egress-selector-config-file` with an `EgressSelectorConfiguration` of
  `apiserver.k8s.io/v1beta1` that sends `cluster` over `GRPC` to the socket. The configuration is the same for every
  control plane, and holds no secret, but the operator has no permission on ConfigMaps of the management cluster, and
  this revision adds none. So it is the key `egress-selector-configuration.yaml` of a Secret `<name>-egress-selector`
  that the operator owns and keeps up to date, like the Deployments. It is one of the objects that run the
  components, which the specification counts among the objects with expected names without naming them, so CP-019
  does not hold it fixed, and a later release can change it.
- **The Service** gets the port `konnectivity` 8132 with the target port 8132 (CP-171).
- The change of the Pod template rolls the replicas of the API server once, after the update of the operator, as the
  changes of #515 do.

#### The conditions (CP-180 to CP-182)

The status step reads, with the client of the workload cluster and only while `Available` is `True`, the nodes, the
DaemonSets `kube-proxy` and `konnectivity-agent`, the Deployment `coredns`, and the Pods of `kube-system` with their
labels, and computes both conditions from them as the table says. A failed read leaves both conditions as they were
and is retried on the next pass, so a slow workload cluster does not make them flap. The pass already ends with a
requeue after ten seconds, which bounds CP-182.

#### Seams for tests of the revision of issue #513

- **envtest** reads the add-on objects in its own API server, as for the objects for joining, and plays the
  controllers of the workload cluster: it creates `Node` objects and writes the status of Pods, DaemonSets, and
  Deployments, to drive the conditions. `ManagementAddresses` is faked, so that a test puts an address inside a range.
- **The end-to-end test of the control plane** has no node. It runs a **stand-in agent** in a Pod of the management
  cluster: `proxy-agent` of the version of the table, with a token of `kube-system/konnectivity-agent` that the test
  requests with the audience `system:konnectivity-server`, connected to port 8132 of the Service, with the address of
  the stand-in kubelet of [the seams of M4](#seams-for-tests-of-m4) as its identifier. With it, the test asks the API
  server for the logs of the stand-in's Pod (CP-142 through the tunnel), for `pods/proxy` to a Pod object whose
  status the test sets to the address of an HTTP server Pod, for `services/proxy` to a Service whose EndpointSlice the
  test writes with that address, calls a validating webhook behind such a Service, and reads an APIService served by
  agnhost behind one. It then stops the stand-in agent and sees each request fail, which shows that they went through
  the tunnel and not straight to the addresses, which the API server could reach without it. A stand-in agent with a
  token of another ServiceAccount, or of another audience, is not accepted (CP-172). Scaling the control plane from
  two to three replicas while the stand-in agent is connected shows that it connects to the new server and that no
  replica was restarted (CP-174).
- **The end-to-end test of node pools** (issue #529) has real nodes and flannel, and claims what needs them: CP-162,
  the rest of CP-175 with the agents of the DaemonSet, and the conditions with nodes.

### The revision of issue #675

#### The API (CP-005, CP-006, CP-110 to CP-113, CP-200 to CP-202)

`api/v1alpha1/controlplane_types.go` gets a struct for the network settings, and the two ranges move into it with
their markers; the rule that they do not overlap moves from `ControlPlaneSpec` to the struct:

```go
// NetworkPlugin is the network plugin of a workload cluster.
// +kubebuilder:validation:Enum=Cilium;None
type NetworkPlugin string

const (
	NetworkPluginCilium NetworkPlugin = "Cilium"
	NetworkPluginNone   NetworkPlugin = "None"
)

// +kubebuilder:validation:XValidation:rule="<the rule of CP-111 on self.podCIDR and self.serviceCIDR>",message="spec.network.podCIDR overlaps spec.network.serviceCIDR",fieldPath=".podCIDR"
type ControlPlaneNetworkSpec struct {
	// +kubebuilder:validation:XValidation:rule="<the rule of CP-005>",message="spec.network.serviceCIDR must be an IPv4 network in CIDR notation with a prefix length from 12 to 28 and no bits set after the prefix"
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.network.serviceCIDR cannot be changed"
	ServiceCIDR string `json:"serviceCIDR"`
	// +kubebuilder:validation:XValidation:rule="<the rule of CP-110>",message="spec.network.podCIDR must be an IPv4 network in CIDR notation with a prefix length from 8 to 22 and no bits set after the prefix"
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.network.podCIDR cannot be changed"
	PodCIDR string `json:"podCIDR"`
	// Plugin says which network plugin the operator installs in the workload cluster: Cilium, or None, for a plugin
	// that the user installs. It cannot be changed. Added by #676.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.network.plugin cannot be changed"
	Plugin NetworkPlugin `json:"plugin"`
}

type ControlPlaneSpec struct {
	// ...
	Network ControlPlaneNetworkSpec `json:"network"`
}
```

The rules are those of today with the paths in their messages changed, so CP-005, CP-006, and CP-110 to CP-113 keep
their meaning. `spec.network` has no `omitempty`, so it is required, and so are its three fields; an object without
it is rejected with `spec.network` in the error. The enumeration and the rule name `spec.network.plugin` (CP-200,
CP-201), and all of them are in the CRD, which is CP-202. The `Cluster` kind can reuse the type `NetworkPlugin` for
its `spec.network.plugin` in #677, so that the two enumerations cannot drift apart (CLUSTER-011), and the Cluster
controller (`controllers/cluster/children.go`) writes `spec.network` of the `ControlPlane` from its own
`spec.network`. The CEL rules of `Cluster` that repeat those of a `ControlPlane` (CLUSTER-003, CLUSTER-011) keep their
own paths, which are already under `spec.network`.

The code reads `spec.Network.ServiceCIDR` and `spec.Network.PodCIDR` where it reads `spec.ServiceCIDR` and
`spec.PodCIDR` today: the certificates, the arguments of the components, the objects for joining, the add-on objects,
and the check of CP-163.

#### The objects of Cilium (CP-203, CP-207)

- **The sources.** `hack/cilium/values.yaml` holds the values of decision 95. A make target `cilium-manifests`, with
  `CILIUM_VERSION` and `CILIUM_CHART_SHA256` in the `Makefile` next to the other pinned versions, downloads
  `cilium-<version>.tgz` from `https://helm.cilium.io/` into `bin/`, checks its checksum, runs `helm template` of a
  pinned `helm` that the `Makefile` installs into `bin/` like its other tools, and writes
  `controllers/controlplane/cilium/manifests.yaml`. It also updates the list of retired add-on objects (decision 98).
  It is not part of `make manifests generate`, so the checks of every pull request need no network for it; the
  workflow `cilium-manifests` runs it only on the pull requests that change what it renders (decision 96).
- **The objects.** `controllers/controlplane/cilium.go` embeds the file with `go:embed`, and parses it once into
  `unstructured.Unstructured` objects, in the order of the file, which puts the Namespace before what is in it. Each
  becomes an apply configuration with `client.ApplyConfigurationFromUnstructured`, and is written by the existing
  `applyAddonObject`, after the add-on objects of kube-proxy and CoreDNS, with the same field manager and forcing
  ownership (CP-190). `recreateAddonObject` already covers an object whose immutable field differs, such as the
  selector of the DaemonSet. Nothing in the file depends on the cluster, so the operator changes nothing in it.
- **Only with `Cilium`.** `addonParameters` gets the network plugin, and `addonObjects` adds the objects of Cilium only
  for `Cilium` (CP-203, CP-204).
- **CP-207 needs no code.** The rendering already has the checksum of `cilium-config` in the annotation
  `cilium.io/cilium-configmap-checksum` of both Pod templates (decision 93), so a release with another configuration
  writes another Pod template in the same pass, and the DaemonSet and the Deployment replace their Pods. Writing the
  same file again changes nothing.
- **A unit test of the file**, without a cluster: it parses, it has exactly the 16 objects of CP-203 by kind,
  namespace, and name, every image is pinned by digest and is the one of the table of the add-ons, the keys of
  `cilium-config` that CP-203 names have their values, both Pod templates carry the checksum of the rendered
  `cilium-config`, and the RBAC rules are those of the table of permissions of the specification. A change of version
  that changes the permissions therefore fails this test until the specification is revised.

#### Retired add-on objects (CP-208)

- **The list.** `controllers/controlplane/retired-addons.yaml`, embedded like the rendering, lists objects by
  `apiVersion`, `kind`, `namespace`, `name`, and the network plugin they belong to, or none for the add-ons of every
  control plane. The make target appends the objects of Cilium that the new rendering lacks against the old one; a
  pull request that drops an add-on object built in Go adds its line by hand. No line is ever removed. Today the list is
  empty.
- **The deletion.** After the writes of a pass, for each entry of the list that belongs to every control plane or to
  the network plugin of the `ControlPlane` object, the operator gets the object, and when it exists and its
  `metadata.managedFields` has an entry of `kubernetesimal-controlplane-reconciler`, deletes it with its UID as a
  precondition, in the background. A `NotFound` is success. It runs where the writes run, so not while CP-163 applies
  or `Available` is `False`. A failed deletion is retried on the next pass, like a failed write.
- **The kinds** are those of the list, so the operator needs no discovery and lists nothing.

#### The conditions (CP-180, CP-181)

`addonsReady` gets the network plugin. With `Cilium`, after the check of kube-proxy and before the one of CoreDNS, it
finds the nodes without a ready Pod with the label `k8s-app=cilium`, and whether a Pod with the labels
`io.cilium/app=operator,name=cilium-operator` is ready, from the Pods of `kube-system` that it already lists, and
writes the message as for kube-proxy, with a second sentence about the Cilium operator when it is not ready. The hint
of `ClusterDNSNotReady` is kept for `None` only (decision 91). The operator reads no new kind.

#### What Cilium creates (CP-191, CP-209)

Nothing is built for them: the operator never names a kind of `cilium.io` and writes no CustomResourceDefinition. The
test of CP-191, which lists every object with the operator's field manager, allows the objects of Cilium, and checks
that no CustomResourceDefinition and no object of `cilium.io` is among them.

#### Seams for tests of the revision of issue #675

- **envtest** writes the objects of Cilium into its API server like the other add-on objects, and runs no Pod, so the
  test writes the status of the Pods of `cilium` and `cilium-operator` to drive `NetworkPluginNotReady`, as it does
  for kube-proxy. The embedded rendering and the list of retired objects are package variables, so that a test
  replaces them with a rendering in which `cilium-config` differs (CP-207) or an object is gone and listed (CP-208),
  and restarts the manager, as the test of CP-190 does for the version constant. A test creates a
  CustomResourceDefinition of `cilium.io` itself, as the Cilium operator would, for CP-209.
- **The end-to-end test of the control plane** has no node. It sets `spec.network.plugin: Cilium`, and claims nothing of
  Cilium: without a node the DaemonSet has no Pod and the Cilium operator cannot be scheduled, which `AddonsReady`
  reports as `NoNodes`.
- **The end-to-end test of node pools** (`TestNodePool`) and the conformance test (`TestConformance`) set
  `spec.network.plugin: Cilium` and install no plugin, and flannel leaves `test/e2e` and `hack/e2e` (decision 87).
  `TestNodePool` claims CP-205, CP-206, CP-209, CP-162, and the conditions with Cilium.

### The revision of issue #727

Everything is in `controllers/controlplane`, and the reconciler keeps its steps. No type, no field of the API, no
permission, and no seam changes.

#### The checksum of the configuration (CP-193)

- **The annotation.** `addons.go` gets a function that returns the SHA-256 checksum, in hexadecimal, of the data of a
  ConfigMap apply configuration: the keys in byte order, each with its value, in an encoding that cannot mix up two
  maps. The functions that build kube-proxy, CoreDNS (`addons.go`), and the agents (`tunnel.go`) set it as the
  annotation `kubernetesimal.kkohtaka.org/config-checksum` of the Pod template, from the same ConfigMap apply
  configuration that they return, so the two cannot differ. Cilium keeps the annotation of its chart,
  `cilium.io/cilium-configmap-checksum` (decision 93).
- **The order of the write.** `addonObjects` already returns the ConfigMap of an add-on before its DaemonSet or
  Deployment, and the rendering of Cilium has `cilium-config` before the DaemonSet and the Deployment. The pass stops
  at the first write that fails and starts again from the top on the next one, which is the order of decision 105. A
  unit test checks the order of the list, for the add-ons built in Go and for the rendering.
- **Nothing else changes in the write.** The apply is the one of CP-190, with the same field manager. A Pod template
  that is the same as before is an apply that changes nothing, so `metadata.generation` stays (CP-197).

#### One node at a time (CP-195, CP-196)

- The DaemonSets `kube-proxy` and `konnectivity-agent` get `updateStrategy.type: RollingUpdate` with
  `rollingUpdate.maxUnavailable: 1` and `rollingUpdate.maxSurge: 0` in their apply configurations. The Deployment
  `coredns` has `maxUnavailable: 1` already and keeps the default of `maxSurge`.
- `hack/cilium/values.yaml` gets the line of decision 108, `make cilium-manifests` renders again, and the unit test of
  the rendering also checks `maxUnavailable: 1` of the DaemonSet `cilium`. If issue #676 has not rendered yet when
  this revision is approved, it renders with the line, and nothing is rendered twice.
- CP-196 is what a DaemonSet does with these values: a Pod that is not available counts against `maxUnavailable`, so
  no further Pod is stopped. Nothing is built for it.

#### What is kept (CP-197)

Nothing is built. The test of CP-197 guards that the apply configurations of the add-ons never own the whole map of
the annotations of a Pod template.

#### Retired objects (CP-208)

The deletion of decision 98 skips an entry of the list whose kind is `Secret` or `PersistentVolumeClaim`, whatever its
API version says, and the unit test of the list says so. The list may hold objects for joining; the deletion treats
them as the entries that belong to every control plane. `docs/upgrade-effects.md` (UPG-050, issue #729) names a
skipped entry as left behind, once the file exists.

#### Seams for tests of the revision of issue #727

- **envtest** runs no Pod, so it shows the Pod template and not the replacement. The Corefile, the configuration of
  kube-proxy, and the kubeconfig of the agents are built by functions of the package; a test replaces a package
  variable that one of them reads, as the test of CP-190 does for the version constant, restarts the manager, and
  reads the ConfigMap and `metadata.generation` and the Pod template of the DaemonSet or the Deployment.
- **The end-to-end test of node pools** (`TestNodePool`, two nodes) shows the replacement on a running cluster,
  without a second build of the operator. It stops the operator (the Deployment scaled to zero), and gives the
  workload cluster the state that a release with another configuration would have left: with the administrator's
  kubeconfig it writes another value of one harmless field into `config.conf` of the ConfigMap `kube-proxy`, and
  another checksum into the annotation of the Pod template, and waits until both Pods of kube-proxy run with it. Then
  it starts the operator again. That is the case of a release that changes the configuration, seen from the workload
  cluster: the ConfigMap and the Pod template differ from what the running operator writes, and the Pods run with the
  other data. The test reads the configuration that kube-proxy runs with from its `/configz`, as issue #690 did.

### The revision of issue #794

#### The API (CP-230, CP-231, CP-240, CP-242)

`ControlPlaneSpec` gets `Encryption *ControlPlaneEncryption` with `RotationInterval *metav1.Duration` (default
`2160h`, and CEL rules for the bounds of CP-230) and `RotateKeysOlderThan *metav1.Time`, and `ControlPlaneStatus`
gets `Encryption *ControlPlaneEncryptionStatus` with the fields of CP-242. The condition type and its reasons are
constants of `api/v1alpha1`, and the printer column `Encrypted` is added. No webhook, and no transition rule: both
fields can be changed freely.

#### Packages

| Package | Change |
|---|---|
| `controllers/controlplane` | `encryption.go`: the Secret, the forms, and the steps, called from the reconciler before the Deployment of the API server is written. `encryption_worker.go`: the check and the rewrite, which take longer than a reconciliation, as one worker for each control plane, started and stopped by the reconciler like the probers of the etcd layer. `apiserver.go`: the volume and the two arguments. |
| `encryptionconfig` (new) | Builds and parses the `EncryptionConfiguration`, creates keys, gives and verifies their names, tells the form of a configuration, and computes its hash. No client. Unit tests only. |
| `apiserverclient` | `LoadedEncryptionConfig(ctx, address, serverName, tlsConfig)`: the hash that one Pod reports, read from the stream of `/metrics`. |
| `etcdclient` | `Values(ctx, address, tlsConfig, from, limit)`: one page of keys with the first bytes and the size of each value. The values themselves are dropped page by page. |
| `workloadclient` | A discovery client and a metadata client next to the typed one, from the same kubeconfig. |
| `controller/conditions` | Nothing new: the worker gets a field manager of its own, `EncryptionFieldManager`, for `status.encryption.lastCheckTime` and `staleValues`, and the reconciler writes the condition and the rest. |

#### The Secret and the steps (CP-210 to CP-217)

One pass of the reconciler, after the etcd client certificate of CP-015 exists:

1. **Read the Secret `encryption-config-<etcd>`,** only for the control plane that has the etcd cluster (CP-023).
   A control plane without replicas waits for a check first (CP-235). Not there: CP-235 decides whether one is
   created, with the owner reference of the `Etcd` object, or the control plane is held with `KeysMissing`. There
   and not owned: CP-238 or `NameConflict`. There and owned: parse it; not a form of CP-213, or a name that does
   not fit its key: `ConfigurationInvalid`; a needed key not in it: `KeysMissing`.
2. **Write the Deployment of the API server** with the volume and the arguments
   `--encryption-provider-config=<dir>/config.yaml` and `--encryption-provider-config-automatic-reload=true`. The
   Pod template names the Secret and never its contents, so no later step changes it (UPG-020).
3. **Ask every replica what it has loaded** (decision 133). The answer of each Pod is kept with the time, and the
   reconciler comes back every 15 seconds while it waits. No request is made while the Secret and the status agree
   and no step is in progress.
4. **Take at most one step,** when every replica has loaded the configuration of the Secret:
   - `ReadKey`: write `WriteKey`.
   - `WriteKey`: when the worker reports a check that passed and began after this form was loaded, write
     `Encrypted`. Otherwise tell the worker to check and rewrite.
   - `Encrypted`, a read key that was created later than the write key: when nothing of CP-247 holds, and CP-248
     asks for no backup or a complete backup names the key, move it to the front.
   - `Encrypted`, a rotation is due (CP-231), nothing of CP-247 holds, and the last check passed: create a key and
     add it as the last read key.
   - `Encrypted`, a read key that the last check found unused: add it to the annotation of the retired keys.
   - `Encrypted`, a retired key that no backup needs (CP-233): write the configuration without it.
   - `Encrypted`, no check since the write key or since the last restore: tell the worker to check and rewrite.
5. **Write the status** from what was read, never from what was intended: `writeKey` and `readKeys` are those of
   the configuration that every replica reported.

Every write of the Secret is an update with the `resourceVersion` that was read, of the whole `config.yaml`, so two
passes cannot each take a step. Before a write the new configuration is parsed again and compared with the form
that the step expects, and a step that removes a way of reading is refused unless the last check found no value
that needs it. A restart of the operator begins at 1 with nothing in memory, which is CP-217.

The Secret is created in the form `ReadKey` when the Deployment of the API server exists without the volume, and in
the form `WriteKey` when no Deployment exists (decision 135). A Secret that an earlier control plane of the same
`Etcd` object left is used in its form (decision 140). The deletion of a `ControlPlane` object does not touch it.

#### The check (CP-220, CP-235)

The worker reads `/registry/` in pages through the cluster Service of the `Etcd` object (decision 130), counts the
values by what they were written with, keeps the keys of the first ten stale values, and reports the counts, the
time at which it began, and the name of the restore that the `Etcd` object reported then. It sleeps after each
page for the time that the bytes of the page are worth at 4 MiB a second. A page that fails is asked for again
after ten seconds, and a check that cannot finish reports nothing.

The read before the first Secret (CP-235) is the same check with another question: whether any value begins with
`k8s:enc:`. It can stop at the first one that does.

#### The rewrite (CP-221, CP-222, CP-226)

The worker discovers the resources, leaves out those without `list` or `patch` and the subresources, and for each
lists the names and patches each object (decision 125), one request at a time. It keeps the first rejection of an
update for the message of the condition. `NotFound` and `Conflict` are no failures: the object is gone, or was
written by someone else, with the write key. The token bucket of decision 132 is charged after each answer. The
worker stops when the reconciler says that `Available` is not `True`, and starts again from the first resource
when it is.

A resource that appears twice in discovery is passed once: `events` of `events.k8s.io` is left out, by name, and
Events are patched through `v1` (decisions 164 and 165). The first draft passed them twice and expected the second
pass to store nothing, which the experiment of issue #820 showed to be wrong. "Stored nothing" is the
`resourceVersion` of the answer against the one of the list (decision 132).

#### Rotation, and the keys of backups (CP-232 to CP-234)

A rotation is three passes of step 4 with a reload between them, and then the worker. The reconciler watches the
`Etcd` object, as it does today, and from issue #748 on the `EtcdBackup` objects, by an index on `spec.etcdRef`.
Until the `EtcdBackup` kind exists, the list of backups is empty and nothing of CP-248 waits.

**When a rotation is due** is a pure function of the name of the write key, the two fields of the `spec`, and the
clock: `created + interval + offset`, where the offset is the interval times a fraction between 0 and 0.1 that is
taken from the fingerprint in the name of the key, or the time of `rotateKeysOlderThan` when that is later than
`created`, whichever is earlier. The reconciler asks to be called again at that time. The clock is the one of the
operator, a field of the reconciler that the tests replace.

**Retiring and removing a key** are two steps on purpose. The annotation is written first, in the same Secret as
the keys. Only in a later pass, and after reading the `EtcdBackup` objects from the API server and not from the
cache, is a retired key removed.

##### Why no key is dropped too early

What has to hold: when a key is removed from the Secret, no value of the etcd cluster and no value in the snapshot
of a backup that is kept was written with it, as far as the API server served that value.

1. **Live data.** The write key is never removed. A read key is retired only after a check that began after every
   replica had loaded the current write key found no value of it (CP-233). From that load on, no replica writes
   with the key, so the values that were written with it only get fewer, and a check that found none stays right
   until a restore puts older values back. A restore makes every key in use again (CP-234), and a restore is
   refused when the Secret lacks a key that its backup needs (BKP-051), so what a restore brings back can be read.
2. **A backup that started before the key was retired.** It read the Secret before the annotation named the key,
   so its list names the key (BKP-096), and the operator removes no key that a backup which has not ended or is
   complete names. Its snapshot may hold values of the key, and the key stays for as long as the backup is kept.
3. **A backup that started after the key was retired.** Its list does not name the key. Its snapshot is taken
   later than the check that retired the key, and no restore came between (a backup does not start during a
   restore, BKP-020, and a restore un-retires every key), so by 1 the snapshot holds no served value of the key.
4. **The race between the two.** The backup controller writes the list into the status of the `EtcdBackup`
   object and then reads the Secret again, from the API server. If a key of its list is retired or gone by then,
   it records the list anew. The control plane controller writes the annotation, and only then reads the backups,
   from the API server, before it removes the key. Either the backup's list was written before that read, and the
   key is kept by 2, or it was written after, and then the second read of the Secret came after the annotation,
   so the backup saw the key retired and is the backup of 3.
5. **A key that becomes the write key while a backup runs.** CP-247 holds it back while a backup has a Job. For
   what gets past it, between the recording of the list and the creation of the Job, the backup is complete only
   when the write key at the end is in its list (BKP-096). A write key is always the youngest key that was ever
   written with (CP-211, CP-213), so when the write key at the end was already in the Secret at the start, so was
   every key that was the write key in between.
6. **The file scan is not part of this.** It names keys in freed pages and old revisions, which the API server
   does not serve and a restore does not need.

The cost of 2: a key stays while any backup from before its retirement is kept. With scheduled backups that ends
when `keep` newer backups exist. A manual backup that is never deleted keeps its keys for good, which is what
"never dropped while a kept backup needs it" means.

##### The recovery bundle

The [plan of backups](../backup/plan.md#the-revision-of-issue-794) has it. For this controller it is a reader of
the Secret and nothing more: the control plane controller never encrypts to a recovery key and never reads a
bundle. CP-238 takes over a Secret that a user created from a bundle like any other copy.

#### When the keys are lost (CP-235 to CP-239)

Which keys a control plane needs comes from `status.encryption` and from the last check. A `ControlPlane` object
that was created again has no status, and the check before its first replica finds the values in etcd. The
operator never reads a key from a Pod: the user brings the Secret back.

For the user documentation (issue #751): how to make a recovery key (`age-keygen`), where to keep its private
half, how to check once that it opens a bundle, and how to bring the Secret back from the bundle of a backup
(`age --decrypt`, then `kubectl create -f -`). For an `Etcd` object without backups: how to keep a copy of the
Secret by hand, and that without one the cluster is lost with the Secret.

#### Seams for tests of the revision of issue #794

- **envtest** runs no Pod of an API server, so nothing loads a configuration there. The fake of
  `apiserverclient` answers for each address what a test tells it, the test creates the EndpointSlices that the
  management cluster would, and the fake of `etcdclient` serves values that the test put there. The fake of
  `workloadclient` records every patch with its time on a fake clock, and marks a value as written with the write
  key of the configuration that the Secret holds, as an API server would.
- **Unit tests** of `encryptionconfig` parse what they build with the types of `k8s.io/apiserver`, so that a
  configuration that the operator writes is one that `kube-apiserver` accepts.
- **End-to-end:** a program of the tests reads etcd as the scanner of the experiment did, with the client
  certificate of the `Etcd` object, and the client of UPG-022 runs through the steps.

### The revision of issue #850

- **The values.** `hack/cilium/values.yaml` gets the line of decision 170, with a comment that names CP-203 and
  decision 169, and `make cilium-manifests` renders `controllers/controlplane/cilium/manifests.yaml` again. The list
  of retired add-on objects does not change, because no object is gone.
- **No code of the controller changes.** The operator writes the new ConfigMap as CP-190 says, and the Pod templates
  of the DaemonSet `cilium` and of the Deployment `cilium-operator` change with it, because the rendering carries the
  checksum of the ConfigMap (CP-207, decision 93). The Pods are replaced one node at a time (CP-195). The Cilium
  operator is replaced too, although the key means nothing to it.
- **On a node,** the new agent writes the configuration of CNI again with `portmap` as the second plugin. From then
  on the container runtime calls `portmap` for every Pod that it creates and deletes on that node, and `portmap`
  writes and removes the rules of iptables of the host ports of that Pod. A Pod without a host port gets no rule.
- **The unit test of the rendering** (`controllers/controlplane/cilium_manifests_test.go`) and the envtest of CP-203
  (`test/envtest/addons/network_plugin_test.go`) get the key `cni-chaining-mode` next to `kube-proxy-replacement`.
  They fail until the rendering is the new one, so they are the tests that are committed first.
- **The end-to-end test of node pools** (`test/e2e/nodepool_cilium_test.go`) gets a check of host ports after the
  check of NetworkPolicies, on the two nodes it has. See
  [the tests](#how-each-requirement-of-the-revision-of-issue-850-is-tested).

### The revision of issue #739

In `api/v1alpha1/controlplane_types.go` and `controllers/controlplane`. No new package, no new client, no new
permission, and no new watch: the controller owns the objects that run the components and reads the EndpointSlices
of the Service of the API server already (CP-214).

- **The rules.** The marker `self == oldSelf` of `spec.version` goes. Three `XValidation` markers on the
  `ControlPlane` type take its place, in the shape of the rules of the `Etcd` type in `api/v1alpha1/etcd_types.go`,
  with the leading `v` cut off before the numbers are compared, `fieldPath=".spec.version"`, and a
  `messageExpression` that names `status.version`. Each begins with the clause that accepts an update which leaves
  `spec.version` as it is, so a write of the status is never rejected (CP-263). A `status.version` that is not of
  the form of CP-002 is treated as not set.
- **The types.** The condition type `VersionUpToDate` and its reasons are constants. No field is added.
- **What is observed.** One function reads, for each component, the version in the Pod template of the object that
  runs it and whether that object reports every replica as updated, ready, and of the right number; for the API
  server also whether the EndpointSlices still list an endpoint that is terminating; and the version in the workload
  cluster. It reads no Pod.
- **The plan of a change** is a pure function of `spec.version`, `status.version`, and what is observed. It returns
  the version that each of the three objects gets in this pass and the version for the workload cluster, by CP-264:
  a part is given `spec.version` when the parts before it, in the direction of the change, are done; otherwise it
  keeps the version that its Pod template has. Everything else of a Pod template is written as today, so a release
  that changes a template still reaches a component whose version is held back. `componentDeployment`,
  `apiServerDeployment`, the add-on writer (`addons.go`), and the writer of the objects for joining (`joining.go`)
  take the version from the plan in the place of `spec.Version`.
- **The version in the workload cluster** is `spec.version` when the plan allows it, and `status.version`
  otherwise, which is what the workload cluster was last told (CP-061), so an object that was deleted during a
  change is written again with the version that it had (CP-266). On a new control plane, before `status.version`
  exists, the plan allows `spec.version` as soon as every replica that counts runs it.
- **`status.version` and the condition** are computed in the status function of the reconciler, from the same
  observation. The time of `NotProgressing` is not kept by the operator: for a component it is the condition with
  which the object that runs it reports that it has not progressed within its deadline, which is ten minutes by
  default and is stored in the management cluster; for the version in the workload cluster and for an API server
  that is still stopping it is counted from the time at which the part before reported that it was complete, which
  that object stores too. So a restart of the operator changes nothing (CP-268).
- **Requeue.** While a change is in progress the reconciler returns a `RequeueError`, as it does while it waits for
  etcd, so that the time of CP-268 is noticed without an event of an object.
- **The upgrade of the operator.** The plan gives every component the version that its Pod template has when
  nothing changes, so the first pass of the new operator writes what the release before wrote (CP-274, UPG-020).

### The revision of issue #916

In `api/v1alpha1` and `api/v1beta1` (`controlplane_types.go`), `controllers/controlplane`, `k8s/service`, and
`workloadclient`. No new package, no new permission, and no new watch: the controller owns the Service already, so a
change of its status by an implementation of load balancers starts a pass.

- **The types.** `ControlPlaneSpec` gets `ExternalEndpoint *ExternalEndpoint`, and `ExternalEndpoint` has the one
  field `Host string`. The condition type, its reasons, and the reason of the event are constants.
- **The rules.** On `host`, one `XValidation` marker that accepts an IPv4 address that `isIP` and `ip(...).family()`
  accept and that is not unspecified, loopback, link-local, or multicast, or a name that
  `format.dns1123Subdomain()` accepts and whose last label is not made of digits. On the `spec`, a rule that
  compares `has(self.externalEndpoint)` with `has(oldSelf.externalEndpoint)`, and on the field `self == oldSelf`,
  both with `fieldPath=".spec.externalEndpoint"` and the message of CP-277. On the `spec`, a rule with
  `cidr(...).containsIP(...)` for CP-276, guarded so that a range that CP-005 or CP-110 rejects does not make it
  fail with another error.
- **The Service** (`reconcileEndpoint`, `k8s/service`). The type comes from the `spec`, and `k8s/service` gets an
  option for `spec.loadBalancerIP`. The helper updates only what its options set, so the labels, the annotations,
  the cluster address, and the node ports of the Service stay. Since the field never changes, the type never
  changes.
- **The endpoint.** `reconcileEndpoint` takes the host from the external endpoint when there is one, in the same
  pass that creates the Service, so the internal name is never written for such an object (CP-285).
- **The certificate** (`secrets.go`). The names and the addresses of the serving certificate get the host. The
  Secret is created once, after the field exists, so no certificate without the host is ever issued for such an
  object.
- **The administrator's kubeconfig** (`kubeconfig.go`) is built from `spec.controlPlaneEndpoint` as today.
- **The operator's own clients** (CP-281). A function returns the internal endpoint of a `ControlPlane` object from
  its name and its namespace. The check of `/readyz` and `/version` (`status.go`), the requests to the Pods of the
  API server (`encryption_report.go`), and the TLS configuration use it in the place of
  `spec.controlPlaneEndpoint`. `workloadclient` gets the server as an argument next to the Secret, sets it as the
  host of the configuration that it reads from the kubeconfig, and keeps its clients by Secret and server. Every
  caller passes the internal endpoint: the controller of control planes, and the controllers of `Cluster`,
  `WorkerNode`, and `ExternalNode`, which is what ADR 0025 decides for all of them
  ([what the other specifications need](#what-the-other-specifications-need-for-the-revision-of-issue-916)).
- **The API server** (`apiserver.go`). With an external endpoint the command gets
  `--endpoint-reconciler-type=none`. Without one the Pod template is byte for byte what it is today, so the first
  pass of the new operator rolls nothing (CP-279, UPG-020).
- **The EndpointSlice** (CP-282, CP-283). The writer of the objects for joining (`joining.go`) applies it with the
  field manager `kubernetesimal-controlplane-reconciler`, when there is an external endpoint and an address of the
  endpoint. The address is the host, or the first IPv4 address of `status.loadBalancer.ingress` of the Service,
  which the pass has read already. A pass that finds no address skips the object and deletes nothing.
- **The condition** (CP-286, CP-287) is computed in the status function from the `spec`, the Service that the pass
  read, and `Available`, and is applied with the other conditions of the reconciler. It is not computed at all for
  an object without an external endpoint, so such an object gets no entry. The event is recorded when the reason
  changes to one of the two, as the event of CP-103 is.
- **The add-ons and the objects for joining** take the endpoint from `spec.controlPlaneEndpoint` today
  (`joining.go`, `addons.go`, `tunnel.go`), so they name the external endpoint without a change.
- **A restart.** Every step reads the `spec`, which holds the external endpoint from the first moment, and every
  object is created in its final form. There is no step between two forms, so a new process has nothing to finish
  or to undo (CP-285).

## How each requirement is tested

"envtest" is a test that runs the reconciler against the API server of envtest with the seams above. "end-to-end" is
`TestControlPlane` in `test/e2e`, or for CP-024 `TestControlPlaneCertificateRotation`, which creates a control plane
of its own so that CI runs its wait for the certificate in a shard of its own, on the kind cluster with KubeVirt of
[ADR 0003](../../adr/0003-end-to-end-tests-on-hosted-runners.md), with an `Etcd` object of three members and the
etcd version `3.7.5` (D12, [What a control plane costs on the runner](#what-a-control-plane-costs-on-the-runner)) and
a `ControlPlane` object with two replicas and the version `v1.37.0`. Where both are named, each has a claiming test.

| Requirements | Test | Notes |
|---|---|---|
| CP-001 to CP-008 | envtest | Schema tests without a controller, which is CP-007. |
| CP-010 to CP-012 | envtest | The certificates and keys are parsed, and compared between two control planes and with the `Etcd` object. |
| CP-013, CP-014 | envtest | The certificate is verified against its authority, for each name and the address. |
| CP-015 | envtest | Verified against the authority of the test's `Etcd` object. The `Etcd` object and its Secrets are compared before and after. A real TLS handshake with client authentication accepts the certificate. |
| CP-016, CP-017 | envtest | The kubeconfig is loaded with client-go and its parts are verified. |
| CP-018 | envtest | The serial numbers of all certificates of two control planes are collected and compared. |
| CP-019 | envtest | Reads the Secrets, changes `spec.replicas`, restarts the manager, and reads them again. |
| CP-020 | envtest | Creates the `ControlPlane` object first, then the `Etcd` object without status, then makes it ready, and checks at each step which Secrets and Deployments exist. Then makes the `Etcd` object not ready and deletes it, and checks that the Deployments stay. |
| CP-021 | envtest and end-to-end | envtest checks the arguments and the mounted Secrets of the API server, and that the mounted authority has no private key. End to end, the control plane works at all only through that etcd cluster. |
| CP-022 | end-to-end | Creates a Namespace, reads its key from etcd with the client certificate of the `Etcd` object, deletes every Pod of the control plane, and reads the Namespace through the API server again. |
| CP-023 | envtest | Two `ControlPlane` objects on one `Etcd` object: the condition and its message, no Secret of CP-015 and no Deployment for the second, then deletes the first. A case with equal creation times uses the names. |
| CP-024 | envtest and end-to-end | envtest, with a validity of one minute: within one minute after the certificate becomes due, the Secret `<name>-apiserver-etcd-client` holds another certificate and key, signed by the etcd authority; also while the fake etcd reports the `Etcd` object not ready; and the Deployment of the API server keeps its `metadata.generation` and its Pod template. End to end, with `--etcd-certificate-validity=10m`: the Pods of the API server keep their UIDs and restart counts throughout, a Namespace is created in the workload cluster every few seconds without a failure, except for failures that `test/e2e/election` excuses as decision 76 of the etcd plan says, with the journals of etcd of the test of ETCD-195 and the ten seconds that the client waits, and once the replaced certificate has expired, etcd is restarted in every member and the API server still creates and reads an object. |
| CP-030 | envtest and end-to-end | envtest checks the image. End to end reads `/version`. |
| CP-031 | envtest and end-to-end | envtest checks that the API server is given the Secret of CP-013. End to end connects from a Pod with only the cluster authority. |
| CP-032 to CP-034 | end-to-end | Requests with `curl` and `kubectl` from a Pod of the management cluster. The certificate of another authority is made in the test. |
| CP-035 | envtest and end-to-end | envtest checks the argument. End to end reads the Service `kubernetes`. |
| CP-036 | envtest, end-to-end, and end-to-end of node pools | envtest checks the arguments of the issuer and of the URL, that the URL names no address and nothing of the Pod, and verifies the certificate of CP-013 for its host. End to end, a client with the token of a ServiceAccount and only the cluster authority reads the discovery document and the keys from each replica under the name of the URL, compares the keys with `<name>-sa`, and so checks the certificate each replica presents for that name. With nodes, a Pod with the `ca.crt` and the token of its ServiceAccount does the same through the Service `kubernetes`, at the `jwks_uri` that the document names. The conformance test of OIDC discovery is in the smoke list of `hack/conformance`. |
| CP-040 to CP-042 | end-to-end | Reads the ConfigMap, the ServiceAccount, a Pod that the test creates, and the Leases. envtest tests of the Deployments exist without a claim. |
| CP-050, CP-051, CP-055 | envtest | Reads the Service and the endpoint, then changes and removes the endpoint, and deletes the Service. |
| CP-052 | envtest | The kubeconfig is loaded with client-go, and its certificate is verified and its validity read. |
| CP-053 | end-to-end | A Pod with `kubectl` that mounts only the Secret `<name>-kubeconfig`. |
| CP-054 | envtest | Moves the clock to 186 days after the certificate was issued and waits for a new one, checks that the Deployments and the other Secrets did not change, and that the old certificate still verifies. A second case moves the clock past the expiry. That the API server accepts the old certificate follows from its validity, and is not tested against a running API server. |
| CP-060 to CP-065 | envtest | The fake client decides what the API server answers, and the test writes the status of the Deployments. The bounds are checked with the real intervals. |
| CP-066 | envtest | As ETCD-110: writes to `controlplanes/status` are denied for a while, and the status catches up afterwards. |
| CP-070, CP-071 | end-to-end | With two replicas, deletes one Pod of each component in turn while a client lists Namespaces once a second, and reads the Leases and the status. |
| CP-072 | envtest | Reads the Pod template of each Deployment. That a scheduler places the Pods on different nodes is not tested: the end-to-end cluster has one node, which shows the second half of the requirement. |
| CP-073, CP-074 | envtest | Lowers the ready replicas of a Deployment. Stops and starts the manager within the test and compares the Deployments, the Secrets, and the endpoint. |
| CP-080 | envtest | Changes `spec.replicas` up and down and reads the Deployments. That ready replicas are kept is the rolling update of the management cluster, and is seen end to end only through CP-070. |
| CP-090 to CP-092 | envtest | Holds a Deployment, the Service, and a Secret with a finalizer of the test, so that the deletion stops at known steps, and checks at each stop what is left. One case has no `Etcd` object, and one has a fake client that never answers. |
| CP-100 to CP-104 | envtest | Creates an object with an expected name before the operator does, for each Secret, the Service, and a Deployment, as the tests of ETCD-100 to ETCD-104 do. |
| CP-110 to CP-113 | envtest | Schema tests without a controller, which is CP-113. CP-111 covers a range inside the other, the other way round, equal ranges, and two that touch without overlapping. |
| CP-114 | envtest and end-to-end | envtest checks the arguments of the controller manager. End to end creates three `Node` objects and reads their ranges, deletes one, and creates another. |
| CP-120, CP-121 | envtest and end-to-end | envtest checks the argument of the API server. End to end makes a self subject review with a bootstrap token, and requests with each kind of token of CP-121. |
| CP-122 | envtest and end-to-end | envtest checks the argument of the controller manager. End to end verifies the signature, then deletes the token and waits for its key to go. A token with a short `expiration` shows the expiry. Until #517 writes `cluster-info`, the test creates it when it is missing. |
| CP-123 | end-to-end | A bootstrap token that expires in one minute is gone two minutes after it expires. One without `expiration` stays. |
| CP-130 | envtest and end-to-end | envtest checks the arguments and the mounted key. End to end approves one request of each signer, checks the certificate against the cluster authority, its subject, key, and validity, and one request with `expirationSeconds`. A request that is not approved, and one that is denied, stay without a certificate. |
| CP-131 | end-to-end | The client certificate of a kubelet requested with a bootstrap token of the joining group, then its renewal with the certificate that came out, are approved and signed without the test approving them. A request of each other signer, one with a bootstrap token outside the joining group, and one by a node for another node's name stay unapproved. |
| CP-132 | envtest | Reads the Pod templates of the three Deployments: the Secrets and the keys they mount, and no key in an argument or an environment variable. Checks that nothing of CP-150 to CP-153 holds a private key. That no virtual machine gets a key follows from the operator creating none for the control plane. Replaces the envtest of decision 27. |
| CP-133 | envtest and end-to-end | envtest checks the argument and the mounted key. End to end creates the Secret, verifies its token with the public key of `<name>-sa`, and lists something with it through every replica. |
| CP-140, CP-141 | envtest | As CP-014, and the Secret is added to the tests of CP-018, CP-019, CP-090, CP-091, and CP-100 to CP-104, and to the check that it does not wait for the `Etcd` object. |
| CP-142 | envtest and end-to-end | envtest checks the arguments of the API server. End to end with the stand-in kubelet of [the seams](#seams-for-tests-of-m4). |
| CP-150 to CP-153 | envtest and end-to-end | envtest reads the objects in its own API server and compares them field by field, and parses the kubeconfig and the two documents. End to end reads `cluster-info` without credentials and the list of ConfigMaps of `kube-public` with 403, and runs `kubeadm join --dry-run`. |
| CP-154 | envtest | Writes the status fake so that `Available` is `False` and checks that nothing is written, then `True` and checks the bound. Deletes an object, changes a field for joining, adds a key and a label, and creates one object before the operator. |
| CP-191 | envtest and end-to-end | Lists every object of every kind of the workload cluster and checks the managed fields of the field manager. #517 claims it with the objects for joining, and #518 and #519 extend the list of objects the test allows with the add-on objects they add. #676 adds the objects of Cilium, and checks that no CustomResourceDefinition and no object of `cilium.io` has an entry of the field manager, in envtest with one that the test creates, and with nodes in `TestNodePool`. |
| CP-156 | envtest | Deletes a `ControlPlane` object with a fake `WorkloadClients` that fails every call, and with the objects for joining in place, and checks that the deletion completes and the objects stay. |
| CP-160, CP-161 | envtest | Reads the add-on objects in the API server of envtest and compares the fields that the requirements name: images and versions, the network of the node, tolerations, the mode, `clusterCIDR`, that `iptables.minSyncPeriod` is not set (decision 83), the server and the authority of the kubeconfig, the Service and its address and ports, the Corefile parsed into its zones and its `forward`, and the RBAC objects. What kube-proxy and CoreDNS do with them is CP-162. |
| CP-162 | end-to-end of node pools (#529) | With two nodes and, from #676 on, Cilium of the operator instead of flannel: a client Pod on one node reaches an agnhost Service, with TCP and UDP, served from both nodes, resolves the names of the requirement, an external name that the node resolves, and calls `https://kubernetes.default.svc` with its ServiceAccount. Until #529, the pull request of #518 does the same by hand on the local dev machine and says so. |
| CP-163 | envtest | The fake `ManagementAddresses` returns an address inside `spec.serviceCIDR`, then inside `spec.podCIDR`: no add-on object is written, the objects for joining are, and the condition says which. An add-on object written before stays as it is. Then the address moves out, and the objects come within the bound. |
| CP-170 | envtest | As CP-016 with the common name of CP-170, and the Secret is added to the tests of CP-018, CP-019, CP-090, CP-091, and CP-100 to CP-104, and to the check that it does not wait for the `Etcd` object. |
| CP-171 | envtest and end-to-end | envtest reads the Pod template of the API server: the sidecar and its image, its arguments, the egress configuration, that the sidecar has no readiness probe, and the port of the Service. End to end connects to port 8132 under the endpoint name and verifies the certificate, and with the stand-in agent shows that the connections of CP-175 go through the tunnel. |
| CP-172 | envtest and end-to-end | envtest compares the RBAC objects. End to end, a stand-in agent with a token of `kube-system/konnectivity-agent` and the audience is accepted, and one with another ServiceAccount, another audience, or no token is not. |
| CP-173 | envtest and end-to-end of node pools (#529) | envtest compares the DaemonSet, its arguments, the projected token, the probe, and the RBAC objects. With nodes, the Pod of the agent on each node is ready, and is not ready while the servers are scaled away. |
| CP-174 | end-to-end | With the stand-in agent connected, scales the control plane from two to three replicas and back. The stand-in is connected to every server within the bound, as the metrics of the servers and the requests through each replica show, and the Pods of the API server that were ready are the same Pods. |
| CP-175 | end-to-end, and end-to-end of node pools (#529) | With the stand-in agent: the logs of a Pod on the stand-in kubelet, `pods/proxy`, `services/proxy`, a validating webhook that denies, and an APIService served by agnhost, each through both replicas, then each fails once the stand-in stops. The webhook and the APIService are reached through Services of the type `ClusterIP` without a selector, with an EndpointSlice that names a Pod of the management cluster. With nodes: the same against real Pods and kubelets on two nodes. |
| CP-176 | envtest, end-to-end, and end-to-end of node pools | envtest reads `--enable-aggregator-routing=true` in the arguments of the API server. End to end with the stand-in agent: the webhook and the APIService of CP-175 are reached at the address of their endpoint, although nothing answers the address of their Services, which have no selector and no kube-proxy behind them; once the endpoints are marked as not ready, a call to the webhook through each replica fails with `no endpoints available for service`, the API of the APIService answers 503, and the APIService is `Available` `False`; once they are ready again, both are reached again, also after their Services change to the types `NodePort` and `LoadBalancer`. End to end of node pools: the webhook and the APIService of CP-175 are reached behind Services with a selector. The known limitation of `ExternalName` is not claimed by a test; it was measured by hand on #666 and #707. |
| CP-180, CP-181 | envtest, and end-to-end of node pools | Drives every row of the table with `Node` objects and the status of Pods, DaemonSets, and the Deployment, written by the test, and checks the reason, the order of the rows, and the message, including the waiting reason of a container and the limit of ten nodes. From #676 on: `NetworkPluginNotReady` with `Cilium`, for a node without a ready Pod of `cilium` and for a Cilium operator that is not ready, with the message of each; its place between `KubeProxyNotReady` and `ClusterDNSNotReady`; that it never appears with `None`; and that the hint of a missing plugin is in the message of `ClusterDNSNotReady` with `None` and not with `Cilium`. With nodes and Cilium, `AddonsReady` becomes `True` without the test installing anything. |
| CP-182 | envtest | Measures the bound of one minute after a change of the status of a Pod, and the bound of CP-065 after the fake makes `Available` `False`. |
| CP-190 | envtest | As CP-154: nothing is written while `Available` is `False`; then the add-on objects come within the bound; a deleted object and a changed field of the add-ons come back; a label of another manager stays; an object created before the operator is taken over. A test that changes the version constant and restarts the manager sees the new form. |
| CP-192 | envtest | As CP-156, with the add-on objects in place. |
| CP-200 to CP-202 | envtest | Schema tests without a controller, which is CP-202: no field, an empty value, `cilium` in lower case, `Flannel`, and a change from each value to the other are rejected with the field in the error; `Cilium` and `None` are accepted, and an update that keeps the value is too. |
| CP-203 | envtest, and the unit test of the rendering | envtest with `Cilium`: the 16 objects of CP-203 exist in the API server of envtest within the bound of CP-190, with the images, the keys of `cilium-config`, the replicas, the network of the node, and the tolerations that the requirement names, and the RBAC rules of the table of permissions; a deleted object and a changed field come back, as for CP-190; the add-on objects of kube-proxy, CoreDNS, and the agents are those of a control plane with `None`. The unit test checks the embedded file against the same lists. That the objects work is CP-205. |
| CP-204 | envtest | With `None`, the add-on objects are exactly those of CP-160, CP-161, CP-172, and CP-173, and none of the 16 objects of CP-203 exists, also after the operator restarts and the bound of CP-190 has passed. A `cilium-config` that the test creates itself, without the field manager, is left as it is. Only envtest, by decision 87. |
| CP-205 | end-to-end of node pools | With two nodes and Cilium: both nodes become `Ready` without the test installing a plugin; two agnhost Pods on different nodes have addresses inside the ranges of their nodes; each reaches the other at its address; a Pod reaches an HTTP server Pod of the management cluster, which reports the address of the node as the client. Then CP-162 as its row says. |
| CP-206 | end-to-end of node pools | With two nodes and Cilium: a NetworkPolicy that selects a server Pod and allows ingress only from Pods with a label; a client without the label on each node is refused or times out within a few seconds, and a client with the label on each node is answered; the policy is created and changed while the clients run, and the bound of one minute is measured. No agent is replaced during the test, so the exception and that a NetworkPolicy which exists stays enforced while an agent is replaced are not shown by it: the experiment of issue #728 saw both, and `TestOperatorUpgrade` (issue #731) can show them when a release changes Cilium (decision 162). |
| CP-207 | envtest | Replaces the embedded rendering with one in which a key of `cilium-config` differs, as the make target would render it, and restarts the manager: within the bound of CP-190 the ConfigMap has the new key, and the Pod templates of the DaemonSet `cilium` and the Deployment `cilium-operator` have a new checksum, so their `metadata.generation` grows. Then a field of `cilium-config` changed by the test is put back, and neither Pod template nor `metadata.generation` changes. That the Pods are replaced is what a DaemonSet and a Deployment do with a new Pod template, and is not tested with nodes. |
| CP-208 | envtest | Writes an object with the operator's field manager, and another one of a listed name without it, replaces the list of retired objects with both, and restarts the manager: the first is gone within the bound, the second stays. With `None`, a listed object of Cilium with the field manager stays. While the fake `ManagementAddresses` puts an address in a range, and while `Available` is `False`, nothing is deleted. For the revision of issue #727: a listed Secret with the field manager stays, and a listed object for joining with the field manager, such as a ClusterRoleBinding, is gone. |
| CP-193 | envtest, and end-to-end of node pools | envtest, for each of kube-proxy, CoreDNS, and the agents: replaces what the operator writes into the ConfigMap, restarts the manager, and within the bound of CP-190 the ConfigMap has the new data, the Pod template has another checksum, and `metadata.generation` of the DaemonSet or the Deployment grew by one; the two other add-ons keep their generation. Then the test changes a key of the ConfigMap itself: the data come back, and neither the Pod template nor `metadata.generation` changes. A unit test shows that the ConfigMap comes before the object that reads it. End-to-end: after the operator starts again over the state of [the seam](#seams-for-tests-of-the-revision-of-issue-727), both Pods of kube-proxy are replaced and their `/configz` reports the value that the operator writes. |
| CP-194 | end-to-end of node pools | In the same test: within 15 minutes after the operator writes, each of the two nodes has one Pod of `kube-proxy`, created from the new Pod template (`controller-revision-hash`), ready, and reporting the new value, and no other Pod of the DaemonSet is left; nobody restarts anything. The operator is restarted once while the Pods are replaced, and the replacement completes. Shown for kube-proxy with two nodes only; ten nodes, CoreDNS, the agents, and Cilium are not run (see [Not verified](#not-verified-by-the-revision-of-issue-727)). `TestOperatorUpgrade` (UPG-033) shows them when a release changes them. |
| CP-195 | envtest, and end-to-end of node pools | envtest reads the fields: `maxUnavailable: 1` and `maxSurge: 0` of the three DaemonSets (with `Cilium`, of `cilium` too, also in the unit test of the rendering) and `maxUnavailable: 1` of `coredns`, and that a change of one of them by the test is put back. End-to-end: a watch on the Pods of `kube-proxy` during the replacement of CP-194 never sees both nodes without a ready Pod, and sees the new Pod of a node only after the old one is gone. |
| CP-196 | envtest for the fields, as CP-195 | That a Pod which does not become ready stops the replacement is what a DaemonSet of Kubernetes does with `maxUnavailable: 1`. No test breaks an add-on on a node to show it: it would need an image or a configuration that fails on one node only. The review of the pull request of #690 checks the fields. If the owner wants it shown, an end-to-end test can stop the kubelet of one node during the replacement, which costs a node of the shard. |
| CP-197 | envtest, and end-to-end of node pools | envtest: `metadata.generation` of every DaemonSet and Deployment of the add-ons is the same after ten passes and after a restart of the manager; a test sets `kubectl.kubernetes.io/restartedAt` in each Pod template under another field manager, and it is still there, with the same value, after a pass, after a restart of the manager, and after a change of the configuration as in CP-193, which changes the generation once and not twice. End-to-end: the test of CP-194 sets the annotation on `kube-proxy` before it stops the operator, and finds it afterwards. |
| CP-209 | envtest, and end-to-end of node pools | envtest creates a CustomResourceDefinition `ciliumnodes.cilium.io` and an object of its kind, replaces the rendering with another version, restarts the manager, and deletes the `ControlPlane` object: both stay, and neither has an entry of the field manager. With nodes and Cilium: once the Pods of `cilium` are ready, the CustomResourceDefinitions of `cilium.io` exist, and none of them and none of the CiliumNodes has an entry of the field manager. |

The preconditions under "Background" of the specification are not verified automatically. The end-to-end test
collects the logs of the Pods of the components when it fails.

## Order of work

Each step is one pull request and one issue of M3, leaves all tests passing, writes its tests first, and comes with
a change file where users can notice it. The specification stays `approved` until the last step.

1. **The kind (#439).** The types, the CRD, and the schema tests of CP-001 to CP-008. No controller. API change.
2. **The `pki` package (#440).** The functions listed above, with unit tests. No requirement. `skip-changelog`.
3. **Authorities and keys (#441).** The reconciler with steps 1 and 2 of the pass. CP-010 to CP-014 and CP-016 to
   CP-019. Permission change: `controlplanes`, their status and finalizers.
4. **Waiting for etcd (#442).** Steps 5 to 7. CP-015, CP-020, CP-023. The condition `Available` exists from here on
   with the reasons `EtcdInUse` and `WaitingForEtcd`, and is completed in step 7 below.
5. **The API server (#443).** Its Deployment, the Service, and the endpoint. CP-021, CP-030, CP-031, CP-035, CP-050,
   CP-051, CP-055 in envtest. Permission change: `deployments` of `apps`.
6. **The controller manager and the scheduler (#444).** CP-072, and the Deployments that CP-040 to CP-042 need.
7. **The kubeconfig and the status (#445).** CP-052, CP-060 to CP-066, CP-073, CP-074, CP-080.
8. **Deleting, and objects that are not owned (#446).** CP-090 to CP-092, CP-100 to CP-104.
9. **End to end (#447).** CP-053, and the end-to-end claims of CP-021, CP-022, CP-030 to CP-035, and CP-040 to
   CP-042. First exit criterion of M3.
10. **Losing a replica, end to end (#448).** CP-070, CP-071. Second exit criterion of M3.
11. **Renewal (#449).** CP-054.
12. **Done (#450).** `status: implemented`, the README, a sample, and the roadmap.

Steps 1 and 2 do not depend on each other. Step 11 depends on step 7 only. Until step 8, a `ControlPlane` object
that is deleted leaves its objects to the garbage collector, which is why the change files before it say that the
kind is not ready for use.

## Order of work for M4

Each step is one pull request and one issue of the breakdown of M4 (#495), leaves all tests passing, writes its
tests first, and comes with a change file where users can notice it. The specification stays `approved` until the
last step of M4 that touches it, and then becomes `implemented` again.

1. **The client certificate for kubelets in `pki` (#514).** The unit test of
   [The `pki` package](#the-pki-package-cp-140). No requirement is claimed. `skip-changelog`.
2. **The API server and the controller manager serve joining nodes (#515),** after step 1. The Secret of CP-140,
   the arguments and the mounts of the API server and the controller manager. Claims CP-120 to CP-123, CP-130,
   CP-132, CP-133, and CP-140 to CP-142, in envtest and in `TestControlPlane`. Replaces the envtest of decision 27 by
   the one of CP-132. CP-131 needs the bindings of step 4, so its test comes with step 4. A change file.
3. **The Pod network range (#516),** after the specification is merged, in parallel with steps 1 and 2. The field,
   its rules, the arguments of the controller manager for node ranges, and `spec.podCIDR` in the sample, the README,
   and the tests. Claims CP-110 to CP-114. API change, recorded in `docs/api-breaking-changes.md` as
   [API changes](spec.md#the-revision-of-m4-specpodcidr) says. A change file that tells users of builds of `main` to
   delete and create their `ControlPlane` objects again. Steps 2 and 3 both change the arguments of the controller
   manager: whichever is merged second rebases on the other.
4. **The objects that `kubeadm join` reads (#517),** after step 2. The seam `WorkloadClients`, the objects for
   joining, and step 10 of the pass. Claims CP-131 and CP-150 to CP-156, and `kubeadm join --dry-run` in
   `TestControlPlane`. Its pull request also joins a node by hand, with the node image of #476 on the local dev
   machine, and says so. A change file. After this step, every requirement of the revision of M4 is claimed and
   the specification is `implemented`, unless the revision of issue #513 has made it `approved` again. It claims
   CP-191, which replaces CP-155, for the objects for joining.

The revision of issue #513 adds these steps. They start after #517, whose seam `WorkloadClients` and step 10 they
extend:

5. **kube-proxy and cluster DNS (#518),** after step 4. The add-on objects of kube-proxy and CoreDNS, the seam
   `ManagementAddresses` and the variable `POD_IP` of the operator's Deployment, and the condition `AddonsReady`.
   Claims CP-160, CP-161, CP-163, CP-190 and CP-192 for these objects, CP-180 to CP-182 for `AddonsReady`, and extends
   the test of CP-191. Its pull request joins two nodes by hand with flannel on the local dev machine and shows
   CP-162. A change file: the operator now installs kube-proxy and CoreDNS, and a deployment manifest changes.
6. **The tunnel (#519),** after step 4, in parallel with step 5. One or two pull requests:
   1. The server side: the Secret of CP-170, the sidecar, the egress configuration, and the port of the Service.
      Claims CP-170 and CP-171. Once this is merged, every connection of the API server into the workload cluster
      needs an agent, and `kubectl logs` and `exec` fail until the next step, so the two are merged in the same
      release.
   2. The agents: their add-on objects, the identity of the servers in the workload cluster, and the condition
      `TunnelReady`. Claims CP-172 to CP-175 with the stand-in agent in `TestControlPlane`, and CP-180 to CP-182,
      CP-190, and CP-192 for these objects.
   A change file, which lists the new permissions in the workload cluster. Steps 5 and 6 both extend step 10, the
   status, and the test of CP-191: whichever is merged second rebases on the other.
7. **With nodes (#529),** the end-to-end test of node pools claims CP-162, CP-173, and CP-175 with real nodes and
   flannel. After it, every requirement of both revisions of M4 is claimed, and the specification is `implemented`.

The version of D16 (decision 43) moves when the end-to-end tests first boot a node image, in the end-to-end test of
node pools (issue #529): `controlPlaneVersion` of `test/e2e` becomes the version in the tag of that image, for
`TestControlPlane` too, and the specification needs no change for it.

## What a control plane costs on the runner

Issue #438 started the three components by hand, with two replicas each, as Deployments with the names, the
Secrets, the arguments, the probes, and the security settings of this plan, on the cluster of the end-to-end job:
[`hack/e2e/controlplane-probe.sh`](https://github.com/kkohtaka/kubernetesimal/blob/456dbf2ede517ed814a43f63ab3eaddb0ea29925/hack/e2e/controlplane-probe.sh) and
[`hack/e2e/controlplane-probe.yaml`](https://github.com/kkohtaka/kubernetesimal/blob/456dbf2ede517ed814a43f63ab3eaddb0ea29925/hack/e2e/controlplane-probe.yaml), run by the workflow
[`control-plane-probe`](https://github.com/kkohtaka/kubernetesimal/blob/456dbf2ede517ed814a43f63ab3eaddb0ea29925/.github/workflows/control-plane-probe.yaml). They were removed after the measurement; the links
point to the last commit that has them.
The numbers are from its run of 2026-12-19 on `ubuntu-24.04` hosted runners (4 CPUs, 16 GB), one job per row.
Memory is the working set and CPU the usage in cores, as the kubelet reports them, sampled every five seconds.

| etcd | Members | `Etcd` ready | `kubectl get namespaces` succeeds | All six replicas ready | Whole job |
|---|---|---|---|---|---|
| `3.7.5` | 1 | 47 s | 8 s | 15 s | 14 min |
| `3.7.5` | 3 | 42 s | 7 s | 15 s | 13 min |
| `3.5.1` | 1 | 41 s | 11 s | 19 s | 15 min |

The times of the control plane count from the apply of the Deployments, with the images not yet pulled. The client
is a Pod with only the administrator's kubeconfig. The whole job includes two minutes of waiting and four minutes of
sampling.

A running control plane, for three minutes from 30 seconds after all replicas were ready (etcd `3.7.5`, one member;
the other two jobs differ by less than 7 MiB per component):

| Pods | Memory, sum of the replicas | Memory, largest replica | CPU, sum of the replicas | CPU, largest replica |
|---|---|---|---|---|
| kube-apiserver (2) | 382 MiB | 195 MiB | 0.03 | 0.02 |
| kube-controller-manager (2) | 60 MiB | 45 MiB | 0.01 | 0.01 |
| kube-scheduler (2) | 38 MiB | 20 MiB | 0.00 | 0.00 |
| etcd virtual machines, one member | 646 MiB | | 0.05 | |
| etcd virtual machines, three members | 1936 MiB | 675 MiB | 0.20 | 0.09 |
| Whole node, one member | 3.7 GiB, 11.8 GiB available | | 0.37 | |
| Whole node, three members | 5.2 GiB, 10.1 GiB available | | 0.51 | |

While the replicas start, the node uses up to 2.2 cores, for less than 20 seconds. The samples are too far apart to
show the peak of a single component.

What follows from the numbers:

- **The requests of the Deployments** are, per replica, `100m` of CPU and `256Mi` of memory for the API server, `20m`
  and `64Mi` for the controller manager, and `10m` and `32Mi` for the scheduler: the largest replica of a running
  control plane, rounded up with room. The start uses more CPU for a few seconds, which the node has. There are no limits: a limit on memory would end an API server that holds a
  larger watch cache, and the plan has no requirement that needs one.
- **The etcd version.** Kubernetes `v1.37.0` is released with etcd `3.7.0` (`build/dependencies.yaml`, and
  `DefaultEtcdVersion` of kubeadm), and the oldest etcd that its kubeadm accepts is `3.5.24`
  (`MinExternalEtcdVersion`). The etcd layer, with etcdadm `0.1.5`, installs `3.7.5`: the member answers `/version`
  with `"etcdserver":"3.7.5"`, with one member and with three. The default of `spec.version`, `3.5.1`, is older than
  what Kubernetes supports. The API server still starts on it and passes the checks above, but it logs about 300
  times in three minutes that it cannot serve a read that must be consistent (`Too large resource version`), which it
  does not on `3.7.5`. The end-to-end test sets `3.7.5`, and the default of `spec.version` stays as it is: changing
  it is a change of the etcd layer, which D1 leaves alone.
- **The end-to-end job stays under its 60 minutes.** It takes 23 to 25 minutes today, and the cluster, the operator,
  and the boot image are already there for the new test. Its `Etcd` object is ready in less than a minute, and
  settled after the 90 seconds that the tests of etcd wait. Its control plane is ready in less than half a minute.
  With the replacement of all Pods for CP-022, the losses of CP-070 and CP-071, and the deletion, the test is
  estimated at 10 minutes, so the job takes about 35 minutes.
- **The test uses three etcd members (D12).** Three members cost 1.3 GiB more memory than one and no time, and leave
  more than 10 GiB of the runner free. The tests of etcd clusters have finished and deleted their clusters before the
  test of the control plane starts, so the two do not add up.
- **The controller manager restarts twice when the Deployments start together.** It exits while the API server does
  not answer yet (`unable to load configmap based request-header-client-ca-file`), and the restarts of its Pods are
  what it takes until all replicas are ready. The scheduler waits without exiting. Nothing in the specification
  depends on it, and the operator creates the three Deployments in the same pass, as planned.

## Risks

The risks of the revision of issue #727 come first, then those of the revision of issue #675.

- **A release restarts an add-on on every node of every cluster.** That is the decision (103), and a faulty
  configuration now reaches running Pods instead of waiting for a restart. One node at a time limits it: a Pod that
  does not become ready stops the replacement at the first node (CP-196), and the conditions name that node.
- **One broken node holds back a configuration.** While a node is not ready, the other nodes keep the old
  configuration (CP-196), and nothing but the conditions says so. A report of a replacement that does not finish
  would be a new condition or reason, which is an API change that nobody asked for.
- **Issue #676 and issue #690 change the same files,** and the rendering of Cilium changes by one value (decision
  108). #690 comes after #676, and renders again.
- **The end-to-end test stops the operator of the whole test cluster,** so it cannot run next to tests that need the
  operator. It runs inside `TestNodePool`, whose shard has no other test at that time.


- **The permissions of a new version of Cilium.** Each minor version of Cilium may add rules to its ClusterRoles. The
  unit test of the rendering compares them with the table of the specification, so a pull request that moves Cilium
  and changes a permission fails until the specification is revised, and the owner reviews the new rules there.
- **A Cilium that does not fit the nodes of the tests.** The nodes of `TestNodePool` have 2 GiB, and the experiment
  measured about 180 to 260 MiB more for Cilium. If the nodes run out of memory, #676 reports it with the measurement
  instead of raising the size in passing, because the size of a node is a choice of the node pools.
- **A fight over a field.** The Cilium operator patches annotations of `cilium-config`, and an annotation that the
  rendering also sets would be taken back by the operator on every pass, with a new checksum each time if it were in
  the data. The rendering sets no annotation on `cilium-config`, and the envtest of CP-207 shows that writing the same
  file twice changes nothing.
- **Deleting what a user owns.** CP-208 deletes only listed objects that carry the operator's field manager. A user
  who created an object of a listed name after the operator took it over (CP-190) has the field manager on it, and
  loses it on the next release that retires it. That is the rule of CP-190 for add-on objects, and the Background
  already asks users not to change them.
- **Kubernetes outside the range of Cilium.** Accepted by the owner (decision 86). If the full conformance run fails
  with a new Kubernetes minor because of Cilium, that minor waits, as the run is the gate.

The risks of the revision of issue #513 follow.

- **Counting servers through Leases (decision 68)** was not run in #508, which used `--server-count`. If the agents of
  `v0.37.3` do not connect to a new server within the bound of CP-174, or the servers cannot keep their Leases through
  the endpoint, the fallback is `--server-count` set to `spec.replicas`, which restarts the API servers when
  `spec.replicas` changes. That breaks CP-080, so #519 reports it and stops instead of choosing it.
- **The stand-in agent.** CP-171 to CP-175 are tested in `TestControlPlane` with an agent in a Pod of the management
  cluster. If the API server refuses `pods/proxy` to a Pod whose status the test wrote, or the webhook and the
  APIService need more than a Service with a hand-written EndpointSlice, those parts move to #529.
- **Requests that bypass the tunnel.** The addresses of the stand-in are in the Pod network of the management
  cluster, which the API server could reach without the tunnel. The test tells the two apart only by stopping the
  stand-in agent. If a request still succeeds then, the egress configuration does not cover it, which is a failure of
  CP-171, not of the test.
- **Agents that are not created.** A webhook of the workload cluster that blocks the Pods of `kube-system` keeps the
  agents from being created while no agent is connected. The specification makes it a precondition; the condition
  `TunnelReady` then says that a node has no Pod of the agent, but not why. The events of the DaemonSet say why, and
  a later revision can carry them into the message.
- **The tests of M3 that count conditions.** A test that expects exactly the conditions of CP-064 sees two more once
  `Available` is `True`. Such a test changes with #518 and #519 because the specification changed, not to make it
  pass, and the pull request says so.

The risks of the revision of issue #512:

- **`kubeadm join --dry-run` in a Pod.** The checks of CP-150 to CP-153 with kubeadm itself assume that a dry run of
  `kubeadm join`, with the preflight errors ignored, gets past the discovery and the reading of `kubelet-config`
  without a kubelet or a container runtime. If it does not, #517 checks the objects with `kubectl` and the library of
  CP-122 only, and the hand-made join of its pull request carries the rest until #529.
- **Objects that lack `spec.podCIDR`.** An object created before #516 cannot be updated afterwards. Whether its
  finalizer can still be removed, so that it can be deleted, depends on how the API server applies a required field
  to an update of the metadata alone. #516 tests it, and its change file says what to do either way.
- **The stand-in kubelet.** CP-142 is tested with a `Node` object that no kubelet registered. If the `Node`
  authorizer or `NodeRestriction` keeps the administrator from creating it with the addresses the test needs, the
  test patches the status of the `Node` object afterwards, which the administrator may do.
- **The bounds of CP-122 and CP-123** follow the behavior of the controllers of Kubernetes as documented, not
  measured. If the end-to-end test shows longer times, the requirement is reported, not loosened in passing.

The risks of M3:

- **Only a part was run.** Issue #438 ran the components with the arguments of this plan, and without the keys
  that decision 27 withholds, and checked what `kubectl get namespaces`, the ServiceAccount `default`, the ConfigMap
  `kube-root-ca.crt`, the Service `kubernetes`, and the Leases show. The other requirements are known from the
  documentation of Kubernetes until their tests run.
- **The etcd version.** `Etcd` objects default to `3.5.1`, which Kubernetes `v1.37.0` does not support. A user who
  keeps the default gets a control plane that starts, with the degraded reads that issue #438 saw. The specification
  has no requirement on the etcd version, so this is a known limitation until the etcd layer changes its default.
  Issue #756 removed that default (ETCD-199): an `Etcd` object now names its version, so a user chooses it.
- **The losses of CP-070.** The bound of 30 seconds assumes that the management cluster takes a deleted Pod out of
  the Service quickly and that clients reconnect. If the end-to-end test of #448 shows longer gaps, the requirement
  is reported, not loosened in passing.
- **The status 403 of CP-032.** It relies on requests without credentials being treated as `system:anonymous`, which
  is the default of the tested version. A version that changes the default answers 401.
- **Components that do not run as root.** Issue #438 ran all three as the user 65534, with mounted Secrets and a
  read-only root file system. The API server needs the one capability of [the components](#the-components).
- **CEL on the name and the CIDR.** The rules use `self.metadata.name` at the root and the CIDR library. Both exist
  in the Kubernetes version of envtest. The schema tests of step 1 show it first.

## Not verified by the revision of issue #675

Checked against the documentation and the chart of Cilium `1.20.6` on 2026-12-29: the minimum kernel (5.10) and the
ports between the nodes (UDP 8472, TCP 4240, ICMP echo) in its system requirements; that an upgrade and a rollback
are supported only between consecutive minor versions, and that `upgradeCompatibility` keeps the defaults of the
first installed version, in its upgrade guide; that the rendering is deterministic, its 16 objects, its images by
digest, and the permissions of the table of the specification, from the manifests rendered from the chart whose
checksum is that of ADR 0017; that `rollOutCiliumPods` and `operator.rollOutPods` put the checksum of `cilium-config`
into both Pod templates; and that 1.20.6 is the latest release of 1.20 on that day. Not verified:

- **The rendering with the values of decisions 92 to 94.** The experiment of ADR 0017 ran the eight lines of the form
  only. `upgradeCompatibility` renders the same bytes, and the checksums only add an annotation, but
  `tls.secretSync.enabled: false` removes a key of `cilium-config` and permissions of the Cilium operator, and was not
  run. The end-to-end tests of #676 run it; if Cilium needs what it removes, #676 reports it and the owner decides.
- **That the operator can write the objects of Cilium** with server-side apply: `helm` and `kubectl` applied them in
  the experiment. In particular, whether a field of the rendering that the API server would default differently makes
  the apply change the object on every pass. The envtest of CP-203 shows it: an object whose `metadata.generation`
  grows without a change is a failure.
- **The time the agents take to be replaced** after a change of `cilium-config` (CP-207), and what Pods on those nodes
  see meanwhile. Not measured.
- **What an upgrade of Cilium from 1.20 to 1.21 removes or needs.** 1.21 is not released. CP-208 is the mechanism for
  what it removes; the steps that Cilium asks for before such an upgrade are read with the release that moves it
  (the Background).
- **What Cilium does with a CiliumNetworkPolicy that needs the proxy,** such as a rule of layer 7 or of names of DNS,
  with `l7Proxy: false`. The specification names it as a known limitation and promises nothing about it.
- **How many CustomResourceDefinitions the Cilium operator creates in this form.** The experiment counted ten; the
  Cilium operator may update 22 by name. CP-209 does not depend on the number.
- **The time and the memory of the shard of `TestNodePool` on a hosted runner with Cilium.** #676 measures it before
  and after.
- **The full conformance suite with Cilium.** Only the smoke subset ran in the experiment. The scheduled full run with
  `Cilium` is the gate of decision 86 from #676 on.

## Order of work for issue #676

Issue #676 implements the revision of issue #675, after a pull request that moves the two ranges. Each step is one
pull request, leaves all tests passing, writes or changes its tests first and commits them before the
implementation, and comes with a change file where users can notice it. No release is made before step 4 is merged
(ADR 0017), because until then `spec.network.plugin` exists without Cilium behind it, or the tests and the
documentation still use flannel.

**How the specification and the code are ordered.** This revision is merged first, as `approved`, while the code
still has `spec.serviceCIDR` and `spec.podCIDR`: an `approved` specification may say what the code does not do yet,
and its table of differences says which requirements wait. The tests that claim CP-005, CP-006, and CP-110 to CP-114
keep their names and pass against the old paths until step 1 changes them with the code. Then step 1 makes the code
say what the specification says, and #676 adds the plugin.

1. **The move of the ranges (a pull request of its own, before #676).** `ControlPlaneNetworkSpec` with
   `serviceCIDR` and `podCIDR` and their rules, as [The API](#the-api-cp-005-cp-006-cp-110-to-cp-113-cp-200-to-cp-202)
   shows it, without `plugin`; every reader of the two fields in `controllers/controlplane`; the Cluster controller,
   which writes them into the `ControlPlane` it creates (CLUSTER-021); the generated CRD and apply configurations;
   the schema tests of CP-005, CP-006, and CP-110 to CP-113 with the new paths and messages, changed first; every
   `ControlPlane` of `test/envtest`, `test/e2e`, `hack/`, and `config/samples`; the README, `docs/user`, and
   `docs/user/api-reference.md` (`make api-reference`). It changes no behavior but the paths, so no other test
   changes but for the objects it builds. API change: `make api-check` reports `.spec.serviceCIDR` and `.spec.podCIDR`
   removed and `.spec.network` required, and `docs/api-breaking-changes.md` records them; the pull request lists the
   changes under `api/` and `config/crd/`. A change file that tells users of builds of `main` to move the two fields
   in their manifests, and to delete and create their `ControlPlane` objects again.
2. **The rendering.** The make target `cilium-manifests` and the pinned `helm` in the `Makefile`,
   `hack/cilium/values.yaml` with the values of decision 95, the rendered
   `controllers/controlplane/cilium/manifests.yaml`, the empty `controllers/controlplane/retired-addons.yaml`, and the
   unit test of the rendering. Nothing reads them yet, so no requirement is claimed and nothing changes for users:
   `skip-changelog`. It does not depend on step 1, and can start from this plan alone. It checks first that the
   rendering is still 16 objects and the permissions of the table; if a value of decision 95 does not render as the plan
   says, it stops and reports.
3. **The plugin and the installation, in envtest,** after steps 1 and 2. `spec.network.plugin`, its schema, and the
   generated CRD; the objects of Cilium in `addonObjects` for `Cilium`; the deletion of retired add-on objects;
   `NetworkPluginNotReady` and the message of CP-181; the extended test of CP-191. Claims CP-200 to CP-204, CP-207,
   CP-208, and the envtest parts of CP-180, CP-181, CP-191, and CP-209. Every `ControlPlane` of the tests, the
   samples, and the documentation gets the field: `TestControlPlane` sets `Cilium`, and `TestNodePool` and
   `TestConformance` set `None` and still install flannel, so that they keep passing until step 4. API change: `make
   api-check` reports the new required field, and `docs/api-breaking-changes.md` records it. The pull request lists
   the changes under `api/` and `config/crd/`. A change file that says that `spec.network.plugin` is required, what
   `Cilium` installs, what it costs a node, and that users of builds of `main` delete and create their
   `ControlPlane` objects again.
4. **The end-to-end tests move to Cilium.** `TestNodePool` and `TestConformance` set `Cilium` and install nothing, and
   flannel leaves `test/e2e` and `hack/e2e`. Claims CP-205, CP-206, and the end-to-end parts of CP-162, CP-180, CP-191,
   and CP-209. The README, the samples, and the pages of `docs/user` that say "you install the network plugin" say what
   holds now, with one paragraph on `None`. The time and the memory of the shard of `TestNodePool` are measured on a
   hosted runner before and after; the nodes of `TestNodePool` have 2 GiB, and if the shard does not fit its time limit
   or its memory, the pull request reports it with the measurement and proposes a change of the workflow as text for the
   owner, without changing `.github/`. The scheduled full conformance run uses `Cilium` from here on (decision 86).
   After this step every requirement of the revision of issue #675 is claimed. The specification stays `approved` until
   issue #690 claims CP-193 to CP-197 ([Order of work for issue #690](#order-of-work-for-issue-690)). A change file only
   if the documentation for users changed in a way the change file of step 3 does not say.

Steps 3 and 4 may be one pull request if the time of the shard fits, which keeps `main` from having a `TestNodePool`
with `None` and flannel in between. #677 starts after step 3, which gives the `ControlPlane` kind its field, and its
`Cluster` can reuse the type `NetworkPlugin`.

## Not verified by the revision of issue #727

- **The rendering with `updateStrategy.rollingUpdate.maxUnavailable: 1`** (decision 108). The value is in the
  `values.yaml` of `cilium-1.20.6.tgz`, whose checksum was checked on 2026-12-29, with the default 2. Nothing was
  rendered: that only one field of the DaemonSet `cilium` differs is expected, not seen. The step that renders checks
  it, and stops and reports if more differs.
- **How long the replacement takes on a node,** for each add-on, and so whether the bound of CP-194 holds for ten
  nodes (decision 109). Nothing was measured for this revision, which said ten minutes. Issue #690 measured that a
  restart by hand of kube-proxy on two nodes works, not its time. The experiment of issue #728 has since measured the
  time for the Cilium agents on two nodes, and the bound became 15 minutes (decision 158). For kube-proxy, CoreDNS,
  and the agents of the tunnel, and for ten nodes, it is still not measured.
- **What a node is like while its add-on is replaced:** connections through kube-proxy while it restarts, calls
  through the tunnel while the agent of a node restarts, and Pods that start while the Cilium agent of their node
  restarts. The known limitations say what is expected.
- **That a new Pod reads the new ConfigMap.** The kubelet reads a ConfigMap when it starts a Pod, and the ConfigMap is
  written before the Pod template (decision 105). The end-to-end test of CP-193 shows it for kube-proxy.
- **The Deployment `cilium-operator` when its Pod template changes:** it has one replica on the network of its node,
  and whether its new Pod starts before the old one is gone was not read from the rendering.
- **That stopping the operator in an end-to-end test fits `TestNodePool`.** The upgrade tests plan the same
  (UPG-042). If it does not fit, the test of CP-193 and CP-194 becomes a test of its own in the same shard.
- **The stored objects of the release that closes M5.** Whether that release writes the add-ons as this plan assumes
  is shown by issue #729, which also records the one replacement of decision 111.

## Not verified by the revision of issue #728

What the experiment of issue #728 did not try, as far as this revision relies on it:

- **Ten nodes.** The 15 minutes of CP-194 for ten nodes are inferred from two nodes of 1 vCPU and one registry.
- **A NetworkPolicy that is created or changed while the node pulls the image,** and one that is changed, not
  created, while an agent is replaced. The three measurements of decision 159 had the image on the node.
- **A rollout that fails:** an image that cannot be pulled, or a new agent that does not become ready (CP-196).
- **A cluster with CiliumNetworkPolicies.** The validation of the pre-flight check had nothing to check, and the two
  actions of the notes of 1.20 that concern such objects were not tried.
- **A Pod that is created, or a node that joins, while the agent of its node is being replaced.**
- **A change of `cilium-config` alone** (CP-207), a patch release of Cilium, 1.20 to 1.21, and a skipped minor
  version.
- **A release in which an object of Cilium is retired,** so that CP-208 deletes it in a real cluster.
- **A release of the operator that also replaces kube-proxy, CoreDNS, and the agents of the tunnel,** as the first
  one with CP-193 does. The two builds of the experiment differed in the rendering of Cilium only, and were not
  releases.
- **UDP, long transfers, and throughput.** Only HTTP over TCP was probed.

## Order of work for issue #690

One pull request, after this revision is approved and after issue #676 is merged, because both change
`controllers/controlplane/addons.go` and the rendering of Cilium. Tests first, each claiming the requirements of the
table above, committed before the implementation.

1. **envtest and the unit tests:** CP-193, CP-195, CP-196, and CP-197 for kube-proxy, CoreDNS, and the agents, the
   fields of CP-195 for `cilium`, and the two additions to the test of CP-208.
2. **The implementation:** the checksum and the fields of the DaemonSets ([the design](#the-revision-of-issue-727)),
   the line of the values and the new rendering, and the kinds that the deletion skips.
3. **The end-to-end test** in `TestNodePool`: CP-193, CP-194, CP-195, and CP-197 for kube-proxy. The time of the
   shard is measured before and after, and reported if it does not fit, without changing `.github/`.
4. **A change file:** a change of the configuration of an add-on by a release now reaches the running Pods without a
   restart by hand; this release restarts kube-proxy, CoreDNS, and the agents of the tunnel once in every cluster,
   one node at a time; with `Cilium`, the agents are replaced one node at a time. After this step every requirement
   is claimed, and the specification is `implemented`, unless another revision is open.

The record of UPG-050 (`docs/upgrade-effects.md`) comes with issue #729. If it exists when this is implemented, the
same pull request names the three add-ons in it.

## How each requirement of the revision of issue #794 is tested

"envtest" and "unit" are as the [seams](#seams-for-tests-of-the-revision-of-issue-794) say. "end-to-end" is a
subtest of `TestControlPlane` (three members of etcd, two replicas, no node) unless the row names another test.
"upgrade" is the end-to-end test of an upgrade of the operator (issue #731), whose previous release has no
encryption: it is the only test with a cluster that exists as CP-215 means it.

| Requirements | Test | Notes |
|---|---|---|
| CP-210, CP-211 | envtest, unit | The Secret, its one key, the form, the name against the SHA-256 of the key, two control planes compared. |
| CP-212 | end-to-end | A Secret, a ConfigMap, an Event, a Lease, and an object of a custom resource that is defined in the test are created with a marker in their data. etcd is read: each value begins with the write key, and no value holds the marker. |
| CP-213, CP-214 | envtest | Every form and every change of the table, with replicas that report late, one after the other, never, and with a Pod that is stopping. The Secret is read after every pass: no form outside the table, and no change while a replica has not loaded the one before. |
| CP-215 | envtest, upgrade | envtest: a Deployment without the volume, as the previous release wrote it, and the order of the steps; `metadata.generation` of the Deployment changes once. Upgrade: a real cluster of the previous release comes to `Encrypted`, and etcd is read afterwards. |
| CP-216 | envtest, end-to-end | End-to-end measures the five minutes. |
| CP-217 | envtest | The manager is restarted in every step; replicas are added, removed, and replaced in every step. |
| CP-220 | unit, envtest | Unit: the pages, the pace on a fake clock, and the memory with values of 1.5 MiB. envtest: the counts in the status. |
| CP-221 | envtest, end-to-end of node pools | envtest: the patches that the fake records, none for an object that is current, and none through `events.k8s.io` while discovery lists `events` in both groups. End-to-end, in `TestNodePool` (two nodes, kube-proxy, Cilium), around the rotation of the row of CP-223: the test creates a Secret, a ConfigMap, an object of a custom resource, and one Event through `v1` and one through `events.k8s.io/v1`, and reads them and every Event of the cluster before and after, with `metadata.managedFields`. Afterwards no value of etcd was written with the old key; each of its objects, and each Event that no component changed in between and whose entries name `v1` only, differs in `metadata.resourceVersion` and in nothing else; the Event that was created through `events.k8s.io/v1`, and every other Event with an entry of that API version, has no such entry any more and is otherwise the same. Then `rotateKeysOlderThan` is not changed, the objects are sent the same update by the test, and none gets another `metadata.resourceVersion`. The test logs, for each component that wrote an Event (the kubelets, kube-proxy, the agents and the operator of Cilium, the controller manager, the scheduler), the API versions of its entries: the experiment of issue #820 had no node and did not see them. |
| CP-222 | envtest | The times of the recorded patches on the fake clock, for small and for large objects, with `Available` `False`, and after a 429 and a 503. |
| CP-223, CP-226 | envtest | The fake rejects the patch of one object. In the end-to-end test of node pools, once: a ValidatingAdmissionPolicy that rejects every update of one ConfigMap, during a rotation. |
| CP-224 | envtest, end-to-end | End-to-end: the test puts a plain value into etcd under the key of a ConfigMap, and a `get` of it fails. |
| CP-225 | end-to-end, upgrade | The client of UPG-022 runs through a rotation (end-to-end) and through the turning on (upgrade). The size of the cluster of the test is far below 32 MiB; nothing shows the requirement near its bound. |
| CP-230 | envtest | Schema tests without a controller: the bounds of the interval, the default, and a time that is not one. |
| CP-231 | unit, envtest | Unit: the due time for names of keys and intervals, the spread, and `rotateKeysOlderThan` before, at, and after the creation time. envtest, on the fake clock: `status.encryption.nextRotationTime`, and that applying the same time twice rotates once. |
| CP-232 | envtest, end-to-end | envtest, on the fake clock: the rotation begins when the interval has passed, and a second one that is due waits. End-to-end: `rotateKeysOlderThan` is set to the present, the write key changes, and etcd holds no value of the old key. |
| CP-247 | envtest | One case for each thing that holds a rotation back, with the Secret read before and after: it is unchanged, and the rotation goes on within a minute afterwards. |
| CP-248 | envtest | With backup settings with and without an `interval`, and without settings: the key stays a read key until a complete backup names it, also over failed backups; the reason `WaitingForBackup`. The part with backups is claimed when the kind exists (issue #748). |
| CP-249 | envtest | The fake clock passes 24 and 48 hours while a rotation is held back: two events. |
| CP-233 | unit, envtest | Unit: the two interleavings of [the race](#why-no-key-is-dropped-too-early), with a fake of the API server that runs the other controller's write between two calls. envtest: the annotation, `keysInUse`, and the removal with `EtcdBackup` objects that are complete, failed, not ended, and being deleted, and whose `status.snapshot.encryptionKeys` names a key that the list does not. The part with backups is claimed when the kind exists (issue #748). |
| CP-234 | envtest; end-to-end of backups | envtest: after a restore the annotation is empty. The end-to-end test of a restore (issue #750) restores a backup from before a rotation and reads etcd afterwards. |
| CP-235 to CP-238 | envtest | The Secret is deleted with and without a status, with encrypted and with plain values in the fake of etcd; a copy is created with and without owner references, with a key under a wrong name, and before the control plane needs one. |
| CP-239 | envtest | The Secret after the deletion of the `ControlPlane` object, byte for byte, in every form; a second `ControlPlane` object on the same fake of etcd, under the same name and under another, also one that waited with `EtcdInUse`; the Secret after the deletion of the `Etcd` object is left to the garbage collection, which envtest does not run, so the test reads the owner reference. The end-to-end test deletes a `ControlPlane` object, creates it again, and reads an object that was there before. |
| CP-240 to CP-244 | envtest | Every row of the table, the messages, the events, and that no message and no field of the status holds a byte of a key. |
| CP-245 | envtest | `Available`, `status.readyReplicas`, and a change of `spec.replicas` in every step. |
| CP-246 | envtest | An `Etcd` object alone: the fake of etcd counts no read. |

## What the other specifications need for the revision of issue #794

Two revisions are small and are written in the same pull request:

- **Backups (`docs/specs/backup`).** The recovery keys of the backup settings (BKP-095, decision 142); the list
  of the keys that a backup needs (BKP-096, decision 146) and the reason `EncryptionKeyMissing` of BKP-051, which
  reads it (decision 123); the recovery bundle (BKP-097, decisions 141, 147, 149, and 155); the backup for a new
  key (BKP-098, decision 154); BKP-094 and the reason `DataNotEncrypted` of BKP-027: no backup before the data is
  encrypted (decision 131); the note of BKP-033, whose list is for display (decision 146); and the summary, the
  known limitations, and the plan.
- **Clusters (`docs/specs/cluster`).** CLUSTER-140: `spec.controlPlane.encryption`, which the `Cluster` object
  passes on, and the recovery keys in `spec.etcd.backup`, which BKP-006 passes on. CLUSTER-141: the condition
  `DataEncrypted`, copied from the `ControlPlane` object. `Available` and `Ready` are unchanged (decision 134).

These are listed and not written here:

- **Upgrades (`docs/specs/upgrade`).** UPG-050: the record names the one change of the Pod template of the API
  server, the new Secret, and the rewrite. The definition of "has settled" compares the conditions that an object
  had before the upgrade; the new condition `DataEncrypted` is not among them, and the upgrade does not wait for
  it. A sentence there should say so. UPG-025 names the Secrets whose contents an upgrade does not change; the
  Secret of the keys is changed by the steps that the upgrade starts.
- **etcd clusters (`docs/specs/etcd`).** A sentence under ETCD-070: the Secret `encryption-config-<name>`, which
  the controller of a control plane writes (CP-210), is owned by the `Etcd` object and goes with it by its owner
  reference; the controller of the etcd layer neither creates, reads, nor deletes it. Its known limitations may
  point here for "the data of an
  `Etcd` object is plain unless a control plane encrypts it", and for the defragmentation that a user may run.
- **Node pools, configuration, installation.** Nothing: no flag, no manifest other than the regenerated CRD.

## Not verified by the revision of issue #794

Nothing was run for this revision: other work used the host for end-to-end tests. It rests on the experiment of
issue #778, which was done by hand, with **one member of etcd, two replicas, and no node.** The experiment of
issue #820, on 2026-12-30, tried five of the points below, with three members of etcd, two replicas, and again no
node. They are marked, and [what that experiment did not see](#not-verified-by-the-experiment-of-issue-820) follows
the list.

- **Three members of etcd.** The rewrite, the check, and the compaction with a leader and followers; a check
  through the cluster Service, which reaches any member.
- **Nodes.** What kubelets, kube-proxy, the tunnel, and the workloads do while every object changes its
  `resourceVersion` once, and while the configuration changes. In the experiment the controllers of the control
  plane were the only watchers.
- **Cilium.** Its agents and its operator write custom resources all the time, and its objects were not among those
  that the experiment encrypted and rewrote.
- **An empty JSON merge patch as the update that changes nothing** (decision 125): that the API server stores a
  stale value again for it, for built-in and for custom resources, that it leaves `metadata.managedFields` and
  `metadata.generation` as they are, and what it does to an Event. The experiment used `kubectl replace`.
  **Tried in issue #820:** it holds for every resource, and an Event that is patched through the group that its
  `managedFields` do not name loses those entries and is stored (decision 164).
- **The pace** of the rewrite and of the check (decisions 130 and 132). No number of them was tried.
- **The name and the labels of the metric** that reports the loaded configuration, beyond what the experiment
  says: that every replica reported the SHA-256 of the file, with and without the reload. **Tried in issue #820:**
  `apiserver_encryption_config_controller_last_config_info` has the labels `apiserver_id_hash`
  and `hash`, and `hash` is `sha256:` and the SHA-256 of the file in hexadecimal digits, as decision 119 assumed.
- **That the EndpointSlices of the Service list a Pod that is stopping** for as long as it runs, in the Kubernetes
  version of the management cluster of the tests (decision 133). **Tried in issue #820:** they do, and the
  comparison with `status.replicas` was corrected.
- **A replica that starts in the middle of a step, and a slow kubelet.** A Pod that starts mounts the Secret as its
  kubelet knows it. See the risks.
- **A new control plane that starts in the form `WriteKey`** (decision 135). The experiment turned the encryption on
  for a control plane that ran.
- **The memory of the operator** during a check with large values.
- **Aggregated APIs, `kms`, and a Kubernetes version other than `v1.37.0`.**
- **A database of typical objects above 27 MB** (issue #795).
- **A rotation on a schedule.** The experiment rotated a key once, by hand. Nothing was tried of the schedule, of
  what holds a rotation back, or of a rotation that waits for a backup.
- **The recovery bundle and age.** Nothing was run: what decision 151 says of the library is from its repository
  and its documentation. Not tried: encrypting to a post-quantum recipient, the size of a bundle, decrypting it
  with the `age` program, and the way back through `kubectl create` and CP-238. **Tried in issue #820:** one
  round with the library and the program, to two post-quantum recipients and back with each identity; decisions
  151 and 152 hold. The way back through `kubectl create` and CP-238 was not tried.
- **The annotation of the retired keys on a Secret that the API server reads as a file.** The annotation is not
  part of the file, so a change of it should not make a replica load anything. **Tried in issue #820:** no replica
  loaded anything.

### Not verified by the experiment of issue #820

It ran once, by hand, on one management cluster of one node, with the operator of `main` and a control plane
without the encryption of this revision: the configuration and the keys were put in place by hand.

- **Nodes, and the Events of their components.** The control plane had no node. Through which API group
  kubelets, kube-proxy, and the agents and the operator of Cilium write their Events was not seen, and neither
  was a rewrite of the objects that they write all the time: Leases, the status of Nodes, and the custom
  resources of Cilium. The end-to-end test of CP-221 has nodes and records it (decision 167).
- **Why the entries of `managedFields` go.** That an update through the other group drops them was seen, nine
  times of nine. That the field manager does it because it cannot convert them was read in the code and not
  traced.
- **A resource other than Events in two groups.** `v1.37.0` lists none, and what an update through a second
  group does to such an object was not seen.
- **Objects that are being deleted, objects with a finalizer, and admission webhooks** of the workload cluster
  during a rewrite.
- **The pace.** The sweeps sent their updates one after the other, as fast as the API server answered, over 434
  and 487 objects. Decisions 130 and 132 are still not tried.
- **More than a few runs.** Most numbers are of one run, and none of a failure in the middle: a replica that
  stops during a sweep, or a sweep that is interrupted and starts again.

## Risks of the revision of issue #794

- **A replica loads an older configuration than the one before the last.** Two forms that follow each other can
  always be loaded side by side; `ReadKey` next to `Encrypted` cannot. The operator waits for every Pod that
  exists (CP-214), but a Pod that starts later mounts the Secret as its kubelet has it, and a kubelet whose watch
  of the Secret is stale for longer than a whole step would hand out an old one. A step takes 30 s or more, a
  kubelet that starts the first Pod with a Secret reads it anew, and the operator goes on asking every replica
  after the last step: one that reports another configuration than the Secret's shows as `LoadingConfiguration` or
  `RotatingKey` with the name of its Pod, and after five minutes as an event. It is reported, not prevented.
- **Someone changes the Secret.** The replicas load any valid file within about a minute. The operator validates
  and reports (CP-236, CP-237) and cannot undo what was loaded. The known limitations say so.
- **The rewrite fills the database.** The pace keeps the growth near 38 MiB between two compactions, against a
  quota of 2 GB by default and a known limitation of the etcd specification that a member has less than 200 MB in
  use after it is installed. The operator does not read the quota. If etcd raises its space alarm, the API server
  fails writes, `Available` shows it within a minute, and the rewrite stops (CP-222). Issue #795 has to say whether
  more is needed.
- **Every watcher sees every object once.** A controller of the workload cluster that does much for each change
  does it for every object, spread over the time of the rewrite.
- **The first release with it does three things to every cluster at once:** a roll of the API servers, a read of
  all of etcd, and a write of every object. The record of UPG-050 and the notes of the release have to say so.
- **An object that can never be rewritten** keeps `identity` for good. The condition and the event say which.
- **Every 90 days, every object of every cluster is written once, and it cannot be turned off** (decision 144). The
  pace of CP-222 bounds the rate, and not the total: the rewrite of a large database takes long, grows the
  database until etcd compacts, and wakes every watcher. Issue #795 is to find up to which size that is safe. **If
  it finds a size at which it is not, the question of a switch, or of a longer upper bound of the interval, goes
  back to the owner,** and until then the known limitation on 32 MiB of values stands for a rotation as it does
  for turning the encryption on.
- **A rotation depends on backups.** Where backups are scheduled and fail for long, the key is not rotated
  (CP-248). That is reported by `BackedUp`, by `WaitingForBackup`, and by an event after a day, and it is the
  price of never writing with a key that no backup holds.
- **The clock of the operator decides when a rotation is due.** A clock that jumps ahead rotates early, once, and
  the next rotation is an interval after that. A clock that jumps back delays. CP-211 keeps the names in order
  either way.
- **Whoever may change the backup settings can add a recovery key of their own** and read every Secret of the
  workload cluster from the next backup on, with access to the bucket. The specification of backups says so under
  the permissions. It is the same person who can already point the backups at a bucket of their own.
- **The keys of the configuration add up** while manual backups are kept for good: one key for each rotation.
  Nothing bounds it. The API server finds the key of a value by the name in front of it, so more keys cost memory
  and not time.
- **The metric is alpha.** A Kubernetes version that renames it stops every change of the configuration, safely:
  the precondition in the specification says what a user sees.
- **`/metrics` of an API server is large.** It is read as a stream, only while a step waits, every 15 seconds.

## Order of work for the revision of issue #794

After this revision is merged. **Each step is one implementation issue and one pull request,** with its tests
first, and leaves the tests passing. The issues are created from this list once the revision is approved; none
exists yet. Steps 1 to 8 need nothing of the backups. Steps 9 to 11 are parts of the issues of the backups, which
come after.

1. **What this plan did not see,** tried in the environment of the end-to-end tests before any code depends on
   it: the empty merge patch on a stale Secret, ConfigMap, Event, and custom resource; the metric and its labels;
   the EndpointSlice of a stopping Pod; an annotation on the Secret that changes while replicas run; and one round
   of age with the library and the program: encrypt a list of Secrets to two post-quantum recipients, decrypt it
   with each. The results are a comment on the issue. If one does not hold, stop and report: decision 125, 133,
   151, or 152 changes, and the requirements stay. **Done on 2026-12-30 (issue #820).** One did not hold as it
   was written, the empty patch on an Event, so decisions 125, 132, and 133 were corrected, decisions 164 to 168
   were added, and, against what this step expected, one requirement changed: CP-221 got an exception.
2. **The API:** `spec.encryption` with its two fields, `status.encryption`, the condition type, the printer
   column, and the schema tests (CP-230). The same pull request adds the fields to the `Cluster` kind
   (CLUSTER-140).
3. **The package `encryptionconfig`** with its unit tests: the forms, the names of the keys with their creation
   time, the retired keys, and the due time of a rotation (the unit part of CP-231). The methods of the clients
   with their fakes.
4. **A new control plane:** the Secret in the form `WriteKey`, the volume and the arguments, the loaded
   configuration of every replica, the check, the form `Encrypted`, and the condition and the status (CP-210 to
   CP-214, CP-216, CP-217, CP-220, CP-224, CP-240 to CP-246; CLUSTER-141). The end-to-end test of CP-212.
5. **Lost keys, and a control plane that is created again** (CP-235 to CP-239).
6. **The rewrite and its pace** (CP-221 to CP-223, CP-226), still without a cluster that needs it: tested with
   stale values that the tests put into the fakes, and by step 8 end to end. The resources are chosen as decision
   125 says since its correction: Events through `v1` only.
7. **A control plane that exists** (CP-215): from here on an upgrade of the operator encrypts. The record of
   UPG-050 gets its entries, and the change file says what the release does to every cluster.
8. **The rotation without backups:** when it is due, on request and on the schedule, what holds it back, the
   retired keys, and the events (CP-231, CP-232, CP-233 and CP-234 without backups, CP-247, CP-249), with its
   end-to-end test and CP-225, and with the rotation in the end-to-end test of node pools that claims CP-221,
   CP-223, and CP-226 (decision 167). **Before this step is released, the result of issue #795 is looked at** (decision
   144).
9. **With the backups (issue #748):** the recovery keys of the backup settings, the list of the keys that a
   backup needs, the recovery bundle, and the backup for a new key (BKP-094 to BKP-098), and here the rotation
   that waits for a backup and the keys that backups keep (CP-248, and the rest of CP-233).
10. **With the restore (issues #749 and #750):** the check of BKP-051 against the list, the check after a restore
    (CP-234), and the end-to-end test of a restore from before a rotation.
11. **With the upgrade test (issue #731):** CP-215 and CP-225 on a cluster of the previous release.

After step 11 every requirement of the revision is claimed. Step 7 is the one that changes clusters that exist, so
it comes after the steps that hold a control plane whose keys are lost. The user documentation (issue #751) gets
the making and the keeping of a recovery key, and the way back from a bundle.

## How each requirement of the revision of issue #850 is tested

| Requirement | Test | What it checks |
|---|---|---|
| CP-203, the key | the unit test of the rendering, and envtest | The rendered `cilium-config` has `cni-chaining-mode` set to `portmap`; with `Cilium`, the ConfigMap in the API server of envtest has it within the bound of CP-190. |
| CP-252 | end-to-end of node pools | With two nodes and Cilium, on one node: an agnhost Pod with a host port and no `hostIP`; a second with the same host port and the protocol UDP; a third with another host port and `hostIP: 127.0.0.1`. Once they are ready, the first answers with its own host name over TCP at the address of its node from a Pod on the other node, from a Pod on the network of the other node, and from a Pod on the network of its own node, and at `127.0.0.1` from that last Pod; the second answers with its own host name over UDP at the address of the node; the third answers at `127.0.0.1` from the Pod on the network of its node, and a connection to its host port at the address of the node fails. |
| CP-253 | end-to-end of node pools | The first Pod of CP-252 is deleted. A connection to its host port at the address of the node then fails. A new Pod with the same host port on that node answers with its own host name, ten times out of ten, so that no rule still leads to the Pod that is gone. |

The conformance test of host ports checks the last sentence of CP-252, with the same `hostPort` at `127.0.0.1` and at
the address of the node over TCP, and over UDP. It runs in the full suite and, from the implementation on, in the
smoke subset (decision 173). It claims nothing, as no conformance test does.

## Not verified by the revision of issue #850

The experiment of ADR 0022 ran the form of decision 170 on a cluster of the operator that was changed over to it,
with two nodes, once. Not verified:

- **A new cluster with the form from the start.** The cluster of the experiment began with the form of `main`. The
  end-to-end tests of the implementation build theirs with the new form.
- **A host port reached from a Pod on another node** (CP-252). The experiment connected from the nodes, the
  conformance test from a Pod on the network of a node.
- **A host port over UDP outside the conformance test, and a `hostIP` other than `127.0.0.1` and the address of the
  node.**
- **A NetworkPolicy that selects a Pod with a host port.** Whether a connection through the host port counts as
  coming from the node or from outside the cluster was not looked at, and CP-206 promises nothing about it.
- **A node that restarts:** that its Pods get their host ports again when the container runtime creates them again.
- **The full conformance suite with the new form.** The test of host ports and the smoke subset ran. The scheduled
  full run is the evidence, as for every change of the add-ons.
- **Memory over time.** The anonymous memory of the agent was 91 and 96 MiB right after its start and 84 and 91 MiB
  after the smoke subset, against 89 and 91 MiB before the change: no difference that one sample shows.
- **KubeVirt on the workload cluster.** Reasoned only: Services stay with kube-proxy, and the socket load balancer of
  Cilium stays off, so what ADR 0017 says about virtual machines holds unchanged.

## Risks of the revision of issue #850

- **A node image that loses the plugin.** The package `kubernetes-cni` is a dependency of the kubelet today. If a
  later packaging drops it, or an image is built another way, the nodes of that image join, are `Ready`, and start
  no Pod (decision 171). The end-to-end test of node pools would fail in its first Pod, so a node image of this
  repository cannot lose it unseen. An image of a user's can.
- **Going back.** A release that drops the chaining again, such as the revision that replaces kube-proxy, leaves the
  rules of `portmap` on the nodes: in the experiment they stayed, and still pointed at the address of a Pod that was
  gone after that Pod was created again. That revision has to remove them or replace the nodes.
- **Two writers of iptables.** `portmap` and kube-proxy both write the `nat` table, as they do on every cluster with
  kube-proxy and a plugin that chains `portmap`, flannel among them, which the earlier full runs used.
- **The release that brings the change replaces every agent once,** with what the known limitations say about a node
  without a ready agent. The experiment saw no failed request and no cut connection in it.

## Order of work for issue #850

After this revision is merged, one pull request, in these commits:

1. **The tests first:** the key `cni-chaining-mode` in the unit test of the rendering
   (`controllers/controlplane/cilium_manifests_test.go`) and in the envtest of CP-203
   (`test/envtest/addons/network_plugin_test.go`), and the check of CP-252 and CP-253 in the end-to-end test of node
   pools (`test/e2e/nodepool_cilium_test.go`), as
   [the table of the tests](#how-each-requirement-of-the-revision-of-issue-850-is-tested) says. They fail on the
   rendering of `main`.
2. **The values and the rendering:** the line of decision 170 in `hack/cilium/values.yaml`, and
   `make cilium-manifests`, which writes `controllers/controlplane/cilium/manifests.yaml` and leaves
   `controllers/controlplane/retired-addons.yaml` as it is. The workflow `cilium-manifests` checks that the file is
   what the values render.
3. **The smoke subset:** the line of the test of host ports in `hack/conformance/smoke-tests`, under the tests of
   the network plugin, by decision 173. `go run ./hack/conformance check-list` then counts 40 tests.
4. **The change file,** for someone who uses the operator: a host port now works with `Cilium`, and the Pods of the
   agents are replaced once. If the record of UPG-050 of the [specification of upgrades](../upgrade/spec.md) exists
   by then, it names that replacement.

Then the rows of CP-203, CP-252, and CP-253 leave the table of the differences, and one focused run and the next
scheduled full run close issue #850.

## How each requirement of the revision of issue #739 is tested

"Schema" is a test in `api/v1alpha1` against the API server of envtest, with no manager running. "envtest" runs the
reconciler with its seams, and plays the management cluster for the objects that run the components: the test sets
their status, and writes the EndpointSlices of the Service, as the tests of CP-060 and CP-214 do. "Version change" is
an end-to-end test, `TestControlPlaneVersionChange`, with an `Etcd` object of one member and a `ControlPlane` object
of two replicas at `v1.36.8`, which it changes first to a version whose image does not exist, then back to `v1.36.8`,
and then to `v1.37.0`, while it watches the replicas of the three components and runs the probe of UPG-022. It runs
as a shard of its own on every pull request, as the owner decided for D5 of #716 on 2027-01-01.

| Requirements | Test | Notes |
|---|---|---|
| CP-260 to CP-263, CP-007 | Schema | In the shape of `api/v1alpha1/etcd_version_update_schema_test.go`: the test writes `status.version` through the status subresource and then updates `spec.version`. One table of changes, with the status set and not set, with the field and the text of each error. Every write of the status and every update that leaves the version are accepted. No manager runs, which is CP-007. |
| CP-006, as revised | Schema | The existing test loses `spec.version`. |
| CP-061 | unit, envtest, Version change | Unit: the function for every combination of replicas. envtest: `status.version` stays while replicas of two versions exist, also when the fake API server answers `/version` with either; it stays while the writes into the workload cluster are refused; it is not written for a `gitVersion` with a suffix. Version change: it is `v1.36.8` in every sample until it is `v1.37.0`. |
| CP-264, CP-265 | unit, envtest, Version change | Unit: the plan, for a change that raises, one that lowers, and one in the middle of another. envtest: the test makes one replica ready at a time and reads the version of every object and of the workload cluster after each step, also with the manager stopped and started in between. Version change: in no sample does a replica of the controller manager or of the scheduler run a higher version than a replica of the API server, and the image of kube-proxy is never ahead. |
| CP-266 | envtest, Version change | The DaemonSet and the ConfigMap name the same version in every sample; a ConfigMap that is deleted during a change comes back with the old version; `metadata.generation` of the other add-on objects does not change. |
| CP-267, CP-268 | unit, envtest | Unit: every row, its order, and its message. envtest: the rows of the table of the specification in their order; `NotProgressing` and the event with the clock of the test, and across a restart of the manager; the reason of the part again after progress. |
| CP-269 | envtest, Version change | envtest: a new replica of the API server that never becomes ready. Version change: with the version whose image does not exist, the control plane stays available, the controller manager and the scheduler keep `v1.36.8`, and the workload cluster is as before, for as long as the test waits; the ten minutes are not waited for end to end. |
| CP-270 | Version change | The probe of UPG-022, the conditions, a Namespace and a Pod created every ten seconds. The Secrets are compared before and after. |
| CP-271 | envtest, Version change | envtest: a change back at each part, and a change to another patch version in the middle. Version change: from the version that does not exist, while no replica of the API server of it is ready, back to `v1.36.8`, after which no replica of that version is left and the control plane is as before the change; then to `v1.37.0`. A change back after a new API server has served is not run end to end. |
| CP-272 | envtest | A restart of the manager, a lost replica, and a change of `spec.replicas` at each part; the same manifest applied again. |
| CP-273 | Version change | The time from the change to the condition. |
| CP-274 | envtest | The status of an object of the release before, a restart of the manager, and the generations of the objects that run the components. |
| CP-030, CP-151, CP-160, as revised | Their existing tests, and Version change | |

Every requirement can be verified automatically. A change that lowers the version is verified in envtest only.

## Not verified by the revision of issue #739

- **The order.** The experiment of #738 ran without one. Nothing here was run.
- **How the objects that run the components report a roll that does not progress,** and that the times they store
  are enough for CP-268 after a restart of the operator.
- **That the EndpointSlices list a replica of the API server for as long as it stops.** CP-214 relies on the same.
- **A change that lowers the version, a change back, and a change of the patch version alone.**
- **Three replicas, and one.** The experiment had two.
- **A release of Kubernetes whose components do not accept the arguments of the tested version.**

## Order of work for issue #740

Each step is one pull request, writes its tests first, and leaves the tests passing. The rule of the schema is
loosened in the same pull request that brings the order, never before: until then no user can start a change that
the operator would carry out without an order.

1. **What a control plane reports without a change:** the observation, the plan as a pure function with its unit
   tests, `status.version` by CP-061, and the condition `VersionUpToDate` for a control plane whose version does not
   change (CP-267 in its rows `UpToDate` and `Deleting`, CP-274). Nothing that a user can do changes yet. A change
   file for the condition.
2. **The change:** the tests of CP-260 to CP-272 first, in the schema and in envtest; then the rules, the writers
   that take the version from the plan, and the rest of the condition. Changes under `api/` and `config/crd/`, and a
   change file: the Kubernetes version of a control plane can be raised by one minor version.
3. **`TestControlPlaneVersionChange`** (CP-270, CP-273, and the end-to-end half of the table above), in the same
   pull request as step 2 when D5 is decided by then, otherwise after it.

The rows of the table of the differences go with steps 1 and 2.

## How each requirement of the revision of issue #916 is tested

"Schema" is a test in `api/v1alpha1`, and the same in `api/v1beta1`, against the API server of envtest, with no
manager running. "envtest" runs the reconciler with its seams: the test plays the implementation of load balancers
by writing `status.loadBalancer` of the Service, and reads the workload cluster from the fake of `workloadclient`.
"Upgrade" is `test/envtest/upgrade`, with the stored objects of the release before. "External node" is the
end-to-end test of [#926](https://github.com/kkohtaka/kubernetesimal/issues/926), `TestExternalNode`, with a
`Cluster` with an external endpoint, the implementation of load balancers of
[#925](https://github.com/kkohtaka/kubernetesimal/issues/925), and a stand-in outside the network of the management
cluster. The end-to-end tests that exist create control planes without an external endpoint, and stay as they are.

| Requirements | Test | Notes |
|---|---|---|
| CP-275, CP-276, CP-278 | Schema | One table of hosts, accepted and rejected, with the field and the text of each error, and of addresses inside each range. No manager runs, which is CP-278. |
| CP-277, CP-278 | Schema | Adding, removing, and changing the field; an update that leaves it, and a write of the status, with and without the field. |
| CP-279 | envtest, Upgrade, and the end-to-end tests that exist | envtest: an object without the field has a Service of the type `ClusterIP`, the internal endpoint, the certificate of before, no condition `ExternalEndpointReady`, and no EndpointSlice from the operator, and the command of its API server has no new argument. Upgrade: the stored objects of the release before keep the `metadata.generation` of the objects that run the components, the `resourceVersion` of the Service and the Secrets, and their conditions, across the first passes of the new operator. |
| CP-050, CP-280 | envtest, External node | envtest: the type on creation and after the Service is deleted, the two ports, `spec.loadBalancerIP` for an address and none for a name, and an annotation of the test that stays. External node: the Service gets an address. |
| CP-013, CP-031 | unit, envtest, External node | Unit and envtest: the names and the addresses of the certificate for a name, for an address, and without the field. External node: a client outside accepts the certificate under the host. |
| CP-051, CP-055 | envtest | The endpoint of an object with the field, before the Service has an address, after the field was changed by another field manager, and in no sample the internal name. |
| CP-052, CP-053 | envtest, External node | envtest: the server of the kubeconfig. External node: the test itself, which runs outside the management cluster, lists the Namespaces with nothing but the kubeconfig. |
| CP-062, CP-281 | envtest | The fake of the API server answers only at the internal endpoint, and the external name does not resolve in the test: `Available` becomes `True`, and the objects of the control plane in the workload cluster are written. The fake of `workloadclient` records the server that it is asked for. |
| CP-282, CP-283 | envtest, External node | envtest: the EndpointSlice for an address and for a name; none while the Service has no address, and the earlier one left; a new address within a pass; one that is deleted, changed, or there before; not held back by CP-163; nothing requested on deletion. That the API server writes none itself is the argument of its command in envtest, and in External node the list of the EndpointSlices of the Service, which has one entry. |
| CP-284 | External node | A roll of the API server during the test, with one client in a Pod on the machine and one on the runner, as the probe of UPG-022. It is the one requirement that no smaller test can show. |
| CP-285 | envtest, External node | envtest: every object that the operator writes into the workload cluster, and the kubeconfig, is searched for the internal name and for the cluster address of the Service, in every pass from the first, also with the manager stopped and started between the passes. External node: the stand-in has no route to the management cluster but the endpoint, and joins. |
| CP-286, CP-287 | unit, envtest, External node | Unit: every row, its order, and its message. envtest: each reason by what the test writes into the status of the Service, the event, that `Available` and the replicas do not follow, and that an object without the field never has the condition. External node: `Ready`. |

Every requirement can be verified automatically. Verified end to end by #926 only: CP-284. Verified by #926 in
addition to a smaller test: CP-013, CP-031, CP-052, CP-053, CP-280, CP-282, CP-285, and CP-286. Not verified by any
test: a second implementation of load balancers, and the rows of the table of what a user sees that the operator
cannot see.

## What holds across a move, and on the way back

The move is the step of M8 that takes a cluster from a management cluster into itself, and the way back
(decision 191). This revision does not specify it. For each requirement it asked whether the requirement stands in
the way.

| What | Across a move, in both directions |
|---|---|
| The endpoint, the certificate, and the administrator's kubeconfig (CP-013, CP-051, CP-052) | The same. They name the host that the user owns and no management cluster. |
| What a node holds (CP-150, CP-151, CP-160, CP-173, CP-285) | The same. No node has to be changed or to join again. |
| The cluster address of the Service `kubernetes` (CP-035) | The same. |
| The destination of the Service `kubernetes` (CP-282, CP-283) | Written by the operator from wherever it runs, so a move can point it elsewhere without touching a node. In stage 2 the load balancer belongs to the cluster itself; that it is reachable after a power loss before the Pods that depend on it is left to the record before M8. |
| The Service of the type `LoadBalancer` (CP-280) | A Service of whichever cluster runs the control plane. With an address as the host, the Service of the new place asks for the same address, so the move is tied to moving that address between two implementations of load balancers; with a name, to pointing the name at the new address. Who does it, and when, is left to the record before M8. |
| The operator's own path (CP-281) | Nothing on a node depends on it. Which name it is in stage 2 follows from the form of the control plane there; the certificate names the Service `<name>-apiserver` and the Service `kubernetes`. |
| The immutable field (CP-277) | It is part of the `spec`, so a move carries it over. A cluster that is to host itself is created with it. |
| The condition (CP-286) | Rebuilt from the Service and the `spec` wherever the operator runs. Nothing is stored in it. |
| An object without the field (CP-279) | Cannot move: it is reached only inside its management cluster. |
| Keys (CP-132) | No requirement of this revision puts a key that signs anywhere new. |

## What the other specifications need for the revision of issue #916

This revision changes no other specification. These follow from it:

- **Clusters** ([#917](https://github.com/kkohtaka/kubernetesimal/issues/917)). The `Cluster` kind gets the same
  field, with the same name, form, and rules, and a row in the table of CLUSTER-021. CLUSTER-041 stays: the `Cluster`
  controller still never writes `spec.controlPlaneEndpoint`. It has to say whether the `Cluster` object shows the
  condition `ExternalEndpointReady`, and that its own writes into the workload cluster use the internal endpoint.
- **Node pools.** Its Background says that the virtual machines of the nodes resolve the names of the Services of
  the management cluster and reach the Service of the API server (CP-050). For a control plane with an external
  endpoint they resolve and reach the external endpoint instead. No issue of the breakdown of M7 revises that
  specification for it. The controller of worker nodes reads `spec.controlPlaneEndpoint` for the join, so it needs
  no change there, and its client of the workload cluster gets the internal endpoint with #920.
- **Machines** (merged with #946). It fits: a machine joins with the host and the port of the endpoint of CP-051,
  reaches it on the ports of the API server and of the tunnel, and is not assumed to reach anything else of the
  management cluster. It says that the operator acts with the administrator's kubeconfig as its only credential;
  with decision 203 that kubeconfig names the external endpoint, so the controller of machines has to take the
  credentials from it and the server from the internal name, as every other controller does (CP-281 says so for
  control planes only). That is a sentence for its implementation (#922), not a contradiction of its text.
- **Upgrades** ([#919](https://github.com/kkohtaka/kubernetesimal/issues/919)). UPG-022 has a client in a Pod of
  the management cluster at the endpoint. With an external endpoint that client works only where the management
  cluster reaches the endpoint; CP-284 has the two clients that do not need that. UPG-020 is kept: the revision
  rolls nothing for an object without the field.
- **Backups.** A restore keeps the endpoint: it changes neither the `ControlPlane` object nor its Secrets, and the
  EndpointSlice that it brings back is written again within a minute (CP-283). Nothing of the specification of
  backups changes.

## Not verified by the revision of issue #916

- **The operator doing any of it.** In #909 the Service, the certificate, and the arguments came from environment
  variables on a throwaway branch, and the EndpointSlice was written with `kubectl`.
- **An implementation of load balancers other than MetalLB in layer 2 mode,** one that ignores
  `spec.loadBalancerIP`, one that reports only a host name, and `externalTrafficPolicy` `Local`. That MetalLB
  refuses a Service with both `spec.loadBalancerIP` and its annotation is from memory, not read.
- **That the API server with `--endpoint-reconciler-type=none` leaves an EndpointSlice named `kubernetes` alone.**
  #909 wrote one with that label and saw nothing change it in three rolls; its name there is not recorded.
- **CP-284 with one replica,** and CP-070 for a client at an external endpoint. #909 rolled two replicas.
- **The functions of CEL for addresses and ranges in the API server of the management cluster.** The
  documentation of Kubernetes lists them; which version of Kubernetes a management cluster needs for them was not
  looked up, and no rule was tried.
- **A virtual machine of a node pool that reaches the address of the load balancer from the Pod network of the
  management cluster** with an address as the host. #909 saw it with a name.
- **A restore, and a change of the Kubernetes version, with an external endpoint.** #909 tried neither.
- **That a Service keeps its address when it is deleted and created again** with `spec.loadBalancerIP`.
- **Anything of M8.** The table of the move is reasoning from ADR 0025.

## Risks of the revision of issue #916

- **`spec.loadBalancerIP` is deprecated.** Kubernetes keeps the field in `v1`. If an implementation that the owner
  uses ignores it, decision 202 (a) is the way out, as an addition.
- **The operator's path and the nodes' path differ.** A control plane can be `Available` and unreachable from
  outside. `ExternalEndpointReady` covers what the Service reports and nothing more; the end-to-end test of #926
  is the only check of the whole path.
- **`workloadclient` changes for every controller at once.** A caller that is missed keeps using the server of the
  kubeconfig, which works in the tests wherever the management cluster reaches the endpoint, and fails for a user
  whose management cluster does not. The envtest of CP-281 makes the external name unresolvable for this reason,
  and the same is needed for the other kinds.
- **The node ports** expose the API server on the nodes of the management cluster without anyone asking for it
  (decision 206).
- **The implementation waits for M6.** #920 comes after #827 and the types of `v1beta1`, and changes the same
  files as M6d. Until then this revision is approved text with a row in the table of the differences.

## Order of work for issue #920

After #827 and the types of `v1beta1`. Each step is one pull request, writes its tests first, and leaves the tests
passing. Until the last step no user can set the field, so no step leaves a half-built endpoint within reach.

1. **The operator's own path:** the internal endpoint as a function, `workloadclient` with the server as an
   argument, and every caller (CP-062, CP-281 for objects without the field, for which nothing changes). No change
   for users, so no change file.
2. **Everything behind the field, without the field:** the Service, the certificate, the argument of the API server,
   the EndpointSlice, and the condition, driven by a value that only the tests can set, with the envtest of CP-280
   to CP-287 and the upgrade test of CP-279.
3. **The field:** the types in both versions, the rules with their schema tests (CP-275 to CP-278), the generated
   manifests, and a change file: a control plane can be given an external endpoint when it is created. Changes
   under `api/` and `config/crd/`.
4. **End to end:** #926 claims CP-284 and the end-to-end halves of the table above, once #925 gives kind an
   implementation of load balancers.

The row of the table of the differences goes with step 3, except CP-284, which goes with #926.
