#!/usr/bin/env bash
# Runs the end-to-end tests on a development machine, the way the main workflow runs them. Run it with
# 'make e2e-local'.
#
# By default each run gets a throwaway virtual machine of its own, made with e2e-vm, a tool of the owner's machines
# that is not part of this repository: the virtual machine boots from a golden image that holds Docker and a kind
# cluster made with hack/e2e/cluster.sh and image.sh, and e2e-vm removes it when the run ends. Runs share nothing, so
# several can go at the same time, from any checkout or worktree. This script finds e2e-vm on PATH, or at E2E_VM, and
# runs itself again through 'e2e-vm run kubernetesimal', which sets E2E_VM_RUN, DOCKER_HOST, and KUBECONFIG for the
# virtual machine. Inside the run:
#
#  1. It reuses the kind cluster of the virtual machine, which must have the pinned versions, and loads the operator
#     image built from this checkout: see hack/e2e/cluster.sh. When the versions differ, it fails and says to build
#     the golden image again (e2e-vm golden build kubernetesimal --checkout .).
#  2. It runs every group of end-to-end tests of hack/e2e/shards on that one cluster, in the order of
#     'go run ./hack/testshard e2e-groups': first, the shards in the order of the file, the extra groups, and last.
#     CI runs each shard on a cluster of its own, between first and last, and no extra group. E2E_GROUPS runs only
#     the groups it names, in its order.
#
# A failed run removes the virtual machine, unless E2E_KEEP=1: then e2e-vm keeps it to be looked at, and prints how
# to reach it and how to remove it. Before that, the run keeps the log of the operator and the objects it manages in a
# directory of this machine, under E2E_LOGS_DIR, and prints where, with the results of the conformance tests if
# there are any.
#
# Without e2e-vm, set E2E_LOCAL_KIND=1 to run in a kind cluster of the machine's own Docker instead, which stays
# between runs:
#
#  1. It waits until no other run on the machine holds the lock, from any checkout or worktree, since they share the
#     cluster.
#  2. It removes what earlier runs left in the cluster, if the cluster exists: see hack/e2e/reset.sh.
#  3. It reuses the cluster, or creates it when it is missing or differs from the pinned versions, and loads the
#     operator image built from this checkout: see hack/e2e/cluster.sh.
#  4. It runs the groups of end-to-end tests of hack/e2e/shards on the cluster, as in step 2 above.
#
# There, a failed run leaves the cluster as it is, to be looked at, and the next run resets it. The kubeconfig of the
# cluster is kept in a file of its own, so the current context of ~/.kube/config is neither used nor changed. To look
# at the cluster: KUBECONFIG=~/.cache/kubernetesimal/e2e.kubeconfig kubectl ...
#
# Usage: local.sh
#
# Environment:
#   E2E_VM          the path of e2e-vm (default: e2e-vm on PATH)
#   E2E_KEEP        1 to keep the virtual machine of a failed run
#   E2E_GROUPS      the groups of hack/e2e/shards to run, separated by spaces, in this order (default: all of them,
#                   in the order of 'go run ./hack/testshard e2e-groups'). 'make conformance-local' sets it to
#                   "first conformance last".
#   E2E_CONFORMANCE, E2E_CONFORMANCE_FOCUS, E2E_CONFORMANCE_DIR, E2E_CONFORMANCE_DENYLIST, E2E_CONFORMANCE_TIMEOUT
#                   the settings of the conformance tests of the group conformance: see hack/conformance/run.sh
#   E2E_TIMEOUT     the time limit of 'go test' for each group (default: 60m, and 90m for the group conformance)
#   E2E_LOGS_DIR    where a failed run keeps the log of the operator and the objects, in a directory of its own
#                   (default: ~/.cache/kubernetesimal/e2e-logs)
#   E2E_BOOT_IMAGE  the boot image of the etcd virtual machines: empty for the reference image, or fedora for the
#                   second image, which the tests boot from as a containerDisk (see test/e2e/etcd_test.go)
#   E2E_LOCAL_KIND  1 to use a kind cluster of the machine's own Docker instead of e2e-vm
#   CLUSTER_NAME    with E2E_LOCAL_KIND, the name of the kind cluster (default: e2e)
#   E2E_STATE_DIR   with E2E_LOCAL_KIND, where the lock and the kubeconfig are kept (default: ~/.cache/kubernetesimal)
#
# Needs docker, kubectl, curl, and Go; with e2e-vm, also e2e-vm and what it needs; with E2E_LOCAL_KIND, also flock
# and a Docker daemon. A user who was added to the docker group after the session started is switched to it with sg.
set -euo pipefail

cd "$(dirname "$0")/../.."

if [ -z "${E2E_VM_RUN:-}" ] && [ "${E2E_LOCAL_KIND:-}" != 1 ]; then
  e2e_vm=${E2E_VM:-$(command -v e2e-vm || true)}
  if [ -z "${e2e_vm}" ] || [ ! -x "${e2e_vm}" ]; then
    echo "e2e-vm was not found${E2E_VM:+ at ${E2E_VM}}. 'make e2e-local' runs the end-to-end tests in a throwaway" \
      "virtual machine made with e2e-vm: put it on PATH or set E2E_VM to its path. To use a kind cluster of this" \
      "machine's own Docker instead, set E2E_LOCAL_KIND=1. See hack/e2e/local.sh." >&2
    exit 1
  fi
  keep=()
  if [ "${E2E_KEEP:-}" = 1 ]; then
    keep=(--keep)
  fi
  # The golden image is chosen by the versions that this checkout pins, so a run never starts from another cluster.
  exec "${e2e_vm}" run kubernetesimal --checkout . "${keep[@]}" -- hack/e2e/local.sh
fi

# Docker is needed to build and load the operator image, and by the tests themselves.
if ! docker info >/dev/null 2>&1; then
  if [ -z "${E2E_VM_RUN:-}" ] && [ -z "${E2E_LOCAL_SG:-}" ] && command -v sg >/dev/null 2>&1 \
    && getent group docker | cut -d: -f4 | tr ',' '\n' | grep -qx "$(id -un)"; then
    echo "Docker is not reachable from this session. Running again in the docker group."
    export E2E_LOCAL_SG=1
    exec sg docker -c "$(printf '%q' "${PWD}/hack/e2e/local.sh")"
  fi
  echo "Docker is not reachable. The end-to-end tests need it." >&2
  exit 1
fi

if [ -n "${E2E_VM_RUN:-}" ]; then
  # The kind cluster that the golden image holds, and the kubeconfig that e2e-vm wrote for it. Nothing else uses the
  # virtual machine, so there is no lock, and it is new, so there is nothing to reset.
  export CLUSTER_NAME=e2e
else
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
fi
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
    keep_logs
    report
    if [ -n "${E2E_VM_RUN:-}" ]; then
      if [ "${E2E_KEEP:-}" != 1 ]; then
        echo "e2e-vm removes the virtual machine ${E2E_VM_RUN}. To keep a failed run, run again with E2E_KEEP=1." >&2
      fi
    else
      echo "The cluster is left as it is. To look at it: KUBECONFIG=${KUBECONFIG} kubectl ..." >&2
    fi
    exit 1
  fi
  summary+=("PASS  ${name} ($((SECONDS - began))s)")
}
# keep_logs keeps what a failed run leaves to be looked at, since the virtual machine goes with the run: the log of the
# operator, with the time of each line, including what a container logged before a restart, and the objects of the
# operator and of KubeVirt, the Pods, and the events. It keeps no Secret, and leaves out any line of the log that looks
# like a private key or a kubeconfig, which the operator must never log anyway. It also keeps the logs of the Pods of
# the operator that the tests replaced, which they keep in e2e-operator-logs as replaced-*.log (see keepOperatorLog in
# test/e2e), with the same filter, and the diagnostics that TestEtcdMinorUpgrade keeps there after a failure.
keep_logs() {
  local dir pod
  dir="${E2E_LOGS_DIR:-${HOME}/.cache/kubernetesimal/e2e-logs}/$(date -u +%Y%m%dT%H%M%SZ)-${E2E_VM_RUN:-${CLUSTER_NAME}}"
  mkdir -p "${dir}" || return 0
  for pod in $(kubectl -n kubernetesimal get pods -l control-plane=controller-manager \
    -o jsonpath='{.items[*].metadata.name}' 2>/dev/null); do
    {
      kubectl -n kubernetesimal logs "${pod}" --all-containers --timestamps --previous 2>/dev/null || true
      kubectl -n kubernetesimal logs "${pod}" --all-containers --timestamps --tail=-1 2>&1 || true
    } | grep -v -e 'PRIVATE KEY' -e 'client-key-data' -e 'client-certificate-data' \
      >"${dir}/operator-${pod}.log" || true
  done
  cp e2e-operator-logs/replaced-*.log "${dir}/" 2>/dev/null || true
  # TestEtcdMinorUpgrade keeps the journals of etcd, the events, and the log of the operator of a failed run there.
  cp -R e2e-operator-logs/etcd-minor-upgrade-* "${dir}/" 2>/dev/null || true
  kubectl get etcd,etcdnodedeployment,etcdnodeset,etcdnode,controlplane -A -o yaml >"${dir}/objects.yaml" 2>&1 || true
  kubectl get nodepool,workernodedeployment,workernodeset,workernode -A -o yaml >"${dir}/node-pools.yaml" 2>&1 || true
  kubectl get vm,vmi -A -o yaml >"${dir}/virtual-machines.yaml" 2>&1 || true
  kubectl get pods -A -o wide >"${dir}/pods.txt" 2>&1 || true
  kubectl get events -A --sort-by=.lastTimestamp >"${dir}/events.txt" 2>&1 || true
  # The results of the conformance tests stay in the checkout too, until the next run replaces them.
  local results=${E2E_CONFORMANCE_DIR:-conformance-results}
  results=${results%/}
  for kept in "${results}" "${results}.withheld"; do
    if [ -d "${kept}" ]; then
      cp -R "${kept}" "${dir}/" || true
    fi
  done
  echo "The log of the operator and the objects of the failed run are kept in ${dir}." >&2
}
report() {
  echo
  echo "=== Summary ($((SECONDS - start))s)"
  printf '%s\n' "${summary[@]}"
}

# The tests keep the logs of the Pods of the operator that they replace here, and keep_logs copies them, so that a
# failed run keeps its own and none of an earlier run.
rm -rf e2e-operator-logs

if [ -z "${E2E_VM_RUN:-}" ]; then
  kind=$(hack/e2e/kind.sh)
  if "${kind}" get clusters 2>/dev/null | grep -qx "${CLUSTER_NAME}"; then
    "${kind}" export kubeconfig --name "${CLUSTER_NAME}" >/dev/null
    step "Reset the cluster" hack/e2e/reset.sh
  fi
fi
step "Create or reuse a cluster with KubeVirt" hack/e2e/cluster.sh
groups=${E2E_GROUPS:-$(go run ./hack/testshard e2e-groups)}
for group in ${groups}; do
  # The group conformance starts two clusters one after the other, on a machine that other runs share, so a local run
  # gives it 90 minutes instead of 60 (#655). CI keeps its own limits.
  if [ "${group}" = conformance ] && [ -z "${E2E_TIMEOUT:-}" ]; then
    step "Run the end-to-end tests of the group ${group}" env E2E_TIMEOUT=90m hack/e2e/group.sh "${group}"
  else
    step "Run the end-to-end tests of the group ${group}" hack/e2e/group.sh "${group}"
  fi
done
report
