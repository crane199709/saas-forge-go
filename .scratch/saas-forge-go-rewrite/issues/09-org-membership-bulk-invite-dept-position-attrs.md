# 09: 组织架构（Membership、Bulk Invitation、Owner 转让、ltree 部门、岗位与扩展属性）

**What to build:** 端到端交付租户内完整的组织与人员管理能力，包括 Membership 维护、逐条独立成败的 Bulk Invitation、不可删除的唯一 Owner 转让、基于 PostgreSQL `ltree` 的多级 Department（含主部门与兼任部门）、Position 与自定义 Extended Attribute，并同步适配租户端组织管理页面。

**Blocked by:** 06: 最小租户生命周期、基础 RBAC 与导航菜单闭环

**Status:** ready-for-agent

- [ ] Tenant Admin 可维护本 Tenant 内 Membership 状态与资料，停用或变更立即刷新 Redis `Membership version`；每个 Tenant 始终存在且仅存在唯一不可删除的 Owner，支持合规转让
- [ ] 支持 Bulk Invitation：一次提交多个联系方式，逐条独立处理并返回每条成功或失败明细，互不影响
- [ ] 基于 PostgreSQL `ltree` 实现多级 Department 树（增删改、层级移动与祖先/后代高效查询），支持为每个 Membership 维护一个主部门与多个兼任部门
- [ ] 支持本 Tenant 内 Position 维护及自定义 Extended Attribute 定义与成员赋值，供后续 ABAC 主体属性消费
- [ ] 全部组织表遵循标准审计列、逻辑删除、`WHERE NOT deleted` 部分唯一索引与 `FORCE RLS` 租户隔离
- [ ] 租户端成员、批量邀请、部门、岗位与扩展属性页面基于生成的 OpenAPI 客户端完成适配并通过真实容器集成测试
