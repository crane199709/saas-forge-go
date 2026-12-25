# 同仓分离 sdk/go.mod 与平台服务模块，按包裁剪能力并配独立 CLI 脚手架

`saas-forge-go` 在单一仓库内将 Forge SDK 维护为独立的 Go Module（`sdk/go.mod`），并将依赖 `testcontainers-go` 与基础设施客户端的集成测试夹具拆分为独立测试工具模块（`sdk/testkit/go.mod`），与平台服务模块（`forge-gateway`、`forge-core`、`examples/demo-service`、`tests/integration`）通过根目录 `go.work` 联动开发。运行期 SDK 内部按领域能力拆分子包，不再划分“核心 / 扩展”两套独立模块坐标；Go 编译器仅编译被导入的子包，未引入 S3、Excel 等扩展包的 Business Service 不会承担对应运行与初始化负担。外部 Business Service 通过独立 Go CLI 脚手架生成。

## Considered Options

- 全仓单一 `go.mod`：结构最简单，但外部 Business Service `go get` SDK 时会将 `forge-core` 与 `forge-gateway` 的依赖一并引入 `go.sum`。
- 将 SDK 拆为独立 Git 仓库：依赖边界最彻底，但平台演进期的跨仓联调与版本发布摩擦过大。
- 延续 Java 版拆为 `sdk` 与 `sdk-extensions` 两个独立模块：在 Go 中包级按需导入已天然隔离编译与初始化，双模块只会增加版本协同成本。
- 将 `sdk/testkit` 留在 `sdk/go.mod` 内：会迫使所有引入运行期 `sdk` 的外部 Business Service 在 `go.mod` / SBOM 中继承 `testcontainers-go` 及 Docker/Moby 传递依赖树；将 `sdk/testkit` 独立为子模块可彻底隔离测试容器依赖，同时保持运行期 `sdk` 精简干净。

## Consequences

- 外部 Business Service 仅引入干净的 `sdk` 模块路径即可升级，不受平台内部依赖变动与测试容器传递依赖污染；需要容器集成测试夹具的服务可按需显式引入 `sdk/testkit`。
- 跨 `sdk` 与 `sdk/testkit` 的容器集成测试统一归置在根模块 `tests/integration/`，确保 `sdk` 与 `sdk/testkit` 均可在 `GOWORK=off` 下独立构建与校验。
- 发版时需为子模块打带前缀的版本 tag（如 `sdk/v0.1.0`、`sdk/testkit/v0.1.0`）。
