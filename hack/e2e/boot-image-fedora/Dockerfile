# The second boot image of the etcd virtual machines in the end-to-end tests: Fedora 45, an image of another
# distribution that meets the contract on an image of docs/specs/etcd/spec.md. The tests run against it on a schedule,
# not on every pull request, so that the contract is not only as true as the reference image of
# hack/e2e/boot-image/Dockerfile (ADR 0009, issue #474). E2E_BOOT_IMAGE=fedora selects it.
#
# Nothing builds this file: as for the reference image, test/e2e reads the image of the FROM line and names it in
# spec.bootImage.containerDisk.image, so the virtual machines boot from the containerDisk. The image is a containerDisk
# of the KubeVirt project, pinned by digest, in a Dockerfile so that Dependabot proposes its updates, see
# .github/dependabot.yaml.
FROM quay.io/containerdisks/fedora:45@sha256:4e905e6cdb66b93a82af98192452988c7f6777e67b7b2fdfd67598301ea4d759
