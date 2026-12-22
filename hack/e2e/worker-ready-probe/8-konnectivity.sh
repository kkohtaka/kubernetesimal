#!/usr/bin/env bash
# Step 8 of #508: konnectivity, as decision D10 of #495 has it. A konnectivity server runs as a sidecar of each API
# server, which talks to it over a Unix socket (gRPC, egress selection "cluster"). The server listens for agents on
# port 8132, exposed by the API server's Service, and authenticates them with projected service account tokens. The
# agents run as a DaemonSet in the workload cluster.
#
# AGENT_MODE=hostnetwork (default): the agents use the node's network and resolver, which is the management
# cluster's DNS, and find the server by the name of the API server's Service.
# AGENT_MODE=podnetwork: the agents run on the Pod network with the workload's cluster DNS, to see what that name does
# there.
set -euo pipefail
cd "$(dirname "$0")"; . ./env.sh
KONNECTIVITY_VERSION=${KONNECTIVITY_VERSION:-v0.37.3}
AGENT_MODE=${AGENT_MODE:-hostnetwork}
sock=/etc/kubernetes/konnectivity-server/konnectivity-server.socket
if ! kubectl -n "${NAMESPACE}" get configmap "${WORKLOAD}-egress-selector" >/dev/null 2>&1; then
kubectl -n "${NAMESPACE}" apply -f - >/dev/null <<YAML
apiVersion: v1
kind: ConfigMap
metadata: {name: ${WORKLOAD}-egress-selector}
data:
  egress-selector-configuration.yaml: |
    apiVersion: apiserver.k8s.io/v1beta1
    kind: EgressSelectorConfiguration
    egressSelections:
      - name: cluster
        connection:
          proxyProtocol: GRPC
          transport: {uds: {udsName: ${sock}}}
YAML
replicas=$(kubectl -n "${NAMESPACE}" get deployment "${WORKLOAD}-apiserver" -o jsonpath='{.spec.replicas}')
kubectl -n "${NAMESPACE}" patch deployment "${WORKLOAD}-apiserver" --type=json -p '[
  {"op": "add", "path": "/spec/template/spec/volumes/-", "value": {"name": "egress", "configMap": {"name": "'"${WORKLOAD}"'-egress-selector"}}},
  {"op": "add", "path": "/spec/template/spec/volumes/-", "value": {"name": "konnectivity-uds", "emptyDir": {}}},
  {"op": "add", "path": "/spec/template/spec/volumes/-", "value": {"name": "kubeconfig", "secret": {"secretName": "'"${WORKLOAD}"'-kubeconfig", "defaultMode": 288}}},
  {"op": "add", "path": "/spec/template/spec/containers/0/volumeMounts/-", "value": {"name": "egress", "mountPath": "/etc/kubernetes/egress", "readOnly": true}},
  {"op": "add", "path": "/spec/template/spec/containers/0/volumeMounts/-", "value": {"name": "konnectivity-uds", "mountPath": "/etc/kubernetes/konnectivity-server"}},
  {"op": "add", "path": "/spec/template/spec/containers/0/command/-", "value": "--egress-selector-config-file=/etc/kubernetes/egress/egress-selector-configuration.yaml"},
  {"op": "add", "path": "/spec/template/spec/containers/-", "value": {
    "name": "konnectivity-server",
    "image": "registry.k8s.io/kas-network-proxy/proxy-server:'"${KONNECTIVITY_VERSION}"'",
    "command": ["/proxy-server",
      "--uds-name='"${sock}"'", "--delete-existing-uds-file",
      "--cluster-cert=/etc/kubernetes/tls/tls.crt", "--cluster-key=/etc/kubernetes/tls/tls.key",
      "--mode=grpc", "--server-port=0", "--agent-port=8132", "--admin-port=8133", "--health-port=8134",
      "--agent-namespace=kube-system", "--agent-service-account=konnectivity-agent",
      "--kubeconfig=/etc/kubernetes/kubeconfig/value", "--authentication-audience=system:konnectivity-server",
      "--server-count='"${replicas}"'", "--proxy-strategies=destHost,default"],
    "ports": [{"name": "agent", "containerPort": 8132}],
    "livenessProbe": {"httpGet": {"path": "/healthz", "port": 8134}, "initialDelaySeconds": 10},
    "resources": {"requests": {"cpu": "10m", "memory": "32Mi"}},
    "volumeMounts": [
      {"name": "konnectivity-uds", "mountPath": "/etc/kubernetes/konnectivity-server"},
      {"name": "tls", "mountPath": "/etc/kubernetes/tls", "readOnly": true},
      {"name": "kubeconfig", "mountPath": "/etc/kubernetes/kubeconfig", "readOnly": true}]}}]'
kubectl -n "${NAMESPACE}" patch service "${WORKLOAD}-apiserver" --type=json -p '[
  {"op": "add", "path": "/spec/ports/-", "value": {"name": "konnectivity", "port": 8132, "targetPort": 8132, "protocol": "TCP"}}]'
began=${SECONDS}
kubectl -n "${NAMESPACE}" rollout status deployment "${WORKLOAD}-apiserver" --timeout=10m
log "API servers with konnectivity servers rolled out in $((SECONDS - began)) s"
fi
if [ "${AGENT_MODE}" = hostnetwork ]; then net='hostNetwork: true
      dnsPolicy: Default'; else net='dnsPolicy: ClusterFirst'; fi
agents=$(cat <<YAML
apiVersion: v1
kind: ServiceAccount
metadata: {name: konnectivity-agent, namespace: kube-system}
---
apiVersion: apps/v1
kind: DaemonSet
metadata: {name: konnectivity-agent, namespace: kube-system}
spec:
  selector: {matchLabels: {k8s-app: konnectivity-agent}}
  template:
    metadata: {labels: {k8s-app: konnectivity-agent}}
    spec:
      priorityClassName: system-node-critical
      serviceAccountName: konnectivity-agent
      tolerations: [{operator: Exists}]
      ${net}
      containers:
        - name: konnectivity-agent
          image: registry.k8s.io/kas-network-proxy/proxy-agent:${KONNECTIVITY_VERSION}
          command: [/proxy-agent]
          args:
            - --ca-cert=/var/run/secrets/kubernetes.io/serviceaccount/ca.crt
            - --proxy-server-host=${ENDPOINT}
            - --proxy-server-port=8132
            - --admin-server-port=8133
            - --health-server-port=8134
            - --agent-identifiers=ipv4=\$(HOST_IP)
            - --service-account-token-path=/var/run/secrets/tokens/konnectivity-agent-token
          env: [{name: HOST_IP, valueFrom: {fieldRef: {fieldPath: status.hostIP}}}]
          livenessProbe: {httpGet: {path: /healthz, port: 8134}, initialDelaySeconds: 15}
          resources: {requests: {cpu: 10m, memory: 32Mi}}
          volumeMounts: [{name: token, mountPath: /var/run/secrets/tokens}]
      volumes:
        - name: token
          projected:
            sources: [{serviceAccountToken: {path: konnectivity-agent-token, audience: system:konnectivity-server}}]
YAML
)
# The API servers have just restarted, and a connection may still go to one that is shutting down.
until wk apply -f - >/dev/null <<<"${agents}"; do sleep 2; done
began=${SECONDS}
wk -n kube-system rollout status daemonset konnectivity-agent --timeout=5m
log "agents (${AGENT_MODE}) rolled out in $((SECONDS - began)) s"
