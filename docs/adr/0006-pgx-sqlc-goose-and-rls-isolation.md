# 数据层采用 pgx/v5 + sqlc + goose，以事务内 set_config 与 FORCE RLS 为租户隔离核心防线

数据库访问采用 `pgx/v5` 作为 PostgreSQL 驱动，静态查询与写入统一使用 `sqlc` 从手写 SQL 生成零反射强类型代码，动态筛选与 ABAC 列表查询使用 SDK 提供的受控参数化 SQL 构造器；表结构迁移使用 `goose`，以 `embed.FS` 嵌入二进制并在启动时通过独立迁移账号执行。多租户隔离继续采用共享 schema + `tenant_id` + PostgreSQL `ENABLE/FORCE ROW LEVEL SECURITY`（迁移账号与应用运行账号分离、均无 `BYPASSRLS`），但不再依赖 ORM 拦截器隐式改写 SQL，而是由 SDK 的 `TenantTx` 抽象在事务内强制执行 `set_config('app.current_tenant_id', ..., true)`，将 `FORCE RLS` 提升为不可绕过的核心防线。主键沿用应用侧 UUIDv7，标准业务表沿用 `created_at`/`updated_at`/`created_by`/`updated_by`/`deleted`（`boolean`）及部分唯一索引（`WHERE NOT deleted`）。

## Considered Options

- ORM 框架（`ent` / `Bun` / `GORM`）：可通过 Hook 自动注入 `tenant_id`、逻辑删除与审计列，但会引入隐式 SQL 生成、较高心智与反射/代码生成复杂度，排查慢查询与事务边界不如原生 SQL 透明。
- 仅靠应用层 `WHERE tenant_id = $1` 而不启用 `FORCE RLS`：手写 SQL 遗漏条件即导致跨租户泄漏，缺少数据库级兜底防线。

## Consequences

- 开发者手写 SQL 需显式维护标准审计列与 `NOT deleted` 条件（由 SDK 提供上下文与审计字段辅助函数），换取 100% 透明的 SQL 与编译期类型校验。
- IAM 认证发现阶段（未建立 Active Tenant 前）仍须明确区分无租户作用域的认证查询连接，禁止将其暴露给普通业务代码。
