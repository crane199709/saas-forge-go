-- name: GetOperatorByLogin :one
-- 按登录名或邮箱（忽略大小写）查询未删除的 Platform Realm Operator，用于平台端第一因素认证。
SELECT id, username, email, display_name, password_hash, status, version
FROM platform_operators
WHERE NOT deleted
  AND (lower(username) = lower($1) OR lower(email) = lower($1))
LIMIT 1;

-- name: GetOperatorByID :one
-- 按主键查询未删除的 Platform Realm Operator，用于换票、刷新与状态同步校验。
SELECT id, username, email, display_name, password_hash, status, version
FROM platform_operators
WHERE id = $1
  AND NOT deleted;

-- name: CreateOperator :one
-- 创建 Platform Realm Operator 记录。
INSERT INTO platform_operators (
    id, username, email, display_name, password_hash, status, version,
    created_at, updated_at, created_by, updated_by, deleted
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, FALSE
)
RETURNING id, username, email, display_name, status, version;

-- name: BumpOperatorVersion :one
-- 递增指定 Operator 的版本号，用于权限或状态变更后触发网关即时失效。
UPDATE platform_operators
SET version = version + 1,
    updated_at = $2,
    updated_by = $3
WHERE id = $1
  AND NOT deleted
RETURNING id, status, version;

-- name: GetIdentityByLogin :one
-- 按登录名或邮箱（忽略大小写）查询未删除的 Tenant Realm 全局 Identity，用于租户端第一因素认证。
SELECT id, username, email, display_name, password_hash, status
FROM identities
WHERE NOT deleted
  AND (lower(username) = lower($1) OR lower(email) = lower($1))
LIMIT 1;

-- name: GetIdentityByID :one
-- 按主键查询未删除的 Tenant Realm 全局 Identity。
SELECT id, username, email, display_name, password_hash, status
FROM identities
WHERE id = $1
  AND NOT deleted;

-- name: CreateIdentity :one
-- 创建 Tenant Realm 全局 Identity 记录。
INSERT INTO identities (
    id, username, email, display_name, password_hash, status,
    created_at, updated_at, created_by, updated_by, deleted
) VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, FALSE
)
RETURNING id, username, email, display_name, status;

-- name: CreateTenant :one
-- 创建 Tenant 主记录。
INSERT INTO tenants (
    id, code, name, status,
    created_at, updated_at, created_by, updated_by, deleted
) VALUES (
    $1, $2, $3, $4,
    $5, $6, $7, $8, FALSE
)
RETURNING id, code, name, status;

-- name: GetTenantByID :one
-- 按主键查询未删除的 Tenant。
SELECT id, code, name, status
FROM tenants
WHERE id = $1
  AND NOT deleted;

-- name: CreateMembership :one
-- 在 TenantTx 租户事务内为指定 Tenant 创建 Membership 记录。
INSERT INTO memberships (
    id, tenant_id, identity_id, display_name, status, version, is_owner,
    created_at, updated_at, created_by, updated_by, deleted
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, FALSE
)
RETURNING id, tenant_id, identity_id, display_name, status, version, is_owner;

-- name: ListAccessibleMembershipsByIdentity :many
-- 在受控只读认证发现事务内列出指定 Identity 当前可进入的有效 Membership（仅含 active 成员且所属 Tenant 为 active 或 trial）。
SELECT
    m.id,
    m.tenant_id,
    m.identity_id,
    m.display_name,
    m.status,
    m.version,
    m.is_owner,
    t.code AS tenant_code,
    t.name AS tenant_name,
    t.status AS tenant_status
FROM memberships m
JOIN tenants t ON t.id = m.tenant_id AND NOT t.deleted
WHERE m.identity_id = $1
  AND NOT m.deleted
  AND m.status = 'active'
  AND t.status IN ('active', 'trial')
ORDER BY t.code ASC, m.id ASC;

-- name: GetMembershipForIdentityByID :one
-- 在受控只读认证发现事务内按 Membership ID 与 Identity ID 精确校验归属与状态。
SELECT
    m.id,
    m.tenant_id,
    m.identity_id,
    m.display_name,
    m.status,
    m.version,
    m.is_owner,
    t.code AS tenant_code,
    t.name AS tenant_name,
    t.status AS tenant_status
FROM memberships m
JOIN tenants t ON t.id = m.tenant_id AND NOT t.deleted
WHERE m.id = $1
  AND m.identity_id = $2
  AND NOT m.deleted
LIMIT 1;

-- name: GetMembershipForIdentityByTenant :one
-- 在受控只读认证发现事务内按 Tenant ID 与 Identity ID 精确校验归属与状态。
SELECT
    m.id,
    m.tenant_id,
    m.identity_id,
    m.display_name,
    m.status,
    m.version,
    m.is_owner,
    t.code AS tenant_code,
    t.name AS tenant_name,
    t.status AS tenant_status
FROM memberships m
JOIN tenants t ON t.id = m.tenant_id AND NOT t.deleted
WHERE m.tenant_id = $1
  AND m.identity_id = $2
  AND NOT m.deleted
LIMIT 1;

-- name: BumpMembershipVersion :one
-- 在 TenantTx 租户事务内递增指定 Membership 的版本号以触发网关即时失效。
UPDATE memberships
SET version = version + 1,
    updated_at = $2,
    updated_by = $3
WHERE id = $1
  AND NOT deleted
RETURNING id, tenant_id, status, version;
