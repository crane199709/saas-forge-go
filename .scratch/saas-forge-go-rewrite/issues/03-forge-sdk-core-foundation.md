# 03: Forge SDK 核心基座（配置、可观测、HTTP/REST 契约与 TenantTx RLS）

**What to build:** 交付所有 Go 服务复用的 Forge SDK 核心能力，包括漏配即启动失败的强类型配置、结构化日志与链路追踪、符合新 REST 契约与 OpenAPI 3.1 的 HTTP 框架封装、嵌入式数据库迁移与 UUIDv7 辅助能力、以 PostgreSQL `FORCE ROW LEVEL SECURITY` 为核心防线的多租户事务封装，以及 JWKS 本地验签中间件。

**Blocked by:** 01: 仓库骨架、本地基础设施与质量门禁基线

**Status:** ready-for-agent

- [ ] SDK 配置加载采用强类型结构化绑定，随环境变化的地址、连接串与密钥无默认值，漏配时启动立即报错退出
- [ ] SDK 提供基于 `log/slog` 的结构化 JSON 日志（带敏感字段基础脱敏钩子）与 OpenTelemetry 集成，自动传播 W3C `traceparent` 并在所有 HTTP 响应（含 `204`）写入 `X-Trace-Id` 响应头
- [ ] SDK 封装 `chi` + `huma` 适配器，支持 `snake_case` 契约、统一分页输出结构（`items` + `page`）、点分 `Error Code` 国际化 `user_tip` 映射、扩展 RFC 9457 Problem Details 错误输出，并自动导出标准 OpenAPI 3.1 文档
- [ ] SDK 提供基于 `pgx/v5` 与 `goose` 的嵌入式迁移执行器（独立迁移账号运行）、应用侧 UUIDv7 生成器与标准审计列辅助能力，以及 `TenantTx` 事务封装（事务内强制执行 `set_config` 绑定 `Active Tenant`）
- [ ] SDK 提供基于 JWKS 缓存的本地 JWT 验签与身份/租户上下文注入中间件
- [ ] 真实 PostgreSQL 17 容器集成测试验证：使用无 `BYPASSRLS` 的运行账号访问启用 `ENABLE/FORCE ROW LEVEL SECURITY` 的业务表时，未设置租户上下文或切换至其他租户均无法读写非当前租户数据
