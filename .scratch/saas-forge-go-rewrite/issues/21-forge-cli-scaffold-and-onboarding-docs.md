# 21: forge-cli 业务服务脚手架与接入规范文档

**What to build:** 交付面向独立仓库业务团队的 Go CLI 脚手架 `forge-cli` 以及配套的业务服务接入规范文档，使开发者能够一键生成符合全部编码规范、目录结构、Forge SDK 接入、数据库迁移与质量门禁的新 Business Service 工程，为后续将 `ai-service`、`lowcode-service` 等外部业务服务迁移至 Go 做好准备。

**Blocked by:** 20: 示例业务服务 demo-service、demo-sub-app 与全量 Playwright Main Flow E2E

**Status:** ready-for-agent

- [ ] `forge-cli` 可根据服务名、`Service Prefix` 与 Go module 路径生成完整的独立 Business Service 工程骨架，仅引入干净的 Forge SDK 模块、内置按功能包垂直组织的示例接口、`goose` 迁移模板（含 `FORCE RLS` 与中文注释规范）、`sqlc` 配置、`golangci-lint`（含 `depguard`）配置与 `testcontainers-go` 示例测试
- [ ] 生成工程内置 OpenAPI 3.1 导出命令与与前端 `sub-app-kit` 联动的契约说明，不携带任何平台核心实现依赖或硬编码密钥默认值
- [ ] 交付面向仓库外团队的完整业务服务接入指南、平台侧接入清单、编码规范文档（随脚手架分发）与版本发布说明，并与当前仓库规范保持一致
