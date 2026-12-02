# CoffeeMode Go API Service Makefile

APP_NAME := coffeemode-api
GO_MODULE := coffeemode-api
DOCKERFILE ?= dockerfile
IMAGE_TAG ?= latest
DOCKER_BUILDKIT ?= 1
GOIMPORTS_VERSION ?= latest
GOLANGCI_LINT_VERSION ?= v2.11.4
GOTOOLCHAIN ?= go1.25.6
export GOTOOLCHAIN

.PHONY: all tidy fmt fmt-check build build-check test test-cover lint lint-strict lint-fix ci-quality ci-test ci clean generate run itest itest-cover docker-build help

all: tidy fmt lint build

help: ## Display this help screen
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

tidy: ## Clean up go.mod and go.sum
	go mod tidy

fmt: ## Format code using goimports and gofmt
	@GOIMPORTS_CMD=$$(command -v goimports >/dev/null 2>&1 && echo "goimports" || echo "go run golang.org/x/tools/cmd/goimports@$(GOIMPORTS_VERSION)"); \
	$$GOIMPORTS_CMD -e -w -local "$(GO_MODULE)" .
	gofmt -s -w .

fmt-check: ## Check formatting without mutating files (CI parity)
	@GOIMPORTS_CMD=$$(command -v goimports >/dev/null 2>&1 && echo "goimports" || echo "go run golang.org/x/tools/cmd/goimports@$(GOIMPORTS_VERSION)"); \
	GOIMPORTS_OUT=$$($$GOIMPORTS_CMD -l -local "$(GO_MODULE)" .); \
	if [ -n "$$GOIMPORTS_OUT" ]; then \
		echo "Files need goimports:"; \
		echo "$$GOIMPORTS_OUT"; \
		exit 1; \
	fi
	@GOFMT_OUT=$$(gofmt -l .); \
	if [ -n "$$GOFMT_OUT" ]; then \
		echo "Files need gofmt:"; \
		echo "$$GOFMT_OUT"; \
		exit 1; \
	fi

lint: ## Run golangci-lint and comprehensive convention checks
	@LINT_CMD=$$(command -v golangci-lint >/dev/null 2>&1 && echo "golangci-lint" || echo "go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)"); \
	$$LINT_CMD run --timeout 5m
	@echo ""
	@echo "Running comprehensive convention checks..."
	@bash scripts/lint-comprehensive.sh

lint-strict: ## Run linters in strict CI mode
	@LINT_CMD=$$(command -v golangci-lint >/dev/null 2>&1 && echo "golangci-lint" || echo "go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)"); \
	$$LINT_CMD run --timeout 5m
	@echo ""
	@echo "Running comprehensive convention checks..."
	@bash scripts/lint-comprehensive.sh

lint-fix: fmt ## Fix auto-fixable lint issues
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run --fix --timeout 5m; \
	fi

generate: ## Run go generate and sqlc generate
	go generate ./...
	sqlc generate

build-check: ## Build all packages (CI parity)
	go build -v ./...

build: ## Build production binary
	mkdir -p output
	go build -ldflags="-s -w" -trimpath -o output/$(APP_NAME) .

run: build ## Build and run the server locally
	./output/$(APP_NAME)

test: ## Run unit tests
	go test -v ./...

test-cover: ## Run unit tests with race detector and coverage (CI parity)
	go test -v -race -cover ./...

ci-quality: fmt-check lint-strict build-check ## Run all static quality checks

ci-test: test-cover ## Run test suite with race detector

ci: ci-quality ci-test ## Run full CI sequence locally

itest: ## Run integration tests (requires running Postgres)
	go test -tags integration -count=1 -v ./tests/integration/...

itest-cover: ## Run integration tests with GOCOVERDIR binary coverage report
	@rm -rf output/covdata output/itest-coverage.out
	@mkdir -p output/covdata
	GOCOVERDIR=$(CURDIR)/output/covdata go test -tags integration -count=1 -v ./tests/integration/...
	go tool covdata percent -i=output/covdata
	go tool covdata textfmt -i=output/covdata -o=output/itest-coverage.out

docker-build: ## Build Docker image
	DOCKER_BUILDKIT=$(DOCKER_BUILDKIT) docker build -f $(DOCKERFILE) -t $(APP_NAME):$(IMAGE_TAG) .

clean: ## Remove build artifacts
	rm -rf output coverage.out
