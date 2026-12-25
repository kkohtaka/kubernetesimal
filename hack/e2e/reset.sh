#!/usr/bin/env bash
# Removes what earlier end-to-end runs left in the cluster of the current kubeconfig, so that a reused cluster is in
# the state that hack/e2e/cluster.sh leaves a new one in: the operator is not installed, no object of its kinds
# exists, the namespaces of the tests are gone or hold only the boot image, and the operator image is not loaded. The
# network plugin, KubeVirt, and, where hack/e2e/image.sh ran for a probe, the Containerized Data Importer and the boot
# image that it imported stay. The end-to-end tests themselves boot from the containerDisk and need no import.
#
# This is for a development machine, see hack/e2e/local.sh. CI always starts with a new cluster.
#
# Usage: reset.sh
#
# Needs kubectl and docker.
set -euo pipefail

CLUSTER_NAME=${CLUSTER_NAME:-e2e}

group=kubernetesimal.kkohtaka.org
operator_namespace=kubernetesimal
# What the tests create objects in. See test/e2e.
install_namespace=e2e-install
etcd_namespace=e2e-etcd
# What hack/e2e/image.sh creates in etcd_namespace.
boot_image=boot-image

cd "$(dirname "$0")/../.."

# Objects of the operator's kinds go first, while the operator may still run and remove its finalizers when the
# virtual machines and the other objects of an Etcd object are gone. Whatever is left after that is forced.
if kubectl get customresourcedefinition "etcds.${group}" >/dev/null 2>&1; then
  echo "Deleting the objects of the operator's kinds."
  # Without a running operator, nothing would remove the finalizers, so there is nothing to wait for.
  wait=10s
  if [ "$(kubectl -n "${operator_namespace}" get deployment kubernetesimal-controller-manager \
    -o jsonpath='{.status.availableReplicas}' 2>/dev/null || true)" -gt 0 ] 2>/dev/null; then
    wait=5m
  fi
  kubectl delete "etcds.${group}" --all-namespaces --all --timeout="${wait}" || true
  for resource in $(kubectl api-resources --api-group="${group}" -o name); do
    objects=$(kubectl get "${resource}" --all-namespaces \
      -o jsonpath='{range .items[*]}{.metadata.namespace}{" "}{.metadata.name}{"\n"}{end}')
    if [ -z "${objects}" ]; then
      continue
    fi
    while read -r namespace name; do
      kubectl -n "${namespace}" patch "${resource}" "${name}" --type=merge \
        -p '{"metadata":{"finalizers":null}}' >/dev/null || true
    done <<<"${objects}"
    kubectl delete "${resource}" --all-namespaces --all --ignore-not-found --wait=false
  done
fi

echo "Uninstalling the operator."
kubectl delete namespace "${operator_namespace}" "${install_namespace}" --ignore-not-found --timeout=5m
kubectl get customresourcedefinitions,clusterroles,clusterrolebindings \
  -o name | { grep -e "\.${group}$" -e '/kubernetesimal-' || true; } \
  | xargs -r kubectl delete --ignore-not-found --timeout=5m

# The boot image takes minutes to import again, so the namespace of the etcd tests is emptied instead of deleted,
# unless the image was never imported.
phase=$(kubectl -n "${etcd_namespace}" get datavolume "${boot_image}" -o jsonpath='{.status.phase}' 2>/dev/null || true)
if [ "${phase}" = Succeeded ]; then
  echo "Deleting everything in the namespace ${etcd_namespace} but the boot image."
  resources=$(kubectl api-resources --namespaced --verbs=list,delete -o name \
    | grep -v -x -e events -e events.events.k8s.io | paste -sd, -)
  # A kind that cannot be listed is reported, and does not keep the others from being deleted.
  objects=$(kubectl -n "${etcd_namespace}" get "${resources}" -o name) || true
  { grep -v -x \
    -e "datavolume.cdi.kubevirt.io/${boot_image}" \
    -e "persistentvolumeclaim/${boot_image}" \
    -e serviceaccount/default \
    -e configmap/kube-root-ca.crt \
    -e '' \
    <<<"${objects}" || true; } | xargs -r kubectl -n "${etcd_namespace}" delete --ignore-not-found --timeout=5m
else
  kubectl delete namespace "${etcd_namespace}" --ignore-not-found --timeout=5m
fi

echo "Removing the operator image from the nodes."
for node in $(docker ps --quiet --filter "label=io.x-k8s.kind.cluster=${CLUSTER_NAME}"); do
  docker exec "${node}" crictl rmi docker.io/library/kubernetesimal:e2e >/dev/null 2>&1 || true
done
