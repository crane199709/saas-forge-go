# SaaS Forge Go 彻底重构规格

Status: ready-for-agent

## Problem Statement

当前的 SaaS Forge 后端与外部业务服务深度绑定 Java 17、Spring Boot 4、Spring Cloud Alibaba、MyBatis-Plus、Nacos 3 与 RocketMQ 5。这套技术栈在实际开发、测试和交付中带来四类持续摩擦：

1. **资源开销与部署沉重**：网关、核心服务与各 Business Service 均需携带 JVM 运行时，空载内存基线高、镜像体积大、冷启动慢，本地联调与隔离验收环境同时启动多服务和全套重型中间件负担很重。
2. **网关与服务双栈割裂**：网关为吞吐采用 WebFlux 响应式栈，其余服务采用 Servlet MVC，共享 SDK 时不得不手工排除大量冲突依赖，且需维护阻塞式与响应式两套心智模型。
3. **框架升级与隐式魔法复杂度高**：多套 Spring/Alibaba/ORM 大版本兼容矩阵脆弱；租户上下文依赖 `ThreadLocal`，跨异步任务易丢失或污染；ORM 拦截器隐式改写 SQL 与注解代理增加了排查和静态检查门禁的维护成本。
4. **基础设施偏重且面向 Java 生态**：Nacos 注册配置中心在容器与 Kubernetes 环境下冗余，RocketMQ 5 在多语言/Go 生态下运维与客户端体验均不如轻量云原生组件。

用户希望在 `saas-forge-go` 中以 Go 语言对整个平台底座、Forge SDK、示例服务与未来所有 Business Service 进行彻底重构，选用 Go 社区普及度高、适配性好的组件与现代 REST 契约，并同步迁入和适配现有前端体系。

## Solution

在 `saas-forge-go` 仓库中构建一套 Go 原生的多租户 SaaS 平台底座、Forge SDK、独立业务服务脚手架与同步升级的微前端工作区：

- **基础设施瘦身**：收敛为 PostgreSQL 17 + Redis 8 + NATS JetStream + S3 兼容对象存储，彻底移除 Nacos 与 RocketMQ 5。
- **统一三层服务拓扑**：以 Go 实现轻量独立的 `forge-gateway`、`forge-core`（统一承载 IAM 与平台运营）与示例 `demo-service`，全栈共用标准 `net/http` 与显式 `context.Context` 传播模型。
- **干净的模块与代码边界**：同仓分离独立的 Forge SDK Go Module 与平台服务模块，采用按业务功能包垂直内聚的包结构；彻底锁定 PostgreSQL 17，采用 `pgx/v5` + `sqlc` + `goose` 与事务内 `FORCE RLS` 作为多租户不可绕过的核心防线。
- **现代 OpenAPI 契约驱动全栈**：采用 `chi` + `huma`（Code-first 生成 OpenAPI 3.1），统一 `/<service_prefix>/v1/` 路径、`snake_case` 字段、直出资源 JSON（含 204）与扩展 RFC 9457 Problem Details 错误契约；迁入现有 Vue 3 + Module Federation 前端，改为由 OpenAPI 3.1 自动生成前端 TypeScript 类型与强类型请求客户端。
- **垂直切片分期交付**：按 Phase 0（工程骨架、本地 Compose 与前端迁入）→ Phase 1（最小端到端主链路与登录闭环）→ Phase 2（平台与核心完整能力）→ Phase 3（SDK 扩展能力、`demo-service` 与完整 E2E）→ Phase 4（`forge-cli` 脚手架与仓库外冒烟验收）分阶段落地，待底座验收完成后再启动外部 Business Service 迁移。

## User Stories

### 平台基础设施与服务运行

1. 作为平台开发者，我希望本地开发与隔离验收仅需启动 PostgreSQL 17、Redis 8、NATS JetStream 与 S3 四个轻量依赖，以便无需部署和维护 Nacos 与 RocketMQ 即可快速拉起完整环境。
2. 作为平台运维人员，我希望 `forge-gateway`、`forge-core` 与每个 Business Service 均编译为静态单二进制并打包为精简容器镜像，以便显著降低内存基线、镜像体积与冷启动耗时。
3. 作为平台运维人员，我希望通过声明式配置文件与环境变量管理 `Service Prefix` 路由、上游地址（基于 Docker Compose / Kubernetes Service DNS）与匿名路径白名单，并支持热重载，以便无需注册中心也能安全变更路由且避免启动循环依赖。
4. 作为平台运维人员，我希望环境相关的地址、数据库连接串与密钥在代码中不设默认值且漏配即启动失败，以便在上线前立即暴露配置缺陷。
5. 作为平台运维人员，我希望所有服务输出结构化 JSON 日志并自动脱敏敏感字段，同时经 OpenTelemetry 传播 W3C `traceparent` 与导出指标链路，以便跨网关与服务快速定位线上问题。

### 网关入口、限流与契约聚合

6. 作为租户端或运营端调用方，我希望 `forge-gateway` 按 `Service Prefix` 默认强制要求认证并仅放行显式声明的匿名路径，以便任何新增业务接口默认处于安全保护之下。
7. 作为安全负责人，我希望 `forge-gateway` 一律阻断外部对 `/internal/v1/**` 路径的访问，以便服务间内部与运维端点不暴露到公网。
8. 作为平台运营人员，我希望 `forge-gateway` 在每次已认证请求时校验 Redis 中的 `Membership version` 与租户状态，以便停用 Membership、停用 Tenant 或调整 Role 后立即生效而无需等待 Access Token 过期。
9. 作为平台运维人员，我希望 `forge-gateway` 基于已验签 Token 中的 `tenant_id` 执行按租户限流，以便单个高流量 Tenant 不会拖垮共享平台上的其他 Tenant。
10. 作为前后端开发者，我希望 `forge-gateway` 自动聚合各服务的 OpenAPI 3.1 规范并提供统一文档入口，以便一站式查阅与调试全平台接口。
11. 作为前端与外部接口消费者，我希望所有成功请求直接返回 `snake_case` 资源 JSON（删除返回 `204 No Content`），所有失败请求统一返回带点分 `Error Code`、国际化 `user_tip`、`trace_id` 和字段校验 `errors` 的 RFC 9457 Problem Details，且所有响应（含 `204`）均在响应头携带 `X-Trace-Id`，以便前端用统一清晰的方式解析数据和报障。

### 身份认证与账号安全（Dual Realm）

12. 作为自然人用户（Identity），我希望通过 OAuth2.1 授权码 + PKCE 流程使用 First Factor（密码或验证码）登录 Tenant Realm 并完成多租户间的 Tenant Switch，以便用同一全局身份无缝访问我所属的多个 Tenant。
13. 作为平台运营人员（Operator），我希望在完全隔离的 Platform Realm 中登录运营端，且 Operator 数据表与 Token issuer 与 Tenant Realm 物理隔离，以便两个域的账号与凭证绝不混用。
14. 作为 Identity 或 Operator，我希望在 Access Token 即将过期时通过 Refresh Token 轮换无感续期，且旧 Refresh Token 一旦被重放即可检测并撤销会话，以便在保持跨标签页登录体验的同时防止令牌窃取滥用。
15. 作为 Identity 或 Operator，我希望绑定 TOTP Authenticator 并获取一次性 Recovery Code，在启用 MFA 或目标 Tenant 开启 MFA Requirement 时于 Token 签发前强制完成二次验证，以便满足高安全准入要求。
16. 作为丢失验证设备与恢复码的 Identity 或 Operator，我希望由有权限的 Operator 执行受审计的 MFA Reset，以便在不提供高风险自助重置的前提下恢复登录。
17. 作为安全负责人，我希望每个 Realm 独立执行 Password Policy 与临时性 Login Lockout，且 Tenant 可独立配置 Tenant IP Allowlist 限定其 Membership 的准入来源，以便防范暴力破解与越权接入。

### 租户生命周期、商业化与平台运营

18. 作为 Operator，我希望创建新 Tenant 并触发 Provisioning，由 `forge-core` 进程内完成核心初始化并经 Outbox + NATS JetStream 通知各 Business Service 完成各自初始化与初始 Owner 设置，以便自动化交付租户环境。
19. 作为 Operator，我希望管理 Tenant Lifecycle（待开通、试用、正常、停用、过期、归档、删除）并在删除时经过 Cooling-off Period，期满后广播各服务逻辑删除该 Tenant 数据，以便兼顾误删撤回与合规清理。
20. 作为 Operator，我希望维护 Plan、Feature Pack 与 Quota，将其分配给 Tenant 并实时约束其可用的 Permission Code、Sub-App 范围与资源配额上限，以便实现多规格商业化售卖。
21. 作为 Operator，我希望管理 App Registry（登记 Sub-App 在各环境的入口地址与版本）、平台角色（含不可删改的 Super Admin）与运营端 Navigation Layout，以便统一治理微前端与应用生态。
22. 作为 Operator，我希望为每个外部 Business Service 签发、轮换与停用独立的 Service Credential，以便安全控制哪些服务有权上报 Resource Manifest 与访问内部能力。

### 组织架构、RBAC 功能权限与 ABAC 数据权限

23. 作为 Tenant Admin，我希望管理本 Tenant 内的 Membership（含逐条独立成败的 Bulk Invitation）、Owner 转让、基于层级树的 Department、Position 与 Extended Attribute，以便映射企业真实组织与人员属性。
24. 作为 Tenant Admin，我希望创建与分配 Role，将 Tenant Plan 范围内的 Permission Code 与针对 Data Resource 的 Data Policy 授予 Membership，以便精细控制成员的操作与数据可见范围。
25. 作为 Business Service 开发者，我希望通过 Forge SDK 显式调用 ABAC 表达式树编译器将 Data Policy 与 `ltree` 部门层级编译为安全参数化的 SQL 谓词，并在单对象读写时复用同一棵树的内存求值器，以便列表查询与单对象校验结果严格一致且无黑盒 SQL 拦截。
26. 作为 Tenant Admin 或 Operator，我希望维护 Navigation Layout 来编排已声明的 Menu 与 Shell Page，同时保证 Menu 的可见性仅由所挂 Permission Code 与 Plan 决定，以便界面编排不破坏权限边界。
27. 作为安全负责人，我希望所有租户业务表在 PostgreSQL 侧强制开启 `ENABLE/FORCE ROW LEVEL SECURITY`，迁移账号与应用运行账号分离且无 `BYPASSRLS`，且业务访问统一经由 SDK `TenantTx` 注入 `Active Tenant`，以便即使业务 SQL 遗漏租户条件也绝对无法跨租户读写。

### 数据安全、日常协作、参考数据与业务扩展

28. 作为 Business Service 开发者，我希望在 Resource Manifest 中声明 Permission Code、Data Resource、Menu、Dictionary、Parameter、Numbering Rule、Sensitive Field 与 Storage Purpose，并在启动或发版时上报至 `forge-core`，以便平台统一收敛元数据并生成确定的 Permission Catalog。
29. 作为 Tenant Admin，我希望按 Data Grade 与 Masking Rule 覆盖本 Tenant 的字段脱敏策略，使声明的 Sensitive Field 在导出、日志与指定在线接口中不可还原脱敏，以便保护敏感业务数据。
30. 作为 Membership，我希望在 Workbench 中集中查看我的未读 Notification、待处理 Todo 与面向本 Tenant 或全平台的 Announcement，以便高效响应日常协作事项。
31. 作为 Tenant Admin，我希望查询并在允许范围内覆盖 Extensible Dictionary（保留 Dictionary Change History 快照）与可修改的 Parameter，以便按企业习惯自定义业务选项与参数。
32. 作为 Business Service 开发者，我希望通过 SDK 按 Numbering Rule 与全平台统一 Business Time Zone 生成租户内唯一且连续不跳号的 Business Number，以便满足财务与业务单据编号要求。
33. 作为 Business Service 开发者，我希望使用 SDK 声明 Global Task 与按租户失败隔离并发执行的 Tenant Task，通过 Redis 分布式锁防重并记录 Task Run，以便无需引入独立调度中心即可可靠运行定时作业。
34. 作为 Membership，我希望使用带字典下拉校验的 Import Template 提交异步 Import Task（全量校验通过后经确认原子写入、失败产出 Error Report、覆盖导入支持 Import Rollback），以及按当前列表可见数据范围提交异步 Export Task，以便安全高效地批量处理数据。
35. 作为 Business Service 开发者，我希望使用 SDK 提供的 S3 存储能力按 Storage Purpose 校验文件类型/大小、签发受限下载链接并执行两阶段 File Retention 清理，同时支持对逻辑删除的业务资源执行 Restore，以便统一治理对象存储与数据生命周期。

### 跨服务一致性与平台运维

36. 作为 Business Service 开发者，我希望在同一 PostgreSQL 本地事务内写入业务数据与 Outbox 表，由 SDK 自动投递到 NATS JetStream，并在消费端通过幂等去重表安全消费，以便在不引入分布式事务框架的前提下获得可靠的最终一致性。
37. 作为 Operator，我希望在消费重试耗尽的事件落入对应服务本地 Dead Event 表后，经运营端统一查看各服务的 Dead Event 与 Task Run（由 `forge-core` 经 `/internal/v1/ops/*` 聚合）并执行带审计的原地重放或手动触发任务，以便在消息队列异常或业务故障时仍具备完整运维手段。
38. 作为 Operator 或 Tenant Admin，我希望查询记录“谁在哪个租户对什么做了什么、结果如何”的 Audit Event，以便满足安全审计与操作追溯要求。

### 前端微应用同步升级与业务服务生态

39. 作为前端开发者，我希望直接迁入现有 Vue 3 + Module Federation 的 Shell App、demo-sub-app 与共享前端包，并通过 Go `huma` 导出的 OpenAPI 3.1 自动生成 `@crane199709/sdk` 的 TypeScript 类型与强类型客户端，以便任何后端契约变更在类型检查阶段立即暴露。
40. 作为独立仓库的 Business Service 开发者，我希望仅引入干净的 Go SDK 模块（按需导入子包，不拉入平台核心服务依赖），并通过独立的 `forge-cli` 脚手架一键生成符合全部架构规范与 CI 门禁的新业务服务工程，以便快速、低摩擦地将 `ai-service`、`lowcode-service` 等所有业务服务构建在 Go 底座之上。

## Implementation Decisions

### 1. 仓库形态、模块边界与代码组织
- **多模块单仓**：仓库以 `github.com/crane199709/saas-forge-go` 为主模块路径、Go 1.27 为基线，同仓维护独立的 Forge SDK 模块（独立 `go.mod`）、平台服务模块（`forge-gateway`、`forge-core`、示例 `demo-service`）、独立 `forge-cli` 脚手架与迁入的 `frontend` pnpm 工作区；本地开发经 `go.work` 联动，SDK 发布使用带前缀的版本标签。
- **单 SDK 模块按包裁剪**：不再沿用双模块（核心 + 扩展）拆分；SDK 内部按领域能力拆分子包（基础配置/日志/追踪、HTTP/OpenAPI/错误契约、安全与 JWKS、租户与数据库事务、ABAC、Outbox/JetStream、定时任务、Manifest/Provisioning、审计、运维 `/internal/v1/ops/*`、S3 存储、Excel 导入导出、参考数据、通知待办、业务编号），由 Go 编译器天然按导入包裁剪。
- **功能包垂直内聚**：各服务内部按业务功能包垂直组织，包内聚合 HTTP handler、service、store 与静态 SQL 查询；跨功能包仅通过导出 `Service` 接口协作，禁止跨包访问对方数据表或 store，并由 Go 编译器与 `golangci-lint`（`depguard`）共同强制。

### 2. 基础设施栈与服务拓扑
- **Go 原生轻量基础设施**：后端基础设施收敛为 PostgreSQL 17、Redis 8、NATS JetStream 与 S3 兼容存储，彻底移除 Nacos 与 RocketMQ 5。
- **三层服务拓扑**：保留独立的 Go `forge-gateway`、`forge-core`（合入 IAM 与 Platform，单一 `core` schema，严守双 Realm 物理分表）与外部独立 Business Service。
- **路由与内部寻址**：`forge-gateway` 的 `Service Prefix` 路由、上游基地址与匿名白名单，以及 `forge-core` 回调各服务 `/internal/v1/ops/*` 的上游基地址与独立运维令牌，统一由声明式配置与环境变量驱动，上游地址指向 Docker Compose / Kubernetes Service DNS，并支持文件监听或信号热重载，避免循环启动依赖与 SSRF 风险。

### 3. HTTP / REST / OpenAPI 3.1 契约与前端对接
- **统一 HTTP/JSON 协议**：对外接口与 `/internal/v1/**` 服务间接口统一采用 HTTP/JSON，不引入 gRPC/Protobuf。
- **`chi` + `huma` Code-first**：使用标准 `net/http` 兼容的 `chi` 路由与 `huma` 强类型声明自动生成 OpenAPI 3.1 文档，由 `forge-gateway` 聚合展示。
- **全新现代 REST 契约**：
  - 路径规范：对外统一 `/<service_prefix>/v1/<plural-kebab-resources>`（`forge-core` 仍按双 Realm 暴露 `/iam/v1/**`、`/platform/v1/**` 及 `/oauth2/**`、`/.well-known/**`）；服务间内部端点统一 `/internal/v1/**` 且由网关一律拒绝外部访问。
  - 字段命名：JSON 字段与 URL Query 参数统一使用 `snake_case`。
  - 响应格式：取消全局 `Response Envelope`；成功直接返回资源 JSON（列表返回 `{items, page: {number, size, total, has_more}}`，删除返回 `204 No Content`）；失败统一返回扩展的 RFC 9457 Problem Details（`application/problem+json`，含 `status`、`title`、`detail` 及扩展字段 `code` 点分错误码、`user_tip` 国际化提示、`trace_id`、`errors` 字段明细）；所有响应（含 `204`）均在响应头携带 `X-Trace-Id`。
- **前端迁入与客户端生成**：迁入现有 Vue 3 + Module Federation 前端工作区，保留 OAuth2 PKCE + `localStorage` 跨标签页 Bearer Token 会话模式（不改造成网关 BFF Cookie）；将 `@crane199709/sdk` 的接口类型与请求层升级为由 Go `huma` 导出的 OpenAPI 3.1 规范自动生成（`openapi-typescript` + `openapi-fetch`），并同步更新 Shell App 与 `demo-sub-app` 的调用适配。

### 4. 数据访问、迁移、多租户隔离与 ABAC
- **彻底锁定 PostgreSQL 17**：放弃 SQL-99 人工约束，充分利用 `RETURNING`、`ON CONFLICT`、`JSONB`、`ARRAY`、`TIMESTAMPTZ`、`ltree`、`FORCE RLS`、部分唯一索引与 `COMMENT ON`。
- **透明数据层**：采用 `pgx/v5` + `sqlc` 生成静态 SQL 强类型访问代码，动态列表与 ABAC 查询通过 SDK 参数化构造器组装；迁移使用 `goose` 并以 `embed.FS` 嵌入服务二进制，启动时由独立迁移账号执行。
- **多租户隔离与标准表规范**：每服务一 schema；租户业务表启用 `ENABLE/FORCE ROW LEVEL SECURITY`，迁移账号与运行账号分离且无 `BYPASSRLS`；SDK `TenantTx` 在事务内强制 `set_config('app.current_tenant_id', ..., true)`，IAM 未建立 Active Tenant 前的认证发现查询隔离在受控的非租户认证连接中。主键沿用应用侧 UUIDv7；标准实体表统一带 `created_at`/`updated_at`/`created_by`/`updated_by`/`deleted`（`boolean`），逻辑删除配 `WHERE NOT deleted` 部分唯一索引，操作人由当前认证上下文显式填充且不跨异步消息传递。
- **显式 ABAC 双执行器**：保留自研 JSON 表达式树与 `ltree` 部门层级；SDK 提供显式参数化 SQL 谓词编译器与内存求值器，业务列表查询显式接入编译结果，杜绝隐式 SQL 拦截。

### 5. 认证安全、事件一致性与横切扩展
- **双 Realm OAuth2.1/OIDC**：`forge-core` 基于 `lestrrat-go/jwx`、`pquerna/otp` 与 Argon2id 自实现聚焦的 OAuth2.1（授权码 + PKCE、Refresh Token 轮换与重放检测）与 OIDC Discovery/JWKS 端点；Redis 维护 `Membership version` 与租户状态供网关每次请求即时校验，业务服务本地 JWKS 验签并按 `membership_id + version` 缓存权限快照。
- **Outbox + NATS JetStream + 服务侧 Dead Event**：写操作在本地事务同写业务表与 `forge_outbox`，SDK 投递至 JetStream；消费端用 `forge_consumed_message` 幂等去重，重试耗尽落入本地 `forge_dead_event`，经 `/internal/v1/ops/*` 供 `forge-core` 聚合查询与审计重放。
- **定时任务、导入导出、存储与可观测**：SDK 内置 `robfig/cron` + Redis 分布式锁调度器支持 Global Task 与租户并发隔离的 Tenant Task（Task Run 存服务侧 Redis 并经 `/internal/v1/ops/*` 聚合）；Excel 导入导出基于 `xuri/excelize/v2` 与 `aws-sdk-go-v2`（S3）；日志与追踪基于 `log/slog`（含字段脱敏）与 OpenTelemetry Go SDK。

### 6. 分阶段交付节奏
- **Phase 0**：初始化 Go 多模块骨架、本地 Docker Compose（PG 17 / Redis 8 / NATS JetStream / S3）、`golangci-lint` 与 `sqlc` 工具链，迁入 `frontend` 工作区并确立 OpenAPI → TS 生成流水线。
- **Phase 1**：实现 SDK 核心能力、`forge-gateway` 核心链路与 `forge-core` 最小闭环（双 Realm OAuth2+PKCE 登录、租户创建与切换、基础 RBAC 与菜单），并改造前端主链路跑通真实登录。
- **Phase 2**：补齐 `forge-core` 完整平台与安全能力（MFA/锁定/IP 白名单、组织/`ltree`/属性、ABAC 双执行器、Plan/Feature Pack/Quota、Manifest/Service Credential、Outbox/JetStream/Dead Event、审计与运维聚合）及对应前端适配。
- **Phase 3**：实现 SDK 扩展包（S3 文件治理、Excel 导入导出、字典/参数/编号、通知/公告/待办、Global/Tenant 定时任务）与 `demo-service`、`demo-sub-app` 适配，跑通完整 Playwright Main Flow E2E。
- **Phase 4**：交付 `forge-cli` 业务服务脚手架、业务接入规范文档与仓库外生成工程冒烟验证。

## Testing Decisions

### 测试原则
- **只测外部可观察行为，不测私有实现细节**：避免对内部结构体方法或 mock 链条做脆弱断言；重点验证 HTTP 契约、状态码与 RFC 9457 错误码、数据库持久态、跨租户隔离、令牌失效与事件投递结果。
- **真实基础设施优先**：不 mock PostgreSQL、Redis、NATS JetStream 或 S3，统一通过 `testcontainers-go` 针对真实容器运行集成测试，并用共享容器 + 独立数据库/schema/前缀保持执行速度与隔离性。

### 测试 Seams（最高层边界）
1. **端到端系统边界 Seam（Browser → `forge-gateway` → `forge-core` / `demo-service`）**：
   - 作为最高层验收 seam，复用并适配现有 Playwright Main Flow E2E，覆盖双 Realm 登录与隔离、Sub-App 动态加载、双租户隔离、功能与数据权限、Membership version 即时失效、刷新轮换与导入导出/通知待办主链路。
2. **服务 HTTP 进程内 Seam（各服务完整装配的 `chi` + `huma` Handler 入口）**：
   - `forge-gateway`、`forge-core` 与 `demo-service` 的绝大多数集成测试均从已装配好的 HTTP 路由入口切入（`httptest`），向下直连真实 `testcontainers-go` 容器，覆盖认证安全（PKCE/重放/锁定/MFA/IP 白名单）、API 契约与 `X-Trace-Id`、按 `tenant_id` 限流、`/internal/v1/**` 拦截、Outbox 投递与 Dead Event 重放。
3. **关键安全与契约不变量 Seam（SDK 公开接口边界）**：
   - **RLS 隔离验证**：直接使用应用运行账号在缺失或切换 `Active Tenant` 上下文时发起真实 PostgreSQL 查询与写入，验证 `FORCE RLS` 硬阻断跨租户读写。
   - **ABAC 双执行器一致性验证**：针对同一组 Data Policy 表达式树与测试数据集，对比 SDK 编译 SQL 在真实 PostgreSQL 中的过滤集合与内存求值器判定结果，保证严格等价。
   - **脚手架与静态契约验证**：通过 `golangci-lint`（含 `depguard`）、`sqlc verify`、OpenAPI 生成产物与前端 `pnpm typecheck` 校验契约同步，并在仓库外使用 `forge-cli` 生成新业务服务执行编译、测试与接入冒烟。
   - 仅在非确定性外部边界（系统时钟推进如冷静期/锁定过期/令牌过期、外部通知通道）引入最小化可注入 seam。

### 覆盖模块与先例参考
- 覆盖模块：Forge SDK 全部核心与扩展子包、`forge-gateway`、`forge-core`、`demo-service`、`forge-cli`、`frontend` 共享包与 Shell/demo-sub-app。
- 先例参考：沿用原仓库经过验证的测试分层经验——共享测试容器隔离库策略、ABAC 双执行器等价矩阵测试、主链路 Playwright E2E 与仓库外模板冒烟测试，并以 Go 原生 `go test -race ./...` 替代原有的 JVM 测试与 ArchUnit 扫描。

## Out of Scope

- **不兼容旧 Java 版运行态或原地数据库滚动升级**：`saas-forge-go` 为全新 Go 基线，不要求兼容旧版 Java `Response Envelope`、`camelCase` 接口、Nacos/RocketMQ 配置或旧版 Flyway 增量脚本。
- **不在本规格内实施外部业务服务迁移**：`ai-service`、`lowcode-service` 等外部业务服务的 Go 重构将在本规格 Phase 4 交付 `forge-cli` 并通过冒烟验收后另立独立规格推进。
- **不改造成网关 BFF Cookie 认证**：浏览器侧保持 OAuth2 PKCE + Bearer Token 模式，暂不引入 Cookie BFF 与 CSRF 代理层。
- **不做多数据库适配**：明确锁定 PostgreSQL 17，不包含 MySQL、达梦、金仓等其他数据库方言或迁移适配。
- **不引入独立调度中心、外部 IdP 或分布式事务协调器**：不引入 Seata、Keycloak、Ory Hydra、Consul 或独立分布式任务调度平台。
- **不重新设计前端视觉体系或微前端框架**：沿用现有 Vue 3 + Element Plus + Module Federation + Theme Token 架构，仅做 API 契约层与必要交互适配。

## Further Notes

- 已沉淀的权威领域定义见仓库根目录 `GLOSSARY.md`，已确立的 13 项不可逆架构决策见 `docs/adr/0001` 至 `docs/adr/0013`。
- 后续按 Phase 0–4 拆解具体实施工单时，每张工单单独存放于 `.scratch/saas-forge-go-rewrite/issues/<NN>-<slug>.md` 并遵循 `docs/agents/issue-tracker.md` 约定。
- 本规格发布后**暂不自动启动编码实施**，待确认测试 Seams 与具体启动时机后再拆解 Phase 0 工单并开工。
