# 15: 参考数据（Dictionary、变更历史、Parameter）与 Business Number

**What to build:** 端到端交付全平台参考数据与业务单据编号能力：基于 Resource Manifest 的 Dictionary 与允许租户覆盖且记录变更快照的 Extensible Dictionary、可按取值范围覆盖的 Parameter，以及按 Numbering Rule 与全平台统一 Business Time Zone 并发安全生成连续不跳号 Business Number 的 SDK 能力。

**Blocked by:** 12: Service Credential、Resource Manifest 上报与 Permission Catalog

**Status:** ready-for-agent

- [ ] `forge-core` 基于各服务上报的 Resource Manifest 管理单层 Dictionary（区分只读字典与 Extensible Dictionary）及带类型、默认值与校验范围的 Parameter
- [ ] Tenant Admin 可对 Extensible Dictionary 新增自定义 Dictionary Item、停用内置项、调整排序与显示名，每次覆盖变更留存 Dictionary Change History 快照以支持查看历史与对比差异；可对允许修改的 Parameter 在范围内覆盖取值
- [ ] Forge SDK 提供获取当前租户生效字典与参数的客户端（经 `/internal/v1/reference-data/**` 并带版本缓存），以及按 Numbering Rule 与统一 Business Time Zone 生成租户内唯一且连续不跳号 Business Number 的并发安全实现
- [ ] 租户端字典（含变更历史对比）与参数设置页面完成适配，并经真实 PostgreSQL 并发压测验证高并发下 Business Number 无重复、无跳号且跨业务日正确重置计数
