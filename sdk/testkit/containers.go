// Package testkit provides shared testcontainers-go fixtures with per-test
// isolation for PostgreSQL 17, Redis 8, NATS JetStream, and S3-compatible
// object storage.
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

type sharedFixture[T any] struct {
	once sync.Once
	val  *T
	err  error
}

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

// StartContainer starts a testcontainers-go container and retries transient
// Ryuk reaper startup races that occur when `go test ./...` executes multiple
// test packages in parallel under the same test session.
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
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 250 * time.Millisecond):
		}
	}
	return nil, lastErr
}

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

// CleanupAll terminates all shared containers started in the current test
// process. Call it from TestMain after m.Run() completes.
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

func randomHex(numBytes int) string {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("testkit: generate random bytes: %v", err))
	}
	return hex.EncodeToString(buf)
}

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
