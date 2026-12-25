SHELL := /usr/bin/env bash
COMPOSE_FILE := deploy/docker-compose.yml
# 从根目录 go.work 动态派生全部非根 Go 子模块，作为 build/lint/test 的单一事实来源，
# 新增子模块时只需登记到 go.work（由 repoguard gowork-all-modules 守卫），无需手工同步多处 Makefile 目标。
GO_SUBMODULES := $(shell go work edit -json | sed -n 's/.*"DiskPath": "\(.*\)".*/\1/p' | grep -v '^\.$$')

.PHONY: infra-up infra-down infra-reset build check-sdk-deps check-guards lint sqlc-generate sqlc-verify test verify-baseline

infra-up:
	docker compose -f $(COMPOSE_FILE) up -d

infra-down:
	docker compose -f $(COMPOSE_FILE) down

infra-reset:
	docker compose -f $(COMPOSE_FILE) down -v
	rm -rf deploy/data

build:
	go build ./...
	@set -euo pipefail; for mod in $(GO_SUBMODULES); do \
		echo "==> Building $$mod (GOWORK=off)"; \
		(cd "$$mod" && GOWORK=off go build ./...); \
	done

check-sdk-deps:
	@echo "==> Checking SDK standalone build and dependency isolation"
	cd sdk && GOWORK=off go build ./...
	cd sdk/testkit && GOWORK=off go build ./...
	@set -euo pipefail; \
	sdk_mods=$$(cd sdk && GOWORK=off go list -test -deps -f '{{with .Module}}{{.Path}}{{end}}' ./... | sort -u); \
	if echo "$$sdk_mods" | grep -qE '^github\.com/crane199709/saas-forge-go$$'; then \
		echo "ERROR: sdk module must not depend on the platform root module"; \
		exit 1; \
	fi; \
	if echo "$$sdk_mods" | grep -qE '^github\.com/(crane199709/saas-forge-go/sdk/testkit|testcontainers/testcontainers-go)$$'; then \
		echo "ERROR: sdk module must not depend on sdk/testkit or testcontainers-go"; \
		exit 1; \
	fi; \
	testkit_mods=$$(cd sdk/testkit && GOWORK=off go list -test -deps -f '{{with .Module}}{{.Path}}{{end}}' ./... | sort -u); \
	if echo "$$testkit_mods" | grep -qE '^github\.com/crane199709/saas-forge-go$$'; then \
		echo "ERROR: sdk/testkit module must not depend on the platform root module"; \
		exit 1; \
	fi

check-guards:
	go run ./scripts/repoguard

lint: check-guards
	golangci-lint run ./...
	@set -euo pipefail; for mod in $(GO_SUBMODULES); do \
		echo "==> Linting $$mod (GOWORK=off)"; \
		(cd "$$mod" && GOWORK=off golangci-lint run --config "$(CURDIR)/.golangci.yml" ./...); \
	done

sqlc-generate:
	sqlc generate

# sqlc verify 依赖远端 sqlc Cloud；本地离线等价校验为 sqlc compile + sqlc diff。
sqlc-verify:
	sqlc compile
	sqlc diff

test:
	go test -race ./...
	@set -euo pipefail; for mod in $(GO_SUBMODULES); do \
		echo "==> Testing $$mod (GOWORK=off)"; \
		(cd "$$mod" && GOWORK=off go test -race ./...); \
	done

verify-baseline:
	./scripts/verify-baseline.sh
