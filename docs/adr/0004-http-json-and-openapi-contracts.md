# 对外与服务间内部接口统一采用 HTTP/JSON 与 OpenAPI 3.1，不引入 gRPC/Protobuf

Platform Core 与 Business Service 的对外业务接口及服务间 `/internal/` 内部接口统一使用 HTTP/JSON，并以 OpenAPI 3.1 强类型契约驱动接口定义与聚合文档，不引入 gRPC / Protobuf 工具链。系统跨服务通信以异步事件为主，同步 `/internal/` 调用仅覆盖少量管理与控制面通道（清单上报、运维查询、字段脱敏与参考数据查询），统一 HTTP/JSON 可直接复用既有前端契约与同一套网关/中间件体系。

## Considered Options

- 对外 HTTP/JSON、内部 `/internal/` 改用 gRPC / ConnectRPC：强类型序列化性能更好，但需要为极少数控制面接口额外维护 `.proto` 编译链、跨仓库契约分发与双协议观测。
- 全栈改用 ConnectRPC / Protobuf（含前端）：需要同步改造全部前端调用层与现有子应用 SDK，收益与成本不成比例。

## Consequences

- `forge-gateway` 只需代理 HTTP/JSON 与聚合各服务的 OpenAPI 文档，无需维护协议转码层。
- 后续需明确采用 OpenAPI Schema-first 还是 Go 强类型代码声明方式生成与校验契约。
