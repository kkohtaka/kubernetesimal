#!/usr/bin/env bash
# Publishes a tested candidate of the node image under its tag (ADR 0014). The workflow node-image runs it after the
# candidate passed hack/nodeimage/kubevirt-check.sh, and then signs the published digest and attests its provenance.
#
# It copies the manifest and the blobs of the candidate to <repository>:<tag> unchanged, so that the published
# digest is the digest that was tested, and checks that it is. A tag is never moved: when <repository>:<tag> exists
# with another digest, the script fails and publishes nothing. When it exists with the same digest, as when a failed
# run is run again, there is nothing to do. The reference by digest of the published image is printed on stdout.
#
# Usage: publish.sh <candidate by digest> <repository> <tag>
#   for example: publish.sh ghcr.io/kkohtaka/kubernetesimal/node-image-candidate:v1.37.0-20261227-1-1@sha256:<digest> \
#     ghcr.io/kkohtaka/kubernetesimal/node-image v1.37.0-20261227
#
# Needs skopeo, logged in to the registries (skopeo login, or docker login, whose credentials skopeo reads).
set -euo pipefail

candidate=${1:?Usage: publish.sh <candidate by digest> <repository> <tag>}
repository=${2:?Usage: publish.sh <candidate by digest> <repository> <tag>}
tag=${3:?Usage: publish.sh <candidate by digest> <repository> <tag>}

log() { echo "[publish.sh $(date -u +%T)] $*" >&2; }

if ! [[ "${candidate}" =~ @(sha256:[0-9a-f]{64})$ ]]; then
  echo "${candidate} is not a reference by digest." >&2
  exit 2
fi
digest=${BASH_REMATCH[1]}
# skopeo does not take a reference with both a tag and a digest, so the tag of the candidate is dropped.
source=${candidate%@*}
if [[ "${source##*/}" == *:* ]]; then
  source=${source%:*}
fi
source=${source}@${digest}
if ! [[ "${tag}" =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]]; then
  echo "${tag} is not a tag." >&2
  exit 2
fi
target=${repository}:${tag}

work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT

# The digest that a reference points to, or nothing when it does not exist. Any other error fails the script. The
# manifest goes to a file as it is, since the digest is taken over its exact bytes.
digest_of() {
  if skopeo inspect --raw "docker://$1" >"${work}/manifest" 2>"${work}/error"; then
    skopeo manifest-digest "${work}/manifest"
  elif grep -qiE 'manifest unknown|not found|name unknown' "${work}/error"; then
    return 0
  else
    echo "skopeo cannot read $1: $(cat "${work}/error")" >&2
    return 1
  fi
}

existing=$(digest_of "${target}")
if [ "${existing}" = "${digest}" ]; then
  log "${target} is already ${digest}. Nothing to do."
elif [ -n "${existing}" ]; then
  echo "${target} exists already as ${existing}, not ${digest}. A tag is never moved: publish under another tag." >&2
  exit 1
else
  log "Copying ${source} to ${target}."
  skopeo copy --quiet --all --preserve-digests "docker://${source}" "docker://${target}" >&2
  published=$(digest_of "${target}")
  if [ "${published}" != "${digest}" ]; then
    echo "${target} is ${published:-missing} after the copy, not ${digest}." >&2
    exit 1
  fi
fi
log "Published ${target}@${digest}."
echo "${target}@${digest}"
