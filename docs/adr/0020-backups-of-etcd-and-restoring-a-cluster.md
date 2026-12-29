# 0020. Backups of etcd go to object storage, and a cluster is restored into its own objects

- Status: accepted
- Date: 2026-12-29

## Context

Everything that a workload cluster knows is in its etcd cluster (CP-022). The operator protects that data in two ways
today: the members replicate it, and with `spec.dataDisk` a member keeps it when its virtual machine is lost
(ETCD-174). Neither helps when the disks are lost, when data is deleted by mistake, or when it is corrupted: the
etcd specification lists as a known limitation that the operator makes no backup and cannot restore a cluster from
one. M6d of the breakdown of M6 ([#716](https://github.com/kkohtaka/kubernetesimal/issues/716)) adds both, and
stage 2 of self-hosting ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)) requires them.

Five questions shape more than the specification
([#599](https://github.com/kkohtaka/kubernetesimal/issues/599)) and are answered here:

1. Where do backups go?
2. Into what is a cluster restored?
3. Who takes the snapshot, and with which credentials?
4. Is a backup encrypted, and by whom?
5. What is not in a backup?

The first two are D6 of #716. The owner decided them on 2026-12-29, after the experiment of
[#720](https://github.com/kkohtaka/kubernetesimal/issues/720). The other three came up while the specification was
drafted, and the owner decided them on the same day.

### What a restore has to fit into

- **A lost `Etcd` object is not created again.** Decision 3 of
  [ADR 0016](0016-the-cluster-kind-and-what-it-owns.md) says that a `Cluster` does not create an `Etcd` or a
  `ControlPlane` again that is gone, because a new one would not be the same cluster, "and leaving the gap is where a
  restore of M6 can come in" (CLUSTER-061).
- **A member that has started never starts on an empty data directory** (ETCD-177, ETCD-178). A restore is the one
  case in which every member is in that state on purpose.
- **What is not in etcd.** The certificate authorities, the service account key, the kubeconfigs, and the SSH keys of
  a cluster are Secrets of the management cluster (ETCD-010 to ETCD-012, CP-010 to CP-017, NP-088). The `Cluster`,
  `Etcd`, `ControlPlane`, and `NodePool` objects are there too.
- **The operator is one Pod with a memory limit of 256Mi**, shared by every cluster that it manages.
- **An upgrade of the operator runs no command in a member that is set up** (UPG-015 of the
  specification of upgrades, which follows [ADR 0019](0019-in-place-upgrades-of-the-operator.md)), so a tool that a
  restore needs in a member cannot be assumed to be there.

### What the experiment measured

The experiment of #720 ran on 2026-12-29 in one throwaway virtual machine: a kind cluster with KubeVirt, the operator
built from `main` at `559fc1e8`, one `Etcd` (three members, etcd 3.7.5, data disks of 4 GiB), one `ControlPlane`
(Kubernetes v1.37.0, two replicas), one `NodePool` (two nodes), and flannel. The same cluster was restored seven
times, by hand, over SSH in the virtual machines of the members: the operator has no code for it. The full result is
[the comment on #720](https://github.com/kkohtaka/kubernetesimal/issues/720#issuecomment-8183432801). Most
combinations have one or two runs, so the numbers are observations and not rates.

**The steps.** In all seven runs the same steps gave a healthy etcd cluster that the operator accepted without
creating a virtual machine again: stop etcd on every member and remove its data; restore the snapshot on one member
with `etcdutl snapshot restore`, into a new directory on the data disk that is then moved into place; start that
member as a cluster of one; add each other member as a learner, start it on its empty data directory, and promote it.
Every restore gave a new cluster identifier and new member identifiers, and kept the names and the addresses of the
members.

**What Kubernetes did afterwards** depended on two things: whether the revision of etcd was raised at the restore
(`--bump-revision 1000000000 --mark-compacted`), and whether the API servers were stopped during it.

| Run | Revision | API servers | What was seen |
|---|---|---|---|
| 1 | raised | left running | The API answered again after 19 s. The nodes followed the restored state within 2 minutes by themselves. The caches of the API servers were stale for up to 2.6 minutes, and 3 minutes after the restore both replicas exited with a panic and were restarted. |
| 2 | raised | stopped before, started after | The API was down for 69 s. 20 s after the API servers were ready, the nodes matched the restored state. No panic in 5 minutes. |
| 3 | not raised | left running | Lists kept returning the objects from after the snapshot for more than 5 minutes, while etcd held only the restored keys. After the Pods of the API server were replaced, the kubelets and kube-proxy still kept the newer state until they were restarted by hand. |
| 4 | not raised | stopped before, started after | The API was correct at once. The kubelets, kube-proxy, and CoreDNS kept the state from after the snapshot for 4.5 minutes, until they were restarted by hand, and a Service that was created after the restore could not be reached by name. |
| 5 | raised | left running | As run 1, without a panic in 7 minutes. |
| 6 | raised | stopped before, started after | As run 2 (API down 74 s), with a change of the nodes after the snapshot, see below. |
| 7 | raised | left running, and the operator left running | A database of 456 MB. The operator only reported while the data was gone, and reported the cluster as running by itself after the restore. |

- With the revision raised, no component on a node needed a restart (5 of 5 runs). Without it, the nodes kept state
  that the API no longer had, with no error in their logs (2 of 2 runs), and the operator cannot restart those
  components from the management cluster.
- With the revision raised and the API servers stopped, the cluster was consistent within about 20 seconds after the
  API servers were ready (2 of 2 runs).
- The controller manager and the scheduler restarted by themselves in every run.

**Nodes that changed after the snapshot** (run 6, once). The snapshot was taken with the nodes A and B. Then B was
removed and a node C joined. After the restore, the `Node` object of B was back and nobody removed it; its Pods stayed
`Terminating`. C had no `Node` object, and its kubelet did not register again. The operator joined C again in the same
virtual machine, and C became `Ready`, but it could then start no Pod: it was given another range of Pod addresses
than the first time, while its bridge kept the old one.

**Taking a snapshot.** Snapshots were taken through the API of etcd, from a Pod of the management cluster, with the
client certificate of the `Etcd` object.

| What | Database | Time | Peak memory of the process |
|---|---|---|---|
| `etcdctl snapshot save`, six snapshots | 2.0 to 4.5 MB | 0.14 to 0.59 s | 29 to 30 MB |
| `etcdctl snapshot save`, two snapshots | 456 MB | 16.6 s, 18.4 s | 41 MB, 38 MB |
| A Go program with the client library of the operator, in a Pod limited to 256Mi, to a PersistentVolumeClaim | 456 MB | 14.2 s | 36 MB |
| The same, to S3-compatible storage, with the part size left to the upload library | 456 MB | – | killed for memory at 258 MB |
| The same, with parts of 16 MiB | 456 MB | 21.9 s | 67 MB |
| The same, with parts of 5 MiB | 456 MB | 27.6 s | 46 MB |

- The object that was read back from the object storage had the same size, and `etcdutl snapshot status` read it.
- The container of the operator used 29 to 33 MB with this one cluster.
- Restoring the 456 MB snapshot (once): 3.6 s to copy the file to the data disk, 3.3 s for
  `etcdutl snapshot restore` with 471 MB of memory at its peak, and about 10 s for each learner. Restoring a small
  snapshot took about 0.5 s, and a learner 1.4 to 9.2 s.
- The operator installs `etcd` and `etcdctl` in a member, not `etcdutl`. The flags that raise the revision exist in
  the `etcdutl` of 3.5.37, 3.6.0, 3.6.18, and 3.7.0, and not in that of 3.5.0.
- A snapshot file that was cut short, because the boot disk of the member was full, was refused by `etcdutl`.

## Options

### 1. Where backups go (D6)

- **(a) S3-compatible object storage, with credentials in a Secret.** It worked from a Pod limited to 256Mi once the
  part size of the upload was bounded: 456 MB in 22 to 28 s with 46 to 67 MB of memory. The storage is outside the
  management cluster, so a backup can outlive it. It costs an upload library in an image, a Secret with credentials,
  an endpoint that the writer reaches, and a way to bring the file into a member for a restore. It was tried against
  one server, SeaweedFS, inside the same cluster.
- **(b) A PersistentVolumeClaim of the management cluster.** It worked and was the fastest: 456 MB in 14 s with
  36 MB, with no credentials and no library. The operator cannot mount a claim per cluster, so every backup would
  need a Pod of its own, and a restore another one that reads the claim. A backup would be lost together with the
  management cluster, and stage 2 of #403, where the management cluster is the cluster that is backed up, could not
  use it. It would also depend on a storage class that keeps a volume when its claim's user is gone.
- **(c) Both.** The stream is the same, and the two writers differ only in where they write. It would cost both sets
  of requirements above, a choice per cluster in the API, and two paths through every test of a backup and of a
  restore.

### 2. Into what a cluster is restored (D6)

- **(x) Into the `Etcd` object of the same name, which still exists.** This is what all seven runs did: the same
  virtual machines and addresses, the same authority, Service, and client certificates, the same `ControlPlane` and
  `NodePool` objects. The operator accepted the result each time. It needs a rule next to ETCD-177, the steps of the
  restore in the operator, a way to stop the API servers, and a way to ask for it in the API. It needs the objects
  and the Secrets of the management cluster to exist.
- **(y) A new object from a backup.** It was not tried. `spec.etcdRef` of a `ControlPlane` and
  `spec.controlPlaneRef` of a `NodePool` cannot be changed, so a new `Etcd` would mean a new `ControlPlane` and new
  `NodePool`s too, or relaxed rules. A new `ControlPlane` has new authorities and a new service account key, while the
  restored data refers to the old ones (the tokens of service accounts, the client certificates of the kubelets), so
  the keys would have to be carried over: they would have to be in the backup, or the user would have to supply them.
  A backup that holds the private keys of the authorities is worth far more to a thief than one that holds the data.
  It is the only option that works when the objects of the management cluster are gone.
- **(x) first, (y) later.**

### 3. Who takes the snapshot

- **(a) The operator, in its own process.** It has the client certificate and reaches the members, and it needs no
  new permission. A snapshot of a large database would occupy one of its workers for tens of seconds, and its 36 to
  67 MB would come out of the 256Mi that every cluster shares; several snapshots at once multiply that, so they would
  have to be taken one at a time across all clusters. A snapshot that exhausts the memory would stop the operator
  for every cluster.
- **(b) A Job of the management cluster, one per backup,** in the namespace of the `Etcd` object. Its memory and its
  failures are its own, backups of several clusters run side by side, and its connections to the storage come from a
  Pod of the namespace of the cluster and not from the operator. It costs an image that holds the program, the client
  certificate and the storage credentials mounted into a Pod, and two new permissions of the operator: to manage
  Jobs, and to read Pods so that it can say why a backup failed.
- **(c) The member itself,** with `etcdctl snapshot save` and an upload from the virtual machine. The image of a
  member has no tool that uploads to object storage, the virtual machine would need a route to the storage, and the
  storage credentials would be in the virtual machine.

### 4. Encryption

A snapshot holds every Secret of the workload cluster, and the API server does not encrypt them in etcd today (a
known limitation of the specification of control planes).

- **(a) The data is encrypted where it is: the API server encrypts what it writes to etcd** (encryption at rest),
  with keys that are Secrets of the management cluster. A backup then holds ciphertext, and the writer of a backup
  does not encrypt it again. The same step also protects the data disks of the members and the etcd API, which a
  backup's own encryption does not. The user gets no key to keep. It costs a step of its own before backups, with
  questions that nothing has answered yet: a cluster that exists has to have its data written again, a rotation of
  the key has to keep every key that a backup still needs, and several replicas of the API server have to stay able
  to read each other's writes while the configuration changes. It does not cover everything that a backup holds:
  the names and the namespaces of objects are part of the keys of etcd and stay readable, an `Etcd` object without a
  control plane has nobody who encrypts its data, and data from before the encryption was turned on is plain until
  it is written again.
- **(b) The writer encrypts every backup before it leaves the Pod, to public keys that the user names.** The private
  key is not in the management cluster between restores, so neither the Pod that writes a backup nor someone who reads
  the Secrets of the namespace can read a backup, and the names of objects and an `Etcd` object without a control
  plane are covered too. The user has to keep the private key, its loss makes every backup worthless, and nothing
  can check before a restore that the user still has it. The data in etcd itself stays plain.
- **(c) The writer encrypts with a key that is kept in a Secret of the namespace.** The writer can read a backup back
  and decrypt it. Whoever reads the Secrets of the namespace reads every backup, and a copy of that key has to exist
  outside the management cluster too, or a backup is lost with it.
- **(d) Encryption is left to the storage** (server-side encryption of the bucket). It needs nothing in the operator.
  The storage, and everyone who has its credentials, reads the Secrets of the workload cluster.
- **(e) Encryption by the writer is optional.** A user who leaves it out stores the Secrets of the cluster in plain
  form.

Within (a): **all resources, or Secrets only.** With Secrets only, every other object is plain in etcd and in a
backup: ConfigMaps, the specifications of Pods with their environment variables, and custom resources. With all
resources, every write and read of the API server is encrypted and decrypted, at a cost that has not been measured.

And: **before the release that closes M5, or in M6 before the backups.** Before the release, no released `Cluster`
would ever have plain data, and no existing cluster would have to be converted; it would hold that release up for a
step that is not specified. In M6, the clusters of the release that closes M5 exist with plain data, and the step
has to convert them.

### 5. What a backup holds

- **(a) The snapshot of etcd, and nothing else.**
- **(b) The snapshot and the Secrets of the management cluster that make the cluster the same cluster** (the
  authorities, the service account key). This is what option 2 (y) needs. It puts the private keys of the authorities
  into the storage.

## Decision

The owner decided on 2026-12-29 (D6 of #716):

1. **Backups go to S3-compatible object storage** (option 1 (a)). A PersistentVolumeClaim of the management cluster
   is not part of M6 and can be added later.
2. **In M6 a cluster is restored into the object of the same name only** (option 2 (x) first, (y) later). The objects
   and the Secrets of the management cluster have to be there. Creating a new cluster from a backup, which also covers
   the loss of the management cluster, is a later step.

The owner decided on 2026-12-29, on the questions of the draft of the specification:

3. **A Job takes the snapshot** (option 3 (b)), as the experiment recommends, with the two new permissions of the
   operator. It gets the storage credentials from a Secret that the user names, and the client certificate of the
   `Etcd` object. It gets no credentials of the Kubernetes API, and never the private key of an authority or an SSH
   key. The upload has a bounded part size. The operator itself fetches a backup for a restore and removes backups
   that are no longer kept: both are small or rare, and a restore ends in a virtual machine that only the operator
   reaches.
4. **The data in etcd is encrypted by the API server, and the writer of a backup does not encrypt it** (option
   4 (a)). **All resources** are encrypted, not only Secrets. The encryption at rest is a step of its own **in M6,
   before the backups** ([#748](https://github.com/kkohtaka/kubernetesimal/issues/748)), and not before the release
   that closes M5. This record does not decide how it works: its experiment is
   [#778](https://github.com/kkohtaka/kubernetesimal/issues/778), and a specification follows it.
5. **A backup holds the snapshot of etcd and nothing else** (option 5 (a)). The Secrets and the objects of the
   management cluster are not in it, and neither are the keys of the encryption at rest.

How a restore works follows the experiment:

6. **A restore always raises the revision and marks it compacted, and the API servers are stopped before the data is
   replaced and started after it.** One member is restored from the snapshot, and the others join it as learners.
   This is the one exception to ETCD-177, and only a restore that a user asked for reaches it.

The reasons, in the order of their weight:

1. **A backup has to be able to outlive what it protects.** Object storage is outside the management cluster, so the
   same backups serve the later step, in which the management cluster itself is lost or is the cluster that is backed
   up. A claim of the management cluster cannot.
2. **Only the restore into the same objects was tried, and it worked seven times.** A restore into new objects needs
   the keys of the authorities in the backup or from the user, and rules of three kinds relaxed. None of that was
   tried, and M6 does not need it to meet its exit criterion.
3. **Without the raised revision, the nodes keep state that the API no longer has, and nothing reports it.** With it
   and with the API servers stopped, the cluster was consistent in about 20 seconds, and the price is about 70 seconds
   without an API.
4. **A backup must not be what stops the operator.** A Job keeps the memory and the time of a snapshot away from the
   one process that every cluster depends on.
5. **Data that is encrypted where it is stays encrypted wherever it goes.** The encryption at rest protects a
   backup, a data disk, and a snapshot that someone takes by hand alike, with one set of keys that the operator
   keeps, and without a key that only the user has and can lose. A backup that is encrypted a second time would add
   that key for what the first encryption leaves open, which the owner judged not worth it in M6.

**How this meets decision 3 of ADR 0016.** A restore fills the gap only where the `Etcd` object still exists: its
members have lost their data, or hold data that nobody wants. That is the common case of the table in #599, and the
`Cluster` never creates an empty etcd cluster in its place. An `Etcd` object that was deleted stays lost in M6
(CLUSTER-061 is not changed): with it went its authority, its client certificates, its SSH key, and its disks, so
bringing it back is option 2 (y), the later step. The backups of such a cluster stay in the storage.

**What the experiment confirms, and what it does not.** It confirms the steps of decision 6 for three members with
data disks, etcd 3.7.5, Kubernetes v1.37.0, and flannel, done by hand. It confirms that a snapshot of 456 MB can be
streamed to S3-compatible storage within 256Mi. It did not try what is listed under
[Not verified](#not-verified).

## Consequences

- **The specification of backups, `docs/specs/backup`** (#599), turns this into requirements: the API, the schedule
  and how many backups are kept, how a failure is reported, how a backup is checked, the steps of a restore, and what
  the conditions say. This record does not specify them.
- **The loss of the management cluster is not covered in M6.** A user who loses the objects or the Secrets of a
  cluster cannot restore it with the operator, whatever is in the storage. The user documentation has to say so
  plainly ([#751](https://github.com/kkohtaka/kubernetesimal/issues/751)).
- **Nothing in M6 makes a copy of what a restore needs from the management cluster.** For the later step a user
  would need the manifests and the Secrets of the management cluster, the keys of the encryption at rest among
  them; nothing in M6 makes use of a copy of them.
- **The encryption at rest becomes part of M6d, before the backups.** After its experiment (#778) come a
  specification, which revises the specification of control planes, where it is out of scope today, and an
  implementation. #748 depends on them. It has to say how a cluster that exists gets its data written again, how a
  key is rotated, and what several replicas of the API server need while the configuration changes.
- **A restore needs every key that the data of the backup was written with.** The keys are Secrets of the management
  cluster and are not in a backup, so a rotation has to keep an old key for as long as a backup exists that needs
  it.
- **A backup is as readable as etcd is.** The names and the namespaces of objects can be read in every backup. A
  backup of an `Etcd` object without a control plane is plain, and so is what was written before the encryption was
  turned on, until it is written again. The specification says how a user sees which keys a backup was written
  with. The bucket and its credentials have to be guarded with that in mind.
- **The operator gets new permissions and a second program in its image.** It manages Jobs and reads Pods, in every
  namespace, as it manages Deployments today. A human reviews both in the specification.
- **Whoever may create an `Etcd` or a `Cluster` object can make a Pod of the namespace connect to an endpoint that
  they choose, with credentials from a Secret of that namespace that they name.**
- **The operator gets a client of object storage** for restores and for removing backups, and with it a dependency
  and connections from the operator to an endpoint that a user names.
- **`etcdutl` has to be in the member that is restored, in the version of the member.** A member that exists does not
  have it. It is installed when a restore needs it, from the release archive that the operator already pins, or is
  part of the image.
- **A restore is the one path on which a member that has started starts without its data.** The etcd specification
  gets the exception next to ETCD-177, and the other members join as ETCD-151 already describes.
- **The API servers of a control plane are stopped on purpose for the first time.** CP-020 says that the operator
  never stops replicas because of the `Etcd` object; a restore becomes its exception.
- **The node pools need a rule for the nodes that the snapshot does not match:** a `Node` object without a node, and
  a node without a `Node` object. Joining such a node again in the same virtual machine gave a node that could start
  no Pod, so the specification does not build on it.
- **Every restore moves the revision up by a fixed amount.** Clients that kept a resource version from before the
  restore get an error and list again, which is the intent.
- **A cluster is without an API during a restore,** for about 70 seconds in the experiment, and the workloads keep
  running meanwhile.
- **Backups and restores need a version of etcd whose `etcdutl` can raise the revision.** That is known for 3.6.0 and
  later and for 3.5.37.

### Not verified

The experiment did not cover the following, and the decision does not rest on them. The specification keeps them
apart from what it promises.

- A restore by the operator: everything was done by hand.
- Cilium, which the operator installs for a `Cluster` object. Only flannel was tried.
- A real S3 service, and more than one kind of server. Only SeaweedFS inside the same cluster was tried. An upload
  over a slow or failing link.
- Encryption at rest: what a snapshot of a cluster with it holds, whether it restores, and everything else that
  #778 asks.
- Getting the snapshot from the storage into the member.
- Restoring every member from the snapshot file, which is what the documentation of etcd describes. Restoring one
  member and adding the others as learners rests on the seven runs.
- A member whose virtual machine or data disk is gone at the time of the restore, and a cluster without data disks.
- A snapshot older than a few minutes, a cluster under load, and a database of real objects: the 456 MB were 400
  keys of 1 MB.
- A change of the etcd version, of the Kubernetes version, or of the specification of an `Etcd` or a `NodePool`
  object between the snapshot and the restore.
- The cause of the panic of the API servers in run 1.
- Whether the node C of run 6 would have recovered with a restart of its kubelet or of flannel.
- A restore into new objects (option 2 (y)).
