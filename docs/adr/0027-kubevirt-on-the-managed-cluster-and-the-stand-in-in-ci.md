# 0027. KubeVirt on the managed cluster, and the stand-in for a physical machine in CI

- Status: accepted
- Date: 2027-01-02

## Context

In this record, the **management cluster** is the cluster the operator runs in, and the **managed cluster** is the
workload cluster whose control plane the operator runs there, as in
[ADR 0006](0006-control-plane-as-pods-in-the-management-cluster.md). A **machine** is a node that the operator did
not create, such as a physical machine, which joins from outside the management cluster
([ADR 0025](0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md)). The **stand-in** is the virtual
machine that plays such a machine in the end-to-end test of M7. A **guest** is a virtual machine of KubeVirt, and its
**level** counts the virtual machines it is nested in: on a runner, the stand-in is of the second level and a guest of
KubeVirt on the stand-in of the third.

### What M7 asks for

The second exit criterion of M7 in the [roadmap](../roadmap.md) is that a virtual machine of KubeVirt runs on the
managed cluster. It is there for stage 2 ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)): in M8 the
same cluster hosts KubeVirt for its own etcd members, which are guests with the bridge binding. The first exit
criterion asks that a machine joins from outside the management cluster, and that in CI a virtual machine stands in
for the physical machine. The breakdown of M7 ([#907](https://github.com/kkohtaka/kubernetesimal/issues/907)) asked
the owner who installs KubeVirt on the managed cluster (D8), and how the end-to-end test does all of this inside a
runner (D9).

### What exists today

- **The end-to-end tests** run on standard GitHub-hosted runners, on a kind cluster with KubeVirt v1.10.0, using KVM
  ([ADR 0003](0003-end-to-end-tests-on-hosted-runners.md)), in parallel shards of about five minutes of setup each
  ([ADR 0015](0015-parallel-jobs-for-the-slow-checks-of-pull-requests.md)). ADR 0003 decided that **emulation stays
  disabled**: "If a runner has no usable KVM, the tests fail with a message that says so, instead of silently running
  an order of magnitude slower or timing out somewhere else." It measured on those runners that with `useEmulation`
  set, KubeVirt does not hand `/dev/kvm` to a guest at all, and the guest runs with the domain type `qemu` on a host
  that has KVM.
- **The management cluster's KubeVirt** is the user's. The specifications name it as a precondition, and
  `hack/e2e/cluster.sh` pins the version that the tests use, v1.10.0.
- **The published node image** ([ADR 0009](0009-os-images-of-the-virtual-machines.md)) is built with a disk of 8 GiB
  (`DISK_SIZE` of `hack/nodeimage/build.sh`), and cloud-init grows the root file system to the size of the disk that
  it boots from. Its contract names no free disk.
  [ADR 0017](0017-cilium-as-the-network-plugin-that-the-operator-installs.md) measured 2.3 GB free on a node with
  Cilium, and listed KubeVirt on a cluster that kubernetesimal built as not tested; so did
  [ADR 0022](0022-host-ports-with-cilium-through-the-portmap-plugin.md).
- **The managed cluster has no node with the label `node-role.kubernetes.io/control-plane`.** Its control plane runs as
  Pods in the management cluster (ADR 0006), and every node joins as a worker.
- **The API server of the managed cluster starts with `--allow-privileged=true`**
  (`controllers/controlplane/apiserver.go`), which KubeVirt needs for `virt-handler` and its launcher Pods.

### What the experiment measured

The experiment [#910](https://github.com/kkohtaka/kubernetesimal/issues/910) ran on 2027-01-02 on the local dev
machine, on the setup of [#909](https://github.com/kkohtaka/kubernetesimal/issues/909): `main` at `f2a0a796`,
Kubernetes v1.37.0, Cilium v1.20.6 as the operator installs it, KubeVirt v1.10.0 from its stock manifests. The machine
was a QEMU guest of the published node image on the container network of kind. **Condition B stands in for a
GitHub-hosted runner:** a virtual machine of 16 GiB with four of its CPUs taken offline (4 vCPUs), holding the
management cluster and a machine of 2 vCPUs and 4 GiB. Every number is a single sample unless a count is given, and
the CPU of the local dev machine is a laptop CPU of 2019, so the times are orders of magnitude, not predictions for a
runner. The [result](https://github.com/kkohtaka/kubernetesimal/issues/910#issuecomment-8297616065) has every step.

| What | Result |
|---|---|
| The stock manifests of KubeVirt, as they are | `virt-operator` stays `Pending` for good: its Deployment requires a node with `node-role.kubernetes.io/control-plane` or `node-role.kubernetes.io/master` |
| One node labelled `node-role.kubernetes.io/control-plane`, then the stock manifests | `Available` 196 s after the manifests were applied |
| The required affinity removed from the Deployment of `virt-operator`, and `spec.infra.nodePlacement` set in the `KubeVirt` object | `Available` about 4 minutes after the setting; not tried in this order from a clean start. A setting of the `KubeVirt` object alone is not enough, because the operator that reads it is not scheduled |
| Admission webhooks and the aggregated API of `virt-api` through the tunnel | Both work |
| AppArmor of Ubuntu 26.04 | `virt-handler` started, and the kernel log had no denial that names `virt`, `qemu`, or `libvirt` |
| The network of a guest on the Cilium of the operator, bridge and masquerade | The guest reaches the cluster DNS and a Service, a Pod reaches the guest, and a host port on the node still works. One node only |
| The published disk of 8 GiB (a file system of 6.7 GiB) | KubeVirt never became `Available`: `DiskPressure=True`, 23 Pods evicted |
| Disk used on the machine | 2.4 GiB as booted, 3.8 GiB joined with Cilium, 6.2 GiB with KubeVirt (its images 2.4 GiB), 8.1 GiB with the images of a minimal and an Ubuntu guest |
| Memory of the machine | The Pods of KubeVirt request 2.7 GiB. On a machine of 4 GiB, 86 % was requested with one minimal guest, and the launcher of a guest of 1 GiB was refused |
| Memory of the whole virtual machine of 16 GiB | Peak 10.1 GiB in B, 12.0 GiB with a machine of 6 GiB and three guests |
| A minimal guest until it answered (its script resolved a Service and fetched a page from it) | **31 s with emulation** (twice); **204 to 228 s with KVM of the third level** (three times, two of them in A with 8 vCPUs); 28 s with KVM of the second level |
| An Ubuntu guest | **Did not boot with emulation** (2 of 2: no progress after 19 minutes, and emergency mode after 11); about 13 minutes with KVM of the third level; 99 s with KVM of the second level |
| From creating the `Cluster` to a minimal guest that answered, with emulation, in B | **About 470 s.** Not in this number: the kind cluster with its KubeVirt, the build of the operator, and the removal of the machine |

Not tried: the test on a GitHub-hosted runner (see below), an AMD CPU, more than one node with KubeVirt, disks from
PersistentVolumeClaims, what the label changes elsewhere, removing KubeVirt or a machine that runs a guest, and the
free disk of one run measured cleanly.

### What a GitHub-hosted runner measured

The throwaway workflow of #910 ran
[once](https://github.com/kkohtaka/kubernetesimal/issues/910#issuecomment-8298112382) on 2027-01-02 on a standard
`ubuntu-24.04` runner. It starts a guest of the second level on the runner, as the stand-in would be, and times a
minimal guest of the third level inside it until its login prompt, with KVM and with emulation. The whole job took
9.5 minutes.

| | Hosted runner | Condition B, the same script |
|---|---|---|
| CPUs and memory | 4 (Intel Xeon 6975P-C), 15701 MiB | 4, 16 GiB |
| Free disk | 89 GB, 88 GB after the job | 26 GiB at the start |
| KVM on the runner, and in a guest of the second level | present, present | present, present |
| The guest of the second level answers SSH | after 12 s | not noted |
| A minimal guest of the third level until its login prompt, KVM | 264 s | 307 s |
| The same, emulation | 236 s | 250 s |

Most of both times is the minimal image waiting for a network and a disk that the script does not give it, so they
are not the time of a guest in the test (31 s with emulation in B). What the run says: the runner has the disk, the
memory, and the KVM that the stand-in needs, it is not slower than the local dev machine in this script, and emulation
is again no slower than KVM of the third level. It is one run on one CPU model.

**Not measured on a runner:** every step of the test itself. That is creating the kind cluster with its KubeVirt and
building and installing the operator; starting the stand-in from the published node image; creating the `Cluster`
until it is `Available`; the join and the node becoming `Ready`; installing KubeVirt on the managed cluster; the guest
with its network; and the second half of the test, the drain, the removal, and the check of the old credentials. So is
the memory at the peak of a run, and the disk that one run takes.

### What the owner decided on 2027-01-02

In [#907](https://github.com/kkohtaka/kubernetesimal/issues/907), and in its
[comment](https://github.com/kkohtaka/kubernetesimal/issues/907#issuecomment-8297964014) after the result of #910:

- **D8:** the user installs KubeVirt on the managed cluster. Kubernetesimal documents what it needs and pins the
  version that it is tested with, as it does for the management cluster. "A virtual machine runs" means that it is
  `Running`, its guest answers, and the guest reaches the cluster DNS and a Service, with the bridge binding that etcd
  members use.
- **D9, as changed after #910:** the stand-in is a virtual machine outside the network of the management cluster (QEMU
  on the runner, attached to the container network of kind), booted from the published node image. **In the end-to-end
  test of M7 the guest of KubeVirt always runs with software emulation, with a minimal guest.** It does not use nested
  KVM when there is one. The first form of D9, "nested KVM if there is one, software emulation otherwise", is replaced:
  KVM of the third level was seven times slower than emulation for a minimal guest, and which of the two a runner
  offered would have decided the duration and the kind of failure of the test.
- **KVM is covered by the run by hand ([#928](https://github.com/kkohtaka/kubernetesimal/issues/928)),** where a guest
  is of the second level, with the smoke subset of the conformance tests.

After the measurement of the hosted runner, in a
[comment](https://github.com/kkohtaka/kubernetesimal/issues/907#issuecomment-8298804886) on #907:

- **The end-to-end test of M7 runs for every pull request,** next to the other shards. If it takes longer than 30
  minutes on a hosted runner, or turns out to be unstable, the owner is asked again whether it moves to once a week.
  The change of the workflow is the owner's to commit.

This record writes these down with the options that were not taken, and proposes what #910 left open.

## Options

### 1. Who installs KubeVirt on the managed cluster

- **(a) The user,** as for the management cluster. Kubernetesimal documents what KubeVirt needs on a cluster that it
  built and pins the version it is tested with.
- **(b) The operator, as an add-on,** as it installs Cilium (ADR 0017). Manifests to pin and to upgrade with every
  release, next to KubeVirt's own operator, which already upgrades KubeVirt; and the operator would have to place
  `virt-operator` on a cluster without control plane nodes itself.

### 2. How the stand-in is provided

- **(a) A virtual machine outside the network of the management cluster:** QEMU on the runner, attached to the
  container network of kind, booted from the published node image. It reaches the management cluster only through the
  external endpoint (ADR 0025), as a physical machine does.
- **(b) A virtual machine of the management cluster's KubeVirt.** Cheap, and on the Pod network of the management
  cluster, so the test would pass without what M7 adds: the external endpoint, and a machine that reaches nothing of
  the management cluster.
- **(c) A stock image with `hack/nodeimage/install.sh` in every run.** Minutes of downloads, for a path that the weekly
  build of the node image already runs.

### 3. A running guest in CI, and how it is virtualized

- **(a) No `Running` guest in CI.** The second exit criterion would rest on the run by hand alone.
- **(b) Nested KVM where the stand-in has it, emulation otherwise** (the first form of D9). The runner decides the
  mode, the duration, and the kind of failure; and where KVM was there, it was slower.
- **(c) Always emulation, with a minimal guest** (D9 as decided). One mode on every runner, 31 s for the guest in B.
  An Ubuntu guest, such as an etcd member, does not boot in it.
- **(d) Always KVM of the third level.** 204 to 228 s for a minimal guest and 13 minutes for an Ubuntu guest, and the
  test fails on a runner without nested virtualization.

### 4. How a user places the components of KubeVirt on a cluster without control plane nodes

- **(a) Label a node `node-role.kubernetes.io/control-plane` before applying the stock manifests.** Measured to work.
  One command, and the stock manifests stay as they are. The label has side effects, below.
- **(b) Change the Deployment of `virt-operator`** (remove its required affinity) **and set
  `spec.infra.nodePlacement` in the `KubeVirt` object.** No label on a worker. The user edits a manifest of a third
  party again at every upgrade of KubeVirt, and the order was not tried from a clean start.
- **(c) The operator labels a node itself,** for example with a field of the `ControlPlane`. A change of the API, and
  the operator writing a role that the node does not have, for a component that D8 leaves to the user.

**What the label changes, as far as this repository and Kubernetes go.** Read in the code and the documentation of
`main` on 2027-01-02:

- **Nothing of kubernetesimal selects nodes by it.** The add-ons that the operator writes into a workload cluster
  mention the key only as a toleration of the taint of the same name: CoreDNS (`controllers/controlplane/addons.go`) and
  the Cilium operator (`controllers/controlplane/cilium/manifests.yaml`). A label adds no taint, so the node keeps
  taking every Pod. The worker node controllers read only their own pool label from a `Node`.
- **Load balancers.** The label that Kubernetes defines for keeping a node out of external load balancers is another
  one, `node.kubernetes.io/exclude-from-external-load-balancers` (read in `k8s.io/api` v0.37.4), and the control plane
  that the operator runs has no cloud controller manager. An implementation of load balancers, a policy, or a
  dashboard that the user runs may still treat nodes with the label differently: that is the user's software, and
  kubernetesimal cannot list it.
- **`kubectl get nodes`** shows the node with the role `control-plane`, although it runs no control plane.
- **The label lives on the `Node` object.** When the operator removes a machine, it deletes the `Node` (D5 of #907),
  so a machine that joins again comes without it. The kubelet cannot set it itself: it accepts no label under
  `kubernetes.io` with `--node-labels` except a fixed list, and the role labels are not on it (Kubernetes behavior,
  not checked by #910).
- **Where the components of KubeVirt then run.** `virt-operator` requires the label. Whether `virt-api` and
  `virt-controller` require it too with the stock manifests was not read in #910 (the cluster had one node). If they
  do, removing the only labelled machine leaves them `Pending` until another node has the label; running guests keep
  running, but no guest is created or started.
- **Whether the smoke subset of the conformance tests minds a worker with the label** is not known; #928 runs it on
  such a cluster.

### 5. What a user is told about disk

- **(a) A minimum in the user documentation ([#929](https://github.com/kkohtaka/kubernetesimal/issues/929))** for a
  machine that runs KubeVirt, with the numbers of #910.
- **(b) The same, and a minimum of free disk in the contract of a node image, checked before a machine joins.** A
  revision of the specification of node pools and of machines, for a requirement that only nodes with KubeVirt have.
- **(c) A larger disk for the published node image.** The virtual machines of node pools would get it too, and M7
  guarantees KubeVirt on clusters of machines only (D7 of #907); a physical machine has its own disk anyway.

### 6. The size of the stand-in

- **(a) 2 vCPUs, 4 GiB of memory, and a disk of 20 GiB** (condition B). Enough for a minimal guest; a guest of 1 GiB
  does not fit. The runner peaked at 10.1 GiB of 16.
- **(b) 2 vCPUs, 6 GiB, and 20 GiB** (condition A). Room for an Ubuntu guest, which does not boot under emulation
  anyway, for about 2 GiB more on the runner.
- **(c) A disk of 12 GiB.** Close to the 8.1 GiB measured with two guest images, and to the point where the kubelet
  starts to collect images, which is below a full disk.

### 7. How emulation is forced

- **(a) `useEmulation: true` in the `KubeVirt` object of the managed cluster,** and the test checks that the guest
  runs with the domain type `qemu`. ADR 0003 measured that KubeVirt then hands no `/dev/kvm` to a guest even where the
  host has it; #910 read the domain type `qemu` in the launcher Pod.
- **(b) Remove the modules of KVM in the stand-in** (`modprobe -r kvm_intel kvm`), as #910 did. A step on the machine
  over SSH, which works only for the CPU vendor it names, and `useEmulation` is needed as well: without KVM and without
  it, a guest is not scheduled (`Insufficient devices.kubevirt.io/kvm`).
- **(c) Start the stand-in without the virtualization flag** (`-cpu host,-vmx,-svm`). Not tried, and `useEmulation` is
  needed as well, for the same reason.

### 8. Where the test runs

- **(a) For every pull request, as a shard of its own** (ADR 0015). A regression in the join or in KubeVirt on the
  managed cluster shows in the pull request that causes it. One more shard on every pull request, and a pull request
  waits for its slowest shard.
- **(b) Every week, in a scheduled workflow.** Pull requests do not wait for it, and a regression shows up to a week
  later, in no particular pull request.

### 9. How the exception to ADR 0003 is written down

- **(a) As an addition in this record,** as [ADR 0018](0018-additions-to-the-scheduled-conformance-run.md) added to
  ADR 0011. ADR 0003 is not edited, and its decision stands for everything else.
- **(b) A new record that supersedes ADR 0003.** Its decision stands everywhere but in one cluster of one test, so
  superseding it would say more than what changed.

## Decision

### Decided by the owner

1. **Option 1 (a): the user installs KubeVirt on the managed cluster (D8).** Kubernetesimal documents what KubeVirt
   needs on a cluster that it built, and pins the version it is tested with, v1.10.0 today, as `hack/e2e/cluster.sh`
   does for the management cluster. A virtual machine **runs** when it is `Running`, its guest answers, and the guest
   reaches the cluster DNS and a Service, with the bridge binding that etcd members use.
2. **Option 2 (a): the stand-in is a virtual machine outside the network of the management cluster,** QEMU on the
   runner attached to the container network of kind, booted from the published node image (D9).
3. **Option 3 (c): in the end-to-end test of M7, the guest of KubeVirt always runs with software emulation, and is a
   minimal guest** (D9, as changed after #910). It does not use nested KVM when there is one.
4. **KVM is covered by the run by hand (#928),** where the guest is of the second level.
5. **Option 8 (a): the test runs for every pull request,** as a shard next to the others. If it takes longer than 30
   minutes on a hosted runner, or turns out to be unstable, the owner is asked again whether it moves to once a week
   (option 8 (b)). The shard lives under `.github/`, so #925 proposes it as text and the owner commits it.
   - **What is known of its duration:** about 470 s from creating the `Cluster` to a guest that answered, in
     condition B on the local dev machine, plus the setup that every shard pays today (about five minutes, ADR 0015),
     building the operator, starting the stand-in (157 s for QEMU and the node image in condition A), and the second
     half of the test. None of it has run on a hosted runner.
   - **Stage 2:** the shard tests stage 1 only. What runs on every pull request in M8 is for its breakdown, with the
     stand-in of D9 not carrying over (see the consequences).

### Proposed, for the owner to accept by merging this record

6. **Option 4 (a): the user documentation tells the user to label a node `node-role.kubernetes.io/control-plane`
   before installing KubeVirt,** and names option 4 (b) as the way without the label, not tested from a clean start.
   It says what the label does and does not do, as listed under option 4: nothing of kubernetesimal selects by it, it
   is not the label that excludes a node from load balancers, software of the user may still select by it, and it is
   gone when a machine is removed and joins again. It tells the user to label at least two nodes where there are two,
   and to label another node before removing a labelled machine. The tooling of the test (#925) labels the stand-in.
   - **Reason:** it is the one way that #910 measured from a clean start, and it keeps the stock manifests, which the
     user upgrades with KubeVirt's own operator.
   - **Measured:** `Available` in 196 s with one labelled node; without it, `virt-operator` stays `Pending`.
   - **Cost:** a worker that `kubectl` shows as a control plane node, a step that is easy to forget after a machine
     joins again, and a dependency of KubeVirt on which nodes carry the label that #910 did not examine beyond one
     node.
   - **Stage 2:** if the form of the control plane in M8 puts it on nodes of the cluster that kubeadm labels and
     taints as control plane nodes, the stock manifests of KubeVirt go there by themselves. Until then, a worker with
     the label looks like such a node. **The record before M8 must not find the nodes of its control plane by this
     label,** or it says that the user removes it from workers.
7. **Option 5 (a): the user documentation names the disk that a machine with KubeVirt needs:** a root file system of
   at least 12 GiB for KubeVirt with small guests, more for every guest image, and the reason: the images of KubeVirt
   take 2.4 GiB on top of the 3.8 GiB of a joined node with Cilium, and the kubelet evicts Pods before the disk is
   full, which without a hint at the cause leaves KubeVirt in `Deploying`. The published node image and its contract
   keep the disk they have.
   - **Reason:** the failure on the published disk gives no hint at its cause, and the requirement belongs to nodes
     with KubeVirt, not to every node.
   - **Measured:** on 6.7 GiB, `DiskPressure` and 23 evicted Pods; 8.1 GiB used with two guest images.
   - **Cost:** nothing checks it. A machine with too little disk joins, and KubeVirt fails on it later. A check before
     the join (option 5 (b)) can be added by a later revision without breaking anything.
   - **Stage 2:** the etcd members of M8 are Ubuntu guests (ADR 0009), whose images add to the disk of every node
     that hosts them. The breakdown of M8 sizes this again with its own guests.
8. **Option 6 (a): the stand-in has 2 vCPUs, 4 GiB of memory, and a disk of 20 GiB,** a copy-on-write overlay on
   the published image that the tooling grows before the first boot; the image grows its file system by itself.
   - **Reason:** it is the smallest size that #910 measured to work with a minimal guest, and it leaves the runner
     the most room.
   - **Measured:** in B, the whole run peaked at 10.1 GiB of 16, and the guest answered in 31 s. The disk held
     8.1 GiB with two guest images.
   - **Cost:** no guest of 1 GiB or more fits, and 86 % of the memory is requested with one minimal guest, so a
     later test with a second guest needs a larger stand-in. How much of the runner's free disk one run takes was
     not measured cleanly; the hosted runner had 89 GB free, against the 26 GiB that B started with.
   - **Stage 2:** an end-to-end test of M8 with etcd members and a control plane on the cluster sizes its own
     stand-ins.
9. **Option 7 (a): emulation is forced by `useEmulation: true` in the `KubeVirt` object of the managed cluster
   alone, and the test checks that its guest runs with the domain type `qemu`.** The stand-in keeps the
   virtualization flag of the runner, and nothing is removed in it.
   - **Reason:** `useEmulation` is needed in every variant, and it alone decides the mode, whatever the runner and
     the stand-in offer. The check makes a change of the mode a failure instead of a slower run.
   - **Measured:** ADR 0003 (domain type `qemu` where the host has KVM, on a hosted runner), and #910 (domain type
     `qemu` in the launcher Pod).
   - **Cost:** the test reads the domain of the guest in its launcher Pod, which is a detail of KubeVirt that can
     change with its version. `useEmulation` with KVM of the third level present was not tried on its own; ADR 0003
     measured it one level lower.
   - **Stage 2:** `useEmulation` applies to every guest of a cluster, so it is a setting for this test only and never
     a recommendation to users: on a self-hosted cluster the etcd members would run emulated too.
10. **Option 9 (a): an addition to ADR 0003, recorded here.** ADR 0003 stays as it is, and "emulation stays disabled"
    keeps holding for the KubeVirt of the management cluster in every end-to-end test. The addition:
    - **The KubeVirt of the managed cluster in the end-to-end test of M7 always runs with `useEmulation: true`, and its
      guest is a minimal guest.** It holds for that cluster only.
    - **The stand-in itself needs KVM on the runner,** as the management cluster's guests do, and the test fails with a
      message that says so when the runner has none, as ADR 0003 asks.
    - **Reason:** ADR 0003 ruled out a silent fallback that makes a test slower or lets it time out elsewhere. Here
      nothing falls back: the mode is fixed and checked, and the same on every runner.
    - **Cost:** the test shows that a guest runs and reaches the network on the managed cluster, not that it runs with
      KVM there; the run by hand (#928) shows that. A guest that boots a full distribution is not part of CI.

## Consequences

### For the tooling (#925) and the tests (#926, #927)

- The tooling starts the stand-in from the published node image with 2 vCPUs, 4 GiB, and a disk of 20 GiB, requires
  KVM on the runner for it, labels its node `node-role.kubernetes.io/control-plane`, and installs KubeVirt v1.10.0 on
  the managed cluster with `useEmulation: true`.
- #927 runs a minimal guest with the bridge binding, checks that it is `Running`, that it answers, and that it reaches
  the cluster DNS and a Service, and checks the domain type `qemu`.
- The version of KubeVirt on the managed cluster is pinned next to that of the management cluster, and updated with
  it.
- The test runs as a shard of its own for every pull request. #925 proposes the shard as text, the owner commits it,
  and the first runs on hosted runners give the duration that decision 5 compares with 30 minutes.

### For the user documentation (#929)

- What KubeVirt needs on a cluster of kubernetesimal: the tested version, the label or the alternative without it,
  with what the label does and does not do, and the disk of a machine that runs it.
- That `useEmulation` is a setting of the test, and that a machine for real guests needs hardware virtualization.

### For the run by hand (#928)

- It is the evidence for KVM: a guest of the second level, with the smoke subset of the conformance tests on a cluster
  with a worker that carries the label.

### For M8

- **KubeVirt stays the user's in both stages (D8).** In stage 2 the etcd members of the cluster are its own guests,
  so KubeVirt is among what has to start after a power loss before the control plane. Who installs and upgrades it
  then is for the record before M8, which may revisit option 1 (b).
- **The stand-in of D9 does not carry over to a test of M8 as it is.** The etcd members of M8 are Ubuntu guests,
  which did not boot under emulation, and took about 13 minutes with KVM of the third level. An end-to-end test of M8
  that runs etcd members on the cluster's own KubeVirt inside a runner needs another answer: a guest of the second
  level, such as on the self-hosted runner of ADR 0011, a smaller guest for etcd, or something not yet measured. The
  breakdown of M8 decides it.
- The label of option 4 (a) and the control plane nodes of stage 2 are discussed under decision 6.

### What becomes harder

- A user has to take a step that the stock manifests of KubeVirt do not: label a worker as a control plane node, or
  change a manifest of KubeVirt at every upgrade.
- A machine that runs KubeVirt needs more disk than the published node image has, and nothing checks it before the
  join.
- CI does not show that a guest runs with KVM on a managed cluster, nor that a full distribution boots there; only
  the run by hand does, once.
