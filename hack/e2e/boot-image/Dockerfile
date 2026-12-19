# The boot image of the etcd virtual machines in the end-to-end tests. Nothing builds this file: hack/e2e/image.sh
# reads the image of the FROM line and imports it with the Containerized Data Importer, through hack/e2e/image.yaml.
# The image is a containerDisk of the KubeVirt project, pinned by digest. It is in a Dockerfile so that Dependabot
# proposes its updates, see .github/dependabot.yaml. The tag tells Dependabot the version; image.sh drops it, since
# the importer does not take a reference with both a tag and a digest.
FROM quay.io/containerdisks/fedora:45@sha256:4e905e6cdb66b93a82af98192452988c7f6777e67b7b2fdfd67598301ea4d759
