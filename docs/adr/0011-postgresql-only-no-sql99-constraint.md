# 数据库彻底锁定 PostgreSQL 17，不再维持 SQL-99 人工约束

手写 SQL 与 `sqlc` 查询直接锁定 PostgreSQL 17 方言，充分使用 `RETURNING`、`ON CONFLICT`、`JSONB`、`ARRAY`、`TIMESTAMPTZ`、`ltree`、`FORCE ROW LEVEL SECURITY`、部分唯一索引（`WHERE NOT deleted`）与 `COMMENT ON` 等原生能力，不再维护原 Java 仓库“默认写 SQL-99、PostgreSQL 特性走白名单”的人工约束。

## Considered Options

- 沿用原仓库 SQL-99 默认 + PostgreSQL 白名单：试图为未来迁移至其他关系型数据库降低改动量，但本架构的核心安全与业务能力（`FORCE RLS` 租户隔离、部分唯一索引逻辑删除、`ltree` 部门树）已深度绑定 PostgreSQL，强行回避标准 PG 语法并不能换来跨库可运行性，反而增加 `sqlc` 编写与评审成本。

## Consequences

- `sqlc` 与手写 SQL 更简洁、地道，减少不必要的 `CAST`/`POSITION` 等冗长写法。
- 未来若存在必须支持其他数据库的商业需求，需将其视为专项架构演进并重新设计租户隔离与树形查询方案。
