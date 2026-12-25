# 20: 示例业务服务 demo-service、demo-sub-app 与全量 Playwright Main Flow E2E

**What to build:** 端到端交付 Go 版示例业务服务 `demo-service`（订单业务完整组合消费 Forge SDK 全部核心与扩展能力）及同步适配 OpenAPI 新契约的 `demo-sub-app`（由租户 Shell 通过 Module Federation 动态加载），并在独立容器环境中跑通完整 Playwright Main Flow E2E 回归验证。

**Blocked by:** 07: 前端 Shell 主链路适配与首个端到端登录验证, 08: 账号安全增强（TOTP MFA、Recovery Code、MFA Requirement 与 Tenant IP Allowlist）, 10: 自研 ABAC 数据权限双执行器与角色策略管理, 11: Plan、Feature Pack、Quota、App Registry 与 Navigation Layout, 16: 日常协作（Notification、Announcement、Todo 与 Workbench）, 19: 异步 Excel 导入导出（Import Template、校验确认、Error Report、Import Rollback 与 Export Task）

**Status:** ready-for-agent

- [ ] Go 版 `demo-service` 按功能包垂直内聚实现订单业务，完整组合使用 `TenantTx` RLS、ABAC 数据权限（SQL 编译 + 内存求值）、Resource Manifest 上报、Service Credential、Business Number、参考数据、Field Masking、S3 附件与 File Retention、异步 Excel 导入导出与 Import Rollback、Notification/Todo、Global/Tenant Task、Dead Event 运维与逻辑删除 Restore
- [ ] `demo-service` 接入 `forge-gateway`（`/demo/v1/**`）并聚合进统一 OpenAPI 3.1 文档；前端基于生成客户端完成 `demo-sub-app` 适配，经 App Registry 在租户 Shell 中以 Module Federation 正常加载并共用会话与 Theme Token
- [ ] 独立容器环境下的全量 Playwright Main Flow E2E 全部通过：涵盖双 Realm 隔离、登录/MFA/切换租户、双租户数据隔离、功能与 ABAC 数据权限、Membership version 即时失效、订单附件/导入导出/通知待办与子应用加载
- [ ] 前端视觉回归基线（Visual Baseline）与无障碍/样式检查更新并通过
