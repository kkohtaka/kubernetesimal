#!/usr/bin/env bash
# Measures pulling, importing, and booting a node image on the cluster of the end-to-end tests, for issue #476. The
# node image is a containerDisk that hack/e2e/nodeimage-probe-build.sh built. It is an experiment, not a test: it
# fails only when an image cannot be pulled or imported, or a virtual machine does not boot.
#
# It runs in the cluster of the current kubeconfig after hack/e2e/cluster.sh and hack/e2e/image.sh, as the workflow
# node-image-probe does, and measures, one after the other:
#   - the pull of the node image, of the stock base image, and of virt-launcher by the container runtime of the kind
#     node, as the kubelet pulls a containerDisk;
#   - the import of the boot image of the etcd tests that hack/e2e/image.sh did, from its DataVolume;
#   - the import through the Containerized Data Importer of the stock base and of the node image from the registry,
#     and of the same base from a URL, as the end-to-end tests imported Fedora 37 before (ADR 0003);
#   - the boot of three virtual machines, which stay running: the stock base and the node image from their
#     containerDisks, and the node image from its imported volume. A virtual machine has booted when its SSH server
#     answers; then the script logs in and reports what the guest has;
#   - the memory and the disk that the runner has left with the three virtual machines running.
# The report is printed, and appended to the file GITHUB_STEP_SUMMARY when it is set.
#
# Usage: nodeimage-probe.sh
#
# Environment:
#   NODE_IMAGE          the containerDisk of the node image (required)
#   BASE_IMAGE          the containerDisk of the base (default: Ubuntu 26.04, pinned as in nodeimage-probe-build.sh)
#   URL_IMAGE           the URL of the same base as a disk image (default: the Ubuntu 26.04 cloud image)
#   REGISTRY_USERNAME   with REGISTRY_PASSWORD, the credentials for NODE_IMAGE, when its registry needs them
#   KUBERNETES_VERSION  the version that the guest of the node image should have (default: v1.37.4)
#   CLUSTER_NAME        the name of the kind cluster (default: e2e)
#
# Needs kubectl, docker, jq, and ssh-keygen.
set -euo pipefail

NODE_IMAGE=${NODE_IMAGE:?NODE_IMAGE names the containerDisk of the node image}
BASE_IMAGE=${BASE_IMAGE:-quay.io/containerdisks/ubuntu:26.04@sha256:9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a}
URL_IMAGE=${URL_IMAGE:-https://cloud-images.ubuntu.com/releases/26.04/release/ubuntu-26.04-server-cloudimg-amd64.img}
KUBERNETES_VERSION=${KUBERNETES_VERSION:-v1.37.4}
CLUSTER_NAME=${CLUSTER_NAME:-e2e}

NAMESPACE=nodeimage-probe
NODE=${CLUSTER_NAME}-control-plane
CLIENT_IMAGE=alpine:3.21

cd "$(dirname "$0")/../.."

work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT

log() { echo "[$(date -u +%T)] $*"; }

report_lines=()
report() { report_lines+=("$*"); }
emit_report() {
  printf '%s\n' "${report_lines[@]}"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    printf '%s\n' "${report_lines[@]}" >>"${GITHUB_STEP_SUMMARY}"
  fi
}

diagnose() {
  set +e
  log "$1. Diagnostics follow."
  kubectl -n "${NAMESPACE}" get datavolumes,persistentvolumeclaims,vmis,pods -o wide
  kubectl -n "${NAMESPACE}" describe datavolumes,vmis
  kubectl -n "${NAMESPACE}" describe pods
  for pod in $(kubectl -n "${NAMESPACE}" get pods -o name); do
    echo "--- logs of ${pod}"
    kubectl -n "${NAMESPACE}" logs "${pod}" --all-containers --tail=100
  done
  report ""
  report "**$1.** The log of the step has the diagnostics."
  emit_report
  exit 1
}

mib() { echo $(($1 / 1048576)); }

# untagged drops the tag of a reference that also has a digest: the Containerized Data Importer does not take both.
untagged() {
  local ref=$1 name
  if [[ "${ref}" == *@* ]]; then
    name=${ref%@*}
    if [[ "${name##*/}" == *:* ]]; then
      name=${name%:*}
    fi
    ref=${name}@${ref#*@}
  fi
  echo "${ref}"
}

# runner_row records the memory and the disk that the runner has left, for the table at the end.
runner_rows=()
runner_row() {
  local available disk
  available=$(awk '/^MemAvailable:/ {print int($2 / 1024)}' /proc/meminfo)
  disk=$(df -h --output=avail / | tail -n 1 | xargs)
  runner_rows+=("| $1 | ${available} MiB | ${disk} |")
}

# dv_seconds prints how long a DataVolume took from its creation until it became ready.
dv_seconds() {
  kubectl -n "$1" get datavolume "$2" -o json | jq '
    ([.status.conditions[] | select(.type == "Ready" and .status == "True") | .lastTransitionTime | fromdate][0])
    - (.metadata.creationTimestamp | fromdate)'
}

NODE_IMAGE=$(untagged "${NODE_IMAGE}")
BASE_IMAGE=$(untagged "${BASE_IMAGE}")

report "## Pulling, importing, and booting the node image"
report ""
report "Node image: \`${NODE_IMAGE}\`. Base: \`${BASE_IMAGE}\`."
runner_row "Before the probe (kind, Calico, KubeVirt, the importer, and the boot image of the etcd tests)"

kubectl create namespace "${NAMESPACE}" --dry-run=client -o yaml | kubectl apply -f - >/dev/null

# ---------------------------------------------------------------------------------------------------------------------
# Pulls by the container runtime of the node, which is what the kubelet does for a containerDisk.

creds=()
pull_secret=
cdi_secret=
if [ -n "${REGISTRY_USERNAME:-}" ]; then
  creds=(--creds "${REGISTRY_USERNAME}:${REGISTRY_PASSWORD:?REGISTRY_USERNAME is set but REGISTRY_PASSWORD is not}")
  kubectl -n "${NAMESPACE}" create secret docker-registry registry --docker-server="${NODE_IMAGE%%/*}" \
    --docker-username="${REGISTRY_USERNAME}" --docker-password="${REGISTRY_PASSWORD}" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "${NAMESPACE}" create secret generic registry-cdi --from-literal=accessKeyId="${REGISTRY_USERNAME}" \
    --from-literal=secretKey="${REGISTRY_PASSWORD}" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  pull_secret=registry
  cdi_secret=registry-cdi
fi

launcher=$(kubectl -n kubevirt get deployment virt-controller -o json \
  | jq -r '.spec.template.spec.containers[0].args as $a | ($a | index("--launcher-image")) as $i
      | if $i == null then empty else $a[$i + 1] end')
if [ -z "${launcher}" ]; then
  launcher=$(kubectl -n kubevirt get kubevirt kubevirt \
    -o jsonpath='{.status.observedKubeVirtRegistry}/virt-launcher:{.status.observedKubeVirtVersion}')
fi

report ""
report "| Pulled by the node | Time | Size unpacked |"
report "|---|---|---|"
pull() {
  local label=$1 ref=$2 start seconds size
  shift 2
  log "Pulling ${ref} into the node."
  start=$(date +%s)
  if ! docker exec "${NODE}" crictl pull "$@" "${ref}" >/dev/null; then
    diagnose "The node could not pull ${ref}"
  fi
  seconds=$(($(date +%s) - start))
  size=$(docker exec "${NODE}" crictl inspecti -o json "${ref}" | jq '.status.size | tonumber')
  report "| ${label} | ${seconds} s | $(mib "${size}") MiB |"
}
pull "virt-launcher, which every virtual machine needs" "${launcher}"
pull "Stock base containerDisk" "${BASE_IMAGE}"
pull "Node image containerDisk" "${NODE_IMAGE}" "${creds[@]}"

# ---------------------------------------------------------------------------------------------------------------------
# Imports through the Containerized Data Importer, one after the other.

report ""
report "| Imported by the Containerized Data Importer | Time until the DataVolume is ready | Size of the volume |"
report "|---|---|---|"
if kubectl -n e2e-etcd get datavolume boot-image >/dev/null 2>&1; then
  report "| Boot image of the etcd tests, from the registry (hack/e2e/image.sh) | $(dv_seconds e2e-etcd boot-image) s |" \
    "$(kubectl -n e2e-etcd get pvc boot-image -o jsonpath='{.status.capacity.storage}') |"
fi

# import creates a DataVolume with a source and waits until it is ready.
import() {
  local label=$1 name=$2 source=$3 start
  log "Importing ${name}."
  start=$(date +%s)
  kubectl apply -f - <<EOF
apiVersion: cdi.kubevirt.io/v1beta1
kind: DataVolume
metadata:
  name: ${name}
  namespace: ${NAMESPACE}
  annotations:
    cdi.kubevirt.io/storage.bind.immediate.requested: "true"
spec:
  source:
${source}
  pvc:
    accessModes:
      - ReadWriteOnce
    resources:
      requests:
        storage: 10Gi
EOF
  if ! kubectl -n "${NAMESPACE}" wait datavolume "${name}" --for=jsonpath='{.status.phase}'=Succeeded --timeout=20m; then
    diagnose "The import of ${name} did not finish"
  fi
  report "| ${label} | $(dv_seconds "${NAMESPACE}" "${name}") s (waited $(($(date +%s) - start)) s) |" \
    "$(kubectl -n "${NAMESPACE}" get pvc "${name}" -o jsonpath='{.status.capacity.storage}') |"
}
# The volumes of the base are only measured, and deleted right away: the disk of the runner is small. The volume of
# the node image is booted below.
import "Stock base, from the registry" base-registry "    registry:
      url: docker://${BASE_IMAGE}"
kubectl -n "${NAMESPACE}" delete datavolume base-registry --wait=true >/dev/null
import "Stock base, from a URL (${URL_IMAGE})" base-url "    http:
      url: ${URL_IMAGE}"
kubectl -n "${NAMESPACE}" delete datavolume base-url --wait=true >/dev/null
import "Node image, from the registry" node-registry "    registry:
      url: docker://${NODE_IMAGE}${cdi_secret:+
      secretRef: ${cdi_secret}}"
runner_row "After the imports"

# ---------------------------------------------------------------------------------------------------------------------
# Boots. A client Pod logs in to the guests over SSH, as the operator does.

ssh-keygen -q -t ed25519 -N '' -C nodeimage-probe -f "${work}/id_ed25519"
kubectl -n "${NAMESPACE}" create secret generic ssh --from-file=id_ed25519="${work}/id_ed25519" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl apply -f - <<EOF >/dev/null
apiVersion: v1
kind: Pod
metadata:
  name: client
  namespace: ${NAMESPACE}
spec:
  containers:
    - name: client
      image: ${CLIENT_IMAGE}
      command: ["sh", "-c", "apk add --no-cache openssh-client >/dev/null && touch /tmp/ready && exec sleep infinity"]
      readinessProbe:
        exec:
          command: ["test", "-e", "/tmp/ready"]
        periodSeconds: 2
      volumeMounts:
        - name: ssh
          mountPath: /ssh
  volumes:
    - name: ssh
      secret:
        secretName: ssh
        defaultMode: 0400
EOF
if ! kubectl -n "${NAMESPACE}" wait pod client --for=condition=Ready --timeout=5m; then
  diagnose "The client Pod did not start"
fi

user_data=$(
  cat <<EOF
#cloud-config
users:
  - name: probe
    sudo: ALL=(ALL) NOPASSWD:ALL
    shell: /bin/bash
    ssh_authorized_keys:
      - $(cat "${work}/id_ed25519.pub")
EOF
)

# guest is what the script asks a guest. A line "key=value" is one row of the report.
# shellcheck disable=SC2016 # It is expanded in the guest.
guest='
sudo cloud-init status --wait >/dev/null 2>&1 || true
. /etc/os-release
echo "Operating system=${PRETTY_NAME}, kernel $(uname -r)"
echo "cgroup file system=$(stat -fc %T /sys/fs/cgroup)"
echo "Root file system=$(df -h --output=size,avail / | tail -n 1 | xargs | sed "s/ / total, /") free"
echo "Memory used by the guest=$(free -m | awk "/^Mem:/ {print \$3}") MiB"
if command -v containerd >/dev/null; then
  echo "containerd=$(containerd --version | cut -d" " -f3), $(systemctl is-active containerd)"
  echo "kubelet=$(kubelet --version | cut -d" " -f2), $(systemctl is-enabled kubelet)"
  echo "kubeadm=$(kubeadm version -o short)"
else
  echo "containerd=not installed"
fi
echo "Boot as systemd-analyze reports it=$(systemd-analyze 2>/dev/null | head -n 1 | sed "s/^Startup finished in //")"
echo "cloud-init=$(sudo cloud-init status 2>/dev/null | sed -n "s/^status: //p")"
'

# boot starts a virtual machine with a disk, waits until it runs and until its SSH server answers, and logs in.
boot() {
  local label=$1 name=$2 volume=$3 start running ready address output
  log "Booting ${name}."
  kubectl apply -f - <<EOF >/dev/null
apiVersion: kubevirt.io/v1
kind: VirtualMachineInstance
metadata:
  name: ${name}
  namespace: ${NAMESPACE}
spec:
  domain:
    cpu:
      cores: 2
    resources:
      requests:
        memory: 2Gi
    devices:
      disks:
        - name: boot
          disk:
            bus: virtio
        - name: cloudinit
          disk:
            bus: virtio
      interfaces:
        - name: default
          masquerade: {}
  networks:
    - name: default
      pod: {}
  readinessProbe:
    tcpSocket:
      port: 22
    periodSeconds: 1
    failureThreshold: 1200
  volumes:
    - name: boot
${volume}
    - name: cloudinit
      cloudInitNoCloud:
        userData: |
          ${user_data//$'\n'/$'\n'          }
EOF
  start=$(date +%s)
  if ! kubectl -n "${NAMESPACE}" wait vmi "${name}" --for=jsonpath='{.status.phase}'=Running --timeout=10m; then
    diagnose "The virtual machine ${name} did not start"
  fi
  running=$(($(date +%s) - start))
  if ! kubectl -n "${NAMESPACE}" wait vmi "${name}" --for=condition=Ready --timeout=10m; then
    diagnose "The guest of ${name} did not boot"
  fi
  ready=$(($(date +%s) - start))
  address=$(kubectl -n "${NAMESPACE}" get vmi "${name}" -o jsonpath='{.status.interfaces[0].ipAddress}')
  output=
  for _ in $(seq 1 60); do
    if output=$(kubectl -n "${NAMESPACE}" exec client -- ssh -i /ssh/id_ed25519 -o StrictHostKeyChecking=no \
      -o UserKnownHostsFile=/dev/null -o ConnectTimeout=5 -o LogLevel=ERROR "probe@${address}" "${guest}"); then
      break
    fi
    output=
    sleep 2
  done
  if [ -z "${output}" ]; then
    diagnose "Nobody could log in to ${name} over SSH"
  fi
  report ""
  report "### ${label}"
  report ""
  report "| | |"
  report "|---|---|"
  report "| Running after | ${running} s |"
  report "| SSH answers after | ${ready} s |"
  report "| Logged in after | $(($(date +%s) - start)) s |"
  while IFS='=' read -r key value; do
    if [ -n "${key}" ]; then
      report "| ${key} | ${value} |"
    fi
  done <<<"${output}"
}

boot "Stock base, from its containerDisk" base-containerdisk "      containerDisk:
        image: ${BASE_IMAGE}"
boot "Node image, from its containerDisk" node-containerdisk "      containerDisk:
        image: ${NODE_IMAGE}${pull_secret:+
        imagePullSecret: ${pull_secret}}"
boot "Node image, from its imported volume" node-pvc "      persistentVolumeClaim:
        claimName: node-registry"

if ! grep -qF "| kubelet | ${KUBERNETES_VERSION}," <(printf '%s\n' "${report_lines[@]}"); then
  report ""
  report "**The guest of the node image does not have the kubelet ${KUBERNETES_VERSION}.**"
fi

# ---------------------------------------------------------------------------------------------------------------------
# What the runner has left, with the three virtual machines running.

log "Letting the guests settle for a minute."
sleep 60
report ""
report "### With the three virtual machines running"
report ""
runner_row "With the three virtual machines running"
report "| Runner | Memory available | Free on / |"
report "|---|---|---|"
for row in "${runner_rows[@]}"; do
  report "${row}"
done
report ""
report "| virt-launcher Pod | Memory (working set) | CPU |"
report "|---|---|---|"
summary=$(kubectl get --raw "/api/v1/nodes/${NODE}/proxy/stats/summary")
while read -r row; do
  report "${row}"
done < <(jq -r --arg ns "${NAMESPACE}" '.pods[] | select(.podRef.namespace == $ns and
    (.podRef.name | startswith("virt-launcher-")))
  | "| \(.podRef.name) | \((.memory.workingSetBytes // 0) / 1048576 | round) MiB | \((.cpu.usageNanoCores // 0) / 1e9 * 100 | round / 100) |"' \
  <<<"${summary}")
report ""
report "The node reports $(jq '(.node.memory.availableBytes // 0) / 1048576 | round' <<<"${summary}") MiB available" \
  "and $(jq '(.node.fs.availableBytes // 0) / 1073741824 * 10 | round / 10' <<<"${summary}") GiB free on its file system."
emit_report
