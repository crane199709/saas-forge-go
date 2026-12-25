package health_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/crane199709/saas-forge-go/sdk/testkit"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/health"
)

// TestMain 在本包测试全部结束后统一销毁 testkit 启动的共享容器。
func TestMain(m *testing.M) {
	code := m.Run()
	testkit.CleanupAll()
	os.Exit(code)
}

// TestPingQueryThroughAppRole 验证使用受限的运行期应用账号（AppURL）能正常执行 sqlc 探活查询。
func TestPingQueryThroughAppRole(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	svc := testkit.SharedPostgres(t).NewIsolatedService(t, "core")
	conn, err := pgx.Connect(ctx, svc.AppURL)
	if err != nil {
		t.Fatalf("connect core app role: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	ok, err := health.Ping(ctx, conn)
	if err != nil {
		t.Fatalf("sqlc Ping query failed: %v", err)
	}
	if ok != 1 {
		t.Fatalf("expected ok=1, got %d", ok)
	}
}
