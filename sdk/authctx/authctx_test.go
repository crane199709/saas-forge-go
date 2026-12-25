package authctx_test

import (
	"context"
	"testing"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
)

func TestPrincipalAndActiveTenantContext(t *testing.T) {
	ctx := context.Background()

	if _, ok := authctx.PrincipalFrom(ctx); ok {
		t.Fatal("expected no principal on empty context")
	}
	if _, ok := authctx.ActiveTenantFrom(ctx); ok {
		t.Fatal("expected no active tenant on empty context")
	}

	tenantPrincipal := authctx.Principal{
		Realm:             authctx.RealmTenant,
		Subject:           "id-1",
		IdentityID:        "id-1",
		MembershipID:      "mem-1",
		MembershipVersion: 3,
		ActiveTenantID:    "01950000-0000-7000-8000-000000000001",
	}
	ctx = authctx.WithPrincipal(ctx, tenantPrincipal)

	got, ok := authctx.PrincipalFrom(ctx)
	if !ok || got.MembershipID != "mem-1" || got.MembershipVersion != 3 {
		t.Fatalf("unexpected principal: %#v (ok=%v)", got, ok)
	}
	tid, ok := authctx.ActiveTenantFrom(ctx)
	if !ok || tid != tenantPrincipal.ActiveTenantID {
		t.Fatalf("ActiveTenantFrom = (%q, %v), want %q", tid, ok, tenantPrincipal.ActiveTenantID)
	}
	actor, ok := authctx.ActorIDFrom(ctx)
	if !ok || actor != "mem-1" {
		t.Fatalf("ActorIDFrom = (%q, %v), want mem-1", actor, ok)
	}
}

func TestPlatformPrincipalDoesNotLeakActiveTenant(t *testing.T) {
	ctx := authctx.WithPrincipal(context.Background(), authctx.Principal{
		Realm:          authctx.RealmPlatform,
		Subject:        "op-1",
		OperatorID:     "op-1",
		ActiveTenantID: "should-be-ignored-for-platform",
	})

	if _, ok := authctx.ActiveTenantFrom(ctx); ok {
		t.Fatal("platform principal must not expose an Active Tenant")
	}
	actor, ok := authctx.ActorIDFrom(ctx)
	if !ok || actor != "op-1" {
		t.Fatalf("ActorIDFrom = (%q, %v), want op-1", actor, ok)
	}
}

func TestExplicitActiveTenantAndActorForBackgroundTasks(t *testing.T) {
	ctx := authctx.WithActiveTenant(context.Background(), "01950000-0000-7000-8000-000000000002")
	ctx = authctx.WithActorID(ctx, "system:provisioning")

	tid, ok := authctx.ActiveTenantFrom(ctx)
	if !ok || tid != "01950000-0000-7000-8000-000000000002" {
		t.Fatalf("ActiveTenantFrom = (%q, %v)", tid, ok)
	}
	actor, ok := authctx.ActorIDFrom(ctx)
	if !ok || actor != "system:provisioning" {
		t.Fatalf("ActorIDFrom = (%q, %v)", actor, ok)
	}
}
