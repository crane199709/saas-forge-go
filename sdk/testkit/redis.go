package testkit

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const redisImage = "redis:8.8.1"

// RedisFixture holds connection metadata for the process-shared Redis 8
// container.
type RedisFixture struct {
	Addr string
}

// IsolatedRedis binds a Redis client to a unique per-test key prefix and cleans
// up keys under that prefix when the test completes.
type IsolatedRedis struct {
	Addr   string
	Prefix string
	Client *redis.Client
}

// Key prefixes a logical Redis key with the test's isolated namespace.
func (r *IsolatedRedis) Key(name string) string {
	return r.Prefix + name
}

var (
	redisOnce    sync.Once
	redisFixture *RedisFixture
	redisErr     error
)

// SharedRedis returns the process-shared Redis 8 container fixture, starting it
// lazily on first use.
func SharedRedis(t testing.TB) *RedisFixture {
	t.Helper()
	redisOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), containerStartupTimeout)
		defer cancel()

		req := testcontainers.ContainerRequest{
			Image:        redisImage,
			ExposedPorts: []string{"6379/tcp"},
			Cmd:          []string{"redis-server", "--appendonly", "yes"},
			WaitingFor: wait.ForAll(
				wait.ForLog("Ready to accept connections"),
				wait.ForListeningPort("6379/tcp"),
			).WithDeadline(containerStartupTimeout),
		}
		container, err := StartContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: req,
			Started:          true,
		})
		if err != nil {
			redisErr = fmt.Errorf("start redis container: %w", err)
			return
		}
		registerContainer(container)

		host, err := container.Host(ctx)
		if err != nil {
			redisErr = fmt.Errorf("redis host: %w", err)
			return
		}
		mappedPort, err := container.MappedPort(ctx, "6379/tcp")
		if err != nil {
			redisErr = fmt.Errorf("redis port: %w", err)
			return
		}
		redisFixture = &RedisFixture{
			Addr: fmt.Sprintf("%s:%s", host, mappedPort.Port()),
		}
	})
	if redisErr != nil {
		t.Fatalf("testkit: %v", redisErr)
	}
	return redisFixture
}

// NewIsolatedPrefix allocates a unique Redis key prefix and returns a ready
// client whose keys are automatically deleted on test cleanup.
func (f *RedisFixture) NewIsolatedPrefix(t testing.TB) *IsolatedRedis {
	t.Helper()
	prefix := fmt.Sprintf("t:%s:", randomHex(6))
	client := redis.NewClient(&redis.Options{Addr: f.Addr})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		t.Fatalf("testkit: ping redis %s: %v", f.Addr, err)
	}

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()

		var cursor uint64
		for {
			keys, next, err := client.Scan(cleanCtx, cursor, prefix+"*", 200).Result()
			if err != nil {
				break
			}
			if len(keys) > 0 {
				_ = client.Del(cleanCtx, keys...).Err()
			}
			cursor = next
			if cursor == 0 {
				break
			}
		}
		_ = client.Close()
	})

	return &IsolatedRedis{
		Addr:   f.Addr,
		Prefix: prefix,
		Client: client,
	}
}
