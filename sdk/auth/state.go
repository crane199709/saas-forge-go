package auth

import (
	"fmt"
	"slices"
	"strings"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
)

const (
	// Tenant Lifecycle 中允许常规业务访问的租户状态（其余状态如 pending/suspended/expired/archived/deleted 均不可访问）。
	TenantStatusActive = "active"
	TenantStatusTrial  = "trial"

	// Membership 与 Operator 允许常规访问的活动状态。
	MembershipStatusActive = "active"
	OperatorStatusActive   = "active"

	// 网关验签并完成实时状态校验后，向下游透传的标准安全上下文请求头。
	// 网关在转发前必须剥离外部请求自带的同名请求头，防止客户端伪造身份上下文。
	HeaderRealm             = "X-Forge-Realm"
	HeaderSubject           = "X-Forge-Subject"
	HeaderTenantID          = "X-Forge-Tenant-Id"
	HeaderIdentityID        = "X-Forge-Identity-Id"
	HeaderMembershipID      = "X-Forge-Membership-Id"
	HeaderMembershipVersion = "X-Forge-Membership-Version"
	HeaderOperatorID        = "X-Forge-Operator-Id"
	HeaderOperatorVersion   = "X-Forge-Operator-Version"
	HeaderSessionID         = "X-Forge-Session-Id"
	HeaderClientIP          = "X-Forge-Client-Ip"
)

// forwardedSecurityHeaders 保存全部由网关独占写入的安全上下文请求头，保持包内私有以防外部篡改。
var forwardedSecurityHeaders = [...]string{
	HeaderRealm,
	HeaderSubject,
	HeaderTenantID,
	HeaderIdentityID,
	HeaderMembershipID,
	HeaderMembershipVersion,
	HeaderOperatorID,
	HeaderOperatorVersion,
	HeaderSessionID,
	HeaderClientIP,
}

// ForwardedSecurityHeaders 返回由网关独占写入的安全上下文请求头清单的独立副本。
// 入站请求若携带其中任意请求头，网关必须在鉴权和转发前统一清除。
func ForwardedSecurityHeaders() []string {
	return slices.Clone(forwardedSecurityHeaders[:])
}

// TenantStatusAccessible 判断租户当前生命周期状态是否允许其 Membership 正常访问。
// 按 GLOSSARY.md 约定，仅试用（trial）与正常（active）状态可访问，缺失或其他任何状态均拒绝。
func TenantStatusAccessible(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case TenantStatusActive, TenantStatusTrial:
		return true
	default:
		return false
	}
}

// MembershipStatusAccessible 判断 Membership 状态是否处于允许访问的活动态。
func MembershipStatusAccessible(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), MembershipStatusActive)
}

// OperatorStatusAccessible 判断 Platform Realm 中 Operator 状态是否处于允许访问的活动态。
func OperatorStatusAccessible(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), OperatorStatusActive)
}

// MembershipVersionKey 返回 Redis 中存放指定 Membership 当前版本号的键名。
// 由 forge-core 写入并在权限或成员状态变更时递增，forge-gateway 每次请求只读比对。
func MembershipVersionKey(prefix, tenantID, membershipID string) string {
	return fmt.Sprintf("%siam:%s:membership:%s:version", prefix, tenantID, membershipID)
}

// MembershipStatusKey 返回 Redis 中存放指定 Membership 当前状态的键名。
func MembershipStatusKey(prefix, tenantID, membershipID string) string {
	return fmt.Sprintf("%siam:%s:membership:%s:status", prefix, tenantID, membershipID)
}

// TenantStatusKey 返回 Redis 中存放指定 Tenant 当前生命周期状态的键名。
func TenantStatusKey(prefix, tenantID string) string {
	return fmt.Sprintf("%siam:%s:status", prefix, tenantID)
}

// OperatorVersionKey 返回 Redis 中存放 Platform Realm Operator 当前版本号的键名。
func OperatorVersionKey(prefix, operatorID string) string {
	return fmt.Sprintf("%siam:platform:operator:%s:version", prefix, operatorID)
}

// OperatorStatusKey 返回 Redis 中存放 Platform Realm Operator 当前状态的键名。
func OperatorStatusKey(prefix, operatorID string) string {
	return fmt.Sprintf("%siam:platform:operator:%s:status", prefix, operatorID)
}

// TenantRateLimitKey 返回网关按 Tenant 执行限流时在 Redis 中使用的窗口计数键名。
func TenantRateLimitKey(prefix, tenantID string) string {
	return fmt.Sprintf("%sgateway:ratelimit:tenant:%s", prefix, tenantID)
}

// SessionRevokedKey 返回 Redis 中存放单会话（sid）吊销标记的键名。
// 登出或 Refresh Token 重放撤销整条会话族时由 forge-core 写入（TTL 与 Access Token 有效期对齐），
// forge-gateway 在同一发 MGET 中核对，实现单会话即时失效且不影响同一主体其他设备会话。
func SessionRevokedKey(prefix string, realm authctx.Realm, sessionID string) string {
	return fmt.Sprintf("%siam:%s:session:%s:revoked", prefix, realm, sessionID)
}
