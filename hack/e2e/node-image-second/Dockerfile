# The second node image of the end-to-end test of node pools (TestNodePool of test/e2e): another build that the
# workflow node-image published for the Kubernetes version of the control plane of the tests (ADR 0014). The test
# imports it into a PersistentVolumeClaim with hack/e2e/image.sh, and changes the boot image of its node pool from the
# containerDisk of hack/e2e/node-image/Dockerfile to that claim, so that the nodes are replaced (NP-030) and boot from
# the claim (NP-011). Nothing builds this file. Like hack/e2e/node-image/Dockerfile, the line is updated by hand when
# the Kubernetes version of the tests changes, with an image other than that one: see docs/upgrading-kubernetes.md.
FROM ghcr.io/kkohtaka/kubernetesimal/node-image:v1.37.0-20261227@sha256:d16d4ab825ef604cb42b0d7e7a1af926ce7ac779ff7715958169eaa6284d1a69
