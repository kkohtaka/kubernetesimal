#!/usr/bin/env bash
# Measures what a control plane costs, for issue #438: creates an Etcd object "probe", starts kube-apiserver,
# kube-controller-manager, and kube-scheduler on it by hand as Deployments of two replicas each (see
# hack/e2e/controlplane-probe.yaml), and reports the times, the memory, and the CPU that it measured. It is an
# experiment, not a test: it fails only when the control plane does not come up at all.
#
# It runs in the cluster of the current kubeconfig after hack/e2e/cluster.sh, the test TestInstall, and
# hack/e2e/image.sh, as the workflow control-plane-probe does. The report is printed, and appended to the file
# GITHUB_STEP_SUMMARY when it is set.
#
# Usage: controlplane-probe.sh
#
# Environment:
#   KUBERNETES_VERSION  the version of the components (default: v1.37.0)
#   ETCD_VERSION        spec.version of the Etcd object (default: 3.7.5)
#   ETCD_REPLICAS       spec.replicas of the Etcd object (default: 1)
#   SETTLE_SECONDS      how long usage is sampled once everything is ready (default: 180)
#
# Needs kubectl, openssl, jq, and curl.
set -euo pipefail

KUBERNETES_VERSION=${KUBERNETES_VERSION:-v1.37.0}
ETCD_VERSION=${ETCD_VERSION:-3.7.5}
ETCD_REPLICAS=${ETCD_REPLICAS:-1}
SETTLE_SECONDS=${SETTLE_SECONDS:-180}

NAMESPACE=e2e-etcd
NAME=probe
SERVICE_CIDR=10.96.0.0/16
SERVICE_ADDRESS=10.96.0.1
CLIENT_IMAGE=curlimages/curl:8.11.1

cd "$(dirname "$0")/../.."

work=$(mktemp -d)
sampler=
cleanup() {
  if [ -n "${sampler}" ]; then
    kill "${sampler}" 2>/dev/null || true
  fi
  rm -rf "${work}"
}
trap cleanup EXIT

log() { echo "[$(date -u +%T)] $*"; }

report_lines=()
report() { report_lines+=("$*"); }
emit_report() {
  printf '%s\n' "${report_lines[@]}"
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    printf '%s\n' "${report_lines[@]}" >>"${GITHUB_STEP_SUMMARY}"
  fi
}

diagnose() {
  set +e
  log "The control plane did not come up. Diagnostics follow."
  kubectl -n "${NAMESPACE}" get etcd,deployments,pods,services -o wide
  kubectl -n "${NAMESPACE}" describe pods -l app.kubernetes.io/instance="${NAME}"
  for component in apiserver controller-manager scheduler; do
    echo "--- logs of ${component}"
    kubectl -n "${NAMESPACE}" logs -l app.kubernetes.io/component="${component}" --all-containers --prefix \
      --tail=100
  done
  echo "--- logs of the client"
  kubectl -n "${NAMESPACE}" logs "${NAME}-client" --tail=50
  emit_report
}

# ---------------------------------------------------------------------------------------------------------------------
# Resource usage, as the kubelets report it in their summary. A sample is one line of JSON per node and time.

sample() {
  local now node
  now=$(date +%s)
  for node in $(kubectl get nodes -o jsonpath='{.items[*].metadata.name}'); do
    kubectl get --raw "/api/v1/nodes/${node}/proxy/stats/summary" 2>/dev/null | jq -c --argjson t "${now}" '{
      t: $t,
      node: {
        cpu: ((.node.cpu.usageNanoCores // 0) / 1e9),
        memory: ((.node.memory.workingSetBytes // 0) / 1048576),
        available: ((.node.memory.availableBytes // 0) / 1048576)
      },
      pods: [.pods[] | {
        namespace: .podRef.namespace,
        name: .podRef.name,
        cpu: ((.cpu.usageNanoCores // 0) / 1e9),
        memory: ((.memory.workingSetBytes // 0) / 1048576)
      }]
    }' || true
  done
}

start_sampler() {
  (
    while true; do
      sample >>"${work}/samples.jsonl"
      sleep 5
    done
  ) &
  sampler=$!
}

# usage prints a table of the usage of the groups of Pods between the times from and to: for each group the largest
# and the mean sum over its Pods of CPU and memory, and the largest of one Pod.
usage() {
  local from=$1 to=$2
  jq -s -r --argjson from "${from}" --argjson to "${to}" --arg ns "${NAMESPACE}" --arg name "${NAME}" '
    def group:
      if .namespace == $ns and (.name | startswith($name + "-apiserver-")) then "kube-apiserver"
      elif .namespace == $ns and (.name | startswith($name + "-controller-manager-")) then "kube-controller-manager"
      elif .namespace == $ns and (.name | startswith($name + "-scheduler-")) then "kube-scheduler"
      elif .namespace == $ns and (.name | startswith("virt-launcher-")) then "etcd virtual machines (virt-launcher)"
      elif .namespace == "kubernetesimal" then "operator"
      elif .namespace == "kubevirt" then "KubeVirt"
      else null end;
    def r(x): (x * 100 | round) / 100;
    [.[] | select(.t >= $from and .t <= $to)] as $samples
    | ($samples | length) as $n
    | if $n == 0 then "No samples between \($from) and \($to)." else
      ([$samples[] | .t as $t | .pods[] | . + {t: $t, group: group} | select(.group != null)]
        | group_by(.group)
        | map(. as $pods | {
            group: $pods[0].group,
            pods: ([$pods[] | .name] | unique | length),
            sums: ($pods | group_by(.t) | map({cpu: (map(.cpu) | add), memory: (map(.memory) | add)})),
            podMaxMemory: ([$pods[] | .memory] | max),
            podMaxCPU: ([$pods[] | .cpu] | max)
          })
        | map("| \(.group) | \(.pods) | \(r([.sums[].memory] | add / length)) | \(r([.sums[].memory] | max)) | " +
              "\(r(.podMaxMemory)) | \(r([.sums[].cpu] | add / length)) | \(r([.sums[].cpu] | max)) | \(r(.podMaxCPU)) |")
        | (["| Pods | Count | Memory, mean of the sum (MiB) | Memory, largest sum (MiB) | Memory, largest Pod (MiB) | CPU, mean of the sum | CPU, largest sum | CPU, largest Pod |",
            "|---|---|---|---|---|---|---|---|"] + .) | join("\n"))
      + "\n" +
      ([$samples[] | .node] as $nodes
        | "| Whole node | | \(r([$nodes[].memory] | add / length)) | \(r([$nodes[].memory] | max)) | | " +
          "\(r([$nodes[].cpu] | add / length)) | \(r([$nodes[].cpu] | max)) | |\n\n" +
          "\($n) samples. Memory available on the node: at least \(r([$nodes[].available] | min)) MiB.")
      end
  ' "${work}/samples.jsonl"
}

# ---------------------------------------------------------------------------------------------------------------------
# Certificates, made with openssl the way the plan says the operator makes them.

# ca makes a self-signed authority <file>.crt and <file>.key with a common name.
ca() {
  openssl req -x509 -newkey rsa:4096 -nodes -sha256 -days 3650 -subj "/CN=$2" \
    -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign,digitalSignature" \
    -keyout "${work}/$1.key" -out "${work}/$1.crt" 2>/dev/null
}

# issue makes <file>.crt and <file>.key, signed by the authority <ca>.crt and <ca>.key, with a subject and the
# extensions in the remaining arguments, one per line of an extension file.
issue() {
  local file=$1 authority=$2 subject=$3
  shift 3
  openssl req -newkey rsa:4096 -nodes -sha256 -subj "${subject}" \
    -keyout "${work}/${file}.key" -out "${work}/${file}.csr" 2>/dev/null
  printf '%s\n' "$@" >"${work}/${file}.ext"
  openssl x509 -req -sha256 -days 3650 -in "${work}/${file}.csr" -CA "${work}/${authority}.crt" \
    -CAkey "${work}/${authority}.key" -set_serial "0x$(openssl rand -hex 16)" -extfile "${work}/${file}.ext" \
    -out "${work}/${file}.crt" 2>/dev/null
}

client() {
  issue "$1" "$2" "$3" "basicConstraints=CA:FALSE" "keyUsage=critical,digitalSignature,keyEncipherment" \
    "extendedKeyUsage=clientAuth"
}

# kubeconfig prints a kubeconfig with the server, the cluster authority, and the client certificate <file>.
kubeconfig() {
  local file=$1
  cat <<EOF
apiVersion: v1
kind: Config
clusters:
  - name: ${NAME}
    cluster:
      server: https://${NAME}-apiserver.${NAMESPACE}.svc:6443
      certificate-authority-data: $(base64 -w0 <"${work}/ca.crt")
users:
  - name: ${file}
    user:
      client-certificate-data: $(base64 -w0 <"${work}/${file}.crt")
      client-key-data: $(base64 -w0 <"${work}/${file}.key")
contexts:
  - name: ${NAME}
    context:
      cluster: ${NAME}
      user: ${file}
current-context: ${NAME}
EOF
}

tls_secret() {
  kubectl -n "${NAMESPACE}" create secret tls "$1" --cert "${work}/$2.crt" --key "${work}/$2.key" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
}

# ---------------------------------------------------------------------------------------------------------------------

report ""
report "## Control plane ${KUBERNETES_VERSION} on etcd ${ETCD_VERSION} with ${ETCD_REPLICAS} member(s)"
report ""
report "Runner: $(nproc) CPUs, $(free -m | awk '/^Mem:/ {print $2}') MiB of memory."
report ""

log "Creating the Etcd object ${NAME} with version ${ETCD_VERSION} and ${ETCD_REPLICAS} member(s)."
start_sampler
etcd_start=$(date +%s)
cat <<EOF | kubectl apply -f -
apiVersion: v1
kind: Secret
metadata:
  name: ${NAME}-password
  namespace: ${NAMESPACE}
stringData:
  password: e2e-console-password
---
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
metadata:
  name: ${NAME}
  namespace: ${NAMESPACE}
spec:
  version: "${ETCD_VERSION}"
  replicas: ${ETCD_REPLICAS}
  imagePersistentVolumeClaimRef:
    name: boot-image
  loginPasswordSecretKeySelector:
    name: ${NAME}-password
    key: password
EOF

if ! kubectl -n "${NAMESPACE}" wait etcd "${NAME}" --for=condition=Ready --timeout=20m; then
  report "The Etcd object did not become ready within 20 minutes, so the etcd layer cannot install etcd" \
    "${ETCD_VERSION} with ${ETCD_REPLICAS} member(s) here."
  set +e
  kubectl -n "${NAMESPACE}" get etcd "${NAME}" -o yaml
  for pod in $(kubectl -n "${NAMESPACE}" get pods -l kubevirt.io=virt-launcher -o name); do
    kubectl -n "${NAMESPACE}" logs "${pod}" -c guest-console-log --tail=100
  done
  kubectl -n kubernetesimal logs deployment/kubernetesimal-controller-manager --tail=200 | cut -c1-400
  emit_report
  exit 1
fi
etcd_ready=$(date +%s)
log "The Etcd object is ready after $((etcd_ready - etcd_start)) s."
report "- The Etcd object became ready (condition \`Ready\`) after **$((etcd_ready - etcd_start)) s**."

log "Waiting one minute for the usage of etcd alone."
sleep 60
baseline_from=$(date +%s)
sleep 60
baseline_to=$(date +%s)

log "Making the certificates."
ca_secret=$(kubectl -n "${NAMESPACE}" get etcd "${NAME}" -o jsonpath='{.status.caCertificateRef.name}')
ca_cert_key=$(kubectl -n "${NAMESPACE}" get etcd "${NAME}" -o jsonpath='{.status.caCertificateRef.key}')
ca_key_secret=$(kubectl -n "${NAMESPACE}" get etcd "${NAME}" -o jsonpath='{.status.caPrivateKeyRef.name}')
ca_key_key=$(kubectl -n "${NAMESPACE}" get etcd "${NAME}" -o jsonpath='{.status.caPrivateKeyRef.key}')
if [ "${ca_secret}" != "ca-${NAME}" ] || [ "${ca_cert_key}" != tls.crt ]; then
  echo "The authority of the Etcd object is ${ca_secret}/${ca_cert_key}, not ca-${NAME}/tls.crt as" \
    "hack/e2e/controlplane-probe.yaml mounts it." >&2
  exit 1
fi
kubectl -n "${NAMESPACE}" get secret "${ca_secret}" -o jsonpath="{.data.${ca_cert_key//./\\.}}" | base64 -d \
  >"${work}/etcd-ca.crt"
kubectl -n "${NAMESPACE}" get secret "${ca_key_secret}" -o jsonpath="{.data.${ca_key_key//./\\.}}" | base64 -d \
  >"${work}/etcd-ca.key"

ca ca kubernetes
ca proxy front-proxy-ca
openssl genrsa -out "${work}/sa.key" 4096 2>/dev/null
openssl rsa -in "${work}/sa.key" -pubout -out "${work}/sa.pub" 2>/dev/null
issue apiserver ca "/CN=kube-apiserver" "basicConstraints=CA:FALSE" \
  "keyUsage=critical,digitalSignature,keyEncipherment" "extendedKeyUsage=serverAuth" \
  "subjectAltName=DNS:${NAME}-apiserver,DNS:${NAME}-apiserver.${NAMESPACE},DNS:${NAME}-apiserver.${NAMESPACE}.svc,DNS:kubernetes,DNS:kubernetes.default,DNS:kubernetes.default.svc,DNS:kubernetes.default.svc.cluster.local,IP:${SERVICE_ADDRESS}"
client front-proxy-client proxy "/CN=front-proxy-client"
client etcd-client etcd-ca "/CN=kube-apiserver-etcd-client"
client controller-manager ca "/CN=system:kube-controller-manager"
client scheduler ca "/CN=system:kube-scheduler"
client admin ca "/O=system:masters/CN=kubernetes-admin"

tls_secret "${NAME}-ca" ca
tls_secret "${NAME}-proxy" proxy
tls_secret "${NAME}-apiserver-tls" apiserver
tls_secret "${NAME}-front-proxy-client" front-proxy-client
tls_secret "${NAME}-apiserver-etcd-client" etcd-client
kubectl -n "${NAMESPACE}" create secret generic "${NAME}-sa" --from-file=tls.crt="${work}/sa.pub" \
  --from-file=tls.key="${work}/sa.key" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
for file in controller-manager scheduler admin; do
  secret="${NAME}-${file}"
  if [ "${file}" = admin ]; then
    secret="${NAME}-kubeconfig"
  fi
  kubeconfig "${file}" >"${work}/${file}.kubeconfig"
  kubectl -n "${NAMESPACE}" create secret generic "${secret}" --from-file=value="${work}/${file}.kubeconfig" \
    --dry-run=client -o yaml | kubectl apply -f - >/dev/null
done

# The client has nothing but the administrator's kubeconfig, as in CP-053. It downloads kubectl first, and then
# runs 'kubectl get namespaces' once a second until it succeeds, and prints when.
log "Starting the client."
cat <<EOF | kubectl apply -f -
apiVersion: v1
kind: Pod
metadata:
  name: ${NAME}-client
  namespace: ${NAMESPACE}
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  containers:
    - name: client
      image: ${CLIENT_IMAGE}
      command:
        - sh
        - -c
        - |
          set -e
          cd /tmp
          echo "ETCD \$(curl -sS --max-time 10 --cacert /etcd-ca/tls.crt --cert /etcd-client/tls.crt \\
            --key /etcd-client/tls.key https://${NAME}.${NAMESPACE}.svc:2379/version 2>&1)"
          curl -fsSL -o kubectl https://dl.k8s.io/release/${KUBERNETES_VERSION}/bin/linux/amd64/kubectl
          chmod +x kubectl
          echo "DOWNLOADED"
          until [ -e /tmp/go ]; do sleep 0.2; done
          until out=\$(./kubectl --kubeconfig /kubeconfig/value get namespaces 2>&1); do sleep 1; done
          echo "SUCCEEDED \$(date +%s)"
          echo "\${out}"
          ./kubectl --kubeconfig /kubeconfig/value version -o json | grep gitVersion || true
          sleep 3600
      volumeMounts:
        - { name: kubeconfig, mountPath: /kubeconfig, readOnly: true }
        - { name: etcd-ca, mountPath: /etcd-ca, readOnly: true }
        - { name: etcd-client, mountPath: /etcd-client, readOnly: true }
  volumes:
    - name: kubeconfig
      secret: { secretName: ${NAME}-kubeconfig }
    - name: etcd-ca
      secret: { secretName: ca-${NAME}, items: [{ key: tls.crt, path: tls.crt }] }
    - name: etcd-client
      secret: { secretName: ${NAME}-apiserver-etcd-client }
EOF
kubectl -n "${NAMESPACE}" wait pod "${NAME}-client" --for=condition=Ready --timeout=5m
until kubectl -n "${NAMESPACE}" logs "${NAME}-client" | grep -q DOWNLOADED; do sleep 1; done
etcd_answer=$(kubectl -n "${NAMESPACE}" logs "${NAME}-client" | sed -n 's/^ETCD //p')
log "etcd answers /version with ${etcd_answer}"
report "- etcd answers \`/version\` through its cluster Service, with the client certificate of the API server," \
  "with \`${etcd_answer}\`."

log "Starting the control plane."
sed "s/KUBERNETES_VERSION/${KUBERNETES_VERSION}/g" hack/e2e/controlplane-probe.yaml >"${work}/controlplane.yaml"
cp_start=$(date +%s)
kubectl apply -f "${work}/controlplane.yaml"
kubectl -n "${NAMESPACE}" exec "${NAME}-client" -- touch /tmp/go

deadline=$((cp_start + 600))
until kubectl -n "${NAMESPACE}" logs "${NAME}-client" | grep -q '^SUCCEEDED'; do
  if [ "$(date +%s)" -gt "${deadline}" ]; then
    report "\`kubectl get namespaces\` did not succeed within 10 minutes."
    diagnose
    exit 1
  fi
  sleep 1
done
client_log=$(kubectl -n "${NAMESPACE}" logs "${NAME}-client")
succeeded=$(echo "${client_log}" | awk '/^SUCCEEDED/ {print $2}')
log "kubectl get namespaces succeeded after $((succeeded - cp_start)) s."
echo "${client_log}"

for component in apiserver controller-manager scheduler; do
  if ! kubectl -n "${NAMESPACE}" wait deployment "${NAME}-${component}" --for=condition=Available \
    --timeout=10m; then
    report "The Deployment ${NAME}-${component} did not become available within 10 minutes."
    diagnose
    exit 1
  fi
done
ready_all() {
  local d
  for d in apiserver controller-manager scheduler; do
    [ "$(kubectl -n "${NAMESPACE}" get deployment "${NAME}-${d}" -o jsonpath='{.status.readyReplicas}')" = 2 ] \
      || return 1
  done
}
until ready_all; do
  if [ "$(date +%s)" -gt "${deadline}" ]; then
    report "Not every replica became ready within 10 minutes."
    diagnose
    exit 1
  fi
  sleep 1
done
cp_ready=$(date +%s)
log "All six replicas are ready after $((cp_ready - cp_start)) s."

report "- \`kubectl get namespaces\` with the administrator's kubeconfig, from a Pod, succeeded" \
  "**$((succeeded - cp_start)) s** after the Deployments were applied."
report "- All six replicas were ready **$((cp_ready - cp_start)) s** after the Deployments were applied."

# What the controller manager and the scheduler did, for the record: CP-040 and CP-042.
admin=(kubectl --kubeconfig "${work}/admin.kubeconfig" --server "https://127.0.0.1:16443"
  --tls-server-name "${NAME}-apiserver.${NAMESPACE}.svc")
kubectl -n "${NAMESPACE}" port-forward "service/${NAME}-apiserver" 16443:6443 >/dev/null 2>&1 &
forward=$!
sleep 3
sleep 30
{
  echo
  echo "### What the workload cluster shows 30 s after all replicas were ready"
  echo
  echo '```'
  "${admin[@]}" version 2>&1 || true
  "${admin[@]}" get namespaces 2>&1 || true
  "${admin[@]}" -n default get serviceaccounts,configmaps,services 2>&1 || true
  "${admin[@]}" -n kube-system get leases 2>&1 || true
  echo '```'
} | tee "${work}/workload.txt"
kill "${forward}" 2>/dev/null || true

log "Sampling the usage for ${SETTLE_SECONDS} s."
sleep "${SETTLE_SECONDS}"
settled_to=$(date +%s)

report ""
report "### Usage of etcd alone, for a minute before the control plane started"
report ""
report "$(usage "${baseline_from}" "${baseline_to}")"
report ""
report "### Usage while the control plane started, until all replicas were ready"
report ""
report "$(usage "${cp_start}" "${cp_ready}")"
report ""
report "### Usage of the running control plane, for ${SETTLE_SECONDS} s from 30 s after all replicas were ready"
report ""
report "$(usage "$((cp_ready + 30))" "${settled_to}")"
report "$(cat "${work}/workload.txt")"
report ""
report "Restarts of the components:"
report ""
report '```'
report "$(kubectl -n "${NAMESPACE}" get pods -l app.kubernetes.io/instance="${NAME}" \
  -o custom-columns=NAME:.metadata.name,RESTARTS:.status.containerStatuses[0].restartCount,NODE:.spec.nodeName)"
report '```'
emit_report

# The logs of the components, after the report, in case something in them explains a number.
for component in apiserver controller-manager scheduler; do
  echo "::group::Logs of ${component}"
  kubectl -n "${NAMESPACE}" logs -l app.kubernetes.io/component="${component}" --all-containers --prefix \
    --tail=200 | cut -c1-400 || true
  echo "::endgroup::"
done
