# 0010. What replaces etcdadm, and what the guest must contain

- Status: accepted
- Date: 2026-12-22

## Context

Every etcd member is set up by etcdadm today. The operator writes three scripts into the cloud-init data of a
member's virtual machine, and runs one of them over SSH:

- `start-cluster.sh` runs `etcdadm init` on the first member, `join-cluster.sh` runs `etcdadm join` on the others,
  and `leave-cluster.sh` runs `etcdadm reset`.
- Each script first downloads etcdadm 0.1.5 from GitHub, without a checksum. etcdadm then downloads etcd itself,
  writes its configuration and a systemd unit, and issues the serving and peer certificates of the member.
- To issue them, etcdadm needs the private key of the certificate authority in the guest. The operator puts it into
  the cloud-init data of every member, so it is also readable in the Secret that holds that data.

The [known limitations](../specs/etcd/spec.md#known-limitations) of the etcd specification list both: the key of the
authority in every virtual machine, and etcdadm, downloaded without a checksum and no longer maintained. M2 of the
[roadmap](../roadmap.md) asks to replace etcdadm and to keep the key of the authority in the management cluster.
[ADR 0009](0009-os-images-of-the-virtual-machines.md) adds two questions: what the replacement needs in the guest,
which becomes part of the contract on images, and whether etcd is still downloaded when a member boots. M8 needs a
member that starts with nothing to download.

The operator already talks to etcd from the management cluster: it lists the members, hands over leadership, and
removes a member through the etcd API before it deletes the member's virtual machine. etcdadm adds members, from
inside the guest.

The owner adopted the direction on 2026-12-22, as decision D5 of the breakdown of M4
([#495](https://github.com/kkohtaka/kubernetesimal/issues/495)). This record writes it down with the other options,
and with the experiment that [#498](https://github.com/kkohtaka/kubernetesimal/issues/498) asked for.

## Options

### 1. The operator does what etcdadm did, with plain etcd in the guest

The operator renders the configuration of etcd and a systemd unit, issues the certificates of the member itself,
and adds and removes members through the etcd API from the management cluster. The guest runs the official etcd
binary under systemd, and fetches it with a checksum that the operator pins, unless the image already has it.

- The key of the authority stays in the management cluster, and every file in the guest comes from the operator,
  which can test it in envtest.
- The guest needs only systemd and a few standard tools, which every cloud image has.
- The operator takes on what etcdadm hid: the configuration of etcd, the order of membership changes, and the
  retries that etcd asks for.
- Without an image that contains etcd, a member needs the internet when it is set up.

### 2. An etcd image, built by the pipeline of the node image

The workflow that builds the node image ([ADR 0009](0009-os-images-of-the-virtual-machines.md)) also builds an image
for etcd members, with etcd installed.

- Nothing is downloaded at boot, which M8 needs.
- The pipeline does not exist yet: it comes with the node image in M4, and M2 cannot wait for it.
- One image per etcd version and base. Users who bring an image of their own have to install etcd into it.
- The operator still has to configure etcd, issue the certificates, and change the membership, so this option
  does not replace option 1. It only removes the download.

### 3. etcd as a container in the guest

The guest runs the official etcd container image with a container runtime, for example as a Podman Quadlet or a
static Pod.

- The image is pulled by digest and can be verified by its signature.
- The contract gains a container runtime. The Ubuntu cloud image has none, so every image would need one installed
  or baked in.
- A registry still has to be reachable at boot, so this saves nothing over option 1 for M8.
- Configuration, certificates, and membership are the same work as in option 1, with a container between systemd
  and etcd.

### 4. The etcd phases of kubeadm

`kubeadm init phase etcd local` and `kubeadm join phase control-plane-join etcd` set up etcd as a static Pod.

- kubeadm is maintained, and is what upstream clusters use.
- The phases run etcd under the kubelet, so an etcd member would need the kubelet, a container runtime, and kubeadm:
  the node image. ADR 0009 keeps the etcd image and the node image apart, so that a patch release of Kubernetes
  does not replace etcd members.
- The phases expect a control plane on the same machine, and issue certificates with the key of the authority on
  disk, unless all certificates are prepared in advance.

### 5. Keep etcdadm, or fork it

- Nothing to build now.
- It stays unmaintained, keeps the key of the authority in the guest, and keeps its own download of etcd.

## Decision

Option 1, as adopted in D5. Option 2 is not rejected: it is the later step that M8 needs, and option 1 is built so
that an image with etcd simply skips the download.

### Where the etcd binary comes from

From the official release of etcd on GitHub (`etcd-vX.Y.Z-linux-amd64.tar.gz`), at the version of `spec.version`.
The operator pins the SHA-256 checksum of the archive of each etcd version it supports, and the guest checks it
before it installs `etcd` and `etcdctl`. A version without a pinned checksum is not installed. If the image already
contains etcd of the requested version, the guest downloads nothing.

The specification (L4, [#499](https://github.com/kkohtaka/kubernetesimal/issues/499)) fixes the details: the path of
the binary, how the guest tells that the image already has it, and whether a binary found in the image is checked
against a pinned checksum as well. The experiment checked the version that `etcd --version` reports.

### Who issues the certificates of a member

The operator, in the management cluster, with the `pki` package. The private key of the authority never leaves the
management cluster. The guest receives the certificate of the authority, and the certificates and keys of the member.

The experiment found a constraint that etcdadm met without anyone noticing: when a peer connects with a certificate
that has IP or DNS names, etcd checks that the address the connection comes from is one of them. The peer certificate
of a member therefore has to name the address its peer traffic comes from, not only the address it is reached at.
etcdadm ran in the guest and put the guest's own addresses into the certificate. With KubeVirt's bridge binding,
that address is the IP of the virtual machine's Pod, which is known only once the virtual machine runs. So the peer
certificate is issued after the virtual machine has an IP, and goes to the guest over SSH, not through the cloud-init
data. The specification (L4) and the work on member certificates (L5,
[#500](https://github.com/kkohtaka/kubernetesimal/issues/500)) settle the exact names.

### How members are added and removed

The operator adds a member through the etcd API, through the cluster Service, before the member's etcd starts. It
then renders the configuration of the new member with `initial-cluster-state: existing` and the list of members
that the API returned. The first member of a cluster starts with `initial-cluster-state: new` and no call to the API.
Removing a member stays as it is: the operator hands over leadership and removes the member through the API, and
then deletes the virtual machine. Nothing is run in the guest to leave the cluster.

etcd refuses to add or remove a member while a member that has just started is not yet ready for it: the call fails
with `etcdserver: unhealthy cluster` for about five seconds after a member starts (`--strict-reconfig-check`, on by
default). The operator returns a `RequeueError` and tries again. It changes the membership one member at a time.
Whether a new member joins as a learner and is promoted afterwards is for the specification (L4). The experiment did
not try it.

### What the guest must contain

These join the contract on images that ADR 0009 started, as requirements of the etcd specification:

- systemd, which runs etcd as a unit of `Type=notify`;
- `sudo` for the login user that the operator creates;
- a writable place for the binary, `/usr/local/bin` in the experiment, and for the data, `/var/lib/etcd`;
- unless the image contains etcd of the requested version: `curl`, `tar`, and `sha256sum`, and access to the
  release downloads of etcd on GitHub.

The guest needs no container runtime, no etcdadm, no OpenSSL, and nothing that issues certificates. SELinux in
enforcing mode, as on Fedora, needs no change: etcd runs in `unconfined_service_t`, and the experiment saw no denial
for etcd.

### Whether etcd is downloaded at boot

Yes, until the image contains etcd. This answers the question that ADR 0009 left open. A member then needs the
internet when it is set up, as it does with etcdadm today, but the download is checked. An image built with etcd
(option 2, M8 at the latest) removes the download without a change in the operator.

## Experiment

Run on 2026-12-22 for [#498](https://github.com/kkohtaka/kubernetesimal/issues/498), on the local dev machine,
in throwaway KubeVirt virtual machines that were deleted afterwards. The operator's part was played by a script on
the machine that hosts the virtual machines, standing in for the management cluster. No etcdadm, no image change.

**Setup.** Three virtual machines per distribution, from the stock containerDisks `quay.io/containerdisks/ubuntu:26.04`
(Ubuntu 26.04.1 LTS, kernel 7.0) and `quay.io/containerdisks/fedora:45` (Fedora 45 Cloud, kernel 7.2, SELinux
enforcing), each with one CPU and 2 GiB, and a login user created through cloud-init. etcd v3.6.18.

**Steps, the same on both distributions.**

1. The script issued an authority, a client certificate for itself, and a serving and a peer certificate for each
   member, with OpenSSL, outside the guests.
2. It rendered a configuration file (`etcd --config-file`) and a systemd unit for each member, and copied them over
   SSH with the certificates and a short installation script.
3. The installation script downloaded the etcd archive, checked its pinned SHA-256 checksum, installed `etcd` and
   `etcdctl` into `/usr/local/bin`, and enabled the unit.
4. The first member started as a new cluster. For the second and the third, the script called `member add` from
   outside the guests, then installed the member with `initial-cluster-state: existing`.
5. It wrote a key through one member and read it through another, removed the third member through the API, wiped
   it, added it again, and read the key through it once more. The second installation found etcd in place and
   downloaded nothing.

**Results.**

| | Ubuntu 26.04 | Fedora 45 |
|---|---|---|
| Three members started, all healthy, one leader | yes | yes |
| First member up, download included | 4 s | 3 s |
| Second member joined (`systemctl enable --now` returned) | 10 s | 11 s |
| `member add` of the third member refused with `unhealthy cluster` | for 6 s | for 6 s |
| Third member joined | 3 s | 3 s |
| `member remove` right after the join refused with `unhealthy cluster` | for 5 s | for 6 s |
| Member added again, with the binary already in place | 1 s, no download | 1 s, no download |
| Errors of etcd in the journal of the successful run | none | none |
| SELinux | not used | enforcing; etcd in `unconfined_service_t`, no denial for etcd |
| Tools that the guest used | systemd 259, sudo-rs, uutils `sha256sum`, curl, tar | systemd 262, sudo, coreutils, curl, tar |

The experiment supports D5. Nothing in it speaks against the decision. What it found, and what this record takes
from it, is above: peer certificates have to name the address that peer traffic comes from, and the operator has to
retry membership changes for a few seconds after a member starts.

**Where it differed from the operator.**

- The namespace that the virtual machines ran in lets only the host reach them, not one virtual machine another.
  Peer traffic was relayed through the host with SSH tunnels, so the peer URLs were `127.0.0.1` addresses and the
  peer certificates named the host's address. That is how the constraint on peer certificates showed up. On Fedora,
  SELinux kept the SSH server from opening the tunnels, so the SSH server's domain alone was made permissive. etcd
  stayed confined as usual.
- The virtual machines used KubeVirt's masquerade binding, not the bridge binding of the operator. Clients reached
  each member at its Pod IP.
- The membership was changed with `etcdctl`, not with the operator's Go client. Both use the same API.

**Seen on the way, outside this decision.**

- With 1 GiB, two Ubuntu 26.04 virtual machines stopped at boot with the kernel panic "System is deadlocked on
  memory", and another one booted. With 2 GiB, all six booted. The operator gives a member 1024 MB. The move to the
  Ubuntu image (L2, [#497](https://github.com/kkohtaka/kubernetesimal/issues/497)) should check this.
- The root file system of the Ubuntu containerDisk is 2.3 GB, of which 192 MB were free after etcd was installed;
  the Fedora one had 3.7 GB free. etcd's default quota is 2 GB. A member whose boot disk is a containerDisk, or a
  small copy of one, does not have room for its data. That belongs to persistent disks (L7,
  [#502](https://github.com/kkohtaka/kubernetesimal/issues/502)).

## Consequences

- The private key of the authority leaves the guests and the cloud-init data. The exit criterion of M2, "no virtual
  machine holds the CA private key", becomes reachable with L4 to L6.
- The download of etcd is checked against a pinned checksum. Adding a supported version of etcd means adding its
  checksum to the operator, which a test can check.
- The operator owns the configuration of etcd and the order of membership changes. Both can be tested in envtest
  and in the end-to-end tests, instead of being hidden in a downloaded tool.
- Peer certificates are issued after the virtual machine has an IP and are delivered over SSH. The rotation of
  certificates (L9, [#504](https://github.com/kkohtaka/kubernetesimal/issues/504)) uses the same path.
- The contract on images gains only systemd, `sudo`, and, for images without etcd, `curl`, `tar`, `sha256sum`, and
  access to GitHub. Ubuntu 26.04 and Fedora 45 meet it as they are.
- A member still needs the internet when it is set up, until an image for etcd members exists.
- The scripts in `controllers/etcdnode/templates` and the etcdadm version in the operator go away with L6
  ([#501](https://github.com/kkohtaka/kubernetesimal/issues/501)). This record changes neither the specification
  nor the code.
