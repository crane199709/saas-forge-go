package db

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// parseConnConfig 是包内唯一的单连接 DSN 脱敏解析入口。
// 安全原因：pgx.ParseConfig 失败时返回的 *pgconn.ParseConfigError 会内嵌含明文密码的原始 DSN，
// 收敛在此处统一丢弃底层错误细节，防止调用方误用 %w 将密码泄露到日志或错误响应中。
func parseConnConfig(rawDSN, label string) (*pgx.ConnConfig, error) {
	dsn := strings.TrimSpace(rawDSN)
	if dsn == "" {
		return nil, errors.New("db: " + label + " DSN is required")
	}
	//nolint:forbidigo // 唯一受控的 DSN 脱敏解析入口；reason="封装 pgx.ParseConfig 防止泄露明文 DSN" expires="2027-12-31" approved="liuhuan"
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("db: invalid " + label + " DSN format")
	}
	return cfg, nil
}

// parsePoolConfig 是包内唯一的连接池 DSN 脱敏解析入口，安全约束同 parseConnConfig。
func parsePoolConfig(rawDSN, label string) (*pgxpool.Config, error) {
	dsn := strings.TrimSpace(rawDSN)
	if dsn == "" {
		return nil, errors.New("db: " + label + " DSN is required")
	}
	//nolint:forbidigo // 唯一受控的 DSN 脱敏解析入口；reason="封装 pgxpool.ParseConfig 防止泄露明文 DSN" expires="2027-12-31" approved="liuhuan"
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("db: invalid " + label + " DSN format")
	}
	return cfg, nil
}
