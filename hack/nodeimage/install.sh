#!/usr/bin/env bash
# Installs what a node of a workload cluster needs on top of Ubuntu 26.04 LTS (amd64), for one Kubernetes version.
#
# This one script is the installation of the node image of ADR 0009 (docs/adr/0009-os-images-of-the-virtual-machines.md):
# hack/nodeimage/node-image.pkr.hcl runs it as root over SSH in a booted guest of the base image. It also documents
# what a physical machine needs to be a node, and can be run as root on such a machine that runs Ubuntu 26.04. A
# machine with another distribution needs the same result, installed with its own tools.
#
# What a node has afterwards, which is the "Running a node" part of the contract of a node image in
# docs/specs/nodepool/spec.md:
#   - the unified cgroup hierarchy (cgroup v2) and no swap. Ubuntu 26.04 mounts cgroup v2 only. Swap is turned off
#     and its entries in /etc/fstab are commented out.
#   - the kernel modules overlay and br_netfilter, loaded at boot, and the sysctls net.ipv4.ip_forward,
#     net.bridge.bridge-nf-call-iptables, and net.bridge.bridge-nf-call-ip6tables set to 1 at boot.
#   - containerd of Ubuntu, as the enabled unit containerd.service, serving the CRI on
#     /run/containerd/containerd.sock with the systemd cgroup driver, and with the sandbox (pause) image that kubeadm
#     of this version expects.
#   - kubelet, kubeadm, kubectl, and crictl (cri-tools) of exactly this Kubernetes version, from the packages of the
#     Kubernetes project on pkgs.k8s.io, held at that version. The kubelet is the enabled unit kubelet.service, as
#     the package installs it, and restarts until kubeadm join configures it.
#   - crictl configured for that socket in /etc/crictl.yaml.
#   - the images that the kubelet needs to start and join a cluster, already in containerd (namespace k8s.io): the
#     sandbox image, and kube-proxy of this version. A node then downloads nothing to start and join.
#
# The rest of the contract is what the base image brings, and a physical machine needs as well: systemd, an SSH server
# with Ed25519 host keys, and sudo. A virtual machine also needs cloud-init with the NoCloud data source; a physical
# machine is not created by the operator and needs no cloud-init.
#
# The script needs the internet while it runs: the archive of Ubuntu, pkgs.k8s.io, and registry.k8s.io. It does
# not make the machine an image: the Packer template removes the identity of the machine afterwards.
#
# Usage: install.sh <Kubernetes version, for example v1.37.0>
set -euo pipefail

version=${1:?Usage: install.sh <Kubernetes version, for example v1.37.0>}
version=v${version#v}
if ! [[ "${version}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "${version} is not a full Kubernetes version such as v1.37.0." >&2
  exit 2
fi
minor=${version%.*}

export DEBIAN_FRONTEND=noninteractive

log() { echo "[install.sh] $*"; }

# ---------------------------------------------------------------------------------------------------------------------
log "Turning off swap."
swapoff -a
sed -i -E '/^[^#].*\sswap\s/ s/^/#/' /etc/fstab

log "Loading the kernel modules and setting the sysctls that the kubelet and kube-proxy need, now and at boot."
cat >/etc/modules-load.d/kubernetes.conf <<'EOF'
overlay
br_netfilter
EOF
modprobe overlay
modprobe br_netfilter
cat >/etc/sysctl.d/90-kubernetes.conf <<'EOF'
net.ipv4.ip_forward = 1
net.bridge.bridge-nf-call-iptables = 1
net.bridge.bridge-nf-call-ip6tables = 1
EOF
sysctl -q --system

# ---------------------------------------------------------------------------------------------------------------------
log "Installing containerd, and kubelet, kubeadm, kubectl, and cri-tools ${version}."
apt-get update -q -o APT::Update::Error-Mode=any
apt-get install -y -q --no-install-recommends ca-certificates curl gpg containerd

install -d -m 755 /etc/apt/keyrings
curl -fsSL "https://pkgs.k8s.io/core:/stable:/${minor}/deb/Release.key" |
  gpg --batch --yes --dearmor -o /etc/apt/keyrings/kubernetes-apt-keyring.gpg
echo "deb [signed-by=/etc/apt/keyrings/kubernetes-apt-keyring.gpg] https://pkgs.k8s.io/core:/stable:/${minor}/deb/ /" \
  >/etc/apt/sources.list.d/kubernetes.list
apt-get update -q -o APT::Update::Error-Mode=any
# cri-tools has its own versions, one per minor version of Kubernetes. The repository of a minor version has only
# matching ones, so the newest is taken.
apt-get install -y -q --no-install-recommends \
  "kubelet=${version#v}-*" "kubeadm=${version#v}-*" "kubectl=${version#v}-*" cri-tools
apt-mark hold kubelet kubeadm kubectl cri-tools

# ---------------------------------------------------------------------------------------------------------------------
# The sandbox image that kubeadm of this version expects, such as registry.k8s.io/pause:3.10.2. kubeadm join warns
# when containerd uses another one.
sandbox_image=$(kubeadm config images list --kubernetes-version "${version}" | grep '/pause:')
kube_proxy_image=$(kubeadm config images list --kubernetes-version "${version}" | grep '/kube-proxy:')

log "Configuring containerd with the systemd cgroup driver and the sandbox image ${sandbox_image}."
mkdir -p /etc/containerd
containerd config default >/etc/containerd/config.toml
sed -i -E 's/^(\s*)SystemdCgroup = false/\1SystemdCgroup = true/' /etc/containerd/config.toml
sed -i -E "s#^(\s*)sandbox = .*#\1sandbox = '${sandbox_image}'#" /etc/containerd/config.toml
if ! grep -qE '^\s*SystemdCgroup = true' /etc/containerd/config.toml; then
  echo "The default configuration of containerd has no SystemdCgroup setting to turn on." >&2
  exit 1
fi
if ! grep -qE "^\s*sandbox = '${sandbox_image}'" /etc/containerd/config.toml; then
  echo "The default configuration of containerd has no sandbox setting to change." >&2
  exit 1
fi

cat >/etc/crictl.yaml <<'EOF'
runtime-endpoint: unix:///run/containerd/containerd.sock
image-endpoint: unix:///run/containerd/containerd.sock
EOF

systemctl enable containerd kubelet
systemctl restart containerd

# ---------------------------------------------------------------------------------------------------------------------
log "Pulling ${sandbox_image} and ${kube_proxy_image} into containerd."
for _ in $(seq 1 30); do
  if crictl info >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
crictl pull "${sandbox_image}"
crictl pull "${kube_proxy_image}"

log "Installed:"
containerd --version
kubelet --version
kubeadm version -o short
crictl --version
crictl images
