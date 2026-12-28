#!/usr/bin/env bash
# Installs the Containerized Data Importer into the cluster of the current kubeconfig, and imports the boot image of
# the etcd virtual machines into the namespace where the end-to-end tests of docs/specs/etcd create Etcd objects. See
# hack/e2e/boot-image/Dockerfile for the image, E2E_BOOT_IMAGE below for a second one, hack/e2e/image.yaml for how
# it is imported, and the preconditions in docs/specs/etcd/spec.md for what it has to be.
#
# It runs after the operator is installed: the operator does not need the importer, see INST-002, only the Etcd
# objects that the tests create need an image.
#
# It can run again on a cluster that has the importer and the image already. When the image of the cluster is not the
# one pinned, it is imported again.
#
# Usage: image.sh [<dockerfile> <volume> <size>]
#
# With arguments, it imports the image of the FROM line of <dockerfile> instead, into the DataVolume and the
# PersistentVolumeClaim <volume> of the size <size> in the same namespace. The end-to-end test of node pools does so
# for a node image that its nodes boot from (TestNodePool of test/e2e), since CI runs this script for no other test.
#
# Environment:
#   E2E_BOOT_IMAGE  without arguments, which boot image to import: empty for the reference image of
#                   hack/e2e/boot-image/Dockerfile, or the name of a second image, whose Dockerfile is
#                   hack/e2e/boot-image-<name>/Dockerfile. Only fedora exists; a scheduled workflow runs the end-to-end
#                   tests against it (issue #474).
#
# Needs kubectl.
set -euo pipefail

if [ "$#" -ne 0 ] && [ "$#" -ne 3 ]; then
  echo "usage: $0 [<dockerfile> <volume> <size>]" >&2
  exit 2
fi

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

# The DataVolume and the PersistentVolumeClaim of the image, which test/e2e names too, and their size.
volume=boot-image
size=8Gi
if [ "$#" -eq 3 ]; then
  dockerfile=$1
  volume=$2
  size=$3
  if [ ! -r "${dockerfile}" ]; then
    echo "${dockerfile} does not exist." >&2
    exit 1
  fi
else
  dockerfile=hack/e2e/boot-image${E2E_BOOT_IMAGE:+-${E2E_BOOT_IMAGE}}/Dockerfile
  if [ ! -r "${dockerfile}" ]; then
    echo "E2E_BOOT_IMAGE=${E2E_BOOT_IMAGE:-} names no boot image: ${dockerfile} does not exist." >&2
    exit 1
  fi
fi
# The image of the FROM line, which Dependabot keeps up to date.
boot_image=$(sed -n 's/^FROM[[:space:]]\{1,\}\([^[:space:]]\{1,\}\).*$/\1/p' "${dockerfile}")
if [ -z "${boot_image}" ]; then
  echo "${dockerfile} names no image." >&2
  exit 1
fi
echo "The image of ${volume} is ${boot_image}, from ${dockerfile}."
# The importer does not take a reference with both a tag and a digest. The tag only tells Dependabot the version.
if [[ "${boot_image}" == *@* ]]; then
  name=${boot_image%@*}
  if [[ "${name##*/}" == *:* ]]; then
    name=${name%:*}
  fi
  boot_image=${name}@${boot_image#*@}
fi
manifest=$(sed -e "s|BOOT_IMAGE|${boot_image}|" -e "s|VOLUME_NAME|${volume}|" -e "s|VOLUME_SIZE|${size}|" \
  hack/e2e/image.yaml)

# A reused cluster may still have the boot image under the name it had before the reference image, which named the
# distribution. It is not used any more, and takes room.
if [ "${volume}" = boot-image ] && kubectl -n e2e-etcd get datavolume fedora >/dev/null 2>&1; then
  echo "The cluster has the boot image under its earlier name, fedora. Deleting it."
  kubectl -n e2e-etcd delete datavolume fedora --timeout=5m
  kubectl -n e2e-etcd wait persistentvolumeclaim fedora --for=delete --timeout=5m
fi

# The source of a DataVolume cannot be changed, so a reused cluster with another image imports the pinned one again.
imported=$(kubectl -n e2e-etcd get datavolume "${volume}" -o jsonpath='{.spec.source.registry.url}' 2>/dev/null || true)
if kubectl -n e2e-etcd get datavolume "${volume}" >/dev/null 2>&1 && [ "${imported}" != "docker://${boot_image}" ]; then
  echo "The cluster has another image in ${volume}${imported:+ (${imported})}. Importing ${boot_image} again."
  kubectl -n e2e-etcd delete datavolume "${volume}" --timeout=5m
  kubectl -n e2e-etcd wait persistentvolumeclaim "${volume}" --for=delete --timeout=5m
fi

# The webhook of the importer can refuse requests for a moment after it reports that it is available.
for attempt in $(seq 1 12); do
  if kubectl apply -f - <<<"${manifest}"; then
    break
  fi
  if [ "${attempt}" -eq 12 ]; then
    echo "The DataVolume ${volume} could not be created." >&2
    exit 1
  fi
  echo "Attempt ${attempt} to create the DataVolume ${volume} failed. Retrying."
  sleep 10
done
kubectl -n e2e-etcd wait datavolume "${volume}" --for=jsonpath='{.status.phase}'=Succeeded --timeout=20m
