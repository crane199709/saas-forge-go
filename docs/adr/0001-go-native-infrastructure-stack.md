# 基础设施采用 Go 原生轻量栈：PostgreSQL 17、Redis 8、NATS JetStream 与 S3，移除 Nacos

后端基础依赖收敛为 PostgreSQL 17、Redis 8、NATS JetStream 与 S3 兼容对象存储，彻底移除 Nacos（注册与配置中心）和 RocketMQ 5。服务发现与路由交由静态配置或运行平台（Docker Compose / Kubernetes Service DNS）承担，配置采用文件与环境变量管理；异步事件、Outbox 投递、消费组、重放与死信改由 NATS JetStream 承载。

## Considered Options

- Kafka / Redpanda：吞吐与生态成熟，但本地开发与运维复杂度显著高于 NATS JetStream，而本平台跨服务事件规模以管理与业务协同为主。
- 无独立 MQ（基于 PostgreSQL 表队列或 Redis Streams）：组件最少，但跨服务事件扇出、消费组隔离、流重放与运维观测不如 JetStream 原生清晰。
- 保留 Nacos + RocketMQ 5：两者的 Go 客户端生态与运维心智负担均偏重，且在容器化/K8s 部署下 Nacos 注册中心属于冗余基础设施。

## Consequences

- 本地开发与生产部署减少 Nacos、RocketMQ NameServer/Broker/Proxy 多个重型进程。
- 动态配置变更不再依赖中心推送，服务配置变更通过环境变量/配置重载或滚动发布生效；运行时业务状态（租户状态、路由、权限版本等）仍走 PostgreSQL 与 Redis。
