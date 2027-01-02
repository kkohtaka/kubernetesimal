---
status: approved
---

# Machines that the operator does not create

## Purpose

A user has a machine that kubernetesimal did not create, such as a physical machine, and wants it to be a worker node
of a cluster whose control plane kubernetesimal runs. The user describes the machine with one `ExternalNode` object,
and the operator checks the machine, joins it, reports it, and, when the object is deleted, removes it so that its
credentials can no longer write into the cluster. This specification says what the user can rely on.

It belongs to milestone M7 of the [roadmap](../../roadmap.md), "Manage an existing cluster", which is stage 1 of
self-hosting ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)), and is step S-D of its breakdown
([#907](https://github.com/kkohtaka/kubernetesimal/issues/907),
[#918](https://github.com/kkohtaka/kubernetesimal/issues/918)). It writes the decisions of
[ADR 0026](../../adr/0026-machines-that-the-operator-does-not-create.md) down as requirements, and settles what that
record left to it.

## Scope

Two new kinds of the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1`, and everything a user can observe
as a result of creating, changing, and deleting an object of them:

- `ExternalNode`, one object per machine: its specification and status, how the operator reaches the machine, the
  check before the machine joins, the join, what the operator reports after the join, and the removal of the machine
  when the object is deleted: the drain, the denial of its identity, the deletion of its `Node`, and the reset.
- `NodeDenial`, one object per node name whose identity may not write into a workload cluster: what it does in the
  workload cluster, how it is kept there, and how it ends.

It also covers what the operator writes into the workload cluster and into the management cluster for the two kinds,
the objects that it finds under a name that it expects and does not own, the permissions, and the preconditions on
the machine and on the network.

In this specification, the **management cluster** is the cluster the operator runs in, the **workload cluster** is
the cluster that a machine joins, and a **machine** is a computer that the operator did not create and that an
`ExternalNode` object describes. It need not be physical: in CI a virtual machine outside the management cluster
stands in for it.

### Out of scope

- **Installing and updating a machine.** The user installs what a machine needs and updates it, also for a change of
  the Kubernetes version (D6 of #907). The operator installs nothing (MACH-022). An operator that upgrades machines is
  [#931](https://github.com/kkohtaka/kubernetesimal/issues/931).
- **What a machine means for the upgrade of a `Cluster`.** The
  [specification of upgrades](../upgrade/spec.md) says so after its revision of
  [#919](https://github.com/kkohtaka/kubernetesimal/issues/919). This specification says what the operator reports
  (MACH-061, MACH-062).
- **The endpoint at which a machine reaches the API server.** The
  [specification of control planes](../controlplane/spec.md) says so after its revision of
  [#916](https://github.com/kkohtaka/kubernetesimal/issues/916)
  ([ADR 0025](../../adr/0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md)).
- **Machines in the status of a `Cluster` object.** A `Cluster` object neither owns nor counts an `ExternalNode`
  object. Whether it reports them is for the revision of the specification of clusters
  ([#917](https://github.com/kkohtaka/kubernetesimal/issues/917)).
- **The network between nodes.** That every node reaches every other node is a precondition. The operator neither
  checks it nor reports a cluster that breaks it (D7 of #907).
- **KubeVirt on the workload cluster.** The user installs it (D8 of #907, ADR 0027).
- **Shorter certificates of kubelets, and replacing the authorities.** CP-130 does not change (ADR 0026), and the
  rotation of the authorities is [#724](https://github.com/kkohtaka/kubernetesimal/issues/724).
- **Settings of the node.** Labels, taints, and settings of the kubelet other than those of the control plane
  (CP-152) cannot be set through the object. The user sets labels and taints on the `Node` object, and they are gone
  when the machine is removed.
- **Remediation.** A machine whose `Node` is not ready is not reset, joined again, or removed (MACH-065).
- **Control plane nodes.** A machine joins as a worker. The form of the control plane in stage 2 is decided before
  M8.
- **Cluster API.** Nothing of Cluster API is installed, imported, or required (ADR 0024).
- **Everything under [Known limitations](#known-limitations).**

## Background

[ADR 0026](../../adr/0026-machines-that-the-operator-does-not-create.md) is the base of this specification. The owner
decided there, and in the breakdown of M7:

- One object per machine, and the operator checks, joins, and removes the machine over SSH, with a key that the user
  provides and that lies in a Secret of the management cluster (D3).
- A machine gets its credentials as a node of a node pool does: a bootstrap token of at most 15 minutes for that
  machine, and a client certificate that its kubelet renews (D5).
- A machine is removed in this order: the drain, then a denial of every write of its identity in the workload
  cluster, then the deletion of its `Node`, then the reset over SSH.
- The name of a removed machine can be used again, and the denial ends then, just before the new machine joins.
- The user installs and updates a machine (D6). After the join the operator reads the version from the `Node`,
  reports it, and names a version outside what Kubernetes supports, without acting on it.
- The drain has no time limit while the `Node` is `Ready`, and a bound once it is not. The denial is one
  ValidatingAdmissionPolicy with one binding and one ConfigMap of names in the workload cluster, and the list of
  names is kept in the management cluster as well, from which the operator writes them again. The reset is tried a
  bounded number of times, and the record of the denied name says when the machine was not reset.

What ADR 0026 left to this specification is decided in the [plan](plan.md#decisions) and listed there for the owner
to overrule: the name of the kind, the bound of the drain, the number of attempts of the reset, the form and the
names of the objects of the denial and who writes them, whether the operator waits for every replica of the API
server, how names of machines and of nodes of node pools are kept apart, and what a user does about a machine whose
identity is in the wrong hands.

The experiment of [#911](https://github.com/kkohtaka/kubernetesimal/issues/911#issuecomment-8295153170) is why the
denial exists: the copied identity of a node whose `Node` was deleted created its `Node` again, was given Pods and
the tokens of their ServiceAccounts, and renewed its own certificate without end. The policy of this specification
is the one that stopped it there.

### What a machine needs from its environment

These are preconditions, not requirements. When one does not hold, the behavior is unspecified, except for what the
check of MACH-030 detects and what a requirement says is reported.

**The machine**

- It meets "Running a node" of
  [the contract of a node image](../nodepool/spec.md#the-contract-of-a-node-image), which names no distribution.
  `hack/nodeimage/install.sh` is one way to get there on Ubuntu (ADR 0009). "Booting" of that contract does not
  apply: the operator uses no cloud-init on a machine.
- An SSH server runs on it and presents an Ed25519 host key. The login user exists, accepts the public key that
  belongs to the private key of the Secret, and runs any command as `root` with `sudo` without being asked for a
  password. `bash` is installed.
- It is not a node of any cluster when it is to join: it holds no `/etc/kubernetes/kubelet.conf` (MACH-032).
- Its clock is right within what TLS and a bootstrap token of 15 minutes need.

**The network**

- The Pods of the management cluster, the operator's among them, reach the SSH port of the machine at
  `spec.ssh.address`.
- The machine resolves and reaches the endpoint of its control plane (CP-051), on the port of the API server and on
  the port of the tunnel (CP-171). A control plane that is to take machines from outside the management cluster is
  created with an external endpoint (ADR 0025). The machine is not assumed to reach the Pod network, the Services, or
  the DNS of the management cluster.
- Every node of the workload cluster reaches every other node in both directions, for the tunnel of Cilium (UDP
  8472) and its health checks. In a cluster that mixes machines and the virtual machines of node pools this does not
  hold by default (#909).

**The workload cluster**

- Its API server serves `admissionregistration.k8s.io/v1` with ValidatingAdmissionPolicy, which every Kubernetes
  version that a control plane can have does.

### Terms

- The **object** of a machine is its `ExternalNode` object, named `<name>`. The **name of a machine** is the name of
  its object.
- The **control plane of a machine** is the `ControlPlane` object that `spec.controlPlaneRef` names, in the namespace
  of the object, and the workload cluster is the one that its API server serves. The control plane is **available**,
  the **version that the control plane is at**, its **minor version**, and the **network plugin of the control
  plane** are as the [specification of node pools](../nodepool/spec.md#terms) defines them.
- The **login user** of a machine is `spec.ssh.user`. The **SSH key** is the private key in the key `ssh-privatekey`
  of the Secret that `spec.ssh.privateKeySecretRef` names, in the namespace of the object. The **host key** is
  `spec.ssh.hostKey`.
- The operator **connects** to a machine when it opens an SSH connection to `spec.ssh.address` on `spec.ssh.port`.
- The **identity** of a node name `<node>` is the user `system:node:<node>` of the workload cluster, whatever
  certificate proves it. The identity of a machine is that of its name.
- The **`Node` of a machine** is the `Node` object of the workload cluster with the name of the machine.
- The **mark** is the label `kubernetesimal.kkohtaka.org/external-node` of a `Node` object, with the name of the
  machine as its value.
- The operator **has begun to join** a machine from the moment it deletes a denial for the join (MACH-059) or runs
  `kubeadm join` on the machine for the first time, whichever comes first. A machine **has joined** once the
  operator has begun to join it and its `Node` exists, or once its `Node` exists and carries the mark (MACH-058). A
  machine that has joined stays so for as long as its object exists.
- A machine is **ready** when it has joined and its `Node` has the condition `Ready` with the status `True`.
- The `Node` of a machine **stopped being ready** at the `lastTransitionTime` of its condition `Ready`, when the
  status of that condition is not `True`, and at the creation of the `Node` when it has no such condition.
- A machine is **being removed** from the moment its object has a deletion timestamp until the object is gone.
- The **joining group**, a **bootstrap token**, and the **administrator's kubeconfig** are as the
  [specification of node pools](../nodepool/spec.md#terms) defines them. The administrator's kubeconfig is the only
  credential with which the operator acts in the workload cluster.
- **Draining** is what MACH-072 to MACH-076 describe. A Pod is **accepted for eviction** when the workload cluster
  accepted its eviction or the Pod is already being deleted.
- A **denial** of a node name is a `NodeDenial` object whose `spec.nodeName` is that name and whose
  `spec.controlPlaneRef` names the control plane. A **denial of a removal** is a denial that has `spec.removal`; the
  operator creates such denials, and a user usually does not. A **denial of the user** is one without
  `spec.removal`. A denial **stands** when it exists, is not being deleted, and has the condition `Enforced` with
  the status `True`.
- The **objects of the denial** of a workload cluster are the ValidatingAdmissionPolicy
  `kubernetesimal-node-denial`, the ValidatingAdmissionPolicyBinding `kubernetesimal-node-denial`, and the ConfigMap
  `kubernetesimal-node-denials` of the namespace `kube-system`.

## Requirements

Unless a requirement says otherwise, "the machine" is the one of an `ExternalNode` object named `<name>`, all
objects of the management cluster are in the namespace of that object, and "the workload cluster" is the one of its
control plane.

### The API of a machine

- **MACH-001**: Creating an `ExternalNode` object is rejected when its name is longer than 63 characters, or is not
  made of lower-case letters, digits, and `-`, starting and ending with a letter or a digit. The error says why.
- **MACH-002**: Creating or updating an `ExternalNode` object is rejected when `spec.controlPlaneRef.name` is missing
  or empty. The error names the field.
- **MACH-003**: Updating an `ExternalNode` object is rejected when it changes `spec.controlPlaneRef`. The error names
  the field.
- **MACH-004**: Creating or updating an `ExternalNode` object is rejected when `spec.ssh.address` is missing, empty,
  longer than 253 characters, or neither an IPv4 address, an IPv6 address, nor a DNS name made of labels of
  lower-case letters, digits, and `-`. The error names the field.
- **MACH-005**: An `ExternalNode` object that is created without `spec.ssh.port` gets the port 22. Creating or
  updating an object is rejected when the port is less than 1 or greater than 65535. The error names the field.
- **MACH-006**: Creating or updating an `ExternalNode` object is rejected when `spec.ssh.user` is missing, empty,
  longer than 32 characters, or not made of lower-case letters, digits, `_`, and `-`, starting with a letter or
  `_`. The error names the field.
- **MACH-007**: Creating or updating an `ExternalNode` object is rejected when `spec.ssh.privateKeySecretRef.name`
  is missing or empty. The error names the field.
- **MACH-008**: Creating or updating an `ExternalNode` object is rejected when `spec.ssh.hostKey` is missing, or is
  not one Ed25519 public key as a line of a `known_hosts` file has it after the host names: `ssh-ed25519`, one
  space, and 68 characters of base64, with nothing before or after, such as
  `ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI<43 more characters>`. The error names the field.
- **MACH-009**: Updating an `ExternalNode` object may change every field of `spec.ssh` to a value that MACH-004 to
  MACH-008 accept. The operator uses the new values from its next connection to the machine. A change of
  `spec.ssh` alone makes the operator neither join the machine again, nor reset it, nor remove it, nor check a
  machine again that has passed the check.
- **MACH-010**: The default of MACH-005 and the rejections of MACH-001 to MACH-008 also apply while the operator is
  not running.

### Reaching the machine

- **MACH-020**: The operator logs in to a machine as the login user with the SSH key, and as no other user and with
  no other credential. It reads the Secret each time it connects. It never changes the Secret, adds no owner
  reference to it, and does not delete it, also when the `ExternalNode` object is deleted. The Secret is the
  user's, and several `ExternalNode` objects may name the same one.
- **MACH-021**: The operator runs a command on a machine only when the SSH server that it reached has proven that it
  holds the host key. To a server that presents another key it does not authenticate and sends no command.
- **MACH-022**: On a machine the operator runs only these, each through `sudo` without a password: the check of
  MACH-030, which changes nothing on the machine; `kubeadm join` (MACH-051); and `kubeadm reset --force` (MACH-055,
  MACH-079). It installs and updates nothing, creates no user, uses no cloud-init, does not change the host name,
  and changes no file other than those that the two commands of kubeadm change.
- **MACH-023**: The operator connects to a machine only to check it, to join it, and to reset it. From the moment a
  machine has joined until it is being removed, the operator does not connect to it.
- **MACH-024**: While the Secret that `spec.ssh.privateKeySecretRef` names does not exist, has no key
  `ssh-privatekey`, or holds something there that is not a private key without a passphrase, the operator does not
  connect to the machine, and the condition `Ready` has the reason `SSHKeyNotFound` when the operator needs a
  connection (MACH-110). Within one minute after the Secret holds a key, the operator continues, without any
  change to the `ExternalNode` object.
- **MACH-025**: When the operator cannot connect to a machine, because it does not answer, refuses the login, or
  presents another host key, it checks and joins nothing on it and tries again at least every five minutes, for as
  long as the object exists and is not being removed. The condition `Ready` has the reason `HostKeyMismatch` when
  the server presented another key, and `Unreachable` otherwise, and the message says what the connection
  reported. During a removal MACH-080 bounds the attempts.
- **MACH-026**: A machine that does not answer, and an `ExternalNode` object whose control plane is not available,
  do not hold up other `ExternalNode` objects, `NodeDenial` objects, node pools, `Etcd` objects, or `ControlPlane`
  objects. An object that is created while another one is in that state is checked and joined as it would be
  otherwise.

### The check before the join

- **MACH-030**: Before a machine joins, the operator checks on it that the login user runs a command as `root` with
  `sudo` without being asked for a password, that `/etc/kubernetes/kubelet.conf` does not exist (MACH-032), that
  `/sys/fs/cgroup` is a cgroup v2 file system, that containerd answers on `/run/containerd/containerd.sock`, and
  that `kubelet --version` and `kubeadm version` each report a version that the control plane accepts, as NP-020
  says of a node of a node pool: a version of the form `vMAJOR.MINOR.PATCH` with the major version of the version
  that the control plane is at, and with its minor version or the one before it. The patch version is not compared.
  When the network plugin of the control plane is `Cilium`, the check also looks for the `portmap` binary
  (MACH-031). A machine **fails the check** when one of these is not as required, except that a machine whose
  versions are ahead of the control plane waits (MACH-035). A machine that fails the check does not join. A machine
  **passes the check** when everything is as required.
- **MACH-031**: When the network plugin of the control plane is `Cilium`, a machine on which `/opt/cni/bin/portmap`
  is not a regular file, or a symbolic link that leads to one, whose mode lets `root` execute it, fails the check,
  also when its versions are ahead of the control plane or the control plane has no `status.version`: it does not
  wait. The message names the check `portmap`, the path, and that the network plugin `Cilium` needs it. When the
  network plugin is `None`, the check does not look at `/opt/cni/bin`, and a machine without the binary passes when
  everything else is as required.
- **MACH-032**: A machine on which `/etc/kubernetes/kubelet.conf` exists fails the check: it is, or was, a node of a
  cluster, and the operator does not reset a machine that it has not begun to join. The message names the check
  `kubelet-config` and the path, and says that the machine holds the configuration of a kubelet and has to be reset
  by the user with `kubeadm reset` before it can join.
- **MACH-033**: The condition `Checked` of the object is `False` with the reason `CheckFailed` while the machine has
  failed its last check, and its message names each check that failed, by one of the names `sudo`, `kubelet-config`,
  `cgroup`, `containerd`, `portmap`, `kubelet-version`, and `kubeadm-version`. For the kubelet and for kubeadm it
  says the version that was reported and the minor versions that the control plane accepted when the machine was
  checked.
- **MACH-034**: A failed check is not final. The operator checks a machine that has failed again at least every
  five minutes, and within one minute after `spec.ssh` of its object changes. Once the machine passes, the
  operator goes on to join it, without any other change to the object.
- **MACH-035**: A machine **waits for the control plane** when it fails none of the checks `sudo`, `kubelet-config`,
  `cgroup`, `containerd`, and `portmap`, its kubelet and its kubeadm each report a version of the form and the major
  version that MACH-030 requires and of a minor version that is not more than one below that of the control plane,
  and at least one of the two reports a higher minor version than the version that the control plane is at. A
  machine also waits when it is checked while the `ControlPlane` object has no `status.version`. A machine that
  waits does not join and has not failed. The condition `Checked` is `False` with the reason
  `WaitingForControlPlaneVersion`, and its message names the versions that the kubelet and kubeadm report and the
  version that the control plane is at, or says that it has reported none. There is no time limit. Within two
  minutes after the control plane has come to be at a version that accepts the machine, the operator has checked
  the machine again and begun to join it.
- **MACH-036**: A machine that has passed the check is not checked again for as long as its object exists: not when
  the version of its control plane changes, not when the operator is upgraded to a version whose check looks at
  more, and not when `spec.ssh` changes. The condition `Checked` is then `True` with the reason `Passed` and stays
  so.
- **MACH-037**: The check compares with the version that the control plane is at when the machine is checked, not
  with `spec.version` of the `ControlPlane` object.

### Waiting for the control plane

- **MACH-040**: While the control plane of a machine is not available, the operator connects to no machine that has
  not joined, so it checks and joins none, and writes nothing into the workload cluster for the object. A machine
  that has joined keeps running. Within one minute after the control plane becomes available, the operator
  continues, without any change to the object. What happens to a machine that is being removed meanwhile is in
  MACH-082 and MACH-083.
- **MACH-041**: When the operator restarts, and while it is not running, the machines keep running as nodes. No
  machine is checked again after it has passed, joined again, reset, or removed because of the restart.

### Joining

- **MACH-050**: A machine joins the workload cluster under the name of its object: its `Node` object has that name.
  The operator does not change the host name of the machine, which need not be that name.
- **MACH-051**: The operator joins a machine only after the machine has passed the check, while the control plane is
  available, and while neither MACH-056 nor MACH-059 holds it back. It joins it by running `kubeadm join` on the
  machine, over SSH as the login user and through `sudo`, with the host and the port of the endpoint of the control
  plane (CP-051), the name of the machine as the node name, and a bootstrap token that it has created in the
  workload cluster for that machine alone.
- **MACH-052**: The bootstrap token of MACH-051 has `usage-bootstrap-authentication` and `usage-bootstrap-signing`
  set to `true`, `auth-extra-groups` set to the joining group and to no other group, a `description` that names the
  kind `ExternalNode` and the namespace and the name of the object, and an `expiration` that is at most 15 minutes
  after the token was created. No bootstrap token that the operator creates for a machine has another usage, another
  group, or a later expiration.
- **MACH-053**: Within one minute after a machine has joined, the operator deletes the bootstrap token that it
  created for the machine. A bootstrap token of a machine that has not joined is deleted at the latest when it
  expires (CP-123), and the operator creates a new one for the next attempt.
- **MACH-054**: A machine joins only an API server whose certificate the cluster authority of its control plane
  signed, as NP-084 says of a node of a node pool. A machine whose `cluster-info` names another authority does not
  join, and the operator treats that as a failed join (MACH-055).
- **MACH-055**: When `kubeadm join` fails, the operator tries again, after at least 30 seconds and at most five
  minutes, for as long as the object exists and is not being removed. Before each attempt after the first, it runs
  `kubeadm reset --force` on the machine. A failed join does not make the machine fail the check. The condition
  `Joined` is `False` with the reason `JoinFailed`, and its message is the last line of what `kubeadm join` printed
  on its standard error, without the secret of the bootstrap token.
- **MACH-056**: While the operator has not begun to join a machine and a `Node` object with the name of the machine
  exists in the workload cluster without the mark, such as the `Node` of a node of a node pool or of a node that
  someone joined by hand, the operator does not join the machine and creates no bootstrap token for it. It leaves
  that `Node` as it is: it does not mark, drain, or delete it, and does not count it as the `Node` of the machine.
  The condition `Joined` is `False` with the reason `NodeNameTaken`, and its message names the `Node`. Within one
  minute after that `Node` is gone, the operator continues.
- **MACH-057**: Within one minute after a machine has joined, its `Node` carries the mark. When the mark is removed
  or changed, or the `Node` of a machine that has joined is created again without it, the operator writes it again
  within one minute. It leaves every other label, every annotation, and every taint of the `Node` as it is.
- **MACH-058**: The status of an `ExternalNode` object holds nothing that the operator cannot find again. When the
  status is emptied, or the object is created again with the same name and specification while its `Node` exists
  and carries the mark, such as after a move or a restore of the management cluster, the machine has joined: within
  one minute the conditions `Joined` and `Ready` and `status.kubeletVersion` are what they would be otherwise, and
  the operator has not connected to the machine, checked it, joined it, or reset it.
- **MACH-059**: A denial of the name of a machine is handled just before the join, after the machine has passed the
  check and its bootstrap token exists, and not earlier:
  - A **denial of a removal** ends then. The operator deletes the `NodeDenial` object, and runs `kubeadm join` only
    after that object is gone (MACH-097). From then on a certificate of that name that has not expired writes
    again; see [Known limitations](#known-limitations). An `ExternalNode` object that fails its check, waits for
    the control plane, cannot connect, or is deleted before that moment leaves the denial as it is.
  - A **denial of the user** is never deleted by the operator. While one exists, the operator does not join the
    machine, the condition `Joined` is `False` with the reason `NodeDenied`, and its message names the `NodeDenial`
    object and says that deleting it lets the machine join. Within one minute after the user has deleted it, the
    operator continues.

### After the join

- **MACH-060**: The condition `Ready` of the object is `True`, with the reason `NodeReady`, exactly while the machine
  is ready and is not being removed.
- **MACH-061**: `status.kubeletVersion` is the `status.nodeInfo.kubeletVersion` of the `Node` of the machine, such
  as `v1.37.4`. It is empty until the `Node` reports one, follows a change within one minute, and keeps its last
  value while the `Node` does not exist.
- **MACH-062**: Once `status.kubeletVersion` is set and the control plane has a `status.version`, the object has the
  condition `KubeletVersionSupported`. It is `True`, with the reason `Supported`, when the kubelet has the major
  version of the version that the control plane is at and a minor version that is not higher than that of the
  control plane and not more than three below it. Otherwise it is `False`, with the reason `NewerThanControlPlane`
  when the minor version is higher, and `TooOld` when it is more than three below or the major version differs or
  the version has another form. The message names both versions. The patch version is not compared. The condition
  follows a change of either version within one minute, and keeps its value while one of the two is not known.
- **MACH-063**: The operator does not act on the version of a machine. Whatever `KubeletVersionSupported` says, and
  whatever the version of the control plane changes to, it does not make the `Node` unschedulable, does not drain,
  reset, or remove the machine, and does not connect to it. The control plane does not wait for machines when its
  version changes.
- **MACH-064**: When the `Node` of a machine that has joined no longer exists while the object is not being removed,
  the condition `Ready` is `False` with the reason `NodeNotFound`, and its message says that the kubelet registers
  the machine again when it is restarted, and that deleting the object and creating it again joins the machine
  anew. The operator does not join the machine again and does not connect to it. Within one minute after a `Node`
  with the name of the machine exists again, the operator has marked it (MACH-057) and reports it.
- **MACH-065**: The operator does not reset, join again, or remove a machine because its `Node` is not ready, does
  not exist, or runs a version that is not supported.

### Removing a machine

MACH-070 to MACH-086 say what happens when an `ExternalNode` object is deleted.

- **MACH-070**: When the object of a machine that the operator has not begun to join is deleted, the object goes
  away without a connection to the machine and without a write into the workload cluster, other than the deletion
  of a bootstrap token that the operator created for it, which it deletes when the control plane is available and
  which expires otherwise. This completes while the control plane is not available or does not exist, while the
  Secret of the SSH key does not exist, and while the machine does not answer.
- **MACH-071**: When the object of a machine that the operator has begun to join is deleted, the operator removes
  the machine in this order: it drains the machine (MACH-072 to MACH-076), then makes sure that a denial of the
  name stands (MACH-077), then deletes the `Node` of the machine (MACH-078), then resets the machine (MACH-079,
  MACH-080). It begins a step only after the step before has ended. The object is gone only after the last step
  has ended.
- **MACH-072**: To drain a machine, the operator marks its `Node` unschedulable, and evicts every Pod on it through
  the Eviction API of the workload cluster, except Pods that a DaemonSet owns and static Pods, as NP-040 says. A Pod
  that a PodDisruptionBudget protects is evicted only when the PodDisruptionBudget allows it.
- **MACH-073**: While the `Node` of the machine has the condition `Ready` with the status `True`, the drain has no
  time limit. The operator tries an eviction that was refused again, and goes on to the denial only after every Pod
  that MACH-072 evicts is gone from the machine.
- **MACH-074**: While the `Node` of the machine does not have the condition `Ready` with the status `True`, the
  operator goes on to the denial once every Pod that MACH-072 evicts has been accepted for eviction, or five minutes
  after the `Node` stopped being ready, whichever comes first, and not later than one minute after that. It does
  not wait for Pods to terminate. When the `Node` becomes `Ready` again before the operator has gone on, MACH-073
  applies again.
- **MACH-075**: When no `Node` of the machine exists, there is nothing to drain, and the operator goes on to the
  denial at once.
- **MACH-076**: When a denial of the name of the machine already stands, whether of the user or of a removal, the
  kubelet of the machine cannot write, so the operator does not wait for a drain: it marks the `Node`
  unschedulable, tries the eviction of each Pod that MACH-072 evicts once, and goes on within one minute, also
  while an eviction is refused and while the `Node` is still `Ready`.
- **MACH-077**: The operator makes sure that a denial of the name stands. When no denial of the name exists, it
  creates one: a `NodeDenial` object named `<name>.<control plane>`, with `spec.nodeName` set to the name of the
  machine, `spec.controlPlaneRef` to that of the object, `spec.removal.reset` set to `NotReset`, and an owner
  reference with `controller: true` that names the `ControlPlane` object. When one exists, it uses it as it is and
  creates no second one. It deletes the `Node` only after the denial stands (MACH-093). While the denial does not
  stand, the `Node` stays.
- **MACH-078**: Once the denial stands, the operator deletes the `Node` of the machine from the workload cluster,
  and the bootstrap token that it created for the machine when it still exists.
- **MACH-079**: After the `Node` is deleted, the operator resets the machine: it runs `kubeadm reset --force` on it,
  over SSH as the login user and through `sudo`, and nothing else. It does not remove what `kubeadm reset` leaves,
  see [Known limitations](#known-limitations). When the command succeeds, the operator sets `spec.removal.reset` of
  the denial of a removal of that name to `Reset`, and the object goes away.
- **MACH-080**: The operator makes at most five attempts to reset a machine, at least 30 seconds and at most five
  minutes apart, and each attempt ends within three minutes. An attempt fails when the Secret holds no SSH key,
  when the operator cannot connect, when the server presents another host key, and when the command fails or does
  not end in time. After the fifth failed attempt the object goes away all the same. The denial keeps
  `spec.removal.reset` as `NotReset`, and the operator records an event of the type `Warning` with the reason
  `MachineNotReset` for the `ExternalNode` object and for the `NodeDenial` object, whose note names the machine, its
  address, and what the last attempt reported, and says that the machine still holds the certificate and the key of
  its kubelet. The object is gone within 30 minutes after the `Node` was deleted, whether or not the machine
  answers.
- **MACH-081**: Before the object goes away, the operator looks for the `Node` of the machine once more and deletes
  it when it exists again, such as one that the identity created through a replica of the API server that did not
  enforce the denial yet.
- **MACH-082**: While a machine that the operator has begun to join is being removed, and its `ControlPlane` object
  exists, is not being deleted, and is not available, the removal waits: the operator writes nothing into the
  workload cluster, does not reset the machine, and the object stays. There is no time limit. Within one minute
  after the control plane becomes available, the removal continues.
- **MACH-083**: While a machine that the operator has begun to join is being removed and its `ControlPlane` object
  does not exist or is being deleted, the operator does not drain the machine, creates no denial, deletes no
  `Node`, and makes no request to the workload cluster. It resets the machine as MACH-079 and MACH-080 say, and the
  object then goes away, also when the reset fails.
- **MACH-084**: When the operator restarts during a removal, it continues the removal at the step it was at. It
  creates no second denial, does not wait again for a drain that had ended, and the attempts to reset that were
  made before the restart count towards the five of MACH-080.
- **MACH-085**: Removing a machine changes neither the `ControlPlane` object, nor the `Etcd` object of that control
  plane, nor the Secret of the SSH key, nor another `ExternalNode` object, nor a node pool, and changes nothing in
  the workload cluster other than what MACH-120 and MACH-121 list.
- **MACH-086**: While a machine is being removed, the condition `Ready` says where the removal is, as MACH-111
  says.

### The denial

MACH-090 to MACH-103 say what a `NodeDenial` object is and does. "The control plane" is the `ControlPlane` object
that its `spec.controlPlaneRef` names, in the namespace of the `NodeDenial` object, and "the name" is its
`spec.nodeName`.

- **MACH-090**: Creating a `NodeDenial` object is rejected when `spec.controlPlaneRef.name` is missing or empty,
  when `spec.nodeName` is missing, longer than 63 characters, or not made of lower-case letters, digits, and `-`,
  starting and ending with a letter or a digit, when the name of the object is not `spec.nodeName`, a `.`, and
  `spec.controlPlaneRef.name`, and when `spec.removal` is set without `reset` being `NotReset` or `Reset`. Updating
  one is rejected when it changes `spec.controlPlaneRef` or `spec.nodeName`, and when it adds or removes
  `spec.removal`. The errors name the field. All of this also applies while the operator is not running.
- **MACH-091**: Within one minute after a `NodeDenial` object is created while its control plane is available, the
  workload cluster has the objects of the denial, and the ConfigMap `kubernetesimal-node-denials` has a key with the
  name. The ConfigMap has a key for the name of every `NodeDenial` object of that control plane that is not being
  deleted, and the operator writes no other key. Whenever the operator writes the ConfigMap, it removes every key
  that the entry of its field manager (MACH-121) in `metadata.managedFields` lists and that is the name of no such
  `NodeDenial` object, such as a key that it wrote for an earlier `ControlPlane` object on the same etcd cluster.
  The policy and the binding are those of [API changes](#the-objects-of-the-denial-in-the-workload-cluster).
- **MACH-092**: While the objects of the denial are as the operator writes them, the workload cluster denies every
  request that changes something and that the identity of a denied name makes: every create, update, patch, and
  delete, of every resource and subresource, its `Node`, its Lease, Events, CertificateSigningRequests, and the
  tokens of ServiceAccounts among them. The answer carries the message `the node <node> is denied: its identity may
  not write to this cluster`. SubjectAccessReviews and TokenReviews, which store nothing, are not denied (#911). A
  request of the identity of a name that has no key in the ConfigMap, and a request
  of a user that is not `system:node:` followed by a name, is not denied by the policy: a node that is not denied
  joins, becomes `Ready`, and stays so.
- **MACH-093**: The condition `Enforced` of a `NodeDenial` object is `True`, with the reason `Enforced`, once the
  operator has written the name into the objects of the denial and has then seen the workload cluster deny a
  request of the identity with the message of MACH-092. The operator asks with a request that changes nothing, as
  MACH-121 says. It looks when the `NodeDenial` object is created, and again whenever it has written one of the
  objects of the denial again (MACH-094). Until then, and when such a request is not denied, the condition is
  `False`, with the reason `ControlPlaneNotFound` when the `ControlPlane` object does not exist or is being
  deleted, `ControlPlaneNotAvailable` when it is not available, and `NotEnforced` otherwise, with a message that
  says what the operator saw. While the control plane is available, the condition becomes `True` within one minute
  after the object is created.
- **MACH-094**: While the control plane is available and a `NodeDenial` object of it exists, the operator writes an
  object of the denial again within one minute after it is deleted or a field that the operator writes is changed,
  as CP-190 says of the add-on objects. It leaves the other fields as they are, such as labels and annotations that
  others add and keys of the ConfigMap that others add. An object of the denial that exists before the operator
  writes it is treated the same way. When the operator has to write an object of the denial again, it records an
  event of the type `Warning` with the reason `NodeDenialRestored` for the `ControlPlane` object, whose note names
  the object that it wrote again.
- **MACH-095**: The policy denies nothing while its ConfigMap does not exist or has no key: the binding names the
  ConfigMap with `parameterNotFoundAction: Allow`, and the expression allows when the ConfigMap has no data. So
  when the ConfigMap is deleted, no kubelet of the cluster is stopped, and every denied identity can write until
  the operator has written the ConfigMap again (MACH-094).
- **MACH-096**: A user may create a `NodeDenial` object, for any node name of a control plane: the name of a
  machine, joined or not, of a node of a node pool, or of a node that exists nowhere. It is a denial of the user
  when it has no `spec.removal`, and it takes effect as MACH-091 to MACH-095 say, whatever the node is. The
  operator never deletes a denial of the user and never changes its `spec`: not when an `ExternalNode` object of
  that name is created, joins, or is deleted.
- **MACH-097**: When a `NodeDenial` object is deleted while its control plane is available, the operator removes
  the key of the name from the ConfigMap within one minute, and the `NodeDenial` object is gone only after the key
  is. The identity of the name can write again from then on. When the last `NodeDenial` object of a control plane
  is deleted this way, the operator deletes the three objects of the denial from the workload cluster within one
  minute, before that `NodeDenial` object is gone. The operator does not look into the workload cluster of a control
  plane that has no `NodeDenial` object: objects of the denial that are there for another reason stay, see
  [Known limitations](#known-limitations).
- **MACH-098**: While the control plane of a `NodeDenial` object exists, is not being deleted, and is not available,
  the operator writes nothing into the workload cluster for it, and a `NodeDenial` object that is being deleted
  stays until the control plane is available. What was written before stays in force: the objects of the denial are
  objects of the workload cluster, and do not need the operator.
- **MACH-099**: When the `ControlPlane` object of a `NodeDenial` object does not exist or is being deleted, a
  `NodeDenial` object that is being deleted goes away without a request to the workload cluster. A denial of a
  removal goes away with its `ControlPlane` object, which owns it. A denial of the user stays until the user deletes
  it. The objects of the denial stay in the etcd cluster with the keys that they had, as CP-092 says of every object
  of the workload cluster.
- **MACH-100**: When the operator restarts, and while it is not running, every denial stays in force in the workload
  cluster, and no key is removed from the ConfigMap because of the restart.
- **MACH-101**: Every `NodeDenial` object of a control plane is served by the same three objects of the denial: the
  workload cluster has one policy, one binding, and one ConfigMap, whatever the number of denials.
- **MACH-102**: A `NodeDenial` object whose control plane is not available, or whose workload cluster does not
  answer, does not hold up `NodeDenial` objects of other control planes, or objects of other kinds.
- **MACH-103**: The conditions of a `NodeDenial` object have the fields of MACH-113, and change within one minute
  after what they report changes. When the operator cannot write the status, it tries again until the write
  succeeds, and keeps running.

### Status of a machine

- **MACH-110**: While the object is not being removed, the condition `Ready` is `False` while one of the reasons of
  the table below applies, with the first reason of the table that applies. When none applies, it is `True` as
  MACH-060 says.

  | Reason | When |
  |---|---|
  | `ControlPlaneNotFound` | The `ControlPlane` object does not exist, or is being deleted. The message names it. |
  | `ControlPlaneNotAvailable` | The `ControlPlane` object exists, and its condition `Available` is not `True`. The message names it. |
  | `SSHKeyNotFound` | The machine has not joined, and MACH-024 applies. The message names the Secret and what is wrong with it. |
  | `HostKeyMismatch` | The machine has not joined, and the last connection reached a server that presented another host key (MACH-025). |
  | `Unreachable` | The machine has not joined, and the last connection failed otherwise (MACH-025). |
  | `CheckFailed` | The machine failed its last check (MACH-033). The message is that of the condition `Checked`. |
  | `WaitingForControlPlaneVersion` | The machine waits for the control plane (MACH-035). The message is that of the condition `Checked`. |
  | `NodeNameTaken` | MACH-056 applies. |
  | `NodeDenied` | A denial of the user of the name exists (MACH-059), or the machine has joined and a denial of its name exists. The message names the `NodeDenial` object. |
  | `JoinFailed` | The last attempt to join the machine failed (MACH-055). |
  | `Joining` | The machine has not joined, and none of the reasons above applies. |
  | `NodeNotFound` | The machine has joined and its `Node` does not exist (MACH-064). |
  | `NodeNotReady` | The machine has joined and its `Node` does not have the condition `Ready` with the status `True`. The message gives the reason and the message of that condition of the `Node`. |

- **MACH-111**: While the object is being removed, the condition `Ready` is `False` with the first reason of the
  table below that applies.

  | Reason | When |
  |---|---|
  | `ControlPlaneNotAvailable` | The removal waits as MACH-082 says. The message names the `ControlPlane` object and says that the removal continues when it is available, and that deleting the `ControlPlane` object ends the removal without a denial. |
  | `DrainBlocked` | The last eviction of a Pod on the machine was refused. The message names the Pods and what the workload cluster answered. When the `Node` is not ready, it also says when the operator goes on without them (MACH-074). |
  | `Draining` | The machine is being drained, and no eviction was refused. The message names up to ten Pods that are left. When the `Node` is not ready, it also says when the operator goes on without them. |
  | `WaitingForDenial` | A denial of the name exists and does not stand yet (MACH-077). The message names the `NodeDenial` object and the message of its condition `Enforced`. |
  | `Resetting` | The `Node` is deleted and the machine is being reset. The message gives the number of the attempt and what the last failed attempt reported. |

- **MACH-112**: The object has the conditions `Checked` and `Joined` from the first time the operator writes its
  status. `Checked` is `True` with the reason `Passed` (MACH-036), or `False` with the reason `CheckFailed`
  (MACH-033), `WaitingForControlPlaneVersion` (MACH-035), or `NotChecked` while the machine has been given no
  result yet. `Joined` is `True` with the reason `Joined` once the machine has joined, and stays so, or `False` with
  the reason `JoinFailed` (MACH-055), `NodeNameTaken` (MACH-056), `NodeDenied` (MACH-059), or `NotJoined` otherwise.
  A machine that has joined without a check by this object (MACH-058) has `Checked` as `False` with the reason
  `NotChecked` and a message that says that the machine had joined before.
- **MACH-113**: Every condition in `status.conditions` has a `type`, a `status` of `True` or `False`, a `reason`, a
  `message`, a `lastTransitionTime` that changes only when the `status` changes, and an `observedGeneration` that
  is the `metadata.generation` of the object that the operator acted on, as CP-064 says of the conditions of a
  control plane.
- **MACH-114**: The conditions and `status.kubeletVersion` change within one minute after what they report changes.
- **MACH-115**: When the operator cannot write the status of an `ExternalNode` object, it tries again until the
  write succeeds, and keeps running.

### What the operator writes, and objects that it does not own

- **MACH-120**: For an `ExternalNode` object, the operator writes into the workload cluster only these: it creates
  and deletes the Secrets of the bootstrap tokens of MACH-051 to MACH-053 in the namespace `kube-system`; it sets
  the mark on the `Node` of the machine (MACH-057); it sets `spec.unschedulable` of that `Node` (MACH-072); it
  creates evictions of Pods on that `Node` (MACH-072); and it deletes that `Node` (MACH-078, MACH-081). It changes
  no other object and no other field there, and nothing of a `Node` that is not the `Node` of the machine. It makes
  these writes under the field manager `kubernetesimal-externalnode-reconciler`, so MACH-120 is the list that
  CP-191 leaves to this specification for the kind.
- **MACH-121**: For `NodeDenial` objects, the operator writes into the workload cluster only the three objects of
  the denial, which it creates, changes, and deletes (MACH-091, MACH-094, MACH-097), under the field manager
  `kubernetesimal-nodedenial-reconciler`. To see whether a denial is enforced (MACH-093), it asks the workload
  cluster to create an Event in the namespace `default` as the user `system:node:<node>` in the group
  `system:nodes`, with `dryRun: All`, so that nothing is stored whatever the answer is. It makes no other request
  as another user.
- **MACH-122**: In the management cluster, the operator creates for an `ExternalNode` object nothing but the
  `NodeDenial` object of MACH-077 and events. It creates no Secret, no virtual machine, and no Service for it, and
  the object owns nothing.
- **MACH-123**: The operator uses objects that it does not own only as this specification says: it reads the Secret
  of the SSH key and never changes it (MACH-020); it leaves a `Node` with the name of a machine that is not the
  machine's (MACH-056); it uses a `NodeDenial` object of the name that exists already, and deletes only a denial of
  a removal, and only for a join (MACH-059, MACH-077); and it writes its fields over an object of the denial that
  exists in the workload cluster and leaves the other fields (MACH-094).

## API changes

Two new kinds, both in the API group `kubernetesimal.kkohtaka.org`, version `v1alpha1` alone, namespaced, with a
status subresource. They are born after the types of `v1beta1` (F3 of M6e), and start with `v1alpha1` alone, as D4
of #907 says. No existing kind changes.

### The `ExternalNode` kind

The plural is `externalnodes`. It is a kind that users create, one object per machine. It is not a child of
`Cluster`, and nothing owns it.

| Field | Type | Written by | Rules |
|---|---|---|---|
| `metadata.name` | string | The user | A DNS label of at most 63 characters (MACH-001). The name of the `Node`. |
| `spec.controlPlaneRef.name` | string | The user | Required, not empty (MACH-002). Names a `ControlPlane` object in the same namespace. Cannot be changed (MACH-003). The `LocalControlPlaneReference` that `NodePool` uses. |
| `spec.ssh.address` | string | The user | Required. An IP address or a DNS name, at most 253 characters (MACH-004). Can be changed. |
| `spec.ssh.port` | integer | The user | Default 22, from 1 to 65535 (MACH-005). Can be changed. |
| `spec.ssh.user` | string | The user | Required (MACH-006). Can be changed. |
| `spec.ssh.privateKeySecretRef.name` | string | The user | Required, not empty (MACH-007). Names a Secret in the same namespace with the key `ssh-privatekey`. Can be changed. |
| `spec.ssh.hostKey` | string | The user | Required. One Ed25519 public key (MACH-008). Can be changed. |
| `status.kubeletVersion` | string | The operator | MACH-061. |
| `status.conditions` | list of the standard condition type, a map keyed by `type` | The operator | `Ready`, `Checked`, `Joined`, and `KubeletVersionSupported` (MACH-060, MACH-062, MACH-110 to MACH-112). |
| `status.joinAttempts`, `status.resetAttempts`, `status.bootstrapTokenID` | integers and a string | The operator | What the operator remembers between two looks: how often it tried, and the token of the attempt. Not an interface. Losing them costs attempts, not correctness (MACH-058). |

- All validation and the default are in the schema, as markers and CEL rules. There is no admission webhook.
- The kind has no scale subresource and no `status.phase`.
- `kubectl get externalnodes` prints the columns `ControlPlane` (`spec.controlPlaneRef.name`), `Address`
  (`spec.ssh.address`), `Ready` (the status of the condition), `Reason` (the reason of the condition `Ready`),
  `Version` (`status.kubeletVersion`), and `Age`.
- The condition types and their reasons are part of the API.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: rack1-ssh
type: kubernetes.io/ssh-auth
stringData:
  ssh-privatekey: |
    -----BEGIN OPENSSH PRIVATE KEY-----
    ...
---
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: ExternalNode
metadata:
  name: rack1-07
spec:
  controlPlaneRef:
    name: cluster
  ssh:
    address: 192.0.2.17
    user: ops
    privateKeySecretRef:
      name: rack1-ssh
    hostKey: ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI<43 more characters>
```

### The `NodeDenial` kind

The plural is `nodedenials`. The operator creates one when it removes a machine, and a user may create, read, and
delete them.

| Field | Type | Written by | Rules |
|---|---|---|---|
| `metadata.name` | string | Whoever creates it | `<spec.nodeName>.<spec.controlPlaneRef.name>` (MACH-090). |
| `spec.controlPlaneRef.name` | string | Whoever creates it | Required, not empty. Cannot be changed. |
| `spec.nodeName` | string | Whoever creates it | Required. A DNS label of at most 63 characters. Cannot be changed. |
| `spec.removal` | object | The operator | Optional. Present on a denial of a removal. Cannot be added or removed later. |
| `spec.removal.reset` | string | The operator | `NotReset` or `Reset`: whether the operator has reset the machine (MACH-079, MACH-080). |
| `status.conditions` | list of the standard condition type, a map keyed by `type` | The operator | `Enforced` (MACH-093). |

- `spec.removal` is part of the specification, not of the status, because it cannot be found again once the
  `ExternalNode` object is gone, and a move carries the specification over (ADR 0026, decision 7).
- `kubectl get nodedenials` prints the columns `Node` (`spec.nodeName`), `ControlPlane`
  (`spec.controlPlaneRef.name`), `Enforced` (the status of the condition), `Reset` (`spec.removal.reset`), and
  `Age`.
- The object has a finalizer of the operator, so that deleting it lifts the denial before it is gone (MACH-097).

```yaml
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: NodeDenial
metadata:
  name: rack1-07.cluster
  ownerReferences:          # set by the operator on a denial of a removal
  - apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
    kind: ControlPlane
    name: cluster
    controller: true
    ...
spec:
  controlPlaneRef:
    name: cluster
  nodeName: rack1-07
  removal:
    reset: NotReset
```

A denial of the user is the same without `ownerReferences` and without `spec.removal`.

### The objects of the denial in the workload cluster

What the operator writes there while a control plane has a denial. The names start with `kubernetesimal`, so that
an administrator of the workload cluster sees whose they are.

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicy
metadata:
  name: kubernetesimal-node-denial
spec:
  failurePolicy: Fail
  paramKind:
    apiVersion: v1
    kind: ConfigMap
  matchConstraints:
    resourceRules:
    - apiGroups: ["*"]
      apiVersions: ["*"]
      operations: ["*"]
      resources: ["*/*"]
  matchConditions:
  - name: node-identity
    expression: "request.userInfo.username.startsWith('system:node:')"
  validations:
  - expression: "!has(params.data) || !(request.userInfo.username.substring(12) in params.data)"
    messageExpression: "'the node ' + request.userInfo.username.substring(12) + ' is denied: its identity may not write to this cluster'"
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata:
  name: kubernetesimal-node-denial
spec:
  policyName: kubernetesimal-node-denial
  validationActions: [Deny]
  paramRef:
    name: kubernetesimal-node-denials
    namespace: kube-system
    parameterNotFoundAction: Allow
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: kubernetesimal-node-denials
  namespace: kube-system
data:
  rack1-07: rack1-07.cluster   # one key per denied name; the value is the name of the NodeDenial object
```

## Permission changes

### In the management cluster

The operator gets these new permissions, in its ClusterRole:

| API group | Resources | Verbs | For |
|---|---|---|---|
| `kubernetesimal.kkohtaka.org` | `externalnodes` | `get`, `list`, `watch`, `patch`, `update` | Reading the objects and the finalizer. The operator does not create or delete `ExternalNode` objects. |
| `kubernetesimal.kkohtaka.org` | `externalnodes/status` | `get`, `patch`, `update` | The status. |
| `kubernetesimal.kkohtaka.org` | `externalnodes/finalizers` | `update` | The finalizer. |
| `kubernetesimal.kkohtaka.org` | `nodedenials` | `create`, `delete`, `get`, `list`, `patch`, `update`, `watch` | Creating the denial of a removal, setting `spec.removal.reset`, deleting it for a join, and the finalizer. |
| `kubernetesimal.kkohtaka.org` | `nodedenials/status` | `get`, `patch`, `update` | The status. |
| `kubernetesimal.kkohtaka.org` | `nodedenials/finalizers` | `update` | The finalizer. |

It uses permissions that it already has for Secrets (`get`, `list`, `watch`; it has the other verbs too and does not
use them for the Secret of an SSH key), `ControlPlane` objects, and events. It gets no permission on Pods, nodes,
evictions, ConfigMaps, or admission policies of the management cluster.

### Secrets

| Secret | Whose | What the operator does with it |
|---|---|---|
| The Secret that `spec.ssh.privateKeySecretRef` names, in the management cluster | The user's | Reads `ssh-privatekey` at each connection. Never writes, owns, or deletes it (MACH-020). |
| `<control plane>-kubeconfig` and `<control plane>-ca`, in the management cluster | The control plane's | Reads them, as for node pools: the only credential for the workload cluster, and the certificate that a join pins (MACH-054). |
| `bootstrap-token-<id>` of `kube-system`, in the workload cluster | The operator's | Creates one per attempt to join, valid for at most 15 minutes, and deletes it (MACH-052, MACH-053). |

The operator creates no Secret in the management cluster for a machine. The private key of a machine, and the
certificate and the key of its kubelet, never leave the machine and are never read by the operator.

### In the workload cluster

The operator acts with the administrator's kubeconfig, whose certificate is in the group `system:masters`, so no
RBAC rule of the workload cluster is needed for it, and none limits it. What it does there is what MACH-120 and
MACH-121 list:

- For a machine: it reads its `Node` and lists the Pods on it, creates and deletes the Secrets of bootstrap tokens
  in `kube-system`, patches the labels and `spec.unschedulable` of its `Node`, creates evictions, and deletes its
  `Node`.
- For denials: it creates, patches, and deletes one ValidatingAdmissionPolicy, one ValidatingAdmissionPolicyBinding,
  and one ConfigMap of `kube-system`. **The policy matches every request of every kubelet of the cluster, with
  `failurePolicy: Fail`.**
- **It impersonates a node identity**, `system:node:<node>` of a denied name, for one kind of request: the creation
  of an Event with `dryRun: All`, to see the denial (MACH-093). The administrator's credential may impersonate any
  user; this is the first use that the operator makes of it.

The bootstrap tokens grant the joining group what CP-150 to CP-153 give it, for at most 15 minutes each.

## Known limitations

These are true of the operator, are not requirements, and are not changed by this specification. Nobody should rely
on them staying this way.

**Security**

- **The SSH key logs in with root rights on the machine, and lies in a Secret of the management cluster.** Everyone
  who may read Secrets in the namespace may read it, and with it controls every machine that accepts that key. The
  owner was told (D3 of #907). In stage 2 that Secret lies in the cluster that the machines themselves form.
- **The certificate of a removed machine authenticates until it expires,** up to 365 days after its last renewal
  (CP-130). With it, the holder of its key reads what a node may read with no Pod bound to it: the lists of
  Services, CertificateSigningRequests, RuntimeClasses, and CSIDrivers, and the ConfigMap `kubelet-config`, and it
  can ask with a SubjectAccessReview what any user may do and with a TokenReview whether a token is valid (#911). It
  writes nothing (MACH-092). Only replacing the
  authority ends this (#724).
- **A name that is used again lets an old certificate write.** The denial of a removal ends just before a new
  machine of that name joins (MACH-059). From then on nothing tells a certificate of the old machine from one of
  the new. Do not use the name of a machine again that was stolen or could not be reset. Creating a denial of the
  user for such a name keeps the operator from lifting it (MACH-096).
- **The denial is by name, and the policy fails closed.** With `failurePolicy: Fail`, a policy that the API server
  cannot evaluate stops the writes of every kubelet of the cluster, those of node pools among them: running
  containers keep running, and nothing new starts until it is fixed. A ConfigMap that is deleted lifts every denial
  until the operator has written it again, within a minute (MACH-095). An administrator of the workload cluster
  can delete or change the three objects; the operator puts them back and cannot prevent it.
- **A denial is not immediate on every replica of the API server.** The operator sees the denial once, on the
  replica that answers it, before it deletes the `Node` (MACH-093). A replica that is a moment behind lets the
  identity write for that moment, and MACH-081 removes a `Node` that it created then. What the identity could get
  in that moment, such as the tokens of the Pods of DaemonSets on its node, it could get before the removal began.
- **A machine whose identity is in the wrong hands is not drained to the end by itself.** Whoever holds the identity
  can keep the `Node` `Ready`, and the drain then has no time limit (MACH-073). The user ends this by creating a
  denial of the user for the name, which stops the identity at once and lets the removal go on within a minute
  (MACH-076, MACH-096).
- A bootstrap token is on the command line of `kubeadm join` on the machine for as long as the join runs, and in the
  workload cluster until it is deleted or expires (MACH-053). Whoever holds it can register a node under any name
  that is not taken and not denied (CP-120).
- The operator does not know the fingerprints of the certificates of a machine, so it cannot deny one certificate
  of a name and allow another.

**Function**

- **A reset leaves things on the machine.** `kubeadm reset` removes the certificates and keys of the kubelet and the
  tokens of the Pods. It leaves the configuration of CNI under `/etc/cni/net.d`, the rules of iptables, the
  interfaces, BPF programs, and files of Cilium, Pod sandboxes that it could not stop, the container images, and
  the enabled unit of the kubelet (#911). They did not stop a join to the same cluster. A join to another cluster,
  or with another network plugin, was not tried.
- **A machine that could not be reset keeps everything,** the certificate and the key of its kubelet among them.
  `spec.removal.reset` of its denial says `NotReset` (MACH-080). The user resets it by hand.
- **A removal waits for a control plane that is not available** (MACH-082), without a time limit. Deleting the
  `ControlPlane` object ends the wait, and the machine then keeps an identity that nothing denies, in a cluster that
  no longer has an API server.
- **After a machine has joined, the operator does not connect to it** (MACH-023). A Secret that was deleted, a key
  that the machine no longer accepts, or a host key that changed shows only when the machine is removed, as a reset
  that fails.
- **The check covers only what it lists** (MACH-030). A machine that passes it and misses another item of the
  contract may still fail to join or to run Pods. The check of `portmap` looks only at the file.
- **Two `ExternalNode` objects that name the same machine** are not detected before the join. The second one fails
  the check once the first has joined (MACH-032). When both pass the check before either joins, each resets what
  the other did (MACH-055).
- **A machine does not join a control plane that has no endpoint that it reaches.** The operator does not check
  that the control plane has an external endpoint. The join fails, and `JoinFailed` carries what `kubeadm join`
  said.
- **A node of a node pool whose name is denied does not join.** The name of such a node ends in random characters,
  so this takes a denial that was made for exactly that name. Such a node does not become a node of the cluster,
  and the log of its kubelet carries the message of the policy. Which reason its pool reports was not tried.
- **A `ControlPlane` object that is deleted while its `Etcd` object is kept leaves the denials in the etcd
  cluster.** The denials of removals go away with the `ControlPlane` object, without a request to the workload
  cluster (MACH-083, MACH-099), and the policy, the binding, and the ConfigMap stay in the etcd cluster with the
  names that they had, as do the `Node` objects with their marks (CP-092). A new `ControlPlane` object that names
  the same `Etcd` object serves them again. The identities of the earlier control plane are harmless there: the new
  control plane has a new cluster authority, so their certificates no longer authenticate
  ([specification of control planes](../controlplane/spec.md#known-limitations)). What the user sees:
  - No `NodeDenial` object lists the names that are left in the ConfigMap, so a machine that is to join under such a
    name finds no denial to lift (MACH-059), and its kubelet is denied: the machine does not become a node, the
    condition `Ready` of its object stays `False`, with `JoinFailed` or `Joining`, and the log of its kubelet
    carries the message of the policy. Until then the cluster carries a policy that fails closed without a
    `NodeDenial` object.
  - **How to end it:** create a `NodeDenial` object of that control plane, for any name, and delete it again. The
    operator then writes the ConfigMap without the names that no `NodeDenial` object has (MACH-091), and deletes
    the three objects when that `NodeDenial` object is deleted (MACH-097). The first removal of a machine under the
    new control plane clears the names in the same way.
  - A machine that had joined the earlier control plane does not come back by itself either: its kubelet is
    rejected, and its `ExternalNode` object, old or created again, counts it as joined because its `Node` carries
    the mark (MACH-058), and reports `NodeNotReady`. Delete the object, reset the machine when the operator could
    not, and create the object again.
- **A `Node` that a restore of etcd brings back** for a machine that was removed after the backup stays, not ready
  and denied, until the user deletes it. The operator writes the ConfigMap of the denials again from the
  `NodeDenial` objects of the management cluster (MACH-094).
- **Labels and taints that the user set on a `Node` are gone when the machine is removed** and joins again, such as
  the label that ADR 0027 asks for with KubeVirt.
- **A cluster with one machine that hosts the operator cannot remove that machine.** In stage 2 the drain evicts
  the operator itself, and it continues from another machine (MACH-084) only when there is one.
- `NodeDenial` objects are not removed when their time has passed. A denial of a removal stays until the name is
  used again, the user deletes it, or its `ControlPlane` object is deleted.

## Differences from the current behavior

Everything. Neither kind exists, and the operator knows no node that it did not create: such a machine can be
joined by hand with `kubeadm join` today, and nothing checks it, reports it, drains it, or denies its identity.
Issues [#922](https://github.com/kkohtaka/kubernetesimal/issues/922) and
[#923](https://github.com/kkohtaka/kubernetesimal/issues/923) implement this specification in the order of the
[plan](plan.md#order-of-work), after the types of `v1beta1`.

## Open questions

None that block the approval. The owner decided the base in ADR 0026. The points that ADR 0026 left to this
specification, and the ones that came up while drafting it, are decided in the [plan](plan.md#decisions) with the
options that were not taken and their cost, for the owner to overrule: merging this specification accepts them.
