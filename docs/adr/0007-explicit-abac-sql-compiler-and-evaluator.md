# 保留自研 ABAC JSON 表达式树与双执行器，在 Go 中改为显式参数化 SQL 编译

功能权限沿用 RBAC（Role 绑定 Permission Code），数据权限沿用自研结构化 JSON 表达式树与 PostgreSQL `ltree` 部门层级，并在 SDK 中提供同一棵树的两个执行器：SQL 谓词编译器（用于列表查询过滤）与内存求值器（用于单对象校验），由一致性测试保证两者语义严格等价。与 Java 版通过 ORM 拦截器隐式改写 SQL 不同，Go SDK 提供显式编译接口返回参数化 `WHERE` 片段与绑定参数，由业务列表查询显式接入。

## Considered Options

- 通用策略引擎（Casbin / OPA / Cedar）：擅长单对象判定，难以稳定编译为带索引友好的 PostgreSQL SQL 列表过滤谓词。
- 退化为仅支持预设 `Data Scope`（本人 / 本部门 / 本部门及下级）：无法表达基于岗位、扩展属性与资源字段组合的细粒度数据策略。

## Consequences

- 彻底消除黑盒 SQL 拦截器带来的调试困难与意外改写风险，且参数化输出杜绝 SQL 注入。
- 业务服务的受控列表查询需显式调用 SDK ABAC 编译器并传入对应 Data Resource 声明的列映射。
