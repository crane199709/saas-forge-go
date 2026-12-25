-- +goose Up
-- Platform Realm：平台运营人员（Operator）表，与 Tenant Realm 物理分表隔离。
CREATE TABLE platform_operators (
    id UUID PRIMARY KEY,
    username TEXT NOT NULL,
    email TEXT NOT NULL,
    display_name TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    version BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL,
    updated_by TEXT NOT NULL,
    deleted BOOLEAN NOT NULL DEFAULT FALSE
);

COMMENT ON TABLE platform_operators IS 'Platform Realm 平台运营人员（Operator）表，与 Tenant Realm 物理分表隔离';
COMMENT ON COLUMN platform_operators.id IS '主键 UUIDv7';
COMMENT ON COLUMN platform_operators.username IS '平台运营人员登录名（未删除记录忽略大小写唯一）';
COMMENT ON COLUMN platform_operators.email IS '平台运营人员邮箱（未删除记录忽略大小写唯一）';
COMMENT ON COLUMN platform_operators.display_name IS '平台运营人员显示名称';
COMMENT ON COLUMN platform_operators.password_hash IS 'Argon2id 密码哈希（PHC 编码格式）';
COMMENT ON COLUMN platform_operators.status IS '平台运营人员状态（active 正常、disabled 停用）';
COMMENT ON COLUMN platform_operators.version IS 'Operator 版本号，权限或状态变更时递增以触发网关即时失效';
COMMENT ON COLUMN platform_operators.created_at IS '创建时间（UTC）';
COMMENT ON COLUMN platform_operators.updated_at IS '最后更新时间（UTC）';
COMMENT ON COLUMN platform_operators.created_by IS '创建人标识';
COMMENT ON COLUMN platform_operators.updated_by IS '最后更新人标识';
COMMENT ON COLUMN platform_operators.deleted IS '逻辑删除标记';

CREATE UNIQUE INDEX uq_platform_operators_username_active
    ON platform_operators (lower(username))
    WHERE NOT deleted;

CREATE UNIQUE INDEX uq_platform_operators_email_active
    ON platform_operators (lower(email))
    WHERE NOT deleted;

-- Tenant 注册表：定义多租户隔离边界与租户生命周期状态。
CREATE TABLE tenants (
    id UUID PRIMARY KEY,
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'trial', 'active', 'suspended', 'expired', 'archived', 'deleted')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL,
    updated_by TEXT NOT NULL,
    deleted BOOLEAN NOT NULL DEFAULT FALSE
);

COMMENT ON TABLE tenants IS '租户（Tenant）主表，记录租户标识与租户生命周期状态';
COMMENT ON COLUMN tenants.id IS '主键 UUIDv7（同时作为租户业务数据隔离边界 ID）';
COMMENT ON COLUMN tenants.code IS '租户唯一编码（未删除记录忽略大小写唯一）';
COMMENT ON COLUMN tenants.name IS '租户显示名称';
COMMENT ON COLUMN tenants.status IS '租户生命周期状态（pending/trial/active/suspended/expired/archived/deleted）';
COMMENT ON COLUMN tenants.created_at IS '创建时间（UTC）';
COMMENT ON COLUMN tenants.updated_at IS '最后更新时间（UTC）';
COMMENT ON COLUMN tenants.created_by IS '创建人标识';
COMMENT ON COLUMN tenants.updated_by IS '最后更新人标识';
COMMENT ON COLUMN tenants.deleted IS '逻辑删除标记';

CREATE UNIQUE INDEX uq_tenants_code_active
    ON tenants (lower(code))
    WHERE NOT deleted;

-- Tenant Realm 全局身份（Identity）表：自然人全局凭证与基础资料，不属于任何单个 Tenant。
CREATE TABLE identities (
    id UUID PRIMARY KEY,
    username TEXT NOT NULL,
    email TEXT NOT NULL,
    display_name TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL,
    updated_by TEXT NOT NULL,
    deleted BOOLEAN NOT NULL DEFAULT FALSE
);

COMMENT ON TABLE identities IS 'Tenant Realm 全局身份（Identity）表，承载登录凭证与全局资料，不属于任何租户';
COMMENT ON COLUMN identities.id IS '主键 UUIDv7';
COMMENT ON COLUMN identities.username IS '全局身份登录名（未删除记录忽略大小写唯一）';
COMMENT ON COLUMN identities.email IS '全局身份邮箱（未删除记录忽略大小写唯一）';
COMMENT ON COLUMN identities.display_name IS '全局身份显示名称';
COMMENT ON COLUMN identities.password_hash IS 'Argon2id 密码哈希（PHC 编码格式）';
COMMENT ON COLUMN identities.status IS '全局身份状态（active 正常、disabled 停用）';
COMMENT ON COLUMN identities.created_at IS '创建时间（UTC）';
COMMENT ON COLUMN identities.updated_at IS '最后更新时间（UTC）';
COMMENT ON COLUMN identities.created_by IS '创建人标识';
COMMENT ON COLUMN identities.updated_by IS '最后更新人标识';
COMMENT ON COLUMN identities.deleted IS '逻辑删除标记';

CREATE UNIQUE INDEX uq_identities_username_active
    ON identities (lower(username))
    WHERE NOT deleted;

CREATE UNIQUE INDEX uq_identities_email_active
    ON identities (lower(email))
    WHERE NOT deleted;

-- Tenant Realm 成员关系（Membership）表：Identity 在具体 Tenant 内的成员身份，强制启用 FORCE RLS。
CREATE TABLE memberships (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL REFERENCES tenants (id),
    identity_id UUID NOT NULL REFERENCES identities (id),
    display_name TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    version BIGINT NOT NULL DEFAULT 1 CHECK (version >= 1),
    is_owner BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL,
    updated_by TEXT NOT NULL,
    deleted BOOLEAN NOT NULL DEFAULT FALSE
);

COMMENT ON TABLE memberships IS 'Tenant Realm 成员关系（Membership）表，承载 Identity 在特定 Tenant 内的状态、版本与资料';
COMMENT ON COLUMN memberships.id IS '主键 UUIDv7';
COMMENT ON COLUMN memberships.tenant_id IS '所属租户（Tenant）ID';
COMMENT ON COLUMN memberships.identity_id IS '关联的全局身份（Identity）ID';
COMMENT ON COLUMN memberships.display_name IS '成员在该租户内的显示名称';
COMMENT ON COLUMN memberships.status IS '成员关系状态（active 正常、disabled 停用）';
COMMENT ON COLUMN memberships.version IS 'Membership 版本号，权限或状态变更时递增以触发网关即时失效';
COMMENT ON COLUMN memberships.is_owner IS '是否为该租户的所有者（Owner）';
COMMENT ON COLUMN memberships.created_at IS '创建时间（UTC）';
COMMENT ON COLUMN memberships.updated_at IS '最后更新时间（UTC）';
COMMENT ON COLUMN memberships.created_by IS '创建人标识';
COMMENT ON COLUMN memberships.updated_by IS '最后更新人标识';
COMMENT ON COLUMN memberships.deleted IS '逻辑删除标记';

CREATE UNIQUE INDEX uq_memberships_tenant_identity_active
    ON memberships (tenant_id, identity_id)
    WHERE NOT deleted;

CREATE INDEX idx_memberships_identity_active
    ON memberships (identity_id)
    WHERE NOT deleted;

ALTER TABLE memberships ENABLE ROW LEVEL SECURITY;
ALTER TABLE memberships FORCE ROW LEVEL SECURITY;

-- 常规租户业务读写策略：仅允许访问与事务级 GUC app.current_tenant_id 一致的租户行。
CREATE POLICY memberships_tenant_isolation ON memberships
    FOR ALL
    USING (tenant_id = NULLIF(current_setting('app.current_tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.current_tenant_id', true), '')::uuid);

-- 受控认证发现只读策略：仅当未建立 Active Tenant（app.current_tenant_id 为空）且 IAM 认证发现连接
-- 在只读事务内显式设置了 app.auth_discovery_identity_id 时，允许按指定 Identity 发现自身 Membership。
CREATE POLICY memberships_auth_discovery_select ON memberships
    FOR SELECT
    USING (
        NULLIF(current_setting('app.current_tenant_id', true), '') IS NULL
        AND identity_id = NULLIF(current_setting('app.auth_discovery_identity_id', true), '')::uuid
    );

-- +goose Down
DROP TABLE IF EXISTS memberships;
DROP TABLE IF EXISTS identities;
DROP TABLE IF EXISTS tenants;
DROP TABLE IF EXISTS platform_operators;
