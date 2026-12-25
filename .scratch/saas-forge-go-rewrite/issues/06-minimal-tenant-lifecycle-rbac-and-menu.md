# 06: 最小租户生命周期、基础 RBAC 与导航菜单闭环

**What to build:** 在 `forge-core` 打通平台运营侧创建与停用 Tenant、进程内核心 Provisioning（创建初始 Owner 与 Tenant Admin）、基础 Role 与 Permission Code 授权、以及按当前权限裁剪输出 Menu 与 Shell Page 的核心业务闭环，验证权限或租户状态变更经网关即时生效。

**Blocked by:** 05: forge-core 双 Realm OAuth2.1 + PKCE 认证与 Refresh 轮换

**Status:** ready-for-agent

- [ ] Platform Realm 预置不可删除、不可修改且始终保留至少一位正常持有者的 Super Admin Role；Operator 可创建 Tenant 并通过进程内核心 Provisioning 初始化默认 Tenant Admin Role 与初始 Owner Membership
- [ ] Operator 可停用与恢复 Tenant，状态变更同步刷新 Redis 租户状态使该 Tenant 已有会话在网关侧立即失效
- [ ] Tenant Realm 支持基础 Role 维护、Permission Code 绑定与授予 Membership；Role 变更或停用 Membership 时递增 Redis `Membership version` 并触发网关即时失效
- [ ] 提供按当前会话有效 Permission Code 裁剪后的 Menu 与 Shell Page 导航查询接口（遵循 Menu 本身非授权单位原则），所有业务接口遵循 `/iam/v1/**` 与 `/platform/v1/**` REST 契约与 `snake_case` 规范
- [ ] `forge-core` 导出完整的阶段性 OpenAPI 3.1 规范，并通过真实容器集成测试验证跨租户 RLS 隔离、创建租户即登录、权限变更即时失效与导航裁剪
