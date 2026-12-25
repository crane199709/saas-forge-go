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

//go:embed testdata/migrations/*.sql
var testMigrationsFS embed.FS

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

func TestPostgres17_ForceRLSTenantIsolation(t *testing.T) {
	iso := testkit.SharedPostgres(t).NewIsolatedService(t, "sdk_rls_test")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. Run embedded goose migrations with the dedicated migrator account.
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

	// 2. Open runtime pool with the restricted app account (NOSUPERUSER, NOBYPASSRLS).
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

	// 3. Insert into Tenant A via TenantTx succeeds.
	if err := db.WithTenantTx(ctxA, pool, func(c context.Context, tx pgx.Tx) error {
		return insertRecord(c, tx, recAID, tenantA, "Alpha Record")
	}); err != nil {
		t.Fatalf("insert Tenant A record failed: %v", err)
	}

	// 4. Attempting to write a Tenant B row inside Tenant A's TenantTx MUST be blocked by FORCE RLS WITH CHECK.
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

	// 5. Insert into Tenant B via Tenant B's TenantTx succeeds.
	if err := db.WithTenantTx(ctxB, pool, func(c context.Context, tx pgx.Tx) error {
		return insertRecord(c, tx, recBID, tenantB, "Beta Record")
	}); err != nil {
		t.Fatalf("insert Tenant B record failed: %v", err)
	}

	// 6. Querying under Tenant B MUST only return Tenant B's record (even without WHERE tenant_id = ...!).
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

	// 7. Updating Tenant A's record by ID inside Tenant B's tx MUST affect 0 rows.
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

	// 8. Without setting app.current_tenant_id (outside TenantTx, reusing pooled connection):
	//    SELECT must return 0 rows and INSERT must be rejected by FORCE RLS.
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
