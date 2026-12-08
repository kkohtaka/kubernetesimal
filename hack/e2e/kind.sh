#!/usr/bin/env bash
# Downloads the pinned version of kind into bin/, unless it is there, and prints its path.
#
# Usage: kind.sh
#
# Needs curl.
set -euo pipefail

# The version is pinned, and updated like other dependencies.
KIND_VERSION=v0.33.0

cd "$(dirname "$0")/../.."

mkdir -p bin
kind=bin/kind
if [ ! -x "${kind}" ] || [ "$("${kind}" version -q)" != "${KIND_VERSION}" ]; then
  curl -fsSL -o "${kind}" "https://kind.sigs.k8s.io/dl/${KIND_VERSION}/kind-linux-amd64"
  chmod +x "${kind}"
fi
echo "${PWD}/${kind}"
