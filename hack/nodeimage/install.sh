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
# Running it again to change the Kubernetes version of a machine that joined a cluster (D6 of issue #907): run it as
# root with the new version, the next minor version or another patch version. Kubernetes supports one minor version at
# a time, and a kubelet that is not newer than the API server. A second run
#   - replaces kubelet, kubeadm, kubectl, and cri-tools with the packages of the new version, although they are held,
#     and holds them again. The kubelet package restarts the kubelet at the new version right away, before
#     kubeadm upgrade node has run; that order differs from the one that the Kubernetes documentation gives.
#   - keeps /etc/containerd/config.toml, with the changes that a user made to it, and sets only the systemd cgroup
#     driver and the sandbox image of the new version in it. Only a file that is missing or empty, or that is the one
#     the containerd package brings unchanged, is written from the defaults of containerd. The script says which. A
#     file in which a setting cannot be found stops the run and is left as it is: correct it, and run the script again.
#   - restarts containerd, on every run. The containers keep running across the restart.
#   - pulls the sandbox image and kube-proxy of the new version. The images of the old version stay.
# So drain the node first (kubectl drain <node> --ignore-daemonsets --delete-emptydir-data), and afterwards run
# kubeadm upgrade node, then systemctl daemon-reload and systemctl restart kubelet, then kubectl uncordon <node>.
# A run that fails in the middle leaves the packages held, at the old or at the new version, and can be repeated.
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
# matching ones, so the newest is taken. A run after the first finds the packages held at the earlier version, and
# changes them without releasing the hold, so that a run that fails here leaves them held.
apt-get install -y -q --no-install-recommends --allow-change-held-packages \
  "kubelet=${version#v}-*" "kubeadm=${version#v}-*" "kubectl=${version#v}-*" cri-tools
apt-mark hold kubelet kubeadm kubectl cri-tools

# ---------------------------------------------------------------------------------------------------------------------
# The sandbox image that kubeadm of this version expects, such as registry.k8s.io/pause:3.10.2. kubeadm join warns
# when containerd uses another one.
sandbox_image=$(kubeadm config images list --kubernetes-version "${version}" | grep '/pause:')
kube_proxy_image=$(kubeadm config images list --kubernetes-version "${version}" | grep '/kube-proxy:')

log "Configuring containerd with the systemd cgroup driver and the sandbox image ${sandbox_image}."
config=/etc/containerd/config.toml
mkdir -p /etc/containerd
# The file is written from the defaults when it is missing or empty, or when it is the one that the containerd package
# brings, unchanged, as on the first run. Otherwise an earlier run wrote it, or a user, maybe with changes of their
# own: it is kept, and only the two settings below are set in it. Either way the new file is made next to it and
# moved into place only once both settings are in it, so that a run that fails or is cut off here leaves the file as
# it was.
packaged=$(dpkg-query -W -f='${Conffiles}\n' containerd | awk -v path="${config}" '$1 == path { print $2 }')
current=
if [ -s "${config}" ]; then
  current=$(md5sum <"${config}" | cut -d' ' -f1)
fi
next=$(mktemp "${config}.XXXXXX")
trap 'rm -f "${next}"' EXIT
if [ -z "${current}" ] || [ "${current}" = "${packaged}" ]; then
  log "Writing ${config} from the defaults of containerd."
  containerd config default >"${next}"
  chmod 644 "${next}"
  kept=false
else
  log "Keeping ${config}, which an earlier run or a user wrote, and setting only SystemdCgroup and the sandbox image."
  # With its owner and its mode.
  cp -p "${config}" "${next}"
  kept=true
fi
sed -i -E 's/^(\s*)SystemdCgroup = false/\1SystemdCgroup = true/' "${next}"
sed -i -E "s#^(\s*)sandbox = .*#\1sandbox = '${sandbox_image}'#" "${next}"
if ! grep -qE '^\s*SystemdCgroup = true' "${next}"; then
  echo "${config} has no SystemdCgroup setting to turn on. It was not changed." >&2
  exit 1
fi
if ! grep -qE "^\s*sandbox = '${sandbox_image}'" "${next}"; then
  echo "${config} has no sandbox setting to change. It was not changed." >&2
  exit 1
fi
if [ "${kept}" = true ] && cmp -s "${next}" "${config}"; then
  log "${config} already had both settings."
  rm -f "${next}"
else
  mv -f "${next}" "${config}"
fi

cat >/etc/crictl.yaml <<'EOF'
runtime-endpoint: unix:///run/containerd/containerd.sock
image-endpoint: unix:///run/containerd/containerd.sock
EOF

systemctl enable containerd kubelet
# Also when the file did not change in this run: an earlier run may have stopped before the restart, or a user may have
# corrected the file after a run that stopped at a missing setting, and containerd still runs with what it read then.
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
