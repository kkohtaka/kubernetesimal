#!/usr/bin/env bash
# Downloads a URL into a file, for the scripts that set up the cluster of the end-to-end tests, so that a short outage
# of the server does not fail the setup.
#
# Usage: download.sh URL FILE
#
# It tries again with a growing pause when a download fails, at most E2E_DOWNLOAD_ATTEMPTS times and for at most
# E2E_DOWNLOAD_DEADLINE seconds in all, and no attempt takes more than 60 seconds. Each attempt writes into a file of
# its own next to FILE, which is renamed to FILE only once curl has received all of it, so FILE is never a partial
# download. When no attempt succeeds, it exits with 1 and prints the URL and the last error.
#
# Environment:
#   E2E_DOWNLOAD_ATTEMPTS  How many times to try the download. Default: 5.
#   E2E_DOWNLOAD_DEADLINE  The most seconds that all attempts and pauses take together. Default: 180.
#
# Needs curl.
set -euo pipefail

if [ $# -ne 2 ]; then
  echo "usage: $0 URL FILE" >&2
  exit 2
fi
url=$1
file=$2

attempts=${E2E_DOWNLOAD_ATTEMPTS:-5}
deadline=$((SECONDS + ${E2E_DOWNLOAD_DEADLINE:-180}))
# No single attempt takes more than this many seconds, so that a server that does not answer leaves time for another
# attempt.
attempt_limit=60

part=$(mktemp "${file}.part-XXXXXX")
errfile=$(mktemp)
trap 'rm -f "${part}" "${errfile}"' EXIT

# The pause before the next attempt doubles each time: 5, 10, 20, 40 seconds.
pause=5
error=
for ((attempt = 1; attempt <= attempts; attempt++)); do
  remaining=$((deadline - SECONDS))
  if [ "${remaining}" -le 0 ]; then
    break
  fi
  limit=$((remaining < attempt_limit ? remaining : attempt_limit))
  echo "Downloading ${url} (attempt ${attempt} of ${attempts})." >&2
  # --fail turns an HTTP error into an error, and curl fails when it receives less than the server announced.
  if curl --fail --silent --show-error --location --max-time "${limit}" --connect-timeout 20 \
    --output "${part}" "${url}" 2>"${errfile}"; then
    mv -f "${part}" "${file}"
    exit 0
  fi
  error=$(cat "${errfile}")
  echo "The attempt failed: ${error}" >&2
  if [ "${attempt}" -eq "${attempts}" ] || [ $((deadline - SECONDS)) -le "${pause}" ]; then
    break
  fi
  echo "Trying again in ${pause} seconds." >&2
  sleep "${pause}"
  pause=$((pause * 2))
done

cat >&2 <<EOF
error: could not download ${url}
The last error was: ${error}
The server may be down for a while. Run the setup again later.
EOF
exit 1
