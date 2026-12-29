# Plan for the specification of backups of etcd and of restoring a cluster

This plan belongs to the [specification of backups](spec.md). It is step BK2 of the breakdown of M6
([#716](https://github.com/kkohtaka/kubernetesimal/issues/716)), part of M6d, and its issue is
[#599](https://github.com/kkohtaka/kubernetesimal/issues/599).

The specification changes no code by itself. Its requirements are met by three later steps: backups
([#748](https://github.com/kkohtaka/kubernetesimal/issues/748)), the restore
([#749](https://github.com/kkohtaka/kubernetesimal/issues/749)), and the end-to-end test of the exit criterion
([#750](https://github.com/kkohtaka/kubernetesimal/issues/750)). The user documentation is
[#751](https://github.com/kkohtaka/kubernetesimal/issues/751).

## Decisions

### Decided by the owner

Recorded in [ADR 0020](../../adr/0020-backups-of-etcd-and-restoring-a-cluster.md). All on 2026-12-29.

From D6 of #716:

1. **Backups go to S3-compatible object storage.** A PersistentVolumeClaim of the management cluster is not part of
   M6 and can be added later.
2. **A cluster is restored into the object of the same name only.** The objects and the Secrets of the management
   cluster have to be there. Creating a new cluster from a backup is a later step.

From the four questions of the draft:

3. **A Job takes each backup** (BKP-020 to BKP-032). The operator gets `create`, `delete`, `get`, `list`, `watch`
   on `jobs` and `get`, `list`, `watch` on `pods`, and the Pod of the Job has no credentials of the Kubernetes API.
   Backups of several clusters run side by side, a backup that fails does not stop the operator, and the reason of
   a failure is in the status of the `EtcdBackup` object. Not taken: a Job without reading Pods, where a failed
   backup says only that its Job failed; and the operator in its own process, with no new permission, where a
   snapshot shares the 256Mi of the operator with every cluster. In every option the operator itself fetches a
   backup for a restore and removes backups from the storage.
4. **The writer of a backup does not encrypt it. The data is encrypted in etcd, by the API server** (encryption at
   rest), for **all resources**, in a step of its own **in M6 before backups are implemented**, not before the
   release that closes M5. A backup then holds ciphertext and needs no key of its own. The draft had recommended
   another way, which was not taken: every backup encrypted by the Job to public keys of the user, with the private
   key given only for a restore. It would have covered an `Etcd` object without a control plane and the names of
   objects too, and it would have given the user a key to keep, whose loss nothing could have found before a
   restore. Also not taken: a key in a Secret of the namespace; encryption left to the storage; optional
   encryption. What follows for a backup is in the specification under "What can be read in a backup", and what the
   encryption at rest has to bring for backups is [listed below](#what-the-encryption-at-rest-needs).
5. **A stored snapshot is removed in two cases only** (BKP-043 to BKP-045): a scheduled backup beyond `keep`, and
   an `EtcdBackup` object that a user deletes while its `Etcd` object exists. Deleting an `Etcd` or a `Cluster`
   object removes nothing from the storage. Not taken: deleting the backups with the cluster, which loses them in a
   mistaken deletion; and removing nothing, with the retention left to a rule of the bucket.
6. **Only the nodes that joined after the backup are replaced** (BKP-080 to BKP-083), without a drain and without
   joining them again, and the `Node` object of a node that was removed after the backup is drained and deleted,
   found by a label that the operator sets on the `Node` objects of its pools from now on. Nodes that match keep
   running. Not taken: joining such a node again in the same virtual machine, which gave a node that could start no
   Pod in #720; and replacing every node after every restore.

### Decided by the coordinator of the work on 2026-12-29

These are not the owner's decisions. The owner reviews them as the API changes of the specification and can
overrule them.

7. **The shape of the API.** The settings are `spec.backup` of an `Etcd` object, which a `Cluster` object passes on
   from `spec.etcd.backup`. One backup is one `EtcdBackup` object, and one restore is one `EtcdRestore` object. Not
   taken: fields only, such as a `spec.restore.backupName` that a user changes to ask for a restore. That adds no
   kind, but it writes an action that happens once as a desired state, it collides with the rule that a `Cluster`
   object puts the fields of its children back (CLUSTER-040), and applying a manifest again must never restore
   again. With kinds, the history and the failures are objects that `kubectl get` lists, and the permission to
   restore can be given apart from the permission to change a cluster.
8. **Backups and restores need etcd 3.6.0 or later** (BKP-003). The flags of `etcdutl` that raise the revision were
   found in 3.6.0, 3.6.18, 3.7.0, and 3.5.37, and not in 3.5.0; in which patch of 3.5 they arrived was not looked
   up. Not taken: 3.5.37 too, which adds a combination to test for a minor version that ETCD-203 already asks users
   to leave. A user on 3.5 updates to 3.6 first (M6b).

### Decided while drafting, for the owner to look at

9. **A restore goes into the same object, by its UID, which is narrower than "the same name"** (BKP-051). An `Etcd`
   object that was deleted and created again under the same name has another authority, and its control plane has
   other authorities and another service account key, so the data of the earlier cluster would not match them.
   A check by name alone would let a user put the data of one cluster under the keys of another, with nodes that do
   not exist. The owner was told on 2026-12-29 that the draft is narrower than the decision. See
   [Restoring into another object, later](#restoring-into-another-object-later).
10. **An interval, not a cron expression** (BKP-002). An interval is checked in full by the schema, and gives a new
   cluster its first backup at once (BKP-040). Not taken: `schedule: "0 3 * * *"`, which lets a user choose the time
   of day, cannot be checked by the schema beyond its shape, and needs rules for time zones and missed times.
11. **`keep` counts complete scheduled backups. Manual backups are never deleted by the operator, and three failed
   scheduled backups are kept** (BKP-043). A backup that a user took before a risky change must not be pushed out
   by the schedule. The failed ones are kept for their messages, and bounded so that a storage that is down does not
   fill the namespace with objects.
12. **A failed scheduled backup is tried again after ten minutes, and missed times are not made up for** (BKP-041,
   BKP-042). With an interval of a day, a short outage of the storage must not cost a day.
13. **A backup is checked by the integrity hash of etcd and by reading the stored object back** (BKP-025). The
   experiment read an object back and `etcdutl snapshot status` accepted it. Not taken: unpacking every backup with
   `etcdutl snapshot restore` in the Job, which needs `etcdutl` of every supported version in the image and twice
   the size of the database on a disk of the Pod; and a rehearsal in a scratch cluster.
14. **Parts of 16 MiB, in a Pod limited to 256Mi** (BKP-023, BKP-024). Measured in #720: 456 MB in 21.9 s with
    67 MB at its peak; with the part size left to the library the Pod was killed. 10,000 parts of 16 MiB are 160 GiB,
    far above the quota of etcd. The client library is the choice of #748; the requirement is the bound.
15. **Credentials are a static access key in a Secret that the user creates**, with the keys `accessKeyID` and
    `secretAccessKey`, and optionally `ca.crt` for an endpoint with a private authority. `http://` is accepted, for
    a storage inside the management cluster such as the one of the tests: the requests are signed, and the snapshot
    is as readable on the way as the data in etcd is. Roles of a provider and credentials from the identity of a Pod
    are left out.
16. **The key of a stored snapshot is `<prefix>/<namespace>/<name>/<backup>.snapshot`** (BKP-022), and
    `status.storage` of the backup records where it was written, so that a later change of the backup settings does
    not hide a backup that exists. Several management clusters that share a bucket use different prefixes.
17. **A backup says which keys of the API server appear in it** (BKP-033). The owner asked that a user can see
    what holds for a backup, if that is cheap. The API server puts the marker `k8s:enc:<provider>:v1:<key>:` in
    front of every value that it encrypts, so the Job can collect the names while the snapshot passes through it,
    without opening the database. An empty list is a plain backup; a list names the keys that a restore needs at
    least. It cannot say that nothing in a backup is plain: that is a report of the control plane, which the
    encryption at rest has to bring ([below](#what-the-encryption-at-rest-needs)). The marker is the format in which
    Kubernetes stores encrypted values; that it can be read from a snapshot this way was not tried. If #778 finds
    that it cannot, BKP-033 goes, and the report of the control plane is copied into the backup instead.
18. **The Job uses the client certificate of the `Etcd` object** (BKP-023). etcd has no roles in these clusters, so
    a certificate of its own for backups would give the same access, and would add a Secret and its rotation.
19. **The Job reports through the termination message of its container,** as one line of JSON: the result, or the
    reason and the error. The operator reads it from the Pod (decision 3). The Job is named after the UID of its
    `EtcdBackup` object, so that its name fits the 63 characters of a label whatever the name of the backup, and it
    stays for as long as that object, so that its log can be read.
20. **The Job runs the image of the operator, which gets a second program, and the operator learns the name of the
    image from a flag** (BKP-032). Not taken: an image of its own, which doubles what a release publishes; and
    reading the image from the Pod of the operator, which needs the operator to know its own name.
21. **One backup of an `Etcd` object at a time** (BKP-020). A snapshot costs the member that sends it, and two at
    once are never needed.
22. **Backup settings need a data disk, at the schema** (BKP-003). A restore puts the snapshot and the restored
    data on the data disk: the boot disk of the reference image has less than 200 MB free, and a snapshot that was
    cut short there was refused in #720. A cluster that takes backups that it can never restore would be worse than
    one that is told so at once.
23. **A restore that cannot work is refused before anything is touched, and the checks are strict** (BKP-051): the
    cluster has been ready once, the minor version of etcd is that of the backup, and the members are complete and
    not changing. Each of these is a case that #720 did not try. A user who is refused still has the stored
    snapshot, which the tools of etcd read.
24. **A restore prepares everything before it disturbs the cluster, and after that it does not give up** (BKP-052,
    BKP-064). Fetching, checking, and unpacking are the steps that fail for reasons of the backup or of
    the storage. They run while etcd and the API servers are as they were, so a restore from a bad backup costs
    nothing. Once etcd is stopped there is no way back that is safer than going on: the old data is deleted when it
    is replaced, to make room, and an etcd cluster that is half restored is not a state to leave.
25. **One member is restored from the snapshot, and the others join it as learners** (BKP-057). This is what the
    seven runs of #720 did. The snapshot is copied once, the other members take the path of ETCD-151 that the
    operator has, and the snapshot is in one virtual machine only. Not taken: unpacking the snapshot in
    every member, which is what the documentation of etcd describes: it copies the snapshot to every member and
    needs all of them to start with a matching configuration at the same time.
26. **The member that is restored is the first member where it still exists, and otherwise the oldest one, and the
    configuration of every member is written again.** #720 kept the configuration files and added the members in
    their original order, which works only while the first member exists. After a change of ETCD-060 no member has
    a configuration that starts a cluster.
27. **`etcdutl` is installed when a restore needs it** (BKP-063), from the archive that ETCD-142 pins. A member that
    exists must not be changed by an upgrade (UPG-015). The revision of the etcd specification also installs it
    when a member is set up, so that a later restore downloads nothing.
28. **The operator fetches the stored snapshot and streams it into the member over SSH** (BKP-053). The virtual
    machine of a member is reached by the operator only, its image has no tool for object storage, and the
    credentials of the storage stay out of the virtual machine. It costs a worker of the operator for the time of
    the copy: 3.6 s for 456 MB inside the cluster in #720, longer from a storage that is far away. Memory is
    bounded, as for a backup.
29. **The API servers are stopped by setting their Deployment to zero replicas, and started when every member is
    ready again** (BKP-056, BKP-068). #720 measured 69 to 77 s without an API this way. Not taken: starting them
    once the first member serves, which is shorter, and has the API on an etcd cluster of one member whose
    membership is being changed.
30. **The controller manager and the scheduler are not stopped** (BKP-078). They restarted by themselves in all
    seven runs, because they lose their Lease.
31. **A restore is complete when the API servers are asked to start** (BKP-068). What follows in the nodes is
    reported by the node pools and by `Ready` of the `Cluster` object (BKP-085), which is what a user waits for.
32. **The revision is raised by 1,000,000,000, always** (BKP-060). It is the amount of the documentation of etcd and
    of #720. The operator cannot know the revision from before the restore when the data is gone.
33. **Nodes that do not match are replaced at once and without a drain, and stale `Node` objects are deleted once
    per restore** (BKP-082, BKP-083). Such a node has no `Node` object to drain, and the API does not know its Pods.
    The label of BKP-080 is set through the API, not by an argument of the kubelet, so that nodes that exist get it
    without a command in their virtual machine.
34. **What the objects say.** `Restoring` is a condition and a phase of the `Etcd` object, and a reason of
    `Available` and `Ready` of the `ControlPlane` and `Cluster` objects (BKP-071 to BKP-074). The `Cluster` object
    gets no condition for backups: `BackedUp` of its `Etcd` object has it.
35. **The requirements are here, also where they change what a layer does.** The specifications of the layers get
    the exceptions and pointers of [the lists below](#what-the-other-specifications-need), in revisions of their
    own. This draft edits none of them: the etcd specification had an open revision while this was written (#768),
    and the others are revised by the open work of M5.
36. **A restore makes lost and empty data disks ready, and begins again when it loses its data** (BKP-093,
    BKP-064). Asked for by the coordinator of the work on 2026-12-29, after reading the specification, and
    confirmed by the owner on the same day, both points. By ETCD-177, a member that has started and whose
    PersistentVolumeClaim is gone gets no claim and no virtual machine again, and one whose data disk is empty is
    not started. So a cluster that lost all
    its data disks is a set of `EtcdNode` objects without virtual machines, or with virtual machines that run no
    etcd, and without BKP-093 no restore would get past `MemberNotReachable`: the first case that the purpose
    names would not be covered. Creating a claim and a file system is safe because the rule that matters stays:
    no etcd starts on an empty data directory outside the order of BKP-057. Beginning again is sound because no
    client has seen the cluster of an attempt that is given up: the API servers are stopped until every member is
    ready, each attempt has a cluster token of its own, and data counts as lost only when no etcd can run on it
    (the claim is gone, or the virtual machine answers and the data is not there), never because a member does
    not answer. After the API servers were asked to start, clients have seen the new cluster, and nothing begins
    again. Not taken: to leave both to the user, which ends in a cluster that cannot be restored and, deleted,
    cannot be restored either.

## What the experiment found

The findings of #720, and what the specification does with each.

| Finding of #720 | Requirement | Decision |
|---|---|---|
| One member restored, the others as learners: 7 of 7 | BKP-057, BKP-058 | 25 |
| A new cluster identifier and new member identifiers; names and addresses stay | BKP-057, BKP-058 | |
| The operator accepts the result and creates no virtual machine | BKP-058 | |
| The revision raised: no component of a node needs a restart (5 of 5). Not raised: the nodes keep newer state (2 of 2) | BKP-060, BKP-086 | 32 |
| API servers stopped: consistent in about 20 s (2 of 2). Left running: stale caches, one panic (1 of 3) | BKP-055, BKP-056, BKP-068, BKP-076 | 29 |
| The controller manager and the scheduler restart by themselves | BKP-078 | 30 |
| `etcdutl` is not in a member | BKP-063 | 27 |
| The data directory is a mount point and never empty; the snapshot has to go on the data disk | BKP-052, BKP-003 | 22 |
| A new cluster token per restore | BKP-061 | |
| The first member is the one whose configuration starts a cluster | | 26 |
| `member add` is refused right after a promotion | BKP-057 (ETCD-152) | |
| `status.memberID` of the `EtcdNode` objects is stale | Design | |
| A learner was listed in the EndpointSlice while the operator was stopped | BKP-061 | |
| The `Node` object of a removed node comes back | BKP-083 | 33 |
| A node without a `Node` object, joined again, starts no Pod | BKP-082 | 33 |
| 456 MB to S3 in 22 to 28 s with 46 to 67 MB, with a bounded part size; killed without | BKP-023, BKP-024 | 14 |
| The object read back is accepted by `etcdutl snapshot status` | BKP-025 | 13 |
| A snapshot that was cut short is refused | BKP-025, BKP-052 | |
| The Secrets of the management cluster are not in the snapshot | The table of the Background | |

## Design

### Packages

- `api/v1alpha1`: the type `EtcdBackupSettings` for `spec.backup` and `spec.etcd.backup`; the kinds `EtcdBackup`
  and `EtcdRestore`; the status fields and the condition types. Schema tests as for the other kinds.
- `backup/snapshot` (new): the program of the Job. It reads a snapshot from the etcd API as a stream, checks the
  hash at its end, collects the names of BKP-033, uploads it in parts, reads it back, and writes its result as the
  termination message. It is built into the image of the operator as a second binary.
- `backup/storage` (new): a small interface over the S3 client (upload in parts, read, size, delete), with a fake
  for tests, as `etcdclient` has. The Job and the operator use it.
- `controllers/etcdbackup` (new): reconciles `EtcdBackup` objects: the Job, the result, the finalizer that removes
  the stored snapshot.
- `controllers/etcd`: creates scheduled backups, applies the retention, and writes `BackedUp` and
  `status.lastBackup` with a field manager of its own, as the probers do.
- `controllers/etcdrestore` (new): reconciles `EtcdRestore` objects: the checks, the preparation, the order of the
  steps, and the conditions. It runs the commands in the members through the `CommandRunner`, which gets a way to
  stream standard input. The scripts are templates next to those of `controllers/etcdnode`, in the shared package
  `controllers/internal/guest`.
- `controllers/etcdnode`: does not set up or probe a member in a way that fights a restore while its `Etcd` object
  is under restore, and takes the new member identifier afterwards.
- `controllers/controlplane`: stops and starts the API servers for a restore.
- `controllers/nodepool`, `controllers/workernode`: the label, and the nodes that do not match.
- `controllers/cluster`: passes `spec.etcd.backup` on, and the reason `EtcdRestoring`.
- `etcdclient`: nothing for the snapshot in the operator (the Job has its own client); the member calls that a
  restore needs exist.

### The steps of a restore

On the member that is restored (decision 26), as `root` through `sudo`:

0. **Data disks** (BKP-093), for every member, before anything else. The `Etcd` controller marks the `EtcdNode`
   objects of a restore that passed BKP-051, and only for a marked object does the `EtcdNode` controller create a
   claim that is gone, and with it the virtual machine, and set the member up as ETCD-140 says without starting
   etcd. A script creates the file system only when `blkid` finds none on the data disk, and mounts it.
1. **Preparation.** Install `etcdutl` if it is missing (BKP-063). Create `/var/lib/etcd/restore-<uid>`, where
   `<uid>` is the UID of the `EtcdRestore` object. Stream the snapshot into `snapshot.db` there. Run

   ```
   etcdutl snapshot restore snapshot.db --data-dir /var/lib/etcd/restore-<uid>/data \
     --name <member> --initial-cluster <member>=https://<address>:2380 \
     --initial-advertise-peer-urls https://<address>:2380 \
     --initial-cluster-token <uid> --bump-revision 1000000000 --mark-compacted
   ```

   and remove `snapshot.db`. The directory is on the data disk, because the mount point itself is never empty.
2. **Stop the API servers,** as below, and wait.
3. **Replace the data.** Stop `etcd.service` in every member. In the restored member, remove `member` under
   `/var/lib/etcd`, move `restore-<uid>/data/member` into its place, write `/etc/etcd/etcd.yaml` for a cluster of
   that one member with the token `<uid>`, and start etcd. For each other member, in the order of their creation:
   remove its `member` directory, add it as a learner through the etcd API, write its configuration from the answer
   as ETCD-151 does, start etcd, and promote it.
4. **Finish.** Remove `restore-<uid>` everywhere. Write the new member identifiers to the `EtcdNode` objects. Ask
   the control planes to start.

Each step records in the status of the `EtcdNode` object of the member, an internal field, that it is done for
this `<uid>`, and each script checks what is on the disk before it acts, so that a step that is run twice does
nothing the second time (BKP-064).

**Beginning again** (BKP-064). Before step 4 asks the control planes to start, each pass first looks at the member
that holds the unpacked data and at every member that was started or added: is its claim there, and does its data
disk hold `restore-<uid>` or the `member` directory that the step recorded. A member that does not answer gives no
answer to that, and the pass waits. When data is gone, the restore raises a counter in its status, an internal
field, and goes back to step 0 with the directory `restore-<uid>-<n>` and the token `<uid>-<n>`, on the first
member in the order of decision 26 that answers. The steps that are recorded as done are recorded for `<n>`, so
none of an earlier attempt counts.

### Stopping and starting the API servers

The `Etcd` object says that it is under restore with its condition `Restoring`, whose message and an internal
status field name the UID of the `EtcdRestore` object. The control plane controller, which watches its `Etcd`
object already, then sets the Deployment of its API server to zero replicas, and once no Pod of it exists it writes
that UID into an optional field of its own status, `status.apiServersStoppedFor`. The restore reads that field of
every `ControlPlane` object of the namespace whose `spec.etcdRef` names the `Etcd` object. When `Restoring` becomes
`False`, the control plane controller sets the replicas again and clears the field.

This keeps the direction of the dependencies: the etcd side reads a status field of `ControlPlane` objects, as the
control plane controller reads the status of an `Etcd` object, and no controller imports another.

The operator can list Pods (decision 3), so "no Pod exists" is read from the Pods, not from the status of the
Deployment, which does not count a Pod that is still stopping.

### The nodes

The `ControlPlane` object records the UID of the last restore that it started its API servers after, in an
optional status field. A `WorkerNode` object records, in an optional status field, that UID as it was when the node
joined or was last seen with its `Node` object. A node that has joined, has no `Node` object, and recorded another
UID than the current one is one that BKP-082 removes. Without a restore the two values are equal, and nothing
changes for a `Node` object that a user deleted.

The node pool controller deals with the `Node` objects of BKP-083 once for each UID, and records it in an optional
status field of the `NodePool` object.

### Restoring into another object, later

The owner decided that creating a cluster from a backup is a later step. Nothing in the format of a backup stands in
its way:

- A stored snapshot is the snapshot of etcd, unchanged. It names no object and no UID. The link to the
  `Etcd` object is in the status of the `EtcdBackup` object alone.
- The key of BKP-022 names the namespace, the `Etcd` object, and the backup, so that a stored snapshot can be found
  without an `EtcdBackup` object.

What the later step needs:

- A way to name a stored snapshot by its storage and its key, with its checksum, where no `EtcdBackup` object
  exists: a field of the restore, or an `EtcdBackup` object that is created for an object that is already in the
  storage.
- The authorities, the service account key, and the keys of the encryption at rest of the earlier control plane,
  from the user or from a second object next to the snapshot, which would then need an encryption of its own.
  BKP-022 says that the Job writes one object, so that would be a revision.
- A rule that creates an `Etcd` object from a backup instead of empty, and what CLUSTER-061, CP-023, and the
  immutable `spec.etcdRef` and `spec.controlPlaneRef` say then.
- The case of BKP-051 `BackupOfAnotherObject` relaxed for that path only.

## What the encryption at rest needs

The owner decided that the data is encrypted in etcd by the API server, for all resources, in M6 before backups.
This plan does not specify it. Its experiment is #778. After it come a specification, which revises
`docs/specs/controlplane`, where "encryption of Secrets at rest" is out of scope today and "Secrets of the workload
cluster are not encrypted in the etcd cluster" is a known limitation, and an implementation. #748 depends on both.

What the three steps have to settle, as far as this specification can see it:

1. **The keys.** Where they are (Secrets of the management cluster, next to those of CP-010 to CP-017), who creates
   them, that they are not changed or deleted with anything else, and what the deletion of a `ControlPlane` object
   does to them.
2. **A cluster that exists.** Turning the encryption on writes nothing again by itself. The step says how the data
   is written again, how a user sees that nothing plain is left, and what an upgrade of the operator does to the
   clusters that exist (UPG-020, UPG-022).
3. **Several replicas of the API server.** While the configuration changes, a replica must be able to read what
   another one writes: the order of the roll for turning it on and for a rotation.
4. **The rotation of a key,** and when an old key may be removed.
5. **An `Etcd` object without a control plane** is not encrypted by anyone. The documentation says so.

What backups need from it in particular:

6. **A restore needs every key that the data of the backup was written with.** So a key may be removed only when no
   backup that is kept needs it. Either the rotation keeps old keys for as long as such a backup exists, or the user
   is told which backups become useless. `status.snapshot.encryptionKeys` of the backups (BKP-033) names them.
7. **A check before a restore.** With the names of BKP-033, a restore can be refused during its checks (BKP-051)
   when the control plane no longer has a key that the backup names. That is a new row of BKP-051, added by the
   specification of the encryption at rest.
8. **A report of the control plane:** whether the encryption is on, with which key it writes, and whether all data
   has been written again since. A backup can copy it, which says what BKP-033 cannot: that nothing in it is plain.
9. **What a snapshot holds after the data was written again.** A snapshot is the database file of etcd, with its
   history up to the last compaction and with pages that are free and not yet used again. Whether plain values from
   before are still in it, and whether a defragmentation of the members is needed to be rid of them, has to be
   looked at. The operator never defragments a member today.
10. **The restore of a backup from before the encryption, and of one written with an older key** (step 5 of #778),
    and what the API server does with restored data whose key is gone.
11. **The marker in a snapshot:** that the names of the provider and of the key can be read from a snapshot as
    BKP-033 assumes, for the provider that is chosen.

**Answered on 2026-12-29** by the revision of the specification of control planes for issue #794
([ADR 0021](../../adr/0021-encryption-of-the-data-in-etcd.md), CP-210 to CP-249), after the experiment of #778.
Items 1 to 5 and 8 to 11 are requirements and known limitations there. Two became requirements here, in the same
pull request:

- **Item 7** is the reason `EncryptionKeyMissing` of BKP-051. The experiment showed why readiness cannot stand in
  for it: after a restore of a snapshot whose key was gone, both API servers stayed ready while 425 of 449 rounds
  of requests failed.
- **Item 2** needed more than a report: BKP-094. A backup that is taken while the data of a cluster that exists
  is still being written again would hold plain values, BKP-033 could not show it, and a restore of it after
  `identity` is gone from the configuration gave lists that fail in the experiment. So no backup is taken until
  the control plane reports `DataEncrypted`, and a restore never has to bring `identity` back. Not taken, and
  **asked of the owner** on 2026-12-29 and declined on 2026-12-30 (decision 139 of the
  [plan of control planes](../controlplane/plan.md#decisions)): a mark in the backup and a restore that
  puts `identity` back, so that a cluster in which one object cannot be encrypted still gets backups. With the
  rule as written, `BackedUp` of the `Etcd` object says why none is taken (`DataNotEncrypted`, BKP-046).
- **Item 1:** the keys are in the Secret `encryption-config-<name>`, which belongs to the `Etcd` object and not to
  the `ControlPlane` object (CP-210, CP-239), so the backups of an etcd cluster stay usable when its control plane
  is deleted and created again, and BKP-051 checks the Secret also when no control plane exists.
- **Item 6** was CP-233 as it was then: a key stays for as long as a kept backup names it. The revision of
  2026-12-30, [below](#the-revision-of-issue-794), replaced that with the list of BKP-096. The note of BKP-033 now says what the
  experiment found about item 11: the scan of a snapshot finds every marker and also those of old revisions and
  free pages, so the list names too much and never too little.
- **Item 9:** plain copies stay in the database file until a defragmentation, which the operator does not do. A
  known limitation here and there.

The tests: BKP-051 and BKP-094 are envtest tests of the "Restore" and "Backup" groups, with a `ControlPlane`
object and its Secret, and BKP-094 is also seen in the end-to-end test of a backup, which waits for
`DataEncrypted` first.

## The revision of issue #794

On 2026-12-30 the owner decided that every backup carries a copy of the keys of the encryption at rest, wrapped
with a public recovery key of the user, and that backup settings without a recovery key are not accepted. The
decisions, with what was not taken and with what was checked of age, are decisions 141 to 156 of the
[plan of control planes](../controlplane/plan.md#decided-on-2026-12-30-for-the-revision-of-issue-794).
[ADR 0021](../../adr/0021-encryption-of-the-data-in-etcd.md) records them, and says which part of decision 5 of
ADR 0020 it replaces: "a backup holds the snapshot of etcd and nothing else". Decisions 13 and 17 of this plan
stay, with one change: the list of BKP-033 is for display, and BKP-096 is what a restore and the control plane
read.

**The design.**

- **The types.** `EtcdBackupSpec` of the settings gets `RecoveryKeys []string` (`listType=set`, 1 to 8 items, a
  pattern and a maximum length for each). `EtcdBackupStatus` gets `RequiredEncryptionKeys []string`, which is
  written as an empty list and never left out once it is recorded, and `RecoveryBundle` with the fields of
  BKP-097.
- **A package `recoverybundle`** builds the list of Secrets from the Secret of the keys, and encrypts it with
  `filippo.io/age` to recipients that `age.ParsePostQuantumRecipients` accepted. It has no reader: the operator
  never decrypts a bundle. Its unit tests decrypt with identities that the tests generate. The plain document
  lives in memory for the length of one call.
- **The `EtcdBackup` controller,** before it creates the Job: reads the Secret `encryption-config-<name>` from the
  API server; writes `status.requiredEncryptionKeys`; reads the Secret again and starts over when a key of the
  list is retired or gone
  ([why](../controlplane/plan.md#why-no-key-is-dropped-too-early)); encrypts the bundle from that second read;
  creates the Secret `backup-<uid>-recovery`; and creates the Job, whose Pod mounts `bundle.age`. A Secret
  `backup-<uid>-recovery` that exists is used as it is, so a restart encrypts no second bundle for a Job that
  runs. When the Job has succeeded, it reads the Secret of the keys once more for the rule on the write key
  (BKP-096), and only then sets `Complete`.
- **The program of the Job** uploads `bundle.age` first, as one part, reads it back, and reports its key, size,
  and checksum next to those of the snapshot. It has no code of age.
- **The schedule** (BKP-098) reads the same Secret: a key that is younger than the write key and that no complete
  backup names makes a scheduled backup due.
- **Removing a backup** (BKP-044) removes two objects, the bundle last, so that a snapshot is never in the
  storage without its keys because of the operator.

**The tests.**

| Requirements | Test | Notes |
|---|---|---|
| BKP-095 | envtest | Schema tests without a controller: no key, nine keys, the same key twice, a recipient of the earlier kind, an upper-case letter, 4,097 characters; and the same through a `Cluster` object. |
| BKP-096 | envtest | The list with keys in use and retired keys, without the Secret, with a Secret of a user, and with a Secret that changes between the two reads; a backup whose write key changes while the Job runs is failed. The fake of the Job succeeds on request. |
| BKP-097 | unit, envtest, Backup | Unit: the document, and a round trip with two generated identities, each alone. envtest: the Secret holds only what age wrote, the bundle is encrypted before the Job exists, a recovery key with a wrong checksum makes the backup wait, and no log line or event holds a byte of a key. "Backup": the bundle is read from the storage, decrypted with the identity of the test, and compared with the Secret of the cluster. |
| BKP-098 | envtest | On the fake clock: a key that is younger than the write key makes a backup due before the interval, once. |

**Not verified.** Nothing of this was run. What is said of age comes from its repository and its documentation.
The first step of the [order of work](../controlplane/plan.md#order-of-work-for-the-revision-of-issue-794) of the
encryption tries one round trip before any code depends on it.

**The order.** BKP-095 to BKP-098 are implemented with the first and second part of #748 (steps 4 and 5 of the
[order of work](#order-of-work)): the recovery keys with the types, the list and the bundle with the `EtcdBackup`
controller and the program of the Job, and BKP-098 with the schedule. The check of BKP-051 reads the list with
#749.

## What the other specifications need

This draft edits no other specification. These revisions have to be merged before the step that needs them.

### etcd clusters (`docs/specs/etcd`)

1. ETCD-155, ETCD-177, and ETCD-178: "except in a restore, as BKP-062 says".
2. ETCD-043 to ETCD-046: the phase `Restoring`, after `Deleting` (BKP-071).
3. ETCD-113: the conditions `BackedUp` and `Restoring` and their reasons, with a pointer to BKP-046 and BKP-071.
4. ETCD-111: the new parts of the status and who writes them.
5. ETCD-006: the defaults and rejections of BKP-001 to BKP-003 among those that hold while the operator is not
   running.
6. ETCD-060: `spec.backup` is not among the fields whose change replaces the members (BKP-005).
7. ETCD-142 and the requirements on an image: `etcdutl` is installed with `etcd` and `etcdctl` when a member is set
   up, and an image that contains etcd may contain `etcdutl`; a member that exists gets it only for a restore
   (BKP-063).
8. ETCD-032 and ETCD-035: nothing to change; BKP-061 relies on them for learners.
9. ETCD-154: a restore runs commands in the virtual machines of members, which a removal does not.
10. ETCD-198: whether certificates of members are replaced while the cluster is under restore. The draft leaves
    ETCD-193 as it is.
11. The API changes, the permission changes, and the known limitation "The operator makes no backup of etcd", which
    goes.
12. The preconditions: the storage, and room on the data disk.
13. ETCD-177: "except in a restore, as BKP-093 says" for the claim that is created again, the virtual machine that
    is created for it, and the file system that is created on a data disk without one. ETCD-173 and ETCD-174 get
    the same pointer: a member is set up in such a virtual machine without its etcd being started.
14. ETCD-175: in a restore, the peer URL of a member that comes back with another address is not changed in the
    member list of the cluster from before the restore, which may have no quorum; the member list of the new
    cluster has it (BKP-093).
15. The known limitation "A member whose data is lost ... is not removed from the member list and added again"
    stays for a cluster without a restore (#600), with a pointer to BKP-093 for a restore.

### Control planes (`docs/specs/controlplane`)

1. CP-020: "neither stops nor changes them because the `Etcd` object stops being ready", except for a restore
   (BKP-056).
2. CP-062 and CP-064: the reason `EtcdRestoring` and its place in the table (BKP-073).
3. CP-060 and CP-073: `status.readyReplicas` while the API servers are stopped.
4. The status fields of the Design above.
5. The encryption at rest, as [above](#what-the-encryption-at-rest-needs): it is a revision of its own, not part
   of the revision for restores.

### Node pools (`docs/specs/nodepool`)

1. NP-089: the label of BKP-080 and the deletion of BKP-083 among the writes into the workload cluster.
2. NP-081 and NP-085: a node of BKP-082 is not joined again.
3. NP-100 to NP-102: the node of BKP-082 next to the node whose virtual machine is lost.
4. The known limitation "`Node` objects carry no label that names their node pool", which goes.

### Clusters (`docs/specs/cluster`)

1. CLUSTER-021: the row `spec.backup` of the `Etcd` object (BKP-006), and the field in the API changes.
2. CLUSTER-071 and CLUSTER-072: the reason `EtcdRestoring` (BKP-074), and the table of what a user sees.
3. Out of scope and the known limitations on a lost `Etcd` object: a restore exists and does not bring a lost
   object back (BKP-075).

### Configuration, upgrades, and installation

1. CONF-003: the flag `--backup-image` (BKP-032).
2. UPG-050: the record of what an upgrade does names the label of BKP-080, which the first release with it writes
   to every node.
3. The installation specification: the manifests set `--backup-image`.

## How each requirement is tested

"Schema" is a test of the definitions in envtest, as the kinds have today. "envtest" runs the controllers with the
fakes: the fake storage, the fake `CommandRunner`, the fake etcd client, and a fake workload cluster. "Program" is
a unit test of the program of the Job against a fake etcd server and a fake storage in the same process. "Backup"
is an end-to-end test of #748 with an S3 server in the cluster of the tests. "Restore" is `TestClusterRestore` of
#750.

| Requirement | Test | Notes |
|---|---|---|
| BKP-001 to BKP-004 | Schema | A table of accepted and rejected objects. BKP-004 holds because the rules are in the schema. |
| BKP-005 | envtest, Backup | No new set, and the fake `CommandRunner` records no command. |
| BKP-006 | Schema, envtest | The field of the child, set and absent, and put back. |
| BKP-010, BKP-050 | Schema | |
| BKP-011, BKP-054 | envtest | A restart of the manager and a change of the `Etcd` object after the end. |
| BKP-020 | envtest | Each condition of the wait, one at a time. |
| BKP-021, BKP-022 | Program, Backup | "Backup" reads the stored object and runs `etcdutl snapshot status` on it. |
| BKP-023 | envtest | The Pod template of the Job, field by field. |
| BKP-024 | Program | Streams 1 GiB of generated data and compares the peak of the memory with that of 64 MiB. |
| BKP-025 | Program | A stream that is cut short, and a storage that returns other bytes. |
| BKP-026 to BKP-031 | envtest | The Job and its Pod are written by the test, with each termination message. |
| BKP-032 | envtest, and a test of the manifests | |
| BKP-033 | Program, Backup | "Program" with generated data that holds markers across the boundaries of parts. "Backup" with the cluster of the test, once it has encryption at rest. |
| BKP-040 to BKP-043 | envtest | With a clock that the test moves. |
| BKP-044, BKP-045 | envtest, Backup | The fake storage records every request. "Backup" deletes a backup and looks into the bucket. |
| BKP-046 | envtest | |
| BKP-051 | envtest | Each row; the fake `CommandRunner` and the fake storage record nothing. |
| BKP-052, BKP-053 | envtest, Restore | Each row of the table with the fakes. "Restore" first asks for a restore from a stored snapshot that the test has changed, and finds the cluster undisturbed. |
| BKP-055 to BKP-062 | envtest, Restore | The order of the commands and of the member changes in envtest; the result in "Restore". BKP-062 has a test in which the data is gone and no restore exists. |
| BKP-063 | envtest, Restore | The members of "Restore" have no `etcdutl` before it. |
| BKP-093 | envtest, Restore | envtest: the claims of all members gone, those of a majority gone, and data disks without a file system and with an empty one; the fake `CommandRunner` shows that no file system is created on a disk that has one and that no etcd starts before BKP-057. "Restore" deletes the claims and the virtual machines of all members before it asks for the restore. |
| BKP-064 | envtest | A restart of the manager after each step, and a virtual machine that is created again. The unpacked data lost before another member is added, the data of a member lost after two are promoted, and a member that does not answer, which does not begin again. |
| BKP-065 | Restore | Lists the data disk of every member. |
| BKP-066, BKP-067 | envtest | |
| BKP-068, BKP-069 | Restore | Watches the Pods of the API server and the time. |
| BKP-070 to BKP-075 | envtest, Restore | The conditions at every step. |
| BKP-076, BKP-077 | Restore | A client that kept a resource version and a kubeconfig from before the restore. |
| BKP-078, BKP-079 | Restore | BKP-079 also in envtest with a fake workload cluster that holds older objects. |
| BKP-080 | envtest, Restore | |
| BKP-081 | Restore | UIDs of the virtual machines and boot IDs of the nodes. |
| BKP-082, BKP-083 | envtest, Restore | "Restore" adds a node and removes one between the backup and the restore, as run 6 of #720. If D5 leaves no time for it in the shard, envtest alone claims them, and the plan of #750 says so. |
| BKP-084, BKP-085 | envtest, Restore | |
| BKP-086 | Restore | The objects of the exit criterion of M6d. |
| BKP-090 | The test with the stored objects of the previous release (#729) | |
| BKP-091, BKP-092 | envtest | |

Not verified automatically: that the user documentation says what a backup does not cover. The review of #751 and
the owner check it.

## Order of work

Each step is a pull request of its own and leaves the tests passing.

1. ADR 0020 is merged ([#747](https://github.com/kkohtaka/kubernetesimal/issues/747)).
2. This specification is merged as `approved`.
3. **The encryption at rest**, before any step of #748: its experiment
   ([#778](https://github.com/kkohtaka/kubernetesimal/issues/778)), its specification, and its implementation
   (decision 4). They are not part of this plan; [the list below](#what-the-encryption-at-rest-needs) says what
   backups need from them. In parallel, the revisions of
   [the other specifications](#what-the-other-specifications-need), each when its file has no other open revision:
   etcd clusters and configuration before step 4, clusters before step 5, control planes and node pools before
   step 7.
4. #748, first part: the types and the schema (BKP-001 to BKP-004, BKP-010), the program of the Job, the
   `EtcdBackup` controller, and the test "Backup" with a manual backup (BKP-011, BKP-020 to BKP-032).
5. #748, second part: the schedule, the retention, the removal from the storage, `BackedUp`, and
   `spec.etcd.backup` of a `Cluster` object (BKP-005, BKP-006, BKP-040 to BKP-046).
6. #749, first part: the label of BKP-080, which can be released before the rest and makes the backups that are
   taken from then on carry it.
7. #749, second part: the `EtcdRestore` kind, the checks, the preparation, and the replacement of the data, for an
   `Etcd` object without a control plane (BKP-050 to BKP-067, BKP-070 to BKP-072, BKP-093).
8. #749, third part: the control plane, the nodes, and the `Cluster` object (BKP-068, BKP-069, BKP-073 to BKP-086).
9. #750: `TestClusterRestore`, with the network plugin of the sample. The specification is set to `implemented`
   with the last step that claims a requirement.
10. #751: the user documentation.

## Not verified

Each of these is something that a requirement rests on and that #720 did not show. The step that implements the
requirement shows it first, and comes back to the specification when it does not hold.

| Not verified | Requirements that rest on it | Shown first by |
|---|---|---|
| A restore by the operator, not by hand | BKP-055 to BKP-069 | Step 7 |
| Writing the configuration of every member again, instead of keeping it and the original order | BKP-057 | Step 7 |
| A member whose virtual machine is created again during a restore | BKP-064 | Step 7 |
| A restore of a cluster whose data disks are gone or empty, and a restore that begins again | BKP-093, BKP-064 | Step 7 |
| **Encryption at rest.** What a snapshot of such a cluster holds, that its markers are found as BKP-033 says, and that it restores | BKP-033, BKP-059, BKP-076 | #778, then steps 4 and 9 |
| Bringing the snapshot from the storage into the member through the operator | BKP-052, BKP-053 | Step 7 |
| Reading the stored object back in the Job, and its time | BKP-025 | Step 4 |
| The API servers stopped by a Deployment of zero replicas, and the tunnel and the add-ons when they come back | BKP-056, BKP-068, BKP-079 | Step 8 |
| Replacing a node that has no `Node` object, and deleting a stale `Node` object | BKP-082, BKP-083 | Step 8 |
| **Cilium.** Nothing was tried. The agents keep state in objects of the workload cluster, which a restore puts back | BKP-081 to BKP-086 | Step 9 |
| **A real S3 service.** One server, SeaweedFS, in the same cluster | BKP-020 to BKP-025, BKP-044, BKP-052 | Not shown by any step: the tests use one server in the cluster of the tests |
| A database of real objects, a cluster under load, and a backup that is days old | BKP-059, BKP-060, BKP-086 | Not shown by any step |
| A database above 500 MB | BKP-024 by the program test only; BKP-069 not at all | |
| The cause of the panic of the API servers in run 1 of #720 | None: the API servers are stopped | |

## Risks

| Risk | What is done about it |
|---|---|
| Cilium does not take a restore as flannel did | Step 9 runs with Cilium. If nodes that match do not recover by themselves, decision 6 moves towards replacing every node, and the specification is revised before it is `implemented` |
| A key of the encryption at rest is removed while a backup needs it | `status.snapshot.encryptionKeys` names the keys of a backup; the specification of the encryption at rest says when a key may go and what a restore checks |
| A backup is taken before the data of a cluster that exists was written again, and holds plain data | The step of the encryption at rest says how a user sees that nothing plain is left; the documentation of #751 says to remove older backups afterwards |
| A user expects a backup to survive the loss of the management cluster | The specification, the record, and the documentation say that it does not, in their first paragraphs |
| The restore is the least exercised path of the operator | `TestClusterRestore` runs it for every pull request or every week (D5), and envtest restarts the operator after every step |
| The end-to-end tests of backups need an S3 server in the cluster of the tests, and time (D5) | One small server, as in #720. If the shard has no time, "Backup" and "Restore" are one test |
| A stale `Node` object is deleted that a user wanted | Only an object with the pool label of a pool that exists and without a node, once per restore |
| The operator stops while the API servers are stopped | The restore goes on when it starts again (BKP-064). The specification of upgrades says that nothing is repaired while no operator runs |
