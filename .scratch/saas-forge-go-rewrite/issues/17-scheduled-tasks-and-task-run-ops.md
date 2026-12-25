# 17: 定时任务调度（Global Task / Tenant Task）与 Task Run 运维聚合

**What to build:** 在 Forge SDK 中交付基于 `robfig/cron` 与 Redis 分布式锁的声明式定时任务调度器，支持多实例防重的 Global Task 与按租户上下文失败隔离并发执行的 Tenant Task，将最近 Task Run 留存服务侧 Redis 并通过 `/internal/v1/ops/*` 暴露给平台运营端统一查询与手动触发。

**Blocked by:** 13: Outbox + NATS JetStream、消费幂等、Dead Event、审计与 /internal/v1/ops/* 运维聚合

**Status:** ready-for-agent

- [ ] Forge SDK 支持声明 Global Task（不绑定租户，多实例同一时刻经 Redis 分布式锁仅由单实例执行）与 Tenant Task（每次触发自动拉取处于试用或正常状态的 Tenant 列表，在独立租户上下文与 goroutine 中隔离执行，单个租户失败不影响其余租户）
- [ ] 实际触发（含定时触发与手动触发）写入服务侧 Redis Task Run 历史记录（未抢到锁跳过的不记为 Task Run）
- [ ] 各服务通过受运维令牌保护的 `/internal/v1/ops/*` 暴露任务列表、最近 Task Run 查询与手动触发端点；`forge-core` 聚合查询并在触发时留存 Audit Event
- [ ] 运营端定时任务运维页面完成新契约适配，并经真实 Redis/PostgreSQL 容器测试验证多实例抢锁互斥、租户失败隔离与手动触发审计
