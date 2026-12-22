#!/usr/bin/env bash
# The thin adapter of issue #451: what Cluster API, its kubeadm bootstrap provider, and kubeadm join need from a
# ControlPlane of kubernetesimal that the operator does not give them, done from outside the operator with kubectl.
# Each part says which rule or which reader needs it. It is a loop, as a controller would be, because some objects
# appear only later; hack/e2e/capi-probe.sh runs it in the background and stops it.
#
# What needs changes to the operator itself is on the same throwaway branch, in controllers/controlplane: the flags
# of kube-apiserver and kube-controller-manager that kubeadm join needs.
#
# Usage: capi-probe-adapter.sh
#
# Environment: NAMESPACE, WORKLOAD (the name of the ControlPlane, which is also the name of the Cluster), CP_VERSION,
# SERVICE_CIDR, POD_CIDR; the client Pod capi-probe-client in NAMESPACE, with kubectl at /tmp/kubectl and the
# administrator's kubeconfig.
set -euo pipefail

: "${NAMESPACE:?}" "${WORKLOAD:?}" "${CP_VERSION:?}" "${SERVICE_CIDR:?}" "${POD_CIDR:?}"

log() { echo "[$(date -u +%T)] adapter: $*"; }
wkubectl() { kubectl -n "${NAMESPACE}" exec -i capi-probe-client -- /tmp/kubectl "$@"; }

# The contract, "All resources: version": Cluster API finds the version of a referenced kind by a label on its CRD
# that maps the contract version to versions of the CRD.
kubectl label crd controlplanes.kubernetesimal.kkohtaka.org cluster.x-k8s.io/v1beta2=v1alpha1 --overwrite

# The contract, "All resources: API group": the core controllers need to read the ControlPlane, and to write its
# owner references and labels, through a ClusterRole that is aggregated to theirs.
kubectl apply -f - <<EOF
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: capi-kubernetesimal-controlplane
  labels: {cluster.x-k8s.io/aggregate-to-manager: "true"}
rules:
  - apiGroups: [kubernetesimal.kkohtaka.org]
    resources: [controlplanes, controlplanes/status]
    verbs: [get, list, watch, create, update, patch, delete]
EOF

# What kubeadm init uploads to a cluster and kubeadm join reads from it, for a worker only.
workload_objects() {
  local ca server dns
  ca=$(kubectl -n "${NAMESPACE}" get secret "${WORKLOAD}-ca" -o jsonpath='{.data.tls\.crt}')
  server=$(kubectl -n "${NAMESPACE}" get controlplane "${WORKLOAD}" \
    -o jsonpath='https://{.spec.controlPlaneEndpoint.host}:{.spec.controlPlaneEndpoint.port}')
  # The tenth address of the Service network, as kubeadm picks for cluster DNS. No DNS runs; the kubelet needs a
  # value.
  dns=$(awk -F'[./]' '{print $1"."$2"."$3"."$4+10}' <<<"${SERVICE_CIDR}")
  cat <<EOF
# Token discovery: kubeadm join reads the ConfigMap cluster-info of kube-public anonymously, and checks the JWS
# signature that the bootstrap signer of the controller manager adds for each bootstrap token.
apiVersion: v1
kind: ConfigMap
metadata: {name: cluster-info, namespace: kube-public}
data:
  kubeconfig: |
    apiVersion: v1
    kind: Config
    clusters:
      - name: ""
        cluster:
          certificate-authority-data: ${ca}
          server: ${server}
    contexts: []
    users: []
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: "kubeadm:bootstrap-signer-clusterinfo", namespace: kube-public}
rules:
  - {apiGroups: [""], resources: [configmaps], resourceNames: [cluster-info], verbs: [get]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: "kubeadm:bootstrap-signer-clusterinfo", namespace: kube-public}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: "kubeadm:bootstrap-signer-clusterinfo"}
subjects: [{apiGroup: rbac.authorization.k8s.io, kind: User, name: "system:anonymous"}]
---
# kubeadm join reads the ClusterConfiguration and the configuration of the kubelet with the bootstrap token, and the
# kubelet reads them again as a node.
apiVersion: v1
kind: ConfigMap
metadata: {name: kubeadm-config, namespace: kube-system}
data:
  ClusterConfiguration: |
    apiVersion: kubeadm.k8s.io/v1beta4
    kind: ClusterConfiguration
    kubernetesVersion: ${CP_VERSION}
    controlPlaneEndpoint: ${server#https://}
    certificatesDir: /etc/kubernetes/pki
    imageRepository: registry.k8s.io
    networking:
      dnsDomain: cluster.local
      serviceSubnet: ${SERVICE_CIDR}
      podSubnet: ${POD_CIDR}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: kubelet-config, namespace: kube-system}
data:
  kubelet: |
    apiVersion: kubelet.config.k8s.io/v1beta1
    kind: KubeletConfiguration
    cgroupDriver: systemd
    clusterDNS: [${dns}]
    clusterDomain: cluster.local
    rotateCertificates: true
    staticPodPath: /etc/kubernetes/manifests
    authentication:
      anonymous: {enabled: false}
      webhook: {enabled: true}
      x509: {clientCAFile: /etc/kubernetes/pki/ca.crt}
    authorization: {mode: Webhook}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: "kubeadm:nodes-kubeadm-config", namespace: kube-system}
rules:
  - {apiGroups: [""], resources: [configmaps], resourceNames: [kubeadm-config], verbs: [get]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: "kubeadm:nodes-kubeadm-config", namespace: kube-system}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: "kubeadm:nodes-kubeadm-config"}
subjects:
  - {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "system:bootstrappers:kubeadm:default-node-token"}
  - {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "system:nodes"}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: "kubeadm:kubelet-config", namespace: kube-system}
rules:
  - {apiGroups: [""], resources: [configmaps], resourceNames: [kubelet-config], verbs: [get]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: "kubeadm:kubelet-config", namespace: kube-system}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: "kubeadm:kubelet-config"}
subjects:
  - {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "system:bootstrappers:kubeadm:default-node-token"}
  - {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "system:nodes"}
---
# kubeadm join looks up whether a Node of its name exists already.
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: "kubeadm:get-nodes"}
rules:
  - {apiGroups: [""], resources: [nodes], verbs: [get]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: "kubeadm:get-nodes"}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: "kubeadm:get-nodes"}
subjects:
  - {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "system:bootstrappers:kubeadm:default-node-token"}
---
# TLS bootstrap of the kubelet: the bootstrap token may create a CertificateSigningRequest, which is approved
# automatically, and so is the renewal of a node's own client certificate.
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: "kubeadm:kubelet-bootstrap"}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: "system:node-bootstrapper"}
subjects:
  - {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "system:bootstrappers:kubeadm:default-node-token"}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: "kubeadm:node-autoapprove-bootstrap"}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: "system:certificates.k8s.io:certificatesigningrequests:nodeclient"
subjects:
  - {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "system:bootstrappers:kubeadm:default-node-token"}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: "kubeadm:node-autoapprove-certificate-rotation"}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: "system:certificates.k8s.io:certificatesigningrequests:selfnodeclient"
subjects:
  - {apiGroup: rbac.authorization.k8s.io, kind: Group, name: "system:nodes"}
EOF
}

workload_done=false
while true; do
  # The contract, "Cluster kubeconfig management" and "Cluster certificate management": Secrets named after the
  # Cluster, of the type cluster.x-k8s.io/secret, with the label that names the cluster, "required for the secret to
  # be retrievable in the cache used by CAPI managers". The names match because the Cluster has the name of the
  # ControlPlane. The type of a Secret cannot be changed, so the Secrets of the operator keep the types Opaque and
  # kubernetes.io/tls.
  for s in kubeconfig ca; do
    kubectl -n "${NAMESPACE}" label secret "${WORKLOAD}-${s}" "cluster.x-k8s.io/cluster-name=${WORKLOAD}" \
      --overwrite >/dev/null 2>&1 || true
  done

  # The KubevirtCluster is externally managed, so its provider leaves it alone, and its manager reports it ready
  # (the v1beta1 contract of infrastructure clusters, which cluster-api-provider-kubevirt follows).
  if kubectl -n "${NAMESPACE}" get kubevirtcluster "${WORKLOAD}" >/dev/null 2>&1 &&
    [ "$(kubectl -n "${NAMESPACE}" get kubevirtcluster "${WORKLOAD}" -o jsonpath='{.status.ready}')" != true ]; then
    kubectl -n "${NAMESPACE}" patch kubevirtcluster "${WORKLOAD}" --subresource=status --type=merge \
      -p '{"status": {"ready": true}}' >/dev/null && log "marked the KubevirtCluster ready"
  fi

  if [ "${workload_done}" = false ] &&
    kubectl -n "${NAMESPACE}" get pod capi-probe-client -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' \
      2>/dev/null | grep -qx True; then
    if workload_objects | wkubectl apply -f - >/dev/null; then
      log "applied what kubeadm join reads to the workload cluster"
      workload_done=true
    fi
  fi
  sleep 5
done
