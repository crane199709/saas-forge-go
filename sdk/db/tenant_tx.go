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
	// TenantSessionSetting 是 PostgreSQL 事务级自定义会话参数（GUC）名称。
	// 租户业务表上的 FORCE ROW LEVEL SECURITY 策略会读取该参数来决定当前事务可见、可写的租户数据。
	TenantSessionSetting = "app.current_tenant_id"
)

var (
	// ErrMissingActiveTenant 表示调用 WithTenantTx 时 context.Context 中未绑定当前租户（Active Tenant）。
	ErrMissingActiveTenant = errors.New("db: missing Active Tenant in context")

	// ErrInvalidActiveTenant 表示上下文中的当前租户（Active Tenant）不是合法的 UUID 字符串。
	ErrInvalidActiveTenant = errors.New("db: invalid Active Tenant UUID in context")
)

// PoolConfig 配置运行期应用访问 PostgreSQL 所用的 pgxpool.Pool 连接池参数。
type PoolConfig struct {
	DSN             string        // 运行期应用账号连接串（应仅有 DML 权限，无 DDL 与 BYPASSRLS）
	MaxConns        int32         // 连接池最大连接数
	MinConns        int32         // 连接池最小空闲连接数
	MaxConnLifetime time.Duration // 单条连接最长存活时间
	MaxConnIdleTime time.Duration // 空闲连接最长保留时间
}

// OpenPool 解析 cfg.DSN，应用连接池限制，并在返回前执行一次 Ping 验证数据库连通性。
func OpenPool(ctx context.Context, cfg PoolConfig) (*pgxpool.Pool, error) {
	dsn := strings.TrimSpace(cfg.DSN)
	if dsn == "" {
		return nil, errors.New("db: pool DSN is required")
	}
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		// 安全注意：禁止直接包装 *pgconn.ParseConfigError，因为其错误消息中会携带包含密码的原始 DSN。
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

// TxBeginner 是开启事务所需的最小接口（Go 推崇小接口设计）。
// *pgxpool.Pool 与 *pgx.Conn 都隐式实现了该方法，测试时也可轻松传入 mock 实现。
type TxBeginner interface {
	BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
}

// WithTenantTx 在绑定了当前租户（Active Tenant）的 PostgreSQL 事务中执行回调函数 fn。
// 核心原理：事务开启后立即执行 set_config('app.current_tenant_id', tenantID, true)。
// 第三个参数 is_local = true 表示该设置仅在当前事务内生效，事务提交或回滚后 PostgreSQL 会自动清空，
// 彻底防止连接归还连接池后发生跨租户上下文污染。
func WithTenantTx(ctx context.Context, db TxBeginner, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return WithTenantTxOptions(ctx, db, pgx.TxOptions{}, fn)
}

// WithTenantTxOptions 与 WithTenantTx 相同，但允许自定义事务隔离级别、只读模式等 pgx.TxOptions。
func WithTenantTxOptions(
	ctx context.Context,
	db TxBeginner,
	opts pgx.TxOptions,
	fn func(ctx context.Context, tx pgx.Tx) error,
) error {
	// 先校验上下文中的租户 ID 再接触数据库，快速失败且避免无效占用连接。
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

	// 使用 committed 标志配合 defer 兜底回滚：无论 fn 返回错误、Commit 失败还是中途发生 panic，
	// 只要未成功提交都会执行 Rollback。回滚使用 context.WithoutCancel 避免因上游请求已取消而导致回滚失败。
	committed := false
	defer func() {
		if !committed {
			rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = tx.Rollback(rbCtx)
		}
	}()

	// 将当前租户 ID 绑定到事务级会话变量（is_local = true），使表上的 FORCE RLS 策略对事务内所有语句生效。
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

// WithTenantTxResult 是 WithTenantTx 的泛型便捷封装，适合需要在租户事务内查询并返回结果值 T 的场景，
// 省去调用方在闭包外手动声明结果变量的样板代码。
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

// requireActiveTenantUUID 从 ctx 中提取当前租户 ID 并校验其符合标准 UUID 格式。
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
