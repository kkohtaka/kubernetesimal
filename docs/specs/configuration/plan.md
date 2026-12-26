# Plan for the configuration specification

This plan belongs to the [specification of configuring the operator](spec.md).

## Decisions

The owner decided these on 2026-12-10 in issue #329, choosing option A, flags only.

1. **Flags only (CONF-001).** The operator is configured by command-line flags. `--config`, the
   `KubernetesimalConfig` type and its CustomResourceDefinition go, and so do the ConfigMap and the patch that mount
   the file. Everything the file says in the manifests today is either a flag already (`--leader-elect`,
   `--metrics-bind-address`) or a default of the binary (the health probe address, the name of the Lease).
2. **`--config` is removed outright (CONF-002).** Nothing has been released, so there is nobody to warn. The
   standard behavior of an undefined flag, an error that names it and a non-zero exit, is what a user who still
   passes it sees.
3. **Exactly today's flags (CONF-003).** No flag is added or renamed. The name of the Lease stays fixed in the code,
   and `--metrics-bind-address` keeps its default `:8080` in the binary. The manifests pass
   `--metrics-bind-address=127.0.0.1:8080`, which INST-007 needs.
4. **Leader election is on as installed (CONF-005).** The manifests pass `--leader-elect`, as they do today, and
   the configuration file that also turned it on goes away.
5. **Leftovers of an earlier installation are removed by hand.** The CustomResourceDefinition and the ConfigMap leave
   the manifests (CONF-006). `kubectl apply` does not delete them where they exist. `docs/api-breaking-changes.md`
   and the change file say that they are unused and can be deleted with
   `kubectl delete crd kubernetesimalconfigs.kubernetesimal.kkohtaka.org` and
   `kubectl delete configmap -n kubernetesimal kubernetesimal-manager-config`.
6. **The test of INST-006 is added in the implementation pull request.** It passes the address of the collector as
   a flag, which after this change is the only way.

The update of controller-runtime stays in issue #287, which this unblocks. No decision here is expensive to reverse,
so there is no decision record.

The revision for issue #504 adds `--etcd-certificate-validity` to the table of CONF-003, as decision 58 of the
[etcd plan](../etcd/plan.md#decisions) decides: the validity of the certificates of the etcd layer is a flag, not a
field of the API, and not a file of settings, so CONF-001 holds. Decision 3 above, "exactly today's flags", is
superseded for that one flag. The test of CONF-003 gets the flag in the pull request of #505 that adds it.

## Design

### The binary

`main.go`:

- Drops the `--config` flag, the `KubernetesimalConfig` value, the call to `ctrl.ConfigFile()` with its `nolint`
  comment, and the fallback that takes the collector addresses from the file. The addresses come from the flags only.
- The options of the manager are built from the flags as today: `Metrics.BindAddress`, `HealthProbeBindAddress`,
  `LeaderElection`, the fixed `LeaderElectionID` `b197ccb6.kkohtaka.org`, and `RecoverPanic`.
- The parsing of the flags and the start of the manager move into a function that takes the arguments, the error
  output, and a context, and returns the exit status. `main` calls it with `os.Args[1:]` and exits with its result.
  The flags are registered on a `flag.FlagSet` of its own with `ContinueOnError`, together with the zap flags and
  the `--kubeconfig` flag that controller-runtime registers on `flag.CommandLine`, which is carried over by
  `Lookup`. This keeps the set of flags of CONF-003 and lets the tests call the function in the test process, so
  that the coverage of `main.go` counts.

### The API

- `api/v1alpha1/kubernetesimalconfig_types.go` is deleted. With it go the last import of
  `sigs.k8s.io/controller-runtime/pkg/config/v1alpha1` and its `nolint` comment.
- `make manifests generate` regenerates `zz_generated.deepcopy.go`. controller-gen does not delete a
  CustomResourceDefinition whose type is gone, so `config/crd/bases/kubernetesimal.kkohtaka.org_kubernetesimalconfigs.yaml`
  is deleted, and its entry leaves `config/crd/kustomization.yaml`. CI then confirms that the generated files match.
- The `KubernetesimalConfig` entry leaves `PROJECT`.
- `docs/api-breaking-changes.md` records the removed kind, as `make api-check` prints it.

### The manifests

- `config/manager/controller_manager_config.yaml` is deleted, and the `configMapGenerator` and `generatorOptions`
  leave `config/manager/kustomization.yaml`.
- `config/default/manager_config_patch.yaml` is deleted, and its entry leaves `config/default/kustomization.yaml`.
- `config/manager/manager.yaml` passes `--leader-elect` and `--metrics-bind-address=127.0.0.1:8080`, with the
  comment from the patch about why metrics listen on the loopback address.
- `config/rbac/kubernetesimalconfig_editor_role.yaml` and `kubernetesimalconfig_viewer_role.yaml` are deleted.
  `config/rbac/kustomization.yaml` does not list them, so the operator's permissions do not change.

### Documents

- The [installation specification](../install/spec.md) no longer says that the kind keeps its fields, and its plan
  no longer reads the file. Both are revised in the pull request of this specification.
- A change file of the kind `Removed` tells users that `--config` and the kind are gone, that every setting is a
  flag, and that the leftover CustomResourceDefinition and ConfigMap can be deleted by hand.

## How each requirement is tested

| Requirements | Test | Notes |
|---|---|---|
| CONF-001 | unit, and manifests | Package `main`: the usage lists no flag that names a file of settings. `test/install`: the rendered Deployment mounts no ConfigMap, together with CONF-006. That the operator reads no ConfigMap or custom resource for its settings cannot be shown by a test that passes or fails on its own: with the kind gone there is no such custom resource, and the review checks that no code reads a ConfigMap. |
| CONF-002 | unit | Package `main` builds the binary and runs it with `--config=file.yaml` and with another undefined flag. Its `--kubeconfig` points at an `httptest` server. Expects a non-zero exit, the flag's name in the error output, and no request at the server. |
| CONF-003 | unit | Package `main`: the flags that the function registers, with their defaults, equal the table of CONF-003, and `--help` returns status zero. |
| CONF-004 | envtest and end-to-end | envtest: the function runs against the test API server without `--leader-elect`, with free ports for metrics and health, until `/readyz` answers, and then no Lease exists in any namespace. With the flag, the operator needs the namespace of a Pod, so that half is tested end to end through the manifests, as in CONF-005. |
| CONF-005 | end-to-end | After INST-001, reads the Lease `b197ccb6.kkohtaka.org` in `kubernetesimal` and checks that its holder identity begins with the name of the operator's Pod. |
| CONF-006 | manifests | `test/install` renders `config/default` and checks that no CustomResourceDefinition has the kind `KubernetesimalConfig`, that no ConfigMap exists, and that the Deployment has no ConfigMap volume and no `--config` argument. |
| INST-006 | envtest or unit | Starts a collector stub, passes its address with `--otel-collector-address`, and counts the spans that arrive. |

## Order of work

The work is one pull request, which closes issue #329.

1. **Tests.** The tests of the table, each claiming its requirements, committed before the implementation. They fail
   because `--config` is still defined and the manifests still contain the kind and the ConfigMap.
2. **The binary.** Remove `--config` and move the setup into the function the tests call. CONF-001 to CONF-004,
   INST-006.
3. **The API and the manifests.** Delete the kind, its CustomResourceDefinition, its `PROJECT` entry, the two role
   files, the ConfigMap, and the patch, and pass the flags in `manager.yaml`. Record the removed kind in
   `docs/api-breaking-changes.md`, and add the change file. CONF-005, CONF-006.
4. Set `status: implemented`.

## Risks

- **controller-runtime v0.18.0.** The update in #287 may change the zap flags or `--kubeconfig`. The test of CONF-003
  then fails, and the update decides whether the change is accepted and the specification revised.
