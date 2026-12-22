#!/usr/bin/env bash
# Runs a ControlPlane of kubernetesimal as a Cluster API control plane provider and joins one worker machine of
# cluster-api-provider-kubevirt to it, for issue #451. It is an experiment, not a test: it measures and reports, and
# fails only when a step it cannot go on without fails.
#
# It runs in the cluster of the current kubeconfig after hack/e2e/cluster.sh, the installation of the operator
# ('make e2e E2E_RUN=^TestInstall$'), and hack/e2e/image.sh, and:
#   1. creates an Etcd object and a ControlPlane object as the end-to-end tests do, and waits until the control plane
#      is available;
#   2. installs cert-manager, the core of Cluster API, the kubeadm bootstrap provider, and cluster-api-provider-kubevirt
#      from their release manifests, one after the other, and measures how long each takes to become available and
#      how much memory each uses;
#   3. applies the thin adapter (hack/e2e/capi-probe-adapter.sh): what Cluster API, the kubeadm bootstrap provider, and
#      kubeadm join need from the control plane that the operator does not give them;
#   4. creates a Cluster that refers to the ControlPlane and to an externally managed KubevirtCluster, and a
#      MachineDeployment of one worker machine from the node image of issue #476, and measures how long the machine
#      takes to become a Node of the workload cluster;
#   5. reports the memory of the providers again, the memory the machine has left, and what the guest logged.
# The report is printed, and appended to the file GITHUB_STEP_SUMMARY when it is set.
#
# Usage: capi-probe.sh
#
# Environment:
#   NODE_IMAGE          the containerDisk of the worker machine (default: the node image of #476, Kubernetes v1.37.4)
#   CLUSTER_NAME        the name of the kind cluster (default: e2e)
#   SKIP_ADAPTER        1 to skip step 3, to see what fails without it
#   JOIN_TIMEOUT        how long to wait for the Node, in seconds (default: 900)
#
# Needs kubectl, curl, and jq.
set -euo pipefail

NODE_IMAGE=${NODE_IMAGE:-ghcr.io/kkohtaka/kubernetesimal/node-image-probe:50834564879-packer}
CLUSTER_NAME=${CLUSTER_NAME:-e2e}
JOIN_TIMEOUT=${JOIN_TIMEOUT:-900}

CERT_MANAGER_VERSION=v1.21.3
CAPI_VERSION=v1.15.1
CAPK_VERSION=v0.11.2

# The same objects as the end-to-end tests of control planes: test/e2e/controlplane_test.go.
NAMESPACE=e2e-etcd
ETCD=capi-etcd
ETCD_VERSION=3.7.5
ETCD_REPLICAS=3
WORKLOAD=capi
# The version of the kubelet and kubeadm of the node image, so that the Machine is up to date with the control plane.
CP_VERSION=${CP_VERSION:-v1.37.4}
CP_REPLICAS=2
SERVICE_CIDR=10.128.0.0/16
POD_CIDR=10.244.0.0/16
BOOT_IMAGE_CLAIM=fedora

NODE=${CLUSTER_NAME}-control-plane

cd "$(dirname "$0")/../.."

work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT

log() { echo "[$(date -u +%T)] $*"; }

report_lines=()
report() { report_lines+=("$*"); }
# print_report prints the report with every IPv4 address masked, so that it can be published.
print_report() {
  printf '%s\n' "${report_lines[@]}" | sed -E 's/([0-9]{1,3}\.){3}[0-9]{1,3}(\/[0-9]+)?/<address>/g' >"${work}/report.md"
  cat "${work}/report.md"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    cat "${work}/report.md" >>"${GITHUB_STEP_SUMMARY}"
  fi
}

# host_available prints the memory available on the host of the kind node, in MiB. The node is a container, so its
# /proc/meminfo is the one of the host: the hosted runner, or the virtual machine of e2e-vm.
host_available() {
  docker exec "${NODE}" awk '/^MemAvailable:/ {print int($2 / 1024)}' /proc/meminfo
}

# memory_rows prints a row of a Markdown table per namespace given: the sum of the working sets of its Pods, in MiB,
# from the summary API of the kubelet, which needs no metrics-server.
memory_rows() {
  local summary
  summary=$(kubectl get --raw "/api/v1/nodes/${NODE}/proxy/stats/summary")
  for ns in "$@"; do
    jq -r --arg ns "${ns}" '[.pods[] | select(.podRef.namespace == $ns)] as $p
      | "| \($ns) | \($p | length) | \([$p[].memory.workingSetBytes // 0] | add // 0 | . / 1048576 | round) MiB | \([$p[].cpu.usageNanoCores // 0] | add // 0 | . / 1e6 | round)m |"' \
      <<<"${summary}"
  done
}

wait_available() {
  local ns=$1 timeout=$2
  kubectl -n "${ns}" wait deployment --all --for=condition=Available --timeout="${timeout}"
}

# without_defaults replaces the variables of a release manifest of Cluster API, ${NAME:=default}, with their defaults,
# as clusterctl does when nothing else is set.
without_defaults() {
  sed -E 's/\$\{[A-Za-z0-9_]+:=([^}]*)\}/\1/g'
}

install_provider() {
  local name=$1 url=$2 ns=$3 began
  began=${SECONDS}
  log "Installing ${name} from ${url}"
  curl -fsSL --retry 5 "${url}" | without_defaults >"${work}/${name}.yaml"
  if grep -n '\${' "${work}/${name}.yaml"; then
    echo "The manifest of ${name} has variables without a default." >&2
    exit 1
  fi
  kubectl apply --server-side -f "${work}/${name}.yaml" >/dev/null
  wait_available "${ns}" 10m
  report "| ${name} | $((SECONDS - began)) s |"
}

##### 1. The control plane of kubernetesimal.

log "Creating the Etcd object ${ETCD} and the ControlPlane object ${WORKLOAD} in ${NAMESPACE}"
kubectl create namespace "${NAMESPACE}" --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f - <<EOF
apiVersion: v1
kind: Secret
metadata: {name: ${ETCD}-password, namespace: ${NAMESPACE}}
stringData: {password: fedora}
---
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
metadata: {name: ${ETCD}, namespace: ${NAMESPACE}}
spec:
  version: "${ETCD_VERSION}"
  replicas: ${ETCD_REPLICAS}
  imagePersistentVolumeClaimRef: {name: ${BOOT_IMAGE_CLAIM}}
  loginPasswordSecretKeySelector: {name: ${ETCD}-password, key: password}
---
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: ControlPlane
metadata: {name: ${WORKLOAD}, namespace: ${NAMESPACE}}
spec:
  version: ${CP_VERSION}
  replicas: ${CP_REPLICAS}
  etcdRef: {name: ${ETCD}}
  serviceCIDR: ${SERVICE_CIDR}
EOF
began=${SECONDS}
kubectl -n "${NAMESPACE}" wait controlplane "${WORKLOAD}" --for=condition=Available --timeout=30m
cp_time=$((SECONDS - began))
log "The control plane is available after ${cp_time} s"
kubectl -n "${NAMESPACE}" wait etcd "${ETCD}" --for=jsonpath='{.status.readyReplicas}'="${ETCD_REPLICAS}" --timeout=30m
etcd_time=$((SECONDS - began))
log "Every etcd member is ready after ${etcd_time} s"

available_before=$(host_available)

##### 2. Cluster API and its providers.

report "## Cluster API as a control plane provider: measurements"
report ""
report "Versions: cert-manager ${CERT_MANAGER_VERSION}, Cluster API ${CAPI_VERSION} (core and kubeadm bootstrap"
report "provider), cluster-api-provider-kubevirt ${CAPK_VERSION}, node image ${NODE_IMAGE}."
report ""
report "### Time to install, from apply to every Deployment available"
report ""
report "| Provider | Time |"
report "|---|---|"
capi="https://github.com/kubernetes-sigs/cluster-api/releases/download/${CAPI_VERSION}"
install_provider cert-manager \
  "https://github.com/cert-manager/cert-manager/releases/download/${CERT_MANAGER_VERSION}/cert-manager.yaml" cert-manager
install_provider cluster-api "${capi}/core-components.yaml" capi-system
install_provider kubeadm-bootstrap "${capi}/bootstrap-components.yaml" capi-kubeadm-bootstrap-system
install_provider kubevirt \
  "https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt/releases/download/${CAPK_VERSION}/infrastructure-components.yaml" \
  capk-system
report ""
report "The contract labels of the CRDs of cluster-api-provider-kubevirt:" \
  "$(kubectl get crd kubevirtclusters.infrastructure.cluster.x-k8s.io -o json \
    | jq -r '[.metadata.labels | to_entries[] | select(.key | startswith("cluster.x-k8s.io/v1")) | "\(.key)=\(.value)"] | join(", ")')."

log "Letting the providers settle for 60 s before measuring them"
sleep 60
report ""
report "### Memory, idle, before the cluster is created"
report ""
report "| Namespace | Pods | Memory (working set) | CPU |"
report "|---|---|---|---|"
while read -r row; do report "${row}"; done < <(memory_rows cert-manager capi-system capi-kubeadm-bootstrap-system capk-system)
available_providers=$(host_available)

##### 3. The thin adapter.

# The client Pod reaches the workload cluster with nothing but the administrator's kubeconfig, as in CP-053.
kubectl apply -f - <<EOF
apiVersion: v1
kind: Pod
metadata: {name: capi-probe-client, namespace: ${NAMESPACE}}
spec:
  containers:
    - name: client
      image: curlimages/curl:8.11.1
      command: [sh, -c, 'curl -fsSL --retry 5 -o /tmp/kubectl https://dl.k8s.io/release/${CP_VERSION}/bin/linux/amd64/kubectl && chmod +x /tmp/kubectl && touch /tmp/ready && sleep 86400']
      env: [{name: KUBECONFIG, value: /kubeconfig/value}]
      readinessProbe: {exec: {command: [test, -f, /tmp/ready]}, periodSeconds: 2}
      volumeMounts: [{name: kubeconfig, mountPath: /kubeconfig}]
  volumes: [{name: kubeconfig, secret: {secretName: ${WORKLOAD}-kubeconfig}}]
EOF
kubectl -n "${NAMESPACE}" wait pod capi-probe-client --for=condition=Ready --timeout=5m
wkubectl() { kubectl -n "${NAMESPACE}" exec capi-probe-client -- /tmp/kubectl "$@"; }

adapter_pid=
if [ "${SKIP_ADAPTER:-}" != 1 ]; then
  log "Starting the adapter"
  NAMESPACE=${NAMESPACE} WORKLOAD=${WORKLOAD} CP_VERSION=${CP_VERSION} SERVICE_CIDR=${SERVICE_CIDR} \
    POD_CIDR=${POD_CIDR} hack/e2e/capi-probe-adapter.sh &
  adapter_pid=$!
fi
trap '[ -n "${adapter_pid}" ] && kill "${adapter_pid}" 2>/dev/null; rm -rf "${work}"' EXIT

##### 4. The Cluster and one worker machine.

endpoint=${WORKLOAD}-apiserver.${NAMESPACE}.svc
service_ip=$(kubectl -n "${NAMESPACE}" get service "${WORKLOAD}-apiserver" -o jsonpath='{.spec.clusterIP}')
log "Creating the Cluster ${WORKLOAD} and a MachineDeployment of one machine"
kubectl apply -f - <<EOF
apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1
kind: KubevirtCluster
metadata:
  name: ${WORKLOAD}
  namespace: ${NAMESPACE}
  annotations:
    # The control plane is not made of machines, so cluster-api-provider-kubevirt makes no load balancer for it. As
    # with Kamaji, whoever manages the control plane marks the KubevirtCluster ready: the adapter does.
    cluster.x-k8s.io/managed-by: kubernetesimal
spec: {}
---
apiVersion: cluster.x-k8s.io/v1beta2
kind: Cluster
metadata:
  name: ${WORKLOAD}
  namespace: ${NAMESPACE}
spec:
  clusterNetwork:
    services: {cidrBlocks: ["${SERVICE_CIDR}"]}
    pods: {cidrBlocks: ["${POD_CIDR}"]}
  controlPlaneRef:
    apiGroup: kubernetesimal.kkohtaka.org
    kind: ControlPlane
    name: ${WORKLOAD}
  infrastructureRef:
    apiGroup: infrastructure.cluster.x-k8s.io
    kind: KubevirtCluster
    name: ${WORKLOAD}
---
apiVersion: bootstrap.cluster.x-k8s.io/v1beta2
kind: KubeadmConfigTemplate
metadata:
  name: ${WORKLOAD}-md-0
  namespace: ${NAMESPACE}
spec:
  template:
    spec:
      # What the guest sees of the network the operator uses, on the serial console, before kubeadm join runs.
      verbosity: 5
      preKubeadmCommands:
        - echo "capi-probe resolvectl \$(resolvectl status 2>&1 | grep -E 'DNS (Servers|Domain)' | tr '\\n' ' ')"
        - echo "capi-probe getent ${endpoint} \$(getent hosts ${endpoint} || echo not resolved)"
        - echo "capi-probe getent ${endpoint}.cluster.local \$(getent hosts ${endpoint}.cluster.local || echo not resolved)"
        - echo "capi-probe version by name \$(curl -sk --max-time 5 https://${endpoint}:6443/version | tr -d '\\n ' || echo unreachable)"
        - echo "capi-probe version by Service address \$(curl -sk --max-time 5 https://${service_ip}:6443/version | tr -d '\\n ' || echo unreachable)"
      joinConfiguration:
        nodeRegistration:
          criSocket: unix:///var/run/containerd/containerd.sock
---
apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1
kind: KubevirtMachineTemplate
metadata:
  name: ${WORKLOAD}-md-0
  namespace: ${NAMESPACE}
spec:
  template:
    spec:
      # The check logs in over SSH with a key of the KubevirtCluster, which an externally managed one does not have.
      virtualMachineBootstrapCheck: {checkStrategy: none}
      virtualMachineTemplate:
        metadata: {namespace: ${NAMESPACE}}
        spec:
          runStrategy: Always
          template:
            spec:
              domain:
                cpu: {cores: 2}
                memory: {guest: 2Gi}
                devices:
                  disks:
                    - {name: containervolume, disk: {bus: virtio}}
                  # The network the operator uses for etcd members: the Pod network, with the guest taking over the
                  # address of its Pod (k8s/vmi).
                  interfaces:
                    - {name: default, bridge: {}}
              networks:
                - {name: default, pod: {}}
              volumes:
                - name: containervolume
                  containerDisk: {image: "${NODE_IMAGE}"}
---
apiVersion: cluster.x-k8s.io/v1beta2
kind: MachineDeployment
metadata:
  name: ${WORKLOAD}-md-0
  namespace: ${NAMESPACE}
spec:
  clusterName: ${WORKLOAD}
  replicas: 1
  selector:
    matchLabels: {}
  template:
    spec:
      clusterName: ${WORKLOAD}
      version: ${CP_VERSION}
      bootstrap:
        configRef:
          apiGroup: bootstrap.cluster.x-k8s.io
          kind: KubeadmConfigTemplate
          name: ${WORKLOAD}-md-0
      infrastructureRef:
        apiGroup: infrastructure.cluster.x-k8s.io
        kind: KubevirtMachineTemplate
        name: ${WORKLOAD}-md-0
EOF
began=${SECONDS}


events=()
seen() {
  local name=$1
  for e in "${events[@]}"; do [ "${e%%=*}" = "${name}" ] && return 0; done
  return 1
}
mark() {
  if ! seen "$1"; then
    events+=("$1=$((SECONDS - began))")
    log "$1 after $((SECONDS - began)) s"
  fi
}

joined=false
while [ $((SECONDS - began)) -lt "${JOIN_TIMEOUT}" ]; do
  cluster=$(kubectl -n "${NAMESPACE}" get cluster "${WORKLOAD}" -o json)
  [ "$(jq -r '.status.initialization.controlPlaneInitialized // false' <<<"${cluster}")" = true ] &&
    mark "Cluster: control plane initialized"
  [ "$(jq -r '.status.initialization.infrastructureProvisioned // false' <<<"${cluster}")" = true ] &&
    mark "Cluster: infrastructure provisioned"
  [ -n "$(jq -r '.spec.controlPlaneEndpoint.host // empty' <<<"${cluster}")" ] &&
    mark "Cluster: endpoint $(jq -r '.spec.controlPlaneEndpoint | "\(.host):\(.port)"' <<<"${cluster}")"
  [ -n "$(kubectl -n "${NAMESPACE}" get kubeadmconfig -o jsonpath='{.items[*].status.dataSecretName}')" ] &&
    mark "KubeadmConfig: bootstrap data written"
  [ -n "$(kubectl -n "${NAMESPACE}" get vmi -l cluster.x-k8s.io/cluster-name="${WORKLOAD}" -o name 2>/dev/null)" ] &&
    mark "VirtualMachineInstance created"
  [ "$(kubectl -n "${NAMESPACE}" get kubevirtmachine -o jsonpath='{.items[*].status.ready}')" = true ] &&
    mark "KubevirtMachine ready"
  if [ -n "$(wkubectl get nodes -o name 2>/dev/null)" ]; then
    mark "Node registered in the workload cluster"
    joined=true
  fi
  [ -n "$(kubectl -n "${NAMESPACE}" get machine -o jsonpath='{.items[*].status.nodeRef.name}')" ] &&
    mark "Machine: nodeRef set"
  if seen "Machine: nodeRef set"; then
    break
  fi
  sleep 5
done

report ""
report "### Joining one worker machine"
report ""
report "The control plane became available ${cp_time} s after the ControlPlane was created, and all ${ETCD_REPLICAS} etcd"
report "members were ready after ${etcd_time} s. The times below count from the creation of the Cluster and the"
report "MachineDeployment."
report ""
report "| Event | Time |"
report "|---|---|"
for e in "${events[@]}"; do report "| ${e%%=*} | ${e#*=} s |"; done
if [ "${joined}" != true ]; then
  report "| No Node after | ${JOIN_TIMEOUT} s |"
fi

##### 5. Memory and logs.

report ""
report "### Memory, with the cluster and its machine"
report ""
report "| Namespace | Pods | Memory (working set) | CPU |"
report "|---|---|---|---|"
while read -r row; do report "${row}"; done < <(memory_rows cert-manager capi-system capi-kubeadm-bootstrap-system capk-system)
report ""
report "For comparison, the operator, and the namespace with ${ETCD_REPLICAS} etcd members, ${CP_REPLICAS} replicas of each"
report "control plane component, the client Pod, and the worker machine:"
report ""
report "| Namespace | Pods | Memory (working set) | CPU |"
report "|---|---|---|---|"
while read -r row; do report "${row}"; done < <(memory_rows kubernetesimal "${NAMESPACE}")
report ""
report "| Host memory available | MiB |"
report "|---|---|"
report "| With the operator, etcd, and the control plane | ${available_before} |"
report "| With the providers too, idle | ${available_providers} |"
report "| With one worker machine running | $(host_available) |"

report ""
report "### Objects"
report ""
report '```'
while read -r line; do report "${line}"; done < <(
  kubectl -n "${NAMESPACE}" get cluster,machine,kubevirtmachine,vmi -o wide 2>&1
  echo
  wkubectl get nodes -o wide 2>&1
  echo
  wkubectl get csr 2>&1
)
report '```'

report ""
report "<details><summary>Conditions of the Cluster and the Machine</summary>"
report ""
report '```'
while read -r line; do report "${line}"; done < <(
  kubectl -n "${NAMESPACE}" get cluster "${WORKLOAD}" -o json | jq -c '.status.conditions[]? | {type, status, reason, message}'
  kubectl -n "${NAMESPACE}" get machine -o json | jq -c '.items[].status.conditions[]? | {type, status, reason, message}'
  kubectl -n "${NAMESPACE}" get kubevirtmachine -o json | jq -c '.items[].status.conditions[]? | {type, status, reason, message}'
)
report '```'
report "</details>"

pod=$(kubectl -n "${NAMESPACE}" get pod -l kubevirt.io=virt-launcher,cluster.x-k8s.io/cluster-name="${WORKLOAD}" \
  -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)
if [ -z "${pod}" ]; then
  pod=$(kubectl -n "${NAMESPACE}" get pod -l kubevirt.io=virt-launcher -o json \
    | jq -r --arg w "${WORKLOAD}-md-0" '[.items[] | select(.metadata.name | contains($w))][0].metadata.name // empty')
fi
if [ -n "${pod}" ]; then
  kubectl -n "${NAMESPACE}" logs "${pod}" -c guest-console-log >"${work}/console.log" 2>&1 || true
  report ""
  report "<details><summary>What the guest logged about kubeadm and the API server (serial console)</summary>"
  report ""
  report '```'
  while read -r line; do report "${line}"; done < <(
    grep -a -E 'capi-probe|\[(preflight|discovery|kubelet-start|kubelet-check)\]|This node has joined|rror|ail' \
      "${work}/console.log" | grep -a -v 'Feature gate' | sed 's/\r$//' | tail -n 80
  )
  report '```'
  report "</details>"
  cp "${work}/console.log" "${CAPI_PROBE_CONSOLE_LOG:-/dev/null}" 2>/dev/null || true
fi

print_report
if [ "${joined}" != true ]; then
  log "The worker machine did not join within ${JOIN_TIMEOUT} s."
  exit 1
fi
