// Package integration_test 承载跨模块容器集成测试（例如基于 testkit 验证 sdk/db 的 FORCE RLS 隔离），
// 使 sdk/go.mod 与 sdk/testkit/go.mod 保持彻底的模块依赖解耦。
package integration_test

import (
	"context"
	"embed"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/db"
	"github.com/crane199709/saas-forge-go/sdk/testkit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// 下方的 //go:embed 在编译阶段把测试迁移 SQL 打包进测试二进制，供 goose 读取。
//
//go:embed testdata/migrations/*.sql
var testMigrationsFS embed.FS

// TestMain 在本包全部集成测试执行完成后统一回收共享容器。
func TestMain(m *testing.M) {
	code := m.Run()
	testkit.CleanupAll()
	os.Exit(code)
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
