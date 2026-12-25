# 浏览器会话保持 OAuth2 PKCE + Bearer Token，前端客户端由 OpenAPI 3.1 自动生成

浏览器端沿用 OAuth2 授权码 + PKCE 流程，由 Shell App 在 `localStorage` 中维护跨标签页共享会话并通过 `Authorization: Bearer` 携带短期 Access Token（约 15 分钟），结合 Refresh Token 轮换与网关侧基于 Redis 的 `Membership version` 即时失效保障安全，不改造成网关 BFF Cookie 模式。同步改造迁入的 Vue 3 + Module Federation 前端时，`@crane199709/sdk` 的接口类型与请求客户端由 Go `huma` 导出的 OpenAPI 3.1 规范自动生成（`openapi-typescript` + `openapi-fetch`），消除手写接口 DTO。

## Considered Options

- 改为 `forge-gateway` BFF 模式（`HttpOnly; SameSite=Lax` Cookie 承载会话）：可彻底避免浏览器 JS 接触 Refresh Token，但需重写前端与微应用认证状态机、并在网关引入回调换票与 CSRF 防护，改造复杂度高于当前阶段收益；后续若有合规要求可在网关层增量增加 BFF 通道。
- 前端继续手写 Axios/Fetch 请求函数与 TypeScript 接口定义：在重写全部接口为 `snake_case` 与原生 REST 契约的过程中极易出现前后端字段漂移。

## Consequences

- 浏览器 Shell、动态加载的 Sub-App 与外部 CLI/服务调用共用同一套 Bearer Token 认证机制。
- Go 后端 `huma` 成为跨前后端的单一契约事实源，后端字段或路径变更会在前端 `pnpm typecheck` 阶段立即暴露。
