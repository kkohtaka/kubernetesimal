#!/usr/bin/env bash
# Throwaway (#509): puts hydrophone and Sonobuoy into the client Pod, which is where the API server of the workload
# cluster can be reached from. Both are checked against the checksums of their releases.
set -euo pipefail
cd "$(dirname "$0")/../worker-ready-probe"; . ./env.sh
HYDROPHONE_VERSION=${HYDROPHONE_VERSION:-v0.8.0}
SONOBUOY_VERSION=${SONOBUOY_VERSION:-v0.57.6}
kubectl -n "${NAMESPACE}" exec -i "${WORKLOAD}-client" -- sh -euc "
cd /tmp
h=https://github.com/kubernetes-sigs/hydrophone/releases/download/${HYDROPHONE_VERSION}
s=https://github.com/vmware-tanzu/sonobuoy/releases/download/${SONOBUOY_VERSION}
wget -q \$h/hydrophone_Linux_x86_64.tar.gz \$h/hydrophone_${HYDROPHONE_VERSION#v}_checksums.txt
wget -q \$s/sonobuoy_${SONOBUOY_VERSION#v}_linux_amd64.tar.gz \$s/sonobuoy_${SONOBUOY_VERSION#v}_checksums.txt
grep ' hydrophone_Linux_x86_64.tar.gz\$' hydrophone_${HYDROPHONE_VERSION#v}_checksums.txt | sha256sum -c -
grep ' sonobuoy_${SONOBUOY_VERSION#v}_linux_amd64.tar.gz\$' sonobuoy_${SONOBUOY_VERSION#v}_checksums.txt | sha256sum -c -
tar -xzf hydrophone_Linux_x86_64.tar.gz -C /usr/local/bin hydrophone
tar -xzf sonobuoy_${SONOBUOY_VERSION#v}_linux_amd64.tar.gz -C /usr/local/bin sonobuoy
hydrophone --version; sonobuoy version
"
