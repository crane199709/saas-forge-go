# 12: Service Credential、Resource Manifest 上报与 Permission Catalog

**What to build:** 交付外部 Business Service 向平台证明身份与申报元数据的完整控制面通道，包括 Operator 管理有状态的 Service Credential、SDK 上报版本化 Resource Manifest 至 `forge-core`、以及生成和校验确定性 Permission Catalog。

**Blocked by:** 06: 最小租户生命周期、基础 RBAC 与导航菜单闭环

**Status:** ready-for-agent

- [ ] Operator 可在运营端为每个 Business Service 签发、轮换与停用独立的 Service Credential（数据库有状态管理、与运维令牌独立、无静态引导凭证）
- [ ] Forge SDK 提供 Resource Manifest 声明与上报客户端，支持按版本声明 Permission Code、Data Resource、Menu、Dictionary、Parameter、Numbering Rule、Sensitive Field 与 Storage Purpose，并在启动或发版时经 `Service Credential` 上报至 `forge-core` `/internal/v1/manifests`
- [ ] `forge-core` 自身进程内登记内置清单，并校验与持久化各 Business Service 上报的版本化 Resource Manifest；无效凭证或停用凭证上报一律被拒绝
- [ ] 提供确定性 Permission Catalog 生成与一致性校验命令，汇集仓内核心与服务声明的 Permission Code 供前端与 CI 消费（运行时权威仍为数据库记录）
- [ ] 运营端服务凭证与资源清单视图完成新契约适配，并通过真实容器集成测试验证凭证轮换、停用拦截与清单幂等上报
