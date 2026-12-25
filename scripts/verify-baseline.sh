#!/usr/bin/env bash
# 一键本地基线验证：复用 Makefile 门禁目标，执行多模块编译、SDK 依赖隔离、
# 静态检查（含 depguard）、sqlc 契约校验、Docker Compose 校验与容器集成测试。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

echo "==> [1/6] Workspace & standalone builds"
make build

echo "==> [2/6] SDK dependency isolation check"
make check-sdk-deps

echo "==> [3/6] Static analysis (golangci-lint with depguard)"
make lint

echo "==> [4/6] sqlc schema & query verification"
make sqlc-verify

echo "==> [5/6] Docker Compose configuration validation"
docker compose -f deploy/docker-compose.yml config >/dev/null

echo "==> [6/6] Go race & container connectivity integration tests"
make test

echo "==> Baseline verification passed."
