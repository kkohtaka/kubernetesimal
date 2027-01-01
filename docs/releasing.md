# Releasing

A release is a version of the operator that users can install: a container image, the manifests that install it, a
Git tag, and a GitHub release with the notes of that version. [ADR 0002](adr/0002-releases.md) records why releases
look the way they do.

The changelog is built with [Changie](https://changie.dev) from one small file per change. Whoever makes a change
writes down what it means for users while they still know. Releasing only collects what was written.

## Describing a change

A pull request that changes what users get adds a change file:

```bash
make change KIND=Fixed BODY="The OTLP gRPC collector address from the configuration file is no longer ignored."
```

This writes a file to `.changes/unreleased`. Commit it with the change.

| Kind | Use it when | Raises |
|---|---|---|
| `Added` | Users can do something they could not do before. | minor |
| `Changed` | Something users rely on behaves differently. | minor |
| `Deprecated` | Something still works but is going to be removed. | minor |
| `Removed` | Something users could rely on is gone. | minor |
| `Fixed` | Something did not work as specified and now does. | patch |
| `Security` | A vulnerability is closed. | patch |

While the version is below 1.0.0, the API is unstable and incompatible changes raise the minor version. From 1.0.0
on, `Changed` and `Removed` have to raise the major version, which is a change to `.changie.yaml`.

Write the body for someone who uses the operator, not for someone who reads its code. Say what is different for
them, in one or two full sentences. If they have to do something when upgrading, say what. An incompatible change to
the API is also recorded in [`api-breaking-changes.md`](api-breaking-changes.md).

### When a change file is needed

`make change-check` fails a pull request that touches the operator's code, its API, or its deployment manifests
without adding a change file. Tests, generated code, tooling, documentation, and dependency updates need none.

Some changes to those paths change nothing for users, a refactoring for example. Do not write a change file that
says so. The owner exempts such a pull request by putting the `skip-changelog` label on it.

## Making a release

1. **Prepare.** Run the `release-prepare` workflow from the Actions tab. Leave the version at `auto` to derive it
   from the kinds of the unreleased changes, or give one, such as `v0.2.0`. The first release is `v0.1.0` whatever
   the kinds are. The workflow
   collects the change files into `.changes/<version>.md`, updates `CHANGELOG.md`, and pushes the result to the
   branch `release/<version>`.
2. **Review.** Open the pull request with the link from the workflow summary. It shows exactly what the release
   notes are going to say. Fix the wording on the branch if needed, and add what the notes say about
   [the upgrade](#what-the-notes-say-about-the-upgrade).

   On the same branch, add the row of the release to [Tested versions](user/tested-versions.md): a copy of the row
   "Unreleased" under the version, linked to its release, and checked against the files that the page names. The
   row "Unreleased" stays above it.
3. **Publish.** Merge the pull request. The `release` workflow notices the new version on the main branch, publishes
   the image as `ghcr.io/kkohtaka/kubernetesimal/kubernetesimal:<version>` and as `latest`, and creates the tag and
   the GitHub release with `install.yaml` attached.

   The tag is pushed with the release deploy key, the only deploy key of the repository. The tag ruleset lets only
   the owner and deploy keys create a `v*` tag, so an agent cannot create one by mistake. The private key is the
   secret `RELEASE_DEPLOY_KEY` of the environment `release`, which only the main branch can use. Tags cannot be moved,
   and releases are immutable once published.
4. **Move the previous release.** Once the release is published, a pull request makes it the release that the tests
   upgrade from, as [Moving the previous release](#moving-the-previous-release) says.

The same preparation works from a checkout, which is how an agent does it:

```bash
make release-prepare VERSION=auto
```

Commit the result on a branch and open a pull request.

The pull request is opened by a person or an agent rather than by the workflow, because pull requests that a
workflow opens with the repository's own token do not trigger CI.

### What the notes say about the upgrade

Users upgrade the operator under running clusters, and the
[specification of upgrades](specs/upgrade/spec.md#what-a-release-records) asks the notes of every release to say, in
the words of a user, what the upgrade from the previous release does to such a cluster:

- which Pods of the control plane (the API server, the controller manager, the scheduler) and which add-ons
  (kube-proxy, CoreDNS, the agents of the tunnel, Cilium) the upgrade replaces, or that it replaces none;
- what is left behind and can be deleted by hand, such as a Secret that the release no longer writes;
- which changes reach a cluster only when its machines are replaced, by a change of the user that replaces the members
  of etcd or the nodes of a pool;
- whether certificates are replaced at once, because the release changes a validity;
- what a user has to do before or after the upgrade.

A release that replaces the Cilium agents also says what the specification lists below UPG-050: that a
NetworkPolicy that is created or changed during the upgrade is enforced late on the node whose agent is being
replaced, and, when the version of Cilium changes, what that means for the CustomResourceDefinitions of `cilium.io`,
the permissions of Cilium, and the CiliumNetworkPolicies of users.

The record [What an upgrade of the operator does to a cluster](upgrade-effects.md) lists the first four points for
the build of the release, in its section "Unreleased": a test fails a pull request that changes what an upgrade does
without changing the record. Write the notes from that section, and check the change files against it.

The authors of the changes have written these points into their change files. Collect them into a section
`### Upgrading` at the end of `.changes/<version>.md` on the branch of the release, say there that upgrades are
guaranteed from the latest patch release of the previous minor release, one minor release at a time, and link the
section [Upgrade the operator](user/installation.md#upgrade-the-operator) of the installation page. Then build
`CHANGELOG.md` again from the version files, with `bin/changie-<changie version>/changie merge` (`make changie`
downloads it). Do not edit `CHANGELOG.md` by hand.

### Moving the previous release

The previous release is the release that the tests of upgrades start from: `TestOperatorUpgrade` in `test/e2e`, and
the stored objects of `test/envtest/upgrade`. `test/previous-release` pins it in one line, and it moves to every
release once that release is published, in one pull request after the release:

1. Replace the line of `test/previous-release` with the new version and the SHA-256 checksums that its comment names:

   ```bash
   VERSION=v0.3.0   # the release just published
   curl -sL "https://github.com/kkohtaka/kubernetesimal/releases/download/${VERSION}/install.yaml" | sha256sum
   docker buildx imagetools inspect "ghcr.io/kkohtaka/kubernetesimal/kubernetesimal:${VERSION}" --format '{{.Manifest.Digest}}'
   git fetch --tags && git show "${VERSION}:config/samples/kubernetesimal_v1alpha1_cluster.yaml" | sha256sum
   ```

   The first is `install.yaml=sha256:<sum>`, the second `image=<digest>`, and the third `cluster-sample=sha256:<sum>`.
2. Move the stored objects to the new release, as
   [the README of `test/envtest/upgrade`](../test/envtest/upgrade/README.md#moving-the-test-data-to-the-next-release)
   says: run `test/envtest/upgrade/generate.sh`, delete `testdata/<earlier version>/`, and commit
   `testdata/<version>/` with the change of `test/previous-release`.
3. Close the section of the release in [`upgrade-effects.md`](upgrade-effects.md): rename the heading
   `## Unreleased` to `## <version>`, and say below it that it is the upgrade from the release before to that
   version. Above it, start a new section `## Unreleased`, for the upgrade from the new release to the build of
   `main`, with the five lists of the section before and the line `None.` in each. The test of the record reads only
   the section `## Unreleased`, so it compares the new stored objects with the empty lists.
4. Run the tests of the package `test/envtest/upgrade`, and let the pull request run `TestOperatorUpgrade`. Until
   steps 1 to 3 are done, they fail and say what is missing.

The pull request changes tests and the record only, and needs no change file.

### If publishing fails

The `release` workflow skips a version that already has a GitHub release, reuses a tag that a failed run left
behind when it points at the same commit, and publishes the image before it creates either. Running it again after a failure is therefore safe: re-run the failed run from the Actions tab. If main has moved on and the leftover tag points at an older commit, the workflow fails instead of
releasing the old commit with a manifest and an image built from the new one; the owner deletes the tag (only the
owner can) and the next run tags the current commit.

## Installing a release

```bash
kubectl apply -f https://github.com/kkohtaka/kubernetesimal/releases/download/<version>/install.yaml
```

The manifests need [KubeVirt](https://kubevirt.io) for the virtual machines, and nothing else.
