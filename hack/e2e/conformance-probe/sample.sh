#!/usr/bin/env bash
# Throwaway (#509): every minute, one line with the memory available on the host (the kind node), the working set of
# each virt-launcher, of the workload's API servers, and of each workload node as its kubelet reports it.
# Usage: sample.sh >samples.tsv, stopped by removing the file given as STOP.
cd "$(dirname "$0")/../worker-ready-probe"; . ./env.sh
while [ -e "${STOP:?}" ]; do
  s=$(kubectl get --raw /api/v1/nodes/e2e-control-plane/proxy/stats/summary 2>/dev/null)
  line="$(date -u +%FT%TZ)\thost_avail=$(host_available 2>/dev/null)"
  line+="\t$(jq -r --arg ns "${NAMESPACE}" '[.pods[] | select(.podRef.namespace == $ns) | .podRef.name as $p | .containers[] | select(.name == "compute" or .name == "kube-apiserver" or .name == "kube-controller-manager") | "\($p)=\((.memory.workingSetBytes // 0) / 1048576 | round)"] | join("\t")' <<<"$s" 2>/dev/null)"
  for n in "${WORKLOAD}-node-0" "${WORKLOAD}-node-1"; do
    w=$(wk get --raw "/api/v1/nodes/${n}/proxy/stats/summary" 2>/dev/null)
    line+="\t$(jq -r --arg n "$n" '"\($n)_ws=\(.node.memory.workingSetBytes / 1048576 | round)\t\($n)_avail=\(.node.memory.availableBytes / 1048576 | round)\t\($n)_pods=\(.pods | length)"' <<<"$w" 2>/dev/null)"
  done
  echo -e "$line"
  sleep 60
done
