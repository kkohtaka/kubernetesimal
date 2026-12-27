#!/usr/bin/env bash
# Makes sure that the binaries of envtest (etcd, kube-apiserver, kubectl) are in the bin directory before the tests
# run, as 'make envtest-assets' does for 'make test' and 'make test-shard'.
#
# Usage: envtest-assets.sh SETUP_ENVTEST VERSION BIN_DIR
#
# It uses the binaries that are already there without the network, so that tests run while the index of
# setup-envtest is down. Otherwise it downloads them, and tries again with a growing pause when that fails, for at
# most ENVTEST_DEADLINE seconds in all. It exits with 1 and says why when it does not get a directory that holds the
# binaries, so that no test runs without them: go test with an empty KUBEBUILDER_ASSETS fails every envtest package
# with "exec: etcd: executable file not found", which hides the cause.
#
# Environment:
#   ENVTEST_INDEX     The index that setup-envtest discovers the binaries in. Default: the default of setup-envtest.
#   ENVTEST_ATTEMPTS  How many times to try the download. Default: 5.
#   ENVTEST_DEADLINE  The most seconds that all attempts and pauses take together. Default: 120.
set -euo pipefail

if [ $# -ne 3 ]; then
  echo "usage: $0 SETUP_ENVTEST VERSION BIN_DIR" >&2
  exit 2
fi
setup_envtest=$1
version=$2
bin_dir=$3

attempts=${ENVTEST_ATTEMPTS:-5}
deadline=$((SECONDS + ${ENVTEST_DEADLINE:-120}))
# No single attempt takes more than this many seconds, so that an index that does not answer leaves time for
# another attempt.
attempt_limit=45

# usable says whether $1 is a directory that holds the binaries that envtest starts.
usable() {
  [ -n "$1" ] && [ -x "$1/etcd" ] && [ -x "$1/kube-apiserver" ] && [ -x "$1/kubectl" ]
}

# --installed-only never queries the index.
if path=$("${setup_envtest}" use --installed-only "${version}" --bin-dir "${bin_dir}" -p path 2>/dev/null) &&
  usable "${path}"; then
  exit 0
fi

index_flag=()
if [ -n "${ENVTEST_INDEX:-}" ]; then
  index_flag=(--index "${ENVTEST_INDEX}")
fi

# The pause before the next attempt doubles each time: 5, 10, 20, 40 seconds.
pause=5
error=
for ((attempt = 1; attempt <= attempts; attempt++)); do
  remaining=$((deadline - SECONDS))
  if [ "${remaining}" -le 0 ]; then
    break
  fi
  limit=$((remaining < attempt_limit ? remaining : attempt_limit))
  timeout_cmd=()
  if command -v timeout >/dev/null; then
    timeout_cmd=(timeout "${limit}")
  fi
  echo "Downloading the envtest binaries of Kubernetes ${version} (attempt ${attempt} of ${attempts})." >&2
  errfile=$(mktemp)
  status=0
  # The ${array[@]+...} form expands an empty array to nothing under set -u in old versions of bash too.
  path=$(${timeout_cmd[@]+"${timeout_cmd[@]}"} "${setup_envtest}" use "${version}" --bin-dir "${bin_dir}" -p path \
    ${index_flag[@]+"${index_flag[@]}"} 2>"${errfile}") || status=$?
  error=$(cat "${errfile}")
  rm -f "${errfile}"
  if [ "${status}" -eq 0 ] && usable "${path}"; then
    echo "The envtest binaries are in ${path}." >&2
    exit 0
  fi
  if [ "${status}" -eq 124 ] && [ "${#timeout_cmd[@]}" -gt 0 ]; then
    error="setup-envtest did not finish within ${limit} seconds"
  elif [ "${status}" -eq 0 ]; then
    error="setup-envtest printed '${path}', which does not hold etcd, kube-apiserver, and kubectl"
  fi
  echo "The attempt failed: ${error}" >&2
  if [ "${attempt}" -eq "${attempts}" ] || [ $((deadline - SECONDS)) -le "${pause}" ]; then
    break
  fi
  echo "Trying again in ${pause} seconds." >&2
  sleep "${pause}"
  pause=$((pause * 2))
done

cat >&2 <<EOF
error: could not get the envtest binaries of Kubernetes ${version} into ${bin_dir}.
The last error was: ${error}
The tests need these binaries and do not run without them. setup-envtest downloads them from the index at
${ENVTEST_INDEX:-its default address}, which may be down for a while. Run the tests again later.
EOF
exit 1
