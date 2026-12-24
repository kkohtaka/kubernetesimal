# 0014. How the node image is built, tested, signed, and published

- Status: proposed
- Date: 2026-12-24

## Context

[ADR 0009](0009-os-images-of-the-virtual-machines.md) decided that a workflow of this repository builds the reference
node image weekly, signs it, and publishes it as a containerDisk to `ghcr.io`, one image per supported minor version
of Kubernetes. It took the details from the investigation on #471 as a starting point and left them to the design of
M4: the name and the tags of the image, keyless signing and a build provenance attestation, a rebuild when the digest
of the base changes, publishing only after the end-to-end tests, the installation as one script, and the pin of the
base in a file that Dependabot reads. It also left open whether Dependabot refreshes a digest under an unchanged tag.

Since then:

- [#476](https://github.com/kkohtaka/kubernetesimal/issues/476) measured the build on hosted runners, and the owner
  chose Packer. A build took about 2 minutes, a push about 1 minute, and the image is about 1 GiB as a compressed
  qcow2 file. Pulling and booting it from its containerDisk on the cluster of the end-to-end tests took 45 to 55 s.
- [#520](https://github.com/kkohtaka/kubernetesimal/issues/520) added the installation script
  (`hack/nodeimage/install.sh`), the Packer template, `hack/nodeimage/check.sh`, which boots a built disk under QEMU
  and checks the contract of a node image as far as one machine shows it, and `make node-image`. The base is pinned
  by digest in `hack/nodeimage/build.sh`, where Dependabot does not read it.
- Decision D16 of [#495](https://github.com/kkohtaka/kubernetesimal/issues/495) keeps the exact match of NP-020: the
  kubelet and kubeadm of a node have the Kubernetes version of the control plane. The tag of the image carries the
  full Kubernetes version, and the end-to-end tests create the control plane at the version of the image.
- The node pools themselves do not exist yet. The end-to-end test that a node pool boots from the published image and
  joins (NP-010 in the [plan of node pools](../specs/nodepool/plan.md)) comes with them.

The workflow lives under `.github/`, a guardrail, so the owner commits it. This record decides what it does.

## Options

### Where the base is pinned, and how a new base arrives

1. **A Dockerfile that only names the base, read by Dependabot's `docker` ecosystem**, as
   `hack/e2e/boot-image/Dockerfile` already does for the etcd tests. Dependabot proposes a new tag, and a new digest
   under the same tag. No workflow of our own. It depends on Dependabot refreshing a digest under an unchanged tag.
2. **A scheduled workflow that compares the digest of the tag with the pin and opens an issue or a pull request.**
   Independent of Dependabot, but one more workflow with write permissions, and a pull request that a workflow opens
   with `GITHUB_TOKEN` runs no checks.
3. **Follow the tag at build time, without a pin.** Every weekly build takes the newest base. Nothing reviews the
   change of the base, and a build cannot be repeated.

Dependabot does refresh a digest under an unchanged tag: it updates a reference of the form `<tag>@sha256:<digest>`
to the digest that the tag points to now, and titles such a pull request "Bump ubuntu from `<old>` to `<new>`". It
does not add a digest to a reference that has none
([Chainguard's documentation of Dependabot and digests](https://edu.chainguard.dev/chainguard/containers/staying-secure/updating-images/dependabot/)).
`quay.io/containerdisks` publishes only the LTS releases of Ubuntu under plain version tags (`20.04`, `22.04`,
`24.04`, `26.04`); its other tags carry a build suffix, which Dependabot does not mix with plain ones. So the pin
`ubuntu:26.04@sha256:...` gets a pull request for each republished 26.04, and one for the next LTS release.

### The same pin as the etcd tests, or one of its own

1. **One pin for both**, `hack/e2e/boot-image/Dockerfile`. ADR 0009 gives both the same base. One pull request
   changes both, and the end-to-end tests of etcd run on it.
2. **A pin of its own**, `hack/nodeimage/base/Dockerfile`. ADR 0009 also makes them separate artifacts, so that each
   moves when it needs to. The pull request for the node image runs the build and the check of the node image, which
   the pull request for the etcd boot image does not.

### How a candidate gets from the build to the tests, and then to its name

1. **Push the candidate to a repository of its own, `node-image-candidate`, test it by digest, and copy it to
   `node-image` unchanged.** Copying a manifest keeps its digest, so the published digest is the tested one. No image
   under the name that users read is untested. Candidates accumulate in the candidate repository.
2. **Push the candidate untagged to `node-image`, and tag it after the tests.** The same guarantee and no second
   repository, but an untested image is pullable under the name of the published one.
3. **Hand the image to the test job as a workflow artifact, and push after the tests.** Nothing untested is in a
   registry, but the digest is computed at the push, after the tests, so the tests did not see the digest that is
   published.

### What "the end-to-end tests" are before node pools exist

1. **Wait with publishing until the end-to-end tests of node pools exist.** Nothing could use an image before then
   anyway, but the end-to-end test of NP-010 needs a published image to start from.
2. **Boot the candidate from its containerDisk under KubeVirt on the cluster of the end-to-end tests, as a node pool
   will, and run the checks of `check.sh` in it; add the end-to-end tests of node pools to the same job when they
   exist.** Tests now what can be tested now: the image boots under KubeVirt, cloud-init creates the login user, the
   SSH host keys are those that cloud-init got, and the guest meets the contract.
3. **Run the whole end-to-end suite.** It does not use the node image yet, so it adds half an hour and tests nothing
   about the image.

### Which Kubernetes versions are built

1. **A file that lists one full Kubernetes version per supported minor version**, `hack/nodeimage/versions`, which
   moves with the version of the control plane of the end-to-end tests (D16).
2. **The newest patch release of each minor version, looked up at build time.** Always current, but the tests create
   the control plane at a fixed version, so the image and the tests would differ after every patch release.

## Decision

### The base

The base is pinned in `hack/nodeimage/base/Dockerfile`, a file of its own that nothing builds:
`FROM quay.io/containerdisks/ubuntu:26.04@sha256:<digest>`. `hack/nodeimage/build.sh` reads its default base from
there. Dependabot's configuration gets a `docker` entry for `/hack/nodeimage/base`, like the one for
`/hack/e2e/boot-image`. GitHub lets the configuration of Dependabot be changed only on the default branch, so the
entry comes in a pull request of its own right after the one that adds the workflow; until then, nothing proposes a
new base. Dependabot refreshes the digest under the unchanged tag, so no scheduled digest watcher is
added. If it turns out not to propose a republished 26.04, the watcher of option 2 is added then.

A new base arrives as a pull request from Dependabot. It runs the workflow of the node image, which builds every
listed version and checks each with `check.sh`, without publishing. The owner merges it, as for every other update
([ADR 0013](0013-kubernetes-minor-versions-outside-dependabot.md)), and the merge starts a build that publishes.

### Versions

`hack/nodeimage/versions` lists the full Kubernetes versions to build, one line per supported minor version, today
`v1.37.0`. A version is the one the end-to-end tests create the control plane at for that minor version. It changes
with that version, by hand, in the issue that moves the clusters to a new version
([Upgrading Kubernetes](../upgrading-kubernetes.md)). A minor version is removed when the operator no longer supports
it. `make node-image` builds the last line by default.

### Name and tags

```text
ghcr.io/kkohtaka/kubernetesimal/node-image:<full Kubernetes version>-<build date in UTC, YYYYMMDD>
```

for example `ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261227`. Users reference it by digest (NP-002).
There is no moving tag such as `v1.37` or `latest`: ADR 0009 says that nothing follows a moving tag, and a
moving tag would invite exactly that. A tag is never moved: the publication refuses a tag that exists already with
another digest, and the run fails. A second build on the same day therefore publishes nothing; the next build
publishes under the date of its own day.

Candidates are pushed to `ghcr.io/kkohtaka/kubernetesimal/node-image-candidate`, tagged
`<version>-<date>-<run ID>-<attempt>`, and are not meant to be used.

### The workflow

One workflow, `node-image`, runs:

- every week, on Sunday, and when dispatched by hand: it builds, tests, and publishes;
- on a push to `main` that changes `hack/nodeimage/`: it builds, tests, and publishes, so that a merged new base or a
  changed installation is published without waiting for the week to end;
- on a pull request that changes `hack/nodeimage/` or the workflow: it builds and checks, and publishes nothing.

It publishes only from `main`. Its jobs:

1. **Build**, once per listed version, on a runner with KVM: `hack/nodeimage/build.sh` runs Packer and `check.sh`,
   and, except on a pull request, pushes the candidate and records its reference by digest.
2. **Test**, once per version, on a fresh runner: creates the cluster of the end-to-end tests with
   `hack/e2e/cluster.sh`, and runs `hack/nodeimage/kubevirt-check.sh` on the candidate by digest. That script boots
   the candidate as a KubeVirt virtual machine from its containerDisk, gives it a login user and Ed25519 host keys
   through cloud-init as the operator does, logs in from a Pod accepting only those host keys, and runs the checks of
   `check.sh` (shared as `hack/nodeimage/guest-check.sh`). When the end-to-end tests of node pools exist, this job
   also runs them with the candidate, and creates the control plane at the version of the image (D16).
3. **Publish**, for every version whose test passed: `hack/nodeimage/publish.sh` copies the candidate to its
   published tag with its digest unchanged; then cosign signs the digest keylessly with the OIDC token of the
   workflow, and `actions/attest` adds a SLSA build provenance attestation, stored with the image in the registry and
   in the attestations of the repository. A version whose build or test failed is not published, and the others
   still are. The job summary lists each published reference with its digest.

Only the publish job can write packages and get an OIDC token. A failed scheduled run is reported by GitHub to whoever
last changed its schedule.

### Verifying an image

```sh
cosign verify ghcr.io/kkohtaka/kubernetesimal/node-image@sha256:<digest> \
  --certificate-identity-regexp '^https://github.com/kkohtaka/kubernetesimal/\.github/workflows/node-image\.yaml@refs/heads/main$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/kkohtaka/kubernetesimal/node-image@sha256:<digest> --repo kkohtaka/kubernetesimal
```

Verifying it in a cluster is a policy of the management cluster, which ADR 0009 leaves out.

### The probe

The workflow `node-image-probe` and its files under `hack/e2e/` served #476 and are removed.

## Consequences

- A new base, a new version, or a changed installation is built and checked in its pull request, and published
  within minutes of its merge. Otherwise the image is rebuilt weekly with the current packages of Ubuntu and the
  pinned versions of the kubelet and kubeadm.
- The weekly image changes even when the base and the versions do not, because the archive of Ubuntu does. Each
  build is a new tag and a new digest. Nothing rolls a node pool by itself: users change the reference.
- Patch releases of Kubernetes reach the image only when the version of the end-to-end tests changes, by hand. That
  is the price of D16.
- The candidate repository grows by about 1 GiB a build. It can be pruned; nothing references a candidate after its
  run.
- On a pull request from Dependabot, the image is built and checked under QEMU, but not booted under KubeVirt,
  because such a pull request cannot push a candidate. The boot under KubeVirt runs after the merge, before the
  image is published.
- Until node pools exist, "tested" means booted under KubeVirt and checked against the contract, not joined to a
  cluster. The end-to-end tests of node pools close that gap when they are added to the test job.
- The packages `node-image` and `node-image-candidate` are created by the first run. Their visibility is a setting of
  the owner: `node-image` has to be public for users to pull it without credentials.
- Dependabot's configuration gets one more `docker` entry, in a pull request of its own after the workflow, and the
  repository one more scheduled workflow, both changed only on the owner's request.
