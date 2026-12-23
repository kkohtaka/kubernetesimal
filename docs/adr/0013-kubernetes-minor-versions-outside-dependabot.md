# 0013. New Kubernetes minor versions are not left to Dependabot

- Status: accepted
- Date: 2026-12-23

## Context

[ADR 0008](0008-dependency-updates-after-the-planned-update.md) grouped the modules that only move together, removed
every `ignore` rule, and expected each pull request from Dependabot to pass CI. A pull request that fails was to be
fixed like any other.

The first new Kubernetes minor version since then showed where that does not hold. On 2026-12-21 Dependabot proposed
`k8s.io/api`, `k8s.io/apiextensions-apiserver`, `k8s.io/apimachinery`, and `k8s.io/client-go` v0.38.0
([#488](https://github.com/kkohtaka/kubernetesimal/pull/488)). Nothing compiles with them:

- `k8s.io/apimachinery` v0.38 uses `sigs.k8s.io/structured-merge-diff/v7`. controller-runtime v0.25.3, the latest
  release, uses `v6`, and so do the apply configurations that controller-gen v0.23.0 generates under
  `api/v1alpha1/applyconfiguration`.
- The tests, the linters, the vulnerability check, and the build of the image for the end-to-end tests therefore
  fail with the same type errors.
- No controller-runtime release for Kubernetes 1.38 exists yet. The `kubernetes` group contains controller-runtime,
  but Dependabot can only group what has been released.

So the pull request cannot be fixed by anybody until controller-runtime and controller-tools follow, which took about
a week after each of the last two Kubernetes releases. When they have, the update is still more than Dependabot can
do: the tool versions in the `Makefile` change, the generated code is regenerated, and the pull request needs a
change file and a review, neither of which a pull request from Dependabot gets.

It also has a cost while it is open. Dependabot proposes the latest version, so as long as v0.38.0 is what it
proposes, patch releases of v0.37 are not proposed.

The Kubernetes version appears in a second, independent place: the kind cluster of the end-to-end tests and the
clusters that the operator manages. client-go works with an API server one minor version away, so those do not have
to move with the libraries. They are pinned in scripts and workflows that Dependabot does not read, so no update
of them is proposed by anything.

The owner asked for this change on 2026-12-23.

## Options

1. **Keep ADR 0008 as it is.** No change. Every Kubernetes release leaves a pull request that fails for a week or
   more and cannot be fixed, and holds back the patch releases meanwhile.
2. **Ignore minor and major updates of the four Kubernetes libraries, keep controller-runtime, and write the update
   down as a checklist.** Patch releases keep coming. Dependabot's pull request for a new minor version of
   controller-runtime arrives when the update has become possible, and serves as the signal. Needs `ignore` rules
   again, and relies on Dependabot proposing controller-runtime although the libraries it requires are ignored.
3. **Ignore minor and major updates of controller-runtime as well.** No failing pull request at all. Nobody is told
   that a new minor version exists.
4. **Option 3, and a scheduled workflow that opens an issue when controller-runtime has a release for a newer
   minor version.** A reliable signal that does not depend on how Dependabot resolves versions. Costs a workflow
   with permission to write issues, which has to be maintained.
5. **Split the group by update type, without `ignore` rules.** Dependabot still picks the latest version, so the
   patch releases stay held back.

## Decision

Option 2. It adds no machinery, and the one thing it relies on is observed with the next release of
controller-runtime. If the signal does not come, option 4 is the next step.

This record replaces ADR 0008 and states the rules in full.

### Pull requests from Dependabot

| Update | Rule |
|---|---|
| GitHub Actions | Merge when CI passes. For a new major version, read the release notes for changed inputs first. |
| A Go module that moves on its own | Merge when CI passes. |
| A family of modules that move together | Proposed as one pull request per family. Merge when CI passes. |
| A new minor or major version of the Kubernetes libraries | Not left to Dependabot. Done by hand, see below. |
| The `golang` builder image | Whoever merges it adds the matching `go` line of `go.mod` to the same pull request first. |

The families are groups in `.github/dependabot.yaml`:

| Group | Modules |
|---|---|
| `kubernetes` | `k8s.io/*`, `sigs.k8s.io/controller-runtime`, `kubevirt.io/*` |
| `opentelemetry` | `go.opentelemetry.io/*` |
| `ginkgo-gomega` | `github.com/onsi/*` |
| `etcd` | `go.etcd.io/etcd/*` |

`ignore` rules keep the minor and major updates of `k8s.io/api`, `k8s.io/apiextensions-apiserver`,
`k8s.io/apimachinery`, and `k8s.io/client-go` away from Dependabot. These four are versioned with Kubernetes: v0.38
is Kubernetes 1.38. Their patch releases are still proposed, in the `kubernetes` group. The rules ignore by update
type, and groups apply to version updates only, so security updates are unaffected by both.

The Go version changes only through the update of the `golang` image, patch releases of Go included. Dependabot
changes the `Dockerfile` alone, so a person or an agent adds the `go` line of `go.mod` to that pull request, and the
tests and the image keep using one version of Go.

Dependabot checks weekly, and proposes the updates of GitHub Actions as one pull request.

A pull request from Dependabot that fails CI is fixed like any other failing pull request, with one exception: the
pull request for a new minor version of controller-runtime is left alone and replaced, as described next.

Nothing is merged automatically. The owner merges the pull requests from Dependabot. They get no review by an agent,
because they cannot read secrets; the skipped review counts as passed, as
[ADR 0005](0005-merge-readiness-from-the-pull-request.md) says.

### New Kubernetes minor versions

[Upgrading Kubernetes](../upgrading-kubernetes.md) is the checklist. In short:

- The update has two parts with an issue each: the libraries with their tools and generated code, and the
  Kubernetes version of the end-to-end cluster and of the managed clusters. Each is one ordinary pull request, with
  a change file where users are affected, and reviewed like any other.
- The libraries start when controller-runtime and controller-tools have a release for the new minor version.
  Dependabot's pull request for controller-runtime is the signal. It is neither fixed nor closed by hand: Dependabot
  closes it when `main` has the new version.
- The clusters start when kind has a node image for the new minor version.

### Alerts

- The vulnerability check fails the build.
- The vulnerability check also runs every week on `main`, in a workflow of its own that runs nothing else, so that a
  vulnerability published for a dependency that nobody changed is found without waiting for the next pull request.
  GitHub reports a failed scheduled run to whoever last changed its schedule.
- Dependabot security updates are meant to be turned on. They are a repository setting, not part of the
  configuration file. Turning them on is the owner's call. Until then, a reachable vulnerability is found by the
  vulnerability check and fixed by hand or with the next weekly update.
- A vulnerability that `make vuln-check` reports as reachable is fixed within a week if its severity is critical or
  high, and with the next regular update otherwise. The fix comes with a change file of the kind `Security` and is
  followed by a patch release. Dependabot cannot write the change file, so a person or an agent adds it to the pull
  request, or makes the fix in a pull request of their own.
- An alert for code that is not reachable needs no action of its own. Merging the update closes it.
- An alert is dismissed only when no fixed version exists, with the reason recorded on the alert.

## Consequences

- #488 is not fixed. With the `ignore` rules in place Dependabot is expected to close it on its next run. The update
  to 1.38 is tracked in [#552](https://github.com/kkohtaka/kubernetesimal/issues/552) and
  [#553](https://github.com/kkohtaka/kubernetesimal/issues/553).
- Patch releases of the Kubernetes libraries are proposed again while a newer minor version exists.
- Between the release of the Kubernetes libraries and the release of controller-runtime, nothing announces the new
  minor version. Nothing could be done in that time anyway.
- Whether Dependabot proposes controller-runtime v0.26 while the libraries it requires are ignored is not verified.
  If it does not, nobody is told, and the scheduled workflow of option 4 is added. Until that is known, whoever
  works on #552 checks the releases of controller-runtime by hand.
- The exit criterion of M0, "Dependabot pull requests pass CI without manual work", has a second deliberate
  exception next to the `golang` image: the pull request for a new minor version of controller-runtime.
- An update that needs a newer Kubernetes library than the ignored range allows, for example a KubeVirt release
  built against the next minor version, can fail or not be proposed. It then waits for the upgrade.
- A family that is not grouped yet comes as one pull request per module, and those can fail CI one by one. It is
  then added as a group.
- The release workflows do not run on pull requests. An update of an action that only they use, such as
  `docker/login-action`, is first exercised by the next release.
- Security fixes cost manual work: the change file and the patch release. That is deliberate, for the same reason
  as in [ADR 0002](0002-releases.md): what a release means for users is stated by someone, not derived.
