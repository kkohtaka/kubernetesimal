#!/usr/bin/env bash
# Throwaway (#509): builds the cluster of #508 again, without its connectivity checks: an Etcd of one member, a
# ControlPlane of two replicas, two joined workers, kube-proxy, CoreDNS, flannel, the kubelet client certificate of
# the API server, and konnectivity. Environment: WORK (a directory for the SSH key and logs), and what env.sh of
# ../worker-ready-probe reads.
set -euo pipefail
cd "$(dirname "$0")/../worker-ready-probe"
for s in 1-control-plane 2-join 3-addons 4-flannel 6-apiserver-to-kubelet 8-konnectivity 9-memory; do
  echo "=== ${s}"; began=${SECONDS}
  ./"${s}".sh
  echo "=== ${s}: $((SECONDS - began)) s"
done
