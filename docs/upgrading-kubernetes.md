# Upgrading Kubernetes

This is the checklist for moving the project to a new Kubernetes minor version, such as 1.37 to 1.38.
[ADR 0013](adr/0013-kubernetes-minor-versions-outside-dependabot.md) records why this is done by hand and not left
to Dependabot. Patch releases need none of this: Dependabot proposes them, and they are merged when CI passes.

This page is for the maintainers of the project. To upgrade the Kubernetes version of a cluster that the operator
built, see [Upgrading the Kubernetes version of a cluster](user/upgrading-kubernetes.md).

Two things carry a Kubernetes version, and they move separately:

- **The libraries** the operator is built with, together with the tools released for them.
- **The clusters**: the kind cluster of the end-to-end tests, and the clusters that the operator manages.

client-go works with an API server one minor version older or newer, so neither has to wait for the other. The
libraries usually come first, because their releases arrive first.

For each new minor version, open one issue per part and copy its checklist from here.
[#552](https://github.com/kkohtaka/kubernetesimal/issues/552) and
[#553](https://github.com/kkohtaka/kubernetesimal/issues/553) are the issues for 1.38.

## When to start

| Part | Start when |
|---|---|
| The libraries | controller-runtime and controller-tools have a release for the new minor version. Dependabot then opens a pull request for controller-runtime, which is the signal. |
| The clusters | kind has a `kindest/node` image for the new minor version, and the pinned KubeVirt supports it. |

The Kubernetes libraries are released a week or more before controller-runtime follows. Nothing can be done in
between: the new libraries do not build with the old controller-runtime.

Do not fix Dependabot's pull request for controller-runtime, and do not close it. Dependabot cannot add a change
file, its pull requests get no review by an agent, and closing one by hand tells Dependabot to ignore that version.
Make the update in a pull request of its own. Dependabot closes its pull request once `main` has the new version.

## The libraries

These change in one pull request, because none of them builds without the others:

- [ ] `go.mod`: `k8s.io/api`, `k8s.io/apiextensions-apiserver`, `k8s.io/apimachinery`, `k8s.io/apiserver`,
      `k8s.io/client-go`, and `k8s.io/cluster-bootstrap`, all to the same new minor version.
- [ ] `go.mod`: `sigs.k8s.io/controller-runtime`, to the release for that minor version.
- [ ] `go.mod`: whatever the new libraries move with them. `sigs.k8s.io/structured-merge-diff` is a direct
      dependency and changes its import path with a new major version. `k8s.io/kube-openapi`, `k8s.io/utils`, and
      `k8s.io/klog/v2` follow `go mod tidy`.
- [ ] `Makefile`: `CONTROLLER_TOOLS_VERSION`, to the controller-tools release for that minor version.
- [ ] `Makefile`: `ENVTEST_VERSION`, to the release branch of the new controller-runtime, and `ENVTEST_K8S_VERSION`,
      to the new minor version.
- [ ] `CLAUDE.md`: the command that runs a single test package, which names both envtest versions.
- [ ] `make manifests generate`. Read the diff of the CRDs, the RBAC role, the webhook manifests, the deepcopy code,
      and the apply configurations under `api/v1alpha1/applyconfiguration`. List what changed under `config/crd/` and
      `config/rbac/` in the pull request description.
- [ ] `make api-reference`, and commit `docs/user/api-reference.md` again. The page links to the documentation of
      the Kubernetes version of `k8s.io/api` in `go.mod`, so a new minor version changes it.
- [ ] Code that no longer compiles or uses something deprecated, following the release notes of controller-runtime.
- [ ] If the new libraries need a newer Go: the `golang` image of the `Dockerfile` and the `go` line of `go.mod`
      together, and `GOLANGCI_LINT_VERSION` if golangci-lint refuses that Go.
- [ ] A change file, if anything changes for users.
- [ ] Every check of [Before finishing](../CLAUDE.md#before-finishing), `make vuln-check`, and the end-to-end tests.

`kubevirt.io/api` is not part of this. It follows the KubeVirt version, and Dependabot proposes it.

## The clusters

- [ ] `hack/e2e/kind.sh`: `KIND_VERSION`, if the node image needs a newer kind.
- [ ] `hack/e2e/cluster.sh`: `KIND_NODE_IMAGE`, with its digest, and `KUBEVIRT_VERSION` if the pinned KubeVirt does
      not support the new minor version. `CDI_VERSION` in `hack/e2e/image.sh` follows KubeVirt.
- [ ] `hack/nodeimage/versions`: a line with the new version, last, so that the workflow `node-image` publishes a node
      image for it ([ADR 0014](adr/0014-building-and-publishing-the-node-image.md)).
- [ ] `hack/nodeimage/versions`: the line of the minor version before the new one, which the upgrade of a cluster is
      tested from, becomes the latest patch version of that minor version, such as the latest `v1.37` for 1.38, as
      [#722](https://github.com/kkohtaka/kubernetesimal/issues/722) did with `v1.36.8` for 1.37. The line of the
      minor version before that goes, such as `v1.36.8` for 1.38 (D4 of
      [#716](https://github.com/kkohtaka/kubernetesimal/issues/716)): a node of it cannot join a control plane of the
      new version (NP-020). The workflow `node-image` publishes an image for every line that it has, so run it once
      the lines have changed, before the Dockerfiles below can name the images.
- [ ] The defaults and examples in `hack/nodeimage/`.
- [ ] `hack/e2e/node-image/Dockerfile`: the node image that the workflow `node-image` published for the new version,
      with its digest, once it is published. The end-to-end test of node pools boots its nodes from it.
- [ ] `hack/e2e/node-image-second/Dockerfile`: another node image that the workflow `node-image` published for the new
      version, with its digest, not the one of `hack/e2e/node-image/Dockerfile`. The end-to-end test of node pools
      replaces its nodes with ones that boot from it.
- [ ] `hack/e2e/node-image-previous/Dockerfile`: the node image that the workflow `node-image` published for the
      line of the minor version before in `hack/nodeimage/versions`, with its digest. The end-to-end test of the
      upgrade of a cluster, `TestClusterUpgrade`, creates its cluster at the version of its tag and upgrades it to
      the version of `hack/e2e/node-image/Dockerfile`, so these two files are the versions of that test, and nothing
      else in it names a version.
- [ ] `test/e2e/controlplane_version_change_test.go`: `versionChangeFrom`, to the version of the line of the minor
      version before, so that `TestControlPlaneVersionChange` tests the same change of the control plane.
      `versionChangeMissing` stays a version of the new minor version whose images do not exist, such as `v1.38.99`.
- [ ] `docs/user/tested-versions.md`: the row "Unreleased", with the new versions and node images.
- [ ] `hack/conformance/smoke-tests`: check each line against `test/conformance/testdata/conformance.yaml` of the new
      version in kubernetes/kubernetes, and rename or replace the tests that it no longer has. A run whose tests are
      not exactly the list fails, so a missed name shows in the end-to-end tests.
- [ ] `hack/conformance/run.sh`: check that the pinned hydrophone runs the conformance image of the new version, and
      raise its version and checksum if not. The checksum comes from the checksum file of its release.
- [ ] `config/samples/`: the version of the ControlPlane sample, and the etcd version of the Etcd sample if the new
      Kubernetes needs a newer etcd.
- [ ] Every other place that names the tested version. Search the repository for the old minor version. A
      specification that names it is revised with the `spec-draft` skill, not in passing.
- [ ] A change file: the Kubernetes version that the operator is tested with changes for users.
- [ ] Every check of [Before finishing](../CLAUDE.md#before-finishing), and the end-to-end tests. Pull requests do
      not run `TestClusterUpgrade`: run it on the branch with `gh workflow run e2e-cluster-upgrade.yaml --ref <branch>`.
- [ ] Once the pull request with the versions above is merged: the full conformance suite on a cluster that was
      upgraded to the new version, as [the next section](#run-the-full-conformance-suite-on-an-upgraded-cluster)
      says.

## Run the full conformance suite on an upgraded cluster

When the Kubernetes versions that the project tests move, the full conformance suite of the new version is run once
by hand on a cluster that was created at the minor version before and upgraded by the operator, as
[#744](https://github.com/kkohtaka/kubernetesimal/issues/744) did for the upgrade from `v1.36.8` to `v1.37.0`. No
workflow runs it on a schedule: the owner decided so on 2027-01-02 (D5 of
[#716](https://github.com/kkohtaka/kubernetesimal/issues/716)). `TestClusterUpgrade` in the scheduled workflow
`e2e-cluster-upgrade` runs only the smoke subset every week.

Run it on `main`, once it has the versions of the checklist above, in the throwaway virtual machine of
`make e2e-local`:

```sh
E2E_GROUPS="first cluster-upgrade last" E2E_CONFORMANCE=full E2E_TIMEOUT=300m make e2e-local
```

`TestClusterUpgrade` creates the cluster at the version of `hack/e2e/node-image-previous/Dockerfile`, upgrades it to
that of `hack/e2e/node-image/Dockerfile`, and checks the upgrade. Then it runs the full suite instead of the smoke
subset, because `hack/conformance/run.sh` reads `E2E_CONFORMANCE`. The run of #744 took 2h19m from an empty virtual
machine of 16 GB, of which the suite took 1h56m. The results stay in `conformance-results` of the checkout, and their
summary in `conformance-results/summary.md`.

Record the result in a comment on the issue of the clusters: the commit, the versions and the node images, the
number of tests that passed and failed, and the time. When a test of the suite fails, run the full suite on a cluster
that was created at the new version, with `make conformance-local CONFORMANCE=full`, to tell a failure of the upgrade
from one of the version.

## Guardrails

Both checklists touch files that are changed only on request: `Makefile`, `CLAUDE.md`, `.github/`, and `hack/`. The
issue for the upgrade is that request, for the versions named here and for nothing else in those files.
