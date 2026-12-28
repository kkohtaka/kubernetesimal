#!/usr/bin/env bash
# Runs the Kubernetes conformance tests with hydrophone (ADR 0012) against the workload cluster of an existing
# ControlPlane, in the management cluster of the current kubeconfig. It creates no cluster: the ControlPlane must be
# available, with a node pool of at least two nodes, a network plugin, and the add-ons of the operator.
#
#  1. It reads spec.version of the ControlPlane, and runs the image registry.k8s.io/conformance of that version.
#  2. It creates the Pod conformance-runner in the namespace of the ControlPlane, because the endpoint of the API
#     server is the name of a Service there. The Pod mounts the Secret <name>-kubeconfig, downloads the pinned
#     hydrophone and checks its checksum, and runs it. hydrophone is the main process of the Pod, so a dropped
#     connection loses nothing. The Pod writes the results into a volume of its own, keeps the exit code of hydrophone
#     in a file, and waits.
#  3. It follows the log of the Pod, connecting again until the exit code is there, and prints only the progress and
#     the result of the run: the whole output of hydrophone goes to hydrophone.log in the results, which are checked
#     before anything else reads them (step 4). The log of a job of a self-hosted runner is public.
#  4. It copies the results out of the Pod, writes summary.md, checks the results for secrets, and deletes the Pod.
#     A private key, a credential of a kubeconfig, or a line of the denylist anywhere in the results moves every file
#     but a clean summary.md to <results>.withheld, and prints the file and the line of each match, never its text.
#
# The results, in E2E_CONFORMANCE_DIR:
#
#   junit_01.xml    the JUnit file that hydrophone writes
#   e2e.log         the log of the tests that hydrophone writes
#   hydrophone.log  the whole console output of hydrophone
#   summary.md      the mode, the version, the counts, and the names of the failed tests
#
# It exits with the exit code of hydrophone. When hydrophone passes, it still fails when the run did not finish in
# time, when the tests that ran are not exactly the smoke subset, or when the results matched the checks for secrets.
#
# Usage: run.sh NAMESPACE CONTROLPLANE
#
# Environment:
#   E2E_CONFORMANCE           smoke, for the tests of hack/conformance/smoke-tests with --parallel 4, or full, for
#                             every [Conformance] test one at a time, as a certification run asks (default: smoke)
#   E2E_CONFORMANCE_FOCUS     a regular expression for --focus instead of the tests of the mode, for example to run
#                             the tests that failed again; the tests that ran are then not checked against the list
#   E2E_CONFORMANCE_DIR       the directory of the results, emptied first (default: conformance-results)
#   E2E_CONFORMANCE_DENYLIST  a file of strings, one a line, that the results must not contain (default: none)
#   E2E_CONFORMANCE_TIMEOUT   the seconds to wait for hydrophone (default: 3600 for smoke, 12600 for full)
#
# Needs kubectl, tar, timeout, and Go.
set -euo pipefail

cd "$(dirname "$0")/../.."

# hydrophone and the checksum of its release for linux/amd64, from hydrophone_0.8.0_checksums.txt of the release.
readonly hydrophone_version=v0.8.0
readonly hydrophone_sha256=873f75a701d22f0f59c62fd0153101e7a37155984bf497ae035eab226949bdf4
readonly hydrophone_url="https://github.com/kubernetes-sigs/hydrophone/releases/download/${hydrophone_version}/hydrophone_Linux_x86_64.tar.gz"
# The image of the runner Pod: the one that the end-to-end tests use for clients (etcdClientImage of test/e2e).
readonly runner_image=curlimages/curl:8.11.1
readonly runner=conformance-runner
readonly smoke_list=hack/conformance/smoke-tests

if [ "$#" -ne 2 ]; then
  echo "usage: $0 NAMESPACE CONTROLPLANE" >&2
  exit 2
fi
namespace=$1
name=$2
mode=${E2E_CONFORMANCE:-smoke}
dir=${E2E_CONFORMANCE_DIR:-conformance-results}
dir=${dir%/}
withheld="${dir}.withheld"
denylist=${E2E_CONFORMANCE_DENYLIST:-}

case "${mode}" in
  smoke)
    parallel=4
    timeout=${E2E_CONFORMANCE_TIMEOUT:-3600}
    ;;
  full)
    parallel=1
    timeout=${E2E_CONFORMANCE_TIMEOUT:-12600}
    ;;
  *)
    echo "E2E_CONFORMANCE must be smoke or full, not ${mode}." >&2
    exit 2
    ;;
esac
if [ -n "${denylist}" ] && [ ! -r "${denylist}" ]; then
  echo "E2E_CONFORMANCE_DENYLIST names ${denylist}, which cannot be read." >&2
  exit 2
fi

tmp=$(mktemp -d)
cleanup() {
  kubectl -n "${namespace}" delete pod "${runner}" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "${namespace}" delete configmap "${runner}" --ignore-not-found >/dev/null 2>&1 || true
  rm -rf "${tmp}"
}
trap cleanup EXIT

go build -o "${tmp}/conformance" ./hack/conformance
tool="${tmp}/conformance"

version=$(kubectl -n "${namespace}" get controlplane "${name}" -o jsonpath='{.spec.version}')
if [ -z "${version}" ]; then
  echo "The ControlPlane ${namespace}/${name} has no spec.version." >&2
  exit 1
fi
image="registry.k8s.io/conformance:${version}"

list_args=()
title=${mode}
if [ -n "${E2E_CONFORMANCE_FOCUS:-}" ]; then
  printf '%s' "${E2E_CONFORMANCE_FOCUS}" >"${tmp}/focus"
  title="${mode}, the tests of E2E_CONFORMANCE_FOCUS"
elif [ "${mode}" = smoke ]; then
  "${tool}" check-list -list "${smoke_list}"
  "${tool}" focus -list "${smoke_list}" | tr -d '\n' >"${tmp}/focus"
  list_args=(-list "${smoke_list}")
else
  printf '%s' '\[Conformance\]' >"${tmp}/focus"
fi

rm -rf -- "${dir}" "${withheld}"
mkdir -p "${dir}"

# The script of the runner Pod. hydrophone runs in the foreground; its output goes to the log of the Pod, for the
# progress, and to hydrophone.log in the results. The exit code is written to a file only after hydrophone.log is
# complete, so the file says that the results are complete too.
cat >"${tmp}/runner.sh" <<EOF
set -u
run() {
  curl -fsSL --retry 5 -o /work/hydrophone.tar.gz "${hydrophone_url}" || return 125
  echo "${hydrophone_sha256}  /work/hydrophone.tar.gz" | sha256sum -c - || return 125
  tar -C /work -xzf /work/hydrophone.tar.gz hydrophone || return 125
  /work/hydrophone --kubeconfig /kubeconfig/value --conformance-image "${image}" --focus "\$(cat /config/focus)" \\
    --parallel ${parallel} --output-dir /results
}
{ run; echo \$? >/work/exit-code.tmp; } 2>&1 | tee /results/hydrophone.log
mv /work/exit-code.tmp /work/exit-code
echo "conformance-runner: hydrophone exited with code \$(cat /work/exit-code)"
exec sleep 86400
EOF

kubectl -n "${namespace}" delete pod "${runner}" --ignore-not-found --wait=true >/dev/null
kubectl -n "${namespace}" delete configmap "${runner}" --ignore-not-found >/dev/null
kubectl -n "${namespace}" create configmap "${runner}" --from-file=focus="${tmp}/focus" \
  --from-file=runner.sh="${tmp}/runner.sh" >/dev/null
kubectl -n "${namespace}" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: ${runner}
spec:
  restartPolicy: Never
  terminationGracePeriodSeconds: 0
  automountServiceAccountToken: false
  enableServiceLinks: false
  containers:
    - name: runner
      image: ${runner_image}
      command: ["sh", "/config/runner.sh"]
      env:
        - name: HOME
          value: /work
      volumeMounts:
        - {name: kubeconfig, mountPath: /kubeconfig, readOnly: true}
        - {name: config, mountPath: /config, readOnly: true}
        - {name: results, mountPath: /results}
        - {name: work, mountPath: /work}
  volumes:
    - {name: kubeconfig, secret: {secretName: ${name}-kubeconfig}}
    - {name: config, configMap: {name: ${runner}}}
    - {name: results, emptyDir: {}}
    - {name: work, emptyDir: {}}
EOF

echo "Running the conformance tests (${mode}, ${image}, hydrophone ${hydrophone_version}, --parallel ${parallel})" \
  "against ${namespace}/${name}. The whole output goes to ${dir}/hydrophone.log."
if ! kubectl -n "${namespace}" wait pod "${runner}" --for=condition=Ready --timeout=5m >/dev/null; then
  echo "The Pod ${runner} did not start:" >&2
  kubectl -n "${namespace}" get pod "${runner}" -o wide >&2 || true
  exit 1
fi

# Follow the log of the Pod until the runner says that hydrophone exited, connecting again when the stream ends early,
# until E2E_CONFORMANCE_TIMEOUT.
# A line can be printed twice or missed around a new connection: the log only shows the progress.
began=${SECONDS}
since=()
finished=false
while [ $((SECONDS - began)) -lt "${timeout}" ]; do
  # The stream is cut at the deadline too, since the Pod keeps running, and a silent stream would never end.
  exec {log}< <(timeout "$((timeout - (SECONDS - began)))" kubectl -n "${namespace}" logs -f "${runner}" \
    "${since[@]}" 2>/dev/null)
  log_pid=$!
  if "${tool}" progress <&"${log}"; then
    finished=true
  fi
  exec {log}<&-
  kill "${log_pid}" 2>/dev/null || true
  if [ "${finished}" = true ] || kubectl -n "${namespace}" exec "${runner}" -- test -e /work/exit-code 2>/dev/null; then
    finished=true
    break
  fi
  phase=$(kubectl -n "${namespace}" get pod "${runner}" -o jsonpath='{.status.phase}' 2>/dev/null || true)
  if [ "${phase}" != Running ] && [ -n "${phase}" ]; then
    echo "The Pod ${runner} stopped running (${phase}) before hydrophone exited." >&2
    break
  fi
  if [ $((SECONDS - began)) -ge "${timeout}" ]; then
    break
  fi
  echo "The log of ${runner} ended early; connecting again."
  since=(--since-time="$(date -u +%FT%TZ)")
  sleep 5
done
if [ "${finished}" != true ] && [ $((SECONDS - began)) -ge "${timeout}" ]; then
  echo "hydrophone did not finish in ${timeout} seconds." >&2
fi

# Copy what the Pod has, also after a timeout, so that the log tells what happened.
copied=false
for _ in 1 2 3; do
  if kubectl -n "${namespace}" exec "${runner}" -- tar -C /results -cf - . | tar -C "${dir}" -xf -; then
    copied=true
    break
  fi
  sleep 5
done
if [ "${copied}" != true ]; then
  echo "The results could not be copied out of the Pod ${runner}." >&2
fi
code=
if [ "${finished}" = true ]; then
  code=$(kubectl -n "${namespace}" exec "${runner}" -- cat /work/exit-code || true)
fi

failed=false
if ! "${tool}" summary -junit "${dir}/junit_01.xml" "${list_args[@]}" -mode "${title}" -version "${version}" \
  -o "${dir}/summary.md"; then
  failed=true
fi
if ! "${tool}" withhold -dir "${dir}" -to "${withheld}" ${denylist:+-denylist "${denylist}"}; then
  failed=true
fi
echo
cat "${dir}/summary.md"

if [ -z "${code}" ]; then
  echo "hydrophone did not finish, or its exit code could not be read." >&2
  exit 1
fi
if [ "${code}" != 0 ]; then
  echo "hydrophone exited with code ${code}." >&2
  exit "${code}"
fi
if [ "${copied}" != true ] || [ "${failed}" = true ]; then
  exit 1
fi
