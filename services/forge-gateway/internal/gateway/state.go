package gateway

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/redis/go-redis/v9"
)

// RedisStateVerifier 通过单次 Redis MGET 实时核对已验签主体对应的状态与版本号：
// - Tenant Realm：核对 Membership version、Membership 状态（必须 active）与 Tenant 状态（必须 active 或 trial）；
// - Platform Realm：核对 Operator 状态（必须 active）与 Operator version（若令牌携带版本号）。
// Redis 不可用时严格按 fail-closed 策略返回 503（而非 401，避免瞬时故障触发前端误登出）。
type RedisStateVerifier struct {
	client redis.Cmdable
	prefix string
}

// NewRedisStateVerifier 创建基于 Redis 的实时状态校验器；prefix 可为空（测试环境可传入隔离前缀）。
func NewRedisStateVerifier(client redis.Cmdable, prefix string) *RedisStateVerifier {
	return &RedisStateVerifier{
		client: client,
		prefix: prefix,
	}
}

// Verify 核对主体的在线有效状态；任一项不匹配或状态非活动返回 401，Redis 故障返回 503。
func (v *RedisStateVerifier) Verify(ctx context.Context, p authctx.Principal) error {
	if v == nil || v.client == nil {
		return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "auth state store is not configured")
	}

	switch p.Realm {
	case authctx.RealmTenant:
		return v.verifyTenantPrincipal(ctx, p)
	case authctx.RealmPlatform:
		return v.verifyPlatformPrincipal(ctx, p)
	default:
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "unsupported token realm")
	}
}

func (v *RedisStateVerifier) verifyTenantPrincipal(ctx context.Context, p authctx.Principal) error {
	if p.ActiveTenantID == "" || p.MembershipID == "" || p.MembershipVersion <= 0 {
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "token missing required tenant membership claims")
	}

	keys := []string{
		auth.MembershipVersionKey(v.prefix, p.ActiveTenantID, p.MembershipID),
		auth.MembershipStatusKey(v.prefix, p.ActiveTenantID, p.MembershipID),
		auth.TenantStatusKey(v.prefix, p.ActiveTenantID),
	}
	checkSession := p.SessionID != ""
	if checkSession {
		keys = append(keys, auth.SessionRevokedKey(v.prefix, authctx.RealmTenant, p.SessionID))
	}
	vals, err := v.client.MGet(ctx, keys...).Result()
	if err != nil {
		// Redis 故障不得转换为 401：前端收到 401 会自动刷新令牌，而刷新同样依赖 Redis，容易导致雪崩或误登出。
		return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "auth state store unavailable").WithCause(err)
	}
	if len(vals) != len(keys) {
		return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "unexpected auth state response length")
	}

	if checkSession {
		if revoked, ok := redisStringValue(vals[3]); ok && revoked != "" {
			return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "session revoked")
		}
	}

	currentVersion, ok := redisStringValue(vals[0])
	if !ok || currentVersion != strconv.FormatInt(p.MembershipVersion, 10) {
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "membership version mismatch")
	}

	membershipStatus, ok := redisStringValue(vals[1])
	if !ok || !auth.MembershipStatusAccessible(membershipStatus) {
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "membership is not active")
	}

	tenantStatus, ok := redisStringValue(vals[2])
	if !ok || !auth.TenantStatusAccessible(tenantStatus) {
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "tenant is not active")
	}

	return nil
}

func (v *RedisStateVerifier) verifyPlatformPrincipal(ctx context.Context, p authctx.Principal) error {
	if p.OperatorID == "" || p.OperatorVersion <= 0 {
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "token missing required operator claims")
	}

	keys := []string{
		auth.OperatorStatusKey(v.prefix, p.OperatorID),
		auth.OperatorVersionKey(v.prefix, p.OperatorID),
	}
	checkSession := p.SessionID != ""
	if checkSession {
		keys = append(keys, auth.SessionRevokedKey(v.prefix, authctx.RealmPlatform, p.SessionID))
	}
	vals, err := v.client.MGet(ctx, keys...).Result()
	if err != nil {
		return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "auth state store unavailable").WithCause(err)
	}
	if len(vals) != len(keys) {
		return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "unexpected auth state response length")
	}

	if checkSession {
		if revoked, ok := redisStringValue(vals[2]); ok && revoked != "" {
			return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "session revoked")
		}
	}

	operatorStatus, ok := redisStringValue(vals[0])
	if !ok || !auth.OperatorStatusAccessible(operatorStatus) {
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "operator is not active")
	}

	currentVersion, ok := redisStringValue(vals[1])
	if !ok || currentVersion != strconv.FormatInt(p.OperatorVersion, 10) {
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "operator version mismatch")
	}

	return nil
}

func redisStringValue(raw any) (string, bool) {
	if raw == nil {
		return "", false
	}
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v), true
	case []byte:
		return strings.TrimSpace(string(v)), true
	default:
		return strings.TrimSpace(fmt.Sprint(v)), true
	}
}
