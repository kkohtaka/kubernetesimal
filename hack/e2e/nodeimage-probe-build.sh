#!/usr/bin/env bash
# Builds a node image for the experiment of issue #476 and reports what it took: takes the Ubuntu 26.04 base image
# of ADR 0009 from a containerDisk of quay.io/containerdisks, installs containerd, the kubelet, and kubeadm into it
# with hack/e2e/nodeimage-probe-install.sh, packages the result as a containerDisk, and pushes it. It is an experiment,
# not a test, and not the pipeline of ADR 0009.
#
# Two builders can be tried:
#   virt-customize  changes the disk offline, in the appliance of libguestfs. Needs libguestfs-tools, a kernel in
#                   /boot that the user can read, and dhclient (isc-dhcp-client), which gives the appliance its
#                   network.
#   packer          boots the image under QEMU with KVM, and runs the installation over SSH. Downloads Packer into
#                   bin/. Needs qemu-system-x86_64, xorriso, unzip, and ssh-keygen.
# Both need /dev/kvm to be usable, qemu-img, docker, jq, and curl.
#
# The report is printed, and appended to the file GITHUB_STEP_SUMMARY when it is set.
#
# Usage: nodeimage-probe-build.sh <virt-customize|packer> <image>
#
#   <image>  the reference of the containerDisk to build, for example ghcr.io/owner/repository/node-image-probe:tag.
#            It is pushed unless PUSH is false, so docker has to be logged in to its registry.
#
# Environment:
#   KUBERNETES_VERSION  the version of the kubelet and kubeadm (default: v1.37.4)
#   BASE_IMAGE          the containerDisk of the base (default: Ubuntu 26.04, pinned below)
#   PUSH                false to build the containerDisk without pushing it (default: true)
#   DISK_SIZE           the size of the disk of the node image, which is also the size of a disk booted from its
#                       containerDisk (default: 8G)
#   WORK                the directory for the disks (default: a new temporary directory, removed at the end)
set -euo pipefail

builder=${1:?Usage: nodeimage-probe-build.sh <virt-customize|packer> <image>}
image=${2:?Usage: nodeimage-probe-build.sh <virt-customize|packer> <image>}

KUBERNETES_VERSION=${KUBERNETES_VERSION:-v1.37.4}
# The tag that quay.io/containerdisks published on 2026-12-15.
BASE_IMAGE=${BASE_IMAGE:-quay.io/containerdisks/ubuntu:26.04@sha256:9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a}
PUSH=${PUSH:-true}
DISK_SIZE=${DISK_SIZE:-8G}
PACKER_VERSION=1.16.3

cd "$(dirname "$0")/../.."
repo=${PWD}

if [ -n "${WORK:-}" ]; then
  work=${WORK}
  mkdir -p "${work}"
else
  work=$(mktemp -d)
fi

log() { echo "[$(date -u +%T)] $*"; }

# libguestfs gives its appliance a network through passt when "passt --help" runs, and through the user networking
# of QEMU (slirp) when it does not. On the hosted runners, which have passt, passt did not work: its AppArmor profile
# denied its socket under XDG_RUNTIME_DIR, and with the socket in /tmp the appliance waited five minutes and got no
# DNS. A passt that kills itself, first in PATH, makes libguestfs use slirp instead.
mkdir -p "${work}/no-passt"
printf '#!/bin/sh\nkill -KILL $$\n' >"${work}/no-passt/passt"
chmod +x "${work}/no-passt/passt"
export PATH="${work}/no-passt:${PATH}"

report_lines=()
report() { report_lines+=("$*"); }
emit_report() {
  printf '%s\n' "${report_lines[@]}"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    printf '%s\n' "${report_lines[@]}" >>"${GITHUB_STEP_SUMMARY}"
  fi
}
# finish reports a failed build with what it measured until then, and removes a temporary work directory.
finish() {
  local status=$?
  if [ "${status}" -ne 0 ]; then
    report ""
    report "**The build failed (exit ${status}).** The log of the step says why."
    emit_report
  fi
  if [ -z "${WORK:-}" ]; then
    rm -rf "${work}"
  fi
}
trap finish EXIT

mib() { echo $(($1 / 1048576)); }

# compressed_size prints the sum of the compressed sizes of the layers of the linux/amd64 image of a reference.
compressed_size() {
  local raw digest
  raw=$(docker buildx imagetools inspect --raw "$1")
  if [ "$(jq -r '.manifests // empty | length' <<<"${raw}")" != "" ]; then
    digest=$(jq -r '.manifests[] | select(.platform.os == "linux" and .platform.architecture == "amd64") | .digest' \
      <<<"${raw}" | head -n 1)
    raw=$(docker buildx imagetools inspect --raw "${1%@*}@${digest}")
  fi
  jq '[.layers[].size] | add' <<<"${raw}"
}

case "${builder}" in
virt-customize | packer) ;;
*)
  echo "Unknown builder ${builder}: use virt-customize or packer." >&2
  exit 2
  ;;
esac

if [ ! -r /dev/kvm ] || [ ! -w /dev/kvm ]; then
  echo "/dev/kvm is missing or not usable by $(id -un). Both builders need hardware virtualization." >&2
  exit 1
fi

report "## Node image built with ${builder}"
report ""
report "| | |"
report "|---|---|"
report "| Base | \`${BASE_IMAGE}\` |"
report "| Kubernetes | ${KUBERNETES_VERSION} |"
report "| Size of the disk | ${DISK_SIZE} |"
report "| Runner | $(nproc) CPUs, $(free -h | awk '/^Mem:/ {print $2}') memory, $(df -h --output=avail / | tail -n 1 | xargs) free on / |"

# ---------------------------------------------------------------------------------------------------------------------
# The base: the disk inside the containerDisk.

log "Pulling the base ${BASE_IMAGE}."
start=$(date +%s)
docker pull --quiet "${BASE_IMAGE}"
pull_seconds=$(($(date +%s) - start))
container=$(docker create "${BASE_IMAGE}" /no-entrypoint)
# The disk belongs to the user that KubeVirt runs QEMU as. Unpacked without its owner, it belongs to this user.
mkdir -p "${work}/base"
docker cp "${container}:/disk" - | tar -x -C "${work}/base" --no-same-owner --strip-components=1
chmod -R u+rw "${work}/base"
docker rm "${container}" >/dev/null
base_file=$(find "${work}/base" -type f | head -n 1)
if [ -z "${base_file}" ]; then
  echo "The containerDisk ${BASE_IMAGE} has no file under /disk." >&2
  exit 1
fi
base_info=$(qemu-img info --output json "${base_file}")
base_format=$(jq -r .format <<<"${base_info}")
base_compressed=$(compressed_size "${BASE_IMAGE}")
report "| Base pulled after | ${pull_seconds} s |"
report "| Base disk | ${base_format}, $(mib "$(jq '."virtual-size"' <<<"${base_info}")") MiB virtual," \
  "$(mib "$(stat -c %s "${base_file}")") MiB file, $(mib "${base_compressed}") MiB compressed in the registry |"

# ---------------------------------------------------------------------------------------------------------------------
# The build. Each builder leaves the disk in ${work}/disk.qcow2.

build_virt_customize() {
  # The root file system of the base has a few hundred MiB free, and cloud-init grows it only at boot. The disk is
  # made larger, and its root partition, which is the last one, and its file system are grown in place. (virt-resize,
  # which copies the partitions into a new disk, left a disk that did not boot.)
  local root sectors
  root=$(LIBGUESTFS_BACKEND=direct virt-filesystems --add "${base_file}" --filesystems --long --no-title \
    | awk '$4 == "cloudimg-rootfs" {print $1}')
  root=${root:-/dev/sda1}
  qemu-img convert -O qcow2 "${base_file}" "${work}/customized.qcow2"
  qemu-img resize -q "${work}/customized.qcow2" "${DISK_SIZE}"
  sectors=$(($(qemu-img info --output json "${work}/customized.qcow2" | jq '."virtual-size"') / 512))
  # The last usable sector of a GPT disk is followed by its backup table of 33 sectors.
  LIBGUESTFS_BACKEND=direct guestfish --format=qcow2 --add "${work}/customized.qcow2" <<EOF
run
part-expand-gpt /dev/sda
part-resize /dev/sda ${root#/dev/sda} $((sectors - 34))
e2fsck-f ${root}
resize2fs ${root}
EOF
  report "| Resized after | $(($(date +%s) - start)) s |"
  # libguestfs starts a small appliance under KVM. It needs network access for the packages.
  LIBGUESTFS_BACKEND=direct virt-customize --format qcow2 --add "${work}/customized.qcow2" \
    --memsize 2048 --smp 2 --network \
    --upload "${repo}/hack/e2e/nodeimage-probe-install.sh:/root/nodeimage-probe-install.sh" \
    --run-command "bash /root/nodeimage-probe-install.sh ${KUBERNETES_VERSION}" \
    --delete /root/nodeimage-probe-install.sh
  local customized
  customized=$(($(date +%s) - start))
  # The free blocks of the file system are dropped, and the rest compressed, as Packer does with disk_compression.
  LIBGUESTFS_BACKEND=direct virt-sparsify --compress --format qcow2 "${work}/customized.qcow2" "${work}/disk.qcow2"
  rm -f "${work}/customized.qcow2"
  report "| Customized after | ${customized} s, then $(($(date +%s) - start - customized)) s to sparsify and compress |"
}

build_packer() {
  local packer
  packer=$(command -v packer || true)
  if [ -z "${packer}" ] || ! grep -q "v${PACKER_VERSION}" <<<"$("${packer}" version)"; then
    # Its directory names the version, and the file is renamed into place once it is complete, because worktrees may
    # share bin/ (see orca.yaml).
    packer=${repo}/bin/packer-${PACKER_VERSION}/packer
    if [ ! -x "${packer}" ]; then
      mkdir -p "$(dirname "${packer}")"
      curl -fsSL -o "${work}/packer.zip" \
        "https://releases.hashicorp.com/packer/${PACKER_VERSION}/packer_${PACKER_VERSION}_linux_amd64.zip"
      unzip -o -q "${work}/packer.zip" packer -d "${work}"
      mv -f "${work}/packer" "${packer}.tmp.$$"
      mv -f "${packer}.tmp.$$" "${packer}"
      rm -f "${work}/packer.zip"
    fi
  fi
  # Packer logs in as the default user of the image, with a key that cloud-init installs from a NoCloud seed.
  ssh-keygen -q -t ed25519 -N '' -f "${work}/packer-key"
  mkdir -p "${work}/seed"
  cat >"${work}/seed/user-data" <<EOF
#cloud-config
ssh_authorized_keys:
  - $(cat "${work}/packer-key.pub")
EOF
  echo "instance-id: nodeimage-probe" >"${work}/seed/meta-data"
  "${packer}" init "${repo}/hack/e2e/nodeimage-probe.pkr.hcl"
  "${packer}" build -color=false \
    -var "base=${base_file}" \
    -var "kubernetes_version=${KUBERNETES_VERSION}" \
    -var "disk_size=${DISK_SIZE}" \
    -var "install_script=${repo}/hack/e2e/nodeimage-probe-install.sh" \
    -var "seed=${work}/seed" \
    -var "ssh_key=${work}/packer-key" \
    -var "output=${work}/packer-output" \
    "${repo}/hack/e2e/nodeimage-probe.pkr.hcl"
  mv "${work}/packer-output/disk.qcow2" "${work}/disk.qcow2"
  rm -rf "${work}/packer-output"
}

log "Building the node image with ${builder}."
start=$(date +%s)
case "${builder}" in
virt-customize) build_virt_customize ;;
packer) build_packer ;;
esac
build_seconds=$(($(date +%s) - start))
disk_info=$(qemu-img info --output json "${work}/disk.qcow2")
report "| Built after | ${build_seconds} s |"

# ---------------------------------------------------------------------------------------------------------------------
# The containerDisk: the disk in /disk, owned by the user that KubeVirt runs QEMU as.

cat >"${work}/Dockerfile" <<'EOF'
FROM scratch
ADD --chown=107:107 disk.qcow2 /disk/
EOF
log "Packaging the disk as the containerDisk ${image}."
start=$(date +%s)
docker build --quiet --tag "${image}" --file "${work}/Dockerfile" "${work}"
package_seconds=$(($(date +%s) - start))
report "| Packaged after | ${package_seconds} s |"
report "| Node image disk | $(jq -r .format <<<"${disk_info}"), $(mib "$(jq '."virtual-size"' <<<"${disk_info}")") MiB virtual," \
  "$(mib "$(stat -c %s "${work}/disk.qcow2")") MiB file |"

if [ "${PUSH}" != false ]; then
  log "Pushing ${image}."
  start=$(date +%s)
  docker push --quiet "${image}"
  push_seconds=$(($(date +%s) - start))
  report "| Pushed after | ${push_seconds} s |"
  report "| Node image in the registry | $(mib "$(compressed_size "${image}")") MiB compressed |"
fi
report "| Free on / after the build | $(df -h --output=avail / | tail -n 1 | xargs) |"
emit_report
