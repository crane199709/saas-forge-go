# 16: 日常协作（Notification、Announcement、Todo 与 Workbench）

**What to build:** 端到端交付面向 Membership 与 Operator 的日常协作中心：Business Service 经 Outbox/JetStream 投递 Notification 与维护 Todo 索引的 SDK 能力、`forge-core` 站内通知已读管理、双端 Announcement 发布与撤回，以及租户端只读聚合 Workbench 页面。

**Blocked by:** 13: Outbox + NATS JetStream、消费幂等、Dead Event、审计与 /internal/v1/ops/* 运维聚合

**Status:** ready-for-agent

- [ ] Forge SDK 提供经本地事务 Outbox 发出 Notification 与创建/关闭 Todo 索引的事件发布辅助能力，保证业务动作与待办/通知最终一致
- [ ] `forge-core` 消费事件落地单个 Membership 的 Notification（支持分页查询、未读计数与标记已读）与指向业务 Sub-App 入口的 Todo 索引（非工作流引擎）
- [ ] 支持 Operator 发布面向全平台或指定 Tenant 的 Announcement 以及 Tenant Admin 发布本 Tenant 公告，均支持撤回
- [ ] 租户端 Shell App 完成只读聚合 Workbench 首页（汇总未读 Notification、待办 Todo 与有效 Announcement）及公告/通知管理页面适配，并通过真实容器端到端集成测试
