# 13: Outbox + NATS JetStream、消费幂等、Dead Event、审计与 /internal/v1/ops/* 运维聚合

**What to build:** 交付全平台跨服务最终一致性、死信治理、租户全生命周期广播与操作审计体系：SDK 提供事务 Outbox + JetStream 投递、消费幂等去重、服务侧 Dead Event 落表、Audit Event 上报与独立令牌 `/internal/v1/ops/*` 端点；`forge-core` 补齐租户全生命周期流转（含 Cooling-off Period 到期清理广播）、审计日志查询与跨服务死信聚合查看和原地重放。

**Blocked by:** 06: 最小租户生命周期、基础 RBAC 与导航菜单闭环, 12: Service Credential、Resource Manifest 上报与 Permission Catalog

**Status:** ready-for-agent

- [ ] Forge SDK 提供与业务表同事务写入的 `forge_outbox` 表及后台 JetStream 投递器，保证业务事务提交则事件终将投递；消费端经 `forge_consumed_message` 幂等去重，重试耗尽的消息落入消费服务本地 `forge_dead_event` 表
- [ ] Forge SDK 在各服务暴露受独立运维令牌保护的 `/internal/v1/ops/*` 端点，支持查询本服务 Dead Event 与原地重放（漏配运维令牌时启动失败）
- [ ] `forge-core` 补齐 Tenant Lifecycle 全状态流转（待开通、试用、正常、停用、过期、归档、删除）与 Cooling-off Period（删除冷静期内可撤回，期满后经 Outbox/JetStream 广播各服务逻辑删除该 Tenant 数据）
- [ ] 实现 Audit Event 采集与查询，记录关键登录、权限、租户与运维操作的“谁在哪个租户对什么做了什么、结果如何”，并支持服务异步上报
- [ ] `forge-core` 依据运维配置的上游内部地址与令牌聚合查询各服务的 Dead Event 并发起带审计的重放；单个业务服务不可达时仅将该服务标记不可用而不影响其他服务
- [ ] 运营端审计日志与死信运维页面完成适配，并经真实 PostgreSQL + NATS JetStream 容器测试验证事务提交/回滚一致性、重复投递幂等、死信落库、重放成功与冷静期清理广播
