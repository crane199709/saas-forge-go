// Package health provides the baseline database connectivity probe for forge-core.
package health

import (
	"context"

	"github.com/crane199709/saas-forge-go/services/forge-core/internal/health/internal/sqlcgen"
)

// Ping executes the sqlc-generated probe query against the given connection.
func Ping(ctx context.Context, db sqlcgen.DBTX) (int32, error) {
	return sqlcgen.New(db).Ping(ctx)
}
