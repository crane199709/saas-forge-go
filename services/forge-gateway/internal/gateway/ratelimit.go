package gateway

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/redis/go-redis/v9"
)

// fixedWindowRateLimitScript 在单次 Redis 原子执行中完成租户计数累加与窗口过期时间初始化，
// 避免并发场景下 INCR 与 PEXPIRE 拆分导致键永不过期或跨实例计数竞态。
var fixedWindowRateLimitScript = redis.NewScript(`
local current = redis.call("INCR", KEYS[1])
if current == 1 then
	redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
local pttl = redis.call("PTTL", KEYS[1])
if pttl < 0 then
	redis.call("PEXPIRE", KEYS[1], ARGV[1])
	pttl = tonumber(ARGV[1])
end
return {current, pttl}
`)

// RedisTenantRateLimiter 基于 Redis 原子 Lua 固定窗口脚本实现多实例共享的按租户（tenant_id）限流。
type RedisTenantRateLimiter struct {
	client redis.Scripter
	prefix string
	window time.Duration
}

// NewRedisTenantRateLimiter 创建基于 Redis 的按租户限流器；window 默认为 1 秒。
func NewRedisTenantRateLimiter(client redis.Scripter, prefix string, window time.Duration) *RedisTenantRateLimiter {
	if window <= 0 {
		window = time.Second
	}
	return &RedisTenantRateLimiter{
		client: client,
		prefix: prefix,
		window: window,
	}
}

// Allow 为指定 tenantID 扣减当前窗口的 1 次额度；若超出 limit 则返回 allowed=false 及向上取整的 retryAfterSec。
func (l *RedisTenantRateLimiter) Allow(ctx context.Context, tenantID string, limit int) (bool, int, error) {
	if l == nil || l.client == nil {
		return false, 0, fmt.Errorf("gateway: rate limiter redis client is nil")
	}
	if limit <= 0 {
		return false, int(math.Ceil(l.window.Seconds())), nil
	}

	key := auth.TenantRateLimitKey(l.prefix, tenantID)
	windowMs := l.window.Milliseconds()
	if windowMs <= 0 {
		windowMs = 1000
	}

	res, err := fixedWindowRateLimitScript.Run(ctx, l.client, []string{key}, windowMs).Int64Slice()
	if err != nil {
		return false, 0, fmt.Errorf("gateway: redis rate limit eval: %w", err)
	}
	if len(res) != 2 {
		return false, 0, fmt.Errorf("gateway: unexpected rate limit script result length %d", len(res))
	}

	current := res[0]
	pttlMs := res[1]
	if current <= int64(limit) {
		return true, 0, nil
	}

	retryAfter := int(math.Ceil(float64(pttlMs) / 1000.0))
	if retryAfter < 1 {
		retryAfter = 1
	}
	return false, retryAfter, nil
}
