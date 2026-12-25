package auth_test

import (
	"testing"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
)

func TestStateKeysAndAccessibility(t *testing.T) {
	// 校验 Tenant Lifecycle 状态仅放行 active 与 trial，其余状态及缺失值一律拒绝。
	for _, allowed := range []string{"active", "ACTIVE", "trial", " Trial "} {
		if !auth.TenantStatusAccessible(allowed) {
			t.Errorf("expected tenant status %q to be accessible", allowed)
		}
	}
	for _, blocked := range []string{"", "pending", "suspended", "expired", "archived", "deleted"} {
		if auth.TenantStatusAccessible(blocked) {
			t.Errorf("expected tenant status %q to be blocked", blocked)
		}
	}

	if !auth.MembershipStatusAccessible("active") || auth.MembershipStatusAccessible("disabled") || auth.MembershipStatusAccessible("") {
		t.Fatalf("unexpected MembershipStatusAccessible behavior")
	}
	if !auth.OperatorStatusAccessible("active") || auth.OperatorStatusAccessible("suspended") || auth.OperatorStatusAccessible("") {
		t.Fatalf("unexpected OperatorStatusAccessible behavior")
	}

	if got, want := auth.MembershipVersionKey("t:1:", "ten-1", "mem-2"), "t:1:iam:ten-1:membership:mem-2:version"; got != want {
		t.Errorf("MembershipVersionKey = %q, want %q", got, want)
	}
	if got, want := auth.MembershipStatusKey("t:1:", "ten-1", "mem-2"), "t:1:iam:ten-1:membership:mem-2:status"; got != want {
		t.Errorf("MembershipStatusKey = %q, want %q", got, want)
	}
	if got, want := auth.TenantStatusKey("t:1:", "ten-1"), "t:1:iam:ten-1:status"; got != want {
		t.Errorf("TenantStatusKey = %q, want %q", got, want)
	}
	if got, want := auth.OperatorVersionKey("t:1:", "op-9"), "t:1:iam:platform:operator:op-9:version"; got != want {
		t.Errorf("OperatorVersionKey = %q, want %q", got, want)
	}
	if got, want := auth.OperatorStatusKey("t:1:", "op-9"), "t:1:iam:platform:operator:op-9:status"; got != want {
		t.Errorf("OperatorStatusKey = %q, want %q", got, want)
	}
	if got, want := auth.TenantRateLimitKey("t:1:", "ten-1"), "t:1:gateway:ratelimit:tenant:ten-1"; got != want {
		t.Errorf("TenantRateLimitKey = %q, want %q", got, want)
	}
	if got, want := auth.SessionRevokedKey("t:1:", authctx.RealmTenant, "sess-1"), "t:1:iam:tenant:session:sess-1:revoked"; got != want {
		t.Errorf("SessionRevokedKey(tenant) = %q, want %q", got, want)
	}
	if got, want := auth.SessionRevokedKey("t:1:", authctx.RealmPlatform, "psess-1"), "t:1:iam:platform:session:psess-1:revoked"; got != want {
		t.Errorf("SessionRevokedKey(platform) = %q, want %q", got, want)
	}

	// 验证 ForwardedSecurityHeaders 返回的是独立副本，外部修改不会污染后续调用。
	headers := auth.ForwardedSecurityHeaders()
	if len(headers) == 0 {
		t.Fatal("expected non-empty ForwardedSecurityHeaders")
	}
	origFirst := headers[0]
	headers[0] = "X-Tampered-Header"
	again := auth.ForwardedSecurityHeaders()
	if again[0] != origFirst {
		t.Fatalf("ForwardedSecurityHeaders mutated across calls: got %q, want %q", again[0], origFirst)
	}
}
