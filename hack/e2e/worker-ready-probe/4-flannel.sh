#!/usr/bin/env bash
# Step 4 of #508: flannel from its release manifest, with its Network set to the Pod range of the workload cluster,
# and the time until both nodes are Ready.
set -euo pipefail
cd "$(dirname "$0")"; . ./env.sh
FLANNEL_VERSION=${FLANNEL_VERSION:-v0.29.0}
curl -fsSL "https://github.com/flannel-io/flannel/releases/download/${FLANNEL_VERSION}/kube-flannel.yml" \
  | sed "s|\"Network\": \"10.244.0.0/16\"|\"Network\": \"${POD_CIDR}\"|" | wk apply -f - >/dev/null
began=${SECONDS}
until [ "$(wk get nodes -o jsonpath='{range .items[*]}{.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}' | grep -c True)" = 2 ]; do sleep 2; done
log "both nodes Ready $((SECONDS - began)) s after flannel was applied"
wk -n kube-system wait pod -l k8s-app=kube-dns --for=condition=Ready --timeout=5m
log "CoreDNS Ready $((SECONDS - began)) s after flannel was applied"
