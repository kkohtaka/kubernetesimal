#!/usr/bin/env bash
# Runs the end-to-end tests on a development machine, the way the main workflow runs them, in a kind cluster that
# stays between runs instead of a new one each time. Run it with 'make e2e-local'.
#
#  1. It waits until no other run on the machine holds the lock, from any checkout or worktree, since they share the
#     cluster.
#  2. It removes what earlier runs left in the cluster, if the cluster exists: see hack/e2e/reset.sh.
#  3. It reuses the cluster, or creates it when it is missing or differs from the pinned versions, and loads the
#     operator image built from this checkout: see hack/e2e/cluster.sh.
#  4. It runs the steps of the e2e job of .github/workflows/main.yaml in the same order.
#
# A failed run leaves the cluster as it is, to be looked at. The next run resets it.
#
# The kubeconfig of the cluster is kept in a file of its own, so the current context of ~/.kube/config is neither
# used nor changed. To look at the cluster: KUBECONFIG=~/.cache/kubernetesimal/e2e.kubeconfig kubectl ...
#
# Usage: local.sh
#
# Environment:
#   CLUSTER_NAME    the name of the kind cluster (default: e2e)
#   E2E_STATE_DIR   where the lock and the kubeconfig are kept (default: ~/.cache/kubernetesimal)
#
# Needs docker, kubectl, curl, flock, and Go. A user who was added to the docker group after the session started is
# switched to it with sg.
set -euo pipefail

cd "$(dirname "$0")/../.."

# Docker is needed to build and load the operator image, and by the tests themselves.
if ! docker info >/dev/null 2>&1; then
  if [ -z "${E2E_LOCAL_SG:-}" ] && command -v sg >/dev/null 2>&1 \
    && getent group docker | cut -d: -f4 | tr ',' '\n' | grep -qx "$(id -un)"; then
    echo "Docker is not reachable from this session. Running again in the docker group."
    export E2E_LOCAL_SG=1
    exec sg docker -c "$(printf '%q' "${PWD}/hack/e2e/local.sh")"
  fi
  echo "Docker is not reachable. The end-to-end tests need it." >&2
  exit 1
fi

export CLUSTER_NAME=${CLUSTER_NAME:-e2e}
state_dir=${E2E_STATE_DIR:-${HOME}/.cache/kubernetesimal}
mkdir -p "${state_dir}"

# Only one run at a time uses the cluster. The lock is released when this script exits, however it exits.
lock="${state_dir}/${CLUSTER_NAME}.lock"
exec 9>>"${lock}"
if ! flock --nonblock 9; then
  echo "Another end-to-end run holds ${lock}:"
  sed 's/^/  /' "${lock}.owner" 2>/dev/null || true
  echo "Waiting for it to finish."
  waited=0
  until flock --wait 60 9; do
    waited=$((waited + 1))
    echo "Still waiting for the other end-to-end run to finish (${waited} min)."
  done
fi
printf 'pid %s, started %s\ncheckout %s, branch %s\n' "$$" "$(date -u +%FT%TZ)" "${PWD}" \
  "$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo unknown)" >"${lock}.owner"

export KUBECONFIG="${state_dir}/${CLUSTER_NAME}.kubeconfig"
# The Go version of go.mod, as actions/setup-go uses it in CI.
export GOTOOLCHAIN=${GOTOOLCHAIN:-go$(go list -m -f '{{.GoVersion}}')}

summary=()
start=${SECONDS}
step() {
  local name=$1 began=${SECONDS}
  shift
  echo
  echo "=== ${name}"
  if ! "$@"; then
    summary+=("FAIL  ${name} ($((SECONDS - began))s)")
    report
    echo "The cluster is left as it is. To look at it: KUBECONFIG=${KUBECONFIG} kubectl ..." >&2
    exit 1
  fi
  summary+=("PASS  ${name} ($((SECONDS - began))s)")
}
report() {
  echo
  echo "=== Summary ($((SECONDS - start))s)"
  printf '%s\n' "${summary[@]}"
}

kind=$(hack/e2e/kind.sh)
if "${kind}" get clusters 2>/dev/null | grep -qx "${CLUSTER_NAME}"; then
  "${kind}" export kubeconfig --name "${CLUSTER_NAME}" >/dev/null
  step "Reset the cluster" hack/e2e/reset.sh
fi
step "Create or reuse a cluster with KubeVirt" hack/e2e/cluster.sh
step "Install the operator" make e2e E2E_RUN='^TestInstall$'
step "Import the boot image of the etcd virtual machines" hack/e2e/image.sh
step "Run the tests of etcd clusters" make e2e E2E_RUN='^TestEtcd'
step "Check what the operator did" make e2e E2E_RUN='^(TestMetricsAreNotExposed|TestNoTraces)$'
report
