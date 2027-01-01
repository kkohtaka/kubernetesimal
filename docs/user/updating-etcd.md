# Updating the version of etcd

This page says how to move the etcd cluster of a cluster that the operator built to a newer version of etcd, such as
from `3.6.18` to `3.7.5`: what to check before, what you change, in which order it goes with a Kubernetes upgrade and
an upgrade of the operator, what is rejected, and how to see that the update is over. It describes the operator on
the `main` branch. [Updating the version of etcd](concepts.md#updating-the-version-of-etcd) in Concepts explains the
rules and the conditions in more detail, and the
[specification of etcd clusters](../specs/etcd/spec.md#updating-the-minor-version) states them as requirements
(ETCD-201 to ETCD-212).

An update of etcd is neither an upgrade of the operator nor a Kubernetes upgrade. Each of the three is a step of its
own, and none of them starts another: an upgrade of the operator changes the etcd version of no cluster, and a
Kubernetes upgrade does not touch etcd.

## What is tested

The end-to-end test `TestEtcdMinorUpgrade` creates a `Cluster` from the
[sample](../../config/samples/kubernetesimal_v1alpha1_cluster.yaml) with three etcd members at `3.6.18`, writes data,
and changes `spec.etcd.version` to `3.7.5`. It changes the version back to `3.6.18` in the middle of the update, then
to `3.7.5` again, and checks that every member is new and runs `3.7.5`, that the data is kept, and that no request to
the API server failed other than the one that the update may fail. Then it runs the smoke subset of the conformance
tests. It runs every week in the workflow `e2e-etcd-minor-upgrade`. The update from `3.5.37` to `3.6.18` was tested
once by hand. [Tested versions](tested-versions.md) lists the versions of etcd that each release was tested with.

## Before you update

1. **Check that the cluster is settled.** `Ready` of the `Cluster` object is `True`, or, without a `Cluster` object,
   `Ready` of the `Etcd` object is `True`, and no members or nodes are being replaced:

   ```sh
   kubectl get clusters,etcds -n <namespace>
   ```

2. **Change nothing else at the same time.** Do not upgrade the Kubernetes version of the cluster and do not upgrade
   the operator until the update of etcd is over, and do not start the update while one of them is in progress.
   Nothing stops or orders such changes, and they are not supported together. [The order](#the-order) says which
   comes first.
3. **Update to the latest patch version first.** An update goes one minor version at a time, and every member has to
   run at least `3.5.32` before `3.6`, and at least `3.6.11` before `3.7`, as the upgrade guides of etcd ask. A
   change of the patch version is an update of its own: wait until it is over.
4. **Check that the Kubernetes version of the cluster supports the new version of etcd**, and the Kubernetes version
   that you upgrade to next, if you plan one. The API server of the cluster talks to etcd, and nothing checks that
   the two fit. The tests run `v1.36.8` and `v1.37.0` on etcd `3.7.5`.
5. **Check that the new version is one that the operator supports.** `spec.version` accepts the versions that the
   [API reference](api-reference.md#etcdspec) lists. A newer patch version comes with a newer release of the operator.
6. **Check the management cluster.** The update adds one new member before it removes an old one, so the management
   cluster needs room for one more virtual machine of the size of the members while it runs. A new member that cannot
   be scheduled waits, and nothing is removed for it; see
   [The virtual machine of an etcd member cannot be scheduled](troubleshooting.md#the-virtual-machine-of-an-etcd-member-cannot-be-scheduled-memberunschedulable).

The operator takes no backup before an update, and once an update to the next minor version is over it cannot be
taken back (see [Going back](#going-back)).

## Update

With a `Cluster` object, change `spec.etcd.version`:

```sh
kubectl -n <namespace> patch cluster <name> --type merge -p '{"spec": {"etcd": {"version": "3.7.5"}}}'
```

With an `Etcd` object of your own, change `spec.version`:

```sh
kubectl -n <namespace> patch etcd <name> --type merge -p '{"spec": {"version": "3.7.5"}}'
```

Or change the version in your manifest and apply it. A change that is not allowed is rejected in the answer, as
[What is rejected](#what-is-rejected) says.

The operator replaces the members one at a time, as for any change that replaces every member: it adds a new member
of the new version as a learner, promotes it once it has caught up, and then removes an old member. The cluster never
has fewer ready members than `spec.replicas` because of the update. In `TestEtcdMinorUpgrade` the update of three
members from `3.6.18` to `3.7.5` took three to seven minutes. etcd raises its cluster version to the new minor version
once the last old member is gone.

In a cluster of three or more members, a request to the API server that writes can fail with a server error once
while the members are replaced, in the moment in which the leadership of etcd moves to a new member. A write that
failed can have been applied all the same. Reads do not fail. See
[A write fails while a member of etcd is removed](troubleshooting.md#a-write-fails-while-a-member-of-etcd-is-removed).

## The order

An update of etcd, a Kubernetes upgrade, and an upgrade of the operator are separate steps. Do one at a time, and wait
until each is over before you start the next:

1. **The operator first.** A newer release can support newer versions of etcd, and with a release up to and
   including v0.2.0 writes to the API server can fail at the removal of every member, not only once in an update.
   Upgrade the operator as [Upgrade the operator](installation.md#upgrade-the-operator) says, and wait until the
   upgrade is over.
2. **Then etcd and Kubernetes, in the order that their versions need.** The etcd cluster has to run a version that
   the Kubernetes version of the cluster supports throughout. When the next Kubernetes version needs a newer etcd,
   update etcd first, to a version that both Kubernetes versions support. When only the next Kubernetes version
   supports the etcd version that you want, upgrade Kubernetes first, as
   [Upgrading the Kubernetes version of a cluster](upgrading-kubernetes.md) says. When both versions support it, the
   order does not matter.

## See that the update is over

With a `Cluster` object, the update is over when `EtcdVersionUpToDate` is `True` for the generation of your change.
`status.etcdVersion` is then the new version:

```sh
kubectl -n <namespace> wait cluster/<name> --for=condition=EtcdVersionUpToDate --timeout=30m
```

With an `Etcd` object of your own, it is over when `VersionUpToDate` is `True` for the generation of your change, and
`status.version` is then the new version:

```sh
kubectl -n <namespace> wait etcd/<name> --for=condition=VersionUpToDate --timeout=30m
```

While the condition is `False`, its reason says where the update is: `MembersOfAnotherVersion` while members are
replaced, and `ClusterVersionNotReported` until etcd has raised its cluster version. `ClusterVersionHigher` means that
`spec.version` has a lower minor version than etcd runs, which the operator can never reach: change the version to
one of the minor version that the message names. The condition `Ready` of the `Cluster` object does not change
because of an update: the etcd cluster stays ready while its members are replaced.

## What is rejected

The API server judges a change of the version against `status.version` of the `Etcd` object, or `status.etcdVersion`
of the `Cluster` object, the version that the etcd cluster is at. It rejects a change in the answer to
`kubectl apply` or `kubectl patch`, naming the field `spec.version`, or `spec.etcd.version`:

| Change | Answer |
|---|---|
| To another patch version of the same minor version, higher or lower | Accepted. |
| To a version of the next minor version, from at least `3.5.32` to `3.6`, or from at least `3.6.11` to `3.7` | Accepted. |
| To the next minor version from a lower patch version, such as from `3.6.10` to `3.7.5` | Rejected: the message names the minimum patch versions. Update the patch version first. |
| To a minor version that skips one, such as from `3.5.37` to `3.7.5` | Rejected: the change skips a minor version. |
| To a lower minor version, or another major version | Rejected: the change lowers the minor version. |
| To another minor version while the version of the cluster is not reported yet, such as on a new object until its first member answers | Rejected: the operator has not reported the version yet. Wait for it. |

An update that leaves the version as it is is never rejected by these rules. A `Cluster` object applies them against
its copy, which can be up to a minute behind the `Etcd` object. A change that the copy allows and the `Etcd` object
rejects is reported in `Ready` of the `Cluster` object with the reason `ChildWriteRejected`; see
[A change is not applied](troubleshooting.md#a-change-is-not-applied-childwriterejected).

## Going back

While an update to the next minor version is in progress, `status.version` is still the earlier version, so a change
back to a version of the earlier minor version is accepted, and the operator replaces the new members again. Once the
update is over, a change to the earlier minor version is rejected: the operator does not support downgrades of etcd.
The specification of a downgrade ([#879](https://github.com/kkohtaka/kubernetesimal/issues/879)) waits for the
backups of etcd.

## Read more

- [Updating the version of etcd](concepts.md#updating-the-version-of-etcd) in Concepts: the rules and the conditions
  in more detail.
- [Tested versions](tested-versions.md): the versions of etcd, Kubernetes, and the node images that each release of
  the operator was tested with.
- [Upgrade the operator](installation.md#upgrade-the-operator) and
  [Upgrading the Kubernetes version of a cluster](upgrading-kubernetes.md): the other two steps.
- The [known limitations](../specs/etcd/spec.md#known-limitations) of the specification of etcd clusters.
