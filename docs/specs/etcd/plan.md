# Plan for the etcd specification

This plan belongs to the [specification of etcd clusters](spec.md). It says how the requirements are going to be
met and tested. It is based on a reading of all controller code, which was not executed, and on the experiments of
[ADR 0003](../../adr/0003-end-to-end-tests-on-hosted-runners.md).

## Decisions

These were decided while drafting. Each one is a choice between behaviors that a user can observe, so each one is
the owner's to overrule before the specification is approved.

1. **Zero replicas are rejected (ETCD-005).** A cluster without members has lost its data, and deleting the `Etcd`
   object is the way to say that. Today zero is accepted and reported as an error.
2. **Even numbers of replicas are accepted.** They are a poor choice for etcd, because they add no fault tolerance
   over the next lower odd number, but they occur on the way from one odd size to another.
3. **Members are added and removed one at a time (ETCD-025, ETCD-051).** Adding two members to a cluster of one at
   the same moment leaves it without a quorum until the first of them has started. One at a time is slower and safe.
4. **A replacement adds before it removes (ETCD-061).** This is what the code does today for up to three members.
   For four and more it currently lets one member be unavailable. The requirement makes it the same for every size.
5. **Deleting an `Etcd` object does not ask its members to leave (ETCD-071).** The cluster is going away as a whole,
   so removing members one by one gains nothing and is the reason deletion can hang today.
6. **A member is removed through the cluster, not from inside its own virtual machine (ETCD-052, ETCD-053).** The
   operator calls the member API of etcd on a remaining member. The command inside the virtual machine stays as a
   best effort to stop etcd there. A member that is broken can then be removed, which is the case that matters.
7. **Detecting a failure may take five minutes (ETCD-048).** A healthy member is probed every three minutes today.
   Making that faster is cheap, and is left for when someone needs it.
8. **The phases keep their current meaning (ETCD-043 to ETCD-046).** In particular the phase is `Creating`, not
   `Running`, while a healthy cluster is being resized or replaced. That is odd, and renaming phases is an
   incompatible change that is better made together with the move to standard conditions in M2.
9. **Members only accept clients with a certificate (ETCD-015).** This is what etcdadm is believed to configure. It
   was not verified. If the end-to-end test shows otherwise, the requirement stays and the implementation is fixed.
10. **No member is removed while no other member is ready (ETCD-065, ETCD-066).** Decided by the owner on
    2026-12-08 for issue #350. The replacement of the first member used to remove it before its replacement had
    joined when the first member looked not ready for a moment, and the cluster of one member then lost its only
    member. Before the cluster has become ready for the first time this does not apply, so that ETCD-064 can replace
    a first member that never becomes ready, and it does not apply to deleting a cluster, which ETCD-071 covers.
11. **The operator verifies a member by a fixed name, against the cluster's authority only (ETCD-016 to ETCD-019).**
    Decided by the owner on 2026-12-08 for issue #327. The operator trusts only the certificate authority of
    ETCD-010, not the authorities of its operating system, and checks the name `<name>.<namespace>.svc` through the
    cluster Service and `<member>.<namespace>.svc` for a single member, whatever address it dials. The addresses
    change when a Service or a virtual machine is created again, and a fixed name lets a single member be told apart
    from the other members, which share the authority. The contract holds only these two names: not the names under
    `svc.cluster.local`, which need the cluster domain, and not the addresses of the Services. They can be added when
    the control plane needs them. Nothing is done for members whose certificates lack the names. There is no release
    yet, and such a member is replaced through the rolling update of ETCD-060. The work starts with the certificates
    that etcdadm issues, and does not wait for the operator to issue them itself (M2, together with #328).
12. **The operator pins one host key per member, which it generates itself (ETCD-090 to ETCD-094).** Decided by the
    owner on 2026-12-09 for issue #328, which accepted all eight recommendations of the design report there:
    - The operator generates the host key and hands it to the virtual machine through cloud-init, and the client
      accepts only that key. Reading a key that the virtual machine generated from its serial console needs new
      permissions and the parsing of free text, and trusting the key of the first connection protects nothing here,
      because the operator connects to a member essentially once, to set it up.
    - One key per member, not one per cluster, so that a member cannot pose as another one. ETCD-018 removed the same
      weakness for TLS.
    - The name of the Secret and its public key are part of the contract (ETCD-091), so that a user who logs in with
      the key of ETCD-012 can verify the machine, and so that the end-to-end test of ETCD-090 compares against a
      specified object. Its private key is not.
    - Ed25519 only, which adds a precondition on the image.
    - A mismatch keeps the member not ready, is logged as an error, and is tried again. Nothing is added to the status
      of the `Etcd` object. A condition or an Event for it belongs with the move to standard conditions in M2. A user
      then sees a cluster that stays `Creating` and has to read the log of the operator to learn why.
    - No fallback to an unverified connection and no migration for members without a host key. There is no release
      yet, the members that exist are already set up, and they are still removed through the cluster (ETCD-052).
      This matches decision 11.
    - This comes before the operator issues certificates itself in M2, on its own. It does not depend on replacing
      etcdadm, and once certificates travel over SSH the host key check is what protects them.
    - No SSH host certificates now. They can be added on top of this later without breaking it.
13. **A cluster that is down is cheap to probe, and `MembersHealthy` stays independent of `Ready` (ETCD-049).**
    Decided by the owner on 2026-12-13 for issue #388. The members are still checked while `Ready` is `False`, so
    ETCD-042 and ETCD-018 are unchanged. Of the three ways to make that cheap, two are taken: the member list waits at
    most one second instead of five, and a member list that does not come is reported in the condition, not logged as
    an error. Neither alone removes both the wait and the log line. The probe interval is not made longer, because
    ETCD-047 asks a cluster that comes up to show it within 30 seconds, and the interval of five seconds is what keeps
    that.
14. **The status stays true while an `Etcd` object is being deleted (ETCD-072).** Decided by the owner on
    2026-12-13 for issue #387: every reference in the status is cleared once the object it names is gone, the
    private key references and `endpointSliceRef` included, rather than leaving the references meaningless during
    a deletion. The EndpointSlice used to be left to the garbage collector, which deletes it only after the `Etcd`
    object is gone. The operator now deletes it after the cluster Service, which is already gone by then, so that
    its reference is cleared like the others and a deletion that completes leaves no reference behind.
15. **The operator refuses an object with an expected name that it does not own (ETCD-100 to ETCD-104).** Decided
    by the owner on 2026-12-15 for issue #385, out of three options: refuse, adopt under conditions as the upstream
    controllers do, or avoid the collision with generated names. The operator leaves such an object alone, reports
    it in a condition and an event, makes no progress until it is gone, and never deletes it. This covers every
    object that the operator creates by name. The following details were decided while implementing it, and are the
    owner's to overrule:
    - The condition is called `NameConflict` and is `True` while there is a conflict, which is the opposite polarity
      to `Ready` and `MembersHealthy`. A positive name such as `NamesAvailable` reads awkwardly for an object that
      only exists while something is wrong.
    - The condition appears only once a conflict has been found, and stays `False` afterwards. Writing it for every
      cluster would make the reconciler write the list of conditions, which the prober writes as well, on every
      cluster, until issue #384 changes how the status is written. Decision 16 does: from then on the reconciler
      owns the condition and writes it with server-side apply, but it still appears only once a conflict has been
      found, so that the status of a cluster that never had one is unchanged.
    - A conflict on an object of a member is reported on the `Etcd` object, where a user looks, and not only on the
      internal `EtcdNode` object.
    - One event is recorded each time the condition becomes `True` or comes to name another object, not on every
      attempt, so that a conflict that lasts does not flood the events of the namespace.
    - The EtcdNodeDeployment `<name>` is not one of the objects with expected names, because its kind is internal and
      its own controller reconciles every object of the kind, whoever created it, and adds its finalizer. The `Etcd`
      reconciler still refuses one that it does not own, as it does the others, and the condition and the event
      report it, but the specification does not promise it.
    - An object that the operator replaced is checked as well: a Secret of the cluster whose status names it, but
      that is no longer owned because someone deleted it and created another one, counts as a conflict.

16. **How the status is written when a write fails or two parts of the operator write it (ETCD-110 to ETCD-114).**
    Decided by the owner on 2026-12-15 for issue #384: a status write that fails fails the reconciliation, so that
    it is retried with backoff, and the two writers of a status, the reconciler and the prober, use server-side apply
    with one field manager each, designed together with the move to `metav1.Condition`. The owner accepted the seven
    points of the implementation plan in the issue as they were recommended:
    1. The specification promises only that the operator retries until the write succeeds (ETCD-110), without a time
       bound. The retry backs off, so after a long outage of the API server the next attempt can be minutes away.
       ETCD-047 and ETCD-048 hold while the API server accepts writes of the status, as the note under ETCD-048 says.
    2. `metav1.Condition` has no `lastProbeTime`, which the code uses today to remember that `Ready` has been `True`
       (ETCD-045, ETCD-066, and the phase `Error` of a member). That fact moves to a field that is set once and never
       cleared, written by the prober, in the style of the `status.initialization` fields of Cluster API, as
       [ADR 0007](../../adr/0007-cluster-api-conformance.md) suggests. A one-way condition was rejected, because a
       condition describes the current state. The field is `status.initialization.becameReady` (ETCD-114): a boolean,
       absent until it is `true`. The name was chosen while drafting, and is the owner's to overrule.
    3. Objects that an earlier build created are not migrated. There is no release yet, as decisions 11 and 12 found
       for host keys. `docs/api-breaking-changes.md` says that such `Etcd` objects have to be deleted and created
       again. If a release is cut before the step that moves `EtcdNode` to `metav1.Condition` merges, that step also
       removes the old field manager entry of the status from `metadata.managedFields` once per object, because a
       field that the old manager still owns cannot be cleared by an apply, which would break ETCD-072.
    4. The reasons of the conditions are part of the specification (ETCD-113). A reason is API by the Kubernetes
       conventions, and the control plane of M3 will read them. Issue #385 gave the condition `NameConflict` no
       reason, so its reasons, `ObjectNotOwned` and `NoConflict`, were chosen while drafting, and are the owner's to
       overrule. The reason of the event of ETCD-103 stays `NameConflict`.
    5. `EtcdNodeSet` and `EtcdNodeDeployment` have one writer each and no conditions. They stay on merge patches, and
       only get the first part: a failed write fails the reconciliation.
    6. The phases and `status.observedGeneration` do not change here. Each condition gets its own
       `observedGeneration` (ETCD-112).
    7. `make generate` also generates apply configurations for `api/v1alpha1`, because an apply has to send exactly
       the fields that a writer owns, which the Go types cannot express: a field without `omitempty`, such as
       `phase`, is always sent.

17. **A ready member is listed in the EndpointSlice within 30 seconds, also after its address comes back
    (ETCD-035).** Decided by the owner on 2026-12-18 for issue #436: the bound is 30 seconds, the same as ETCD-047. A
    member whose VirtualMachineInstance reports no address for a moment is removed from the EndpointSlice, as today,
    rather than kept with the address it last had, and it is listed again as soon as the address is back, which the
    bound guarantees.

18. **The login user is `kubernetesimal` (ETCD-120).** Decided by the owner on 2026-12-19 for issue #473, as it was
    recommended. It names the operator, it cannot clash with the system user `etcd` that etcdadm and the packages of
    distributions create, and the node pools of M4 can use the same user. The alternatives were `etcd`, which clashes,
    and a shorter name. The name is fixed, not a field of the API, as
    [ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md) decides. The owner also decided that the
    cloud-config sets up no other user: the default user of the image is not created at all (ETCD-122), so the key of
    the cluster and the console password of ETCD-023 belong to one user on every image.
19. **An upgrade keeps the earlier members, and the operator logs in to them as `fedora` (ETCD-123 to ETCD-125).**
    Decided by the owner on 2026-12-19 for issue #473, as it was recommended: running members are kept and not
    replaced, the operator logs in to each member as the user that its own cloud-config set up, an existing cluster
    moves off `fedora` by any change that replaces its members, and the release notes say so. v0.1.0 has been
    released, so clusters with earlier members exist. Replacing every member at the upgrade would roll every cluster
    at a time that nobody chose, which is what [ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md) rejects for images, and asking users to
    delete their clusters loses their data. Keeping the members needs no work in them: the operator logs in to a
    member only to set it up and to run the best-effort leave script, and an earlier member that is set up is never
    logged in to again except for that script. The cost is that the operator keeps knowing the user `fedora` for
    earlier members, until they are all gone. Removing that knowledge is a change of this specification of its own,
    after a release whose notes say that earlier members have to be replaced first.

20. **`Etcd` gets `spec.bootImage`, and it excludes `spec.imagePersistentVolumeClaimRef` (ETCD-007 to ETCD-009,
    ETCD-027).** Decided by the owner on 2026-12-19 for issue #475, recorded as decision 2 of the
    [node pool plan](../nodepool/plan.md#decided-by-the-owner): the field has the type of `spec.bootImage` of the
    node pools, unchanged, and `spec.imagePersistentVolumeClaimRef` stays, as the other way to name a
    PersistentVolumeClaim, until the promotion to `v1beta1` removes it. The two exclude each other. Issue #506
    specifies and implements it.
21. **Moving a claim from one field to the other replaces no member (ETCD-067).** Decided while drafting for issue
    #506, and the owner's to overrule. The image is the same, so a replacement would only cost time and risk, and it
    would make the move to `spec.bootImage`, which `v1beta1` will require, a rollout of every cluster. The operator
    therefore gives the internal kinds the same value for both fields, so their template does not change.
22. **An upgrade of the operator replaces no member (ETCD-068).** Decided while drafting for issue #506, and the
    owner's to overrule. The name of an `EtcdNodeSet` is a hash of its template, and adding a field to the template
    changes that hash unless the hash leaves the new field out while it is empty. Without ETCD-068, the upgrade to
    the version that adds `spec.bootImage` would roll every cluster at a time that nobody chose, which decision 19
    rejects for the login user.
23. **The end-to-end tests and the sample boot from the containerDisk, and no longer import it (ETCD-027).** Decided
    while drafting for issue #506, which asks for it, and the owner's to overrule. The step of the workflow `main`
    and of `hack/e2e/local.sh` that runs `hack/e2e/image.sh` goes away, so the end-to-end tests no longer need the
    Containerized Data Importer. That step is in `.github/workflows/main.yaml`, a guardrail: the approval of this
    plan is the request to change it, in the pull request that implements it, which says so. `hack/e2e/image.sh`
    stays for the probes that still use a PersistentVolumeClaim (`node-image-probe`, `controlplane-probe`). A
    PersistentVolumeClaim stays covered by the envtest tests of ETCD-022; no end-to-end test boots from one any more.

Decisions 24 to 41 were taken while drafting the revision for issue #499, members without etcdadm and without the
private key of the authority, which follows [ADR 0010](../../adr/0010-what-replaces-etcdadm.md) and decision D5 of
the breakdown of M4 (#495), both adopted by the owner. Each one is the owner's to overrule.

24. **The certificates of a member are kept in a Secret of the member, `member-tls-<member>`, and the Secret is part
    of the contract (ETCD-131, ETCD-136).** The alternative was to issue them in memory each time the member is set up,
    and to keep nothing. A stored pair makes setting up again give the same files (ETCD-145), lets a user check what a
    member presents, and is what the rotation of #504 and the persistent disks of #502 will replace or reuse. The
    Secret then is an object with an expected name like the others of a member (ETCD-100 to ETCD-104). The private
    keys of members are in the management cluster, as the host keys already are. The name follows
    `ssh-host-keypair-<member>`, and the keys `ca.crt`, `server.crt`, `server.key`, `peer.crt`, and `peer.key` are
    the file names in the guest. The type is `Opaque`, because `kubernetes.io/tls` holds one pair.
25. **Both certificates are issued once the virtual machine has an address, at the same time (ETCD-131).** The peer
    certificate has to name the address that peer traffic comes from, which ADR 0010 found. The serving certificate
    could be issued earlier, but one moment for both keeps one Secret and one write. The contract holds only the names
    of ETCD-016 and ETCD-133. The certificates also name what etcd and the tools in the guest use, as the design
    below lists. The addresses of the member's Service and of the cluster Service, which etcdadm got as extra names,
    are left out, because the operator verifies names, not addresses (decision 11).
26. **A version without a pinned checksum is rejected by the schema (ETCD-130).** The alternatives were to accept it
    and report a condition, or to let the member never become ready. Rejecting it tells the user at once, also while
    the operator is not running, and keeps the check declarative, as `CLAUDE.md` prefers. It narrows the API, which
    `make api-check` reports and `docs/api-breaking-changes.md` records. An update that leaves `spec.version` as it
    is passes, so an existing object with another version can still be changed in other fields. A rollout to a
    version that the operator cannot install would otherwise add a member that never becomes ready, and keep it,
    because ETCD-061 removes no old member before the new one is ready.
27. **The supported versions are every release of etcd 3.5, 3.6, and 3.7 published on GitHub by 2026-12-25: 3.5.0 to
    3.5.37, 3.6.0 to 3.6.18, and 3.7.0 to 3.7.5 (ETCD-130).** They cover the default `3.5.1`, the `3.5.6` of the
    end-to-end tests, the `3.6.18` of the experiment, and the `3.7.5` of the sample and the control plane. 3.4 is left
    out: its last release predates the oldest etcd that Kubernetes v1.37 accepts by years, and the end-to-end tests
    never ran it. Adding a later release is maintenance that needs no revision of this specification: its checksum and
    its value in the enumeration, in one pull request, with a change file of the kind `Added`. No version is removed,
    because that breaks objects that use it.
28. **The binary is `/usr/local/bin/etcd`, an image provides it there, and a binary found in the image is not checked
    against a checksum (ETCD-142, ETCD-143).** ADR 0010 left these to the specification. `/usr/local/bin` is the
    experiment's path, outside the files of the distribution's packages. The guest tells that the image has the
    version by the first line of `etcd --version`, as the experiment did. The image is the boot disk that the user
    chose, pinned by digest for a containerDisk, and is trusted as much as the rest of the guest. A checksum of the
    binary would reject an etcd that the image built or packaged itself. `etcdctl` comes from the archive too, as a
    tool for the user, but nothing requires it when the image provides `etcd`.
29. **A new member joins as a learner and is promoted (ETCD-151).** ADR 0010 left this to the specification, and the
    experiment added voting members, as etcdadm does. A voting member that is added to a cluster of one member before
    its etcd starts takes the quorum to two of two, so the cluster cannot serve until the new member runs, which
    ETCD-061 forbids and which every replacement of a cluster of one member goes through. A learner does not count
    for the quorum. etcd refuses to promote a learner that has not caught up, so the promotion is also the moment the
    member has the data. The member becomes ready only as a voting member, which the revised term "ready" says, so
    ETCD-025 and ETCD-061 wait for the promotion. etcd supports learners since 3.4, so every supported version does.
30. **A refused membership change is tried again within ten seconds, quietly (ETCD-152).** The experiment saw
    refusals for about six seconds after a member started. The operator returns a `RequeueError` with a delay of five
    seconds, and logs nothing as an error, as it does for a machine that is still booting.
31. **Nothing is run in the guest when a member leaves (ETCD-154, ETCD-163).** ADR 0010 decides it. The leave script
    was a best effort that ran `etcdadm reset` right before the virtual machine was deleted, so it achieved nothing
    that the deletion does not. This supersedes the part of decision 6 that keeps the command inside the virtual
    machine.
32. **An upgrade keeps the etcdadm members, and with them the private key of the authority, until they are replaced
    (ETCD-160).** This is what decision 19 decided for the login user, for the same reason: replacing every member at
    the upgrade rolls every cluster at a time that nobody chose. The alternatives were to replace them, or to delete
    the key from their virtual machines over SSH. Deleting it would not be enough, since cloud-init keeps its data in
    the guest, in `/var/lib/cloud`, and the Secret `userdata-<member>` would still hold the key. The change file of
    #501 tells users that any change of ETCD-060 replaces the members and removes the key, and the exit criterion of
    M2 holds for clusters whose members were all set up without etcdadm.
33. **An etcdadm member that is not set up yet is set up without etcdadm (ETCD-161).** Its cloud-init data still
    carries the scripts, but running them would keep etcdadm in the operator for this one case. The new setup needs
    only the tools that the Fedora images of those versions have.
34. **Everything for etcd reaches the guest over SSH, and nothing through cloud-init (ETCD-140, ETCD-146).** The
    peer certificate cannot be in the cloud-init data, which exists before the address does, so the rest follows it
    on the same path, and the cloud-config shrinks to the login user, the host key, and the password. The operator
    writes one script to the standard input of `sudo bash -s` over the SSH session that ETCD-092 verifies, with the
    files inside it, so no key is on a command line or in the cloud-init data.
35. **etcd runs as `root` (ETCD-141).** etcdadm ran it as `root`, and so did the experiment. A user of its own would
    need `useradd` in the contract on images and the ownership of the data directory, which persistent disks (#502)
    will change again. It is listed as a known limitation.
36. **The Secret `peer-<name>` stays unused, and only its serial number changes (ETCD-135).** Removing it, and its two
    references in the status, is an incompatible API change for no gain to users. The known limitation stays.
37. **Every certificate that the operator issues gets a random serial number of up to 128 bits (ETCD-135).** `pki`
    already does this for the control plane (#440). The certificates that exist keep the serial number 2019, by
    ETCD-014; nothing is reissued for it.
38. **The `initial-cluster-token` of a cluster is the UID of its `Etcd` object.** It keeps two clusters that are
    started from the same configuration apart, and needs no field. It only matters when the first member starts.
39. **The template of the `EtcdNodeDeployment` does not change.** The internal `EtcdNode` kind keeps
    `caPrivateKeyRef`, because the `EtcdNode` controller issues the member's certificates with it, in the management
    cluster. So the hash of the template stays as it is, and the upgrade starts no rollout (ETCD-160), without the care
    that ETCD-068 needed.
40. **`write_files` leaves the requirements on an image, and `tar`, `install`, `mktemp`, and `sha256sum` join them.**
    The cloud-config no longer writes files, and the tools are those that the installation script of ADR 0010 uses.
    `curl`, `tar`, and `sha256sum` are needed only by an image without etcd, as ADR 0010 says.
41. **"Ready" means a voting member, and the term changes rather than each requirement that uses it.** ETCD-025,
    ETCD-040, ETCD-047, ETCD-048, ETCD-061, and ETCD-066 all mean a member that counts for the quorum, and none of them
    is true of a learner. Today no member is ever a learner, so the change narrows nothing that holds.

Decisions 42 to 56 were taken while drafting the revision for issue #502, the data of members on persistent disks,
which follows decision D7 of the breakdown of M4 (#495), adopted by the owner: an optional field with a size and a
storage class, a disk that goes with the virtual machine when it is unset, and the sample and the end-to-end tests
set it. Each one is the owner's to overrule.

42. **The field is `spec.dataDisk`, with `size` and `storageClassName` (ETCD-170, ETCD-172).** D7 fixes the content;
    the names were chosen while drafting. `dataDisk` says what is on the disk, next to `bootImage`. `size` is a
    `resource.Quantity`, and `storageClassName` has the name and the meaning that it has in a PersistentVolumeClaim.
    Access mode, volume mode, and annotations are not exposed: one member uses one disk from one virtual machine, so
    `ReadWriteOnce` and `Filesystem` are the only values that make sense, and fewer fields are fewer to keep.
43. **`storageClassName` is optional, and unset means the default storage class (ETCD-172).** The claim is created
    without the field, so the admission plugin of the Kubernetes cluster fills in its default class, as for any claim.
    The end-to-end tests use that, with the default class of kind. Making it required would force every user to
    know the name of a class that most clusters set as the default.
44. **The size is at least `1Gi`, and nothing more is checked (ETCD-170).** A smaller disk cannot hold a useful etcd,
    and a quantity such as `1` (one byte) is a typo that is better rejected at once. There is no maximum, and the quota
    of etcd is not derived from the size: etcd keeps its default of 2 GB, which a disk of less than about 2.5 GiB cannot
    hold when full. Setting `--quota-backend-bytes` from the size is a change of its own, listed as a known
    limitation. The rule is CEL on the quantity, so it holds while the operator is not running (ETCD-006).
45. **One claim per member, `data-<member>`, owned by the internal `EtcdNode` (ETCD-172).** The name follows
    `userdata-<member>` and `member-tls-<member>`, and the claim is an object with an expected name, so ETCD-100 to
    ETCD-104 cover it without new rules. Owning it by the `EtcdNode`, and not by the `Etcd` object, ties its life to
    the member, as the other objects of a member are tied. The claim is created once and never updated.
46. **The file system is ext4, made and mounted by the setup script over SSH, not by cloud-init (ETCD-173).** The disk
    is found in the guest by a serial number that the operator gives it, `etcd-data`, through
    `/dev/disk/by-id/virtio-etcd-data`, so the order of the disks does not matter. The script makes the file system
    only when `blkid` finds none, and mounts it with a systemd mount unit, `var-lib-etcd.mount`, that is enabled, and
    `etcd.service` gets `RequiresMountsFor=/var/lib/etcd`. cloud-init's `disk_setup`, `fs_setup`, and `mounts` could do
    the same, but the cloud-init data is rendered once before the member exists, while the check of ETCD-177 needs to
    know whether the member has started, which only the operator knows when it sets the member up. Everything for etcd
    already reaches the guest over SSH (decision 34), and the requirements on cloud-init stay as they are. The
    requirements on an image gain `blkid`, `mkfs.ext4`, `mountpoint`, ext4, and the udev link, which Ubuntu 26.04 and
    Fedora 45 have.
47. **Every change of `spec.dataDisk` replaces the members, and the field is not immutable (ETCD-060, ETCD-171).** A
    replacement moves the data to new members through etcd, which ETCD-061 and ETCD-062 already make safe, so the same
    path serves setting the field on an existing cluster, removing it, a new size, and a new storage class. Expanding a
    claim in place needs a storage class that allows it, a resize of the file system in the guest, and requirements of
    its own. An immutable field would leave an existing cluster no way onto data disks but deleting it, which loses
    its data.
48. **Removing a member and deleting the `Etcd` object delete the claims (ETCD-179, ETCD-180).** Whether the data of a
    deleted claim survives is then the reclaim policy of its storage class, a choice the user already has. The
    alternative was to keep the claims, as a StatefulSet does by default. A kept claim would hold data that no member
    uses: the names of members are generated, so no later member gets the name of a removed one, and nothing would
    ever use or delete the claim. Deleting the `Etcd` object waits for the claims, so that it does not leave them behind
    while the deletion looks complete.
49. **A virtual machine that fails is created again only when the member has a data disk (ETCD-174).** A
    VirtualMachineInstance in the phase `Failed` or `Succeeded` never runs again, which is why the virtual machine of a
    member whose node is drained, or whose `virt-launcher` Pod is evicted, stays down today. With a data disk the member
    can come back, so the operator deletes the instance and creates it again. Without one it could not be set up again
    (ETCD-178), so the instance is left as it is, as today, where a user can see why it failed.
50. **A member that has lost its data is not repaired by the operator (ETCD-177, ETCD-178).** Repairing would remove its
    entry from the member list and add it again as a new learner with an empty data directory. That is safe only
    while the other members have a quorum, and it is wrong for the first member of a cluster of one, whose empty start
    would form a new cluster with none of the data behind the same Service. The specification only forbids the unsafe
    part: etcd never starts on an empty data directory once the member has started. A user repairs the cluster with a
    change of ETCD-060. Repairing automatically can be specified later, with the cases where it is safe.
51. **The member follows its new address, instead of having a stable one (ETCD-175).** A new
    VirtualMachineInstance gets a new Pod, and with the bridge binding a new address. The peer URL in the member list
    is changed with `MemberUpdate`, and both certificates are issued again for the address. A peer URL with the address
    of the member's Service, which does not change, was considered: ADR 0010 found that a peer certificate has to name
    the address that peer traffic comes from, which is the address of the virtual machine whatever the URL says, so
    the certificate would have to follow the address anyway, and peer traffic would go through `kube-proxy`. A fixed
    address of the virtual machine is not available with the bridge binding.
52. **The peer URL is changed before etcd starts when the cluster answers, and right after it starts when it does not
    (ETCD-175).** In a cluster of three, the two members that remain have a quorum, answer through the cluster
    Service, and accept the change before the member starts, so it starts under the right URL. In a cluster of one,
    or of two with one member down, nothing answers until the member runs. The operator then sets it up, and sends
    the change to the member itself, at its new address, with the server name of ETCD-018, since the cluster Service
    lists only ready members (ETCD-032) and the member is not ready until the change is made.
53. **The `EtcdNode` records the identifier of its entry in the member list (ETCD-176).** The setup of #499 finds the
    entry of a member that has not started by its peer URL, which a new address changes, so a second learner would be
    added. The identifier that `MemberAddAsLearner` returns is written to `status.memberID` of the `EtcdNode`, and the
    entry is found by it first, then by name, then by peer URL, which covers a status write that failed.
54. **A member has started once it is set up or once the member list shows it under its name (ETCD-177).** etcd gives
    an entry its name when the member starts for the first time, which covers a member whose etcd started but whose
    setup was not recorded. A member that is set up counts as started without the member list, so that the rule holds
    when the cluster does not answer, as when the only member of a cluster comes back. The operator records the setup
    as `Provisioned` `True`, which it sets only after etcd has started. The setup of a
    member that has started tells the script to expect data, and the script then neither makes a file system nor
    starts etcd unless `/var/lib/etcd/member` exists.
55. **The sample and the end-to-end tests ask for `4Gi` without a storage class.** D7 asks that they set the field.
    `4Gi` holds the default quota of etcd with room, and kind's default class does not enforce the size, so it costs
    nothing in CI. A storage class by name is tested in envtest only, since kind has one class. Members without a data
    disk keep their envtest tests, and the end-to-end tests no longer run one.
56. **An upgrade of the operator starts no rollout (ETCD-181).** As for ETCD-068, the hash of the template leaves out
    `dataDisk` while it is empty, so the names of the existing `EtcdNodeSet` objects do not change. Members that were
    set up before the upgrade have no `provisionedVirtualMachineInstanceUID`, and the operator records the UID of their
    current virtual machine without setting them up, so that the upgrade does not look like a comeback.

Decisions 57 to 74 were taken while drafting the revision for issue #504, the rotation of certificates, which follows
decision D6 of the breakdown of M4 (#495), adopted by the owner: the leaf certificates of the etcd layer are rotated,
the serving and peer certificates of members, the operator's client certificate, and the API server's etcd client
certificate (CP-024 of the control plane specification), and the authority is not. Each one is the owner's to
overrule. Decisions 57, 60, 62, and 67 are the ones that change most for a user.

57. **The validity is 365 days, and a certificate is replaced once less than a third of it is left (ETCD-190, the
    term "due").** A certificate is then replaced about every eight months, about four months before it expires,
    which leaves a replacement that keeps failing months to be noticed (decision 67). One year is what kubeadm and
    etcdadm give leaf certificates. The alternatives were 90 days, as cert-manager does, which replaces more often for
    no gain against an attacker who can read the Secrets anyway, and keeping ten years and renewing late, which leaves
    the code of the replacement unused for years.
58. **The validity is a flag of the operator, `--etcd-certificate-validity`, one for all four kinds of certificates,
    and not a field of the API (ETCD-190).** The issue asks how a test shortens the validity, and a flag does it
    without an API change. It applies to every cluster of the operator, which is what an administrator sets a policy
    for. A field such as `spec.certificates.validity` of `Etcd` can be added later, compatibly, with the flag as its
    default. A setting only for tests was rejected, because tests should run what users run. The flag is added to the
    table of CONF-003 of the [configuration specification](../configuration/spec.md), which lists every flag.
59. **The validity is at least ten minutes (ETCD-191).** ETCD-192 and ETCD-193 give one minute to issue a certificate
    that is due and one more to install it, and both have to fit in the third of the validity that is left when it
    becomes due, which is 3 minutes 20 seconds at ten minutes. The envtest tests give the reconcilers a shorter
    validity directly, past the flag, so that they need not wait minutes.
60. **A certificate that is valid for longer than the validity from now is due too (the term "due").** Without this,
    the ten-year certificates of the versions before would be replaced only after six years and eight months. With
    it, the upgrade replaces each of them once (the client certificate, the certificates of the members of #501, and
    the one of CP-015), and an administrator who lowers the validity gets it at once, which the end-to-end test of
    #505 uses. The replacement restarts nothing (ETCD-194), so this rolls no cluster, unlike what decisions 19 and 32
    reject. Raising the validity takes effect at the next replacement. A certificate just issued ends the validity
    after the moment it was issued, so it is never due by this clause.
61. **A new certificate is valid from five minutes before it is issued (ETCD-190).** It is installed into a running
    cluster within a minute, and a guest whose clock is a little behind that of the management cluster would refuse a
    peer certificate that is not valid yet. CP-010 to CP-017 already allow five minutes. Today's certificates are
    valid from the moment they are issued, which did not matter while they were installed only when a member started.
62. **An etcdadm member is rotated in place, like any other member (ETCD-193).** etcdadm v0.1.5, which the operator used
    until #501, issues its leaf certificates for 365 days (`certificateValidity` in
    `certs/pkiutil/pki_helpers.go`) and keeps them in `/etc/etcd/pki/` as `server.crt`, `server.key`, `peer.crt`, and
    `peer.key` (`DefaultCertificateDir`, `EtcdServerCertName`, and `EtcdPeerCertName` in `constants/constants.go`, read
    from the module source of `sigs.k8s.io/etcdadm@v0.1.5` while drafting), the paths of ETCD-140. Without a
    replacement, every etcdadm member stops being accepted by its peers and clients one year after it was set up, so
    the clusters of v0.1.0 (released on 2026-12-17) would fail from 2027-12 on. The operator logs in as the user that
    it already uses for the member (ETCD-121, ETCD-124), writes the four files, and creates the Secret
    `member-tls-<member>` that the member did not have. The alternatives were to replace etcdadm members by new ones
    when their certificates become due, which rolls the cluster at a time that nobody chose, as decisions 19 and 32
    reject, and which the controllers cannot do for one member without the order of ETCD-061; or to leave them to the
    user, with a known limitation that says that they stop working after a year unless a change of ETCD-060 replaces
    them first.
63. **Whether the certificates of an etcdadm member are due is read from the certificate it presents on port 2379
    (the term "certificates of a member").** It has no Secret until its first replacement, and the serving and the peer
    certificate that etcdadm issued were issued together, with the same validity. So ETCD-160 still holds at the
    upgrade: nothing is run in an etcdadm member unless its certificates are due by then.
64. **The replacement runs a script of its own that writes only the four files, not the setup script again
    (ETCD-193, ETCD-194).** The setup script would write the configuration and the unit of ETCD-140 into an etcdadm
    member, which etcdadm configured differently, and would rerun the parts for the binary and the data disk for
    nothing. The script fails, before it writes anything, when one of the four files does not exist, so that it never
    writes a file that the etcd of the guest does not read. It writes each file next to its target and renames it into
    place, so etcd never reads half a file.
65. **The members of a cluster are rotated independently, not one at a time (ETCD-193).** A replacement restarts
    nothing, so there is no availability to protect by an order, and an order would let one member that does not
    answer hold up the others until their certificates expire.
66. **The Secret is written before the files are installed, and the `EtcdNode` records which certificate is installed
    (ETCD-193).** A new private key that is only in memory would be lost when the operator restarts between issuing
    and installing. The internal `EtcdNodeStatus` gets `installedCertificateSerial`, the serial number of the serving
    certificate that was last installed, in hexadecimal; the operator installs whenever the Secret holds another one.
    A member that comes back gets what the Secret holds (ETCD-175), so a replacement that was not installed before
    its virtual machine was gone is installed then.
67. **No status field, condition, or event says that a replacement fails (ETCD-193).** A failure is logged as an error
    and tried again, and the member stays ready while its old certificate is valid. A user notices it before the
    certificate expires only in the log, or by reading the end of the validity of the certificates in the Secrets, as
    the specification says after ETCD-198 and under "Known limitations". Once a certificate has expired, `Ready` or
    `MembersHealthy` is `False` (ETCD-017, ETCD-018). The alternatives were an event of the type `Warning` on the
    `Etcd` object for each failed attempt, a condition such as `CertificatesCurrent`, or a status field with the
    earliest end of validity. Each is an addition that can come later without breaking anything, when someone needs
    it. Issue #723 asked for it: decision 103 replaces this one.
68. **The client certificate keeps the name of its Secret (ETCD-192).** The references of ETCD-013, the `EtcdNode`
    objects, and every Secret volume of a user keep pointing at the right object, and a volume gets the new contents
    from the kubelet. A new Secret per replacement would show the old and the new certificate side by side, at the
    cost of changing references and leaving Secrets to clean up.
69. **The API server picks up its new certificate from its Secret volume, without a restart (CP-024).** The Secret is
    mounted without `subPath` (`controllers/controlplane/apiserver.go`), so the kubelet updates the files, and the API
    server reads them for every connection to etcd that it opens, as the design below verifies. Rolling the
    Deployment instead interrupts a control plane of one replica. CP-024 does not wait for `Ready` of the `Etcd`
    object, as CP-020 does for the first certificate: the replicas already run against the cluster, and need the new
    certificate whatever the state of etcd.
70. **The certificate of `peer-<name>` is not replaced, and stays valid for ten years (ETCD-190).** It is used for
    nothing (decision 36), and D6 does not list it.
71. **Nothing is replaced for a member that is not set up, that is being removed, or that waits to be set up again,
    nor while the `Etcd` object is being deleted (ETCD-198).** A member that is not set up gets fresh certificates when
    it is set up (ETCD-197), and ETCD-154 already forbids commands in a member that is removed.
72. **Certificates that are due when a member is set up are issued again first (ETCD-197).** A member that comes back
    after a long time, with a data disk, would otherwise start with a certificate that expires a minute later, or
    already has. This extends the rule of ETCD-136 and ETCD-175, which issue again for a new address.
73. **`base64`, `install`, `mktemp`, and `mv` join the requirements on an image for every image.** The replacement uses
    them whether or not the image contains etcd. The setup script of #499 already uses `base64` and `install` in every
    case, although the list named `install` and `mktemp` only for an image without etcd; the new bullet covers both.
74. **No record under `docs/adr`.** The validity, the flag, and the rule for "due" can each be changed later in this
    specification without breaking a cluster, since the next replacement follows the new rule.
75. **The message of a member that is not ready names the cause, in words that do not change from check to check
    (ETCD-115).** The decision of 2026-12-28 for issue #627. The errors of Go, of gRPC, and of etcd hold the port of
    the operator's end of a connection and the times of a certificate, so copying them into the condition would write
    the status at every probe of a member that is not ready, every five seconds, with nothing new. The operator sorts
    a failure into one of a few causes instead (refused, no answer in time, a certificate that the operator or the
    member does not accept, a closed connection, an unreachable member, or the answer of `/health`) and writes a fixed
    sentence for it. The full error stays in the log of the operator. A failure that fits none of the causes is
    written as a request that failed, without the error. The interval of the probes, their timeouts, the reasons, and
    when a member counts as ready do not change. On the same day, the owner decided that the condition `Ready` of the
    `Etcd` kind names the cause too (ETCD-041). Its message is made the same way, after the name of the cluster
    Service, and says that the certificates of the cluster are not prepared yet when the operator has no client
    certificate to make the health check with.
76. **Requests of the client of ETCD-195, and of CP-024, may fail while a member cannot write to its disk or the
    cluster has no leader, and the journals of etcd tell when that was.** Decided by the owner on 2026-12-29 for issue
    #627, option B of the investigation there, which revises the decision of 2026-12-28 for issue #637. On
    2026-12-28 etcd had no leader for about six seconds in a run of the end-to-end test, most likely because the
    runner stalled, and one request failed; the owner then excepted one election that the replacement did not cause,
    told by a raft term that changed and failed requests within one period of the client's wait plus two seconds
    (option 2 of #637). On 2026-12-29 the disk of the runner stalled three times within 75 seconds, before the
    operator had installed a certificate in any member: a `fdatasync` of seven seconds in two members failed one
    request with the term unchanged, and two elections failed one request each, 73 seconds apart. Neither limit
    holds for that, so both are dropped, and the test asks etcd instead: it reads the whole journal of `etcd.service`
    of every member for the time of the test, and accepts a failed request only when, in the time in which it waited,
    some member logged a `slow fdatasync` (from the end that it logs back by the time that it `took`) or was between
    a lost leader and the next elected one, with two seconds for the difference between the clocks of the virtual
    machines and of the client. A failed request still fails the test when no member logged such a stall then, when
    the request, or what a member logged as the message or the error of a line of its journal, names a certificate,
    TLS, x509, a handshake, a rejected connection, or a refused connection (not the key of a slow request, which can
    be `.../kubeadm:node-autoapprove-certificate-rotation`), when it was sent from the client's wait before the operator logged that it issued the
    certificates of a member again to three seconds after it logged that it installed them, or when no request that
    was sent after it succeeds. So a replacement that breaks a client or a peer connection, and [a handshake between
    two renames](#risks), still fail the test, also in the seconds of a stall. Rejected on 2026-12-29: counting
    failures only from the first replacement on (A), which leaves most of the eight minutes exposed, and the stall of
    2026-12-28 came after two replacements; asking whether the term changed before the first replacement (C), which
    does not cover a stall without an election; waiting for a quiet cluster before the client starts (D), since the
    cluster had been settled for 50 seconds when the first stall began; fewer virtual machines in the shard (E), which
    takes the evidence of the peer certificates away and does not help, since one member with a slow `fdatasync`
    fails a write just the same; and leaving it (F), about one failure in a hundred runs. Rejected on 2026-12-28 and
    still rejected: retrying a failed request (option 3 of #637), because it would hide the handshake between two
    renames, and a longer election timeout (option 4), because it changes the product for the sake of the runner.
77. **Whether a member is the first one is said outside the template (ETCD-028).** Decided by the owner on
    2026-12-28 for issue #671: creating a cluster no longer replaces its first member, the internal kinds may get an
    optional field for it, and no field of the `Etcd` kind changes. The field is `asFirstNode` in the specification
    of an `EtcdNodeDeployment` and of an `EtcdNodeSet`, next to `replicas`, under the name that the field of an
    `EtcdNode` has. The template is then the same before and after the first readiness, so its hash and the
    `EtcdNodeSet` stay, and the set grows from one member to `spec.replicas`. Two other ways were rejected. Leaving
    `asFirstNode` in the template but out of the comparison and the hash, and changing it in the set in place
    (B' of the investigation of #671), needs no field, but makes the template of a set something that changes under
    its members, and after an upgrade two sets of one cluster would compare as equal, so that the rollout could turn
    around. Letting the `EtcdNode` controller decide alone, from the status of the `Etcd` object or from the member
    list (C), needs no field either, but then nothing that is written down once says which member starts the
    cluster, and a wrong answer starts a second cluster. Decision 79 uses such a check only to forbid a new cluster,
    never to allow one for a member that is not marked.
78. **The template keeps the field `asFirstNode` of `EtcdNodeSpec`, and the operator leaves it false there
    (ETCD-069).** The template is an `EtcdNodeSpec`, and an `EtcdNode` still needs the field. A cluster in which the
    replacement of the first member is over has a template with `asFirstNode: false` today, so the template that the
    new version writes is the same, field for field, `computeHash` and the values that `TestComputeHashIsStable` pins
    do not change, and the upgrade starts no rollout. An `EtcdNodeSet` that an earlier version made with
    `asFirstNode: true` in its template is an old set after the upgrade, and the `EtcdNodeSet` controller still
    honors that value when it creates a node from it.
79. **A new cluster is started only while no other member is set up, and that is read from the API server, not from
    the cache (ETCD-155).** The mark of decision 77 is written when the internal object of a member is created, and
    the member may be set up much later, after its machine was created again, after another template took over, or
    after an upgrade. So the `EtcdNode` controller checks again at the moment it would start a new cluster, and joins
    the member as ETCD-151 says when another `EtcdNode` of the cluster has the condition `Provisioned`. Asking whether
    the cluster has become ready for the first time instead was rejected: when the specification changes at that
    moment, the first member that made the cluster ready can be removed while its replacement is still marked as
    first, and that replacement would then wait for a cluster that no longer exists. A read from the cache was
    rejected because a cache that is behind allows what the check is there to forbid.
80. **ETCD-065 is revised, not retired.** What it says, the order in which the first member is replaced, still holds
    for a change of ETCD-060, and is still worth a test of its own, because a cluster of one member is where
    removing before adding loses the cluster (decision 10). Retiring it would also take its tests out in the same
    pull request, which this revision of documents cannot do.
81. **A cluster that is being created during the upgrade may have its first member replaced once (ETCD-069).** Its
    `EtcdNodeSet` has the template of the earlier version, with `asFirstNode: true`, which the new version never
    writes, so the set is an old one and its member is replaced, as the earlier version would have done a moment
    later anyway. Keeping that member would need the comparison of decision 77 that was rejected, for a state that
    lasts minutes in the life of a cluster. A cluster in which the replacement is over is not touched.
82. **A first member whose set-up was not recorded may start a new cluster again, as an exception (ETCD-029).** The
    terms "set up" and "has started" are about the virtual machine, and the operator acts on what it recorded: the
    condition `Provisioned` and the member list, as it does for ETCD-174 to ETCD-178. A set-up of the first member
    that started etcd and failed before the operator recorded it is tried again (ETCD-145), and the operator cannot
    tell that member from one whose etcd never started. When its virtual machine was created again in between, etcd
    therefore starts as a new cluster of one once more, which ETCD-155, ETCD-177, and ETCD-178 would forbid for a
    member that has started. The review of the revision found that, and the exception is written into ETCD-029, to
    which the three refer, rather than into the term "has started", which other requirements use. It is exactly this
    case: a first member, etcd started, the set-up failed before the record, and the machine created again before
    the cluster has become ready for the first time. It is no second cluster: the earlier machine is gone, and by
    decision 79 no other member is set up. It cannot happen after the first readiness, because the cluster becomes
    ready only through a member that is ready, and a member is ready only once its set-up is recorded, so the last
    sentence of ETCD-155 holds without an exception. With a data disk, etcd finds its data and ignores the
    configuration of a new cluster.
83. **The time limits of the end-to-end tests stay as they are.** `waitUntilSettled` allows 15 minutes and the 90
    seconds for which the cluster has to stay as it is. A cluster of three members then takes three set-ups instead
    of four and a removal: about 9 to 13 minutes at the 3 to 4 minutes and 15 seconds per set-up that issue #671
    reports, against about 14 to 20 minutes before. `settleTime` stays at 90 seconds: it no longer waits for a
    replacement to pass, and now shows that none starts. Keeping the log of an operator Pod that a test replaces,
    the second question of issue #671, is a change of the tests alone and not part of this revision.
84. **No record under `docs/adr`, the identifiers, and the status.** The two fields are optional fields of internal
    kinds and cheap to reverse. The new requirements take ETCD-028 and ETCD-029 (forming a cluster), ETCD-069 (next to
    the other requirements on upgrades), and ETCD-155 (adding members), which are free and away from ETCD-199, the
    next number at the end, which the revision for issue #667 is likely to take. The specification goes to
    `approved` with this revision, as with every revision that comes before its code, because the requirements are
    not met yet; the second pull request of the implementation sets it back to `implemented`.

85. **A setup that failed is tried again within five minutes, with no lower bound (ETCD-147).** Decided by the owner
    on 2026-12-28 for issue #667, option 1 there, with the bound of NP-085, and without a change of the API or the
    status. NP-085 also asks for at least 30 seconds between two joins, because every join creates a bootstrap token
    in the workload cluster and resets kubeadm first. A setup of etcd changes nothing that a second run does not keep
    (ETCD-145), so ETCD-147 has no lower bound: one of 30 seconds would make a failure that clears at once, such as a
    write of an object that conflicts with another one, wait 30 seconds where it now waits milliseconds, and it would
    contradict ETCD-152, which tries a refused change again within ten seconds. A virtual machine that does not
    answer yet, the ordinary case at the start of a member, is waited for with its own delay of five seconds either
    way. The wait still grows after each failure in a row, from milliseconds, so a setup that keeps failing is not
    tried again in a tight loop.

86. **`spec.version` is required and has no default (ETCD-199, ETCD-200).** Decided by the owner on 2026-12-29,
    from finding 1 of the review of the API in issue #717, for issue #756. The default `3.5.1` is a version that
    Kubernetes v1.37.0 does not support (ADR 0016), and `ControlPlane` `spec.version` and `Cluster`
    `spec.etcd.version` already have none. From the release that closes M5 (issue #662) on, upgrades are guaranteed,
    and a default cannot be removed before `v1beta1`, so it goes before that release. The default of `spec.replicas`
    stays. ETCD-001 is struck rather than reworded, so that its identifier keeps one meaning. ETCD-199 is the next
    free number, and ETCD-200 sits with the other requirements on upgrades. The revision and its implementation are
    one pull request, because the change is one marker and the specification stays `implemented`.

Decisions 87 to 99 were taken while drafting the revision for issue #734, the update of the etcd minor version
(part M6b of the breakdown of M6, #716), from the result of the experiment of
[#719](https://github.com/kkohtaka/kubernetesimal/issues/719#issuecomment-8180083662). S2 of the breakdown asks that
a change that lowers the version or skips a minor version is rejected. Decisions 88 and 90 were decided by the owner
on 2026-12-29, and decision 98 was confirmed by the owner; the others are the owner's to overrule.

87. **The rejections are rules of the schema (ETCD-201 to ETCD-203), and a CEL rule can compare the versions.** The
    breakdown left open whether it can. It was tried on 2026-12-29 against the API server of the envtest assets,
    1.37.0, with the definition of the `Etcd` kind and the rules added at its root, three at first and four after
    decision 89: eighteen changes of `spec.version`, with and without a `status.version`, were accepted and rejected
    as ETCD-201 to ETCD-204 and ETCD-212 say, and
    a write of the status and an update that leaves the version as it is passed. `split` and `int` take a version
    apart, a rule at the root of an object reads its status, and a transition rule with `oldSelf` sees the version
    before the update. So a user gets the error when the change is applied, with the field named, and the operator
    needs no admission webhook, which INST-002 would make it issue a certificate for. The trial also found the limit:
    the API server refuses a definition whose rules it estimates as too costly, and a message that computed the
    minimum patch version from a map was refused, so the message of ETCD-203 names both minimums as text.
88. **A change is compared with `status.version`, the lowest version that a member runs (ETCD-201 to ETCD-205).**
    Decided by the owner on 2026-12-29: going back in the middle of an update is accepted, and the change is judged
    against the version that the cluster is at, held in the status; a lower minor version after the update, a skip,
    and the next minor version while members of the earlier one remain are rejected. The experiment found that going back during an update works and is the only way out, and
    that the same change after the update is never carried out. A rule that sees only the old and the new
    `spec.version` cannot tell the two apart, and it cannot see that `3.5` to `3.6` to `3.7` applied in a row leaves
    members of `3.5` next to members of `3.7`, the state of the skip in the experiment. So the cluster reports where
    it is, and the rules compare with that. Three shapes of that report were weighed:
    - *The cluster version of etcd alone*, such as `3.6`. It is the truth about what can join, but it has no patch
      version, so the minimum patch version could only be checked against `spec.version`, which says nothing about
      the members that are left (decision 90).
    - *The last `spec.version` at which an update was complete.* It needs a history, cannot be rebuilt for an object
      of an earlier version whose update is in progress, and is too high while a change to a lower patch version is
      in progress.
    - *The lowest version that a member runs, written only while etcd reports the cluster version of its minor
      version.* Chosen. It is computed from what exists, so it survives a restart and an upgrade of the operator.
      Every member runs at least this version, which is what the upgrade guides ask of the minimum patch version. A
      member of a lower version counts from its creation, so the value never promises more than holds. The condition
      on the cluster version of etcd keeps the value at the earlier minor version for the seconds between the removal
      of the last old member and the moment etcd raises its cluster version; without it, a second update applied in
      those seconds would add a member two minor versions above the cluster version, which is a skip.

    The price: the same manifest is accepted or rejected depending on the status, and the
    status is behind by up to a minute, or for as long as the operator does not run. Being behind errs in one
    direction only. The value is then lower than the truth, so a skip is never let through, and a change back can
    be let through when it is too late, which ETCD-209 covers.
89. **While `status.version` is not set, only the patch version can change (ETCD-212).** An object of an earlier
    version, and a new one whose first member has not answered, have no `status.version`. The first draft let the
    `spec.version` before the update stand in for it. The review of the revision found the hole in that: two
    changes in a row before the status is written, from `3.5.37` to `3.6.18` and on to `3.7.5`, are each one minor
    version from the `spec.version` before them, and members of `3.5` are left, which is the skip that decision 88
    exists to stop. So nothing stands in: without a reported version, a change of the minor version is rejected, and
    the message says what is missing. A change of the patch version stays possible, because it cannot skip
    anything, and the minimum patch version is checked once `status.version` is there. For a user this means a wait
    of up to a minute after an upgrade of the operator, and that an object which was created with the wrong minor
    version and has not come up is deleted and created again, which loses nothing. ETCD-064 still holds for every
    change that the rules accept. Accepting every change while the cluster has never been ready was rejected: a
    first member can be up and hold data before the operator has recorded either.
90. **The minimum patch versions are required, for every member and not only for `spec.version` (ETCD-203).**
    Decided by the owner on 2026-12-29: `3.5.32` before `3.6`, and `3.6.11` before `3.7`. The experiment updated once from
    `3.5.31` and once from `3.6.10`, below both minimums, without a difference, and read the reason that the guide
    gives for `3.5.32`, the v2 store, as not applying. There is a reason that does apply. Until 3.5.20, etcd wrote
    the promotion of a learner only to the v2 store, and 3.6 reads its members from the v3 store: after the update a
    promoted member is a learner again, and with two of them etcd 3.6 does not start, with `too many learner members
    in cluster` ([etcd-io/etcd#19557](https://github.com/etcd-io/etcd/issues/19557), fixed in 3.5.20). Until 3.5.24,
    a new member could take the wrong state over from an old one in a rolling replacement that adds a learner,
    promotes it, and removes an old member
    ([etcd-io/etcd#20793](https://github.com/etcd-io/etcd/issues/20793), fixed in 3.5.24), which is what the operator
    does, and 3.5.26 fixed members that were left in the v3 store. Every member of a cluster of this operator but
    the first is a promoted learner. Both clusters of the experiment were created at 3.5.31 or later, so it did not
    meet the defect, and an update from 3.5.23 or earlier was not tried. The rule therefore takes the minimums of
    the guides as they are, `3.5.32` and `3.6.11`, rather than a lower number of our own; for `3.6.11` the guide
    gives no reason and none was found. It costs a user below them one more replacement of every member, 3.5 to 7
    minutes for three members in the experiment. It is checked against `status.version`, not `spec.version`, so that
    `3.5.6` to `3.5.32` to `3.6.18` applied in a row is rejected while a member of `3.5.6` is left (decision 88).
    Loosening the rule later is a compatible change, and tightening it is not. A minor version that is added to the
    supported versions later gets its minimum in the rule in the same pull request.
91. **An update is complete when every member runs `spec.version` and etcd reports the cluster version of its minor
    version (ETCD-206).** The two moments are 3 to 6 seconds apart in the experiment. The later one is taken: it is
    when etcd itself is at the new version, and it is the moment from which going back is rejected, so "complete" and
    "no way back" are one moment for a user. For a change of the patch version the cluster version of etcd does not
    change, and the first half decides. Decided on 2026-12-29 when the questions of the revision were put, not by
    the owner.
92. **One new condition, `VersionUpToDate`, about the version only, and no report that an update is stuck.** A user
    waits for the end of an update with `kubectl wait --for=condition=VersionUpToDate`, and reads from its reason why
    it is not there: members are being replaced, etcd has not raised its cluster version, or the version is lower
    than etcd's and will never be reached. The last is the case in which the experiment found that nothing names
    the cause. The condition does not cover the other changes of ETCD-060, the boot image and the data disk: a
    condition for every replacement is a wider change than issue #734 asks for, and can be added next to this one.
    The order of the reasons is fixed in ETCD-113, so that two implementers report the same one. An update that makes
    no progress because a new member cannot be set up is not given a reason or a time limit of its own: the numbers
    in the message stay the same, and the cause is where it is today, in the conditions of the `EtcdNode` object
    (a known limitation). A time limit would need a value and a decision on what the operator does when it passes.
    The names of the field and of the condition are listed as API changes for the owner.
93. **A lower patch version of the same minor version stays accepted (ETCD-204).** It is accepted today, etcd
    documents no rule against it, and it is the way off a patch version that turns out bad. It was not tried, which
    the known limitations say.
94. **The operator does not refuse a change that the rules let through (ETCD-209).** A second check in the
    controller, which would add no member of a version that the cluster cannot take, would read the same status that
    was behind when the rule let the change through, or need a request to etcd before every addition. The experiment
    showed three times that a lower version that is tried loses nothing: the new member never starts, no old member
    is removed (ETCD-061), and the change forward removes the new member again. ETCD-209 makes that a requirement and
    gives it a reason in the condition. A skip is not let through by a status that is behind (decision 88) or
    missing (decision 89); one that an earlier version accepted is carried out as before.
95. **ETCD-210 promises the API server what was measured, for three or more members, and nothing to other clients
    of etcd.** No request to the API server failed in about 3,100 during five updates and a change back, while its
    etcd client logged that it tried again. A client of the cluster Service that does not try again lost 2 of about
    2,400, both in the second of a removal. The probe of the requirement is the probe of the experiment. The
    experiment had three members and two replicas of the API server; one member and five were not tried, so the
    requirement names three or more and the known limitations name the rest. The requirement has no exception for
    an election that the update did not cause, as ETCD-195 has since issue #637: an update changes the leader
    itself, so the raft term cannot tell the two apart, and no request failed in the experiment. If the end-to-end
    test fails for that reason on a machine that stalls, that is reported and the owner decides, as for ETCD-195.
96. **An update does not wait for a healthy cluster, and the operator takes no snapshot.** The guides ask for both.
    ETCD-061 and ETCD-066 already keep a member from being removed while its replacement is not ready, and no run
    started from an unhealthy cluster, so nothing is known that a check before the update would prevent. A snapshot
    is the subject of the specification of backups (#599, part M6d). Both are known limitations.
97. **ETCD-060 to ETCD-066 are not changed.** The experiment found that they hold across a minor version as they
    are: never more than `spec.replicas` plus one members, never fewer than `spec.replicas` voting members, one
    handover of the leadership, and all data kept. ETCD-207 and ETCD-208 say so for the update and for the change
    back, and add what is specific to a minor version.
98. **The rules do not have to be implemented before the release that closes M5 (issue #662).** The owner agreed
    with this reading of ADR 0019 on 2026-12-29, and decided that the minimum patch versions are recorded as a
    tightening in `docs/api-breaking-changes.md` with issue #735, and that the gap of `hack/crdcompat` stays a note
    here. ADR 0019 says that
    after that release a change of `v1alpha1` is compatible or waits for `v1beta1`, and gives as the meaning that an
    object which the previous release stored has to work with the next one. The specification of upgrades (in
    review as pull request #761) asks in UPG-002 that every stored object is read without an error and that an
    update of it that changes nothing is accepted. The rules meet both: they are transition rules, which judge
    only an update that changes `spec.version`, and ETCD-211 is the requirement. What they reject afterwards was
    either never carried out (a lower minor version), is not supported by etcd (a skip), or can meet the defect of
    decision 90 (below the minimum patch version). The last is the one tightening that rejects a change which the
    experiment saw work, from `3.5.31` and from `3.6.10`. `make api-check` does not report the rules, because
    `hack/crdcompat` does not compare CEL rules, so issue #735 cannot show them that way as it says: the entry in
    `docs/api-breaking-changes.md` is written by hand. Teaching `hack/crdcompat` about rules would change a
    guardrail, and is not part of this work.
99. **The `Cluster` kind, the identifiers, and the status.** `spec.etcd.version` of a `Cluster` object is copied to
    its `Etcd` object (CLUSTER-004). Until the specification of the `Cluster` kind is revised, a change that
    ETCD-201 to ETCD-203 reject is accepted there and the copy is rejected, which is a known limitation. That
    revision is a pull request of its own, once the open work of M5 on that specification is merged. It needs: the
    same four rules on `spec.etcd.version`; something in the status of the `Cluster` object for them to compare
    with, which is the `status.version` of its `Etcd` object copied, because a rule sees only its own object; what
    the `Cluster` object shows while an update is in progress and when its `Etcd` object reports
    `ClusterVersionHigher`; and what it shows when the copy is rejected all the same, because the copied status was
    behind. No record under `docs/adr`: a rule can be loosened and a status field left unused. The new requirements
    take ETCD-201 to ETCD-212, the next free numbers; ETCD-212 was added after the review and stands after ETCD-204
    in the text. The specification goes to `approved`, because the requirements
    are not met yet; the pull request of issue #735 that meets the last of them sets it back to `implemented`.
100. **The internal kinds keep `imagePersistentVolumeClaimRef`, and the shape of the hash stays (issue #769).**
     `EtcdNodeDeployment`, `EtcdNodeSet`, and `EtcdNode` have a field `imagePersistentVolumeClaimRef` of their own,
     which `controllers/etcdnodedeployment/internal/hashshape` pins in the shape that the hash of a template is
     computed from. It names the claim of the boot image whichever field of the `Etcd` object named it, and
     `spec.bootImage.persistentVolumeClaim` already maps onto it, so nothing about it depends on the removed field of
     `Etcd`. Kept as it is, no existing template changes, no hash changes, and no member is replaced; the cost is that
     the old name stays in three internal kinds, which are frozen with the rest of `v1alpha1` from the release that
     closes M5. The alternative was to give them a `bootImage` like the one of `WorkerNode`. That is an incompatible
     change of three definitions, and stored `EtcdNodeSet` and `EtcdNode` objects would lose the field exactly as
     `Etcd` objects do: every template would read as one without an image, and a member whose virtual machine comes
     back (ETCD-174) would get one without a boot volume, unless a release before rewrote them, and there is none.
     The hash would also have to map the new shape onto the pinned one. It was not taken. The coordinator of the
     work decided for keeping on 2026-12-29, for the owner to confirm with the pull request.
101. **An object without a boot image keeps its members, instead of having to be created again (ETCD-068,
     ETCD-213 to ETCD-215).** The owner decided that an `Etcd` object of v0.1.0 loses its boot image with the upgrade
     and has to be created again (issue #769). An experiment on 2026-12-29 showed what the operator did then without
     a guard: it built the template of the members from a spec without a boot image, which is another template, so
     it started a replacement with a fourth member whose virtual machine named a claim without a name and could
     never boot. No ready member was removed, because ETCD-061 waits for the new member. But a member that stopped
     being ready was removed, as a member that is not ready is removed first, and nothing replaced it, because no
     member is added while one is not ready: a cluster of three had two members, with `Ready` `True` and nothing
     reported. Each later failure would cost one more member. The guard leaves the `EtcdNodeDeployment` as it is
     while the object has no boot image, so the members keep booting from the claim that they were created from,
     and a member that fails comes back from it. When the user sets `spec.bootImage.persistentVolumeClaim` to the
     same claim, the template is the one that the members have, because it carries only the name of the claim
     (decision 21) and its hash is pinned (decision 22), so nothing is replaced. This keeps within the owner's
     decision, which accepted a worse outcome, and makes one field after the upgrade enough. Setting
     `spec.bootImage` is accepted on such an object, and so is an update of its metadata, because the API server
     judges an unchanged `spec` by the rules of the validation ratcheting of CRDs, as the experiment showed for a
     `required` field and for a CEL rule alike.
102. **The event is recorded again every 30 minutes, and no condition says it (ETCD-214).** The API server deletes an
     event one hour after it was last written by default, and an object can stay without a boot image for much
     longer, so a single event would be gone when a user looks. A message in an existing condition would put the
     state where `kubectl get` shows it, but the conditions that exist have owners and meanings that do not fit:
     `Ready` and `MembersHealthy` are written by the prober and say whether etcd is healthy, which it is, and
     `VersionUpToDate` and `NameConflict` are about other things. A new condition type was ruled out by the
     coordinator. The repeated event is found by `kubectl describe` and `kubectl events` at any time, and costs a
     requeue of the object every 30 minutes while the state lasts. ETCD-004 and ETCD-067 are retired because their
     field is gone. ETCD-068 is revised rather than retired, because the specification of upgrades names it among
     the requirements for single past changes that stay, and the upgrade from v0.1.0 is still what it is about.

103. **A condition, an event when it becomes `False`, and a field with the earliest end of the validity (ETCD-216 to
     ETCD-221, issue #723).** Decided by the owner on 2026-12-30, as it was recommended: all three. This replaces
     decision 67, which reported nothing. What each of the three costs and gives:
     - *A Warning event alone.* No change of the API. The API server deletes an event an hour after it was last
       written, so it has to be recorded again for as long as the state lasts, as ETCD-214 does, which is a write
       every 30 minutes for up to four months. It is found only by `kubectl describe` or `kubectl events` on the
       `Etcd` object: `kubectl get`, `kubectl wait`, and a monitoring system that reads the conditions of custom
       resources do not see it, and nothing can be built on it for the `Cluster` object.
     - *A condition.* One condition type and three reasons, which cannot be removed once released. It stays for as
       long as the state lasts, has the time since when in `lastTransitionTime`, and is what the other reports of
       this kind are. It is only as fresh as the last write of the operator: while the operator does not run, it
       keeps saying `True`.
     - *A field with the earliest end of the validity.* One optional field, which cannot be removed once released,
       and one write of the status per replacement. It gives no judgement and no cause. But it is a time, not a
       state, so it stays true while the operator does not run, and a user or a monitoring system can compare it
       with the clock without the operator. A certificate is not replaced while the operator does not run (a known
       limitation), so this is the one cause that a condition cannot report.

     The three together cover each other: the condition is the report, the event is the notice at the moment it
     changes, as ETCD-103 and CLUSTER-132 have it, and the field holds when the operator does not. An event per
     failed attempt was not taken: an installation that fails is tried again every 30 seconds.
104. **The report is about the state of the certificates, not about attempts (the term "overdue", ETCD-217).** "The
     replacement keeps failing" could be counted from the first failed attempt. That needs the time of the first
     failure to be stored, sees only the failures that reach the code that counts them, and misses a replacement
     that is never tried: a reconciliation that fails earlier, an operator that did not run, a defect. A certificate
     that is still in use after it should have been replaced shows all of them, and whether it is so follows from
     the certificate, the validity, and the clock alone, so a restart of the operator, a status that was emptied, and
     a restore from a backup lose nothing. The cost is that the report does not say why (decision 109).
105. **The grace period is one hour, or a twelfth of the validity when that is less (the terms).** Decided by the
     owner on 2026-12-30, as it was recommended: one hour after the certificate became due. A replacement that works
     takes a minute. The operator's own waits are 30 seconds after a failed installation,
     at most five minutes after a failed setup (ETCD-147), and ten minutes for a command in a virtual machine, so
     after an hour a replacement has failed several times over. With the default validity the report then comes
     about 121 days before the expiry. A twelfth of the validity keeps the order due, overdue, expired for the short
     validities of the tests: with ten minutes, a certificate is due after 6 minutes 40 seconds, overdue after 7
     minutes 30 seconds, and expires after ten minutes. With a validity under 24 minutes the grace period is shorter
     than the two minutes that ETCD-193 gives a replacement, so a replacement that is within its times can be
     reported for a moment; such a validity is for tests. The alternatives were the first failed attempt, which also
     reports what the next attempt repairs, and a day.
106. **A certificate that is due only because it is valid for too long is not overdue (the term "overdue").** The
     certificates of ten years of an earlier version, and every certificate after the validity was lowered, are due
     at once (decision 60), and nothing in them says since when. Reporting them after a grace period would need a
     stored time. They are far from their end, which is what the report is for, so they are reported like every
     other certificate, once less than a third of the validity is left. Until then `status.certificatesExpirationTime`
     shows an end that is further away than the validity, and a replacement that keeps failing for them is only in
     the log, which is a known limitation.
107. **The part that checks the health of etcd computes the report, not the part that replaces certificates
     (ETCD-217).** A reconciliation of the `Etcd` or the `EtcdNode` object that fails is one of the causes to
     report, and a report that is computed at the end of that reconciliation would fail with it. The prober of the
     `Etcd` object already runs on its own schedule, reads the client certificate for every probe, reads the
     internal objects of the members for `status.version`, and writes its conditions with its own field manager. It
     gets the new condition and the field. This is the answer to the question of issue #723 for a management
     cluster that runs on itself (#403): the report needs neither SSH, nor an answer of etcd, nor a reconciliation
     that succeeds, and it is written while the certificate is still valid and the API server still works.
108. **Which certificates a member uses is recorded when they are installed (ETCD-217, ETCD-220).** The Secret
     `member-tls-<member>` holds the new certificates before they are installed (decision 66), so the Secret alone
     would say that all is well exactly while an installation fails. The internal `EtcdNodeStatus` gets
     `installedCertificateNotAfter`, the earlier end of the validity of the serving and the peer certificate that
     were installed last, written with `installedCertificateSerial`. It is a fact about the past, so it stays right
     while later installations fail. The alternative was to read the certificate that each member presents on every
     probe, which also sees a change that someone made in the virtual machine by hand. It does not see the peer
     certificate, says nothing while the member does not answer, and needs the fake etcd of envtest to present what
     the fake command runner installed. It was not taken, except for an etcdadm member without a Secret, for which
     the operator has nothing else (decision 63).
109. **The report does not say why (ETCD-218).** The cause is known only to the attempt that failed, and decision
     104 reports without one. The message and the event say that the cause is in the log of the operator. Putting
     the last error into the message, as ETCD-115 does for a member that is not ready, means carrying it from the
     `EtcdNode` reconciler to the prober of the `Etcd` object through one more internal field, in words that do not
     change from attempt to attempt. It can be added later without changing what this revision adds.
110. **The etcd client certificate of the API server is reported on the `ControlPlane` object (CP-250, CP-251).** The
     owner saw this on 2026-12-30 and approved the revision without changing it. Its Secret belongs to the
     `ControlPlane` object, and the `Etcd` controller does not read `ControlPlane` objects: the dependency points the
     other way (CP-020). The control plane specification gets the same report for the one certificate, with a condition
     and a field of its own name, because a `ControlPlane` object has other certificates, valid for ten years, that a
     name such as `CertificatesUpToDate` would seem to cover. The additions to that specification are kept to two
     requirements, because pull request #797 revises it at the same time.
111. **The `Cluster` object shows nothing, and this revision does not change that: it gets a condition of its own in
     a revision of the specification of the `Cluster` kind of its own.** Decided by the owner on 2026-12-30. `Ready`
     of a `Cluster` object follows `Ready` of the `Etcd` object and `Available` of the `ControlPlane` object
     (CLUSTER-072), which stay `True` until a certificate has expired. Showing the report there is a change of the
     specification of the `Cluster` kind, which pull request #797 revises now, and was a choice between a new
     condition type on the main kind and a cluster that works and is not `Ready`. The owner chose the condition of
     its own, specified in a revision of its own after pull request #797 is merged. Until that is implemented the
     specifications say that the `Cluster` object does not show it.
112. **The names.** The owner saw them on 2026-12-30 and approved the revision without changing one.
     `CertificatesUpToDate` follows `VersionUpToDate` and `BootImageUpToDate`, and is
     `True` when all is well, as every condition of this kind but `NameConflict`. The field ends in `Time`, as the
     API conventions of Kubernetes ask of a field that holds a time. No printer column is added: the columns of
     `kubectl get` are part of what a user sees, and the owner has not asked for one.
113. **The field does not count the authority or `peer-<name>` (ETCD-221).** The field says when the first
     certificate expires that the operator replaces. The authority is valid for ten years and is not replaced
     (#724); counted in, it would be the earliest end only in the last year of the authority, and would then be
     right to worry about, but the field would no longer mean "replaced before this time". It belongs to the
     rotation of the authorities. The certificate of `peer-<name>` is used for nothing (decision 70).
114. **No record under `docs/adr`.** The condition, the field, and the times can each be revised in this
     specification. What cannot be undone after the release that closes M5 is the existence of the field and of the
     condition type, which the owner decided on 2026-12-30 (decisions 103 and 112).
115. **The row `ClusterVersionHigher` of ETCD-113 no longer says that etcd cannot go back.** etcd has a procedure
     for a downgrade, which restarts the members in place with the older binary, and it is the operator that does
     not carry one out, as the known limitation that names #804 says since pull request #800. The row now says that
     the operator does not take a cluster back to an earlier minor version. The message in
     `controllers/etcd/version.go` still has the old words. It follows with the implementation of this revision,
     with the test of ETCD-113 that reads it, and until then the specification lists it under "Differences from the
     current behavior".

116. **The size is an object `spec.virtualMachine` with `cpus` and `memory`, not the resources of Kubernetes
     (ETCD-224, issue #840).** Decided by the owner on 2026-12-30, as it was recommended. It was open question 1 of
     the specification, because the names cannot be changed
     once a release contains them, and `v1beta1` copies the schema. The owner decided on 2026-12-30 that a user
     chooses "the memory and the CPU of a member". What KubeVirt offers for that, and what each form would mean:
     - *`spec.domain.resources`, in the form of Kubernetes.* KubeVirt takes `requests` and `limits` for `cpu` and
       `memory`. The memory of the guest is `requests.memory`, unless `spec.domain.memory.guest` says otherwise
       (the comment of `Memory.Guest` in
       [schema.go](https://github.com/kubevirt/kubevirt/blob/v1.10.0/staging/src/kubevirt.io/api/core/v1/schema.go):
       "Defaults to the requested memory in the resources section if not specified"). The number of virtual CPUs,
       when `spec.domain.cpu` is not set, is the CPU limit, or else the CPU request, as a whole number
       (`GetCPUTopology` in
       [vcpu.go](https://github.com/kubevirt/kubevirt/blob/v1.10.0/pkg/virt-launcher/virtwrap/converter/vcpu/vcpu.go)).
       A limit is a limit of the Pod that runs the virtual machine. So `requests: {cpu: 500m, memory: 2Gi}` with
       `limits: {cpu: 2, memory: 4Gi}` is a guest of two virtual CPUs and 2 GiB whose Pod is killed above 4 GiB
       plus what KubeVirt adds. A user who knows Pods does not read it that way, and the quota and the warning
       would need a rule for which of the two memories counts.
     - *Two numbers of the guest.* `spec.domain.cpu.cores` sets the cores of the guest
       ([Virtual hardware](https://kubevirt.io/user-guide/compute/virtual_hardware/#cpu)), and the memory request
       sets its memory. These are the two numbers that the experiment of #795 varied or looked at, and that the
       quota and the warning are computed from. KubeVirt's own instance types describe a size the same way, as
       `cpu.guest` and `memory.guest`.

     Taken: the second, in an object, so that further settings of the virtual machine have a place and the
     `NodePool` kind can get the same type later, as it shares `BootImage`. The cost is that a user cannot say what
     the management cluster reserves for the CPU, nor set a limit (decision 119); both can be added to the object
     as optional fields. `cpus` is the number that the guest sees, whatever KubeVirt calls the field it goes into.
     Not taken either: two fields directly under `spec`, which is one level shorter and has no room to grow.
117. **The smallest size is the size of today, one virtual CPU and `2Gi`, and there is no maximum (ETCD-224).**
     Open question 2. Shown to the owner as it is written, and approved with the revision on 2026-12-30.
     Every member that the operator has ever created had this size: the envtests
     cannot tell, but every end-to-end run and both experiments (#778, #795) ran it, and nothing smaller. The
     set-up of a member downloads and unpacks etcd in the guest, and etcd alone took 190 to 320 MB with a small
     database in #795. Whether `1Gi` carries that on the reference image was not tried. A rule that is loosened
     later breaks nothing; one that is tightened later rejects objects that a release accepted. So the bound starts
     at what is known, and can be lowered when someone has run less. No maximum: the largest size that makes sense
     depends on the nodes of the management cluster, which the schema cannot know, and a size that does not fit is
     handled by ETCD-229. The quota stops following the memory at `16Gi` and the warning size at `32Gi`
     (decisions 122 and 125), and more memory than that is accepted all the same.
118. **The defaults are inside the object, and an object without the field stays without it (ETCD-224,
     ETCD-227).** A default on `spec.virtualMachine` itself would be applied by the API server to every stored
     object when it is read, which would show a field that the user did not write and that the previous release
     did not store. With the defaults on `cpus` and `memory` only, they apply when the user writes the object, also
     an empty one. The default size is then written in two ways, absent and `{cpus: 1, memory: 2Gi}`, and ETCD-227
     makes them the same thing, so that writing down the default, or removing it, replaces no member. Without that
     requirement a user who adds `memory: 2Gi` for clarity would replace every member for nothing.
119. **What the VirtualMachineInstance gets (ETCD-226).** The memory as `spec.domain.resources.requests.memory`,
     as today, and for more than one virtual CPU `spec.domain.cpu.cores`. For one virtual CPU nothing is set, as
     today, and KubeVirt gives the guest one. So the VirtualMachineInstance of a member of the default size is
     what it is today, field for field. No CPU request: KubeVirt then asks for a tenth of a CPU for each virtual
     CPU by default (`cpuAllocationRatio`,
     [Node overcommit](https://kubevirt.io/user-guide/compute/node_overcommit/#node-cpu-allocation-ratio)), which
     is what it asks for a member today. The memory is requested in full, with what KubeVirt adds for running the
     guest. No limit. In #795 no member used more than half of its one CPU, also in the runs that failed, so the
     CPU is the lesser of the two fields, and it is there because the owner asked for both and because etcd's
     hardware recommendations pair more memory with more CPUs.
120. **A change of the size replaces the members, as a change of the boot image does (ETCD-060, ETCD-228).** The
     issue says so. KubeVirt can add memory and CPUs to a running virtual machine in some configurations, which
     needs live migration, and the members cannot be migrated (a known limitation: the bridge binding). A member
     that is replaced gets its whole database from the others again, which took about 80 seconds for each member
     at 489 MB in #795.
121. **A new member that cannot be scheduled removes nothing, and the operator says so (ETCD-229, ETCD-230).**
     Open question 6. Shown to the owner as it is written, and approved with the revision on 2026-12-30.
     This is what ETCD-061 already gives: the old member goes after the new one is
     ready, and a virtual machine that does not start is never ready. A member is added to the member list of etcd
     only when it is set up over SSH (ETCD-151), which needs a running virtual machine, so the cluster does not
     even have a learner that it waits for, and its quorum is what it was. ETCD-229 states it, for every change
     and not only for the size, because nothing claimed it. What was missing is a report: in #835 the virtual
     machine of a third member did not start for lack of memory, and only the `EtcdNode` object knew. KubeVirt
     copies the condition `PodScheduled` of the Pod onto the VirtualMachineInstance when it is `False`
     ([lifecycle.go](https://github.com/kubevirt/kubevirt/blob/v1.10.0/pkg/virt-controller/watch/vmi/lifecycle.go)),
     with the reason `Unschedulable` that the scheduler of Kubernetes sets
     ([Pod conditions](https://kubernetes.io/docs/concepts/workloads/pods/pod-lifecycle/#pod-conditions)). The
     report is an event that is recorded again every 30 minutes, as ETCD-214 has it, and a message in the
     condition of the member. No condition type of the `Etcd` kind: `MembersHealthy` already says that a member is
     missing, and a condition for "a change is not making progress" is a larger thing than this revision (a known
     limitation). Not taken: to remove an old member first, which a cluster of one member without a data disk
     does not survive, and to give up after a time. What the `Cluster` object shows of it is left to #835.
122. **The quota follows the memory upwards only: half of the memory, at least etcd's 2 GiB and at most 8 GiB
     (ETCD-231).** Decided by the owner on 2026-12-30, as it was recommended (open question 3). What etcd does,
     from its documentation and source:
     - The default quota is 2 GiB and "8 GiB is a suggested maximum size for normal environments"
       ([System limits](https://etcd.io/docs/v3.7/dev-guide/limit/), `DefaultQuotaBytes` and `MaxQuotaBytes` in
       [quota.go](https://github.com/etcd-io/etcd/blob/v3.7.5/server/storage/quota.go)).
     - The quota is compared with the size of the file, not with what is in use: `Available` in the same file
       computes `be.Size() + cost < maxBackendBytes`.
     - When a member would go over it, "etcd raises a cluster-wide alarm that puts the cluster into a maintenance
       mode which only accepts key reads and deletes. Only after freeing enough space in the keyspace and
       defragmenting the backend database, along with clearing the space quota alarm can the cluster resume normal
       operation" ([Space quota](https://etcd.io/docs/v3.7/op-guide/maintenance/#space-quota)). Each member checks
       with its own quota when it applies a write, and raises the alarm for all.
     - A member that joins gets the database as a copy of the file, free pages included (`WriteTo` in
       [tx.go](https://github.com/etcd-io/bbolt/blob/v1.4.0/tx.go) of bbolt writes the whole size of the file). So
       replacing a member does not make its file smaller. This is read from the source and was not tried.

     #795 recommended a quota that follows the memory, because the default member fails at about half of the
     default quota, without the alarm. Half of the memory is where that member failed in every run (1 GB of
     `2Gi`); for larger members it is inferred, and it errs on the low side, since the memory that etcd needs
     beside the file (150 to 930 MB in #795) does not grow with the member. What it would do to clusters that
     exist decides the form:
     - *Downwards too, 1 GiB for the default size.* The quota is a line of the configuration of etcd in the
       virtual machine, read when etcd starts. Changing it in a member that exists is a command in its virtual
       machine and a restart of etcd, which an upgrade must not cause (UPG-015). So it would come with new
       members only. A cluster of the default size whose file is over 1 GiB then gets the alarm with the first
       member that is added afterwards, for a scale-up or an update of etcd, and accepts no writes: a Kubernetes
       cluster on it loses its Leases within seconds. Such a cluster is in trouble already, by #795, but it
       answers between its compactions, and the way out of the alarm is by hand. To be safe the operator would
       have to hold a replacement back while a file is over the new quota, and to disarm alarms after a resize.
     - *Upwards only.* A member of up to `4Gi` has no quota in its configuration and keeps etcd's default, so the
       configuration of every member that exists, and of every member that is added to a cluster of the default
       size later, is what it is today. No quota is lowered by this revision. A member of `8Gi` gets 4 GiB and one
       of `16Gi` or more gets 8 GiB, so a larger member is not stopped at 2 GiB, which is the reason to touch the
       quota at all once the size can be chosen.

     Taken: upwards only. The cost is that the default member keeps a quota it cannot serve, which the warning has
     to cover (a known limitation). Not taken either: a field for the quota, which can be added later next to
     `memory` and would then take precedence, and no change. A smaller size can still lower the quota, from 4 GiB
     to 2 GiB for a change from `8Gi` to `4Gi`: the user asked for it, the condition reports the alarm, and the
     known limitations say what happens.
123. **The quota is written only when it is not etcd's default (ETCD-231, ETCD-232).** `quota-backend-bytes` is the
     key of the flag `--quota-backend-bytes` in the configuration file
     ([config.go](https://github.com/etcd-io/etcd/blob/v3.7.5/server/embed/config.go)). Leaving it out for members
     of up to `4Gi` is what keeps the configuration of a member of the default size byte for byte, so the test of
     the upgrade can compare files. The operator computes the quota from the memory in the template of the member
     when it sets the member up, and stores it nowhere.
124. **The warning is a condition and an event, without a field (ETCD-233 to ETCD-237).** Decided by the
     owner on 2026-12-30, as it was recommended (open question 4).
     For certificates the owner chose a condition, an event, and a field (decision 103). The condition is
     the report, which `kubectl get`, `kubectl wait`, and a monitoring system read, and which the `Cluster` object
     can copy. The event is the notice when it changes. The field was there because a time stays true while the
     operator does not run. A size does not: it would be written with every check, every three minutes for every
     cluster, and each write wakes everything that watches the object. The message carries the warning size, which
     does not change, and the current size is one `etcdctl endpoint status` away. A field `status.databaseSize` can
     be added later, compatibly, when someone needs it in the API.
125. **The warning is computed from the size in use, at a fifth of the memory of the member (the term "warning
     size", ETCD-233).** Decided by the owner on 2026-12-30, as it was recommended (also open question 4).
     The operator already sends a status request to every member for
     `MembersHealthy` (`MemberStatus` in `etcdclient`), and throws the answer away. The answer has both sizes,
     `dbSize` and `dbSizeInUse`
     ([rpc.proto](https://github.com/etcd-io/etcd/blob/v3.7.5/api/etcdserverpb/rpc.proto), `StatusResponse`), so
     either costs nothing more.
     - *In use.* It is what the result of #795 is stated in, and what the user documentation gives (about
       500 MB). It falls when objects are deleted and the API server compacts, so a user can act on it and the
       condition can become `True` again without a defragmentation.
     - *The file.* It is what takes the memory: the same data failed in a file of 1.08 GB and ran cleanly in one of
       0.75 GB (rows 7 and 9 of #795). But it only falls by a defragmentation, which the operator never does
       (ADR 0021) and which killed etcd on a default member. A warning that only a risky operation by hand can
       clear is a poor warning.
     - *The share.* A quarter of the memory of the default member is 512 MiB, the "about 500 MB" of the
       documentation, where small objects still ran cleanly and objects of 100 kB already cost two requests. The
       warning is to come before that, so it is four fifths of it, a fifth of the memory. A share of the quota was
       not taken: for the default member the quota is four times what it serves.

     For members above `32Gi` the warning size stays at four fifths of the largest quota, so that it is always
     below the quota of the member. With every member judged by its own memory, a change to a larger size turns the
     condition `True` when the last old member is gone.
126. **The condition comes back to `True` only below nine tenths of the warning size (ETCD-233, ETCD-234).** The
     size in use rises between two compactions of the API server, every five minutes, and falls with each. A
     database at its warning size would cross the line twice in five minutes, with an event each time. The tenth
     is a guess at how much a cluster writes in five minutes. The rule needs the stored condition, as the rule for
     the event does, and nothing else.
127. **The space alarm is reported and not repaired (the reason `QuotaExceeded`, ETCD-237).** The status answer
     lists the alarms of the cluster in `errors` (`Status` in
     [maintenance.go](https://github.com/etcd-io/etcd/blob/v3.7.5/server/etcdserver/api/v3rpc/maintenance.go)), so
     the operator learns of it for free. Disarming is the last step of a recovery by hand, after space was freed.
     An operator that disarms by itself has to know that space was freed, or the alarm comes back with the next
     write, and it would do so on a cluster that is read-only for a reason. Not part of this revision; a known
     limitation says that the alarm stays after a resize.
128. **While no member answers, the condition keeps its value, and before the first answer there is none
     (ETCD-233).** The other choice is `False` with a reason of its own, which makes every new cluster and every
     short outage look like a database problem to whoever alerts on the condition. `Ready` and `MembersHealthy`
     already say that members do not answer. `status.version` waits in the same way (ETCD-205).
129. **The part that checks the health of etcd computes the condition (ETCD-233).** It has the status answers, its
     own schedule, its own field manager, and since issue #723 a recorder for events. The five minutes of ETCD-234
     are its interval of three minutes while the cluster is healthy.
130. **The `Cluster` object gets a condition of its own, and not one shared with a missing member (CLUSTER-161).**
     Open question 5. Shown to the owner as it is written, and approved with the revision on 2026-12-30;
     decision 77 of the [plan of clusters](../cluster/plan.md) has the reasons.
     #835 is not specified here.
131. **No record under `docs/adr`, and the numbers.** The field, the condition, and the shares can each be revised
     in this specification, and what cannot be undone, the names and the minimum, was before the owner as open
     questions 1 and 2. The requirements take ETCD-224 to ETCD-238, the next free numbers, and the specification
     stays `approved`.
132. **ETCD-210 covers every change that replaces or removes members, not only the update of the minor version
     (decided by the owner on 2026-12-30, question 1 of the revision for issue #838).** The investigation saw failed
     writes in each of seven changes that removed a member: the minor version, three patch versions, the boot image,
     `spec.dataDisk`, and a decrease of `spec.replicas`. What fails them is in the removal of a member, and so is the
     fix. An increase removes no member and failed nothing, and it is not named, because only the increase from one to
     three was tried. The requirement keeps "three or more before and after": with fewer, decision 136 stops nothing.
     A change of the size of the members (ETCD-228) is a change of ETCD-060, so it is covered as well; it was not
     tried, since it did not exist when the run was made.
     - **What it costs.** The probe runs in one more end-to-end test, of a replacement that is not an update of the
       minor version. A decrease has no end-to-end test with three or more members after it, which needs a cluster
       of four: its promise rests on the envtests of the steps and on the removal that it shares.
     - **Not taken: the update of the minor version only.** The code would be the same, and a user would have no
       word on the changes that happen more often.
133. **etcd is stopped by a command in the guest (A), not by shutting the virtual machine down (A2) (decided by the
     owner on 2026-12-30, question 2).** [ADR 0023](../../adr/0023-stopping-etcd-before-its-member-is-removed.md)
     records it. Worked out against the three texts that the two ways touch:

     | | A: `systemctl stop etcd.service` over SSH | A2: delete the VirtualMachineInstance, then remove the member |
     |---|---|---|
     | ETCD-052 | Kept: the member is out of the member list before its virtual machine is deleted. | Turned around. The requirement, the test of it, and the note under ETCD-053 change. |
     | ETCD-154, ETCD-163 | Revised: one command, the stop. Nothing when the `Etcd` object is deleted. | Kept. |
     | ADR 0010 | One sentence changes: "Nothing is run in the guest to leave the cluster." The member still leaves through the API only. | Kept in its words. Its order, "removes the member through the API, and then deletes the virtual machine", changes. |
     | Tried | Nine removals in the investigation. | No. Whether both reference images stop etcd in order on the shutdown that KubeVirt asks for, before the network of the guest goes and within the grace period of KubeVirt, is not known. The operator sets no grace period today. |
     | When it does not work | The command fails or hangs: the operator goes on without it after at most 90 seconds (ETCD-246). | The guest does not shut down in time: KubeVirt kills it, with requests in flight, which is the third cause of #838. |
     | Taking it back | etcd starts again, by itself (ETCD-247). | The virtual machine is created again from the data disk (ETCD-174), by the operator and KubeVirt, while the object of the member is being deleted, which nothing does today. |
     | Time without the vote of the member | The stop: seconds. | The shutdown of the guest and the end of its Pod: tens of seconds. |
     | Depends on | SSH to the member: the key, the host key, the login user. | KubeVirt and the API server of the management cluster. |

     The comment on issue #838 said that A2 was the one to look at first, because it leaves ETCD-154 and ADR 0010
     alone. Worked out, what A2 leaves alone is the smaller thing. ETCD-052 is what keeps a cluster from having a
     member in its list whose machine is gone, and the last two rows are what decide for a management cluster that
     runs on itself (decision 142).
134. **The operator moves the leadership itself, before the stop, to the oldest ready member that is built from the
     present specification, and waits for one when none is ready (ETCD-241 to ETCD-243, ETCD-250).** The owner decided
     on one move on 2026-12-30, and on the wait on 2026-12-31, as it was recommended, when the review of the pull
     request of the revision asked. Today `handOverLeadership` asks the first other started member of the member list,
     which is often an old member that is removed next, so the leadership moves up to once for each member. A member
     of the present specification is not removed by a replacement. For a decrease, ETCD-242 writes down what
     `pickEtcdNodeToDelete` does, so that the oldest ready member is the one that is removed last. etcd would move the
     leadership by itself when a leader is stopped, as it did in the experiment, but to the member that it picks, so
     the operator asks first and stops only a follower.
     - **The wait.** ETCD-061 has a new member ready before an old one is removed, so a ready member of the present
       specification is there unless that member stops being ready in between. The operator then waits for it, and
       does not move the leadership to an old member as it does today, which would move it a second time when that
       member is removed. The first text of the revision kept that move and made ETCD-243 conditional; the owner
       decided against it.
     - **What it costs.** The member that leads is being removed, so it is out of the cluster Service, and it keeps
       leading for as long as the new member is not ready. The rollout does nothing while a member is being removed,
       so no member is added or removed in that time, and nothing ends the wait but the new member, a change of the
       specification, or the deletion of the `Etcd` object (ETCD-250). A replacement whose new member is not ready
       does not go on in any case, because ETCD-061 removes no further old member then. The wait was not tried on real
       machines: in the run of 2026-12-30 a ready member was there at each of the 13 moves. It adds no call to etcd
       and no command, so the envtests carry it.
     - **Where the move of today stays.** When no member of the present specification exists, there is nothing to wait
       for. In a change of ETCD-210 that is so in one case: the specification changes again while a replacement is in
       progress (ETCD-063). The cluster then has `spec.replicas` plus one ready members, none of the latest
       specification, and `stepRollout` removes one of the oldest set before it adds the first new one, because the
       surge is one. If that member leads, the leadership goes to another started member, which the change removes
       later, and once more from there. ETCD-061 lets only one ready member go before the first new member is ready,
       so this happens at most once in a change, and ETCD-243 and ETCD-239 count it: two moves, and at most two failed
       requests of the client, in a change that begins while a replacement is in progress. To wait there would wait
       for a member that the rollout cannot add. The change back of ETCD-208 is not such a case: the members of the
       earlier version are of the present specification again.
     - **ETCD-064.** A cluster that has not become ready has one member, with no other to give the leadership to, so
       it is removed without a move, as today. No API server uses that cluster yet.
     - **Not taken: to move the leadership at the beginning of a change.** It is one move as well, but it moves also
       when the leader stays, as in a decrease that removes followers only.
135. **The exception of ETCD-239 has numbers that a test can fail (decided by the owner on 2026-12-30,
     question 3).** Less than one second between
     the failed requests of one change, an answer to each within the ten seconds of the client, and no failed list.
     etcd gives up a move of the leadership after its election timeout, one second, during which the leader accepts
     no proposal: its own are answered at once (`raft proposal dropped`), and those that a follower passed on are
     answered when the follower gives up, after seven seconds (`etcdserver: request timed out`). That is known from
     the source of etcd 3.6.18 and 3.7.5. Seen, at the stops of a leader by the experiment and by hand: the failed
     requests were sent in the 120 to 280 ms of the move, all were answered after seven seconds, and none of 38 had
     been applied. The move by the operator before the stop, which is what ETCD-241 asks for, was seen in the run of
     2026-12-30: 13 moves, the failed requests of each sent within 0.12 seconds, answered at once or after seven
     seconds, none applied. The requirement does not say that a failed write was not applied: the
     source does not rule it out, and 23 of 48 writes that failed with a broken connection on the unchanged
     operator had been applied.
136. **Nothing is stopped unless the members that are left are a quorum (ETCD-244, ETCD-245; decided by the owner
     on 2026-12-30, question 5).**
     etcd commits the removal of a member with the quorum of the member list that still has it. With two voting
     members a stopped one leaves one of two, and the removal can never be committed. So the operator stops a
     member only when the other voting members that answer are more than half of all, which three members are the
     fewest to allow. With one or two members the removal stays as it is, and ETCD-210 does not speak of them. The
     same rule keeps the operator from stopping a member while another one is down.
137. **An etcd that was stopped comes back by itself (ETCD-247; decided by the owner on 2026-12-30,
     question 4).** The script arms a timer in the
     guest before it stops the unit. In the normal case the virtual machine is deleted long before the timer runs.
     - **What it costs.** A transient timer unit in the guest, `systemd-run` as one more thing that an image needs,
       which every image with systemd has, and an end-to-end test that waits three minutes.
     - **Not taken: the operator starts it again.** It needs the time of the stop in the status of the `EtcdNode`
       object, and does nothing while the operator does not run, which is one of the two cases that it is for.
     - **Not taken: nothing.** The time is seconds when nothing fails. When a second member fails in those seconds,
       a cluster of three stops writing until that member is back.
138. **A member whose virtual machine does not take the command is removed without it, after at most 90 seconds
     (ETCD-246), and the operator waits at most 30 seconds for the EndpointSlice (ETCD-244).** Both count from the
     deletion timestamp of the `EtcdNode` object, which survives a restart of the operator, so no time is stored.
     ETCD-053 holds as before: a member that does not answer etcd is not even tried (ETCD-245).
139. **No field is added for the steps, and a restart of the operator repeats them (ETCD-248).** Each step reads
     the state that it changes: whether the member leads, whether it answers, whether it is in the member list.
     The stop is harmless on a unit that has stopped. `status.IsMemberFinalized()` keeps the removal from being
     asked for twice, as today, and from then on no command is run.
140. **An upgrade of the operator carries a removal on with the new steps (ETCD-249).** The old operator leaves a
     member either in the member list or out of it with the status that says so, and the new one reads the same
     two states. An etcdadm member is stopped by the same command. If its unit has another name, the command fails
     and the member is removed without the stop (ETCD-246), as today. UPG-045 asks for nothing more. ETCD-243 can
     only count from the upgrade on.
141. **Nothing is stopped when the `Etcd` object is deleted.** The cluster goes as a whole, no member is taken out
     of the member list (ETCD-070), and no client is promised anything. ETCD-154 keeps that half as it was.
142. **Checked against a management cluster that runs on itself (issue #403).** In stage 1 the operator runs in a
     management cluster and the API server of the target cluster is a Pod there: that is the case that ETCD-210
     describes. In stage 2 the operator, KubeVirt, and the API server that they use all depend on the etcd cluster
     that is being changed. What follows for this revision:
     - The exception of ETCD-239 then hits the operator itself. A write that is answered after seven seconds can
       cost the operator its leader election, whose renewal has ten seconds by default, so the operator may restart
       in the moment of the move. ETCD-248 makes that safe. The same holds for the other components of the control
       plane, which is a matter of their specifications in M8.
     - The stop reaches the guest over SSH and needs no write to the API server. A2 needs KubeVirt and the API
       server to delete the machine, and again to bring it back.
     - A cluster that loses its quorum has no operator to help it in stage 2. That is why the stopped etcd comes
       back by a timer in the guest and not by the operator (decision 137).
     - Not answered here: which addresses the API server of stage 2 uses for etcd. ETCD-210 speaks of the API
       server of a `ControlPlane` object, and the specification of M8 has to say it again for its own.
143. **Corrected on 2026-12-30: decision 95, decision 31, and decision 61 of the plan of clusters.** Decision 95 says
     that the etcd client of the API server "tried again". It does so for reads only, and ETCD-210 as decision 95
     took it never held for writes (issue #838). The experiment of #719 sent one patch a second, which is too few
     to meet the second of a removal often. Decision 31 says that nothing is run in the guest when a member leaves:
     since decision 133 the stop is. The texts of both stay above as they were decided. Decision 61 of the plan of
     clusters is corrected in its place.

144. **A ready member that fails one health check is asked a second time (ETCD-251 to ETCD-253).** Decided by the
     owner on 2026-12-30 for issue #627: when one health check of a ready member fails, it is tried again, and
     `Ready` becomes `False` only when the second try fails too. The end-to-end test of ETCD-194 keeps its timing,
     and the issue stays #627, in M6. The cause is in
     [the comment of 2026-12-30 on the issue](https://github.com/kkohtaka/kubernetesimal/issues/627#issuecomment-8222075310):
     the health check of the operator met the time between the renames of `server.key` and `server.crt` (ETCD-193),
     etcd refused the handshake, the status request gave up after its one second without a second dial, and a
     member that had not stopped was not ready for five seconds, against ETCD-194. The cost is a change of when a
     member counts as not ready, at most four seconds later than today (decision 146), a prober that holds one of
     its workers for up to seven seconds in place of three, and that a ready member whose etcd fails one health
     check and answers the next is never shown as not ready; that is the purpose, and such a failure is still in
     the log (decision 146). Not taken:
     - **One file that holds the key and the certificate** (B), the fallback that the risks named. It removes the
       time between the renames for every client, and changes the files of ETCD-140, the configuration of etcd in
       every member, and needs a way to bring the members that exist there without the restart that ETCD-194
       forbids. Other clients that are refused once dial again, as before.
     - **A prober that does not ask a member while its certificates are installed** (C): two writers that would
       have to know of each other, where each writer of the status owns its fields ([Who owns
       what](#who-owns-what-etcd-111)), for less than the second try gives.
     - **Another validity in the end-to-end test** (D), which would leave the fault and stop the test from finding
       it. The test's ten minutes put the third health check of a member, 360 seconds after it became ready, on
       the replacement, 400 seconds after the certificates were issued, in most runs, and that is what proves the
       fix.
     - **A weaker ETCD-194** (E), which would allow a member to be not ready for some seconds during a replacement
       for any reason.
     - **Leaving it** (F): two failures of ETCD-194 in 329 jobs of the shard.
145. **The second health check starts one second after the first one failed (ETCD-251).** Decided by the owner
     on 2026-12-30, as it was recommended; the first decision of that day said "at once". A health check does not
     always take a second to fail: a handshake that etcd refuses fails `/health` within milliseconds, and a second
     health check right after it can fall between the same two renames, which are several commands apart (see
     [the risk](#what-a-running-etcd-the-api-server-and-the-operator-do-with-a-replaced-certificate)). On
     2026-12-30 it was the status request that was refused, and the etcd client reported that only when its one
     second was over, so "at once" would have come late enough, by chance. One second is the time limit of that
     request, so the wait makes both cases alike. It is also longer than the whole installation took in the six
     replacements that were measured (0.67 to 0.78 seconds, with the SSH connection). It is not long enough for an
     election (ETCD-061 allows two seconds), and it is not meant to be. The alternative, at once, costs nothing and
     leaves a refused `/health` uncovered.
146. **What the second health check is, and what it costs a member that stopped (ETCD-251, ETCD-252).** It is the
     whole health check again, `/health` and the status request, on new connections, with the time limits of today,
     two seconds and one second, and with a TLS configuration that is built again from the Secrets, so that a
     client certificate that was replaced in between is the one presented. It repeats both requests and not only
     the one that failed, because the two together are what "ready" means, and a member that stopped answers
     neither. There is one second try and no third: two failures in a row, more than a second apart, are a member
     that is not ready. The times, from the start of the first health check to `Ready` `False`:

     | A member whose etcd | Today | With the second health check |
     |---|---|---|
     | refuses connections (the process stopped) | at once | about 1 second |
     | does not answer (the virtual machine hangs or is cut off) | 2 seconds | 2 + 1 + 2 = 5 seconds |
     | answers `/health` and not the status request | up to 3 seconds | up to 3 + 1 + 3 = 7 seconds |

     A ready member is asked every three minutes (decision 7), so a member that stops is not ready after at most
     3 minutes and 7 seconds, where it is 3 minutes and 3 seconds today, and ETCD-048 gives five minutes. A member
     whose virtual machine is gone is still not ready at once (ETCD-253), without either health check. The limits
     that the owner chose for issue #388 (decision 13) are untouched: they are about a cluster that is down, whose
     members are not ready and get no second try, and the interval of five seconds for a member that is not ready
     stays, so ETCD-047 holds as before. The first failure is logged, as information and not as an error, with the
     member and the cause, so that a member that fails one health check now and then can be found in the log.
147. **To which members it applies (ETCD-251, ETCD-253).** To a member whose condition `Ready` is `True` when the
     health check begins, and to nothing else:
     - **A member that is not ready yet**, while a cluster is created, a member is added, or a member comes back
       in a new virtual machine: no second try. It becomes ready with the first health check that succeeds and is
       asked every five seconds until then, so a second try would only make each round longer.
     - **A learner** is not ready (the term "ready"), so it has none either. A ready member does not become a
       learner again; if a status request ever said so, it would be a failed health check like any other.
     - **While the version, the image, or the size is changed** (ETCD-060, ETCD-207), the new member is not ready
       yet and the old one that is being removed is being deleted, which the prober does not ask at all. The old
       members that still wait have the second try, as every ready member. During the election that follows the
       removal of the leader, a member that answers `/health` that it has no leader is asked again a second later;
       the exception of ETCD-061 stays as it is, because an election can take longer than that.
     - **Every failed outcome of the two requests**, also an answer of etcd itself such as "no leader", gets the
       second try, and not only a refused or broken connection. Telling the two apart would need a list of errors
       that mean "ask again", and one of 2026-12-30 would not have been on a list written before it.
     - **What the operator finds without asking the member** gets none: no virtual machine, another virtual machine
       than the one the member was set up in, a member that was not set up, a missing Service or Secret. Those are
       read from the management cluster and do not get better within a second, and for the first three the
       operator is told at once (the triggers of the prober), which a wait would only delay.
     - **An etcdadm member** is asked in the same way and has the same second try.
148. **What reads the condition, and why none of it changes (ETCD-251).** All of these read the condition `Ready`
     of the `EtcdNode` or the phase that follows it, and with the second try they see fewer changes and no new
     state:
     - `status.phase` of the `EtcdNode`, the ready replicas of the `EtcdNodeSet` and the `EtcdNodeDeployment`, and
       `status.readyReplicas` and `status.phase` of the `Etcd` object (ETCD-040, ETCD-044, ETCD-045).
     - The EndpointSlice of the cluster Service, which lists a member as ready from the condition (ETCD-030,
       ETCD-035). A ready member that fails one health check is no longer taken out for five seconds.
     - The order of a replacement (ETCD-025, ETCD-050, ETCD-051, ETCD-061), which waits for ready members, and the
       choice of the member to remove, which takes one that is not ready first (ETCD-065, ETCD-066). A member that
       fails one health check during a replacement no longer holds the replacement up for a round, and is no longer
       chosen for removal before a member that is in fact worse.
     - The control plane reads `Ready` of the `Etcd` object, not of a member (decision 149).
     - **The removal of a member while the cluster is in use** (ETCD-241 to ETCD-250, issue #838). The member
       that is removed is being deleted, so the prober does not ask it and it has no second try; the operator stops
       its etcd and takes it out of the member list on what its own status requests say (the term "answers"), not
       on the condition, and its endpoint leaves the EndpointSlice because it is being removed (ETCD-032). The
       member that the leadership moves to is a ready member of the present specification (ETCD-241). A member
       that has stopped can stay ready up to four seconds longer than today, where without the second try it can
       already stay ready for up to three minutes between two health checks; a move to it that etcd does not carry
       out is asked again within ten seconds (ETCD-241) and is not counted (ETCD-243). The wait of ETCD-250 ends
       when a member of the present specification becomes ready, which has no second try (ETCD-253) and so comes
       no later than today. A member of the present specification that fails one health check and answers the
       next no longer makes the operator wait as ETCD-250 says for those seconds, or move the leadership to
       another member than the oldest. So none of ETCD-241 to ETCD-250 changes.
149. **The conditions of the `Etcd` object are not part of this revision, no record under `docs/adr`, and the
     numbers.** `Ready` (ETCD-041) and `MembersHealthy` (ETCD-042) are computed by the prober of the `Etcd` object
     with requests of its own, `/health` through the cluster Service and a status request of one second to every
     member, and neither is tried a second time. A handshake between the two renames can make each `False` for five
     seconds in the same way. Decided by the owner on 2026-12-30, as it was recommended: the two conditions stay
     as they are, and the weakness is named among the [risks](#risks), until a run shows it. The alternatives were
     the same second try for both in this revision, which adds two requirements and their tests, and an issue of
     its own. No record under `docs/adr`: the second try can be revised or removed in this specification without a
     change of the API. The requirements take ETCD-251 to ETCD-253 and the decisions 144 to 149, the next free
     numbers after the revision for issue #838.

Not fixed in M1, by decision of the owner: everything under "Known limitations" in the specification, and the
network binding of the virtual machines, which stays the bridge binding.

## Design

### Validation and defaults (ETCD-001 to ETCD-006, ETCD-199)

Issue #756 removed the default of `spec.version` again and made the field required (ETCD-199, decision 86): the
marker `+kubebuilder:validation:Required` replaces `+kubebuilder:default`. The API server stored the default in every
object that it accepted before, so an object that exists keeps its version (ETCD-200), and the controller still falls
back to `3.5.1` for an object without one, which only a test builds. The text below is the design of issue #499.

Move both from the webhook into the schema of the `Etcd` kind:

- `+kubebuilder:default` for `spec.version` and `spec.replicas`.
- `+kubebuilder:validation:Minimum=1` for `spec.replicas`.
- A pattern for `spec.version` that accepts what the semantic version parser accepts.
- A local type for the image reference, or a CEL rule, that requires a non-empty `name`.

The webhook then has nothing left to do and is removed, together with its certificate, its manifests, and its test
suite. `make api-check` reports the tightened validation, which is recorded in `docs/api-breaking-changes.md`. The
controller stops dereferencing the two pointers without a check.

### The cluster Service (ETCD-020, ETCD-030 to ETCD-034)

The EndpointSlice of the cluster Service lists the address of each member's virtual machine, taken from
`status.interfaces` of its VirtualMachineInstance, instead of the cluster address of the member's Service. With the
bridge binding that address is routable in the Pod network.

An endpoint is `ready` when the member is ready and not being removed, as today. Members are listed in the namespace
of the `Etcd` object only.

The alternative, a Service with a selector that matches the Pods of the virtual machines, would drop the
hand-written EndpointSlice. It makes readiness follow the readiness probe of the virtual machine, which checks SSH
and not etcd, so it would send clients to members where etcd is not running. It is not chosen.

The same lookup of members, restricted to the namespace, is used by the probe of ETCD-042.

#### When the address of a member changes (ETCD-035)

The `Etcd` reconciler builds the EndpointSlice from objects it reads on every pass, but a pass runs only when the
`Etcd` object, an object it owns, or an `EtcdNode` changes. The address of a member lives in the status of its
VirtualMachineInstance, which none of these watches sees. When the address disappears just as the member becomes
ready, the pass that the readiness causes leaves the member out, and nothing causes another (issue #436).

The reconciler gets a watch on VirtualMachineInstances. A VirtualMachineInstance is mapped to its `Etcd` object
through the `EtcdNode` that is its controller owner: the handler reads that `EtcdNode` from the cache and maps it with
the labels that `etcdOfNode` already reads. A VirtualMachineInstance without such an owner, or whose `EtcdNode` is
gone, maps to nothing. A predicate lets through creations, deletions, and updates where the IPv4 addresses that
`getIPv4Addresses` returns differ between the old and the new object, so that the frequent other updates of a
VirtualMachineInstance's status do not cause passes. The deletion timestamp, which the EndpointSlice also reads, is
let through as well.

The watch alone meets ETCD-035, so the reconciler does not requeue while a member has no address: the address coming
back is an update that the watch sees. The operator already has the verbs `get`, `list`, and `watch` on
VirtualMachineInstances for the `EtcdNode` controller, so neither the permissions nor the API change.

### Reconciling when members change (ETCD-047, ETCD-048)

The `EtcdNodeDeployment` gets a controller owner reference to its `Etcd` object, so that the existing watch fires.
The watch on `EtcdNode` objects, which never fires because they are owned two levels down, is replaced by a mapping
from the labels of an `EtcdNode` to its `Etcd` object.

Every wait that returns without a delay today gets one. The affected places are the waits for Secrets, Services, and
cluster addresses in `controllers/etcd` and `controllers/etcdnode`. This is ETCD-026 for the password Secret, and
removes a whole class of silent stalls for the rest.

A Secret that exists without the key that a selector names is waited for like a Secret that does not exist (ETCD-026,
issue #389). `GetValueFromSecretKeySelector` in `k8s/secret` returns an error for a missing key that
`apierrors.IsNotFound` recognizes, so every caller that waits for a missing Secret also waits for a missing key,
without a change of its own. A key that exists with an empty value is still read as it is. Waiting matters most for
the cloud-init data, which is created once and never corrected: without it, a member is created for good with an
empty password, certificate, or key.

### One member at a time (ETCD-025, ETCD-050, ETCD-051, ETCD-061)

The `EtcdNodeSet` controller creates at most one `EtcdNode` per pass and only when every node it already has is
ready, and deletes at most one per pass and only when no node is being deleted. The `EtcdNodeDeployment` controller
fixes the surge at one and the unavailability at zero, whatever the size, and its `rollingUpdate` field is removed.

This turns the two controllers from a port of Deployment and ReplicaSet, with parallel batches, into something much
simpler. Code that only served the general case goes: percentage resolution, the ranking of nodes by co-location,
proportional scaling leftovers, and the annotations that nothing reads.

### Removing a member (ETCD-052, ETCD-053)

Finalizing an `EtcdNode` first removes the member through the cluster: the operator connects to the cluster Service
with the client certificate, finds the member by its name, and calls the member API to remove it. Not finding it
counts as done. Before it removes a member that is the leader, it asks that member to hand the leadership to another
member that has started (ETCD-061), because etcd has no leader for about an election timeout after its leader leaves,
and no member answers a health check as ready in the meantime. Even a handover leaves a short moment without a leader,
while the new leader is elected, which the exception of ETCD-061 allows for at most two seconds (issue #609). A member that does not answer is removed without
being asked, and so is a member that has no other started member to hand the leadership to. While the leader does
not hand over the leadership, the removal is retried. Then it tries the leave script inside the virtual machine, with a timeout, and ignores its failure.
Then it deletes the virtual machine. Issue #501 drops the leave script (decision 31), see
[Members without etcdadm](#members-without-etcdadm-etcd-130-to-etcd-163).

When the cluster cannot be reached at all, removal is retried. That can only last while the `Etcd` object exists,
see the next section.

The revision for issue #838 changes which member gets the leadership and stops the etcd of the member before the
removal, see [Removing a member while the cluster is in use](#removing-a-member-while-the-cluster-is-in-use-etcd-239-to-etcd-250).

### Deleting a cluster (ETCD-070, ETCD-071)

When its `Etcd` object is being deleted, an `EtcdNode` skips the removal of its member and deletes its virtual
machine at once. The `EtcdNode` learns this from an annotation that the `Etcd` controller puts on the
`EtcdNodeDeployment` before it deletes it, and that is passed down. The `Etcd` controller waits until no `EtcdNode`
of the cluster is left before it deletes the Secrets and removes its finalizer.

Each step of the deletion deletes one object, waits until it is gone, and only then clears the references to it
(ETCD-072): the cluster Service and `serviceRef`, the EndpointSlice and `endpointSliceRef`, and each Secret and both
references that name it, its certificate or public key and its private key. A step that finds its object gone only
clears the references, so a deletion that is interrupted, or whose status was not written, continues where it
stopped. The status is written
after every pass, also when a step is still waiting, so a deletion that cannot complete shows which objects are left.

### Objects with expected names that the operator does not own (ETCD-100 to ETCD-104)

The helpers in `k8s/*` that create an object by name, `k8s/secret.CreateOnlyIfNotExist`,
`k8s/vmi.CreateOnlyIfNotExist`, and the `Reconcile` functions of `k8s/service`, `k8s/endpointslice`, and
`k8s/etcdnodedeployment`, take the owner, and return a `k8s/object.NotOwnedError` that names the kind and the name
when the object exists and `metav1.IsControlledBy` does not hold for the owner. They return it before they change
anything, so the object is left as it is. The `Etcd` reconciler also checks the owner on its shortcut for Secrets
that its status already names, and the `EtcdNode` reconciler checks it where it reads the Secret of the host key and
looks for existing user data.

Every step of a reconciler returns the error, so the steps after it do not run: that is how no progress is made. The
reconcilers turn a `NotOwnedError` into a `RequeueError`, so that the reconciler looks again after five seconds,
since the object that is in the way is not one that it watches. They do not log it as an error.

- The `EtcdNode` reconciler records the conflict in a condition `NameConflict` of the `EtcdNode` object, whose
  message is the error, and sets it `False` once the steps up to the virtual machine pass.
- The `Etcd` reconciler sets its own condition `NameConflict` from its own conflict, or, when it has none, from the
  first `EtcdNode` of the cluster by name whose condition `NameConflict` is `True`. It watches `EtcdNode` objects
  already. It records an event through the event recorder of the manager, of the API group `events.k8s.io`, when the
  condition becomes `True` or its message changes. It compares with the status that it read and with the conflict that
it recorded the last event for, which it keeps in memory: the status in its cache can be older than the one that it
wrote last, and after a restart the status still holds the conflict.

The condition is set with the existing helpers of the status, so moving it to `metav1.Condition` with issue #384 is
the same change as for the other conditions.

On deletion, `finalizer.FinalizeObject` and the steps of the `EtcdNode` reconciler that delete the virtual machine
and the Secret of the host key take the owner, and treat an object that the owner does not control as gone: they do
not delete it, and clear the reference to it. The garbage collector does not delete such an object either, because
it has no owner reference to the `Etcd` object.

### Building from the latest specification (ETCD-063, ETCD-064)

The branch that scales the first member away when the specification changes before the first readiness is removed.
A changed template is simply applied. The first member is then replaced like any other, which ETCD-061 covers.
Since the revision for issue #671, a template changes only when the specification does: see
[Keeping the first member](#keeping-the-first-member-etcd-028-etcd-029-etcd-065-etcd-069-etcd-155).

### Keeping a ready member (ETCD-065, ETCD-066)

The `EtcdNodeDeployment` controller removes an `EtcdNode` only when another ready `EtcdNode` of the cluster remains,
counted over the old and the new `EtcdNodeSet`. An `EtcdNodeSet` deletes a node that is not ready before one that is,
so a removal from a set that has a node that is not ready needs one ready node, and a removal from a set whose nodes
are all ready needs two. Two cases are exempt: a new `EtcdNodeSet` whose template is that of the first node, which
means the `Etcd` object has not been ready yet (ETCD-064), and zero replicas, which means the `Etcd` object is being
deleted (ETCD-070, ETCD-071). The automatic replacement of the first member then follows ETCD-061, which is
ETCD-065. Since the revision for issue #671 there is no automatic replacement, the first exemption reads
`spec.asFirstNode` of the `EtcdNodeDeployment`, and ETCD-065 is about a change of ETCD-060.

### Verifying the certificates of members (ETCD-016 to ETCD-019)

Until issue #501, the operator does not issue the certificates that members present; from then on it does, see
[Members without etcdadm](#members-without-etcdadm-etcd-130-to-etcd-163). etcdadm issues them inside each virtual machine
with the private key of the authority, which cloud-init gives it. The operator passes the extra names with
`--server-cert-extra-sans`: the addresses of the member's Service and of the cluster Service,
`<member>.<namespace>.svc`, `<member>.<namespace>`, `<name>.<namespace>.svc`, and `<name>.<namespace>`. The member's
Service has the name that the operator passes to etcdadm as `--name`, which is the name of the member in the member
list. So the names of ETCD-016 are in the certificates of every member created today. That is known from the source
of etcdadm v0.1.5 only, and the end-to-end test of step 1 below confirms it first.

The operator dials addresses today, never names: the address of the cluster Service for the health check and the
member list, and for the removal of a member (ETCD-053), the address of a member's Service for the readiness of an
`EtcdNode`, and the client URL that a member advertises, the address of its virtual machine, for the status of a
member. It sets `InsecureSkipVerify` in two
places, `controllers/etcd/etcd.go` and `controllers/etcdnode/etcd.go`, with a `//nolint:gosec` that names #327, and
starts its pool of authorities from the pool of the operating system.

The change keeps the addresses and the interface of the etcd client, which already takes a `tls.Config` for each
call, and changes only the `tls.Config`:

- `RootCAs` is a new pool that holds only the authority of the Secret `ca-<name>`. The system pool is not used.
- `ServerName` is `<name>.<namespace>.svc` for the health check and the member list through the cluster Service,
  and for the member list and the removal of a member that the `EtcdNode` controller sends through it. That
  controller uses one `tls.Config` for its member and for the cluster today, so it gets one for each.
- `ServerName` is `<member>.<namespace>.svc` for the readiness of an `EtcdNode`, where `<member>` is the name of its
  Service, and for the status of each member, where `<member>` is the name of that member in the member list. The
  status of a member therefore gets a `tls.Config` of its own.
- `InsecureSkipVerify` and the two `//nolint:gosec` comments are removed.

The HTTP client uses `ServerName` when it is set. The etcd gRPC client does not: it verifies the server under the
address of the endpoint and ignores `ServerName`. This went unnoticed while the certificates that etcdadm issued also
named the addresses of the Services. The first pull request of #501 found it, and `etcdclient` now wraps the TLS
credentials of gRPC so that the server is verified under `ServerName` when it is set (`serverNameCredentials` in
`etcdclient/client.go`).

A failed verification is a failed request. For the cluster Service that makes `Ready` `False` (ETCD-041); for a
single member it makes the `EtcdNode` not ready (ETCD-040) or `MembersHealthy` `False` with a message that names the
member (ETCD-042), as any other failure does today. For the removal of a member it means that the cluster cannot be
reached, and the removal is tried again, as ETCD-053 says.

What this protects against is a server on the path that is not a member. It does not protect against a member whose
virtual machine has been taken over, because every virtual machine holds the private key of the authority, which is
a known limitation of the specification until the operator issues the certificates itself.

The envtest tests do not stop at the fields of the recorded `tls.Config`. The fake etcd client records the
`tls.Config` of each call. A test starts a TLS server with a certificate issued for the case, and makes a real
handshake with the recorded configuration: a certificate from the authority of `ca-<name>` with the expected name is
accepted, and one with the name of another member, one from another authority, and one from an authority that the
operating system trusts are refused. The suite makes the operating system trust that authority with `SSL_CERT_FILE`,
set before anything reads the pool of the operating system. The test that makes a member present a wrong certificate
then checks the status: `Ready`, the readiness of the member, and `MembersHealthy`.

The order of this work, after the pull request that changes this plan:

1. **End to end, without changing the operator.** The end-to-end tests replace `curl -k` with `--cacert` from the
   Secret `ca-<name>`, and check `<name>.<namespace>.svc` and the name of each member, for one member and for
   three. This confirms ETCD-016. If it fails, the names are missing from the certificates: the work stops and is
   reported, because members then have to be given the names before the operator can check them. Label:
   `skip-changelog`.
2. **The readiness of an `EtcdNode` and the removal of its member.** Only the authority and a `ServerName` in
   `controllers/etcdnode`. ETCD-018 and ETCD-019 in envtest, and ETCD-017 for the removal through the cluster
   Service. The existing end-to-end tests show that members still become ready and are still removed.
3. **The probes of the `Etcd` controller.** The same for the health check, the member list, and the status of each
   member, with a `ServerName` for each member. ETCD-017, ETCD-018, and ETCD-019 in envtest. The existing end-to-end
   tests show that `Ready` and `MembersHealthy` are still `True`.

Steps 2 and 3 do not depend on each other. Each of them comes with a change file of the kind `Security`. The API and
the permissions do not change.

### Verifying the host keys of members (ETCD-090 to ETCD-094)

`ssh.StartSSHConnection` is the only place that opens an SSH connection, and it sets `InsecureIgnoreHostKey` with a
`//nolint:gosec`. The `EtcdNode` controller calls it through the command runner in two places: to run
`start-cluster.sh` or `join-cluster.sh` once when a member is set up, and to run `leave-cluster.sh` as a best effort
when a member is removed. Both dial the address of the member's Service. The user data of a member is the Secret
`userdata-<member>`, which is created once and never updated, and the virtual machine is always created from it.

**The key.** Ed25519, generated with `crypto/ed25519` and written in the OpenSSH format with
`ssh.MarshalPrivateKey` of `golang.org/x/crypto`, which the version in `go.mod` has.

**The Secret.** `ssh-host-keypair-<member>`, of the type `kubernetes.io/ssh-auth` like the Secret of ETCD-012, with
`ssh-privatekey` (the OpenSSH PEM block) and `ssh-publickey` (an `authorized_keys` line), and a controller owner
reference to the `EtcdNode`, so that it goes away with it like the user data. The `EtcdNode` controller creates it
before it renders the user data, and only while the member has no user data yet. Both Secrets are create-only, and
the host key Secret is written first, so a crash between the two ends with the same pair on the next pass. When the
host key Secret is missing and the user data exists, the controller does not create a new one, because a new key
could never match the virtual machine. It then has no key for that member and does not log in (ETCD-093).

**Handing it to the virtual machine.** The cloud-config template gets:

```yaml
ssh_deletekeys: true
ssh_keys:
  ed25519_private: |
    -----BEGIN OPENSSH PRIVATE KEY-----
    ...
  ed25519_public: ssh-ed25519 AAAA...
```

When `ssh_keys` is present, cloud-init generates no keys itself. The image may still generate keys of other types
when its SSH server starts, as the `sshd-keygen` units of Fedora do. That is harmless: the client offers only
Ed25519 as a host key algorithm and accepts only the pinned key, so no other key of the server is considered.

**The client.** The `ssh.ClientConfig` gets `HostKeyCallback: ssh.FixedHostKey(key)` and
`HostKeyAlgorithms: []string{ssh.KeyAlgoED25519}`. `InsecureIgnoreHostKey` and its `//nolint:gosec` go. The
command runner takes the host public key next to the login key, and the controller reads it from the Secret each
time it connects. A missing or unparsable host key is an error before anything is dialed. A mismatch is a new error
type, `HostKeyError`, that the controller tells apart from a failure to connect: the first is logged as an error,
the second is the quiet wait for a machine that is still booting. Both are tried again. The host key is checked
during the key exchange, before the client authenticates, so a wrong server receives neither a signature nor a
command.

**Removal and deletion (ETCD-094).** The leave script stays a best effort, and a `HostKeyError` from it is ignored
like any other failure of it. A member is taken out of the member list through the cluster, which does not use SSH.

**Rotation.** There is none, and none is needed. The key lives exactly as long as the member. Every change that
ETCD-060 covers replaces all members, and each new member gets a new key. When the virtual machine of a member is
created again under the same `EtcdNode`, it boots from the same user data and has the same host key. When M2 puts
the data of etcd on persistent disks, the key still belongs to the member, not to the disk or the machine.

**Members that exist when the operator is updated.** They have no host key Secret and no key in their user data, so
the operator does not log in to them any more. The only thing lost is the best-effort leave script.

The envtest tests do not stop at what the fake command runner recorded. The fake records the host key of each call.
A test takes the private key out of the member's cloud-config, starts an SSH server in the test process with it, and
connects with the real runner and the recorded key: it is accepted. A server with the key of another member and one
with a fresh key are refused, and the server sees no authentication attempt and no command. The `ssh` package tests
the same against its existing test server, and that a missing host key is refused before dialing.

The order of this work, after the pull request that changes this plan:

1. **Hand out the host keys, without checking them.** Generate the key, create the Secret, and add it to the
   cloud-config. ETCD-090 and ETCD-091 in envtest, and ETCD-090 end to end. This confirms on a real virtual machine
   that the image uses the key. If the end-to-end test fails, the work stops and is reported, because the client must
   not pin a key that the machines do not present. A change file of the kind `Security`.
2. **Pin the host key.** The client, the new error, the command runner, and the removal of `InsecureIgnoreHostKey`
   and its `//nolint`. ETCD-092 to ETCD-094 in envtest and in the tests of the `ssh` package. The existing end-to-end
   tests show that members are still set up and removed. A change file of the kind `Security`. Closes #328.

Step 2 depends on step 1. Neither changes the API or the permissions.

### Writing the status (ETCD-045, ETCD-110 to ETCD-114)

Six places write a status today, all with `client.MergeFrom` of a copy of the object and without a resource version:
the four reconcilers and the two probers of `Etcd` and `EtcdNode`. The four reconcilers log a failed write and drop
it. The two probers return it. A merge patch replaces a list as a whole, so a writer that changes one condition from a
stale copy writes back the other writer's conditions as it last saw them. For `EtcdNode` the reconciler writes
`Provisioned`, `MemberFinalized`, and `NameConflict`, and the prober writes `Ready`. For `Etcd` the reconciler writes
`NameConflict` since issue #385, and the prober writes `Ready` and `MembersHealthy`.

#### A failed status write (ETCD-110)

In the four reconcilers, an error from the status write is returned from `Reconcile`, so that the object is requeued
with backoff. It is returned together with the error of the reconciliation when there is one, and it wins over a
`RequeueError`, because a requeue with a fixed delay would hide it. "Not found" is still ignored: the object is gone.
The probers already behave this way and stay as they are.

When a member was set up and the write of `Provisioned` fails, the next reconciliation sets it up again. That is
already true today, and the scripts tolerate it.

#### Who owns what (ETCD-111)

The reconciler and the prober of `Etcd` and of `EtcdNode` write their status with server-side apply, each with its
own field manager. A writer sends all the fields it owns in every apply, and nothing else. A field that it leaves out
is removed, which is how a reference is cleared during a deletion (ETCD-072). Every apply forces ownership, so a
writer always wins for its own fields. A writer skips the apply when none of its own fields changed, as it skips the
patch today.

**`Etcd`**

| Field manager | Fields |
|---|---|
| `kubernetesimal-etcd-reconciler` | `phase`, `replicas`, `readyReplicas`, the ten reference fields (`caCertificateRef` to `endpointSliceRef`), and the condition `NameConflict` |
| `kubernetesimal-etcd-prober` | the conditions `Ready` and `MembersHealthy`, and `initialization.becameReady` |

**`EtcdNode`**

| Field manager | Fields |
|---|---|
| `kubernetesimal-etcdnode-reconciler` | `phase`, `userDataRef`, `virtualMachineInstanceRef`, `peerServiceRef`, and the conditions `Provisioned`, `MemberFinalized`, and `NameConflict` |
| `kubernetesimal-etcdnode-prober` | the condition `Ready`, and `initialization.becameReady` |

The names are the controller names that exist today (`etcd-reconciler`, `etcd-prober`, `etcdnode-reconciler`,
`etcdnode-prober`) with the prefix `kubernetesimal-`.

The phase is still computed by the reconciler from the prober's `Ready` and `initialization.becameReady`. The
reconciler reads them and never writes them. It already watches the object, so a write by the prober starts a
reconciliation.

The `EtcdNodeSet` and `EtcdNodeDeployment` controllers have one writer each, and stay on merge patches (decision 16,
point 5).

The writers build each apply from apply configurations that `make generate` generates for `api/v1alpha1` with
controller-gen (decision 16, point 7). That the pinned version v0.23.0 generates what these types need is checked
first. If it does not, the writers build the apply as an unstructured object instead.

#### Reading its own writes

Server-side apply protects one writer from the other. It does not protect a writer from itself: a writer that
computes from a cached copy that does not show its own last write yet sends its fields as they were, and a field that
is set once could be dropped. The same weakness exists today. controller-runtime v0.25.3 has a cache option for this,
`EnableReadYourWritesConsistency`, which makes a read wait until the cache has seen the client's own writes. It is
turned on, after checking that it covers an apply on a subresource. If it does not, the two writers read the object
from the API server, not from the cache, before they compute a status.

#### Conditions (ETCD-112, ETCD-113)

- `conditions` becomes `[]metav1.Condition` in `EtcdStatus` and `EtcdNodeStatus`, marked `+listType=map` and
  `+listMapKey=type`. The API server then tracks each condition as its own entry, and a manager owns the entries it
  applied.
- The types `EtcdCondition`, `EtcdNodeCondition`, and their helpers are removed. The standard helpers of
  `k8s.io/apimachinery/pkg/api/meta` replace them, which change `lastTransitionTime` only when the status of the
  condition changes. Each writer sets `observedGeneration` from the object it read.
- `Provisioned` and `MemberFinalized` need no extra memory. The reconciler stops trying once they are `True`, so "the
  condition is `True`" means the same as today.
- The probers no longer store when they last probed. The prober controllers stop reacting to changes of the status,
  with a predicate on the generation, and the interval comes from `RequeueAfter` alone, as it mostly does today. After
  a restart every object is probed once.
- `status.phase` becomes optional in both schemas, because a prober that applies only its own fields to an object
  without a phase would otherwise be rejected.
- The reasons of the `Etcd` kind are those of ETCD-113. The internal `EtcdNode` kind uses these:

  | Condition | Reasons |
  |---|---|
  | `Ready` | `HealthCheckSucceeded`, `HealthCheckFailed` |
  | `Provisioned` | `Provisioned`, `ProvisioningFailed` |
  | `MemberFinalized` | `MemberRemoved`, `MemberRemovalFailed` |
  | `NameConflict` | `ObjectNotOwned`, `NoConflict` |

#### Has become ready (ETCD-045, ETCD-114)

`status.initialization.becameReady`, a `*bool` with `omitempty`, replaces `lastProbeTime` of `Ready` wherever the
code asks whether `Ready` has been `True` before (`IsReadyOnce` today): the phase `Error` of an `Etcd` object
(ETCD-045), the phase `Error` of a member, and the check of the `Etcd` reconciler whether the cluster has been ready,
on which ETCD-064 to ETCD-066 depend. The prober sets it in the same apply in which it first sets `Ready` to
`True`, and keeps sending it as `true` in every apply after that, so that it is never removed.

#### API change, and no conversion

The version stays `v1alpha1`, and there is no conversion webhook. Only one version is stored, and nothing was
released. `make api-check` reports the change of `.status.conditions` for `etcds` and `etcdnodes`, and each line it
prints is recorded in `docs/api-breaking-changes.md`, with the text of decision 16, point 3, about existing objects.
The added `initialization` field and the optional `phase` are not incompatible.

### Not crashing and not stalling (ETCD-080 to ETCD-082)

- The `Etcd` reconciler returns the status it had when creating or updating the members fails, instead of nil.
- `main.go` turns on the recovery of panics in reconcilers, as a second line of defense.
- SSH gets a connect timeout and a deadline for each command. The scripts get a timeout on the download.
- The schemas of the internal kinds get minimums where a negative number makes a controller hang or panic today.
- The errors that are swallowed in the two rollout controllers are returned.
- Each controller that talks to virtual machines gets more than one worker.

### Trying a failed setup again (ETCD-147)

A setup that fails returns an error to controller-runtime, which queues the `EtcdNode` again after a delay that its
rate limiter gives. The default limiter of controller-runtime v0.25 with its priority queue, which the operator uses,
doubles the delay from 5 milliseconds with each failure in a row of one object, up to 1000 seconds, which is the wait
of about 17 minutes of issue #667. The controller of `EtcdNode` objects gets a limiter of its own, the default one
with the cap lowered to five minutes: the same exponential limiter for each object, from 5 milliseconds. The delay
counts from the moment the reconciler returns, which is after the attempt ended and the status was written, so the
next attempt comes at most five minutes after the end of the failed one. A pass that succeeds, or that waits with a
`RequeueError`, resets the count of failures.

The failures of a setup that the reconciler already waits for with a delay of its own keep it: a virtual machine that
does not answer (five seconds), a refusal of etcd (ETCD-152, five seconds), and a data disk without the data that it
should hold (ETCD-177, one minute). All are below five minutes. The limiter is the one of the controller, so it also
lowers the cap for every other error that the reconciler of `EtcdNode` objects returns, such as one of the API server
in a pass that is not a setup or one of a replacement of certificates. The controllers of the other kinds keep the
default limiter: issue #667 asks only for the setup of an etcd member.

### The login user (ETCD-023, ETCD-120 to ETCD-125)

Today the cloud-config of a member lists no users. cloud-init then creates the default user of the image, gives it
the top-level `ssh_authorized_keys` and the top-level `password`, and the operator logs in as `fedora`, the name
fixed in `ssh/session.go`. The user data of a member is the Secret `userdata-<member>`, which is created once and
never updated, and the virtual machine is always created from it, also when it is created again.

**The cloud-config.** `controllers/etcdnode/templates/cloud-init.tmpl` lists one user and drops the top-level
`password` and `ssh_authorized_keys`:

```yaml
#cloud-config
users:
- name: kubernetesimal
  shell: /bin/bash
  sudo: ALL=(ALL) NOPASSWD:ALL
  lock_passwd: true
  ssh_authorized_keys:
  - ssh-rsa AAAA...
chpasswd:
  expire: false
  users:                 # only when spec.loginPasswordSecretKeySelector is set
  - name: kubernetesimal
    password: "..."
    type: text
ssh_pwauth: false
```

`users` without the entry `default` keeps cloud-init from creating the default user of the image (ETCD-122). Without
the top-level `ssh_authorized_keys`, and with `disable_root` left at its default, cloud-init gives `root` no key
that runs a command. `lock_passwd: true` locks the password when the user is created, in the module `users-groups`,
and `chpasswd` sets the password later, in the module `set-passwords`, which replaces the locked entry. The password
is quoted as it is today. The name of the user is a constant of the package `controllers/etcdnode`, and so is the
name `fedora` of decision 19.

**Which user the operator logs in as.** The `EtcdNode` controller writes the name of the login user into the
annotation `kubernetesimal.kkohtaka.org/login-user` of the Secret `userdata-<member>` when it creates it. Before it
runs a script on a member, it reads the annotation from that Secret: a Secret without it was created by an earlier
version, and the user is `fedora` (ETCD-124). The annotation is not an API: it is read only by the operator, from a
Secret that the operator owns, and the specification does not mention it. It is used instead of parsing the
cloud-config because it says what the operator meant, not what a template happened to render. A Secret that the
operator does not own is not read, as ETCD-101 already says.

**SSH.** `ssh.StartSSHConnection` and `ssh.Runner.Run` take the user as a parameter, next to the login key and the
host key, and `CommandRunner` in `controllers/etcdnode/reconciler.go` with them. `provisionEtcdMember` and
`runLeaveScript` pass the user that they read. The fake command runner of the envtest harness records the user of
each call, as it records the host key.

**Members that exist when the operator is upgraded (ETCD-123).** Nothing in the template of the `EtcdNodeDeployment`
changes, so the upgrade starts no replacement. The user data of a member is not updated, so an earlier member keeps
the cloud-config that it booted from, and a virtual machine that is created again for it boots from that one too.
Members that are added later get a new Secret, with the login user and the annotation (ETCD-125).

**The scripts.** `start-cluster.sh`, `join-cluster.sh`, and `leave-cluster.sh` are run with `sudo` as today, and do
not depend on the user. They use `bash`, `curl`, and systemd, which the requirements on an image name.

### The reference image

The reference image for etcd members is Ubuntu 26.04 LTS, from the containerDisks of the KubeVirt project
(`quay.io/containerdisks/ubuntu:26.04`), pinned by digest, as
[ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md) decides. The specification does not name it: it
states the requirements on an image, and the reference image is what CI tests against them.

- `hack/e2e/boot-image/Dockerfile` names it in its `FROM` line, with the tag `26.04` and the digest, and the
  `docker` entry of `.github/dependabot.yaml` for that directory proposes new digests as it does for Fedora today.
  Whether Dependabot refreshes a digest under an unchanged tag is one of the open points of ADR 0009: the first
  republished image shows it. If it does not, a scheduled workflow that compares digests and opens an issue is
  proposed in an issue of its own, since it is a change of `.github/`.
- `hack/e2e/image.yaml`, `hack/e2e/image.sh`, `hack/e2e/reset.sh`, and `test/e2e/etcd_test.go` rename the
  DataVolume and the PersistentVolumeClaim of the boot image from `fedora` to `boot-image`, so that the name does not
  depend on the distribution. `image.sh` already imports the image again when the source of a reused cluster
  differs; it also deletes a DataVolume named `fedora` that a reused cluster still has.
- `config/samples/kubernetesimal_v1alpha1_etcd.yaml` imports the same image, by digest, under the name
  `ubuntu-26-04`, and its comment on the password no longer mentions `fedora`.
- `README.md` describes the image by the requirements on an image and names the reference image, instead of "such
  as a Fedora Cloud image".
- The control plane probe of `hack/e2e/controlplane-probe.sh` uses the boot image of `image.sh` and follows the
  rename.

**Whether the operator works on Ubuntu 26.04.** Issue #473 asked this before the specification is approved, because
the operator had only run on Fedora and etcdadm is no longer maintained. It does, and the answer does not depend on
what replaces etcdadm. On 2026-12-19 the end-to-end tests ran on the local dev machine against
`quay.io/containerdisks/ubuntu:26.04@sha256:9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a`, with
`main` changed in two lines that were not kept: the boot image, and the user in `ssh/session.go` set to `ubuntu`, the
default user of that image. Every test of three members passed: forming the cluster, client certificates, host
keys, adding members one at a time, the replacement after a change of `spec.version` with the data kept, removing
members, a member whose virtual machine does not answer, and deletion. So did every test of one member but one,
ETCD-015, whose client Pod could not pull its image from Docker Hub because the network of the machine failed at the
time; the same check passed for each of the three members. etcdadm, its download of etcd, systemd, cloud-init with
the host keys, and the OpenSSH 10.2 server of the image worked as they do on Fedora. Step 2 below repeats this with
the login user, in CI.

### The boot image (ETCD-004, ETCD-006 to ETCD-009, ETCD-022, ETCD-027, ETCD-060, ETCD-067, ETCD-068)

**The type.** `api/v1alpha1/bootimage_types.go` gets `BootImage` and `ContainerDiskSource` exactly as the
[node pool plan](../nodepool/plan.md#the-api-np-001-to-np-005) writes them, with the CEL rule for "exactly one of"
on `BootImage` and the pattern and the maximum length on `ContainerDiskSource.Image`. The node pools have not added
them yet, so this issue does, and the node pools use them (issue #506, "Related"). `EtcdSpec` gets:

```go
// +kubebuilder:validation:XValidation:rule="has(self.imagePersistentVolumeClaimRef) != has(self.bootImage)",message="exactly one of spec.imagePersistentVolumeClaimRef and spec.bootImage must be set"
type EtcdSpec struct {
    ...
    // +optional
    ImagePersistentVolumeClaimRef *LocalPersistentVolumeClaimReference `json:"imagePersistentVolumeClaimRef,omitempty"`
    // +optional
    BootImage *BootImage `json:"bootImage,omitempty"`
    ...
}
```

The pointer makes `has()` meaningful. The `MinLength` of `LocalPersistentVolumeClaimReference.Name` keeps ETCD-004 and
gives the second half of ETCD-008. The rule on `spec` reports the path `spec`, so its message names both fields, as
ETCD-007 asks. The callers that read `spec.ImagePersistentVolumeClaimRef.Name` today, the `Etcd` controller and the
envtest harness, follow the pointer.

**The internal kinds.** `EtcdNodeSpec` gets `ContainerDiskImage string` (`json:"containerDiskImage,omitempty"`),
and its `ImagePersistentVolumeClaimRef` becomes `+optional` with `omitempty`, keeping its type. The `Etcd` controller
builds the template of the `EtcdNodeDeployment` from the boot image: the name of the claim, from whichever of the two
fields names it, goes into `ImagePersistentVolumeClaimRef`, and the reference of a containerDisk into
`ContainerDiskImage`. A move of a claim from one field to the other therefore leaves the template as it is (ETCD-067),
and every change of the boot image changes the template, which starts the rollout of ETCD-060 as it does today.
`k8s/etcdnode` gets `WithContainerDiskImage` next to `WithImagePersistentVolumeClaim`, and the `EtcdNodeSet`
controller passes both down.

**The hash (ETCD-068).** `computeHash` in `controllers/etcdnodedeployment` hashes the template with go-spew, which
prints every field of the struct, also an empty one, so a new field changes the hash of every existing template and
renames its `EtcdNodeSet`. `computeHash` therefore hashes a copy of the template in the shape it had before, without
`ContainerDiskImage`, and writes the reference into the hasher after it only when it is not empty. The values that
`TestComputeHashIsStable` pins stay as they are, and the test gets a case with a containerDisk, whose hash differs
from the one without.

**The virtual machine.** `k8s/vmi` gets `WithContainerDiskVolumeSource(image string)`, next to
`WithEphemeralVolumeSource`, which adds the boot volume as a `containerDisk` volume with that image and the same disk
on the `virtio` bus. The `EtcdNode` controller picks one by the field of its spec that is set. KubeVirt pulls the
image by the reference as it is, so by its digest, and a containerDisk volume is ephemeral, which gives ETCD-027.

**The end-to-end tests and the sample.** `test/e2e/etcd_test.go` reads the reference from the `FROM` line of
`hack/e2e/boot-image/Dockerfile`, which stays the one place where the reference image is pinned and the one that
Dependabot updates, and names it in `spec.bootImage.containerDisk.image`, tag and digest as they are, since the
pattern of ETCD-008 accepts both. `hack/e2e/image.sh` and the step that runs it leave the end-to-end run (decision
23), and the comments of the Dockerfile, `hack/e2e/reset.sh`, and `hack/e2e/local.sh` follow.
`config/samples/kubernetesimal_v1alpha1_etcd.yaml` names the same reference in `spec.bootImage` and drops the
manifest of CDI from its comment. `README.md` shows `spec.bootImage` and says that
`spec.imagePersistentVolumeClaimRef` still works.

**The API check.** `make api-check` reports nothing: a field that is no longer required, an added optional field,
and a CEL rule are not among the changes it looks for, and every existing object passes the rule. The pull request
lists the changes of the API for the owner anyway.

### Members without etcdadm (ETCD-130 to ETCD-163)

Today the `EtcdNode` controller renders a cloud-config that writes `start-cluster.sh`, `join-cluster.sh`,
`leave-cluster.sh`, the certificate of the authority, and its private key into the guest. It then runs the start or
the join script over SSH, through the member's Service, and etcdadm, which the script downloads without a checksum,
downloads etcd, issues the serving and peer certificates with the private key, adds the member from inside the guest,
and starts it. When a member is removed, the operator takes it out of the member list through the cluster and runs
the leave script as a best effort. [ADR 0010](../../adr/0010-what-replaces-etcdadm.md) replaces all of that, and its
experiment gives the files below.

#### Supported versions and their checksums (ETCD-130, ETCD-142)

- A new package `etcdrelease` holds `Checksums`, a map from a version without the `v` to the SHA-256 checksum of
  `etcd-v<version>-linux-amd64.tar.gz`, and the URL of the release downloads. The map is in a file that a new script,
  `hack/etcd-checksums.sh`, writes from the `SHA256SUMS` file of each release on GitHub. The script is run by hand
  when a version is added (decision 27); it is not a check target of the `Makefile`.
- `EtcdSpec.Version` in `api/v1alpha1/etcd_types.go` gets `+kubebuilder:validation:Enum` with the same versions, next
  to the pattern and the default it has. The internal kinds get nothing.
- A unit test of `etcdrelease` reads the enumeration of `spec.version` from the generated CRD in
  `config/crd/bases/` and checks that it is exactly the set of keys of `Checksums`, so the two cannot drift apart.
- An update that leaves `spec.version` as it is passes because of the validation ratcheting of CRDs, which the API
  server applies to a value that did not change: on by default since Kubernetes 1.30 and generally available since
  1.33. The envtest test of ETCD-130 runs against the version of the envtest assets, 1.37.

`make api-check` reports the enumeration as an incompatible change of `spec.version`. Each line it prints is recorded
in `docs/api-breaking-changes.md` with the text of decision 26.

#### Issuing the certificates (ETCD-131 to ETCD-136)

`pki` gets, in issue #500, a function that issues the serving and the peer certificate of one member from the
certificate and the private key of the authority, with `issueCertificate` and its random serial numbers:

- the serving certificate, for server authentication (and client authentication, which etcd's gateway uses when it
  dials its own client port), with the DNS names `<member>.<namespace>.svc`, `<member>.<namespace>`,
  `<name>.<namespace>.svc`, `<name>.<namespace>`, and `localhost`, and the IP addresses of the member and `127.0.0.1`;
- the peer certificate, for server and client authentication, with the DNS name `<member>.<namespace>.svc` and the IP
  address of the member.

The function takes the names and the address as arguments, so `pki` knows nothing about members. The common name of
both is the name of the member.

The `Etcd` controller issues the authority, the client certificate, and the certificate of `peer-<name>` with
`CreateCertificateAuthority` and `IssueClientCertificate`, which give random serial numbers, instead of
`CreateCACertificateAndPrivateKey` and `CreateClientCertificateAndPrivateKey`, which give 2019 (ETCD-135). The old
functions are then unused and are removed. A new authority no longer has extended key usages, which Go and etcd
accept for an authority, and the certificates of ETCD-011 and of the control plane (CP-015) are checked against it as
before.

The `EtcdNode` controller gets a step `reconcileMemberCertificates` between the virtual machine and the setup:

1. It waits, with a `RequeueError`, until the VirtualMachineInstance reports an address. The watch of the
   VirtualMachineInstance that the controller already has wakes it.
2. It reads the Secret `member-tls-<member>`. When it is missing, it reads the authority from the Secrets that
   `caCertificateRef` and `caPrivateKeyRef` of its spec name, issues both certificates, and creates the Secret with
   `k8s_secret.CreateOnlyIfNotExist` and a controller owner reference to the `EtcdNode`, so that it goes with the
   member like the Secret of the host key (ETCD-136). A Secret that the `EtcdNode` does not own is a `NotOwnedError`,
   as for the other objects of a member (ETCD-102).
3. When the member is not set up yet and the address in `peer.crt` is not the address of the member, it deletes the
   Secret and goes back to step 2 on the next pass (ETCD-136). Once `Provisioned` is `True` it never looks at the
   address again, unless the member comes back, see [Data disks](#data-disks-etcd-170-to-etcd-181) (ETCD-175).

#### What reaches the guest (ETCD-137, ETCD-140, ETCD-141, ETCD-144, ETCD-146)

The cloud-config of `controllers/etcdnode/templates/cloud-init.tmpl` loses `write_files`, and `reconcileUserData`
loses the scripts and the two Secrets of the authority that it reads. It keeps the login user, the password, and the
host key. The Secret `userdata-<member>` of a new member therefore holds no certificate and no key of etcd
(ETCD-137).

`start-cluster.sh.tmpl`, `join-cluster.sh.tmpl`, and `leave-cluster.sh.tmpl` are replaced by two templates:

- `setup-member.sh.tmpl`, the installation script of the experiment on #498, extended so that it can run more than
  once (ETCD-145): it fetches etcd only when `etcd --version` does not report the version (ETCD-142, ETCD-143), writes
  each file with `install` and a mode (`0600` for the keys, `0700` for `/var/lib/etcd`), runs `restorecon` when it
  exists, runs `systemctl daemon-reload`, and runs `systemctl enable --now etcd`, which does not restart a running
  unit. The files are heredocs in the script, base64 encoded, so the keys travel in the standard input of the
  session and never on a command line (ETCD-146). The only URL that it fetches is the archive of the version, with
  `curl -fsSL --connect-timeout 10 --max-time 300`, and it checks the pinned checksum with `sha256sum -c` before it
  unpacks anything (ETCD-142, ETCD-144). A failed check exits with an error, which fails the setup, and the operator
  tries again. The archive is unpacked into a directory from `mktemp -d`, which is removed afterwards.
- `etcd.service.tmpl` and `etcd.yaml.tmpl`, the unit and the configuration of the experiment. The unit has
  `Type=notify`, `Restart=on-failure`, `RestartSec=5`, `LimitNOFILE=65536`, and `WantedBy=multi-user.target`
  (ETCD-141). The configuration has `name` (the name of the member, which is the name of its Service, as today),
  `data-dir: /var/lib/etcd`, the listen URLs on `0.0.0.0`, the advertised URLs of ETCD-140, `initial-cluster`,
  `initial-cluster-state`, `initial-cluster-token` (decision 38), and `client-transport-security` and
  `peer-transport-security` with the files of ETCD-140 and `client-cert-auth: true` on both (ETCD-015, ETCD-134).

A path prefix that defaults to the empty string lets the unit test of the script run it under a temporary directory.

The command runner gets the script as the standard input of a command: `CommandRunner.Run` and `ssh.Runner.Run` take
an `io.Reader`, and the command is `sudo bash -s`. The fake command runner of the envtest harness records the
standard input of each call, as it records the user and the host key.

The `EtcdNodeSpec` keeps all its fields (decision 39). `Version` selects the checksum.

#### Adding a member (ETCD-150 to ETCD-152)

`provisionEtcdMember` becomes these steps, after the Secret of the member:

1. **The first member** (`spec.asFirstNode`): the configuration has `initial-cluster-state: new` and an
   `initial-cluster` of itself. No call to etcd (ETCD-150). Since the revision for issue #671, only while no other
   member is set up (ETCD-155); otherwise it is added as every other member.
2. **Every other member**: the controller lists the members through the cluster Service. When an entry has the peer
   URL of the member, it is reused, so a second pass adds nothing (ETCD-145). Otherwise it calls `MemberAddAsLearner`
   with the peer URL. The configuration has `initial-cluster-state: existing` and an `initial-cluster` of the entries
   that etcd returned, each under its name and peer URLs, and the member under its own name (ETCD-151). An entry
   without a name other than the member's own cannot occur while members are added one at a time; if one does, the
   step fails with an error and is tried again.
3. **The setup**: the script over SSH, as above.
4. **The promotion**: for every member but the first, the controller lists the members, and when the member is still a
   learner, calls `MemberPromote`. `Provisioned` becomes `True` only after the promotion, or when the member list
   shows a voting member.

`etcdclient.Interface` gets `MemberAddAsLearner`, `MemberPromote`, and the peer URLs and the learner flag in `Member`.
The errors `rpctypes.ErrUnhealthy` and `rpctypes.ErrMemberLearnerNotReady` of the etcd client, from `MemberAddAsLearner`,
`MemberPromote`, and `MemberRemove`, become a `RequeueError` with a delay of five seconds, which is not logged as an
error (ETCD-152). The `etcdclient` package tells them apart and the controller does not parse messages.

A member that is a learner answers a status request, but the operator does not count it as ready (the term "ready"):
the prober of an `EtcdNode` reads `IsLearner` from the status response of the member, which etcd has had since 3.4,
and a learner makes `Ready` `False` with the reason `HealthCheckFailed` and a message that says it is a learner.

#### Removing a member (ETCD-153, ETCD-154, ETCD-163)

`removeEtcdMember` finds the entry of the member by its name, as today, or, when no entry has the name, by the peer URL
in the `peer.crt` of its Secret, which finds a member that was added and never started (ETCD-153). `runLeaveScript`,
`leaveClusterCommand`, and the leave template go (ETCD-154). The same holds for an etcdadm member, whose name is the
name of its Service, as etcdadm was given it (ETCD-163).

#### Upgrading (ETCD-160 to ETCD-162)

Nothing in the upgrade path tells an etcdadm member apart, and nothing needs to:

- A member that is set up has `Provisioned` `True`, and the controller does not run a step after the virtual machine
  for it. Its Secret `member-tls-<member>` does not exist and is not created, because the step that creates it runs
  only before the setup. The template of the `EtcdNodeDeployment` is unchanged (decision 39), so nothing is replaced
  (ETCD-160).
- A member that is not set up gets its Secret and is set up as any other (ETCD-161). Its cloud-init data, with the
  scripts and the key, stays as it is, as for an earlier member.
- An etcdadm member presents the certificates that etcdadm issued, from the same authority. etcdadm gave its peer
  certificate the addresses of the guest, which is the address of the member, so the new members accept its peer
  connections, and it accepts theirs (ETCD-162). The end-to-end check of this is the manual upgrade below.
- `removeEtcdMember` finds an etcdadm member by name (ETCD-163).

The cloud-init data of an etcdadm member is never rewritten, so ETCD-137 holds only for members that are not etcdadm
members, as it says.

#### Hand-over to the work that builds on this

- **Rotation (#504)** replaces the certificates of a running member: it writes a new Secret `member-tls-<member>` and
  sends the files with the same script path, and changes ETCD-136, which forbids that today.
- **Persistent disks (#502)** keep the data of a member when its virtual machine is created again, with a new address.
  The peer certificate and the peer URL then have to follow the address: a new certificate as in step 3 above, and a
  `MemberUpdate` of the peer URL. That revision changes ETCD-136 for that case, see
  [Data disks](#data-disks-etcd-170-to-etcd-181).

### Data disks (ETCD-170 to ETCD-181)

Today the data of etcd is in `/var/lib/etcd` on the boot disk, which is an ephemeral copy of the boot image, or the
writable layer of a containerDisk, and goes with the VirtualMachineInstance. The `EtcdNode` controller creates the
VirtualMachineInstance with `CreateOnlyIfNotExist`, so one that is deleted is created again, and one in the phase
`Failed` stays. A member is set up only while `Provisioned` is not `True`, so a virtual machine that is created again is
never set up. The root file system of the Ubuntu reference image has less than 200 MB free once etcd is installed (ADR
0010), so without a disk of its own a member has no room for the default quota of etcd.

#### The API (ETCD-170, ETCD-171, ETCD-006)

`api/v1alpha1/etcd_types.go` gets:

```go
// DataDisk is a disk of its own for the data of each etcd member, which outlives its virtual machine.
// +kubebuilder:validation:XValidation:rule="quantity(string(self.size)).compareTo(quantity('1Gi')) >= 0",message="spec.dataDisk.size must be at least 1Gi",fieldPath=".size"
type DataDisk struct {
    // Size is the storage that the PersistentVolumeClaim of each member requests. At least 1Gi.
    Size resource.Quantity `json:"size"`
    // StorageClassName is the storage class of the PersistentVolumeClaims. The default storage class when unset.
    // +kubebuilder:validation:MinLength=1
    // +kubebuilder:validation:MaxLength=253
    // +optional
    StorageClassName *string `json:"storageClassName,omitempty"`
}
```

and `EtcdSpec` gets `DataDisk *DataDisk` (`json:"dataDisk,omitempty"`, `+optional`). `resource.Quantity` is an
`int-or-string` in the schema, with the pattern of a quantity, so a value that is not a quantity is rejected before
the rule runs; `string()` makes the rule work for both forms. That the CEL quantity library of the API server
compiles the rule, and that its error names `spec.dataDisk.size`, is checked first by the schema test. If `string()`
of an integer does not parse, the rule becomes `isQuantity(string(self.size)) && ...`, with the same meaning.

#### The internal kinds and the hash (ETCD-060, ETCD-181)

`EtcdNodeSpec` gets the same `DataDisk *DataDisk`. The `Etcd` controller copies `spec.dataDisk` into the template of
the `EtcdNodeDeployment`, `k8s/etcdnode` gets `WithDataDisk`, and the `EtcdNodeSet` controller passes it down, as for
`ContainerDiskImage`. A change of the field changes the template, which starts the rollout of ETCD-060. `computeHash`
leaves the field out while it is nil and writes it into the hasher after the rest when it is set, as it does for
`ContainerDiskImage` (ETCD-068), so the values that `TestComputeHashIsStable` pins stay, and a case with a data disk
gets a hash of its own. Whether the hash code is the one of PR #570 or not yet, the rule is the same.

`EtcdNodeStatus` gets three optional fields, written by the reconciler's field manager:

- `dataDiskRef` (`*corev1.LocalObjectReference`): the claim, like `userDataRef`. It is cleared once the claim is gone,
  in the deletion.
- `memberID` (string, the identifier in hexadecimal, as `etcdctl` prints it): written right after
  `MemberAddAsLearner` returns, and for the first member right after it is set up, from its member list (decision 53).
- `provisionedVirtualMachineInstanceUID` (`types.UID`): the UID of the VirtualMachineInstance that the member was last
  set up in. It tells a comeback apart from a virtual machine that is still the same one.

#### The claim and the disk (ETCD-172, ETCD-102)

A new step `reconcileDataDisk` runs before `reconcileVirtualMachineInstance`, only when `spec.dataDisk` is set:

1. It reads the claim `data-<member>`. A claim that the `EtcdNode` does not control is a `NotOwnedError` (ETCD-102),
   which stops the steps after it, so no virtual machine is created.
2. When the claim is missing and the member has not started (decision 54), it creates it with a new helper,
   `k8s/pvc.CreateOnlyIfNotExist`, with the owner reference, `accessModes: [ReadWriteOnce]`, `volumeMode:
   Filesystem`, `resources.requests.storage` of the size, and `storageClassName` only when it is set.
3. When the claim is missing and the member has started, it creates nothing and returns a `RequeueError` with a delay
   of one minute, logged at the info level, so no virtual machine is created (ETCD-177).

`k8s/vmi` gets `WithDataDisk(claimName string)`: a volume `data` with `persistentVolumeClaim.claimName`, and a disk
`data` on the `virtio` bus with `serial: etcd-data`. The `EtcdNode` controller adds it when `status.dataDiskRef` is
set. KubeVirt creates `disk.img` in a claim of the volume mode `Filesystem` the first time, and uses the one it finds
after that.

#### The guest (ETCD-173, ETCD-177)

`setup-member.sh.tmpl` gets a part that runs only when the member has a data disk, before etcd is installed, and two
values from the operator: whether there is a data disk, and whether to expect data (decision 54).

1. It waits up to 60 seconds for `/dev/disk/by-id/virtio-etcd-data`.
2. `blkid -o value -s TYPE` on it. No file system: when data is expected, it exits with the code 3; otherwise it runs
   `mkfs.ext4 -L etcd-data`. A file system other than ext4: it exits with the code 3. ext4: nothing.
3. It installs `/etc/systemd/system/var-lib-etcd.mount` (`What=/dev/disk/by-id/virtio-etcd-data`,
   `Where=/var/lib/etcd`, `Type=ext4`, `WantedBy=local-fs.target`), runs `systemctl daemon-reload` and
   `systemctl enable --now var-lib-etcd.mount`, checks with `mountpoint -q /var/lib/etcd`, and sets the mode of the
   mounted directory to `0700`, as ETCD-140 asks.
4. When data is expected and `/var/lib/etcd/member` does not exist, it exits with the code 3, before etcd is started.

`etcd.service.tmpl` gets `RequiresMountsFor=/var/lib/etcd` when the member has a data disk, so that etcd never starts
on the empty directory under the mount point after a reboot. The file system has `lost+found` in its root, which etcd
reports as an unknown file in its data directory and otherwise ignores.

The command runner reports the exit code. The code 3 becomes an error that the controller tells apart: the member is
not set up, `Provisioned` keeps its value, the controller logs it at the info level with the reason, and tries again
after one minute (ETCD-177). A member in that state answers no status request, so `MembersHealthy` names it.

#### Coming back (ETCD-174 to ETCD-176, ETCD-178)

`reconcileVirtualMachineInstance` deletes a VirtualMachineInstance of the member in the phase `Failed` or `Succeeded`
when the member has a data disk, and returns a `RequeueError`; the watch that the controller has on its
VirtualMachineInstances wakes it when the instance is gone, and the next pass creates it again (ETCD-174). The watch
also sees the change of phase, so the one minute of ETCD-174 is met without polling.

After the virtual machine, the controller compares its UID with `status.provisionedVirtualMachineInstanceUID`:

- **Empty**, for a member that was set up before the upgrade: the UID is recorded, and nothing else is done
  (decision 56, ETCD-181, ETCD-160).
- **Equal**: nothing to do, as today.
- **Different, without a data disk** (ETCD-178): nothing is done. The member stays not ready. The controller logs it
  once per UID at the info level.
- **Different, with a data disk**: the member comes back. The steps are those of a first setup with three changes:
  1. `reconcileMemberCertificates` issues the certificates again when the address in `peer.crt` is not the address of
     the member, although `Provisioned` is `True` (ETCD-175, revised ETCD-136).
  2. The entry of the member is found by `status.memberID` (decision 53). When its peer URL is not
     `https://<address>:2380`, `MemberUpdate` changes it through the cluster Service before the setup, when the cluster
     Service answers; otherwise right after the setup, through the client URL of the member at its new address, with
     the server name `<member>.<namespace>.svc` and the authority of ETCD-010 (decision 52).
  3. The script is told to expect data. The configuration is rendered as for a member that joins, with
     `initial-cluster-state: existing` and the current member list; etcd ignores both when its data directory holds
     data.

  `provisionedVirtualMachineInstanceUID` is written only after the setup succeeded and the peer URL is right. Until
  then a failed step is tried again, and ETCD-145 keeps a second run harmless.

The prober of an `EtcdNode` also checks that the peer URL of the member in the member list is
`https://<address>:2380` for its current address, and reports the member not ready while it is not (ETCD-175).

A member that has not started and whose virtual machine is created again (ETCD-176) is not a comeback: `Provisioned`
is not `True`. Its first setup goes on as #499 specifies, but it finds its entry by `status.memberID`, changes the
peer URL with `MemberUpdate` when the address changed, and gets new certificates by step 3 of
[Issuing the certificates](#issuing-the-certificates-etcd-131-to-etcd-136). The data directory may be empty, because
the member has not started.

#### Removing and deleting (ETCD-179, ETCD-180)

`finalizeExternalResources` gets a step `finalizeDataDisk` after `finalizeVirtualMachineInstance`, in the removal of a
member and in the deletion of the cluster alike: it reads the claim with the API reader, deletes it when the
`EtcdNode` controls it, waits with a `RequeueError` until it is gone, and clears `dataDiskRef`. A claim that the
`EtcdNode` does not control counts as gone (ETCD-104). The protection of claims in use keeps a claim until the Pod of
the virtual machine is gone, which the step before already waited for. The `Etcd` controller already waits until no
`EtcdNode` of the cluster is left before it removes its finalizer, so the `Etcd` object is gone only after the claims
(ETCD-180).

#### The sample and the end-to-end tests

`config/samples/kubernetesimal_v1alpha1_etcd.yaml` sets `dataDisk: {size: 4Gi}` with a comment on
`storageClassName`. `test/e2e/etcd_test.go` sets the same on every `Etcd` object that it creates (decision 55).
`README.md` shows the field.

### Rotating certificates (ETCD-190 to ETCD-198, CP-024)

Today every certificate that the operator issues is valid for ten years (`pki`'s default window), and no controller
looks at a certificate again once its Secret exists (ETCD-014, ETCD-136, CP-019).

#### What a running etcd, the API server, and the operator do with a replaced certificate

This was verified while drafting, in the source of the pinned versions, and is what ETCD-194, ETCD-196, and CP-024
rely on:

- **etcd reads its certificate and key files for every TLS handshake.** `TLSInfo.baseConfig` in
  `go.etcd.io/etcd/client/pkg/v3/transport/listener.go` leaves `tls.Config.Certificates` empty and sets `GetCertificate`
  and `GetClientCertificate` to functions that call `tlsutil.NewCert(CertFile, KeyFile)` each time. This is so in the
  module source of the oldest and the newest supported version of each minor version: v3.5.0 (lines 408 and 431),
  v3.5.37 (513 and 536), v3.6.0 (474 and 493), v3.6.18 (499 and 518), v3.7.0 (474 and 493), and v3.7.5 (499 and 518),
  which is the code that the etcd binary of that version is built from. The client listener (`embed/serve.go`, through
  `TLSInfo.ServerConfig`), the peer listener (`embed/etcd.go`, `PeerTLSInfo.ServerConfig`), and the peer transport that
  dials other members (`etcdserver/api/rafthttp/util.go`, `NewTimeoutTransport`, which uses `ClientConfig`) all use it,
  as read in `go.etcd.io/etcd/server/v3@v3.5.0`. The trusted authority (`ClientCAs`, `RootCAs`) is read once at the
  start, which does not matter, because the authority is not replaced. The documentation of etcd says the same for every
  version since v3.2.0, in "Notes for TLS authentication" of the security guide
  (`content/en/docs/v3.5/op-guide/security.md` and `v3.6` of the repository `etcd-io/website`: "TLS certificates get
  reloaded on every client connection. This is useful when replacing expiry certs without stopping etcd servers"), which
  covers etcdadm members of 3.4, which the source was not read for.
- **A connection keeps the certificate it was opened with.** TLS checks the validity of a certificate only during the
  handshake, so a connection that was opened with the old certificate keeps working after it expires, and the next
  connection gets the new one. A long-lived peer stream or gRPC connection is therefore no problem, and ETCD-196 is
  tested by restarting etcd, which forces new connections.
- **kube-apiserver reads its etcd client certificate for every connection.** `newETCD3Client` in
  `k8s.io/apiserver@v0.37.0/pkg/storage/storagebackend/factory/etcd3.go` builds a `transport.TLSInfo` of etcd from
  `--etcd-certfile` and `--etcd-keyfile` and calls `ClientConfig`, so it uses the same `GetClientCertificate`. The files
  come from the Secret volume of CP-015, which the kubelet updates within its sync period plus the time to live of its
  cache, about one to two minutes, swapping all keys at once through the symbolic link `..data`.
- **The operator builds its TLS configuration from the Secrets for every request** (`controllers/etcd/etcd.go` and
  `controllers/etcdnode/etcd.go`), through the cached client, so it presents the new client certificate from the first
  request after the cache sees the change.
- **A handshake that falls between two renames fails once.** etcd reads the certificate and the key with two separate
  reads, and the script renames them one after the other, so a handshake between the two sees a certificate and a
  key that do not match, and etcd refuses it (`rejected connection on client endpoint`, `tls: private key does not
  match public key` in its journal; the client sees `remote error: tls: internal error`). The time between the two
  is not microseconds, as this plan said until 2026-12-30: after the rename of the key the script starts `mktemp`,
  `base64`, `chmod`, and `chown`, each a process of its own in the virtual machine, before it renames the
  certificate. Nothing has measured it; the rate of the failures fits some tens of milliseconds. The etcd client
  library and `etcdctl` wait for a connection that is ready by default (`defaultWaitForReady =
  grpc.WaitForReady(true)` in `go.etcd.io/etcd/client/v3@v3.7.5/options.go`), and the peers dial again. But the
  client dials again only after the backoff of gRPC, whose first delay is one second (`backoff.DefaultConfig` of
  `google.golang.org/grpc`), so only a request that waits clearly longer than one second is safe: `etcdctl` with
  its five seconds, which ETCD-195 tests, is, and **a request with a time limit of one second fails**. The status
  request of the health check of a member has that limit, and failed in this way in the end-to-end test on
  2026-12-30 (issue #627). The second health check of ETCD-251 is the answer for the health check of a member
  (decisions 144 to 146); the requests of the prober of the `Etcd` object are not covered (decision 149).

#### The validity and the rule for "due" (ETCD-190, ETCD-191)

- `pki` gets an option `WithBackdate(d)`, which makes `window()` return `now - d` as the start, and leaves the end at
  `now + validity`. The member certificates, the client certificate, and the certificate of CP-015 are issued with
  `WithValidity(validity)` and `WithBackdate(5 * time.Minute)`. The authority and `peer-<name>` keep the default.
- `pki` gets `IsDue(cert *x509.Certificate, validity time.Duration, now time.Time) bool`, true when
  `cert.NotAfter.Sub(now) < validity/3` or `cert.NotAfter.Sub(now) > validity`, and `DueAt(cert, validity) time.Time`,
  `cert.NotAfter.Add(-validity/3)`, for the delay of the next reconciliation. A certificate that does not parse is
  treated as due, so that a damaged Secret that the operator owns is repaired by the next replacement.
- `main.go` gets the flag `--etcd-certificate-validity`, a `time.Duration` with the default `8760h`, and rejects a value
  below ten minutes after parsing, with an error that names the flag, before the manager starts. The flag package
  already rejects a value that is not a duration with the name of the flag. The value goes to the `Etcd`, `EtcdNode`,
  and `ControlPlane` reconcilers as a field `CertificateValidity`, which the envtest harness sets directly.

Each reconciler that owns one of these certificates returns `ctrl.Result{RequeueAfter: time.Until(DueAt(...))}` when
nothing is due, capped at one hour against jumps of the clock, so that a certificate is looked at again when it becomes
due. A new validity takes effect when the operator restarts with it, because every object is reconciled then. The one
minute of ETCD-192, ETCD-193, and CP-024 comes from that delay, not from a periodic resync.

#### The client certificate (ETCD-192)

`reconcileClientCertificate` in `controllers/etcd/pki.go` reads the Secret `api-client-<name>` as today. When it is
owned by the `Etcd` object, is not being deleted, and its `tls.crt` is due, it issues a new certificate with
`IssueClientCertificate` and the options above, and updates `tls.crt` and `tls.key` of the same Secret with `Update`,
with the resource version that it read, so that a concurrent change makes it read again. A Secret that the `Etcd`
object does not own is left alone, as today (ETCD-100). Nothing else changes: the references and the `EtcdNode`
objects name the same Secret, and the template of the `EtcdNodeDeployment` holds only references, so no rollout
starts.

#### The certificates of a member (ETCD-193, ETCD-197, ETCD-198)

`reconcileMemberCertificates` of #499 gets one more reason to issue again: the certificates in the Secret are due
(ETCD-197). It runs before every setup, the first and the one of a comeback, so a member is never set up with due
certificates. After a setup succeeds, the controller writes `status.installedCertificateSerial` from the `server.crt`
that the setup installed.

A new step, `rotateMemberCertificates`, runs after the setup, when `Provisioned` is `True`, the UID of the
VirtualMachineInstance is `status.provisionedVirtualMachineInstanceUID` (so the member is not waiting for a comeback,
ETCD-198), and neither the `EtcdNode` nor the `Etcd` object is being deleted:

1. **Is something due?** When the Secret `member-tls-<member>` exists, from its `server.crt` and `peer.crt`. When it
   does not, which is so only for an etcdadm member (decision 63), from the certificate that the member presents on
   port 2379: `etcdclient` gets `ServingCertificate(ctx, address, tlsConfig) (*x509.Certificate, error)`, a plain
   `crypto/tls` handshake with the authority as `RootCAs` and `<member>.<namespace>.svc` as `ServerName`, so that the
   gRPC client's check of the IP address that PR #581 found does not apply. A member that does not answer is tried
   again after one minute, with a `RequeueError`.
2. **Issue.** When something is due, the controller issues both certificates for the address of the member with
   `pki.IssueEtcdMemberCertificates`, as `reconcileMemberCertificates` does, and updates the Secret, or creates it with
   the controller owner reference to the `EtcdNode` for an etcdadm member. A Secret that the `EtcdNode` does not own is
   a `NotOwnedError` (ETCD-100 to ETCD-103), and nothing is replaced.
3. **Install.** When `server.crt` in the Secret has another serial number than `status.installedCertificateSerial`, the
   controller runs `rotate-certificates.sh` over SSH, as `sudo bash -s` with the script as the standard input, as the
   user that it uses for the setup of that member (the login user, or `fedora` for an earlier member). When the
   script succeeds, it writes `status.installedCertificateSerial`. When it fails, the controller logs the error and
   returns a `RequeueError` with a delay of 30 seconds.

A member that was set up by a version before this one has no `installedCertificateSerial`. When its Secret exists,
the controller records the serial number of the Secret's `server.crt` without running anything, as decision 56 does
for the UID, because the setup installed exactly that. Its certificates are then due by decision 60, and are replaced
by the steps above.

`controllers/etcdnode/templates/rotate-certificates.sh.tmpl`:

```bash
set -euo pipefail
root="${KUBERNETESIMAL_SETUP_ROOT:-}"
pki="${root}/etc/etcd/pki"
for f in server.crt server.key peer.crt peer.key; do
  [ -f "${pki}/${f}" ] || { echo "${pki}/${f} does not exist" >&2; exit 3; }
done
# put NAME MODE: writes the base64 on the standard input next to the target, then renames it into place.
put() {
  tmp=$(mktemp "${pki}/.$1.XXXXXX")
  base64 -d > "${tmp}"
  chmod "$2" "${tmp}"
  chown root:root "${tmp}"
  mv -f "${tmp}" "${pki}/$1"
}
put server.key 0600 <<'KUBERNETESIMAL_FILE'
...
KUBERNETESIMAL_FILE
# server.crt 0644, peer.key 0600, peer.crt 0644, in this order
if command -v restorecon >/dev/null; then restorecon "${pki}"/*; fi
```

It runs no `systemctl` and touches nothing else. The `chown` is left out under a test root. The command runner, the
standard input, and the fake command runner of the envtest harness are those of #499. `test/setupscript` gets the same
harness for this script, so that envtest runs the script that the fake command runner received under a temporary
root and checks the files and their modes.

The prober is unchanged: it verifies every member with the authority and the name of ETCD-018 on every probe, so it
accepts the new certificate as it accepted the old one, and reports an expired one.

#### The etcd client certificate of the API server (CP-024)

`reconcileEtcdClient` in `controllers/controlplane/etcd.go` keeps creating the Secret through `ensureSecret` and
`readyEtcd` as CP-020 says. When the Secret exists, is owned by the `ControlPlane` object, and its `tls.crt` is due, it
reads the `Etcd` object without the check of `Ready`, takes the authority from `caCertificateRef` and
`caPrivateKeyRef` of its status, issues a new certificate with `IssueClientCertificate` and the options above, and
updates the Secret. When the `Etcd` object is gone or names no authority, it waits with a `RequeueError` of one
minute. The Deployment of the API server holds the name of the Secret, not a hash of its contents, so its template does
not change and no replica is replaced. The paragraph of the control plane plan that says that no Secret changes
(CP-019) is revised accordingly.

#### Tests with a short validity

envtest gives the reconcilers a validity of one minute, so that a certificate becomes due 40 seconds after it was
issued, and tests that a certificate valid for longer than the validity is due by restarting the manager with a
validity of one hour over certificates issued for 365 days. Waiting is bounded by the timeouts of the tests, not by a
fake clock: `pki` already takes a clock, but the fake etcd and the real TLS handshakes of ETCD-017 and ETCD-018 verify
against the real time.

The end-to-end test of #505 sets `--etcd-certificate-validity=10m` on the Deployment of the operator before it creates
the `Etcd` object, and removes it at the end. The first certificates are then due after 6 minutes 40 seconds and
expire after 10 minutes, so one test sees a replacement and the expiry of the replaced certificates in about twelve
minutes. The test of CP-024 does the same in the end-to-end test of the control plane.

### Keeping the first member (ETCD-028, ETCD-029, ETCD-065, ETCD-069, ETCD-155)

**Why the first member was replaced.** `reconcileEtcdNodeDeployment` in `controllers/etcd` wrote `asFirstNode: true`
and one replica into the template of the `EtcdNodeDeployment` until the cluster had become ready for the first time,
and `asFirstNode: false` and `spec.replicas` afterwards. The field is part of the template, so of the hash that names
the `EtcdNodeSet`: the change was a new template, and the rollout of ETCD-060 built `spec.replicas` new members and
removed the first one. No requirement asked for it. Issue #671 has the record of a run.

**The fields.** `EtcdNodeDeploymentSpec` and `EtcdNodeSetSpec` each get `AsFirstNode bool`
(`json:"asFirstNode,omitempty"`), which says that the `EtcdNode` that is created is the first member of a cluster.
`EtcdNodeSpec.AsFirstNode` stays as it is (decision 78). Who writes what, and when:

| Writer | Writes | When |
|---|---|---|
| `Etcd` controller | `spec.asFirstNode` and `spec.replicas` of the `EtcdNodeDeployment`, in the one update that it makes today. The template never has `asFirstNode: true`. | `true` and one replica while `status.initialization.becameReady` is not true, `false` and `spec.replicas` afterwards, as today for the template. |
| `EtcdNodeDeployment` controller | `spec.asFirstNode` of the new `EtcdNodeSet`: when it creates the set, and in the same update in which it changes its replicas, or alone when only the field differs. Old sets are not written. | Whenever it differs from the one of the deployment. |
| `EtcdNodeSet` controller | `spec.asFirstNode` of an `EtcdNode`, when it creates it: the value of the set, or `true` when the template of the set says so, which only a set of an earlier version does. | Once, at the creation. The field of a node never changes. |

A set is read as one object, so the `EtcdNodeSet` controller sees one replica with the mark or `spec.replicas`
without it, never a mix. The exemption of `mayRemoveFrom` for a cluster that has not been ready reads
`spec.asFirstNode` of the deployment. `equalIgnoreHash` and `computeHash` do not change.

**What happens when a cluster is created.** The deployment has one replica and the mark, its set creates the first
member with the mark, and the member starts a new cluster. Once the cluster is ready, the `Etcd` controller writes
`spec.replicas` and takes the mark off in one update. The template is the same, so the set is the same: it grows one
member at a time (ETCD-025), each without the mark, each added as a learner (ETCD-151). The first member stays. A
change of the specification before the first readiness makes a new set with the mark, as today (ETCD-064).

**Never a second cluster (ETCD-155).** In `provisionEtcdMember`, a member starts a new cluster only when its
`spec.asFirstNode` is true and no other `EtcdNode` with the labels of the cluster has the condition `Provisioned`,
whether or not that node is being deleted. The list is read with the `APIReader` of the reconciler (decision 79);
the function that looks for another set-up member when the last member is removed gets the reader as a parameter and
serves both. Otherwise the member takes the path of every other member: the member list through the cluster Service,
a learner, the configuration of a member that joins, the promotion. Why this is enough:

1. A member without the mark never starts a new cluster.
2. Members without the mark are created only after the cluster has become ready for the first time, which takes a
   member that is ready, and a member is ready only once `Provisioned` is recorded for it (the prober of the
   `EtcdNode` does not probe before). So when a second member exists, a first member is recorded as set up.
3. A member that is recorded as set up is never set up as a new member again: when its virtual machine is created
   again, it comes back with its data (ETCD-174, ETCD-177) or is not set up (ETCD-178). That code does not look at
   the mark.
4. That leaves a marked member that is not recorded as set up while another member is: one that the set created in
   place of a first member that was deleted, one of a template that changed at the moment of the first readiness, or
   one of an upgrade. The check sends each of them through the cluster.

**The machine of the first member is created again (ETCD-029).** Before `Provisioned` is recorded, the next pass sets
the member up in the new machine. No other member is set up by point 2, so it starts a new cluster again, and the
earlier machine with whatever etcd ran in it is gone (decision 82). After `Provisioned` is recorded, point 3 holds.
Nothing changes in this code except the check of ETCD-155.

**The upgrade (ETCD-069).** Three states of a cluster, by what the earlier version left:

1. *The replacement is over.* The template has `asFirstNode: false`, and the new version writes the same template
   and no mark. Same hash, same set, no rollout.
2. *The cluster has not been ready.* The set has the template with `asFirstNode: true`. The new version writes the
   template without it and the mark on the deployment, so a new set with the mark is made, and the first member is
   replaced: removed first while it is not ready, as ETCD-064 does, and otherwise after the new member, which
   ETCD-155 makes join it, is ready.
3. *The replacement is under way.* The set of the new members has the template that the new version writes, so it
   stays the new set, and the rollout ends as the earlier version would have ended it: the first member is removed
   last.

**Tests that wait for the first member to go.** About fifty places in eighteen files under `test/envtest` use
`harness.HasLeft` with the first member or `harness.SettledWithoutFirstMember`, or say in a comment that the first
member is replaced, so that what they test starts after that replacement. With this revision a cluster has settled
when it has its members, so `SettledWithoutFirstMember` goes and its callers use `SettledAt`, and the waits for the
first member to leave go where the test only waited for the cluster to stop changing. No requirement loses its test
by that. Three kinds of tests change in what they do, not only in how they wait:

- The tests of ETCD-065 and of ETCD-066 for the first member in `test/envtest/rollout` start a replacement with a
  change of `spec.version` on a cluster of one member that has settled, instead of waiting for the one that came by
  itself.
- The tests of ETCD-174 to ETCD-178, and the end-to-end tests of a member that comes back, now run over the first
  member, whose configuration says `initial-cluster-state: new`: the member of a cluster of one is the first member,
  where it used to be its replacement. That is the case that point 3 above is about.
- The member model of the harness reports a violation when a set-up script with `initial-cluster-state: new` is run
  while the model has a member that is set up, so that every envtest of the etcd layer checks ETCD-155 in passing.

**The end-to-end tests.** `waitUntilSettled` records every virtual machine that it sees, and the tests of a cluster
of one member, of three members that are created at once (the cluster of the control plane tests), and of three
members after a change of the size check that those are the members at the end (ETCD-028). The comment of
`settleTime` and the one in `TestEtcdThreeMembers` no longer say that the first member is replaced. The time limits
do not change (decision 83).

### Updating the minor version (ETCD-201 to ETCD-212)

Nothing changes in how members are replaced. The revision adds four rules to the schema, one request to etcd and
two fields of the status to the prober of the `Etcd` kind, and tests of what the operator already does.

#### The rules (ETCD-201 to ETCD-204, ETCD-212, ETCD-006)

Four `+kubebuilder:validation:XValidation` markers on the type `Etcd` itself, not on `EtcdSpec`, so that the rules
are at the root of the schema and can read `self.status`. Each has `fieldPath=".spec.version"` and a
message. In the rules below, `NEW` stands for `self.spec.version`, `OLD` for `oldSelf.spec.version`, `BASE` for
`self.status.version`, `CHANGED` for

```text
!has(oldSelf.spec.version) || !has(self.spec.version) || self.spec.version == oldSelf.spec.version ||
```

and `GUARD` for `CHANGED !has(self.status) || !has(self.status.version) ||`.

| Requirement | Rule | Message |
|---|---|---|
| ETCD-212 | `CHANGED (has(self.status) && has(self.status.version)) \|\| !OLD.matches('^[0-9]+\\.[0-9]+\\.[0-9]+$') \|\| (int(NEW.split('.')[0]) == int(OLD.split('.')[0]) && int(NEW.split('.')[1]) == int(OLD.split('.')[1]))` | `changes the minor version before the operator has reported the version of the cluster in status.version` |
| ETCD-201 | `GUARD (int(NEW.split('.')[0]) == int(BASE.split('.')[0]) && int(NEW.split('.')[1]) >= int(BASE.split('.')[1]))` | `'lowers the minor version: the cluster is at ' + BASE` |
| ETCD-202 | `GUARD int(NEW.split('.')[1]) <= int(BASE.split('.')[1]) + 1` | `'skips a minor version: the cluster is at ' + BASE` |
| ETCD-203 | `GUARD int(NEW.split('.')[1]) != int(BASE.split('.')[1]) + 1 \|\| !(int(BASE.split('.')[1]) in {5: 32, 6: 11}) \|\| int(BASE.split('.')[2]) >= {5: 32, 6: 11}[int(BASE.split('.')[1])]` | `'needs a later patch version first: the cluster is at ' + BASE + '; an update to 3.6 needs 3.5.32 or later, and an update to 3.7 needs 3.6.11 or later'` |

These are the rules of the trial of decision 87, and the implementation may write them differently as long as the
envtest tests pass. What the trial showed has to stay:

- `CHANGED` makes every rule pass for an update that does not change `spec.version`, which includes every write
  of the status, where the API server keeps the stored `spec`. CEL rules with `oldSelf` are not ratcheted, so this
  is in the rule itself.
- Exactly one of ETCD-212 and the three others judges a change: ETCD-212 while `status.version` is not set, the
  others once it is.
- `status.version` gets `+kubebuilder:validation:MaxLength=32` and the pattern of `spec.version`, so that the API
  server can estimate the cost of the rules. Without a bound, or with a message that computes more, it refuses the
  definition.
- The rules need no feature beyond `split`, `int`, `matches`, map literals, `messageExpression`, and `fieldPath`,
  which the API servers that the operator is tested on (1.37) have.

ETCD-006 holds because the API server applies the rules. The description of `spec.version` drops "the operator does
not prevent it" and names the rules and `status.version`. The user documentation gets a section on updating the
version of etcd: one minor version at a time, the minimum patch versions, how to wait for the condition, that going
back is possible only during the update, and that there is no backup yet.

When a minor version is added to the supported versions later, the same pull request adds its minimum patch version
to the map of the rule of ETCD-203 and to the message, after the upgrade guide of that version was read, and checks
that `etcd.yaml.tmpl` sets nothing that the new version has removed. The template sets no v2 flag and no
experimental flag today, which is why members of 3.5, 3.6, and 3.7 all start from it; etcd 3.7 does not start when
it is given an `--experimental-*` flag.

#### The cluster version of etcd, `status.version`, and the condition (ETCD-205, ETCD-206, ETCD-111, ETCD-113)

- `etcdclient.Interface` gets `ClusterVersion(ctx, address, tlsConfig) (string, error)`, which requests `/version`
  with the HTTP client of `Health` and returns `etcdcluster`. An answer that is not a version, such as
  `not_decided`, is returned as it is, and the caller treats everything that is not `MAJOR.MINOR.PATCH` as "not
  reported". The fake of the tests gets a cluster version that a test sets.
- The prober of `controllers/etcd` computes, after the two probes that it has:
  1. the versions of the members: `spec.version` of every `EtcdNode` object of the cluster that exists. An
     `EtcdNode` object exists from the creation of a member until its virtual machine is deleted, because its
     finalizer keeps it, which is the span that ETCD-205 names. The prober already lists these objects for
     `MembersHealthy`.
  2. the cluster version of etcd, through the cluster Service, with the client certificate and the checks of
     ETCD-017.
  3. `status.version`: the lowest of 1, when the minor version of 2 is its minor version; otherwise unchanged.
  4. the condition `VersionUpToDate`, by the rows of ETCD-113 in their order.
- Both are fields of the prober's field manager: `proberStatus` in `controllers/etcd/status.go` adds
  `VersionUpToDate` to the conditions it applies, and `status.version` when it is set, so ETCD-111 holds as for the
  other fields of the prober.
- `getProbeInterval` returns the short interval, five seconds, also while `VersionUpToDate` is not `True`. Today a
  healthy cluster is probed every three minutes, which would break the minute of ETCD-205 and ETCD-206: the removal
  of the last old member and the raise of the cluster version change no object that the prober watches. A change of
  `spec` already brings a probe forward at once, and after a start of the operator every cluster is probed once
  (ETCD-211).
- The prober does nothing for an object that is being deleted, as today, so both keep their last values then.
- The versions are compared with a small function in `etcdrelease`, next to the supported versions, with unit tests
  for the order of `3.5.9` and `3.5.10`.

#### What the operator already does (ETCD-207 to ETCD-210)

No change of the controllers is expected. The experiment saw the behavior of ETCD-207 in five runs, of ETCD-208 in
one, and of ETCD-209 in three, on the code of `main` at `997e6af8`. If a test of them fails, the cause is reported
before anything is changed.

#### The upgrade (ETCD-211)

The rules judge updates only, the two new fields are optional, and the prober writes them for every object after
the operator starts. Nothing reads `status.version` but the rules, so until then an object accepts every update but
a change of the minor version (decision 89).

### Reporting a certificate that is not replaced (ETCD-216 to ETCD-223, CP-250, CP-251)

Today a replacement that fails is logged and tried again, and nothing else (decision 67). The three places that
replace a certificate are `reconcileClientCertificate` in `controllers/etcd/pki.go`, `rotateMemberCertificates` in
`controllers/etcdnode/rotation.go`, and `reconcileEtcdClient` in `controllers/controlplane/etcd.go`. None of them
changes for this revision, except that the second records one more field.

#### What the report must not depend on

Issue #723 asks that the report does not fail together with the certificate, with a management cluster that runs on
itself in mind (#403). What can fail together, and what the design does about each:

| What fails | Why the report still comes |
|---|---|
| The SSH server of a member, or the command in it | The report is computed from `installedCertificateNotAfter` and the clock, not from the attempt. |
| The reconciliation of the `Etcd` or `EtcdNode` object, before it reaches the certificates | The prober computes the report, on its own schedule (decision 107). |
| The write of a Secret, or the Secret of the authority | The prober only reads the certificate that is in use. |
| etcd of the reported cluster does not answer | The prober computes the report before it probes, and does not need the answer. |
| The operator does not run | The condition is stale. `status.certificatesExpirationTime` was written when the certificate was installed, and is still right. |
| The API server that stores the report keeps its data in the reported cluster | The report is written at least a quarter of the validity before the expiry, while the API server works. After the expiry nothing can be written, and nothing has to be. |
| Events are deleted after an hour | The condition and the field carry the report. The event is only the notice. |

What remains is a prober that itself does not run while the rest of the operator does, which the design does not
cover, and a user who does not look: nothing leaves the Kubernetes cluster (a known limitation).

#### `pki`

- `OverdueAt(cert *x509.Certificate, validity time.Duration) time.Time` returns
  `cert.NotAfter.Add(-validity/3 + GracePeriod(validity))`, and `IsOverdue(cert, validity, now)` is
  `!now.Before(OverdueAt(cert, validity))`. `GracePeriod(validity)` is `min(time.Hour, validity/12)`.
- Neither looks at whether the end is further away than the validity, so a certificate that is due only for that
  reason is not overdue (decision 106).

#### The `EtcdNode` kind and its reconciler

- `EtcdNodeStatus` gets `installedCertificateNotAfter *metav1.Time`, optional, owned by the field manager of the
  reconciler. It is written wherever `installedCertificateSerial` is written, from the same certificates, as the
  earlier of the ends of the serving and the peer certificate: after a setup (`controllers/etcdnode/reconciler.go`),
  after an installation succeeded, when the serial of a member of an earlier version is taken over from its Secret
  (decision 56), and from the presented certificate for an etcdadm member without a Secret (decision 63).
- A member of a version before this one has the serial and not the time. The first reconciliation after the upgrade
  writes the time from the Secret when the serial of the Secret's `server.crt` is the recorded one, without running
  anything (ETCD-223). When the Secret holds another certificate, because an installation was failing when the
  operator was upgraded, it reads the certificate that the member presents with `ServingCertificate`, as for an
  etcdadm member, and records its end when its serial is the recorded one.
- The field is cleared with the serial when a member waits to be set up again (ETCD-174).

#### The prober of the `Etcd` object

`controllers/etcd/prober.go` computes the report at the start of every probe, before the health check, from what it
reads from the cache:

1. The client certificate, from the Secret that `status.clientCertificateRef` names. A Secret that is missing, not
   owned, or holds nothing that parses gives no certificate.
2. For each `EtcdNode` object of the cluster that is not being deleted, whose condition `Provisioned` is `True`, and
   whose `status.provisionedVirtualMachineInstanceUID` is the UID of its VirtualMachineInstance: its
   `status.installedCertificateNotAfter`, when set. These are the members whose certificates ETCD-198 lets the
   operator replace. The prober already lists these objects for `status.version`.
3. `status.certificatesExpirationTime` is the earliest of these ends, or absent when there is none.
4. The condition is `False` with `ClientCertificateOverdue` when the client certificate is overdue, else `False`
   with `MemberCertificatesOverdue` when a member's end is overdue, else `True` with `UpToDate`. The message is
   built from the names in byte order and the earliest end among the overdue ones, formatted in UTC.
5. When the condition is `False` and either it was not `False` in the status that was read, or the new message
   names a certificate that the old message did not, the prober records the event, after its apply succeeded. The
   comparison is with the stored condition, so a restart records nothing twice. The stored condition holds the
   names only in its message, so the message has a fixed form from which they are read back: a function
   `overdueNames(message)` next to the one that builds the message, tested together with it.

The prober applies the condition and the field with `kubernetesimal-etcd-prober`, which comes to own them as it owns
`VersionUpToDate` and `status.version` ([Who owns what](#who-owns-what-etcd-111)). It gets an
`events.EventRecorder`, as the reconciler has one. The next
probe is the earliest of the probe interval and the time at which the next reported certificate becomes overdue, so
the minute of ETCD-217 comes from that delay. The five minutes of ETCD-220 and ETCD-221 are the probe interval of
three minutes while the cluster is healthy, with the cache; the prober does not come to watch the `EtcdNode`
objects for it. It skips all of this for an object that is being deleted (ETCD-216).

After a restart every object is probed once, which gives ETCD-223, and ETCD-217 for a certificate that became
overdue while the operator did not run.

#### The `ControlPlane` reconciler (CP-250, CP-251)

The reconciler runs every ten seconds and writes the status also when a step failed (`Reconcile` in
`controllers/controlplane/reconciler.go`). At the start of `doReconcile`, before any step that can fail, it reads the
Secret `<name>-apiserver-etcd-client` from the cache. When the Secret is owned and its `tls.crt` parses, it sets
`status.etcdClientCertificateExpirationTime` to its end and the condition `EtcdClientCertificateUpToDate` by
`pki.IsOverdue`, and records the event when the condition was not `False` in the status that it read. When there is
no such certificate, it leaves the condition as it is and clears the field. Both are applied with
`kubernetesimal-controlplane-reconciler`. The table of the reasons in the code gets the two reasons; the table of
CP-064 in the specification is not touched, because CP-250 gives them.

#### API, generated files, and documentation

`EtcdStatus.CertificatesExpirationTime *metav1.Time`, `ControlPlaneStatus.EtcdClientCertificateExpirationTime
*metav1.Time`, `EtcdNodeStatus.InstalledCertificateNotAfter *metav1.Time`, the constants of the condition types and
the reasons, `make manifests generate api-reference`, the troubleshooting page of `docs/user` with what to do when
the condition is `False` (read the log of the operator, check the SSH server of the member, or replace the member
with a change of ETCD-060, which gives it new certificates), and a change file of the kind `Added`. The known
limitation of the troubleshooting page that names the log as the only place goes.

### The size of a member, and a database near its limit (ETCD-224 to ETCD-238)

Issue #840, decisions 116 to 131. Today `k8s/vmi` gives every VirtualMachineInstance a memory request of `2Gi`
(`DefaultResourceMemory`) and nothing for the CPU, the template of `etcd.yaml` has no quota, and the prober of the
`Etcd` object sends a status request to every member and reads only whether it failed. Nothing was run for this
revision: it is written from the result of #795, from the code at `02877912`, and from the documentation and the
source of etcd, KubeVirt, and Kubernetes that the decisions link.

#### What was measured and what is inferred (issue #840)

| Statement | Basis |
|---|---|
| Members of one virtual CPU and `2Gi`: no failed request up to 510 MB in use with small objects | Measured in #795, three sizes, one run each. |
| The same members: 2 failed requests of 3,305 at 504 MB of objects of 100 kB | Measured, one run. |
| The same members: failures from 750 MB in a fragmented file, none in a compact one | Measured, two runs and one. |
| The same members: not available at 1 GB | Measured, five runs, on two virtual machines. |
| Members of `3Gi` serve 500 MB of large objects without a failure | Measured, one run. Nothing above 500 MB, and no larger member, was run. |
| The memory limits it, not the CPU | Measured for the CPU: never above half of one. Inferred for the memory, from the one run with `3Gi` and from where the file left the page cache. |
| The limit grows in proportion to the memory, so a fifth warns and a half is the quota, for every size | **Inferred.** Two sizes were run. The memory that etcd needs beside the file did not depend on the member, so the shares are on the low side for large members. |
| A member with more virtual CPUs serves more | **Not known.** Not tried; etcd's hardware recommendations pair them. |
| A member of less than `2Gi` works | **Not known.** Not tried, so not allowed (decision 117). |
| The quota is compared with the file size; a member that applies a write over its quota raises the alarm for all; the alarm stays until it is disarmed | Documentation and source of etcd (decision 122). No run of #795 reached a quota. |
| A member that joins gets the file as it is, free pages included | Source of bbolt, not tried. |
| The status answer has `dbSize`, `dbSizeInUse`, and the alarms | Source of etcd 3.7.5; the fields exist since 3.4, and the supported versions begin at 3.5.0. |
| The guest has the memory of the request and the cores of `spec.domain.cpu.cores`; the Pod asks for a tenth of a CPU for each | Documentation and source of KubeVirt (decisions 116 and 119). The guest of today sees 1,896 MiB of its `2Gi` (#795). |
| A virtual machine that does not fit has `PodScheduled` `False` with `Unschedulable` on its VirtualMachineInstance | Source of KubeVirt 1.10. #835 saw such a virtual machine stay pending; the condition was not read then. |
| A change of the size replaces members as a change of the boot image does | The same code path. The end-to-end tests replace members for a change of the version, and #795 did so once with 489 MB. A replacement for another size was never run. |

#### The API (ETCD-224, ETCD-225, ETCD-006)

`api/v1alpha1` gets a type that `EtcdSpec` and `ClusterEtcdSpec` share, in a file of its own next to `BootImage`:

```go
// VirtualMachine is the size of the virtual machine of each etcd member.
// +kubebuilder:validation:XValidation:rule="!has(self.memory) || quantity(string(self.memory)).sub(int(quantity(string(self.memory)).asApproximateFloat())).compareTo(quantity('0')) == 0",message="memory must be a whole number of bytes",fieldPath=".memory"
// +kubebuilder:validation:XValidation:rule="!has(self.memory) || quantity(string(self.memory)).compareTo(quantity('2Gi')) >= 0",message="memory must be at least 2Gi",fieldPath=".memory"
type VirtualMachine struct {
    // CPUs is the number of virtual CPUs.
    // +kubebuilder:default=1
    // +kubebuilder:validation:Minimum=1
    // +optional
    CPUs *int32 `json:"cpus,omitempty"`
    // Memory is the memory of the virtual machine. At least 2Gi.
    // +kubebuilder:default="2Gi"
    // +optional
    Memory *resource.Quantity `json:"memory,omitempty"`
}
```

and `EtcdSpec` gets `VirtualMachine *VirtualMachine` (`json:"virtualMachine,omitempty"`, `+optional`), with no
default on the field itself (decision 118). The rules are those of `DataDisk` for its size, with the quantity
library of the API server
([CEL in Kubernetes](https://kubernetes.io/docs/reference/using-api/cel/#kubernetes-quantity-library)). The schema
test comes first and shows what the plan assumes: that a default inside an absent object is not applied, on create
and when a stored object is read; that the rule of a whole number of bytes rejects `2147483648500m` and accepts
`2.5Gi`; that the rules run after the defaults; and that the errors name the fields. If one does not hold, the work
stops and reports it, because ETCD-224 and ETCD-232 rest on it.

The rule of a whole number of bytes was `quantity(string(self.memory)).isInteger()` in the approved plan. The schema
test of the implementation (#853) showed that it rejects `2.5Gi` and `1.5Ti`, which are whole numbers of bytes:
`isInteger()` is false for every quantity that the API server holds in a decimal form, which a binary suffix after a
fraction gives (`AsInt64` of `resource.Quantity`). The rule above subtracts the whole number nearest below the
quantity, as a double, and compares the rest with zero in the exact arithmetic of the quantity. Measured in envtest:
it accepts `2.5Gi`, `1.5Ti`, and `2147483648000m`, and rejects `2147483648500m` and `2147483648.000000001`, which a
rule that compares doubles accepts. A double holds every whole number of bytes up to 2^53 exactly, so the rule
rejects a whole size above 2^53 bytes (8 PiB) whose double is not that size, which no member has. A rule that parses
`string(int(...))` with `quantity()` again was refused by the API server, because its estimated cost is above the
budget. The owner confirmed the rule above, with its limit, on 2027-01-01.

A helper in `api/v1alpha1` returns the size with the defaults applied and tells whether it is the default size, by
comparing numbers, so that `2048Mi` is `2Gi`. Everything below goes through it.

#### The internal kinds and the hash (ETCD-060, ETCD-227, ETCD-232)

`EtcdNodeSpec` gets the same optional `VirtualMachine *VirtualMachine`, and the templates of `EtcdNodeSet` and
`EtcdNodeDeployment` with it. The `Etcd` controller copies the size into the template of the `EtcdNodeDeployment`
**only when it is not the default size**, with both fields set and the memory in its canonical form, and leaves the
field out otherwise. That gives, by the rule for templates of the
[plan of upgrades](../upgrade/plan.md#the-rule-for-templates-upg-012-to-upg-016):

- a template that is equal to what the previous release stored for every object without the field, so no new set
  and no replacement after an upgrade (ETCD-232, UPG-012);
- the same template for an absent field and for the default size written out (ETCD-227);
- another template when the size changes, which starts the rollout of ETCD-060.

`computeHash` writes the size into the hasher after the rest, only when the template has it, as it does for
`ContainerDiskImage` and `DataDisk`, so the values that `TestComputeHashIsStable` pins stay and a case with a size
gets a hash of its own. `hashshape` does not change. The `EtcdNodeSet` controller passes the field down as it does
`DataDisk`. The WorkerNode side is not touched: the copy of the Deployment and Set controllers there has no such
field, and CLAUDE.md asks only that a fix to one copy is checked against the other.

The memory of a member (the term) is read from the template of its `EtcdNode` object, with the default size for an
absent field, which is also right for every member of an earlier version.

#### The virtual machine (ETCD-226)

`k8s/vmi` gets `WithMemory(quantity)` and `WithCPUs(n)`. The default VirtualMachineInstance keeps its memory request
of `2Gi`. The `EtcdNode` controller calls the options only when the template has a size: `WithMemory` replaces the
request, and `WithCPUs` sets `spec.domain.cpu.cores` for more than one. The VirtualMachineInstance of a member is
created once and never updated, so a member keeps the size it was created with, and a virtual machine that is
created again for a member (ETCD-174) gets the size of its template. `k8s/vmi` is also used for the nodes of a node
pool, which do not call the options.

#### The quota (ETCD-231)

`controllers/etcdnode/setup.go` renders `etcd.yaml` from a template. It gets one optional line,
`quota-backend-bytes: <n>`, written when a function `quotaFor(memory)` returns more than etcd's default:
`min(max(memory/2, 2 GiB), 8 GiB)`, as an integer. For a member of up to `4Gi` the line is absent and the file is
what it is today. The function is in `controllers/etcdnode`, and the prober does not need it: it reports the alarm
that etcd raises, not a comparison of its own.

#### A virtual machine that cannot be scheduled (ETCD-229, ETCD-230, ETCD-115)

Nothing changes in how a replacement proceeds: the `EtcdNodeDeployment` controller adds one member and waits for it
to be ready, and the `EtcdNode` controller waits for the address of the VirtualMachineInstance before it issues
certificates and sets the member up, which is when the member is added to the member list. ETCD-229 is claimed by
tests of that.

For the report, the prober of the `EtcdNode` object, which already reads the VirtualMachineInstance of its member,
sets the message of `Ready` to a fixed text when the VirtualMachineInstance has `PodScheduled` `False` with
`Unschedulable`, before its other checks. The text of the scheduler is not copied, because it can differ from one
attempt to the next (ETCD-115). The prober of the `Etcd` object lists the `EtcdNode` objects of its cluster and
their VirtualMachineInstances from the cache, as it does for `status.version` and for the report of certificates,
and records the event for each member whose VirtualMachineInstance has the condition, at most once in 30 minutes
for each member: it keeps the time of the last event for each member in memory, and after a restart it records one
again, which ETCD-230 allows. While a member is missing from the member list, `MembersHealthy` is `False` and the
prober runs every five seconds, so the minute of ETCD-230 holds.

#### The condition (ETCD-233 to ETCD-238, ETCD-111, ETCD-113)

- **`etcdclient`.** `MemberStatus` comes to return what it read: `dbSize`, `dbSizeInUse`, and the alarms of
  `errors` that are of the type `NOSPACE`, with the member identifiers that they name. The fake of the envtests
  gets the same, settable by a test for each member. Its callers that only want to know whether the member answers
  ignore the value.
- **The prober of the `Etcd` object** (`controllers/etcd/prober.go`, `controllers/etcd/etcd.go`). The loop that
  checks the members for `MembersHealthy` keeps the answers of the members that answered. A pure function takes
  them with the memory of each member, from its `EtcdNode` object, and the stored condition, and returns the new
  condition: `QuotaExceeded` when an answer lists the alarm; `NearLimit` by the warning size, or by nine tenths of
  it when the stored condition is `False` with `NearLimit`; `WithinLimit` otherwise; and nothing when no member is
  counted, in which case the prober leaves the stored condition out of what it changes. The members that the
  message names are those of the answers, and for the alarm the members whose identifier the alarm names, as far
  as the `EtcdNode` objects record it (`status.memberID`).
- **The loop stops at the first member that does not answer today,** because `MembersHealthy` needs no more. It
  comes to ask every member, so that the sizes of the others are still read. The reason and the message of
  `MembersHealthy` stay those of the first member that fails, as today.
- **The event** is recorded after the apply succeeded, when the condition was not `False` in the status that was
  read, when its reason differs, or when the new message names a member that the stored one did not. The names are
  read back from the stored message, with the function that issue #723 adds for the same purpose, or one like it.
- **Writing.** The prober applies the condition with `kubernetesimal-etcd-prober`, which comes to own it
  ([Who owns what](#who-owns-what-etcd-111)).
- **The interval** stays three minutes while the cluster is healthy, which with the cache gives the five minutes of
  ETCD-234. After a restart every object is probed once, which gives ETCD-238.

#### A management cluster that runs on itself (#403)

The roadmap ends with a management cluster whose own etcd is an `Etcd` object in itself. What this revision does
there, by what fails together:

| What happens | What holds |
|---|---|
| The database nears the limit | The condition is written while the API server works, long before the cluster stops answering. |
| The space alarm is raised | The API server accepts no write, so neither the condition nor the event of `QuotaExceeded` is stored. The condition still says `NearLimit`, which it said before. `etcdctl` with the client certificate, from a copy of the Secret that was taken before, is the way in. The user documentation says to keep that copy, as it has to for an expired certificate. |
| No member answers | Nothing is reported by this condition (decision 128), and nothing could be stored. |
| The size is changed | The members of the cluster that stores the change are replaced one at a time, as for an update of etcd, which the operator already does while it runs on something else. On itself, each write of the operator goes through the cluster that it changes; ETCD-061 keeps the quorum. Not run. |
| The new size does not fit | Nothing is removed (ETCD-229). The management cluster needs room for one more virtual machine of its own etcd. |
| The operator is upgraded | No virtual machine is created again and no file changes (ETCD-232), which is ADR 0019 for the cluster where it matters most. |

Nothing here was tried on such a cluster. What #403 has to look at when it comes: that the warning leaves time to
act before the alarm for the growth that such a cluster has, and how a user disarms an alarm without an API server
that accepts writes.

#### API, generated files, permissions, and documentation

What the implementation changes in the directories that the owner reviews:

- **`api/v1alpha1/`**: the type `VirtualMachine` and its helper; the field in `EtcdSpec`, `ClusterEtcdSpec`, and
  `EtcdNodeSpec`; the constants of the condition types `DatabaseSizeWithinLimit` and
  `EtcdDatabaseSizeWithinLimit`, of their reasons, and of the three reasons of events; and what
  `make manifests generate` derives from them (`zz_generated.deepcopy.go` and the apply configurations).
- **`config/crd/bases/`**: the definitions of `etcds` and `clusters` get the field with its defaults and its two
  rules, and those of `etcdnodes`, `etcdnodesets`, and `etcdnodedeployments` get it in their templates. Nothing is
  removed and nothing becomes required, so `make api-check` reports additions only, and
  `docs/api-breaking-changes.md` gets no entry.
- **`config/rbac/`**: nothing. No marker `+kubebuilder:rbac` is added or changed.
- **`docs/user/`**: `api-reference.md` is generated. `concepts.md` says today that the size cannot be set, and
  gives the limit of the default member since pull request #842, as `installation.md` and `troubleshooting.md`
  do: they come to say how to choose a size,
  what it does to the limit and to the quota, that a change replaces the members and needs room for one more, and
  what to do when the condition is `False`. `troubleshooting.md` gets the condition, the event of a virtual machine
  that cannot be scheduled, and the way out of a space alarm.
- **Change files** of the kind `Added`, one for each step that a user notices.

### Removing a member while the cluster is in use (ETCD-239 to ETCD-250)

Only `controllers/etcdnode` changes, and one helper moves into `controllers/membership`. No type, field, marker, or
permission changes: the manager already reads EndpointSlices and `EtcdNode` objects.

What fails a write today, from the investigation of #838: the leader drops the proposals that reach it while it
gives the leadership away; a member that applies its own removal takes no proposal and listens for one more second;
and its process ends with requests in flight. The second and third go away when the member has no client left
before it is removed, which a stop of etcd in order achieves: etcd closes its client connections first, and the
clients connect again through the Service. The first stays, once, and is the exception of ETCD-239.

The steps for an `EtcdNode` object that is being deleted and whose member is not finalized, in
`finalizeEtcdMember`. Each one returns a `RequeueError` while it waits, and reads what it needs again when it is
run again:

1. **The member list**, through the cluster Service, as today. No entry for the member counts as done.
2. **The leadership (ETCD-241).** `handOverLeadership` gets the transferee from a new function instead of taking
   the first started member: it lists the `EtcdNode` objects of the `Etcd` object, keeps those without a deletion
   timestamp that are ready and whose template hash is that of the newest `EtcdNodeSet` of the
   `EtcdNodeDeployment`, sorts them by creation time and name, and takes the first whose member is a voting member
   of the member list. Without one it looks at the same list without the test for readiness: when it holds an
   object, a member of the present specification exists and is not ready, and the step returns a `RequeueError` with
   a delay of ten seconds, which the watch of the `EtcdNode` objects cuts short when the member becomes ready
   (ETCD-250). Only when the list is empty it falls back to the loop of today. After `MoveLeader` returns, it asks
   the member again who leads and goes on only when it is another member.
3. **Whether to stop (ETCD-244, ETCD-245).** The entry has a name and client URLs, and the member answers a status
   request. Every other voting member is asked for its status, with a timeout of two seconds, and those that
   answer are counted against the member list. The EndpointSlice of the cluster Service is read: while it lists
   the address of the member as ready, and the deletion timestamp is less than 30 seconds old, the step waits.
   When a condition fails, step 4 is skipped.
4. **The stop (ETCD-244, ETCD-246, ETCD-247).** A new template `templates/stop-etcd.sh.tmpl`, run with
   `setupCommand` through the `CommandRunner` with a timeout of 30 seconds:

   ```bash
   systemctl stop etcd-comeback.timer 2>/dev/null || true
   systemctl reset-failed etcd-comeback.service 2>/dev/null || true
   systemd-run --unit=etcd-comeback --on-active=120 systemctl start etcd.service
   systemctl stop etcd.service
   ```

   The timer is armed before the stop, so that a connection that breaks after the stop leaves no member without
   one, and it is armed again when the step is repeated. A timer of systemd fires within a minute after its time,
   and it is armed some seconds before the unit has stopped, which gives the "between 100 seconds and three
   minutes" of ETCD-247. A failure is a `RequeueError` until the deletion
   timestamp is 90 seconds old; from then on no attempt begins, and one that began earlier ends by its timeout, so
   the removal follows within 120 seconds.
5. **The removal**, as today, with ETCD-152, but without asking the member who leads once it is stopped: the run of
   2026-12-30 shows that this question waits five seconds for an answer that cannot come. The operator asks in the
   same run as the stop, which is well within the ten seconds of ETCD-244. Then `status.IsMemberFinalized()` is set, and
   `finalizeVirtualMachineInstance` follows as today (ETCD-052).

A member that the timer started again after it was removed finds that it is no longer a member, and its etcd ends
with the exit code 0, so `Restart=on-failure` does not start it again. Its virtual machine is deleted by then or
about to be.

The experiment waited until the `EtcdNode` object had been deleting for five seconds before the stop, to let
kube-proxy drop the member. The design waits for the EndpointSlice instead. A client that connects again while a
node still has the old rules is refused by the stopped member and tries again, and the etcd client sends a write
again that never left. Whether that is enough is on the list of runs.

#### What only a run can answer

The investigation tried the stop with an experiment, and not the design above. This was the list for a run with
one virtual machine of the end-to-end tests and the probe of the investigation. The run was made on 2026-12-30, and
[what it found](#what-the-run-of-2026-12-30-found) follows the list.

1. With the move by the operator to the member of ETCD-241, and the stop after it: how many patches fail in a
   replacement of three members, how far apart they were sent, how they are answered and after what time, and
   whether one was applied. Ten replacements or more.
2. That the leadership moves once in a replacement, with the leader on the member that is removed first and on the
   one that is removed last, so that one move is shown and not luck, and not at all in a decrease that removes
   followers.
3. That the removal of a follower after the stop still fails nothing, without the wait of five seconds.
4. The time of the stop, and the time between the stop and the removal, which is the time without a failure to
   spare.
5. The timer: on both reference images, that etcd is back two to three minutes after the stop, and that a member
   that was removed in between ends without a restart loop.
6. One removal in which the stop fails, and one in which the command does not return: that the change goes on as
   today, and how many seconds it costs.
7. Two replicas of the API server, and five members, once each, if the machine carries them.

The load of the machine is recorded with every number.

#### What the run of 2026-12-30 found

One virtual machine of the end-to-end tests, the operator of `main` at `23bfabd8` with an experiment that carries
out steps 2 to 4 in front of the removal of today, three members, one replica of the API server except where it
says two, and the probe of the investigation: 100 patches and five lists a second, every patch with a key of its
own. A conformance run used the same machines. The load of the virtual machine was 3 to 18 and that of its host 1
to 39 during the changes, so every time below is an upper bound; the counts of failed requests depend on the rate of
the probe and not on the load.

| Change | Times | Moves by the operator | Failed patches for each change |
|---|---|---|---|
| Patch version, leader on the member that is removed last | 5 | 1 each | 6, 4, 10, 6, 11 |
| Patch version, leader on the member that is removed first | 3 | 1 each | 4, 2, 2 |
| Patch version, the stop of one follower fails; the same, it does not return | 2 | 1 each | 5, 0 |
| Boot image, Ubuntu to Fedora | 1 | 1 | 6 |
| Patch version, two replicas of the API server, Fedora | 1 | 1 | 7 |
| Decrease from four to three, the leader is the oldest member | 1 | 0 | 0 |
| Decrease from four to three, the leader is the newest member | 1 | 1 | 8 |

- **The exception (list 1).** 71 patches failed in 14 changes, all in the 13 moves, and none at any of the 38
  removals otherwise. The failed patches of one change were sent within 0.12 seconds at most. Those of one move
  were all of one kind: `raft proposal dropped`, answered after 3 to 92 ms (57 in nine moves), or
  `etcdserver: request timed out`, answered after 7.0 to 7.1 seconds (14 in three moves). One move failed nothing.
  No list failed, of 32,299.
  None of the failed patches had been applied, with nine more that failed at moves by hand, 80 in all. All of the
  624,252 patches that were answered with success were found afterwards. So ETCD-239 says one second, which is
  what etcd allows a move, and not the two of the first draft.
- **One move (list 2).** Every move went to the oldest ready member of the present specification, was carried out
  by etcd at the first request, in 0.16 to 0.66 seconds, and was the only one of its change, wherever the leader
  was.
- **No wait (list 3).** The stop began 0.6 to 2.8 seconds after the removal began, once the EndpointSlice no
  longer listed the member as ready. 36 members were stopped so, 23 followers and 13 that had led a moment before,
  and no request failed.
- **The times (list 4).** The stop took 1.6 to 2.0 seconds four times and 8.7 to 10.5 seconds otherwise. The
  removal followed 5.1 to 5.9 seconds after the stop. Those five seconds are of the experiment: the code of today
  asks the stopped member who leads before it removes it, and waits for the answer. The design asks before the stop
  only, and the implementation has to leave that question out afterwards.
- **The timer (list 5).** On Ubuntu 26.04 and on Fedora 45, with the operator stopped, the etcd of a follower was
  active again 115 to 132 seconds after its stop. So ETCD-247 says from 100 seconds, since the timer is armed
  before the stop. A member that was taken out of the member list while it was stopped: when the timer started its
  etcd, etcd ended with a failure once, systemd started it again once, and it ended with the exit code 0 within
  25 seconds and stayed so. The operator then deleted its virtual machine and ran no command in it.
- **A stop that fails (list 6).** With a script that fails, the operator tried 15 times and removed the member 90
  seconds after the removal began. With one that does not return, it tried three times for 30 seconds each and
  removed the member after 97 seconds. So ETCD-246 says 120 seconds for the removal, and 90 for the last attempt to
  begin. The change went on, and no request failed at these two removals, which says little: on the unchanged
  operator the removal of a follower failed requests once in eleven.
- **Not tried (list 7).** Five members: the machine was too busy for them. Four members were tried in the two
  decreases. The wait of ETCD-250, which the owner decided on after the run, and a specification that changes again
  during a replacement: a ready member of the present specification was there at every move of the run.

Not answered by a run on the machines at hand: an etcdadm member, which no supported version creates any more. That
its unit is `etcd.service` was not verified for this draft. The implementation reads the source of etcdadm for it and
reports what it finds, and the test of ETCD-249 arranges such a member as objects only.

### A second health check for a ready member (ETCD-251 to ETCD-253)

Decisions 144 to 149. Only the prober of `controllers/etcdnode` changes. No type, no field, no flag, no permission,
and no generated file changes, and `etcdclient` keeps its time limits.

- **`probeEtcdMember` is split in two** (`controllers/etcdnode/etcd.go`). What comes before the requests, the
  address from the Service of the member and the TLS configuration from the Secrets, is one step, and its failure
  makes the member not ready at once, as today. The two requests, `Health` and then `Learner`, are the health check
  of the term, and return whether the member is ready, the message of ETCD-115, and the error.
- **`Prober.doReconcile`** (`controllers/etcdnode/prober.go`) keeps its order: an object that is being deleted and
  a member that is not provisioned or not set up in its current virtual machine return before any request. Then,
  when the health check fails and `status.IsReady()` was true when the reconciliation began, the prober logs the
  failure as information ("The health check of a ready etcd member failed, and is made a second time.", with the
  cause), waits, builds the TLS configuration again, and makes the health check again. The result of the second one
  is the result of the probe: the condition, its message, and the error that `Reconcile` logs. When the first one
  succeeds, or the member was not ready, nothing is different from today.
- **The wait** is a field of the `Prober`, `SecondTryDelay`, one second in `main.go`. The wait ends early when the
  context of the reconciliation is cancelled, and the probe then returns without a result and without a write of
  the status, so that a shutdown of the operator is not held up and does not make a member not ready. The tests set
  the field to a few milliseconds.
- **Nothing is written between the two health checks**, so no other part of the operator and no user sees the
  first failure anywhere but in the log: the condition is written once, with the result of the probe, as today.
  `lastTransitionTime` keeps its value because the status of the condition does not change (ETCD-115).
- **The workers of the prober.** A probe holds a worker for up to seven seconds in place of three. The prober has
  `MaxConcurrentReconciles` workers and asks a ready member every three minutes, so the members of other clusters
  are not held up in a way that matters for ETCD-081; a cluster whose members are down has members that are not
  ready, which get no second try.
- **The interval** is not changed: three minutes after a probe that leaves the member ready, five seconds after
  one that leaves it not ready.

### Seams for tests

Two things the operator does cannot happen in envtest: it runs commands in a virtual machine over SSH, and it talks
to etcd. Both go behind small interfaces that the reconcilers receive, with the real implementations in `main.go`
and fakes in tests:

- A command runner: run a named script on a member, with a timeout.
- An etcd cluster client: health, member list, member status, member removal.

envtest also has no KubeVirt. The tests install the CRD of VirtualMachineInstance and play the part of KubeVirt by
writing the status of the objects the operator creates.

## How each requirement is tested

| Requirements | Test | Notes |
|---|---|---|
| ETCD-001 to ETCD-006, ETCD-199 | envtest | The API server applies the schema. ETCD-006 holds because no webhook is involved. |
| ETCD-200 | envtest | The test serves the schema of the earlier releases, creates a cluster without `spec.version`, stops the operator, puts the schema of the tree back, and starts it: the version, the EtcdNodeSets, and the virtual machines stay, and an update of the object is accepted. |
| ETCD-201 to ETCD-204, ETCD-212, ETCD-006 | envtest | The API server applies the rules. A table of changes of `spec.version`, each with a `status.version` that the test writes and without one: lower, skip, below each minimum patch version, the next minor version, a patch up and down, back during an update, another patch of the target during an update, two changes of the minor version in a row without a `status.version`, a version that is not supported as the version of the cluster, and an update of `spec.replicas` alone on an object whose versions the rules would reject. Each rejection is checked for the field and for what the message has to say. The manager is not running for the cases of ETCD-006. |
| ETCD-205, ETCD-206, ETCD-113, ETCD-111 | envtest | With the fake etcd client, whose cluster version the test sets, and members of versions that the test arranges by changing `spec.version` and holding the replacement: the four rows of the table in the specification in turn; a change to a lower patch version lowers `status.version` when the first member of it is created; the cluster version `not_decided`, an unreachable cluster, and a higher cluster version leave `status.version` as it is; each reason of ETCD-113, in the order of the table, with what its message names; each within one minute. For ETCD-111, the existing test of the two writers gets the two new fields. A unit test covers the comparison of versions and the prober's interval. |
| ETCD-207 | end-to-end | `TestEtcdMinorUpgrade` of issue #736: from the latest supported `3.6` to the latest supported `3.7`, three members. It records the member list and `/version` of every member during the update and checks ETCD-061, the learner and the promotion of every new member, the keys written before, and the end state. The update from `3.5` to `3.6` is run once by hand for the pull request of #736 and not on every pull request, because it doubles the time of the test; the experiment ran it twice. |
| ETCD-208 | end-to-end | The same test, before it lets the update complete: when one member of `3.7` is ready and one of `3.6` is gone, it changes the version back, waits for `VersionUpToDate`, and checks that `/version` never answered a cluster version other than `3.6.0`. It then starts the update of ETCD-207 again. About 80 seconds more in the experiment. That the rule accepts the change back is part of the envtest of ETCD-204. |
| ETCD-209 | envtest | With the fake etcd client: the cluster version is set to `3.7.0` while `status.version` is still `3.6.18`, and `spec.version` is changed back. The new member never becomes ready; no old member is removed, the condition has the reason `ClusterVersionHigher` and names both versions; after the change forward the new member is removed from the member list and deleted, the names and UIDs of the other members are the same, and the condition is `True`. That a real etcd refuses the member and loses nothing is known from three runs of the experiment and is not tested automatically: it would take an update and a failed change back in an end-to-end test. |
| ETCD-210, ETCD-239, ETCD-240 | end-to-end | `TestEtcdMinorUpgrade` runs the probe of the requirement in a Pod from before the change until the update is complete, through the change back of ETCD-208 as well, each of which is a change of its own. Every patch writes a key of its own. For each change the test fails when a list failed, when more than one patch failed (the probe sends one a second, so two failed patches are a second apart or more; no change of the test begins with a third specification while a replacement is in progress, which is the one case with two moves), when a failed patch got no answer within ten seconds, or when the leader that the test records every second was the same before and after the failed patches. At the end it reads the ConfigMap and fails when a key of a patch that was answered with success is missing. The same probe runs in the end-to-end test of a replacement that leaves the minor version as it is (decision 132). Since the revision for issue #838; until then the row said that the test fails on the first request that fails. |
| ETCD-211 | envtest | As the test of ETCD-200: it serves the schema without the rules and the new field, creates clusters, among them one with a version that is not supported and one whose `spec.version` was lowered, stops the operator, puts the schema of the tree back, and starts it. Every object is read and accepts an update of `spec.replicas`, the EtcdNodeSets and the virtual machines stay, and the condition and `status.version` appear within one minute. The test with the stored objects of the previous release (issue #729) covers the same for a real release. |
| ETCD-010 to ETCD-014 | envtest | The certificates are parsed and verified against the authority. |
| ETCD-015 | end-to-end | Needs a real etcd. |
| ETCD-016 | end-to-end | Verifies each member's certificate with the authority, under both names. One and three members. |
| ETCD-017 | envtest | A real TLS handshake with the configuration the operator gave the fake etcd client. A server with a wrong certificate makes `Ready` `False`, and does not remove a member. |
| ETCD-018 | envtest | As ETCD-017, for the readiness of an `EtcdNode` and the status of each member. The certificate of another member is refused. |
| ETCD-019 | envtest | A certificate from an authority that the suite makes the operating system trust is refused, through the cluster Service and for a single member. |
| ETCD-020, ETCD-021 | end-to-end | Reads the member list and the version from the cluster. |
| ETCD-022 | envtest | Checks how the virtual machine references the claim. |
| ETCD-024 | envtest | Checks the cloud-init data that the virtual machine is given. ETCD-023 has a row of its own below. |
| ETCD-025 | envtest and end-to-end | envtest controls when a fake member becomes ready and counts the members. |
| ETCD-026 | envtest and unit test | envtest creates the Secret late, and in a second case creates it without the key and adds the key late. The `k8s/secret` package tests the error for a missing key. |
| ETCD-030, ETCD-032, ETCD-033 | envtest | Checks the Service and the endpoints. |
| ETCD-031 | end-to-end | Connects from a Pod. |
| ETCD-034 | envtest | Two objects with one name in two namespaces. |
| ETCD-035 | envtest | Makes a member ready and waits for its ready endpoint, then removes the IPv4 address from the status of the fake VirtualMachineInstance and checks that the endpoint goes, then puts the address back, and then a different one, and checks that the endpoint is listed with it within 30 seconds. Between the steps it checks that the `Etcd` object and the `EtcdNode` have not changed, so that only the watch of the VirtualMachineInstance can explain the update. Written first, the test fails before the change. |
| ETCD-040 to ETCD-048 | envtest | The fake etcd client decides what the probes see. The time limits are checked with the real intervals. The message of `Ready` (ETCD-041) is checked by the unit tests of the prober of the `Etcd` kind, on every path that makes it `False`, with a second check for the same cause that changes nothing. |
| ETCD-049 | envtest | The fake etcd client records the deadline of each request for the member list, and the suite records the errors that the operator logs. |
| ETCD-050 to ETCD-052 | envtest and end-to-end | envtest checks the order of calls. End-to-end checks the member list. |
| ETCD-053 | envtest and end-to-end | End-to-end stops a virtual machine and scales down. |
| ETCD-060, ETCD-061, ETCD-063, ETCD-064 | envtest | Counts members and ready members throughout. |
| ETCD-065, ETCD-066 | envtest | Makes members look not ready at the moment a removal would leave no ready member. Since the revision for issue #671, the replacement of the first member is started by a change of `spec.version` on a cluster of one member. |
| ETCD-028 | envtest and end-to-end | envtest: for one and for three replicas, the member model allows at most `spec.replicas` members, and the test counts the VirtualMachineInstances that are created and deleted from the creation until the cluster has settled, checks that there is one `EtcdNodeSet` and that the first member is in the member list, and that all of that stays so for a while. End to end: the virtual machines that `waitUntilSettled` saw are the ones at the end, for one member, for three at once, and for three after an increase. |
| ETCD-029 | envtest | The command runner fails the set-up of the first member, the test deletes its VirtualMachineInstance and lets the next set-up pass: the script that ran in the new machine has `initial-cluster-state: new`, the cluster becomes ready and gets three members, and no fourth `EtcdNode` is created. With and without a data disk. The exception is a case of its own: the command runner lets the fake etcd of the first member start and then fails the set-up, so that it is not recorded, and the test deletes the VirtualMachineInstance before the cluster is ready. The script runs in the new machine with `initial-cluster-state: new`, the member model has one cluster throughout, and the cluster settles with three members. The same sequence after `Provisioned` is recorded runs no script without a data disk (ETCD-178), which the test of ETCD-155 has. |
| ETCD-069 | unit test and envtest | `TestComputeHashIsStable` keeps its pinned values and claims ETCD-069 too. envtest, for each of the three states of the design, stops the manager as the test of ETCD-082 does, rewrites the `EtcdNodeDeployment`, the `EtcdNodeSets`, and the owner of the first `EtcdNode` to what the earlier version left (the template with `asFirstNode`, no field outside it), and starts the manager: in the first state no `EtcdNodeSet` and no VirtualMachineInstance is created or deleted; in the other two the cluster settles with `spec.replicas` members, at most one member was removed, and the member model reports no second cluster. |
| ETCD-155 | envtest and unit test | envtest: an `EtcdNode` with `asFirstNode: true` that is created while a member of the cluster is set up gets a learner addition and a script with `initial-cluster-state: existing`; the VirtualMachineInstance of the first member of a settled cluster of three is deleted, with a data disk (it comes back, and its script expects data) and without (no script runs), and no script with `initial-cluster-state: new` runs in either case. The member model reports a second new cluster in every envtest (see the design). A unit test of the decision covers the cases of the list in the design, with a reader that is ahead of the cache. |
| ETCD-060 to ETCD-062 | end-to-end | Writes a key, changes the version, reads the key. Counts the members that answer a health check as ready throughout. A remaining member that answers that it has no leader is asked again two seconds after that answer, and counts as ready only if it is healthy then and the leader that the members named before has left the member list (the exception of ETCD-061). The `test/e2e/readiness` package decides this, with unit tests. |
| ETCD-070 | envtest and end-to-end | |
| ETCD-071 | envtest and end-to-end | envtest makes the fakes fail. End-to-end stops the virtual machines first. |
| ETCD-072 | envtest | Holds the cluster Service and two Secrets with a finalizer of the test, so that the deletion stops at known steps, and checks at each stop that the status names exactly the objects that are left. While the Service is being deleted, the EndpointSlice is not yet. |
| ETCD-080 | envtest | Makes a create fail by putting an object with the same name and another owner in the way. |
| ETCD-081 | envtest | A command runner that blocks for one cluster. |
| ETCD-082 | envtest | Stops and starts the manager within the test. |
| ETCD-090 | envtest and end-to-end | envtest parses the cloud-config that the virtual machine is given, checks that the private key in it is Ed25519 and matches the public key of the Secret, and compares the keys of three members and of two clusters. End to end runs `ssh-keyscan -t ed25519` against each member from a Pod and compares the answer with the Secret, for one member and for three. |
| ETCD-091 | envtest | Reads the Secret, reconciles again and restarts the manager, reads it again, deletes the member, and waits for the Secret to go. |
| ETCD-092 | envtest and unit test | A real SSH handshake with the host key that the operator gave the fake command runner, against a server with the member's key, another member's key, and a fresh key. The `ssh` package tests the same against its test server. |
| ETCD-093 | envtest | The fake command runner answers with `HostKeyError`: the member does not become ready and `status.readyReplicas` does not count it. Then it answers normally, and the member is set up. A second case deletes the Secret of a member and checks that no command is run and no new Secret appears. |
| ETCD-100 to ETCD-104 | envtest | Creates an object with an expected name before the operator does, for each kind. For the objects of a member, whose name is generated, the `Etcd` object names a login password Secret that does not exist yet, which holds the member before its user data (ETCD-026), and the test creates the object in that time. The Service of a member is created before that point, so its test makes the operator's writes of Services fail until the object is in place. Checks that the object is unchanged, that the next object is not created or no command is run, the condition and the event, that the operator continues once the object is deleted, and that deleting the `Etcd` object leaves the object in place. |
| ETCD-094 | envtest | With the fake command runner answering `HostKeyError`, scales down and deletes the `Etcd` object, and checks that both complete. |
| ETCD-110 | envtest | A `ValidatingAdmissionPolicy` denies writes to `etcds/status`. The test makes a member ready, checks that the status does not change and that the operator keeps running, removes the policy, and checks that the status catches up while the test changes nothing else. If a policy is awkward in the harness, a client interceptor that fails the status write does the same. The same test runs once for each of the three internal kinds, without a claim. |
| ETCD-111 | envtest | With the operator running against the real API server, the fake client between them holds back the write of one writer once it has been computed, the test makes the other writer write a field of its own meanwhile, and then lets the held write through: what the API server answers it with still shows the other writer's fields. Once for the prober writing `Ready` while the reconciler writes `NameConflict`, and once the reverse. Each held writer changes a condition of its own, otherwise a merge patch passes the test too. A second test reads `metadata.managedFields` and checks the names of the two managers, some of the fields of each, and that they own disjoint fields. Two cases without a claim do the same for `EtcdNode`. Written first, the tests fail before the change. |
| ETCD-112, ETCD-113 | envtest | A schema test in `api/v1alpha1` rejects a condition without a reason. The existing cases of ETCD-017, ETCD-018, ETCD-041, ETCD-042, ETCD-049, and ETCD-103 also check the reason, `lastTransitionTime`, and `observedGeneration`. |
| ETCD-114, ETCD-045 | envtest | The existing tests of the phases, and a case where `Ready` goes back to `False` and the field stays `true`. |
| ETCD-115 | unit | With real connections to a server that refuses, one that does not answer, one that answers `/health` with no leader, and ones with a certificate that one side does not accept, the health check gives a cause that names it and is the same at two checks. The tests of the prober of an `EtcdNode` check that the condition carries the cause on every path that makes `Ready` `False`, that a second failure for the same cause changes nothing in the status, and that a failure of the question whether the member is a learner gives the same message whatever the ports in its error. |
| ETCD-023 | envtest and end-to-end | envtest checks the cloud-config: `chpasswd.users` sets the password of the login user in plain text and does not expire it, and without the Secret no password is set anywhere in the cloud-config, which is today's second test. End to end logs in to a member as the login user over SSH from a Pod, reads the entry of the login user in `/etc/shadow` with `sudo`, and checks it against the password with the salt that it contains, for an `Etcd` object with the Secret and one without, where the entry is locked. The test of ETCD-124 also checks that the user data Secret of an earlier member is left as it is, so that its password stays with `fedora`. Logging in on the console is not tested, as before. |
| ETCD-120, ETCD-122 | envtest and end-to-end | envtest parses the cloud-config: `users` has exactly one entry, the login user, without `default`, with the public key of ETCD-012 as its only key, `sudo` without a password, and `/bin/bash`, and there is no top-level `ssh_authorized_keys` or `password`. End to end runs from a Pod with the private key of ETCD-012: as the login user, `sudo -n true` succeeds and `getent passwd kubernetesimal` names `/bin/bash`, and the authorized keys of the user hold one key; as `root` and as the default user of the reference image, `ubuntu`, no command runs, and `getent passwd ubuntu` finds no user. |
| ETCD-121 | envtest and unit test | The fake command runner records the user of every call, for setting up and for the leave script. The `ssh` package tests that its test server sees the user that it is given. |
| ETCD-123 | envtest | Builds a cluster of three members, stops the manager, removes the annotation of the login user from the user data Secrets, so that the members look like earlier members, and starts the manager again. Checks that the UIDs of the virtual machines and of the `EtcdNode` objects stay the same, and that no member is added or removed, for longer than a reconciliation takes. |
| ETCD-124, ETCD-023 | envtest | As ETCD-123, but one member is not set up yet when the manager stops: the fake KubeVirt keeps its virtual machine from running, and the `Etcd` object names a login password Secret. After the restart it is set up with the user `fedora`, and becomes ready. The user data Secret of every earlier member is then compared with a copy taken before the restart: its data is unchanged, so its cloud-config still sets the password of ETCD-023 for the default user `fedora` and creates no login user. Then `spec.replicas` is decreased, and the leave script of an earlier member is run as `fedora`. |
| ETCD-006 to ETCD-009 | envtest | Schema tests in `api/v1alpha1`, with no manager running, which gives ETCD-006: an object without `bootImage`, an update that removes it, a `bootImage` with neither or both sources, a reference by tag alone, one with an upper-case digest, one of 513 characters, and an empty claim name are rejected with the field in the error; a tag with a digest, a registry with a port, and a nested repository are accepted, and so is each change of ETCD-009 on an existing object. An object that sets `imagePersistentVolumeClaimRef` alone is rejected for the missing `spec.bootImage`, and one that sets it next to `spec.bootImage`, sent as unstructured, is accepted and stored without it. The envtest of ETCD-213 checks the rest on an object without a boot image: a label can be set, a change of `spec.replicas` alone is rejected for the missing `spec.bootImage`, and setting `spec.bootImage` is accepted. |
| ETCD-022, ETCD-027 | envtest | The VirtualMachineInstance of a member has the expected boot volume: an ephemeral volume on the claim, or a `containerDisk` volume with exactly the reference, for three members at once. |
| ETCD-027 | end-to-end | Every end-to-end test boots from the containerDisk of the reference image. The test of ETCD-020 claims it. |
| ETCD-060 | envtest | Changing the boot image from a claim to a containerDisk, from one reference to another, and back to a claim replaces every member, as the existing test of ETCD-060 counts them. |
| ETCD-068 | unit test and envtest | `TestComputeHashIsStable` keeps its pinned values and claims ETCD-068, with a case for a containerDisk. The envtest of ETCD-213 continues: after the user sets `spec.bootImage.persistentVolumeClaim` to the claim that the object had, the names of the `EtcdNodeSet` objects, the template, the UIDs of the virtual machines and of the `EtcdNode` objects, and the member list stay as they were before the upgrade, for longer than a reconciliation takes. The upgrade itself is the schema of the release before, installed and replaced, and the stable hash, since the test runs one build. |
| ETCD-213, ETCD-214, ETCD-215 | envtest and unit test | A cluster of three members is built from `spec.bootImage.persistentVolumeClaim`, which gives the members that the release before built from `imagePersistentVolumeClaimRef`, since the template carries only the name of the claim and its hash is pinned: this build reads an object with the old field as one without a boot image, so it cannot build the cluster from it. The manager stops, the schema of the release before is installed, the object is rewritten with `imagePersistentVolumeClaimRef` in place of `spec.bootImage`, the generated CRD is installed again, and the manager starts. The object reads without the field. For longer than a reconciliation takes, the state of the cluster stays as it was. A member is made not ready and stays a member, and the cluster is as it was once the member is ready again. A `Warning` event with the reason `BootImageMissing` names `spec.bootImage`. After `spec.bootImage` is set (ETCD-068), `spec.replicas` is increased to four and a fourth member is added from the same claim. A second case sets a containerDisk on such an object and sees its member replaced, and a third deletes such an object and sees it gone. A unit test of the reconciler checks the interval of the event: recorded at once, not again within 30 minutes, again after them, and that the reconciliation of such an object asks to be run again within 30 minutes. |
| ETCD-130, ETCD-006 | envtest and unit test | Schema tests in `api/v1alpha1`, with no manager running: each of `3.5.0`, `3.5.37`, `3.6.18`, and `3.7.5` is accepted, `3.4.20`, `3.5.38`, and `3.8.0` are rejected on create with `spec.version` in the error, and so is an update to one of them. A test of its own installs the CRD without the enumeration, creates an object with `3.4.20`, installs the generated CRD over it, and then updates `spec.replicas` without a change of `spec.version`, which is accepted, and `spec.version` to `3.4.21`, which is rejected. The unit test of `etcdrelease` compares the enumeration of the generated CRD with the pinned checksums. |
| ETCD-131, ETCD-132, ETCD-133 | envtest | Holds back the address of the fake VirtualMachineInstance and checks that no Secret `member-tls-<member>` exists, then gives it one and reads the Secret: each certificate verifies against `ca.crt` of `ca-<name>` with the extended key usages of the requirement, under the names of ETCD-016 and of ETCD-133 and the address, and each key matches its certificate. The files that the fake command runner received are the same certificates. |
| ETCD-132, ETCD-133, ETCD-134 | end-to-end | From a Pod, `openssl s_client` against port 2379 and port 2380 of each member, with `ca.crt`: the certificate presented on each port is `server.crt` or `peer.crt` of the member's Secret. A connection to port 2380 without a client certificate is refused. One member and three. |
| ETCD-135 | envtest and unit test | Two `Etcd` objects of three members each: the serial numbers of the authorities, the client certificates, the certificates of `peer-<name>`, and the six serving and six peer certificates are pairwise distinct, positive, at most 20 octets long, and none is 2019. A second case builds a cluster whose three Secrets of the cluster carry certificates with the serial number 2019, as v0.1.0 issued them, and checks that the certificates that the operator issues for its members afterwards have serial numbers other than 2019 and than each other. `pki` tests the same for many certificates issued in a row. |
| ETCD-102, ETCD-100, ETCD-101, ETCD-103, ETCD-104 | envtest | The existing test of the objects of a member gets a case for `member-tls-<member>`: the test creates the Secret while the fake VirtualMachineInstance has no address yet, and checks that it is left as it is, that no command is run, the condition and the event, that the member is set up once the Secret is deleted, and that removing the member leaves it in place. |
| ETCD-136 | envtest | Reads the Secret of a member that is set up, reconciles again, restarts the manager, changes the address of the fake VirtualMachineInstance, and reads it again: unchanged. A second case changes the address before the member is set up, and the setup gets a peer certificate with the new address. A third removes the member and waits for the Secret to go. |
| ETCD-137 | envtest and end-to-end | envtest searches the Secret `userdata-<member>` and the standard input that the fake command runner received for the private key of the authority and of the client certificate, in PEM and in base64. End to end logs in to each member as the login user, and searches `/etc`, `/opt`, `/root`, `/home`, `/tmp`, `/usr/local`, `/var/lib`, and `/run` with `sudo grep -rF` for a line from the middle of each of the two private keys, and the Secrets `userdata-<member>` likewise. This is the end-to-end test that #501 asks for. |
| ETCD-140, ETCD-141 | envtest and end-to-end | envtest runs the script that the fake command runner received through the unit test harness of the script, and checks the files and their modes, the unit, and the configuration, with the advertised URLs and the name. End to end checks, over SSH from a Pod, the paths, the owners and modes of the keys and of `/var/lib/etcd`, `systemctl is-enabled etcd`, `systemctl show -p Restart etcd`, and that etcd runs from `/usr/local/bin/etcd` with `--config-file=/etc/etcd/etcd.yaml`. |
| ETCD-142, ETCD-143, ETCD-144 | unit test and end-to-end | A Go test runs `setup-member.sh` with `bash` under a temporary root, with `curl`, `systemctl`, and `restorecon` replaced by stubs that record their calls, and a small archive whose checksum the test pins: without a binary, the archive is fetched, checked, and installed; with an archive of another checksum, nothing is installed and the script fails; with a binary that reports the version, `curl` is not called; with one that reports another version, the archive is fetched. `curl` is called with no other URL. End to end, every member of the existing tests is set up from the download on the reference image (ETCD-021), and `command -v etcdadm` fails in it. |
| ETCD-145 | envtest and unit test | A client interceptor fails the write of `Provisioned` once, so the member is set up twice: the fake etcd client records one addition, and the member list has one entry for it. The unit test of the script runs it twice against a running unit and records no restart. |
| ETCD-146 | envtest | The commands that the fake command runner records contain no PEM block, and the private keys arrive only in the standard input. |
| ETCD-147 | unit test | The rate limiter of the controller of `EtcdNode` objects is asked for the delay after each of 100 failures in a row of one member: none is more than five minutes, and the last ones are five minutes, so that the limiter does not stop trying either. The delays that the reconciler gives the failures of a setup that it waits for itself (an unreachable machine, a refusal of etcd, a data disk without data) are at most five minutes. Without the limiter of its own, the controller would use the default one, which the test also asks, and which gives 1000 seconds. |
| ETCD-150, ETCD-151 | envtest and end-to-end | The fake etcd client records each call: no change of the membership for the first member; for the others a learner addition with the peer URL before the setup, the configuration with the returned members, and a promotion after it. A learner is not ready, and the next member is not added and no old member is removed until the promotion (ETCD-025, ETCD-061). End to end, the member lists of the existing tests of three members have no learner when the cluster is ready. |
| ETCD-152 | envtest | The fake etcd client refuses the addition, the promotion, and the removal with `ErrUnhealthy`, and the promotion with `ErrMemberLearnerNotReady`, a few times each, and records the time of each call: no two attempts are more than ten seconds apart, the operator logs no error, and the change completes. |
| ETCD-153 | envtest | The fake command runner fails the setup of the second member for good after its addition, and the test decreases `spec.replicas`: the entry without a name, found by its peer URL, is removed before the virtual machine is deleted. |
| ETCD-154, ETCD-163 | envtest | The fake command runner records no call while the `Etcd` object is deleted, and no call but the stop script while a member is removed, for members of both kinds. Since the revision for issue #838; until then it recorded none in both cases. |
| ETCD-241 | envtest | With the fake etcd client, which records every call and whose leader the test sets. A cluster of three is replaced and the old leader is removed last: `MoveLeader` is recorded once, for the member of the oldest ready `EtcdNode` object of the new set, before the stop script and before the removal. Cases: no member of the present specification exists, because the specification changed again while the first replacement was in progress, and another started member is asked; the cluster has one member that has not become ready (ETCD-064), and nothing is asked; the member does not answer, and nothing is asked; the fake refuses the move, the member stays in the member list, and the move is asked again within ten seconds. |
| ETCD-242 | unit, envtest | A table for `pickEtcdNodeToDelete`, and a decrease from three to one in which the objects that are deleted are the newest, one at a time. |
| ETCD-243 | envtest, end-to-end | The fake etcd client counts the moves over a whole change: one for a replacement of three whose leader is an old member, none for a decrease from five to three whose leader is the oldest member, and one for the same decrease whose leader is the newest, to the oldest. In a replacement in which the test makes the new member not ready while the old leader is removed, no move is counted until it is ready again, and one over the whole change. In a replacement whose specification changes again once the first new member is ready, with the leader on the member of the oldest set that is removed next, two moves are counted for the second change, the first to a started member and the second to a member of the latest specification. End to end, `TestEtcdMinorUpgrade` records the leader every second and fails when it changes more than once in a change; its change back of ETCD-208 is a change in which the members of the earlier version are of the present specification, so one move is the limit there as well. |
| ETCD-250 | envtest | In a replacement of three, the test makes the only new member not ready once the object of the old leader is being deleted. For two minutes the fake etcd client records no move and no removal, the fake command runner nothing, the virtual machine of the leader exists, no `EtcdNode` object is created or deleted, the EndpointSlice lists the leader as not ready, and `status.readyReplicas` counts the new member out. Then, in three cases: the member is made ready, and the move, the stop, and the removal follow; the specification is changed again, and the leadership moves to another started member and the leader is removed; the `Etcd` object is deleted, and everything goes without a move. |
| ETCD-244 | envtest | The order of the records of the fake command runner and the fake etcd client for a follower of a cluster of three: the stop script for the virtual machine of the member, then the removal, less than ten seconds apart, then the deletion of the virtual machine. While the test keeps the address ready in the EndpointSlice, nothing is recorded, and after 30 seconds the stop is. For a leader, the move comes first. |
| ETCD-245 | envtest | A table: the entry has no name; the member does not answer; two voting members; one; three of which another does not answer. In each the fake command runner records nothing, and the member is removed and its virtual machine deleted. |
| ETCD-246 | envtest | The fake command runner fails, and in a second case does not return: the script is recorded more than once, no record is later than 90 seconds after the deletion timestamp, and the member is out of the member list no later than 120 seconds after it. In a third case the removal begins later than 90 seconds after the deletion timestamp, because the test holds the move of the leadership back: the script is still recorded once. |
| ETCD-247 | unit, end-to-end | The unit test compares the script with a golden file. End to end, the test stops the operator, runs the script that the package exports in one member of a cluster of three as the operator would, sees the member stop answering, and sees it answer again between two and three and a half minutes later, with the cluster ready throughout; then it starts the operator again. That a member that was removed in between joins nothing is shown once by hand, in the run of the list above, and reported in the pull request. |
| ETCD-248 | envtest | The manager is stopped and started after the move, after the stop, and after the removal, in three cases. In each the member ends up out of the member list and its virtual machine deleted, the fake etcd client has recorded one move and one removal, and the fake command runner nothing after the removal. |
| ETCD-249 | envtest | As the tests of the other upgrades: the manager is stopped, and `EtcdNode` objects that are being deleted are arranged as an earlier version leaves them, one finalized and one not, among them an etcdadm member. After the start, the first has its virtual machine deleted with no command recorded, the second is moved away from, stopped, and removed, and the names and UIDs of all other virtual machines are the same. |
| ETCD-160, ETCD-161, ETCD-162 | envtest, and by hand | As ETCD-123: builds a cluster of three members, stops the manager, turns the members into etcdadm members by giving their user data the cloud-config of v0.1.0 and deleting their Secrets `member-tls-<member>`, and starts the manager again. The UIDs stay the same, no member is added or removed, and no command is run. A second case keeps one member from being set up before the stop: it is set up without etcdadm and becomes ready. A third increases `spec.replicas` and changes `spec.version`: the new members are set up as ETCD-140 says. The pull request of the second step also upgrades a cluster of three members from the released v0.1.0 once by hand on the local dev machine, adds a member, replaces all members by a change of `spec.version` while reading a key, and records the result in its description, since that is where etcdadm members and new members meet for real. |
| ETCD-125 | envtest | Continues the test of ETCD-123: `spec.replicas` is increased, and the new member has a cloud-config as in ETCD-120 and ETCD-122 and is set up as the login user. A second case changes `spec.version`, and every new member is set up as the login user. |
| ETCD-170, ETCD-171, ETCD-006 | envtest | Schema tests in `api/v1alpha1`, with no manager running: a `dataDisk` without `size`, with `size` `abc`, `0`, `1023Mi`, and `1073741823`, and with `storageClassName` empty or of 254 characters, is rejected with the field in the error; `1Gi`, `1073741824`, `4Gi`, and a `storageClassName` of 253 characters are accepted. On an existing object, setting, removing, and changing the field are accepted. |
| ETCD-172 | envtest and end-to-end | envtest reads the claim of each of three members: name, owner, access mode, volume mode, request, and `storageClassName` as given, or absent when none is given. A client interceptor records the order of creations: the claim of a member is created before its VirtualMachineInstance, which has the claim as a volume and a disk with the serial `etcd-data`. Without `spec.dataDisk`, no claim exists and the instance has two disks. End to end, the claims are bound. |
| ETCD-173 | unit test and end-to-end | The unit test of `setup-member.sh` runs it with `blkid`, `mkfs.ext4`, `mountpoint`, and `systemctl` replaced by stubs: a disk without a file system gets one, a disk with ext4 gets none, a disk with another file system fails without `mkfs.ext4`, and the mount unit and `RequiresMountsFor` are written. End to end, over SSH from a Pod: `findmnt -n -o FSTYPE,SOURCE /var/lib/etcd` names ext4 on the disk whose serial is `etcd-data`, the mount unit is enabled, the mode of `/var/lib/etcd` is `0700`; after `sudo reboot` of one member's guest, the member is ready again and the mount is there. |
| ETCD-174 | envtest and end-to-end | envtest deletes the fake VirtualMachineInstance of a member that is set up: a new one is created with the same claim, the fake command runner records a second setup that expects data, the fake etcd client records no addition and no removal, and the member becomes ready under the same name. A second case sets the phase `Failed`, and a third `Succeeded`: the instance is deleted within one minute and created again in the same way. End to end, for one member and for three: a key is written, the VirtualMachineInstance of a member is deleted, and while it comes back the test polls the member list, which keeps the same identifiers and never has another number of entries; once the member is ready, `etcdctl get --consistency=s` against that member's address alone returns the key. |
| ETCD-175 | envtest and end-to-end | envtest brings a member back with another address: the Secret `member-tls-<member>` has new certificates for that address, the setup got exactly those files, the fake etcd client records `MemberUpdate` with the new peer URL, and the member is not ready while the fake member list shows the old URL. In a cluster of three the update comes before the setup, through the cluster Service; in a cluster of one it comes after it, to the member's address with the server name of ETCD-018. A case with the same address leaves the Secret unchanged, compared by its resource version, and no `MemberUpdate` is sent. End to end, after the comeback of ETCD-174: the peer URL in the member list and the IP address in `peer.crt` of the Secret are the new address of the VirtualMachineInstance. When kind happened to give the same address, the test says so in its log and checks that the Secret is unchanged instead. |
| ETCD-176 | envtest | The fake command runner fails the setup of the second member after its addition. The test deletes the fake VirtualMachineInstance, gives the new one another address, and lets the setup through: the fake member list has one entry for the member, with the new peer URL, and the member becomes ready. Once with a data disk and once without. |
| ETCD-177 | envtest and unit test | The fake command runner answers the setup of a comeback with the exit code 3: the member is not ready, `MembersHealthy` is `False` with `MemberNotAnswering` and its name, no member is added or removed, and the operator logs no error. A second case deletes the claim and the fake VirtualMachineInstance of a member that has started: for a minute, no claim and no instance are created. The unit test of the script: when data is expected, a disk without a file system, and one with ext4 but without `member`, make it exit with 3, without `mkfs.ext4` and without starting `etcd.service`. |
| ETCD-178 | envtest | Without `spec.dataDisk`, the test deletes the fake VirtualMachineInstance of a member that has started: an instance is created again, the fake command runner records no command for it, the member is not ready, and `MembersHealthy` names it. A second case sets the phase `Failed`: the instance is not deleted. |
| ETCD-179 | envtest and end-to-end | envtest decreases `spec.replicas`: the claim of the removed member is deleted, and a client interceptor shows that its VirtualMachineInstance was gone before. End to end, scaling three members down to one leaves one claim. |
| ETCD-180 | envtest and end-to-end | envtest holds a claim with a finalizer of the test and deletes the `Etcd` object: it stays until the finalizer is removed, and every claim is gone afterwards. A second case does the same with fake virtual machines that do not answer. End to end, the deletion of each test leaves no claim in the namespace. |
| ETCD-181 | unit test and envtest | `TestComputeHashIsStable` keeps its pinned values and claims ETCD-181 too, with a new case for a data disk. An envtest test builds a cluster, removes `provisionedVirtualMachineInstanceUID` from the status of its `EtcdNode` objects, as a version before this one leaves it, and restarts the manager: the names of the `EtcdNodeSet` objects and the UIDs of the instances are unchanged, and no command is run. |
| ETCD-060 | envtest | The existing test of ETCD-060 gets cases that set `spec.dataDisk`, change its size, and remove it: each replaces every member. |
| ETCD-102, ETCD-100, ETCD-101, ETCD-103, ETCD-104 | envtest | The existing test of the objects of a member gets a case for `data-<member>`, created by the test before the operator: no virtual machine is created for the member, the condition and the event name the claim, the operator continues once it is deleted, and removing the member leaves it in place. |
| ETCD-136 | envtest | The existing test keeps its cases, which change the address without a comeback. ETCD-175 covers the exception. |
| ETCD-190 | unit test and envtest | `pki` tests `WithBackdate` and `WithValidity` together. envtest records the time before and after each Secret is written and parses the client certificate and the certificates of three members: each starts five minutes before a moment in that interval and ends the validity after it, once with the default of 365 days and once with a validity given to the reconcilers. The authority and `peer-<name>` still end ten years after they start. |
| ETCD-191 | unit test | Runs `newFlagSet` and the check after parsing: no flag gives 8760h; `10m` and `720h` are accepted; `abc`, `9m59s`, and `-1h` make `run` return a status other than zero with `etcd-certificate-validity` in its error output. |
| ETCD-192 | envtest | With a validity of one minute: within one minute after the client certificate becomes due, the Secret `api-client-<name>` holds another certificate and another key, of the same name and type, the references of the status are unchanged, and the `tls.Config` that the fake etcd client receives after that carries the new certificate. A second case restarts the manager with a validity of one hour over a certificate of 365 days: it is replaced at once (decision 60). A third case holds the Secret with a finalizer of the test and deletes the `Etcd` object: nothing is replaced (ETCD-198). |
| ETCD-193, ETCD-197, ETCD-198 | envtest | With a validity of one minute and three members: within one minute after their certificates become due, each Secret `member-tls-<member>` holds new certificates for the address of the member, and the fake command runner receives `rotate-certificates.sh` for that member, as its user, with those files in the standard input; the script, run under a temporary root by the harness of `test/setupscript`, writes exactly the four files with their modes. The fake command runner fails the first installation of one member: the Secret keeps the new certificates, and the script is run again. An etcdadm member, made as in the test of ETCD-160, presents through the fake `ServingCertificate` a certificate that is due: the Secret is created, and the script runs as `fedora` for an earlier member. A member whose Secret is due before it is set up gets new certificates in its setup (ETCD-197). No script is recorded for a member that is not set up, that is removed, whose virtual machine was created again without a data disk, or of an `Etcd` object that is being deleted (ETCD-198). |
| ETCD-193, ETCD-194, ETCD-195, ETCD-196 | end-to-end | The test of #505, with three members and `--etcd-certificate-validity=10m`: a Pod runs `etcdctl` once a second through the cluster Service with the client certificate it read at the start, writing a key and reading it back with a wait of at most five seconds, and the test fails on a failed request (ETCD-195) unless `test/e2e/election` excuses it as decision 76 says: in the time in which it waited, by the clock of the client, the journal of `etcd.service` of some member, read whole over SSH for the time of the test, shows a `slow fdatasync` or the time from a lost leader to the next elected one, within two seconds; neither the request nor the message or the error of a line of any journal names a certificate, TLS, x509, a handshake, a rejected connection, or a refused connection; it was not sent from the client's wait before the operator logged that it issued the certificates of a member again to three seconds after it logged that it installed them; and a request sent after it succeeded. An excused failure is logged with the lines of the journal that excuse it. `test/e2e/election` runs with `make test`, without a cluster: it accepts the failed requests of the runs of 2026-12-28 and 2026-12-29 with the lines that they logged (the journal of 2026-12-28 written from its timeline, because that run did not read the journal), and fails each of the cases above. Over SSH from a Pod, `systemctl show etcd.service -p MainPID -p NRestarts` of each member is read before and after; the member list with its identifiers and the UIDs of the virtual machines are compared; and `status.readyReplicas` is sampled every few seconds and never drops (ETCD-194). After the replacement, `openssl s_client` against port 2379 and port 2380 of each member shows the certificates of its Secret (ETCD-193). Once the replaced certificates have expired, the same check verifies against the authority at the current time and `MembersHealthy` is `True`; then etcd is restarted in one member, which is ready again within two minutes under the same identifier, which needs the peers to present their new peer certificates (ETCD-196, ETCD-193). Data written before is read after (ETCD-195). |
| ETCD-251, ETCD-252, ETCD-253 | unit test | In `controllers/etcdnode`, against the prober with a fake etcd client that answers each health check as the test says, a client of the API with the objects of one member, and a second try after a few milliseconds. For ETCD-251: a ready member whose `/health` fails once, and one whose status request fails once, each with a refusal, no answer in time, and an answer that it has no leader: the fake records two health checks, each with both requests, the second with the client certificate that the test put into the Secret after the first, and not earlier than the wait; the condition stays `True` with the same `lastTransitionTime`, and the probe returns no error. For ETCD-252: two failures in a row make the condition `False` with the message of the second one, the fake records exactly two health checks, and the next probe is due after five seconds. For ETCD-253: a member that is not ready and fails, a member that is a learner, a member that was never set up, a member whose virtual machine is gone or is a new one, and a ready member whose Secret is missing each record one health check or none, and are not ready after it; a member that is not ready and answers is ready after one. A cancelled context during the wait writes no status. |
| ETCD-251, ETCD-252 | envtest | With the fake etcd client of the harness, which gets a way to fail the next health checks of one address a given number of times, a cluster of three ready members, and the operator stopped and started again so that every member is asked once: with one failure for one member, `status.readyReplicas` and `status.phase` of the `Etcd` object, the ready endpoints of the EndpointSlice, the names and UIDs of the `EtcdNode` objects, and `lastTransitionTime` of the condition of the member are the same before and after, checked for as long as the test of ETCD-048 takes to see a change, and the fake records no addition and no removal of a member; with two failures, the member is not ready, `status.readyReplicas` is two and its address is not among the ready endpoints within the time of ETCD-048, and it is ready again after the next health check. |
| ETCD-194 | end-to-end | The test of the row above (#505) is the evidence that the second health check closes issue #627, and it is not changed: with its validity of ten minutes, the third health check of a member falls within seconds of the replacement of its certificates, and in two of six members that were looked at inside the installation itself. When it logs the lines of the operator for the phase, the line of the first failed health check is among them, so a run in which the second try was needed shows it. |
| ETCD-194 | envtest | During the replacements of the case of ETCD-193, the fake etcd client records no addition, removal, or promotion, the fake command runner records no setup, and the UIDs of the virtual machines and of the `EtcdNode` objects stay the same. |
| ETCD-146 | envtest | The existing test also checks the commands of the replacement: no PEM block on a command line, and the keys only in the standard input. |
| ETCD-014, ETCD-136 | envtest | The existing tests keep their cases with the default validity, under which nothing becomes due during a test. The cases of ETCD-192 and ETCD-193 cover the exceptions. |
| ETCD-160 | envtest | The existing test runs with etcdadm members whose presented certificates are not due, and still records no command; the case of ETCD-193 covers the exception. |
| ETCD-216, ETCD-113, ETCD-112 | envtest | A new cluster of three members with the default validity: within one minute after the Secret `api-client-<name>` exists the condition `CertificatesUpToDate` is `True` with `UpToDate`, with the fields of ETCD-112, and it stays `True` while the members are set up. An object that is being deleted while a certificate is overdue gets no event. |
| ETCD-217, ETCD-218, ETCD-219, ETCD-222 | envtest | With a short validity, as in the tests of ETCD-192 and ETCD-193, so that a certificate that is not replaced becomes overdue within the test: (a) the fake command runner fails every installation for one member: within one minute after its certificates become overdue the condition is `False` with `MemberCertificatesOverdue`, the message names that member and the end and no other member, one event `CertificatesOverdue` is recorded, the Secret `member-tls-<member>` holds new certificates meanwhile, `Ready` and `MembersHealthy` stay `True`, the phase stays `Running`, and the fake etcd client records no change of the member list; a second member then fails too, and a second event names both; (b) the update of the Secret `api-client-<name>` is rejected by an interceptor of the client: `ClientCertificateOverdue`, and the message names the Secret; (c) a Secret with an expected name that is not owned stops the reconciler (ETCD-102) while a certificate becomes overdue: the condition is `False` all the same; (d) the manager is stopped before a certificate becomes overdue and started after: the condition is `False` within one minute, and no second event is recorded when the manager is restarted again. Two probes in a row leave the message and `lastTransitionTime` unchanged. |
| ETCD-217, ETCD-218 | unit test | `pki` tests `GracePeriod`, `OverdueAt`, and `IsOverdue` in a table: validities of ten minutes, twelve hours, and 365 days, at the moments just before and after due, overdue, and expiry, and a certificate whose end is further away than the validity. `controllers/etcd` tests the message and `overdueNames` in a table, with member names that contain each other. |
| ETCD-220, ETCD-221 | envtest | Continues case (a): the fake command runner succeeds again, and within five minutes the condition is `True`, no event is recorded for it, and `status.certificatesExpirationTime` is the earliest end among the client certificate and the three members, read from the Secrets. Before that, while the Secret already holds the new certificates, the test asserts that the condition is still `False` and the field still the old end. A second case removes the failing member by lowering `spec.replicas` instead: the condition becomes `True`. A third case reads the field of a new cluster before a member is set up (the end of the client certificate) and after each member is set up, and checks that it does not change over two probes. |
| ETCD-223 | envtest | Creates a cluster of three members, stops the manager, removes `installedCertificateNotAfter` from the members and the condition and the field from the `Etcd` object, as an earlier version leaves them, and starts the manager: within five minutes the condition and the field are there, the fake command runner has recorded no command except the replacement of ETCD-192 on the member below, and the Secrets, the UIDs of the members, and the generation are the same. One member has a Secret with another serial than the recorded one, as when an installation was failing when the earlier version stopped; the fake etcd client presents the recorded certificate for it, its installations keep failing, and its end is the one that counts. Unlike the test of ETCD-211 it serves no schema without the fields, because the API server prunes the fields of an earlier schema from what it stores, which is what removing them leaves as well. |
| ETCD-111 | envtest | The existing test of the two writers gets the new condition and the field on the side of the prober. |
| CP-250, CP-251 | envtest | With a short validity, as in the test of CP-024: the `Etcd` object is deleted, so that CP-024 cannot replace the certificate; within one minute after it becomes overdue the condition `EtcdClientCertificateUpToDate` is `False` with `CertificateOverdue`, the message names the Secret and the end, one event is recorded and no second one over further passes, `Available` is unchanged, and the Deployment of the API server keeps its generation. The `Etcd` object comes back: within one minute the condition is `True` and the field is the end of the new certificate. A new control plane has the condition `True` and the field within one minute after its Secret exists. |
| ETCD-217, ETCD-220, ETCD-221 | end-to-end | `TestControlPlaneCertificateRotation`, which runs with `--etcd-certificate-validity=10m`, gets one step before its replacement: it blocks the SSH port of one member with a NetworkPolicy on its launcher Pod until the condition is `False` and names that member, which is before the certificate expires, removes the policy, and waits for `True` and for a later `status.certificatesExpirationTime`. If the network plugin of the test environment does not enforce policies on the Pod of a virtual machine, the step is left to envtest and the pull request says so. |
| ETCD-224, ETCD-225, ETCD-006 | envtest | Schema tests with no manager running: every rejection with its field, the defaults inside the object, an empty object, an object without the field that is read back without it, a memory that is not a whole number of bytes, `2Gi` written as `2048Mi`, and an update that sets, changes, lowers, and removes the size. |
| ETCD-226 | envtest, end-to-end | Envtest: the `spec` of the VirtualMachineInstance of a member for the default size, for more memory, and for more virtual CPUs, field by field, with the fields that must be absent. End to end: `TestEtcdOneMember` creates its cluster of one member with two virtual CPUs and `3Gi`, and reads `nproc` and `MemTotal` of `/proc/meminfo` in the guest, the second within a tenth below `3Gi`, since the kernel keeps some for itself. |
| ETCD-227 | envtest | A cluster without the field, then the default size written out, then `2048Mi`, then the field removed: the names and UIDs of the `EtcdNodeSet`, the `EtcdNode` objects, and the VirtualMachineInstances stay, and the script that the fake command runner received for a member of each form is the same but for names and addresses. A unit test of `computeHash` and of the helper that compares sizes. |
| ETCD-228 | envtest, end-to-end | Envtest: a change of the memory, of the virtual CPUs, and of both replaces every member in the order of ETCD-061, with the new size on every new VirtualMachineInstance and no update of an old one. End to end: the steps of `test/e2e/etcd_changes_test.go`, which change a cluster of the end-to-end tests today, also change the size from the default to `3Gi`, and reads a key that was written before (ETCD-062) and the memory of the new guest. |
| ETCD-229 | envtest | The test plays KubeVirt and gives the VirtualMachineInstance of the new member `PodScheduled` `False` with `Unschedulable`: for a change of the size, for a change of the version, and for an increase of `spec.replicas`. No `EtcdNode` object is deleted, the fake etcd got no request to add a member, `Ready` stays `True`, and the VirtualMachineInstance keeps its UID over several rounds. Then the test lets it run, and the change completes; and in a second case it changes the size back, and the VirtualMachineInstance is deleted while every old member stays. |
| ETCD-230, ETCD-115 | envtest, unit | The message of `Ready` of the `EtcdNode` object, the event with its reason and what it names within one minute, and no event for a VirtualMachineInstance that is merely not running yet. A unit test with a clock for the 30 minutes. |
| ETCD-231 | unit, envtest | A unit test of the quota for `2Gi`, `4Gi`, `4Gi` and one byte, `8Gi`, `16Gi`, and `64Gi`. Envtest: the configuration in the script that the fake command runner received has no `quota-backend-bytes` for a member of up to `4Gi`, and the number for a larger one. Not end to end: a member above `4Gi` does not fit beside the rest in the virtual machine of the end-to-end tests. The pull request sets up one member of `5Gi` by hand on the local dev machine, reads `dbSizeQuota` from `etcdctl endpoint status`, and records it in its description. |
| ETCD-232 | envtest | As the test of ETCD-200: it serves the schema without the field, creates clusters, stops the operator, puts the schema of the tree back, and starts it: no new `EtcdNodeSet`, the same VirtualMachineInstances, and no command to a member that is set up. The test with the stored objects of the previous release (issue #729) covers the same for a real release once it exists. Then `spec.replicas` is increased, and the new member has the default size and a configuration without a quota. |
| ETCD-233, ETCD-234, ETCD-113, ETCD-111 | unit, envtest, end-to-end | Unit: the pure function for every row, the nine tenths in both directions, members of two sizes, the cap of the warning size, no counted member, and the alarm. Envtest: the test sets the sizes and the alarms that the fake etcd answers for each member, and finds each reason within five minutes, the condition unchanged while no member answers, absent on a new cluster before a member answers, and `True` again after a change to a larger size has replaced the last member. For ETCD-111, the test of the two writers gets the condition. End to end: `TestEtcdOneMember` finds the condition `True` with `WithinLimit` on its cluster, which shows that the sizes of a real etcd are read. A database at its warning size is not filled end to end: 430 MB of writes take minutes on the machines of the tests, and the envtest shows the rule. |
| ETCD-235, ETCD-236 | unit, envtest | The message for one member and for several, in byte order, with the warning size and without a current size, the same from one check to the next while the sizes move above the line. One event when the condition becomes `False`, one more when a second member comes to be named or the reason changes, none on a restart of the manager, none when it becomes `True`. |
| ETCD-237 | envtest | While the condition is `False`: `Ready`, `MembersHealthy`, the phase, and the ready replicas are as before, no `EtcdNode` object changes, `spec.virtualMachine` is as the test wrote it, and the fake etcd got no request to defragment, to compact, or to disarm an alarm, which its interface does not even have. |
| ETCD-238 | envtest | The condition removed from the status with another field manager, as an object of the previous release has it, and the manager restarted: the condition is back within five minutes, `False` with one event for a cluster whose fake reports a size above the line, and no generation and no VirtualMachineInstance changes. |

The end-to-end tests run as [ADR 0003](../../adr/0003-end-to-end-tests-on-hosted-runners.md) decides. ETCD-023's
login on the console and the preconditions under "Background" are not verified automatically. The requirements on
an image are verified by the end-to-end tests for the reference image only; ETCD-120 to ETCD-122 check the parts
that the operator relies on.

The tests that exist and claim requirements that this revision leaves as they are, but that read the scripts of
etcdadm, change with the implementation and keep their claims: the envtest harness finds the setup by the command
`sudo bash -s` instead of the paths of the scripts, and the tests of ETCD-090 to ETCD-094 and ETCD-121 to ETCD-125
see the setup script instead of the start and join scripts, and no leave script. The leave script of ETCD-124 goes,
and the test of ETCD-124 checks the setup as `fedora` only.

An upgrade from v0.1.0 is not an end-to-end test, since it would need a second boot image whose default user is
`fedora` in every run. The tests of ETCD-123 to ETCD-125 make earlier members by removing the annotation, which is
the only thing that tells the operator apart. The pull request that implements them also upgrades a cluster from the
released v0.1.0 once by hand on the local dev machine, on Fedora 45, and records the result in its description.

## Order of work

Each step is one pull request, leaves all tests passing, and comes with a change file where users can notice it.

1. **Seams.** Introduce the two interfaces and the envtest harness with the fake KubeVirt. No behavior changes.
   Label: `skip-changelog`.
2. **Tests for what should already hold.** ETCD-010 to ETCD-014, ETCD-022 to ETCD-024, ETCD-030, ETCD-033,
   ETCD-040, ETCD-043 to ETCD-046. Where one fails, the specification's table of differences was incomplete: report
   it, and fix it in its own step.
3. **Validation and defaults in the schema, and removal of the webhook.** ETCD-001 to ETCD-006.
4. **Not crashing.** ETCD-080, and the timeouts of ETCD-081.
5. **The cluster Service and namespaces.** ETCD-031, ETCD-032, ETCD-034. From here on an `Etcd` object can become
   ready, and end-to-end tests are possible.
6. **End-to-end tests for one member.** ETCD-015, ETCD-021, ETCD-031, with the suite of issue #292.
7. **Reconciling when members change, and waits that retry.** ETCD-026, ETCD-047, ETCD-048.
8. **One member at a time.** ETCD-025, ETCD-050, ETCD-051, ETCD-061, ETCD-063, ETCD-064, and end-to-end tests for
   three members, ETCD-020.
9. **Removing a member through the cluster.** ETCD-052, ETCD-053.
10. **Deleting a cluster.** ETCD-070, ETCD-071.
11. **Replacement end to end.** ETCD-060, ETCD-062, ETCD-082.
12. Set `status: implemented`.

Steps 3 and 4 do not depend on each other, and neither do 9 and 10.

The decisions of issue #384 (decision 16) are implemented in four more pull requests, after this specification. The
specification stays `approved` until the last of them sets it to `implemented`:

1. **A failed status write fails the reconciliation.** The four reconcilers, and the tests of ETCD-110. No API change,
   and no dependency on the rest. A change file of the kind `Fixed`.
2. **`metav1.Condition` for `EtcdNode`.** The internal kind first, because it has all the difficult parts:
   `Provisioned`, `MemberFinalized`, `initialization.becameReady`, the prober without `lastProbeTime`, and the
   optional `phase`. The writes are still merge patches. An entry in `docs/api-breaking-changes.md`.
3. **`metav1.Condition` for `Etcd`.** The same for the kind that users read, with the reasons, ETCD-112 to ETCD-114,
   the revised ETCD-045, the end-to-end tests, an entry in `docs/api-breaking-changes.md`, and a change file that tells
   users what changed in the status.
4. **Server-side apply for the two writers of `Etcd` and `EtcdNode`.** The generated apply configurations, the four
   field managers, the cache option, and the tests of ETCD-111, committed first. No schema change, because the list
   markers arrive in steps 2 and 3. A change file of the kind `Fixed`. Sets the specification to `implemented`.

Steps 2 and 3 put the list markers in place but do not close the race yet: a merge patch replaces a list as a whole
whatever its markers say. Until step 4 merges, the prober can overwrite `NameConflict` with an older list. The
reconciler writes it again on its next pass, so it comes back, but it can flicker.

The decision of issue #436 (decision 17) is implemented in one more pull request: the test of ETCD-035, committed
first, the watch of VirtualMachineInstances in the `Etcd` reconciler, and a change file of the kind `Fixed`. It sets
the specification to `implemented` again.

The decisions of issue #473 (decisions 18 and 19) are implemented in two more pull requests, after this
specification. The specification stays `approved` until the second of them sets it to `implemented`:

1. **The login user.** The tests of ETCD-023 (envtest), ETCD-120 to ETCD-125, and of the `ssh` package, committed
   first. Then the cloud-config, the annotation, the user as a parameter of the command runner and of the `ssh`
   package, and the manual upgrade from v0.1.0. The end-to-end tests still boot Fedora 45, where the operator no longer
   uses the user `fedora`, which shows that nothing else depends on it. No API or permission change. A change file
   of the kind `Changed` that says which user the operator logs in as, that the default user of the image is no
   longer created, that the console password belongs to `kubernetesimal`, and that existing members keep `fedora`
   until a change of the version, the image, or the password Secret replaces them.
2. **The reference image.** The move of the end-to-end tests and the sample to Ubuntu 26.04 by digest, the rename of
   the boot image, the `README.md`, and the end-to-end tests of ETCD-023, ETCD-120, and ETCD-122. A change file of
   the kind `Changed` that names the reference image in the sample. Sets the specification to `implemented`.

Step 2 depends on step 1, because the operator cannot log in to an Ubuntu image before it creates its own user.

Also in M2, the owner decided on issue #475 that `Etcd` gets the same type of boot source as the node pools,
`spec.bootImage`, and that `spec.imagePersistentVolumeClaimRef` stays until `v1beta1` (decision 20). Issue #506 does
it in two pull requests, after the reference image:

1. **This revision.** ETCD-007 to ETCD-009, ETCD-027, ETCD-067, and ETCD-068, and the revised ETCD-004, ETCD-006,
   ETCD-022, and ETCD-060. Only documents. Label: `skip-changelog`. It sets the specification to `approved`.
2. **The implementation.** The tests of the rows above, committed first. Then the `BootImage` type, the fields of
   `Etcd` and of the internal kinds, the hash, the containerDisk volume in `k8s/vmi`, and the end-to-end tests and
   the sample on the containerDisk, without the import (decision 23). The pull request lists the API changes and the
   change of `.github/workflows/main.yaml`. A change file of the kind `Added` that names `spec.bootImage` and says
   that `spec.imagePersistentVolumeClaimRef` keeps working until `v1beta1`. Sets the specification to
   `implemented`.

The requirements on an image above are written for any boot source, and do not change with it.

Issue #499 revised this specification for members without etcdadm and without the private key of the authority
(decisions 24 to 41). Three more issues do it, after this revision:

1. **#500, the certificates of a member in `pki`.** The function that issues the serving and the peer certificate,
   with its unit tests, written first. Nothing calls it yet, so it claims no requirement and changes nothing for users.
   Label: `skip-changelog`.
2. **#501, first pull request: starting and joining.** The tests first: ETCD-130 to ETCD-137, ETCD-140 to ETCD-146,
   ETCD-150 to ETCD-152, and the revised ETCD-006 and ETCD-102, and the end-to-end tests of ETCD-132 to ETCD-134,
   ETCD-137, and ETCD-140 to ETCD-144. Then `etcdrelease` and `hack/etcd-checksums.sh`, the enumeration of
   `spec.version`, the random serial numbers, the Secret of the member, the cloud-config without files, the setup
   script, the unit and the configuration, the standard input of the command runner, the learner and its promotion,
   and the prober that does not count a learner. The pull request lists the API change and records it in
   `docs/api-breaking-changes.md`. A change file of the kind `Security` that says that no virtual machine and no
   cloud-init Secret of a new member holds the private key of the authority, that etcd is fetched with a pinned
   checksum, and which versions `spec.version` accepts. #496 has merged before, as #501 says.
3. **#501, second pull request: leaving and the upgrade.** The tests of ETCD-153, ETCD-154, and ETCD-160 to ETCD-163
   first. Then the removal by peer URL, the removal of the leave script, of the etcdadm version and of every mention
   of etcdadm in the code, and the manual upgrade from v0.1.0. A change file of the kind `Changed` that says that
   existing members are kept with the key until a change of the version, the image, or the password Secret replaces
   them. Sets the specification to `implemented`, unless another revision is open.

Between the two pull requests, a member that the first one set up still gets the best-effort leave script when it is
removed. The script is not in its virtual machine, so the command fails and the failure is ignored, as before. No
release is made between them, so that no release has members that it cannot remove cleanly; if one is, nothing
breaks.

The revisions for persistent disks (#502) and rotation (#504) build on this one and wait for it, so that only one
revision of this specification is open at a time.

Issue #502 revised this specification for data disks (decisions 42 to 56). Issue #503 implements it after #501, in
two pull requests:

1. **The disk.** The tests of ETCD-170 to ETCD-173, ETCD-179 to ETCD-181, and of the revised ETCD-006, ETCD-060, and
   ETCD-102 first, with the end-to-end tests of ETCD-172, ETCD-173, ETCD-179, and ETCD-180. Then the type, the fields
   of the internal kinds, the hash, the claim, the disk of the virtual machine, the part of the script, the mount
   unit, the removal of the claim, the permission on claims, and the sample and the end-to-end tests with the field.
   The pull request lists the API and the permission changes. A change file of the kind `Added` that names
   `spec.dataDisk`, says that setting it on an existing cluster replaces the members, and says that the claims are
   deleted with the members.
2. **Coming back.** The tests of ETCD-174 to ETCD-178 and of the revised ETCD-136 first, with the end-to-end test of
   ETCD-174 and ETCD-175, which is the one that #503 asks for: the virtual machine of a member is deleted, and the
   member comes back with its data. Then `memberID`, `provisionedVirtualMachineInstanceUID`, the deletion of failed
   instances, the comeback, the `MemberUpdate`, the check of the peer URL in the prober, and the exit code of the
   script. A change file of the kind `Added` that says that a member with a data disk comes back when its virtual
   machine is deleted or fails, and that one without does not. Sets the specification to `implemented`, unless
   another revision is open.

Step 2 depends on step 1. Both need the setup without etcdadm of #501, because they extend its script, its learner,
and its certificates. Rotation (#504) also changes ETCD-136: whichever revision comes second keeps the exception of
ETCD-175.

Issue #504 revised this specification for the rotation of certificates (decisions 57 to 74), and CP-015, CP-019,
and CP-024 of the control plane specification with it. Issue #505 implements it after both pull requests of #501, in
two pull requests:

1. **The validity, the flag, and the client certificates.** The tests of ETCD-190 for the client certificate, ETCD-191,
   ETCD-192, the client certificate part of ETCD-198, and CP-024, with its end-to-end test, first. Then `WithBackdate`,
   `IsDue`, `DueAt`, the flag, the replacement of the client certificate of ETCD-011, and the one of CP-015. The test of
   CONF-003 of the configuration specification gets the flag, and that specification goes back to `implemented`. A
   change file of the kind `Added` that names the flag and its default, says that the client certificates are replaced
   before they expire without a restart, and that the certificates of earlier versions are replaced once after the
   upgrade. No API change and no permission change.
2. **The certificates of members.** The tests of ETCD-190 for members, ETCD-193 to ETCD-198, and of the revised
   ETCD-146 and ETCD-160 first, with the end-to-end test of ETCD-193 to ETCD-196, which is the last exit criterion of
   M2 that #505 names. Then `installedCertificateSerial`, `ServingCertificate`, the step `rotateMemberCertificates`,
   the script, and the reissue before a setup. The pull request lists the internal API change. It also replaces the
   certificates of an etcdadm member of a cluster that v0.1.0 created, by hand on the local dev machine, on Fedora
   45, with a short validity, and records the result in its description, as #501 does for the upgrade. A change file
   of the kind `Added` that says that the certificates of members, those that etcdadm issued included, are replaced
   before they expire, without a restart. Sets the specification to `implemented`, unless another revision is open.

The case of ETCD-197 for a member that comes back needs step 2 of #503; whichever of the two pull requests comes
second claims it. Step 1 does not depend on #501, but waits for it, because both change `controllers/etcd/pki.go`.

Issue #671 revised this specification so that creating a cluster replaces no member (decisions 77 to 84). It is
implemented before the controller of the `Cluster` kind (#651), in two pull requests, after the revision itself:

1. **This revision.** ETCD-028, ETCD-029, ETCD-069, ETCD-155, the revised ETCD-065, ETCD-150, and ETCD-151, and the
   known limitation that goes. Only documents. Label: `skip-changelog`. It sets the specification to `approved`.
2. **Never a second cluster.** The tests of ETCD-155 first: the unit test, the envtest of a marked `EtcdNode` that is
   created while a member is set up, and the violation of the member model. Then the check in `provisionEtcdMember`
   with the `APIReader`. No API change. The automatic replacement of the first member still happens, and passes the
   check, because the first member is the only one that is set up when it starts. A change file of the kind `Fixed`.
3. **Keeping the first member.** The tests of ETCD-028, ETCD-029, ETCD-069, and the revised ETCD-065 first, with the
   changes to the tests that wait for the first member to go, and the end-to-end checks of ETCD-028. Then the two
   fields, the three controllers, and `make manifests generate`. The pull request lists the internal API change. A
   change file of the kind `Changed` that says that creating an etcd cluster no longer replaces its first member,
   that a cluster of three members is ready a set-up and a removal sooner, and that an upgrade replaces no member of
   a cluster that exists. It reports the time that `TestControlPlane` and `TestEtcdThreeMembers` took to settle,
   before and after. Sets the specification to `implemented`, unless another revision is open.

Step 2 can be merged into step 3 when it turns out small; it is apart because it stands alone and makes step 3 safe
to review. Both wait for the revision of issue #667 only where they change the same lines of `provisionEtcdMember`.

Issue #756 revised this specification so that `spec.version` is required (decision 86), in one pull request: the
revision, then the tests of ETCD-199 and ETCD-200 and the changed tests of ETCD-006 and CLUSTER-011, committed first,
then the marker, `make manifests generate api-reference`, the samples, `docs/user`, the entry in
`docs/api-breaking-changes.md`, and a change file of the kind `Changed`. The pull request lists the API change. The
specification stays `implemented`.

After these, ADR 0009 asks for a scheduled job that runs the etcd end-to-end tests against a second distribution,
which keeps the requirements on an image honest. It changes `.github/`, a guardrail, so it is proposed in an issue
of its own for the owner to request. Fedora 45, which the end-to-end tests use today, is the natural second
distribution.

Issue #734 revised this specification for the update of the etcd minor version (decisions 87 to 99). It is
implemented in issue #735 and tested end to end in issue #736:

1. **Issue #735, the `Etcd` kind.** Tests first: the envtests of ETCD-201 to ETCD-206, ETCD-209, ETCD-211, and
   ETCD-212, and
   the changed test of ETCD-111, committed before the code. Then the markers of the rules, `status.version`, the reasons,
   `ClusterVersion` in `etcdclient` with its fake, the prober, its interval, the description of `spec.version`,
   `make manifests generate api-reference`, the section of the user documentation, the entry in
   `docs/api-breaking-changes.md` written by hand (decision 98), and a change file of the kind `Changed`. The pull
   request lists the changes under `api/` and `config/crd/`. The specification stays `approved`, with the rows of
   ETCD-207, ETCD-208, and ETCD-210 left under "Differences from the current behavior".
2. **The `Cluster` kind.** A revision of its specification first (decision 99), then its implementation, which
   issue #735 names as part of it. If that revision is not approved when step 1 is ready, step 1 is merged alone
   and the known limitation stays until then.
3. **Issue #736, the end-to-end test.** `TestEtcdMinorUpgrade` claims ETCD-207, ETCD-208, and ETCD-210. It needs a
   `Cluster` and the helpers of #654 and #655. The experiment measured 8 to 15 minutes for such a test without the
   change back and without the smoke subset. Where it runs was D5 of #716: the owner decided on 2027-01-01 that the
   scheduled workflow `e2e-etcd-minor-upgrade` runs it every week, and pull requests do not. The pull request sets
   the specification back to `implemented`, unless another revision is still open by then.

Issue #769 removes `spec.imagePersistentVolumeClaimRef` (decisions 100 to 102), in one pull request with the revision
of the specification, which the owner confirms:

1. **Tests first.** The schema tests of ETCD-006, ETCD-007, and ETCD-009 without the field, the envtests of
   ETCD-068 and ETCD-213 to ETCD-215 with a harness function that installs the schema of the release before, and the
   unit test of the interval of the event. The tests that claimed ETCD-004 and ETCD-067, and the cases that create
   an object with the old field, are removed or moved to `spec.bootImage`.
2. **The code.** The field and its rule leave `EtcdSpec`, `spec.bootImage` gets `+required`, and
   `make manifests generate api-reference` follows. The `Etcd` controller leaves the `EtcdNodeDeployment` as it is
   while the object has no boot image, reads its ready replicas from it, records the event, and asks to be run again
   within 30 minutes. The samples, `docs/user`, the comments that name the field, the entry in
   `docs/api-breaking-changes.md`, and a change file of the kind `Removed`, which says what a user of v0.1.0 does
   before and after the upgrade. The specification of clusters loses the row of CLUSTER-021 for the field, and the
   specification of node pools its notes that `Etcd` keeps it. The specification stays `approved`, for issue #735.

Issue #723 revised this specification so that a certificate that is not replaced is reported (decisions 103 to
115). The owner answered its questions on 2026-12-30. It is implemented in a second pull request of that issue, once
the revision is merged:

1. **Tests first.** The unit tests of `pki`, the envtests of ETCD-216 to ETCD-223 and of CP-250 and CP-251, the
   changed test of ETCD-111, and the test of ETCD-113 for the corrected message of `ClusterVersionHigher`, committed
   before the code.
2. **The code.** `pki`, the three fields and the constants, `make manifests generate api-reference`, the `EtcdNode`
   reconciler, the prober of `Etcd` with its recorder in `main.go`, the `ControlPlane` reconciler, the message in
   `controllers/etcd/version.go` (decision 115), the troubleshooting page, and a change file of the kind `Added`.
   The pull request lists the changes under `api/` and `config/crd/`. The points of this revision leave "Differences
   from the current behavior" and the known limitations that the code then no longer has; the status of the
   specifications follows what else is open in them.
3. **The end-to-end step**, in the same pull request when the environment enforces the NetworkPolicy, and otherwise
   reported as not possible there.

The condition of its own on the `Cluster` object (decision 111) is a revision of the specification of the `Cluster`
kind and an implementation of its own, after pull request #797 is merged.

Issue #840 revised this specification so that a user can choose the size of a member, and is warned when the
database comes near what the members can serve (decisions 116 to 131). The owner answered the open
questions on 2026-12-30 (decisions 116, 117, 121, 122, 124, 125, and 130). It is implemented in these steps, each one pull request with its tests committed
first, each leaving the tests passing, and each with an issue of its own, which are created once the revision is
approved and not before:

1. **The size: the field, the virtual machine, and the replacement** (ETCD-224 to ETCD-229, ETCD-232, the revised
   ETCD-006 and ETCD-060, CLUSTER-160, and the row of CLUSTER-021). The type and the three fields,
   `make manifests generate api-reference`, the helper, the template in the `Etcd` controller, the pass-down in the
   `EtcdNodeSet` controller, `computeHash`, the two options of `k8s/vmi`, the copy in the `Cluster` controller, the
   end-to-end steps in `TestEtcdOneMember` and in `test/e2e/etcd_changes_test.go`, `docs/user/concepts.md`, and a
   change file of the kind `Added`. The pull request lists the changes under `api/` and `config/crd/` and says that
   `config/rbac/` does not change. The largest step: five definitions, three controllers, and about a dozen tests;
   about the size of the first step of the data disks (#503). It runs `make e2e-local` for the groups of etcd and of
   clusters.
2. **The quota** (ETCD-231). The function, the line of the template, the unit test and the envtest, the run by
   hand with `5Gi`, and a sentence in `docs/user`. Small: one function and one line. After step 1.
3. **A virtual machine that cannot be scheduled** (ETCD-230, the revised ETCD-115). The message in the prober of
   the `EtcdNode` object, the event in the prober of the `Etcd` object, the constant of the reason, the tests, and
   `docs/user/troubleshooting.md`. Small. Independent of steps 1 and 2. The prober of the `Etcd` object has its
   recorder since the second pull request of issue #723 (#836).
4. **The warning on the `Etcd` object** (ETCD-233 to ETCD-238, the revised ETCD-111 and ETCD-113). `etcdclient`
   and its fake, the loop over the members, the pure function, the condition and the event in the prober, the
   constants, the tests, the end-to-end check in `TestEtcdOneMember`, `docs/user`, and a change file of the kind
   `Added`. Medium: about the size of the report of certificates on the `Etcd` side. After step 1, which gives a
   member its memory. It uses the recorder and the way of reading names back from a message that #836 brought.
5. **The condition of the `Cluster` object** (CLUSTER-161, CLUSTER-162). Step 12 of the
   [plan of clusters](../cluster/plan.md#order-of-work-for-issue-840). Small. After step 4.

Steps 1 and 2 give a user the size, and steps 3 to 5 the reports; a release can contain the first two without the
others. The points of this revision leave "Differences from the current behavior" with the step that implements
them, and the known limitation of the specification of clusters that the size of the virtual machines cannot be
set is already narrowed to the nodes by this revision.

Issue #838 revises this specification so that no request of an API server fails while a member is removed, except
in the moment in which the leadership moves (decisions 132 to 143). The revision is a pull request of its own, with
[ADR 0023](../../adr/0023-stopping-etcd-before-its-member-is-removed.md). The owner answered its questions on
2026-12-30. It is implemented in M6 (part M6b), once the revision is merged:

1. **The run**: done on 2026-12-30, before the owner answered, see
   [What the run of 2026-12-30 found](#what-the-run-of-2026-12-30-found). Its numbers are in ETCD-239, ETCD-246,
   and ETCD-247.
2. **Tests first.** The envtests of ETCD-241 to ETCD-246, ETCD-248 to ETCD-250, the unit tests of ETCD-242 and
   ETCD-247, and the changed test of ETCD-154 and ETCD-163, committed before the code. The fake etcd client comes
   to answer status requests for each member and to record the order of its calls together with the fake command
   runner.
3. **The code.** The choice of the transferee, the conditions of the stop, the template, and the order in
   `finalizeEtcdMember`. No change under `api/`, `config/crd/`, or `config/rbac/`. `docs/user` loses the known
   limitation that pull request #846 added and gets what is left of it: the moment of the move, and clusters of one
   or two members. A change file of the kind `Fixed`.
4. **The end-to-end tests.** The probe and its checks in `TestEtcdMinorUpgrade`, if issue #736 has written it by
   then, and otherwise in the test of a replacement that exists, and the test of ETCD-247. `make e2e-local` before
   the push, because a controller changes.
5. The points of this revision leave "Differences from the current behavior".

Issue #627 revised this specification so that a ready member that fails one health check is asked a second time
(decisions 144 to 149). The owner answered its two questions on 2026-12-30 (decisions 145 and 149). It is
implemented in a second pull request of that issue, once the revision is merged:

1. **Read it against `main`.** The revisions for issues #835 and #838 are merged. The prober asks no member that
   is being removed, so the stop of ETCD-244 meets no second try (decision 148); if the implementation of #838
   changes that, the specification says so before the code is written.
2. **Tests first.** The unit tests and the envtest of ETCD-251 to ETCD-253, with the fake that fails a given
   number of health checks, committed before the code. They fail: the unit test of ETCD-251 sees `Ready` `False`
   after one failure.
3. **The code.** The split of `probeEtcdMember`, the second health check and its log line in `Prober.doReconcile`,
   the field `SecondTryDelay` and its value in `main.go`, the line of the end-to-end test that selects the log
   line, and a change file of the kind `Fixed`, which says that a member is no longer shown as not ready for some
   seconds while its certificates are replaced. Nothing under `api/`, `config/crd/`, or `config/rbac/` changes.
   The point of this revision leaves "Differences from the current behavior".
4. **The end-to-end test** of ETCD-194 runs unchanged in the shard `controlplane-rotation` of the pull request.
   One run that passes does not show the fix, since the test failed in 2 of 329 jobs: the pull request says so,
   and issue #627 is closed when the jobs of the shard have passed for as long as the owner wants to see, with the
   count of the runs in which the log line of the second try appears as the evidence that it was needed.

## Risks

- **A claim that a VirtualMachineInstance uses directly, in kind.** The default storage class of kind binds a volume
  only when a Pod uses it (`WaitForFirstConsumer`). That the Pod of a VirtualMachineInstance that names the claim
  directly, without a DataVolume, makes it bind, and that KubeVirt creates `disk.img` in it, is known from the
  documentation of KubeVirt, not tried. The first end-to-end run of step 1 of #503 shows it. If it does not work, the
  work stops and is reported, because the claim would then need a DataVolume, which needs the Containerized Data
  Importer that decision 23 took out of the end-to-end tests.
- **The size of the disk in the guest.** In the volume mode `Filesystem`, KubeVirt keeps some room of the volume free
  for the file system that holds `disk.img`, so the disk in the guest is a little smaller than `spec.dataDisk.size`.
  Nothing in the specification promises the size in the guest.
- **etcd on a data directory with a new address.** That etcd, started on a data directory that holds data, ignores
  `initial-cluster`, `initial-cluster-state`, and an `initial-advertise-peer-urls` that differs from its entry in the
  member list, and that `MemberUpdate` of its own peer URL through itself is accepted while it is the only member, are
  known from the documentation of etcd, not tried. The end-to-end tests of ETCD-174 and ETCD-175, for one member and
  for three, show it. If etcd refuses to start, the work stops and is reported.
- **A cluster of two members.** When one of two members comes back with a new address, the other alone has no quorum,
  so the change of the peer URL waits until the member runs (decision 52), and that member can reach the other at its
  URL while the other cannot reach it at the old one. That etcd forms the quorum again in that state is expected from
  how its peers dial each other, not tried. No test covers two members end to end, and an odd number of members is
  the advice anyway.
- **The serial number of a disk.** That the udev of Ubuntu 26.04 and Fedora 45 creates `/dev/disk/by-id/virtio-<serial>`
  for a virtio disk with a serial number is known from their rules, not tried in this repository. The end-to-end test
  of ETCD-173 shows it for the reference image.

- **Learners.** That a learner answers a status request with `IsLearner`, that `MemberAddAsLearner` is not refused by
  `--strict-reconfig-check` while the promotion is, and that a learner of 3.5.0 behaves as one of 3.7.5 are known
  from the documentation and the source of etcd, not from the experiment, which added voting members. The first
  pull request of #501 shows it end to end for the version of the tests, and its description reports it. If a
  learner does not work as described, the work stops and is reported, because ETCD-151 and decision 29 depend on it.
- **etcdadm members in a mixed cluster.** That an etcdadm member accepts the peer connections of a member that the
  operator set up, and the reverse, is read from the code of etcdadm v0.1.5 and from ADR 0010, and shown only by the
  manual upgrade of #501. If they do not, ETCD-162 cannot hold, and the work stops and is reported.
- **The validity of the certificates of etcdadm members.** etcdadm issues its certificates with the code of kubeadm,
  which gives leaf certificates one year, not ten. The draft of #504 verified this in the source of etcdadm v0.1.5
  (`certificateValidity` in `certs/pkiutil/pki_helpers.go`): etcdadm members created by v0.1.0 stop serving one year
  after they were set up, unless they are replaced. ETCD-193 replaces their serving and peer certificates in place
  (decision 62). The manual upgrade of #501 still reads the validity of an etcdadm member's certificate and reports
  it.
- **Replacing a file under a running etcd.** That etcd, the API server, and the operator pick up a replaced
  certificate without a restart is read from their source and the documentation of etcd (see
  [Rotating certificates](#rotating-certificates-etcd-190-to-etcd-198-cp-024)), not tried. The end-to-end test of #505
  shows it for the version of the tests. If a member keeps presenting the old certificate, the work stops and is
  reported, because ETCD-194 forbids the restart that would hide it.
- **A handshake between two renames.** It happened: not to the client of ETCD-195, which waits five seconds and
  dials again, but to the health check of the operator, whose status request waits one second, on 2026-12-30
  (issue #627, ETCD-194). The time between the renames is not microseconds but several commands, and a request
  with a time limit of one second fails in it (see
  [the design](#what-a-running-etcd-the-api-server-and-the-operator-do-with-a-replaced-certificate)). The owner
  decided on 2026-12-30 for the second health check of ETCD-251 and against the fallback that this risk named
  until then, one file per pair that holds both, which `tls.X509KeyPair` reads when `cert-file` and `key-file` name
  the same file (decision 144). That fallback stays the answer if another client with a short time limit proves to
  fail in the same way; it changes the files of ETCD-140 and the configuration of etcdadm members, so it would be a
  revision of this specification.
- **The conditions of the `Etcd` object in the same moment (issue #627).** `Ready` and `MembersHealthy` are computed
  from requests without a second try (decision 149), so a handshake between the two renames can make either
  `False` for five seconds. It was not seen, and the end-to-end test of ETCD-194 does not look at the conditions
  during the replacement; ETCD-196 asks for `MembersHealthy` only after the replaced certificates have expired.
- **A second health check that meets the same renames (issue #627).** If the installation in a member takes longer
  than the wait of one second and a health check fails at its start, the second one can still fall between two
  renames of the same installation: the script replaces two pairs, of which the health check uses one. The six
  installations that were measured took less than 0.8 seconds each. If the end-to-end test still fails in this way
  after the implementation, the wait is made longer, which is a revision of ETCD-251.
- **Versions of etcd before 3.2.** etcd reads its certificates for every connection only since 3.2.0. An `Etcd` object
  that an earlier version accepted with a version before 3.2, which ETCD-130 no longer accepts for a new object, would
  keep presenting the old certificate until etcd restarts. No such cluster is known, and the end-to-end tests never
  ran one.
- **The kubelet and the Secret volume of the API server.** That the kubelet updates the files of a Secret volume
  within about two minutes is the documented behavior of Kubernetes, with its default sync period and cache. A
  management cluster that changed those defaults to longer than a third of the validity would let the API server
  present an expired certificate.
- **Validation ratcheting.** ETCD-130 lets an unchanged version through only on a management cluster that applies
  the validation ratcheting of CRDs, on by default since Kubernetes 1.30. On an older one, every update of an object
  with a version outside the enumeration is rejected. No minimum Kubernetes version is specified for the management
  cluster; the envtest assets and the end-to-end tests use recent ones.
- **The download from GitHub.** Every end-to-end run downloads the archive once per member from GitHub, as etcdadm
  did, checked now. An outage of GitHub fails a run, as it does today.

- **etcdadm.** Whether it sets up client certificate authentication, what addresses it advertises, and how its
  commands behave when repeated, is not known from this repository. Step 6 is where that shows. If it cannot do what
  ETCD-015 or ETCD-020 need, replacing it moves from M2 into M1.
- **The address of a virtual machine.** The design assumes that `status.interfaces` of a VirtualMachineInstance
  holds an address that Pods can reach, and that etcd listens on it. The experiments reached SSH this way with
  Calico. etcd on port 2379 was not tried.
- **cloud-init and the image.** That `ssh_keys` with `ssh_deletekeys` installs the host key before the SSH server
  of the Fedora image accepts connections is known from documentation only. Step 1 of the work on host keys confirms
  it before anything depends on it. If an image starts its SSH server before cloud-init has written the key, the
  first connections see another key, and the operator tries again: this costs time and error log lines, not
  correctness. The precondition in the specification says that the image does not do this.
- **The size of step 8.** It rewrites the core of two controllers. It is also where most of the code that was
  copied from upstream and never exercised goes away.
- **cloud-init on the images.** That `users` without `default` creates no default user, that `chpasswd.users`
  replaces the password that `lock_passwd` locked, and that `root` gets no usable key are known from the
  documentation of cloud-init. The end-to-end tests of step 2 check all three on the reference image, and step 1
  shows the first and the login on Fedora 45.
- **A first member that stays (issue #671).** Until this revision, no settled cluster had a member whose
  configuration says `initial-cluster-state: new`, because the first member was always replaced. That etcd ignores
  that line once its data directory holds data, on a restart, on a reboot, and when the member comes back in a new
  machine with its data disk, is known from the documentation of etcd and from the end-to-end test of ETCD-174 for
  one member, where the same holds for `initial-cluster`. The end-to-end tests of a reboot and of a comeback run
  over the first member after step 3 and show it. If etcd refuses to start, the work stops and is reported.
- **Recorded and real (issue #671).** Point 2 of the argument for ETCD-155 reads the code: a member is ready only
  after `Provisioned` is recorded, and the cluster becomes ready only through a ready member. No test shows the
  chain as a whole. The check of ETCD-155 does not lean on it: it reads what is recorded at the moment it matters.
  What it cannot see is an etcd that runs in a machine without a record (decision 82), which exists only for the
  first member before the cluster is ready, or for two first members when the specification changes then. Two such
  members can each start a cluster, as they can today; one of them is removed with its machine, and no member
  without the mark exists yet that could have joined the wrong one.
- **The states of an upgrade in envtest (issue #671).** The test of ETCD-069 writes the objects of the earlier
  version by hand while the manager is stopped. If the harness cannot stop the manager between the creation of the
  first member and the first readiness, the second state is built from objects that the test creates itself, and the
  pull request says so. The upgrade is also tried once by hand from the released version on the local dev machine,
  with a settled cluster of three members, and the result is recorded in the description of step 3.
- **The times (issue #671).** The times of decision 83 come from one run that issue #671 reports. Step 3 reports the
  times that it measures, and the limits are looked at again only if a cluster of three then takes more than 13
  minutes to settle.
- **The rules and the cost limit of the API server (issue #734).** The rules of the trial of decision 87 were
  accepted by the API server of 1.37.0 next to the rules that the definition has. A later rule on the same object,
  or an older API server, can bring the definition over the limit, and the API server then refuses the whole
  definition when the operator is installed. The envtest tests install the definition, so `make test` shows it.
- **A status that a user writes (issue #734).** Whoever may write the status of an `Etcd` object can set
  `status.version` and get a change through that the rules would reject. The operator writes it again within a
  minute, and ETCD-209 holds. The rules are a guard against mistakes, not against someone with that permission.
- **`status.version` and the prober's interval (issue #734).** Probing every five seconds while the condition is
  not `True` also holds for a cluster whose `spec.version` can never be reached, until the user changes it. That is
  one small request more than the probes that already run every five seconds while `MembersHealthy` is `False`,
  which it is in that state.
- **An update from a patch version that the experiment did not try (issue #734).** The rule of ETCD-203 allows
  `3.5.32` to `3.5.37` and `3.6.11` to `3.6.18` as the start, and the experiment tried `3.5.37` and `3.6.18` of
  those. That the others work rests on the upgrade guides of etcd. The end-to-end test starts from the latest patch
  version.
- **A failed request in the end-to-end test of ETCD-210 (issue #734).** See decision 95. The machines of the
  end-to-end tests have stalled for seconds before (issue #637). If a request fails for that reason, the work stops
  and reports it; the requirement is not loosened by the implementation.
- **The `Cluster` kind in between (issue #734).** Between step 1 and step 2 of the order of work, a `Cluster`
  object accepts a change of `spec.etcd.version` that its `Etcd` object rejects. What the `Cluster` object shows
  then was not tried.
- **A member of an earlier version whose installed certificate is not known (issue #723).** After the upgrade, a
  member whose Secret holds another certificate than the recorded one, and that does not answer, has no
  `installedCertificateNotAfter` until it answers, and is not counted until then. Such a member is not ready, which
  `MembersHealthy` shows.
- **Reading the names back from the message (issue #723).** The event of ETCD-219 is decided by comparing the stored
  message with the new one. If that proves brittle, the prober keeps the set of names in memory as well and records
  an event after a restart only when the stored condition was not `False`; ETCD-219 allows no second event after a
  restart, so the stored message stays the source.
- **The probe interval and the five minutes (issue #723).** The prober learns of an installation that succeeded at
  its next probe, up to three minutes later. If the envtest of ETCD-220 shows that this is too close to five
  minutes, the prober comes to watch the `EtcdNode` objects of its cluster for a change of
  `installedCertificateNotAfter`, which changes no requirement.
- **A NetworkPolicy on the Pod of a virtual machine (issue #723).** Whether the environment of the end-to-end tests
  enforces one was not tried. The envtests carry the requirements without it.
- **The shares (issue #840).** A fifth and a half of the memory are measured for one size and inferred for all
  others (the table of [what was measured](#what-was-measured-and-what-is-inferred-issue-840)). A member of `8Gi`
  that fails below its warning size, or serves far more, would show that the limit does not grow with the memory as
  assumed. The shares are in the terms of the specification and can be revised there; the condition type and its
  reasons would stay. An experiment with one larger size, as #795 ran `3Gi`, would turn the inference into a
  measurement, and is not part of the steps above.
- **Defaults inside an optional object (issue #840).** That the API server does not write a default into an object
  that is absent, on create and on read, is how structural schemas are documented to default, and is what decision
  118 and ETCD-232 rest on. The schema test of step 1 shows it before anything else is built.
- **A template that an earlier build wrote (issue #840).** Step 1 leaves the template of a cluster of the default
  size as it is, which the test with the stored objects of the previous release checks (ETCD-232). If that test
  data does not exist yet when step 1 is implemented (#729), the step builds the stored state by hand, as the test
  of ETCD-069 does, and says so.
- **The condition `PodScheduled` on a VirtualMachineInstance (issue #840).** That KubeVirt sets it is read from
  its source at the version that the repository builds against. It is not part of the documented API of KubeVirt,
  and a version that stops copying it would end the report of ETCD-230 without ending ETCD-229. Step 3 looks at a
  virtual machine that does not fit, once, on the local dev machine, and records what its VirtualMachineInstance
  shows.
- **The memory of the machines of the end-to-end tests (issue #840).** `TestEtcdOneMember` with `3Gi` and a change to
  `3Gi` in the steps of `etcd_changes_test.go` take 1 to 2 GiB more than today for a short time. #795 ran three
  members of `3Gi` in a virtual machine of 16 GiB next to a control plane. If a hosted runner does not carry it, the
  end-to-end step moves to the smaller of the two tests and the pull request says so.
- **A status request to every member (issue #840).** The loop over the members comes to ask all of them, where it
  stopped at the first that does not answer. Each request has the timeout of today, so a probe of a cluster with
  several members that do not answer takes longer by that. The loop asks them one after the other as today; if the
  envtest of ETCD-048 shows that five minutes get close, it asks them at the same time.
- **An alarm that names a member that the operator does not run (issue #840).** The alarm is stored in the cluster
  with the identifier of the member that raised it, and stays after that member is removed. The message then names
  no member and says that the alarm is raised; the unit test of ETCD-235 has that case.
- **A wait that does not end (issue #838).** ETCD-250 lets a removal wait for a new member for as long as it takes.
  If a new member that does not become ready turns out to be common, for a cause that the operator could repair, the
  repair is a revision of its own: this one adds no way to give a new member up.
- **A move that etcd does not carry out (issue #838).** In the run of 2026-12-30 etcd carried out each of 13 moves
  at the first request. A member that was promoted a moment ago may not be caught up enough for etcd to accept it,
  and every request to move that etcd does not carry out costs up to a second of dropped writes, and a second
  interval of failed requests that ETCD-239 does not allow. If the end-to-end test shows that, the choice of the
  transferee comes to wait for a member that has been a voting member for some time, which changes no
  requirement.
- **The API server may answer later than the ten seconds (issue #838).** A patch that a follower passed on is
  answered by etcd after seven seconds, and the API server adds its own time. In the investigation every such
  request was answered within the ten seconds of the probe. On a machine that stalls it may not be, and the
  end-to-end test then fails for a reason that the operator does not cause: that is reported, and the owner
  decides, as for ETCD-195.
- **The timer in the guest (issue #838).** That `systemd-run --on-active` works in both reference images, that a
  transient unit can be armed again after it ran, and that etcd on a member that was removed ends with the exit code
  0 were seen in the run of 2026-12-30, on Ubuntu 26.04 and Fedora 45 for the timer and on Ubuntu for the member
  that was removed. An image with another systemd is covered by the end-to-end test of ETCD-247 only for the
  reference images.
- **A machine that is slow to stop etcd (issue #838).** etcd waits up to seven seconds for the watches of its
  clients to end before it closes them, so a stop takes that long on a member with watches. The timeout of the
  command is 30 seconds. If a stop takes longer on a loaded machine, the member is removed without it after 90
  seconds, and a write can fail as it does today.
