# 05: forge-core 双 Realm OAuth2.1 + PKCE 认证与 Refresh 轮换

**What to build:** 在 `forge-core` 建立 Platform Realm（Operator）与 Tenant Realm（Global Identity × Membership × Active Tenant）物理分表的认证基线，基于轻量 Go 密码学库自实现聚焦的 OAuth2.1 授权码 + PKCE、OIDC Discovery/JWKS、Refresh Token 轮换防重放与 Tenant Switch 换票，并与网关即时失效联动打通双 Realm 认证主链路。

**Blocked by:** 03: Forge SDK 核心基座（配置、可观测、HTTP/REST 契约与 TenantTx RLS）, 04: forge-gateway 路由代理、认证即时失效、按租户限流与 OpenAPI 聚合

**Status:** ready-for-agent

- [x] `forge-core` 使用单一 `core` schema 并通过嵌入式迁移建表，Operator 与 Identity/Membership 物理分表、全部表和列带中文 `COMMENT ON`，密码采用 Argon2id 存储
- [x] 实现 Platform Realm 与 Tenant Realm 各自独立 issuer 的 OAuth2.1 授权码 + PKCE 端点、OIDC Discovery 与 JWKS 端点，IAM 未建立 Active Tenant 前的认证发现查询隔离在受控连接内
- [x] 签发的短期 Access Token 不携带完整权限明细；Refresh Token 存储在 Redis 并执行严格轮换，检测到已使用旧 Refresh Token 重放时立即撤销整条会话族
- [x] Tenant Realm 支持已认证 Identity 列出自身有效 Membership 并在不重新输入凭证的情况下执行 Tenant Switch 换发新 Active Tenant 的令牌，同时拒绝客户端伪造任意租户上下文
- [x] `forge-core` 写入并维护 Redis 中的 `Membership version` 与租户状态，且两 Realm 的 Token 彼此无法跨 Realm 端点访问
- [x] 经 `forge-gateway` 入口对接真实 PostgreSQL 与 Redis 容器验证双 Realm 登录、PKCE 校验、刷新轮换与重放撤销、Tenant Switch、双 Realm 隔离与登出即时失效
