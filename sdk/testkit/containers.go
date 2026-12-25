// Package testkit 基于 testcontainers-go 为集成测试提供进程内复用的基础设施容器夹具（Fixture），
// 覆盖 PostgreSQL 17、Redis 8、NATS JetStream 与兼容 S3 的对象存储，并为每个测试提供独立的库/前缀/流/桶隔离。
package testkit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
)

const containerStartupTimeout = 2 * time.Minute

// sharedFixture 使用泛型 + sync.Once 实现进程级懒加载单例：
// 同一测试进程内多个并发用例调用 SharedPostgres/SharedRedis 等时，对应容器只启动一次，之后直接复用。
type sharedFixture[T any] struct {
	once sync.Once
	val  *T
	err  error
}

// get 在首次调用时执行 initFn 启动共享容器；若启动失败则直接标记当前测试失败。
func (s *sharedFixture[T]) get(t testing.TB, initFn func(ctx context.Context) (*T, error)) *T {
	t.Helper()
	s.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), containerStartupTimeout)
		defer cancel()
		s.val, s.err = initFn(ctx)
	})
	if s.err != nil {
		t.Fatalf("testkit: %v", s.err)
	}
	return s.val
}

// startAndResolvePort 启动容器、登记到全局清理列表，并返回宿主机地址与映射后的随机端口。
func startAndResolvePort(
	ctx context.Context,
	name string,
	req testcontainers.ContainerRequest,
	port string,
) (host string, mappedPort string, err error) {
	container, err := StartContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		return "", "", fmt.Errorf("start %s container: %w", name, err)
	}
	registerContainer(container)

	host, err = container.Host(ctx)
	if err != nil {
		return "", "", fmt.Errorf("%s host: %w", name, err)
	}
	mp, err := container.MappedPort(ctx, port)
	if err != nil {
		return "", "", fmt.Errorf("%s port: %w", name, err)
	}
	return host, mp.Port(), nil
}

// StartContainer 启动一个 testcontainers-go 容器，并对 Ryuk 清理守护容器的瞬时竞态错误自动重试。
// 当 `go test ./...` 并行运行多个测试包时，多个进程可能同时争抢启动同一个 Ryuk reaper，
// 通过线性退避重试可以避免偶发失败。
func StartContainer(ctx context.Context, req testcontainers.GenericContainerRequest) (testcontainers.Container, error) {
	const maxAttempts = 6
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		c, err := testcontainers.GenericContainer(ctx, req)
		if err == nil {
			return c, nil
		}
		lastErr = err
		if !isTransientReaperRace(err) {
			return nil, err
		}
		// 使用 select 同时监听 context 取消与退避定时器，避免测试超时时死等。
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 250 * time.Millisecond):
		}
	}
	return nil, lastErr
}

// isTransientReaperRace 判断错误是否为 testcontainers Ryuk reaper 并发启动引发的可重试瞬态错误。
func isTransientReaperRace(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "reaper") &&
		(strings.Contains(msg, `unexpected container status "created"`) ||
			strings.Contains(msg, "already in use"))
}

var (
	cleanupMu  sync.Mutex
	containers []testcontainers.Container
)

func registerContainer(c testcontainers.Container) {
	cleanupMu.Lock()
	defer cleanupMu.Unlock()
	containers = append(containers, c)
}

// CleanupAll 销毁当前测试进程中启动的所有共享容器。
// 应在测试包的 TestMain 中、m.Run() 返回之后调用，确保测试结束后及时释放 Docker 资源。
func CleanupAll() {
	cleanupMu.Lock()
	active := containers
	containers = nil
	cleanupMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, c := range active {
		_ = c.Terminate(ctx)
	}
}

// randomHex 生成指定字节数的随机十六进制后缀，用于构造隔离的数据库名、Redis 前缀、NATS 流名和 S3 桶名。
func randomHex(numBytes int) string {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("testkit: generate random bytes: %v", err))
	}
	return hex.EncodeToString(buf)
}

// sanitizeIdentifier 将服务名清洗为仅含小写字母、数字和下划线的合法标识符，避免拼接 SQL/主题名时出错。
func sanitizeIdentifier(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" {
		return "svc"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "s_" + out
	}
	return out
}
