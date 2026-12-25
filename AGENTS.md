# AGENTS.md

## Agent skills

### Issue tracker

需求和工单使用本地 Markdown 文件管理，存放于 `.scratch/<feature>/`。详见 `docs/agents/issue-tracker.md`。

### Triage labels

使用默认的五个分诊角色标签（`needs-triage`、`needs-info`、`ready-for-agent`、`ready-for-human`、`wontfix`），以 `Status:` 行记录在每张工单文件中。详见 `docs/agents/triage-labels.md`。

### Domain docs

采用 single-context 布局：仓库根目录维护一份 `GLOSSARY.md` 和 `docs/adr/`。详见 `docs/agents/domain.md`。讨论、接口模型与业务注释严格沿用 `GLOSSARY.md` 中的领域词汇，避免使用其 `_Avoid_` 列表中的同义词。

## Coding standards

- **Go 基线与模块边界**：使用 Go 1.27；仓库通过根目录 `go.work` 联动平台模块与独立的 `sdk/go.mod`。SDK 按能力拆分子包，外部 Business Service 按需导入；禁止包级与模块级循环依赖，由 Go 编译器与 `golangci-lint`（`depguard`）共同守卫。
- **功能包垂直内聚**：`forge-core`、`demo-service` 及 Business Service 在 `internal/<feature>/` 下按业务功能垂直组织，包内聚合该领域的 HTTP handler、service、store 与 `sqlc` 查询；跨功能包仅经由导出的 `Service` 接口协作，禁止跨包直连对方数据表或 store。
- **HTTP 与 OpenAPI 契约**：路由使用 `chi`，接口注册与校验使用 `huma` 并自动产出 OpenAPI 3.1 规范。对外路径统一为 `/<service_prefix>/v1/<plural-kebab-resources>`，服务间内部接口统一位于 `/internal/v1/**` 并由 `forge-gateway` 阻断外部访问。JSON 字段与 Query 参数统一使用 `snake_case`。
- **响应体与错误格式**：对外接口结构体禁止复用数据库模型。成功直接返回资源 JSON（列表返回 `{items, page}`，删除返回 `204 No Content`）；失败统一返回扩展的 RFC 9457 Problem Details（`application/problem+json`），携带点分 `Error Code`（`<领域>.<原因>`）、国际化 `user_tip`、`trace_id` 与字段校验 `errors`；所有响应（含 `204`）均在响应头携带 `X-Trace-Id`。`/oauth2/*`、OIDC Discovery、JWKS 与健康检查端点遵循各自协议标准格式。
- **网关与安全边界**：`forge-gateway` 按 `Service Prefix` 默认要求认证，匿名接口须在网关配置中显式列出；每次认证请求均须经 Redis 校验 `Membership version` 与租户状态实现即时失效。`/internal/v1/**` 须校验 `Service Credential` 或独立运维令牌。
- **数据访问与 PostgreSQL 17**：彻底锁定 PostgreSQL 17，不再保留 SQL-99 约束。静态查询使用 `pgx/v5` + `sqlc`，动态列表筛选与 ABAC 列表查询使用 SDK 显式参数化构造器，禁止引入隐式 SQL ORM。
- **迁移与表注释**：数据库迁移使用 `goose` 并以 `embed.FS` 嵌入二进制，启动时使用独立迁移账号执行。所有 `CREATE TABLE` 必须使用 `COMMENT ON` 写明表和全部字段（含通用列）的中文描述，`ADD COLUMN` 写明新增字段中文描述；分区子表只注释父表。
- **多租户隔离与标准列**：租户业务表启用 `ENABLE/FORCE ROW LEVEL SECURITY`，迁移账号与应用运行账号分离且均无 `BYPASSRLS`；租户作用域访问必须经由 SDK `TenantTx` 在事务内执行 `set_config('app.current_tenant_id', ..., true)`。主键使用应用侧 UUIDv7；标准实体表统一带 `created_at`/`updated_at`/`created_by`/`updated_by`/`deleted`（`boolean`），删除一律逻辑删除，唯一性只使用 `WHERE NOT deleted` 的部分唯一索引；`sqlc` 与手写 SQL 显式维护标准列与 `NOT deleted`（文件治理引用查询等显式业务例外除外）。
- **ABAC 数据权限**：保留自研 JSON 表达式树与 PostgreSQL `ltree` 部门树；业务列表查询须显式调用 SDK ABAC 编译器生成参数化 SQL 谓词，并配合内存求值器完成单对象校验，双执行器须有测试保证语义一致。
- **配置、日志与注释**：采用强类型结构化配置，随环境变化的地址、连接串与密钥不在代码中设默认值，漏配须启动失败。日志统一使用 `log/slog`（结构化 JSON）并通过 SDK 脱敏，禁止在日志、错误详情中输出凭证或敏感字段原值。注释解释「为什么」，SDK 导出 API 与 `sqlc` 查询须有清晰文档注释。

## 前端界面与契约同步

- 前端位于 `frontend/`（Vue 3 + TypeScript + Module Federation）。`@crane199709/sdk` 的接口类型与请求客户端必须由 Go `huma` 导出的 OpenAPI 3.1 规范自动生成，禁止手写接口 DTO。
- 新增或调整页面前须遵守前端设计约定，按页面简报、功能实现、截图走查三步完成。

## 脚手架同步

改动以下任一项时，必须在同一变更内同步更新 `docs/standards/`、`forge-cli` 生成模板、`sub-app-kit` 模板与 `CHANGELOG.md`（写明规则变化）：

- 面向 Business Service 的编码规范与 `depguard` 规则
- Forge SDK 必需基础设施表或必配项
- 前端 Sub-App 与 OpenAPI 客户端生成约定

## 测试

- 单元测试与竞态检测统一使用 `go test -race ./...`。
- 集成测试基于 `testcontainers-go`，复用共享 PostgreSQL 17、Redis 8、NATS JetStream 与 S3 容器，不同测试包或测试类使用独立数据库/schema 或独立前缀隔离，不得假设库中仅有当前用例数据。
- 提交前须通过静态与契约门禁：`golangci-lint`（含 `depguard`）与 `sqlc verify`。
- 迭代阶段优先执行受影响包的 `go test -race`，交付前运行完整模块测试与对应的前端/E2E 回归。
