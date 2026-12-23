# Roadmap

Kubernetesimal builds Kubernetes clusters on top of Kubernetes, using KubeVirt virtual machines. Today it manages
etcd clusters only. This roadmap takes it from there to a complete, conformant cluster created from a single
resource, and then to the final goal ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)): a cluster that
hosts KubeVirt and kubernetesimal itself and manages its own etcd, control plane, and nodes.

Milestones are worked on in order. Each one ends when its exit criteria hold, not when its list of work is done.
Each milestone adds one new capability, and an end-to-end test shows it.
Work follows the specification workflow in [`docs/specs`](specs/README.md), and decisions that shape more than one
milestone are recorded in [`docs/adr`](adr/README.md).

| Milestone | Goal | Status |
|---|---|---|
| [M0](#m0-revive-the-foundation) | The project builds, CI is green, and the guardrails for AI-assisted development exist. | Done |
| [M1](#m1-pin-down-the-etcd-layer) | The existing behavior is fixed by specifications and tests. | In progress: ETCD-120 to ETCD-125 of the etcd specification are not implemented |
| [M2](#m2-harden-the-etcd-layer) | The etcd layer is a foundation a control plane can trust. | In progress; the rest gates the end-to-end tests of node pools and the conformance runs of M4 |
| [M3](#m3-control-plane) | `kubectl` reaches an API server that the operator created. | Exit criteria met; the decision on Cluster API remains |
| [M4](#m4-a-conformant-cluster) | Worker nodes join, and the cluster passes Kubernetes conformance. | In progress: experiments, decision records, and specifications; the end-to-end tests of node pools and the conformance runs wait for M2 |
| [M5](#m5-one-cluster-resource) | One resource creates a whole cluster, and it stays conformant in CI. | Not started |
| [M6](#m6-day-2-operations) | Clusters are upgraded, backed up and restored, their certificates rotate, and the API is promoted to `v1beta1`. | Not started |
| [M7](#m7-manage-an-existing-cluster) | Physical machines join a cluster whose control plane kubernetesimal runs, and KubeVirt runs on that cluster (self-hosting, stage 1). | Not started |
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

The controllers have no tests today, and the code predates the specification workflow. This milestone writes down
what the code does before anything changes it.

1. Write the specification of the etcd layer as it behaves today: creating a cluster, scaling, rolling updates,
   deletion, and the PKI. Where the current behavior is a defect, specify the intended behavior and note the
   difference. Experiments with the operator on a stock cluster, recorded in
   [ADR 0003](adr/0003-end-to-end-tests-on-hosted-runners.md), found three such defects already: the Service of an
   `Etcd` object points at addresses that Kubernetes does not route, the install manifests cannot be deployed, and
   the way virtual machines are attached to the network only works with some network plugins.
2. Write envtest tests for every reconciler, each claiming the requirements it verifies.
3. Write end-to-end tests for what envtest cannot show: a virtual machine boots and etcd forms a cluster. They run
   on GitHub-hosted runners, on kind with KubeVirt, as ADR 0003 decides.
4. Fix the defects that the specification exposed, such as the webhook that validates
   `imagePersistentVolumeClaimRef` on update but not on create.
5. Clear the lint backlog, now that tests protect the code, and make `make lint` judge all code.

**Exit criteria:**

- The specification of the etcd layer is `implemented`.
- End-to-end tests run in CI for every pull request, and an etcd cluster of three members forms in them.
- `make lint` judges all code and reports nothing.
- The remaining work of M0 is done.

## M2. Harden the etcd layer

**Goal:** The etcd layer is a foundation a control plane can trust.

- Replace etcdadm, which is no longer maintained and is downloaded into each virtual machine at run time.
- Redesign the PKI so that the CA private key does not leave the management cluster.
- Verify TLS certificates and SSH host keys. Both checks are disabled today.
- Rotate certificates before they expire.
- Keep etcd data on persistent disks, so that a member survives its virtual machine.
- Report status with the standard `metav1.Condition` type.
- Stop relying on the default user `fedora` of the image: the operator creates its own login user through
  cloud-init, which starts with a revision of the etcd specification. The end-to-end tests and the sample then move
  to the reference image, Ubuntu 26.04 LTS pinned by digest, and a scheduled job runs the etcd end-to-end tests
  against a second distribution. See [ADR 0009](adr/0009-os-images-of-the-virtual-machines.md).

M3 started on the etcd layer as it is, before this work was done: the control plane depends only on the contract
of the `Etcd` kind, its condition `Ready`, its cluster Service, and its certificate authority. The work of this
milestone that is not built yet, such as replacing etcdadm, the CA private key out of the virtual machines, rotation,
and persistent disks, moves to before M4. This is decision D1 of the
[plan of the control plane](specs/controlplane/plan.md#decisions).

That work gates what runs on etcd for long: the end-to-end tests of node pools and the conformance runs of M4.
Experiments, decision records, and specifications of M4 start before it. Rotation is the one part that M4 does not
need technically; it stays before M4, and is the first to move if time is short. This is decision D4 of the
breakdown of M4 ([#495](https://github.com/kkohtaka/kubernetesimal/issues/495)).

**Exit criteria:**

- No virtual machine holds the CA private key.
- Recreating a virtual machine does not lose its member's data.
- The linters report no security findings.
- Certificates rotate without downtime in an end-to-end test.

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

Remaining:

- The decision whether kubernetesimal conforms to Cluster API
  ([#452](https://github.com/kkohtaka/kubernetesimal/issues/452)), which
  [ADR 0007](adr/0007-cluster-api-conformance.md) puts before the start of M4.

**Exit criteria:**

- An end-to-end test creates a control plane and `kubectl get namespaces` succeeds against it.
- The control plane survives the loss of one of its replicas.

Both hold: the end-to-end tests of CP-053, CP-070, and CP-071 run in CI for every pull request.

## M4. A conformant cluster

**Goal:** Worker nodes join, and the cluster passes Kubernetes conformance.

- Node pools of virtual machines, reusing the Deployment, Set, and Node structure of the etcd layer.
- Nodes that join the cluster by themselves, that is, without the user: the operator runs the join (D3 of
  [#495](https://github.com/kkohtaka/kubernetesimal/issues/495)).
- The node image, as [ADR 0009](adr/0009-os-images-of-the-virtual-machines.md) decides: the requirements on it in
  the specification of node pools, a boot source that can be a containerDisk next to a PersistentVolumeClaim, and a
  workflow of this repository that builds the image weekly, signs it, and publishes it to `ghcr.io`. An experiment
  measures pulling and booting it on a hosted runner first. The end-to-end and conformance tests run on the
  published image.
- Replacing the nodes of a node pool when its image changes, with drain.
- A network plugin, so that nodes become ready. The operator installs kube-proxy, cluster DNS, and the agents of the
  tunnel with the control plane, and the user installs the network plugin (D8 of
  [#495](https://github.com/kkohtaka/kubernetesimal/issues/495)).
- A tunnel from the API server into the cluster it serves, such as konnectivity, which the conformance tests need when
  the control plane runs as Pods in the management cluster (ADR 0006).
- Kubernetes conformance tests against a cluster the operator created, run with
  [hydrophone](https://github.com/kubernetes-sigs/hydrophone)
  ([ADR 0012](adr/0012-conformance-tests-run-with-hydrophone.md)).
- In CI, every pull request runs a short smoke subset of the `[Conformance]` tests, such as those of Pods, Services,
  DNS, and RBAC, in a job of its own next to the end-to-end tests of etcd and of the control plane (D13 of
  [#495](https://github.com/kkohtaka/kubernetesimal/issues/495)). The full run is scheduled on a self-hosted runner on
  the local dev machine instead: it takes one to two hours and needs at least two schedulable nodes, which does not fit
  GitHub-hosted runners. The self-hosted runner runs scheduled jobs only, never the code of a pull request, so the
  end-to-end tests of pull requests stay on GitHub-hosted runners as
  [ADR 0003](adr/0003-end-to-end-tests-on-hosted-runners.md) decides.

**Exit criteria:**

- A full conformance run passes once against a cluster the operator created.
- The scheduled full conformance run on the self-hosted runner is green.
- Pull requests run the smoke subset of the conformance tests in CI.
- Scaling a node pool up and down adds and drains nodes.

## M5. One cluster resource

**Goal:** One resource creates a whole cluster, and it stays conformant in CI.

- A `Cluster` resource that owns etcd, the control plane, and the node pools.

**Exit criteria:**

- One manifest creates a working cluster in an end-to-end test.
- The conformance checks of M4 keep passing in CI against a cluster created this way.

## M6. Day-2 operations

**Goal:** Clusters are upgraded, backed up and restored, their certificates rotate, and the API is promoted to
`v1beta1`.

- Upgrades of the Kubernetes version, in the order the components require: the control plane, then the node image
  of the new version, which replaces the nodes as in M4 (ADR 0009).
- A table of the image versions that each release of the operator was tested with.
- Backup and restore of etcd.
- Rotation of the certificates of the control plane.
- Promotion of the API from `v1alpha1` to `v1beta1`, with conversion.

**Exit criteria:**

- An end-to-end test upgrades a cluster by one minor version without losing workloads, and conformance still passes
  after the upgrade.
- A cluster is restored from a backup in an end-to-end test.

## M7. Manage an existing cluster

**Goal:** Physical machines join a cluster whose control plane kubernetesimal runs, and KubeVirt runs on that cluster.
This is stage 1 of self-hosting ([#403](https://github.com/kkohtaka/kubernetesimal/issues/403)).

- Physical machines that kubernetesimal does not create join the cluster as worker nodes, next to node pools of
  virtual machines.
- The control plane runs where the management cluster can host it.
- KubeVirt runs on the managed cluster.
- The requirements on a physical machine, published from the contract of the node image, with the script that
  installs what a node needs (ADR 0009).

**Exit criteria:**

- A node that the operator did not create joins the cluster in an end-to-end test. In CI, a virtual machine stands
  in for the physical machine.
- A KubeVirt virtual machine runs on the managed cluster.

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
| Whether kubernetesimal conforms to [Cluster API](https://cluster-api.sigs.k8s.io), after the experiment that [ADR 0007](adr/0007-cluster-api-conformance.md) asks for | Start of M4 | An ADR |
| How the control plane moves between the management cluster and the self-hosted cluster | Start of M7 | An ADR |

Decided so far: how the project is developed ([ADR 0001](adr/0001-specification-driven-development.md)), what a
release is ([ADR 0002](adr/0002-releases.md)), where end-to-end tests run
([ADR 0003](adr/0003-end-to-end-tests-on-hosted-runners.md)), that the control plane runs as Pods in the management
cluster while etcd stays in virtual machines
([ADR 0006](adr/0006-control-plane-as-pods-in-the-management-cluster.md)), that kubernetesimal does not become a
Cluster API provider in M2 or M3 but takes over its conventions where they cost nothing
([ADR 0007](adr/0007-cluster-api-conformance.md)), that virtual machines keep KubeVirt's bridge binding in M1,
which requires a network plugin that supports it (the [etcd specification](specs/etcd/spec.md), approved in
[#300](https://github.com/kkohtaka/kubernetesimal/pull/300)), that the requirements on the OS image of a
virtual machine are a contract, with reference images that this repository names, tests, and, for nodes, builds and
publishes ([ADR 0009](adr/0009-os-images-of-the-virtual-machines.md)), that the operator replaces etcdadm by
configuring etcd, issuing the certificates of members, and changing the membership itself, with a guest that fetches
etcd with a pinned checksum unless its image has it ([ADR 0010](adr/0010-what-replaces-etcdadm.md)), that the
scheduled full conformance run uses a just-in-time runner in a throwaway virtual machine on the local dev machine,
started by a timer there ([ADR 0011](adr/0011-scheduled-conformance-run-on-a-self-hosted-runner.md)), and that
hydrophone runs the conformance tests ([ADR 0012](adr/0012-conformance-tests-run-with-hydrophone.md)).
