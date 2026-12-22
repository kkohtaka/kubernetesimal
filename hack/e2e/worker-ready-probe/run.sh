#!/usr/bin/env bash
# Runs the steps of #508 in order, for one workload cluster. Environment: WORK (a directory for the SSH key and logs),
# WORKLOAD, SERVICE_CIDR, POD_CIDR (see env.sh).
set -euo pipefail
cd "$(dirname "$0")"
for s in 1-control-plane 2-join 3-addons 4-flannel 5-connectivity 6-apiserver-to-kubelet 7-apiserver-reach 8-konnectivity 7-apiserver-reach 9-memory; do
  echo "=== ${s}"; began=${SECONDS}
  ./"${s}".sh || echo "!!! ${s} failed"
  echo "=== ${s}: $((SECONDS - began)) s"
done
