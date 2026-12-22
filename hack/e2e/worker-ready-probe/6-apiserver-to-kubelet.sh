#!/usr/bin/env bash
# Step 6 of #508: the direct path from the API server to kubelets, without a tunnel. The API server gets a client
# certificate for kubelets, signed by the cluster authority (as kubeadm's apiserver-kubelet-client), and dials nodes
# by their InternalIP, since the management cluster's DNS does not know the names of the workload's nodes.
set -euo pipefail
cd "$(dirname "$0")"; . ./env.sh
d=$(mktemp -d); trap 'rm -rf "$d"' EXIT
kubectl -n "${NAMESPACE}" get secret "${WORKLOAD}-ca" -o jsonpath='{.data.tls\.crt}' | base64 -d >"$d/ca.crt"
kubectl -n "${NAMESPACE}" get secret "${WORKLOAD}-ca" -o jsonpath='{.data.tls\.key}' | base64 -d >"$d/ca.key"
openssl req -new -newkey rsa:2048 -nodes -keyout "$d/tls.key" -subj "/O=system:masters/CN=kube-apiserver-kubelet-client" -out "$d/c.csr" 2>/dev/null
printf 'keyUsage=critical,digitalSignature,keyEncipherment\nextendedKeyUsage=clientAuth\n' >"$d/ext"
openssl x509 -req -in "$d/c.csr" -CA "$d/ca.crt" -CAkey "$d/ca.key" -CAcreateserial -days 2 -extfile "$d/ext" -out "$d/tls.crt" 2>/dev/null
kubectl -n "${NAMESPACE}" create secret tls "${WORKLOAD}-apiserver-kubelet-client" --cert="$d/tls.crt" --key="$d/tls.key" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "${NAMESPACE}" patch deployment "${WORKLOAD}-apiserver" --type=json -p '[
  {"op": "add", "path": "/spec/template/spec/volumes/-", "value": {"name": "kubelet-client", "secret": {"secretName": "'"${WORKLOAD}"'-apiserver-kubelet-client", "defaultMode": 288}}},
  {"op": "add", "path": "/spec/template/spec/containers/0/volumeMounts/-", "value": {"name": "kubelet-client", "mountPath": "/etc/kubernetes/kubelet-client", "readOnly": true}},
  {"op": "add", "path": "/spec/template/spec/containers/0/command/-", "value": "--kubelet-client-certificate=/etc/kubernetes/kubelet-client/tls.crt"},
  {"op": "add", "path": "/spec/template/spec/containers/0/command/-", "value": "--kubelet-client-key=/etc/kubernetes/kubelet-client/tls.key"},
  {"op": "add", "path": "/spec/template/spec/containers/0/command/-", "value": "--kubelet-preferred-address-types=InternalIP"}]'
kubectl -n "${NAMESPACE}" rollout status deployment "${WORKLOAD}-apiserver" --timeout=5m
