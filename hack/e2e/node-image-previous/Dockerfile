# The node image of the minor version before that of the control plane of the end-to-end tests, which the workflow
# node-image published (ADR 0014, issue #722). TestClusterUpgrade of test/e2e creates its cluster at the version that
# the tag names, with nodes of this image, and upgrades it to the version of the tests; it also joins a node of this
# image to the upgraded control plane (UPG-066). Nothing builds this file: the test reads the image of the FROM line,
# tag and digest as they are. The tag names the Kubernetes version and the day of the build, which Dependabot does not
# understand as a version, so the line is updated by hand when the Kubernetes version of the tests changes: see
# docs/upgrading-kubernetes.md.
FROM ghcr.io/kkohtaka/kubernetesimal/node-image:v1.36.8-20261230@sha256:4eeaeca77b83169acd25aca347465729498087c5dc80666206a62607ffa2971c
