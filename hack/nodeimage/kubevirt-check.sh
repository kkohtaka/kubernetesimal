#!/usr/bin/env bash
# Boots a node image from its containerDisk under KubeVirt, on the cluster of the end-to-end tests, and checks it
# against the contract of a node image in docs/specs/nodepool/spec.md. The workflow node-image runs it on every
# candidate before it publishes it (ADR 0014).
#
# It runs in the cluster of the current kubeconfig after hack/e2e/cluster.sh. It boots the image as a
# VirtualMachineInstance from its containerDisk, with virtio disks and the masquerade network, as a node pool boots
# a node. A NoCloud seed gives cloud-init a cloud-config that creates a user with sudo and an SSH key, as the
# operator does, and Ed25519 SSH host keys. A client Pod logs in to the guest as that user, accepting only those host
# keys, and runs hack/nodeimage/guest-check.sh in it, which is the check that hack/nodeimage/check.sh runs under QEMU.
# It fails when the image cannot be pulled, the guest does not boot, nobody can log in, or a check fails.
#
# Usage: kubevirt-check.sh <image by digest> <Kubernetes version, for example v1.37.0>
#
# Environment:
#   REGISTRY_USERNAME   with REGISTRY_PASSWORD, the credentials for pulling the image, when its registry needs them
#   KEEP                true to keep the namespace and the virtual machine afterwards (default: false)
#
# Needs kubectl and ssh-keygen.
set -euo pipefail

image=${1:?Usage: kubevirt-check.sh <image by digest> <Kubernetes version>}
version=${2:?Usage: kubevirt-check.sh <image by digest> <Kubernetes version>}
version=v${version#v}
KEEP=${KEEP:-false}

NAMESPACE=node-image-check
VMI=node
CLIENT_IMAGE=alpine:3.21
# The user that the cloud-config creates, as the operator creates its login user (ETCD-023).
USER_NAME=kubernetesimal

if ! [[ "${image}" =~ @sha256:[0-9a-f]{64}$ ]]; then
  echo "${image} is not a reference by digest. A node pool takes a containerDisk only by digest (NP-002)." >&2
  exit 2
fi

cd "$(dirname "$0")/../.."

work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT

log() { echo "[kubevirt-check.sh $(date -u +%T)] $*"; }

diagnose() {
  set +e
  log "$1. Diagnostics follow."
  kubectl -n "${NAMESPACE}" get vmis,pods -o wide
  kubectl -n "${NAMESPACE}" describe vmis
  kubectl -n "${NAMESPACE}" describe pods
  for pod in $(kubectl -n "${NAMESPACE}" get pods -l kubevirt.io=virt-launcher -o name); do
    echo "--- the console of ${pod}"
    kubectl -n "${NAMESPACE}" logs "${pod}" -c guest-console-log --tail=150
  done
  kubectl -n "${NAMESPACE}" get events --sort-by=.lastTimestamp | tail -n 50
  exit 1
}

# A namespace left by an earlier run is replaced.
kubectl delete namespace "${NAMESPACE}" --ignore-not-found --wait=true >/dev/null
kubectl create namespace "${NAMESPACE}" >/dev/null

pull_secret=
if [ -n "${REGISTRY_USERNAME:-}" ]; then
  kubectl -n "${NAMESPACE}" create secret docker-registry registry --docker-server="${image%%/*}" \
    --docker-username="${REGISTRY_USERNAME}" \
    --docker-password="${REGISTRY_PASSWORD:?REGISTRY_USERNAME is set but REGISTRY_PASSWORD is not}" >/dev/null
  pull_secret=registry
fi

# The key of the login user, and the host key of the guest. The client knows the guest under an alias, since its
# address is known only once it runs.
ssh-keygen -q -t ed25519 -N '' -C "${USER_NAME}" -f "${work}/id_ed25519"
ssh-keygen -q -t ed25519 -N '' -C host -f "${work}/host-key"
echo "${VMI} $(cut -d' ' -f1,2 "${work}/host-key.pub")" >"${work}/known_hosts"
kubectl -n "${NAMESPACE}" create secret generic ssh --from-file=id_ed25519="${work}/id_ed25519" \
  --from-file=known_hosts="${work}/known_hosts" >/dev/null

cat >"${work}/user-data" <<EOF
#cloud-config
users:
  - name: ${USER_NAME}
    shell: /bin/bash
    sudo: ALL=(ALL) NOPASSWD:ALL
    lock_passwd: true
    ssh_authorized_keys:
      - $(cat "${work}/id_ed25519.pub")
ssh_deletekeys: true
ssh_genkeytypes: []
ssh_keys:
  ed25519_private: |
$(sed 's/^/    /' "${work}/host-key")
  ed25519_public: $(cat "${work}/host-key.pub")
EOF
kubectl -n "${NAMESPACE}" create secret generic cloud-init --from-file=userdata="${work}/user-data" >/dev/null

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

log "Booting ${image} under KubeVirt."
kubectl apply -f - <<EOF >/dev/null
apiVersion: kubevirt.io/v1
kind: VirtualMachineInstance
metadata:
  name: ${VMI}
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
    failureThreshold: 600
  volumes:
    - name: boot
      containerDisk:
        image: ${image}${pull_secret:+
        imagePullSecret: ${pull_secret}}
    - name: cloudinit
      cloudInitNoCloud:
        secretRef:
          name: cloud-init
EOF

start=$(date +%s)
if ! kubectl -n "${NAMESPACE}" wait pod client --for=condition=Ready --timeout=5m >/dev/null; then
  diagnose "The client Pod did not start"
fi
if ! kubectl -n "${NAMESPACE}" wait vmi "${VMI}" --for=jsonpath='{.status.phase}'=Running --timeout=10m >/dev/null; then
  diagnose "The virtual machine did not start"
fi
log "The virtual machine runs after $(($(date +%s) - start)) s."
if ! kubectl -n "${NAMESPACE}" wait vmi "${VMI}" --for=condition=Ready --timeout=10m >/dev/null; then
  diagnose "The SSH server of the guest did not answer"
fi
log "The SSH server of the guest answers after $(($(date +%s) - start)) s."
address=$(kubectl -n "${NAMESPACE}" get vmi "${VMI}" -o jsonpath='{.status.interfaces[0].ipAddress}')

ssh_guest() {
  kubectl -n "${NAMESPACE}" exec -i client -- ssh -i /ssh/id_ed25519 -o BatchMode=yes -o ConnectTimeout=5 \
    -o StrictHostKeyChecking=yes -o UserKnownHostsFile=/ssh/known_hosts -o HostKeyAlias="${VMI}" -o LogLevel=ERROR \
    "${USER_NAME}@${address}" "$@"
}

# The SSH server may answer before cloud-init has installed the user and the host keys.
logged_in=false
for _ in $(seq 1 60); do
  if ssh_guest true </dev/null 2>/dev/null; then
    logged_in=true
    break
  fi
  sleep 2
done
if [ "${logged_in}" != true ]; then
  ssh_guest true </dev/null || true
  diagnose "Nobody could log in to the guest as ${USER_NAME} with its host key"
fi
log "Logged in after $(($(date +%s) - start)) s."

log "Checking the guest."
if ! ssh_guest sudo bash -s -- "${version}" <hack/nodeimage/guest-check.sh; then
  diagnose "The guest does not meet the contract"
fi

if [ "${KEEP}" != true ]; then
  kubectl delete namespace "${NAMESPACE}" --wait=false >/dev/null
fi
log "${image} boots under KubeVirt and meets the contract as far as this check shows."
