#!/usr/bin/env bash
# Builds the node image of ADR 0009 (docs/adr/0009-os-images-of-the-virtual-machines.md) as a containerDisk, on a
# development machine: 'make node-image' runs it.
#
# It takes the disk of the Ubuntu 26.04 base from its containerDisk on quay.io/containerdisks, pinned by digest in
# hack/nodeimage/base/Dockerfile, boots
# it under QEMU with KVM through Packer (hack/nodeimage/node-image.pkr.hcl), which runs hack/nodeimage/install.sh in
# it, checks the result with hack/nodeimage/check.sh, and packages the disk as a containerDisk: the disk under /disk/,
# owned by the user that KubeVirt runs QEMU as. The image is tagged <repository>:<Kubernetes version>-<build date>,
# such as ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261222, so that its tag carries the full version of the
# kubelet and kubeadm in it.
#
# Needs a usable /dev/kvm, docker with a running daemon, qemu-system-x86_64, qemu-img, xorriso, jq, python3, curl,
# unzip, ssh, and ssh-keygen. On Ubuntu: apt-get install qemu-system-x86 qemu-utils xorriso jq python3 curl unzip
# openssh-client. Packer is downloaded into bin/ when the pinned version is not on PATH, and its QEMU plugin is
# installed into the plugin directory of Packer when the pinned version is not there: see below.
#
# Usage: build.sh
#
# Environment:
#   KUBERNETES_VERSION  the full version of the kubelet and kubeadm (default: the last line of
#                       hack/nodeimage/versions)
#   IMAGE_REPOSITORY    the repository of the containerDisk (default: ghcr.io/kkohtaka/kubernetesimal/node-image)
#   IMAGE_TAG           the tag of the containerDisk (default: <KUBERNETES_VERSION>-<today in UTC, as YYYYMMDD>)
#   BASE_IMAGE          the containerDisk of the base (default: the FROM line of hack/nodeimage/base/Dockerfile)
#   DISK_SIZE           the size of the disk, which is also the size of a disk booted from the containerDisk
#                       (default: 8G)
#   CHECK               false to skip hack/nodeimage/check.sh (default: true)
#   PUSH                true to push the containerDisk, which needs docker to be logged in (default: false)
#   OUTPUT              a directory to keep the disk in, as disk.qcow2 (default: the disk is not kept)
#   REFERENCE_FILE      with PUSH=true, a file to write the pushed image to, as <repository>:<tag>@<digest> (default:
#                       none)
set -euo pipefail

cd "$(dirname "$0")/../.."
repo=${PWD}

KUBERNETES_VERSION=${KUBERNETES_VERSION:-$(sed -n '/^v/p' hack/nodeimage/versions | tail -n 1)}
KUBERNETES_VERSION=v${KUBERNETES_VERSION#v}
IMAGE_REPOSITORY=${IMAGE_REPOSITORY:-ghcr.io/kkohtaka/kubernetesimal/node-image}
IMAGE_TAG=${IMAGE_TAG:-${KUBERNETES_VERSION}-$(date -u +%Y%m%d)}
BASE_IMAGE=${BASE_IMAGE:-$(sed -n 's/^FROM[[:space:]]\{1,\}//p' hack/nodeimage/base/Dockerfile)}
DISK_SIZE=${DISK_SIZE:-8G}
CHECK=${CHECK:-true}
PUSH=${PUSH:-false}
OUTPUT=${OUTPUT:-}
REFERENCE_FILE=${REFERENCE_FILE:-}

# Packer and its QEMU plugin, at pinned versions, each with the SHA-256 of its archive for linux_amd64. The hashes are
# copied from the SHA256SUMS files that HashiCorp publishes next to the archives:
#   https://releases.hashicorp.com/packer/<version>/packer_<version>_SHA256SUMS
#   https://releases.hashicorp.com/packer-plugin-qemu/<version>/packer-plugin-qemu_<version>_SHA256SUMS
# The plugin is downloaded from there directly, not through 'packer init', which needs the index of
# releases.hashicorp.com, or the GitHub releases of the plugin when the index does not answer.
#
# To raise a version, change it here with its hash from the new SHA256SUMS file (check the file with its .sig next to
# it, against the public key of HashiCorp), and for the plugin also the constraint in hack/nodeimage/node-image.pkr.hcl,
# which must name the same version: the build stops when they differ. Nothing else names these versions: Dependabot
# does not follow them, and docs/ does not name them.
PACKER_VERSION=1.16.3
PACKER_SHA256=9d625866a239583652e6ea210234abfd6416a27459cd482e5a03a845b9726d6c
QEMU_PLUGIN_VERSION=1.1.8
QEMU_PLUGIN_SHA256=dbdec022f362c9c0c351c860deb1a52a135fdfa71e126048ba45030e12714904

if ! [[ "${KUBERNETES_VERSION}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "KUBERNETES_VERSION=${KUBERNETES_VERSION} is not a full Kubernetes version such as v1.37.0." >&2
  exit 2
fi
if ! [[ "${BASE_IMAGE}" =~ @sha256:[0-9a-f]{64}$ ]]; then
  echo "BASE_IMAGE=${BASE_IMAGE} is not pinned by digest." >&2
  exit 2
fi
image=${IMAGE_REPOSITORY}:${IMAGE_TAG}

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

# download fetches a URL into a file, and stops the build unless the file has the given SHA-256.
download() {
  local url=$1 sha256=$2 file=$3
  curl -fsSL -o "${file}" "${url}"
  if ! sha256sum --check --quiet --status - <<<"${sha256}  ${file}"; then
    echo "${url} does not have the SHA-256 ${sha256} that $0 pins, but $(sha256sum "${file}" | cut -d ' ' -f 1)." >&2
    exit 1
  fi
}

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
    download "https://releases.hashicorp.com/packer/${PACKER_VERSION}/packer_${PACKER_VERSION}_linux_amd64.zip" \
      "${PACKER_SHA256}" "${work}/packer.zip"
    unzip -o -q "${work}/packer.zip" packer -d "${work}"
    mv -f "${work}/packer" "${packer}.tmp.$$"
    mv -f "${packer}.tmp.$$" "${packer}"
    rm -f "${work}/packer.zip"
  fi
fi

# ---------------------------------------------------------------------------------------------------------------------
# The QEMU plugin of Packer, at the pinned version, in the plugin directory of Packer (PACKER_PLUGIN_PATH, or
# ~/.config/packer/plugins by default), where 'packer build' finds it. 'packer plugins install --path' names and
# places the binary from what the binary itself says about its version, as a download by 'packer init' would. A
# plugin that is there already is used as it is.

if ! grep -q "version *= *\"= ${QEMU_PLUGIN_VERSION}\"" "${repo}/hack/nodeimage/node-image.pkr.hcl"; then
  echo "hack/nodeimage/node-image.pkr.hcl does not require version ${QEMU_PLUGIN_VERSION} of the QEMU plugin," \
    "which $0 installs." >&2
  exit 1
fi
plugin=github.com/hashicorp/qemu/packer-plugin-qemu_v${QEMU_PLUGIN_VERSION}_x
if ! "${packer}" plugins installed | grep -q "/${plugin}"; then
  log "Installing the QEMU plugin ${QEMU_PLUGIN_VERSION} of Packer."
  url=https://releases.hashicorp.com/packer-plugin-qemu/${QEMU_PLUGIN_VERSION}
  download "${url}/packer-plugin-qemu_${QEMU_PLUGIN_VERSION}_linux_amd64.zip" "${QEMU_PLUGIN_SHA256}" \
    "${work}/packer-plugin-qemu.zip"
  mkdir -p "${work}/packer-plugin-qemu"
  unzip -o -q "${work}/packer-plugin-qemu.zip" 'packer-plugin-qemu_*' -d "${work}/packer-plugin-qemu"
  binary=$(find "${work}/packer-plugin-qemu" -type f -name 'packer-plugin-qemu_*' | head -n 1)
  "${packer}" plugins install --path "${binary}" github.com/hashicorp/qemu
  rm -rf "${work}/packer-plugin-qemu" "${work}/packer-plugin-qemu.zip"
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
# With the plugin in place, 'packer init' only checks that it meets the constraint of the template, and asks no index.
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
  # The digest of the manifest in the registry, which is what users reference.
  digest=$(docker inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "${image}" |
    sed -n "s|^${IMAGE_REPOSITORY}@||p" | head -n 1)
  if [ -z "${digest}" ]; then
    echo "docker knows no digest of ${image} in ${IMAGE_REPOSITORY} after the push." >&2
    exit 1
  fi
  log "Pushed ${image}@${digest}."
  if [ -n "${REFERENCE_FILE}" ]; then
    echo "${image}@${digest}" >"${REFERENCE_FILE}"
  fi
elif [ -n "${REFERENCE_FILE}" ]; then
  echo "REFERENCE_FILE is set, but PUSH is not true: nothing is pushed, so there is no reference to write." >&2
  exit 2
fi
log "Built ${image}."
