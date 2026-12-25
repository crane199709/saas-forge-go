# AGENTS.md

本工程是 SaaS Forge 平台的 Sub-App `__APP_CODE__`（平台版本 __PLATFORM_VERSION__）：构建产物 `dist/remoteEntry.js` 由租户 Shell 经 Module Federation 加载，路由挂在 `/apps/__APP_CODE__` 下。

## 规则摘要

- 新增或调整页面前读 [Sub-App 页面规范](docs/standards/sub-app.md)，按页面简报、功能实现、设计走查三步完成；走查必须逐张查看截图。
- 列表页用 `PageHeader` → `PageToolbar` → `ListPage` 原型；空值显示 `—`，时间用 `formatDateTime`。
- 样式只用 `--forge-*` token 与 Element Plus 的 `--el-*` 变量，不写间距、字号、圆角和颜色字面量。
- 主题由 Shell 或 kit 开发宿主统一提供；Sub-App 只读 Theme Token，不调用 `applyTheme`、不写文档根节点、不复制色板。配色与升级时机见 [规范「统一浅色主题」](docs/standards/sub-app.md#统一浅色主题)。升级操作见下文「主题升级」。
- 隔离约定：只在 `src/sub-app.ts` 导出相对路由；不创建 Vue 应用、Router、Pinia、i18n 实例；`<style>` 用 `scoped`；共享依赖只从根入口导入；接口经 `useTenantClient()` 调用，不读写 Shell 的 `forge.*` 会话存储。
- 配套 Business Service 基于 Go 1.27 与 Forge SDK（按能力按需导入子包）构建，受 `golangci-lint`（`depguard`）与 `sqlc verify` 守卫；对外接口由 `chi` + `huma` 导出 OpenAPI 3.1 规范，前端通过 `@crane199709/sdk` 的 OpenAPI 3.1 生成流水线生成强类型客户端与 RFC 9457 Problem Details 错误解析，禁止手写接口 DTO。
- AI 使用、配置发布与回滚入口按配套 Manifest 的 `use`、`publish`、`rollback` 权限分别展示，Sub-App 与权限受 Plan Feature Pack 限制；完整约定见 [规范「权限动作」](docs/standards/sub-app.md#权限动作)。
- 配套后端启用 S3 存储治理能力时，`Storage Purpose` 保留期由服务声明；删除先失效并保留宽限期，期间仍占容量，前端按服务端结果展示。引用检查器须显式声明覆盖用途、包含逻辑删除的业务行并保留租户隔离（`FORCE RLS` + `TenantTx`）。
- 敏感字段展示按 [规范「敏感字段展示」](docs/standards/sub-app.md#敏感字段展示) 消费服务端结果，页面不重算掩码；原文查看使用专用授权操作；预览失败不回显原样例，字段脱敏失败的导出任务没有结果文件；后端脱敏运行时的 Platform Core 地址和 Service Credential 不注入前端。
- 视觉用例放 `e2e/visual/`：在 `localStorage` 预置假会话，用 `page.route` mock 接口，覆盖接近真实长度的数据、空值与空列表。

## 平台版本升级

升级时先读平台 [CHANGELOG.md](https://github.com/crane199709/saas-forge-go/blob/main/CHANGELOG.md)，按同版本参考工程合并 `@crane199709/sdk`、`@crane199709/ui`、`@crane199709/sub-app-kit` 三包、配置和规范差异，保留业务源码、路由与自定义项；业务版本和 Resource Manifest 版本分别维护。

## 主题升级

1. 已部署的 Sub-App 读取 Shell 当前主题；升级 Shell 后，检查页面的按钮、文字和中性色是否跟随宿主。
2. 独立开发时，将 SDK、UI 与 kit 对齐到配套 Shell 的同一平台版本，共享依赖保留对应精确版本；执行 `pnpm install`、`pnpm build`，再以 `pnpm dev` 验证开发宿主。
3. 用同版本 kit 生成临时工程，从中复制 `docs/standards/sub-app.md` 并合入 `AGENTS.md` 的新说明；不要覆盖现有业务代码。写死的颜色需自行改为已有 token，静态 favicon 随默认品牌主色同步；不会自动重新生成或发布已有工程。

## 接入联调

- 默认页面的相对路由为 `home`，配套后端 Manifest 菜单使用 `"app": "__APP_CODE__"`、`"path": "home"`；已有工程按自身路由核对，不机械改写。
- 在 `vite.config.ts` 中按环境配置 `gateway` 与 `shellOrigins`。独立开发宿主的真实登录要求 Platform Core（IAM）tenant 回调地址与宿主同源；Shell 加载时则配置 Shell 的回调源。

## 命令

- `pnpm dev`：独立开发宿主 `http://localhost:__PORT__`，经代理访问本地网关
- `pnpm start:__APP_CODE__`：构建后在 `http://127.0.0.1:__PORT__` 预览，供租户 Shell 加载 `remoteEntry.js`；源码修改后重新执行
- `pnpm lint`：隔离约定检查
- `pnpm lint:style`：样式 token 检查
- `pnpm typecheck`：类型检查
- `pnpm format`：按平台统一的 Prettier 规则格式化；`pnpm format:check` 只检查，提交前须通过
- `pnpm build`：依次执行 lint、lint:style、类型检查，产出 `dist/remoteEntry.js`
- `pnpm test:visual`：视觉回归，与 `e2e/visual/__screenshots__/` 的基线比对
- `pnpm test:visual:update`：生成或更新基线截图，逐张查看后与代码一同提交

## 规范

- [docs/standards/sub-app.md](docs/standards/sub-app.md)：页面流程、原型、组件、交互、样式与走查清单。文件随平台版本复制，不在本工程修改；平台升级时按 CHANGELOG 重新复制。
