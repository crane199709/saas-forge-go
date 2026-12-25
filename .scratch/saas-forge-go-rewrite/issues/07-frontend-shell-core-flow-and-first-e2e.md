# 07: 前端 Shell 主链路适配与首个端到端登录验证

**What to build:** 基于 `forge-core` 导出的 OpenAPI 3.1 自动生成前端强类型客户端，将运营端与租户端 Shell App 的核心认证与导航主链路适配到新 REST 契约，并跑通首个真实的浏览器到 Go 后端端到端登录、双 Realm 隔离与租户切换验证。

**Blocked by:** 02: 迁入前端工作区与 OpenAPI 3.1 客户端生成流水线, 06: 最小租户生命周期、基础 RBAC 与导航菜单闭环

**Status:** ready-for-agent

- [ ] 从 Go `forge-core` 导出的 OpenAPI 3.1 规范自动生成 `@crane199709/sdk` 的 TypeScript 类型与请求客户端，并接入 Shell App 开发代理与 API Entry 转发到 Go `forge-gateway`
- [ ] 运营端与租户端 Shell App 完成新契约适配（`/iam/v1/**`、`/platform/v1/**`、`snake_case`、直出 JSON 与 RFC 9457 `user_tip` 错误展示），保持 OAuth2 PKCE + `localStorage` 跨标签页 Bearer Token 会话与自动刷新轮换
- [ ] 运营端可完成 Operator 登录、查看/创建/停用 Tenant；租户端可完成 Identity 登录、Tenant Switch 与按权限裁剪的侧边导航菜单渲染
- [ ] 针对真实运行的 Go `forge-gateway` 与 `forge-core` 跑通首个 Playwright 端到端主链路验证（双 Realm 登录隔离、租户创建与切换、停用后即时失效）
