---
status: approved
---

# etcd clusters

## Purpose

A user describes an etcd cluster with one `Etcd` object, and the operator builds it out of KubeVirt virtual machines,
keeps it at the described size and version, and removes it again. This specification says what the user can rely on.

The code that does this predates the specifications. This document writes down its behavior where that behavior is
sound, and says what it has to become where it is not. The differences are listed under
[Differences from the current behavior](#differences-from-the-current-behavior).

## Scope

The `Etcd` kind of the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, and everything a user can observe
as a result of creating, changing, and deleting one: its status, the Secrets and the Service that belong to it, its
virtual machines, and the etcd cluster that runs in them.

### Out of scope

- **The kinds `EtcdNodeDeployment`, `EtcdNodeSet`, and `EtcdNode`.** They are how the operator is built, not an
  interface for users. Nothing here promises how they behave, and they may change or disappear. Users create `Etcd`
  objects only. The one exception is the condition `Ready` of an `EtcdNode` (ETCD-115), which a user reads to find
  out why a member is not ready.
- **Installing the operator.** See the [installation specification](../install/spec.md).
- **Everything under [Known limitations](#known-limitations).** Those are weaknesses that this specification
  deliberately leaves as they are. Some of them are the subject of later milestones or of the issues they link.

## Background

### What an etcd cluster needs from its environment

These are preconditions, not requirements. When one does not hold, the behavior is unspecified.

- KubeVirt is installed, and the cluster can run virtual machines.
- The network plugin of the cluster delivers traffic between a Pod and a virtual machine that is attached to the Pod
  network with KubeVirt's bridge binding. Not every plugin does, see
  [ADR 0003](../../adr/0003-end-to-end-tests-on-hosted-runners.md).
- The boot image (see [Terms](#terms)) meets the [requirements on an image](#requirements-on-an-image).
- A PersistentVolumeClaim that `spec.bootImage.persistentVolumeClaim` names is in the namespace of the `Etcd` object,
  holds the disk image as KubeVirt expects of a PersistentVolumeClaim that a virtual machine boots from, and can be
  used by several virtual machines at the same time.
- A containerDisk that `spec.bootImage.containerDisk.image` names is a container image in the layout that KubeVirt
  expects of a containerDisk: one disk image, in `qcow2` or raw format, under `/disk/`. The nodes of the Kubernetes
  cluster can pull it with the credentials that they have; pull Secrets cannot be set.
- Unless the boot image contains etcd of the version of `spec.version` as ETCD-143 says, the virtual machines can
  download the release archives of etcd from `https://github.com/etcd-io/etcd/releases/download/` and from the hosts
  that GitHub redirects these downloads to.
- When `spec.dataDisk` is set, the Kubernetes cluster can provision, for a PersistentVolumeClaim of the storage class
  that `spec.dataDisk.storageClassName` names, or of the default storage class when it names none, a volume of the
  access mode `ReadWriteOnce` and the volume mode `Filesystem` of `spec.dataDisk.size`, which a KubeVirt virtual
  machine can use as a disk, and the virtual machine of a member can be scheduled where that volume can be attached.
- The management cluster has room for the virtual machines of the members at the size of the members (see
  [Terms](#terms)), and for one more of them while members are replaced. ETCD-229 and ETCD-230 say what happens
  when it does not.

### Requirements on an image

These are preconditions too: the operator relies on them, and does not check them. They name no distribution, as
[ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md) directs. The reference image, which the end-to-end
tests and the sample use, is named in the [plan](plan.md#the-reference-image), not here.

- The image boots on the `amd64` architecture as a KubeVirt virtual machine whose disks are virtio disks, and runs
  systemd.
- The image runs cloud-init, which reads the cloud-config of the virtual machine from the NoCloud data source, and
  supports in it: `users` with `name`, `ssh_authorized_keys`, `sudo`, `shell`, and `lock_passwd`; `chpasswd` with
  `expire` and `users`, where a password is given in plain text; `ssh_pwauth`; and `ssh_keys` and `ssh_deletekeys`.
  cloud-init 22.3 or later does.
- The image has no user named `kubernetesimal`, the login user of ETCD-120.
- The image has an SSH server that supports Ed25519 host keys, and starts accepting connections only after
  cloud-init has installed the host keys that the cloud-config gives it.
- The image has `sudo` and `bash`, and its systemd runs a service of `Type=notify`.
- The directories `/usr/local/bin`, `/etc`, `/etc/systemd/system`, and `/var/lib` are writable by `root`.
- Unless the image contains etcd of the version of `spec.version` as ETCD-143 says, the image has `curl`, `tar` that
  can read an archive compressed with gzip, and `install`, `mktemp`, and `sha256sum` that behave as those of GNU
  coreutils, including `sha256sum -c`.
- The image has `base64`, `install`, `mktemp`, and `mv` that behave as those of GNU coreutils, whether or not it
  contains etcd. The replacement of the certificates of a member (ETCD-193) uses them.
- When `spec.dataDisk` is set, the image has `blkid`, `mkfs.ext4`, and `mountpoint`, its kernel mounts ext4 file
  systems, and its udev creates the link `/dev/disk/by-id/virtio-<serial>` for a virtio disk that has a serial number.

The image needs no container runtime, no etcdadm, and no tool that issues certificates, such as OpenSSL.

An earlier member (see [Terms](#terms)) booted from an image that met the preconditions of the version that created
it, which included a default user `fedora` that may use `sudo` without a password. ETCD-124 relies on that. An
etcdadm member that is not set up when the operator is upgraded booted from an image that also has the tools of the
list above, as the Fedora images that those versions were used with do. ETCD-161 relies on that.

### Terms

- A **member** is one virtual machine that runs one etcd process which belongs to the cluster.
- A member is **ready** when its own etcd answers a health check and is a voting member of the cluster, not a
  learner. The **health check** of a member is two requests to its own etcd, each on a new connection: one for
  `/health`, which waits at most two seconds for the answer, and then a status request, which waits at most one
  second and tells whether the member is a learner. It fails when one of the two is refused or not answered in time,
  when `/health` is answered with another HTTP status than 200, or when the member is a learner. A member that is
  ready stays ready through one failed health check when the next one succeeds, as ETCD-251 says.
- The **authority** of the cluster is the certificate authority of ETCD-010, and the **private key of the authority**
  is the `tls.key` of the Secret `ca-<name>`.
- The **address** of a member is the IPv4 address that the VirtualMachineInstance of the member reports in
  `status.interfaces`, as in ETCD-035.
- A member is **set up** once etcd has been started in its virtual machine: by the operator, as ETCD-140 says, or by
  etcdadm, for an etcdadm member.
- An **etcdadm member** is a member that an earlier version of the operator set up with etcdadm. v0.1.0 and every
  version before it set up every member with etcdadm, so every earlier member is an etcdadm member.
- A **supported version** is an etcd version for which the operator pins the SHA-256 checksum of its release
  archive, as ETCD-142 says. The supported versions are at least every release of etcd from 3.5.0 to 3.5.37, from
  3.6.0 to 3.6.18, and from 3.7.0 to 3.7.5.
- The **cluster Service** is the Service that has the name of the `Etcd` object.
- The **client certificate** is the certificate in the Secret `api-client-<name>`.
- The **boot image** of an `Etcd` object is the image that its specification names for the virtual machines: the
  PersistentVolumeClaim that `spec.bootImage.persistentVolumeClaim` names, by its name, or the containerDisk that
  `spec.bootImage.containerDisk.image` names, by its reference. The boot image **changes** when the specification
  comes to name a PersistentVolumeClaim with another name, another reference of a containerDisk, or a source of the
  other kind.
- An **object without a boot image** is an `Etcd` object that has no `spec.bootImage`. The schema accepts no such
  object from a user (ETCD-007). Only an object that an earlier version stored with
  `spec.imagePersistentVolumeClaimRef`, the field that named the PersistentVolumeClaim of the boot image before
  `spec.bootImage`, is one after an upgrade: that field is no longer part of the schema, so the API server leaves it
  out of what it returns. v0.1.0 had only that field.
- The **boot image that the members boot from** is the PersistentVolumeClaim or the containerDisk that the virtual
  machines of the members of a cluster were created from, by its name or its reference.
- The **name of a member** is the name under which it appears in the member list of the cluster.
- The **first member** of a cluster is the member that the operator creates while the cluster has not become ready
  for the first time, to start the cluster, as ETCD-150 says. It stays the first member for as long as it exists.
- The **host key** of an SSH server is the key with which it proves its identity to a client during the key
  exchange, before the client authenticates.
- The **objects with expected names** of a cluster are the objects that the operator creates under a name that is
  derived from the name of the `Etcd` object or of a member: the Secrets `ca-<name>`, `api-client-<name>`,
  `peer-<name>`, and `ssh-keypair-<name>`, the cluster Service, the EndpointSlice `<name>`, and for each member its
  virtual machine (the VirtualMachineInstance `<member>`), the Secret `userdata-<member>` that holds its cloud-init
  data, the Secret `ssh-host-keypair-<member>`, the Secret `member-tls-<member>` of ETCD-131, the Service
  `<member>`, and the PersistentVolumeClaim `data-<member>` of ETCD-172, where `<member>` is the name of the member.
  The objects of the internal kinds are not among them, see [Out of scope](#out-of-scope).
- The **login user** is the user `kubernetesimal` that the operator creates in the virtual machine of a member, see
  ETCD-120.
- An **earlier member** is a member whose virtual machine was created by a version of the operator that did not
  create the login user, which is v0.1.0 and every version before it. Such a version logged in as the user `fedora`,
  the default user of the images it supported.
- The **data disk** of a member is the disk of its PersistentVolumeClaim `data-<member>` of ETCD-172, where
  `<member>` is the name of the member. A member has one only when `spec.dataDisk` was set when the member was created.
- A member **has started** once it is set up, or once it appears in the member list of the cluster under its name,
  which etcd gives it when it starts for the first time, whichever comes first. A member that is set up has started
  also while the member list cannot be read, as when the only member of a cluster is gone.
- The virtual machine of a member is **created again** when the operator creates a VirtualMachineInstance for the
  member after an earlier VirtualMachineInstance of the member is gone, and a member **comes back** when its virtual
  machine is created again after it has started.
- An object is **owned by the operator** when its `metadata.ownerReferences` has an entry with `controller: true`
  that names the `Etcd` object, for the objects whose names are derived from the name of the `Etcd` object, or the
  internal object of the member, for the objects of a member. These are the entries that the operator sets when it
  creates the objects. An object without such an entry, such as one that a user created, is not owned by the
  operator, whatever its labels or contents.
- The **validity** is the time for which the operator issues the client certificate of ETCD-011 and the serving and
  peer certificates of members, as ETCD-190 says.
- A certificate is **due** when less than a third of the validity is left until the end of its validity, or when the
  end of its validity is more than the validity after the current time.
- The **certificates of a member** are the serving and the peer certificate in its Secret `member-tls-<member>`. For
  an etcdadm member that has no such Secret, it is the certificate that the member presents on port 2379. The
  certificates of a member are due when one of them is due.
- The **certificates that a member uses** are the serving and the peer certificate in the files
  `/etc/etcd/pki/server.crt` and `/etc/etcd/pki/peer.crt` in its virtual machine: the ones that the operator
  installed last, when it set the member up or as ETCD-193 says. For an etcdadm member whose certificates the
  operator has not replaced yet, it is the certificate that the member presents on port 2379. A certificate that is
  in the Secret `member-tls-<member>` and has not been installed is not one that the member uses.
- The **grace period** is one hour, or a twelfth of the validity when the validity is less than twelve hours.
- A certificate is **overdue** when the time that is left until the end of its validity is less than a third of the
  validity minus the grace period, and it stays overdue after it has expired. A certificate that became due because
  less than a third of the validity was left is therefore overdue once it has been due for the grace period. A
  certificate that is due only because the end of its validity is more than the validity after the current time is
  not overdue. With the validity of 365 days, a certificate is due 121 days and 16 hours before it expires, and
  overdue one hour later.
- The **reported certificates** of a cluster are the client certificate, and the certificates that a member uses for
  every member that is set up and whose certificates ETCD-198 does not keep the operator from replacing: one that is
  not being removed, and whose virtual machine is the one that it was set up in. A Secret that holds no certificate
  that can be read has no reported certificate, and neither has an etcdadm member that has not presented its
  certificate to the operator yet.
- The **minor version** of a version `MAJOR.MINOR.PATCH` is `MAJOR.MINOR`. The parts of a version are compared as
  numbers, so `3.5.9` is lower than `3.5.10`. The **next minor version** after `3.5` is `3.6`, and after `3.6` it is
  `3.7`.
- A member **runs** a version when `spec.version` was that version when the operator created the member. By
  ETCD-021 and ETCD-140, it is the version of the etcd in its virtual machine.
- The **cluster version of etcd** is the version that etcd itself reports for the cluster as a whole, as
  `etcdcluster` in the answer to a request for `/version`, such as `3.6.0`. While the members run different minor
  versions, etcd keeps it at the lowest of them and works as that minor version. etcd raises it by itself once every
  member runs a later minor version, and never lowers it because a member is replaced.
- The **version of the cluster** is `status.version` of the `Etcd` object (ETCD-205). While `status.version` is not
  set, the cluster has no version in this sense, and ETCD-212 applies in place of ETCD-201 to ETCD-203.
- The **minimum patch version** before an update to `3.6` is `3.5.32`, and before an update to `3.7` it is `3.6.11`.
  These are the patch versions that the upgrade guides of etcd 3.6 and 3.7 ask every member to run first.
- An **update to the next minor version** is a change of `spec.version` to a version of the next minor version
  after that of the version of the cluster, which ETCD-204 accepts.
- The **size of the members** of an `Etcd` object is the number of virtual CPUs and the memory that
  `spec.virtualMachine` gives, `cpus` and `memory`. The **default size** is one virtual CPU and `2Gi` of memory,
  and it is the size of the members of an object without `spec.virtualMachine`. The size **changes** when the
  number of virtual CPUs or the number of bytes of the memory becomes another one. The same memory written another
  way, such as `2048Mi` for `2Gi`, is no change, and neither is setting `spec.virtualMachine` to the default size
  on an object that did not have it, or removing it from an object that had the default size.
- The **memory of a member** is the memory of the size of the members that the `Etcd` object had when the operator
  created the member. For a member that a version before `spec.virtualMachine` created, it is `2Gi`.
- The **database size in use** of a member is `dbSizeInUse`, and its **database file size** is `dbSize`, in the
  answer of the member to a status request of etcd, both in bytes. `etcdctl endpoint status -w json` shows them
  under the same names. The file size is what the file takes on the disk, and it does not shrink when keys are
  deleted or compacted; the size in use is the part of it that holds data.
- The **quota** of a member is the database file size above which its etcd refuses writes: the value of
  `quota-backend-bytes` in its configuration, or etcd's default of 2 GiB (2147483648 bytes) when the configuration
  does not set it.
- The **space alarm** is the alarm `NOSPACE` of etcd, which a member raises for the whole cluster when a write
  would take its database file size over its quota. While it is raised, every member accepts only reads and
  deletes.
- The **warning size** of a member is a fifth of the memory of the member, in bytes, rounded down, and at most
  6871947673 bytes, which is four fifths of the largest quota of ETCD-231. For the default size it is 429496729 bytes,
  about 430 MB.
- A member is **counted** for the condition `DatabaseSizeWithinLimit` when the operator runs it, it is set up, and it
  answers a status request with a certificate that ETCD-018 accepts.

## Requirements

Unless a requirement says otherwise, "the cluster" is the etcd cluster of one `Etcd` object named `<name>`, and all
objects are in the namespace of that object.

### The API

- ~~**ETCD-001**~~: Removed, superseded by ETCD-199, which makes `spec.version` required instead of giving it the
  default `3.5.1`.
- **ETCD-199**: Creating an `Etcd` object without `spec.version` is rejected, and so is an update that removes it. The
  error names the field `spec.version` and says that it is required. `spec.version` has no default.
- **ETCD-002**: An `Etcd` object that is created without `spec.replicas` gets one replica.
- **ETCD-003**: Creating or updating an `Etcd` object is rejected when `spec.version` is not a semantic version of the
  form `MAJOR.MINOR.PATCH`, such as `3.5.6`. The error names the field `spec.version`.
- ~~**ETCD-004**~~: Removed, together with the field `spec.imagePersistentVolumeClaimRef` that it was about. ETCD-008
  has the same rule for `spec.bootImage.persistentVolumeClaim`.
- **ETCD-005**: Creating or updating an `Etcd` object is rejected when `spec.replicas` is less than one. The error
  names the field `spec.replicas`.
- **ETCD-006**: The defaults of ETCD-002 and ETCD-224 and the rejections of ETCD-003, ETCD-005, ETCD-007, ETCD-008,
  ETCD-130, ETCD-170, ETCD-199, ETCD-201 to ETCD-203, ETCD-212, and ETCD-224 also apply while the operator is not
  running. ETCD-201
  to ETCD-203 and ETCD-212 then go by the `status.version` that the operator wrote last, or by its absence.
- **ETCD-007**: Creating an `Etcd` object without `spec.bootImage` is rejected, and so is an update that changes
  `spec` and leaves it without `spec.bootImage`. The error names the field `spec.bootImage` and says that it is
  required. Creating or updating an `Etcd` object is also rejected when `spec.bootImage` does not set exactly one of
  `containerDisk` and `persistentVolumeClaim`. That error names the field `spec.bootImage`. An object that sets
  `spec.imagePersistentVolumeClaimRef` is not rejected because of it: the API server drops the field, which the
  schema no longer has, and judges the object without it.
- **ETCD-008**: Creating or updating an `Etcd` object is rejected when `spec.bootImage.containerDisk.image` is set and
  is not a container image reference by digest: a repository, optionally followed by `:` and a tag, followed by
  `@sha256:` and 64 lower-case hexadecimal digits, such as `quay.io/containerdisks/ubuntu:26.04@sha256:<64 digits>`,
  or when it is longer than 512 characters. A reference by tag alone, such as `quay.io/containerdisks/ubuntu:26.04`,
  is rejected. It is also rejected when `spec.bootImage.persistentVolumeClaim` is set and its `name` is missing or
  empty. The error names the field. These are the rules of NP-002 and NP-003 of the
  [node pool specification](../nodepool/spec.md), because the field has the same type.
- **ETCD-009**: Updating an `Etcd` object may change `spec.bootImage` from one kind of source to the other, to any
  value that ETCD-007 and ETCD-008 accept. An update of an object without a boot image may set `spec.bootImage` to
  any such value, and an update that changes only its metadata, such as a label or a finalizer, is accepted while it
  has none.
- **ETCD-130**: Creating an `Etcd` object is rejected when `spec.version` is not a supported version. Updating an
  `Etcd` object is rejected when it changes `spec.version` to a version that is not supported. An update that leaves
  `spec.version` as it is is not rejected because of it, also when that version is not supported. The error names
  the field `spec.version`.

  Note: an `Etcd` object that an earlier version accepted can have a version that is not supported, such as `3.4.20`.
  Its members that are set up keep running, but the operator sets up no new member for it, by ETCD-142, so it cannot
  grow or replace a member until `spec.version` is changed to a supported version.
- **ETCD-170**: Creating or updating an `Etcd` object is rejected when `spec.dataDisk` is set and `size` is missing,
  is not a quantity, or is less than `1Gi` (1073741824 bytes), or when `storageClassName` is set and is empty or
  longer than 253 characters. The error names the field.
- **ETCD-171**: An `Etcd` object may be created with or without `spec.dataDisk`. An update may set it, remove it, or
  change it to any value that ETCD-170 accepts.

### Credentials

- **ETCD-010**: For an `Etcd` object the operator creates the Secret `ca-<name>` of the type `kubernetes.io/tls`. Its
  `tls.crt` is a self-signed certificate authority, and its `tls.key` is the matching private key.
- **ETCD-011**: The operator creates the Secret `api-client-<name>` of the type `kubernetes.io/tls`. Its `tls.crt` is
  a certificate that is signed by the certificate authority of ETCD-010 and valid for client authentication, and its
  `tls.key` is the matching private key.
- **ETCD-012**: The operator creates the Secret `ssh-keypair-<name>` of the type `kubernetes.io/ssh-auth`. Its
  `ssh-privatekey` is a private key in PEM format, and its `ssh-publickey` is the matching public key in the format
  of an `authorized_keys` line.
- **ETCD-013**: The status of the `Etcd` object names these Secrets and their keys in `caCertificateRef`,
  `caPrivateKeyRef`, `clientCertificateRef`, `clientPrivateKeyRef`, `sshPrivateKeyRef`, and `sshPublicKeyRef`.
- **ETCD-014**: Once the Secrets of ETCD-010 to ETCD-012 exist, the operator does not change their contents, however
  often the `Etcd` object is reconciled or changed, except that it replaces the client certificate as ETCD-192 says.
- **ETCD-015**: A member accepts client connections only from clients that present a certificate signed by the
  certificate authority of ETCD-010. A connection with the client certificate of ETCD-011 is accepted, and one
  without a certificate is refused.
- **ETCD-016**: The certificate that a member presents on port 2379 is signed by the certificate authority of
  ETCD-010 and is valid for server authentication under the names `<name>.<namespace>.svc` and
  `<member>.<namespace>.svc`, where `<member>` is the name of the member.
- **ETCD-017**: The operator accepts an answer through the cluster Service only from a server whose certificate is
  signed by the certificate authority of ETCD-010 and valid for the name `<name>.<namespace>.svc`. When the server
  presents any other certificate, the condition `Ready` is `False`.
- **ETCD-018**: The operator accepts an answer from a single member only when its certificate is signed by the
  certificate authority of ETCD-010 and valid for the name `<member>.<namespace>.svc` of that member. A member that
  presents any other certificate, including the certificate of another member, is not ready, and the condition
  `MembersHealthy` is `False` with a message that names it.
- **ETCD-019**: A certificate that is signed by an authority other than the one of ETCD-010 is not accepted by the
  operator, even when the operating system of the operator trusts that authority.

### Forming a cluster

- **ETCD-020**: For an `Etcd` object with `spec.replicas` of N, the operator brings up N members that form a single
  etcd cluster: every member reports the same cluster identifier, and the member list of the cluster has exactly N
  entries.
- **ETCD-021**: Every member runs the etcd version of `spec.version`.
- **ETCD-022**: When `spec.bootImage.persistentVolumeClaim` names a PersistentVolumeClaim, the virtual machine of a
  member boots from a copy of the image in that PersistentVolumeClaim. The operator does not write to that
  PersistentVolumeClaim, and several members use it at the same time.
- **ETCD-027**: When `spec.bootImage.containerDisk.image` is set, the virtual machine of a member boots from the image
  of that reference, pulled by its digest. What a member writes to its boot disk is not written to the image, and
  several members boot from the same image at the same time.
- **ETCD-023**: When `spec.loginPasswordSecretKeySelector` is set, the login user of ETCD-120 can log in on the
  console of the virtual machine of a member that is not an earlier member with the password in that Secret key.
  When it is not set, the operator sets no password for any user of such a member. An earlier member keeps the
  password that the version that created it set, for the user `fedora`, see the note under ETCD-125.
- **ETCD-024**: The SSH server of a member's virtual machine does not accept passwords, whether or not
  `spec.loginPasswordSecretKeySelector` is set.
- **ETCD-025**: Members are added to the cluster one at a time. The operator starts adding the next member only after
  the previous one is ready.
- **ETCD-026**: When the Secret that `spec.loginPasswordSecretKeySelector` names does not exist yet, or exists but
  does not have the key that it names, no members are created. Within one minute after the Secret or the key is
  created, the operator continues, without any change to the `Etcd` object.
- **ETCD-028**: Creating a cluster replaces no member. From the creation of an `Etcd` object whose specification does
  not change until its cluster has `spec.replicas` ready members for the first time, the operator creates exactly
  `spec.replicas` virtual machines of members and deletes none, unless one of them is lost, and the member list of
  the cluster never has more than `spec.replicas` entries. The first member is one of those members, and it is not replaced or removed
  afterwards either, except by what replaces or removes any member: a change of ETCD-060, a decrease of
  `spec.replicas` (ETCD-051), and the deletion of the `Etcd` object (ETCD-070). A change of the specification before
  the cluster has become ready for the first time replaces it as ETCD-064 says. When its virtual machine is lost,
  the virtual machine is created again and the member is not replaced, as ETCD-029, ETCD-174, and ETCD-178 say.
- **ETCD-029**: When the virtual machine of the first member is created again before the first member has started,
  the operator sets the first member up in the new virtual machine as ETCD-150 says, and the cluster becomes ready
  and gets its `spec.replicas` members as ETCD-028 says. No member is added to replace the first member because of
  it. Once the first member has started, ETCD-174, ETCD-177, and ETCD-178 hold for it as for every member, with
  one exception: a first member whose etcd has started, whose set-up failed before the operator could record that the
  member was set up, as in ETCD-145, and whose virtual machine is created again before the cluster has become ready
  for the first time. The operator sets such a member up in the new virtual machine as it sets up a first member
  that has not started, so its etcd may be started as a new cluster of one member again, with or without a data
  disk. No other member of the cluster is set up then, and the etcd of the earlier virtual machine is gone with that
  machine, so there is still only one cluster.

### Reaching the cluster

- **ETCD-030**: The operator creates the cluster Service, a Service named `<name>` with a port named `etcd` on port
  2379.
- **ETCD-031**: A client in the Kubernetes cluster that connects to the cluster Service on port 2379 with the client
  certificate reaches a ready member.
- **ETCD-032**: A member that is not ready, or that is being removed, receives no new connections through the cluster
  Service.
- **ETCD-033**: `status.serviceRef` names the cluster Service.
- **ETCD-034**: Two `Etcd` objects with the same name in different namespaces do not affect each other. The cluster
  Service of each one reaches only its own members, and the status of each one describes only its own members.
- **ETCD-035**: Within 30 seconds after a member becomes ready, the EndpointSlice of the cluster Service lists the
  address of the member's virtual machine as a ready endpoint, and it keeps listing it while the member stays ready
  and is not being removed. While the VirtualMachineInstance of the member reports no IPv4 address in
  `status.interfaces`, the member is not listed. When it reports an address again, or a different one, the member is
  listed with that address as a ready endpoint within 30 seconds, although nothing but the status of the
  VirtualMachineInstance has changed.

### Status

- **ETCD-040**: `status.readyReplicas` is the number of members that are ready.
- **ETCD-041**: The condition `Ready` is `True` when a request for `/health` through the cluster Service, made with
  the client certificate, is answered with the HTTP status 200. Otherwise it is `False`, and its message names the
  cause: for example that there is no cluster Service yet, that the certificates of the cluster are not prepared yet,
  that the connection was refused, that no answer came in time, that `/health` answered that there is no leader, or
  that a certificate was not accepted. The wording of the message is not part of this requirement. While the cause
  stays the same, the message stays the same from one check to the next: it holds no port of the operator's end of a
  connection, no time, and nothing else that differs between two checks that fail for the same cause. It holds no
  private key, bootstrap token, or kubeconfig.
- **ETCD-042**: The condition `MembersHealthy` is `True` when the member list of the cluster and the members that the
  operator runs are the same set, and every member in the list answers a status request. Otherwise it is `False`,
  and its message names a member that is missing, unexpected, or does not answer.
- **ETCD-043**: `status.phase` is `Deleting` once deletion of the `Etcd` object has been requested.
- **ETCD-044**: Otherwise `status.phase` is `Running` when the condition `Ready` is `True` and `status.readyReplicas`
  equals `spec.replicas`.
- **ETCD-045**: Otherwise `status.phase` is `Error` when the condition `Ready` is `False` and either
  `status.initialization.becameReady` is `true` (ETCD-114) or `status.readyReplicas` equals `spec.replicas`.
- **ETCD-046**: Otherwise `status.phase` is `Creating`.
- **ETCD-047**: When a member becomes ready, `status.readyReplicas`, `status.phase`, and the conditions show it
  within 30 seconds.
- **ETCD-048**: When a member stops being ready, `status.readyReplicas`, `status.phase`, and the conditions show it
  within five minutes.

  Note: the bounds of ETCD-047 and ETCD-048 hold while the API server accepts writes of the status. While it does
  not, ETCD-110 applies: the operator tries again, with a delay between attempts that grows, so the status can take
  longer to catch up after the API server accepts writes again.
- **ETCD-049**: The operator checks the members for the condition `MembersHealthy` whether or not the condition
  `Ready` is `True`. While `Ready` is `False`, it waits at most one second for the member list through the cluster
  Service. A member list that does not come within that time makes `MembersHealthy` `False` with a message that says
  so, as ETCD-042 requires, and is not logged as an error of the operator.

By ETCD-044 to ETCD-046, the phase is `Creating`, not `Running`, when the condition `Ready` is `True` and
`status.readyReplicas` differs from `spec.replicas`, as while a healthy cluster is resized. This is intended, for the
reason given in decision 8 of the [plan](plan.md#decisions).

A member that is ready and fails one health check is asked a second time before it counts as not ready (the
[plan](plan.md#a-second-health-check-for-a-ready-member-etcd-251-to-etcd-253)).

- **ETCD-251**: When the health check of a member that is ready fails, the operator makes the whole health check a
  second time: both requests, on new connections, with the same time limits, and with the certificates that the
  Secrets hold at that time. The second health check starts one second after the first one has failed. When it
  succeeds, the member has been ready all the time: the condition `Ready` of its `EtcdNode` object stays `True` with
  the same `lastTransitionTime`, `status.readyReplicas` and `status.phase` of the `Etcd` object do not change, the
  address of the member stays among the ready endpoints of the EndpointSlice of the cluster Service, and no member
  is added, removed, or replaced because of the failed health check.
- **ETCD-252**: When the second health check of ETCD-251 fails as well, the member is not ready, and the condition
  `Ready` of its `EtcdNode` object is `False` within ten seconds after the first of the two health checks began,
  with a message for the failure of the second one, as ETCD-115 says. There is no third health check before that.
  From then on the member is a member that is not ready, and ETCD-253 applies to it.
- **ETCD-253**: Nothing else gets a second health check. A member that is not ready becomes ready with the first
  health check that succeeds, and stays not ready with every one that fails; that holds for a member that has
  never been ready, a learner among them, and for one that stopped being ready. A member is not ready at once,
  without a health check and without a second one, when the operator finds without asking the member that it cannot
  be ready: its virtual machine is gone or is another one than the one it was set up in (ETCD-175, ETCD-177,
  ETCD-178), it has not been set up, or the Service or a Secret that the health check needs is missing.

  Note: ETCD-048 is unchanged. The second health check adds at most four seconds, one for the wait and three for
  the two requests, to the time after which a member that stopped is shown as not ready.

### Writing the status

The status of an `Etcd` object is written by two parts of the operator: one that manages the objects of the cluster,
and one that checks the health of etcd. The requirements below say what a reader of the status can rely on when a
write fails, and when both parts write at the same time.

- **ETCD-110**: When the operator cannot write the status of an `Etcd` object, it tries again until the write
  succeeds, without waiting for any other change to the object, to its members, or to the objects that belong to it.
  Once a write succeeds, the status shows the state of the cluster at the time of that write. The operator keeps
  running while it tries.
- **ETCD-111**: A write of one part of the status does not change another part. The conditions `Ready`,
  `MembersHealthy`, `VersionUpToDate`, `CertificatesUpToDate`, and `DatabaseSizeWithinLimit`, `status.version`,
  `status.certificatesExpirationTime`, and `status.initialization.becameReady` keep their
  values when the operator writes `status.phase`,
  `status.replicas`, `status.readyReplicas`, a reference, or the condition `NameConflict`, and the reverse. This also
  holds when the two writes happen at the same time, and when each of them was computed from a copy of the status
  that does not show the other.
- **ETCD-112**: Every condition in `status.conditions` has a `type`, a `status` of `True` or `False`, a `reason` that
  is not empty, a `message`, a `lastTransitionTime`, and an `observedGeneration`. `lastTransitionTime` changes only
  when the `status` of the condition changes. `observedGeneration` is the `metadata.generation` of the `Etcd` object
  that the operator had read when it last set the condition. No two conditions have the same `type`.
- **ETCD-113**: The `reason` of a condition is the one that the table below gives for its `type`, its `status`, and
  the case that applies.

  | Condition | Status | Reason | Case |
  |---|---|---|---|
  | `Ready` | `True` | `HealthCheckSucceeded` | The health check of ETCD-041 is answered with the HTTP status 200. |
  | `Ready` | `False` | `HealthCheckFailed` | Any other outcome of the health check, including no answer, no cluster Service yet, and a certificate that ETCD-017 does not accept. |
  | `MembersHealthy` | `True` | `MembersHealthy` | Every member is listed and answers, as ETCD-042 says. |
  | `MembersHealthy` | `False` | `MemberListUnavailable` | The member list of the cluster was not obtained, as in ETCD-049. |
  | `MembersHealthy` | `False` | `MemberUnexpected` | The message names a member that is in the member list and that the operator does not run. |
  | `MembersHealthy` | `False` | `MemberNotAnswering` | The message names a member that is in the member list and does not answer a status request, including one whose certificate ETCD-018 does not accept. |
  | `MembersHealthy` | `False` | `MemberMissing` | The message names a member that the operator runs and that is not in the member list. |
  | `VersionUpToDate` | `True` | `UpToDate` | Every member runs `spec.version`, and etcd reports the cluster version of its minor version, as ETCD-206 says. |
  | `VersionUpToDate` | `False` | `ClusterVersionHigher` | etcd reports a cluster version whose minor version is higher than that of `spec.version`. The message names both versions, and says that the operator does not take a cluster back to an earlier minor version and that `spec.version` has to be changed to a version of the minor version that etcd reports. |
  | `VersionUpToDate` | `False` | `MembersOfAnotherVersion` | Otherwise, when a member runs a version other than `spec.version`. The message names `spec.version`, the number of members that run it, and the number of members that run another version. |
  | `VersionUpToDate` | `False` | `ClusterVersionNotReported` | Otherwise: every member runs `spec.version`, or there is no member yet, and etcd does not report the cluster version of the minor version of `spec.version`, because it cannot be reached, has not decided its cluster version, or has not raised it yet. The message says which. |
  | `NameConflict` | `True` | `ObjectNotOwned` | An object with an expected name is not owned by the operator, as ETCD-103 says. |
  | `NameConflict` | `False` | `NoConflict` | No such object is left. |
  | `CertificatesUpToDate` | `False` | `ClientCertificateOverdue` | The client certificate is overdue, as ETCD-217 says. |
  | `CertificatesUpToDate` | `False` | `MemberCertificatesOverdue` | Otherwise, when the certificates that a member uses are overdue. |
  | `CertificatesUpToDate` | `True` | `UpToDate` | Otherwise: no reported certificate is overdue. |
  | `DatabaseSizeWithinLimit` | `False` | `QuotaExceeded` | A counted member reports the space alarm, as ETCD-233 says. |
  | `DatabaseSizeWithinLimit` | `False` | `NearLimit` | Otherwise, when the database size in use of a counted member is at or above its warning size, or has not fallen far enough below it yet, as ETCD-233 and ETCD-234 say. |
  | `DatabaseSizeWithinLimit` | `True` | `WithinLimit` | Otherwise, when at least one member is counted. |

- **ETCD-114**: `status.initialization.becameReady` is set to `true` when the condition `Ready` is `True` for the first
  time. Before that, it is absent. Once set, it is never cleared or set to `false`, also when `Ready` becomes `False`
  again and while the `Etcd` object is being deleted.
- **ETCD-115**: Each member has an `EtcdNode` object, and while the member is not ready, the condition `Ready` of that
  object is `False` with the reason `HealthCheckFailed` and a message that says why, whichever check found it: for
  example that the connection to the member was refused, that the member did not answer in time, that `/health`
  answered that the member has no leader, that the member is a learner, that a certificate was not accepted, that
  the member has not been set up in its current virtual machine, or that its virtual machine cannot be scheduled
  (ETCD-230). While the cause stays the same, the message stays
  the same from one check to the next: it holds no port of the operator's end of a connection, no time, and nothing
  else that differs between two checks that fail for the same cause. The message holds no private key, bootstrap
  token, or kubeconfig. While the member is ready, the condition is `True` with the reason `HealthCheckSucceeded`.
  `lastTransitionTime` changes only when the `status` of the condition changes, as ETCD-112 says for the conditions
  of the `Etcd` kind.

### Changing the size

- **ETCD-050**: When `spec.replicas` is increased, the operator adds members as ETCD-025 says, until the cluster has
  that many. Members that exist are kept.
- **ETCD-051**: When `spec.replicas` is decreased, the operator removes members until the cluster has that many. It
  removes them one at a time, and starts removing the next only after the previous one is gone from the member list.
- **ETCD-052**: A member that is removed is taken out of the member list of the cluster before its virtual machine is
  deleted.
- **ETCD-053**: A member whose virtual machine does not answer, or no longer exists, can still be removed. It is taken
  out of the member list through the members that remain.

  Note: a member that is the only one to have joined the cluster cannot be taken out of the member list, because no
  member remains to go through, and etcd does not remove its last member. ETCD-052 and ETCD-053 do not apply to it: its
  virtual machine is deleted without taking it out of the member list. That happens to the first member of a new
  cluster when it is replaced before another member has joined, as in ETCD-064.

### Changing the version or the image

- **ETCD-060**: When `spec.version`, the boot image, `spec.loginPasswordSecretKeySelector`, `spec.dataDisk`, or the
  size of the members changes, the operator replaces every member with a new one that is built from the changed
  specification. When it
  has finished, the cluster has `spec.replicas` members again, all of them new.
- **ETCD-061**: During the replacement the operator adds a new member and waits until it is ready before it removes
  an old one. The cluster never has fewer than `spec.replicas` ready members because of the replacement, and never
  more than `spec.replicas` plus one members. The one exception is the election of a new leader that follows when the
  operator removes the member that is the leader: during it, a remaining member may answer its health check that it
  has no leader, and so not be ready, as long as it is healthy again two seconds after that answer.
- **ETCD-062**: Data that was written to the cluster before the replacement can be read from it afterwards.
- **ETCD-063**: When the specification changes again while a replacement is in progress, the cluster ends up with
  `spec.replicas` members that are all built from the latest specification.
- **ETCD-064**: When the specification changes before the cluster has become ready for the first time, the cluster is
  built from the latest specification.
- **ETCD-065**: When a change of ETCD-060 replaces the first member after the cluster has become ready for the
  first time, also in a cluster whose only member is the first member, the operator follows the order of ETCD-061: it
  adds the new member and waits until it is ready before it removes the first member. Nothing but such a change
  makes the operator replace the first member, see ETCD-028.
- **ETCD-066**: Once the cluster has become ready for the first time, the operator does not remove a member while no
  other member of the cluster is ready, whether it replaces members or `spec.replicas` has been decreased. A member
  that is not ready is removed before its replacement is added only when a ready member remains. Deleting the `Etcd`
  object is not affected, see ETCD-070 and ETCD-071.

- ~~**ETCD-067**~~: Removed, together with the field `spec.imagePersistentVolumeClaimRef`: there is no second field
  left to move the name of a PersistentVolumeClaim to. ETCD-068 says what happens when an object that had the field
  gets `spec.bootImage`.
- **ETCD-068**: When the operator is upgraded from a version that did not have `spec.bootImage`, the members of the
  clusters that exist are kept. Every `Etcd` object of such a version is an object without a boot image after the
  upgrade, and ETCD-213 holds for it. When `spec.bootImage.persistentVolumeClaim` of it is then set to the name that
  its `spec.imagePersistentVolumeClaimRef` had, no member is replaced or removed, and no virtual machine is created
  again, because of the upgrade or of that update.
- **ETCD-213**: While an `Etcd` object is an object without a boot image, the operator keeps the members of its
  cluster and the boot image that they boot from. It adds, replaces, and removes no member, and starts no replacement
  of members. A member that stops being ready stays a member, and is ready again once its etcd answers again.
  Deleting the object works as ETCD-070 and ETCD-071 say.
- **ETCD-214**: While an `Etcd` object is an object without a boot image, the operator records an event of the type
  `Warning` with the reason `BootImageMissing` for it. The event says that `spec.bootImage` is not set, that the
  members are kept as they are until it is set, and that setting `spec.bootImage.persistentVolumeClaim` to the name
  of the PersistentVolumeClaim that the members boot from replaces no member. The operator records it within one
  minute after the object has become one, and again at least every 30 minutes for as long as it is one, so that the
  event can be found at any time, although the API server deletes an event one hour after it was last recorded by
  default.
- **ETCD-215**: Once an object without a boot image gets `spec.bootImage`, the operator treats it as any other
  `Etcd` object: when the boot image differs from the boot image that the members boot from, it replaces every member
  as ETCD-060 says, and a change of `spec.replicas` is applied as ETCD-050 and ETCD-051 say.
- **ETCD-069**: When the operator is upgraded from a version that replaced the first member of every cluster right
  after the cluster had become ready for the first time, the members of every cluster in which that replacement is
  over are kept: no member is replaced or removed, and no virtual machine is created again, because of the upgrade.
  A cluster that is being created during the upgrade, which is one that has not become ready for the first time or
  one whose first member the earlier version had not finished replacing, ends up with `spec.replicas` ready members
  that are built from its specification. Its first member may be replaced once because of the upgrade, in the order
  of ETCD-065 once the cluster has become ready for the first time, and ETCD-155 holds throughout.
- **ETCD-200**: When the operator is upgraded from a version in which `spec.version` was optional and defaulted to
  `3.5.1`, every `Etcd` object that exists keeps the `spec.version` it has, also when it got it from that default,
  and can still be updated. No member is replaced or removed, and no virtual machine is created again, because of the
  upgrade.

The exception of ETCD-061 exists because the leader of the cluster is an old member, so a replacement of every
member has to change the leader at least once, and etcd has no leader for a moment whenever its leader changes, even
when the old leader hands the leadership over before it is removed. A member answers its health check that it is not
ready during that moment. Two seconds is twice the election timeout of etcd that the members run with (one second,
etcd's default), which is the longest that etcd waits before it starts an election. The exception covers only that
moment: a remaining member that is not ready for any other reason, or for longer, counts as before.

ETCD-066 does not apply before the cluster has become ready for the first time, because a cluster that has never been
ready holds no data. Without this exception, a first member that cannot become ready under the original
specification could not be replaced, not even after the user fixes the specification, and ETCD-064 could not hold.

### Updating the minor version

A change of `spec.version` replaces every member, as ETCD-060 to ETCD-066 say. This section says which changes of
the version are accepted, what an update to the next minor version does, and what a user sees of it. etcd supports
an update by one minor version at a time. It also has a procedure to go back by one minor version, which restarts
the members in place with the older binary after `etcdctl downgrade enable`, but the operator changes a version only
by replacing members, and in the experiment below a new member of an earlier minor version did not start in such a
cluster, also after `etcdctl downgrade enable`. So the operator does not support downgrades. The experiment of
[#719](https://github.com/kkohtaka/kubernetesimal/issues/719#issuecomment-8180083662) showed that replacing the
members carries out an update to the next minor version, that a change to a lower minor version is never carried out
and loses nothing, and that a change that skips a minor version is carried out in a state that etcd does not support.

The rules compare a new `spec.version` with the version of the cluster, not with the `spec.version` before the
update. That is what lets a user go back while an update is in progress, when the cluster still works as the earlier
minor version, and what keeps two updates in a row from skipping a minor version or the minimum patch version while
a member of an earlier version is left.

- **ETCD-201**: Updating an `Etcd` object is rejected when it changes `spec.version` to a version whose minor version
  is lower than the minor version of the version of the cluster, or whose major version is another one. The error
  names the field `spec.version`, and its message says that the change lowers the minor version and names the version
  of the cluster.
- **ETCD-202**: Updating an `Etcd` object is rejected when it changes `spec.version` to a version whose minor version
  is more than one above the minor version of the version of the cluster, such as to `3.7.5` while the version of the
  cluster is `3.5.37`. The error names the field `spec.version`, and its message says that the change skips a minor
  version and names the version of the cluster.
- **ETCD-203**: Updating an `Etcd` object is rejected when it changes `spec.version` to a version of the next minor
  version after that of the version of the cluster, and the version of the cluster is lower than the minimum patch
  version: lower than `3.5.32` for a change to `3.6`, and lower than `3.6.11` for a change to `3.7`. The error names
  the field `spec.version`, and its message names the version of the cluster and the minimum patch versions.
- **ETCD-204**: Every other change of `spec.version` to a supported version is accepted: to a version of the minor
  version of the version of the cluster, with a higher or a lower patch version, and to a version of the next minor
  version when the version of the cluster is at least the minimum patch version. So while an update from `3.6.18` to
  `3.7.5` is in progress and `status.version` is still `3.6.18`, a change back to `3.6.18`, to another `3.6` version,
  and to another `3.7` version are all accepted. An update that leaves `spec.version` as it is is never rejected by
  ETCD-201 to ETCD-203 or ETCD-212, whatever `spec.version` and `status.version` are, and neither is the creation
  of an object. ETCD-201 to ETCD-203 compare numbers and also apply when the version of the cluster is not a
  supported version.
- **ETCD-212**: While `status.version` is not set, updating an `Etcd` object is rejected when it changes
  `spec.version` to a version of another minor or major version than the `spec.version` that the object has. The
  error names the field `spec.version`, and its message says that the operator has not reported the version of the
  cluster in `status.version` yet. A change to another patch version of the same minor version is accepted then.
  ETCD-212 does not apply when the `spec.version` that the object has is not of the form `MAJOR.MINOR.PATCH`.
- **ETCD-205**: `status.version` is the lowest version that a member of the cluster runs. Every member that the
  operator runs counts, from the time the operator creates it until its virtual machine is deleted, also one that
  has not started and one that is being removed. The operator writes `status.version` only while etcd reports,
  through the cluster Service, the cluster version of the minor version of that lowest version. While etcd reports
  another cluster version or none, or cannot be reached, `status.version` keeps the value it has. It is absent until
  it is written for the first time. Within one minute after the lowest version and the cluster version of etcd have
  come to agree, `status.version` shows that lowest version.
- **ETCD-206**: The condition `VersionUpToDate` is `True` when every member that ETCD-205 counts runs `spec.version`
  and etcd reports, through the cluster Service, the cluster version of the minor version of `spec.version`.
  Otherwise it is `False`, with the reason and the message that ETCD-113 gives. It shows a change of what it
  depends on within one minute. An update of the version is complete when the condition is `True` with an
  `observedGeneration` of the `metadata.generation` that the change of `spec.version` gave the object.
- **ETCD-207**: An update to the next minor version is carried out as ETCD-060 to ETCD-066 say: every new member is
  added as a learner and promoted, as ETCD-151 says, ETCD-061 holds throughout, and ETCD-062 holds. This holds for an
  update from `3.5` to `3.6` and from `3.6` to `3.7`, from every supported version that ETCD-203 allows. When the
  update is complete, every member runs the new version, a request for `/version` to each member answers with the new
  version as `etcdserver` and with the cluster version of its minor version, and `status.version` is `spec.version`.
- **ETCD-208**: When `spec.version` is changed back to a version of the minor version of the version of the cluster
  while an update to the next minor version is in progress, the cluster ends up with `spec.replicas` members that
  all run that version, as ETCD-063 says. The cluster version of etcd stays at the earlier minor version throughout,
  ETCD-061 holds throughout, and ETCD-062 holds.
- **ETCD-209**: While `spec.version` has a lower minor version than the cluster version of etcd, as after a change
  that ETCD-201 did not reject because `status.version` had not caught up, the operator removes no member that runs
  a version of the minor version that etcd reports, the condition `VersionUpToDate` is `False` with the reason
  `ClusterVersionHigher`, and ETCD-062 holds. When `spec.version` is then changed to the version that those members
  run, which ETCD-204 accepts, the operator removes every member that it had created for the lower version, taking
  its entry out of the member list as ETCD-052 and ETCD-153 say, replaces no other member, and the condition
  `VersionUpToDate` becomes `True`.
- **ETCD-210**: While the operator replaces the members of a cluster (ETCD-060), of which an update to the next
  minor version is one case, or removes members because `spec.replicas` was decreased (ETCD-051), in a cluster that
  the API server of a `ControlPlane` object uses and whose `spec.replicas` is three or more before and after the
  change, a client of that API server that sends it one request to list the ConfigMaps of a namespace and one
  request to patch a ConfigMap every second, and waits at most ten seconds for each answer, gets a successful
  answer to every request, except as ETCD-239 says, from the change of the `Etcd` object until the cluster has
  `spec.replicas` members, all built from its specification, and no other member. For a change of `spec.version`
  that is until the update is complete (ETCD-206).
- **ETCD-239**: The one exception to ETCD-210 is the moment in which the leadership of the cluster moves because
  the operator asked for it (ETCD-241). For each such move, requests to patch may fail that the client sent within
  one interval of less than one second, counted from the time at which the first of the failed requests was sent to
  the time at which the last of them was sent. The leadership moved between the last request that succeeded before
  the interval and the first that succeeded after it. No request to patch fails outside such an interval, and no
  request to list fails at all. The client of ETCD-210, which sends one request to patch a second, so has at most
  one failed request for each move. By ETCD-243 that is at most one in a change, and at most two in a change that
  begins while a replacement is in progress. Each failed request is answered with a server error within the ten
  seconds that the client waits. A change of the `Etcd` object while a change is in progress (ETCD-063) is a change
  of its own.
- **ETCD-240**: Every request to patch of the client of ETCD-210 that was answered with success is applied: when
  each request writes a key of its own, every such key is in the ConfigMap after the change.
- **ETCD-211**: When the operator is upgraded from a version that did not have ETCD-201 to ETCD-206, every `Etcd`
  object that exists stays as it is and can still be updated: an update that leaves `spec.version` as it is is
  accepted, whatever version the object has, and a change of `spec.version` is judged by ETCD-201 to ETCD-204 and
  ETCD-212. No
  member is replaced or removed, and no virtual machine is created again, because of the upgrade. Within one minute
  after the operator has started, every `Etcd` object whose cluster answers has the condition `VersionUpToDate`, and
  has `status.version` when ETCD-205 lets the operator write it.

What a user sees of an update from `3.6.18` to `3.7.5`, by ETCD-205 and ETCD-206:

| Moment | `status.version` | `VersionUpToDate` |
|---|---|---|
| Before the change | `3.6.18` | `True`, `UpToDate` |
| Members are being replaced | `3.6.18` | `False`, `MembersOfAnotherVersion` |
| The last old member is gone, and etcd has not raised its cluster version yet | `3.6.18` | `False`, `ClusterVersionNotReported` |
| etcd reports the cluster version `3.7.0` | `3.7.5` | `True`, `UpToDate` |

Until the last row, a change back to `3.6` is accepted (ETCD-204) and carried out (ETCD-208). From the last row on,
it is rejected (ETCD-201): the update is complete, and the operator has no way back (see
[Known limitations](#known-limitations)). `status.version` lags behind the cluster by up to a minute, and is not
written while the operator does not run, so a change back that arrives in that time can be accepted although etcd
has raised its cluster version. ETCD-209 says what happens then: nothing is lost, the condition names the cause, and
the change forward again is always accepted.

While `status.version` is not set, nothing says which versions the members run: on a new object until its first
member answers, and after an upgrade of the operator until the operator has reported (ETCD-211). The `spec.version`
before the update cannot stand in for it, because two changes in a row, such as from `3.5.37` to `3.6.18` and on to
`3.7.5`, would then each be accepted while members of `3.5` are left. So ETCD-212 lets only the patch version change
in that time. A cluster that never reports a version, because it was created with a version that does not work for
it, is deleted and created again.

ETCD-205 counts a member of a lower version from the time it is created, so a change to a lower patch version
lowers `status.version` at once, and counts a member of a higher version only once no lower one is left. So every
member runs at least `status.version`, which is what the minimum patch version of ETCD-203 is about: the
upgrade guides of etcd ask that every member runs it, not that `spec.version` names it. The reason is a known defect
of etcd: until 3.5.20, the promotion of a learner was not written to the store that etcd 3.6 reads its members from,
and until 3.5.24 a new member could take that wrong state over from an old one
([etcd-io/etcd#19557](https://github.com/etcd-io/etcd/issues/19557),
[etcd-io/etcd#20793](https://github.com/etcd-io/etcd/issues/20793)). Every member but the first one of a cluster of
this operator is a promoted learner (ETCD-151).

ETCD-210 is about the API server. It promises nothing to a client that talks to etcd itself through the cluster
Service. Such a client can lose a request in the second in which a member is removed, as 2 of about 2,400 requests
did in the experiment of #719, and has to try again itself. ETCD-061 and ETCD-062 hold for it as for everyone.

Corrected on 2026-12-30: until then this note said that ETCD-210 promises what the experiment of #719 measured for
the API server, "whose etcd client tries a request again when a member goes away", and that no request failed in
about 3,100. The count is what that experiment saw, with one request to patch a second. The explanation was wrong.
The etcd client of the API server tries a request that reads again, and a request that writes only while it has no
connection at all. A write that is in flight when its member stops, is removed, or gives the leadership away is
answered with an error, and the API server passes the error on (issue #838). So ETCD-210 never held for writes,
and it holds since this revision only with the exception of ETCD-239 and with what ETCD-241 to ETCD-247 make the
operator do before it removes a member. A request to patch that fails as ETCD-239 allows may have been applied all
the same: a client that needs to know reads the object again before it sends the request again.

The revision for issue #838 is not implemented yet. See
[Differences from the current behavior](#differences-from-the-current-behavior).

A change that skips a minor version or lowers it and that a version before ETCD-201 to ETCD-203 accepted is not
undone by the upgrade (ETCD-211). The operator carries a skip out as before, and ETCD-209 holds for a lowered
version.

### Deleting

- **ETCD-070**: When an `Etcd` object is deleted, the operator deletes the virtual machines of all members, the
  cluster Service, and the Secrets of ETCD-010 to ETCD-012. The `Etcd` object is gone only after the virtual machines
  are gone. An object that the operator does not own is not deleted, as ETCD-104 says.
- **ETCD-071**: Deleting an `Etcd` object does not depend on its members. It completes when the virtual machines do
  not answer, when etcd in them is not running, and when the cluster has lost its quorum.
- **ETCD-072**: While an `Etcd` object is being deleted, every reference in its status names an object that exists.
  The operator clears `caCertificateRef`, `caPrivateKeyRef`, `clientCertificateRef`, `clientPrivateKeyRef`,
  `peerCertificateRef`, `peerPrivateKeyRef`, `sshPrivateKeyRef`, `sshPublicKeyRef`, `serviceRef`, and
  `endpointSliceRef` once the object that the reference names is gone, and not before. The operator deletes the
  EndpointSlice `<name>` after the cluster Service, so that no reference is left when the deletion completes.

### Staying in operation

- **ETCD-080**: When the operator cannot create or update an object that belongs to an `Etcd` object, it tries again
  until it succeeds. The operator keeps running, and the status of the `Etcd` object keeps the values it had.
  Note: the `observedGeneration` of a condition still follows ETCD-112, so it changes when the operator checks the
  cluster again after a change of the `Etcd` object, and the condition `VersionUpToDate` still follows ETCD-206, so it
  shows a change of `spec.version`, while the other values of the status stay as they were.
- **ETCD-081**: An `Etcd` object whose virtual machines do not answer does not hold up other `Etcd` objects. A
  cluster that is created while another one is in that state becomes ready as it would otherwise.
- **ETCD-082**: When the operator restarts, the clusters keep running, and no member is replaced or removed because of
  the restart.

### The SSH server of a member

- **ETCD-090**: The SSH server of a member's virtual machine presents an Ed25519 host key that the operator generated
  for that member before it created the virtual machine. No two members, of the same cluster or of different ones,
  have the same host key.
- **ETCD-091**: For each member the operator creates the Secret `ssh-host-keypair-<member>`, where `<member>` is the
  name of the member. Its `ssh-publickey` is the host key of ETCD-090 in the format of an `authorized_keys` line. The
  operator does not change the Secret for as long as the member exists, and deletes it with the member, unless it
  does not own it (ETCD-104).
- **ETCD-092**: The operator runs a command on the virtual machine of a member only when the SSH server it reached has
  proven that it holds the host key of ETCD-090 of that member. To a server that presents any other host key,
  including the host key of another member, the operator does not authenticate and sends no command.
- **ETCD-093**: A member whose SSH server presents another host key is not set up and does not become ready. The
  operator tries again, and sets the member up once its SSH server presents the right key. When the Secret of
  ETCD-091 does not exist for a member that has a virtual machine, the operator does not log in to that member and
  does not create a new key.
- **ETCD-094**: A failed check of ETCD-092 does not keep a member from being removed (ETCD-052, ETCD-053) or an `Etcd`
  object from being deleted (ETCD-071).

### Objects with expected names that the operator does not own

- **ETCD-100**: When an object with an expected name exists and is not owned by the operator, the operator leaves it
  as it is: it does not update it, does not add an owner reference to it, and does not delete it. Its metadata, its
  specification, and its data stay as they are.
- **ETCD-101**: The operator does not use an object with an expected name that it does not own. It does not name the
  object in the status of the `Etcd` object, gives no virtual machine the contents of such a Secret, and runs no
  command on a virtual machine that it does not own.
- **ETCD-102**: While an object with an expected name is not owned by the operator, the operator makes no progress
  past it. While one of the objects whose names are derived from the name of the `Etcd` object is not owned, the
  operator adds, removes, and replaces no members. While the cloud-init Secret, the Secret
  `ssh-host-keypair-<member>`, the Service, or the PersistentVolumeClaim `data-<member>` of a member is not owned, the
  operator creates no virtual machine for that member. While the virtual machine of a member or its Secret `member-tls-<member>` is not owned, the member is
  not set up and does not become ready. Within one minute after the object is gone, the operator continues and creates an object of its own in its
  place, without any change to the `Etcd` object.
- **ETCD-103**: While an object with an expected name is not owned by the operator, the condition `NameConflict` of
  the `Etcd` object is `True`, and its message names the kind and the name of that object. When the condition becomes
  `True`, and whenever it comes to name another object, the operator records an event of the type `Warning` with the
  reason `NameConflict` for the `Etcd` object, whose note names the kind and the name of the object. Within one
  minute after no such object is left, the condition is `False`. An `Etcd` object for which the operator never found
  such an object has no condition `NameConflict`.
- **ETCD-104**: When an `Etcd` object is deleted or a member is removed, the operator does not delete an object with
  an expected name that it does not own. The deletion or the removal completes while that object is still there, and
  the object stays as it is.

### The login user

The operator does not rely on the default user of an image, which differs between distributions. It creates a user
of its own, as [ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md) decides.

- **ETCD-120**: The virtual machine of every member that the operator creates has the login user, `kubernetesimal`,
  which cloud-init creates from the cloud-config that the operator gives the virtual machine. The public key of
  ETCD-012 is the only key in the authorized keys of the login user, the login user can run any command as `root`
  with `sudo` without being asked for a password, and its login shell is `/bin/bash`.
- **ETCD-121**: The operator logs in over SSH to the virtual machine of a member that is not an earlier member as the
  login user, and as no other user.
- **ETCD-122**: The cloud-config of a member that the operator creates sets up no user other than the login user. The
  default user of the image, the one that cloud-init creates when a cloud-config does not list its users, is not
  created, and with the private key of ETCD-012 no user other than the login user can run a command over SSH.
- **ETCD-123**: When the operator is upgraded from a version that did not create the login user, the earlier members
  are kept. No member is replaced or removed, and no virtual machine is created again, because of the upgrade.
- **ETCD-124**: The operator logs in over SSH to an earlier member as the user `fedora`, as the version that created
  it did. An earlier member that had not been set up when the operator was upgraded is set up, and becomes ready.
- **ETCD-125**: Every member that the operator adds after the upgrade, because `spec.replicas` is increased or
  because members are replaced (ETCD-060), satisfies ETCD-120 to ETCD-122, also in a cluster whose other members are
  earlier members.

Note: the operator does not replace earlier members by itself, by ETCD-123, so a cluster that was created before the
upgrade keeps relying on the user `fedora` until its members are replaced. Any change of ETCD-060 replaces them all,
for example the move from a Fedora image to the reference image of the [plan](plan.md#the-reference-image). Until
then, the console password of an earlier member, if `spec.loginPasswordSecretKeySelector` was set when it was
created, belongs to the user `fedora`, because its cloud-config is not changed. A cluster that is created after the
upgrade has no earlier members.

### The certificates of a member

The operator issues the certificates of every member that it sets up, in the management cluster. The private key of
the authority does not leave it, as [ADR 0010](../../adr/0010-what-replaces-etcdadm.md) decides.

- **ETCD-131**: For each member, the operator creates the Secret `member-tls-<member>`, where `<member>` is the name of
  the member, after the member has an address, and not before. Its key `ca.crt` is the certificate of the authority,
  `server.crt` and `server.key` are the serving certificate of ETCD-132 and its private key, and `peer.crt` and
  `peer.key` are the peer certificate of ETCD-133 and its private key, all in PEM format.
- **ETCD-132**: The serving certificate is signed by the authority, is valid for server authentication under the
  names of ETCD-016, and is the certificate that a member set up by the operator presents on port 2379.
- **ETCD-133**: The peer certificate is signed by the authority, is valid for server authentication and for client
  authentication, and is valid for the IP address that was the address of the member when the certificate was issued
  and for the name `<member>.<namespace>.svc`. A member set up by the operator presents it on port 2380, and when it
  connects to the port 2380 of another member.
- **ETCD-134**: A member set up by the operator accepts connections on port 2380 only from clients that present a
  certificate signed by the authority. A connection without a certificate is refused.
- **ETCD-135**: Every certificate that the operator issues, the authority of ETCD-010, the client certificate of
  ETCD-011, the certificate of the Secret `peer-<name>`, and the serving and peer certificates of every member, gets a
  serial number that no other certificate that the operator has issued has, whether that certificate belongs to the
  same `Etcd` object or to another one. In particular, no certificate that the operator issues gets the serial number
  2019. Every such serial number is positive and at most 20 octets long.

  Note: a certificate that exists when the operator is upgraded keeps its serial number, by ETCD-014, and is not
  issued again. Before this requirement, every certificate that the operator issued had the serial number 2019, so in
  a cluster that was created before the upgrade the authority, the client certificate, and the certificate of
  `peer-<name>` still share it. ETCD-135 is about the certificates issued after the upgrade.
- **ETCD-136**: Once a member is set up, the operator does not change its Secret `member-tls-<member>` for as long as
  the member exists, except as ETCD-175, ETCD-193, and ETCD-197 say, and deletes it with the member, unless it does
  not own it (ETCD-104). When the address of a member that is not set up yet is no longer the address that its peer
  certificate names, the operator issues the certificates of the Secret again before it sets the member up.
- **ETCD-137**: Neither the private key of the authority nor the private key of the client certificate of ETCD-011 is
  in the virtual machine or in the Secret `userdata-<member>` of a member that is not an etcdadm member. An etcdadm
  member keeps what the version that created it put there, also when the operator sets it up (ETCD-161), see the note
  under ETCD-163.

### Setting up a member

- **ETCD-140**: The operator sets up a member only after its Secret `member-tls-<member>` exists, and only over SSH,
  as ETCD-092 allows. Once a member is set up, its virtual machine has: the etcd binary of `spec.version` as
  `/usr/local/bin/etcd`; the certificate of the authority and the certificates and private keys of ETCD-131 in
  `/etc/etcd/pki/`, as `ca.crt`, `server.crt`, `server.key`, `peer.crt`, and `peer.key`, where the two private keys
  are owned by `root` and can be read by no other user; the configuration of etcd in `/etc/etcd/etcd.yaml`; and the
  data of etcd in `/var/lib/etcd`, a directory that only `root` can enter. The member advertises the client URL
  `https://<address>:2379` and the peer URL `https://<address>:2380`, where `<address>` is the address of the member,
  and its name in the member list is the name of the member.
- **ETCD-141**: In the virtual machine of a member that the operator set up, etcd runs as the systemd unit
  `etcd.service`. The unit is enabled, so that etcd starts again when the virtual machine reboots, and it restarts
  etcd when etcd exits with an error.
- **ETCD-142**: When `/usr/local/bin/etcd` in the virtual machine of a member that is being set up does not exist, or
  does not report the version of `spec.version` as ETCD-143 says, the virtual machine downloads the archive
  `etcd-v<version>-linux-amd64.tar.gz` of that version from the release of etcd on GitHub, and installs `etcd` and
  `etcdctl` from it into `/usr/local/bin` only when its SHA-256 checksum is the one that the operator pins for that
  version. An archive with any other checksum is not installed, the member is not set up and does not become ready,
  and the operator tries again. For a version without a pinned checksum, nothing is downloaded or installed, and the
  member is not set up.
- **ETCD-143**: When the first line that `/usr/local/bin/etcd --version` prints in the virtual machine of a member that
  is being set up is `etcd Version: <version>`, where `<version>` is the version of `spec.version`, the virtual machine
  downloads nothing, and that binary is used as it is.
- **ETCD-144**: Setting up a member downloads nothing into its virtual machine but the archive of ETCD-142. In
  particular, no etcdadm is downloaded, installed, or run.
- **ETCD-145**: When the operator sets up a member again, as it does when it could not record that the member was
  set up, the member list of the cluster keeps exactly one entry for the member, and an etcd that already runs in its
  virtual machine keeps running without a restart.
- **ETCD-146**: The private keys of ETCD-131 reach the virtual machine of a member only through the SSH connection of
  ETCD-140 or of ETCD-193, and are never part of the command line of a process in the virtual machine.
- **ETCD-147**: When setting up a member fails, the operator tries again, at most five minutes after the end of the
  attempt that failed, for as long as the member exists, without any change to the `Etcd` object or to the `EtcdNode`
  object of the member. This holds whatever made the attempt fail: the setup in the virtual machine, such as the
  download of ETCD-142, that failed or did not finish in time, a virtual machine that did not answer, a request to etcd
  or to the API server of the management cluster that failed, or the certificates of the member that could not be
  issued. It holds as well when the operator sets up a member again in a new virtual machine (ETCD-174).

### Adding and removing members

- **ETCD-150**: A member that the operator creates before the cluster has become ready for the first time, the first
  member, starts as a new cluster of one member, whose configuration names only that member, unless ETCD-155 says
  otherwise. The operator makes no change to the membership of a cluster for it. By ETCD-025 and ETCD-064 there is
  one such member at a time. The first member keeps its place in the cluster when the other members are added, as
  ETCD-028 says.
- **ETCD-151**: Every member that the operator creates after the cluster has become ready for the first time, and a
  first member that ETCD-155 keeps from starting a new cluster, is added to the member list through the cluster
  Service before its etcd starts, as a learner with the peer URL of ETCD-140. Its etcd then starts with the members that etcd returned for the
  addition, and joins the existing cluster. The operator promotes the learner to a voting member once etcd accepts the
  promotion. Until then, the member is not ready.
- **ETCD-152**: When etcd refuses to add, promote, or remove a member because a member has started too recently,
  with the error `etcdserver: unhealthy cluster`, or refuses to promote a learner because the learner has not caught up
  with the leader yet, the operator tries again no later than ten seconds after each refusal, without any change to
  the `Etcd` object, and does not log the refusal as an error of the operator.
- **ETCD-153**: When a member is removed after it was added to the member list but before its etcd started, its entry
  in the member list, which has the peer URL of ETCD-140 and no name, is taken out of the member list before the
  virtual machine is deleted, as ETCD-052 says.
- **ETCD-154**: When a member is removed, the operator runs no command in its virtual machine except the one that
  stops its etcd, as ETCD-244 and ETCD-247 say. When its `Etcd` object is deleted, the operator runs no command in the
  virtual machine of any of its members. A member leaves the member list only through the cluster, as ETCD-052 and
  ETCD-053 say.
- **ETCD-155**: The operator starts the etcd of a member as a new cluster only for a first member, and only while no
  other member of the cluster is set up. A first member whose set-up starts while another member of the cluster is set
  up joins the cluster of that member as ETCD-151 says, and reports its cluster identifier. A member that has started is
  never started as a new cluster again, whether its virtual machine is created again (ETCD-174, ETCD-177, ETCD-178),
  the operator restarts, or the operator is upgraded (ETCD-069). The one exception is the first member in the case
  of ETCD-029, which can only happen before the cluster has become ready for the first time. So the members of an
  `Etcd` object whose cluster has become ready for the first time never form a second cluster.

### Removing a member while the cluster is in use

The removal of a member begins when the operator marks the internal object of the member for deletion. A member
*answers* when its etcd answers a request of the operator for its status. A *voting member* is a member that is not a
learner.

- **ETCD-241**: Before the operator stops the etcd of a member that leads the cluster, or takes such a member out of
  the member list, it asks etcd to move the leadership to another voting member, and goes on only once another member
  leads. It asks for the member that was created first among the voting members that are built from the present
  specification of the `Etcd` object, are ready, and are not being removed. When members that are built from the
  present specification and are not being removed exist, and none of them is a ready voting member, the operator
  waits until one is: it asks for no move, does not stop the etcd of the member that leads, and does not take it out
  of the member list. When no member that is built from the present specification exists apart from members that
  are being removed, there is nothing to wait for, and the operator asks for another voting member that has
  started. When there is none either, or when the member that is removed does not answer, it goes on without a move
  (ETCD-053). While etcd does not move the leadership, the member is kept, and the operator asks again no later than
  ten seconds after. The operator asks etcd to move the leadership at no other time.
- **ETCD-250**: While the operator waits as ETCD-241 says, the member that leads stays in the member list and keeps
  leading, its virtual machine stays, and the operator removes no other member and adds none. The member receives
  no new connection through the cluster Service, as ETCD-032 says of a member that is being removed, and the `Etcd`
  object shows the member that is not ready as it shows every such member (ETCD-040, ETCD-042). The wait has no end
  of its own. It ends when a member that is built from the present specification becomes ready, when the
  specification of the `Etcd` object is changed, after which ETCD-241 is read with the new specification, or when
  the `Etcd` object is deleted.
- **ETCD-242**: When `spec.replicas` is decreased, the operator removes a member that is not ready before one that
  is, and among those that are ready the one that was created last.
- **ETCD-243**: During one change of ETCD-210 that begins while no other change is in progress, the leadership moves
  exactly once because of the operator when the change removes the member that leads when it begins, to a member
  that the change does not remove, and not at all otherwise. A change that begins while a replacement is in progress
  (ETCD-063) can have one move before that one, and no more: when the operator removes a member that leads before
  the first member of the latest specification exists, the leadership moves to another voting member that has
  started, as ETCD-241 says, and from that member to a member of the latest specification when it is removed in
  turn. A request to move that etcd does not carry out, and an election that follows the failure of a member, are
  not counted.
- **ETCD-244**: Before the operator asks etcd to take a member out of the member list, it stops etcd in the virtual
  machine of the member, by stopping the unit `etcd.service`, and asks only once the unit has stopped, when all of
  this holds:
  - the etcd of the member has started, and the member answers;
  - the member does not lead the cluster, which ETCD-241 sees to;
  - the cluster has three or more voting members, and the voting members other than this one that answer are more
    than half of all its voting members;
  - the EndpointSlice of the cluster Service does not list the address of the member as ready (ETCD-032). The
    operator waits for that for no longer than 30 seconds after the removal began.

  The operator asks etcd to take the member out of the member list no later than ten seconds after the unit has
  stopped, and deletes the virtual machine after that, as ETCD-052 says.
- **ETCD-245**: When the etcd of the member has not started, the member does not answer, or the cluster has fewer
  than three voting members or would be left without a quorum of members that answer, the operator does not stop
  the etcd of the member and runs no command in its virtual machine. The member is removed as ETCD-052 and ETCD-053
  say. So nothing is stopped in a cluster of one or two voting members.
- **ETCD-246**: When the virtual machine of the member does not accept the connection of the operator, or the command
  that stops etcd fails or does not return within 30 seconds, the operator tries again. It tries at least once, and
  it begins no attempt later than 90 seconds after the removal began. The member is then removed as ETCD-053 says,
  without its etcd being stopped, no later than 120 seconds after the removal began unless etcd refuses the removal
  (ETCD-152).
- **ETCD-247**: An etcd that the operator stopped starts again by itself between 100 seconds and three minutes after
  it was stopped, when its virtual machine still exists then. Neither the operator nor the Kubernetes cluster has to run
  for that. So a member that was stopped and not taken out of the member list, because the operator stopped
  running or the cluster lost its quorum in between, votes again. The operator removes such a member as ETCD-244
  says, from the beginning. When the member has been taken out of the member list by then, its etcd joins no
  cluster and is not running one minute later, and nothing else follows.
- **ETCD-248**: When the operator stops and starts again during the removal of a member, at any point, the member is
  taken out of the member list and its virtual machine is deleted, in that order. The operator asks for a move of
  the leadership only when the member leads at that time, takes the member out of the member list at most once, and
  runs no command in the virtual machine of a member that is out of the member list.
- **ETCD-249**: When the operator is upgraded from a version that did not have ETCD-241 to ETCD-248 while a member
  is being removed, a member that is out of the member list has its virtual machine deleted and no command run in
  it, and a member that is still in the member list is removed as ETCD-241 to ETCD-247 say. That holds for every
  member that an earlier version set up, an etcdadm member included (ETCD-163). No member is removed, replaced, or
  stopped because of the upgrade, and no virtual machine is created again. ETCD-243 counts from the upgrade on:
  when the earlier version had moved the leadership to a member that the change removes, it moves once more.

Note: between the stop of its etcd and its removal, the cluster has a member that does not vote. A cluster of three
members that is being replaced has four members then, of which three run, and a cluster whose `spec.replicas` is
decreased from three has three, of which two run: both are a quorum with nothing to spare, so the failure of one
more member in that time stops the cluster from writing. It writes again when that member is back, or by ETCD-247
within three minutes, and no data is lost. A cluster of five members keeps one failure to spare. When nothing fails,
the time is that of the stop, two to ten seconds in the run of 2026-12-30, and the ten seconds of ETCD-244 at
most. Without the stop the cluster of four would run all four members until the
removal, and tolerate one failure throughout. That is the price of ETCD-210.

Note: a removal takes longer than it did, by the time of the stop. The run of 2026-12-30 saw 8 to 18 seconds from
the beginning of a removal to its end, of which five were a wait of the experiment that the design does not have, on
a machine with a load of 3 to 18. A member whose stop fails is removed 90 to 120 seconds later than before
(ETCD-246).

Note: ETCD-241 and ETCD-242 together give ETCD-243. In a replacement, the member that gets the leadership is built
from the present specification, so the replacement does not remove it. In a decrease, it is the oldest ready member,
which ETCD-242 removes last. While a member of the present specification exists, the operator waits for it instead
of moving the leadership to a member that the change removes. In a replacement one exists whenever an old member
is removed, because ETCD-061 adds a new member first, with one exception: a specification that changes again while
a replacement is in progress. The cluster then has `spec.replicas` plus one members, none of the latest
specification, and the operator has to remove one before it can add the first, so there is no member to wait
for. That is the one move more of ETCD-243. The same rule of ETCD-241 covers a cluster that has not become ready
for the first time (ETCD-064): its first member has no other member to give the leadership to, and is removed
without a move. ETCD-210 does not speak of that cluster.

### Upgrading from a version that set up members with etcdadm

- **ETCD-160**: When the operator is upgraded from a version that set up members with etcdadm, the etcdadm members are
  kept. No member is replaced or removed, no virtual machine is created again, and no command is run in the virtual
  machine of a member that is set up, because of the upgrade. Their etcd keeps running as etcdadm set it up. Only
  certificates that are due are replaced in them, as ETCD-193 says.
- **ETCD-161**: An etcdadm member that was not set up when the operator was upgraded is set up as ETCD-131 to ETCD-146
  and ETCD-150 to ETCD-152 say, and becomes ready.
- **ETCD-162**: In a cluster that has etcdadm members, every member that the operator adds after the upgrade, because
  `spec.replicas` is increased or because members are replaced (ETCD-060), is set up as ETCD-131 to ETCD-146 and
  ETCD-150 to ETCD-152 say, and joins the cluster. The etcdadm members and the new members accept each other's peer
  connections, and ETCD-061 holds throughout a replacement of etcdadm members.
- **ETCD-163**: An etcdadm member is removed as any other member, as ETCD-154 says: no `etcdadm reset` is run in its
  virtual machine, and no other command than the one that stops its etcd.

Note: the operator does not replace etcdadm members by itself, by ETCD-160, so an etcdadm member keeps the private key
of the authority in its virtual machine and in its Secret `userdata-<member>` until it is replaced. Any change of
ETCD-060 replaces every member of the cluster, and once none of its members is an etcdadm member, no virtual machine
of the cluster holds the key. A cluster that is created after the upgrade has no etcdadm members.

### Data disks

Without `spec.dataDisk`, the data of a member is on the boot disk of its virtual machine, which goes with the virtual
machine. With it, the data is on a disk of its own, which outlives the virtual machine, so that a member whose virtual
machine is deleted or fails comes back with its data and keeps its place in the cluster.

- **ETCD-172**: When `spec.dataDisk` is set, the operator creates for each member, before its virtual machine, the
  PersistentVolumeClaim `data-<member>`, where `<member>` is the name of the member, with the access mode
  `ReadWriteOnce`, the volume mode `Filesystem`, a request for `spec.dataDisk.size` of storage, and the storage class
  that `spec.dataDisk.storageClassName` names, or no `storageClassName` when it names none, so that the default
  storage class of the Kubernetes cluster applies. The virtual machine of the member has that claim as a disk. When
  `spec.dataDisk` is not set, the operator creates no PersistentVolumeClaim for a member, and its virtual machine
  has no disk but the boot disk and the cloud-init data.
- **ETCD-173**: In the virtual machine of a member that has a data disk and is set up, `/var/lib/etcd` is the mount
  point of an ext4 file system on the data disk, and it is mounted again when the virtual machine reboots, before
  etcd starts. When the member is set up for the first time and the data disk has no file system, the operator
  creates one. It never creates a file system on a data disk that has one.
- **ETCD-174**: When the virtual machine of a member that has a data disk is deleted, the operator creates it again
  with the same PersistentVolumeClaim. When it reports the phase `Failed` or `Succeeded`, the operator deletes it within
  one minute and creates it again in the same way. A member that comes back is set up again as ETCD-140 says, and
  becomes ready. It keeps its place in the cluster: it keeps its name and its member identifier in the member list,
  no member is added to the cluster or removed from it because it came back, and a key that was written to the
  cluster before its virtual machine was gone can be read from that member alone, with a serializable read, once it is
  ready again.
- **ETCD-175**: When a member that comes back has an address other than the one that its peer certificate names, the
  operator issues the serving and the peer certificates of its Secret `member-tls-<member>` again for the new address,
  as ETCD-132 and ETCD-133 say, before it sets the member up again, and changes the peer URL of the member's entry in
  the member list to `https://<address>:2380`, where `<address>` is the new address. The member is not ready until
  the member list shows that peer URL. When the address is the one that its peer certificate names, the Secret stays
  as it is. In both cases, the virtual machine gets the certificates and keys that the Secret holds when the member
  is set up again.
- **ETCD-176**: When the virtual machine of a member that was added to the member list but has not started is created
  again, with or without a data disk and with the same or another address, the member list keeps exactly one entry
  for the member, whose peer URL is the one of ETCD-140 for its current address, and the member is set up and becomes
  ready.
- **ETCD-177**: Once a member has started, the operator never starts its etcd on a data directory that holds no data
  of etcd. When a member that comes back has a data disk without a file system, or whose file system holds no data
  of etcd, the operator creates no file system and does not start etcd, and the member is not ready. When the PersistentVolumeClaim `data-<member>` of a member that has started is gone, the operator does
  not create it again, and creates no virtual machine for the member. The one exception is the first member in the
  case of ETCD-029.
- **ETCD-178**: A member without a data disk whose virtual machine is created again after it has started is not set
  up again: etcd is not started in its virtual machine, and the member is not ready. The one exception is the first
  member in the case of ETCD-029.
- **ETCD-179**: When a member that has a data disk is removed, the operator deletes its PersistentVolumeClaim after its
  virtual machine is gone, unless it does not own it (ETCD-104).
- **ETCD-180**: When an `Etcd` object is deleted, the operator deletes the PersistentVolumeClaims of all its members
  that it owns. The `Etcd` object is gone only after those claims are gone. A claim with an expected name that the
  operator does not own is left as it is and does not hold up the deletion, as ETCD-104 says. This also holds while
  members do not answer, as ETCD-071 says.
- **ETCD-181**: When the operator is upgraded from a version that did not have `spec.dataDisk`, the members of the
  clusters that exist are kept. No member is replaced or removed, and no virtual machine is created again, because of
  the upgrade.

By ETCD-042 and ETCD-113, a member that is not ready because of ETCD-177 or ETCD-178 makes the condition
`MembersHealthy` `False` with the reason `MemberNotAnswering` and a message that names it. The operator does not
repair such a member by itself. A change of ETCD-060 replaces it, and ETCD-066 lets it be removed before its
replacement is added while another member is ready.

What happens to the volume of a PersistentVolumeClaim that the operator deletes, whether it is deleted or kept, is
decided by the reclaim policy of its storage class, not by the operator.

An etcdadm member and an earlier member have no data disk, because the versions that created them did not have
`spec.dataDisk`. Setting `spec.dataDisk` on an `Etcd` object replaces every member by ETCD-060, so it is also how an
existing cluster moves its data onto data disks.

### Rotating certificates

The operator replaces the leaf certificates of a cluster before they expire, without restarting etcd: the client
certificate of ETCD-011, and the serving and peer certificates of every member, including an etcdadm member. A running
etcd reads its certificate files again for every new connection, so it presents a replaced certificate from the next
connection on. The authority of ETCD-010 is not replaced (see [Known limitations](#known-limitations)). The control
plane specification replaces the etcd client certificate of the API server in the same way (CP-024).

- **ETCD-190**: The client certificate of ETCD-011 and the serving and peer certificates of a member are valid from
  five minutes before the time at which the operator issues them until the validity after that time. The validity is
  365 days, unless the operator is started with the flag `--etcd-certificate-validity`, whose value is a duration in
  the format of Go's `time.ParseDuration`, such as `720h`; the validity is then that duration. The authority of
  ETCD-010 and the certificate of the Secret `peer-<name>` stay valid for ten years.
- **ETCD-191**: When `--etcd-certificate-validity` is not a duration, or is less than ten minutes, the operator does not
  start: it exits with a status other than zero, and its error names the flag.
- **ETCD-192**: Within one minute after the client certificate in the Secret `api-client-<name>` becomes due, the
  operator replaces `tls.crt` and `tls.key` of that Secret with a new certificate, as ETCD-011 and ETCD-190 say, and a
  new private key. The Secret keeps its name and its type, the references of ETCD-013 stay as they are, and the
  operator presents the new certificate in every connection to etcd that it opens from then on.
- **ETCD-193**: Within one minute after the certificates of a member that is set up become due, the operator issues a
  new serving and a new peer certificate for the member, with new private keys, as ETCD-132, ETCD-133, and ETCD-190
  say, for the address of the member, and writes them into its Secret `member-tls-<member>`. For an etcdadm member that
  has no such Secret, it creates the Secret as ETCD-131 says. It then installs them over SSH, as ETCD-092 allows and as
  the user of ETCD-121 or ETCD-124, as `/etc/etcd/pki/server.crt`, `server.key`, `peer.crt`, and `peer.key` in the
  virtual machine of the member, with the owners and the modes of ETCD-140. Within one minute after the Secret holds
  the new certificates, while the SSH server of the member answers, the member presents the new serving certificate on
  port 2379, and the new peer certificate on port 2380 and when it connects to the port 2380 of another member.
  When the installation fails, the Secret keeps the new certificates, and the operator tries again.
- **ETCD-194**: Replacing the client certificate or the certificates of a member restarts no etcd: the main process of
  the unit `etcd.service` in the virtual machine of every member keeps its process identifier, and systemd counts no
  restart of the unit. No member is added, removed, or replaced, no virtual machine is created again, the member list
  does not change, and no member that is ready stops being ready, because of it.
- **ETCD-195**: While the operator replaces certificates as ETCD-192 and ETCD-193 say, a client in the Kubernetes
  cluster that runs `etcdctl` of the version of `spec.version` against the cluster Service once a second, each time
  writing a new key and reading it back and waiting at most five seconds for each answer, with the client certificate
  that it read from the Secret `api-client-<name>` when it started, succeeds every time, also after that certificate
  has been replaced and until it expires, except that a request may fail while a member of the cluster cannot write to
  its disk or while the cluster has no leader, and for no other reason. Every key that was written to the cluster
  before can be read from it afterwards.
- **ETCD-196**: Once the certificates that the operator replaced have expired, and without a restart of etcd since the
  replacement, every member answers a client that verifies its certificate as ETCD-016 says and presents the new
  client certificate, and the condition `MembersHealthy` stays `True`. When etcd in the virtual machine of one member
  is restarted after that, which makes the other members open new peer connections to it and it to them, the member is
  ready again within two minutes, under the same name and member identifier.
- **ETCD-197**: When the operator sets up a member, for the first time or again as ETCD-174 says, and the certificates
  in its Secret `member-tls-<member>` are due, it issues them again, as ETCD-193 says, before it sets the member up. The
  virtual machine of a member that is set up never gets certificates that are due at that time.
- **ETCD-198**: The operator replaces no certificate of a member that is not set up, that is being removed, or whose
  virtual machine was created again after it had started and has not been set up again (ETCD-177, ETCD-178), and no
  certificate of an `Etcd` object that is being deleted. It runs no command in the virtual machine of such a member
  for it, as ETCD-154 says for a member that is removed.

The exception of ETCD-195 exists because etcd cannot answer a write, or a read that must see the latest write, while
it has no leader or while its members cannot write to their disks, whatever the operator does. A replacement causes
neither: it changes files that etcd reads only for a new connection, and restarts nothing (ETCD-194). Both have been
seen in the end-to-end test, on machines that stalled. On 2026-12-28 (issue #637) the cluster had no leader for about
six seconds, 16 seconds after the operator had installed the last certificates, and one request failed. On 2026-12-29
(issue #627), before the operator had installed any certificate in a member, the disk under the virtual machines
stalled three times within 75 seconds: two members could not write for seven seconds, which failed one request while
the leader stayed the same, and two elections of a new leader failed one request each. How long such a stall lasts,
and how many come one after the other, depends on the machines, not on the operator, so the exception has no limit
of time. A request that fails at any other time breaks ETCD-195 as before, and so does a request that fails because
a member or the client rejects a certificate, which is what a faulty replacement would cause. CP-024 has the same
exception for the API server.

Certificates that a version before this one issued were valid for ten years. They are due by the term "due", so after
the upgrade the operator replaces each of them once, as ETCD-192 and ETCD-193 say, and ETCD-194 holds for that too.
The certificates that etcdadm issued for an etcdadm member are valid for one year, so they are replaced once less
than a third of the validity is left on them.

A replacement that does not succeed is reported in the status of the `Etcd` object before the certificate expires, as
the next section says. Once a certificate has expired, ETCD-017 and ETCD-018 also make the condition `Ready` or
`MembersHealthy` `False`, because the operator does not accept an expired certificate.

### Reporting a certificate that is not replaced

The terms **certificates that a member uses**, **grace period**, **overdue**, and **reported certificates** are
defined under [Terms](#terms). A replacement takes a minute when it works (ETCD-192, ETCD-193). When it keeps
failing, the certificate stays in use until it expires, a third of the validity later, and from then on the cluster
or the operator's access to it is broken. These requirements make the `Etcd` object say so while most of that time is
still left: with the validity of 365 days, about 121 days before the certificate expires.

What is reported is the state of the certificates, not an attempt that failed. A certificate that is still in use an
hour after it became due is reported whatever the cause is, also when the operator never tried to replace it, and a
replacement that fails once and succeeds on the next attempt is not reported at all.

- **ETCD-216**: Within one minute after the Secret `api-client-<name>` holds the client certificate for the first
  time, the `Etcd` object has the condition `CertificatesUpToDate`. It is `False` while a reported certificate is
  overdue, and `True` otherwise, with the reasons of ETCD-113. ETCD-112 holds for it as for every other condition.
  ETCD-217 to ETCD-221 do not hold for an `Etcd` object that is being deleted, for which nothing is replaced
  (ETCD-198): the operator then records no event of ETCD-219, and the condition and the field need not be right.
- **ETCD-217**: Within one minute after a reported certificate becomes overdue, the condition `CertificatesUpToDate`
  is `False`. This holds whatever keeps the certificate from being replaced, and whether or not the operator has
  tried: while the SSH server of a member does not answer or presents another host key (ETCD-092), while the command
  that installs the certificates fails, while the API server rejects the update of a Secret, while the Secret of the
  authority is gone, and while an object with an expected name that is not owned keeps the operator from making
  progress (ETCD-102). When a certificate became overdue while the operator did not run, the condition is `False`
  within one minute after the operator runs again. While a new certificate is in the Secret `member-tls-<member>` and
  is not installed in the virtual machine of the member, the certificates that the member uses are the old ones, and
  the condition is about them.
- **ETCD-218**: While the condition `CertificatesUpToDate` is `False`, its message names every reported certificate
  that is overdue: the client certificate by the name of its Secret, and the certificates of a member by the name of
  the member, the members in the byte order of their names. It gives the earliest end of the validity among them, as
  a time in UTC in the format of RFC 3339, and says that the operator keeps trying and that the cause is in its log.
  It holds no time that is left and nothing else that differs between two checks while the same certificates are
  overdue with the same ends of their validity, and no private key.
- **ETCD-219**: When the condition `CertificatesUpToDate` becomes `False`, and whenever its message comes to name a
  certificate that it did not name before, the operator records an event of the type `Warning` with the reason
  `CertificatesOverdue` for the `Etcd` object, whose note names the same certificates and the same end of the
  validity as the message. It records no further event while the message names the same certificates or fewer, also
  after a restart of the operator, and none when the condition becomes `True`.
- **ETCD-220**: Within five minutes after no reported certificate is overdue any more, the condition
  `CertificatesUpToDate` is `True`, without a restart of the operator and without a change of the `Etcd` object.
  That is so once the Secret `api-client-<name>` holds a client certificate that is not overdue, and once every
  member whose certificates were overdue either uses certificates that are not overdue, because an installation
  succeeded (ETCD-193), or is no longer a member with reported certificates, because it was removed or replaced
  (ETCD-051, ETCD-060) or waits to be set up again (ETCD-174). It is not so earlier: issuing new certificates into
  the Secret of a member does not make the condition `True` while they are not installed.
- **ETCD-221**: `status.certificatesExpirationTime` is the earliest end of the validity among the reported
  certificates, as a time in the format of RFC 3339. It is absent while the cluster has no reported certificate. It
  follows within five minutes when a reported certificate is replaced, and when a member comes to have reported
  certificates or stops having them. It does not change because time passes, and it stays, in the past, after the
  certificate has expired. The field says when the first certificate expires unless something replaces it, so it
  stays true while the operator does not run, when the condition of ETCD-216 is no longer kept up to date.
- **ETCD-222**: A reported certificate that is overdue changes nothing else: the conditions `Ready` and
  `MembersHealthy`, `status.phase`, and `status.readyReplicas` are what they are without it, no member stops being
  ready, and no member is added, removed, or replaced because of it. The operator keeps trying to replace the
  certificate as ETCD-192 and ETCD-193 say, for as long as it is due, also after it has expired.
- **ETCD-223**: When the operator is upgraded from a version that did not have ETCD-216 to ETCD-222, every `Etcd`
  object whose Secret `api-client-<name>` holds the client certificate has the condition `CertificatesUpToDate` and
  `status.certificatesExpirationTime` within five minutes, without a change of the object. For a member that the
  earlier version set up, the certificates that it uses are those of its Secret `member-tls-<member>` when the
  earlier version recorded them as installed, and otherwise the certificate that the member presents on port 2379.
  The upgrade replaces no certificate and no member, and runs no command in a virtual machine, beyond what ETCD-192,
  ETCD-193, and UPG-043 of the [specification of upgrades](../upgrade/spec.md) say.

The etcd client certificate of the API server of a control plane is not a certificate of the `Etcd` object: the
`ControlPlane` object owns its Secret, and the `Etcd` object does not know which control planes use the cluster. The
[control plane specification](../controlplane/spec.md) reports it in the same way on the `ControlPlane` object
(CP-250, CP-251).

A `Cluster` object shows both reports in a condition of its own, `CertificatesUpToDate`, and in
`status.certificatesExpirationTime` (CLUSTER-142 to CLUSTER-145 of the
[specification of the `Cluster` kind](../cluster/spec.md)), as the owner decided on 2026-12-30 (see
[Open questions](#open-questions)). Its conditions `Available` and `Ready` do not change because of an overdue
certificate.

The report is made so that it does not fail together with the replacement. It is computed from the certificates and
the clock, by the part of the operator that checks the health of etcd, not by the part that replaces certificates,
so it does not need SSH, etcd, or a reconciliation that succeeds. It is raised while the certificate is still valid,
so the API server that stores it still works, also when that API server keeps its own data in the reported cluster,
as in a management cluster that runs on itself (#403). And the time of ETCD-221 is a fact that stays true without
the operator. Once the certificate of such a cluster has expired, nothing can be written any more, so the report has
to be read before.

### The size of a member

Until this revision every member was a virtual machine with one virtual CPU and `2Gi` of memory, and nothing could
change that. The experiment of
[#795](https://github.com/kkohtaka/kubernetesimal/issues/795#issuecomment-8208742484) found that the memory of a
member is what limits the size of the database that a cluster can serve: with three members of that size, requests
went on without a failure up to about 500 MB in use, and at about 1 GB the cluster was not available in any of five
runs. These requirements let a user choose the size, on the `Etcd` object and, through CLUSTER-021, on the `Cluster`
object. The terms **size of the members**, **default size**, **memory of a member**, and **quota** are defined
under [Terms](#terms).

- **ETCD-224**: Creating or updating an `Etcd` object is rejected when `spec.virtualMachine.cpus` is less than one,
  or when `spec.virtualMachine.memory` is not a quantity, is not a whole number of bytes, or is less than `2Gi`
  (2147483648 bytes). The error names the field. An object that has `spec.virtualMachine` without `cpus` gets
  `cpus: 1`, and one that has it without `memory` gets `memory: 2Gi`. An object without `spec.virtualMachine` is
  stored without it: nothing is written into the object for the default size.
- **ETCD-225**: An `Etcd` object may be created with or without `spec.virtualMachine`. An update may set it, remove
  it, or change it to any value that ETCD-224 accepts, to a larger and to a smaller size.
- **ETCD-226**: The virtual machine of every member that the operator creates has the size of the members that the
  `Etcd` object has then. Its VirtualMachineInstance requests the memory as
  `spec.domain.resources.requests.memory`, sets no request for CPU, no limit of any resource, and no
  `spec.domain.memory.guest`, so that the guest has that memory and the management cluster reserves it for the
  virtual machine. For more than one virtual CPU it has `spec.domain.cpu.cores` of that number and neither
  `sockets` nor `threads`; for one virtual CPU it has no `spec.domain.cpu`. In the guest, `nproc` prints the number
  of virtual CPUs.
- **ETCD-227**: The members of an object without `spec.virtualMachine` and those of an object whose
  `spec.virtualMachine` is the default size are the same: the VirtualMachineInstance and the configuration of etcd
  of a member are, apart from names and addresses, what they are for the other. An update that does not change the
  size of the members, as the term says, replaces no member and creates no virtual machine.
- **ETCD-228**: A change of the size of the members is carried out as ETCD-060 to ETCD-066 say, like a change of the
  boot image: one new member of the new size is added and is ready before one old member is removed, so during the
  change the cluster has up to `spec.replicas` plus one virtual machines, and ETCD-062 holds. A member is never
  changed in place: no virtual machine is restarted, migrated, or changed in its `spec` for it.
- **ETCD-229**: While the virtual machine of a new member cannot be scheduled, which is while its
  VirtualMachineInstance has the condition `PodScheduled` with the status `False` and the reason `Unschedulable`,
  the operator removes no member because of the change that the new member belongs to, and adds no further member.
  The member list of the cluster has no entry for the new member, the cluster keeps its ready members, and the
  conditions `Ready` and `DatabaseSizeWithinLimit` and `status.readyReplicas` are what they are without the new
  member. The operator keeps the VirtualMachineInstance as it is, for as long as the specification stays as it is:
  once the management cluster has room, the virtual machine starts and the change goes on, without any change to
  the `Etcd` object. When the specification is changed again, to the size from before or to another one, ETCD-063
  holds: the virtual machine that could not be scheduled is deleted, and no member that was ready is removed before
  a new member of the latest specification is ready. This holds for every change of ETCD-060 and for an increase of
  `spec.replicas`, not only for a change of the size.
- **ETCD-230**: While the virtual machine of a member cannot be scheduled, as in ETCD-229, the condition `Ready` of
  the `EtcdNode` object of the member is `False` with a message that says that the virtual machine cannot be
  scheduled (ETCD-115), and the operator records an event of the type `Warning` with the reason
  `MemberUnschedulable` for the `Etcd` object. The event names the member, and says that its virtual machine cannot
  be scheduled, as when the management cluster has no room for a virtual machine of the size of the members, that
  no member is removed meanwhile, and that the change goes on once the virtual machine can be scheduled or the
  specification is changed. The operator records it within one minute
  after the VirtualMachineInstance has the condition, and again at least every 30 minutes for as long as it has it,
  as ETCD-214 does.
- **ETCD-231**: The quota of a member follows the memory of the member, upwards only. For a member whose memory is
  more than `4Gi`, the configuration of etcd sets `quota-backend-bytes` to half of the memory in bytes, rounded
  down, and to 8589934592 (8 GiB) when that is more. For a member whose memory is `4Gi` or less, the configuration
  does not set `quota-backend-bytes`, so its quota is etcd's default of 2 GiB, as before this requirement. A quota
  is never changed in a member that exists: it reaches a cluster only through members that are created.
- **ETCD-232**: When the operator is upgraded from a version that did not have `spec.virtualMachine`, the members of
  the clusters that exist are kept. No member is replaced or removed, no virtual machine is created again, and no
  command is run in the virtual machine of a member, because of the upgrade. No file in it is changed, in
  particular not the configuration of etcd. A member that is added afterwards to a cluster whose `Etcd` object has
  no `spec.virtualMachine`, because `spec.replicas` is increased or because members are replaced (ETCD-060), has
  the default size and a configuration without `quota-backend-bytes`, as the members that the earlier version
  created.

By ETCD-231 no cluster gets a lower quota than it has today, whatever its size and whenever its members were
created, so nothing that is written to a cluster today is refused because of this revision. The cost is that a
member of the default size keeps a quota that it cannot serve: in the experiment such a cluster stopped being
available at about half of it. The warning of the next section is what tells the user before, and
[Open questions](#open-questions) has the alternative. Decision 122 of the [plan](plan.md#decisions) links what the
documentation and the source of etcd say about the quota and its alarm.

A change to a smaller size is accepted (ETCD-225), and can lower the quota. When the database file is larger than
the quota of the new size, the first new member raises the space alarm once it has joined, and the whole cluster
then accepts only reads and deletes (see [Known limitations](#known-limitations)). The condition of the next section
reports it.

### A database that comes near what a member can serve

The operator already asks every member for its status when it checks the condition `MembersHealthy` (ETCD-042). The
answer holds the two sizes of the database and the alarms that are raised. These requirements turn them into a
condition, so that a user is told while the cluster still serves. The terms **database size in use**, **warning
size**, **space alarm**, and **counted** are defined under [Terms](#terms).

- **ETCD-233**: An `Etcd` object has the condition `DatabaseSizeWithinLimit` from the first check in which a member
  is counted. Its `status` and `reason` are those of the first case that applies:
  - `False` with `QuotaExceeded`, when the status answer of a counted member lists the space alarm.
  - `False` with `NearLimit`, when the database size in use of a counted member is at or above the warning size of
    that member.
  - `False` with `NearLimit`, when the condition was `False` with `NearLimit` before the check and the database
    size in use of a counted member is at or above nine tenths of the warning size of that member.
  - `True` with `WithinLimit`, otherwise.

  Each member is judged by its own warning size, so while members of two sizes exist, as during a change of the
  size, a member of the earlier size is judged by the earlier memory. In a check in which no member is counted, the
  condition keeps the `status`, the `reason`, and the message that it has, and an object that never had a counted
  member has no such condition. ETCD-112 holds for the condition as for every other one.
- **ETCD-234**: Within five minutes after the database size in use of a counted member reaches its warning size, or
  a counted member comes to list the space alarm, the condition is `False`. Within five minutes after no counted
  member lists the space alarm and the database size in use of every counted member is below nine tenths of its
  warning size, the condition is `True`, without a restart of the operator and without a change of the `Etcd`
  object. That is so after data was deleted and compacted, and after every member was replaced by one with enough
  memory (ETCD-228). When the bounds were crossed while the operator did not run, the times count from the moment
  at which the operator runs again.
- **ETCD-235**: While the condition `DatabaseSizeWithinLimit` is `False`, its message names every counted member
  that the reason is about, in the byte order of their names: with `NearLimit` the members whose database size in
  use keeps the condition `False`, each with its warning size in bytes, and with `QuotaExceeded` the members whose
  alarm is raised, as far as the operator runs them. With `NearLimit` it says that the cluster may stop answering
  when the database grows further, and that `spec.virtualMachine.memory` gives the members more memory. With
  `QuotaExceeded` it says that the cluster accepts only reads and deletes until the alarm is disarmed. The message
  holds no current size and nothing else that differs between two checks while the same members are named with the
  same warning sizes.
- **ETCD-236**: When the condition `DatabaseSizeWithinLimit` becomes `False`, when its reason changes while it is
  `False`, and whenever its message comes to name a member that it did not name before, the operator records an
  event of the type `Warning` for the `Etcd` object, with the reason `DatabaseNearLimit` or
  `DatabaseQuotaExceeded`, whose note names the same members as the message. It records no further event while the
  message names the same members or fewer, also after a restart of the operator, and none when the condition
  becomes `True`.
- **ETCD-237**: The condition `DatabaseSizeWithinLimit` changes nothing else: the conditions `Ready` and
  `MembersHealthy`, `status.phase`, and `status.readyReplicas` are what they are without it, and no member is
  added, removed, or replaced because of it. The operator does not compact or defragment a member, does not disarm
  an alarm, does not change a quota, and does not change `spec.virtualMachine`.
- **ETCD-238**: When the operator is upgraded from a version that did not have ETCD-233 to ETCD-237, every `Etcd`
  object that has a counted member has the condition `DatabaseSizeWithinLimit` within five minutes after the new
  operator has started, without a change of the object. A cluster whose database size in use is already at or above
  the warning size has it as `False`, with the event of ETCD-236 once. The upgrade replaces no member and runs no
  command in a virtual machine for it (ETCD-232).

What the numbers rest on. With the default size, the experiment of #795 saw no failed request up to 510 MB in use
with small objects (three sizes, one run each), two failed requests of 3,305 at 504 MB of objects of 100 kB (one
run), failures from 750 MB when the file was fragmented (two runs), and a cluster that was not available at 1 GB
(five runs). A quarter of the memory of the default size is 512 MiB, about 537 MB, which is what the user
documentation gives as "about 500 MB". The warning size is four fifths of that, so that the warning comes before
the size at which the first failures were seen, and not at it. For a larger member the fifth is inferred: one run
with `3Gi` served 500 MB of large objects without a failure, and no member with more memory was run. The
[plan](plan.md#what-was-measured-and-what-is-inferred-issue-840) lists what was measured and what is inferred.

The warning is computed from the size in use, not from the file size. The size in use is what the limit of #795 is
stated in, it is what a user lowers by deleting objects, and it falls by itself when the API server compacts. The
file size does not fall unless a member is defragmented, which the operator never does
([ADR 0021](../../adr/0021-encryption-of-the-data-in-etcd.md)) and which the experiment saw fail on members of the
default size. The file size is what the quota is about, and the reason `QuotaExceeded` reports the quota.

The nine tenths of ETCD-233 keep the condition from changing with every compaction of a database that is at its
warning size: the API server compacts every five minutes, and the size in use rises between two compactions.

What holds for a management cluster that runs on itself
([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)), whose API server keeps its own data in the reported
cluster. The warning is raised far before the cluster stops answering, so the API server that stores the condition
still works when it is written, as for the report of certificates. The report needs an answer of a member, so it is
not written while no member answers, which `Ready` shows. Once the space alarm is raised in such a cluster, nothing
can be written to the API server, the condition and the event of `QuotaExceeded` included: the condition then keeps
`NearLimit`, which it had before, because the warning size of a member is below its quota by ETCD-231. A change of
the size replaces the members of such a cluster as any change of ETCD-060 does, and a new member whose virtual
machine cannot be scheduled removes nothing (ETCD-229). An upgrade of the operator creates no virtual machine again
(ETCD-232), which matters most where the virtual machines hold the data of the cluster that the operator runs in.
None of this was run on such a cluster: there is none yet.

## API changes

- `spec.replicas` gets the minimum 1 in the schema. It was 0. An object with zero replicas is no longer accepted.
- `spec.imagePersistentVolumeClaimRef.name` becomes required and must not be empty.
- `spec.version` and `spec.replicas` get their defaults from the schema instead of the webhook.
- `spec.version` gets a pattern for `MAJOR.MINOR.PATCH`. Versions with a pre-release or build suffix, such as
  `3.6.0-rc.1`, were accepted and no longer are.
- The admission webhook of the `Etcd` kind is removed, because the schema does everything it did. The operator then
  no longer needs cert-manager.
- The kinds `EtcdNodeDeployment`, `EtcdNodeSet`, and `EtcdNode` are declared internal. Their schemas change as the
  plan describes. Those changes are recorded as incompatible API changes, although no user is meant to depend on
  them.

- The condition type of the `Etcd` kind accepts the new value `NameConflict` (ETCD-103), and the one of the internal
  `EtcdNode` kind accepts it as well.

- `status.conditions` of the `Etcd` kind becomes a list of the standard type `metav1.Condition` (ETCD-112), a list
  that is a map keyed by `type`. Compared with today, `lastProbeTime` is removed, `reason`, `message`, and
  `lastTransitionTime` become required, `observedGeneration` is added, and `type` and `reason` are validated as the
  standard type validates them. The internal `EtcdNode` kind changes in the same way. These are incompatible changes,
  recorded in `docs/api-breaking-changes.md`. `Etcd` objects that a build before this change created have to be
  deleted and created again. There is no migration, because nothing has been released yet.
- `status.initialization.becameReady` is added to the `Etcd` kind (ETCD-114), an optional boolean. The internal
  `EtcdNode` kind gets the same field.
- `status.phase` is no longer required in the schemas of the `Etcd` and `EtcdNode` kinds. The operator still always
  sets it on an `Etcd` object. It becomes optional so that the part of the operator that checks health can write its
  own fields without the phase, which it does not own (ETCD-111).

- `spec.bootImage` is added to the `Etcd` kind (ETCD-007 to ETCD-009, ETCD-027), an optional field of the type that
  the [node pool specification](../nodepool/spec.md#api-changes) defines for `spec.bootImage` of the `NodePool` kind,
  unchanged. Exactly one of:
  - `containerDisk.image` (string, required in `containerDisk`): a container image reference by digest, as ETCD-008
    says. At most 512 characters.
  - `persistentVolumeClaim.name` (string, required in `persistentVolumeClaim`, not empty): the name of a
    PersistentVolumeClaim in the namespace of the `Etcd` object, of the type `LocalPersistentVolumeClaimReference`
    that `spec.imagePersistentVolumeClaimRef` has.
- `spec.imagePersistentVolumeClaimRef` is no longer required. A CEL rule on `spec` requires exactly one of it and
  `spec.bootImage` (ETCD-007). Every object that was valid before is still valid, because it sets
  `spec.imagePersistentVolumeClaimRef` and cannot set `spec.bootImage`. The field stays until the API is promoted to
  `v1beta1`, as the owner decided (decision 2 of the [node pool plan](../nodepool/plan.md#decided-by-the-owner)).
- The internal kinds `EtcdNodeDeployment`, `EtcdNodeSet`, and `EtcdNode` get an optional field for the reference of a
  containerDisk, and their `imagePersistentVolumeClaimRef` is no longer required, as the plan describes.

All validation of `spec.bootImage` is declarative: an OpenAPI pattern for the reference, and CEL rules for "exactly
one of". None of these changes is incompatible in the sense of `make api-check`.

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
spec:
  bootImage:
    containerDisk:
      image: quay.io/containerdisks/ubuntu:26.04@sha256:<64 digits>
---
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
spec:
  bootImage:
    persistentVolumeClaim:
      name: ubuntu-26-04
---
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
spec:
  imagePersistentVolumeClaimRef:   # as before, until v1beta1
    name: ubuntu-26-04
```

The revision for issue #769 removed `spec.imagePersistentVolumeClaimRef` before `v1beta1`, as the owner decided on
2026-12-29; see below.

ETCD-120 to ETCD-125 change no API: the login user is created through the cloud-config that the operator already
gives each virtual machine, and its name is fixed.

ETCD-090 to ETCD-094 change no API: the Secret of ETCD-091 has a name that is derived from the name of the member, and
no status field names it.

- `spec.version` of the `Etcd` kind accepts only the supported versions (ETCD-130): every release of etcd from 3.5.0 to
  3.5.37, from 3.6.0 to 3.6.18, and from 3.7.0 to 3.7.5, as an enumeration in the schema. The pattern of ETCD-003
  stays. The default of ETCD-001 stayed as well, until issue #756 removed it and made the field required (ETCD-199).
  Versions of the form `MAJOR.MINOR.PATCH` outside that list, such as `3.4.20` or `3.8.0`, were accepted and no
  longer are, except in an update that leaves `spec.version` as it is, which the API server lets through because the
  value did not change. This is an incompatible change, recorded in
  `docs/api-breaking-changes.md`.
- The `spec.version` of the internal kinds is not restricted.

A version of etcd that is released later is added to the enumeration together with its checksum, as the
[plan](plan.md#supported-versions-and-their-checksums) describes. Adding a value is a compatible change. No value is
removed.

ETCD-131 to ETCD-163 change no other API: the Secret of ETCD-131 has a name that is derived from the name of the
member, and no status field names it. The internal `EtcdNode` kind keeps its fields, see the plan.

- `spec.dataDisk` is added to the `Etcd` kind (ETCD-170 to ETCD-181), an optional object:
  - `size` (a `resource.Quantity`, required in `dataDisk`): the storage that the PersistentVolumeClaim of each member
    requests. A CEL rule rejects less than `1Gi` (ETCD-170).
  - `storageClassName` (string, optional, at least 1 and at most 253 characters): the storage class of the
    PersistentVolumeClaims. Unset means the default storage class of the Kubernetes cluster.

  The field may be set, removed, and changed on an existing object (ETCD-171), and every change replaces the members
  (ETCD-060). It is not incompatible in the sense of `make api-check`: an added optional field, and its rules apply to
  it alone.
- The internal kind `EtcdNodeSpec` gets the same optional field `dataDisk`, and the templates of `EtcdNodeSet` and
  `EtcdNodeDeployment` with it. `EtcdNodeStatus` gets the optional fields `dataDiskRef`, `memberID`, and
  `provisionedVirtualMachineInstanceUID`, as the plan describes.

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
spec:
  bootImage:
    containerDisk:
      image: quay.io/containerdisks/ubuntu:26.04@sha256:<64 digits>
  dataDisk:
    size: 4Gi
    storageClassName: standard   # optional: the default storage class when unset
```

ETCD-028, ETCD-029, ETCD-069, and ETCD-155 change no field of the `Etcd` kind. The internal kinds
`EtcdNodeDeploymentSpec` and `EtcdNodeSetSpec` each get the optional field `asFirstNode` (boolean, absent means
false), next to `replicas` and outside the template, which says whether the member that is created is the first
member. The field `asFirstNode` of `EtcdNodeSpec` stays, and the operator no longer sets it in the template of an
`EtcdNodeDeployment` or an `EtcdNodeSet`, as the plan describes. Neither is incompatible in the sense of
`make api-check`: two added optional fields, and no field is removed or gets a new rule.

ETCD-190 to ETCD-198 change no field of the `Etcd` kind. The validity is a flag of the operator,
`--etcd-certificate-validity`, not a field, and the install manifests do not set it, so the default of 365 days
applies. The [configuration specification](../configuration/spec.md) lists it in CONF-003. The internal kind `EtcdNodeStatus` gets the optional field `installedCertificateSerial`, as the plan
describes, which is not incompatible in the sense of `make api-check`.

ETCD-216 to ETCD-223 change the `Etcd` kind as follows, for issue #723. The owner approved the names on 2026-12-30
(see [Open questions](#open-questions)).

- The condition type `CertificatesUpToDate` is added to `status.conditions` (ETCD-216), with the reasons `UpToDate`,
  `ClientCertificateOverdue`, and `MemberCertificatesOverdue` (ETCD-113). The schema of the conditions does not
  change.
- `status.certificatesExpirationTime` is added (ETCD-221): an optional time (`metav1.Time`), which the operator
  writes.
- The internal kind `EtcdNodeStatus` gets the optional field `installedCertificateNotAfter`, a time, next to
  `installedCertificateSerial`, as the plan describes.

No printer column is added. None of these is incompatible in the sense of `make api-check`: two added optional
fields, and a condition type and reasons, which the schema does not enumerate. From the release that closes M5 on, a
field of `v1alpha1` can no longer be removed (ADR 0019), so the field and the names stay once they are released.

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
status:
  certificatesExpirationTime: "2027-12-29T09:00:00Z"   # the earliest end of the validity of a reported certificate
  conditions:
  - type: CertificatesUpToDate
    status: "False"
    reason: MemberCertificatesOverdue
    message: >-
      the certificates of the members example-7c9f4-abcde and example-7c9f4-fghij have not been replaced: the first
      of them expires at 2027-12-29T09:00:00Z; the operator keeps trying, and its log has the cause
```

ETCD-199 and ETCD-200 make `spec.version` of the `Etcd` kind required and remove its default `3.5.1`. An `Etcd`
object that is created without `spec.version` was accepted and given `3.5.1`, and is now rejected. An object that
exists keeps its version, which the API server stored when it applied the default, so an upgrade changes no object
and replaces no member. This is an incompatible change in the sense of `make api-check`
(`.spec.version: became required`), recorded in `docs/api-breaking-changes.md`. The `Cluster` kind is not affected:
`spec.etcd.version` of a `Cluster` object is required (CLUSTER-004), and the operator passes it on to the `Etcd`
object. The internal kinds keep their `spec.version` as it is.

ETCD-201 to ETCD-212 change the `Etcd` kind as follows. The names `status.version` and `VersionUpToDate` are the
owner's to change.

- `status.version` is added (ETCD-205): an optional string of the form `MAJOR.MINOR.PATCH`, at most 32 characters,
  which the operator writes.
- The condition type `VersionUpToDate` is added to `status.conditions` (ETCD-206), with the reasons `UpToDate`,
  `ClusterVersionHigher`, `MembersOfAnotherVersion`, and `ClusterVersionNotReported` (ETCD-113). The schema of the
  conditions does not change.
- Four CEL rules are added at the root of the schema of the `Etcd` kind, not under `spec`, because they read
  `status.version`. Each one applies only to an update that changes `spec.version`, and names the field
  `spec.version` in its error:
  - ETCD-201: `spec.version: Invalid value: lowers the minor version: the cluster is at 3.7.5`
  - ETCD-202: `spec.version: Invalid value: skips a minor version: the cluster is at 3.5.37`
  - ETCD-203: `spec.version: Invalid value: needs a later patch version first: the cluster is at 3.6.10; an update
    to 3.6 needs 3.5.32 or later, and an update to 3.7 needs 3.6.11 or later`
  - ETCD-212: `spec.version: Invalid value: changes the minor version before the operator has reported the version
    of the cluster in status.version`

  The wording of the messages is not part of the requirements beyond what they say. There is no admission webhook.
- The description of `spec.version` no longer says that the operator does not prevent a lower version, and names
  the rules.
- `spec.version` keeps its pattern, its enumeration, and its being required. No object that the schema accepted
  before is invalid afterwards, and an update that leaves `spec.version` as it is is accepted (ETCD-204, ETCD-211).

The rules tighten the validation: a change of `spec.version` to a lower minor version, to one that skips a minor
version, to the next minor version from below the minimum patch version, or to another minor version before the
operator has reported `status.version` was accepted and no longer is. `make
api-check` does not report it, because it does not compare CEL rules, so the change is recorded in
`docs/api-breaking-changes.md` by hand when it is implemented. It keeps what
[ADR 0019](../../adr/0019-in-place-upgrades-of-the-operator.md) promises for an upgrade of the operator: every object
that the previous release stored is still valid and can be updated.

The internal kinds do not change. `spec.etcd.version` of the `Cluster` kind does not get these rules by this
revision: see [Known limitations](#known-limitations).

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
spec:
  version: 3.7.5
status:
  version: 3.6.18          # the lowest version that a member runs, while an update to 3.7.5 is in progress
  conditions:
  - type: VersionUpToDate
    status: "False"
    reason: MembersOfAnotherVersion
    message: 1 member runs 3.7.5, and 2 members run another version
```

ETCD-004, ETCD-006, ETCD-007, ETCD-009, ETCD-067, ETCD-068, and ETCD-213 to ETCD-215 change the `Etcd` kind as
follows, for issue #769:

- `spec.imagePersistentVolumeClaimRef` is removed, with the CEL rule on `spec` that required exactly one of it and
  `spec.bootImage`.
- `spec.bootImage` becomes required (ETCD-007). Its type and its rules do not change.
- The description of `spec.bootImage` no longer names the removed field, and says what happens to an object that
  an earlier version stored with it.

Both are incompatible changes in the sense of `make api-check` (`.spec.bootImage: became required` and
`.spec.imagePersistentVolumeClaimRef: removed`), recorded in `docs/api-breaking-changes.md`. A manifest that sets
`spec.imagePersistentVolumeClaimRef` and not `spec.bootImage`, as one written for v0.1.0 does, is rejected because
`spec.bootImage` is missing; the removed field itself is dropped without an error. An object that exists keeps its
members (ETCD-068, ETCD-213), and has to be given `spec.bootImage` before its specification can be changed
(ETCD-007, ETCD-009). The event of ETCD-214 is no API: events are not part of the schema, and the operator already
records events for `Etcd` objects (ETCD-103). The `Cluster` kind is not affected: it has never set the field
(CLUSTER-021).

The internal kinds `EtcdNodeDeployment`, `EtcdNodeSet`, and `EtcdNode` keep their field
`imagePersistentVolumeClaimRef` as it is, and so does the shape of their template that the hash is computed from, as
decision 100 of the [plan](plan.md#decisions) says.

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
spec:
  version: 3.7.5
  bootImage:                 # required
    persistentVolumeClaim:
      name: ubuntu-26-04     # for an object of v0.1.0: the claim that spec.imagePersistentVolumeClaimRef named
```

ETCD-224 to ETCD-238 change the `Etcd` kind as follows, for issue #840. The owner decided the names on
2026-12-30 (see [Open questions](#open-questions)): the same schema goes into `v1beta1`, so they have to last.

- `spec.virtualMachine` is added (ETCD-224 to ETCD-228), an optional object, of a type that the `Cluster` kind
  shares for `spec.etcd.virtualMachine` (CLUSTER-160):
  - `cpus` (integer, optional, default 1, minimum 1): the number of virtual CPUs of the virtual machine of each
    member.
  - `memory` (a `resource.Quantity`, optional, default `2Gi`): the memory of the virtual machine of each member. Two
    CEL rules reject a quantity that is not a whole number of bytes and one that is less than `2Gi`.

  The defaults are inside the object: they apply when `spec.virtualMachine` is set, and an object without it stays
  without it (ETCD-224). The field may be set, removed, and changed on an existing object (ETCD-225), and a change
  of the size replaces the members (ETCD-060). It is not incompatible in the sense of `make api-check`: an added
  optional field, and its rules apply to it alone.
- The condition type `DatabaseSizeWithinLimit` is added to `status.conditions` (ETCD-233), with the reasons
  `WithinLimit`, `NearLimit`, and `QuotaExceeded` (ETCD-113). The schema of the conditions does not change.
- The reasons `MemberUnschedulable` (ETCD-230), `DatabaseNearLimit`, and `DatabaseQuotaExceeded` (ETCD-236) of
  events are added. Events are not part of the schema.
- No field of the status and no printer column is added.
- The internal kind `EtcdNodeSpec` gets the same optional field `virtualMachine`, and the templates of
  `EtcdNodeSet` and `EtcdNodeDeployment` with it. The operator sets it only for a size other than the default
  size, as the plan describes, so the template of a cluster of the default size is what it was (ETCD-227,
  ETCD-232).

From the release that closes M5 on, a field of `v1alpha1` can no longer be removed (ADR 0019), so the field, the
condition type, and the reasons stay once a release contains them. A minimum can be lowered later, which loosens
the validation, and cannot be raised.

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
spec:
  version: 3.7.5
  replicas: 3
  bootImage:
    containerDisk:
      image: quay.io/containerdisks/ubuntu:26.04@sha256:<64 digits>
  dataDisk:
    size: 8Gi
  virtualMachine:        # optional: one virtual CPU and 2Gi when unset
    cpus: 2
    memory: 8Gi          # quota 4 GiB, warning size about 1.7 GB in use
status:
  conditions:
  - type: DatabaseSizeWithinLimit
    status: "False"
    reason: NearLimit
    message: >-
      the database of the members example-7c9f4-abcde, example-7c9f4-fghij, and example-7c9f4-klmno has reached
      the warning size of 1717986918 bytes in use: the cluster may stop answering when the database grows
      further; spec.virtualMachine.memory gives the members more memory
```

The wording of the message is not part of the requirements beyond what ETCD-235 says.

## Permission changes

Apart from ETCD-103, the operator needs no new permissions. Two of the permissions it has are unused and are removed: the probing
controllers only read Secrets and Services, and lose the verbs that write them. ETCD-090 to ETCD-094 need no
new permission, because the controller that creates the Secret of ETCD-091 already writes Secrets.

ETCD-103 needs the operator to record events. It gets the permission to create and patch `events` of the API group
`events.k8s.io`.

ETCD-110 to ETCD-114 need no new permission: the operator already has the verb `patch` on the status of every kind,
which is what server-side apply uses.

ETCD-120 to ETCD-125 need no new permission: the operator already creates and reads the Secret that holds the
cloud-init data of a member.

ETCD-007 to ETCD-009, ETCD-027, ETCD-067, and ETCD-068 need no new permission: a containerDisk volume of a
VirtualMachineInstance needs none, and the operator already creates VirtualMachineInstances.

ETCD-213 to ETCD-215 need no new permission: the operator already reads `EtcdNodeDeployment` objects and records
events.

ETCD-130 to ETCD-163 need no new permission: the operator already creates, reads, and deletes Secrets, reads
VirtualMachineInstances, and talks to etcd with the client certificate, and changing the membership of a cluster is
done through the etcd API, not through Kubernetes.

ETCD-172 to ETCD-180 need the operator to manage PersistentVolumeClaims. The `EtcdNode` controller gets the verbs
`get`, `list`, `watch`, `create`, and `delete` on `persistentvolumeclaims` of the core API group. It needs neither
`update` nor `patch`, because a claim is never changed, and nothing on PersistentVolumes or storage classes. Deleting
a VirtualMachineInstance in the phase `Failed` or `Succeeded` (ETCD-174) uses the verb `delete` that it has.

ETCD-190 to ETCD-198 need no new permission: the `Etcd` and the `EtcdNode` controllers already create and update
Secrets, and the certificates reach the virtual machines over SSH.

ETCD-216 to ETCD-223 need no new permission: the part of the operator that checks the health of etcd already reads
the Secrets and the internal objects of the members and patches the status of the `Etcd` object, and the operator
already records events (ETCD-103).

ETCD-028, ETCD-029, ETCD-069, and ETCD-155 need no new permission: the `EtcdNode` controller already lists the
`EtcdNode` objects, and the controllers already update the internal kinds that get a field.

ETCD-201 to ETCD-212 need no new permission: the rules are part of the schema, the part of the operator that checks
the health of etcd already reads the internal objects of the members and patches the status of the `Etcd` object,
and the cluster version of etcd is read from etcd with the client certificate.

ETCD-224 to ETCD-238 need no new permission: the `EtcdNode` controller already creates
VirtualMachineInstances, the part of the operator that checks the health of etcd already reads the
VirtualMachineInstances and the internal objects of the members and patches the status of the `Etcd` object, the
sizes and the alarms come from etcd with the client certificate, and the operator already records events
(ETCD-103). `config/rbac/` does not change.

## Differences from the current behavior

Until the revision of 2026-12-30 for issue #627 is implemented, the code differs from this specification in these
points:

- ETCD-251 to ETCD-253: one failed health check makes a ready member not ready, with no second one. During the
  replacement of the certificates of a member (ETCD-193) the health check of the operator can so meet the moment
  between the renames of the key and of the certificate, and the member is then not ready for about five seconds,
  against ETCD-194. The end-to-end test of ETCD-194 saw it on 2026-12-30, and it fits what it saw on 2026-12-27.

Until the end-to-end test of the revision of 2026-12-29 for issue #734 is written (issue #736), the code differs from
this specification in these points:

- ETCD-207 and ETCD-208 are what the experiment of #719 saw the code do, in five updates and one change back. No test
  claims them: the end-to-end tests change the version by a patch version only.
- ETCD-210 is what the experiment measured. No test claims it.

Until issue #838 is fixed, which the owner decided on 2026-12-30 to do in M6 (part M6b) and not for the release that
closes M5, the revision of 2026-12-30 for it is not implemented, and the code differs from this specification in
these points:

- The operator does not stop the etcd of a member before it removes it, and runs no command in its virtual machine
  (ETCD-244 to ETCD-247, and ETCD-154 and ETCD-163 as they were before the revision). The steps of ETCD-241 to
  ETCD-247 were tried on 2026-12-30 with an experiment that is not in the code.
- The operator moves the leadership to the first other member of the member list that has started, which can be a
  member that the change removes next, so the leadership can move once for each member that is removed, and it
  does not wait for a member of the present specification that is not ready (ETCD-241, ETCD-243, ETCD-250).
  ETCD-242 is what the code does, and no test claims it.
- No test claims ETCD-239, ETCD-240, ETCD-248, and ETCD-249.
- ETCD-210 does not hold, with or without the exception of ETCD-239.
  When the operator removes a member, a request to the API server that writes to etcd, such
  as a patch or a creation, can fail. The client gets a server error with a text of etcd: `raft: stopped`,
  `raft proposal dropped`, `etcdserver: request timed out`, or `error reading from server` with `EOF` or
  `connection reset by peer`. Three things cause it. When the member is the leader, the operator moves the leadership
  away first (ETCD-061), and etcd drops the writes that are in flight during the move. A member that has been
  removed takes no write any more, and its etcd listens for about one more second. And its etcd ends with requests
  in flight. The etcd client of the API server tries a read again and does not try a write again, and the API server
  passes the error on. The API server has one connection to etcd for each resource, which ends at one member, so the
  last two hit the resources whose connection ends at the removed member, and the first hits every resource.

  The investigation of #838 measured it with three members, one replica of the API server, a database of at most
  62 MB, a client that sent 20 to 100 patches and five lists a second, and a machine that was busy throughout:
  - Patches failed at 9 of 20 removals, 176 of about 288,000, and in each of the seven changes that removed a
    member. No list failed, of 27,558.
  - The failed requests of one removal were sent within 0 to 2.9 seconds, 0.9 seconds in the middle. They were
    answered within that time, except those that were answered `etcdserver: request timed out`, which were answered
    seven seconds after they were sent.
  - Of 158 failed writes that were checked afterwards, 23 had been applied all the same: 23 of the 48 that ended
    with `error reading from server`, and none of the others.
  - No write that was answered with success was missing afterwards, of 274,837 that were checked, as ETCD-062 says.

  The same was seen for every change that removes a member, and not only for an update to the next minor version: a
  change of the patch version, of the boot image, and of `spec.dataDisk`, and a decrease of `spec.replicas`. An
  increase of `spec.replicas` removes no member, and no request failed during one. ETCD-210 is the only requirement
  that promises something about requests during such a change, so no other requirement differs from the code
  because of this. The note under ETCD-210 says that the etcd client of the API server tries a request again when a
  member goes away: that is so for reads, and not for writes.

Until the revision of 2026-12-30 for issue #840 is implemented, the code differs from this specification in these
points as well:

- ETCD-224 to ETCD-232 are not implemented: there is no `spec.virtualMachine`, every member has one virtual CPU and
  `2Gi` of memory, and no configuration of etcd sets a quota. What ETCD-229 says of a virtual machine that cannot
  be scheduled is what the code is expected to do today for every change of ETCD-060, as far as reading it shows:
  it was not run, no test claims it, and nothing reports it (ETCD-230).
- ETCD-233 to ETCD-238 are not implemented: there is no condition `DatabaseSizeWithinLimit` and no event, and
  ETCD-111 does not cover them. The operator asks every member for its status and reads nothing of the answer.

Every other requirement is met by the code and claimed by a test that passes.

ETCD-224 to ETCD-238 and the terms "size of the members", "default size", "memory of a member", "database size in
use", "database file size", "quota", "space alarm", "warning size", and "counted" were added, and ETCD-006,
ETCD-060, ETCD-111, ETCD-115, the table of ETCD-113, the preconditions, and the known limitations on the quota
revised, on 2026-12-30 for issue #840, after the experiment of #795 and the owner's decision of the same day that a
user can choose the memory and the CPU of a member, that the operator warns near the limit, and that the default
stays one virtual CPU and `2Gi`. The owner answered the questions of this revision on 2026-12-30, each as it was
recommended (see [Open questions](#open-questions)); these and the decisions that were taken while drafting are
decisions 116 to 131 of the [plan](plan.md#decisions).

ETCD-216 to ETCD-223 and the terms "certificates that a member uses", "grace period", "overdue", and "reported
certificates" were added, ETCD-111 and the table of ETCD-113 revised, and the known limitation on a replacement that
keeps failing rewritten, on 2026-12-29 for issue #723, step G1 of the breakdown of M6 (#716), after the owner asked
on 2026-12-26 in issue #543 to consider a Warning event, a condition, or a status field with the earliest expiry.
The control plane specification got CP-250 and CP-251 in the same revision. The owner decided on 2026-12-30 what is
reported and after which time, and approved the names (see [Open questions](#open-questions)); these and the
decisions that were taken while drafting are decisions 103 to 114 of the [plan](plan.md#decisions). In the same
revision the row
`ClusterVersionHigher` of the table of ETCD-113 was corrected: it said that etcd cannot go back to an earlier minor
version, while etcd has a procedure for that and it is the operator that does not carry one out, as the known
limitation that names #804 says (decision 115).
The revision was implemented on 2026-12-30, with the message of `ClusterVersionHigher` corrected (issue #723).
The note after ETCD-223 and the known limitations were revised on 2026-12-30, when the `Cluster` object came to
show both reports (CLUSTER-142 to CLUSTER-145, issue #829).

ETCD-195 was revised again on 2026-12-29 for issue #627, when the owner decided, by option B of the investigation
there, that a request of its client may fail while a member cannot write to its disk or while the cluster has no
leader, and for no other reason, and the note under it was revised. That replaces the limits of the revision for
issue #637: one period of at most seven seconds in which the failed requests were sent, and a raft term that changed
while the certificates were replaced. On 2026-12-29 a stall of the disk failed a request without a change of the
term, and three stalls within 75 seconds failed requests over more than seven seconds.

ETCD-004 and ETCD-067 were removed, ETCD-006, ETCD-007, ETCD-009, ETCD-022, ETCD-068, and the term "boot image"
revised, and ETCD-213 to ETCD-215 and the terms "object without a boot image" and "boot image that the members boot
from" added on 2026-12-29 for issue #769, when the owner decided to remove `spec.imagePersistentVolumeClaimRef`
before the release that closes M5, because from that release on a field of `v1alpha1` can no longer be removed
(ADR 0019, D8 of issue #716). The owner accepted that an object of v0.1.0 would have to be created again; ETCD-213
to ETCD-215 keep its members instead, until the user sets `spec.bootImage`.

ETCD-201 to ETCD-212 and the terms "minor version", "runs", "cluster version of etcd", "version of the cluster",
"minimum patch version", and "update to the next minor version" were added, ETCD-006, ETCD-111, and ETCD-113 revised,
and the known limitations on the version revised, on 2026-12-29 for issue #734, part M6b of the breakdown of M6
(#716), after the experiment of #719. S2 of that breakdown asks that a change that lowers the version or skips a
minor version is rejected. The owner decided on 2026-12-29 what a change is compared with and that the minimum patch
versions are required (see [Open questions](#open-questions)), and that the limitation on the authority no longer
names M6 (decision D7 of #716). The decisions that were taken while drafting are decisions 87 to 99 of the
[plan](plan.md#decisions). The note of ETCD-080 was revised in the pull request of issue #735, which the owner
approves, because the condition `VersionUpToDate` of ETCD-206 shows a change of `spec.version` also while the
operator cannot update the objects of the cluster.

ETCD-028, ETCD-029, ETCD-069, and ETCD-155 and the term "first member" were added, ETCD-065, ETCD-150, and ETCD-151
were revised, ETCD-177 and ETCD-178 got the exception of ETCD-029, and the known limitation that the first member
is replaced once was removed on 2026-12-28 for issue #671, when the owner decided that creating a cluster no longer
replaces its first member, that the internal kinds may get an optional field for it, and that no field of the `Etcd`
kind changes. Until then the template of the
internal kinds said whether a member is the first one, so the template changed when the cluster became ready for the
first time, and the change replaced the first member: a whole set-up and a removal on every creation of a cluster,
and a change of the leader while the control plane on it started. The decisions that were taken while drafting are
decisions 77 to 84 of the [plan](plan.md#decisions).

ETCD-147 and the limitation on what a user sees of a setup that fails were added on 2026-12-28 for issue #667, when
the owner decided that the operator tries again a setup that failed within five minutes, as NP-085 says for a node
pool, together with the code that meets it. Until then, the wait between two attempts doubled with each failure in a
row, up to about 17 minutes.

ETCD-115 was added on 2026-12-28 for issue #627, when the owner decided that the condition `Ready` of a member that
is not ready carries the reason in its message, together with the code that meets it. Until then, a failed health
check left the message empty, and the reason was only in the log of the operator.

ETCD-195 was revised on 2026-12-28 for issue #637, when the owner decided that the election of a new leader that the
replacement of certificates did not cause may fail requests of its client, within the limits that the requirement
states, and the note under it was added.

ETCD-041 was revised on 2026-12-28 for issue #627, when the owner decided that the condition `Ready` of the `Etcd`
object says the cause in its message too, as ETCD-115 does for members, together with the code that meets it. Until
then, a failed health check of the cluster left the message empty.

ETCD-061 was revised on 2026-12-27 for issue #609, when the owner decided that the election of a new leader that
follows the removal of the old leader may leave a remaining member not ready, as long as it is healthy again two
seconds after it answered that it has no leader. That changes the decision of 2026-12-09 in issue #367 to keep the
requirement as it was. The handover of the leadership that issue #367 added stays.

The known limitations were checked against the code on 2026-12-27 for issue #507, after the members with a data disk
came to come back and the certificates of members came to be replaced. They were found to hold. The limitation that
there is no backup was added then, and the limitations that an issue now covers came to link it.

ETCD-007 to ETCD-009, ETCD-027, ETCD-067, and ETCD-068 were added, and ETCD-004, ETCD-006, ETCD-022, and ETCD-060
revised, on 2026-12-23 for issue #506, when `Etcd` got the boot image of the node pools, as the owner had decided on
2026-12-19 (decision 2 of the [node pool plan](../nodepool/plan.md#decided-by-the-owner)), together with rows of the
table of differences. Those rows were removed on 2026-12-25, when `spec.bootImage` was implemented and the end-to-end
tests and the sample moved to the containerDisk of the reference image.

The term "ready" and ETCD-006 and ETCD-102 were revised, and ETCD-130 to ETCD-137, ETCD-140 to ETCD-146, ETCD-150 to
ETCD-154, and ETCD-160 to ETCD-163 added, on 2026-12-25 for issue #499, when the operator was specified to set up
members without etcdadm and without the private key of the authority, as
[ADR 0010](../../adr/0010-what-replaces-etcdadm.md) decides, together with the rows of the table above. The
requirements on an image and the preconditions on downloads were revised at the same time. The last of those rows,
of ETCD-153, ETCD-154, and ETCD-160 to ETCD-163, were removed on 2026-12-26, when no command came to run in a member
that leaves and the upgrade from members that etcdadm set up came to be tested.

ETCD-170 to ETCD-181 were added, and ETCD-006, ETCD-060, ETCD-102, ETCD-136, and the term "objects with expected
names" revised, on 2026-12-25 for issue #502, when the data of members was specified to be kept on persistent disks, as
decision D7 of the breakdown of M4 (#495) adopted, together with the rows of the table above. The requirements on an
image and the preconditions were revised at the same time. The rows of ETCD-006, ETCD-060, ETCD-102, ETCD-170 to
ETCD-173, and ETCD-179 to ETCD-181 were removed on 2026-12-26, when `spec.dataDisk` and the claims of members were
implemented, the first step of issue #503. The rows of ETCD-136 and ETCD-174 to ETCD-176 were removed on the same
day, when members with a data disk came to come back, the second step of issue #503.

ETCD-190 to ETCD-198 and the terms "validity", "due", and "certificates of a member" were added, and ETCD-014,
ETCD-136, ETCD-146, and ETCD-160 revised, on 2026-12-25 for issue #504, when the leaf certificates of the etcd layer
were specified to be replaced before they expire, as decision D6 of the breakdown of M4 (#495) adopted, together with
the row of the table above. The requirements on an image were revised at the same time.
The row of ETCD-014, ETCD-136, and ETCD-190 to ETCD-198 was narrowed to the certificates of members on 2026-12-26,
when the operator got the flag `--etcd-certificate-validity` and came to replace the client certificate (issue #505).
The row was removed, and the specification set to `implemented`, on the same day, when the operator came to replace
the certificates of members too, the second step of issue #505.

The end-to-end tests of
ETCD-023, ETCD-120, and ETCD-122 run on the reference image since 2026-12-22, when the end-to-end tests and the sample
moved to it, which was the second step of the plan for issue #473.

The rows of ETCD-023 and ETCD-120 to ETCD-125 were added on 2026-12-19 for issue #473, when the owner decided in
[ADR 0009](../../adr/0009-os-images-of-the-virtual-machines.md) that the operator creates its own login user, and
decided its name and what an upgrade does to an existing cluster.

The table of differences was last checked against the code on 2026-12-07, the rows of ETCD-090 to ETCD-093 on
2026-12-09, and the rows of ETCD-017 to ETCD-019 and of ETCD-090 and ETCD-091 were removed on 2026-12-10, when the
code came to meet them. ETCD-082 was found to hold on 2026-12-11, when a test came to claim it. The rows of ETCD-092
and ETCD-093 were removed on 2026-12-11, when the operator came to check the host keys of members, and ETCD-094 came
to be claimed. The row of ETCD-026 was added on 2026-12-11, when the requirement came to cover a missing key, and removed on
2026-12-11, when the operator came to wait for the key. ETCD-049 was added on 2026-12-15 for issue #388, together with the code
that meets it. ETCD-072 was added on 2026-12-15, when the owner decided for issue #387 what the references in the
status mean during a deletion, together with the code that meets it. ETCD-100 to ETCD-104 were added on 2026-12-15,
when the owner decided for issue #385 what happens to an object with an expected name that the operator does not own,
together with the code that meets them. ETCD-110 to ETCD-114 were added, ETCD-045 was revised, and the note under
ETCD-048 was added on 2026-12-15, when the owner decided for issue #384 how the status is written when a write
fails or two parts of the operator write it, together with the rows of the table above. The row of ETCD-110 was
removed on 2026-12-15, when the reconcilers came to fail a reconciliation whose status they could not write. The
rows of ETCD-045 and ETCD-112 to ETCD-114 were removed, and the note under ETCD-080 was added, on 2026-12-15, when
the conditions of the `Etcd` kind came to have the standard form. The row of ETCD-111 was removed on 2026-12-16, when
the two writers of the status came to write it with server-side apply, each with a field manager of its own. ETCD-035
was added on 2026-12-18, when the owner decided for issue #436 how quickly a ready member is listed in the
EndpointSlice, and that a member whose address is missing for a moment is removed from it and listed again once the
address is back, together with the row of the table above. The row of ETCD-035 was removed on 2026-12-18, when the
operator came to watch the VirtualMachineInstances of the members. The rows of ETCD-023 and ETCD-120 to ETCD-125 were
removed on 2026-12-22, when the operator came to create the login user and to log in as the user that the user data
of each member records.

The known limitation about a deletion in the foreground was added on 2026-12-29 for issue #664, from a deletion of
each of the three layers alone in the foreground in the environment of the end-to-end tests.

## Known limitations

These are true of the operator, are not requirements, and are not changed by this specification. Nobody should rely
on them staying this way.

**Security**

- The private host key of each member (ETCD-090) is readable in the Secret that holds the cloud-init data of the
  member.
- An etcdadm member keeps the private key of the authority in its virtual machine and in the Secret that holds its
  cloud-init data until it is replaced, see the note under ETCD-163.
- The authority of ETCD-010 is valid for ten years and is never replaced. Once it has expired, no certificate that it
  signed is accepted, and replacing the leaf certificates does not help. Rotating the authorities is
  [#724](https://github.com/kkohtaka/kubernetesimal/issues/724), which the owner took out of M6 on 2026-12-29
  (decision D7 of the breakdown of M6, #716) and which has no milestone yet.
- A certificate that was replaced is not revoked: it is accepted until it expires, which is at least a third of the
  validity after it was replaced. The same holds for a copy of a private key that someone took out of a Secret.
- A client of a user that copied the client certificate out of the Secret `api-client-<name>` has to read it again
  before the copy expires. One that reads it from a volume of the Secret gets the new one when the kubelet updates the
  volume.
- Certificates are replaced only while the operator runs, and those of a member only while its SSH server answers.
  When that is not so for longer than a third of the validity, a certificate expires, and the members, the operator,
  or the API server of a control plane stop accepting the one that presents it.
- The report of a certificate that is not replaced (ETCD-216 to ETCD-221) says which certificate and when it
  expires, not why. The cause of a replacement that fails is only in the log of the operator.
- The condition `CertificatesUpToDate` is kept up to date only while the operator runs. While it does not, the
  condition keeps its last value, and only `status.certificatesExpirationTime` still says when a certificate
  expires. Nothing outside the Kubernetes cluster is told: a user or a monitoring system has to read the status.
- A certificate that is due only because it is valid for longer than the validity, as the certificates of ten years
  that an earlier version issued and as after the validity was lowered, is not reported as overdue while its
  replacement fails, until less than a third of the validity is left on it.
  `status.certificatesExpirationTime` shows its end.
- `status.certificatesExpirationTime` does not count the authority of ETCD-010, which is never replaced, nor the
  certificate of the Secret `peer-<name>`.
- The peer certificate of an etcdadm member whose certificates the operator has not replaced yet is not looked at:
  the operator sees only the certificate that such a member presents on port 2379, and only once the member has
  answered.
- The certificate of the Secret `peer-<name>` is valid for ten years and is never replaced. It is used for nothing.
- In the virtual machine of an etcdadm member, the client certificates that etcdadm issued for `etcdctl` and for an
  API server, `etcdctl-etcd-client.crt` and `apiserver-etcd-client.crt` in `/etc/etcd/pki/`, are not replaced, and
  expire one year after the member was set up. The operator uses neither.
- The serving certificate that etcdadm issued for an etcdadm member also names the addresses of the cluster Service
  and of the member's Service. The certificate that replaces it names only what the serving certificate of ETCD-132
  names, so a client that verifies such a member by the address of a Service no longer accepts it afterwards, as it
  would not accept a member that replaced it.
- etcd runs as `root` in the virtual machine of a member.
- The cluster Service and a Service per member are of the type `NodePort`, so the etcd and SSH ports of every member
  are reachable on every node of the Kubernetes cluster.
- Unless the boot image contains etcd, a member needs to download etcd from GitHub when it is set up.

**Resilience**

- Without `spec.dataDisk`, the data of a member lives on the boot disk, which is deleted with its virtual machine, and
  it has only the room that the root file system of the boot image has free. On the reference image that is less
  than 200 MB once etcd is installed, while the quota of a member is 2 GiB or more (ETCD-231).
- Without `spec.dataDisk`, a member whose virtual machine is deleted or fails is not set up again (ETCD-178). A
  virtual machine that is deleted is created again, one that fails stays as it is, and the member stays not ready
  until a change of ETCD-060 replaces it. Repairing it is
  [#600](https://github.com/kkohtaka/kubernetesimal/issues/600).
- A member whose data is lost, because it comes back without a data disk or with an empty one (ETCD-177), is not
  removed from the member list and added again by the operator. Repairing it is
  [#600](https://github.com/kkohtaka/kubernetesimal/issues/600).
- A member whose data disk is a volume that can be attached only on one node, as local volumes can, does not come back
  while that node is gone. The operator does not move its data, and does not repair the member (#600).
- The operator makes no backup of etcd and cannot restore a cluster from one. A cluster whose members all lose their
  data, or whose data is deleted or corrupted, cannot be brought back by the operator. Backup and restore are
  [#599](https://github.com/kkohtaka/kubernetesimal/issues/599).
- The size of a data disk is never expanded. A change of `spec.dataDisk.size` replaces the members (ETCD-060). The
  quota of etcd does not follow the size of the data disk: it follows the memory of a member (ETCD-231), and
  nothing checks that the data disk has room for it.
- **A member of the default size cannot serve its quota.** Its quota is etcd's default of 2 GiB (ETCD-231), and in
  the experiment of #795 a cluster of such members stopped being available at about 1 GB, without an alarm of etcd.
  The condition `DatabaseSizeWithinLimit` warns at about 430 MB in use (ETCD-233). The same holds, at other sizes,
  for every member of up to `4Gi`.
- **A member of the default size serves a database of about 500 MB in use at most, far below the quota.** It has
  one virtual CPU and 2 GiB of memory. In the experiment of
  [#795](https://github.com/kkohtaka/kubernetesimal/issues/795), with three members and mostly one run each,
  requests went on without a failure up to about 500 MB of small objects, failed at about 1 GB in every run, also
  without any load beyond the compactions that the API server asks for every five minutes, and began to fail near
  500 MB while objects of 100 kB were written. Memory limits it: once the database does not fit into the memory of
  a member beside the rest of etcd, every compaction reads it from the disk for minutes. The default quota of 2 GB is
  therefore not reached first, and etcd raises no alarm. A defragmentation, which the operator never runs, blocked a
  member for 23 s at 500 MB of small objects and for minutes at 750 to 800 MB, and got etcd killed for memory at
  500 MB of objects of 100 kB.
- **The warning size and the quota are inferred for every size but the default.** The experiment ran members of
  `2Gi`, and of `3Gi` once, with data that was all ConfigMaps and without nodes. A cluster with many watches, or
  with objects of 100 kB that are written in bulk, can fail below the warning size, and the size of the virtual
  CPUs was never what limited a run.
- **The warning looks at the size in use only.** A database file that is much larger than what is in use, as after
  many objects were deleted, takes the same memory as before and is not reported until the space alarm is raised.
  Only a defragmentation makes the file smaller. The operator never defragments, and a defragmentation by hand
  blocks the member and was killed for lack of memory on a member of the default size.
- **The operator does not disarm the space alarm.** After the cause is gone, because data was deleted and the
  members were defragmented, or because the members were replaced by larger ones with a higher quota, the cluster
  accepts only reads and deletes until someone runs `etcdctl alarm disarm` with the client certificate. The
  condition `DatabaseSizeWithinLimit` stays `False` with `QuotaExceeded` until then.
- **A change to a smaller size can stop the cluster from accepting writes.** When the database file is larger than
  the quota of the new size, the first new member raises the space alarm. Nothing rejects such a change and nothing
  holds it back. The way out is a larger size again, and then to disarm the alarm.
- **A change of the size needs room for one more virtual machine,** of the new size, next to all members of the old
  size (ETCD-228). While there is none, the change waits (ETCD-229), with no time limit, and what a user sees is
  the event of ETCD-230, the condition `Ready` of the `EtcdNode` object of the new member, and `MembersHealthy`
  with the reason `MemberMissing`, as during every replacement. Only a virtual machine that the scheduler reports
  as not schedulable is reported this way: one that a ResourceQuota or a LimitRange of the namespace refuses shows
  in the events of its VirtualMachineInstance.
- Nothing on the `Etcd` object says that a change of the size has finished, as for a change of the boot image or
  of the data disk. The `EtcdNode` objects show the members.
- **The memory is reserved, the CPU is not.** The management cluster reserves the memory of a member and what
  KubeVirt adds for running it. For the virtual CPUs it reserves what KubeVirt asks for by default, a tenth of a
  CPU for each, so the virtual CPUs of a member compete with everything else on the node. Limits, dedicated CPUs,
  and a share of its own cannot be set.
- The size of the members applies to every member alike, and to no node of a node pool: the `NodePool` kind has no
  such field.
- The condition `DatabaseSizeWithinLimit` is kept up to date only while the operator runs and a member answers,
  and it comes up to five minutes after the database (ETCD-234). Nothing outside the Kubernetes cluster is told.
- When the Secrets of ETCD-010 to ETCD-012 are deleted, they are created again with new keys, which the running
  members do not have.
- **The operator has no way back from a complete update to the next minor version.** Once the condition
  `VersionUpToDate` is `True` for the new version, a change to the earlier minor version is rejected (ETCD-201).
  etcd has a procedure for a downgrade, which restarts the members in place with the older binary, but the operator
  changes a version only by replacing members, and in the experiment of #719 a new member of the earlier minor
  version did not start, also after `etcdctl downgrade enable`. A downgrade is to be tried in an experiment after the
  release that closes M5 ([#804](https://github.com/kkohtaka/kubernetesimal/issues/804)). The upgrade guides of etcd
  ask for a snapshot before an update. The operator takes none, and cannot restore one (#599). Going back is
  possible only while the update is in progress (ETCD-208).
- ETCD-201 to ETCD-203 judge a change by `status.version`, which lags behind the cluster by up to a minute and is
  not written while the operator does not run. A change to the earlier minor version in the moment after an update
  has completed can therefore be accepted. It is not carried out, loses nothing, and is undone by changing
  `spec.version` forward again (ETCD-209).
- While `status.version` is not set, the minor version of `spec.version` cannot be changed (ETCD-212): on a new
  object until its first member answers, after an upgrade of the operator until it has reported, and for as long as
  the cluster never answers. An `Etcd` object that was created with the wrong minor version and has not come up is
  deleted and created again.
- A change of `spec.version` to a lower patch version of the same minor version is accepted and carried out by
  replacing the members, as before. Nothing checks whether etcd supports that for the two patch versions.
- Nothing reports that an update has stopped making progress, as when a new member cannot be set up. The condition
  `VersionUpToDate` then stays `False` with the reason `MembersOfAnotherVersion` and the same numbers, and the cause
  is in the conditions of the `EtcdNode` object of the new member (ETCD-115, and the first point under Reporting).
  There is no time limit after which the operator gives up or goes back.
- An update to the next minor version does not wait for the cluster to be healthy first, which the upgrade guides
  of etcd ask for. ETCD-061 and ETCD-066 keep the operator from removing a member while its replacement is not
  ready.
- A client that talks to etcd itself through the cluster Service can lose a request in the second in which a member
  is removed during a replacement, and has to try again. ETCD-210 is about clients of an API server.
- In a cluster of one or two members, a request to the API server that writes can fail while a member is removed:
  the etcd of the member is not stopped first, because the members that are left would be no quorum without it
  (ETCD-245). The same holds for a member that is removed while another member does not answer.
- Between the stop of the etcd of a member and its removal, a cluster of three members tolerates no failure of
  another member (the note after ETCD-249).
- The revision for issue #838 was tried with three and with four members, with one and with two replicas of the API
  server, and, where it was measured, a database of at most 62 MB. Five members and a larger database were not
  tried.
- An update to the next minor version was tried with three members, a database of a few hundred kilobytes, and
  short requests of one client. A cluster of one or of five members, a large database, watches, leases, and the
  oldest patch versions that ETCD-203 allows were not tried.
- The `Cluster` kind has the same rules for `spec.etcd.version`, judged against `status.etcdVersion`, a copy of
  `status.version` of its `Etcd` object (CLUSTER-150 to CLUSTER-159 of the
  [specification of clusters](../cluster/spec.md)). The copy can be up to a minute behind, and while it is, a change
  that ETCD-201 to ETCD-203 or ETCD-212 reject can be accepted for the `Cluster` object; the operator's update of the
  `Etcd` object is then rejected, so the change is not carried out until `spec.etcd.version` is corrected
  (CLUSTER-156).
- Nothing checks that `spec.version` is a version of etcd that the Kubernetes version of a control plane on the
  cluster supports.
- When the containerDisk of `spec.bootImage` cannot be pulled, the virtual machine of a member does not start and
  the member does not become ready. The status of the `Etcd` object does not say why; the events and the status of
  the VirtualMachineInstance do.
- When the contents of a PersistentVolumeClaim of the boot image are overwritten in place, the operator does not
  notice, and members that are created afterwards boot the new contents. Use a new claim with a new name.
- The virtual machines cannot be live-migrated, because they are attached to the Pod network with KubeVirt's bridge
  binding.

**Reporting**

- A member whose setup fails is seen in the condition `Provisioned` of its `EtcdNode` object, which is `False` with
  the reason `ProvisioningFailed` and the message of the last failure, and in the log of the operator, where each
  failed attempt is a line `Reconciler error` that names the `EtcdNode`, except while the virtual machine does not
  answer or etcd refuses a change for now (ETCD-152), which the operator waits for without logging an error. Nothing
  in the status says when the operator tried last or when it tries next: the message is often the same from one
  attempt to the next, and `lastTransitionTime` changes only when the `status` of the condition changes. ETCD-147 bounds the wait between two attempts, not an attempt itself, which may take
  up to ten minutes, the time limit of the operator for a command in a virtual machine. A user who has fixed the cause
  and does not want to wait can restart the operator, which replaces no member (ETCD-082) and tries every member
  that is not set up right after it starts.
- `status.replicas` repeats `spec.replicas` and says nothing about the members that exist.
- `status.observedGeneration` is never set.
- The Secret `peer-<name>` and the status fields that name it exist but are not used for anything.

**Deleting**

- **A deletion in the foreground is not supported.** When an `Etcd` object, or an object that owns it, is deleted
  with `kubectl delete --cascade=foreground`, or with the propagation policy `Foreground` through the API, the
  garbage collector of Kubernetes deletes the objects that the `Etcd` object owns without waiting for the operator.
  The Secrets of ETCD-010 to ETCD-012, the Secret `peer-<name>`, the cluster Service, and its EndpointSlice go at
  once, while the virtual machines of the members still run, and the references in the status name them until the
  `Etcd` object is gone, against ETCD-072. In a test with one member on 2026-12-29, the `Etcd` object existed for
  7 more seconds, its virtual machine and data disk were deleted afterwards, nothing was left behind, and the
  operator logged no error. A plain `kubectl delete` is in the background and keeps the order.

## Open questions

For the revision for issue #840, the owner decided on 2026-12-30. Questions 1, 3, and 4 were answered, each as it
was recommended. Questions 2, 5, and 6 were shown to the owner as they were recommended, and the owner approved the
revision with them. The [plan](plan.md#decisions) says what each option costs (decisions 116, 117, 121, 122, 124,
125, and 130). The first two fix names and bounds of the API, which the first release that contains them makes
permanent.

1. **The form and the names of the fields: an object `spec.virtualMachine` with two fields of its own, `cpus` (an
   integer) and `memory` (a quantity)** (ETCD-224, decision 116), and `spec.etcd.virtualMachine` on the `Cluster`
   kind. It says what a member is given, in the two numbers that the experiment was about, and each has one
   meaning: the guest has that many virtual CPUs and that much memory. The object leaves room for other settings
   of the virtual machine later, and a `NodePool` can get the same type. The cost is that it is not the form that
   users know from Pods, and that what the management cluster reserves for the CPU cannot be set (a known
   limitation), and neither can a limit; if that is wanted later, it is added as further optional fields of the
   same object. The alternatives were `spec.resources` as Kubernetes has it, with `requests` and `limits` for
   `cpu` and `memory`, to which KubeVirt gives meanings that a user does not expect from a Pod (the memory of the
   guest is the request, not the limit; the number of virtual CPUs is the CPU limit, or the request when there is
   no limit, rounded to a whole number; and a memory limit is a limit on the Pod around the virtual machine, which
   the kernel enforces by killing it), so that the quota and the warning would have to pick one of the two
   numbers, and which accepts resources that mean nothing here; `spec.cpus` and `spec.memory` next to
   `spec.replicas`, which is shorter and leaves no place for what comes next; and the names `machine`, `cpuCores`,
   the word of KubeVirt for the field that the number goes into, and `memoryRequest`.
2. **The smallest size: one virtual CPU and `2Gi`, the size of today, and no maximum** (ETCD-224, decision 117),
   as it was written. A smaller size is not allowed. It is the only lower size that was ever run, in every test
   and in the experiment, and what the default member can serve is already little. The cost is that a management
   cluster that is short of memory, as the one of #835 was, cannot make the members smaller. The alternative was
   `1Gi`, which was not tried: neither the set-up on the reference image nor etcd under any load. A minimum can be
   lowered in a later release without breaking anything, and can never be raised. A size that does not fit is
   handled as point 6 says.
3. **The quota of etcd follows the memory upwards only** (ETCD-231, decision 122): half of the memory for a member
   of more than `4Gi`, never less than etcd's default of 2 GiB and never more than 8 GiB, which etcd gives as the
   largest sensible value. A member of up to `4Gi` keeps the default, and its configuration does not change at
   all. So no cluster that exists gets a lower quota than today, now or when its members are replaced later, and a
   user who gives the members `8Gi` gets a quota of 4 GiB and is not stopped at 2 GiB. The cost is that a member
   of the default size keeps a quota of 2 GiB that it cannot serve: it fails at about half of it, without the
   alarm, and only the warning tells the user. The alternatives were half of the memory for every size, which is
   1 GiB for the default size and would turn the failure at 1 GB into etcd's documented alarm, but cannot reach
   members that exist without a command in their virtual machines and a restart of etcd, which an upgrade must not
   do, so it would come with the next member: a cluster of the default size whose database file is above 1 GiB
   would have its alarm raised, and accept no writes, when a member is added or the version of etcd is updated,
   and the alarm has to be disarmed by hand, also after the members were made larger, so the operator would have
   to hold such a change back and to disarm alarms, which this revision does not specify; a field of its own for
   the quota, which leaves the number to the user and can be added later; and no change, which stops a member of
   any size at 2 GiB.
4. **The warning: a condition, `DatabaseSizeWithinLimit`, and a Warning event when it becomes `False`, computed
   from the size in use, at a fifth of the memory of a member** (ETCD-233 to ETCD-237, decisions 124 and 125),
   which is about 430 MB for the default size, four fifths of the 500 MB that the user documentation gives. The
   condition also reports that the quota was exceeded. It is the form of `CertificatesUpToDate`, without a field
   in the status. The cost is a condition type and three reasons, for good, a number that is measured for the
   default size and inferred for every other, and that a file that is large while little is in use is not warned
   about. The alternatives were a quarter of the memory, the documented limit itself, which warns where the first
   failures were seen; the file size, which a user cannot lower without a defragmentation; a share of the quota,
   which for the default size is far above what the member serves; an event alone, which is gone after an hour;
   and a field with the sizes, which would be written with every check and can be added later.
5. **The `Cluster` object gets a condition of its own, `EtcdDatabaseSizeWithinLimit`, copied from the `Etcd`
   object, and not one condition together with the missing member of
   [#835](https://github.com/kkohtaka/kubernetesimal/issues/835)** (CLUSTER-161, decision 130), as it was written.
   `Ready` is not changed. A database near its limit and a missing member ask for different things from the user,
   at different speeds, and one of them must not hide the other. #835 then adds its own condition in the same
   form, in its own revision. The cost is a seventh condition type on the `Cluster` kind, and an eighth with #835.
   The alternative was one condition for the state of the etcd cluster, with a reason for each cause, which keeps
   the list short, shows only the first cause, and ties this revision to #835.
6. **A size that does not fit into the management cluster waits, removes nothing, and says so** (ETCD-229,
   ETCD-230, decision 121), with an event and in the condition of the member, as it was written. The cluster keeps
   all its members and its data. The cost is that a change needs room for one more virtual machine than the
   cluster has, and that it waits without a time limit. The alternatives were to remove an old member first when
   the new one does not fit, which breaks ETCD-061 and, in a cluster of one member without a data disk, loses the
   data; and to give up after a time, which needs a state to go back to.

For the revision for issue #627 (ETCD-251 to ETCD-253), the owner decided on 2026-12-30, each as it was
recommended. The [plan](plan.md#decisions) says what each option costs (decisions 145 and 149).

1. **The second health check starts one second after the first one failed** (ETCD-251), and not at once, as the
   first decision of that day read. A health check can fail within milliseconds: when it is `/health` that meets
   the two renames of ETCD-193, etcd refuses the handshake at once, and a second health check that starts at once
   can meet the same renames. In the failure of 2026-12-30 it was the status request that was refused, which gives
   up only after its one second, so that "at once" would have been late enough there by chance. The cost is one
   second more until a member that stopped is not ready, at most seven seconds in place of six after the first
   health check began. The alternative was at once, which is simpler to say and leaves the case of a refused
   `/health` uncovered.
2. **The conditions `Ready` and `MembersHealthy` of the `Etcd` object stay as they are, and the weakness is named
   as a risk** (the [risks](plan.md#risks) of the plan). `Ready` (ETCD-041) asks `/health` through the cluster
   Service, and `MembersHealthy` (ETCD-042) sends every member a status request that waits at most one second;
   neither tries a second time, so one handshake that etcd refuses between the two renames makes the condition
   `False` until the next check, five seconds later. No run has shown it, the test of ETCD-194 does not look at
   it, and with a check every three minutes it is rare. The alternatives were the same second try for both in this
   revision, which adds two requirements and their tests, and an issue of its own.

For the revision for issue #838, the owner decided on 2026-12-30 that the fix is to end the connections of a member
before it is removed (way A of the investigation) and to move the leadership once, and that ETCD-210 gets an
exception for the moment in which the leadership moves. The owner answered the five questions of the revision on the
same day, each as it was recommended. The [plan](plan.md#decisions) says more (decisions 132 to 143).

1. **ETCD-210 covers every change that replaces members (ETCD-060) and every decrease of `spec.replicas`**, in a
   cluster of three or more members before and after. The investigation saw the same failures in all of them, and
   the fix is in the removal of a member, which they share. The cost is one more end-to-end probe, in the test of
   another change than the update of the minor version, of about a minute on a cluster that the test has anyway.
   The alternative was to leave the promise at the update to the next minor version: the operator behaves the same,
   and nothing is promised for the rest.
2. **etcd is stopped by a command in the virtual machine (A)**, the command over SSH that stops the unit
   `etcd.service`, as ETCD-244 says, and not by shutting the virtual machine down (A2). A keeps ETCD-052 as it is,
   was tried, takes seconds, and can be taken back: the etcd of a stopped member starts again. A2 would keep
   ETCD-154 and ADR 0010 as they are, and has to turn ETCD-052 around: the virtual machine would be deleted while
   the member is still in the member list, which was not tried, cannot be taken back, and leaves a cluster that then
   loses its quorum with a member that only the operator and KubeVirt can bring back. The cost of A is that ETCD-154
   and ETCD-163 are revised, that
   [ADR 0023](../../adr/0023-stopping-etcd-before-its-member-is-removed.md) changes one sentence of ADR 0010,
   "Nothing is run in the guest to leave the cluster", and that the removal of a member depends on the SSH access to
   it, for at most 120 seconds (ETCD-246). Decision 133 of the plan works both out.
3. **The numbers of the exception** (ETCD-239): the requests to patch that fail in one change were sent less than
   one second apart, each is answered within the ten seconds of the client, and the leadership moves once. A run
   of the design on 2026-12-30 saw them in 14 changes with 13 moves, with 100 patches a second: 0 to 11 failed
   patches for each move, sent within 0.12 seconds at most, and answered either at once or seven seconds later; no
   failed list, and no failure at a removal of a follower. One second is the time after which etcd gives a move
   up. The [plan](plan.md#what-the-run-of-2026-12-30-found) has the numbers. The alternative was no number, which
   no test can fail.
4. **The etcd that the operator stopped starts again by itself** when its virtual machine is still there
   (ETCD-247), which bounds the time in which the cluster has a stopped member. It needs neither the operator nor
   the management cluster, so it also holds when the operator is down, and in a management cluster that runs on
   itself (#403), where a cluster without a quorum has no operator to help it. The cost is a timer in the guest and
   an end-to-end test of it. The alternatives were that the operator starts it again, which needs a time in the
   status of the internal object and does not help when the operator is the one that is down, and nothing: the
   operator asks for the removal within ten seconds of the stop, and a second failure in those seconds costs the
   quorum until the member that failed is back.
5. **In a cluster of one or two members nothing is stopped, and nothing is promised** (ETCD-245). With two voting
   members, a stopped one leaves no quorum to remove it with. The cost is that the replacement of a cluster of one
   member, and a decrease to one, can still fail a write, which stays a known limitation. No alternative is known
   that keeps the quorum.

The review of the pull request of the revision raised one more question, which the owner answered on 2026-12-31,
as it was recommended (decision 134 of the plan):

6. **When members of the present specification exist and none is ready, the operator waits** with the removal of a
   member that leads: it neither moves the leadership nor removes the member until one is ready (ETCD-241,
   ETCD-250). So the leadership moves exactly once in a change (ETCD-243). The cost is that the member that leads
   stays out of the cluster Service and keeps leading for as long as the new member is not ready, that the wait has
   no end of its own, and that it was not tried on real machines. The alternative was to move the leadership to
   another member that has started at once, as the operator does today, which moves it a second time when that
   member is removed. That stays only where no member of the present specification exists, since there is nothing
   to wait for.

For the revision for issue #723, the owner decided on 2026-12-30, each as it was recommended. The
[plan](plan.md#decisions) says what each option costs (decisions 103, 105, and 110 to 112).

1. **What is reported: all three** (ETCD-216 to ETCD-221), a condition, a Warning event when the condition becomes
   `False`, and a status field with the earliest end of the validity. The condition is what `kubectl get`,
   `kubectl wait`, and a monitoring system read, and it stays for as long as the state lasts. The event costs
   nothing in the API, and is gone after an hour. The field is the only one of the three that stays true while the
   operator does not run, which is one of the causes of a certificate that is not replaced. The cost is a condition
   type and a field that can no longer be removed after the release that closes M5. The alternatives were the
   condition and the event without the field, which says nothing true once the operator is down; a repeated event
   alone, as ETCD-214 has it, which adds nothing to the API and is found only by someone who looks at the events of
   the `Etcd` object; and the field alone, which leaves the judgement to the user.
2. **The names stay as they were drafted**: the condition `CertificatesUpToDate`, as `VersionUpToDate` of this kind
   and `BootImageUpToDate` of the node pools, with the reasons `ClientCertificateOverdue`,
   `MemberCertificatesOverdue`, and `UpToDate`; the event reason `CertificatesOverdue`; and the field
   `status.certificatesExpirationTime`. The owner saw them and approved the revision without changing one. The
   alternatives for the field were `certificatesExpiryDate`, the name that Cluster API uses for the same thing on a
   Machine, and `certificatesNotAfter`.
3. **The time: one hour after the certificate became due** (the terms "grace period" and "overdue", ETCD-217), which
   with the default validity is about 121 days before it expires. One hour is longer than every wait that the
   operator makes by itself, so a member whose virtual machine restarts or an API server that is busy causes no
   report, and short enough to be seen on the day on which the replacement first fails. The alternatives were the
   first failed attempt, which reports within a minute and also reports every failure that the next attempt
   repairs, and a day, which is quieter and tells the user a day later of about 121.
4. **The `Cluster` object gets a condition of its own, in a revision of the specification of the `Cluster` kind of
   its own, after pull request #797 is merged**, which revises that specification now. Until that revision is
   implemented, the `Cluster` object shows nothing (the note after ETCD-223), and a user of a `Cluster` object has
   to look at its `Etcd` and its `ControlPlane` object. The alternatives were to leave it so, and `Ready` `False`
   with a reason of its own, which is cheap and says that a cluster that works is not ready, some 121 days before
   anything breaks.
5. **The etcd client certificate of the API server is reported on the `ControlPlane` object** (CP-250, CP-251), with
   a condition `EtcdClientCertificateUpToDate` and a field `status.etcdClientCertificateExpirationTime`, as it was
   drafted: the owner saw it and approved the revision without changing it. The `Etcd` object cannot report it,
   because it does not know the control planes that use it. The alternative was to report nothing for that
   certificate until the `Cluster` object reports it, which leaves the certificate whose expiry stops the API
   server of a workload cluster, and of a management cluster that runs on itself, as the one that is only in the
   log.

For the revision for issue #734, the owner decided on 2026-12-29:

1. **A change of `spec.version` is compared with the version that the cluster is at, held in the status** (ETCD-201
   to ETCD-205, ETCD-212). Going back while an update is in progress is accepted. A lower minor version after the update, a
   skipped minor version, and the next minor version while members of the one before the current one remain are
   rejected. The alternatives were to compare with the `spec.version` before the update only, which leaves no way
   back during an update and cannot stop `3.5` to `3.6` to `3.7` applied in a row, and to reject nothing in the
   schema and let the operator refuse and report.
2. **The minimum patch versions are required, for every member and not only for `spec.version`** (ETCD-203):
   `3.5.32` before `3.6`, and `3.6.11` before `3.7`. The alternative was to name them as advice.

The other decisions of that revision are decisions 87 to 99 of the [plan](plan.md#decisions), the owner's to
overrule.

The decisions that were taken while drafting are listed in the [plan](plan.md#decisions), so that they can be
overruled: for issue #506, decisions 21 to 23, for issue #499, decisions 24 to 41, for issue #502, decisions 42
to 56, for issue #504, decisions 57 to 74, for issue #671, decisions 77 to 84, for issue #723, decisions 103
to 115, for issue #838, decisions 132 to 143, and for issue #627, decisions 144 to 149. The owner decided on
2026-12-30 for issue #627 that a ready member that fails one health check is asked a second time, and is not ready
only when that fails too (decision 144), that the second health check starts one second after the first one failed
(decision 145), and that the conditions of the `Etcd` object stay as they are (decision 149). The owner decided on 2026-12-29, from finding 1 of the review of the API in issue #717, that `spec.version` of
`Etcd` becomes required and loses its default `3.5.1` before the release that closes M5 (issue #756, decision 86). The owner decided that `Etcd` gets `spec.bootImage` next to
`spec.imagePersistentVolumeClaimRef`, mutually exclusive with it, on 2026-12-19 (decision 20), and that
`spec.imagePersistentVolumeClaimRef` is removed before the release that closes M5 on 2026-12-29 (issue #769,
decision 100). The owner decided the name of the login user, what an upgrade does to an existing cluster, and that the
default user of the image is not created, on 2026-12-19 for issue #473 (decisions 18 and 19).
