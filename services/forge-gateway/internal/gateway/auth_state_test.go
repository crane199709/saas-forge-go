package gateway_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/testkit"
	"github.com/crane199709/saas-forge-go/services/forge-gateway/internal/gateway"
	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"
	"github.com/redis/go-redis/v9"
)

// testTokenIssuer 构造用于网关集成测试的 RSA 签名器与静态 JWKS 公钥集。
type testTokenIssuer struct {
	issuer string
	priv   jwk.Key
	pubSet jwk.Set
}

func newTestTokenIssuer(t *testing.T, issuer, kid string) *testTokenIssuer {
	t.Helper()
	rawKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	priv, err := jwk.Import(rawKey)
	if err != nil {
		t.Fatalf("import priv jwk: %v", err)
	}
	_ = priv.Set(jwk.KeyIDKey, kid)
	_ = priv.Set(jwk.AlgorithmKey, jwa.RS256())
	_ = priv.Set(jwk.KeyUsageKey, jwk.ForSignature)

	pub, err := priv.PublicKey()
	if err != nil {
		t.Fatalf("derive pub jwk: %v", err)
	}
	set := jwk.NewSet()
	if err := set.AddKey(pub); err != nil {
		t.Fatalf("add pub key: %v", err)
	}
	return &testTokenIssuer{issuer: issuer, priv: priv, pubSet: set}
}

func (ti *testTokenIssuer) sign(t *testing.T, claims map[string]any, exp time.Time) string {
	t.Helper()
	b := jwt.NewBuilder().
		Issuer(ti.issuer).
		IssuedAt(time.Now().Add(-time.Minute)).
		Expiration(exp)
	for k, v := range claims {
		b.Claim(k, v)
	}
	tok, err := b.Build()
	if err != nil {
		t.Fatalf("build jwt: %v", err)
	}
	raw, err := jwt.Sign(tok, jwt.WithKey(jwa.RS256(), ti.priv))
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return string(raw)
}

func TestGatewayInternalBlockDualRealmAndRedisImmediateInvalidation(t *testing.T) {
	isolated := testkit.SharedRedis(t).NewIsolatedPrefix(t)
	ctx := context.Background()

	tenantIssuer := newTestTokenIssuer(t, "https://auth.example.com/iam", "tenant-k1")
	platformIssuer := newTestTokenIssuer(t, "https://auth.example.com/platform", "platform-k1")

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

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"path":"` + r.URL.Path + `"}`))
	}))
	defer upstream.Close()

	stateVerifier := gateway.NewRedisStateVerifier(isolated.Client, isolated.Prefix)

	gw, err := gateway.New(gateway.Options{
		Routes: gateway.RoutesConfig{
			Services: []gateway.ServiceRoute{
				{Prefix: "/demo", Upstream: upstream.URL, Realm: authctx.RealmTenant},
				{Prefix: "/platform", Upstream: upstream.URL, Realm: authctx.RealmPlatform},
			},
		},
		Verifier:     verifier,
		StateChecker: stateVerifier,
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}
	defer gw.Close()

	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	const (
		tenantID     = "01950000-0000-7000-8000-000000000001"
		membershipID = "01950000-0000-7000-8000-000000000011"
		identityID   = "01950000-0000-7000-8000-000000000111"
		operatorID   = "01950000-0000-7000-8000-000000000999"
	)

	// 在真实 Redis 中写入初始活动态的 Membership 与 Tenant 状态，以及 Platform Operator 状态。
	mustSetRedis(t, ctx, isolated.Client, auth.MembershipVersionKey(isolated.Prefix, tenantID, membershipID), "1")
	mustSetRedis(t, ctx, isolated.Client, auth.MembershipStatusKey(isolated.Prefix, tenantID, membershipID), auth.MembershipStatusActive)
	mustSetRedis(t, ctx, isolated.Client, auth.TenantStatusKey(isolated.Prefix, tenantID), auth.TenantStatusActive)
	mustSetRedis(t, ctx, isolated.Client, auth.OperatorVersionKey(isolated.Prefix, operatorID), "3")
	mustSetRedis(t, ctx, isolated.Client, auth.OperatorStatusKey(isolated.Prefix, operatorID), auth.OperatorStatusActive)

	tenantToken := tenantIssuer.sign(t, map[string]any{
		"sub":                       identityID,
		auth.ClaimRealm:             string(authctx.RealmTenant),
		auth.ClaimTenantID:          tenantID,
		auth.ClaimIdentityID:        identityID,
		auth.ClaimMembershipID:      membershipID,
		auth.ClaimMembershipVersion: 1,
		auth.ClaimSessionID:         "sess-1",
	}, time.Now().Add(5*time.Minute))

	platformToken := platformIssuer.sign(t, map[string]any{
		"sub":                     operatorID,
		auth.ClaimRealm:           string(authctx.RealmPlatform),
		auth.ClaimOperatorID:      operatorID,
		auth.ClaimOperatorVersion: 3,
		auth.ClaimSessionID:       "psess-1",
	}, time.Now().Add(5*time.Minute))

	doReq := func(method, path, token string) *http.Response {
		t.Helper()
		req, reqErr := http.NewRequest(method, srv.URL+path, nil)
		if reqErr != nil {
			t.Fatalf("new request: %v", reqErr)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("do request %s %s: %v", method, path, doErr)
		}
		return resp
	}

	doProblemReq := func(method, path, token string, wantStatus int, wantCode string) {
		t.Helper()
		resp := doReq(method, path, token)
		defer func() { _ = resp.Body.Close() }()
		assertProblemResponse(t, resp, wantStatus, wantCode)
	}

	// 1. 合法 Tenant Token 访问租户业务端点应放行；且处于 trial 状态的租户也应放行。
	resp := doReq(http.MethodGet, "/demo/v1/orders", tenantToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("active tenant request status = %d, want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()

	mustSetRedis(t, ctx, isolated.Client, auth.TenantStatusKey(isolated.Prefix, tenantID), auth.TenantStatusTrial)
	resp = doReq(http.MethodGet, "/demo/v1/orders", tenantToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("trial tenant request status = %d, want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()
	mustSetRedis(t, ctx, isolated.Client, auth.TenantStatusKey(isolated.Prefix, tenantID), auth.TenantStatusActive)

	// 2. 外部访问所有 /internal/**（含 v1、ops、带前缀与路径穿越变体）即使携带合法 Token 也一律返回 403。
	for _, internalPath := range []string{
		"/internal/v1/ops/dead-events",
		"/internal/ops/dead-events",
		"/demo/internal/v1/ops/dead-events",
		"/demo/internal/ops/tasks",
		"/demo/v1/../internal/v1/ops/dead-events",
	} {
		doProblemReq(http.MethodGet, internalPath, tenantToken, http.StatusForbidden, rest.CodeAuthForbidden)
	}

	// 3. 双 Realm 严格隔离：Tenant Token 不能访问 Platform 前缀，Platform Token 不能访问 Tenant 前缀。
	doProblemReq(http.MethodGet, "/platform/v1/tenants", tenantToken, http.StatusForbidden, rest.CodeAuthRealmMismatch)
	doProblemReq(http.MethodGet, "/demo/v1/orders", platformToken, http.StatusForbidden, rest.CodeAuthRealmMismatch)

	// Platform Token 访问 Platform 前缀正常放行。
	resp = doReq(http.MethodGet, "/platform/v1/tenants", platformToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("platform operator request status = %d, want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// 4. Membership version 递增后，旧 Token 立即失效（401 auth.invalid_token）。
	mustSetRedis(t, ctx, isolated.Client, auth.MembershipVersionKey(isolated.Prefix, tenantID, membershipID), "2")
	doProblemReq(http.MethodGet, "/demo/v1/orders", tenantToken, http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	mustSetRedis(t, ctx, isolated.Client, auth.MembershipVersionKey(isolated.Prefix, tenantID, membershipID), "1")

	// 5. Membership 停用后，立即拒绝（401 auth.invalid_token）。
	mustSetRedis(t, ctx, isolated.Client, auth.MembershipStatusKey(isolated.Prefix, tenantID, membershipID), "disabled")
	doProblemReq(http.MethodGet, "/demo/v1/orders", tenantToken, http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	mustSetRedis(t, ctx, isolated.Client, auth.MembershipStatusKey(isolated.Prefix, tenantID, membershipID), auth.MembershipStatusActive)

	// 6. Tenant 进入非活动状态（如 suspended / expired / deleted）后，立即拒绝（401 auth.invalid_token）。
	for _, inactive := range []string{"suspended", "expired", "archived", "deleted"} {
		mustSetRedis(t, ctx, isolated.Client, auth.TenantStatusKey(isolated.Prefix, tenantID), inactive)
		doProblemReq(http.MethodGet, "/demo/v1/orders", tenantToken, http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	}
	mustSetRedis(t, ctx, isolated.Client, auth.TenantStatusKey(isolated.Prefix, tenantID), auth.TenantStatusActive)

	// 7. Platform Operator 缺失版本号、版本变化或停用后均立即失效（不允许跳过版本检查）。
	platformTokenNoVer := platformIssuer.sign(t, map[string]any{
		"sub":                operatorID,
		auth.ClaimRealm:      string(authctx.RealmPlatform),
		auth.ClaimOperatorID: operatorID,
	}, time.Now().Add(5*time.Minute))
	doProblemReq(http.MethodGet, "/platform/v1/tenants", platformTokenNoVer, http.StatusUnauthorized, rest.CodeAuthInvalidToken)

	mustSetRedis(t, ctx, isolated.Client, auth.OperatorVersionKey(isolated.Prefix, operatorID), "4")
	doProblemReq(http.MethodGet, "/platform/v1/tenants", platformToken, http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	mustSetRedis(t, ctx, isolated.Client, auth.OperatorVersionKey(isolated.Prefix, operatorID), "3")
	mustSetRedis(t, ctx, isolated.Client, auth.OperatorStatusKey(isolated.Prefix, operatorID), "disabled")
	doProblemReq(http.MethodGet, "/platform/v1/tenants", platformToken, http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	mustSetRedis(t, ctx, isolated.Client, auth.OperatorStatusKey(isolated.Prefix, operatorID), auth.OperatorStatusActive)

	// 7b. 单会话（sid）吊销：标记某会话已吊销后仅该会话令牌立即失效，同一主体的其他设备会话不受影响。
	tenantTokenOtherSession := tenantIssuer.sign(t, map[string]any{
		"sub":                       identityID,
		auth.ClaimRealm:             string(authctx.RealmTenant),
		auth.ClaimTenantID:          tenantID,
		auth.ClaimIdentityID:        identityID,
		auth.ClaimMembershipID:      membershipID,
		auth.ClaimMembershipVersion: 1,
		auth.ClaimSessionID:         "sess-2",
	}, time.Now().Add(5*time.Minute))

	mustSetRedis(t, ctx, isolated.Client, auth.SessionRevokedKey(isolated.Prefix, authctx.RealmTenant, "sess-1"), "1")
	doProblemReq(http.MethodGet, "/demo/v1/orders", tenantToken, http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	resp = doReq(http.MethodGet, "/demo/v1/orders", tenantTokenOtherSession)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("other active tenant session status = %d, want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()
	if err := isolated.Client.Del(ctx, auth.SessionRevokedKey(isolated.Prefix, authctx.RealmTenant, "sess-1")).Err(); err != nil {
		t.Fatalf("redis DEL tenant session revoked: %v", err)
	}

	platformTokenOtherSession := platformIssuer.sign(t, map[string]any{
		"sub":                     operatorID,
		auth.ClaimRealm:           string(authctx.RealmPlatform),
		auth.ClaimOperatorID:      operatorID,
		auth.ClaimOperatorVersion: 3,
		auth.ClaimSessionID:       "psess-2",
	}, time.Now().Add(5*time.Minute))

	mustSetRedis(t, ctx, isolated.Client, auth.SessionRevokedKey(isolated.Prefix, authctx.RealmPlatform, "psess-1"), "1")
	doProblemReq(http.MethodGet, "/platform/v1/tenants", platformToken, http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	resp = doReq(http.MethodGet, "/platform/v1/tenants", platformTokenOtherSession)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("other active platform session status = %d, want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// 8. 未配置 StateChecker 时必须 fail-closed 返回 503，绝不静默跳过即时失效检查。
	noStateGW, err := gateway.New(gateway.Options{
		Routes: gateway.RoutesConfig{
			Services: []gateway.ServiceRoute{
				{Prefix: "/demo", Upstream: upstream.URL, Realm: authctx.RealmTenant},
			},
		},
		Verifier: verifier,
	})
	if err != nil {
		t.Fatalf("gateway.New without stateChecker: %v", err)
	}
	defer noStateGW.Close()
	noStateSrv := httptest.NewServer(noStateGW.Handler())
	defer noStateSrv.Close()

	noStateReq, _ := http.NewRequest(http.MethodGet, noStateSrv.URL+"/demo/v1/orders", nil)
	noStateReq.Header.Set("Authorization", "Bearer "+tenantToken)
	noStateResp, err := http.DefaultClient.Do(noStateReq)
	if err != nil {
		t.Fatalf("do noState req: %v", err)
	}
	defer func() { _ = noStateResp.Body.Close() }()
	assertProblemResponse(t, noStateResp, http.StatusServiceUnavailable, rest.CodeSystemUnavailable)

	// 9. Redis 不可用时必须 fail-closed 返回 503 system.unavailable（不能返回 401 误导客户端登出，更不能放行）。
	brokenRedis := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		DialTimeout: 100 * time.Millisecond,
		ReadTimeout: 100 * time.Millisecond,
		MaxRetries:  0,
	})
	defer func() { _ = brokenRedis.Close() }()

	brokenGW, err := gateway.New(gateway.Options{
		Routes: gateway.RoutesConfig{
			Services: []gateway.ServiceRoute{
				{Prefix: "/demo", Upstream: upstream.URL, Realm: authctx.RealmTenant},
			},
		},
		Verifier:     verifier,
		StateChecker: gateway.NewRedisStateVerifier(brokenRedis, ""),
	})
	if err != nil {
		t.Fatalf("gateway.New broken redis: %v", err)
	}
	defer brokenGW.Close()

	brokenSrv := httptest.NewServer(brokenGW.Handler())
	defer brokenSrv.Close()

	brokenReq, err := http.NewRequest(http.MethodGet, brokenSrv.URL+"/demo/v1/orders", nil)
	if err != nil {
		t.Fatalf("new broken req: %v", err)
	}
	brokenReq.Header.Set("Authorization", "Bearer "+tenantToken)
	brokenResp, err := http.DefaultClient.Do(brokenReq)
	if err != nil {
		t.Fatalf("do broken req: %v", err)
	}
	defer func() { _ = brokenResp.Body.Close() }()
	assertProblemResponse(t, brokenResp, http.StatusServiceUnavailable, rest.CodeSystemUnavailable)
}

func mustSetRedis(t *testing.T, ctx context.Context, client *redis.Client, key, val string) {
	t.Helper()
	if err := client.Set(ctx, key, val, 0).Err(); err != nil {
		t.Fatalf("redis SET %s: %v", key, err)
	}
}
