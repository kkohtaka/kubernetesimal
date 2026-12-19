# 0009. The OS images of the virtual machines: a contract, and reference images that this repository maintains

- Status: accepted
- Date: 2026-12-19

## Context

Nobody maintains the operating system image that the virtual machines of kubernetesimal boot from, and nothing
decided who should ([#471](https://github.com/kkohtaka/kubernetesimal/issues/471)).

- Kubernetesimal ships no image. An `Etcd` object names a PersistentVolumeClaim, and each member boots from a copy
  of it (ETCD-022 of the [etcd specification](../specs/etcd/spec.md)).
- The end-to-end tests and the sample import Fedora Cloud Base 37 from a fixed URL. Fedora 37 reached its end of
  life in December 2023.
- The specification fixes the default user of the image to `fedora` (its preconditions and ETCD-023), and the
  operator logs in over SSH as that user. In practice only Fedora images work.
- No dependency update tool watches the image.

This is not only about etcd. The control plane runs as Pods
([ADR 0006](0006-control-plane-as-pods-in-the-management-cluster.md)), but the node pools of M4 are virtual machines
that reuse the Deployment, Set, and Node structure of the etcd layer. Nodes run the kubelet, a container runtime,
and the workloads of users, so their image matters more than the one of etcd. M7 adds physical machines that
kubernetesimal does not create, and M8 asks that a cluster starts again after all of its machines lose power
([roadmap](../roadmap.md)). Without a decision, node pools would inherit "the user brings a PersistentVolumeClaim"
by default.

In this record, a **contract** is the list of requirements that an image, or a physical machine, has to meet for
the operator to use it. A **reference image** is an image that kubernetesimal names, tests in CI, and tells new
users to start with.

### Facts that shape the decision

The investigation on #471 read these on 2026-12-19, from [endoflife.date](https://endoflife.date), the tag lists of
[`quay.io/containerdisks`](https://github.com/kubevirt/containerdisks), and the documentation of the projects named.
This record did not check them again.

- Fedora 44 is supported until 2027-06-02 and Fedora 45 until 2027-12-08. Ubuntu 26.04 LTS is supported until
  2031-05, and Debian 13 until 2030-06 with its long-term support.
- `quay.io/containerdisks` is the collection of the KubeVirt project. It republishes the cloud images of
  distributions unmodified and tests that they boot on KubeVirt. It republished Ubuntu 26.04 three times in the
  month before the investigation, and `fedora:45` once since its release: Fedora does not refresh its cloud images
  between releases.
- Cluster API bakes Kubernetes into the image with [image-builder](https://image-builder.sigs.k8s.io). The images
  that its KubeVirt provider publishes stopped at Kubernetes v1.34.1, from September 2025, and are about 2 GB each.
  Users of Cluster API are expected to build their own.
- Gardener lists the versions of machine images, and a changed version rolls the worker pool. Kamaji and k0smotron
  ship no images.
- Among the immutable operating systems, Flatcar has a community-supported image for KubeVirt and takes Ignition
  and a subset of cloud-init, Fedora CoreOS takes Ignition only, Talos has no SSH and runs etcd and the kubelet
  itself, and Bottlerocket has no image for KubeVirt.
- Dependabot reads Dockerfiles and the `image` fields of Kubernetes manifests. It does not read the URL of a
  DataVolume, which is why nothing proposes an update of the image today.
- KubeVirt does not verify signatures of images. A containerDisk is pulled like any container image, so an
  admission policy of the management cluster can verify it. An image that the Containerized Data Importer imports
  is protected by its digest only.

## Options

The options and their trade-offs are laid out in full in the
[investigation on #471](https://github.com/kkohtaka/kubernetesimal/issues/471#issuecomment-7866616267). In short:

### Who provides the images

1. **The user brings the image, and kubernetesimal states requirements**, as today. No pipeline, but nobody owns
   the image, the requirements are only as true as the one image CI happens to use, and every user redoes the work
   of a node image.
2. **Kubernetesimal publishes the images, and only those are supported.** One tested combination. M7 needs a
   written contract anyway, and users with a hardened base of their own are locked out.
3. **A contract, and reference images.** The contract serves M7 and custom images, and the reference image is what
   CI tests. Two things to maintain, which drift apart unless something tests the contract.

### The base

1. **A cloud image of a distribution with long-term support**, Ubuntu 26.04 or Debian 13. cloud-init and SSH work
   as the operator expects, the support lasts about five years, and the image is republished every few weeks. The
   operating system is mutable, so "no updates in place" is a convention that nothing enforces.
2. **Fedora Cloud**, as today. The default user stays, but a release lives 13 months and its image is not
   refreshed.
3. **Flatcar or Fedora CoreOS.** Immutable and built for this job, but Ignition would be a second bootstrap format
   in the operator.
4. **Talos or Bottlerocket.** Talos owns etcd and the kubelet, which is the job of the operator here, and
   Bottlerocket has no image for KubeVirt.

### How a node image is made

1. **Install containerd and the kubelet at boot on the stock image.** No build, and the same script serves
   physical machines. Every boot downloads packages, so a node needs the internet to start, which M8 cannot accept.
2. **A workflow of this repository customizes the base image and publishes it.** Small and owned here, and boots
   need no downloads. It is one more pipeline to keep green, with one image per minor version of Kubernetes.
3. **image-builder, as Cluster API does.** The recipe of the community, but heavy and slow, and it installs from
   an ISO instead of a cloud image.

### The login user

1. **Keep `fedora`.** Only Fedora works.
2. **A field for the user name.** Explicit, but one more field that every user has to get right.
3. **The operator creates its own user through cloud-init.** Works on any distribution with cloud-init, without a
   change of the API. ETCD-023 and the preconditions change.

### How a changed image reaches running clusters

1. **Replace on a changed reference, which the user changes.** Already specified and tested for etcd (ETCD-060 to
   ETCD-066). The user has to act, and replacing a node means draining it.
2. **Update packages inside running guests.** Guests drift from the image, and nothing in CI tests the result.
3. **Follow a moving tag and roll when it moves.** Hands-off, but clusters roll at a time nobody chose, and an
   image that fails rolls everywhere.

### One image or two

1. **One image for etcd members and nodes.** One artifact, but every patch release of the kubelet would replace
   all etcd members.
2. **Unrelated images.** Two contracts, two pipelines, and two sets of vulnerabilities to follow.
3. **The same base and the same core of the contract, as separate artifacts.**

## Decision

The owner decided on
[2026-12-19](https://github.com/kkohtaka/kubernetesimal/issues/471#issuecomment-7866681702): a contract and
reference images (option 3), a cloud image of a distribution with long-term support as the base (option 1), a node
image that a workflow of this repository builds (option 2), a login user that the operator creates (option 3),
replacement on a changed reference (option 1), and separate artifacts on the same base (option 3).

### A contract and reference images

The requirements on an image are the contract. Kubernetesimal names and tests a reference image for etcd members,
and builds and publishes the reference image for nodes. A user may bring another image that meets the contract.

The specifications state the contract: the etcd specification for etcd members, and the specification of node
pools, which M4 writes, for nodes. This record fixes only its direction. The contract names no distribution, and
asks for about this much:

- the `amd64` architecture, booting under KubeVirt with virtio disks, and systemd;
- cloud-init with the NoCloud data source and the modules that the operator uses;
- an SSH server that supports Ed25519 host keys and accepts connections only after cloud-init has installed them,
  which the etcd specification already asks for;
- `sudo`, and what the replacement of etcdadm needs in the guest;
- for nodes: a kernel with cgroup v2, containerd, and a kubelet and kubeadm of the Kubernetes version of the
  cluster.

The contract is written so that it does not rule out a second reference image later, for example an immutable
operating system.

### The base

The base of the reference images is **Ubuntu 26.04 LTS**, taken from `quay.io/containerdisks` and **pinned by
digest**. The end-to-end tests and the sample use the reference image.

Until the specification no longer fixes the user `fedora`, the end-to-end tests and the sample stay on Fedora.
They move to Fedora 45 now, as maintenance under the existing specification, tracked on #471 apart from this
record.

### The node image

A workflow of this repository builds the node image: the base plus containerd, the kubelet, and kubeadm. It
publishes the image as a containerDisk to `ghcr.io`, next to the image of the operator, and signs it. It runs
**weekly**.

The design of M4 fixes the rest. The investigation proposed the following, and this record takes it as the
starting point, not as decided detail:

- the name `ghcr.io/kkohtaka/kubernetesimal/node-image:<Kubernetes version>-<build date>`, which users reference
  by digest;
- keyless signing with cosign through the OIDC token of GitHub, and a build provenance attestation;
- a rebuild also when the digest of the base changes, and publishing a rebuilt image only after it has passed the
  end-to-end tests;
- the installation written as one script, which also documents what a physical machine needs in M7;
- the pin of the base kept in a file that Dependabot reads, so that a new base arrives as a pull request that runs
  the end-to-end tests and that the owner merges, as
  [ADR 0008](0008-dependency-updates-after-the-planned-update.md) says for every other update.

### The login user

The operator stops relying on the default user of a distribution. It creates a dedicated user through cloud-init,
with the SSH key of the cluster and `sudo` without a password, and logs in as that user. The password of
`spec.loginPasswordSecretKeySelector` then belongs to that user. This changes the preconditions and ETCD-023 of the
etcd specification, so it starts with a revision of that specification, which also fixes the name of the user. This
record changes neither the specification nor the code.

### Images are immutable

An image does not change after it is published, and guests do not update their packages in place. A new image is
a new reference in the specification of the object:

- a containerDisk is referenced by digest;
- for a PersistentVolumeClaim, a new image is a new claim with a new name. Overwriting the contents of a claim in
  place is not supported, because nothing would notice it.

When the reference changes, the operator replaces the members or nodes, as ETCD-060 does for etcd today. The user
triggers this by changing the reference. Kubernetesimal publishes the new reference image and says so in the
release notes. It does not follow a moving tag by itself; automation of that kind can be built on top later.

### The etcd image and the node image

Both have the same base and the same core of the contract, and they are separate artifacts. Etcd members are then
replaced for updates of the operating system only, and nodes also for updates of Kubernetes. Until an image for
etcd is built, etcd members boot the stock base image.

### Which milestone delivers what

| When | What |
|---|---|
| Now, as maintenance | The end-to-end tests and the sample use Fedora 45, and Dependabot's configuration gets a `docker` entry. Decided on #471 and done apart from this record. |
| M2 | The revision of the etcd specification that replaces the user `fedora` with a user the operator creates, and its implementation. After it, the end-to-end tests and the sample use the Ubuntu base image, and a scheduled job runs the etcd end-to-end tests against a second distribution, which keeps the contract honest. The record on what replaces etcdadm says what the guest must contain. |
| M4 | The contract of the node image, in the specification of node pools. A boot source that can be a containerDisk next to a PersistentVolumeClaim. The workflow that builds, signs, and publishes the node image, after an experiment that measures pulling and booting it on a hosted runner. Replacing nodes when the image of a node pool changes, with drain. The end-to-end and conformance tests run on the published image. |
| M6 | Upgrades of Kubernetes as "the control plane, then the node image of the new version", with the mechanism of M4. A table of the image versions that a release of the operator was tested with. |
| M7 | The contract published as the requirements on physical machines, with the installation script. |
| M8 | Nothing is downloaded at boot: etcd is part of an image for etcd members, built by the same pipeline, and the images are available inside the cluster after a power loss. |

### Open

The investigation could not verify the following, and this record does not settle it. Each is answered by the work
it belongs to.

- **Whether the operator works on Ubuntu 26.04.** It has only run on Fedora, and etcdadm is no longer maintained.
  The end-to-end tests answer it when they move to the Ubuntu image in M2. If the answer depends on what replaces
  etcdadm, the two are done in that order.
- **Whether the operator works on Fedora 45.** The pull request of the maintenance change answers it. If its
  end-to-end tests fail, they are not weakened: Fedora 44 is used, and the failure is input for the replacement of
  etcdadm.
- **Whether Dependabot refreshes a digest under an unchanged tag**, such as `ubuntu:26.04@sha256:...`. If it does
  not, a scheduled workflow that compares digests and opens an issue does the same job.
- **How long the import of a containerDisk through the Containerized Data Importer takes on a hosted runner**,
  compared to the 32 to 76 seconds of the import from a URL today.
- **How long pulling and booting a node image takes on a hosted runner**, and how large the image is. The
  experiment of M4 measures it before the workflow is designed.
- **Which tool builds the node image**, `virt-customize` or Packer. Hosted runners have KVM
  ([ADR 0003](0003-end-to-end-tests-on-hosted-runners.md)), so both can run there.
- **Whether etcd is downloaded at boot after etcdadm is replaced.** That is part of the open decision on what
  replaces etcdadm. M8 needs it baked into an image at the latest.

## Consequences

- The image has an owner: this repository. A user starts with an image that CI tests, and is no longer left to
  find one that happens to work.
- The repository gains a pipeline that has to stay green every week, and publishes one node image per supported
  minor version of Kubernetes.
- Node pools do not inherit "the user brings a PersistentVolumeClaim" as their only boot source. Their
  specification allows a containerDisk, which is an API change that a human reviews when M4 proposes it.
- An update of the operating system reaches a cluster only when its user changes the reference. A cluster whose
  user never does keeps running an old image, and the operator does not prevent that.
- Replacing a node means draining it, so node pools need the drain that the exit criteria of M4 already ask for,
  on a change of the image as well as on scale-down.
- Ubuntu is a mutable operating system. Nothing stops a user from updating packages inside a guest; such a guest is
  outside what CI tests.
- A signature protects only where something verifies it. Kubernetesimal signs the node image; verifying it is a
  policy of the management cluster, which this record does not add.
- The etcd specification changes in M2: the preconditions and ETCD-023 lose the user `fedora`. What that means for
  a cluster that exists when the operator is upgraded is for the revision of the specification to say.
- The record on what replaces etcdadm has one more question to answer: what the guest must contain, and whether
  etcd can be baked into an image.
- The configuration of Dependabot, a guardrail, gets entries for images. Each is changed on the owner's request.
