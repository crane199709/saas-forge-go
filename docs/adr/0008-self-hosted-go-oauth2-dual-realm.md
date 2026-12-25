# 在 forge-core 内基于轻量 Go 安全库自实现双 Realm OAuth2.1/OIDC 认证核心

`forge-core` 基于 Go 成熟密码学与令牌库（`lestrrat-go/jwx`、`pquerna/otp`、Argon2id）直接实现聚焦的 OAuth2.1（授权码 + PKCE、Refresh Token 轮换）与 OIDC Discovery / JWKS 端点，严格维持 Platform Realm（Operator）与 Tenant Realm（Global Identity × Membership × Active Tenant）物理分表与独立 issuer。Access Token 不携带完整权限明细，由 `forge-core` 在 Redis 维护 `Membership version` 与租户状态，供 `forge-gateway` 每次请求即时校验失效，业务服务通过 JWKS 本地验签并按 `membership_id + version` 缓存权限快照。

## Considered Options

- 嵌入 Go OAuth2 框架（Ory Fosite）：协议特性全面，但接口繁重，对双 Realm、Identity/Membership 租户切换与 MFA 签发门禁的定制适配成本高于聚焦实现。
- 独立部署外部 IdP（Ory Hydra / Zitadel / Keycloak）：增加独立有状态运维组件，且难以无损表达本平台的 Identity × Membership 与即时失效模型。

## Consequences

- 认证协议边界收敛在项目可控代码内，便于完整测试登录锁定、MFA 准入、Refresh 轮换防重放与租户切换等安全关键路径。
- 需由专门的安全单测与协议集成测试覆盖 PKCE、state/nonce、令牌轮换重放检测与双 Realm 隔离。
