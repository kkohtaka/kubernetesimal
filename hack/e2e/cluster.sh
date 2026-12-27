#!/usr/bin/env bash
# Creates the cluster that the end-to-end tests run in: a kind cluster with a network plugin and KubeVirt, which is
# all that the operator needs, and with the operator image built from this checkout. See ADR 0003. The tests
# themselves install the operator.
#
# A cluster of the same name that exists already is reused when it has the pinned node image, Calico, and KubeVirt,
# and is deleted and created again when it does not. Either way the operator image is built and loaded again. This
# is for a development machine, see hack/e2e/local.sh. CI always starts without a cluster.
#
# In a run of e2e-vm (E2E_VM_RUN is set), Docker and the kind cluster are those of the run's virtual machine, reached
# through DOCKER_HOST, and the kubeconfig is the one that e2e-vm wrote, with the API server at a forwarded port. The
# cluster was made with this script when the golden image of the virtual machine was built, so it is reused, never
# created: when it is missing or differs from the pinned versions, the script fails and says to build the golden
# image again. See hack/e2e/local.sh.
#
# Usage: cluster.sh
#
# Needs docker, kubectl, and curl. Downloads kind into bin/, see hack/e2e/kind.sh, and the manifests of Calico and
# KubeVirt with hack/e2e/download.sh, which tries again when a download fails. In a run of e2e-vm, also ssh.
set -euo pipefail

# The versions are pinned, and updated like other dependencies. The Kubernetes version is that of the node image.
KIND_NODE_IMAGE=kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5
CALICO_VERSION=v3.33.1
KUBEVIRT_VERSION=v1.10.0

CLUSTER_NAME=${CLUSTER_NAME:-e2e}

cd "$(dirname "$0")/../.."

# Virtual machines are never emulated: that is an order of magnitude slower, and fails somewhere else. KVM is needed
# where the kind nodes run: in a run of e2e-vm, that is its virtual machine, which e2e-vm's ssh reaches by name.
if [ -n "${E2E_VM_RUN:-}" ]; then
  if ! ssh "${E2E_VM_SSH_HOST:?E2E_VM_RUN is set but E2E_VM_SSH_HOST is not}" \
    'test -r /dev/kvm && test -w /dev/kvm'; then
    echo "/dev/kvm is missing or not usable in the virtual machine of the e2e-vm run ${E2E_VM_RUN}. The end-to-end" \
      "tests need hardware virtualization: the virtual machine needs nested virtualization." >&2
    exit 1
  fi
elif [ ! -r /dev/kvm ] || [ ! -w /dev/kvm ]; then
  echo "/dev/kvm is missing or not usable by $(id -un). The end-to-end tests need hardware virtualization." >&2
  exit 1
fi

kind=$(hack/e2e/kind.sh)

# mismatch prints why the existing cluster differs from the pinned versions, and nothing when it does not.
mismatch() {
  local node calico kubevirt
  node=$(docker inspect --format '{{.Config.Image}}' "${CLUSTER_NAME}-control-plane" 2>/dev/null || true)
  if [ "${node}" != "${KIND_NODE_IMAGE}" ]; then
    echo "its node image is '${node}', not ${KIND_NODE_IMAGE}"
    return
  fi
  calico=$(kubectl -n kube-system get daemonset calico-node \
    -o jsonpath='{.spec.template.spec.containers[0].image}' 2>/dev/null || true)
  if [ "${calico##*:}" != "${CALICO_VERSION}" ]; then
    echo "its Calico is '${calico}', not ${CALICO_VERSION}"
    return
  fi
  kubevirt=$(kubectl -n kubevirt get kubevirt kubevirt \
    -o jsonpath='{.status.observedKubeVirtVersion}' 2>/dev/null || true)
  if [ "${kubevirt}" != "${KUBEVIRT_VERSION}" ]; then
    echo "its KubeVirt is '${kubevirt}', not ${KUBEVIRT_VERSION}"
    return
  fi
  if ! kubectl -n kubevirt wait kubevirt kubevirt --for=condition=Available --timeout=60s >/dev/null 2>&1; then
    echo "its KubeVirt is not available"
  fi
}

# rebuild_golden fails, saying why the cluster of an e2e-vm run cannot be used and how to build the golden image again.
rebuild_golden() {
  echo "The kind cluster ${CLUSTER_NAME} of the e2e-vm run ${E2E_VM_RUN} cannot be reused: $1. It comes from the" \
    "golden image of the virtual machine, so build that again from this checkout and rerun:" \
    "e2e-vm golden build kubernetesimal --checkout ${PWD}" >&2
  exit 1
}

reuse=false
if [ -n "${E2E_VM_RUN:-}" ]; then
  # The kubeconfig of the run reaches the API server through a forwarded port. 'kind export kubeconfig' would
  # replace it with the port inside the virtual machine.
  if ! "${kind}" get clusters 2>/dev/null | grep -qx "${CLUSTER_NAME}"; then
    rebuild_golden "the virtual machine has no such cluster"
  fi
  reason=$(mismatch)
  if [ -n "${reason}" ]; then
    rebuild_golden "${reason}"
  fi
  echo "Reusing the kind cluster ${CLUSTER_NAME} of the e2e-vm run ${E2E_VM_RUN}: it has the pinned node image," \
    "Calico, and KubeVirt."
  reuse=true
elif "${kind}" get clusters 2>/dev/null | grep -qx "${CLUSTER_NAME}"; then
  "${kind}" export kubeconfig --name "${CLUSTER_NAME}"
  reason=$(mismatch)
  if [ -z "${reason}" ]; then
    echo "Reusing the kind cluster ${CLUSTER_NAME}: it has the pinned node image, Calico, and KubeVirt."
    reuse=true
  else
    echo "Deleting the kind cluster ${CLUSTER_NAME} to create it again: ${reason}."
    "${kind}" delete cluster --name "${CLUSTER_NAME}"
  fi
fi

manifests=
if [ "${reuse}" = false ]; then
  # The manifests are downloaded before anything is created, and applied from these files, so that only the download
  # is tried again: a download that fails for good stops the setup before it changes the cluster, and no manifest is
  # applied twice or in part.
  manifests=$(mktemp -d)
  trap 'rm -rf "${manifests}"' EXIT
  hack/e2e/download.sh \
    "https://raw.githubusercontent.com/projectcalico/calico/${CALICO_VERSION}/manifests/calico.yaml" \
    "${manifests}/calico.yaml"
  kubevirt="https://github.com/kubevirt/kubevirt/releases/download/${KUBEVIRT_VERSION}"
  hack/e2e/download.sh "${kubevirt}/kubevirt-operator.yaml" "${manifests}/kubevirt-operator.yaml"
  hack/e2e/download.sh "${kubevirt}/kubevirt-cr.yaml" "${manifests}/kubevirt-cr.yaml"

  # The node only becomes ready once the network plugin is installed.
  "${kind}" create cluster --name "${CLUSTER_NAME}" --image "${KIND_NODE_IMAGE}" --config hack/e2e/kind.yaml

  kubectl apply -f "${manifests}/calico.yaml"
  kubectl wait nodes --all --for=condition=Ready --timeout=10m
  kubectl -n kube-system wait deployment --all --for=condition=Available --timeout=10m
fi

docker build --quiet --tag kubernetesimal:e2e .
"${kind}" load docker-image --name "${CLUSTER_NAME}" kubernetesimal:e2e

if [ "${reuse}" = false ]; then
  kubectl create -f "${manifests}/kubevirt-operator.yaml"
  kubectl create -f "${manifests}/kubevirt-cr.yaml"

  kubectl -n kubevirt wait kubevirt kubevirt --for=condition=Available --timeout=15m
fi

# KubeVirt is installed without emulation, so it schedules a virtual machine only on a node that offers KVM through
# its device plugin. Without this check a missing KVM shows up much later, as a virtual machine that stays pending.
if [ "$(kubectl get kubevirt -n kubevirt kubevirt -o jsonpath='{.spec.configuration.developerConfiguration.useEmulation}')" = "true" ]; then
  echo "KubeVirt is configured to emulate virtual machines. The end-to-end tests need hardware virtualization." >&2
  exit 1
fi
for attempt in $(seq 1 60); do
  kvm=$(kubectl get nodes -o jsonpath='{range .items[*]}{.status.allocatable.devices\.kubevirt\.io/kvm}{"\n"}{end}' \
    | grep -c -v -e '^$' -e '^0$' || true)
  if [ "${kvm}" -gt 0 ]; then
    break
  fi
  if [ "${attempt}" -eq 60 ]; then
    echo "No node of the cluster offers KVM to KubeVirt (devices.kubevirt.io/kvm), although /dev/kvm is usable on" \
      "the host. The end-to-end tests need hardware virtualization." >&2
    kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}{": "}{.status.allocatable}{"\n"}{end}' >&2
    exit 1
  fi
  sleep 5
done
