# 04: forge-gateway 路由代理、认证即时失效、按租户限流与 OpenAPI 聚合

**What to build:** 交付独立的 Go `forge-gateway` 边缘网关服务，承担按 `Service Prefix` 转发流量、默认强制认证、阻断外部访问内部端点、基于 Redis 实现会话与权限变更即时失效、按 `tenant_id` 公平限流以及聚合各服务 OpenAPI 3.1 文档的职责。

**Blocked by:** 03: Forge SDK 核心基座（配置、可观测、HTTP/REST 契约与 TenantTx RLS）

**Status:** ready-for-agent

- [ ] 网关基于声明式静态配置文件加载 `Service Prefix` 路由、上游基地址（支持 Docker Compose / Kubernetes Service DNS）与显式匿名路径白名单，并支持配置热重载而不中断已有连接
- [ ] 网关对所有注册的业务前缀默认要求有效认证，匿名路径仅放行显式声明项，对所有 `/internal/v1/**` 外部请求一律拒绝
- [ ] 已认证请求在网关完成 JWT 验签并实时比对 Redis 中的 `Membership version` 与 Tenant 状态；版本不匹配、成员停用、租户非活动或 Redis 不可用时立即拒绝请求并返回规范的 RFC 9457 错误体与 `X-Trace-Id`
- [ ] 网关基于已验签 Token 中的 `tenant_id` 执行按租户限流，超限时返回 `429` 与标准 RFC 9457 错误体
- [ ] 网关向下游传播 W3C `traceparent` 与标准安全上下文，并聚合各上游服务的 OpenAPI 3.1 规范提供统一 API 文档入口
- [ ] 经进程内 HTTP 入口与真实 Redis 容器集成测试覆盖路由转发、热重载、`/internal/v1/**` 阻断、即时失效、Redis 故障拒绝、按租户限流与文档聚合
