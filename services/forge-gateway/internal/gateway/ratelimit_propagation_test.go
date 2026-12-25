package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/crane199709/saas-forge-go/sdk/testkit"
	"github.com/crane199709/saas-forge-go/services/forge-gateway/internal/gateway"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestTenantRateLimitFairnessAndContextPropagation(t *testing.T) {
	isolated := testkit.SharedRedis(t).NewIsolatedPrefix(t)
	ctx := context.Background()

	tenantIssuer := newTestTokenIssuer(t, "https://auth.example.com/iam", "tenant-rl")
	platformIssuer := newTestTokenIssuer(t, "https://auth.example.com/platform", "platform-rl")

	verifier, err := auth.NewVerifier(
		auth.RealmConfig{
			Realm:     authctx.RealmTenant,
			Issuer:    tenantIssuer.issuer,
			StaticSet: tenantIssuer.pubSet,
		},
		auth.RealmConfig{
			Realm:     authctx.RealmPlatform,
			Issuer:    platformIssuer.issuer,
			StaticSet: platformIssuer.pubSet,
		},
	)
	if err != nil {
		t.Fatalf("auth.NewVerifier: %v", err)
	}

	// 捕获下游收到的请求头，用来验证 traceparent 与标准安全上下文透传及防伪造清理。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/demo/v1/items/123" && r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		captured := map[string]string{
			"traceparent":           r.Header.Get("traceparent"),
			auth.HeaderRealm:        r.Header.Get(auth.HeaderRealm),
			auth.HeaderSubject:      r.Header.Get(auth.HeaderSubject),
			auth.HeaderTenantID:     r.Header.Get(auth.HeaderTenantID),
			auth.HeaderIdentityID:   r.Header.Get(auth.HeaderIdentityID),
			auth.HeaderMembershipID: r.Header.Get(auth.HeaderMembershipID),
			auth.HeaderMembershipVersion: r.Header.Get(auth.HeaderMembershipVersion),
			auth.HeaderOperatorID:   r.Header.Get(auth.HeaderOperatorID),
			auth.HeaderSessionID:    r.Header.Get(auth.HeaderSessionID),
			auth.HeaderClientIP:     r.Header.Get(auth.HeaderClientIP),
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(captured)
	}))
	defer upstream.Close()

	const (
		tenantA      = "01950000-0000-7000-8000-00000000000a"
		membershipA  = "01950000-0000-7000-8000-00000000001a"
		identityA    = "01950000-0000-7000-8000-00000000011a"
		tenantB      = "01950000-0000-7000-8000-00000000000b"
		membershipB  = "01950000-0000-7000-8000-00000000001b"
		identityB    = "01950000-0000-7000-8000-00000000011b"
		operatorID   = "01950000-0000-7000-8000-00000000099f"
		fixedTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	)

	mustSetRedis(t, ctx, isolated.Client, auth.MembershipVersionKey(isolated.Prefix, tenantA, membershipA), "1")
	mustSetRedis(t, ctx, isolated.Client, auth.MembershipStatusKey(isolated.Prefix, tenantA, membershipA), auth.MembershipStatusActive)
	mustSetRedis(t, ctx, isolated.Client, auth.TenantStatusKey(isolated.Prefix, tenantA), auth.TenantStatusActive)
	mustSetRedis(t, ctx, isolated.Client, auth.MembershipVersionKey(isolated.Prefix, tenantB, membershipB), "1")
	mustSetRedis(t, ctx, isolated.Client, auth.MembershipStatusKey(isolated.Prefix, tenantB, membershipB), auth.MembershipStatusActive)
	mustSetRedis(t, ctx, isolated.Client, auth.TenantStatusKey(isolated.Prefix, tenantB), auth.TenantStatusActive)
	mustSetRedis(t, ctx, isolated.Client, auth.OperatorVersionKey(isolated.Prefix, operatorID), "1")
	mustSetRedis(t, ctx, isolated.Client, auth.OperatorStatusKey(isolated.Prefix, operatorID), auth.OperatorStatusActive)

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	defer func() { _ = tp.Shutdown(ctx) }()

	rateWindow := 5 * time.Second
	limiter := gateway.NewRedisTenantRateLimiter(isolated.Client, isolated.Prefix, rateWindow)

	gw, err := gateway.New(gateway.Options{
		Routes: gateway.RoutesConfig{
			Services: []gateway.ServiceRoute{
				{Prefix: "/demo", Upstream: upstream.URL, Realm: authctx.RealmTenant},
				{Prefix: "/platform", Upstream: upstream.URL, Realm: authctx.RealmPlatform},
			},
			TenantRateLimits: map[string]int{
				tenantB: 1,
			},
		},
		Verifier:     verifier,
		StateChecker: gateway.NewRedisStateVerifier(isolated.Client, isolated.Prefix),
		RateLimiter:  limiter,
		RateLimit: gateway.RateLimitConfig{
			DefaultLimit: 2,
			Window:       rateWindow,
		},
		TrustedProxies: []string{"::ffff:127.0.0.1"},
		TracerProvider: tp,
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}
	defer gw.Close()

	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	tokenA := tenantIssuer.sign(t, map[string]any{
		"sub":                       identityA,
		auth.ClaimRealm:             string(authctx.RealmTenant),
		auth.ClaimTenantID:          tenantA,
		auth.ClaimIdentityID:        identityA,
		auth.ClaimMembershipID:      membershipA,
		auth.ClaimMembershipVersion: 1,
		auth.ClaimSessionID:         "sess-a",
	}, time.Now().Add(5*time.Minute))

	tokenB := tenantIssuer.sign(t, map[string]any{
		"sub":                       identityB,
		auth.ClaimRealm:             string(authctx.RealmTenant),
		auth.ClaimTenantID:          tenantB,
		auth.ClaimIdentityID:        identityB,
		auth.ClaimMembershipID:      membershipB,
		auth.ClaimMembershipVersion: 1,
		auth.ClaimSessionID:         "sess-b",
	}, time.Now().Add(5*time.Minute))

	platformToken := platformIssuer.sign(t, map[string]any{
		"sub":                     operatorID,
		auth.ClaimRealm:           string(authctx.RealmPlatform),
		auth.ClaimOperatorID:      operatorID,
		auth.ClaimOperatorVersion: 1,
	}, time.Now().Add(5*time.Minute))

	// 1. Tenant A 第 1 次请求：附带 traceparent、可信代理 XFF（含畸形项验证过滤）与伪造的 X-Forge-* 头。
	req1, _ := http.NewRequest(http.MethodGet, srv.URL+"/demo/v1/echo", nil)
	req1.Header.Set("Authorization", "Bearer "+tokenA)
	req1.Header.Set("traceparent", "00-"+fixedTraceID+"-00f067aa0ba902b7-01")
	req1.Header.Set("X-Forwarded-For", "198.51.100.7, unknown, 127.0.0.1")
	req1.Header.Set(auth.HeaderTenantID, "spoofed-tenant")
	req1.Header.Set(auth.HeaderOperatorID, "spoofed-operator")
	req1.Header.Set(auth.HeaderRealm, "platform")
	req1.Header.Set(auth.HeaderClientIP, "203.0.113.99")

	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("req1: %v", err)
	}
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("req1 status = %d, want 200", resp1.StatusCode)
	}
	if vals := resp1.Header.Values(telemetry.TraceIDHeader); len(vals) != 1 || vals[0] != fixedTraceID {
		t.Errorf("X-Trace-Id values = %v, want single [%q]", vals, fixedTraceID)
	}
	var gotHeaders map[string]string
	if err := json.NewDecoder(resp1.Body).Decode(&gotHeaders); err != nil {
		t.Fatalf("decode echoed headers: %v", err)
	}
	_ = resp1.Body.Close()

	if !strings.HasPrefix(gotHeaders["traceparent"], "00-"+fixedTraceID+"-") {
		t.Errorf("downstream traceparent = %q, want prefix 00-%s-", gotHeaders["traceparent"], fixedTraceID)
	}
	if gotHeaders[auth.HeaderRealm] != string(authctx.RealmTenant) {
		t.Errorf("HeaderRealm = %q, want tenant", gotHeaders[auth.HeaderRealm])
	}
	if gotHeaders[auth.HeaderTenantID] != tenantA {
		t.Errorf("HeaderTenantID = %q, want %q", gotHeaders[auth.HeaderTenantID], tenantA)
	}
	if gotHeaders[auth.HeaderMembershipID] != membershipA || gotHeaders[auth.HeaderMembershipVersion] != "1" {
		t.Errorf("unexpected membership headers: %+v", gotHeaders)
	}
	if gotHeaders[auth.HeaderOperatorID] != "" {
		t.Errorf("spoofed operator header should be stripped, got %q", gotHeaders[auth.HeaderOperatorID])
	}
	if gotHeaders[auth.HeaderClientIP] != "198.51.100.7" {
		t.Errorf("expected trusted-proxy resolved client IP 198.51.100.7 (skipping malformed XFF), got %q", gotHeaders[auth.HeaderClientIP])
	}

	// 2. Tenant A 第 2 次请求（DELETE 返回 204 No Content）：消耗第 2 个配额，并确认 204 携带唯一一条 X-Trace-Id。
	req2, _ := http.NewRequest(http.MethodDelete, srv.URL+"/demo/v1/items/123", nil)
	req2.Header.Set("Authorization", "Bearer "+tokenA)
	req2.Header.Set("traceparent", "00-"+fixedTraceID+"-00f067aa0ba902b7-01")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("req2: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusNoContent {
		t.Fatalf("req2 status = %d, want 204", resp2.StatusCode)
	}
	if vals := resp2.Header.Values(telemetry.TraceIDHeader); len(vals) != 1 || vals[0] != fixedTraceID {
		t.Errorf("204 response X-Trace-Id values = %v, want single [%q]", vals, fixedTraceID)
	}

	// 3. Tenant A 第 3 次请求（即使尝试伪造 X-Forge-Tenant-Id 为 Tenant B）应被按租户限流拒绝：429 + Retry-After + RFC 9457。
	req3, _ := http.NewRequest(http.MethodGet, srv.URL+"/demo/v1/echo", nil)
	req3.Header.Set("Authorization", "Bearer "+tokenA)
	req3.Header.Set(auth.HeaderTenantID, tenantB)
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatalf("req3: %v", err)
	}
	defer func() { _ = resp3.Body.Close() }()
	retryAfter, convErr := strconv.Atoi(resp3.Header.Get("Retry-After"))
	if convErr != nil || retryAfter < 1 {
		t.Errorf("expected positive integer Retry-After header, got %q", resp3.Header.Get("Retry-After"))
	}
	assertProblemResponse(t, resp3, http.StatusTooManyRequests, rest.CodeRateLimitExceeded)

	// 4. Tenant B 拥有独立额度（覆盖值为 1）：第 1 次正常放行，第 2 次触发 429，互不干扰。
	reqB1, _ := http.NewRequest(http.MethodGet, srv.URL+"/demo/v1/echo", nil)
	reqB1.Header.Set("Authorization", "Bearer "+tokenB)
	respB1, err := http.DefaultClient.Do(reqB1)
	if err != nil {
		t.Fatalf("reqB1: %v", err)
	}
	_ = respB1.Body.Close()
	if respB1.StatusCode != http.StatusOK {
		t.Fatalf("tenant B first request status = %d, want 200", respB1.StatusCode)
	}

	reqB2, _ := http.NewRequest(http.MethodGet, srv.URL+"/demo/v1/echo", nil)
	reqB2.Header.Set("Authorization", "Bearer "+tokenB)
	respB2, err := http.DefaultClient.Do(reqB2)
	if err != nil {
		t.Fatalf("reqB2: %v", err)
	}
	defer func() { _ = respB2.Body.Close() }()
	assertProblemResponse(t, respB2, http.StatusTooManyRequests, rest.CodeRateLimitExceeded)

	// 5. Platform Realm 请求无租户上下文，不受租户限流影响（连续发送 3 次均放行）。
	for i := range 3 {
		pReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/platform/v1/tenants", nil)
		pReq.Header.Set("Authorization", "Bearer "+platformToken)
		pResp, pErr := http.DefaultClient.Do(pReq)
		if pErr != nil {
			t.Fatalf("platform req %d: %v", i, pErr)
		}
		_ = pResp.Body.Close()
		if pResp.StatusCode != http.StatusOK {
			t.Fatalf("platform req %d status = %d, want 200", i, pResp.StatusCode)
		}
	}
}
