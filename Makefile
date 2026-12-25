SHELL := /usr/bin/env bash
COMPOSE_FILE := deploy/docker-compose.yml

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
	cd sdk && GOWORK=off go build ./...

check-sdk-deps:
	@echo "==> Checking SDK standalone build and dependency isolation"
	cd sdk && GOWORK=off go build ./...
	@if (cd sdk && GOWORK=off go list -m all | grep -E '^github\.com/crane199709/saas-forge-go( |$$)'); then \
		echo "ERROR: sdk module must not depend on the platform root module"; \
		exit 1; \
	fi

check-guards:
	go run ./scripts/repoguard

lint: check-guards
	golangci-lint run ./...
	cd sdk && GOWORK=off golangci-lint run --config ../.golangci.yml ./...

sqlc-generate:
	sqlc generate

# sqlc verify 依赖远端 sqlc Cloud；本地离线等价校验为 sqlc compile + sqlc diff。
sqlc-verify:
	sqlc compile
	sqlc diff

test:
	go test -race ./...
	cd sdk && GOWORK=off go test -race ./...

verify-baseline:
	./scripts/verify-baseline.sh
