SHELL := /bin/bash
.DEFAULT_GOAL := help

ROOT_DIR := $(dir $(abspath $(lastword $(MAKEFILE_LIST))))
VERSION ?= $(shell git -C "$(ROOT_DIR)" describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: help dev fmt fmt-check lint test test-postgres test-slow bench build check product-check repo-check \
        release publish site site-check site-preview site-screenshots

help: ## List every target
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-14s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

dev: ## Run the Fathom server locally
	@cd "$(ROOT_DIR)" && go run ./cmd/fathom

fmt: ## Format Go sources
	@cd "$(ROOT_DIR)" && gofmt -s -w cmd internal

fmt-check: ## Fail if Go sources are not formatted
	@cd "$(ROOT_DIR)" && out="$$(gofmt -s -l cmd internal)"; \
	if [ -n "$$out" ]; then \
		echo "Unformatted files:"; \
		echo "$$out"; \
		exit 1; \
	fi

lint: ## Run Go static checks
	@cd "$(ROOT_DIR)" && go vet ./...

test: ## Run unit and contract tests with the race detector
	@cd "$(ROOT_DIR)" && go test -race -count=1 ./...

test-slow: ## Run slow integration tests (nightly)
	@cd "$(ROOT_DIR)" && go test -race -tags=slow -count=1 ./...

test-postgres: ## Run PostgreSQL integration tests (requires FATHOM_TEST_DATABASE_URL)
	@cd "$(ROOT_DIR)" && if [ -z "$$FATHOM_TEST_DATABASE_URL" ]; then \
		echo "FATHOM_TEST_DATABASE_URL is required for make test-postgres" >&2; \
		exit 1; \
	fi && go test -v -race -count=1 ./internal/store/postgres/...

bench: ## Run Go benchmarks and save reports/bench.txt
	@cd "$(ROOT_DIR)" && mkdir -p reports && go test -bench=. -benchmem ./... | tee reports/bench.txt

build: ## Build the local Fathom binary
	@cd "$(ROOT_DIR)" && mkdir -p bin && go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/fathom ./cmd/fathom

repo-check: ## Verify the baseline files, workflows, and budgets
	@bash "$(ROOT_DIR)scripts/check-repo.sh"

product-check: ## Verify the web product checklist and zero-CDN asset rules
	@bash "$(ROOT_DIR)scripts/check-product.sh"

check: fmt-check lint test build repo-check product-check ## Run the full local and CI verification gate

release: ## Build release binaries, notices, and SHA256SUMS into dist/
	@VERSION="$(VERSION)" bash "$(ROOT_DIR)scripts/release.sh"

publish: ## Instructions for publishing a tagged release via CI
	@echo "Tag a commit and push to Forgejo (tea) to trigger .forgejo/workflows/release.yml."
	@echo "Never publish unreviewed or hand-built artifacts directly."

site: ## Stage the GitHub Pages site into dist/site
	@bash "$(ROOT_DIR)scripts/site-stage.sh" "$(ROOT_DIR)dist/site"

site-check: ## Verify the GitHub Pages site markup, assets, and size budgets
	@bash "$(ROOT_DIR)scripts/site-check.sh"

site-preview: site ## Preview the staged GitHub Pages site on http://127.0.0.1:8099
	@python3 -m http.server 8099 --bind 127.0.0.1 --directory "$(ROOT_DIR)dist/site"

site-screenshots: ## Re-capture live Observatory screenshots and OG card into site/img
	@bash "$(ROOT_DIR)scripts/site/capture-screenshots.sh"
