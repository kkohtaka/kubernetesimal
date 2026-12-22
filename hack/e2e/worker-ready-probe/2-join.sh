#!/usr/bin/env bash
# Step 2 of #508: what kubeadm join reads (the objects of the adapter of #451), a bootstrap token, and two worker
# virtual machines of the node image of #476 on the Pod network with the bridge binding, joined over SSH with
# kubeadm join, as decision D3 of #495 has the operator do it.
set -euo pipefail
cd "$(dirname "$0")"; . ./env.sh
. ./workload-objects.inc
workload_objects | wk apply -f - >/dev/null
log "applied what kubeadm join reads"
id=$(head -c 3 /dev/urandom | od -An -tx1 | tr -d ' \n'); secret=$(head -c 8 /dev/urandom | od -An -tx1 | tr -d ' \n')
wk apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Secret
type: bootstrap.kubernetes.io/token
metadata: {name: bootstrap-token-${id}, namespace: kube-system}
stringData:
  token-id: "${id}"
  token-secret: "${secret}"
  expiration: "$(date -u -d '+2 hours' +%FT%TZ)"
  usage-bootstrap-authentication: "true"
  usage-bootstrap-signing: "true"
  auth-extra-groups: system:bootstrappers:kubeadm:default-node-token
YAML
hash=$(kubectl -n "${NAMESPACE}" get secret "${WORKLOAD}-ca" -o jsonpath='{.data.tls\.crt}' | base64 -d \
  | openssl x509 -pubkey -noout | openssl pkey -pubin -outform der | sha256sum | cut -d' ' -f1)
pub=$(kubectl -n "${NAMESPACE}" get secret wr-ssh -o jsonpath='{.data.id_ed25519\.pub}' | base64 -d)
began=${SECONDS}
for n in "${WORKLOAD}-node-0" "${WORKLOAD}-node-1"; do
kubectl apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Secret
metadata: {name: ${n}-cloudinit, namespace: ${NAMESPACE}}
stringData:
  userdata: |
    #cloud-config
    hostname: ${n}
    users:
      - name: probe
        sudo: ALL=(ALL) NOPASSWD:ALL
        shell: /bin/bash
        ssh_authorized_keys: ["${pub}"]
---
apiVersion: kubevirt.io/v1
kind: VirtualMachineInstance
metadata: {name: ${n}, namespace: ${NAMESPACE}, labels: {wr-probe: worker}}
spec:
  domain:
    cpu: {cores: 2}
    memory: {guest: 2Gi}
    devices:
      disks:
        - {name: boot, disk: {bus: virtio}}
        - {name: cloudinit, disk: {bus: virtio}}
      interfaces: [{name: default, bridge: {}}]
  networks: [{name: default, pod: {}}]
  volumes:
    - {name: boot, containerDisk: {image: "${NODE_IMAGE}"}}
    - {name: cloudinit, cloudInitNoCloud: {secretRef: {name: ${n}-cloudinit}}}
YAML
done
for n in "${WORKLOAD}-node-0" "${WORKLOAD}-node-1"; do
  until gssh "${n}" true 2>/dev/null; do sleep 3; done
  log "${n}: SSH answers after $((SECONDS - began)) s"
done
for n in "${WORKLOAD}-node-0" "${WORKLOAD}-node-1"; do
  gssh "${n}" "sudo cloud-init status --wait >/dev/null; sudo kubeadm join ${ENDPOINT}:6443 --token ${id}.${secret} --discovery-token-ca-cert-hash sha256:${hash}" \
    > "${WORK:-/tmp}/${n}-join.log" 2>&1 || { tail -20 "${WORK:-/tmp}/${n}-join.log"; exit 1; }
  log "${n}: joined after $((SECONDS - began)) s"
done
wk get nodes -o wide
log "host memory available with two workers: $(host_available) MiB"
