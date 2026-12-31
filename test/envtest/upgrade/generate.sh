#!/usr/bin/env bash
# Writes the test data of the tests in test/envtest/upgrade for the release that test/previous-release names: the
# install.yaml of that release, and the objects that its operator stores for each scenario of
# test/envtest/upgrade/generate. See test/envtest/upgrade/README.md.
#
# Run it from the root of the repository, after make envtest-assets:
#
#   test/envtest/upgrade/generate.sh [scenario...]
#
# Without arguments it writes the test data of every scenario anew. With the names of scenarios it writes only theirs,
# and keeps those of the other scenarios, as when a scenario is added.
#
# It needs git, curl, sha256sum, and go, and the tag of the release in the repository (git fetch --tags).
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
cd "$root"

pin="test/previous-release"
line="$(grep -v '^#' "$pin" | grep -v '^[[:space:]]*$')"
version="$(awk '{print $1}' <<<"$line")"
install_sum="$(tr ' ' '\n' <<<"$line" | sed -n 's/^install.yaml=sha256://p')"
if [[ -z "$version" || -z "$install_sum" ]]; then
	echo "$pin names no version or no checksum of install.yaml" >&2
	exit 1
fi

out="$root/test/envtest/upgrade/testdata/$version"
work="$(mktemp -d)"
cleanup() {
	git worktree remove --force "$work/release" >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT

echo "Downloading the install.yaml of $version"
curl -fsSL -o "$work/install.yaml" "https://github.com/kkohtaka/kubernetesimal/releases/download/$version/install.yaml"
echo "$install_sum  $work/install.yaml" | sha256sum --check --quiet

assets="$(bin/setup-envtest-release-0.25/setup-envtest use --installed-only 1.37.x --bin-dir "$root/bin" -p path)"

echo "Checking out $version"
git worktree add --detach "$work/release" "refs/tags/$version" >/dev/null
# The generator of this checkout runs with the controllers and the harness of the release.
rm -rf "$work/release/test/envtest/upgrade/generate"
mkdir -p "$work/release/test/envtest/upgrade"
cp -R "$root/test/envtest/upgrade/generate" "$work/release/test/envtest/upgrade/generate"

scenarios=(cluster-none cluster-all layers-none layers-all scale-up rolling-update deletion scale-down long-certificates
	short-certificates)
if [[ $# -gt 0 ]]; then
	scenarios=("$@")
else
	rm -rf "$out"
fi
mkdir -p "$out"
cp "$work/install.yaml" "$out/install.yaml"
for scenario in "${scenarios[@]}"; do
	echo "Building the scenario $scenario with the operator of $version"
	(
		cd "$work/release"
		KUBEBUILDER_ASSETS="$assets" UPGRADE_TESTDATA_SCENARIO="$scenario" \
			go test ./test/envtest/upgrade/generate/ -count=1 -timeout 20m
	)
	rm -rf "${out:?}/$scenario"
	cp -R "$work/release/test/envtest/upgrade/generate/out/$scenario" "$out/$scenario"
done
echo "Wrote $out"
