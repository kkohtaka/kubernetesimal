#!/usr/bin/env bash
# Installs what a node of a workload cluster needs into an Ubuntu 26.04 cloud image: containerd, and the kubelet,
# kubeadm, and kubectl of one Kubernetes version. It is part of the experiment of issue #476, see
# hack/e2e/nodeimage-probe-build.sh, and not yet the installation script that ADR 0009 asks for.
#
# It runs as root inside the image: under virt-customize, where no systemd runs and the image never booted, or over
# SSH in a booted guest under Packer. It leaves the image as a cloud image: cloud-init runs again on the next boot.
#
# Usage: nodeimage-probe-install.sh <Kubernetes version, for example v1.37.4>
set -euo pipefail

version=${1:?Usage: nodeimage-probe-install.sh <Kubernetes version>}
version=${version#v}
minor=${version%.*}

export DEBIAN_FRONTEND=noninteractive

apt-get update -q -o APT::Update::Error-Mode=any
apt-get install -y -q --no-install-recommends ca-certificates curl gpg containerd

# The packages of the Kubernetes project, of one minor version.
install -d -m 755 /etc/apt/keyrings
curl -fsSL "https://pkgs.k8s.io/core:/stable:/v${minor}/deb/Release.key" \
  | gpg --batch --yes --dearmor -o /etc/apt/keyrings/kubernetes-apt-keyring.gpg
echo "deb [signed-by=/etc/apt/keyrings/kubernetes-apt-keyring.gpg] https://pkgs.k8s.io/core:/stable:/v${minor}/deb/ /" \
  >/etc/apt/sources.list.d/kubernetes.list
apt-get update -q -o APT::Update::Error-Mode=any
apt-get install -y -q --no-install-recommends "kubelet=${version}-*" "kubeadm=${version}-*" "kubectl=${version}-*"
apt-mark hold kubelet kubeadm kubectl

# containerd with the systemd cgroup driver, which kubeadm configures the kubelet with.
mkdir -p /etc/containerd
containerd config default >/etc/containerd/config.toml
sed -i 's/SystemdCgroup = false/SystemdCgroup = true/' /etc/containerd/config.toml
if ! grep -q 'SystemdCgroup = true' /etc/containerd/config.toml; then
  echo "The default configuration of containerd has no SystemdCgroup setting to turn on." >&2
  exit 1
fi

# What kubeadm checks before it starts.
cat >/etc/modules-load.d/kubernetes.conf <<'EOF'
overlay
br_netfilter
EOF
cat >/etc/sysctl.d/90-kubernetes.conf <<'EOF'
net.ipv4.ip_forward = 1
net.bridge.bridge-nf-call-iptables = 1
net.bridge.bridge-nf-call-ip6tables = 1
EOF

systemctl enable containerd kubelet

# Leave a cloud image behind: no package lists, no state of an earlier boot, no identity of a machine.
apt-get clean
rm -rf /var/lib/apt/lists/*
cloud-init clean --logs --seed || true
rm -f /etc/ssh/ssh_host_*
truncate -s 0 /etc/machine-id
rm -f /var/lib/dbus/machine-id

echo "Installed into the image:"
containerd --version
kubelet --version
kubeadm version -o short
