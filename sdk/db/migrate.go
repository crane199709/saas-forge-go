package db

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// MigrateConfig configures embedded goose SQL migrations executed at startup
// using the service's dedicated migrator account (separate from the runtime
// application role, both NOSUPERUSER and NOBYPASSRLS).
type MigrateConfig struct {
	MigratorDSN  string
	MigrationsFS fs.FS
	Dir          string
	TableName    string
	Logger       *slog.Logger
}

// Migrate applies all pending SQL migrations from cfg.MigrationsFS using a
// short-lived PostgreSQL connection opened with cfg.MigratorDSN. The connection
// is always closed before Migrate returns so the runtime service never retains
// migrator credentials.
func Migrate(ctx context.Context, cfg MigrateConfig) ([]*goose.MigrationResult, error) {
	dsn := strings.TrimSpace(cfg.MigratorDSN)
	if dsn == "" {
		return nil, errors.New("db: migrator DSN is required")
	}
	if cfg.MigrationsFS == nil {
		return nil, errors.New("db: migrations filesystem is required")
	}

	migFS := cfg.MigrationsFS
	if dir := strings.TrimSpace(cfg.Dir); dir != "" && dir != "." {
		sub, err := fs.Sub(cfg.MigrationsFS, dir)
		if err != nil {
			return nil, fmt.Errorf("db: open migrations subdir %q: %w", dir, err)
		}
		migFS = sub
	}

	pgxCfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		// Do not wrap *pgconn.ParseConfigError directly because it embeds the raw DSN.
		return nil, errors.New("db: invalid migrator DSN format")
	}

	sqlDB := stdlib.OpenDB(*pgxCfg)
	defer func() { _ = sqlDB.Close() }()

	if err := sqlDB.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("db: ping migrator database: %w", err)
	}

	var opts []goose.ProviderOption
	if table := strings.TrimSpace(cfg.TableName); table != "" {
		opts = append(opts, goose.WithTableName(table))
	}
	if cfg.Logger != nil {
		opts = append(opts, goose.WithSlog(cfg.Logger))
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migFS, opts...)
	if err != nil {
		return nil, fmt.Errorf("db: create goose provider: %w", err)
	}

	results, err := provider.Up(ctx)
	if err != nil {
		return nil, fmt.Errorf("db: run migrations: %w", err)
	}
	return results, nil
}
