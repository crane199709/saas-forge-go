# 11: Plan、Feature Pack、Quota、App Registry 与 Navigation Layout

**What to build:** 端到端交付多租户商业化与微前端目录治理能力，包括 Plan（由 Feature Pack 与 Quota 组成）配置与租户分配、按 Plan 实时裁剪可用 Permission Code 与 Sub-App、配额上限校验、App Registry 多环境入口目录管理，以及运营端与租户端的 Navigation Layout 编排。

**Blocked by:** 06: 最小租户生命周期、基础 RBAC 与导航菜单闭环

**Status:** ready-for-agent

- [ ] Operator 可维护 Plan、Feature Pack 与 Quota 并绑定至 Tenant；Tenant 侧授权 Role 与获取导航菜单时，可用 Permission Code 与 Sub-App 严格受该 Tenant 当前 Plan 约束
- [ ] 配额校验生效（如成员数等核心 Quota 达到上限时拒绝新增并返回标准 RFC 9457 错误码）
- [ ] Operator 可在 App Registry 中登记各 Sub-App 的编码、多环境入口地址与版本，租户 Shell 按当前环境、Tenant Plan 与成员权限解析可加载的 Sub-App 列表
- [ ] Operator 与 Tenant Admin 可分别配置对应 Shell App 的 Navigation Layout（仅决定 Menu 与 Shell Page 的排列分组位置，不改变权限可见性）
- [ ] 运营端套餐、应用注册表与双端导航布局页面基于生成客户端完成适配并通过真实容器集成测试
