#!/usr/bin/env bash
# Checks a disk of a node image against the contract of a node image in docs/specs/nodepool/spec.md, as far as one
# virtual machine can show it without a cluster. hack/nodeimage/build.sh runs it on every image it builds.
#
# It boots the disk under QEMU with KVM, on a copy-on-write overlay so that the disk stays as it is. A NoCloud seed
# gives cloud-init a cloud-config that creates a user with sudo and an SSH key, as the operator does, and the SSH
# host keys. The script logs in as that user, accepting only those host keys, and runs hack/nodeimage/guest-check.sh
# in the guest, which checks:
#   - that cloud-init has finished without errors and systemd has started;
#   - the check of NP-020: /sys/fs/cgroup is a cgroup v2 file system, containerd answers on
#     /run/containerd/containerd.sock, and kubelet --version and kubeadm version report the Kubernetes version;
#   - the rest of the contract that a single machine shows: sudo, no cgroup v1 hierarchy, no swap, the kernel modules
#     and the sysctls, containerd.service and kubelet.service enabled, containerd with the systemd cgroup driver,
#     crictl, and the images that kube-proxy and the Pods sandboxes need already in containerd;
#   - that the preflight checks of kubeadm join pass without errors and without warnings. kubeadm join runs only its
#     preflight phase, against an address where no control plane answers. It runs the checks first, and then fails
#     to discover the control plane, which is expected: the check passes when the checks report no error and no
#     warning, and kubeadm got as far as the discovery.
#
# Usage: check.sh <disk> <Kubernetes version, for example v1.37.0>
#
# Needs qemu-system-x86_64, qemu-img, xorriso, jq, python3, ssh, ssh-keygen, and a usable /dev/kvm.
set -euo pipefail

disk=${1:?Usage: check.sh <disk> <Kubernetes version>}
version=${2:?Usage: check.sh <disk> <Kubernetes version>}
version=v${version#v}

# The user that the cloud-config creates, as the operator creates its login user (ETCD-023).
user=kubernetesimal

log() { echo "[check.sh $(date -u +%T)] $*"; }

for tool in qemu-system-x86_64 qemu-img xorriso jq python3 ssh ssh-keygen; do
  if ! command -v "${tool}" >/dev/null; then
    echo "${tool} is missing." >&2
    exit 1
  fi
done
if [ ! -r /dev/kvm ] || [ ! -w /dev/kvm ]; then
  echo "/dev/kvm is missing or not usable by $(id -un)." >&2
  exit 1
fi

work=$(mktemp -d)
qemu_pid=
cleanup() {
  if [ -n "${qemu_pid}" ]; then
    kill "${qemu_pid}" 2>/dev/null || true
    wait "${qemu_pid}" 2>/dev/null || true
  fi
  rm -rf "${work}"
}
trap cleanup EXIT

qemu-img create -q -f qcow2 -F "$(qemu-img info --output json "${disk}" | jq -r .format)" \
  -b "$(readlink -f "${disk}")" "${work}/overlay.qcow2"

ssh-keygen -q -t ed25519 -N '' -C "${user}" -f "${work}/user-key"
ssh-keygen -q -t ed25519 -N '' -C host -f "${work}/host-key"

mkdir -p "${work}/seed"
cat >"${work}/seed/user-data" <<EOF
#cloud-config
users:
  - name: ${user}
    shell: /bin/bash
    sudo: ALL=(ALL) NOPASSWD:ALL
    lock_passwd: true
    ssh_authorized_keys:
      - $(cat "${work}/user-key.pub")
ssh_deletekeys: true
ssh_genkeytypes: []
ssh_keys:
  ed25519_private: |
$(sed 's/^/    /' "${work}/host-key")
  ed25519_public: $(cat "${work}/host-key.pub")
EOF
echo "instance-id: node-image-check" >"${work}/seed/meta-data"
echo "local-hostname: node-image-check" >>"${work}/seed/meta-data"
if ! xorriso -as mkisofs -output "${work}/seed.iso" -volid cidata -joliet -rock \
  "${work}/seed/user-data" "${work}/seed/meta-data" 2>"${work}/xorriso.log"; then
  cat "${work}/xorriso.log" >&2
  exit 1
fi

# A free port on the loopback address for the SSH server of the guest.
port=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
echo "[127.0.0.1]:${port} $(cut -d' ' -f1,2 "${work}/host-key.pub")" >"${work}/known_hosts"

log "Booting ${disk}."
qemu-system-x86_64 -machine q35,accel=kvm -cpu host -smp 2 -m 2048 -nographic -no-reboot \
  -drive "file=${work}/overlay.qcow2,if=virtio,format=qcow2,discard=unmap" \
  -drive "file=${work}/seed.iso,if=virtio,format=raw,readonly=on" \
  -netdev "user,id=net0,hostfwd=tcp:127.0.0.1:${port}-:22" -device virtio-net-pci,netdev=net0 \
  -serial "file:${work}/console.log" -monitor none -display none 2>"${work}/qemu.log" &
qemu_pid=$!

ssh_guest() {
  ssh -o BatchMode=yes -o ConnectTimeout=5 -o StrictHostKeyChecking=yes -o UserKnownHostsFile="${work}/known_hosts" \
    -o LogLevel=ERROR -i "${work}/user-key" -p "${port}" "${user}@127.0.0.1" "$@"
}

start=$(date +%s)
until ssh_guest true 2>/dev/null; do
  if ! kill -0 "${qemu_pid}" 2>/dev/null; then
    echo "QEMU exited. It said:" >&2
    cat "${work}/qemu.log" >&2
    echo "The console said:" >&2
    tail -n 50 "${work}/console.log" >&2
    exit 1
  fi
  if [ $(($(date +%s) - start)) -gt 300 ]; then
    echo "The guest did not accept an SSH login with its host key within 300 s. The console said:" >&2
    tail -n 50 "${work}/console.log" >&2
    exit 1
  fi
  sleep 2
done
log "SSH answered after $(($(date +%s) - start)) s."

log "Checking the guest."
ssh_guest sudo bash -s -- "${version}" <"$(dirname "$0")/guest-check.sh"
log "The image meets the contract as far as this check shows."
