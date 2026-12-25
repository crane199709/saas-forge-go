package db_test

import (
	"context"
	"embed"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/db"
	"github.com/crane199709/saas-forge-go/sdk/testkit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// 下方的 //go:embed 是 Go 编译器指令（注意 // 与 go: 之间不能有空格），
// 会在编译阶段把测试迁移 SQL 文件打包进二进制中，供 goose 读取。
//
//go:embed testdata/migrations/*.sql
var testMigrationsFS embed.FS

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

	_, err = db.Migrate(context.Background(), db.MigrateConfig{
		MigratorDSN:  malformedDSN,
		MigrationsFS: testMigrationsFS,
		Dir:          "testdata/migrations",
	})
	if err == nil {
		t.Fatal("expected Migrate to fail on malformed DSN")
	}
	if strings.Contains(err.Error(), "super_secret_pw") {
		t.Fatalf("Migrate error leaked DSN password: %v", err)
	}
}

// TestPostgres17_ForceRLSTenantIsolation 基于真实的 PostgreSQL 17 容器，端到端验证：
// 独立迁移账号建表 + 应用受限账号运行 + FORCE RLS 强隔离 + 连接池复用无跨租户泄漏。
func TestPostgres17_ForceRLSTenantIsolation(t *testing.T) {
	iso := testkit.SharedPostgres(t).NewIsolatedService(t, "sdk_rls_test")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. 使用独立的迁移账号执行嵌入二进制中的 goose 迁移脚本。
	results, err := db.Migrate(ctx, db.MigrateConfig{
		MigratorDSN:  iso.MigratorURL,
		MigrationsFS: testMigrationsFS,
		Dir:          "testdata/migrations",
	})
	if err != nil {
		t.Fatalf("db.Migrate failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("applied %d migrations, want 1", len(results))
	}

	// 2. 使用受限的运行期应用账号（NOSUPERUSER、NOBYPASSRLS）打开连接池。
	pool, err := db.OpenPool(ctx, db.PoolConfig{DSN: iso.AppURL, MaxConns: 2})
	if err != nil {
		t.Fatalf("db.OpenPool failed: %v", err)
	}
	defer pool.Close()

	tenantA := db.MustUUIDv7()
	tenantB := db.MustUUIDv7()
	recAID := db.MustUUIDv7()
	recBID := db.MustUUIDv7()

	ctxA := authctx.WithPrincipal(ctx, authctx.Principal{
		Realm:          authctx.RealmTenant,
		MembershipID:   "mem-a",
		ActiveTenantID: tenantA.String(),
	})
	ctxB := authctx.WithPrincipal(ctx, authctx.Principal{
		Realm:          authctx.RealmTenant,
		MembershipID:   "mem-b",
		ActiveTenantID: tenantB.String(),
	})

	insertRecord := func(c context.Context, tx pgx.Tx, id, tenantID uuid.UUID, title string) error {
		audit, err := db.NewCreateAudit(c)
		if err != nil {
			return err
		}
		_, err = tx.Exec(c, `
			INSERT INTO demo_records (id, tenant_id, title, created_at, updated_at, created_by, updated_by, deleted)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, id, tenantID, title, audit.CreatedAt, audit.UpdatedAt, audit.CreatedBy, audit.UpdatedBy, audit.Deleted)
		return err
	}

	// 3. 在 Tenant A 的 TenantTx 中写入属于 Tenant A 的数据应成功。
	if err := db.WithTenantTx(ctxA, pool, func(c context.Context, tx pgx.Tx) error {
		return insertRecord(c, tx, recAID, tenantA, "Alpha Record")
	}); err != nil {
		t.Fatalf("insert Tenant A record failed: %v", err)
	}

	// 4. 在 Tenant A 的事务中伪造写入 Tenant B 的数据，必须被 FORCE RLS 的 WITH CHECK 策略拒绝（SQLSTATE 42501）。
	err = db.WithTenantTx(ctxA, pool, func(c context.Context, tx pgx.Tx) error {
		return insertRecord(c, tx, db.MustUUIDv7(), tenantB, "Forged Cross-Tenant Row")
	})
	if err == nil {
		t.Fatal("expected FORCE RLS to reject cross-tenant INSERT inside Tenant A tx")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Errorf("expected SQLSTATE 42501 (insufficient_privilege), got: %v", err)
	}

	// 5. 在 Tenant B 的 TenantTx 中写入属于 Tenant B 的数据应成功。
	if err := db.WithTenantTx(ctxB, pool, func(c context.Context, tx pgx.Tx) error {
		return insertRecord(c, tx, recBID, tenantB, "Beta Record")
	}); err != nil {
		t.Fatalf("insert Tenant B record failed: %v", err)
	}

	// 6. 在 Tenant B 上下文中查询时，即使 SQL 未手写 WHERE tenant_id = ...，也只能看到 Tenant B 的记录。
	titlesB, err := db.WithTenantTxResult(ctxB, pool, func(c context.Context, tx pgx.Tx) ([]string, error) {
		rows, err := tx.Query(c, `SELECT title FROM demo_records WHERE NOT deleted`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var title string
			if err := rows.Scan(&title); err != nil {
				return nil, err
			}
			out = append(out, title)
		}
		return out, rows.Err()
	})
	if err != nil {
		t.Fatalf("query Tenant B failed: %v", err)
	}
	if len(titlesB) != 1 || titlesB[0] != "Beta Record" {
		t.Fatalf("Tenant B saw %v, want [Beta Record]", titlesB)
	}

	// 7. 在 Tenant B 的事务中按主键尝试修改 Tenant A 的记录，影响行数必须为 0。
	affected, err := db.WithTenantTxResult(ctxB, pool, func(c context.Context, tx pgx.Tx) (int64, error) {
		tag, err := tx.Exec(c, `UPDATE demo_records SET title = 'Tampered' WHERE id = $1`, recAID)
		if err != nil {
			return 0, err
		}
		return tag.RowsAffected(), nil
	})
	if err != nil {
		t.Fatalf("cross-tenant UPDATE returned unexpected error: %v", err)
	}
	if affected != 0 {
		t.Fatalf("Tenant B updated %d rows belonging to Tenant A, want 0", affected)
	}

	// 8. 脱离 TenantTx 直接复用连接池（未设置 app.current_tenant_id）：
	//    SELECT 必须返回 0 行（证明前序事务的租户配置未泄漏到连接上），INSERT 必须被 FORCE RLS 拒绝。
	var visibleWithoutTenant int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM demo_records`).Scan(&visibleWithoutTenant); err != nil {
		t.Fatalf("raw query without tenant context failed: %v", err)
	}
	if visibleWithoutTenant != 0 {
		t.Fatalf("expected 0 visible rows without Active Tenant context, got %d", visibleWithoutTenant)
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO demo_records (id, tenant_id, title, created_at, updated_at, created_by, updated_by, deleted)
		VALUES ($1, $2, 'No Tenant Ctx', NOW(), NOW(), 'anon', 'anon', FALSE)
	`, db.MustUUIDv7(), tenantA)
	if err == nil {
		t.Fatal("expected FORCE RLS to reject INSERT without Active Tenant context")
	}
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Errorf("expected SQLSTATE 42501 without Active Tenant, got: %v", err)
	}
}
