// Package authctx 定义用于在 context.Context 中显式传递认证主体（Principal）、
// 域（Realm）、当前租户（Active Tenant）与审计操作人（Actor）的轻量类型。
// 将这些核心类型独立拆包，是为了让 Forge SDK 各子包共享上下文契约，同时避免引入重量级传递依赖。
package authctx

import (
	"context"
	"strings"
)

// Realm 标识系统中物理隔离的两个认证域之一（Platform Realm 或 Tenant Realm）。
type Realm string

const (
	// RealmPlatform 表示平台运营人员（Operator）使用的 Platform Realm（平台域）。
	RealmPlatform Realm = "platform"
	// RealmTenant 表示身份（Identity）及其成员关系（Membership）使用的 Tenant Realm（租户域）。
	RealmTenant Realm = "tenant"
)

// Principal 表示已通过校验的认证主体上下文，通常由 JWT 验签中间件或内部会话解析后注入。
type Principal struct {
	Realm             Realm  // 所属认证域（platform 或 tenant）
	Subject           string // JWT 标准 sub 声明，代表主体唯一标识
	Issuer            string // JWT 签发者（iss）
	IdentityID        string // 全局身份（Identity）ID，仅 Tenant Realm 有值
	MembershipID      string // 租户内成员关系（Membership）ID，仅 Tenant Realm 有值
	MembershipVersion int64  // Membership 版本号，用于网关经 Redis 校验令牌即时失效
	ActiveTenantID    string // 当前租户（Active Tenant）ID，仅 Tenant Realm 有值
	OperatorID        string // 平台运营人员（Operator）ID，仅 Platform Realm 有值
	OperatorVersion   int64  // Operator 版本号，用于网关经 Redis 校验平台令牌即时失效
	SessionID         string // 会话 ID（sid）
	TokenID           string // 令牌唯一 ID（jti）
}

// ActorID 返回用于写入数据库审计字段（created_by / updated_by）的规范操作人标识。
// Platform Realm 优先取 OperatorID，Tenant Realm 优先取 MembershipID（其次 IdentityID），
// 最终兜底回退到 Subject。
func (p Principal) ActorID() string {
	switch p.Realm {
	case RealmPlatform:
		if id := strings.TrimSpace(p.OperatorID); id != "" {
			return id
		}
	case RealmTenant:
		if id := strings.TrimSpace(p.MembershipID); id != "" {
			return id
		}
		if id := strings.TrimSpace(p.IdentityID); id != "" {
			return id
		}
	}
	return strings.TrimSpace(p.Subject)
}

// 使用未导出的空结构体（struct{}）作为 context.WithValue 的键，是 Go 中的标准惯用法：
// 1. 空结构体不占用额外内存（0 字节）；
// 2. 非导出类型保证外部包无法构造相同键，彻底避免不同包之间的 context key 冲突。
type (
	principalKey    struct{}
	activeTenantKey struct{}
	actorIDKey      struct{}
)

// WithPrincipal 将已校验的认证主体 p 存入 ctx 并返回派生的新 context（Go 的 context 是不可变的）。
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom 从 ctx 中提取已校验的 Principal；若不存在则返回零值和 false。
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	// 类型断言（comma-ok 模式）：安全地将 any 还原为 Principal，避免类型不匹配时 panic。
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// WithActiveTenant 显式将当前租户（Active Tenant）ID 绑定到 ctx 中。
// 主要用于按租户任务（Tenant Task）、租户开通（Provisioning）流程及测试等没有 HTTP Principal 的场景。
func WithActiveTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, activeTenantKey{}, strings.TrimSpace(tenantID))
}

// ActiveTenantFrom 返回绑定在 ctx 中的当前租户（Active Tenant）ID。
// 解析优先级：显式调用 WithActiveTenant 设置的值最高；否则当存在 Tenant Realm 的 Principal 时取其 ActiveTenantID。
// Platform Realm 的主体永远不会暴露 Active Tenant，防止平台域误操作租户数据。
func ActiveTenantFrom(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	// 若显式设置了 activeTenantKey，直接以此为准（即使为空字符串也明确返回未绑定，不再回退到 Principal）。
	if explicit, ok := ctx.Value(activeTenantKey{}).(string); ok {
		if explicit != "" {
			return explicit, true
		}
		return "", false
	}
	if p, ok := PrincipalFrom(ctx); ok && p.Realm == RealmTenant {
		if tid := strings.TrimSpace(p.ActiveTenantID); tid != "" {
			return tid, true
		}
	}
	return "", false
}

// WithActorID 显式将审计操作人标识绑定到 ctx 中（例如后台任务或系统开通流程）。
func WithActorID(ctx context.Context, actorID string) context.Context {
	return context.WithValue(ctx, actorIDKey{}, strings.TrimSpace(actorID))
}

// ActorIDFrom 从 ctx 中提取审计操作人标识；优先使用 WithActorID 显式绑定的值，
// 否则回退到已校验的 Principal.ActorID()。
func ActorIDFrom(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	if explicit, ok := ctx.Value(actorIDKey{}).(string); ok && explicit != "" {
		return explicit, true
	}
	if p, ok := PrincipalFrom(ctx); ok {
		if actor := p.ActorID(); actor != "" {
			return actor, true
		}
	}
	return "", false
}
