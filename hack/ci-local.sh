#!/usr/bin/env bash
# An optional helper. Runs the checks that the "main" workflow runs on a pull request, so that they can pass before
# the branch is pushed.
# It runs every check, even after one fails, and prints a summary at the end. It exits with 1 when a check failed.
#
# Usage: ci-local.sh        (or: make ci-local)
#
# Environment:
#   BASE          The revision that changes are compared against, as in the Makefile. Default: origin/main.
#   CI_LOCAL_FETCH  Set to 0 to skip fetching origin first.
#
# What it runs, in the order of .github/workflows/main.yaml:
#   lint      make lint
#   test      make test, then git diff --exit-code (generated files are up to date), spec-check, cover-check,
#             api-check, and change-check. CI splits this into the jobs "Run tests (shard N)", which test the
#             packages in shards, "Check generated files", and "Run tests", which gathers them; here 'make test'
#             tests every package at once, and its tests check how the shards are dealt.
#   vulnerabilities  make vuln-check
#   build     docker build, when a Docker daemon is reachable
#
# What it does not run:
#   e2e       The end-to-end tests, in their shards, and the job "Run end-to-end tests" that gathers them. They
#             need a kind cluster with KubeVirt and take up to an hour. See 'make e2e-local'.
#   claude-review    The review runs in CI only, with a token that is not available here.
#
# CI checks the merge of the branch into main with Go of the version in go.mod. This script uses the same Go version,
# and checks HEAD, so rebase onto a fresh origin/main first to check what CI checks.
set -uo pipefail

cd "$(dirname "$0")/.."

BASE=${BASE:-origin/main}
export BASE

# CI runs actions/setup-go with go-version-file: go.mod, which installs exactly that version and sets
# GOTOOLCHAIN=local. A newer Go reports other vet and lint issues, so the same version is used here. The go command
# downloads it into the module cache once.
go_version=$(go mod edit -json | sed -n 's/^\t"Go": "\(.*\)",$/\1/p')
if [ -n "${go_version}" ]; then
  export GOTOOLCHAIN="go${go_version}"
fi

if [ -n "$(git status --porcelain)" ]; then
  echo "The working tree has changes that are not committed. CI checks commits, and 'make test' regenerates files" \
    "that the check of generated files compares with HEAD. Commit or remove them first:" >&2
  git status --short >&2
  exit 1
fi

if [ "${CI_LOCAL_FETCH:-1}" != 0 ] && [ "${BASE#origin/}" != "${BASE}" ]; then
  git fetch --quiet origin "${BASE#origin/}" || echo "warning: could not fetch ${BASE}; comparing against the local copy." >&2
fi
if ! git merge-base --is-ancestor "${BASE}" HEAD; then
  echo "warning: HEAD does not contain ${BASE}. CI checks the merge with ${BASE}; rebase to check the same code." >&2
fi

# Docker is optional. A user who was added to the docker group after the session started can still reach the daemon
# through sg.
docker_cmd=()
if docker info >/dev/null 2>&1; then
  docker_cmd=(docker)
elif command -v sg >/dev/null 2>&1 && sg docker -c 'docker info' >/dev/null 2>&1; then
  docker_cmd=(sg docker -c)
fi

results=()
failed=0
start=${SECONDS}

run() {
  local name=$1
  shift
  local step_start=${SECONDS}
  echo
  echo "=== ${name}"
  if "$@"; then
    results+=("PASS  ${name} ($((SECONDS - step_start))s)")
  else
    results+=("FAIL  ${name} ($((SECONDS - step_start))s)")
    failed=1
  fi
}

skip() {
  results+=("SKIP  $1: $2")
}

make_target() {
  make --no-print-directory "$@"
}

run "lint: make lint" make_target lint
run "test: make test" make_target test
run "test: generated files are up to date (git diff --exit-code)" git diff --exit-code
run "test: make spec-check" make_target -s spec-check
run "test: make cover-check" make_target -s cover-check
run "test: make api-check" make_target -s api-check
run "test: make change-check (CI skips it when the pull request has the skip-changelog label)" \
  make_target -s change-check
run "vulnerabilities: make vuln-check" make_target -s vuln-check

if [ "${#docker_cmd[@]}" -eq 1 ]; then
  run "build: docker build" docker build --quiet --tag kubernetesimal:ci-local .
elif [ "${#docker_cmd[@]}" -gt 1 ]; then
  run "build: docker build" "${docker_cmd[@]}" "docker build --quiet --tag kubernetesimal:ci-local ."
else
  skip "build: docker build" "no Docker daemon is reachable"
fi
skip "e2e" "needs a kind cluster with KubeVirt; see make e2e-local"
skip "claude-review" "runs in CI only"

echo
echo "=== Summary ($((SECONDS - start))s, Go ${go_version:-from PATH})"
printf '%s\n' "${results[@]}"
exit "${failed}"
