---
status: approved
---

# Backing up etcd and restoring a cluster

## Purpose

Everything that a workload cluster knows is in its etcd cluster. Someone who runs a cluster with kubernetesimal can
lose that data although the members replicate it and keep it on data disks: the disks are lost, data is deleted by
mistake, or it is corrupted. This specification lets a user have the operator write backups of the etcd cluster to
object storage, and bring the cluster back to the state of one of them, also when the data disks of all its members
are gone or empty (BKP-093). It says what a user can rely on, and, as
plainly, what a backup does not cover.

It is step BK2 of milestone M6d ([#599](https://github.com/kkohtaka/kubernetesimal/issues/599), tracked in
[#716](https://github.com/kkohtaka/kubernetesimal/issues/716)).

## Scope

- The field `spec.backup` of the `Etcd` kind, and `spec.etcd.backup` of the `Cluster` kind, which say where backups
  go, how often one is taken, and how many are kept.
- The new kind `EtcdBackup`: one object is one backup.
- The new kind `EtcdRestore`: one object is one restore of an etcd cluster from a backup.
- What the `Etcd`, `ControlPlane`, `NodePool`, and `Cluster` objects of the cluster do and report while and after
  their etcd cluster is restored.

In this specification, the **management cluster** is the cluster the operator runs in, and the **workload cluster**
is the cluster whose API server keeps its objects in the etcd cluster.

### Out of scope

- **Restoring when the objects of the management cluster are gone.** A restore goes into the `Etcd` object that the
  backup was taken from, which has to exist with its Secrets
  ([ADR 0020](../../adr/0020-backups-of-etcd-and-restoring-a-cluster.md)). Creating a cluster from a backup, and with
  it surviving the loss of the management cluster, is a later step.
- **A lost `Etcd` object.** An `Etcd` object that was deleted is not created again, with or without a backup
  (CLUSTER-061 is not changed).
- **Backing up anything but the data of etcd.** The objects and the Secrets of the management cluster are not in a
  backup, see [What a backup holds](#what-a-backup-holds-and-what-it-does-not).
- **A PersistentVolumeClaim, or any storage other than S3-compatible object storage,** as a place for backups.
- **Restoring a part of a backup:** single objects, a namespace, or a point in time between two backups.
- **Restoring a cluster without data disks,** and a cluster of an etcd version below 3.6.0.
- **Repairing a single member that lost its data** while the others have theirs. That is
  [#600](https://github.com/kkohtaka/kubernetesimal/issues/600), and it needs no backup.
- **Encryption of the snapshot.** The operator does not encrypt a snapshot. The owner decided that the data is
  encrypted where it is, in etcd, by the API server (encryption at rest), for all resources. That is specified in
  the [specification of control planes](../controlplane/spec.md) (CP-210 to CP-249). What the operator encrypts is
  the recovery bundle, the copy of the keys that goes with every backup (BKP-097).
  [What can be read in a backup](#what-can-be-read-in-a-backup) says what follows.
- **Restoring without the management cluster.** A backup holds what is needed to read its data after the
  management cluster is lost, for whoever has a recovery key. The operator does not carry out such a restore: see
  [Known limitations](#known-limitations).
- **Everything under [Known limitations](#known-limitations).**

## Background

[ADR 0020](../../adr/0020-backups-of-etcd-and-restoring-a-cluster.md) records the decisions that this specification
builds on, with the options that were not taken: backups go to S3-compatible object storage; a cluster is restored
into the object of the same name only; a Job takes the snapshot; the writer of a backup does not encrypt it,
because the data is to be encrypted in etcd by the API server; a backup holds the snapshot of etcd and nothing else;
and a restore always raises the revision of etcd and stops the API servers while the data is replaced.
[ADR 0021](../../adr/0021-encryption-of-the-data-in-etcd.md) replaces one part of that: a backup also holds the
recovery bundle, a copy of the keys of the encryption at rest that only the holder of a recovery key can read.

The experiment of [#720](https://github.com/kkohtaka/kubernetesimal/issues/720) restored one cluster seven times by
hand. What it showed, what it did not try, and which requirements rest on which, is in the
[plan](plan.md#what-the-experiment-found) and under [What was not verified](#what-was-not-verified).

### What a backup holds and what it does not

This table is a summary, not a requirement.

| | Where it is | In a backup |
|---|---|---|
| Every object of the workload cluster, its Secrets and the tokens of its service accounts among them | etcd | Yes |
| The `Cluster`, `Etcd`, `ControlPlane`, and `NodePool` objects, and the `EtcdBackup` and `EtcdRestore` objects | The management cluster | No |
| The authority of etcd and its certificates (`ca-<name>`, `api-client-<name>`, the certificates of the members) | Secrets of the management cluster | No |
| The authorities of the control plane, the service account key, and the kubeconfigs (`<name>-ca`, `<name>-proxy`, `<name>-sa`, `<name>-kubeconfig`, and the others of CP-010 to CP-017) | Secrets of the management cluster | No |
| The SSH keys of the members and of the nodes | Secrets of the management cluster | No |
| The credentials of the storage | A Secret of the user in the management cluster | No |
| The keys with which the API server encrypts data in etcd | A Secret of the management cluster (`encryption-config-<name>`, CP-210) | Yes, in the recovery bundle, readable only with a recovery key of the user (BKP-097) |
| The private recovery keys | With the user, and nowhere in a cluster | No |
| What is on the disks of the nodes: images, logs, and the volumes of Pods | The nodes and their storage | No |

A restore by the operator therefore needs the management cluster as it is: the objects and the Secrets of the rows
that say "the management cluster" have to exist, unchanged. What a user keeps outside the management cluster is
the private recovery keys. With one of them and the storage, the data of a backup can be read without the
management cluster, by hand: this specification gives no procedure of the operator for it
([Known limitations](#known-limitations)).

### What can be read in a backup

This is a summary of what follows from the decision on encryption, not a requirement. The operator stores the
snapshot as etcd gives it (BKP-022), so whoever can read the bucket reads what etcd holds.

- **Without encryption at rest, a backup is plain.** Every object of the workload cluster can be read in it, its
  Secrets among them. The operator has no encryption at rest today. The owner decided that it comes in M6 before
  backups are implemented, so no release is to have backups without it. An `Etcd` object without a control plane
  stays plain also then: nobody encrypts its data.
- **With encryption at rest, a backup holds the objects as ciphertext.** The owner decided that all resources are
  encrypted, not only Secrets.
- **The names and the namespaces of objects stay readable.** They are part of the keys of etcd, which the API
  server does not encrypt, also for the encrypted resources.
- **Data that was written before the encryption was turned on is plain** in etcd, and in a backup, until it is
  written again. A snapshot is the database file of etcd, so a value that was replaced may still be in it for some
  time.
- **The kinds of objects stay readable too,** and how many objects of each kind a namespace has, and how large
  each is: all of it is in the keys of etcd or follows from them.
- **The keys of the encryption at rest are in a Secret of the management cluster, and every backup has a copy of
  them in its recovery bundle** (BKP-097). The bundle is encrypted to the recovery keys of the backup settings, so
  whoever can read the bucket and has no private recovery key reads neither the keys nor the values. Whoever has a
  private recovery key and can read the bucket reads everything.
- **A restore needs every key that the data of the backup was written with.** Each backup records them when it
  starts (BKP-096), and the control plane keeps a key for as long as a backup that is kept needs it (CP-233).
- **What a user can see of this:** `status.requiredEncryptionKeys` of a backup names the keys that a restore of it
  needs, and an empty list means that the backup is plain. `status.snapshot.encryptionKeys` lists the names that
  appear in the file, which may be more (BKP-033). No backup of an etcd cluster with a control plane is taken
  before the control plane reports that its data is encrypted (BKP-094).

### What a backup and a restore need from their environment

These are preconditions, not requirements. When one does not hold, the behavior is unspecified, unless a requirement
says what is reported.

- Everything that the specifications of the layers list as their preconditions.
- The storage implements the S3 API as far as the operator uses it: multipart uploads, reading an object, reading
  the size of an object, and deleting an object, with requests that are signed with an access key (Signature
  Version 4). The Pods of the namespace of the `Etcd` object and the Pod of the operator reach its endpoint.
- The bucket exists, and the access key may write, read, and delete objects in it under the prefix. The operator
  creates no bucket.
- The storage keeps an object until it is deleted. A rule of the bucket that removes objects by itself removes
  backups without the operator knowing.
- Every member of the etcd cluster has a data disk with room for the snapshot and for the restored data next to the
  data that it holds. For a restore, a data disk that is gone or empty is made ready again (BKP-093), which needs
  the Kubernetes cluster to provision a volume as it did when the member was created.
- Unless the image of the members contains `etcdutl` of the version of `spec.version`, the member that is restored
  can download the release archive of etcd, as the etcd specification says of a member that is set up (ETCD-142).

### Terms

- The **backup settings** of an `Etcd` object are its `spec.backup`.
- The **storage** of an `Etcd` object is the bucket that its backup settings name, at their endpoint.
- A **backup** is one `EtcdBackup` object. Its **etcd cluster** is the one of the `Etcd` object that
  `spec.etcdRef` names, in the namespace of the `EtcdBackup` object.
- A **scheduled backup** is a backup that the operator created for the interval of the backup settings: it is owned
  by the `Etcd` object, through an owner reference with `controller: true`. Every other backup is a **manual
  backup**, whoever created it.
- The **snapshot** of a backup is the file that etcd gives for a snapshot of its whole keyspace, with the integrity
  hash at its end, as `etcdctl snapshot save` writes it.
- The **stored snapshot** of a backup is the object in the storage that holds the snapshot, and its **key** is the
  name of that object in the bucket.
- A backup or a restore **has ended** when its condition `Complete` or its condition `Failed` is `True`. It is
  **complete** in the first case and **failed** in the second.
- A **restore** is one `EtcdRestore` object. Its etcd cluster is the one of the `Etcd` object that `spec.etcdRef`
  names, and its backup is the `EtcdBackup` object that `spec.backupRef` names, both in its namespace.
- The **control planes of an etcd cluster** are the `ControlPlane` objects in the namespace of the `Etcd` object
  whose `spec.etcdRef` names it.
- The **preparation** of a restore is everything that it does before it changes anything that a client of the
  cluster can notice (BKP-052).
- A restore **replaces the data** from the moment at which the operator stops etcd in the first member. Until that
  moment the data of every member is as it was.
- An etcd cluster is **under restore** from the moment at which a restore asks its control planes to stop their API
  servers (BKP-056) until that restore has ended.
- A node **matches the restored state** when it had joined before the restore replaced the data and a `Node` object
  with its name exists in the workload cluster once the API server answers again.
- The **pool label** of a `Node` object is its label `kubernetesimal.kkohtaka.org/node-pool` (BKP-080).

### What a user sees when something is wrong

This table is a summary of the requirements, not a requirement.

| What is wrong | What shows it | What the user does |
|---|---|---|
| The backup settings break a rule of the schema | The API server rejects the object and names the field (BKP-001 to BKP-004) | Correct the manifest. |
| The Secret with the credentials of the storage is missing | The backup waits: `Complete` is `False` with `CredentialsNotFound` (BKP-027) | Create the Secret. The backup goes on within one minute. |
| The storage refuses or cannot be reached | The backup is `Failed` with `UploadFailed`, and its message has the error. The `Etcd` object has `BackedUp` `False` with `BackupFailed` and a `Warning` event (BKP-027, BKP-029, BKP-046) | Correct the settings or the storage. The next scheduled backup is taken ten minutes later. |
| The data of the cluster is not encrypted yet, or an object cannot be encrypted | `BackedUp` of the `Etcd` object is `False` with `DataNotEncrypted`, the backup waits with the same reason, and a `Warning` event after ten minutes (BKP-046, BKP-094) | Read the condition `DataEncrypted` of the `ControlPlane` object, which names what is left, and remove the cause. |
| A recovery key of the backup settings is not one that the bundle can be encrypted to | The backup waits: `Complete` is `False` with `RecoveryKeyInvalid`, and `BackedUp` of the `Etcd` object says the same (BKP-027, BKP-046) | Correct the key in the backup settings. The backup goes on within one minute. |
| The management cluster, or the Secret with the keys of the encryption, is lost | Nothing in the cluster shows it | Decrypt the recovery bundle of a backup with a private recovery key (BKP-097). [Known limitations](#known-limitations) says what the operator does with it and what it does not. |
| No backup was taken for too long | `BackedUp` of the `Etcd` object is `False` with `BackupOverdue` (BKP-046) | Read the conditions of the latest `EtcdBackup` objects and of the `Etcd` object. |
| A restore is asked for that cannot work | The restore is `Failed` within one minute, with a reason of BKP-051. Nothing was changed | Read the reason, and create another `EtcdRestore` object. |
| The backup cannot be fetched or unpacked | The restore is `Failed` with a reason of BKP-052. The cluster was not disturbed | As above. |
| A step fails after the data began to be replaced | The restore stays in progress, and the message of `Complete` names the step and the error. The API servers stay stopped (BKP-064) | Remove the cause. The operator tries again by itself. |
| A node could start no Pod after a restore | It does not happen: a node that does not match the restored state is replaced (BKP-082) | Nothing. |

## Requirements

Unless a requirement says otherwise, "the cluster" is the etcd cluster of one `Etcd` object named `<name>`, all
objects are in the namespace of that object, in the management cluster, and "within one minute" bounds hold while
the operator runs and the API server of the management cluster accepts its writes.

### The backup settings

- **BKP-001**: An `Etcd` object may be created with or without `spec.backup`. Creating or updating an `Etcd` object
  is rejected when `spec.backup` is set and `s3.endpoint` is missing or is not a URL of the form
  `https://<host>[:<port>]` or `http://<host>[:<port>]` without a path, a query, or user information, or is longer
  than 253 characters; when `s3.bucket` is missing or is not 3 to 63 characters of lower-case letters, digits, dots,
  and hyphens that begin and end with a letter or a digit; when `s3.prefix` is set and is empty, is longer than 256
  characters, begins or ends with `/`, or holds a character other than letters, digits, `-`, `_`, `.`, and `/`; when
  `s3.region` is set and is empty or longer than 63 characters; or when `s3.credentialsSecretRef.name` is missing or
  empty. The error names the field. An object without `s3.region` gets `us-east-1`.
- **BKP-002**: `spec.backup.interval` is optional. Creating or updating an `Etcd` object is rejected when it is set
  and is not a duration in the format of Go's `time.ParseDuration` such as `6h` or `30m`, is less than five minutes,
  or is more than 720 hours. `spec.backup.keep` gets the default 7, and a value less than 1 or greater than 100 is
  rejected. The error names the field.
- **BKP-003**: Creating or updating an `Etcd` object is rejected when `spec.backup` is set and `spec.version` is
  lower than `3.6.0`, when `spec.backup` is set and `spec.dataDisk` is not, and when `spec.backup.interval` is set
  and the name of the object is longer than 237 characters. The error names `spec.backup`, or
  `spec.backup.interval` in the last case, and says which of them it is.
- **BKP-004**: The default of BKP-001 and BKP-002 and the rejections of BKP-001 to BKP-003 also apply while the
  operator is not running.
- **BKP-005**: An update may set, change, and remove `spec.backup` at any time, to any value that BKP-001 to
  BKP-003 accept. No member is added, removed, or replaced, no virtual machine is created again, no command is run
  in the virtual machine of a member, and no etcd is restarted because of it.
- **BKP-006**: A `Cluster` object may set `spec.etcd.backup`, with the fields, the defaults, and the rules of
  BKP-001 and BKP-002 and the rule of BKP-003 that `spec.etcd.dataDisk` and a `spec.etcd.version` of `3.6.0` or
  higher are required with it, and the rule of BKP-095. Its `Etcd` object has that value as `spec.backup`, or no `spec.backup` when the
  `Cluster` object sets none: the field is one that the `Cluster` object sets, as CLUSTER-021, CLUSTER-030, and
  CLUSTER-040 say of the others.

### The API of a backup

- **BKP-010**: Creating an `EtcdBackup` object is rejected when `spec.etcdRef.name` is missing or empty. Updating an
  `EtcdBackup` object is rejected when it changes `spec`. The error names the field. This also applies while the
  operator is not running.
- **BKP-011**: A backup acts once. A backup that has ended is not taken again, whatever changes afterwards: the
  operator restarts or is upgraded, the `Etcd` object or its backup settings change, or the same manifest is applied
  again. Its `status.snapshot` and its conditions `Complete` and `Failed` do not change any more.

### Taking a backup

- **BKP-020**: For a backup that has not ended, the operator creates one Job, named `backup-<uid>` where `<uid>` is
  the `metadata.uid` of the `EtcdBackup` object, owned by the `EtcdBackup` object, within one minute after all of
  this holds: the `Etcd` object exists and is not being deleted, has backup settings, and has the condition `Ready`
  with the status `True`; the cluster is not under restore; the Secret that `s3.credentialsSecretRef` names has the
  keys `accessKeyID` and `secretAccessKey`; the data is encrypted as BKP-094 says; the keys that the backup needs
  are recorded (BKP-096) and its recovery bundle is made (BKP-097); and no other backup of the same
  `Etcd` object that was created earlier has a Job and has not ended. While one of them does not hold, the backup waits, with the reason that BKP-027
  gives, for as long as it takes.
- **BKP-021**: The Job takes a snapshot through the API of etcd, from one ready member that it reaches through the
  cluster Service, with the client certificate of the `Etcd` object, accepting only a server that ETCD-017
  describes. A key that was written to the cluster before the `EtcdBackup` object was created is in the snapshot.
- **BKP-022**: The Job writes the snapshot to the storage as one object with the key
  `<prefix>/<namespace>/<name>/<backup>.snapshot`, where `<backup>` is the name of the `EtcdBackup` object and
  `<prefix>/` is left out when the backup settings have no prefix. The stored snapshot is the snapshot, byte for
  byte: the Job neither encrypts nor compresses nor changes it, and `etcdutl snapshot status` of the version of
  `spec.version` accepts the object as it is read from the storage. The Job writes no other object to the storage
  than this one and the recovery bundle of BKP-097, and sends the snapshot nowhere else.
- **BKP-023**: The Pod of the Job gets, as files, the `tls.crt` and `tls.key` of the Secret `api-client-<name>`,
  the `tls.crt` of the Secret `ca-<name>`, and the keys `accessKeyID`, `secretAccessKey`, and, where it has one,
  `ca.crt` of the Secret of the credentials, and the encrypted recovery bundle (BKP-097). It gets no other key of
  these Secrets, no other Secret, and no token of a service account: neither the private key of an authority, nor an
  SSH key, nor a key of the API server in a form that it can read. Its
  container does not run as `root`, cannot gain privileges, has a root file system that it cannot write to, and has
  a memory limit of 256Mi. The operator creates no ServiceAccount, Role, or RoleBinding for it.
- **BKP-024**: The memory that a backup needs does not grow with the database. The Job uploads the stored snapshot
  in parts of 16 MiB, and holds no more than 64 MiB of the snapshot in memory at any time: a backup of a database of
  1 GiB completes within the memory limit of BKP-023.
- **BKP-025**: A backup is complete only after it was checked that it can be read back. The Job checks that the
  snapshot that etcd sent is whole, by the integrity hash at its end, before the upload is finished. After the
  upload, it reads the stored snapshot back from the storage, from the first byte to the last, and compares its size
  and its SHA-256 checksum with what it sent. When one of the checks fails, the backup is failed, with the reason
  `VerificationFailed`.
- **BKP-026**: When a backup is complete, `status.snapshot` has the `key` of the stored snapshot, its `size` in
  bytes, its `sha256` checksum in lower-case hexadecimal digits, the `revision` of etcd at which the snapshot was
  taken, and the `etcdVersion` of the member that it was taken from. From the creation of the Job on, `status.etcdUID`
  is the `metadata.uid` of the `Etcd` object, `status.storage` has the `endpoint`, the `region`, the `bucket`, and
  the `prefix` that the backup settings had, `status.jobRef.name` names the Job, and `status.startTime` is the time
  at which the Job was created. `status.completionTime` is the time at which the backup ended.
- **BKP-027**: The conditions `Complete` and `Failed` of an `EtcdBackup` object have the form that ETCD-112 gives
  the conditions of an `Etcd` object. Their `status` and `reason` are those of the first case of this table, from
  the top, that applies. An `EtcdBackup` object has both conditions within one minute after it is created.

  | Condition | Status | Reason | Case |
  |---|---|---|---|
  | `Complete` | `True` | `SnapshotStored` | The checks of BKP-025 passed. |
  | `Complete` | `False` | `Failed` | The backup is failed. |
  | `Complete` | `False` | `EtcdNotFound` | The `Etcd` object does not exist. |
  | `Complete` | `False` | `BackupNotConfigured` | The `Etcd` object has no backup settings. |
  | `Complete` | `False` | `RestoreInProgress` | The cluster is under restore. |
  | `Complete` | `False` | `EtcdNotReady` | The condition `Ready` of the `Etcd` object is not `True`. |
  | `Complete` | `False` | `CredentialsNotFound` | The Secret of the credentials does not exist, or lacks a key. The message names the Secret and the key. |
  | `Complete` | `False` | `DataNotEncrypted` | BKP-094. The message names the `ControlPlane` object and the reason of its condition `DataEncrypted`. |
  | `Complete` | `False` | `EncryptionConfigurationInvalid` | The Secret `encryption-config-<name>` exists and the keys that the backup needs cannot be read from it (BKP-096). |
  | `Complete` | `False` | `RecoveryKeyInvalid` | The recovery bundle cannot be encrypted to a recovery key of the backup settings (BKP-097). The message says which entry of the list it is, and holds no part of the bundle. |
  | `Complete` | `False` | `WaitingForAnotherBackup` | An earlier backup of the same `Etcd` object has not ended. The message names it. |
  | `Complete` | `False` | `Running` | The Job exists and has not ended. |
  | `Failed` | `True` | `EtcdDeleted` | The `Etcd` object began to be deleted, or was replaced by another object of its name, after the Job was created. |
  | `Failed` | `True` | `NameConflict` | A Job with the name of BKP-020 exists and is not owned by the `EtcdBackup` object. |
  | `Failed` | `True` | `SnapshotFailed` | etcd did not give a whole snapshot. |
  | `Failed` | `True` | `UploadFailed` | The storage refused a request of the upload, or did not answer. |
  | `Failed` | `True` | `VerificationFailed` | A check of BKP-025 failed, for the snapshot or for the recovery bundle. |
  | `Failed` | `True` | `EncryptionKeysChanged` | The API server came to write with a key that the backup does not hold while the backup ran (BKP-096). |
  | `Failed` | `True` | `DeadlineExceeded` | The Job did not end within the time of BKP-028. |
  | `Failed` | `True` | `JobFailed` | The Job failed for another reason, such as a Pod that was killed for memory or that could not be started. |
  | `Failed` | `False` | `NotFailed` | None of the above. |

  The message of a failed backup holds the last error that the Job reported, in at most 1024 characters. No message,
  no event, and no line of the log of the Job or of the operator holds the secret access key, a part of a
  snapshot, or a part of a recovery bundle or of a key of the API server.
- **BKP-028**: The Job runs its program at most three times, and the operator ends it one hour after it was
  created. A run that fails is tried again, and a later run replaces what an earlier one wrote under the key. A
  backup is failed only when no run succeeded, and it is complete when one did.
- **BKP-029**: When a backup becomes failed, the operator records an event of the type `Warning` with the reason
  `BackupFailed` for the `Etcd` object, when it exists, whose note names the `EtcdBackup` object and the reason.
- **BKP-030**: The operator does not use a Job with the name of BKP-020 that the `EtcdBackup` object does not own:
  it does not change it, does not delete it, and reads no result from it.
- **BKP-031**: A restart of the operator while a backup runs creates no second Job and no second stored snapshot,
  and the backup ends as it would have. A backup that waits or runs for one `Etcd` object does not hold up a backup
  of another one.
- **BKP-032**: The container of the Job runs the image that the operator was started with in the flag
  `--backup-image`. The manifests of a release set the flag to the image of the operator of that release, so that
  backups work after an installation as INST-001 describes it, without a further setting. While the flag is empty,
  the operator creates no Job, and a backup that waits for nothing else is failed with the reason `JobFailed` and a
  message that names the flag.
- **BKP-033**: `status.snapshot.encryptionKeys` of a complete backup lists what the snapshot shows of the
  encryption at rest of the API server: one entry `<provider>:<key>` for every pair of a provider and a key name for
  which the snapshot holds the marker `k8s:enc:<provider>:v1:<key>:` that the API server puts in front of a value
  that it encrypts, in byte order, without duplicates, and at most 32 entries. The list is empty for a snapshot
  without such a marker, as the snapshot of a cluster without encryption at rest or of an `Etcd` object without a
  control plane is. The Job finds the entries while it sends the snapshot, without more memory than BKP-024 allows.

  Note: the list is for a person to read, and nothing is decided by it. It may name more than a restore of the
  backup needs. The experiment of issue #778 found the markers by such a scan, and found that the scan also reads
  old revisions and pages that etcd has freed: a snapshot in which every value was written with a second key still
  held 20,919 markers of the first. A name can also appear because a user stored that text in an object. The
  operator does not defragment the members, so a key that was rotated away would be named by every later backup
  for a long time. Which keys a backup needs, and so which keys are kept and what a restore checks, is what
  BKP-096 records. The list does not say that everything in the backup is encrypted. BKP-094 is what keeps plain
  values of a control plane out of a backup.
- **BKP-094**: While a `ControlPlane` object has the etcd cluster of the `Etcd` object (CP-023) and its condition
  `DataEncrypted` is not `True`, the operator creates no Job for a backup of that `Etcd` object, and the backup
  waits (BKP-020, BKP-027), for as long as it takes, also while an object of the workload cluster cannot be
  encrypted (`PlainDataLeft`, CP-226). A scheduled backup is still created (BKP-040) and is the one that waits, the
  condition `BackedUp` of the `Etcd` object says why no backup is taken (BKP-046), and the operator records an
  event of the type `Warning` with the reason `BackupWaitsForEncryption` for the `Etcd` object when a backup has
  waited this way for ten minutes. So no complete backup of an etcd cluster with a control plane holds a value that the
  API server serves in plain form, and a restore never needs the configuration of the control plane to serve plain
  data. An `Etcd` object that no `ControlPlane` object names is backed up as it is, and its backups are plain.

- **BKP-095**: Backup settings name the recovery keys of the user. Creating or updating an `Etcd` object is
  rejected when `spec.backup` is set and `spec.backup.recoveryKeys` is missing, has no entry or more than eight, has
  the same entry twice, or has an entry that does not begin with `age1pq1`, holds a character other than
  lower-case letters and digits, or is longer than 4,096 characters. The error names the field. This also applies
  while the operator is not running. An entry is a post-quantum recipient of
  [age](https://age-encryption.org/v1): the public half of a key pair that the user makes, with `age-keygen` for
  instance, and whose private half the operator never sees. A recipient of another kind is not accepted. The list
  can be changed at any time (BKP-005). A change applies to the backups whose Job is created after it, and changes
  no backup that exists. An `Etcd` object without backup settings needs no recovery key, and its data is encrypted
  all the same.
- **BKP-096**: Before the operator creates the Job of a backup, `status.requiredEncryptionKeys` of the
  `EtcdBackup` object names every key that a restore of the backup needs: the names of the keys of the Secret
  `encryption-config-<name>` of the `Etcd` object (CP-210) that are not retired (CP-233), as the Secret is then, in
  byte order. The list is empty, and not absent, when that Secret does not exist, as for an `Etcd` object that
  never had a control plane. It does not change once the Job is created. While the Secret exists and is not owned by
  the `Etcd` object, or the names cannot be read from it, the backup waits with the reason
  `EncryptionConfigurationInvalid`. A backup whose Job has succeeded is complete only when the write key of the
  Secret at that moment is a key of the list, or the Secret still does not exist. Otherwise it is failed with the
  reason `EncryptionKeysChanged`. So every value of a complete backup that the API server served when the snapshot
  was taken was written with a key of the list, and a backup with an empty list is plain.
- **BKP-097**: Every complete backup has a **recovery bundle** in the storage, next to its snapshot, as one object
  with the key `<prefix>/<namespace>/<name>/<backup>.recovery.age`. Its contents, once decrypted, are a JSON document
  of the kind `List` (`apiVersion: v1`) whose items are Secrets as `kubectl create -f` accepts them: each with its
  name, its namespace, its `type`, its `data`, and the annotation
  `kubernetesimal.kkohtaka.org/recovery-bundle-version: "1"`, and with no UID, no resource version, and no owner
  reference. In this version of the bundle the items are the Secret `encryption-config-<name>` as it was when
  BKP-096 read it, with every key that it held, retired or not, and with the annotation that names the retired
  ones, or no item when that Secret does not exist. The operator encrypts the document in the age format, version
  1, in its binary form, to every recovery key that the backup settings have then, so that each of the private
  recovery keys alone decrypts it. It does so before it creates the Job, and gives the Job only the result, as the
  key `bundle.age` of a Secret named `backup-<uid>-recovery` that the `EtcdBackup` object owns. The document in
  plain form is in no object, no file, no event, and no line of a log. The Job writes the bundle to the storage
  before it takes the snapshot, and checks it as BKP-025 checks the snapshot. When the backup is complete,
  `status.recoveryBundle` has the `key` of the stored bundle, its `size`, its `sha256`, its `version` (`1`), and
  `recipients`: for each recovery key that it was encrypted to, the first 16 hexadecimal digits of the SHA-256 of
  the entry of the backup settings. While a recovery key is not one that the bundle can be encrypted to, the
  backup waits with the reason `RecoveryKeyInvalid`. A restore by the operator does not read the bundle (BKP-051).

### The schedule, and how many backups are kept

- **BKP-040**: While the backup settings have an `interval`, the operator creates a scheduled backup, named
  `<name>-<time>` where `<time>` is the time of its creation in UTC in the form `YYYYMMDDhhmmss`, within one minute
  after all of this holds: the `Etcd` object is not being deleted and its condition `Ready` is `True`; the cluster
  is not under restore; no scheduled backup of the `Etcd` object exists that has not ended; and either the `Etcd`
  object has no scheduled backup, or the interval has passed since the newest one was created. So a cluster whose
  backup settings are new gets its first backup at once, and not one interval later.
- **BKP-098**: A key that the control plane is about to write with is backed up first. While the backup settings
  have an `interval`, and the Secret `encryption-config-<name>` holds a key that was created later than its write
  key and that no complete backup of the `Etcd` object names in `status.requiredEncryptionKeys`, the operator
  creates the next scheduled backup within one minute after the other conditions of BKP-040 hold, without waiting
  for the interval, and after a failed one as BKP-041 says. The rotation of the key waits for that backup (CP-248).
- **BKP-041**: When the newest scheduled backup is failed, the operator creates the next one ten minutes after that
  one ended, or when the interval has passed since it was created, whichever comes first.
- **BKP-042**: Times that were missed are not made up for. When the operator did not run, the cluster was not
  ready, or the cluster was under restore for several intervals, the operator creates one scheduled backup
  afterwards, not one for every interval that passed.
- **BKP-043**: Within one minute after a scheduled backup has ended, and after `keep` was lowered, the operator
  deletes the oldest complete scheduled backups of the `Etcd` object until at most `keep` of them are left, and the
  oldest failed scheduled backups until at most three of them are left. It deletes no backup that has not ended and
  no manual backup, and it deletes no backup because the `interval` or the backup settings were removed.
- **BKP-044**: When an `EtcdBackup` object is deleted, by the operator as BKP-043 says or by anyone else, while its
  `Etcd` object exists with the `metadata.uid` of `status.etcdUID`, is not being deleted, and has backup settings,
  the operator first ends its Job, and removes from the storage that `status.storage` names the objects with the
  keys of BKP-022 and BKP-097, with the credentials that the backup settings name now. The `EtcdBackup` object is
  gone only after the storage has confirmed that neither object is there. While the storage cannot be reached or refuses, the
  `EtcdBackup` object stays, the operator tries again at most five minutes after each attempt, and records an event
  of the type `Warning` with the reason `SnapshotNotRemoved` for the `EtcdBackup` object.
- **BKP-045**: In every other case the operator removes nothing from the storage. When an `Etcd` object or its
  `Cluster` object is deleted, the scheduled backups go with the `Etcd` object, a manual backup stays as an object,
  and every stored snapshot stays in the storage. When an `EtcdBackup` object is deleted while its `Etcd` object is
  gone, is being deleted, is another object of the same name, or has no backup settings, the `EtcdBackup` object is
  gone without a request to the storage. The operator never removes an object from the storage whose key is not a
  key of BKP-022 or BKP-097 of an `EtcdBackup` object that is being deleted.
- **BKP-046**: While an `Etcd` object has backup settings, it has the condition `BackedUp`, with the `status` and
  the `reason` of the first case of this table, from the top, that applies. The backups that count are those whose
  `status.etcdUID` is the `metadata.uid` of the `Etcd` object. `status.lastBackup` has the `name` and the
  `completionTime` of the complete backup that was completed last, and is absent while there is none. Within one
  minute after the backup settings are removed, the condition is removed too. The condition and the field change
  within one minute after what they report changes.

  | Status | Reason | Case |
  |---|---|---|
  | `False` | `DataNotEncrypted` | A backup of the `Etcd` object that has not ended waits as BKP-094 says. The message names the `ControlPlane` object and the reason of its condition `DataEncrypted`, and says that no backup is taken until that condition is `True`. |
  | `False` | `RecoveryKeyInvalid` | A backup of the `Etcd` object that has not ended waits with this reason or with `EncryptionConfigurationInvalid` (BKP-096, BKP-097). The message is that of the backup. |
  | `False` | `NoBackup` | No complete backup exists. |
  | `False` | `BackupFailed` | The backup that ended last is failed. The message names it and its reason. |
  | `False` | `BackupOverdue` | The backup settings have an `interval`, and the snapshot of no complete backup was started within the last two intervals. The message says when the last one was. |
  | `True` | `BackupComplete` | None of the above. The message names the backup of `status.lastBackup`. |

### Asking for a restore

- **BKP-050**: Creating an `EtcdRestore` object is rejected when `spec.etcdRef.name` or `spec.backupRef.name` is
  missing or empty. Updating an `EtcdRestore` object is rejected when it changes `spec`. The error names the
  field. This also applies while the operator is not running.
- **BKP-051**: Within one minute after an `EtcdRestore` object is created, the operator checks the cases of this
  table, from the top. When one applies, the restore is failed with its reason, and the operator has changed
  nothing because of the restore: it has run no command in a virtual machine, has changed no object, and has made no
  request to the storage.

  | Reason | Case |
  |---|---|
  | `EtcdNotFound` | The `Etcd` object does not exist, or is being deleted. |
  | `RestoreInProgress` | Another restore of the same `Etcd` object has not ended. The message names it. |
  | `BackupNotFound` | The `EtcdBackup` object does not exist, or is being deleted. |
  | `BackupNotComplete` | The backup is not complete. |
  | `BackupOfAnotherObject` | `spec.etcdRef` of the backup does not name the `Etcd` object, or its `status.etcdUID` is not the `metadata.uid` of the `Etcd` object, as when an object of the same name was deleted and created again. |
  | `BackupSettingsMissing` | The `Etcd` object has no backup settings, or the Secret of the credentials does not exist or lacks a key. |
  | `NeverReady` | `status.initialization.becameReady` of the `Etcd` object is not `true`. |
  | `VersionMismatch` | The minor version of `status.snapshot.etcdVersion` of the backup is not the minor version of `spec.version`. |
  | `EncryptionKeyMissing` | `status.requiredEncryptionKeys` of the backup names a key, and the Secret `encryption-config-<name>` of the `Etcd` object (CP-210) does not exist, is not owned by the `Etcd` object, or holds no key of that name (CP-211). This holds whether or not a `ControlPlane` object names the `Etcd` object. The same reason when the list of the backup is empty, a `ControlPlane` object has the etcd cluster (CP-023), and its encryption configuration does not serve plain data. The message names the keys that are missing. The operator does not take a key from the recovery bundle: a user who has lost the Secret brings it back from the bundle first (BKP-097, CP-238). |
  | `MembersChanging` | The cluster does not have exactly `spec.replicas` members that are all built from the current specification, which sets `spec.dataDisk`, as while members are added, removed, or replaced. A member whose PersistentVolumeClaim, virtual machine, or data is gone is still a member, and is not this case (BKP-093). |

- **BKP-052**: A restore that passed BKP-051 prepares. It reads the stored snapshot from the storage that
  `status.storage` of the backup names, with the credentials that the backup settings name; checks that its size
  and its SHA-256 checksum are those of `status.snapshot`; brings the snapshot onto the data disk of one member;
  and unpacks it there, next to the data of the member, with `etcdutl snapshot restore` of the version of
  `spec.version`, which checks the integrity hash of the snapshot. During the preparation the cluster is not
  disturbed: no etcd is stopped, the data of every member stays as it is, no Pod of a control plane
  is stopped, and the conditions of the `Etcd`, `ControlPlane`, `NodePool`, and `Cluster` objects are what they
  would be without the restore. The operator tries a step of the preparation that fails again. When the preparation
  is not done 30 minutes after the `EtcdRestore` object was created, or a step fails in a way that another attempt
  cannot change, the restore is failed with the reason of this table, the operator removes what the preparation
  wrote onto the data disk, and the cluster was not disturbed.

  | Reason | Case |
  |---|---|
  | `StorageFailed` | The storage refused the request, did not answer, or has no object with the key. |
  | `SnapshotChanged` | The size or the checksum of the stored snapshot is not that of `status.snapshot`. |
  | `SnapshotInvalid` | `etcdutl` refused the snapshot. |
  | `InsufficientSpace` | The data disk has no room for the snapshot and the restored data. |
  | `MemberNotReachable` | The virtual machine of a member does not run, or the operator cannot run a command in it (ETCD-092). The message names the member. |
  | `ToolNotInstalled` | `etcdutl` of the version could not be installed (BKP-063). |

- **BKP-093**: A restore works when data disks are lost or empty. In a restore that passed BKP-051, the preparation
  first does for each member what ETCD-177 says that the operator does not do otherwise. When the
  PersistentVolumeClaim `data-<member>` of the member is gone, it creates the claim again as ETCD-172 says, and the
  virtual machine of the member with it as ETCD-174 says. When the data disk of a member has no file system, it
  creates one and mounts it at `/var/lib/etcd` as ETCD-173 says. It never creates a file system on a data disk that
  has one, and it starts no etcd for this: the etcd of a member whose data is gone is started only as BKP-057 says.
  So a restore is carried out, and BKP-057 and BKP-059 to BKP-062 hold for its result, when the claims of all
  members are gone, when those of a majority of the members are gone, and when the data disks of all members are
  there and hold no data of etcd, with or without a file system. For a member whose claim was created again,
  BKP-058 holds except for the claim and the virtual machine, which are new, and the address, which may be another:
  its certificates are then issued again as ETCD-175 says, and the new cluster is formed with the addresses that
  the members have when the data is replaced. When the restore is failed as BKP-052 says, the claims, the virtual
  machines, and the file systems that it created stay, and such a member stays not ready as ETCD-177 says.

- **BKP-053**: The operator reads the stored snapshot itself and passes it on to the virtual machine of one member
  only, through the SSH connection of ETCD-140. The snapshot is written to no PersistentVolumeClaim, no Secret, and
  no file of a Pod of the management cluster, and the credentials of the storage reach no virtual machine. The
  memory that the operator needs for it does not grow with the snapshot.
- **BKP-054**: A restore acts once. A restore that has ended does nothing again, whatever changes afterwards, and
  the operator never deletes an `EtcdRestore` object.

### Replacing the data

- **BKP-055**: A restore replaces the data only after its preparation is done, and only while no Pod of an API
  server of a control plane of the cluster exists. A restore whose etcd cluster has no control plane goes on at
  once.
- **BKP-056**: Within one minute after the preparation is done, the Deployment `<controlplane>-apiserver` of every
  control plane of the cluster has no replicas. The operator stops no other Pod because of a restore: the
  Deployments of the controller manager and of the scheduler keep their replicas, and nothing in the workload
  cluster is stopped, evicted, or drained before the data is replaced.
- **BKP-057**: The restore then stops etcd in every member, starts it in one member on the data that the
  preparation unpacked, as a new cluster of that one member, and empties the data directory of each other member,
  adds it to the new cluster as a learner, starts its etcd, and promotes it, one member at a time, as ETCD-151 and
  ETCD-152 say of a member that joins. When it is done, the cluster has `spec.replicas` ready members that report
  one cluster identifier, which is not the one from before the restore, and the member list has exactly
  `spec.replicas` entries.
- **BKP-058**: A restore keeps the members. Their names, their addresses, their virtual machines, their data disks,
  and their certificates are the same after the restore as before: the VirtualMachineInstance objects, the
  PersistentVolumeClaims, and the `EtcdNode` objects are the same by name and UID, no virtual machine is created,
  deleted, or restarted because of the restore, and the Secrets of ETCD-010 to ETCD-012 and of the members keep
  their contents. The one exception is a member whose data disk was gone, as BKP-093 says. The cluster Service and
  the client certificate serve the restored cluster as they served the cluster before.
- **BKP-059**: After a restore, the keys of the cluster and their values are those of the snapshot: a key that was
  written before the backup can be read with the value that it had then, a key that was written afterwards is not
  there, and a key that was deleted afterwards is there again.
- **BKP-060**: Every restore raises the revision of etcd and marks the earlier revisions as compacted: after a
  restore, the revision of the cluster is at least the `revision` of `status.snapshot` of the backup plus
  1,000,000,000, and a request for a revision below that is answered with the error of a compacted revision. This
  holds for every restore, also for the second restore from the same backup.
- **BKP-061**: No member that the restore did not start from the unpacked data or add to the new cluster serves a
  client or is listed in the EndpointSlice of the cluster Service, at any time during the restore. An etcd that
  still runs on data from before the restore, as in a virtual machine that did not answer when etcd was stopped,
  cannot join the new cluster, which has a cluster token of its own.
- **BKP-062**: Starting etcd on unpacked data as a new cluster, and starting the etcd of a member that has started
  on an empty data directory, happen only in a restore that passed BKP-051 and BKP-052, and only for the members and
  in the order that BKP-057 gives. They are the one exception to ETCD-155, ETCD-177, and ETCD-178. Without an
  `EtcdRestore` object, a member whose data is gone is not started, as those requirements say. During a restore,
  the members of the `Etcd` object never form two clusters.
- **BKP-063**: When the virtual machine of the member that unpacks the snapshot has no `/usr/local/bin/etcdutl`
  that reports the version of `spec.version`, the restore installs it during the preparation, from the release
  archive of that version, as ETCD-142 says of `etcd`: only when the checksum of the archive is the one that the
  operator pins. A restore downloads nothing else, and installs nothing in another member.
- **BKP-064**: Once a restore replaces the data, it is carried to its end. A step that fails is tried again, at most
  five minutes after the end of the attempt that failed, for as long as the `EtcdRestore` and the `Etcd` object
  exist, and the restore is never failed, except as BKP-066 says. The API servers stay stopped meanwhile. This holds
  when the operator restarts or is upgraded during the restore, and when the virtual machine of a member is created
  again during it (ETCD-174): the restore goes on from where it was, and BKP-057 to BKP-062 hold for the result.
  When data of the new cluster is lost before the restore asks the control planes to start their API servers
  (BKP-068), the restore begins the replacement again from the stored snapshot, however often that happens. The
  data is lost when it is the unpacked data or the data of a member that the restore has started or added, and
  either the PersistentVolumeClaim of that member is gone, or its virtual machine answers and its data disk holds
  none of that data. A member whose virtual machine does not answer is not taken as lost: the step is tried again.
  To begin again, the restore stops etcd in every member, does what BKP-093 says, reads, checks, and unpacks the
  stored snapshot again as BKP-052 says, on a member that answers, and carries out BKP-057 anew, with a cluster
  token that no earlier attempt had. No data
  that an earlier attempt left is served or joined: a member that holds such data is emptied and added as BKP-057
  says of the other members. A preparation that is done again has no limit of 30 minutes and does not fail the
  restore: it is tried again as every other step. The API servers stay stopped throughout, and BKP-057 to BKP-062
  hold for the result.
- **BKP-065**: When a restore has completed, the data disk of no member holds the snapshot, the data from before the
  restore, or another file that the restore wrote next to the data of etcd.
- **BKP-066**: Deleting an `EtcdRestore` object before the restore replaces the data gives the restore up: the
  operator removes what the preparation wrote, starts the API servers again if it had stopped them, and the object
  is gone. Deleting it afterwards does not stop the restore, and the object is gone only once the restore has ended.
  When the `Etcd` object is deleted during a restore, the deletion completes as ETCD-070 and ETCD-071 say, and the
  restore is failed with the reason `EtcdNotFound`.
- **BKP-067**: While the cluster is under restore, the operator adds, removes, and replaces no member for another
  reason: a change of `spec.replicas` or a change of ETCD-060 is carried out after the restore has ended. A change
  of the `Etcd` object during the preparation, which makes a case of BKP-051 apply, fails the restore as BKP-052
  says, with the reason of that case.
- **BKP-068**: Within one minute after the cluster has `spec.replicas` ready members again, the Deployment of the
  API server of every control plane of the cluster has the replicas of its `ControlPlane` object again. Every Pod
  of an API server that runs after a restore was created after the data was replaced. The restore is complete once
  the Deployments have their replicas again: its condition `Complete` is `True`.
- **BKP-069**: For a cluster of three members and a database of up to 500 MB, the API server of a control plane of
  two replicas answers again within ten minutes after its Pods were asked to stop.

### What a restore reports

- **BKP-070**: The conditions `Complete` and `Failed` of an `EtcdRestore` object have the form of ETCD-112. `Failed`
  is `True` with a reason of BKP-051, BKP-052, or BKP-066, or with `GivenUp` while the object is being deleted as
  BKP-066 says, and otherwise `False` with `NotFailed`. `Complete` is `True` with the reason `Restored`, or `False`
  with `Failed`, or `False` with the reason of the step that the restore is at:

  | Reason | Step |
  |---|---|
  | `Preparing` | The preparation of BKP-052. |
  | `StoppingAPIServers` | BKP-056. The message names the control planes that still have a Pod of an API server. |
  | `ReplacingData` | BKP-057, until the first member is ready. |
  | `AddingMembers` | BKP-057, for the other members. The message names the member. |
  | `StartingAPIServers` | BKP-068. |

  While a step is tried again, the message also has the error of the last attempt. `status.startTime` is the time
  at which the operator began the preparation, `status.dataReplacedTime` the time at which it first stopped etcd,
  and `status.completionTime` the time at which the restore ended.
- **BKP-071**: While the cluster is under restore, the `Etcd` object has the condition `Restoring` with the status
  `True`, the reason `RestoreInProgress`, and a message that names the `EtcdRestore` object, and its `status.phase`
  is `Restoring` unless it is `Deleting`. Within one minute after the restore has ended, the condition is `False`
  with the reason `RestoreComplete` or `RestoreFailed`. An `Etcd` object that was never under restore has no
  condition `Restoring`. The conditions `Ready` and `MembersHealthy` and `status.readyReplicas` say what the etcd
  specification says of them throughout: `Ready` is `False` while no member serves, and `True` again once the
  cluster Service answers.
- **BKP-072**: When a restore has completed, `status.lastRestore` of the `Etcd` object has the `name` of the
  `EtcdRestore` object, the `backupName`, and the `completionTime`. The operator records an event of the type
  `Normal` with the reason `Restored` for the `Etcd` object when a restore completes, and one of the type `Warning`
  with the reason `RestoreFailed` when one fails, whose note names the `EtcdRestore` object and the reason.
- **BKP-073**: From the moment at which a control plane is asked to stop its API servers until the request of
  CP-062 is answered with the HTTP status 200 again, the condition `Available` of the `ControlPlane` object is
  `False` with the reason `EtcdRestoring`, and a message that names the `EtcdRestore` object. The case comes after
  `WaitingForEtcd` and before `APIServerReady` in the table of CP-064.
- **BKP-074**: While the etcd cluster of a `Cluster` object is under restore, the conditions `Available` and `Ready`
  of the `Cluster` object are `False` with the reason `EtcdRestoring`, and a message that names the `EtcdRestore`
  object. The case comes after `ControlPlaneLost` in the tables of CLUSTER-071 and CLUSTER-072. Afterwards the
  conditions are what CLUSTER-071 and CLUSTER-072 say, so `Ready` is `True` again only once the node pools are
  ready, as BKP-085 says.
- **BKP-075**: A restore changes no field of the `spec` of a `Cluster`, `Etcd`, `ControlPlane`, or `NodePool`
  object, and creates and deletes none of them. A `Cluster` object whose `Etcd` object is lost stays as CLUSTER-061
  to CLUSTER-064 say: a restore that names an `Etcd` object that does not exist is failed (BKP-051), and creates
  none.

### The control plane after a restore

- **BKP-076**: After a restore, the API server serves the restored state and no other. An object that was created
  after the backup is returned by no `get`, no `list`, and no `watch`, an object that was deleted after the backup
  is returned again, and a `get` and a `list` of the same kind agree. The resource version of every list is higher
  than every resource version that the API server returned before the restore, and a watch from a resource version
  of before the restore is answered with the error that the resource version is too old, so that the client lists
  again.
- **BKP-077**: A restore changes neither the endpoint of a control plane nor the contents of a Secret that CP-010 to
  CP-017 name or of the Secret `<name>-kubeconfig`. A kubeconfig that was read before the restore works after it,
  and a token of a service account that existed at the time of the backup, issued before the restore, is accepted
  after it.
- **BKP-078**: Within five minutes after the condition `Available` of the `ControlPlane` object is `True` again, a
  Pod of the controller manager and a Pod of the scheduler hold the Lease of CP-042. The operator does not stop or
  replace their Pods because of a restore.
- **BKP-079**: Within ten minutes after a restore has completed, the objects that the operator writes into the
  workload cluster for a control plane (CP-191) are as the specification of control planes says for the operator
  that runs, also when the snapshot holds them as an earlier release of the operator wrote them.

### The nodes after a restore

- **BKP-080**: Within one minute after a node of a node pool has joined, its `Node` object has the label
  `kubernetesimal.kkohtaka.org/node-pool` with the name of the `NodePool` object as its value, set by the operator.
  Within one minute after that label of such a `Node` object is removed or changed, it has the value again. The
  operator sets it on the nodes that had joined before it was upgraded to a version with this requirement too,
  without a restart of anything on the node. The operator sets the label on no `Node` object that does not have the
  name of one of its nodes.
- **BKP-081**: A node that matches the restored state is kept: the operator does not join it again, runs no command
  in its virtual machine because of the restore, and does not replace it, and its VirtualMachineInstance and its
  `WorkerNode` object are the same by name and UID. Within five minutes after the condition `Available` of the
  `ControlPlane` object is `True` again, the node is ready, without a restart of its kubelet or of another process
  on it by the operator.
- **BKP-082**: A node that had joined before the restore replaced the data and that has no `Node` object in the
  workload cluster once the API server answers again is not joined again: the operator runs no `kubeadm` in its
  virtual machine. Within one minute it starts to remove the node, without a drain, and creates a new node in its
  place as NP-090 says, from the current `spec.bootImage`. All such nodes of a pool are removed at the same time,
  not one after the other. The Pods that ran on such a node stop with its virtual machine.
- **BKP-083**: A `Node` object that exists when the API server first answers after a restore, that has the pool
  label of a `NodePool` object of the control plane, and whose name is not the name of a node of that pool, is
  drained as NP-040 and NP-041 say of a node that is not ready, and then deleted by the operator, within ten
  minutes unless its drain is blocked (NP-042). The operator deletes no `Node` object without the pool label for
  this, and none whose pool label names a `NodePool` object that does not exist.
- **BKP-084**: A node that had not joined when the restore replaced the data joins as NP-081 to NP-085 say, with a
  bootstrap token that the operator creates after the restore. A bootstrap token that the snapshot brought back is
  not used by the operator, and is deleted as CP-123 says once it has expired.
- **BKP-085**: Once BKP-081 to BKP-084 are carried out, the condition `Ready` of each `NodePool` object is `True`
  again as NP-121 says, with the number of nodes of its `spec.replicas`, and with it `Ready` of the `Cluster`
  object. Until then it has the reasons of NP-121: `ControlPlaneNotAvailable` while the API server is stopped, and
  `ScalingDown`, `ScalingUp`, or `NodeNotReady` while nodes are replaced. For a cluster of two nodes that both
  match the restored state, `Ready` of the `Cluster` object is `True` within ten minutes after the restore has
  completed.
- **BKP-086**: Within ten minutes after a restore has completed, on the nodes that match the restored state, what
  runs is what the restored state describes: no container of a Pod that was created after the backup runs; a
  Deployment that was deleted after the backup has its Pods running again; a Service that was created after the
  backup is neither resolved by the cluster DNS nor forwarded to by a node; and a Deployment with a Service that is
  created after the restore becomes available and is reached under its name from a Pod on every node. The operator
  restarts no kubelet, no kube-proxy, no Pod of the cluster DNS, and no Pod of the network plugin for this.

### Staying in operation

- **BKP-090**: When the operator is upgraded from a version without `spec.backup`, every `Etcd` and `Cluster`
  object that exists stays valid and can be updated, no backup is taken for an object without backup settings, and
  no member and no node is replaced because of the upgrade, as the specification of upgrades says. The label of
  BKP-080 is the only thing that the new operator writes into a workload cluster because of this specification.
- **BKP-091**: An `Etcd` object whose backups fail or whose restore does not come to an end does not hold up
  another `Etcd` object: its members are added, removed, and replaced, its backups are taken, and its restore is
  carried out as they would be otherwise.
- **BKP-092**: When the operator cannot write the status of an `EtcdBackup` or an `EtcdRestore` object, it tries
  again until the write succeeds, and keeps running. A result of a Job that could not be written is not lost: it is
  written once the write succeeds.

## API changes

Nothing under `api/`, `config/crd/`, or `config/rbac/` changes with this specification. It specifies the following
for the implementation ([#748](https://github.com/kkohtaka/kubernetesimal/issues/748),
[#749](https://github.com/kkohtaka/kubernetesimal/issues/749)). The names are the owner's to change.

### `spec.backup` of the `Etcd` kind, and `spec.etcd.backup` of the `Cluster` kind

An optional object, of one type for both kinds.

| Field | Type | Rules |
|---|---|---|
| `s3.endpoint` | string | Required. `https://` or `http://`, a host, and optionally a port (BKP-001). |
| `s3.region` | string | Default `us-east-1`. |
| `s3.bucket` | string | Required. 3 to 63 characters (BKP-001). |
| `s3.prefix` | string | Optional. At most 256 characters (BKP-001). |
| `s3.credentialsSecretRef.name` | string | Required. A Secret of the namespace with the keys `accessKeyID` and `secretAccessKey`, and optionally `ca.crt`, the authorities that the endpoint is verified with. The user creates it. |
| `interval` | string | Optional. A duration from `5m` to `720h`. Without it, no scheduled backup is taken (BKP-002). |
| `keep` | integer | Default 7, from 1 to 100 (BKP-002). |
| `recoveryKeys` | list of strings, a set | Required. One to eight post-quantum recipients of age, each `age1pq1...` of at most 4,096 characters (BKP-095). |

All validation is in the schema, as markers and CEL rules, including the three rules of BKP-003 at the root of the
`Etcd` kind and their counterparts of the `Cluster` kind. Adding the field is a compatible change. The field is not
part of the template of the members: the internal kinds `EtcdNodeDeployment`, `EtcdNodeSet`, and `EtcdNode` do not
get it (BKP-005).

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Cluster
metadata:
  name: sample
spec:
  etcd:
    version: 3.7.5
    replicas: 3
    dataDisk:
      size: 4Gi
    backup:
      s3:
        endpoint: https://s3.example.com
        bucket: backups
        prefix: kubernetesimal
        credentialsSecretRef:
          name: backup-credentials
      interval: 6h
      keep: 7
      recoveryKeys:
        - age1pq1...  # about 2,000 characters, the output of `age-keygen -y`
  # the other fields of a Cluster object, as before
```

### The status of the `Etcd` kind

- The condition types `BackedUp` (BKP-046) and `Restoring` (BKP-071), with their reasons.
- `status.lastBackup.name`, `status.lastBackup.completionTime` (BKP-046), and `status.lastRestore.name`,
  `status.lastRestore.backupName`, `status.lastRestore.completionTime` (BKP-072): optional.
- `status.phase` accepts the new value `Restoring` (BKP-071).
- The reason `BackupFailed`, `Restored`, and `RestoreFailed` of events.

### The kind `EtcdBackup`

A new kind in the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, namespaced, with the plural
`etcdbackups` and a status subresource.

| Field | Type | Written by | Rules |
|---|---|---|---|
| `spec.etcdRef.name` | string | The user, or the operator for a scheduled backup | Required, not empty. `spec` cannot be changed (BKP-010). |
| `status.etcdUID` | string | The operator | BKP-026. |
| `status.storage.endpoint`, `.region`, `.bucket`, `.prefix` | strings | The operator | BKP-026. |
| `status.jobRef.name` | string | The operator | BKP-026. |
| `status.snapshot.key`, `.sha256`, `.etcdVersion` | strings | The operator | BKP-026. |
| `status.snapshot.size`, `.revision` | integers of 64 bits | The operator | BKP-026. |
| `status.snapshot.encryptionKeys` | list of strings, a set | The operator | BKP-033. For display. |
| `status.requiredEncryptionKeys` | list of strings, a set | The operator | BKP-096. Present, and possibly empty, from before the Job is created. |
| `status.recoveryBundle.key`, `.sha256` | strings | The operator | BKP-097. |
| `status.recoveryBundle.size`, `.version` | integers of 64 and 32 bits | The operator | BKP-097. |
| `status.recoveryBundle.recipients` | list of strings | The operator | BKP-097. Fingerprints, not the recovery keys. |
| `status.startTime`, `status.completionTime` | times | The operator | BKP-026. |
| `status.conditions` | list of the standard condition type, a map keyed by `type` | The operator | `Complete` and `Failed` (BKP-027). |

`kubectl get etcdbackups` prints the columns `Etcd`, `Complete`, `Failed`, `Size`, and `Age`.

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: EtcdBackup
metadata:
  name: before-the-change
spec:
  etcdRef:
    name: sample
```

### The kind `EtcdRestore`

A new kind in the same group and version, namespaced, with the plural `etcdrestores` and a status subresource.

| Field | Type | Written by | Rules |
|---|---|---|---|
| `spec.etcdRef.name` | string | The user | Required, not empty. `spec` cannot be changed (BKP-050). |
| `spec.backupRef.name` | string | The user | Required, not empty. An `EtcdBackup` object of the namespace. |
| `status.startTime`, `status.dataReplacedTime`, `status.completionTime` | times | The operator | BKP-070. |
| `status.conditions` | list of the standard condition type, a map keyed by `type` | The operator | `Complete` and `Failed` (BKP-070). |

`kubectl get etcdrestores` prints the columns `Etcd`, `Backup`, `Complete`, `Failed`, and `Age`.

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: EtcdRestore
metadata:
  name: back-to-monday
spec:
  etcdRef:
    name: sample
  backupRef:
    name: sample-20261228060000
```

### The other kinds

- **`ControlPlane`**: the condition `Available` gets the reason `EtcdRestoring` (BKP-073), and the status gets what
  the operator needs to tell a restore that the API servers are stopped, an optional field that the
  [plan](plan.md#stopping-and-starting-the-api-servers) describes. No field of the `spec` changes.
- **`Cluster`**: the conditions `Available` and `Ready` get the reason `EtcdRestoring` (BKP-074), next to
  `spec.etcd.backup` above.
- **`NodePool`**: no field of the `spec`, no condition, and no reason changes. The status of the `NodePool` kind
  and of the internal kind `WorkerNode` each get an optional field that records the last restore that they have
  dealt with, as the [plan](plan.md#the-nodes) describes.
- **In the workload cluster**: the label `kubernetesimal.kkohtaka.org/node-pool` on the `Node` objects of the nodes
  of a node pool (BKP-080).
- **The operator** gets the flag `--backup-image` (BKP-032), which the
  [configuration specification](../configuration/spec.md) has to list in CONF-003.

None of this is incompatible in the sense of `make api-check`: added optional fields, added kinds, and added values
of conditions and of `status.phase`.

## Permission changes

The operator gets these new permissions, in its ClusterRole:

| API group | Resources | Verbs | For |
|---|---|---|---|
| `batch` | `jobs` | `create`, `delete`, `get`, `list`, `watch` | The Job of a backup (BKP-020, BKP-044). It never updates a Job. |
| core | `pods` | `get`, `list`, `watch` | Reading the result and the error of the Pod of a Job (BKP-026, BKP-027). The operator creates, changes, and deletes no Pod. |
| `kubernetesimal.kkohtaka.org` | `etcdbackups` | `create`, `delete`, `get`, `list`, `watch`, `patch`, `update` | Scheduled backups, the retention, and the finalizer. |
| `kubernetesimal.kkohtaka.org` | `etcdrestores` | `get`, `list`, `watch`, `patch`, `update` | Reading the objects and the finalizer. The operator creates and deletes no `EtcdRestore` object. |
| `kubernetesimal.kkohtaka.org` | `etcdbackups/status`, `etcdrestores/status` | `get`, `patch`, `update` | The status. |
| `kubernetesimal.kkohtaka.org` | `etcdbackups/finalizers`, `etcdrestores/finalizers` | `update` | Owner references that block deletion. |

It already has what else it needs: it reads Secrets, and so the Secret of the credentials and the keys of the
encryption at rest; it creates and deletes Secrets, and so the one with the encrypted recovery bundle (BKP-097); it
updates Deployments, and so stops and starts the API servers; and it records events.

The Pod of a Job gets no permission in the Kubernetes API: it has no token of a service account, and the operator
creates no ServiceAccount, Role, or RoleBinding (BKP-023).

In a workload cluster the operator acts with the administrator's kubeconfig, as before. New there are the label of
BKP-080 on `Node` objects, and the deletion of the `Node` objects of BKP-083: a `Node` object that has the pool label
and no node. The list of NP-089 has to name both.

What the kinds mean for the permissions of users:

- Whoever may create or change an `Etcd` or a `Cluster` object in a namespace can make a Pod of that namespace
  connect to an endpoint that they choose, with the keys `accessKeyID` and `secretAccessKey` of a Secret of that
  namespace that they name, and can make the operator connect to that endpoint for a restore and for removing a
  backup.
- Whoever may set the recovery keys of an `Etcd` or a `Cluster` object, which is whoever may change its backup
  settings, can read the keys of the encryption at rest of that cluster from the next backup on, with the private
  half of a key that they add, as far as they can also read the bucket or the Secret `backup-<uid>-recovery`. The
  permission to change backup settings is therefore a permission to read every Secret of the workload cluster.
- Whoever may create an `EtcdBackup` object can have a snapshot taken, at most one at a time for each `Etcd` object.
  Whoever may delete one removes its stored snapshot.
- Whoever may create an `EtcdRestore` object in a namespace can put a cluster of that namespace back to the state
  of any of its backups, which stops its API for a while and removes what was created since. This needs no
  permission on the `Etcd` or the `Cluster` object, so the permission to restore can be given apart from the
  permission to change a cluster.

## Known limitations

These are true of this specification, are not requirements, and nobody should rely on them staying this way.

**What a backup does not cover**

- **A deleted cluster cannot be restored from its backups, not even after it is created again with the same
  name.** When a `Cluster` or an `Etcd` object is deleted, its backups stay in the storage (BKP-045), and nothing in
  this specification puts them back: the operator creates no object from a backup, and a restore into a new object
  of the same name is failed with the reason `BackupOfAnotherObject` (BKP-051). The owner decided that a cluster is
  restored into the object of the same name, and this specification is narrower: the object has to be the same
  one, by its `metadata.uid`. A new object of the same name has a new authority, and its control plane has new
  authorities and a new service account key, which the restored data would not match. Allowing it is part of the
  later step that creates a cluster from a backup, and the [plan](plan.md#restoring-into-another-object-later) says
  what that needs. The stored snapshots of the deleted object are plain snapshots of etcd that its tools read.
- **The loss of the management cluster.** When the `Etcd` object, its Secrets, or the objects and Secrets of the
  control plane are gone, no backup can be restored with the operator, whatever the storage holds. A user who wants
  to keep that way open for a later version keeps the manifests of the cluster and copies of the Secrets of the
  [table above](#what-a-backup-holds-and-what-it-does-not) somewhere safe; nothing in this specification makes such
  a copy or uses one.
- **A snapshot is not encrypted by the operator.** What protects it is the encryption at rest of the API server.
  For an `Etcd` object without a control plane, and for the kinds, the namespaces, and the names of all objects,
  whoever can read the bucket reads the data. The bucket and its credentials have to be guarded accordingly. See
  [What can be read in a backup](#what-can-be-read-in-a-backup).
- **A restore needs the keys of the encryption at rest that the backup was written with.** A restore by the
  operator takes them from the Secret of the management cluster, and is refused before it changes anything when a
  key that the backup needs is not there (`EncryptionKeyMissing`, BKP-051), because the API servers stay ready while
  every request fails when a key is missing. The check compares names. A name holds a part of the SHA-256 of its
  key (CP-211), so it is a check of the keys as far as the Secret is one that the operator wrote or took over. The
  Secret belongs to the `Etcd` object: it stays when a `ControlPlane` object is deleted, and it goes with the `Etcd`
  object. When it is lost, the recovery bundle of a backup brings it back, for whoever has a private recovery key:
  `age --decrypt -i <identity file> <bundle> | kubectl create -f -`, after which the control plane takes the Secret
  over (CP-238).
- **Whoever loses every private recovery key cannot read a backup once the management cluster is lost.** The
  operator never has a private recovery key and cannot bring one back. The bundle of a backup is encrypted to the
  recovery keys that the settings had when it was taken: adding a recovery key does not open the backups that
  exist, and removing one does not close them. A recovery key that has leaked stays able to open every bundle that
  was encrypted to it, for as long as that bundle is in the storage.
- **Without the management cluster, the operator restores nothing.** The bundle and the snapshot are enough to
  read the data by hand: `etcdutl snapshot restore`, and an API server that is started with the encryption
  configuration of the bundle. They are not enough to bring a cluster back as it was: the authorities, the service
  account key, and the SSH keys are not in the bundle of this version (see the first item of this list). Restoring
  a management cluster that the operator runs on itself as a whole, and starting such a cluster again after all its
  machines have stopped, need more than this, and are the subject of M8
  ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)). The bundle is a list of Secrets with a version
  so that those Secrets can join it then.
- **The recovery keys are checked by their form only** (BKP-095) and by whether the bundle can be encrypted to them.
  Nothing checks that the user has the private half. A user finds that out by decrypting the bundle of a backup,
  which is worth doing once.
- **Only post-quantum recipients of age are accepted.** A key on a hardware token, an SSH key, and a recipient of
  the earlier kind (`age1...` without `pq`) cannot be a recovery key.
- **A backup can hold plain copies of data that is encrypted in etcd,** and values of a key that was rotated away,
  in pages of the database file that etcd has freed. The operator does not defragment the members. The
  specification of control planes says until when.
- **A backup is checked, not rehearsed.** A complete backup was whole when etcd sent it and is in the storage as it
  was sent (BKP-025). That it restores is shown only by a restore.
- **The time between two backups.** What was written after the last backup is gone after a restore.
- **What is outside etcd in the workload cluster.** The volumes of Pods are not restored. After a restore, a
  PersistentVolume object may be back whose volume was deleted, and a volume that was created since may have no
  object.

**Restoring**

- A cluster without data disks, and one of an etcd version below `3.6.0`, can have neither backup settings nor a
  restore (BKP-003).
- A backup can be restored only while the cluster is at the minor version of etcd that the backup was taken at
  (BKP-051). After an update to the next minor version, the backups from before it cannot be restored by the
  operator, and going back to the earlier version is rejected (ETCD-201).
- A restore needs exactly `spec.replicas` members (BKP-051), and the virtual machine of every member to run and
  to answer (BKP-052). A cluster that lost its data in the middle of a change of its members cannot be restored
  until the change has ended. A data disk that is gone or empty is made ready by the restore (BKP-093). A data disk
  whose PersistentVolumeClaim exists and whose volume cannot be attached, or whose file system is damaged, is not:
  the virtual machine of such a member does not run or its data disk cannot be written, and the restore is failed
  (BKP-052) or, after the data began to be replaced, waits (BKP-064).
- A restore needs room on the data disk of one member for the snapshot and for the restored data next to the data
  that is there. A cluster whose data disks are full cannot be restored.
- The API of the workload cluster does not answer while the data is replaced. In the experiment that was 69 to
  77 seconds; BKP-069 allows ten minutes. The Pods of the workload keep running meanwhile, and nothing reconciles
  them.
- After the data began to be replaced, a restore cannot be undone or given up. When data is lost during it, it
  begins again from the stored snapshot (BKP-064), so it needs the stored snapshot, the storage, and the
  credentials until it has ended: nothing keeps a user from deleting the `EtcdBackup` object of a restore that has
  not ended. When the stored snapshot is gone as well, or a member neither answers nor is lost for as long as the
  restore waits, the cluster stays down. Deleting the cluster is no way back to its data: a deleted cluster cannot
  be restored from its backups, as the first limitation says.
- A restore puts back the whole state. Objects that other systems rely on come back as they were: a Lease, a
  finished Job that had been deleted, a Secret that had been rotated. Credentials that were revoked by deleting an
  object after the backup are valid again.
- A node that joined after the backup is replaced, and its Pods stop without a drain (BKP-082). When every node of a
  pool joined after the backup, as after a change of its image, every node of the pool is replaced at the same time.
- The `Node` object of a node that was removed after the backup is deleted only when it has the pool label
  (BKP-083). A backup that was taken before the operator set the label brings back `Node` objects without it, which
  the user deletes with `kubectl delete node`.
- A backup that is older than 1,000,000,000 revisions of the cluster does not raise the revision above the one from
  before the restore, and clients may then keep state that the API no longer has. At 1500 writes a second that is
  about a week.
- The revision grows by 1,000,000,000 with every restore. The limit of etcd is reached after about nine billion
  restores.

**Storage and credentials**

- The credentials of the storage are a static access key in a Secret. Roles of a cloud provider, tokens that
  expire, and credentials from the identity of a Pod are not supported.
- With an endpoint that begins with `http://`, the requests are signed, and the snapshot is sent as it is, readable
  on the way as far as the data in etcd is not encrypted. Use `https://` outside a network that is trusted.
- The stored snapshots of a cluster that was deleted stay in the storage until the user removes them (BKP-045).
- A Job and its Pod stay for as long as their `EtcdBackup` object, so that the log of a backup can be read.
- The backup settings are per `Etcd` object. There is no default for all clusters of a namespace or of the
  operator.
- Whoever may read the Secrets of the namespace has the client certificate of etcd, and with it all data of the
  cluster, without a backup.

**Reporting**

- The `Cluster` object says nothing about backups. `BackedUp` is a condition of its `Etcd` object.
- `BackedUp` says that a backup was completed, not that the stored snapshot is still in the storage.
- Nothing measures how long a backup takes or how large the database may get. A backup that takes longer than one
  hour fails (BKP-028).

### What was not verified

The requirements are what the implementation has to meet. The experiment of #720 did not show that all of them can
be met as written. The [plan](plan.md#not-verified) lists what rests on what; in short:

- **Cilium.** Only flannel was tried. BKP-081 to BKP-086 are written without naming a plugin, and nothing is known
  about how the agents of Cilium take a restore. The end-to-end test of
  [#750](https://github.com/kkohtaka/kubernetesimal/issues/750) is the first evidence. Until it passes for a
  cluster with `spec.network.plugin` `Cilium`, these requirements are a goal for such a cluster and not a finding.
- **A real S3 service.** Only one server, SeaweedFS in the same cluster, was tried. The requirements name the S3
  API and no product, and the tests run against one server in the cluster of the tests. Nothing is promised about a
  particular provider.
- **Encryption at rest.** The experiment of issue #778 found the markers that BKP-033 reads by a scan of a
  snapshot file, and restored a snapshot from before the encryption and one whose key was gone, by hand, with one
  member and no node. The check of BKP-051 and the wait of BKP-094 were not tried.
- **The recovery bundle.** Nothing of BKP-095 to BKP-098 was tried: neither encrypting to a post-quantum recipient
  with the library `filippo.io/age`, nor decrypting a bundle with the `age` program, nor bringing a Secret back
  from it. What the requirements say of age is from its documentation
  ([plan](plan.md#the-revision-of-issue-794)).
- **The restore by the operator, and bringing the snapshot into the member** were not tried at all.

## Differences from the current behavior

Nothing of this specification exists in the code. No requirement is met. The [plan](plan.md#order-of-work) gives
the order in which issues #748, #749, and #750 implement them, and the
[revisions of other specifications](plan.md#what-the-other-specifications-need) that have to be merged before.

## Open questions

None. The revision of issue #794 asked one, and the owner answered it on 2026-12-30: **only post-quantum recipients
of age (`age1pq1...`) are accepted as recovery keys** (BKP-095), as it was drafted and recommended. The
documentation of age says that later versions will refuse to encrypt to the earlier kind of key, a backup is kept
for a long time, and a bundle that is recorded today can be decrypted later by whoever breaks X25519. Not taken:
also the earlier kind (`age1...`, 62 characters), which the tools of the last years make, and which keys on
hardware tokens need. Allowing more later is compatible, and taking it back is not.

The owner answered on 2026-12-30 what the first drafts of the revision had asked: the keys are in a Secret of the
management cluster and a wrapped copy is in every backup, a recovery key is required for backups, the key is
rotated every 90 days by default, and no backup is taken while a value cannot be encrypted (BKP-094).

The owner answered the four questions of the first draft on 2026-12-29, and the [plan](plan.md#decisions) records
the answers with the options that were not taken, and the decisions that were taken while drafting, so that they can
be overruled.

[ADR 0020](../../adr/0020-backups-of-etcd-and-restoring-a-cluster.md) is merged, and the merge of the pull request
of this specification is its approval. Backups are implemented after the encryption at rest
([#778](https://github.com/kkohtaka/kubernetesimal/issues/778) is its experiment), as the
[order of work](plan.md#order-of-work) says.
