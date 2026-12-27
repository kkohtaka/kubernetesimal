# The node image that the end-to-end test of node pools (TestNodePool of test/e2e) boots its nodes from: the image
# that the workflow node-image publishes for the Kubernetes version of the control plane of the tests (ADR 0014).
# Nothing builds this file: the test reads the image of the FROM line and names it, tag and digest as they are, in
# spec.bootImage.containerDisk.image of its NodePool object, so the nodes boot from the containerDisk. The tag names
# the Kubernetes version and the day of the build, which Dependabot does not understand as a version, so the line is
# updated by hand when the Kubernetes version of the tests changes: see docs/upgrading-kubernetes.md.
FROM ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261225@sha256:9c3a0749b9de6150735699e0da536aba11f2b18e1e0a6e5699ea9cd03bef3bbf
