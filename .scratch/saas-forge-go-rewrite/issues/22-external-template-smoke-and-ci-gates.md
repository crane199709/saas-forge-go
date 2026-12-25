# 22: 仓库外模板冒烟验证与 CI 全量质量门禁

**What to build:** 落地覆盖后端、前端、契约同步、真实主链路 E2E 与仓库外脚手架消费的全量自动化验证与 CI 质量门禁，验证外部团队通过 `forge-cli` 与 `sub-app-kit` 从零生成的独立 Business Service 和 Sub-App 能够无摩擦构建、通过全部检查并接入 Platform Core 主链路。

**Blocked by:** 21: forge-cli 业务服务脚手架与接入规范文档

**Status:** ready-for-agent

- [ ] 建立分层自动化验证脚本与 CI 工作流：覆盖 Go `go test -race ./...`、`testcontainers-go` 集成测试、`golangci-lint`（含 `depguard`）、`sqlc verify`、OpenAPI 3.1 → 前端 TypeScript 生成漂移检查与 Permission Catalog 一致性校验
- [ ] 建立前端 CI 工作流：覆盖类型检查、单元测试、格式与样式检查、构建、mock 浏览器回归与独立容器环境下的全量 Playwright Main Flow E2E
- [ ] 建立仓库外模板冒烟验收流程：在临时外部目录使用 `forge-cli` 与 `sub-app-kit` 生成全新 Business Service 与 Sub-App，消费已打包/发布的 SDK 完成独立编译、测试、上报 Resource Manifest 并通过 `forge-gateway` 接入运行中的 Platform Core 验证主链路通过
- [ ] CI 支持按变更路径智能触发重检查与全量发版校验，且全部工作流在基线分支运行全绿
