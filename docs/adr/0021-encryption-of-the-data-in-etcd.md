# 0021. The API server encrypts the data in etcd, and every backup carries a wrapped copy of the keys

- Status: accepted
- Date: 2026-12-30

## Context

Everything that a workload cluster knows is in its etcd cluster (CP-022), and the API server of a `ControlPlane`
stores it there in plain form: the specification of control planes has "encryption of Secrets at rest" out of scope
and lists "Secrets of the workload cluster are not encrypted in the etcd cluster" as a known limitation. Whoever
reads a data disk of a member, the API of etcd, or a snapshot reads every Secret of the workload cluster.

[ADR 0020](0020-backups-of-etcd-and-restoring-a-cluster.md) made this a step of M6: the owner decided on 2026-12-29
that the API server encrypts what it writes to etcd (encryption at rest), for **all resources** and not only
Secrets, **in M6, before the backups** ([#748](https://github.com/kkohtaka/kubernetesimal/issues/748)), and that
**the writer of a backup does not encrypt it**, because a backup then holds ciphertext. That record did not decide
how the encryption works. This one does ([#794](https://github.com/kkohtaka/kubernetesimal/issues/794)).

### What the decision has to fit into

- **A control plane has several replicas of the API server, and each reads what the others write.** A replica that
  cannot read one object of a resource fails every list of that resource.
- **An upgrade of the operator changes the Pod template of a component at most once** (UPG-020 of the
  [specification of upgrades](../specs/upgrade/spec.md), which follows
  [ADR 0019](0019-in-place-upgrades-of-the-operator.md)), **and no request fails while the Pods of the API server
  are replaced** (UPG-022). The first supported release, the one that closes M5, has clusters with plain data.
- **The operator is one Pod with a memory limit of 256Mi**, shared by every cluster that it manages.
- **A backup holds the snapshot of etcd and nothing else** (decision 5 of ADR 0020), so the keys are not in it, and
  a restore needs every key that the data of the backup was written with. A backup names the keys whose marker its
  snapshot holds (BKP-033 of the [specification of backups](../specs/backup/spec.md)).
- **The management cluster is to run on itself** ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403),
  M7 and M8, [ADR 0006](0006-control-plane-as-pods-in-the-management-cluster.md)). Its own data is then in an etcd
  cluster that the operator manages, and the keys of that data are in a Secret of the same cluster: in the data
  that they encrypt. When such a cluster is lost, a backup that needs a Secret of the lost cluster restores
  nothing.
- **The operator never defragments a member**, and a large database is not known to be safe to defragment or even
  to roll the API servers over ([#795](https://github.com/kkohtaka/kubernetesimal/issues/795)).

### What the experiment found

The experiment of [#778](https://github.com/kkohtaka/kubernetesimal/issues/778) ran on 2026-12-29 in one throwaway
virtual machine, by hand, with the operator stopped: one member of etcd 3.7.5 (1 CPU, 1.9 GiB), a `ControlPlane` of
two replicas (v1.37.0), no node. Its full result is
[the comment on #778](https://github.com/kkohtaka/kubernetesimal/issues/778#issuecomment-8189761222). Most results
have one or two runs, so they are observations and not rates.

- **`secretbox` for `*.*` encrypted every resource that the cluster had,** custom resources and Events among them.
  Five keys of etcd that are no resources stayed plain: the leases of the API servers, the range of node ports, and
  the key of the compaction. The keys of etcd, and so the kinds, the namespaces, and the names of all objects, stay
  readable.
- **One rule kept requests from failing: every replica can read with a key before any replica writes with it.** When
  it was broken, reads of the object failed with status 500, lists of its resource failed, and lists of the resource
  in other namespaces failed with status 429 for as long as one replica lacked the key.
- **The order that worked for a cluster with plain data:** `identity` then the key; the key then `identity`; rewrite;
  check; the key alone. For a rotation: old then new; new then old; rewrite; check; new alone.
- **With `--encryption-provider-config-automatic-reload`, every step after the first is a change of the Secret.** A
  replica loaded a changed Secret 30 to 77 s after the change, two replicas 9 to 47 s apart. Each replica reports
  the SHA-256 of the file that it has loaded in a metric. No request failed in a whole rotation (0 of 8,656).
  Without the reload, each step is a rollout of the Deployment.
- **The reload has no check of its own.** A file that is not valid was not loaded, and the replicas kept the old
  one. A file that is valid and has the wrong key was loaded: the replica stayed ready, failed reads, and wrote with
  a key that the others could not read.
- **Readiness does not show a missing key.** After a restore of a snapshot whose key was gone, both API servers
  stayed ready while nearly every request failed. A restarted API server did not become ready.
- **A `StorageVersionMigration` per resource rewrote the data, except Events:** the two migrations of Events were
  still running after 70 minutes. A migration of 20,000 Secrets wrote 41 objects a second. A migration of 456 MB in
  objects of 100 kB doubled the database, and the compaction that followed took 81 s, during which requests timed
  out for about two minutes and the controller manager and the scheduler restarted.
- **A migration that succeeded does not show that nothing plain is left.** Reading every key of etcd and looking at
  how its value begins does: 0.05 to 0.7 s for 27 MB, 15.6 to 176 s for 480 MB.
- **Plain copies stay in the database file after the rewrite:** 12,817 of them in a snapshot, in old revisions and
  then in free pages. A compaction did not remove them, and a defragmentation did. The defragmentation of 500 MB in
  use was killed for lack of memory.
- **A scan of a snapshot file for the marker of a key reports too much, never too little,** for the same reason.
- **The cost of the encryption itself is about 20 µs for an object,** below what could be measured in a request, and
  the same for Secrets only and for all resources.

## Options

### 1. The provider, and where the keys are

- **(a) `secretbox`, with keys that the operator creates and keeps in a Secret of the management cluster.** It is
  the only provider with a key in the configuration that the documentation of Kubernetes neither discourages
  (`aescbc`) nor ties to a number of writes (`aesgcm`: 200,000, which the Leases of a cluster reach in days). It
  needs nothing outside the cluster. Whoever reads the Secrets of the namespace reads the keys, as they read the
  private keys of the authorities today.
- **(b) `kms` v2 from the start.** The documentation rates it strongest: the key never leaves a key service. It
  needs a plugin next to every replica of the API server and a key service that nothing in this project provides,
  and a choice of service for every user. It changes nothing about the order of the steps.
- **(c) A provider that the user chooses.** Two paths through every step and every test.

### 2. How a change of the configuration reaches the replicas

- **(a) The automatic reload.** One rollout adds the flags, and every later step changes the Secret only. UPG-020
  holds as it is written. Nothing but the writer of the Secret keeps a wrong step from being loaded.
- **(b) A rollout for every step.** A Pod with a key that cannot read the data does not become ready, so a wrong
  step stalls by itself. Turning the encryption on needs three rollouts, and every rotation three more, which
  UPG-020 does not allow, and each rollout takes about a minute for each replica.

### 3. A cluster that exists

- **(a) Every cluster is encrypted, also one that exists, after the upgrade of the operator, with no field that
  turns it off.** One state to specify and to test, and no cluster whose backups are plain because a field was
  left out. The upgrade rolls the API servers once and then rewrites the data in the background.
- **(b) Only when the user turns it on,** with a field of the `ControlPlane` kind. The user chooses the time of the
  rewrite. A cluster in which it is off has plain backups, against decision 4 of ADR 0020, and turning it off again
  would need the whole order in reverse.
- **(c) New clusters only.** The clusters of the first supported release would stay plain for good.

### 4. `identity` at the end

- **(a) It is removed once the check has passed.** A plain value in etcd is then an error and is not served: data
  that someone wrote to etcd past the API server is refused.
- **(b) It stays as the last provider.** A restore of a plain snapshot would need no further step.

### 5. Events

- **(a) Events are encrypted and rewritten like everything else.**
- **(b) Events stay plain,** with an `identity` entry for them before `*.*`. Their migration did not end, and they
  expire after an hour. An Event holds names and messages of the workload.

### 6. Who rewrites the data

- **(a) `StorageVersionMigration` objects in the workload cluster,** carried out by the controller manager. It is
  the documented way, and it needed no code in the experiment. Its pace cannot be set: it was the unpaced migration
  of 456 MB that led to two minutes of failed requests. The migrations of Events did not end, so a second way
  would be needed next to it. It depends on the API group `storagemigration.k8s.io` being served by the Kubernetes
  version of the cluster, and it adds objects to the workload cluster that a user sees and can delete.
- **(b) The operator itself,** with the administrator's kubeconfig: it lists every resource and sends each object
  an update that changes nothing, which the API server stores again only when the stored value was not written with
  the current key. The operator sets the pace, stops while the API server is not available, and needs one way for
  all resources. It costs a client of the workload cluster that discovers and lists every resource, and requests
  that pass through the operator.
- **(c) (a) for everything except Events, and (b) for Events.** Two ways, and the pace of the larger one unbound.

### 7. The rotation of a key

- **(a) Only when the user asks for it.** `secretbox` has no limit on the number of writes that the documentation
  names. A rotation costs a rewrite of all data.
- **(b) Also on a schedule.** A regular rewrite of all data, at a time that the user did not choose, of a database
  whose safe size is not known (#795). A key that leaked is of use for a bounded time, without anyone having to
  notice the leak.

And how long an old key is kept:

- **(a) Until no backup that is kept names it in the list of BKP-033,** the scan of its file. The scan also finds
  old revisions and free pages. With a rotation on a schedule and no defragmentation, every backup goes on naming
  every earlier key, and no key is ever dropped.
- **(b) Until no backup that is kept needs it, by a list that the operator records when the backup starts:** the
  keys that a value of the etcd cluster may have been written with at that moment.
- **(c) For a fixed time,** after which older backups cannot be restored.

### 8. Old copies in the database file

- **(a) The operator does not defragment.** A snapshot can hold plain copies from before the rewrite for as long as
  the member that it is taken from has not been defragmented by the user.
- **(b) The operator defragments every member after the rewrite, or before a snapshot.** It removes the copies.
  A defragmentation blocks a member while it runs and was killed for lack of memory with 500 MB in use.

### 9. Where a copy of the keys is, for when the management cluster is lost

The first draft of this record had the keys in the Secret and nowhere else, and left a copy to the user. The owner
did not accept that on 2026-12-30, because of a management cluster that runs on itself.

- **(a) A copy with every backup, encrypted to a public recovery key of the user.** The keys stay in the Secret,
  and a cluster needs nothing outside it to work. The copy is of use only to whoever has the private half of a
  recovery key, which the operator never sees. A backup is then enough to read its own data, together with one
  thing that the user keeps.
- **(b) `kms` v2 with an external key service.** No key is in the cluster or in a backup. The key service becomes
  what every cluster needs to start, also the management cluster after all its machines have stopped.
- **(c) Keys outside only: the user supplies the Secret.** Every user makes, keeps, and rotates keys by hand, and
  the operator cannot rotate on a schedule.

For (a), what the copy is encrypted with:

- **[age](https://age-encryption.org/v1), with the library `filippo.io/age`.** A small format with one purpose,
  public recipients, several recipients for one file, and a program that a user can decrypt with by hand.
- **A format of the operator's own,** or `gpg` with its key rings and its formats.

## Decision

The owner decided on 2026-12-29, before this record (ADR 0020, #794):

1. **All resources are encrypted** (`*.*`), in M6, before backups, and the writer of a backup does not encrypt it.

The owner decided on 2026-12-30, after the first draft of this record
([#794](https://github.com/kkohtaka/kubernetesimal/issues/794)):

2. **The provider is `secretbox`, the keys are in a Secret of the management cluster that the operator creates, and
   a copy of them, encrypted to a public recovery key of the user, is stored with every backup** (options 1 (a)
   and 9 (a)). No external key service. `kms` can be added later as another provider in the same order of steps.
3. **Every cluster is encrypted, also one that exists, after the upgrade of the operator, without a field that
   turns it off** (option 3 (a)).
4. **The key is rotated on a schedule: every 90 days by default, and the interval can be set from 7 to 365 days**
   (option 7 (b)). **No setting turns the rotation off.** One can be added later. If
   [#795](https://github.com/kkohtaka/kubernetesimal/issues/795) finds that rewriting a large database is not
   safe, this comes back to the owner.
5. **A public recovery key is required for backups.** In the owner's words, a backup that cannot be restored after
   the loss of the management cluster must not be made. Backup settings need at least one recovery key and may
   have several. An `Etcd` object without backup settings needs none, and its data is encrypted all the same.

Decided by the coordinator of the work on 2026-12-29, after the experiment:

6. **The automatic reload is on** (option 2 (a)). The operator changes the Secret one step at a time and goes on
   only when every replica reports the hash of the file that the operator wrote. A key is never used for writing
   before every replica can read with it.
7. **After the rewrite and the check, `identity` is taken out** (option 4 (a)), so that plain data is refused.
8. **Events are encrypted like everything else** (option 5 (a)).
9. **An old key is kept for as long as a backup that is kept needs it, by the exact list that the operator records
   when the backup starts** (option 7, keeping (b)). The first draft kept a key for as long as the scan of a
   backup's file names it. The coordinator replaced that on 2026-12-30, when the rotation came to be on a
   schedule. The scan is for display only.
10. **A restore compares the names of the keys of the backup with those of the Secret before it replaces data,**
   because readiness does not show a missing key.
11. **The operator does not defragment** (option 8 (a)).
12. **The keys live as long as the data, not as long as the `ControlPlane` object.** The Secret of the keys belongs
    to the `Etcd` object: it carries its name and its owner reference, the controller of the `ControlPlane` writes
    it, it stays when the `ControlPlane` object is deleted, and it goes with the `Etcd` object, whose data goes
    then too. The data of a deleted `ControlPlane` object stays in the etcd cluster (CP-092), and a `ControlPlane`
    object that is created for the same `Etcd` object serves it again. With keys that went with the `ControlPlane`
    object, that deletion would have lost the data and every stored backup for good.

Decided by the coordinator of the work on 2026-12-30, with the owner's answers:

13. **Every backup carries all the keys of the configuration of that moment, and a new key becomes the key that the
    API servers write with only after a complete backup holds it.** For an `Etcd` object without scheduled backups
    there is nothing to wait for. Where backups are scheduled and keep failing, the rotation waits, the API
    servers go on writing with the earlier key, and that is reported.
14. **This record replaces one part of decision 5 of ADR 0020:** "a backup holds the snapshot of etcd and nothing
    else ... and neither are the keys of the encryption at rest". A backup now holds a second object next to the
    snapshot, the recovery bundle, and the keys of the encryption at rest are in it, encrypted. The rest of that
    decision stands: the objects and the other Secrets of the management cluster are not in a backup, and the
    snapshot itself is stored as etcd gives it, not encrypted again (decision 4 of ADR 0020).
15. **The bundle is a list of Secrets with a version from the start.** In M6 it holds one Secret, the one with the
    keys of the encryption. M8 can add the authorities and the service account key without another format.
16. **A rotation at once is asked for with a field that holds a time:** a key that was created before it is
    rotated.
17. **The operator encrypts the bundle, and the Job of a backup never gets a key in plain form.** The Job has the
    credentials of the storage, and stays unable to read a value of the cluster.

Decided while this record was drafted:

18. **The operator rewrites the data itself, at a bounded pace** (option 6 (b)), and does not use
    `StorageVersionMigration`.
19. **The check is a read of every key of etcd by the operator,** at a bounded pace, and it alone decides whether
    a step that takes a way of reading away may be taken.
20. **The name of a key holds a part of the SHA-256 of the key.** A name is then never used for two keys, and a
    comparison of names, which is all that a restore and the operator can make, is a comparison of keys.
21. **The operator creates a key only for an etcd cluster that holds no encrypted value.** When the Secret of the
    keys is lost, the operator does not replace it: a new key could read nothing, and the replicas would load it.
22. **The bundle is encrypted with age, to post-quantum recipients only** (`age1pq1...`). See
    [What was checked of age](#what-was-checked-of-age). The earlier kind of recipient is not accepted: a bundle
    guards every Secret of a cluster for as long as a backup is kept, and one that is recorded today could be
    decrypted by whoever breaks X25519 later. The specification asks the owner to confirm this.
23. **The name of a key holds the time at which it was created,** so that the age of a key survives the loss of
    every status and comes back with a bundle.

The reasons, in the order of their weight:

1. **One rule carries every step: every replica can read with a key before any replica writes with it, and no way
   of reading is taken away before a check has shown that nothing needs it.** The experiment broke it on purpose
   and saw the failures, and kept it and saw none. Every other decision here is in service of it.
2. **The reload is what lets an upgrade keep its promise.** With it the upgrade rolls the API servers once
   (UPG-020), and a rotation replaces no Pod. Its missing check is replaced by the operator's: one step at a time,
   the hash of every replica before the next, and a validation of the file before it is written.
3. **The rewrite has to be paced, and only the operator can pace it.** The promise that no request fails (UPG-022)
   was broken once in the experiment, by a migration that wrote as fast as it could. A migration cannot be slowed
   down. The migrations of Events did not end, so the operator would have to rewrite a part itself in any case, and
   one way is easier to state and to test than two.
4. **A finished rewrite is not evidence, a read of etcd is.** An object that could not be updated, a replica that
   still wrote plain, and a restore of older data all leave values that only a read of etcd finds.
5. **A cluster whose keys are in the management cluster needs nothing that this project does not have.** The user
   gets no key to keep for the cluster to work, and loses nothing that the authorities do not already put in the
   same place. `kms` protects against a reader of the Secrets of the namespace, which nothing else in a control
   plane does today.
6. **No field means no plain cluster by oversight.** The specification of backups builds on "no release has
   backups without encryption".
7. **Keeping a key too long is safe, and removing it too early loses a backup. Keeping every key for good is
   neither:** with a rotation on a schedule the configuration would grow without end, so which keys a backup needs
   has to be known exactly, and only the operator knows it, at the moment the backup starts.
8. **A backup has to be enough, with one thing that the user keeps.** A copy of the keys that lies in the cluster
   it protects is lost with it. A copy in the storage, readable by whoever reads the bucket, would undo the
   encryption. A copy that only a private key of the user opens is neither, and that key does not change with a
   rotation, so the user keeps one thing once and not a new copy every 90 days.
9. **A key is written with only after a backup holds it,** because otherwise the loss of the management cluster
    in the hours after a rotation would lose every value that was written since, with backups that look complete.
10. **A rotation on a schedule limits what a leaked key is good for** without anyone noticing the leak, and it is
    the reason for the two decisions before this one: it must not need the user, and it must not lose a backup.
11. **A defragmentation is not known to be safe for a member of the size that the operator creates** (#795), and it
   is not needed for the encryption to work: it only removes old copies from a file.

**What the experiment confirms, and what it does not.** It confirms the order of the steps, the reload, the hash
that a replica reports, and the scan of etcd, for two replicas and one member of etcd, done by hand. It did not try
the rewrite by updates that change nothing other than with `kubectl replace`, the pace that this record sets, or
what is listed under [Not verified](#not-verified).

### What was checked of age

Checked on 2026-12-30 in the repository of the project, [FiloSottile/age](https://github.com/FiloSottile/age), and
in the documentation of its Go package. Nothing was run.

- **State and license.** BSD-3-Clause. The repository is maintained and not archived. The latest release is
  [v1.4.0](https://github.com/FiloSottile/age/releases/tag/v1.4.0) of 2026-12-01. Its `go.mod` asks for Go 1.25 and
  brings `filippo.io/edwards25519`, `filippo.io/hpke`, `filippo.io/nistec`, and `golang.org/x/crypto`, `x/sys`,
  and `x/term`. The format is specified apart from the program ([age-encryption.org/v1](https://age-encryption.org/v1)).
- **Post-quantum recipients.** [v1.3.0](https://github.com/FiloSottile/age/releases/tag/v1.3.0) of 2025-12-27
  added native ones: HPKE with a hybrid of ML-KEM-768 and X25519, recipients that begin with `age1pq1` and are
  about 1,960 characters long, and identities that begin with `AGE-SECRET-KEY-PQ-1`. In v1.4.0, `age-keygen` makes
  such keys by default, the program warns about the earlier kind, the functions of the library for the earlier
  kind are deprecated, and `ParsePostQuantumRecipients` "returns an error if any of the recipients is not
  post-quantum". The README says that "future versions of age will block encrypting with legacy non-PQ keys"
  ([age-encryption.org/pq-warning](https://age-encryption.org/pq-warning)).
- **Several recipients.** The README: "Files can be encrypted to multiple recipients ... Every recipient will be
  able to decrypt the file." The documentation of `age.Encrypt`: "Encrypt encrypts a file to one or more
  recipients. Every recipient will be able to decrypt the file." v1.3.2 refuses a header of more than 2 MiB or
  1,024 recipients.

So the library is suitable, and it is a new dependency of the operator.

## Consequences

- **The specification of control planes is revised** ([#794](https://github.com/kkohtaka/kubernetesimal/issues/794)):
  the Secret and its contents, the steps for a new cluster, for one that exists, and for a rotation, the rewrite and
  the check and their pace, what is reported, and what happens when the Secret is lost. This record does not specify
  them.
- **The first release with it rolls the Pods of the API server of every control plane once,** and then rewrites
  every object of every workload cluster once. Every watcher of the workload cluster sees each object change once.
- **The time until a cluster is encrypted grows with its data,** because the pace is bounded: minutes for a small
  cluster, about an hour for 20,000 objects or for some hundred megabytes. It is reported on its own, apart from
  whether the cluster is ready, and an upgrade does not wait for it.
- **The operator reaches each Pod of an API server at its own address,** to read the hash that it reports, and
  reads the data of the etcd cluster of a control plane, with the certificate that the API server uses. Both are
  new. Neither needs a new permission in the management cluster.
- **The keys become what a cluster cannot be without.** A cluster whose Secret of the keys is lost has lost its
  data, unless a bundle brings the Secret back: a new key helps nothing. The operator does not bring it back by
  itself. A user decrypts the bundle of a backup with a private recovery key and creates the Secret from it, and
  the user documentation has to say how ([#751](https://github.com/kkohtaka/kubernetesimal/issues/751)).
- **The user has one thing to keep: a private recovery key.** Whoever loses every private recovery key, and then
  the management cluster, has lost the data. Nothing checks that the user has the private half of a key that the
  backup settings name. Whoever has a private recovery key and can read the bucket reads every Secret of the
  workload cluster, and so does whoever may change the backup settings, from the next backup on.
- **Backup settings without a recovery key are not accepted,** which is one more thing to do before the first
  backup, and the recovery key is a string of about 2,000 characters in a manifest.
- **The operator depends on `filippo.io/age`,** and what a user decrypts with is the `age` program, version 1.3.0
  or later.
- **Every 90 days, every object of every workload cluster is written once.** It is the rewrite of the first
  release, again and for good, at a time that the operator chooses, and it cannot be turned off. Its pace is
  bounded and its total is not (#795).
- **A rotation depends on backups where they are scheduled.** While they fail, the key is not rotated.
- **The backups and the encryption know of each other.** A backup reads the Secret of the keys and records what it
  needs, the control plane reads the backups before it drops a key, and a backup is taken ahead of its schedule
  for a new key.
- **A backup is still not enough to bring a cluster back without the management cluster.** With the bundle, its
  data can be read, by hand. The authorities, the service account key, and the SSH keys are not in the bundle of
  M6, and the operator restores only into the objects of a management cluster that is there (ADR 0020). Restoring a
  management cluster that runs on itself as a whole, and starting one again after all its machines have stopped,
  when its API server would have to read its keys from an API that is not running, are M8
  ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)).
- **Deleting a `ControlPlane` object keeps the keys, and deleting the `Etcd` object removes them.** A new
  `ControlPlane` object for the same `Etcd` object reads the data again. It still gets new authorities and a new
  service account key, which nothing in that data matches. After the `Etcd` object is gone, the snapshots that
  stay in the storage can be read only with a private recovery key, by hand.
- **The Secret of the keys is the first object that one layer writes and another owns:** the controller of the
  `ControlPlane` creates and changes a Secret whose owner is the `Etcd` object.
- **A key that a kept backup needs stays in the Secret:** with scheduled backups until the backups from before the
  end of the rewrite are gone, and for good where a manual backup is never deleted.
- **Plain copies from before the rewrite stay in the database files of the members, on their data disks, and in
  snapshots,** until the user defragments the members. Nothing in the API shows it. The user documentation says
  how to be rid of them.
- **What is not encrypted stays so, in etcd and in a backup:** the names, the namespaces, the kinds, the sizes, and
  the times of change of all objects, the five keys of etcd that are no resources, the objects of an aggregated API server, which stores
  them itself, and the data of an `Etcd` object without a control plane.
- **Whoever may write the Secret of the keys can make every replica load another configuration within about a
  minute,** without a rollout. The Secret needs the care that the authorities need.
- **The specification of backups gets** the recovery keys, the bundle, the list of the keys that a backup needs, a
  check of that list before a restore, and the rule that no backup is taken while plain values are still served.
- **A later `kms` provider, a setting that turns the rotation off, more Secrets in the bundle, and a
  defragmentation by the operator** are each a revision that fits into the same steps.

### Not verified

The experiment did not cover the following, and the decision does not rest on them. The specification keeps them
apart from what it promises.

- **Three members of etcd:** the rewrite, the check, and the compaction with a leader and followers.
- **A cluster with nodes:** what kubelets, kube-proxy, Cilium, and the tunnel see while every object is written
  once and while the steps change, and whether the migration of Events fails in a cluster with nodes too.
- **Cilium,** and with it custom resources that a controller of the workload cluster writes all the time.
- **The steps carried out by the operator.** Everything was done by hand with the operator stopped.
- **A replica that restarts, is replaced, or is added in the middle of a step,** and a kubelet that is slow to bring
  a changed Secret into a Pod.
- **An update that changes nothing as the way to rewrite,** other than `kubectl replace` of whole objects, and the
  pace of the rewrite and of the check that the specification sets.
- **An object that cannot be updated,** such as one that an admission webhook of the workload cluster rejects.
- **Aggregated APIs, and `kms`.**
- **A rotation on a schedule,** and one that waits for a backup. The experiment rotated a key once, by hand.
- **Anything of the recovery bundle:** encrypting with the library, decrypting with the program, and the way back
  to a Secret that a control plane takes over.
- **A database of typical objects above 27 MB.** The larger runs used values of 100 kB, once each, on a member with
  one CPU and 1.9 GiB.
