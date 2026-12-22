#!/usr/bin/env bash
# Step 7 of #508: what the API server reaches in the workload cluster: a kubelet (logs, exec), a Pod and a Service
# through the API server's proxy, and a validating webhook behind a Service. Run once without a tunnel and once with
# konnectivity.
set -euo pipefail
cd "$(dirname "$0")"; . ./env.sh
if ! wk get deployment webhook >/dev/null 2>&1; then
  d=$(mktemp -d); trap 'rm -rf "$d"' EXIT
  openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj /CN=webhook-ca -keyout "$d/ca.key" -out "$d/ca.crt" 2>/dev/null
  openssl req -new -newkey rsa:2048 -nodes -subj /CN=webhook.default.svc -keyout "$d/tls.key" -out "$d/c.csr" 2>/dev/null
  printf 'subjectAltName=DNS:webhook.default.svc\n' >"$d/ext"
  openssl x509 -req -in "$d/c.csr" -CA "$d/ca.crt" -CAkey "$d/ca.key" -CAcreateserial -days 2 -extfile "$d/ext" -out "$d/tls.crt" 2>/dev/null
  wk delete secret webhook --ignore-not-found >/dev/null
  wk apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Secret
type: kubernetes.io/tls
metadata: {name: webhook, namespace: default}
data: {tls.crt: $(base64 -w0 "$d/tls.crt"), tls.key: $(base64 -w0 "$d/tls.key")}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: webhook, namespace: default}
spec:
  selector: {matchLabels: {app: webhook}}
  template:
    metadata: {labels: {app: webhook}}
    spec:
      containers:
        - name: webhook
          image: registry.k8s.io/e2e-test-images/agnhost:2.53
          args: [webhook, --tls-cert-file=/certs/tls.crt, --tls-private-key-file=/certs/tls.key, --port=8443]
          volumeMounts: [{name: certs, mountPath: /certs}]
      volumes: [{name: certs, secret: {secretName: webhook}}]
---
apiVersion: v1
kind: Service
metadata: {name: webhook, namespace: default}
spec: {selector: {app: webhook}, ports: [{port: 443, targetPort: 8443}]}
---
apiVersion: v1
kind: Namespace
metadata: {name: webhook-test, labels: {wr-probe: webhook}}
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata: {name: wr-probe}
webhooks:
  - name: configmaps.wr-probe.example.com
    clientConfig:
      service: {name: webhook, namespace: default, path: /configmaps}
      caBundle: $(base64 -w0 "$d/ca.crt")
    rules: [{operations: [CREATE], apiGroups: [""], apiVersions: [v1], resources: [configmaps]}]
    namespaceSelector: {matchLabels: {wr-probe: webhook}}
    failurePolicy: Fail
    sideEffects: None
    admissionReviewVersions: [v1]
    timeoutSeconds: 5
YAML
  wk wait --for=condition=Available deployment/webhook --timeout=5m >/dev/null
fi
pod=$(wk get pods -l app=echo -o jsonpath='{.items[0].metadata.name}')
check() { local what=$1; shift; local out; if out=$("$@" 2>&1); then echo "| ${what} | yes: $(head -c 120 <<<"${out}" | tr '\n' ' ') |"; else echo "| ${what} | NO: $(head -c 200 <<<"${out}" | tr '\n' ' ') |"; fi; }
echo "| From the API server to | Reached |"
echo "|---|---|"
check "kubelet: logs" wk --request-timeout=30s logs "${pod}" --tail=1
check "kubelet: exec" wk --request-timeout=30s exec "${pod}" -- /agnhost --help
check "Pod: proxy" wk --request-timeout=30s get --raw "/api/v1/namespaces/default/pods/${pod}:8080/proxy/hostname"
check "Service: proxy" wk --request-timeout=30s get --raw "/api/v1/namespaces/default/services/echo:80/proxy/hostname"
# agnhost's /configmaps webhook denies a ConfigMap with this key and value, so a denial proves that it was called.
deny=$(wk -n webhook-test create configmap "deny-$RANDOM" --from-literal=webhook-e2e-test=webhook-disallow 2>&1 || true)
if grep -q "denied the request" <<<"${deny}"; then echo "| webhook (Service) | yes: denied by the webhook |"; else echo "| webhook (Service) | NO: $(head -c 200 <<<"${deny}" | tr '\n' ' ') |"; fi
