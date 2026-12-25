# 01: 仓库骨架、本地基础设施与质量门禁基线

**What to build:** 搭建 `saas-forge-go` 的 Go 1.27 多模块工作区（独立的 Forge SDK 模块与平台服务模块）、仅含 PostgreSQL 17、Redis 8、NATS JetStream 与 S3 兼容对象存储的本地容器编排环境，以及静态检查、SQL 校验与共享测试容器底座，让开发者拿到仓库即可一键拉起依赖并运行基础质量门禁。

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] 根目录多模块工作区可独立编译并联动平台服务与独立 Forge SDK 模块，且 SDK 模块依赖树不含平台核心服务间接依赖
- [ ] 本地容器编排仅启动 PostgreSQL 17、Redis 8、NATS JetStream 与 S3，不包含 Nacos 与 RocketMQ，并自动完成核心与示例服务的独立 schema、非超级用户且无 `BYPASSRLS` 的迁移账号与运行账号、基础流与存储桶初始化
- [ ] 静态检查与契约工具链就绪：可运行 `golangci-lint`（含包依赖方向 `depguard` 规则）、`sqlc verify` 与 `go test -race ./...`
- [ ] 提供基于 `testcontainers-go` 的共享容器测试基础设施，支持不同测试包或用例以独立数据库/schema 或前缀隔离执行
- [ ] 一键本地基线验证（静态检查与空容器连通性集成测试）全部通过
