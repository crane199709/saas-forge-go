# 10: 自研 ABAC 数据权限双执行器与角色策略管理

**What to build:** 在 Forge SDK 中交付自研 ABAC JSON 表达式树的显式参数化 SQL 谓词编译器与内存单对象求值器，确保列表查询过滤与单对象读写校验结果严格一致，并在 `forge-core` 与租户端完成 Role 绑定 Permission Code、Data Policy 及常用 Data Scope 预设的全闭环管理。

**Blocked by:** 09: 组织架构（Membership、Bulk Invitation、Owner 转让、ltree 部门、岗位与扩展属性）

**Status:** ready-for-agent

- [ ] Forge SDK 定义结构化 ABAC JSON 表达式树模型，支持主体属性（当前 Membership、主/兼任 Department 与 `ltree` 下级部门、Position、Extended Attribute）、资源属性与环境属性组合条件，以及常用 Data Scope 预设（本人、本部门、本部门及下级、全部）
- [ ] Forge SDK 提供显式 SQL 谓词编译器，按 Data Resource 声明的列白名单输出安全参数化的 `WHERE` 片段与绑定参数（杜绝列注入与黑盒 SQL 拦截），同时提供内存单对象求值器
- [ ] 双执行器等价矩阵测试在真实 PostgreSQL 17（含 `ltree` 部门层级）中运行：对同一组策略树与样本数据集，SQL 过滤返回的行集合与内存求值判定为真的集合完全一致
- [ ] `forge-core` 支持按 Data Resource 校验并持久化挂在 Role 上的 Data Policy，并与 Redis 权限快照缓存联动，策略变更立即递增受影响成员的 `Membership version`
- [ ] 租户端角色与数据策略配置页面完成新契约适配并通过真实容器集成测试
