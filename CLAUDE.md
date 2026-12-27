# Kubernetesimal

A Kubernetes operator that builds Kubernetes clusters on top of Kubernetes, using KubeVirt virtual machines. Today it
manages etcd clusters and control planes, and node pools of worker nodes are being built (see `docs/roadmap.md`).

## Language

Everything in this repository is written in English: code, comments, documentation, commit messages, issues, and pull
requests. This holds regardless of the language used in the conversation.

## Commands

| Command | Purpose |
|---|---|
| `make test` | Regenerate manifests and code, run `go fmt` and `go vet`, then run all tests with envtest. |
| `make lint` | Run golangci-lint on all code and report every issue. |
| `make spec-check` | Check that the requirements in `docs/specs` are traceable to tests, and print the table. |
| `make cover-check` | Check that the code changed since `origin/main` is covered by tests. Run `make test` first. |
| `make api-check` | Check that the CRDs have no unacknowledged incompatible changes since `origin/main`. |
| `make vuln-check` | Report known vulnerabilities in reachable code. |
| `make change KIND=... BODY="..."` | Add a change file that describes a change for users. See `docs/releasing.md`. |
| `make change-check` | Check that a change to what users get comes with a change file. |
| `make manifests generate` | Regenerate CRDs, RBAC, webhook manifests, and deepcopy code. |
| `make build` | Build the manager binary into `bin/`. |
| `make ci-local` | Optional: run the checks that CI runs on a pull request, except the end-to-end tests. Takes about 20 minutes. |

Run a single test package with the envtest binaries in `bin/`, after `make envtest-assets` (or `make test`) has fetched
them:

```bash
KUBEBUILDER_ASSETS="$(bin/setup-envtest-release-0.25/setup-envtest use --installed-only 1.37.x --bin-dir "$PWD/bin" -p path)" go test ./controllers/...
```

`make deploy`, `make install`, and `make docker-push` act on a real cluster or registry. Do not run them unless asked.

## Architecture

Custom resources (`api/v1alpha1`, group `kubernetesimal.kkohtaka.org`) form three layers. The internal kinds of the
etcd and node pool layers form the same hierarchy as Deployment / ReplicaSet / Pod:

- etcd: `Etcd` → `EtcdNodeDeployment` → `EtcdNodeSet` → `EtcdNode` (`docs/specs/etcd`).
- Control plane: `ControlPlane`, which names one `Etcd` (`docs/specs/controlplane`).
- Node pools: `NodePool`, which names one `ControlPlane`, → `WorkerNodeDeployment` → `WorkerNodeSet` → `WorkerNode`
  (`docs/specs/nodepool`).

Each kind has one controller in `controllers/<kind>`. `main.go` starts the controllers of the etcd and control plane
layers; it does not start the controllers of the node pool layer yet.

- `controllers/etcd` owns the PKI, the SSH key pair, the Service, and the EndpointSlice of an etcd cluster, and its
  EtcdNodeDeployment. `controllers/etcdnode` provisions one member in a KubeVirt VirtualMachineInstance over SSH. Both
  have a separate prober that checks the health of etcd.
- `controllers/controlplane` runs the components of a control plane as Pods in the management cluster
  (ADR 0006), and writes into the workload cluster: the objects a cluster needs to join nodes, and the add-ons.
- `controllers/nodepool` owns the SSH key pair and the WorkerNodeDeployment of a pool. `controllers/workernode` runs one
  node in a virtual machine, joins it to the workload cluster with kubeadm, and drains it before it is removed.
- The EtcdNodeDeployment and EtcdNodeSet controllers are ported from the upstream Deployment and ReplicaSet
  controllers, and the WorkerNodeDeployment and WorkerNodeSet controllers from them. A fix to one copy is to be checked
  against the other.

Dependencies point one way: `main.go` → `controllers/*` → `controller/*` (finalizers, expectations, requeue errors,
conditions, drain), `k8s/*` (one helper per kind of object), the clients, and the libraries (`pki`, `ssh`, `net/http`,
`etcdrelease`, `observability/tracing`, ...). A controller imports no other controller, except for an exported helper of
the layer above (`controllers/nodepool` for `controllers/workernode`). What two controllers share lives in a package of
its own (`controllers/membership`, `controllers/internal/guest`).

Everything except the API server of the management cluster is reached through an interface with a fake in tests: etcd
through `etcdclient`, the API server of a control plane through `apiserverclient`, the workload cluster through
`workloadclient`, the addresses of the management cluster through `managementaddress`, and commands in virtual machines
through the `CommandRunner` interface of the controller, implemented by `ssh.Runner`. A controller gets them as fields
of its reconciler, set in `main.go`.

Reconcilers take a copy of the spec and status, return the new status, and let the caller write it. The kinds with
conditions write their status with server-side apply: each writer (a reconciler or a prober) has its own field
manager, a `...FieldManager` constant in its package, and applies only the fields it owns (`controller/conditions`). The
internal Deployment and Set kinds write their status with a merge patch. Return a `RequeueError` from
`controller/errors` to requeue without logging an error.

## Workflow

Development is specification first. `docs/specs/README.md` describes the workflow and the format, and
`docs/adr` holds the design decisions.

- To add or change behavior, first draft or revise a specification with the `spec-draft` skill. The owner approves
  it by merging it.
- To implement an approved specification, use the `spec-implement` skill: tests first, each claiming the
  requirements it verifies with `[AREA-NNN]` in its name, committed before the implementation.
- Maintenance that does not change behavior (dependency updates, refactoring under existing tests, tooling) needs
  no specification.
- Code that predates the specifications has none. Before changing its behavior, write down the current behavior as
  a specification.
- Bring a branch up to date by rebasing it on `origin/main` and pushing with `--force-with-lease`. Never merge `main`
  into it: the repository allows only rebase merges, and a branch with a merge commit cannot be merged.
- The author of a pull request turns on auto-merge (`gh pr merge <n> --auto --rebase`) once it is ready: checks running
  or green, the review against the specification passed, no unresolved review thread, and nothing waiting on the
  owner. Do not turn it on while a thread asks the owner to decide or confirm something.

## Rules

Humans do not review implementation code line by line in this project. They review specifications, API changes, and
the evidence that the specification is met. The rules below keep that workable.

- **Tests are the evidence.** Every behavior change comes with a test that fails without it. Never delete, skip, or
  weaken a test to make it pass (`Skip`, `XIt`, `PIt`, `t.Skip`, loosened assertions). If a test is wrong, say so and
  stop.
- **No lint suppressions without a reason.** `//nolint` needs the linter name and an explanation, and is a last resort.
  Do not edit `.golangci.yml` to make an issue go away.
- **Generated files are never edited by hand.** `zz_generated.deepcopy.go`, `config/crd/bases/`, `config/rbac/role.yaml`,
  and `config/webhook/manifests.yaml` come from `make manifests generate`. Change the Go types or the `+kubebuilder`
  markers instead. CI fails when they are out of date.
- **Approved requirements are not edited during implementation.** If a requirement is wrong, ambiguous, or impossible,
  stop and report it. Never claim a requirement on a test that does not verify it.
- **Guardrails are changed only on request.** `.github/`, `.claude/`, `CLAUDE.md`, `CODEOWNERS`, `.golangci.yml`,
  `.changie.yaml`, `hack/speccheck`, `hack/covercheck`, `hack/crdcompat`, `hack/release`, the pinned commit of the review workflow (kkohtaka/spec-review) in `.github/workflows/claude-review.yaml`, `REVIEW.md`, and the lint, test, and check targets in the `Makefile` define how changes are verified. Do not change them as a side effect of
  another task.
- **Changed code is covered.** At least 80% of the statements a change adds or modifies must be executed by tests.
  Do not lower the threshold or widen the exclusions to pass.
- **The API is not broken by accident.** If `make api-check` reports an incompatible change that the specification
  does not call for, undo it. If the specification calls for it, record it in `docs/api-breaking-changes.md`.
- **Changes for users are written down.** A change to the operator's code, API, or deployment manifests comes with a
  change file from `make change`, written for someone who uses the operator. If nothing changes for users, do not
  invent an entry: say so, and the owner labels the pull request `skip-changelog`. Never edit `CHANGELOG.md` by hand.
- **API and permission changes are called out.** Any change under `api/`, `config/crd/`, or `config/rbac/` is listed
  explicitly in the pull request description, because a human reviews those.
- **Prefer declarative validation.** Put API constraints in CRD schema markers and CEL rules rather than webhook Go code
  where possible, so that they are readable as a manifest diff.
- **Stay in scope.** Do not refactor or fix unrelated code in passing. Report it instead.

## Before finishing

Run `make test`, `make lint`, `make spec-check`, `make cover-check`, `make api-check`, and `make change-check`, and make sure `git status` shows no unexpected changes to generated files.
