#!/usr/bin/env bash
# Step 9 of #508: memory, from the summary API of the kubelets (no metrics-server): the management cluster's kind
# node per namespace and per container of the API server's Pods, and the workload's nodes per Pod.
set -euo pipefail
cd "$(dirname "$0")"; . ./env.sh
s=$(kubectl get --raw /api/v1/nodes/e2e-control-plane/proxy/stats/summary)
echo "host MemAvailable: $(host_available) MiB"
jq -r '[.pods[] | {ns: .podRef.namespace, m: (.memory.workingSetBytes // 0)}] | group_by(.ns)[] | "mgmt ns \(.[0].ns): \(map(.m) | add / 1048576 | round) MiB (\(length) pods)"' <<<"$s"
jq -r --arg ns "${NAMESPACE}" '.pods[] | select(.podRef.namespace == $ns) | .podRef.name as $p | .containers[] | "mgmt \($p)/\(.name): \((.memory.workingSetBytes // 0) / 1048576 | round) MiB"' <<<"$s"
for n in "${WORKLOAD}-node-0" "${WORKLOAD}-node-1"; do
  w=$(wk get --raw "/api/v1/nodes/${n}/proxy/stats/summary")
  jq -r --arg n "$n" '"\($n) node: \(.node.memory.workingSetBytes / 1048576 | round) MiB working set, \(.node.memory.availableBytes / 1048576 | round) MiB available", (.pods[] | "\($n) \(.podRef.namespace)/\(.podRef.name): \((.memory.workingSetBytes // 0) / 1048576 | round) MiB")' <<<"$w"
done
