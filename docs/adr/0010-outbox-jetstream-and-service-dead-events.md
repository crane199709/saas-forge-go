# 跨服务事件采用本地 Outbox + NATS JetStream + 消费端幂等表与服务侧死信表

跨服务异步事件沿用最终一致架构，不引入分布式事务框架：写操作在同一 PostgreSQL 本地事务中写入业务数据与 `forge_outbox` 表，由 SDK 后台投递器发布至 NATS JetStream；消费端通过 `forge_consumed_message` 表做幂等去重，消费重试耗尽后的消息落入消费服务本地的 `forge_dead_event` 表，由 Operator 经 `forge-core` 聚合各服务 `/internal/ops/*` 端点进行查询、审计与原地重放。

## Considered Options

- 取消服务侧 `forge_dead_event` 表，改用 NATS JetStream 原生 Advisory / Dead Letter Stream：减少一张服务表，但在 NATS 不可用时无法排查死信，且按服务权限隔离、结构化检索与带业务上下文的重放需要额外桥接。
- 去掉 `forge_outbox` 直接在业务代码中同步发布 NATS：无法保证数据库提交与事件发布的原子性，存在“库已写但消息丢”或“消息发了但事务回滚”的一致性漏洞。

## Consequences

- NATS JetStream 承担高可靠传输、消费组与流缓冲，但业务一致性与死信运维状态完全锚定在各服务 PostgreSQL 中。
- 业务表与 SDK 基础设施表（`forge_outbox`、`forge_consumed_message`、`forge_dead_event`）共存于同一服务 schema，支持单事务提交。
