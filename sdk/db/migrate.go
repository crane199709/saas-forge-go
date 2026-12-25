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

// MigrateConfig 配置服务启动时执行的嵌入式 goose SQL 迁移。
// 按最小权限原则，迁移必须使用独立的迁移账号（如 core_migrator），与应用运行账号分离，
// 且两个账号都必须为 NOSUPERUSER 和 NOBYPASSRLS。
type MigrateConfig struct {
	MigratorDSN  string       // 独立迁移账号的 PostgreSQL 连接串
	MigrationsFS fs.FS        // 嵌入二进制中的迁移文件系统（通常来自 //go:embed）
	Dir          string       // 迁移 SQL 文件在 MigrationsFS 中的子目录路径
	TableName    string       // 可选的 goose 迁移版本记录表名（不填则使用默认值）
	Logger       *slog.Logger // 可选的结构化日志输出器
}

// Migrate 使用 cfg.MigratorDSN 打开一个短生命周期数据库连接，执行 cfg.MigrationsFS 中所有未应用的 SQL 迁移。
// 函数返回前会通过 defer 确保关闭该连接，避免运行期服务长期持有高权限迁移账号连接。
func Migrate(ctx context.Context, cfg MigrateConfig) ([]*goose.MigrationResult, error) {
	dsn := strings.TrimSpace(cfg.MigratorDSN)
	if dsn == "" {
		return nil, errors.New("db: migrator DSN is required")
	}
	if cfg.MigrationsFS == nil {
		return nil, errors.New("db: migrations filesystem is required")
	}

	// 若迁移文件位于嵌入文件系统的子目录中，使用 fs.Sub 切换到该子目录作为根视图。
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
		// 安全注意：禁止直接 %w 包装 *pgconn.ParseConfigError，因为其错误消息中会携带包含密码的原始 DSN。
		return nil, errors.New("db: invalid migrator DSN format")
	}

	// goose 需要标准库 *sql.DB 接口，这里通过 pgx/v5/stdlib 适配器把 pgx 配置桥接为 *sql.DB。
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
