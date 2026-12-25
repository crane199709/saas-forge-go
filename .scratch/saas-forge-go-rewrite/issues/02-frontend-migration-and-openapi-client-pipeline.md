# 02: 迁入前端工作区与 OpenAPI 3.1 客户端生成流水线

**What to build:** 将现有 Vue 3 + Module Federation 前端工作区（Shell App、`demo-sub-app` 与共享前端包）完整迁入 `saas-forge-go`，并建立由后端 OpenAPI 3.1 规范自动生成前端 TypeScript 类型与强类型请求客户端（含 RFC 9457 Problem Details 错误解析与 `X-Trace-Id` 提取）的流水线，使后续 Go 后端契约演进能直接驱动前端编译期校验。

**Blocked by:** 01: 仓库骨架、本地基础设施与质量门禁基线

**Status:** ready-for-agent

- [x] 现有前端工作区（运营端/租户端 Shell App、`demo-sub-app`、共享 SDK/UI/Sub-App 工具包）已迁入并在本仓库独立安装依赖、构建与运行单测通过
- [x] 前端共享 SDK 具备从 OpenAPI 3.1 规范自动生成 TypeScript 类型与强类型客户端的命令，不再依赖手写业务接口 DTO
- [x] 前端统一请求客户端原生支持直出资源 JSON、`204 No Content` 响应、扩展 RFC 9457 Problem Details 错误解包（提取点分 `Error Code`、`user_tip`、`trace_id` 与字段 `errors`）以及读取响应头 `X-Trace-Id`
- [x] 前端类型检查、单元测试、格式与样式检查以及构建在基线状态下全部通过
