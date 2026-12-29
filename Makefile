
# Image URL to use all building/pushing image targets
IMG ?= ghcr.io/kkohtaka/kubernetesimal/kubernetesimal:latest
# ENVTEST_K8S_VERSION refers to the version of kubebuilder assets to be downloaded by envtest binary.
ENVTEST_K8S_VERSION = 1.37.x

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk commands is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	$(CONTROLLER_GEN) rbac:roleName=manager-role crd webhook paths="./..." output:crd:artifacts:config=config/crd/bases

.PHONY: generate
generate: controller-gen ## Generate the DeepCopy methods, and the apply configurations of api/v1alpha1.
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./..."
	$(CONTROLLER_GEN) applyconfiguration:headerFile="hack/boilerplate.go.txt" paths="./api/..."

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

# BASE is the revision that changes are compared against. The checks below judge only what changed since the merge
# base with it, so that pre-existing issues do not block new work but cannot grow.
BASE ?= origin/main
MERGE_BASE = $(shell git merge-base $(BASE) HEAD)

# The linters judge all code, not only what changed since BASE.
.PHONY: lint
lint: golangci-lint ## Run golangci-lint and report every issue.
	$(GOLANGCI_LINT) run ./...

# COVERAGE_MIN is the percentage of changed statements that tests have to cover.
COVERAGE_MIN ?= 80
# Generated code and the wiring in main.go are not judged.
COVERAGE_EXCLUDE ?= (^|/)zz_generated\.|^api/v1alpha1/applyconfiguration/|^main\.go$$

# COVERPROFILE is the coverage profile that 'make test' writes and 'make cover-check' reads. It is kept out of the
# repository root, in a directory that worktree managers recognise as generated output.
COVERPROFILE ?= coverage/cover.out

# Files that Git does not track yet count as changed too, as diffs against an empty file. git diff --no-index exits
# with 1 when the files differ, which they always do here.
.PHONY: cover-check
cover-check: ## Check that the code changed since BASE is covered by tests. Needs COVERPROFILE from 'make test'.
	{ git diff -U0 $(MERGE_BASE) -- '*.go'; \
	  git ls-files --others --exclude-standard -- '*.go' | while IFS= read -r file; do \
	    git diff --no-index -U0 -- /dev/null "$$file" || [ $$? -eq 1 ]; \
	  done; } | go run ./hack/covercheck \
		-profile $(COVERPROFILE) -module $(shell go list -m) -min $(COVERAGE_MIN) -exclude '$(COVERAGE_EXCLUDE)'

.PHONY: api-check
api-check: ## Check that the CRDs have no unacknowledged incompatible changes since BASE.
	@old=$$(mktemp -d); trap 'rm -rf "$$old"' EXIT; \
	git archive $(MERGE_BASE) config/crd/bases 2>/dev/null | tar -x -C "$$old" || true; \
	go run ./hack/crdcompat -old "$$old/config/crd/bases" -new config/crd/bases \
		-acknowledged docs/api-breaking-changes.md

# 'go run pkg@version' ignores the go line of go.mod, so the Go version is set explicitly. An older Go builds a
# govulncheck that cannot load the packages.
.PHONY: vuln-check
vuln-check: ## Report known vulnerabilities in the code that is actually reachable.
	GOTOOLCHAIN=go$$(go list -m -f '{{.GoVersion}}') go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

.PHONY: change-check
change-check: ## Check that a change to what users get comes with a change file.
	hack/release/change-check.sh $(MERGE_BASE)

.PHONY: spec-check
spec-check: ## Check that the requirements in docs/specs are traceable to tests.
	go run ./hack/speccheck

# KUBERNETES_API_VERSION is the Kubernetes version of the k8s.io packages in go.mod, such as v1.37. The API reference
# links to the documentation of that version.
KUBERNETES_API_VERSION = $(shell go list -m -f '{{.Version}}' k8s.io/api | sed -n -E 's/^v0\.([0-9]+)\..*/v1.\1/p')

# api-reference writes the API reference for users from the CRDs, with crdoc and the template in hack/api-reference.
# No check in CI compares it with the types: run it after a change of api/ and commit the result.
.PHONY: api-reference
api-reference: manifests crdoc ## Generate the API reference docs/user/api-reference.md from the CRDs.
	@test -n '$(KUBERNETES_API_VERSION)' || { echo 'Cannot read the version of k8s.io/api from go.mod' >&2; exit 1; }
	@tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
	sed 's/@KUBERNETES_VERSION@/$(KUBERNETES_API_VERSION)/g' hack/api-reference/markdown.tmpl > "$$tmp/markdown.tmpl"; \
	$(CRDOC) --resources config/crd/bases --template "$$tmp/markdown.tmpl" --output docs/user/api-reference.md

# cilium-manifests renders the pinned chart of Cilium with hack/cilium/values.yaml into
# controllers/controlplane/cilium/manifests.yaml, the objects of Cilium that the operator writes into a workload
# cluster, and appends the objects that the new rendering lacks to controllers/controlplane/retired-addons.yaml. It
# needs the network for the chart, so it is not part of 'make manifests generate'. Run it after a change of
# CILIUM_VERSION, CILIUM_CHART_SHA256, or the values, starting from the rendering of the base branch so that it finds
# the objects that are gone, and commit the result. The workflow cilium-manifests runs it on a pull request that
# changes these files, and fails when the result differs from the pull request. See "The objects of Cilium" in
# docs/specs/controlplane/plan.md and hack/cilium/manifests.sh.
.PHONY: cilium-manifests
cilium-manifests: helm ## Render the pinned chart of Cilium into controllers/controlplane/cilium/manifests.yaml.
	@HELM=$(HELM) CILIUM_VERSION=$(CILIUM_VERSION) CILIUM_CHART_SHA256=$(CILIUM_CHART_SHA256) \
		CILIUM_KUBE_VERSION=$(CILIUM_KUBE_VERSION) CILIUM_CHART_DIR=$(LOCALBIN)/cilium-chart hack/cilium/manifests.sh

# ci-local is an optional helper that runs what the "main" workflow runs on a pull request, except the end-to-end
# tests.
.PHONY: ci-local
ci-local: ## Optional: run the checks of CI on a pull request locally. See hack/ci-local.sh.
	@hack/ci-local.sh

# NODE_IMAGE_KUBERNETES_VERSION is the full Kubernetes version of the kubelet and kubeadm in the node image that
# 'make node-image' builds. The tag of the image carries it. The default is the newest version that the workflow
# node-image publishes, the last line of hack/nodeimage/versions.
NODE_IMAGE_KUBERNETES_VERSION ?= $(shell sed -n '/^v/p' hack/nodeimage/versions | tail -n 1)

.PHONY: node-image
node-image: ## Build the node image as a containerDisk on this machine, and check it. Needs KVM. See hack/nodeimage/build.sh.
	KUBERNETES_VERSION=$(NODE_IMAGE_KUBERNETES_VERSION) hack/nodeimage/build.sh

# e2e-local is an optional helper that runs the end-to-end tests as the "main" workflow does, in a throwaway virtual
# machine of its own that e2e-vm makes for each run, so that runs can go at the same time.
.PHONY: e2e-local
e2e-local: ## Optional: run the end-to-end tests of CI locally, in a throwaway VM made with e2e-vm. See hack/e2e/local.sh.
	@hack/e2e/local.sh

# ENVTEST_INDEX is the index that setup-envtest downloads the binaries of envtest from. Empty for its default.
ENVTEST_INDEX ?=

# envtest-assets gets the binaries of envtest into LOCALBIN before the tests, and stops with an error when it cannot.
# It needs no network when they are there already, and tries the download a few times otherwise. See
# hack/envtest-assets.sh.
.PHONY: envtest-assets
envtest-assets: envtest ## Download the binaries of envtest (etcd, kube-apiserver, kubectl) if necessary.
	@ENVTEST_INDEX='$(ENVTEST_INDEX)' hack/envtest-assets.sh $(ENVTEST) $(ENVTEST_K8S_VERSION) $(LOCALBIN)

# GO_TEST runs go test as 'make test' and 'make test-shard' do: with the assets of envtest, a timeout, and coverage of
# every package of the module. The assets come from envtest-assets, which the targets need first, so setup-envtest
# only looks at what is installed here. make stops before go test if the path is empty all the same, because every
# envtest package would fail without it.
GO_TEST = KUBEBUILDER_ASSETS="$(or $(shell $(ENVTEST) use --installed-only $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path),$(error The binaries of envtest $(ENVTEST_K8S_VERSION) are not in $(LOCALBIN); run 'make envtest-assets'))" go test -timeout 30m

.PHONY: test
test: manifests generate fmt vet envtest-assets ## Run tests.
	mkdir -p $(dir $(COVERPROFILE))
	$(GO_TEST) ./... -coverpkg=./... -coverprofile $(COVERPROFILE)

# The job "Run tests" of CI splits the packages into SHARDS shards that run side by side. 'make test-shard' runs the
# tests of the shard SHARD, from 1 to SHARDS, without what 'make test' does before them, which CI runs once. It writes
# the packages that it ran and its coverage profile next to COVERPROFILE, and 'make test-merge' checks the lists and
# merges the profiles into COVERPROFILE. hack/testshard deals the packages: see there. 'make test' runs everything at
# once, as before.
SHARDS ?= 4
SHARD ?= 1
SHARD_DIR = $(dir $(COVERPROFILE))

.PHONY: test-shard
test-shard: envtest-assets ## Run the tests of one shard of the packages, as CI does. Usage: make test-shard SHARD=1 SHARDS=4
	mkdir -p $(SHARD_DIR)
	go run ./hack/testshard packages -shards $(SHARDS) -shard $(SHARD) >$(SHARD_DIR)shard-$(SHARD).packages
	@packages=$$(cat $(SHARD_DIR)shard-$(SHARD).packages); \
	if [ -z "$$packages" ]; then \
	  echo "The shard $(SHARD) of $(SHARDS) has no packages."; : >$(SHARD_DIR)shard-$(SHARD).out; \
	else \
	  echo "The shard $(SHARD) of $(SHARDS) runs the packages:" $$packages; \
	  $(GO_TEST) $$packages -coverpkg=./... -coverprofile $(SHARD_DIR)shard-$(SHARD).out; \
	fi

.PHONY: test-merge
test-merge: ## Check that the shards of 'make test-shard' ran every package once, and merge their coverage into COVERPROFILE.
	go run ./hack/testshard check-packages $(SHARD_DIR)shard-*.packages
	go run ./hack/testshard merge-cover -o $(COVERPROFILE) $(SHARD_DIR)shard-*.out

# E2E_RUN selects the end-to-end tests to run, as a pattern for 'go test -run'. All of them run when it is empty.
E2E_RUN ?=

# E2E_BOOT_IMAGE selects the boot image of the etcd virtual machines in the end-to-end tests: empty for the reference
# image, or fedora for the second image that a scheduled workflow tests (issue #474). hack/e2e/image.sh imports it, and
# the tests read it, so 'make e2e-local E2E_BOOT_IMAGE=fedora' runs the tests against the second image.
E2E_BOOT_IMAGE ?=
export E2E_BOOT_IMAGE

# E2E_TIMEOUT is the time limit of 'go test' for the end-to-end tests. The full conformance suite needs more.
E2E_TIMEOUT ?= 60m

.PHONY: e2e
e2e: ## Run the end-to-end tests. They install the operator into the cluster of the current kubeconfig: see hack/e2e/cluster.sh.
	go test -tags e2e -count=1 -timeout $(E2E_TIMEOUT) -v ./test/e2e/... $(if $(E2E_RUN),-run '$(E2E_RUN)')

# CONFORMANCE selects what the conformance tests run: smoke, the subset of hack/conformance/smoke-tests that CI runs,
# or full, every conformance test one at a time, which takes about two and a half hours. The full suite gets a time
# limit of 240m, unless E2E_TIMEOUT is given. See hack/conformance/run.sh for the other settings (E2E_CONFORMANCE_*).
CONFORMANCE ?= smoke
CONFORMANCE_TIMEOUT = $(if $(and $(filter full,$(CONFORMANCE)),$(filter file,$(origin E2E_TIMEOUT))),240m,$(E2E_TIMEOUT))

.PHONY: conformance
conformance: ## Run the conformance tests on a cluster that the operator builds, in the cluster of the current kubeconfig, with the operator installed. Usage: make conformance CONFORMANCE=smoke|full
	E2E_CONFORMANCE=$(CONFORMANCE) E2E_TIMEOUT=$(CONFORMANCE_TIMEOUT) hack/e2e/group.sh conformance

.PHONY: conformance-local
conformance-local: ## Optional: run the conformance tests from nothing, in a throwaway VM made with e2e-vm, as 'make e2e-local' does. Usage: make conformance-local CONFORMANCE=smoke|full
	@E2E_GROUPS="first conformance last" E2E_CONFORMANCE=$(CONFORMANCE) E2E_TIMEOUT=$(CONFORMANCE_TIMEOUT) hack/e2e/local.sh

##@ Release

# VERSION is the version that 'make release-prepare' creates: a version such as v0.2.0, or "auto" to derive it from
# the kinds of the unreleased changes.
VERSION ?= auto

.PHONY: change
change: changie ## Add a change file. Usage: make change KIND=Fixed BODY="What changed for users."
	$(CHANGIE) new --interactive=false --kind "$(KIND)" --body "$(BODY)"

.PHONY: release-prepare
release-prepare: changie ## Collect the unreleased changes into a version and update the changelog.
	@hack/release/prepare.sh $(CHANGIE) $(VERSION)

.PHONY: release-version
release-version: changie ## Print the latest version in the changelog, as changie knows it.
	@$(CHANGIE) latest

.PHONY: release-manifest
release-manifest: ## Print the manifests that install VERSION of the operator.
	@hack/release/manifest.sh $(VERSION)

##@ Build

.PHONY: build
build: manifests generate fmt vet ## Build manager binary.
	go build -o bin/manager main.go

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	go run ./main.go

# If you wish built the manager image targeting other platforms you can use the --platform flag.
# (i.e. docker build --platform linux/arm64 ). However, you must enable docker buildKit for it.
# More info: https://docs.docker.com/develop/develop-images/build_enhancements/
.PHONY: docker-build
docker-build: test ## Build docker image with the manager.
	docker build -t ${IMG} .

.PHONY: docker-push
docker-push: ## Push docker image with the manager.
	docker push ${IMG}

# PLATFORMS defines the target platforms for  the manager image be build to provide support to multiple
# architectures. (i.e. make docker-buildx IMG=myregistry/mypoperator:0.0.1). To use this option you need to:
# - able to use docker buildx . More info: https://docs.docker.com/build/buildx/
# - have enable BuildKit, More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# - be able to push the image for your registry (i.e. if you do not inform a valid value via IMG=<myregistry/image:<tag>> then the export will fail)
# To properly provided solutions that supports more than one platform you should use this option.
PLATFORMS ?= linux/arm64,linux/amd64,linux/s390x,linux/ppc64le
.PHONY: docker-buildx
docker-buildx: test ## Build and push docker image for the manager for cross-platform support
	# copy existing Dockerfile and insert --platform=${BUILDPLATFORM} into Dockerfile.cross, and preserve the original Dockerfile
	sed -e '1 s/\(^FROM\)/FROM --platform=\$$\{BUILDPLATFORM\}/; t' -e ' 1,// s//FROM --platform=\$$\{BUILDPLATFORM\}/' Dockerfile > Dockerfile.cross
	- docker buildx create --name project-v3-builder
	docker buildx use project-v3-builder
	- docker buildx build --push --platform=$(PLATFORMS) --tag ${IMG} -f Dockerfile.cross .
	- docker buildx rm project-v3-builder
	rm Dockerfile.cross

##@ Deployment

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: install
install: manifests kustomize ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	$(KUSTOMIZE) build config/crd | kubectl apply -f -

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	$(KUSTOMIZE) build config/crd | kubectl delete --ignore-not-found=$(ignore-not-found) -f -

.PHONY: deploy
deploy: manifests kustomize ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	cd config/manager && $(KUSTOMIZE) edit set image controller=${IMG}
	$(KUSTOMIZE) build config/default | kubectl apply -f -

.PHONY: undeploy
undeploy: ## Undeploy controller from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	$(KUSTOMIZE) build config/default | kubectl delete --ignore-not-found=$(ignore-not-found) -f -

##@ Build Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

## Tool Versions
KUSTOMIZE_VERSION ?= v4.5.7
CONTROLLER_TOOLS_VERSION ?= v0.23.0
ENVTEST_VERSION ?= release-0.25
GOLANGCI_LINT_VERSION ?= v2.15.0
GOVULNCHECK_VERSION ?= v1.10.0
CHANGIE_VERSION ?= v1.26.0
CRDOC_VERSION ?= v0.6.4
HELM_VERSION ?= v3.22.2
# CILIUM_VERSION is the version of Cilium that the operator installs, and CILIUM_CHART_SHA256 the SHA-256 checksum of
# its chart cilium-$(CILIUM_VERSION).tgz, as the index of https://helm.cilium.io/ lists it. CILIUM_KUBE_VERSION is the
# Kubernetes version that 'make cilium-manifests' renders the chart for: the tested version of the specification of
# control planes.
CILIUM_VERSION ?= 1.20.6
CILIUM_CHART_SHA256 ?= f7039072dc5b78e038aa6327deb37f6e74f9a0a659b9a2113e9616aab750d46a
CILIUM_KUBE_VERSION ?= 1.37.0
# GO_VERSION is the Go version of go.mod. golangci-lint refuses code for a newer Go than the one it was built with.
GO_VERSION := $(shell go list -m -f '{{.GoVersion}}')

## Tool Binaries
# Each tool is installed in a directory that names its version, and never replaced. Worktrees may share bin/ (see
# orca.yaml), so a branch that bumps a version installs a binary of its own instead of replacing the one that other
# branches use. The binaries keep their own names, because controller-gen writes its name into the code it generates.
KUSTOMIZE ?= $(LOCALBIN)/kustomize-$(KUSTOMIZE_VERSION)/kustomize
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen-$(CONTROLLER_TOOLS_VERSION)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest-$(ENVTEST_VERSION)/setup-envtest
GOLANGCI_LINT ?= $(LOCALBIN)/golangci-lint-$(GOLANGCI_LINT_VERSION)-go$(GO_VERSION)/golangci-lint
CHANGIE ?= $(LOCALBIN)/changie-$(CHANGIE_VERSION)/changie
CRDOC ?= $(LOCALBIN)/crdoc-$(CRDOC_VERSION)/crdoc
HELM ?= $(LOCALBIN)/helm-$(HELM_VERSION)/helm

# install-tool runs the command $(2) with the variable dir set to a new, empty directory in bin/, and moves the file
# that the command leaves there, named as $(1), to $(1). The rename is atomic, so that a worktree never runs a binary
# that another one is still writing. Nothing happens when $(1) exists. Its messages go to stderr, so that targets that
# print a result, such as release-version, print only that.
define install-tool
@test -s $(1) || { \
	dir=$$(mktemp -d $(LOCALBIN)/.install-XXXXXX); \
	trap 'rm -rf "$$dir"' EXIT; \
	echo "Installing $(1)" >&2; \
	{ $(2); } >&2; \
	mkdir -p $(dir $(1)); \
	mv -f "$$dir/$(notdir $(1))" $(1); \
}
endef

KUSTOMIZE_INSTALL_SCRIPT ?= "https://raw.githubusercontent.com/kubernetes-sigs/kustomize/master/hack/install_kustomize.sh"
.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary.
$(KUSTOMIZE): | $(LOCALBIN)
	$(call install-tool,$@,curl -Ss $(KUSTOMIZE_INSTALL_SCRIPT) | bash -s -- $(subst v,,$(KUSTOMIZE_VERSION)) "$$dir")

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): | $(LOCALBIN)
	$(call install-tool,$@,GOBIN="$$dir" GOTOOLCHAIN=go$(GO_VERSION) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION))

.PHONY: envtest
envtest: $(ENVTEST) ## Download envtest-setup locally if necessary.
$(ENVTEST): | $(LOCALBIN)
	$(call install-tool,$@,GOBIN="$$dir" go install sigs.k8s.io/controller-runtime/tools/setup-envtest@$(ENVTEST_VERSION))

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): | $(LOCALBIN)
	$(call install-tool,$@,GOBIN="$$dir" GOTOOLCHAIN=go$(GO_VERSION) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION))

.PHONY: changie
changie: $(CHANGIE) ## Download changie locally if necessary.
$(CHANGIE): | $(LOCALBIN)
	$(call install-tool,$@,GOBIN="$$dir" GOTOOLCHAIN=auto go install github.com/miniscruff/changie@$(CHANGIE_VERSION))

.PHONY: crdoc
crdoc: $(CRDOC) ## Download crdoc locally if necessary.
$(CRDOC): | $(LOCALBIN)
	$(call install-tool,$@,GOBIN="$$dir" GOTOOLCHAIN=go$(GO_VERSION) go install fybrik.io/crdoc@$(CRDOC_VERSION))

# helm is installed from the archive of its release for this machine, whose SHA-256 checksum is pinned here, as the
# file helm-<version>-<os>-<arch>.tar.gz.sha256sum next to the archive on https://get.helm.sh/ gives it. Version 3,
# because the plan of control planes rendered Cilium with it: version 4 drops the keys of cilium-config whose value is
# empty, and so renders another checksum of cilium-config.
HELM_OS := $(shell go env GOOS)
HELM_ARCH := $(shell go env GOARCH)
HELM_SHA256_linux_amd64 = ceb5ab7ba9f8e973a79c23fe68b5932dbf4f943cb2de0679aaf54e68794a9ffd
HELM_SHA256_linux_arm64 = 1206981b10ab2ec836a94c9b9041712baf465d58bf89841d57366d4e04c80e7d
HELM_SHA256_darwin_amd64 = 207f2af3587941c4556e78ed8ef00ec6cefd0c4bb9e467aed7e468c2038b7896
HELM_SHA256_darwin_arm64 = b27f240a5dd58a5a13173b90427fcd6a231f99dc8f3a5ae0246bac3766d0f189
HELM_SHA256 = $(HELM_SHA256_$(HELM_OS)_$(HELM_ARCH))
HELM_ARCHIVE = helm-$(HELM_VERSION)-$(HELM_OS)-$(HELM_ARCH).tar.gz

.PHONY: helm
helm: $(HELM) ## Download helm locally if necessary.
$(HELM): | $(LOCALBIN)
	$(call install-tool,$@,test -n '$(HELM_SHA256)' || { echo 'No checksum of helm for $(HELM_OS)/$(HELM_ARCH) in the Makefile' >&2; exit 1; }; \
		curl -fsSL --connect-timeout 10 --max-time 300 -o "$$dir/$(HELM_ARCHIVE)" https://get.helm.sh/$(HELM_ARCHIVE); \
		if command -v sha256sum >/dev/null; then sum=sha256sum; else sum='shasum -a 256'; fi; \
		echo '$(HELM_SHA256)  '"$$dir/$(HELM_ARCHIVE)" | $$sum -c -; \
		tar -xzf "$$dir/$(HELM_ARCHIVE)" -C "$$dir" --strip-components 1 $(HELM_OS)-$(HELM_ARCH)/helm)
