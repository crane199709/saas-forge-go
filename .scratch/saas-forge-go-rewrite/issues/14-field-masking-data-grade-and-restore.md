# 14: 数据安全（Data Grade、Masking Rule、Field Masking）与逻辑删除 Restore

**What to build:** 端到端交付敏感字段分级脱敏与逻辑删除资源恢复能力，包括平台预置与 Tenant 可覆盖的 Data Grade 与 Masking Rule、SDK 覆盖日志/导出/指定在线接口的不可还原 Field Masking，以及面向逻辑删除资源的受控 Restore 通用机制。

**Blocked by:** 12: Service Credential、Resource Manifest 上报与 Permission Catalog

**Status:** ready-for-agent

- [ ] 平台预置基础 Data Grade 与不可还原 Masking Rule，`forge-core` 支持结合各服务 Resource Manifest 声明的 Sensitive Field 管理默认策略，并允许 Tenant 在策略范围内覆盖展示脱敏规则
- [ ] Forge SDK 提供面向日志输出、数据导出与声明式在线接口的统一 Field Masking 能力（经 `/internal/v1/field-masking/**` 拉取并缓存生效规则），确保任何路径均不泄露出脱敏原值，也不提供可逆还原接口
- [ ] 确立并验证面向逻辑删除资源的受控 Restore 能力：恢复后重新对常规查询可见，并发冲突或与现存有效记录触发 `WHERE NOT deleted` 部分唯一索引冲突时返回清晰 RFC 9457 业务错误码（不建集中回收站、不提供物理删除）
- [ ] 运营端与租户端脱敏规则配置页完成适配，并通过真实容器集成测试验证租户覆盖生效、日志/接口脱敏与 Restore 唯一冲突处理
