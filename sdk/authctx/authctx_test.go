// Package authctx_test 使用外部测试包（包名带 _test 后缀），
// 仅通过导出的公开 API 对 authctx 进行黑盒测试。
package authctx_test

import (
	"context"
	"testing"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
)

// TestPrincipalAndActiveTenantContext 验证租户域 Principal 存入 context 后，
// 能正确读取认证主体、当前租户（Active Tenant）与审计操作人（优先取 MembershipID）。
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

// TestPlatformPrincipalDoesNotLeakActiveTenant 验证即使 Platform Realm 主体中误填了
// ActiveTenantID，ActiveTenantFrom 也必须忽略它，防止平台域越权关联租户上下文。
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

// TestExplicitActiveTenantAndActorForBackgroundTasks 验证后台任务/系统开通流程在没有
// Principal 时，可以通过显式绑定 Active Tenant 与 ActorID 驱动下游数据库和审计逻辑。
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
