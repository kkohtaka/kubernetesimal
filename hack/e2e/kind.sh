#!/usr/bin/env bash
# Downloads the pinned version of kind into bin/, unless it is there, and prints its path. Its directory names the
# version, and the file is renamed into place once it is complete, because worktrees may share bin/ (see orca.yaml).
#
# Usage: kind.sh
#
# Needs curl.
set -euo pipefail

# The version is pinned, and updated like other dependencies.
KIND_VERSION=v0.33.0

cd "$(dirname "$0")/../.."

kind=bin/kind-${KIND_VERSION}/kind
if [ ! -x "${kind}" ]; then
  mkdir -p "$(dirname "${kind}")"
  tmp=$(mktemp bin/.install-XXXXXX)
  trap 'rm -f "${tmp}"' EXIT
  curl -fsSL -o "${tmp}" "https://kind.sigs.k8s.io/dl/${KIND_VERSION}/kind-linux-amd64"
  chmod +x "${tmp}"
  mv -f "${tmp}" "${kind}"
fi
echo "${PWD}/${kind}"
