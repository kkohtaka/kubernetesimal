# Roadmap

Kubernetesimal builds Kubernetes clusters on top of Kubernetes, using KubeVirt virtual machines. Today it manages
etcd clusters, control planes, and node pools. This roadmap takes it from there to a complete, conformant cluster
created from a single resource, and then to the final goal
([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)): a cluster that hosts KubeVirt and kubernetesimal
itself and manages its own etcd, control plane, and nodes.

Milestones are worked on in order, with one exception: the experiments, decision records, and specifications of M7 start
while M6 is open, in slots that M6 leaves free, and M6 keeps priority
([#907](https://github.com/kkohtaka/kubernetesimal/issues/907), D4). Each milestone ends when its exit criteria hold,
not when its list of work is done. Each milestone adds one new capability, and an end-to-end test shows it.
Work follows the specification workflow in [`docs/specs`](specs/README.md), and decisions that shape more than one
milestone are recorded in [`docs/adr`](adr/README.md).

| Milestone | Goal | Status |
|---|---|---|
| [M0](#m0-revive-the-foundation) | The project builds, CI is green, and the guardrails for AI-assisted development exist. | Done |
| [M1](#m1-pin-down-the-etcd-layer) | The existing behavior is fixed by specifications and tests. | Done |
| [M2](#m2-harden-the-etcd-layer) | The etcd layer is a foundation a control plane can trust. | Done |
| [M3](#m3-control-plane) | `kubectl` reaches an API server that the operator created. | Done |
| [M4](#m4-a-conformant-cluster) | Worker nodes join, and the cluster passes Kubernetes conformance. | Done |
| [M5](#m5-one-cluster-resource) | One resource creates a whole cluster, and it stays conformant in CI. | Done |
| [M6](#m6-day-2-operations) | The operator and the clusters are upgraded in place, clusters are backed up and restored, and the API is promoted to `v1beta1`. In five parts, M6a to M6e. | In progress: M6a done, and the exit criteria of M6b and M6c hold |
| [M7](#m7-manage-an-existing-cluster) | Physical machines join a cluster whose control plane kubernetesimal runs, and KubeVirt runs on that cluster (self-hosting, stage 1). | Broken down in [#907](https://github.com/kkohtaka/kubernetesimal/issues/907); its experiments and decision records have started |
| [M8](#m8-self-hosting) | A cluster hosts kubernetesimal and runs its own control plane, starts again after a full power loss, and can move back to a management cluster (self-hosting, stage 2). | Not started |

## M0. Revive the foundation

**Goal:** The project builds, CI is green, and the guardrails for AI-assisted development exist.

Done:

- Build fixed after the controller-runtime v0.16 bump, and `make test` working with current toolchains.
- Bazel removed. CI builds with Go, Make, and Docker.
- Guardrails: `CLAUDE.md`, hooks, linting, the specification workflow, and the traceability, coverage, API
  compatibility, and vulnerability checks. See [ADR 0001](adr/0001-specification-driven-development.md).
- The release process, built on [Changie](https://changie.dev): change files, the check that requires them, and the
  workflows that publish a version. See [ADR 0002](adr/0002-releases.md) and [Releasing](releasing.md).
- The dependencies updated: Kubernetes libraries, controller-runtime, KubeVirt, OpenTelemetry, Ginkgo v2, and Go
  itself ([#287](https://github.com/kkohtaka/kubernetesimal/issues/287)). Dependabot proposes every update again, with
  the families grouped, except for new minor versions of the Kubernetes libraries. See
  [ADR 0013](adr/0013-kubernetes-minor-versions-outside-dependabot.md).

- A README that explains what the project is and how to try it.
- The first release, [v0.1.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.1.0).

**Exit criteria:**

- `make vuln-check` finds nothing, and the CI job that runs it fails the build.
- Dependabot pull requests pass CI without manual work.
- A first version is released through the release process: a tag, a changelog entry, a container image with that
  tag, and install manifests that reference it.
- CI fails a pull request that changes the operator's behavior or API without a change file.

## M1. Pin down the etcd layer

**Goal:** The existing behavior is fixed by specifications and tests, so that it can be changed safely.

The controllers had no tests, and the code predated the specification workflow. This milestone wrote down what the
code did before anything changed it.

Done:

- The [specification of etcd clusters](specs/etcd/spec.md), written from the behavior of the code: creating a
  cluster, scaling, rolling updates, deletion, and the PKI. Where the behavior was a defect, it specifies the intended
  behavior, and the code was changed to meet it. Among those defects were the Service of an `Etcd` object, which
  pointed at addresses that Kubernetes does not route, and the webhook that validated `imagePersistentVolumeClaimRef`
  on update but not on create. The install manifests became deployable, and virtual machines keep KubeVirt's bridge
  binding, whose requirement on the network plugin the specification names as a precondition. The experiments that
  found these defects are recorded in [ADR 0003](adr/0003-end-to-end-tests-on-hosted-runners.md).
- envtest tests for every reconciler, in `test/envtest` and next to the controllers, each claiming the requirements it
  verifies.
- End-to-end tests for what envtest cannot show: virtual machines boot and etcd forms a cluster. They run on
  GitHub-hosted runners, on kind with KubeVirt, as ADR 0003 decides, for every pull request.
- The lint backlog cleared: `make lint` judges all code, not only what changed.

**Exit criteria:**

- The specification of the etcd layer is `implemented`.
- End-to-end tests run in CI for every pull request, and an etcd cluster of three members forms in them.
- `make lint` judges all code and reports nothing.
- The remaining work of M0 is done.

All hold:

- [`docs/specs/etcd/spec.md`](specs/etcd/spec.md) has the status `implemented` and an empty table of differences,
  and `make spec-check`, which the job "Run tests" of the workflow `main` runs, finds every requirement claimed by a
  test.
- The job "Run end-to-end tests" of the workflow `main` runs for every pull request. In it, the subtest
  `[ETCD-020][ETCD-027] the three members form a single cluster` of `TestEtcdThreeMembers` in
  `test/e2e/etcd_test.go` checks that the three members form one cluster.
- `make lint` runs golangci-lint on `./...`, without a limit to new code, and the job "Run linters" of the workflow
  `main` fails on any issue.
- M0 is done.

## M2. Harden the etcd layer

**Goal:** The etcd layer is a foundation a control plane can trust.

M3 started on the etcd layer as it was, before this work was done: the control plane depends only on the contract
of the `Etcd` kind, its condition `Ready`, its cluster Service, and its certificate authority. The rest of this
milestone, replacing etcdadm, the CA private key out of the virtual machines, rotation, and persistent disks, was
done before the end-to-end tests of node pools and the conformance runs of M4. These are decision D1 of the
[plan of the control plane](specs/controlplane/plan.md#decisions) and decision D4 of the breakdown of M4
([#495](https://github.com/kkohtaka/kubernetesimal/issues/495)).

Done:

- etcdadm replaced: the operator configures etcd, issues the certificates of members, and changes the membership
  itself, and a member gets etcd from its image or downloads it against a pinned checksum, as
  [ADR 0010](adr/0010-what-replaces-etcdadm.md) decides (ETCD-130 to ETCD-163). Members that etcdadm set up are kept
  when the operator is upgraded.
- The PKI redesigned so that the CA private key stays in the management cluster (ETCD-137). Only an etcdadm member of
  a cluster that was created before the upgrade still holds it, until a change of the cluster replaces the member
  (the note under ETCD-163).
- TLS certificates and SSH host keys verified: the operator accepts only members whose certificates its authority
  signed (ETCD-016 to ETCD-019), and only the host keys it generated for them (ETCD-090 to ETCD-094).
- The client certificates and the certificates of members rotate before they expire, without a restart of etcd
  (ETCD-190 to ETCD-198, and CP-024 for the API server). The certificate authority does not rotate yet; that is
  [#724](https://github.com/kkohtaka/kubernetesimal/issues/724), which is not part of M6.
- etcd data on persistent disks with `spec.dataDisk`: a member whose virtual machine is gone comes back with its data
  (ETCD-170 to ETCD-181).
- Status with the standard `metav1.Condition` type (ETCD-112).
- The operator creates its own login user through cloud-init instead of relying on the default user `fedora` of the
  image (ETCD-120 to ETCD-125). The end-to-end tests and the sample use the reference image, Ubuntu 26.04 LTS pinned
  by digest, as a containerDisk of `spec.bootImage` (ETCD-007 to ETCD-009), and the scheduled workflow
  `e2e-second-image` runs the etcd end-to-end tests against Fedora 45 every week. See
  [ADR 0009](adr/0009-os-images-of-the-virtual-machines.md).

**Exit criteria:**

- No virtual machine holds the CA private key.
- Recreating a virtual machine does not lose its member's data.
- The linters report no security findings.
- Certificates rotate without downtime in an end-to-end test.

All hold:

- The subtest `[ETCD-137] neither the private key of the authority nor that of the client certificate is in a
  virtual machine or in a cloud-init Secret` of `TestEtcdOneMember` and of `TestEtcdThreeMembers` in
  `test/e2e/etcd_test.go` searches every virtual machine and its cloud-init Secret for the key. An etcdadm member of a
  cluster created before the upgrade is the exception named above.
- The subtests `[ETCD-174]` of `TestEtcdOneMember` and of `TestEtcdThreeMembers` in `test/e2e/etcd_test.go` delete
  the virtual machine of a member, and read a key that was written before from the member once it is back.
- `.golangci.yml` enables gosec without excluding any of its rules, and `make lint` reports no issue. The four
  `//nolint:gosec` comments are in test code and each gives its reason. No code turns off the verification of TLS
  certificates or of SSH host keys.
- The subtest `[CP-024] [ETCD-193] [ETCD-194] [ETCD-195] [ETCD-196]` of `TestControlPlaneCertificateRotation` in
  `test/e2e/controlplane_rotation_test.go` runs the operator with a short validity, and checks that the certificates
  of the members and of the API server are replaced without a restart of etcd or of the API server and without a
  failed request.

## M3. Control plane

**Goal:** `kubectl` reaches an API server that the operator created.

M3 started on the etcd layer as M2 left it, see [M2](#m2-harden-the-etcd-layer).

Done:

- The `ControlPlane` kind and its controller, on top of `Etcd`: kube-apiserver, kube-controller-manager, and
  kube-scheduler run as Pods in the management cluster, and etcd stays in virtual machines, as
  [ADR 0006](adr/0006-control-plane-as-pods-in-the-management-cluster.md) decides. The
  [specification of control planes](specs/controlplane/spec.md) is `implemented`.
- PKI for the control plane: the cluster and front proxy authorities, serving certificates, the client certificates
  of the components, the API server's etcd client certificate, and service account keys.
- A kubeconfig for administrators, published as a Secret, whose client certificate is renewed before it expires.
- The README shows how to create a control plane and run `kubectl` against it, with a sample in `config/samples`.
- The experiment with Cluster API ([#451](https://github.com/kkohtaka/kubernetesimal/issues/451)): with a thin
  adapter, a worker machine of cluster-api-provider-kubevirt joined a `ControlPlane` behind a Cluster API `Cluster`
  through the kubeadm bootstrap provider. It ran in a throwaway virtual machine of the size of a hosted runner, and
  its measurements are on the issue. Joining a worker needs the controller manager to sign kubelet certificates with
  the cluster authority, whichever way the decision goes.
- The decision whether kubernetesimal conforms to Cluster API
  ([#452](https://github.com/kkohtaka/kubernetesimal/issues/452)), which
  [ADR 0007](adr/0007-cluster-api-conformance.md) put before the start of M4. The owner took it on 2026-12-22:
  kubernetesimal stays independent, and a Cluster API provider can be added later as a thin layer over
  `ControlPlane`. [ADR 0024](adr/0024-independent-of-cluster-api.md) is its record, written on 2026-12-31.

**Exit criteria:**

- An end-to-end test creates a control plane and `kubectl get namespaces` succeeds against it.
- The control plane survives the loss of one of its replicas.

Both hold: the end-to-end tests of CP-053, CP-070, and CP-071 run in CI for every pull request.

## M4. A conformant cluster

**Goal:** Worker nodes join, and the cluster passes Kubernetes conformance.

M4 started from the breakdown of [#495](https://github.com/kkohtaka/kubernetesimal/issues/495), whose decisions D1 to
D16 the owner adopted on 2026-12-22. By D1, kubernetesimal stays independent of Cluster API and builds its own node
pools ([ADR 0024](adr/0024-independent-of-cluster-api.md)).

Done:

- Node pools of virtual machines: the `NodePool` kind, and the internal kinds `WorkerNodeDeployment`,
  `WorkerNodeSet`, and `WorkerNode`, whose controllers are ported from those of the etcd layer (D14). The
  [specification of node pools](specs/nodepool/spec.md) is `implemented`: a pool boots its nodes from a node image,
  checks the image, joins the nodes, adds nodes and drains and removes them when its size changes, replaces them one
  at a time when its image changes, replaces a node whose virtual machine is lost, and drains and removes all of them
  when it is deleted.
- Nodes that join the cluster by themselves, that is, without the user: the operator creates a bootstrap token for
  each node and runs `kubeadm join` over SSH once the node passed the check of its image (D3).
- A control plane that serves nodes: kube-controller-manager signs the certificates of kubelets with the cluster
  authority (D2), every control plane has a Pod range, `spec.podCIDR` (D9), and the operator writes what
  `kubeadm join` reads into the workload cluster. The operator installs kube-proxy, CoreDNS, and the agents of a
  konnectivity tunnel with the control plane (D8, D10), so that the API server reaches kubelets, Pods, Services,
  webhooks, and aggregated API servers in the workload cluster, as ADR 0006 needs. The
  [specification of control planes](specs/controlplane/spec.md) is `implemented` with these requirements.
- The node image, as [ADR 0009](adr/0009-os-images-of-the-virtual-machines.md) decides: its contract in the
  specification of node pools, the installation script and the Packer template in `hack/nodeimage`, and the workflow
  `node-image`, which builds it weekly, signs it, and publishes it to `ghcr.io`
  ([ADR 0014](adr/0014-building-and-publishing-the-node-image.md)). The end-to-end tests, the conformance runs, and
  the sample boot their nodes from the published image, by digest.
- The network plugin: the user installs it (D8). The operator is tested with flannel `v0.29.0` and its backend
  `vxlan`, which the experiment of [#508](https://github.com/kkohtaka/kubernetesimal/issues/508) confirmed inside
  virtual machines on the Pod network of the management cluster. In M5 the operator installs Cilium instead
  ([ADR 0017](adr/0017-cilium-as-the-network-plugin-that-the-operator-installs.md)).
- Kubernetes conformance tests against a cluster the operator created, run with
  [hydrophone](https://github.com/kubernetes-sigs/hydrophone)
  ([ADR 0012](adr/0012-conformance-tests-run-with-hydrophone.md)) by `hack/conformance/run.sh`, after the
  experiment of [#509](https://github.com/kkohtaka/kubernetesimal/issues/509). `make conformance-local` runs them on
  a development machine. Every pull request runs a smoke subset of 39 `[Conformance]` tests in a job of its own (D13),
  and the full suite runs on a schedule on a just-in-time runner in a throwaway virtual machine on the local dev
  machine, with the workflow `conformance`
  ([ADR 0011](adr/0011-scheduled-conformance-run-on-a-self-hosted-runner.md),
  [ADR 0018](adr/0018-additions-to-the-scheduled-conformance-run.md)). That runner runs scheduled jobs only, never
  the code of a pull request, so the end-to-end tests of pull requests stay on GitHub-hosted runners as
  [ADR 0003](adr/0003-end-to-end-tests-on-hosted-runners.md) decides.
- The README shows how to create a cluster with nodes and run a Pod on it, with the samples in `config/samples`.

**Exit criteria:**

- A full conformance run passes once against a cluster the operator created.
- The scheduled full conformance run on the self-hosted runner is green.
- Pull requests run the smoke subset of the conformance tests in CI.
- Scaling a node pool up and down adds and drains nodes.

All hold:

- A full run passed on 2026-12-28 on the local dev machine, with `make conformance-local CONFORMANCE=full` on `main`
  at `720e2fd0`: 462 of 462 `[Conformance]` tests of Kubernetes v1.37.0, none failed, in 2 hours 18 minutes
  ([the result on #533](https://github.com/kkohtaka/kubernetesimal/issues/533#issuecomment-8164445153)). The two
  failures of the first full run were fixed before it (CP-036 and CP-160). It is one run.
- The first run of the workflow `conformance` on the self-hosted runner was green on 2026-12-29
  ([run 52415010557](https://github.com/kkohtaka/kubernetesimal/actions/runs/52415010557)): `main` at `f21ee6b6`,
  462 of 462 `[Conformance]` tests of Kubernetes v1.37.0, 2 hours 6 minutes of tests in a run of 2 hours 24 minutes.
  The run was started by hand, through the service that the weekly timer starts. The timer itself is separate, and
  this run does not show it; the check that reports missing runs is still to come
  ([#532](https://github.com/kkohtaka/kubernetesimal/issues/532)).
- The shard `conformance` of the job "Run end-to-end tests" of the workflow `main` runs for every pull request.
  `TestConformance` in `test/e2e/conformance_test.go` creates one Cluster object from the sample, with one etcd member
  instead of three: a control plane of two replicas, two nodes, and Cilium, which the operator installs
  ([#655](https://github.com/kkohtaka/kubernetesimal/issues/655)). It runs the tests of `hack/conformance/smoke-tests`
  against it, two at a time; the shard fails when a test fails, or when the tests that ran are not exactly that list. One known flake of the
  smoke subset, a 503 of the sample aggregated API server
  ([#699](https://github.com/kkohtaka/kubernetesimal/issues/699)), came from a node of one vCPU with no idle CPU
  time while four tests ran at a time. Two at a time leaves the nodes idle time in the local runs of
  [#803](https://github.com/kkohtaka/kubernetesimal/issues/803) and is expected to make the flake rare; the runs of
  CI will show how rare. The other, a webhook call refused just after its
  Service was created ([#666](https://github.com/kkohtaka/kubernetesimal/issues/666)), is closed by CP-176. In the count
  on #666 on 2026-12-28, the two failed 2 of the 13 runs of the shard that had completed since the change of kube-proxy
  for #666.
- The subtest `[NP-090] [NP-091] [NP-040] a third node joins when spec.replicas grows, and when it shrinks again one
  node is cordoned and drained before its virtual machine is deleted, and then its Node` of `TestNodePool` in
  `test/e2e/nodepool_test.go` runs in the shard `nodepool` of the same job, for every pull request.

## M5. One cluster resource

**Goal:** One resource creates a whole cluster, and it stays conformant in CI.

M5 started from the breakdown of [#656](https://github.com/kkohtaka/kubernetesimal/issues/656), whose decisions D1 to
D10 the owner made on 2026-12-28.

Done:

- The `Cluster` kind and its controller
  ([ADR 0016](adr/0016-the-cluster-kind-and-what-it-owns.md), the [specification of clusters](specs/cluster/spec.md)):
  one object holds the settings of the etcd cluster, the control plane, and the node pools, and the operator creates an
  `Etcd`, a `ControlPlane`, and one `NodePool` object per pool from it, owned by the `Cluster` object. It puts back a
  direct change of what it sets, reports in the conditions `Available` and `Ready` whether the cluster is usable and
  which part holds it up, reports a write to a child that the API server rejects (`ChildWriteRejected`), does not
  create a lost `Etcd` or `ControlPlane` object again, and deletes all of its children at once. `Etcd`,
  `ControlPlane`, and `NodePool` stay usable on their own.
- The specifications that M5 wrote or revised: every requirement of M5 in them is claimed by a test, and
  `make spec-check` passes. The [specification of node pools](specs/nodepool/spec.md) is `implemented`. Those of
  [clusters](specs/cluster/spec.md), [control planes](specs/controlplane/spec.md), and
  [etcd clusters](specs/etcd/spec.md) stay `approved`, because revisions for M6 that are already merged added
  requirements to them that are not implemented yet (the encryption of M6d, the size of etcd members, a missing
  member shown on a `Cluster` object, and the update of the etcd minor version of M6b, ETCD-210 among them, see
  [#838](https://github.com/kkohtaka/kubernetesimal/issues/838)).
- The network plugin: the operator installs Cilium in the workload cluster when `spec.network.plugin` is `Cilium`, and
  none when it is `None` ([ADR 0017](adr/0017-cilium-as-the-network-plugin-that-the-operator-installs.md)). flannel is
  no longer installed by the end-to-end tests. Host ports are served by the chained `portmap` plugin
  ([ADR 0022](adr/0022-host-ports-with-cilium-through-the-portmap-plugin.md)).
- The changes of the API that the review of [#717](https://github.com/kkohtaka/kubernetesimal/issues/717) asked for
  before the first release from which upgrades are guaranteed: `spec.version` of `Etcd` is required and has no
  default, `spec.imagePersistentVolumeClaimRef` is removed from `Etcd`, and the ranges of a `ControlPlane` are under
  `spec.network`, as those of a `Cluster` are. They are recorded in
  [`api-breaking-changes.md`](api-breaking-changes.md).
- The conformance runs moved to a cluster created from one `Cluster` object
  ([#655](https://github.com/kkohtaka/kubernetesimal/issues/655)). The tests of the layers stay as they are.
- The user documentation of [#491](https://github.com/kkohtaka/kubernetesimal/issues/491) under
  [`docs/user`](user): [installation](user/installation.md), [getting started](user/getting-started.md) with one
  `Cluster` object, [concepts](user/concepts.md), the [API reference](user/api-reference.md), which `make api-reference`
  generates from the types, and [troubleshooting](user/troubleshooting.md), linked from the README. It is plain
  Markdown, read on GitHub, as D8 of #656 decided.
- The release that contains the `Cluster` kind,
  [v0.2.0](https://github.com/kkohtaka/kubernetesimal/releases/tag/v0.2.0), and the steps of the getting-started page
  followed against it from start to end, with the sample `Cluster` object unchanged, with three etcd members, in a
  throwaway virtual machine on the local dev machine
  ([the result on #491](https://github.com/kkohtaka/kubernetesimal/issues/491#issuecomment-8237808701)). The cluster
  was ready after 6 minutes 34 seconds, and was deleted with nothing left. The third etcd member fitted only after
  memory was freed on a node with 15.6 GiB to allocate, as the page says can happen. The one difference with the page,
  that it did not say how to run a release without a management cluster, is fixed
  ([#662](https://github.com/kkohtaka/kubernetesimal/issues/662), D8 of #656).

**Exit criteria:**

- One manifest creates a working cluster in an end-to-end test.
- The conformance checks of M4 keep passing in CI against a cluster created this way.

Both hold:

- `TestCluster` in `test/e2e/cluster_test.go` applies the sample `Cluster` object of `config/samples`, with one etcd
  member instead of three (a change of D7 of #656 that the owner decided on 2026-12-30, because three members did not
  fit into the memory of a hosted runner), and no `Etcd`, `ControlPlane`, or `NodePool` object. Without changing it,
  its subtests check that the children exist (`[CLUSTER-020] [CLUSTER-021] [CLUSTER-112]`), that `Available` and
  `Ready` become `True` with no network plugin that the test installs (`[CLUSTER-071] [CLUSTER-072] [CLUSTER-073]`),
  that `kubectl get nodes` with the published kubeconfig shows the declared nodes, all ready (`[CLUSTER-022]`), that
  a Pod on each node reaches the Pod on the other node through the name of a Service (`[CLUSTER-072]`), that a direct
  change of a child is put back (`[CLUSTER-040] [CLUSTER-041]`), and that deleting the `Cluster` object, while a
  PodDisruptionBudget allows no eviction, removes the children, the virtual machines, the Secrets, the Services, and
  the claims of the data disks before the `Cluster` object is gone (`[CLUSTER-090] [CLUSTER-091] [CLUSTER-092]
  [CLUSTER-093]`). It runs in the shard `conformance` of the job "Run end-to-end tests" of the workflow `main`, for
  every pull request.
- In the same shard, `TestConformance` in `test/e2e/conformance_test.go` creates one `Cluster` object from the sample,
  with one etcd member, and runs the 40 tests of `hack/conformance/smoke-tests` against it. The list has every line
  that it had when M4 was closed, the test of OIDC discovery of
  [#640](https://github.com/kkohtaka/kubernetesimal/issues/640) among them, and one more, the test of host ports of
  [#850](https://github.com/kkohtaka/kubernetesimal/issues/850). No test was removed.
- The full suite: the owner decided on 2026-12-30 that the release that closes M5 does not wait for the scheduled run
  of the workflow `conformance`, and that one full run in a throwaway virtual machine, on `main` with the fix of #850,
  has to pass every test instead
  ([the decision on #655](https://github.com/kkohtaka/kubernetesimal/issues/655#issuecomment-8221908825)). That run
  passed on 2026-12-30 on the local dev machine, with `make conformance-local CONFORMANCE=full` on `main` at
  `86906cf4`, against a cluster that `TestConformance` created from one `Cluster` object with Cilium: 462 of 462
  `[Conformance]` tests of Kubernetes v1.37.0, none failed, in 2 hours 1 minute of tests
  ([the result on #655](https://github.com/kkohtaka/kubernetesimal/issues/655#issuecomment-8234312318)). It is one
  run. The scheduled run stays as a check afterwards, and what it finds is fixed in a later release.

## M6. Day-2 operations

**Goal:** The operator and the clusters are upgraded in place, clusters are backed up and restored, and the API is
promoted to `v1beta1`.

M6 starts from the breakdown of [#716](https://github.com/kkohtaka/kubernetesimal/issues/716), whose decisions D1 to
D4 and D7 the owner made on 2026-12-29. A milestone is one new thing that users can do and one end-to-end test, and M6
is five of those, so it is split into the parts M6a to M6e (D1). The parts are worked on in this order, and each ends
when its exit criterion holds. M7 and M8 keep their numbers.

| Part | What a user can do |
|---|---|
| [M6a](#m6a-the-in-place-upgrade-of-the-operator) | Upgrade kubernetesimal to the next release in place. |
| [M6b](#m6b-the-etcd-minor-version) | Update the etcd minor version of a cluster. |
| [M6c](#m6c-the-kubernetes-minor-version) | Upgrade the Kubernetes version of a cluster by one minor version. |
| [M6d](#m6d-backup-and-restore) | Back up the etcd of a cluster, and restore the cluster from a backup. |
| [M6e](#m6e-v1beta1) | Use the API at `v1beta1`, with the objects of `v1alpha1` kept. |

A cluster never has to be created again to move to a newer version of anything that kubernetesimal manages: the
operator (M6a), etcd (M6b), and Kubernetes (M6c) are each upgraded in place
([#543](https://github.com/kkohtaka/kubernetesimal/issues/543)).

The owner decided the three decisions of the breakdown that waited for experiments:

- **Where the end-to-end tests of M6 run (D5)**, test by test, by their time: `TestOperatorUpgrade` and
  `TestControlPlaneVersionChange` run on every pull request, each in a shard of its own, and `TestEtcdMinorUpgrade`
  runs every week (2026-12-31 and 2027-01-01). `TestClusterUpgrade` of M6c runs every week as well, in the scheduled
  workflow `e2e-cluster-upgrade`, because it takes about half an hour and its Pods request nearly all the memory of a
  runner (2027-01-01). The full conformance suite on an upgraded cluster runs on no schedule: it is run by hand when
  the Kubernetes versions that the project tests move (2027-01-02).
- **Where backups go and how a cluster is restored (D6)**, on 2026-12-29: to S3-compatible object storage first, and in
  M6 into the object of the same name only.
- **How `v1alpha1` is converted to `v1beta1` (D8)**, on 2026-12-29: both versions have the same schema, the conversion
  is `None`, and there is no conversion webhook.

### M6a. The in-place upgrade of the operator

- Upgrades of the operator are guaranteed from the release that closes M5
  ([#662](https://github.com/kkohtaka/kubernetesimal/issues/662)) to the next minor release only, one at a time. No
  release is skipped (D2). After that release, a change of `v1alpha1` is compatible or waits for `v1beta1`.
- An upgrade of the operator never creates a virtual machine again. The Pods of the control plane may roll. The
  add-ons (kube-proxy, CoreDNS, Cilium, the tunnel) may be replaced one node at a time, also when only their
  configuration changed (D3, [#690](https://github.com/kkohtaka/kubernetesimal/issues/690)).
- A decision record and a specification of upgrades, `docs/specs/upgrade`, come first.

**Exit criterion:** The previous release is installed, a cluster is created, the operator is upgraded to the current
build, and the cluster is neither stopped nor created again.

**End-to-end test:** `TestOperatorUpgrade` ([#731](https://github.com/kkohtaka/kubernetesimal/issues/731)) applies the
`install.yaml` of the previous release, creates a `Cluster` from its sample, and applies the manifests of the current
build. `kubectl` succeeds throughout; no VirtualMachineInstance has a new UID, and the `EtcdNode`, `WorkerNode`, and
`Node` objects are the same; no Pod of the workload restarts; the `Cluster` is `Ready` again; and a change of
`spec.replicas` afterwards is carried out.

Done ([#733](https://github.com/kkohtaka/kubernetesimal/issues/733)):

- [ADR 0019](adr/0019-in-place-upgrades-of-the-operator.md) and the [specification of upgrades](specs/upgrade/spec.md),
  from the experiment of [#718](https://github.com/kkohtaka/kubernetesimal/issues/718), which replaced the operator
  under running clusters four times. Every requirement of the upgrade of the operator, UPG-001 to UPG-050, is claimed
  by a test that passes, and the section "Differences from the current behavior" of the specification lists none of
  them. The specification stays `approved`, as those of M5 did, because the requirements of the Kubernetes upgrade of
  M6c, UPG-060 to UPG-069, are in it too and are not implemented yet. UPG-045 has no test for a change of the
  Kubernetes version in progress, which v0.2.0 cannot make; the owner accepted that on 2027-01-01, and
  [#746](https://github.com/kkohtaka/kubernetesimal/issues/746) adds it.
- What the experiment found ([#730](https://github.com/kkohtaka/kubernetesimal/issues/730)): a Pod of the API server
  that is asked to stop keeps serving until it has left the Service, so that no request on a new connection fails
  while the control plane rolls (UPG-022, UPG-023). The time without an operator and the certificates that become due
  are bounded by the specification (UPG-041, UPG-043), and the templates of the machines are guarded by the tests of
  the stored objects below.
- The add-ons are replaced when only their configuration changes, one node at a time
  ([#690](https://github.com/kkohtaka/kubernetesimal/issues/690)), and an experiment showed that the operator of a new
  release moves Cilium by one minor version without work by hand
  ([#728](https://github.com/kkohtaka/kubernetesimal/issues/728)).
- The objects that v0.2.0 stored, kept in `test/envtest/upgrade`, and the tests that reconcile them with the current
  build ([#729](https://github.com/kkohtaka/kubernetesimal/issues/729),
  [#873](https://github.com/kkohtaka/kubernetesimal/issues/873)). They keep the record of what an upgrade does,
  [`upgrade-effects.md`](upgrade-effects.md), true (UPG-050), from which the notes of a release are written.
- The user documentation, [Upgrade the operator](user/installation.md#upgrade-the-operator), and the steps of a release
  that move the previous release and the record ([#732](https://github.com/kkohtaka/kubernetesimal/issues/732),
  [Releasing](releasing.md)).

The exit criterion holds: `TestOperatorUpgrade` in `test/e2e/upgrade_test.go` installs v0.2.0, the release that
`test/previous-release` names by version and checksums, from the `install.yaml` and the image that the release
published, creates a `Cluster` object from the sample of v0.2.0, with one etcd member instead of three as `TestCluster`
does, and starts a workload in it. Then it applies the manifests of the build under test, and its subtests check that
the cluster is neither stopped nor created again: the operator of the new build is available within five minutes
(`[UPG-001]`); the Lease of the operator passes once, and the new Pod takes it within 60 seconds (`[UPG-004]`,
`[UPG-041]`); `Available` of the `ControlPlane` and the `Cluster` object stays `True`, and the upgrade settles in time
(`[UPG-026]`); the `spec` of every object is kept (`[UPG-003]`); no VirtualMachineInstance, `EtcdNode`, `WorkerNode`,
`Node`, member of etcd, or set is created again or replaced (`[UPG-010]`, `[UPG-011]`, `[UPG-012]`); the control plane
keeps its ready replicas, and a client on new connections and a Pod of the workload that asks a Service succeed every
time, also while no operator holds the Lease (`[UPG-020]`, `[UPG-021]`, `[UPG-022]`, `[UPG-040]`); the Secrets, a
kubeconfig, and a token from before work after it (`[UPG-025]`); no Pod of the workload restarts and no node is
cordoned (`[UPG-030]`); the add-ons end at the new build (`[UPG-031]`, `[UPG-033]`); and a node added afterwards joins
the set that exists (`[UPG-014]`). It runs in the shard `upgrade` of the job "Run end-to-end tests" of the workflow
`main`, for every pull request, as the owner decided for this test on 2026-12-31 (D5 of
[#716](https://github.com/kkohtaka/kubernetesimal/issues/716)).

What is left of M6a is the release that contains this work, which the owner makes.

### M6b. The etcd minor version

- A change of `spec.version` of an `Etcd` already replaces every member, one at a time (ETCD-060). What is missing is
  the experiment across a minor version, the rejection of downgrades and of skipped versions, and the end-to-end test.

**Exit criterion:** etcd is updated by one minor version without losing data, and conformance still passes.

**End-to-end test:** `TestEtcdMinorUpgrade` ([#736](https://github.com/kkohtaka/kubernetesimal/issues/736)) creates a
`Cluster` on etcd 3.6 with a key and objects, and changes `spec.etcd.version` to 3.7. Every member is new and runs the
new version, the data is there, and no request to the API server failed. Then the smoke subset of the conformance
tests runs. It takes about half an hour, so pull requests do not run it: the scheduled workflow
`e2e-etcd-minor-upgrade` runs it every week (D5 of #716).

Done ([#737](https://github.com/kkohtaka/kubernetesimal/issues/737)):

- The experiment of [#719](https://github.com/kkohtaka/kubernetesimal/issues/719): replacing the members carries out
  an update to the next minor version, a change to a lower minor version is never carried out and loses nothing, and
  a change that skips a minor version is carried out in a state that etcd does not support.
- The revision of the [specification of etcd clusters](specs/etcd/spec.md#updating-the-minor-version), ETCD-201 to
  ETCD-212 ([#734](https://github.com/kkohtaka/kubernetesimal/issues/734)): a change of `spec.version` is judged
  against the version that the cluster is at, and one that lowers the minor version, skips one, or starts from below
  the minimum patch version is rejected.
- The rejection and the report ([#735](https://github.com/kkohtaka/kubernetesimal/issues/735)): the rules of the
  `Etcd` kind, with `status.version` and the condition `VersionUpToDate`, and the same rules on `spec.etcd.version`
  of a `Cluster` object, with `status.etcdVersion` and the condition `EtcdVersionUpToDate` (CLUSTER-150 to
  CLUSTER-159).
- No request to the API server fails while members are removed, except one write at the moment in which the
  leadership moves: the operator stops the etcd of a member before it removes it, and moves the leadership once, to a
  member that stays (ETCD-239 to ETCD-250, [#838](https://github.com/kkohtaka/kubernetesimal/issues/838)).
- `TestEtcdMinorUpgrade` and the scheduled workflow `e2e-etcd-minor-upgrade`
  ([#736](https://github.com/kkohtaka/kubernetesimal/issues/736)). The update from `3.5.37` to `3.6.18` passed once
  by hand, in 37 minutes for the group.
- The size of the etcd members and the warning near the limit of the database, which were added to M6 and are not
  part of its exit criterion ([#840](https://github.com/kkohtaka/kubernetesimal/issues/840): ETCD-224 to ETCD-238, by
  [#853](https://github.com/kkohtaka/kubernetesimal/issues/853) to
  [#856](https://github.com/kkohtaka/kubernetesimal/issues/856)). What the `Cluster` object shows of the warning,
  [#857](https://github.com/kkohtaka/kubernetesimal/issues/857), is a requirement of the specification of clusters.
- The user documentation, [Updating the version of etcd](user/updating-etcd.md).

Every requirement of the specification of etcd clusters is claimed by a test that passes, those of the update of the
minor version and of #840 among them, and its section "Differences from the current behavior" lists only what the
releases up to v0.2.0 lack. The specification is `implemented` again. Going back by one minor version is not part of
M6b: the experiment of [#804](https://github.com/kkohtaka/kubernetesimal/issues/804) showed that the procedure of etcd
works in the virtual machines of the operator, and the owner decided on 2027-01-01 that the operator gets it after the
backups of M6d ([#879](https://github.com/kkohtaka/kubernetesimal/issues/879)). Until then it rejects such a change.

The exit criterion holds. Without losing data: `TestEtcdMinorUpgrade` in `test/e2e/etcd_minor_upgrade_test.go`
creates a `Cluster` object from the sample with three etcd members at `3.6.18`, one replica of the control plane, and
no node, writes a key to etcd and objects to the workload cluster, and starts a client that lists ConfigMaps and
patches a ConfigMap of the workload cluster once a second. It changes `spec.etcd.version` to `3.7.5`, changes it back
to `3.6.18` once one member of `3.7` is ready and one of `3.6` is gone, and then changes it to `3.7.5` again and lets
the update complete, following the members, the leader, the member list, and `/version` of every member throughout.
Its subtests check that the change back ends with three members of `3.6.18`, every new one added as a learner and
promoted, the cluster version of etcd stays `3.6.0`, and the data is kept (`[ETCD-208]`); that the update replaces
every member with a new one, added as a learner and promoted, with never fewer ready members than asked for, that
every member answers `/version` with `3.7.5` and the cluster version `3.7.0`, that `status.version` is `3.7.5`, and
that the key and the objects from before are there (`[ETCD-207]`); that the client gets an answer to every request
but at most one request to patch, in the moment in which the leadership moves, and that every write that succeeded
is kept (`[ETCD-210] [ETCD-239] [ETCD-240] [ETCD-243]`); and that `EtcdVersionUpToDate` of the `Cluster` object is
`True` for the generation of the change, and a change back is then rejected (`[CLUSTER-157]`). Conformance still
passes: the test then scales the node pool to two nodes, and the smoke subset of the conformance tests passes against
the updated cluster. Its first run on `main`, on 2027-01-01 on `30e0c31d`,
[passed](https://github.com/kkohtaka/kubernetesimal/actions/runs/53078782478): the update took 2m47s, with the change
back 4m57s, and none of the 283 requests to patch and 283 requests to list of the client failed. It passed again on
`f2a0a796`, after the quota (#854) and the warning (#856) were merged, in a throwaway virtual machine of 16 GB on
2027-01-02, with `make e2e-local`: the update took 6m47s, with the change back 12m59s, and none of the 761 requests to
patch and 761 requests to list failed.

What is left of M6b is the release that contains this work, which the owner makes.

### M6c. The Kubernetes minor version

- Upgrades of the Kubernetes version, in the order the components require: the control plane, then the node image
  of the new version, which replaces the nodes as in M4 (ADR 0009).
- A table of the image versions that each release of the operator was tested with:
  [Tested versions](user/tested-versions.md).

**Exit criterion:** A cluster is upgraded by one minor version without losing workloads, and conformance still passes.

**End-to-end test:** `TestClusterUpgrade` ([#743](https://github.com/kkohtaka/kubernetesimal/issues/743)) creates a
`Cluster` at v1.36 with two nodes and a Deployment with a PodDisruptionBudget, and changes the version and the node
image to v1.37.0 (D4). The control plane is upgraded first, then the nodes one at a time; the Deployment stays within
its budget; and every `Node` reports v1.37.0. Then the smoke subset of the conformance tests runs. The full suite runs
once by hand on an upgraded cluster ([#744](https://github.com/kkohtaka/kubernetesimal/issues/744)). When the project
moves to Kubernetes 1.38, the test becomes v1.37 to v1.38. It takes about half an hour, so pull requests do not run
it: the scheduled workflow `e2e-cluster-upgrade` runs it every week (D5 of #716).

Done ([#746](https://github.com/kkohtaka/kubernetesimal/issues/746)):

- The [specification of upgrades](specs/upgrade/spec.md#upgrading-the-kubernetes-version-of-a-cluster), UPG-060 to
  UPG-069, with the revisions of the specifications of control planes, node pools, and clusters
  ([#739](https://github.com/kkohtaka/kubernetesimal/issues/739)), from the experiment of
  [#738](https://github.com/kkohtaka/kubernetesimal/issues/738).
- A node image of v1.36.8, published and signed next to that of v1.37.0, for the upgrade from v1.36
  ([#722](https://github.com/kkohtaka/kubernetesimal/issues/722)).
- The `spec.version` of a `ControlPlane` can be changed to the next minor version, and the operator changes the API
  server first, then the controller manager and the scheduler, then kube-proxy, with the condition `VersionUpToDate`
  ([#740](https://github.com/kkohtaka/kubernetesimal/issues/740)). `TestControlPlaneVersionChange` changes a control
  plane from v1.36.8 to v1.37.0 on every pull request.
- A node pool runs nodes of the minor version of its control plane or of the one before, and a node whose image is
  ahead of its control plane waits ([#741](https://github.com/kkohtaka/kubernetesimal/issues/741)).
- A `Cluster` is upgraded with one change of `spec.version` and the node images, and has the condition
  `KubernetesVersionUpToDate` ([#742](https://github.com/kkohtaka/kubernetesimal/issues/742)).
- `TestClusterUpgrade` and the scheduled workflow `e2e-cluster-upgrade`
  ([#743](https://github.com/kkohtaka/kubernetesimal/issues/743)), and the full conformance suite on an upgraded
  cluster ([#744](https://github.com/kkohtaka/kubernetesimal/issues/744)).
- The user documentation, [Upgrading the Kubernetes version of a cluster](user/upgrading-kubernetes.md), and the
  table of [tested versions](user/tested-versions.md) ([#745](https://github.com/kkohtaka/kubernetesimal/issues/745)).

Every requirement of the Kubernetes upgrade, UPG-060 to UPG-069, CP-260 to CP-274, NP-140 to NP-145, and
CLUSTER-170 to CLUSTER-178, with the requirements that the revision of #739 changed, is claimed by a test that
passes, and no section "Differences from the current behavior" lists one of them. The specification of node pools is
`implemented`. Those of upgrades, control planes, and clusters stay `approved` for work that is still open, each as
its section "Differences from the current behavior" says: the scenario of the stored objects in the middle of a
change of the Kubernetes version that the owner asked for on #746, for UPG-045, which needs a release that allows
the change; the encryption of the data in etcd
([#823](https://github.com/kkohtaka/kubernetesimal/issues/823) to
[#827](https://github.com/kkohtaka/kubernetesimal/issues/827)); the backups of CP-233
([#748](https://github.com/kkohtaka/kubernetesimal/issues/748)); the part of CP-206 that no test shows; and the
conditions on the size of the etcd database ([#856](https://github.com/kkohtaka/kubernetesimal/issues/856),
[#857](https://github.com/kkohtaka/kubernetesimal/issues/857)).

The exit criterion holds. Without losing workloads: `TestClusterUpgrade` in `test/e2e/cluster_upgrade_test.go`
creates a `Cluster` object from the sample at v1.36.8, with one etcd member, two nodes of the node image of v1.36.8,
and a Deployment of four Pods with a PodDisruptionBudget of three in the workload cluster. It changes `spec.version`
and the node image of the pool to v1.37.0 in one update, and reads the cluster round after round until the upgrade is
complete. Its subtests check that the upgrade becomes complete, with every `Node` of the new image and version and
`KubernetesVersionUpToDate` and `Ready` of the `Cluster` `True` (`[UPG-060] [CLUSTER-176]`); that no node of the new
minor version exists before the control plane is at it (`[UPG-062]`); that the nodes are replaced one at a time after
the control plane, and the pool always has two ready nodes (`[UPG-063] [NP-141]`); that no Pod other than those of
kube-proxy is deleted or restarted while the control plane is upgraded, a Pod leaves an old node only by its drain,
and the Deployment never has fewer available Pods than its budget allows (`[UPG-064]`); that `Available` stays `True`
and no request to the API server on a new connection fails (`[UPG-065]`); and that etcd, the add-ons other than
kube-proxy, and the konnectivity servers are not changed (`[UPG-068]`). Then the smoke subset of the conformance tests
passes, and a node of the v1.36.8 image joins the upgraded control plane and is replaced when its virtual machine is
lost (`[UPG-066] [NP-143]`). The scheduled workflow `e2e-cluster-upgrade` runs it every week; its first run on `main`,
on 2027-01-01, [passed](https://github.com/kkohtaka/kubernetesimal/actions/runs/53161187027). Conformance still
passes: the full conformance suite of v1.37.0 passed on a cluster that was created at v1.36.8 and upgraded by the
operator in the same way, with 462 tests passed and none failed, on `8562f09f`
([#744](https://github.com/kkohtaka/kubernetesimal/issues/744#issuecomment-8287577760)).

What is left of M6c is the release that contains this work, which the owner makes. The full conformance suite on an
upgraded cluster does not run on a schedule: the owner decided on 2027-01-02 that it is run by hand when the
Kubernetes versions that the project tests move, as a step of
[moving to a new Kubernetes version](upgrading-kubernetes.md#run-the-full-conformance-suite-on-an-upgraded-cluster).
That ends D5 of #716.

### M6d. Backup and restore

- Backup and restore of etcd.

**Exit criterion:** A cluster is restored from a backup.

**End-to-end test:** `TestClusterRestore` ([#750](https://github.com/kkohtaka/kubernetesimal/issues/750)) creates
objects, takes a backup, creates more objects, destroys the data of every member, and restores the cluster. The
objects from before the backup are there and the later ones are not; the nodes are `Ready` again; and the API server
serves no state from before the restore.

### M6e. `v1beta1`

- Promotion of the API from `v1alpha1` to `v1beta1`, with conversion.

**Exit criterion:** The API is promoted from `v1alpha1` to `v1beta1`, with conversion.

**End-to-end test:** `TestOperatorUpgrade`, from the last release with `v1alpha1` alone to the build with `v1beta1`:
the objects are read at `v1beta1`, a manifest of `v1alpha1` still applies, and the stored versions of the definitions
end as `v1beta1` alone.

### Not part of M6

- The rotation of the certificate authorities and of the certificates of the components of a control plane leaves M6
  and goes to a milestone before M8 (D7, [#724](https://github.com/kkohtaka/kubernetesimal/issues/724)). It waits for
  the decision on where the keys of a cluster live once the cluster hosts itself
  ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403), stage 2).

Not part of an exit criterion: the repair of an etcd member that lost its data
([#600](https://github.com/kkohtaka/kubernetesimal/issues/600)), an optional task after M6d, and the report of a
certificate replacement that keeps failing ([#723](https://github.com/kkohtaka/kubernetesimal/issues/723)).

## M7. Manage an existing cluster

**Goal:** Physical machines join a cluster whose control plane kubernetesimal runs, and KubeVirt runs on that cluster.
This is stage 1 of self-hosting ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)).

M7 starts from the breakdown of [#907](https://github.com/kkohtaka/kubernetesimal/issues/907), whose decisions D1 to D9
below the owner made on 2027-01-02. The management cluster stays as it is: etcd runs in its virtual machines and the
control plane in its Pods (ADR 0006). What changes is the workers. The one new thing that users can do:

**A machine that the operator did not create joins a cluster of kubernetesimal as a worker, and is removed again, and
KubeVirt runs on it.**

Today nothing outside the management cluster reaches a control plane: its endpoint is the name of a Service of the
management cluster. So the first work of M7 is an endpoint that is reached from outside and does not depend on where the
control plane runs. That endpoint is also the one thing of M8 that M7 has to fix at its start, because every kubelet
that joins remembers it.

- **What is decided now about the move to M8 (D1):** only what has to stay the same across a move between the management
  cluster and the self-hosted cluster. The endpoint of a cluster is the same before and after, and depends on neither
  the DNS nor the Pod addresses of a management cluster. The status of a new kind holds only what can be rebuilt,
  ownership is the owner reference alone, and keys are Secrets next to their objects. No key that signs is on a machine.
  A machine is not assumed to reach the Pod network of the management cluster. How the control plane moves is decided
  before M8 (see [Open decisions](#open-decisions)).
- **The external endpoint (D2):** the user gives it when the object is created, and it cannot be changed later. Without
  it nothing changes. The operator exposes the API server, adds the name to its serving certificate, and writes the
  endpoint into the objects for joining and the add-ons; the virtual machines of node pools use the same endpoint. The
  API server is exposed with a Service of the type `LoadBalancer` only, to begin with; `NodePort` is not built in M7 and
  stays an option that was not taken for now (decided on 2027-01-02, after
  [#909](https://github.com/kkohtaka/kubernetesimal/issues/909)).
- **A machine is an object (D3):** one object per machine, of a new public kind that is not a child of `Cluster`. It
  names the address of the machine, a Secret with an SSH key, the host key, and a `ControlPlane`, as a `NodePool` does.
  The operator checks, joins, and removes the machine over SSH, so the SSH key with root rights on the machine lies in
  the management cluster.
- **The order with M6 (D4):** the experiments and [#852](https://github.com/kkohtaka/kubernetesimal/issues/852) start at
  once, in slots that M6 leaves free, and M6 keeps priority. Everything that changes `api/` comes after the types of
  `v1beta1` (M6e). A kind that is born after them starts with `v1alpha1` alone; additions to existing kinds are optional
  fields and go into both versions at once.
- **Credentials, and how a machine is removed (D5):** a machine gets its credentials as a node of a node pool does, a
  bootstrap token of at most 15 minutes and a client certificate that its kubelet renews. When it is removed, the
  operator drains the machine, then writes a denial into the workload cluster that covers every write of the identity of
  the machine, then deletes its `Node`, and then resets the machine over SSH. Because the denial comes before the
  deletion, a machine that cannot be reached is removed safely as well (decided on 2027-01-02, after
  [#911](https://github.com/kkohtaka/kubernetesimal/issues/911)). The validity of the certificates of kubelets does not
  change (CP-130). That a certificate authenticates until it expires, and reads what #911 lists, is a known limitation.
  The name of a removed machine can be used again; the denial then ends, and a certificate of that name that has not
  expired works again, which is a known limitation as well (decided on 2027-01-02). Replacing the certificate
  authorities stays [#724](https://github.com/kkohtaka/kubernetesimal/issues/724), outside the exit criteria.
- **Installing and updating a machine (D6):** the user does it, also when the Kubernetes version changes, with the
  contract of the node image and the script that installs what a node needs as the published requirements (ADR 0009).
  That script is changed so that a second run with another version works
  ([#938](https://github.com/kkohtaka/kubernetesimal/issues/938), decided on 2027-01-02, after
  [#912](https://github.com/kkohtaka/kubernetesimal/issues/912)). The operator checks a machine before it joins and
  reports its version. The control plane does not wait for machines. An operator that upgrades machines itself is
  [#931](https://github.com/kkohtaka/kubernetesimal/issues/931), outside the exit criteria.
- **Machines and node pools of virtual machines in one cluster (D7):** M7 guarantees and tests a cluster whose nodes are
  machines that the operator did not create. Such machines and the virtual machines of a node pool may join the same
  control plane; that every node reaches every other node in both directions is then a precondition, which no test of M7
  covers. The operator neither forbids such a mixed cluster nor reports one that breaks the precondition (decided on
  2027-01-02, after [#909](https://github.com/kkohtaka/kubernetesimal/issues/909)); the user documentation names the
  symptoms and how to fix them.
- **KubeVirt on the managed cluster (D8):** the user installs it. Kubernetesimal documents what it needs and pins the
  version that it is tested with, as it does for the management cluster. "Runs" means that a virtual machine is
  `Running`, its guest answers, and the guest reaches the cluster DNS and a Service, with the bridge binding of etcd
  members.
- **The stand-in in CI (D9):** a virtual machine outside the network of the management cluster, booted from the
  published node image. In the end-to-end test, its KubeVirt guest always runs with software emulation, and is a
  minimal guest; it does not use nested KVM when there is one (decided on 2027-01-02, after
  [#910](https://github.com/kkohtaka/kubernetesimal/issues/910)). KVM is covered by the run by hand
  ([#928](https://github.com/kkohtaka/kubernetesimal/issues/928)). The test runs for every pull request, next to the
  other shards; if it takes longer than 30 minutes on a hosted runner or turns out to be unstable, the owner is asked
  again whether it moves to once a week (decided on 2027-01-02, after the measurement of a GitHub-hosted runner).

D3, D5, D6, and D7 are recorded with their details, the options that were not taken, and the measurements of the
experiments in the decision record on machines that the operator does not create
([#914](https://github.com/kkohtaka/kubernetesimal/issues/914)). D8 and D9 are recorded in the same way in
[ADR 0027](adr/0027-kubevirt-on-the-managed-cluster-and-the-stand-in-in-ci.md).

**Exit criteria:**

- A machine that the operator did not create, outside the network of the management cluster, joins the cluster, becomes
  `Ready`, and runs a Pod that `kubectl logs` and `kubectl exec` reach. It is then removed again: drained, its `Node`
  deleted, and its old credentials unable to register it again. In CI, a virtual machine stands in for the physical
  machine.
- A KubeVirt virtual machine is `Running` on that cluster, answers, and reaches the cluster DNS and a Service.

**End-to-end tests:**

- `TestExternalNode` ([#926](https://github.com/kkohtaka/kubernetesimal/issues/926); the name may change with the name
  of the new kind) creates a `Cluster` with an external endpoint and no node pool, and joins and removes the stand-in.
- [#927](https://github.com/kkohtaka/kubernetesimal/issues/927) runs a KubeVirt virtual machine in the same cluster.
- The same steps once by hand where the guest runs with KVM, with the smoke subset of the conformance tests
  ([#928](https://github.com/kkohtaka/kubernetesimal/issues/928)).

### What M7 leaves to M8

- How the control plane moves between the management cluster and the self-hosted cluster: its form in stage 2, the pause
  during a move, where the keys live, the start after a power loss, and who moves the name or the address (D1).
- The rotation of the certificate authorities ([#724](https://github.com/kkohtaka/kubernetesimal/issues/724)) stays
  outside M7. It waits for the decision on where the keys live, and the owner places it in a milestone before M8.
- Whether M8 needs an operator that upgrades machines itself
  ([#931](https://github.com/kkohtaka/kubernetesimal/issues/931)), asked in the breakdown of M8.
- What happens to the node pools of a cluster that is to host itself: their virtual machines run on the management
  cluster and would lose their host when it is removed. M7 meets its exit criteria with a `Cluster` without node pools.

## M8. Self-hosting

**Goal:** A cluster hosts kubernetesimal and runs its own control plane, starts again after a full power loss, and can
move back to a management cluster. This is stage 2 of self-hosting
([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)).

- Moving kubernetesimal and its resources into the cluster it manages, and back to a management cluster.
- Starting the cluster again after all of its machines lose power. Nothing is downloaded at boot: etcd is part of
  an image for etcd members, and the images are available inside the cluster (ADR 0009).

**Exit criteria:**

- An end-to-end test moves a cluster to self-hosting and back to a management cluster.
- An end-to-end test restarts all nodes of a self-hosted cluster, and the cluster comes back.

## Open decisions

| Decision | Needed by | Recorded in |
|---|---|---|
| How the control plane moves between the management cluster and the self-hosted cluster | Start of M8 | An ADR |

Decided so far: how the project is developed ([ADR 0001](adr/0001-specification-driven-development.md)), what a
release is ([ADR 0002](adr/0002-releases.md)), where end-to-end tests run
([ADR 0003](adr/0003-end-to-end-tests-on-hosted-runners.md)), that the control plane runs as Pods in the management
cluster while etcd stays in virtual machines
([ADR 0006](adr/0006-control-plane-as-pods-in-the-management-cluster.md)), that kubernetesimal does not become a
Cluster API provider in M2 or M3 but takes over its conventions where they cost nothing
([ADR 0007](adr/0007-cluster-api-conformance.md)), that it stays independent of Cluster API after that and builds its
own node pools and `Cluster` kind, with a provider as a possible later layer over `ControlPlane`
([ADR 0024](adr/0024-independent-of-cluster-api.md)), that virtual machines keep KubeVirt's bridge binding in M1,
which requires a network plugin that supports it (the [etcd specification](specs/etcd/spec.md), approved in
[#300](https://github.com/kkohtaka/kubernetesimal/pull/300)), that the requirements on the OS image of a
virtual machine are a contract, with reference images that this repository names, tests, and, for nodes, builds and
publishes ([ADR 0009](adr/0009-os-images-of-the-virtual-machines.md)), that the operator replaces etcdadm by
configuring etcd, issuing the certificates of members, and changing the membership itself, with a guest that fetches
etcd with a pinned checksum unless its image has it ([ADR 0010](adr/0010-what-replaces-etcdadm.md)), that the
scheduled full conformance run uses a just-in-time runner in a throwaway virtual machine on the local dev machine,
started by a timer there ([ADR 0011](adr/0011-scheduled-conformance-run-on-a-self-hosted-runner.md), with the
additions of [ADR 0018](adr/0018-additions-to-the-scheduled-conformance-run.md)), that hydrophone runs the conformance
tests ([ADR 0012](adr/0012-conformance-tests-run-with-hydrophone.md)), that a pull request is ready to merge by its
own state ([ADR 0005](adr/0005-merge-readiness-from-the-pull-request.md)), that new Kubernetes minor versions are not
left to Dependabot ([ADR 0013](adr/0013-kubernetes-minor-versions-outside-dependabot.md)), that the slow checks of a
pull request run in parallel jobs ([ADR 0015](adr/0015-parallel-jobs-for-the-slow-checks-of-pull-requests.md)), that
a `Cluster` object contains the settings of its layers and owns what it creates
([ADR 0016](adr/0016-the-cluster-kind-and-what-it-owns.md)), that the operator installs Cilium as the network plugin
of a workload cluster, or none ([ADR 0017](adr/0017-cilium-as-the-network-plugin-that-the-operator-installs.md)), and
serves host ports with the chained `portmap` plugin
([ADR 0022](adr/0022-host-ports-with-cilium-through-the-portmap-plugin.md)), that upgrades of the operator are
guaranteed from the release that closes M5 to the next minor release, one at a time, and create no virtual machine
again ([ADR 0019](adr/0019-in-place-upgrades-of-the-operator.md)), that backups of etcd go to object storage and a
cluster is restored into its own objects ([ADR 0020](adr/0020-backups-of-etcd-and-restoring-a-cluster.md)), that
the API server encrypts the data in etcd, with a wrapped copy of the keys in every backup
([ADR 0021](adr/0021-encryption-of-the-data-in-etcd.md)), that the endpoint of a cluster stays the same across a move
and is an external endpoint that the user gives when a control plane is created
([ADR 0025](adr/0025-what-stays-the-same-across-a-move-and-the-external-endpoint.md)), that a machine that the
operator does not create is one object that the operator checks, joins, and removes over SSH, and that its user
updates ([ADR 0026](adr/0026-machines-that-the-operator-does-not-create.md)), and that the user installs KubeVirt on a
managed cluster, where the end-to-end test of M7 runs its guest with software emulation on a stand-in for a physical
machine, for every pull request ([ADR 0027](adr/0027-kubevirt-on-the-managed-cluster-and-the-stand-in-in-ci.md)).
