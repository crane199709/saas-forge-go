#!/usr/bin/env bash
# 一键本地基线验证：多模块独立编译、SDK 依赖树隔离、静态检查（含 depguard）、
# sqlc 契约校验、Docker Compose 校验以及共享测试容器连通性集成测试。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

echo "==> [1/6] Workspace & standalone builds"
go build ./...
(cd sdk && GOWORK=off go build ./...)

echo "==> [2/6] SDK dependency isolation check"
if (cd sdk && GOWORK=off go list -m all | grep -E '^github\.com/crane199709/saas-forge-go( |$)'); then
  echo "ERROR: sdk module depends on root platform module" >&2
  exit 1
fi

echo "==> [3/6] Static analysis (golangci-lint with depguard)"
golangci-lint run ./...
(cd sdk && GOWORK=off golangci-lint run --config ../.golangci.yml ./...)

echo "==> [4/6] sqlc schema & query verification"
sqlc compile
sqlc diff

echo "==> [5/6] Docker Compose configuration validation"
docker compose -f deploy/docker-compose.yml config >/dev/null

echo "==> [6/6] Go race & container connectivity integration tests"
go test -race ./...
(cd sdk && GOWORK=off go test -race ./...)

echo "==> Baseline verification passed."
