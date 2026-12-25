# Changelog

本文件记录 `saas-forge-go` 平台底座、Forge SDK、前端 Sub-App 规范与脚手架约定的变更。

## Unreleased

### Added
- **防呆静态检查门禁补强**：在 `.golangci.yml` 新增 `bodyclose`、`containedctx`、`errorlint`、`noctx`（仅生产代码强制）、`forbidigo`（禁直用 `http.DefaultTransport` / `http.DefaultClient`）与 `depguard` `sdk-no-testkit` 规则；在 `scripts/repoguard` 新增 `gowork-all-modules` 守卫，校验仓库全部 `go.mod` 与 `go.work` 双向同步。
- **SDK 统一 HTTP 基础设施入口**：在 `sdk/rest` 导出 `RecoverMiddleware` 与 `CloneDefaultTransport`，作为 HTTP panic 恢复与默认连接池克隆的唯一实现，消除网关与业务服务间的重复代码及不安全零值回退。
- **仓库静态守卫（`repoguard`）与 `forbidigo` 门禁**：新增 `scripts/repoguard`（接入 `make check-guards` / `make lint`）与 `.golangci.yml` `forbidigo` 规则，强制检查手写 Go 中文注释（`zh-comments`）、禁止直调 `pgx*.ParseConfig` 泄露 DSN、校验 `sqlc.yaml` 私有目录布局（`sqlc-internal-out`）、校验 `depguard` 根目录通配（`depguard-root-glob`）及清理对外规范/模板中的旧 Java 栈残留（`no-stale-java-refs`），并在 `AGENTS.md` 维护规则与执行手段对照表。
- **前端工作区迁入**：迁入 Vue 3 + Module Federation 前端工作区（`apps/shell`、`apps/demo-sub-app`、`@crane199709/sdk`、`@crane199709/ui`、`@crane199709/sub-app-kit`）及 `docs/standards/sub-app.md`。
- **OpenAPI 3.1 客户端生成流水线**：在 `@crane199709/sdk` 新增 `pnpm generate:openapi` / `pnpm check:openapi`（基于 `openapi-typescript` + `openapi-fetch`），由后端 OpenAPI 3.1 规范自动生成强类型定义与客户端，禁止手写业务接口 DTO。
- **现代 REST 统一请求客户端**：新增 `createApiClient` / `createForgeApiClient`、`parseProblemDetails` 与 `readTraceId`，原生支持直出资源 JSON、`204 No Content`、扩展 RFC 9457 Problem Details（`application/problem+json`）解包与 `X-Trace-Id` 提取。

### Changed
- **隔离 `sdk/testkit` 为独立子模块**：新增 `sdk/testkit/go.mod` 并接入 `go.work`、`Makefile` 与 `ADR-0003`，将 `sdk/db` 的 PostgreSQL 17 FORCE RLS 容器集成测试迁至 `tests/integration/`，使运行期 `sdk/go.mod` 不再携带 `testcontainers-go` 及 Docker/基础设施客户端传递依赖。
- **SDK 与网关最佳实践加固**：将 `sdk/auth.ForwardedSecurityHeaders` 改为返回副本的函数以消除可变全局切片；`forge-gateway` 补齐后台热重载协程 `sync.WaitGroup` 优雅退出、`http.DefaultTransport` 安全类型断言与 `ServeDocs` 模板错误处理，并统一使用 `slices` 标准排序。
- **Sub-App 规范与脚手架说明对齐 Go 基线**：更新 `docs/standards/sub-app.md` 与 `frontend/packages/sub-app-kit/templates/AGENTS.md`，将原 Java/Maven/Checkstyle、旧响应信封与 `FORGE_MANIFEST_TOKEN` 表述更新为 Go 1.27、OpenAPI 3.1 客户端生成、RFC 9457 与 `Service Credential` 约定（模板内 `HomePage.vue` 真实联调切换随 Phase 4 `forge-cli` 同步交付）。
