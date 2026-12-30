# Backward-incompatible API changes

`make api-check` compares the CustomResourceDefinitions with the base branch and fails on changes that can break
existing objects or clients: removed kinds, versions, and fields, changed types, fields that became required, and
tightened validation.

When such a change is intended, record it here in the pull request that makes it. Copy the description that
`make api-check` prints, in backticks, and add the reason and what users have to do. The check passes once every
change it finds is recorded.

This file is also the history of how the API broke, so entries are never removed.

## Changes

<!-- Newest first. Example:

### 2027-01-15

- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .spec.version: became required`: The default version was removed
  because ... Existing objects that omit the field have to set it before upgrading.
-->

### 2026-12-30

For the kind `Cluster`, whose changes of `spec.etcd.version` are now judged against the new `status.etcdVersion`, a
copy of `status.version` of its `Etcd` object, by the rules of the `Etcd` kind (CLUSTER-150 to CLUSTER-159 of the
[specification of clusters](specs/cluster/spec.md), step 10 of the order of work for issues #723 and #735 in its
[plan](specs/cluster/plan.md), decisions 66 to 70, issue #735). `make api-check` does not report this change, because
it does not compare CEL rules, so it is recorded here by hand:

- Four rules at the root of the schema tighten the validation of an update that changes `spec.etcd.version`. Such a
  change was accepted for every supported version, and is now rejected when it lowers the minor version below that
  of `status.etcdVersion` or changes the major version (CLUSTER-151), skips a minor version (CLUSTER-152), goes to
  the next minor version while `status.etcdVersion` is below `3.5.32` for `3.6` or below `3.6.11` for `3.7`
  (CLUSTER-153), or changes the minor version while `status.etcdVersion` is not set (CLUSTER-154). These are the
  changes that the `Etcd` kind rejects for its `Etcd` object (ETCD-201 to ETCD-203, ETCD-212): until now the
  `Cluster` object accepted them, and its `Etcd` object kept its version and reported the rejection in `Ready` with
  the reason `ChildWriteRejected`. The rules judge only an update that changes `spec.etcd.version`: every object that
  is stored stays valid, and an update that leaves `spec.etcd.version` as it is is accepted (CLUSTER-159). A change
  of the minor version of an object that exists is rejected until the new operator has written
  `status.etcdVersion`, within a minute after it has started. No release contains the `Cluster` kind.
- `status.etcdVersion` and the condition `EtcdVersionUpToDate` are added. They are optional, and the operator writes
  them.

### 2026-12-29

For the kind `Cluster`, which now says which network plugin its workload cluster gets and passes it on to its
`ControlPlane` object (CLUSTER-110 to CLUSTER-114 of the [specification of clusters](specs/cluster/spec.md), step 6 of
the order of work in its [plan](specs/cluster/plan.md), issue #677, decision D2 of issue #656):

- `clusters.kubernetesimal.kkohtaka.org/v1alpha1: .spec.network.plugin: became required`: The field has no default,
  for the same reason as that of the `ControlPlane` kind: `Cilium` makes the operator install Cilium, and `None` gives
  a workload cluster in which you install the plugin. A manifest without it is rejected: add `plugin: Cilium` or
  `plugin: None` under `spec.network`. The field cannot be changed, so a `Cluster` object that an earlier build of
  `main` created has no plugin, and the API server rejects every update of its spec; its `ControlPlane` object has
  `None`, which cannot be changed either. Delete it and create it again with `spec.network.plugin`; deleting it works
  without the field. No release contains the `Cluster` kind.

For the kind `Etcd`, whose changes of `spec.version` are judged against the new `status.version` (ETCD-201 to
ETCD-212 of the [specification of etcd clusters](specs/etcd/spec.md), decisions 87 to 99 of its
[plan](specs/etcd/plan.md), issue #735). `make api-check` does not report this change, because it does not compare CEL
rules, so it is recorded here by hand (decision 98):

- Four rules at the root of the schema tighten the validation of an update that changes `spec.version`. Such a change
  was accepted for every supported version, and is now rejected when it lowers the minor version below that of
  `status.version` or changes the major version (ETCD-201), skips a minor version (ETCD-202), goes to the next minor
  version while `status.version` is below `3.5.32` for `3.6` or below `3.6.11` for `3.7` (ETCD-203), or changes the
  minor version while `status.version` is not set (ETCD-212). etcd does not support a skipped minor version, and its
  upgrade guides ask for the minimum patch versions. etcd has a procedure for a lower minor version, which restarts
  the members in place with the older binary, but the operator changes a version only by replacing members, and in
  the experiment of #719 a new member of the lower minor version did not start, also after
  `etcdctl downgrade enable`: so the operator rejects the change and does not support downgrades. The rules judge
  only an update that changes `spec.version`: every object that the previous release stored stays valid, and an
  update that leaves `spec.version` as it is is accepted (ETCD-211). A user who is below a minimum patch version
  updates the patch version first.
- `status.version` and the condition `VersionUpToDate` are added. They are optional, and the operator writes them.

For the kind `ControlPlane`, which now says which network plugin the operator installs in its workload cluster
(CP-200 to CP-204 of the [specification of control planes](specs/controlplane/spec.md), step 3 of the order of work
for issue #676 in its [plan](specs/controlplane/plan.md), decided by the owner in issue #656, ADR 0017):

- `controlplanes.kubernetesimal.kkohtaka.org/v1alpha1: .spec.network.plugin: became required`: The field has no
  default, so that nobody gets a network plugin, or loses one, without asking: `Cilium` makes the operator install
  Cilium, and `None` keeps what the operator did before, a workload cluster in which you install the plugin. A
  manifest without it is rejected: add `plugin: None` to keep the old behavior, or `plugin: Cilium`. The field cannot
  be changed, so a `ControlPlane` object that an earlier build created has no plugin, and the API server rejects
  every update of its spec. Delete it and create it again with `spec.network.plugin`; deleting it works without the
  field. A `Cluster` object has no network plugin field until issue #677: its controller writes `None` into its
  `ControlPlane`, so a `Cluster` that a build of `main` created before #677 keeps `None`, and has to be deleted and
  created again to get `Cilium`.

For the kind `Etcd`, which names its boot image with `spec.bootImage` only (ETCD-007, ETCD-068, and ETCD-213 to
ETCD-215 of the [specification of etcd clusters](specs/etcd/spec.md), decisions 100 to 102 of its
[plan](specs/etcd/plan.md), issue #769):

- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .spec.imagePersistentVolumeClaimRef: removed`: The field was the older
  form of `spec.bootImage.persistentVolumeClaim`, and the only one that v0.1.0 has. The owner decided on 2026-12-29 to
  remove it before the release that closes M5, because from that release on upgrades are guaranteed and a field of
  `v1alpha1` can no longer be removed (ADR 0019), and `v1beta1` is to have the same schema. The API server drops the
  field from a request and from what it returns, so an object that has it in storage reads as one without a boot
  image.
- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .spec.bootImage: became required`: With the other field gone, an
  object needs `spec.bootImage` to name its boot image. A manifest that sets only `spec.imagePersistentVolumeClaimRef`,
  as one written for v0.1.0 does, is rejected: move the name of the claim to
  `spec.bootImage.persistentVolumeClaim.name`.

v0.1.0 has no `spec.bootImage`, and no release has both fields, so nothing can be moved before the upgrade. An
upgrade from v0.1.0 is outside what is guaranteed. If you make it all the same, **before the upgrade** write down the
claim of every `Etcd` object, because the API server no longer shows it afterwards:

```sh
kubectl get etcd --all-namespaces \
  -o custom-columns=NAMESPACE:.metadata.namespace,NAME:.metadata.name,CLAIM:.spec.imagePersistentVolumeClaimRef.name
```

**After the upgrade** such an object has no boot image. The operator keeps its members and virtual machines as they
are and records a Warning event `BootImageMissing` on it every 30 minutes; its labels, annotations, and finalizers can
still be changed, and it can be deleted, but a change of `spec` is rejected until `spec.bootImage` is set. Set
`spec.bootImage.persistentVolumeClaim.name` to the claim that you wrote down, which replaces no member and creates no
virtual machine again; another claim or a containerDisk replaces every member one at a time. Objects of the `Cluster`
kind are not affected: their `Etcd` objects always had `spec.bootImage`. The internal kinds `EtcdNodeDeployment`,
`EtcdNodeSet`, and `EtcdNode` keep their own field `imagePersistentVolumeClaimRef`.

For the kind `ControlPlane`, whose address ranges move under `spec.network`, as those of a `Cluster` are (CP-005,
CP-006, and CP-110 to CP-113 of the [specification of control planes](specs/controlplane/spec.md), the order of work
for issue #676 in its [plan](specs/controlplane/plan.md), decided by the owner in issue #717):

- `controlplanes.kubernetesimal.kkohtaka.org/v1alpha1: .spec.serviceCIDR: removed`: The field is now
  `spec.network.serviceCIDR`, with the same rules.
- `controlplanes.kubernetesimal.kkohtaka.org/v1alpha1: .spec.podCIDR: removed`: The field is now
  `spec.network.podCIDR`, with the same rules.
- `controlplanes.kubernetesimal.kkohtaka.org/v1alpha1: .spec.network: became required`: It holds the two ranges,
  which are required, and the network plugin of issue #676 joins them there. A manifest with `spec.serviceCIDR` or
  `spec.podCIDR` has to move them to `spec.network.serviceCIDR` and `spec.network.podCIDR`. A `ControlPlane` object
  that an earlier build created has no `spec.network`, and the API server rejects every update of its spec without
  it. Delete it and create it again with `spec.network`; deleting it works without the field.

No release contains the `ControlPlane` kind yet, so only clusters that run a build of `main` can have such objects.

For the kind `Etcd`, whose `spec.version` no longer has a default (ETCD-199 and ETCD-200 of the
[specification of etcd clusters](specs/etcd/spec.md), decision 86 of its [plan](specs/etcd/plan.md), issue #756):

- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .spec.version: became required`: The default version, `3.5.1`, was
  removed, because Kubernetes v1.37.0 does not support it, and the `ControlPlane` and `Cluster` kinds have no default
  for their versions either. The owner decided it on 2026-12-29 (finding 1 of the review of the API in #717), before
  the first release from which upgrades are guaranteed. A manifest that omits `spec.version`, as one written for
  v0.1.0 may, is now rejected: set `spec.version` to the version you want, such as `3.7.5`, or to `3.5.1` to get what
  the default gave. An object that exists keeps its version, because the API server stored the default when it
  created the object, so the upgrade changes no object and replaces no member. A `Cluster` object is not affected:
  its `spec.etcd.version` was already required, and the operator passes it on.

### 2026-12-25

For the kind `Etcd`, whose members are set up without etcdadm, with an etcd that is downloaded against a pinned
checksum (ETCD-130 and ETCD-142 of the [specification of etcd clusters](specs/etcd/spec.md), decision 26 of its
[plan](specs/etcd/plan.md), issue #501):

- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .spec.version: enum restriction added`: A version without a pinned
  checksum is rejected by the schema, so that the user is told at once, also while the operator is not running,
  instead of getting a member that is never set up. The accepted versions are every release of etcd from 3.5.0 to
  3.5.37, from 3.6.0 to 3.6.18, and from 3.7.0 to 3.7.5; later releases are added with their checksums. Versions of
  the form `MAJOR.MINOR.PATCH` outside that list, such as `3.4.20` or `3.8.0`, were accepted and no longer are. An
  update that leaves `spec.version` as it is is still accepted, because the API server lets an unchanged value
  through (the validation ratcheting of CRDs, on by default since Kubernetes 1.30), so an existing object with such a
  version can still be changed in its other fields. Its members keep running, but the operator sets up no new member
  for it until `spec.version` names a supported version.

### 2026-12-24

For the kind `ControlPlane`, which gets the Pod network range of the workload cluster (CP-110 to CP-114 of the
[specification of control planes](specs/controlplane/spec.md), decision 42 of its [plan](specs/controlplane/plan.md),
decision D9 of issue #495, issue #516):

- `controlplanes.kubernetesimal.kkohtaka.org/v1alpha1: .spec.podCIDR: became required`: The controller manager
  gives every node a range of Pod addresses from it, and no default range fits every management cluster. A
  `ControlPlane` object that an earlier build created has no `spec.podCIDR`, and the API server rejects every update
  of its spec without it. It can be given `spec.podCIDR` once, which cannot be changed afterwards, or be deleted and
  created again. Deleting it works without the field.

No release contains the `ControlPlane` kind yet, so only clusters that run a build of `main` can have such objects.

### 2026-12-15

For the kind `Etcd`, whose conditions become the standard type `metav1.Condition`, in a list that is a map keyed by
`type` (ETCD-112 to ETCD-114 of the [specification of etcd clusters](specs/etcd/spec.md), decision 16 of its
[plan](specs/etcd/plan.md), issue #384):

- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].lastProbeTime: removed`: The standard type has
  no such field. The operator used it to remember that the condition `Ready` had been `True`. The new field
  `status.initialization.becameReady` records that (ETCD-114). A client that read `lastProbeTime` reads
  `lastTransitionTime` or `status.initialization.becameReady` instead.
- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].lastTransitionTime: became required`: The
  standard type requires it.
- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].message: became required`: The standard type
  requires it.
- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].reason: became required`: The standard type
  requires it, and every condition now has a reason from the table of ETCD-113.
- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].reason: pattern changed from (none) to ^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$`:
  The standard type validates the reason.
- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].status: enum restriction added`: The standard
  type accepts only `True`, `False`, and `Unknown`.
- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].type: pattern changed from (none) to ^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$`:
  The standard type validates the type.

Objects are not migrated, because nothing has been released yet (decision 16, point 3). A status that an earlier
build wrote has conditions without a reason, which a write of the status can fail to pass the new validation with, so
`Etcd` objects that an earlier build created have to be deleted and created again.

For the internal kind `EtcdNode`, whose conditions become the standard type `metav1.Condition`, in a list that is a
map keyed by `type` (decision 16 of the [plan of etcd clusters](specs/etcd/plan.md), issue #384):

- `etcdnodes.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].lastProbeTime: removed`: The standard type
  has no such field. The operator used it to remember that a condition had been `True`. The new field
  `status.initialization.becameReady` records that for `Ready`, and `Provisioned` and `MemberFinalized` stay `True`
  once they are.
- `etcdnodes.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].lastTransitionTime: became required`: The
  standard type requires it.
- `etcdnodes.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].message: became required`: The standard type
  requires it.
- `etcdnodes.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].reason: became required`: The standard type
  requires it, and every condition now has a reason from the table in the plan.
- `etcdnodes.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].reason: pattern changed from (none) to ^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$`:
  The standard type validates the reason.
- `etcdnodes.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].status: enum restriction added`: The standard
  type accepts only `True`, `False`, and `Unknown`.
- `etcdnodes.kubernetesimal.kkohtaka.org/v1alpha1: .status.conditions[].type: pattern changed from (none) to ^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])$`:
  The standard type validates the type.

The kind is internal to the operator, see "Out of scope" in the [specification of etcd clusters](specs/etcd/spec.md).
Objects are not migrated, because nothing has been released yet (decision 16, point 3). A status that an earlier
build wrote has conditions without a reason, which a write of the status can fail to pass the new validation with, so
`Etcd` objects that an earlier build created have to be deleted and created again.

For the internal kinds `EtcdNodeDeployment` and `EtcdNodeSet`:

- `etcdnodedeployments.kubernetesimal.kkohtaka.org/v1alpha1: .spec.selector: removed`: The operator filled the field
  in and copied it from one object to the next, but never evaluated it. Owner references alone decide which
  `EtcdNodeSet` objects belong to an `EtcdNodeDeployment` and which `EtcdNode` objects belong to an `EtcdNodeSet`,
  so the field looked like it selected something and had no effect. The kind is internal to the operator, see "Out of
  scope" in the [specification of etcd clusters](specs/etcd/spec.md). Users have nothing to do.
- `etcdnodesets.kubernetesimal.kkohtaka.org/v1alpha1: .spec.selector: removed`: The same as for
  `EtcdNodeDeployment`.

### 2026-12-10

For the `KubernetesimalConfig` kind:

- `kubernetesimalconfigs.kubernetesimal.kkohtaka.org: removed`: The operator is configured by command-line flags only
  (CONF-001 in the [specification of configuring the operator](specs/configuration/spec.md)), and `--config` is
  gone. The kind only described the format of the configuration file, which depended on the component config that
  controller-runtime deprecated. The operator never read objects of the kind from the API server. Users have nothing
  to do. An installation from earlier manifests keeps the CustomResourceDefinition and the ConfigMap of the operator,
  which nothing uses any more. They can be deleted with
  `kubectl delete crd kubernetesimalconfigs.kubernetesimal.kkohtaka.org` and
  `kubectl delete configmap -n kubernetesimal kubernetesimal-manager-config`.

### 2026-12-05

For the internal kind `EtcdNodeDeployment`:

- `etcdnodedeployments.kubernetesimal.kkohtaka.org/v1alpha1: .spec.rollingUpdate: removed`: Members of an etcd
  cluster are now added and removed one at a time, and a replacement always adds a member before it removes one
  (ETCD-025, ETCD-051, ETCD-061 in the [specification of etcd clusters](specs/etcd/spec.md)). The surge and the
  unavailability are fixed, so there is nothing left to configure. The operator never set the field, and the kind is
  internal to the operator. Users have nothing to do.

### 2026-11-28

For the internal kind `EtcdNodeDeployment`:

- `etcdnodedeployments.kubernetesimal.kkohtaka.org/v1alpha1: .spec.revisionHistoryLimit: minimum 0 added`: A
  negative limit made the controller of the kind panic. The kind is internal to the operator, see "Out of scope" in
  the [specification of etcd clusters](specs/etcd/spec.md), and the operator never sets the field. Users have
  nothing to do.

For the `Etcd` kind:

The [specification of etcd clusters](specs/etcd/spec.md) moves the defaults and the validation of the `Etcd` kind
from the admission webhook into the schema, and tightens the validation while doing so. See "API changes" there.

- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .spec.replicas: minimum raised from 0 to 1`: A cluster without
  members has lost its data, and deleting the `Etcd` object is the way to say that (ETCD-005). An object with zero
  replicas was accepted and reported the phase `Error`. Existing objects with `replicas: 0` have to be deleted or
  given at least one replica before upgrading.
- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .spec.version: pattern changed from (none) to ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`:
  The version has to be of the form `MAJOR.MINOR.PATCH` (ETCD-003). The webhook accepted every semantic version,
  including ones with a pre-release or build suffix such as `3.6.0-rc.1`, which no longer are. Existing objects with
  such a version have to name a release version before upgrading.
- `etcds.kubernetesimal.kkohtaka.org/v1alpha1: .spec.imagePersistentVolumeClaimRef.name: became required`: The name
  of the image is required and, which `make api-check` does not report, must be at least one character long
  (ETCD-004). The webhook already refused an object without a name when it was updated, but not when it was created,
  and an object that was created this way could never be updated. Existing objects without a name have to be
  deleted.

The admission webhook of the `Etcd` kind is removed with this change. An installation that still has the
`MutatingWebhookConfiguration` and the `ValidatingWebhookConfiguration` of the operator has to delete them: they
refuse every `Etcd` object once nothing answers them. No version was released with the webhook.
