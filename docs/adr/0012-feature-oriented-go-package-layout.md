# 服务代码按业务功能包垂直内聚，跨功能包仅经导出 Service 接口协作

各 Go 服务（`forge-core`、`demo-service` 及外部 Business Service）在 `internal/<feature>/` 下按业务领域垂直组织代码，同一功能包内聚该领域的 HTTP handler、service、store 与 `sqlc` 查询，不按技术层横向拆分为全局 `handler/`、`service/`、`repository/` 目录。跨功能包协作必须经由对方导出的 `Service`（或窄接口），禁止跨包直接访问对方数据表或 store；依赖边界通过 Go 编译器（禁止循环依赖）与 `golangci-lint`（`depguard`）共同强制。

## Considered Options

- 按技术层横向分层（`internal/handler/`、`internal/service/`、`internal/store/`）：看似整齐，但所有业务域堆在少数大包内，极易产生跨领域表直连和包膨胀，违背 Go 按内聚包划分边界的惯用法。
- 照搬 Java 仓库的 `internal/<feature>/{controller,service,mapper,model}` 四层子目录：在 Go 中引入过多细碎子包和导入循环风险，且强迫将本可私有隐藏的实现细节导出。

## Consequences

- 功能域边界清晰，新增或删除一个业务能力主要局限在单一 `internal/<feature>/` 目录内。
- 每个功能包仅向其他功能包暴露最小化业务方法与领域值对象，对外 HTTP DTO 留在 handler 侧，不泄漏数据库模型。
