#!/usr/bin/env bash
# Step 3 of #508, by hand: the operator is stopped so that it leaves hand-made changes alone; the controller manager
# allocates Pod ranges to nodes (what spec.podCIDR of decision D9 would give it); kube-proxy and CoreDNS are installed
# by kubeadm itself (kubeadm init phase addon) from a worker, with the administrator's kubeconfig, so that they are
# exactly what kubeadm would install.
set -euo pipefail
cd "$(dirname "$0")"; . ./env.sh
kubectl -n kubernetesimal scale deployment kubernetesimal-controller-manager --replicas=0
kubectl -n "${NAMESPACE}" patch deployment "${WORKLOAD}-controller-manager" --type=json -p "[
  {\"op\": \"add\", \"path\": \"/spec/template/spec/containers/0/command/-\", \"value\": \"--allocate-node-cidrs=true\"},
  {\"op\": \"add\", \"path\": \"/spec/template/spec/containers/0/command/-\", \"value\": \"--cluster-cidr=${POD_CIDR}\"}]"
kubectl -n "${NAMESPACE}" rollout status deployment "${WORKLOAD}-controller-manager" --timeout=5m
kubectl -n "${NAMESPACE}" get secret "${WORKLOAD}-kubeconfig" -o jsonpath='{.data.value}' | base64 -d \
  | gssh ${WORKLOAD}-node-0 'cat > /tmp/admin.conf'
dns=$(awk -F'[./]' '{print $1"."$2"."$3"."$4+10}' <<<"${SERVICE_CIDR}")
gssh ${WORKLOAD}-node-0 "cat > /tmp/kubeadm.yaml" <<YAML
apiVersion: kubeadm.k8s.io/v1beta4
kind: InitConfiguration
---
apiVersion: kubeadm.k8s.io/v1beta4
kind: ClusterConfiguration
kubernetesVersion: ${CP_VERSION}
controlPlaneEndpoint: ${ENDPOINT}:6443
certificatesDir: /tmp/pki   # empty: the addon phase then does not look for keys of the authorities
networking: {dnsDomain: cluster.local, serviceSubnet: ${SERVICE_CIDR}, podSubnet: ${POD_CIDR}}
YAML
began=${SECONDS}
gssh ${WORKLOAD}-node-0 'mkdir -p /tmp/pki; sudo kubeadm init phase addon all --config /tmp/kubeadm.yaml --kubeconfig /tmp/admin.conf; rm -f /tmp/admin.conf'
wk -n kube-system get svc kube-dns -o wide
log "addons applied in $((SECONDS - began)) s (cluster DNS should be ${dns})"
