# 以静态配置文件、平台 DNS 与热重载替代 Nacos 路由及内部寻址

移除 Nacos 后，`forge-gateway` 的服务前缀路由、上游基地址与匿名接口白名单，以及 `forge-core` 调用各 Business Service `/internal/ops/*` 所需的内部地址与独立运维令牌，统一由声明式配置文件与环境变量管理，并支持配置热重载（文件监听 / `SIGHUP`）。上游地址在本地指向 Docker Compose 服务名或回环端口，在生产指向 Kubernetes Service DNS，由运行平台承担实例发现与负载均衡。

## Considered Options

- 由 `forge-core` 数据库托管动态路由并经 NATS/Redis 推送网关：新增服务无需改网关配置，但引入 `forge-gateway` 对 `forge-core` 的启动顺序耦合与控制面推送复杂度。
- 引入 Consul / etcd 替代 Nacos：重新引入独立的分布式注册配置中心运维面。

## Consequences

- `forge-gateway` 与 `forge-core` 彼此无启动死锁，配置天然契合 GitOps（K8s ConfigMap / Secret）。
- 所有上游与内部回调地址均由运维侧受控配置，杜绝业务服务自报地址带来的 SSRF 风险。
- 新增 Business Service 时需在网关与 `forge-core` 的运维配置中同步登记其前缀、上游地址与运维令牌。
