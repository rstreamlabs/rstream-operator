#!make
# See LICENSE file in the project root for license information.

SHELL := /bin/bash

.DEFAULT_GOAL := all

IMAGE ?= rstream/rstream-operator:dev
AGENT_IMAGE ?= $(IMAGE)
KIND_CLUSTER ?= rstream-operator
DOCKER_BUILD_FLAGS ?=

LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p "$(LOCALBIN)"

CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
KUSTOMIZE ?= $(LOCALBIN)/kustomize
ENVTEST ?= $(LOCALBIN)/setup-envtest

CONTROLLER_TOOLS_VERSION ?= v0.23.0
KUSTOMIZE_VERSION ?= v5.8.3
ENVTEST_VERSION ?= v0.25.2
ENVTEST_K8S_VERSION ?= 1.37

.PHONY: all
all: generate manifests helm-crds test

.PHONY: FORCE
FORCE:

# Only manage the default paths. Callers own explicit tool overrides.
# A sibling install changes the directory mtime, not the installed version.
define ensure-tool
	@if [[ "$(abspath $(1))" != "$(abspath $(LOCALBIN)/$(2))" ]]; then \
		test -x "$(1)" || { echo "Missing executable $(1)" >&2; exit 1; }; \
	elif [[ ! -x "$(1)" ]] || ! go version -m "$(1)" 2>/dev/null | awk -v pkg="$(3)" -v ver="$(4)" \
		'$$1 == "path" { path = $$2 } $$1 == "mod" { version = $$3 } END { exit !(path == pkg && version == ver) }'; then \
		GOBIN="$(abspath $(LOCALBIN))" go install "$(3)@$(4)"; \
	fi
endef

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN)
$(CONTROLLER_GEN): FORCE | $(LOCALBIN)
	$(call ensure-tool,$@,controller-gen,sigs.k8s.io/controller-tools/cmd/controller-gen,$(CONTROLLER_TOOLS_VERSION))

.PHONY: kustomize
kustomize: $(KUSTOMIZE)
$(KUSTOMIZE): FORCE | $(LOCALBIN)
	$(call ensure-tool,$@,kustomize,sigs.k8s.io/kustomize/kustomize/v5,$(KUSTOMIZE_VERSION))

.PHONY: envtest
envtest: $(ENVTEST)
$(ENVTEST): FORCE | $(LOCALBIN)
	$(call ensure-tool,$@,setup-envtest,sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: prepare-tools
prepare-tools: controller-gen kustomize envtest
	$(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path

.PHONY: generate
generate: controller-gen
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./..."

.PHONY: manifests
manifests: controller-gen
	$(CONTROLLER_GEN) rbac:roleName=manager-role crd webhook paths="./..." output:crd:artifacts:config=config/crd/bases output:rbac:artifacts:config=config/rbac

.PHONY: helm-crds
helm-crds: manifests
	mkdir -p charts/rstream-operator/crds
	cp config/crd/bases/*.yaml charts/rstream-operator/crds/

.PHONY: fmt
fmt:
	go fmt ./...

.PHONY: vet
vet:
	go vet ./...

.PHONY: test
TEST_FLAGS ?=
test: manifests helm-crds generate fmt vet test-scripts envtest
	@set -e; assets="$$( $(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path )"; \
	 test -x "$$assets/kube-apiserver"; KUBEBUILDER_ASSETS="$$assets" go test $(TEST_FLAGS) ./...

.PHONY: test-scripts
test-scripts:
	bash -n hack/*.sh .github/scripts/*.sh
	hack/prepared-tools_test.sh
	hack/render-runtime-smoke-sample_test.sh
	hack/runtime-smoke_preflight_test.sh
	hack/release-draft-lookup_test.sh
	python3 -B -m unittest discover -s hack/recovery

.PHONY: build
build: generate fmt vet
	CGO_ENABLED=0 go build -buildvcs=false -o bin/manager ./cmd/manager
	CGO_ENABLED=0 go build -buildvcs=false -o bin/rstream-agent ./cmd/rstream-agent

.PHONY: run
run: manifests generate fmt vet
	go run ./cmd/manager --agent-image=$(AGENT_IMAGE)

.PHONY: docker-build
docker-build:
	docker build $(DOCKER_BUILD_FLAGS) -t $(IMAGE) .

.PHONY: docker-push
docker-push:
	docker push $(IMAGE)

.PHONY: install
install: manifests kustomize
	$(KUSTOMIZE) build config/crd | kubectl apply -f -

.PHONY: uninstall
uninstall: manifests kustomize
	$(KUSTOMIZE) build config/crd | kubectl delete --ignore-not-found=true -f -

.PHONY: deploy
deploy: manifests kustomize
	cd config/manager && $(KUSTOMIZE) edit set image controller=$(IMAGE)
	$(KUSTOMIZE) build config/default | kubectl apply -f -
	kubectl -n rstream-system set env deployment/rstream-operator-controller-manager RSTREAM_AGENT_IMAGE=$(AGENT_IMAGE)

.PHONY: undeploy
undeploy: kustomize
	$(KUSTOMIZE) build config/default | kubectl delete --ignore-not-found=true -f -

.PHONY: helm-lint
helm-lint:
	helm lint charts/rstream-operator
