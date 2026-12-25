package integration_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/db"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/crane199709/saas-forge-go/sdk/testkit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lestrrat-go/jwx/v3/jwt"
	"golang.org/x/crypto/argon2"
)

// TestDualRealmOAuth2PKCEThroughGatewayEndToEnd 编译并启动真实的 forge-core 与 forge-gateway 二进制进程，
// 接入真实的 PostgreSQL 17 与 Redis 8 容器，经网关入口端到端验证双 Realm 登录、PKCE 校验、
// Refresh Token 轮换与重放撤销整条会话族、Tenant Switch 与防伪造租户、双 Realm 隔离及登出即时失效。
func TestDualRealmOAuth2PKCEThroughGatewayEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	isoPG := testkit.SharedPostgres(t).NewIsolatedService(t, "core")
	isoRedis := testkit.SharedRedis(t).NewIsolatedPrefix(t)

	repoRoot := findRepoRoot(t)
	workDir := t.TempDir()

	// 1. 编译真实的 forge-core 与 forge-gateway 可执行文件，严格遵守服务间零内部包耦合。
	coreBin := filepath.Join(workDir, "forge-core")
	gwBin := filepath.Join(workDir, "forge-gateway")
	buildBinary(t, repoRoot, "./services/forge-core/cmd/forge-core", coreBin)
	buildBinary(t, repoRoot, "./services/forge-gateway/cmd/forge-gateway", gwBin)

	tenantKeyPath := writeTestRSAPEM(t, workDir, "tenant.pem")
	platformKeyPath := writeTestRSAPEM(t, workDir, "platform.pem")

	coreAddr := reserveLocalAddr(t)
	gwAddr := reserveLocalAddr(t)
	coreBaseURL := "http://" + coreAddr
	gwBaseURL := "http://" + gwAddr

	const (
		tenantClientID      = "tenant-shell"
		tenantRedirectURI   = "http://tenant.example.test/auth/callback"
		platformClientID    = "platform-shell"
		platformRedirectURI = "http://platform.example.test/auth/callback"
	)
	tenantIssuer := gwBaseURL + "/iam"
	platformIssuer := gwBaseURL + "/platform"

	// 2. 写出 forge-core 与 forge-gateway 真实 YAML 配置并拉起进程。
	coreCfgPath := filepath.Join(workDir, "forge-core.yaml")
	coreYAML := fmt.Sprintf(`
server:
  listen_addr: %q
  shutdown_timeout: 5s
database:
  migrator_dsn: %q
  app_dsn: %q
  max_conns: 8
  discovery_max_conns: 4
redis:
  addr: %q
  key_prefix: %q
auth:
  access_token_ttl: 5m
  refresh_token_ttl: 24h
  auth_code_ttl: 60s
  login_ticket_ttl: 5m
  tenant:
    issuer: %q
    key_id: "tenant-e2e-k1"
    private_key_file: %q
    clients:
      - client_id: %q
        redirect_uris: [%q]
        scopes: ["tenant"]
  platform:
    issuer: %q
    key_id: "platform-e2e-k1"
    private_key_file: %q
    clients:
      - client_id: %q
        redirect_uris: [%q]
        scopes: ["platform"]
log_level: "warn"
`,
		coreAddr,
		isoPG.MigratorURL,
		isoPG.AppURL,
		isoRedis.Addr,
		isoRedis.Prefix,
		tenantIssuer,
		tenantKeyPath,
		tenantClientID,
		tenantRedirectURI,
		platformIssuer,
		platformKeyPath,
		platformClientID,
		platformRedirectURI,
	)
	if err := os.WriteFile(coreCfgPath, []byte(coreYAML), 0o600); err != nil {
		t.Fatalf("write core config: %v", err)
	}

	routesCfgPath := filepath.Join(workDir, "gateway-routes.yaml")
	routesYAML := fmt.Sprintf(`
services:
  - prefix: /iam
    upstream: %q
    realm: tenant
    openapi_path: /openapi.json
    anonymous_paths:
      - methods: [GET]
        path: /iam/.well-known/**
      - methods: [GET]
        path: /iam/oauth2/authorize
      - methods: [GET]
        path: /iam/oauth2/jwks
      - methods: [POST]
        path: /iam/oauth2/token
      - methods: [POST]
        path: /iam/v1/auth/login
      - methods: [POST]
        path: /iam/v1/auth/exchange
      - methods: [POST]
        path: /iam/v1/auth/refresh
  - prefix: /platform
    upstream: %q
    realm: platform
    openapi_path: /openapi.json
    anonymous_paths:
      - methods: [GET]
        path: /platform/.well-known/**
      - methods: [GET]
        path: /platform/oauth2/authorize
      - methods: [GET]
        path: /platform/oauth2/jwks
      - methods: [POST]
        path: /platform/oauth2/token
      - methods: [POST]
        path: /platform/v1/auth/login
      - methods: [POST]
        path: /platform/v1/auth/exchange
      - methods: [POST]
        path: /platform/v1/auth/refresh
`, coreBaseURL, coreBaseURL)
	if err := os.WriteFile(routesCfgPath, []byte(routesYAML), 0o600); err != nil {
		t.Fatalf("write routes config: %v", err)
	}

	gwCfgPath := filepath.Join(workDir, "forge-gateway.yaml")
	gwYAML := fmt.Sprintf(`
server:
  listen_addr: %q
  shutdown_timeout: 5s
redis:
  addr: %q
  key_prefix: %q
auth:
  tenant:
    issuer: %q
    jwks_url: %q
  platform:
    issuer: %q
    jwks_url: %q
rate_limit:
  default_limit: 200
  window: 1s
routes_file: %q
reload_interval: 1s
log_level: "warn"
`,
		gwAddr,
		isoRedis.Addr,
		isoRedis.Prefix,
		tenantIssuer,
		coreBaseURL+"/iam/oauth2/jwks",
		platformIssuer,
		coreBaseURL+"/platform/oauth2/jwks",
		routesCfgPath,
	)
	if err := os.WriteFile(gwCfgPath, []byte(gwYAML), 0o600); err != nil {
		t.Fatalf("write gateway config: %v", err)
	}

	startProcess(t, coreBin, "-config", coreCfgPath)
	waitHealthy(t, coreBaseURL+"/healthz", 20*time.Second)

	startProcess(t, gwBin, "-config", gwCfgPath)
	waitHealthy(t, gwBaseURL+"/healthz", 20*time.Second)

	// 3. 使用受限应用账号与标准 Argon2id PHC 哈希初始化测试数据（独立来源，避免与被测哈希实现循环依赖）。
	appPool, err := db.OpenPool(ctx, db.PoolConfig{DSN: isoPG.AppURL, MaxConns: 4})
	if err != nil {
		t.Fatalf("db.OpenPool(app): %v", err)
	}
	defer appPool.Close()

	operatorID := db.MustUUIDv7()
	identityID := db.MustUUIDv7()
	tenantAID := db.MustUUIDv7()
	tenantBID := db.MustUUIDv7()
	tenantSuspendedID := db.MustUUIDv7()
	tenantUnrelatedID := db.MustUUIDv7()
	memAID := db.MustUUIDv7()
	memBID := db.MustUUIDv7()
	memSuspendedID := db.MustUUIDv7()
	now := time.Now().UTC()

	opHash := encodeTestArgon2id("Operator#Pass123")
	idHash := encodeTestArgon2id("Identity#Pass123")

	mustExec(t, ctx, appPool, `
		INSERT INTO platform_operators (id, username, email, display_name, password_hash, status, version, created_at, updated_at, created_by, updated_by, deleted)
		VALUES ($1, 'ops_admin', 'ops@forge.test', '平台运营一号', $2, 'active', 1, $3, $3, 'seed', 'seed', FALSE)
	`, operatorID, opHash, now)
	mustExec(t, ctx, appPool, `
		INSERT INTO identities (id, username, email, display_name, password_hash, status, created_at, updated_at, created_by, updated_by, deleted)
		VALUES ($1, 'alice', 'alice@acme.test', 'Alice Global', $2, 'active', $3, $3, 'seed', 'seed', FALSE)
	`, identityID, idHash, now)

	for _, ten := range []struct {
		id     uuid.UUID
		code   string
		name   string
		status string
	}{
		{tenantAID, "acme", "Acme Corp", auth.TenantStatusActive},
		{tenantBID, "beta", "Beta Labs", auth.TenantStatusTrial},
		{tenantSuspendedID, "closed", "Suspended Co", "suspended"},
		{tenantUnrelatedID, "other", "Unrelated Inc", auth.TenantStatusActive},
	} {
		mustExec(t, ctx, appPool, `
			INSERT INTO tenants (id, code, name, status, created_at, updated_at, created_by, updated_by, deleted)
			VALUES ($1, $2, $3, $4, $5, $5, 'seed', 'seed', FALSE)
		`, ten.id, ten.code, ten.name, ten.status, now)
	}

	insertMembership := func(memID, tenantID uuid.UUID, displayName string, isOwner bool) {
		t.Helper()
		tCtx := authctx.WithActiveTenant(authctx.WithActorID(ctx, "seed"), tenantID.String())
		if err := db.WithTenantTx(tCtx, appPool, func(c context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(c, `
				INSERT INTO memberships (id, tenant_id, identity_id, display_name, status, version, is_owner, created_at, updated_at, created_by, updated_by, deleted)
				VALUES ($1, $2, $3, $4, 'active', 1, $5, $6, $6, 'seed', 'seed', FALSE)
			`, memID, tenantID, identityID, displayName, isOwner, now)
			return err
		}); err != nil {
			t.Fatalf("seed membership %s: %v", displayName, err)
		}
	}
	insertMembership(memAID, tenantAID, "Alice @ Acme", true)
	insertMembership(memBID, tenantBID, "Alice @ Beta", false)
	insertMembership(memSuspendedID, tenantSuspendedID, "Alice @ Suspended", false)

	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 4. 经网关验证双 Realm OIDC Discovery 与独立 JWKS。
	tenantDisc := mustGetJSON[map[string]any](t, client, gwBaseURL+"/iam/.well-known/openid-configuration")
	platformDisc := mustGetJSON[map[string]any](t, client, gwBaseURL+"/platform/.well-known/openid-configuration")
	if tenantDisc["issuer"] != tenantIssuer || platformDisc["issuer"] != platformIssuer {
		t.Fatalf("unexpected discovery issuers: tenant=%v platform=%v", tenantDisc["issuer"], platformDisc["issuer"])
	}

	// 5. Tenant Realm 登录、PKCE 校验、双会话签发与标准 /oauth2/token 换票。
	assertProblem(t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/login", map[string]string{
		"username": "alice", "password": "WrongPassword",
	}, ""), http.StatusUnauthorized, "auth.invalid_credentials")

	// 物理分表隔离：Operator 无法登录 Tenant Realm，Identity 无法登录 Platform Realm。
	assertProblem(t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/login", map[string]string{
		"username": "ops_admin", "password": "Operator#Pass123",
	}, ""), http.StatusUnauthorized, "auth.invalid_credentials")
	assertProblem(t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/login", map[string]string{
		"username": "alice", "password": "Identity#Pass123",
	}, ""), http.StatusUnauthorized, "auth.invalid_credentials")

	type loginTenantBody struct {
		LoginToken  string `json:"login_token"`
		Memberships []struct {
			MembershipID string `json:"membership_id"`
			TenantID     string `json:"tenant_id"`
		} `json:"memberships"`
	}
	tenantLogin := decodeJSONBody[loginTenantBody](t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/login", map[string]string{
		"username": "alice@acme.test", "password": "Identity#Pass123",
	}, ""), http.StatusOK)
	if len(tenantLogin.Memberships) != 2 {
		t.Fatalf("expected 2 accessible memberships (active + trial), got %+v", tenantLogin.Memberships)
	}

	verifier1, challenge1 := newPKCEPair("e2e-tenant-pkce-verifier-000000000000000000001")

	// PKCE 负例：拒绝 plain 模式、未注册 redirect_uri、错误 code_verifier 及一次性 code 重用。
	assertProblem(t, getWithHeader(t, client, gwBaseURL+"/iam/oauth2/authorize?"+url.Values{
		"response_type": {"code"}, "client_id": {tenantClientID}, "redirect_uri": {tenantRedirectURI},
		"state": {"s1"}, "code_challenge": {challenge1}, "code_challenge_method": {"plain"},
	}.Encode(), "X-Forge-Login-Token", tenantLogin.LoginToken), http.StatusBadRequest, "auth.invalid_grant")

	assertProblem(t, getWithHeader(t, client, gwBaseURL+"/iam/oauth2/authorize?"+url.Values{
		"response_type": {"code"}, "client_id": {tenantClientID}, "redirect_uri": {"http://evil.test/cb"},
		"state": {"s2"}, "code_challenge": {challenge1}, "code_challenge_method": {"S256"},
	}.Encode(), "X-Forge-Login-Token", tenantLogin.LoginToken), http.StatusBadRequest, "auth.invalid_client")

	badCode := authorizeForCode(t, client, gwBaseURL+"/iam/oauth2/authorize", tenantClientID, tenantRedirectURI, challenge1, "st-bad", tenantLogin.LoginToken)
	assertProblem(t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/exchange", map[string]string{
		"code": badCode, "code_verifier": "wrong-pkce-verifier-0000000000000000000000000",
		"client_id": tenantClientID, "redirect_uri": tenantRedirectURI, "tenant_id": tenantAID.String(),
	}, ""), http.StatusBadRequest, "auth.invalid_grant")
	// 同一授权码已被消费，换正确 verifier 再次提交也必须失败。
	assertProblem(t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/exchange", map[string]string{
		"code": badCode, "code_verifier": verifier1,
		"client_id": tenantClientID, "redirect_uri": tenantRedirectURI, "tenant_id": tenantAID.String(),
	}, ""), http.StatusBadRequest, "auth.invalid_grant")

	type sessionBody struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		SessionID    string `json:"session_id"`
		Realm        string `json:"realm"`
		TenantID     string `json:"tenant_id"`
		MembershipID string `json:"membership_id"`
		OperatorID   string `json:"operator_id"`
	}

	code1 := authorizeForCode(t, client, gwBaseURL+"/iam/oauth2/authorize", tenantClientID, tenantRedirectURI, challenge1, "st-1", tenantLogin.LoginToken)
	sess1 := decodeJSONBody[sessionBody](t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/exchange", map[string]string{
		"code": code1, "code_verifier": verifier1,
		"client_id": tenantClientID, "redirect_uri": tenantRedirectURI, "tenant_id": tenantAID.String(),
	}, ""), http.StatusOK)

	// 验证短期 Access Token 不带完整权限明细，且 Redis 已写入 Membership version 与租户状态。
	parsedAT, err := jwt.Parse([]byte(sess1.AccessToken), jwt.WithVerify(false), jwt.WithValidate(false))
	if err != nil {
		t.Fatalf("parse tenant access token: %v", err)
	}
	var unused any
	if err := parsedAT.Get("permissions", &unused); err == nil {
		t.Fatal("access token must not carry full permissions")
	}
	if ver, err := isoRedis.Client.Get(ctx, auth.MembershipVersionKey(isoRedis.Prefix, tenantAID.String(), memAID.String())).Result(); err != nil || ver != "1" {
		t.Fatalf("expected Redis Membership version=1, got %q (err=%v)", ver, err)
	}

	// 建立另一设备的独立会话 sessOther，证明单会话重放撤销或登出不会误杀其他设备会话。
	codeOther := authorizeForCode(t, client, gwBaseURL+"/iam/oauth2/authorize", tenantClientID, tenantRedirectURI, challenge1, "st-other", tenantLogin.LoginToken)
	sessOther := decodeJSONBody[sessionBody](t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/exchange", map[string]string{
		"code": codeOther, "code_verifier": verifier1,
		"client_id": tenantClientID, "redirect_uri": tenantRedirectURI, "tenant_id": tenantAID.String(),
	}, ""), http.StatusOK)

	// 同时验证标准 OAuth2 form 端点 /iam/oauth2/token（含 authorization_code、refresh_token 与标准 OAuth2 错误格式）。
	codeStd := authorizeForCode(t, client, gwBaseURL+"/iam/oauth2/authorize", tenantClientID, tenantRedirectURI, challenge1, "st-std", tenantLogin.LoginToken)
	stdTok := decodeJSONBody[map[string]any](t, postForm(t, client, gwBaseURL+"/iam/oauth2/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {codeStd}, "code_verifier": {verifier1},
		"client_id": {tenantClientID}, "redirect_uri": {tenantRedirectURI}, "tenant_id": {tenantAID.String()},
	}), http.StatusOK)
	if stdTok["access_token"] == "" || stdTok["refresh_token"] == "" {
		t.Fatalf("standard /iam/oauth2/token incomplete: %+v", stdTok)
	}
	// 标准 /iam/oauth2/token grant_type=refresh_token 轮换与 client_id 绑定校验。
	badClientRefresh := decodeJSONBody[map[string]string](t, postForm(t, client, gwBaseURL+"/iam/oauth2/token", url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {fmt.Sprint(stdTok["refresh_token"])},
		"client_id": {"wrong-client"},
	}), http.StatusBadRequest)
	if badClientRefresh["error"] != "invalid_client" {
		t.Fatalf("expected invalid_client on client_id mismatch, got %+v", badClientRefresh)
	}
	stdRefreshed := decodeJSONBody[map[string]any](t, postForm(t, client, gwBaseURL+"/iam/oauth2/token", url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {fmt.Sprint(stdTok["refresh_token"])},
		"client_id": {tenantClientID},
	}), http.StatusOK)
	if stdRefreshed["refresh_token"] == "" || stdRefreshed["refresh_token"] == stdTok["refresh_token"] {
		t.Fatalf("expected rotated refresh token from /iam/oauth2/token, got %+v", stdRefreshed)
	}
	unsupportedGrant := decodeJSONBody[map[string]string](t, postForm(t, client, gwBaseURL+"/iam/oauth2/token", url.Values{
		"grant_type": {"password"},
	}), http.StatusBadRequest)
	if unsupportedGrant["error"] != "unsupported_grant_type" {
		t.Fatalf("expected unsupported_grant_type, got %+v", unsupportedGrant)
	}

	// 6. Refresh Token 严格轮换 + 旧令牌重放立即撤销整条会话族（含网关侧 Access Token 即时失效）。
	rotated := decodeJSONBody[sessionBody](t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/refresh", map[string]string{
		"refresh_token": sess1.RefreshToken,
	}, ""), http.StatusOK)
	if rotated.RefreshToken == sess1.RefreshToken {
		t.Fatal("expected rotated refresh token to differ from original")
	}
	checkReqOK(t, client, http.MethodGet, gwBaseURL+"/iam/v1/auth/memberships", rotated.AccessToken)

	// 重放已使用的旧 Refresh Token（sess1.RefreshToken）-> 立即拒绝并撤销整条会话族！
	assertProblem(t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/refresh", map[string]string{
		"refresh_token": sess1.RefreshToken,
	}, ""), http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	// 新 Refresh Token 与该族未过期 Access Token 全部立即失效！
	assertProblem(t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/refresh", map[string]string{
		"refresh_token": rotated.RefreshToken,
	}, ""), http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	assertProblem(t, getWithToken(t, client, gwBaseURL+"/iam/v1/auth/memberships", rotated.AccessToken),
		http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	// 另一台设备的独立会话 sessOther 仍然有效。
	checkReqOK(t, client, http.MethodGet, gwBaseURL+"/iam/v1/auth/memberships", sessOther.AccessToken)

	// 7. Tenant Switch 与防客户端伪造任意租户上下文。
	for _, forbiddenTenant := range []string{tenantUnrelatedID.String(), tenantSuspendedID.String()} {
		forgedReq, _ := http.NewRequest(http.MethodPost, gwBaseURL+"/iam/v1/auth/switch",
			bytes.NewBufferString(`{"tenant_id":"`+forbiddenTenant+`"}`))
		forgedReq.Header.Set("Content-Type", "application/json")
		forgedReq.Header.Set("Authorization", "Bearer "+sessOther.AccessToken)
		forgedReq.Header.Set(auth.HeaderTenantID, forbiddenTenant)
		assertProblem(t, doRequest(t, client, forgedReq), http.StatusForbidden, "auth.tenant_access_denied")
	}

	switched := decodeJSONBody[sessionBody](t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/switch", map[string]string{
		"tenant_id": tenantBID.String(),
	}, sessOther.AccessToken), http.StatusOK)
	if switched.TenantID != tenantBID.String() || switched.MembershipID != memBID.String() {
		t.Fatalf("unexpected switched session: %+v", switched)
	}
	// 切换后旧租户会话令牌立即失效，新租户令牌正常访问。
	assertProblem(t, getWithToken(t, client, gwBaseURL+"/iam/v1/auth/memberships", sessOther.AccessToken),
		http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	checkReqOK(t, client, http.MethodGet, gwBaseURL+"/iam/v1/auth/memberships", switched.AccessToken)

	// 8. Platform Realm 登录与双 Realm 跨端严格隔离。
	platLogin := decodeJSONBody[struct {
		LoginToken string `json:"login_token"`
	}](t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/login", map[string]string{
		"username": "ops_admin", "password": "Operator#Pass123",
	}, ""), http.StatusOK)

	pVerifier, pChallenge := newPKCEPair("e2e-platform-pkce-verifier-0000000000000000002")
	// 跨 Realm 登录票据互用拦截。
	assertProblem(t, getWithHeader(t, client, gwBaseURL+"/platform/oauth2/authorize?"+url.Values{
		"response_type": {"code"}, "client_id": {platformClientID}, "redirect_uri": {platformRedirectURI},
		"state": {"s-cross"}, "code_challenge": {pChallenge}, "code_challenge_method": {"S256"},
	}.Encode(), "X-Forge-Login-Token", tenantLogin.LoginToken), http.StatusUnauthorized, rest.CodeAuthUnauthenticated)

	pCode := authorizeForCode(t, client, gwBaseURL+"/platform/oauth2/authorize", platformClientID, platformRedirectURI, pChallenge, "st-p", platLogin.LoginToken)
	platSess := decodeJSONBody[sessionBody](t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/exchange", map[string]string{
		"code": pCode, "code_verifier": pVerifier,
		"client_id": platformClientID, "redirect_uri": platformRedirectURI,
	}, ""), http.StatusOK)
	if platSess.OperatorID != operatorID.String() || platSess.Realm != string(authctx.RealmPlatform) {
		t.Fatalf("unexpected platform session: %+v", platSess)
	}

	// 双 Realm Token 严格不可跨端访问，Refresh Token 也不可跨 Realm 刷新。
	assertProblem(t, getWithToken(t, client, gwBaseURL+"/iam/v1/auth/memberships", platSess.AccessToken),
		http.StatusForbidden, rest.CodeAuthRealmMismatch)
	assertProblem(t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/logout", nil, switched.AccessToken),
		http.StatusForbidden, rest.CodeAuthRealmMismatch)
	assertProblem(t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/refresh", map[string]string{
		"refresh_token": switched.RefreshToken,
	}, ""), http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	assertProblem(t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/refresh", map[string]string{
		"refresh_token": platSess.RefreshToken,
	}, ""), http.StatusUnauthorized, rest.CodeAuthInvalidToken)

	// 验证 Platform Realm Refresh 严格轮换与旧令牌重放撤销整条平台会话族（含网关即时拦截）。
	platSessReplayCode := authorizeForCode(t, client, gwBaseURL+"/platform/oauth2/authorize", platformClientID, platformRedirectURI, pChallenge, "st-p-replay", platLogin.LoginToken)
	platSessReplay := decodeJSONBody[sessionBody](t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/exchange", map[string]string{
		"code": platSessReplayCode, "code_verifier": pVerifier,
		"client_id": platformClientID, "redirect_uri": platformRedirectURI,
	}, ""), http.StatusOK)
	platRotated := decodeJSONBody[sessionBody](t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/refresh", map[string]string{
		"refresh_token": platSessReplay.RefreshToken,
	}, ""), http.StatusOK)
	// 重放已消费的旧平台 Refresh Token -> 立即撤销整条平台会话族！
	assertProblem(t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/refresh", map[string]string{
		"refresh_token": platSessReplay.RefreshToken,
	}, ""), http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	assertProblem(t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/refresh", map[string]string{
		"refresh_token": platRotated.RefreshToken,
	}, ""), http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	assertProblem(t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/logout", nil, platRotated.AccessToken),
		http.StatusUnauthorized, rest.CodeAuthInvalidToken)

	// 9. 双 Realm 登出立即失效（204 + X-Trace-Id），后续请求在网关侧立刻返回 401。
	tLogout := postJSON(t, client, gwBaseURL+"/iam/v1/auth/logout", nil, switched.AccessToken)
	if tLogout.status != http.StatusNoContent || tLogout.header.Get(telemetry.TraceIDHeader) == "" {
		t.Fatalf("tenant logout status=%d trace=%q, want 204 + X-Trace-Id", tLogout.status, tLogout.header.Get(telemetry.TraceIDHeader))
	}
	assertProblem(t, getWithToken(t, client, gwBaseURL+"/iam/v1/auth/memberships", switched.AccessToken),
		http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	assertProblem(t, postJSON(t, client, gwBaseURL+"/iam/v1/auth/refresh", map[string]string{
		"refresh_token": switched.RefreshToken,
	}, ""), http.StatusUnauthorized, rest.CodeAuthInvalidToken)

	pLogout := postJSON(t, client, gwBaseURL+"/platform/v1/auth/logout", nil, platSess.AccessToken)
	if pLogout.status != http.StatusNoContent || pLogout.header.Get(telemetry.TraceIDHeader) == "" {
		t.Fatalf("platform logout status=%d trace=%q, want 204 + X-Trace-Id", pLogout.status, pLogout.header.Get(telemetry.TraceIDHeader))
	}
	assertProblem(t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/logout", nil, platSess.AccessToken),
		http.StatusUnauthorized, rest.CodeAuthInvalidToken)
	assertProblem(t, postJSON(t, client, gwBaseURL+"/platform/v1/auth/refresh", map[string]string{
		"refresh_token": platSess.RefreshToken,
	}, ""), http.StatusUnauthorized, rest.CodeAuthInvalidToken)
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("unable to locate repo root containing go.work")
		}
		dir = parent
	}
}

func buildBinary(t *testing.T, repoRoot, pkg, outPath string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-race", "-o", outPath, pkg)
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s failed: %v\n%s", pkg, err, string(out))
	}
}

func writeTestRSAPEM(t *testing.T, dir, name string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		t.Fatalf("write rsa pem %s: %v", name, err)
	}
	return path
}

func reserveLocalAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve local tcp port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func startProcess(t *testing.T, bin string, args ...string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", bin, err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		if t.Failed() && outBuf.Len() > 0 {
			t.Logf("process %s output:\n%s", filepath.Base(bin), outBuf.String())
		}
	})
}

func waitHealthy(t *testing.T, endpoint string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: time.Second}
	for time.Now().Before(deadline) {
		resp, err := client.Get(endpoint)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("service %s did not become healthy within %s", endpoint, timeout)
}

func encodeTestArgon2id(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	const (
		mem     = 8 * 1024
		iters   = 1
		threads = 1
	)
	hash := argon2.IDKey([]byte(password), salt, iters, mem, threads, 32)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, mem, iters, threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	)
}

func mustExec(t *testing.T, ctx context.Context, pool interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("exec sql failed: %v", err)
	}
}

func newPKCEPair(verifier string) (string, string) {
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

type httpResult struct {
	status int
	header http.Header
	body   []byte
}

func doRequest(t *testing.T, client *http.Client, req *http.Request) httpResult {
	t.Helper()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", req.Method, req.URL.String(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return httpResult{
		status: resp.StatusCode,
		header: resp.Header.Clone(),
		body:   raw,
	}
}

func authorizeForCode(t *testing.T, client *http.Client, endpoint, clientID, redirectURI, challenge, state, loginToken string) string {
	t.Helper()
	u := endpoint + "?" + url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirectURI},
		"state": {state}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}.Encode()
	res := getWithHeader(t, client, u, "X-Forge-Login-Token", loginToken)
	if res.status != http.StatusFound {
		t.Fatalf("authorize status = %d, want 302; body=%s", res.status, string(res.body))
	}
	loc, err := url.Parse(res.header.Get("Location"))
	if err != nil {
		t.Fatalf("parse Location: %v", err)
	}
	if loc.Query().Get("state") != state {
		t.Fatalf("state = %q, want %q", loc.Query().Get("state"), state)
	}
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatalf("missing authorization code in %s", loc.String())
	}
	return code
}

func getWithHeader(t *testing.T, client *http.Client, endpoint, k, v string) httpResult {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		t.Fatalf("new GET %s: %v", endpoint, err)
	}
	if k != "" {
		req.Header.Set(k, v)
	}
	return doRequest(t, client, req)
}

func mustGetJSON[T any](t *testing.T, client *http.Client, endpoint string) T {
	t.Helper()
	return decodeJSONBody[T](t, getWithHeader(t, client, endpoint, "", ""), http.StatusOK)
}

func getWithToken(t *testing.T, client *http.Client, endpoint, bearer string) httpResult {
	return getWithHeader(t, client, endpoint, "Authorization", "Bearer "+bearer)
}

func postJSON(t *testing.T, client *http.Client, endpoint string, body any, bearer string) httpResult {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal json: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, rdr)
	if err != nil {
		t.Fatalf("new POST %s: %v", endpoint, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	return doRequest(t, client, req)
}

func postForm(t *testing.T, client *http.Client, endpoint string, values url.Values) httpResult {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(values.Encode()))
	if err != nil {
		t.Fatalf("new POST form %s: %v", endpoint, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return doRequest(t, client, req)
}

func decodeJSONBody[T any](t *testing.T, res httpResult, wantStatus int) T {
	t.Helper()
	if res.status != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", res.status, wantStatus, string(res.body))
	}
	var out T
	if err := json.Unmarshal(res.body, &out); err != nil {
		t.Fatalf("unmarshal response JSON (%s): %v", string(res.body), err)
	}
	return out
}

func checkReqOK(t *testing.T, client *http.Client, method, endpoint, bearer string) {
	t.Helper()
	req, err := http.NewRequest(method, endpoint, nil)
	if err != nil {
		t.Fatalf("new %s %s: %v", method, endpoint, err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	res := doRequest(t, client, req)
	if res.status != http.StatusOK {
		t.Fatalf("%s %s status = %d, want 200; body=%s", method, endpoint, res.status, string(res.body))
	}
	if res.header.Get(telemetry.TraceIDHeader) == "" {
		t.Fatalf("%s %s missing X-Trace-Id header", method, endpoint)
	}
}

func assertProblem(t *testing.T, res httpResult, wantStatus int, wantCode string) {
	t.Helper()
	if res.status != wantStatus {
		t.Fatalf("problem status = %d, want %d; body=%s", res.status, wantStatus, string(res.body))
	}
	if ct := res.header.Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
		t.Errorf("problem Content-Type = %q, want application/problem+json", ct)
	}
	if res.header.Get(telemetry.TraceIDHeader) == "" {
		t.Errorf("problem response missing X-Trace-Id header")
	}
	var p rest.ProblemDetails
	if err := json.Unmarshal(res.body, &p); err != nil {
		t.Fatalf("unmarshal problem json (%s): %v", string(res.body), err)
	}
	if p.Code != wantCode {
		t.Fatalf("problem code = %q, want %q (body=%s)", p.Code, wantCode, string(res.body))
	}
	if p.UserTip == "" || p.TraceID == "" {
		t.Errorf("problem missing user_tip or trace_id: %+v", p)
	}
}
