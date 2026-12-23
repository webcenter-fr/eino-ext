## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

ENVTEST ?= $(LOCALBIN)/setup-envtest
ENVTEST_VERSION ?= v0.25.3

# ENVTEST_K8S_VERSION refers to the version of kubebuilder assets to be downloaded by envtest binary.
ENVTEST_K8S_VERSION = 1.37.0

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: lint
lint: check-ci-pins
	golangci-lint run ./...

.PHONY: check-ci-pins
check-ci-pins: ## Verify every GitHub Actions `uses:` reference is pinned to a commit SHA.
	bash scripts/check_ci_pins.sh

.PHONY: check-components
check-components:
	bash scripts/check_components.sh

.PHONY: test
test: envtest
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path)" go test -v ./...

.PHONY: models-dev-refresh
models-dev-refresh: ## Refresh the committed models.dev catalog snapshot.
	go generate ./libs/modelsdev

.PHONY: envtest
envtest: $(ENVTEST) ## Download envtest-setup locally if necessary.
$(ENVTEST): $(LOCALBIN)
	test -s $(LOCALBIN)/setup-envtest || GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-runtime/tools/setup-envtest@$(ENVTEST_VERSION)

.PHONY: dagger-ci
dagger-ci: ## Run the full Dagger pipeline without publishing.
	dagger call ci --dry-run --version 0.0.0-dev export --path ./ci-out

.PHONY: dagger-test
dagger-test: ## Run the Dagger test gate and export coverage.
	dagger call test export --path ./coverage.out
