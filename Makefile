# Copyright The Kubernetes Authors.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

GIT_TAG ?= $(shell git describe --tags --dirty --always)
GIT_COMMIT_SHA ?= $(shell git rev-parse HEAD 2>/dev/null)
BUILD_REF ?= $(shell git describe --abbrev=0 2>/dev/null)

DOCKER_BUILDX_CMD ?= docker buildx
IMAGE_BUILD_CMD ?= $(DOCKER_BUILDX_CMD) build
PLATFORMS ?= linux/amd64,linux/arm64
IMAGE_BUILD_EXTRA_OPTS ?=

# STAGING_IMAGE_REGISTRY is the Kubernetes staging Artifact Registry. The image
# promoter copies images from here to registry.k8s.io on release.
STAGING_IMAGE_REGISTRY ?= us-central1-docker.pkg.dev/k8s-staging-images
IMAGE_REGISTRY ?= $(STAGING_IMAGE_REGISTRY)/model-serving-signals
IMAGE_NAME ?= metrics-exporter
IMAGE_REPO ?= $(IMAGE_REGISTRY)/$(IMAGE_NAME)
IMAGE_TAG ?= $(IMAGE_REPO):$(GIT_TAG)

# IMAGE is used by the local dev / kind targets.
IMAGE ?= model-serving-signals/metrics-exporter:dev
KIND_CLUSTER_NAME ?= kind

LOCALBIN ?= $(shell pwd)/bin
GOLANGCI_LINT ?= $(LOCALBIN)/golangci-lint
GOLANGCI_LINT_VERSION ?= v2.15.0
KIND ?= $(LOCALBIN)/kind
KIND_VERSION ?= v0.33.0
JSONNET ?= $(LOCALBIN)/jsonnet
JSONNETFMT ?= $(LOCALBIN)/jsonnetfmt
JSONNET_LINT ?= $(LOCALBIN)/jsonnet-lint
JSONNET_VERSION ?= v0.22.0
JB ?= $(LOCALBIN)/jb
JB_VERSION ?= v0.6.0

GRAFANA_DIR ?= grafana
GRAFANA_OUT_DIR ?= $(GRAFANA_DIR)/dashboards_out

# E2E_PROFILE is the engine profile the test-e2e target checks the exporter against
E2E_PROFILE ?= config/profiles/vllm.yaml
# E2E_MANIFEST_DIR is the directory of manifests the e2e test deploys.
E2E_MANIFEST_DIR ?= config/manifests/mocker/vllm

# E2E_NAMESPACE is the existing namespace the test-e2e target deploys into.
E2E_NAMESPACE ?= default
# E2E_ENGINE_METRICS_PATH is the path the engine serves its native metrics on.
E2E_ENGINE_METRICS_PATH ?= /metrics

# E2E_USE_KIND is used by the test-e2e target. When true, the tests run in a
# new kind cluster. When false, they run against the current kubeconfig context,
# and it is the caller's responsibility that the cluster can pull E2E_METRICS_EXPORTER_IMAGE.
E2E_USE_KIND ?= true

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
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

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...
	cd processor/modelservingtraceprocessor && go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...
	cd processor/modelservingtraceprocessor && go vet ./...

$(LOCALBIN):
	mkdir -p $(LOCALBIN)

.PHONY: golangci-lint
golangci-lint: $(LOCALBIN) ## Install golangci-lint locally if necessary.
	@test -x $(GOLANGCI_LINT) && $(GOLANGCI_LINT) version | grep -q $(patsubst v%,%,$(GOLANGCI_LINT_VERSION)) || \
		GOBIN=$(LOCALBIN) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

.PHONY: kind
kind: $(LOCALBIN) ## Install kind locally if necessary.
	@test -x $(KIND) && $(KIND) version | grep -q $(KIND_VERSION) || \
		GOBIN=$(LOCALBIN) go install sigs.k8s.io/kind@$(KIND_VERSION)

.PHONY: lint
lint: golangci-lint ## Run golangci-lint against code.
	$(GOLANGCI_LINT) run
	cd processor/modelservingtraceprocessor && $(GOLANGCI_LINT) run ./...

.PHONY: verify-boilerplate
verify-boilerplate: ## Verify license boilerplate headers on source files.
	./hack/verify-boilerplate.sh

.PHONY: test
test: fmt vet lint verify-boilerplate verify-grafana ## Run unit tests.
	go test $$(go list ./... | grep -v /test/e2e)
	cd processor/modelservingtraceprocessor && go test ./...

.PHONY: test-unit
test-unit: fmt vet lint verify-boilerplate verify-grafana ## Run unit tests.
	go test $$(go list ./... | grep -v /test/e2e)
	cd processor/modelservingtraceprocessor && go test ./...

.PHONY: update-contract-golden
update-contract-golden: ## Regenerate the contract signals golden file.
	go test ./pkg/contract -run TestSignalsGolden -update

.PHONY: test-e2e
test-e2e: kind ## Run end-to-end tests for one engine in a new kind cluster, or in the current cluster with E2E_USE_KIND=false.
	PATH="$(LOCALBIN):$$PATH" E2E_PROFILE=$(E2E_PROFILE) E2E_MANIFEST_DIR=$(E2E_MANIFEST_DIR) \
		E2E_NAMESPACE=$(E2E_NAMESPACE) E2E_ENGINE_METRICS_PATH=$(E2E_ENGINE_METRICS_PATH) \
		USE_KIND=$(E2E_USE_KIND) ./hack/test-e2e.sh

##@ Grafana

.PHONY: jsonnet
jsonnet: $(LOCALBIN) ## Install jsonnet, jsonnetfmt, jsonnet-lint and jb locally if necessary.
	@test -x $(JSONNET) && $(JSONNET) --version | grep -q $(JSONNET_VERSION) && test -x $(JSONNETFMT) && test -x $(JSONNET_LINT) || \
		GOBIN=$(LOCALBIN) go install github.com/google/go-jsonnet/cmd/jsonnet@$(JSONNET_VERSION) \
		github.com/google/go-jsonnet/cmd/jsonnetfmt@$(JSONNET_VERSION) \
		github.com/google/go-jsonnet/cmd/jsonnet-lint@$(JSONNET_VERSION)
	@# jb built with go install reports its version as "dev", so only check that it exists.
	@test -x $(JB) || \
		GOBIN=$(LOCALBIN) go install github.com/jsonnet-bundler/jsonnet-bundler/cmd/jb@$(JB_VERSION)

.PHONY: grafana-vendor
grafana-vendor: jsonnet ## Install the Grafana mixin's jsonnet dependencies.
	cd $(GRAFANA_DIR) && $(JB) install

.PHONY: grafana-generate
grafana-generate: grafana-vendor ## Render the Grafana dashboards into GRAFANA_OUT_DIR.
	rm -rf $(GRAFANA_OUT_DIR) && mkdir -p $(GRAFANA_OUT_DIR)
	$(JSONNET) -J $(GRAFANA_DIR)/vendor -S -m $(GRAFANA_OUT_DIR) \
		-e 'local d = (import "$(GRAFANA_DIR)/mixin.libsonnet").grafanaDashboards; {[f]: std.manifestJsonEx(d[f], "  ") + "\n" for f in std.objectFields(d)}'

.PHONY: grafana-fmt
grafana-fmt: jsonnet ## Format the Grafana mixin's jsonnet sources.
	$(JSONNETFMT) -i $(GRAFANA_DIR)/mixin.libsonnet

.PHONY: grafana-lint
grafana-lint: grafana-vendor ## Lint the Grafana mixin's jsonnet sources.
	$(JSONNETFMT) --test $(GRAFANA_DIR)/mixin.libsonnet
	$(JSONNET_LINT) -J $(GRAFANA_DIR)/vendor $(GRAFANA_DIR)/mixin.libsonnet

.PHONY: verify-grafana
verify-grafana: grafana-lint grafana-generate ## Verify the committed dashboards match the mixin source.
	@# Compares with the index, so staged changes count; untracked files mean a dashboard was never added.
	@git diff --quiet -- $(GRAFANA_OUT_DIR) && test -z "$$(git ls-files --others --exclude-standard -- $(GRAFANA_OUT_DIR))" || \
		(git status --short -- $(GRAFANA_OUT_DIR); \
		echo "$(GRAFANA_OUT_DIR) is out of date; run 'make grafana-generate' and commit the result."; exit 1)

.PHONY: image-build
image-build: ## Build the multi-arch image for PLATFORMS with buildx (add PUSH=--push to push).
	$(IMAGE_BUILD_CMD) -t $(IMAGE) \
	--platform=$(PLATFORMS) \
	--build-arg COMMIT_SHA=$(GIT_COMMIT_SHA) \
	--build-arg BUILD_REF=$(BUILD_REF) \
	$(PUSH) .

.PHONY: image-push
image-push: PUSH=--push ## Build the multi-arch image and push it to IMAGE, e.g. make image-push IMAGE=user/repo:dev
image-push: image-build

.PHONY: image-load
image-load: ## Build the image for the host arch and load it in the local kind cluster.
	$(IMAGE_BUILD_CMD) -t $(IMAGE) \
	--platform=linux/$(shell go env GOARCH) \
	--build-arg COMMIT_SHA=$(GIT_COMMIT_SHA) \
	--build-arg BUILD_REF=$(BUILD_REF) \
	--load .
	kind load docker-image $(IMAGE) --name $(KIND_CLUSTER_NAME)

##@ Release

# EXTRA_TAG, when set (e.g. to _PULL_BASE_REF in postsubmit builds), adds a
# second tag such as :main alongside the git tag.
ifdef EXTRA_TAG
IMAGE_BUILD_EXTRA_OPTS += -t $(IMAGE_REPO):$(EXTRA_TAG)
BUILD_REF = $(EXTRA_TAG)
endif

.PHONY: staging-image-build
staging-image-build: ## Build the multi-arch staging image with buildx.
	$(IMAGE_BUILD_CMD) -t $(IMAGE_TAG) \
	--platform=$(PLATFORMS) \
	--build-arg COMMIT_SHA=$(GIT_COMMIT_SHA) \
	--build-arg BUILD_REF=$(BUILD_REF) \
	$(PUSH) \
	$(IMAGE_BUILD_EXTRA_OPTS) .

.PHONY: staging-image-push
staging-image-push: PUSH=--push ## Build and push the multi-arch staging image.
staging-image-push: staging-image-build

.PHONY: image-pushing-postsubmit
image-pushing-postsubmit: staging-image-push ## Entry point invoked by cloudbuild.yaml on merge to main.

##@ Documentation

.PHONY: build-docs
build-docs: ## Build the docs site into site/ using the local mkdocs image.
	docker build --pull -t model-serving-signals/mkdocs hack/mkdocs/image
	docker run --rm -v ${PWD}:/docs model-serving-signals/mkdocs build

.PHONY: build-docs-netlify
build-docs-netlify: ## Build the docs site on Netlify (installs deps, then builds).
	pip install -r hack/mkdocs/image/requirements.txt
	python -m mkdocs build --strict

.PHONY: live-docs
live-docs: ## Serve the docs locally with live reload on :3000.
	docker build -t model-serving-signals/mkdocs hack/mkdocs/image
	docker run --rm -it -p 3000:3000 -v ${PWD}:/docs model-serving-signals/mkdocs
