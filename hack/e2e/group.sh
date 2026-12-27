#!/usr/bin/env bash
# Runs one group of end-to-end tests of hack/e2e/shards, with 'make e2e', in the cluster of the current kubeconfig.
#
# Usage: group.sh <group>
#
# Environment:
#   E2E_LOG  a file to append the output of the tests to. The job "Run end-to-end tests" of CI reads the logs of the
#            shards with 'go run ./hack/testshard check-e2e -ran <dir>' to check that each ran the tests it should.
set -euo pipefail

cd "$(dirname "$0")/../.."

if [ "$#" -ne 1 ]; then
  echo "usage: $0 <group>" >&2
  exit 2
fi

# testshard fails for a group that hack/e2e/shards does not define, so the pattern is never empty, which would run
# every test.
pattern=$(go run ./hack/testshard e2e-run "$1")

if [ -n "${E2E_LOG:-}" ]; then
  make --no-print-directory e2e E2E_RUN="${pattern}" 2>&1 | tee -a "${E2E_LOG}"
else
  make --no-print-directory e2e E2E_RUN="${pattern}"
fi
