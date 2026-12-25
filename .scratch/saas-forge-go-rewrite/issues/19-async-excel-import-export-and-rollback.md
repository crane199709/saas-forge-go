# 19: 异步 Excel 导入导出（Import Template、校验确认、Error Report、Import Rollback 与 Export Task）

**What to build:** 在 Forge SDK 中交付基于 `excelize/v2` 与 S3 的完整异步 Excel 导入导出引擎：按模型自动生成带字典下拉的 Import Template、异步全量校验并经提交人确认原子写入的 Import Task（失败输出 Error Report、覆盖导入支持 Import Rollback），以及严格遵循当前 ABAC 可见范围与 Field Masking 的异步 Export Task。

**Blocked by:** 10: 自研 ABAC 数据权限双执行器与角色策略管理, 14: 数据安全（Data Grade、Masking Rule、Field Masking）与逻辑删除 Restore, 15: 参考数据（Dictionary、变更历史、Parameter）与 Business Number, 18: S3 对象存储治理（Storage Purpose 与两阶段 File Retention）

**Status:** ready-for-agent

- [ ] SDK 支持按业务导入模型与当前租户生效字典动态生成带下拉选项校验的 Import Template（`.xlsx`）
- [ ] Import Task 支持异步全量行校验：存在任一错误行时一行不写并生成在原文件每行后附错误原因的 Error Report 供下载；全部行通过校验后由提交人确认原子写入业务数据
- [ ] 覆盖导入留存被覆盖前的原始值快照并支持 Import Rollback：仅恢复该次覆盖导入修改过的旧值，不删除该次导入新增的数据，且不等同于 Restore
- [ ] Export Task 按提交时的列表查询条件、当前 Membership 的 ABAC 数据可见范围及生效 Field Masking / Data Grade 导出限制流式生成 Excel 并经 S3 提供受控下载
- [ ] 通过真实 PostgreSQL、S3 与大文件流式集成测试验证全量失败不落库、Error Report 准确性、确认写入、Import Rollback 精确恢复以及导出严格受 ABAC 与脱敏约束
