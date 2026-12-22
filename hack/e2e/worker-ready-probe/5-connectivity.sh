#!/usr/bin/env bash
# Step 5 of #508: Pods of the workload cluster talking to each other, to Services, to cluster DNS, to the API server,
# and to the management cluster; and the MTU of the Pod network.
set -euo pipefail
cd "$(dirname "$0")"; . ./env.sh
wk apply -f - >/dev/null <<YAML
apiVersion: apps/v1
kind: Deployment
metadata: {name: echo, namespace: default}
spec:
  replicas: 2
  selector: {matchLabels: {app: echo}}
  template:
    metadata: {labels: {app: echo}}
    spec:
      topologySpreadConstraints: [{maxSkew: 1, topologyKey: kubernetes.io/hostname, whenUnsatisfiable: DoNotSchedule, labelSelector: {matchLabels: {app: echo}}}]
      containers: [{name: echo, image: registry.k8s.io/e2e-test-images/agnhost:2.53, args: [netexec, --http-port=8080]}]
---
apiVersion: v1
kind: Service
metadata: {name: echo, namespace: default}
spec: {selector: {app: echo}, ports: [{port: 80, targetPort: 8080}]}
---
apiVersion: v1
kind: Pod
metadata: {name: shell, namespace: default}
spec:
  nodeName: ${WORKLOAD}-node-1
  containers: [{name: shell, image: nicolaka/netshoot:v0.14, command: [sleep, infinity]}]
YAML
wk wait --for=condition=Available deployment/echo --timeout=5m >/dev/null
wk wait --for=condition=Ready pod/shell --timeout=5m >/dev/null
sh() { echo "\$ $*"; wk exec shell -- sh -c "$*" 2>&1 | sed 's/^/  /'; }
wk get pods -o wide
for ip in $(wk get pods -l app=echo -o jsonpath='{.items[*].status.podIP}'); do
  sh "curl -s --max-time 5 http://${ip}:8080/hostname; echo"
done
sh "ip -br link; ip route"
sh "cat /etc/resolv.conf"
sh "curl -s --max-time 5 http://echo/hostname; echo; curl -s --max-time 5 http://echo.default.svc.cluster.local/hostname; echo"
other=$(wk get pods -l app=echo -o wide --no-headers | awk '$7=="'"${WORKLOAD}"'-node-0" {print $6}')
sh "ping -c1 -W2 -M do -s 1402 ${other} | tail -2; ping -c1 -W2 -M do -s 1403 ${other} | tail -2"
sh "curl -sk --max-time 5 https://kubernetes.default.svc/version | head -3"
sh "TOKEN=\$(cat /var/run/secrets/kubernetes.io/serviceaccount/token); curl -s --max-time 5 --cacert /var/run/secrets/kubernetes.io/serviceaccount/ca.crt -H \"Authorization: Bearer \$TOKEN\" https://kubernetes.default.svc/api | head -5"
sh "nslookup ${ENDPOINT} | tail -3; nslookup ${ENDPOINT}.cluster.local | tail -3"
mgmt_dns=$(kubectl -n kube-system get svc kube-dns -o jsonpath='{.spec.clusterIP}')
mgmt_ip=$(kubectl -n "${NAMESPACE}" get svc "${WORKLOAD}-apiserver" -o jsonpath='{.spec.clusterIP}')
sh "dig +short @${mgmt_dns} ${ENDPOINT}.cluster.local; curl -sk --max-time 5 https://${mgmt_ip}:6443/version | head -3"
sh "nslookup dl.k8s.io | tail -3; curl -sI --max-time 10 https://dl.k8s.io | head -1"
gssh ${WORKLOAD}-node-0 'ip -d link show flannel.1 | head -3; ip route | grep -E "10\.244|flannel"'
