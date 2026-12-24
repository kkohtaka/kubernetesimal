# The base of the node image: Ubuntu 26.04 LTS, the containerDisk of the KubeVirt project, pinned by digest (ADR 0009
# and ADR 0014). Nothing builds this file: hack/nodeimage/build.sh reads the image of the FROM line and takes the disk
# out of it. It is in a Dockerfile so that Dependabot proposes a new digest of the tag, and a new tag, as a pull request
# that builds and checks the node image; see .github/dependabot.yaml.
FROM quay.io/containerdisks/ubuntu:26.04@sha256:9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a
