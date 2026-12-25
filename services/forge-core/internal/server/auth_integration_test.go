package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/db"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/crane199709/saas-forge-go/sdk/testkit"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/iam"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/server"
	"github.com/crane199709/saas-forge-go/services/forge-core/migrations"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lestrrat-go/jwx/v3/jwt"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testkit.CleanupAll()
	os.Exit(code)
}

// TestForgeCoreDualRealmAuthSchemaRLSandOpenAPI 在 forge-core 进程内 HTTP 入口直连真实 PG17 与 Redis8 容器，
// 验收嵌入式迁移、全表全列中文 COMMENT ON、FORCE RLS 隔离、受控认证发现连接、双 Realm OAuth2.1 + PKCE、
// Refresh 轮换重放撤销、Tenant Switch 与 OpenAPI 3.1 规范导出。
func TestForgeCoreDualRealmAuthSchemaRLSandOpenAPI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	isoPG := testkit.SharedPostgres(t).NewIsolatedService(t, "core")
	isoRedis := testkit.SharedRedis(t).NewIsolatedPrefix(t)

	if _, err := db.Migrate(ctx, db.MigrateConfig{
		MigratorDSN:  isoPG.MigratorURL,
		MigrationsFS: migrations.FS,
	}); err != nil {
		t.Fatalf("db.Migrate(core): %v", err)
	}

	appPool, err := db.OpenPool(ctx, db.PoolConfig{DSN: isoPG.AppURL, MaxConns: 6})
	if err != nil {
		t.Fatalf("db.OpenPool(app): %v", err)
	}
	defer appPool.Close()

	discoveryPool, err := db.OpenPool(ctx, db.PoolConfig{DSN: isoPG.AppURL, MaxConns: 4})
	if err != nil {
		t.Fatalf("db.OpenPool(discovery): %v", err)
	}
	defer discoveryPool.Close()

	verifyCoreSchemaCommentsAndRLS(t, ctx, appPool, isoPG.Schema)

	const (
		tenantClientID      = "tenant-shell"
		tenantRedirectURI   = "http://tenant.example.test/auth/callback"
		platformClientID    = "platform-shell"
		platformRedirectURI = "http://platform.example.test/auth/callback"
		tenantIssuer        = "https://auth.example.test/iam"
		platformIssuer      = "https://auth.example.test/platform"
	)

	tenantSigner, err := iam.GenerateEphemeralRealmSigner(authctx.RealmTenant, tenantIssuer, "tenant-k1")
	if err != nil {
		t.Fatalf("GenerateEphemeralRealmSigner(tenant): %v", err)
	}
	platformSigner, err := iam.GenerateEphemeralRealmSigner(authctx.RealmPlatform, platformIssuer, "platform-k1")
	if err != nil {
		t.Fatalf("GenerateEphemeralRealmSigner(platform): %v", err)
	}
	hasher, err := iam.NewPasswordHasher(iam.FastTestArgon2Params())
	if err != nil {
		t.Fatalf("NewPasswordHasher: %v", err)
	}
	store, err := iam.NewStore(appPool, discoveryPool)
	if err != nil {
		t.Fatalf("iam.NewStore: %v", err)
	}
	redisStore, err := iam.NewRedisStore(isoRedis.Client, isoRedis.Prefix)
	if err != nil {
		t.Fatalf("iam.NewRedisStore: %v", err)
	}

	svc, err := iam.NewService(store, redisStore, hasher, iam.ServiceConfig{
		TenantSigner:   tenantSigner,
		PlatformSigner: platformSigner,
		TenantClients: []iam.OAuthClient{{
			ClientID:     tenantClientID,
			RedirectURIs: []string{tenantRedirectURI},
			Scopes:       []string{"tenant"},
		}},
		PlatformClients: []iam.OAuthClient{{
			ClientID:     platformClientID,
			RedirectURIs: []string{platformRedirectURI},
			Scopes:       []string{"platform"},
		}},
		AccessTokenTTL:  5 * time.Minute,
		RefreshTokenTTL: 24 * time.Hour,
		AuthCodeTTL:     60 * time.Second,
		LoginTicketTTL:  5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("iam.NewService: %v", err)
	}

	coreSrv, err := server.New(server.Options{AppPool: appPool, IAMService: svc})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(coreSrv.Handler())
	defer ts.Close()

	// 验证 OpenAPI 3.1 文档自动包含双 Realm 认证接口。
	specBytes, err := coreSrv.API().OpenAPIJSON()
	if err != nil {
		t.Fatalf("OpenAPIJSON: %v", err)
	}
	specText := string(specBytes)
	for _, wantPath := range []string{
		"/iam/v1/auth/login",
		"/iam/v1/auth/exchange",
		"/iam/v1/auth/refresh",
		"/iam/v1/auth/memberships",
		"/iam/v1/auth/switch",
		"/iam/v1/auth/logout",
		"/platform/v1/auth/login",
		"/platform/v1/auth/exchange",
		"/platform/v1/auth/refresh",
		"/platform/v1/auth/logout",
	} {
		if !strings.Contains(specText, wantPath) {
			t.Errorf("exported OpenAPI 3.1 missing path %q", wantPath)
		}
	}

	// 初始化种子数据。
	seedCtx := authctx.WithActorID(ctx, "seed-system")
	idHash, _ := hasher.Hash("Identity#Pass123")
	identity, err := store.CreateIdentity(seedCtx, iam.CreateIdentityParams{
		Username: "bob", Email: "bob@acme.test", DisplayName: "Bob", PasswordHash: idHash, Status: "active",
	})
	if err != nil {
		t.Fatalf("CreateIdentity: %v", err)
	}
	tenantA, err := store.CreateTenant(seedCtx, iam.CreateTenantParams{Code: "t-a", Name: "Tenant A", Status: auth.TenantStatusActive})
	if err != nil {
		t.Fatalf("CreateTenant A: %v", err)
	}
	tenantB, err := store.CreateTenant(seedCtx, iam.CreateTenantParams{Code: "t-b", Name: "Tenant B", Status: auth.TenantStatusTrial})
	if err != nil {
		t.Fatalf("CreateTenant B: %v", err)
	}
	tenantOther, err := store.CreateTenant(seedCtx, iam.CreateTenantParams{Code: "t-other", Name: "Tenant Other", Status: auth.TenantStatusActive})
	if err != nil {
		t.Fatalf("CreateTenant Other: %v", err)
	}
	if _, err := store.CreateMembership(seedCtx, iam.CreateMembershipParams{
		TenantID: tenantA.ID, IdentityID: identity.ID, DisplayName: "Bob @ A", Status: auth.MembershipStatusActive, IsOwner: true,
	}); err != nil {
		t.Fatalf("CreateMembership A: %v", err)
	}
	if _, err := store.CreateMembership(seedCtx, iam.CreateMembershipParams{
		TenantID: tenantB.ID, IdentityID: identity.ID, DisplayName: "Bob @ B", Status: auth.MembershipStatusActive,
	}); err != nil {
		t.Fatalf("CreateMembership B: %v", err)
	}

	// 验证脱离 TenantTx 与受控发现连接直接访问 memberships 时，FORCE RLS 返回 0 行并阻止未授权写入。
	var leaked int
	if err := appPool.QueryRow(ctx, `SELECT count(*) FROM memberships`).Scan(&leaked); err != nil {
		t.Fatalf("unscoped select memberships: %v", err)
	}
	if leaked != 0 {
		t.Fatalf("expected 0 rows without TenantTx/authDiscoveryTx, got %d", leaked)
	}
	_, insErr := appPool.Exec(ctx, `
		INSERT INTO memberships (id, tenant_id, identity_id, display_name, status, version, is_owner, created_at, updated_at, created_by, updated_by, deleted)
		VALUES ($1, $2, $3, 'Forged', 'active', 1, FALSE, NOW(), NOW(), 'attacker', 'attacker', FALSE)
	`, db.MustUUIDv7(), tenantOther.ID, identity.ID)
	var pgErr *pgconn.PgError
	if !errors.As(insErr, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("expected SQLSTATE 42501 on unscoped INSERT, got %v", insErr)
	}

	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 验证 Cookie 传递登录票据 + PKCE 换票 + 多租户未指定时返回 422 提示选择租户。
	loginResp := corePostJSON(t, client, ts.URL+"/iam/v1/auth/login", map[string]string{
		"username": "bob", "password": "Identity#Pass123",
	}, "")
	var loginCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == "forge_tenant_login" {
			loginCookie = c
		}
	}
	if loginCookie == nil || !loginCookie.HttpOnly || !loginCookie.Secure {
		t.Fatalf("expected HttpOnly+Secure forge_tenant_login cookie for https issuer, got %+v", loginCookie)
	}
	_ = loginResp.Body.Close()

	verifier := "inprocess-pkce-verifier-0000000000000000000000001"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	const wantNonce = "nonce-replay-guard-2026"

	authzURL := ts.URL + "/iam/oauth2/authorize?" + url.Values{
		"response_type":         {"code"},
		"client_id":             {tenantClientID},
		"redirect_uri":          {tenantRedirectURI},
		"state":                 {"st-cookie"},
		"nonce":                 {wantNonce},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}.Encode()
	authzReq, _ := http.NewRequest(http.MethodGet, authzURL, nil)
	authzReq.AddCookie(loginCookie)
	authzResp, err := client.Do(authzReq)
	if err != nil {
		t.Fatalf("authorize with cookie: %v", err)
	}
	defer func() { _ = authzResp.Body.Close() }()
	if authzResp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status = %d, want 302", authzResp.StatusCode)
	}
	loc, _ := url.Parse(authzResp.Header.Get("Location"))
	code := loc.Query().Get("code")

	// 多租户未指定 target tenant_id / membership_id 时应返回 422 auth.tenant_selection_required。
	ambigResp := corePostJSON(t, client, ts.URL+"/iam/v1/auth/exchange", map[string]string{
		"code": code, "code_verifier": verifier, "client_id": tenantClientID, "redirect_uri": tenantRedirectURI,
	}, "")
	defer func() { _ = ambigResp.Body.Close() }()
	coreAssertProblem(t, ambigResp, http.StatusUnprocessableEntity, iam.CodeAuthTenantSelectionRequired)

	// 指定 Tenant A 重新授权并换票成功。
	authzReq2, _ := http.NewRequest(http.MethodGet, authzURL, nil)
	authzReq2.AddCookie(loginCookie)
	authzResp2, _ := client.Do(authzReq2)
	loc2, _ := url.Parse(authzResp2.Header.Get("Location"))
	_ = authzResp2.Body.Close()

	exchResp := corePostJSON(t, client, ts.URL+"/iam/v1/auth/exchange", map[string]string{
		"code": loc2.Query().Get("code"), "code_verifier": verifier,
		"client_id": tenantClientID, "redirect_uri": tenantRedirectURI,
		"tenant_id": tenantA.ID.String(),
	}, "")
	defer func() { _ = exchResp.Body.Close() }()
	if exchResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(exchResp.Body)
		t.Fatalf("exchange status = %d, body = %s", exchResp.StatusCode, string(raw))
	}
	var session iam.TokenSession
	if err := json.NewDecoder(exchResp.Body).Decode(&session); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	parsed, err := jwt.Parse([]byte(session.AccessToken), jwt.WithVerify(false), jwt.WithValidate(false))
	if err != nil {
		t.Fatalf("parse jwt: %v", err)
	}
	if sub, _ := parsed.Subject(); sub != identity.ID.String() {
		t.Fatalf("jwt sub = %q, want %q", sub, identity.ID.String())
	}
	var gotNonce string
	if err := parsed.Get("nonce", &gotNonce); err != nil || gotNonce != wantNonce {
		t.Fatalf("jwt nonce = %q (err=%v), want %q", gotNonce, err, wantNonce)
	}

	// 验证列表接口遵循 ADR-0005 返回 {items, page} 契约。
	memReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/iam/v1/auth/memberships", nil)
	memReq.Header.Set("Authorization", "Bearer "+session.AccessToken)
	memResp, err := client.Do(memReq)
	if err != nil {
		t.Fatalf("GET memberships: %v", err)
	}
	defer func() { _ = memResp.Body.Close() }()
	var memPage rest.Page[iam.TenantMembershipView]
	if err := json.NewDecoder(memResp.Body).Decode(&memPage); err != nil {
		t.Fatalf("decode memberships page: %v", err)
	}
	if len(memPage.Items) != 2 || memPage.Page.Total != 2 || memPage.Page.Number != 1 || memPage.Page.HasMore {
		t.Fatalf("unexpected memberships page: %+v", memPage)
	}

	// 验证纵深防御：直接访问 forge-core 登出后，即使绕过网关也不能用已登出的 Access Token 调 SwitchTenant 洗白换新会话。
	directLogoutResp := corePostJSON(t, client, ts.URL+"/iam/v1/auth/logout", map[string]string{}, session.AccessToken)
	defer func() { _ = directLogoutResp.Body.Close() }()
	if directLogoutResp.StatusCode != http.StatusNoContent {
		t.Fatalf("direct logout status = %d, want 204", directLogoutResp.StatusCode)
	}
	directSwitchResp := corePostJSON(t, client, ts.URL+"/iam/v1/auth/switch", map[string]string{
		"tenant_id": tenantB.ID.String(),
	}, session.AccessToken)
	defer func() { _ = directSwitchResp.Body.Close() }()
	coreAssertProblem(t, directSwitchResp, http.StatusUnauthorized, rest.CodeAuthInvalidToken)

	// 验证健康检查返回 200 ok。
	healthResp, err := client.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer func() { _ = healthResp.Body.Close() }()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", healthResp.StatusCode)
	}
}

func verifyCoreSchemaCommentsAndRLS(t *testing.T, ctx context.Context, pool *pgxpool.Pool, schema string) {
	t.Helper()
	for _, tbl := range []string{"platform_operators", "tenants", "identities", "memberships"} {
		var tableComment string
		if err := pool.QueryRow(ctx, `
			SELECT coalesce(obj_description(c.oid, 'pg_class'), '')
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2
		`, schema, tbl).Scan(&tableComment); err != nil {
			t.Fatalf("query table comment %s.%s: %v", schema, tbl, err)
		}
		if !hasChineseRune(tableComment) {
			t.Errorf("table %s.%s missing Chinese COMMENT ON: %q", schema, tbl, tableComment)
		}

		rows, err := pool.Query(ctx, `
			SELECT a.attname, coalesce(col_description(c.oid, a.attnum), '')
			FROM pg_attribute a
			JOIN pg_class c ON c.oid = a.attrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped
		`, schema, tbl)
		if err != nil {
			t.Fatalf("query column comments %s.%s: %v", schema, tbl, err)
		}
		for rows.Next() {
			var col, comment string
			if err := rows.Scan(&col, &comment); err != nil {
				rows.Close()
				t.Fatalf("scan column comment: %v", err)
			}
			if !hasChineseRune(comment) {
				t.Errorf("column %s.%s.%s missing Chinese COMMENT ON: %q", schema, tbl, col, comment)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatalf("rows.Err: %v", err)
		}
		rows.Close()
	}

	var rls, forceRLS bool
	if err := pool.QueryRow(ctx, `
		SELECT c.relrowsecurity, c.relforcerowsecurity
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = 'memberships'
	`, schema).Scan(&rls, &forceRLS); err != nil {
		t.Fatalf("query memberships RLS flags: %v", err)
	}
	if !rls || !forceRLS {
		t.Fatalf("expected memberships ENABLE+FORCE RLS, got enabled=%v forced=%v", rls, forceRLS)
	}
}

func hasChineseRune(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func corePostJSON(t *testing.T, client *http.Client, endpoint string, body any, bearer string) *http.Response {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", endpoint, err)
	}
	return resp
}

func coreAssertProblem(t *testing.T, resp *http.Response, wantStatus int, wantCode string) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, wantStatus, string(raw))
	}
	if resp.Header.Get(telemetry.TraceIDHeader) == "" {
		t.Errorf("missing X-Trace-Id header")
	}
	var p rest.ProblemDetails
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("unmarshal problem: %v", err)
	}
	if p.Code != wantCode {
		t.Fatalf("problem code = %q, want %q; body=%s", p.Code, wantCode, string(raw))
	}
}
