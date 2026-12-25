# HTTP 层采用 chi + huma（Code-first OpenAPI 3.1），采用原生 REST + 扩展 RFC 9457 错误契约

后端 HTTP 路由采用标准 `net/http` 兼容的 `chi`，接口注册、输入校验与文档生成采用 `huma`，以 Go 强类型结构体作为单一事实源自动产出 OpenAPI 3.1 规范供 `forge-gateway` 聚合。对外接口统一采用 `/<service_prefix>/v1/<plural-kebab-resources>`（服务间内部通道统一 `/internal/v1/**` 并由网关阻断外部访问），JSON 字段与 Query 参数统一使用 `snake_case`。响应体不再套全局 `Response Envelope`：成功直接返回资源 JSON（列表统一返回 `{items, page: {number, size, total, has_more}}`，删除返回 `204 No Content`）；失败统一返回扩展的 RFC 9457 Problem Details（`application/problem+json`，携带 `status`、`title`、`detail` 及扩展字段 `code` 点分错误码、`user_tip` 国际化提示、`trace_id`、`errors` 校验明细）；所有响应（含 `204`）均在响应头携带 `X-Trace-Id`。

## Considered Options

- 全局 `Response Envelope`（成功与失败一律包 `{code, data, error_message, user_tip, trace_id, meta, errors}` 且禁止 204）：前端可用单一外层解包，但违背 `huma` 与 OpenAPI 3.1 原生习惯，导致每个接口的 OpenAPI Schema 与生成的 TypeScript 类型多出一层泛型壳。
- OpenAPI Schema-first（手写 YAML + `oapi-codegen` / `ogen`）：契约绝对先于实现，但平台与业务服务迭代期维护大段 YAML 并反复代码生成的摩擦高于 Code-first。
- `gin` / `echo` + `swag` 注释：注释易与代码漂移，且对 OpenAPI 3.1 强类型支持不足。

## Consequences

- OpenAPI 3.1 规范与生成的 TypeScript 客户端类型简洁无壳，`huma` 可零魔改直接产出标准 Problem Details。
- 迁入的 `frontend/` 需同步切换至新 REST 路径、`snake_case` 字段、直出响应体与 Problem Details 错误解析。
- `/oauth2/*`、OIDC Discovery、JWKS 与健康检查端点维持各自协议标准格式。
