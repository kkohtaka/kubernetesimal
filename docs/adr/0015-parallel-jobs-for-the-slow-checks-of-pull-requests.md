# 0015. Parallel jobs for the slow checks of pull requests

- Status: accepted
- Date: 2026-12-27

## Context

Two checks that the rules of the branch `main` require ([ADR 0005](0005-merge-readiness-from-the-pull-request.md))
set how long a pull request waits for CI:

- "Run tests" took about 41 minutes. It ran `make test`, which tests every package in one `go test`, and the
  envtest packages mostly wait for the operator. A runner has four cores, so `go test` runs four packages at a time,
  and the twelve envtest packages took about 8,000 seconds together. #598 began to split the biggest packages; that
  makes each one shorter, but not their sum.
- "Run end-to-end tests" took about 45 minutes. It created one cluster and ran the tests of etcd clusters and of
  control planes one after the other on it, as one job.
  [ADR 0003](0003-end-to-end-tests-on-hosted-runners.md) measured that setting up a cluster takes about five
  minutes.

The tests in each are independent of each other: an envtest package starts an API server and an operator of its own,
and each test function of the end-to-end tests creates its own objects. Only the installation of the operator has to
come first, and the checks of what the operator did during the whole run last.

## Options

1. **Keep one job each.** Nothing changes, and a pull request keeps waiting about 45 minutes.
2. **Larger runners.** More cores shorten the sum of the envtest packages, not the end-to-end tests, which wait for
   virtual machines. Larger runners cost money, and ADR 0003 chose the standard runners.
3. **Shards on standard runners, gathered under the names of today.** Each check becomes several jobs that run at the
   same time, and a job with the name of today's check that passes only when all of them passed. The required checks,
   and with them the rules of the branch, stay as they are.

## Decision

Option 3.

- **Tests.** The job "Run tests (shard N)" runs in a matrix of four shards, which `hack/testshard` deals the packages
  to. It finds the packages with `go list ./...`, so a new package needs no edit, and it deals each to exactly one
  shard, balancing an estimate of its duration that it reads from the package: the number of specs, for a package
  whose tests run the operator. What `make test` does besides the tests (generating code and manifests, `go fmt`,
  `go vet`, and the check that the generated files are up to date) runs once, in the job "Check generated files".
  The job "Run tests" needs both, checks that the shards ran every package exactly once, merges their coverage
  profiles, and runs the checks that read them, as before.
- **End-to-end tests.** The job "Run end-to-end tests (shard)" runs in a matrix of the shards of `hack/e2e/shards`:
  the etcd cluster of one member, that of three members, and the control plane. Each creates a cluster of its own, as
  ADR 0003 decides, installs the operator, runs its tests, and checks last what the operator did. Every test function
  is in exactly one group of that file, which a test of `hack/testshard` checks. The job "Run end-to-end tests" needs
  the shards and checks from their logs that each ran exactly its tests.
- **Gathering.** Both gathering jobs run with `if: always()` and fail unless every job that they need succeeded.
  GitHub skips a job whose needed job failed, and a skipped required check counts as passed; without `always()`, a
  failing shard would let the pull request through.
- **Cancelling.** A newer run of a pull request cancels the older one. Pushes to `main` are never cancelled. The
  check of change files reads the labels of the pull request when it runs, not from the event, whose run may have
  been cancelled.
- **On a development machine nothing changes.** `make test` and `make ci-local` test every package at once, and
  `make e2e-local` runs every group on one cluster.

The decision of ADR 0003 stands: the end-to-end tests run on standard GitHub-hosted runners, on a kind cluster with
KubeVirt, using KVM. Only the layout of the jobs changes.

## Consequences

- A pull request waits about as long as its slowest shard and the short gathering job after it, instead of the sum.
- Each pull request runs about ten jobs at a time instead of five: four test shards, the check of generated files,
  three end-to-end shards, the linters, and the check of vulnerabilities. A public repository on the Free plan may
  run 20 jobs at a time, so two pull requests at once still run without waiting.
- The setup of a cluster, about five minutes, is paid once per end-to-end shard, and the build of the test binaries
  once per test shard. The minutes that the runners spend go up, while the time that a pull request waits goes down.
- A failing shard shows as a failed job "Run tests (shard N)" or "Run end-to-end tests (shard)", and the gathering
  job fails with a message that names it. The log of the shard shows the failure.
- The checks that read what the operator did during a whole run read it once per shard. The check of refused
  requests (INST-010) moved from the end of the test of three etcd members to those final checks, as
  `TestEtcdNoRefusedRequests`, so that it still sees what the operator did for both etcd clusters. It runs in the
  shard of the control plane too, but sees little there: `TestControlPlane` restarts the operator with other flags at
  its start and its end, and the log of a replaced Pod is gone.
- A new end-to-end test function fails `make test` until `hack/e2e/shards` names it. A new shard of end-to-end tests
  also needs an entry in the matrix of the workflow, or the job "Run end-to-end tests" fails.
