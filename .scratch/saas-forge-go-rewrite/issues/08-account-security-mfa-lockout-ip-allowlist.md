# 08: 账号安全增强（TOTP MFA、Recovery Code、MFA Requirement 与 Tenant IP Allowlist）

**What to build:** 端到端补齐双 Realm 账号安全防线，支持 Authenticator（TOTP）绑定与一次性 Recovery Code、Tenant 级 MFA Requirement 在 Token 签发前的强制拦截、Operator 受审计人工 MFA Reset、双 Realm 独立 Password Policy 与临时性 Login Lockout，以及 Tenant IP Allowlist 准入控制。

**Blocked by:** 05: forge-core 双 Realm OAuth2.1 + PKCE 认证与 Refresh 轮换

**Status:** ready-for-agent

- [ ] Identity 与 Operator 均可在各自 Realm 绑定与解绑 TOTP Authenticator 并一次性获取 Recovery Code；同一 Identity 的单一 Authenticator 在其所有 Tenant 通用
- [ ] 已绑定 Authenticator 或目标 Tenant 启用 MFA Requirement 时，登录流程在签发正式 Access/Refresh Token 前强制要求完成 TOTP 或 Recovery Code 验证，且每个 Recovery Code 仅可消费一次
- [ ] 有权限的 Operator 可为丢失设备与恢复码的 Identity 或 Operator 执行人工 MFA Reset（无自助重置入口）并留存记录
- [ ] 每个 Realm 独立执行 Password Policy（含密码修改与复杂度规则）与失败超限后的临时性 Login Lockout（到期自动解除，无永久锁定），可通过可注入时钟边界稳定测试过期解锁
- [ ] Tenant Admin 可配置 Tenant IP Allowlist（CIDR/单 IP），拦截非允许来源进入该 Tenant 而不影响该 Identity 全局登录或进入其他 Tenant
- [ ] 前端安全设置、MFA 登录挑战与运营端 MFA Reset 页面完成新契约适配，安全关键路径经真实容器集成测试全部覆盖
