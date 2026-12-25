package auth_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/go-chi/chi/v5"
	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"
)

// roundTripFunc 是函数适配器，用于把普通函数包装为 http.RoundTripper，
// 从而在内存中拦截 HTTP 请求、无需真正监听网络端口即可模拟 JWKS 服务端。
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// testIssuer 模拟一个签发 RS256 JWT 并提供 JWKS 公钥集端点的认证中心，支持密钥轮换与请求计数。
type testIssuer struct {
	issuer  string
	jwksURL string
	mu      sync.RWMutex
	priv    jwk.Key
	pubSet  jwk.Set
	hits    atomic.Int32 // 原子计数器，安全统计 JWKS 被拉取的次数
	client  *http.Client
}

func newTestIssuer(t *testing.T, issuer, kid string) *testIssuer {
	// t.Helper() 标记当前函数为测试辅助函数，失败时 Go 测试日志会定位到调用方行号而非辅助函数内部。
	t.Helper()
	ti := &testIssuer{
		issuer:  issuer,
		jwksURL: issuer + "/.well-known/jwks.json",
	}
	ti.rotate(t, kid)
	ti.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			ti.hits.Add(1)
			ti.mu.RLock()
			set := ti.pubSet
			ti.mu.RUnlock()
			payload, err := json.Marshal(set)
			if err != nil {
				return nil, err
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Request:    req,
			}, nil
		}),
	}
	return ti
}

// rotate 重新生成一对 RSA 密钥并更新 JWKS 公钥集，用来测试密钥轮换后的按需刷新。
func (ti *testIssuer) rotate(t *testing.T, kid string) {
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
		t.Fatalf("add pub key to set: %v", err)
	}

	ti.mu.Lock()
	ti.priv = priv
	ti.pubSet = set
	ti.mu.Unlock()
}

// sign 使用当前私钥签发一个带自定义声明和过期时间的 JWT 字符串。
func (ti *testIssuer) sign(t *testing.T, claims map[string]any, exp time.Time) string {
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
	ti.mu.RLock()
	priv := ti.priv
	ti.mu.RUnlock()

	signed, err := jwt.Sign(tok, jwt.WithKey(jwa.RS256(), priv))
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return string(signed)
}

// TestMiddleware_VerifiesJWKSWithCacheAndInjectsPrincipalAndTenant 端到端覆盖 JWT 中间件的 8 个核心场景：
// 缓存命中、密钥轮换刷新、双域隔离、缺失认证头、过期令牌、缺少 Active Tenant、篡改签名/非法签发者、缺失 exp 声明。
func TestMiddleware_VerifiesJWKSWithCacheAndInjectsPrincipalAndTenant(t *testing.T) {
	tenantIss := newTestIssuer(t, "https://core.local/oauth2/tenant", "tenant-k1")
	platformIss := newTestIssuer(t, "https://core.local/oauth2/platform", "platform-k1")

	verifier, err := auth.NewVerifier(
		auth.RealmConfig{
			Realm:              authctx.RealmTenant,
			Issuer:             tenantIss.issuer,
			JWKSURL:            tenantIss.jwksURL,
			HTTPClient:         tenantIss.client,
			RefreshInterval:    time.Minute,
			MinRefreshInterval: time.Millisecond,
		},
		auth.RealmConfig{
			Realm:              authctx.RealmPlatform,
			Issuer:             platformIss.issuer,
			JWKSURL:            platformIss.jwksURL,
			HTTPClient:         platformIss.client,
			RefreshInterval:    time.Minute,
			MinRefreshInterval: time.Millisecond,
		},
	)
	if err != nil {
		t.Fatalf("NewVerifier failed: %v", err)
	}

	r := chi.NewRouter()
	r.Use(telemetry.HTTPMiddleware("test-svc"))

	r.Route("/demo/v1", func(sub chi.Router) {
		sub.Use(auth.Middleware(
			verifier,
			auth.WithAllowedRealms(authctx.RealmTenant),
			auth.WithRequireActiveTenant(),
		))
		sub.Get("/orders", func(w http.ResponseWriter, req *http.Request) {
			p, ok := authctx.PrincipalFrom(req.Context())
			if !ok {
				t.Error("expected Principal in context")
			}
			tid, ok := authctx.ActiveTenantFrom(req.Context())
			if !ok || tid != p.ActiveTenantID {
				t.Errorf("ActiveTenantFrom = (%q, %v), want %q", tid, ok, p.ActiveTenantID)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"realm":              p.Realm,
				"membership_id":      p.MembershipID,
				"membership_version": p.MembershipVersion,
				"active_tenant_id":   tid,
			})
		})
	})

	r.Route("/platform/v1", func(sub chi.Router) {
		sub.Use(auth.Middleware(verifier, auth.WithAllowedRealms(authctx.RealmPlatform)))
		sub.Get("/tenants", func(w http.ResponseWriter, req *http.Request) {
			p, ok := authctx.PrincipalFrom(req.Context())
			if !ok || p.Realm != authctx.RealmPlatform || p.OperatorID != "op-9" {
				t.Errorf("unexpected platform principal: %+v (ok=%v)", p, ok)
			}
			if _, hasTenant := authctx.ActiveTenantFrom(req.Context()); hasTenant {
				t.Error("platform route must not have an Active Tenant")
			}
			w.WriteHeader(http.StatusOK)
		})
	})

	tenantToken := tenantIss.sign(t, map[string]any{
		"sub":                "id-100",
		"realm":              "tenant",
		"identity_id":        "id-100",
		"membership_id":      "mem-200",
		"membership_version": 7,
		"tenant_id":          "01950000-0000-7000-8000-000000000009",
		"sid":                "sess-1",
	}, time.Now().Add(5*time.Minute))

	// 1. 连续两次正常请求应只拉取一次 JWKS（第二次命中本地缓存）。
	for range 2 {
		req := httptest.NewRequest(http.MethodGet, "/demo/v1/orders", nil)
		req.Header.Set("Authorization", "Bearer "+tenantToken)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	}
	if hits := tenantIss.hits.Load(); hits != 1 {
		t.Errorf("JWKS fetch count = %d, want 1 (cached)", hits)
	}

	// 2. JWKS 服务端轮换密钥后，使用新 kid 签发的令牌应触发按需刷新并验签成功。
	tenantIss.rotate(t, "tenant-k2")
	rotatedToken := tenantIss.sign(t, map[string]any{
		"sub":                "id-100",
		"realm":              "tenant",
		"membership_id":      "mem-200",
		"membership_version": 8,
		"tenant_id":          "01950000-0000-7000-8000-000000000009",
	}, time.Now().Add(5*time.Minute))

	time.Sleep(5 * time.Millisecond)
	req := httptest.NewRequest(http.MethodGet, "/demo/v1/orders", nil)
	req.Header.Set("Authorization", "Bearer "+rotatedToken)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotated token status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if hits := tenantIss.hits.Load(); hits != 2 {
		t.Errorf("JWKS fetch count after rotation = %d, want 2", hits)
	}

	// 3. Platform Realm 令牌可访问 /platform/v1，但访问租户路由 /demo/v1 须被拒绝并返回 403 auth.realm_mismatch。
	platformToken := platformIss.sign(t, map[string]any{
		"sub":         "op-9",
		"realm":       "platform",
		"operator_id": "op-9",
	}, time.Now().Add(5*time.Minute))

	platReq := httptest.NewRequest(http.MethodGet, "/platform/v1/tenants", nil)
	platReq.Header.Set("Authorization", "Bearer "+platformToken)
	platRec := httptest.NewRecorder()
	r.ServeHTTP(platRec, platReq)
	if platRec.Code != http.StatusOK {
		t.Fatalf("platform token on platform route status = %d, want 200", platRec.Code)
	}

	crossReq := httptest.NewRequest(http.MethodGet, "/demo/v1/orders", nil)
	crossReq.Header.Set("Authorization", "Bearer "+platformToken)
	crossRec := httptest.NewRecorder()
	r.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("platform token on tenant route status = %d, want 403; body=%s", crossRec.Code, crossRec.Body.String())
	}
	var crossProb rest.ProblemDetails
	if err := json.Unmarshal(crossRec.Body.Bytes(), &crossProb); err != nil {
		t.Fatalf("invalid ProblemDetails: %v", err)
	}
	if crossProb.Code != rest.CodeAuthRealmMismatch {
		t.Errorf("code = %q, want %q", crossProb.Code, rest.CodeAuthRealmMismatch)
	}
	if crossRec.Header().Get(telemetry.TraceIDHeader) == "" || crossProb.TraceID == "" {
		t.Error("expected X-Trace-Id and trace_id on 403 ProblemDetails")
	}

	// 4. 缺少 Authorization 请求头 -> 返回 401 auth.unauthenticated。
	anonRec := httptest.NewRecorder()
	r.ServeHTTP(anonRec, httptest.NewRequest(http.MethodGet, "/demo/v1/orders", nil))
	if anonRec.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", anonRec.Code)
	}
	var anonProb rest.ProblemDetails
	_ = json.Unmarshal(anonRec.Body.Bytes(), &anonProb)
	if anonProb.Code != rest.CodeAuthUnauthenticated {
		t.Errorf("missing auth code = %q, want %q", anonProb.Code, rest.CodeAuthUnauthenticated)
	}

	// 5. 已过期令牌 -> 返回 401 auth.expired_token。
	expiredToken := tenantIss.sign(t, map[string]any{
		"sub":       "id-100",
		"realm":     "tenant",
		"tenant_id": "01950000-0000-7000-8000-000000000009",
	}, time.Now().Add(-2*time.Minute))
	expReq := httptest.NewRequest(http.MethodGet, "/demo/v1/orders", nil)
	expReq.Header.Set("Authorization", "Bearer "+expiredToken)
	expRec := httptest.NewRecorder()
	r.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusUnauthorized {
		t.Fatalf("expired token status = %d, want 401", expRec.Code)
	}
	var expProb rest.ProblemDetails
	_ = json.Unmarshal(expRec.Body.Bytes(), &expProb)
	if expProb.Code != rest.CodeAuthExpiredToken {
		t.Errorf("expired token code = %q, want %q", expProb.Code, rest.CodeAuthExpiredToken)
	}

	// 6. 启用 WithRequireActiveTenant 后，缺少 tenant_id 的租户令牌应被拒绝（403）。
	noTenantToken := tenantIss.sign(t, map[string]any{
		"sub":   "id-100",
		"realm": "tenant",
	}, time.Now().Add(5*time.Minute))
	ntReq := httptest.NewRequest(http.MethodGet, "/demo/v1/orders", nil)
	ntReq.Header.Set("Authorization", "Bearer "+noTenantToken)
	ntRec := httptest.NewRecorder()
	r.ServeHTTP(ntRec, ntReq)
	if ntRec.Code != http.StatusForbidden {
		t.Fatalf("token without Active Tenant status = %d, want 403; body=%s", ntRec.Code, ntRec.Body.String())
	}

	// 7. 篡改签名的令牌与不受信任的签发者，都应返回 401 auth.invalid_token。
	tampered := rotatedToken[:len(rotatedToken)-4] + "XXXX"
	tampReq := httptest.NewRequest(http.MethodGet, "/demo/v1/orders", nil)
	tampReq.Header.Set("Authorization", "Bearer "+tampered)
	tampRec := httptest.NewRecorder()
	r.ServeHTTP(tampRec, tampReq)
	if tampRec.Code != http.StatusUnauthorized {
		t.Fatalf("tampered token status = %d, want 401", tampRec.Code)
	}
	var tampProb rest.ProblemDetails
	_ = json.Unmarshal(tampRec.Body.Bytes(), &tampProb)
	if tampProb.Code != rest.CodeAuthInvalidToken {
		t.Errorf("tampered token code = %q, want %q", tampProb.Code, rest.CodeAuthInvalidToken)
	}

	rogueIss := newTestIssuer(t, "https://rogue.example.com/oauth2/tenant", "rogue-1")
	rogueTok := rogueIss.sign(t, map[string]any{"sub": "evil", "realm": "tenant"}, time.Now().Add(5*time.Minute))
	rogueReq := httptest.NewRequest(http.MethodGet, "/demo/v1/orders", nil)
	rogueReq.Header.Set("Authorization", "Bearer "+rogueTok)
	rogueRec := httptest.NewRecorder()
	r.ServeHTTP(rogueRec, rogueReq)
	if rogueRec.Code != http.StatusUnauthorized {
		t.Fatalf("rogue issuer status = %d, want 401", rogueRec.Code)
	}

	// 8. 缺少 exp 声明的已签名令牌必须被拒绝（禁止永不过期的令牌），
	//    并且因为属于声明校验失败，不得触发额外的 JWKS 远程刷新。
	hitsBefore := tenantIss.hits.Load()
	bNoExp := jwt.NewBuilder().
		Issuer(tenantIss.issuer).
		Subject("id-100").
		Claim("realm", "tenant").
		Claim("tenant_id", "01950000-0000-7000-8000-000000000009")
	tokNoExp, err := bNoExp.Build()
	if err != nil {
		t.Fatalf("build no-exp jwt: %v", err)
	}
	tenantIss.mu.RLock()
	priv := tenantIss.priv
	tenantIss.mu.RUnlock()
	rawNoExp, err := jwt.Sign(tokNoExp, jwt.WithKey(jwa.RS256(), priv))
	if err != nil {
		t.Fatalf("sign no-exp jwt: %v", err)
	}
	noExpReq := httptest.NewRequest(http.MethodGet, "/demo/v1/orders", nil)
	noExpReq.Header.Set("Authorization", "Bearer "+string(rawNoExp))
	noExpRec := httptest.NewRecorder()
	r.ServeHTTP(noExpRec, noExpReq)
	if noExpRec.Code != http.StatusUnauthorized {
		t.Fatalf("token missing exp status = %d, want 401", noExpRec.Code)
	}
	if hitsAfter := tenantIss.hits.Load(); hitsAfter != hitsBefore {
		t.Errorf("missing exp claim triggered unnecessary JWKS fetch: before=%d after=%d", hitsBefore, hitsAfter)
	}
}
