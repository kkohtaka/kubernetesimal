#!/usr/bin/env bash
# Builds the node image of ADR 0009 (docs/adr/0009-os-images-of-the-virtual-machines.md) as a containerDisk, on a
# development machine: 'make node-image' runs it.
#
# It takes the disk of the Ubuntu 26.04 base from its containerDisk on quay.io/containerdisks, pinned by digest, boots
# it under QEMU with KVM through Packer (hack/nodeimage/node-image.pkr.hcl), which runs hack/nodeimage/install.sh in
# it, checks the result with hack/nodeimage/check.sh, and packages the disk as a containerDisk: the disk under /disk/,
# owned by the user that KubeVirt runs QEMU as. The image is tagged <repository>:<Kubernetes version>-<build date>,
# such as ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261222, so that its tag carries the full version of the
# kubelet and kubeadm in it.
#
# Needs a usable /dev/kvm, docker with a running daemon, qemu-system-x86_64, qemu-img, xorriso, jq, python3, curl,
# unzip, ssh, and ssh-keygen. On Ubuntu: apt-get install qemu-system-x86 qemu-utils xorriso jq python3 curl unzip
# openssh-client. Packer is downloaded into bin/ when the pinned version is not on PATH.
#
# Usage: build.sh
#
# Environment:
#   KUBERNETES_VERSION  the full version of the kubelet and kubeadm (default: v1.37.0)
#   IMAGE_REPOSITORY    the repository of the containerDisk (default: ghcr.io/kkohtaka/kubernetesimal/node-image)
#   IMAGE_TAG           the tag of the containerDisk (default: <KUBERNETES_VERSION>-<today in UTC, as YYYYMMDD>)
#   BASE_IMAGE          the containerDisk of the base (default: Ubuntu 26.04, pinned below)
#   DISK_SIZE           the size of the disk, which is also the size of a disk booted from the containerDisk
#                       (default: 8G)
#   CHECK               false to skip hack/nodeimage/check.sh (default: true)
#   PUSH                true to push the containerDisk, which needs docker to be logged in (default: false)
#   OUTPUT              a directory to keep the disk in, as disk.qcow2 (default: the disk is not kept)
set -euo pipefail

KUBERNETES_VERSION=${KUBERNETES_VERSION:-v1.37.0}
KUBERNETES_VERSION=v${KUBERNETES_VERSION#v}
IMAGE_REPOSITORY=${IMAGE_REPOSITORY:-ghcr.io/kkohtaka/kubernetesimal/node-image}
IMAGE_TAG=${IMAGE_TAG:-${KUBERNETES_VERSION}-$(date -u +%Y%m%d)}
# The tag 26.04 that quay.io/containerdisks published on 2026-12-15.
BASE_IMAGE=${BASE_IMAGE:-quay.io/containerdisks/ubuntu:26.04@sha256:9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a}
DISK_SIZE=${DISK_SIZE:-8G}
CHECK=${CHECK:-true}
PUSH=${PUSH:-false}
OUTPUT=${OUTPUT:-}
PACKER_VERSION=1.16.3

if ! [[ "${KUBERNETES_VERSION}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "KUBERNETES_VERSION=${KUBERNETES_VERSION} is not a full Kubernetes version such as v1.37.0." >&2
  exit 2
fi
image=${IMAGE_REPOSITORY}:${IMAGE_TAG}

cd "$(dirname "$0")/../.."
repo=${PWD}

log() { echo "[build.sh $(date -u +%T)] $*"; }
mib() { echo $(($1 / 1048576)); }

for tool in docker qemu-system-x86_64 qemu-img xorriso jq python3 curl unzip ssh ssh-keygen; do
  if ! command -v "${tool}" >/dev/null; then
    echo "${tool} is missing. See the comment at the top of $0 for what to install." >&2
    exit 1
  fi
done
if [ ! -r /dev/kvm ] || [ ! -w /dev/kvm ]; then
  echo "/dev/kvm is missing or not usable by $(id -un). Packer needs hardware virtualization." >&2
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT

# ---------------------------------------------------------------------------------------------------------------------
# Packer, at the pinned version.

packer=$(command -v packer || true)
if [ -z "${packer}" ] || ! grep -q "v${PACKER_VERSION}" <<<"$("${packer}" version)"; then
  # Its directory names the version, and the file is renamed into place once it is complete, because worktrees may
  # share bin/ (see orca.yaml).
  packer=${repo}/bin/packer-${PACKER_VERSION}/packer
  if [ ! -x "${packer}" ]; then
    log "Downloading Packer ${PACKER_VERSION}."
    mkdir -p "$(dirname "${packer}")"
    curl -fsSL -o "${work}/packer.zip" \
      "https://releases.hashicorp.com/packer/${PACKER_VERSION}/packer_${PACKER_VERSION}_linux_amd64.zip"
    unzip -o -q "${work}/packer.zip" packer -d "${work}"
    mv -f "${work}/packer" "${packer}.tmp.$$"
    mv -f "${packer}.tmp.$$" "${packer}"
    rm -f "${work}/packer.zip"
  fi
fi

# ---------------------------------------------------------------------------------------------------------------------
# The base: the disk inside its containerDisk.

log "Pulling the base ${BASE_IMAGE}."
docker pull --quiet "${BASE_IMAGE}" >/dev/null
container=$(docker create "${BASE_IMAGE}" /no-entrypoint)
mkdir -p "${work}/base"
# The disk belongs to the user that KubeVirt runs QEMU as. Unpacked without its owner, it belongs to this user.
docker cp "${container}:/disk" - | tar -x -C "${work}/base" --no-same-owner --strip-components=1
docker rm "${container}" >/dev/null
chmod -R u+rw "${work}/base"
base=$(find "${work}/base" -type f | head -n 1)
if [ -z "${base}" ]; then
  echo "The containerDisk ${BASE_IMAGE} has no file under /disk/." >&2
  exit 1
fi

# ---------------------------------------------------------------------------------------------------------------------
# The build. Packer logs in as the default user of the base, with a key that cloud-init installs from a NoCloud seed.

log "Building the node image for Kubernetes ${KUBERNETES_VERSION} with Packer."
start=$(date +%s)
ssh-keygen -q -t ed25519 -N '' -f "${work}/packer-key"
mkdir -p "${work}/seed"
cat >"${work}/seed/user-data" <<EOF
#cloud-config
ssh_authorized_keys:
  - $(cat "${work}/packer-key.pub")
EOF
echo "instance-id: node-image-build" >"${work}/seed/meta-data"
"${packer}" init "${repo}/hack/nodeimage/node-image.pkr.hcl"
"${packer}" build -color=false \
  -var "base=${base}" \
  -var "kubernetes_version=${KUBERNETES_VERSION}" \
  -var "disk_size=${DISK_SIZE}" \
  -var "install_script=${repo}/hack/nodeimage/install.sh" \
  -var "seed=${work}/seed" \
  -var "ssh_key=${work}/packer-key" \
  -var "output=${work}/packer-output" \
  "${repo}/hack/nodeimage/node-image.pkr.hcl"
mv "${work}/packer-output/disk.qcow2" "${work}/disk.qcow2"
rm -rf "${work}/packer-output" "${work}/base"
log "Built in $(($(date +%s) - start)) s."

if [ "${CHECK}" != false ]; then
  "${repo}/hack/nodeimage/check.sh" "${work}/disk.qcow2" "${KUBERNETES_VERSION}"
fi

# ---------------------------------------------------------------------------------------------------------------------
# The containerDisk.

cat >"${work}/Dockerfile" <<'EOF'
FROM scratch
ADD --chown=107:107 disk.qcow2 /disk/
EOF
log "Packaging the disk as the containerDisk ${image}."
docker build --quiet --tag "${image}" --file "${work}/Dockerfile" "${work}" >/dev/null
disk_info=$(qemu-img info --output json "${work}/disk.qcow2")
log "The disk is $(jq -r .format <<<"${disk_info}"), $(mib "$(jq '."virtual-size"' <<<"${disk_info}")") MiB virtual," \
  "$(mib "$(stat -c %s "${work}/disk.qcow2")") MiB as a file."

if [ -n "${OUTPUT}" ]; then
  mkdir -p "${OUTPUT}"
  mv "${work}/disk.qcow2" "${OUTPUT}/disk.qcow2"
  log "Kept the disk as ${OUTPUT}/disk.qcow2."
fi

if [ "${PUSH}" = true ]; then
  log "Pushing ${image}."
  docker push --quiet "${image}"
fi
log "Built ${image}."
