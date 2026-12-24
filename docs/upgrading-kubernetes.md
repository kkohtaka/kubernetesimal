# Upgrading Kubernetes

This is the checklist for moving the project to a new Kubernetes minor version, such as 1.37 to 1.38.
[ADR 0013](adr/0013-kubernetes-minor-versions-outside-dependabot.md) records why this is done by hand and not left
to Dependabot. Patch releases need none of this: Dependabot proposes them, and they are merged when CI passes.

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

- [ ] `go.mod`: `k8s.io/api`, `k8s.io/apiextensions-apiserver`, `k8s.io/apimachinery`, and `k8s.io/client-go`, all
      to the same new minor version.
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
      image for it ([ADR 0014](adr/0014-building-and-publishing-the-node-image.md)). The line of the old minor version
      stays while the operator supports it.
- [ ] The defaults and examples in `hack/nodeimage/` and `hack/e2e/controlplane-probe.sh`.
- [ ] The defaults in `.github/workflows/control-plane-probe.yaml`. The control plane probe also names the etcd
      versions that the Kubernetes version is released with and supports.
- [ ] `config/samples/`: the version of the ControlPlane sample, and the etcd version of the Etcd sample if the new
      Kubernetes needs a newer etcd.
- [ ] Every other place that names the tested version. Search the repository for the old minor version. A
      specification that names it is revised with the `spec-draft` skill, not in passing.
- [ ] A change file: the Kubernetes version that the operator is tested with changes for users.
- [ ] Every check of [Before finishing](../CLAUDE.md#before-finishing), the end-to-end tests, and the probes with
      their new defaults.

## Guardrails

Both checklists touch files that are changed only on request: `Makefile`, `CLAUDE.md`, `.github/`, and `hack/`. The
issue for the upgrade is that request, for the versions named here and for nothing else in those files.
