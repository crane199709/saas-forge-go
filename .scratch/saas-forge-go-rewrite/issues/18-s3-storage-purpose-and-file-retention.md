# 18: S3 对象存储治理（Storage Purpose 与两阶段 File Retention）

**What to build:** 在 Forge SDK 中交付基于 `aws-sdk-go-v2` 的 S3 对象存储治理能力，严格依据 Resource Manifest 声明的 Storage Purpose 校验文件类型与大小、签发时效受限的下载链接、支持文件治理引用查询，并通过定时任务按 File Retention 执行两阶段清理（到期先标失效、宽限期满后物理删除对象）。

**Blocked by:** 12: Service Credential、Resource Manifest 上报与 Permission Catalog, 14: 数据安全（Data Grade、Masking Rule、Field Masking）与逻辑删除 Restore, 17: 定时任务调度（Global Task / Tenant Task）与 Task Run 运维聚合

**Status:** ready-for-agent

- [ ] Forge SDK 按服务声明的 Storage Purpose 强校验上传文件的 MIME/扩展名与大小上限（Tenant 与 Operator 不可覆盖），并在租户隔离路径下写入 S3 兼容存储与元数据表（启用 `FORCE RLS`）
- [ ] 按 Storage Purpose 规定的下载链接有效期生成受控预签名 URL，未授权或跨租户请求一律拒绝
- [ ] 提供文件引用保护与两阶段 File Retention 清理任务：引用检查按业务规范涵盖逻辑删除行以防误删可 Restore 资源的附件；到期文件先标记失效，宽限期满后再删除远端 S3 对象
- [ ] 通过真实 S3（MinIO/silo）与 PostgreSQL 容器集成测试验证类型/大小拦截、租户隔离、预签名下载与两阶段清理状态流转（利用可注入时钟验证到期与宽限期）
