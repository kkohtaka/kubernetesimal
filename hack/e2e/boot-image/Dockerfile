# The boot image of the etcd virtual machines in the end-to-end tests: the reference image of docs/specs/etcd/plan.md,
# Ubuntu 26.04 LTS. Nothing builds this file: hack/e2e/image.sh reads the image of the FROM line and imports it with the
# Containerized Data Importer, through hack/e2e/image.yaml. The image is a containerDisk of the KubeVirt project,
# pinned by digest. It is in a Dockerfile so that Dependabot proposes its updates, see .github/dependabot.yaml. The tag
# tells Dependabot the version; image.sh drops it, since the importer does not take a reference with both a tag and a
# digest.
FROM quay.io/containerdisks/ubuntu:26.04@sha256:9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a
