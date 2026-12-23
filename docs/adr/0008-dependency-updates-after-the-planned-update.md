# 0008. Dependency updates and vulnerability alerts after the planned update

- Status: superseded by 0013
- Date: 2026-12-19

## Context

[ADR 0004](0004-dependency-updates-and-vulnerability-alerts.md) decided what happens to Dependabot's pull requests
and alerts while the dependencies were far behind. It kept the updates that could not pass CI one at a time away
from Dependabot with `ignore` rules in `.github/dependabot.yaml`: the families of modules that only move together,
the modules that needed a newer Go, and the `golang` builder image. It left the alerts to the planned update, and
listed what was to change once that update was done.

The planned update is done ([#287](https://github.com/kkohtaka/kubernetesimal/issues/287)). The modules and Go are
current, controller-gen builds with the current Go, and `make vuln-check` finds nothing. What ADR 0004 described as
the meantime is over:

- The `ignore` rules are removed, and the families are grouped instead
  ([#418](https://github.com/kkohtaka/kubernetesimal/pull/418)). The etcd client modules, `go.etcd.io/etcd/api/v3`
  and `go.etcd.io/etcd/client/v3`, are released together and are grouped as a fourth family
  ([#419](https://github.com/kkohtaka/kubernetesimal/pull/419)).
- The owner decided on #287 how the Go version changes from now on: through Dependabot's update of the `golang`
  image, with the matching `go` line of `go.mod` in the same pull request, patch releases of Go included.
- The vulnerability check fails the build, and also runs every week on `main`.

ADR 0004 no longer describes the rules that hold, and [the README](README.md) does not allow an accepted record to
be edited. This record replaces it and states the rules in full.

Two facts from ADR 0004 still shape the rules. The Go version is written in `go.mod` and in the builder image of the
`Dockerfile`, and the CI jobs take it from `go.mod`; Dependabot only updates the image. And Dependabot pull requests
cannot read secrets, so the review by an agent does not run on them, and they cannot contain a change file.

## Options

1. **Let Dependabot propose every module on its own.** No groups to maintain. The families come back as one pull
   request per module, and those fail CI one at a time, as they did before ADR 0004.
2. **Group the families, let Dependabot propose the `golang` image, and add the `go.mod` line by hand.** Each
   family is one pull request that can pass CI. The update of Go costs one manual step, in a pull request that
   Dependabot opens.
3. **Keep the Go version away from Dependabot, as ADR 0004 did, and change `go.mod` and the `Dockerfile` by hand
   in a pull request of their own.** No pull request with a mismatched Go version is ever opened, but nobody is told
   when a new release of Go, a patch release in particular, comes out.
4. **Merge Dependabot pull requests automatically when CI passes.** Saves a click per pull request. In this project
   the owner's merge is the approval, and Dependabot pull requests get no review by an agent.

## Decision

Option 2.

### Pull requests from Dependabot

| Update | Rule |
|---|---|
| GitHub Actions | Merge when CI passes. For a new major version, read the release notes for changed inputs first. |
| A Go module that moves on its own | Merge when CI passes. |
| A family of modules that move together | Proposed as one pull request per family. Merge when CI passes. |
| The `golang` builder image | Whoever merges it adds the matching `go` line of `go.mod` to the same pull request first. |

The families are groups in `.github/dependabot.yaml`:

| Group | Modules |
|---|---|
| `kubernetes` | `k8s.io/*`, `sigs.k8s.io/controller-runtime`, `kubevirt.io/*` |
| `opentelemetry` | `go.opentelemetry.io/*` |
| `ginkgo-gomega` | `github.com/onsi/*` |
| `etcd` | `go.etcd.io/etcd/*` |

Groups apply to version updates only, which leaves security updates unaffected. There are no `ignore` rules.

The Go version changes only through the update of the `golang` image, patch releases of Go included. Dependabot
changes the `Dockerfile` alone, so a person or an agent adds the `go` line of `go.mod` to that pull request, and the
tests and the image keep using one version of Go.

Dependabot checks weekly, and proposes the updates of GitHub Actions as one pull request.

A pull request from Dependabot that fails CI is fixed like any other failing pull request.

Nothing is merged automatically. The owner merges the pull requests from Dependabot. They get no review by an agent,
because they cannot read secrets; the skipped review counts as passed, as
[ADR 0005](0005-merge-readiness-from-the-pull-request.md) says.

### Alerts

- The vulnerability check fails the build.
- The vulnerability check also runs every week on `main`, in a workflow of its own that runs nothing else, so that a
  vulnerability published for a dependency that nobody changed is found without waiting for the next pull request.
  GitHub reports a failed scheduled run to whoever last changed its schedule.
- Dependabot security updates are meant to be turned on. They are a repository setting, not part of the
  configuration file, and on 2026-12-19 they are still off. Turning them on is the owner's call. Until then, a
  reachable vulnerability is found by the vulnerability check and fixed by hand or with the next weekly update.
- A vulnerability that `make vuln-check` reports as reachable is fixed within a week if its severity is critical or
  high, and with the next regular update otherwise. The fix comes with a change file of the kind `Security` and is
  followed by a patch release. Dependabot cannot write the change file, so a person or an agent adds it to the pull
  request, or makes the fix in a pull request of their own.
- An alert for code that is not reachable needs no action of its own. Merging the update closes it.
- An alert is dismissed only when no fixed version exists, with the reason recorded on the alert.

## Consequences

- Dependabot opens a few pull requests per week, and each of them is expected to pass CI.
- The exit criterion of M0, "Dependabot pull requests pass CI without manual work", reads against all updates, since
  the `ignore` rules are gone. The update of the `golang` image is the one deliberate exception: it needs the
  `go.mod` line added by hand.
- A family that is not grouped yet comes as one pull request per module, and those can fail CI one by one. It is
  then added as a group, as the etcd modules were.
- The release workflows do not run on pull requests. An update of an action that only they use, such as
  `docker/login-action`, is first exercised by the next release.
- Security fixes cost manual work: the change file and the patch release. That is deliberate, for the same reason
  as in [ADR 0002](0002-releases.md): what a release means for users is stated by someone, not derived.
