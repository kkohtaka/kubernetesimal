#!/usr/bin/env bash
# The checks of a node image that run inside its guest, against the contract of a node image in
# docs/specs/nodepool/spec.md, as far as one machine shows it. hack/nodeimage/check.sh runs it in a guest under QEMU,
# and hack/nodeimage/kubevirt-check.sh in a guest under KubeVirt. Each check prints a line that starts with PASS or
# FAIL, and the script exits with 1 when one failed. What it checks is listed at the top of check.sh.
#
# Run it as root in the guest, after cloud-init has started: ssh <guest> sudo bash -s -- <version> <guest-check.sh
#
# Usage: guest-check.sh <Kubernetes version, for example v1.37.0>
set -uo pipefail

version=${1:?Usage: guest-check.sh <Kubernetes version>}
version=v${version#v}
failed=0
pass() { echo "PASS  $*"; }
fail() { echo "FAIL  $*"; failed=1; }
check() {
  local description=$1
  shift
  if "$@" >/dev/null 2>&1; then pass "${description}"; else fail "${description}"; fi
}

cloud-init status --wait >/dev/null 2>&1
status=$(cloud-init status --format json 2>/dev/null)
if grep -q '"status": "done"' <<<"${status}" && grep -q '"errors": \[\]' <<<"${status}"; then
  pass "cloud-init has finished without errors"
else
  fail "cloud-init has finished without errors: ${status}"
fi
state=$(systemctl is-system-running --wait 2>/dev/null)
if [ "${state}" = running ]; then
  pass "systemd is running"
else
  fail "systemd is running: ${state}; failed units: $(systemctl list-units --failed --no-legend --plain | awk '{print $1}' | xargs)"
fi
check "sudo is installed" command -v sudo

# NP-020.
[ "$(stat -fc %T /sys/fs/cgroup)" = cgroup2fs ] && pass "NP-020: /sys/fs/cgroup is cgroup v2" ||
  fail "NP-020: /sys/fs/cgroup is cgroup v2: $(stat -fc %T /sys/fs/cgroup)"
check "NP-020: containerd answers on /run/containerd/containerd.sock" \
  crictl --runtime-endpoint unix:///run/containerd/containerd.sock version
kubelet=$(kubelet --version 2>&1)
[ "${kubelet}" = "Kubernetes ${version}" ] && pass "NP-020: kubelet --version reports ${version}" ||
  fail "NP-020: kubelet --version reports ${version}: ${kubelet}"
kubeadm=$(kubeadm version -o short 2>&1)
[ "${kubeadm}" = "${version}" ] && pass "NP-020: kubeadm version reports ${version}" ||
  fail "NP-020: kubeadm version reports ${version}: ${kubeadm}"

# The rest of "Running a node".
v1=$(awk '$3 == "cgroup" {print $2}' /proc/mounts)
[ -z "${v1}" ] && pass "no cgroup v1 hierarchy is mounted" || fail "no cgroup v1 hierarchy is mounted: ${v1}"
swap=$(swapon --show --noheadings)
[ -z "${swap}" ] && pass "swap is off" || fail "swap is off: ${swap}"
for module in overlay br_netfilter; do
  check "the kernel module ${module} is loaded" grep -q "^${module} " /proc/modules
done
for key in net.ipv4.ip_forward net.bridge.bridge-nf-call-iptables; do
  value=$(sysctl -n "${key}" 2>&1)
  [ "${value}" = 1 ] && pass "${key} is 1" || fail "${key} is 1: ${value}"
done
for unit in containerd kubelet; do
  check "${unit}.service is enabled" systemctl is-enabled --quiet "${unit}.service"
done
check "containerd.service is active" systemctl is-active --quiet containerd.service
check "containerd uses the systemd cgroup driver" bash -c "containerd config dump | grep -qE '^\s*SystemdCgroup = true'"
check "crictl is installed" command -v crictl
for image in $(kubeadm config images list --kubernetes-version "${version}" | grep -E '/(pause|kube-proxy):'); do
  check "${image} is in containerd" crictl inspecti "${image}"
done

# kubeadm join with only its preflight phase. 192.0.2.1 is an address for documentation, where nothing answers, and
# the discovery gives up after a few seconds instead of five minutes.
kubeadm config print join-defaults |
  sed -E 's/^( *apiServerEndpoint:).*/\1 192.0.2.1:6443/; s/^( *discovery:) [0-9].*/\1 5s/' >/tmp/join.yaml
output=$(kubeadm join phase preflight --config /tmp/join.yaml 2>&1)
code=$?
if grep -q 'Running pre-flight checks' <<<"${output}" && ! grep -qE '\[(ERROR|WARNING)' <<<"${output}" &&
  { [ "${code}" -eq 0 ] || grep -q "couldn't validate the identity of the API Server" <<<"${output}"; }; then
  pass "kubeadm join passes its preflight checks without errors and warnings"
  sed 's/^/      /' <<<"${output}"
else
  fail "kubeadm join passes its preflight checks without errors and warnings (exit ${code}):"
  sed 's/^/      /' <<<"${output}"
fi

df -h --output=size,used,avail / | sed 's/^/INFO  /'
exit "${failed}"
