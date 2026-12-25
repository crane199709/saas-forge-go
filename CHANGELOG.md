# Changelog

本文件记录 `saas-forge-go` 平台底座、Forge SDK、前端 Sub-App 规范与脚手架约定的变更。

## Unreleased

### Added
- **前端工作区迁入**：迁入 Vue 3 + Module Federation 前端工作区（`apps/shell`、`apps/demo-sub-app`、`@crane199709/sdk`、`@crane199709/ui`、`@crane199709/sub-app-kit`）及 `docs/standards/sub-app.md`。
- **OpenAPI 3.1 客户端生成流水线**：在 `@crane199709/sdk` 新增 `pnpm generate:openapi` / `pnpm check:openapi`（基于 `openapi-typescript` + `openapi-fetch`），由后端 OpenAPI 3.1 规范自动生成强类型定义与客户端，禁止手写业务接口 DTO。
- **现代 REST 统一请求客户端**：新增 `createApiClient` / `createForgeApiClient`、`parseProblemDetails` 与 `readTraceId`，原生支持直出资源 JSON、`204 No Content`、扩展 RFC 9457 Problem Details（`application/problem+json`）解包与 `X-Trace-Id` 提取。

### Changed
- **Sub-App 规范与脚手架说明对齐 Go 基线**：更新 `docs/standards/sub-app.md` 与 `frontend/packages/sub-app-kit/templates/AGENTS.md`，将原 Java/Maven/Checkstyle、旧响应信封与 `FORGE_MANIFEST_TOKEN` 表述更新为 Go 1.27、OpenAPI 3.1 客户端生成、RFC 9457 与 `Service Credential` 约定（模板内 `HomePage.vue` 真实联调切换随 Phase 4 `forge-cli` 同步交付）。
