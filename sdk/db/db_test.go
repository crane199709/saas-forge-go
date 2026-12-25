package db_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/db"
	"github.com/jackc/pgx/v5"
)

// TestUUIDv7_GeneratesValidMonotonicVersion7IDs 验证生成的 UUID 版本号为 7 且每次调用互不重复。
func TestUUIDv7_GeneratesValidMonotonicVersion7IDs(t *testing.T) {
	id1, err := db.NewUUIDv7()
	if err != nil {
		t.Fatalf("NewUUIDv7 failed: %v", err)
	}
	if id1.Version() != 7 {
		t.Fatalf("version = %d, want 7", id1.Version())
	}
	id2 := db.MustUUIDv7()
	if id2.Version() != 7 || id1 == id2 {
		t.Fatalf("unexpected second UUIDv7: %s vs %s", id1, id2)
	}
}

// TestAuditHelpers_PopulateStandardColumnsFromAuthContext 验证新建、更新、逻辑删除审计列
// 能正确从认证上下文提取操作人，并在缺少操作人时返回 ErrMissingActor。
func TestAuditHelpers_PopulateStandardColumnsFromAuthContext(t *testing.T) {
	if _, err := db.NewCreateAudit(context.Background()); !errors.Is(err, db.ErrMissingActor) {
		t.Fatalf("expected ErrMissingActor on empty context, got: %v", err)
	}

	ctx := authctx.WithPrincipal(context.Background(), authctx.Principal{
		Realm:          authctx.RealmTenant,
		MembershipID:   "mem-42",
		ActiveTenantID: db.MustUUIDv7().String(),
	})
	fixed := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)

	created, err := db.NewCreateAudit(ctx, fixed)
	if err != nil {
		t.Fatalf("NewCreateAudit failed: %v", err)
	}
	if created.CreatedBy != "mem-42" || created.UpdatedBy != "mem-42" || created.Deleted || !created.CreatedAt.Equal(fixed) || !created.UpdatedAt.Equal(fixed) {
		t.Fatalf("unexpected create audit: %+v", created)
	}

	updated, err := db.NewUpdateAudit(ctx, fixed.Add(time.Minute))
	if err != nil {
		t.Fatalf("NewUpdateAudit failed: %v", err)
	}
	if updated.UpdatedBy != "mem-42" || !updated.UpdatedAt.Equal(fixed.Add(time.Minute)) {
		t.Fatalf("unexpected update audit: %+v", updated)
	}

	deleted, err := db.NewSoftDeleteAudit(ctx, fixed.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("NewSoftDeleteAudit failed: %v", err)
	}
	if !deleted.Deleted || deleted.UpdatedBy != "mem-42" {
		t.Fatalf("unexpected soft-delete audit: %+v", deleted)
	}
}

// TestWithTenantTx_RejectsMissingOrInvalidActiveTenantBeforeDB 验证在触达数据库前，
// 缺失或非法格式的 Active Tenant 就会立即返回对应哨兵错误。
func TestWithTenantTx_RejectsMissingOrInvalidActiveTenantBeforeDB(t *testing.T) {
	if err := db.WithTenantTx(context.Background(), nil, func(_ context.Context, _ pgx.Tx) error {
		return nil
	}); !errors.Is(err, db.ErrMissingActiveTenant) {
		t.Fatalf("expected ErrMissingActiveTenant, got: %v", err)
	}

	badCtx := authctx.WithActiveTenant(context.Background(), "not-a-uuid")
	if err := db.WithTenantTx(badCtx, nil, func(_ context.Context, _ pgx.Tx) error {
		return nil
	}); !errors.Is(err, db.ErrInvalidActiveTenant) {
		t.Fatalf("expected ErrInvalidActiveTenant, got: %v", err)
	}
}

// TestDSNParseErrors_DoNotLeakCredentials 验证非法 DSN 解析报错时不会把连接串中的密码泄露到错误文本中。
func TestDSNParseErrors_DoNotLeakCredentials(t *testing.T) {
	malformedDSN := "postgres://admin:super_secret_pw%ZZ@localhost:5432/app"

	_, err := db.OpenPool(context.Background(), db.PoolConfig{DSN: malformedDSN})
	if err == nil {
		t.Fatal("expected OpenPool to fail on malformed DSN")
	}
	if strings.Contains(err.Error(), "super_secret_pw") {
		t.Fatalf("OpenPool error leaked DSN password: %v", err)
	}

	memFS := fstest.MapFS{
		"migrations/00001_init.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nSELECT 1;\n"),
		},
	}
	_, err = db.Migrate(context.Background(), db.MigrateConfig{
		MigratorDSN:  malformedDSN,
		MigrationsFS: memFS,
		Dir:          "migrations",
	})
	if err == nil {
		t.Fatal("expected Migrate to fail on malformed DSN")
	}
	if strings.Contains(err.Error(), "super_secret_pw") {
		t.Fatalf("Migrate error leaked DSN password: %v", err)
	}
}
