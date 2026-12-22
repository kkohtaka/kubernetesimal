# Shared settings of the throwaway experiment of issue #508. Sourced by the other scripts.
NAMESPACE=e2e-etcd
WORKLOAD=${WORKLOAD:-wr}
ETCD=${WORKLOAD}-etcd
CP_VERSION=${CP_VERSION:-v1.37.4}
SERVICE_CIDR=${SERVICE_CIDR:-10.128.0.0/16}
POD_CIDR=${POD_CIDR:-10.244.0.0/16}
NODE_IMAGE=${NODE_IMAGE:-ghcr.io/kkohtaka/kubernetesimal/node-image-probe:50834564879-packer}
ENDPOINT=${WORKLOAD}-apiserver.${NAMESPACE}.svc
log() { echo "[$(date -u +%T)] $*"; }
# wk runs kubectl against the workload cluster from the client Pod, with the administrator's kubeconfig.
# The client Pod runs in the management cluster, so kubectl would default to its namespace there: /tmp/kc is the
# administrator's kubeconfig with the namespace default (1-control-plane.sh writes it).
wk() { kubectl -n "${NAMESPACE}" exec -i "${WORKLOAD}-client" -- kubectl --kubeconfig=/tmp/kc "$@"; }
# gssh runs a command in a worker guest over SSH from the client Pod.
gssh() { local vm=$1; shift; local ip; ip=$(kubectl -n "${NAMESPACE}" get vmi "${vm}" -o jsonpath='{.status.interfaces[0].ipAddress}'); kubectl -n "${NAMESPACE}" exec -i "${WORKLOAD}-client" -- ssh -q -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ConnectTimeout=5 -i /ssh/id_ed25519 "probe@${ip}" "$@"; }
host_available() { docker exec e2e-control-plane awk '/^MemAvailable:/ {print int($2 / 1024)}' /proc/meminfo; }
