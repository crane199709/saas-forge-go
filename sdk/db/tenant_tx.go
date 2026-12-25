package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// TenantSessionSetting is the PostgreSQL transaction-local GUC read by
	// FORCE ROW LEVEL SECURITY policies on tenant business tables.
	TenantSessionSetting = "app.current_tenant_id"
)

var (
	// ErrMissingActiveTenant is returned when WithTenantTx is called without an
	// Active Tenant bound in context.Context.
	ErrMissingActiveTenant = errors.New("db: missing Active Tenant in context")

	// ErrInvalidActiveTenant is returned when the Active Tenant in context is
	// not a valid UUID string.
	ErrInvalidActiveTenant = errors.New("db: invalid Active Tenant UUID in context")
)

// PoolConfig configures a pgxpool.Pool for runtime application access.
type PoolConfig struct {
	DSN             string
	MaxConns        int32
	MinConns        int32
	MaxConnLifetime time.Duration
	MaxConnIdleTime time.Duration
}

// OpenPool parses cfg.DSN, configures pool limits, and verifies connectivity
// with an initial Ping.
func OpenPool(ctx context.Context, cfg PoolConfig) (*pgxpool.Pool, error) {
	dsn := strings.TrimSpace(cfg.DSN)
	if dsn == "" {
		return nil, errors.New("db: pool DSN is required")
	}
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		// Do not wrap *pgconn.ParseConfigError directly because it embeds the raw DSN.
		return nil, errors.New("db: invalid pool DSN format")
	}
	if cfg.MaxConns > 0 {
		poolCfg.MaxConns = cfg.MaxConns
	}
	if cfg.MinConns > 0 {
		poolCfg.MinConns = cfg.MinConns
	}
	if cfg.MaxConnLifetime > 0 {
		poolCfg.MaxConnLifetime = cfg.MaxConnLifetime
	}
	if cfg.MaxConnIdleTime > 0 {
		poolCfg.MaxConnIdleTime = cfg.MaxConnIdleTime
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("db: create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: ping pool: %w", err)
	}
	return pool, nil
}

// TxBeginner is the minimal interface satisfied by *pgxpool.Pool and *pgx.Conn
// to start transactions.
type TxBeginner interface {
	BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
}

// WithTenantTx executes fn inside a PostgreSQL transaction bound to the
// Active Tenant from ctx via set_config('app.current_tenant_id', ..., true).
// Because is_local is true, PostgreSQL clears the setting automatically when
// the transaction commits or rolls back, preventing tenant leakage across
// pooled connections.
func WithTenantTx(ctx context.Context, db TxBeginner, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return WithTenantTxOptions(ctx, db, pgx.TxOptions{}, fn)
}

// WithTenantTxOptions executes fn inside a tenant-scoped transaction with
// custom pgx.TxOptions.
func WithTenantTxOptions(
	ctx context.Context,
	db TxBeginner,
	opts pgx.TxOptions,
	fn func(ctx context.Context, tx pgx.Tx) error,
) error {
	tenantID, err := requireActiveTenantUUID(ctx)
	if err != nil {
		return err
	}
	if db == nil {
		return errors.New("db: nil TxBeginner")
	}
	if fn == nil {
		return errors.New("db: nil transaction callback")
	}

	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("db: begin tenant tx: %w", err)
	}

	committed := false
	defer func() {
		if !committed {
			rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = tx.Rollback(rbCtx)
		}
	}()

	// Bind Active Tenant transaction-locally (is_local = true) so FORCE RLS
	// policies enforce isolation for every statement inside this transaction.
	if _, err := tx.Exec(ctx, "SELECT set_config($1, $2, true)", TenantSessionSetting, tenantID.String()); err != nil {
		return fmt.Errorf("db: bind active tenant setting: %w", err)
	}

	if err := fn(ctx, tx); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("db: commit tenant tx: %w", err)
	}
	committed = true
	return nil
}

// WithTenantTxResult is a typed convenience wrapper around WithTenantTx that
// returns a result value alongside any error.
func WithTenantTxResult[T any](
	ctx context.Context,
	db TxBeginner,
	fn func(ctx context.Context, tx pgx.Tx) (T, error),
) (T, error) {
	var result T
	err := WithTenantTx(ctx, db, func(c context.Context, tx pgx.Tx) error {
		var callErr error
		result, callErr = fn(c, tx)
		return callErr
	})
	return result, err
}

func requireActiveTenantUUID(ctx context.Context) (uuid.UUID, error) {
	raw, ok := authctx.ActiveTenantFrom(ctx)
	if !ok || strings.TrimSpace(raw) == "" {
		return uuid.Nil, ErrMissingActiveTenant
	}
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: %v", ErrInvalidActiveTenant, err)
	}
	return parsed, nil
}
