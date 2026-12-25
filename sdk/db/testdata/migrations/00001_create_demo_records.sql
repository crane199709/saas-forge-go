-- +goose Up
CREATE TABLE demo_records (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL,
    title TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL,
    updated_by TEXT NOT NULL,
    deleted BOOLEAN NOT NULL DEFAULT FALSE
);

COMMENT ON TABLE demo_records IS 'SDK RLS 隔离集成测试表';
COMMENT ON COLUMN demo_records.id IS '主键 UUIDv7';
COMMENT ON COLUMN demo_records.tenant_id IS '所属租户 ID';
COMMENT ON COLUMN demo_records.title IS '标题';
COMMENT ON COLUMN demo_records.created_at IS '创建时间';
COMMENT ON COLUMN demo_records.updated_at IS '更新时间';
COMMENT ON COLUMN demo_records.created_by IS '创建人';
COMMENT ON COLUMN demo_records.updated_by IS '更新人';
COMMENT ON COLUMN demo_records.deleted IS '逻辑删除标记';

CREATE UNIQUE INDEX uq_demo_records_tenant_title_active
    ON demo_records (tenant_id, title)
    WHERE NOT deleted;

ALTER TABLE demo_records ENABLE ROW LEVEL SECURITY;
ALTER TABLE demo_records FORCE ROW LEVEL SECURITY;

CREATE POLICY demo_records_tenant_isolation ON demo_records
    USING (tenant_id = NULLIF(current_setting('app.current_tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('app.current_tenant_id', true), '')::uuid);

-- +goose Down
DROP TABLE IF EXISTS demo_records;
