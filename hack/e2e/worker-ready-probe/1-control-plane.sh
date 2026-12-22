#!/usr/bin/env bash
# Step 1 of #508: an Etcd of one member and a ControlPlane of two replicas, as in decision D13 of #495, and a client
# Pod with kubectl, ssh, curl, and jq, that holds the administrator's kubeconfig and an SSH key for the workers.
set -euo pipefail
cd "$(dirname "$0")"; . ./env.sh
work=${WORK:?}
kubectl -n kubernetesimal scale deployment kubernetesimal-controller-manager --replicas=1
kubectl -n kubernetesimal rollout status deployment kubernetesimal-controller-manager --timeout=5m
log "host memory available before: $(host_available) MiB"
kubectl apply -f - <<YAML
apiVersion: v1
kind: Secret
metadata: {name: ${ETCD}-password, namespace: ${NAMESPACE}}
stringData: {password: probe}
---
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: Etcd
metadata: {name: ${ETCD}, namespace: ${NAMESPACE}}
spec:
  version: "3.7.5"
  replicas: 1
  imagePersistentVolumeClaimRef: {name: fedora}
  loginPasswordSecretKeySelector: {name: ${ETCD}-password, key: password}
---
apiVersion: kubernetesimal.kkohtaka.org/v1alpha1
kind: ControlPlane
metadata: {name: ${WORKLOAD}, namespace: ${NAMESPACE}}
spec:
  version: ${CP_VERSION}
  replicas: 2
  etcdRef: {name: ${ETCD}}
  serviceCIDR: ${SERVICE_CIDR}
YAML
[ -f "${work}/id_ed25519" ] || ssh-keygen -q -t ed25519 -N '' -C wr-probe -f "${work}/id_ed25519"
kubectl -n "${NAMESPACE}" create secret generic wr-ssh --from-file=id_ed25519="${work}/id_ed25519" \
  --from-file=id_ed25519.pub="${work}/id_ed25519.pub" --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f - <<YAML
apiVersion: v1
kind: Pod
metadata: {name: ${WORKLOAD}-client, namespace: ${NAMESPACE}}
spec:
  containers:
    - name: client
      image: alpine:3.21
      command: [sh, -c, 'apk add --no-cache openssh-client curl jq openssl bind-tools >/dev/null && wget -qO /usr/local/bin/kubectl https://dl.k8s.io/release/${CP_VERSION}/bin/linux/amd64/kubectl && chmod +x /usr/local/bin/kubectl && touch /tmp/ready && exec sleep infinity']
      env: [{name: KUBECONFIG, value: /kubeconfig/value}]
      readinessProbe: {exec: {command: [test, -e, /tmp/ready]}, periodSeconds: 2}
      volumeMounts:
        - {name: kubeconfig, mountPath: /kubeconfig}
        - {name: ssh, mountPath: /ssh}
  volumes:
    - {name: kubeconfig, secret: {secretName: ${WORKLOAD}-kubeconfig}}
    - {name: ssh, secret: {secretName: wr-ssh, defaultMode: 0400}}
YAML
began=${SECONDS}
kubectl -n "${NAMESPACE}" wait controlplane "${WORKLOAD}" --for=condition=Available --timeout=30m
log "control plane available after $((SECONDS - began)) s"
kubectl -n "${NAMESPACE}" wait pod "${WORKLOAD}-client" --for=condition=Ready --timeout=10m
kubectl -n "${NAMESPACE}" exec "${WORKLOAD}-client" -- sh -c 'cp /kubeconfig/value /tmp/kc && kubectl --kubeconfig=/tmp/kc config set-context --current --namespace=default >/dev/null'
log "host memory available with etcd and the control plane: $(host_available) MiB"
