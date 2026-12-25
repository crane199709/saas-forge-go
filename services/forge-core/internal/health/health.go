// Package health 提供 forge-core 的基础数据库连通性探活能力。
package health

import (
	"context"

	"github.com/crane199709/saas-forge-go/services/forge-core/internal/health/internal/sqlcgen"
)

// Ping 在给定的数据库连接或事务（sqlcgen.DBTX 接口同时兼容 *pgx.Conn、*pgxpool.Pool 与 pgx.Tx）上
// 执行由 sqlc 生成的探活查询（SELECT 1），验证数据库通道正常。
func Ping(ctx context.Context, db sqlcgen.DBTX) (int32, error) {
	return sqlcgen.New(db).Ping(ctx)
}
