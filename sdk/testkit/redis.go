package testkit

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const redisImage = "redis:8.8.1"

// RedisFixture 保存进程内共享的 Redis 8 容器连接信息。
type RedisFixture struct {
	Addr string
}

// IsolatedRedis 将 Redis 客户端与当前测试独占的键前缀绑定，并在测试结束时自动清理该前缀下的所有键。
type IsolatedRedis struct {
	Addr   string
	Prefix string
	Client *redis.Client
}

// Key 为逻辑键名自动加上当前测试的隔离前缀，防止并行测试之间键名冲突。
func (r *IsolatedRedis) Key(name string) string {
	return r.Prefix + name
}

var sharedRedis sharedFixture[RedisFixture]

// SharedRedis 返回进程内共享的 Redis 8 容器夹具，首次调用时懒启动。
func SharedRedis(t testing.TB) *RedisFixture {
	t.Helper()
	return sharedRedis.get(t, func(ctx context.Context) (*RedisFixture, error) {
		req := testcontainers.ContainerRequest{
			Image:        redisImage,
			ExposedPorts: []string{"6379/tcp"},
			Cmd:          []string{"redis-server", "--appendonly", "yes"},
			WaitingFor: wait.ForAll(
				wait.ForLog("Ready to accept connections"),
				wait.ForListeningPort("6379/tcp"),
			).WithDeadline(containerStartupTimeout),
		}
		host, port, err := startAndResolvePort(ctx, "redis", req, "6379/tcp")
		if err != nil {
			return nil, err
		}
		return &RedisFixture{
			Addr: fmt.Sprintf("%s:%s", host, port),
		}, nil
	})
}

// NewIsolatedPrefix 分配一个随机 Redis 键前缀并返回已验证连通性的客户端；
// 测试结束后通过 SCAN 游标分批删除该前缀下的所有键并关闭客户端。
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

		// 使用非阻塞 SCAN 游标循环删除，避免 KEYS * 阻塞共享 Redis 实例。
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
