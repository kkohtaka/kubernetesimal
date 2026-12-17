#!/usr/bin/env bash
# Installs the Containerized Data Importer into the cluster of the current kubeconfig, and imports the boot image of
# the etcd virtual machines into the namespace where the end-to-end tests of docs/specs/etcd create Etcd objects. See
# hack/e2e/image.yaml for the image, and the preconditions in docs/specs/etcd/spec.md for what it has to be.
#
# It runs after the operator is installed: the operator does not need the importer, see INST-002, only the Etcd
# objects that the tests create need an image.
#
# It can run again on a cluster that has the importer and the image already.
#
# Usage: image.sh
#
# Needs kubectl.
set -euo pipefail

# The version is pinned, and updated like other dependencies.
CDI_VERSION=v1.66.1

cd "$(dirname "$0")/../.."

cdi="https://github.com/kubevirt/containerized-data-importer/releases/download/${CDI_VERSION}"
# A cluster that is reused, see hack/e2e/cluster.sh, may have the importer already.
if kubectl get cdi cdi >/dev/null 2>&1; then
  echo "Reusing the Containerized Data Importer of the cluster."
else
  kubectl create -f "${cdi}/cdi-operator.yaml"
  kubectl create -f "${cdi}/cdi-cr.yaml"
fi
kubectl -n cdi wait cdi cdi --for=condition=Available --timeout=15m
installed=$(kubectl get cdi cdi -o jsonpath='{.status.observedVersion}')
if [ "${installed}" != "${CDI_VERSION}" ]; then
  # In a run of e2e-vm, the cluster comes from the golden image of the virtual machine. See hack/e2e/cluster.sh.
  if [ -n "${E2E_VM_RUN:-}" ]; then
    echo "The cluster has the Containerized Data Importer ${installed}, not ${CDI_VERSION}. It comes from the golden" \
      "image of the e2e-vm run ${E2E_VM_RUN}; build that again from this checkout and rerun:" \
      "e2e-vm golden build kubernetesimal --checkout ${PWD}" >&2
  else
    echo "The cluster has the Containerized Data Importer ${installed}, not ${CDI_VERSION}. Delete the cluster to" \
      "create it again: kind delete cluster --name ${CLUSTER_NAME:-e2e}" >&2
  fi
  exit 1
fi

# The webhook of the importer can refuse requests for a moment after it reports that it is available.
for attempt in $(seq 1 12); do
  if kubectl apply -f hack/e2e/image.yaml; then
    break
  fi
  if [ "${attempt}" -eq 12 ]; then
    echo "The boot image could not be created." >&2
    exit 1
  fi
  echo "Attempt ${attempt} to create the boot image failed. Retrying."
  sleep 10
done
kubectl -n e2e-etcd wait datavolume fedora --for=jsonpath='{.status.phase}'=Succeeded --timeout=20m
