# The stored objects of the previous release

The specs of this package start the operator of this checkout over the objects that the operator of the previous
release stored, and check that it keeps them ([`docs/specs/upgrade`](../../../docs/specs/upgrade/spec.md), the
"Stored objects" of its plan). The previous release is the one that [`test/previous-release`](../../previous-release)
pins, the same pin that `TestOperatorUpgrade` in `test/e2e` uses.

## The test data

`testdata/<version>/` holds, for the release `<version>`:

- `install.yaml`: the asset of the GitHub release. The specs install its CustomResourceDefinitions before they load
  the objects, and check that its SHA-256 checksum is the one that `test/previous-release` pins.
- One directory for each scenario of the package `generate`, each a cluster in a namespace of the scenario's name:

  | Scenario | What it is |
  |---|---|
  | `cluster-none` | A `Cluster` object with the fields that the schema requires and nothing else: one member, one replica, no node pool. |
  | `cluster-all` | A `Cluster` object with every optional field set: three members with a data disk and a login password, two replicas, a pool of two nodes from a containerDisk and a pool of one node from a PersistentVolumeClaim. |
  | `layers-none` | An `Etcd`, a `ControlPlane`, and a `NodePool` object without a `Cluster` object, with the fields that the schema requires. |
  | `layers-all` | The same with every optional field that a user sets: a boot image from a PersistentVolumeClaim, a login password, and a data disk for etcd, two replicas, and two nodes from a PersistentVolumeClaim. |
  | `scale-up` | `layers-none` while etcd is scaled from one member to three and the node pool from one node to two: a member and a node are being added, their virtual machines have not started (UPG-045). |
  | `rolling-update` | `layers-none` while the boot images of etcd and of the node pool are changed: the first new member and the first new node are being added, their virtual machines have not started (UPG-045). |
  | `deletion` | `layers-none` while the `NodePool` object is being deleted: a PodDisruptionBudget refuses the eviction of a Pod of `kube-system` on its node, so the drain waits. The PodDisruptionBudget is not stored (UPG-045). |
  | `scale-down` | `layers-none` with three members of etcd while etcd is scaled down to one: the removal of a member from the etcd cluster fails, so the first member is being removed (UPG-045). |
  | `long-certificates` | Three members of etcd and a control plane without a node pool, whose leaf certificates of the etcd layer the operator issued for two years, longer than the validity of a release (UPG-043). |
  | `short-certificates` | As `long-certificates`, with leaf certificates issued for ten minutes: they have expired when the tests load them, as certificates that became due while no operator acted (UPG-043). |

  Each directory has `management.yaml`, every object of the namespace in the management cluster but events;
  `workload.yaml`, the `Node` objects and the Pods of `kube-system` of the workload cluster; and `written.yaml`, every
  object of the workload cluster that a field manager of the operator wrote, such as the add-ons and the objects for
  joining nodes (CP-191). The objects are what the operator of the release wrote, with the fakes of
  `test/envtest/harness` standing in for KubeVirt, etcd, the API server of the control plane, and the kubelets, once
  every layer was ready.

The first four are settled clusters, which every spec of a settled cluster and the record of UPG-050 use; the others
are for the specs of UPG-043 and UPG-045. A spec loads a scenario with the definitions of the release, replaces the
definitions with those of this checkout, and starts the operator. The API server gives every loaded object a new UID, a new `creationTimestamp`, and a
`metadata.generation` of 1; the loader replaces every UID that an object names, in an owner reference, in its status,
or in its managed fields, with the new one. The API server ignores `metadata.deletionTimestamp` on a create, so the
loader deletes an object that was being deleted again, and its stored finalizers keep it. Everything else is as the
release stored it.

The specs of `record_test.go` check the record of UPG-050, [`docs/upgrade-effects.md`](../../../docs/upgrade-effects.md).
For each scenario they first build it with the operator of this checkout, with `generate.Build`, to see which objects
that operator writes, and then load the stored objects and compare what the operator does to them with the record.

## Moving the test data to the next release

When a release is made and `test/previous-release` moves to it, the test data move with it, in the same pull request:

1. Fetch the tag of the release (`git fetch --tags`), and run `make envtest-assets`.
2. Run `test/envtest/upgrade/generate.sh` from the root of the repository, without arguments. It reads the version and the checksum of
   `install.yaml` from `test/previous-release`, downloads `install.yaml` and checks its checksum, checks the tag out
   into a temporary worktree, copies the package `generate` of this checkout into it, and runs it there once for
   each scenario, with the controllers and the harness of the release. It writes `testdata/<version>/`. It takes
   about six minutes. With the names of scenarios as arguments it writes only those, as when a scenario is added.
3. Delete `testdata/<earlier version>/`, and commit `testdata/<version>/` together with the change of
   `test/previous-release`.

Until both are done, the specs fail and say which is missing. The package `generate` is compiled and vetted on every
pull request, so it compiles against the harness of a release made from `main`, and the specs of `generator_test.go`
build the scenarios of a change and of certificates with the harness and the operator of this checkout, as
`generate.sh` will build them for the next release, and check that each is in the state that its tests need. A scenario that the release cannot
build any more, because a requirement changed, is changed in the package `generate` before the release is made.
