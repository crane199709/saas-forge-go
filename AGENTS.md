# AGENTS.md

## Agent skills

### Issue tracker

需求和工单使用本地 Markdown 文件管理，存放于 `.scratch/<feature>/`。详见 `docs/agents/issue-tracker.md`。

### Triage labels

使用默认的五个分诊角色标签（`needs-triage`、`needs-info`、`ready-for-agent`、`ready-for-human`、`wontfix`），以 `Status:` 行记录在每张工单文件中。详见 `docs/agents/triage-labels.md`。

### Domain docs

采用 single-context 布局：仓库根目录维护一份 `GLOSSARY.md` 和 `docs/adr/`。详见 `docs/agents/domain.md`。讨论、接口模型与业务注释严格沿用 `GLOSSARY.md` 中的领域词汇，避免使用其 `_Avoid_` 列表中的同义词。

## Coding standards

- **Go 基线与模块边界**：使用 Go 1.27；仓库通过根目录 `go.work` 联动平台模块、运行期 `sdk/go.mod` 与独立测试工具模块 `sdk/testkit/go.mod`。SDK 按能力拆分子包，外部 Business Service 按需导入且不继承测试容器传递依赖；禁止包级与模块级循环依赖，由 Go 编译器、`make check-sdk-deps` 与 `golangci-lint`（`depguard`）共同守卫。
- **功能包垂直内聚**：`forge-core`、`demo-service` 及 Business Service 在 `internal/<feature>/` 下按业务功能垂直组织，包内聚合该领域的 HTTP handler、service、store 与 `sqlc` 查询；跨功能包仅经由导出的 `Service` 接口协作，禁止跨包直连对方数据表或 store。
- **HTTP 与 OpenAPI 契约**：路由使用 `chi`，接口注册与校验使用 `huma` 并自动产出 OpenAPI 3.1 规范。对外路径统一为 `/<service_prefix>/v1/<plural-kebab-resources>`，服务间内部接口统一位于 `/internal/v1/**` 并由 `forge-gateway` 阻断外部访问。JSON 字段与 Query 参数统一使用 `snake_case`。
- **响应体与错误格式**：对外接口结构体禁止复用数据库模型。成功直接返回资源 JSON（列表返回 `{items, page}`，删除返回 `204 No Content`）；失败统一返回扩展的 RFC 9457 Problem Details（`application/problem+json`），携带点分 `Error Code`（`<领域>.<原因>`）、国际化 `user_tip`、`trace_id` 与字段校验 `errors`；所有响应（含 `204`）均在响应头携带 `X-Trace-Id`。`/oauth2/*`、OIDC Discovery、JWKS 与健康检查端点遵循各自协议标准格式。
- **网关与安全边界**：`forge-gateway` 按 `Service Prefix` 默认要求认证，匿名接口须在网关配置中显式列出；每次认证请求均须经 Redis 校验 `Membership version` 与租户状态实现即时失效。`/internal/v1/**` 须校验 `Service Credential` 或独立运维令牌。
- **数据访问与 PostgreSQL 17**：彻底锁定 PostgreSQL 17，不再保留 SQL-99 约束。静态查询使用 `pgx/v5` + `sqlc`，动态列表筛选与 ABAC 列表查询使用 SDK 显式参数化构造器，禁止引入隐式 SQL ORM。
- **迁移与表注释**：数据库迁移使用 `goose` 并以 `embed.FS` 嵌入二进制，启动时使用独立迁移账号执行。所有 `CREATE TABLE` 必须使用 `COMMENT ON` 写明表和全部字段（含通用列）的中文描述，`ADD COLUMN` 写明新增字段中文描述；分区子表只注释父表。
- **多租户隔离与标准列**：租户业务表启用 `ENABLE/FORCE ROW LEVEL SECURITY`，迁移账号与应用运行账号分离且均无 `BYPASSRLS`；租户作用域访问必须经由 SDK `TenantTx` 在事务内执行 `set_config('app.current_tenant_id', ..., true)`。主键使用应用侧 UUIDv7；标准实体表统一带 `created_at`/`updated_at`/`created_by`/`updated_by`/`deleted`（`boolean`），删除一律逻辑删除，唯一性只使用 `WHERE NOT deleted` 的部分唯一索引；`sqlc` 与手写 SQL 显式维护标准列与 `NOT deleted`（文件治理引用查询等显式业务例外除外）。
- **ABAC 数据权限**：保留自研 JSON 表达式树与 PostgreSQL `ltree` 部门树；业务列表查询须显式调用 SDK ABAC 编译器生成参数化 SQL 谓词，并配合内存求值器完成单对象校验，双执行器须有测试保证语义一致。
- **配置、日志与注释**：采用强类型结构化配置，随环境变化的地址、连接串与密钥不在代码中设默认值，漏配须启动失败。日志统一使用 `log/slog`（结构化 JSON）并通过 SDK 脱敏，禁止在日志、错误详情中输出凭证或敏感字段原值（禁止直接调用 `pgx.ParseConfig` / `pgxpool.ParseConfig`，统一经 `sdk/db.OpenPool` / `sdk/db.Migrate` 脱敏解析）。手写 Go 注释一律使用中文，解释「为什么」并在关键代码处补充说明；SDK 导出 API 与 `sqlc` 查询须有清晰文档注释。

## 规则与强制执行手段对照表

所有本地与 CI 门禁统一经 `make lint`（含 `make check-guards`）、`make check-sdk-deps`、`make sqlc-verify` 与 `scripts/verify-baseline.sh` 执行。确需行级豁免时，须在违规行标注 `reason`、`expires`（`YYYY-MM-DD`）与 `approved` 三要素（例如 `// repoguard:allow <rule> reason="..." expires="YYYY-MM-DD" approved="..."` 或带原因/有效期的 `//nolint:<linter>`）。

| 规则 | 强制层级 | 强制执行手段 |
| :--- | :--- | :--- |
| Go 源码注释必须使用中文（跳过生成文件与工具指令） | Lint / CI | `scripts/repoguard`（`zh-comments`），接入 `make check-guards` / `make lint` |
| 禁止直接调用 `pgx.ParseConfig` / `pgxpool.ParseConfig` 泄露含密码 DSN | 架构 + Lint | `sdk/db/dsn.go` 单一脱敏封装 + `.golangci.yml` `forbidigo` + `sdk/db/db_test.go` |
| HTTP panic 恢复中间件统一复用单一实现（禁止各服务重复手写） | 架构 + 测试 | `sdk/rest.RecoverMiddleware` 单一实现（`sdk/rest/api.go`）+ `sdk/rest/rest_test.go` |
| 生产代码禁止直用 `http.DefaultTransport` / `http.DefaultClient`（防断言 panic 与无超时连接池） | 架构 + Lint | `sdk/rest.CloneDefaultTransport` 单一入口（`sdk/rest/httpclient.go`）+ `.golangci.yml` `forbidigo` + `sdk/rest/httpclient_test.go` |
| 多模块 `go.mod` 与 `go.work` 双向同步并自动纳入 `Makefile` 门禁 | 架构 + Lint | `Makefile` 动态读取 `go.work`（单一事实来源）+ `scripts/repoguard`（`gowork-all-modules`） |
| 功能包 `sqlcgen` 须隐藏于 `<feature>/internal/sqlcgen` | 架构 + Lint | Go 编译器 `internal/` 可见性 + `scripts/repoguard`（`sqlc-internal-out`） |
| 模块/SDK 依赖边界与禁用栈（ORM、Nacos、RocketMQ、`sdk` 禁引 `testkit`/`testcontainers`） | 架构 + Lint | `make check-sdk-deps` + `.golangci.yml` `depguard` + `scripts/repoguard`（`depguard-root-glob`） |
| 错误链包装、HTTP Body 释放、上下文传递与防结构体持有 `context.Context` | Lint / CI | `.golangci.yml`（`errorlint`、`bodyclose`、`noctx`、`containedctx`、`rowserrcheck`、`sqlclosecheck`） |
| 规范文档与脚手架模板禁止残留旧 Java 栈/旧仓库引用 | Lint / CI | `scripts/repoguard`（`no-stale-java-refs`），接入 `make check-guards` / `make lint` |
| `sqlc` 查询与 Schema 契约同步 | 契约检查 | `make sqlc-verify`（`sqlc compile` + `sqlc diff`） |
| 租户事务回滚与共享刷新脱离单请求取消（`context.WithoutCancel`） | 架构 + 测试 + 约定 | 事务回滚由 `sdk/db.WithTenantTx` 统一收口；共享缓存刷新等语义场景由单测与代码评审把关 |
| `FORCE RLS` 多租户隔离、日志脱敏、RFC 9457、OpenAPI 3.1 生成 | 架构 + 测试 | `sdk/*` 与 `tests/integration` 集成/单元测试（`go test -race`）+ `frontend` `pnpm check:openapi` |
| 关键代码处写清「为什么」与领域词汇符合 `GLOSSARY.md` | 人工判断 | 本文件与 `GLOSSARY.md`（静态工具无法衡量注释质量与语境贴合度） |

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
