# 保留独立的 Go forge-gateway，与 forge-core 及独立 Business Service 组成三层拓扑

后端沿用三层服务拓扑：独立的 Go `forge-gateway`、`forge-core`（统一承载身份权限、租户基础能力与平台运营）以及独立仓库开发的 Business Service。`forge-gateway` 与 `forge-core` 共享同一套 Go SDK（认证、Redis、可观测、错误契约），集中承担前缀路由、JWT 验签、基于 Redis 的 Membership version / 租户状态即时失效校验、按 `tenant_id` 限流、阻断外部访问 `/internal/` 与 OpenAPI 聚合。

## Considered Options

- Envoy / Traefik / Caddy + `forge-core` `ext_authz`：通用网关能力强，但按 `tenant_id` 限流、统一 RFC 9457 错误格式、Membership version 校验与 OpenAPI 聚合需维护额外插件或外部鉴权跳数，增加运维面。
- 将网关逻辑合入 `forge-core` 单进程：减少一个进程，但把边缘入口流量、限流与代理稳定性与核心状态服务耦合在同一进程内。

## Consequences

- 网关与核心服务不再存在阻塞式/响应式双技术栈割裂，共享一套 HTTP 中间件与上下文模型。
- 网关对 Redis 保持强依赖以保证会话与权限变更即时失效。
