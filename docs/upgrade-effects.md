# What an upgrade of the operator does to a cluster

This is the record of UPG-050 of the [specification of upgrades](specs/upgrade/spec.md): what the build of this
checkout does to a settled cluster of the previous release when it replaces the operator of that release. The notes of
a release are written from it, in the words of a user.

A test keeps it true in both directions: `test/envtest/upgrade/record_test.go` loads the objects that the previous
release stored for each scenario of `test/envtest/upgrade/testdata`, lets the operator of this checkout reconcile them,
and fails when the operator does something that this record does not name, and when this record names something that
the operator does not do. Only the first section, the one for the build under development, is checked.

A pull request that changes what an upgrade does changes this record and says so in its change file. When a release
is made, its section gets the version, and a new section starts above it with every list empty, in the pull request
that moves the previous release ([Moving the previous release](releasing.md#moving-the-previous-release)).

## How the entries are written

Each list holds one line for each entry, in this form: `` - `<entry>`: <why, for the release notes> ``, or the line
`None.` when it is empty. The test compares the text in backticks.

An object of the management cluster is named by its kind and its name, with the name of the object that owns it
replaced by the kind of that owner in angle brackets, such as `Secret <controlplane>-kubeconfig` or
`Secret member-tls-<etcdnode>`. An `EtcdNodeSet`, `EtcdNode`, `WorkerNodeSet`, or `WorkerNode`, whose name the operator
makes up, is named by its kind alone, such as `<etcdnode>`. An object of the workload cluster is named by its kind,
its namespace, and its name, such as `DaemonSet kube-system/kube-proxy`, or by its kind and name when it has no
namespace.

- **Deployments of the control plane whose Pod template changes** (UPG-020): the Deployments of the API server, the
  controller manager, and the scheduler whose Pod template the operator writes differently from the previous release.
  Their Pods are replaced once, one at a time. Named like `Deployment <controlplane>-apiserver`.
- **Add-ons that are replaced** (UPG-031): the DaemonSets and Deployments of the workload cluster whose Pod template
  the operator writes differently from the previous release, also when only the configuration that their Pods read
  changed (CP-193). Named like `DaemonSet kube-system/kube-proxy`.
- **Objects that are deleted** (UPG-034): objects that the previous release wrote and the operator deletes, because it
  no longer writes them. `management` before an object of the management cluster that a `Cluster`, `Etcd`,
  `ControlPlane`, or `NodePool` object owns, directly or through other objects; `workload` before an object of the
  control plane in the workload cluster (CP-191). Named like `workload ConfigMap kube-system/example`.
- **Objects that are left behind** (UPG-034): objects that the previous release wrote, that the operator no longer
  writes, and that it keeps. Every Secret and PersistentVolumeClaim of that kind is left behind: the release notes say
  that it can be deleted by hand. Named as the objects that are deleted.
- **Certificates that become due** (UPG-025, UPG-043): the Secrets of the management cluster whose certificates the
  operator replaces at once, because the validity of this build differs from that of the previous release. Named like
  `Secret member-tls-<etcdnode>`.

For a release that replaces the Cilium agents, the section also says what the specification asks for below UPG-050
(what the experiment of issue #728 found). The test does not check those sentences.

## Unreleased

The upgrade from v0.2.0 to the build of `main`.

### Deployments of the control plane whose Pod template changes

None.

### Add-ons that are replaced

None.

### Objects that are deleted

None.

### Objects that are left behind

None.

### Certificates that become due

None.
