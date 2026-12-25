// Package authctx holds the explicit context.Context types for authenticated
// principals, realms, Active Tenant scoping, and audit actors shared across
// Forge SDK packages without introducing heavy transitive dependencies.
package authctx

import (
	"context"
	"strings"
)

// Realm identifies one of the two physically isolated authentication realms.
type Realm string

const (
	// RealmPlatform is the Platform Realm used by Operators.
	RealmPlatform Realm = "platform"
	// RealmTenant is the Tenant Realm used by Identities and their Memberships.
	RealmTenant Realm = "tenant"
)

// Principal represents the verified authentication context extracted from a
// JWT or internal session.
type Principal struct {
	Realm             Realm
	Subject           string
	Issuer            string
	IdentityID        string
	MembershipID      string
	MembershipVersion int64
	ActiveTenantID    string
	OperatorID        string
	SessionID         string
	TokenID           string
}

// ActorID returns the canonical identifier used to populate audit columns
// (created_by / updated_by) for this principal.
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

type (
	principalKey    struct{}
	activeTenantKey struct{}
	actorIDKey      struct{}
)

// WithPrincipal stores p in ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom extracts the verified Principal from ctx, if present.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// WithActiveTenant explicitly binds an Active Tenant ID to ctx. This is used
// by Tenant Tasks, Provisioning flows, and tests when no HTTP Principal exists.
func WithActiveTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, activeTenantKey{}, strings.TrimSpace(tenantID))
}

// ActiveTenantFrom returns the Active Tenant ID bound to ctx. An explicit
// WithActiveTenant value takes precedence; otherwise, a Tenant Realm Principal's
// ActiveTenantID is returned. Platform Realm principals never expose an Active
// Tenant.
func ActiveTenantFrom(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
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

// WithActorID explicitly binds an audit actor identifier to ctx (e.g., for
// background jobs or system provisioning).
func WithActorID(ctx context.Context, actorID string) context.Context {
	return context.WithValue(ctx, actorIDKey{}, strings.TrimSpace(actorID))
}

// ActorIDFrom extracts the audit actor identifier from ctx, preferring an
// explicit WithActorID value and falling back to the verified Principal.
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
