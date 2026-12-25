package iam

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/db"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/google/uuid"
)

const (
	// IAM 领域扩展错误码（遵循 <领域>.<原因> 点分约定）。
	CodeAuthInvalidCredentials      = "auth.invalid_credentials"
	CodeAuthAccountDisabled         = "auth.account_disabled"
	CodeAuthInvalidClient           = "auth.invalid_client"
	CodeAuthInvalidGrant            = "auth.invalid_grant"
	CodeAuthTenantAccessDenied      = "auth.tenant_access_denied"
	CodeAuthTenantSelectionRequired = "auth.tenant_selection_required"

	defaultAccessTokenTTL  = 15 * time.Minute
	defaultRefreshTokenTTL = 7 * 24 * time.Hour
	defaultAuthCodeTTL     = 60 * time.Second
	defaultLoginTicketTTL  = 5 * time.Minute
)

// RegisterErrorCatalog 向服务级 rest.Catalog 注册 IAM 认证专属错误码的中英文 user_tip。
func RegisterErrorCatalog(c *rest.Catalog) {
	if c == nil {
		return
	}
	c.Register(CodeAuthInvalidCredentials, map[string]string{
		"zh-CN": "用户名或密码错误，请检查后重试",
		"en":    "Invalid username or password",
	})
	c.Register(CodeAuthAccountDisabled, map[string]string{
		"zh-CN": "当前账号已被停用，请联系管理员",
		"en":    "This account has been disabled",
	})
	c.Register(CodeAuthInvalidClient, map[string]string{
		"zh-CN": "认证客户端或回调地址未注册",
		"en":    "Invalid OAuth2 client or redirect URI",
	})
	c.Register(CodeAuthInvalidGrant, map[string]string{
		"zh-CN": "授权码或安全校验无效，请重新发起登录",
		"en":    "Invalid or expired authorization grant",
	})
	c.Register(CodeAuthTenantAccessDenied, map[string]string{
		"zh-CN": "无权访问目标租户或该租户当前不可用",
		"en":    "You do not have access to the target tenant",
	})
	c.Register(CodeAuthTenantSelectionRequired, map[string]string{
		"zh-CN": "当前身份归属多个租户，请选择要进入的租户",
		"en":    "Multiple tenants available, please select a target tenant",
	})
}

// OAuthClient 定义单个 Realm 内已注册的 OAuth2.1 公共客户端（PKCE 强制模式）。
type OAuthClient struct {
	ClientID     string
	RedirectURIs []string
	Scopes       []string
}

// ServiceConfig 配置双 Realm 认证服务的签名器、注册客户端与各类令牌生命周期。
type ServiceConfig struct {
	TenantSigner    *RealmSigner
	PlatformSigner  *RealmSigner
	TenantClients   []OAuthClient
	PlatformClients []OAuthClient
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	AuthCodeTTL     time.Duration
	LoginTicketTTL  time.Duration
	Clock           func() time.Time // 可选时钟函数（测试时注入固定或可推进时钟）
}

// OIDCConfiguration 遵循 OpenID Connect / OAuth 2.1 Discovery 元数据格式返回单个 Realm 的端点信息。
type OIDCConfiguration struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	JWKSURI                           string   `json:"jwks_uri"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	SubjectTypesSupported             []string `json:"subject_types_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	ScopesSupported                   []string `json:"scopes_supported"`
}

// TenantMembershipView 是对外返回的 Tenant Realm 成员关系视图（严禁直接暴露数据库模型）。
type TenantMembershipView struct {
	MembershipID string `json:"membership_id"`
	TenantID     string `json:"tenant_id"`
	TenantCode   string `json:"tenant_code"`
	TenantName   string `json:"tenant_name"`
	TenantStatus string `json:"tenant_status"`
	DisplayName  string `json:"display_name"`
	IsOwner      bool   `json:"is_owner"`
}

// LoginTenantResult 表示 Tenant Realm 第一因素密码登录成功后的响应载荷。
type LoginTenantResult struct {
	LoginToken  string                 `json:"login_token"`
	ExpiresIn   int64                  `json:"expires_in"`
	IdentityID  string                 `json:"identity_id"`
	DisplayName string                 `json:"display_name"`
	Memberships []TenantMembershipView `json:"memberships"`
}

// LoginPlatformResult 表示 Platform Realm 第一因素密码登录成功后的响应载荷。
type LoginPlatformResult struct {
	LoginToken  string `json:"login_token"`
	ExpiresIn   int64  `json:"expires_in"`
	OperatorID  string `json:"operator_id"`
	DisplayName string `json:"display_name"`
}

// AuthorizeRequest 表示 OAuth2.1 授权码 + PKCE 请求参数。
type AuthorizeRequest struct {
	ResponseType        string
	ClientID            string
	RedirectURI         string
	Scope               string
	State               string
	Nonce               string // 可选防重放随机数，透传至授权码与令牌声明
	CodeChallenge       string
	CodeChallengeMethod string
	LoginToken          string
	MembershipID        string // 可选（仅 Tenant Realm）：在授权阶段预选目标 Membership
	TenantID            string // 可选（仅 Tenant Realm）：在授权阶段预选目标 Tenant
}

// ExchangeCodeRequest 表示授权码换票请求参数（含 PKCE code_verifier）。
type ExchangeCodeRequest struct {
	Code         string
	CodeVerifier string
	ClientID     string
	RedirectURI  string
	MembershipID string // 可选（仅 Tenant Realm）
	TenantID     string // 可选（仅 Tenant Realm）
}

// TokenSession 表示签发或轮换后的完整会话凭证与主体上下文。
type TokenSession struct {
	AccessToken       string `json:"access_token"`
	RefreshToken      string `json:"refresh_token"`
	TokenType         string `json:"token_type"`
	ExpiresIn         int64  `json:"expires_in"`
	Scope             string `json:"scope,omitempty"`
	Realm             string `json:"realm"`
	SessionID         string `json:"session_id"`
	IdentityID        string `json:"identity_id,omitempty"`
	MembershipID      string `json:"membership_id,omitempty"`
	MembershipVersion int64  `json:"membership_version,omitempty"`
	TenantID          string `json:"tenant_id,omitempty"`
	TenantCode        string `json:"tenant_code,omitempty"`
	TenantName        string `json:"tenant_name,omitempty"`
	OperatorID        string `json:"operator_id,omitempty"`
	OperatorVersion   int64  `json:"operator_version,omitempty"`
	DisplayName       string `json:"display_name,omitempty"`
}

// SwitchTenantRequest 表示 Tenant Switch 换票请求参数（可按 tenant_id 或 membership_id 指定目标租户）。
type SwitchTenantRequest struct {
	TenantID     string
	MembershipID string
}

// Service 实现 forge-core 双 Realm 认证的核心业务编排逻辑。
type Service struct {
	store           *Store
	redis           *RedisStore
	hasher          *PasswordHasher
	signers         map[authctx.Realm]*RealmSigner
	clients         map[authctx.Realm]map[string]OAuthClient
	accessTokenTTL  time.Duration
	refreshTokenTTL time.Duration
	authCodeTTL     time.Duration
	loginTicketTTL  time.Duration
	clock           func() time.Time
}

// NewService 构造双 Realm 认证服务，校验两套 Realm 签名器与客户端配置严格隔离。
func NewService(store *Store, redisStore *RedisStore, hasher *PasswordHasher, cfg ServiceConfig) (*Service, error) {
	if store == nil {
		return nil, errors.New("iam: store is required")
	}
	if redisStore == nil {
		return nil, errors.New("iam: redis store is required")
	}
	if hasher == nil {
		return nil, errors.New("iam: password hasher is required")
	}
	if cfg.TenantSigner == nil || cfg.PlatformSigner == nil {
		return nil, errors.New("iam: both TenantSigner and PlatformSigner are required")
	}
	if cfg.TenantSigner.Realm() != authctx.RealmTenant {
		return nil, errors.New("iam: TenantSigner must belong to tenant realm")
	}
	if cfg.PlatformSigner.Realm() != authctx.RealmPlatform {
		return nil, errors.New("iam: PlatformSigner must belong to platform realm")
	}
	if cfg.TenantSigner.Issuer() == cfg.PlatformSigner.Issuer() {
		return nil, errors.New("iam: tenant and platform realms must have distinct issuers")
	}

	tenantClients, err := indexClients(cfg.TenantClients)
	if err != nil {
		return nil, fmt.Errorf("iam: tenant clients: %w", err)
	}
	platformClients, err := indexClients(cfg.PlatformClients)
	if err != nil {
		return nil, fmt.Errorf("iam: platform clients: %w", err)
	}

	accessTTL := cfg.AccessTokenTTL
	if accessTTL <= 0 {
		accessTTL = defaultAccessTokenTTL
	}
	refreshTTL := cfg.RefreshTokenTTL
	if refreshTTL <= 0 {
		refreshTTL = defaultRefreshTokenTTL
	}
	authCodeTTL := cfg.AuthCodeTTL
	if authCodeTTL <= 0 {
		authCodeTTL = defaultAuthCodeTTL
	}
	loginTTL := cfg.LoginTicketTTL
	if loginTTL <= 0 {
		loginTTL = defaultLoginTicketTTL
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}

	return &Service{
		store:  store,
		redis:  redisStore,
		hasher: hasher,
		signers: map[authctx.Realm]*RealmSigner{
			authctx.RealmTenant:   cfg.TenantSigner,
			authctx.RealmPlatform: cfg.PlatformSigner,
		},
		clients: map[authctx.Realm]map[string]OAuthClient{
			authctx.RealmTenant:   tenantClients,
			authctx.RealmPlatform: platformClients,
		},
		accessTokenTTL:  accessTTL,
		refreshTokenTTL: refreshTTL,
		authCodeTTL:     authCodeTTL,
		loginTicketTTL:  loginTTL,
		clock:           clock,
	}, nil
}

// LoginTicketTTL 返回第一因素登录票据有效期（供 HTTP 层设置 Cookie MaxAge）。
func (s *Service) LoginTicketTTL() time.Duration {
	return s.loginTicketTTL
}

// RealmIssuer 返回指定 Realm 的签发者 URL（供 HTTP 层推导 Cookie Secure 标记）。
func (s *Service) RealmIssuer(realm authctx.Realm) string {
	if signer, ok := s.signers[realm]; ok {
		return signer.Issuer()
	}
	return ""
}

// VerifyActiveSession 核对已验签主体在 Redis 中的实时吊销与版本/状态，为 forge-core 提供直连纵深防御。
func (s *Service) VerifyActiveSession(ctx context.Context, p authctx.Principal) error {
	return s.redis.VerifyActiveSession(ctx, p)
}

// BuildVerifier 构造仅含公钥的双 Realm auth.Verifier，用于 forge-core 保护自身需认证接口。
func (s *Service) BuildVerifier() (*auth.Verifier, error) {
	ts := s.signers[authctx.RealmTenant]
	ps := s.signers[authctx.RealmPlatform]
	return auth.NewVerifier(
		auth.RealmConfig{
			Realm:     authctx.RealmTenant,
			Issuer:    ts.Issuer(),
			StaticSet: ts.PublicKeySet(),
			Audience:  ts.Audience(),
		},
		auth.RealmConfig{
			Realm:     authctx.RealmPlatform,
			Issuer:    ps.Issuer(),
			StaticSet: ps.PublicKeySet(),
			Audience:  ps.Audience(),
		},
	)
}

// OIDCDiscovery 返回指定 Realm 的标准 OIDC / OAuth2.1 Discovery 元数据。
func (s *Service) OIDCDiscovery(realm authctx.Realm) (OIDCConfiguration, error) {
	signer, ok := s.signers[realm]
	if !ok {
		return OIDCConfiguration{}, rest.NewError(http.StatusNotFound, rest.CodeResourceNotFound, "unknown realm")
	}
	issuer := signer.Issuer()
	return OIDCConfiguration{
		Issuer:                            issuer,
		AuthorizationEndpoint:             issuer + "/oauth2/authorize",
		TokenEndpoint:                     issuer + "/oauth2/token",
		JWKSURI:                           issuer + "/oauth2/jwks",
		ResponseTypesSupported:            []string{"code"},
		GrantTypesSupported:               []string{"authorization_code", "refresh_token"},
		SubjectTypesSupported:             []string{"public"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		TokenEndpointAuthMethodsSupported: []string{"none"},
		ScopesSupported:                   []string{string(realm)},
	}, nil
}

// JWKS 返回指定 Realm 独立的公钥集 JSON 文档。
func (s *Service) JWKS(realm authctx.Realm) ([]byte, error) {
	signer, ok := s.signers[realm]
	if !ok {
		return nil, rest.NewError(http.StatusNotFound, rest.CodeResourceNotFound, "unknown realm")
	}
	return signer.PublicJWKSJSON(), nil
}

// LoginTenant 执行 Tenant Realm 第一因素密码认证，并返回该 Identity 当前可进入的有效 Membership 列表。
func (s *Service) LoginTenant(ctx context.Context, username, password string) (LoginTenantResult, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return LoginTenantResult{}, rest.NewError(http.StatusUnauthorized, CodeAuthInvalidCredentials, "username and password are required")
	}

	identity, err := s.store.GetIdentityByLogin(ctx, username)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			s.hasher.DummyVerify(password)
			return LoginTenantResult{}, rest.NewError(http.StatusUnauthorized, CodeAuthInvalidCredentials, "invalid username or password")
		}
		return LoginTenantResult{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to load identity").WithCause(err)
	}

	if !s.hasher.Verify(password, identity.PasswordHash) {
		return LoginTenantResult{}, rest.NewError(http.StatusUnauthorized, CodeAuthInvalidCredentials, "invalid username or password")
	}
	if !auth.MembershipStatusAccessible(identity.Status) {
		return LoginTenantResult{}, rest.NewError(http.StatusForbidden, CodeAuthAccountDisabled, "identity is disabled")
	}

	memberships, err := s.store.ListAccessibleMemberships(ctx, identity.ID)
	if err != nil {
		return LoginTenantResult{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to list identity memberships").WithCause(err)
	}

	rawTicket, err := generateOpaqueToken()
	if err != nil {
		return LoginTenantResult{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to generate login token").WithCause(err)
	}
	ticket := LoginTicket{
		Realm:     authctx.RealmTenant,
		SubjectID: identity.ID.String(),
		IssuedAt:  s.clock().Unix(),
	}
	if err := s.redis.SaveLoginTicket(ctx, rawTicket, ticket, s.loginTicketTTL); err != nil {
		return LoginTenantResult{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to persist login ticket").WithCause(err)
	}

	return LoginTenantResult{
		LoginToken:  rawTicket,
		ExpiresIn:   maxSeconds(s.loginTicketTTL),
		IdentityID:  identity.ID.String(),
		DisplayName: identity.DisplayName,
		Memberships: toMembershipViews(memberships),
	}, nil
}

// LoginPlatform 执行 Platform Realm（Operator）第一因素密码认证，物理隔离于 Tenant Realm。
func (s *Service) LoginPlatform(ctx context.Context, username, password string) (LoginPlatformResult, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return LoginPlatformResult{}, rest.NewError(http.StatusUnauthorized, CodeAuthInvalidCredentials, "username and password are required")
	}

	op, err := s.store.GetOperatorByLogin(ctx, username)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			s.hasher.DummyVerify(password)
			return LoginPlatformResult{}, rest.NewError(http.StatusUnauthorized, CodeAuthInvalidCredentials, "invalid username or password")
		}
		return LoginPlatformResult{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to load operator").WithCause(err)
	}

	if !s.hasher.Verify(password, op.PasswordHash) {
		return LoginPlatformResult{}, rest.NewError(http.StatusUnauthorized, CodeAuthInvalidCredentials, "invalid username or password")
	}
	if !auth.OperatorStatusAccessible(op.Status) {
		return LoginPlatformResult{}, rest.NewError(http.StatusForbidden, CodeAuthAccountDisabled, "operator is disabled")
	}

	rawTicket, err := generateOpaqueToken()
	if err != nil {
		return LoginPlatformResult{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to generate login token").WithCause(err)
	}
	ticket := LoginTicket{
		Realm:     authctx.RealmPlatform,
		SubjectID: op.ID.String(),
		IssuedAt:  s.clock().Unix(),
	}
	if err := s.redis.SaveLoginTicket(ctx, rawTicket, ticket, s.loginTicketTTL); err != nil {
		return LoginPlatformResult{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to persist login ticket").WithCause(err)
	}

	return LoginPlatformResult{
		LoginToken:  rawTicket,
		ExpiresIn:   maxSeconds(s.loginTicketTTL),
		OperatorID:  op.ID.String(),
		DisplayName: op.DisplayName,
	}, nil
}

// Authorize 校验 OAuth2.1 客户端、精确回调地址、S256 PKCE 参数及同 Realm 登录票据，签发一次性授权码并构造回调重定向 URL。
func (s *Service) Authorize(ctx context.Context, realm authctx.Realm, req AuthorizeRequest) (string, error) {
	client, err := s.validateClientAndRedirect(realm, req.ClientID, req.RedirectURI)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(req.ResponseType) != "code" {
		return "", rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "response_type must be code")
	}
	if strings.TrimSpace(req.State) == "" {
		return "", rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "state is required")
	}
	if strings.TrimSpace(req.CodeChallengeMethod) != "S256" {
		return "", rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "code_challenge_method must be S256")
	}
	challenge := strings.TrimSpace(req.CodeChallenge)
	if !isValidPKCEChallenge(challenge) {
		return "", rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "invalid S256 code_challenge")
	}
	scope, err := validateScope(realm, client, req.Scope)
	if err != nil {
		return "", err
	}

	ticket, err := s.redis.GetLoginTicket(ctx, realm, req.LoginToken)
	if err != nil {
		if errors.Is(err, ErrLoginTicketInvalid) {
			return "", rest.NewError(http.StatusUnauthorized, rest.CodeAuthUnauthenticated, "valid realm login session is required")
		}
		return "", rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to verify login session").WithCause(err)
	}

	rawCode, err := generateOpaqueToken()
	if err != nil {
		return "", rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to generate authorization code").WithCause(err)
	}

	codeRec := AuthCodeRecord{
		Realm:         realm,
		ClientID:      client.ClientID,
		RedirectURI:   req.RedirectURI,
		SubjectID:     ticket.SubjectID,
		CodeChallenge: challenge,
		Scope:         scope,
		Nonce:         strings.TrimSpace(req.Nonce),
	}
	if realm == authctx.RealmTenant {
		codeRec.MembershipID = strings.TrimSpace(req.MembershipID)
		codeRec.TenantID = strings.TrimSpace(req.TenantID)
	}

	if err := s.redis.SaveAuthCode(ctx, rawCode, codeRec, s.authCodeTTL); err != nil {
		return "", rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to store authorization code").WithCause(err)
	}

	parsedRedirect, err := url.Parse(req.RedirectURI)
	if err != nil {
		return "", rest.NewError(http.StatusBadRequest, CodeAuthInvalidClient, "invalid redirect_uri").WithCause(err)
	}
	q := parsedRedirect.Query()
	q.Set("code", rawCode)
	q.Set("state", req.State)
	parsedRedirect.RawQuery = q.Encode()
	return parsedRedirect.String(), nil
}

// ExchangeCode 原子消费授权码、校验 PKCE S256 code_verifier、核验主体/租户状态、写入 Redis 网关状态并签发双令牌。
func (s *Service) ExchangeCode(ctx context.Context, realm authctx.Realm, req ExchangeCodeRequest) (TokenSession, error) {
	if _, err := s.validateClientAndRedirect(realm, req.ClientID, req.RedirectURI); err != nil {
		return TokenSession{}, err
	}
	if !isValidPKCEVerifier(req.CodeVerifier) {
		return TokenSession{}, rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "invalid pkce code_verifier format")
	}

	rec, err := s.redis.ConsumeAuthCode(ctx, realm, req.Code)
	if err != nil {
		if errors.Is(err, ErrAuthCodeInvalid) {
			return TokenSession{}, rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "authorization code is invalid or expired")
		}
		return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to consume authorization code").WithCause(err)
	}

	// 严格核对 client_id、redirect_uri 与 PKCE S256 摘要，防止授权码跨客户端截获或替换。
	if rec.ClientID != strings.TrimSpace(req.ClientID) || rec.RedirectURI != strings.TrimSpace(req.RedirectURI) {
		return TokenSession{}, rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "authorization code client or redirect_uri mismatch")
	}
	if !verifyPKCES256(req.CodeVerifier, rec.CodeChallenge) {
		return TokenSession{}, rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "pkce code_verifier verification failed")
	}

	subjectID, err := uuid.Parse(rec.SubjectID)
	if err != nil {
		return TokenSession{}, rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "corrupt authorization code subject").WithCause(err)
	}

	switch realm {
	case authctx.RealmTenant:
		targetMembershipID, targetTenantID, err := mergeTenantSelection(rec.MembershipID, rec.TenantID, req.MembershipID, req.TenantID)
		if err != nil {
			return TokenSession{}, err
		}
		return s.issueTenantSession(ctx, subjectID, targetMembershipID, targetTenantID, rec.ClientID, rec.Scope, rec.Nonce)
	case authctx.RealmPlatform:
		return s.issuePlatformSession(ctx, subjectID, rec.ClientID, rec.Scope, rec.Nonce)
	default:
		return TokenSession{}, rest.NewError(http.StatusBadRequest, rest.CodeRequestBadRequest, "unsupported realm")
	}
}

// Refresh 执行严格的 Refresh Token 一次性轮换：
// 1. 先预检令牌：若检测到旧令牌重放立即撤销整条会话族并返回 401；
// 2. 校验可选 client_id 绑定并核验数据库主体状态（DB 瞬时故障返回 503 且不提前烧毁旧令牌，账号/租户停用则撤销家族返回 401）；
// 3. 原子执行 Redis Lua 轮换（捕获并发竞态重放）并签发最新版本号的短期 Access Token。
func (s *Service) Refresh(ctx context.Context, realm authctx.Realm, rawRefreshToken, clientID string) (TokenSession, error) {
	rawRefreshToken = strings.TrimSpace(rawRefreshToken)
	if rawRefreshToken == "" {
		return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "refresh_token is required")
	}

	fam, err := s.redis.InspectRefreshToken(ctx, realm, rawRefreshToken, s.accessTokenTTL)
	if err != nil {
		return TokenSession{}, mapRefreshStoreError(err)
	}

	if reqClient := strings.TrimSpace(clientID); reqClient != "" && fam.ClientID != "" && reqClient != fam.ClientID {
		return TokenSession{}, rest.NewError(http.StatusBadRequest, CodeAuthInvalidClient, "refresh_token client_id mismatch")
	}

	switch realm {
	case authctx.RealmTenant:
		return s.refreshTenantSession(ctx, fam, rawRefreshToken)
	case authctx.RealmPlatform:
		return s.refreshPlatformSession(ctx, fam, rawRefreshToken)
	default:
		return TokenSession{}, rest.NewError(http.StatusBadRequest, rest.CodeRequestBadRequest, "unsupported realm")
	}
}

// ListMyMemberships 列出当前已认证 Tenant Realm Identity 的全部有效 Membership。
func (s *Service) ListMyMemberships(ctx context.Context, p authctx.Principal) ([]TenantMembershipView, error) {
	if p.Realm != authctx.RealmTenant || p.IdentityID == "" {
		return nil, rest.NewError(http.StatusForbidden, rest.CodeAuthRealmMismatch, "tenant realm principal is required")
	}
	identityID, err := uuid.Parse(p.IdentityID)
	if err != nil {
		return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "invalid identity id in token").WithCause(err)
	}
	identity, err := s.store.GetIdentityByID(ctx, identityID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "identity not found")
		}
		return nil, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to verify identity").WithCause(err)
	}
	if !auth.MembershipStatusAccessible(identity.Status) {
		return nil, rest.NewError(http.StatusForbidden, CodeAuthAccountDisabled, "identity is disabled")
	}

	memberships, err := s.store.ListAccessibleMemberships(ctx, identityID)
	if err != nil {
		return nil, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to list memberships").WithCause(err)
	}
	return toMembershipViews(memberships), nil
}

// SwitchTenant 在不重新输入凭证的情况下，将已认证 Identity 的 Active Tenant 切换至其另一个有效 Membership 所在租户，
// 同时拒绝任何不属于该 Identity 或不可访问的目标租户，并撤销旧会话族以防旧租户令牌继续使用。
func (s *Service) SwitchTenant(ctx context.Context, p authctx.Principal, req SwitchTenantRequest) (TokenSession, error) {
	if p.Realm != authctx.RealmTenant || p.IdentityID == "" {
		return TokenSession{}, rest.NewError(http.StatusForbidden, rest.CodeAuthRealmMismatch, "tenant realm principal is required")
	}
	identityID, err := uuid.Parse(p.IdentityID)
	if err != nil {
		return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "invalid identity id in token").WithCause(err)
	}

	targetMembershipID := strings.TrimSpace(req.MembershipID)
	targetTenantID := strings.TrimSpace(req.TenantID)
	if targetMembershipID == "" && targetTenantID == "" {
		return TokenSession{}, rest.NewError(http.StatusUnprocessableEntity, CodeAuthTenantSelectionRequired, "target tenant_id or membership_id is required")
	}

	clientID := ""
	scope := string(authctx.RealmTenant)
	if p.SessionID != "" {
		if oldFam, ok, err := s.redis.GetRefreshFamily(ctx, authctx.RealmTenant, p.SessionID); err == nil && ok {
			clientID = oldFam.ClientID
			if oldFam.Scope != "" {
				scope = oldFam.Scope
			}
		}
	}

	session, err := s.issueTenantSession(ctx, identityID, targetMembershipID, targetTenantID, clientID, scope, "")
	if err != nil {
		return TokenSession{}, err
	}

	// 新 Active Tenant 令牌签发成功后再撤销旧会话；若旧会话撤销失败，立即回滚新会话避免残留孤儿会话。
	if p.SessionID != "" {
		if revokeErr := s.redis.RevokeSessionFamily(ctx, authctx.RealmTenant, p.SessionID, s.accessTokenTTL); revokeErr != nil {
			_ = s.redis.RevokeSessionFamily(ctx, authctx.RealmTenant, session.SessionID, s.accessTokenTTL)
			return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to revoke previous tenant session").WithCause(revokeErr)
		}
	}
	return session, nil
}

// Logout 撤销当前已认证主体的会话族并写入单会话吊销键，使网关立即拒绝该会话后续请求。
func (s *Service) Logout(ctx context.Context, realm authctx.Realm, p authctx.Principal, loginToken string) error {
	if p.Realm != realm {
		return rest.NewError(http.StatusForbidden, rest.CodeAuthRealmMismatch, "token realm mismatch")
	}
	if p.SessionID != "" {
		if err := s.redis.RevokeSessionFamily(ctx, realm, p.SessionID, s.accessTokenTTL); err != nil {
			return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to revoke session").WithCause(err)
		}
	}
	if strings.TrimSpace(loginToken) != "" {
		_ = s.redis.DeleteLoginTicket(ctx, realm, loginToken)
	}
	return nil
}

func (s *Service) issueTenantSession(
	ctx context.Context,
	identityID uuid.UUID,
	targetMembershipID, targetTenantID, clientID, scope, nonce string,
) (TokenSession, error) {
	identity, err := s.store.GetIdentityByID(ctx, identityID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "identity not found")
		}
		return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to load identity").WithCause(err)
	}
	if !auth.MembershipStatusAccessible(identity.Status) {
		return TokenSession{}, rest.NewError(http.StatusForbidden, CodeAuthAccountDisabled, "identity is disabled")
	}

	membership, err := s.resolveAccessibleMembership(ctx, identityID, targetMembershipID, targetTenantID)
	if err != nil {
		return TokenSession{}, err
	}

	sessionID, err := db.NewUUIDv7()
	if err != nil {
		return TokenSession{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to generate session id").WithCause(err)
	}
	refreshToken, err := generateOpaqueToken()
	if err != nil {
		return TokenSession{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to generate refresh token").WithCause(err)
	}

	fam := RefreshFamily{
		SessionID:    sessionID.String(),
		Realm:        authctx.RealmTenant,
		SubjectID:    identity.ID.String(),
		IdentityID:   identity.ID.String(),
		MembershipID: membership.MembershipID.String(),
		TenantID:     membership.TenantID.String(),
		ClientID:     clientID,
		Scope:        scope,
	}
	if err := s.redis.CreateRefreshFamily(ctx, fam, refreshToken, s.refreshTokenTTL); err != nil {
		return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to store refresh session").WithCause(err)
	}

	return s.finalizeTenantSession(ctx, identity, membership, fam, refreshToken, nonce)
}

func (s *Service) refreshTenantSession(ctx context.Context, fam RefreshFamily, oldRefreshToken string) (TokenSession, error) {
	identityID, err := uuid.Parse(fam.IdentityID)
	if err != nil {
		_ = s.redis.RevokeSessionFamily(ctx, authctx.RealmTenant, fam.SessionID, s.accessTokenTTL)
		return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "corrupt refresh family identity").WithCause(err)
	}
	membershipID, err := uuid.Parse(fam.MembershipID)
	if err != nil {
		_ = s.redis.RevokeSessionFamily(ctx, authctx.RealmTenant, fam.SessionID, s.accessTokenTTL)
		return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "corrupt refresh family membership").WithCause(err)
	}

	identity, err := s.store.GetIdentityByID(ctx, identityID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			_ = s.redis.RevokeSessionFamily(ctx, authctx.RealmTenant, fam.SessionID, s.accessTokenTTL)
			return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "identity is no longer active")
		}
		// 数据库瞬时故障返回 503 且不销毁旧 Refresh Token，避免瞬时抖动误杀正常会话。
		return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "database unavailable while verifying identity").WithCause(err)
	}
	if !auth.MembershipStatusAccessible(identity.Status) {
		_ = s.redis.RevokeSessionFamily(ctx, authctx.RealmTenant, fam.SessionID, s.accessTokenTTL)
		return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "identity is no longer active")
	}

	membership, err := s.store.GetMembershipForIdentityByID(ctx, identityID, membershipID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			_ = s.redis.RevokeSessionFamily(ctx, authctx.RealmTenant, fam.SessionID, s.accessTokenTTL)
			return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "membership or tenant is no longer active")
		}
		return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "database unavailable while verifying membership").WithCause(err)
	}
	if !auth.MembershipStatusAccessible(membership.Status) || !auth.TenantStatusAccessible(membership.TenantStatus) {
		_ = s.redis.RevokeSessionFamily(ctx, authctx.RealmTenant, fam.SessionID, s.accessTokenTTL)
		return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "membership or tenant is no longer active")
	}

	newRefreshToken, err := generateOpaqueToken()
	if err != nil {
		return TokenSession{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to generate refresh token").WithCause(err)
	}
	rotatedFam, err := s.redis.RotateRefreshToken(ctx, authctx.RealmTenant, oldRefreshToken, newRefreshToken, s.refreshTokenTTL, s.accessTokenTTL)
	if err != nil {
		return TokenSession{}, mapRefreshStoreError(err)
	}

	return s.finalizeTenantSession(ctx, identity, membership, rotatedFam, newRefreshToken, "")
}

func (s *Service) finalizeTenantSession(
	ctx context.Context,
	identity IdentityRecord,
	membership MembershipSummary,
	fam RefreshFamily,
	refreshToken, nonce string,
) (TokenSession, error) {
	if err := s.redis.SyncTenantMembershipState(ctx, TenantAuthStateSnapshot{
		TenantID:          membership.TenantID.String(),
		TenantStatus:      membership.TenantStatus,
		MembershipID:      membership.MembershipID.String(),
		MembershipStatus:  membership.Status,
		MembershipVersion: membership.Version,
	}); err != nil {
		return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to sync tenant auth state").WithCause(err)
	}

	accessToken, err := s.signers[authctx.RealmTenant].SignAccessToken(AccessTokenClaims{
		Subject:           identity.ID.String(),
		SessionID:         fam.SessionID,
		IdentityID:        identity.ID.String(),
		MembershipID:      membership.MembershipID.String(),
		MembershipVersion: membership.Version,
		ActiveTenantID:    membership.TenantID.String(),
		Scope:             fam.Scope,
		ClientID:          fam.ClientID,
		Nonce:             nonce,
	}, s.clock(), s.accessTokenTTL)
	if err != nil {
		return TokenSession{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to sign tenant access token").WithCause(err)
	}

	displayName := membership.DisplayName
	if displayName == "" {
		displayName = identity.DisplayName
	}
	return TokenSession{
		AccessToken:       accessToken,
		RefreshToken:      refreshToken,
		TokenType:         "Bearer",
		ExpiresIn:         maxSeconds(s.accessTokenTTL),
		Scope:             fam.Scope,
		Realm:             string(authctx.RealmTenant),
		SessionID:         fam.SessionID,
		IdentityID:        identity.ID.String(),
		MembershipID:      membership.MembershipID.String(),
		MembershipVersion: membership.Version,
		TenantID:          membership.TenantID.String(),
		TenantCode:        membership.TenantCode,
		TenantName:        membership.TenantName,
		DisplayName:       displayName,
	}, nil
}

func (s *Service) issuePlatformSession(ctx context.Context, operatorID uuid.UUID, clientID, scope, nonce string) (TokenSession, error) {
	op, err := s.store.GetOperatorByID(ctx, operatorID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "operator not found")
		}
		return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to load operator").WithCause(err)
	}
	if !auth.OperatorStatusAccessible(op.Status) {
		return TokenSession{}, rest.NewError(http.StatusForbidden, CodeAuthAccountDisabled, "operator is disabled")
	}

	sessionID, err := db.NewUUIDv7()
	if err != nil {
		return TokenSession{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to generate session id").WithCause(err)
	}
	refreshToken, err := generateOpaqueToken()
	if err != nil {
		return TokenSession{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to generate refresh token").WithCause(err)
	}

	fam := RefreshFamily{
		SessionID:  sessionID.String(),
		Realm:      authctx.RealmPlatform,
		SubjectID:  op.ID.String(),
		OperatorID: op.ID.String(),
		ClientID:   clientID,
		Scope:      scope,
	}
	if err := s.redis.CreateRefreshFamily(ctx, fam, refreshToken, s.refreshTokenTTL); err != nil {
		return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to store refresh session").WithCause(err)
	}

	return s.finalizePlatformSession(ctx, op, fam, refreshToken, nonce)
}

func (s *Service) refreshPlatformSession(ctx context.Context, fam RefreshFamily, oldRefreshToken string) (TokenSession, error) {
	operatorID, err := uuid.Parse(fam.OperatorID)
	if err != nil {
		_ = s.redis.RevokeSessionFamily(ctx, authctx.RealmPlatform, fam.SessionID, s.accessTokenTTL)
		return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "corrupt refresh family operator").WithCause(err)
	}

	op, err := s.store.GetOperatorByID(ctx, operatorID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			_ = s.redis.RevokeSessionFamily(ctx, authctx.RealmPlatform, fam.SessionID, s.accessTokenTTL)
			return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "operator is no longer active")
		}
		return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "database unavailable while verifying operator").WithCause(err)
	}
	if !auth.OperatorStatusAccessible(op.Status) {
		_ = s.redis.RevokeSessionFamily(ctx, authctx.RealmPlatform, fam.SessionID, s.accessTokenTTL)
		return TokenSession{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "operator is no longer active")
	}

	newRefreshToken, err := generateOpaqueToken()
	if err != nil {
		return TokenSession{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to generate refresh token").WithCause(err)
	}
	rotatedFam, err := s.redis.RotateRefreshToken(ctx, authctx.RealmPlatform, oldRefreshToken, newRefreshToken, s.refreshTokenTTL, s.accessTokenTTL)
	if err != nil {
		return TokenSession{}, mapRefreshStoreError(err)
	}

	return s.finalizePlatformSession(ctx, op, rotatedFam, newRefreshToken, "")
}

func (s *Service) finalizePlatformSession(
	ctx context.Context,
	op OperatorRecord,
	fam RefreshFamily,
	refreshToken, nonce string,
) (TokenSession, error) {
	if err := s.redis.SyncOperatorState(ctx, op.ID.String(), op.Status, op.Version); err != nil {
		return TokenSession{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to sync operator auth state").WithCause(err)
	}

	accessToken, err := s.signers[authctx.RealmPlatform].SignAccessToken(AccessTokenClaims{
		Subject:         op.ID.String(),
		SessionID:       fam.SessionID,
		OperatorID:      op.ID.String(),
		OperatorVersion: op.Version,
		Scope:           fam.Scope,
		ClientID:        fam.ClientID,
		Nonce:           nonce,
	}, s.clock(), s.accessTokenTTL)
	if err != nil {
		return TokenSession{}, rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "failed to sign platform access token").WithCause(err)
	}

	return TokenSession{
		AccessToken:     accessToken,
		RefreshToken:    refreshToken,
		TokenType:       "Bearer",
		ExpiresIn:       maxSeconds(s.accessTokenTTL),
		Scope:           fam.Scope,
		Realm:           string(authctx.RealmPlatform),
		SessionID:       fam.SessionID,
		OperatorID:      op.ID.String(),
		OperatorVersion: op.Version,
		DisplayName:     op.DisplayName,
	}, nil
}

func mapRefreshStoreError(err error) error {
	switch {
	case errors.Is(err, ErrRefreshTokenReplayed):
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "refresh token replay detected; session family revoked")
	case errors.Is(err, ErrRefreshTokenRevoked):
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "refresh token session family revoked")
	case errors.Is(err, ErrRefreshTokenInvalid):
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "refresh token is invalid or expired")
	default:
		return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to process refresh token").WithCause(err)
	}
}

func (s *Service) resolveAccessibleMembership(ctx context.Context, identityID uuid.UUID, membershipIDRaw, tenantIDRaw string) (MembershipSummary, error) {
	membershipIDRaw = strings.TrimSpace(membershipIDRaw)
	tenantIDRaw = strings.TrimSpace(tenantIDRaw)

	var (
		membership MembershipSummary
		err        error
	)

	switch {
	case membershipIDRaw != "":
		mid, parseErr := uuid.Parse(membershipIDRaw)
		if parseErr != nil {
			return MembershipSummary{}, rest.NewError(http.StatusForbidden, CodeAuthTenantAccessDenied, "invalid target membership_id")
		}
		membership, err = s.store.GetMembershipForIdentityByID(ctx, identityID, mid)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return MembershipSummary{}, rest.NewError(http.StatusForbidden, CodeAuthTenantAccessDenied, "target membership does not belong to current identity")
			}
			return MembershipSummary{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to resolve target membership").WithCause(err)
		}
		if tenantIDRaw != "" && membership.TenantID.String() != tenantIDRaw {
			return MembershipSummary{}, rest.NewError(http.StatusForbidden, CodeAuthTenantAccessDenied, "target tenant_id does not match membership")
		}
	case tenantIDRaw != "":
		tid, parseErr := uuid.Parse(tenantIDRaw)
		if parseErr != nil {
			return MembershipSummary{}, rest.NewError(http.StatusForbidden, CodeAuthTenantAccessDenied, "invalid target tenant_id")
		}
		membership, err = s.store.GetMembershipForIdentityByTenant(ctx, identityID, tid)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return MembershipSummary{}, rest.NewError(http.StatusForbidden, CodeAuthTenantAccessDenied, "current identity is not a member of target tenant")
			}
			return MembershipSummary{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to resolve target tenant membership").WithCause(err)
		}
	default:
		list, listErr := s.store.ListAccessibleMemberships(ctx, identityID)
		if listErr != nil {
			return MembershipSummary{}, rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "failed to list accessible memberships").WithCause(listErr)
		}
		switch len(list) {
		case 0:
			return MembershipSummary{}, rest.NewError(http.StatusForbidden, CodeAuthTenantAccessDenied, "identity has no accessible tenant membership")
		case 1:
			membership = list[0]
		default:
			return MembershipSummary{}, rest.NewError(http.StatusUnprocessableEntity, CodeAuthTenantSelectionRequired, "multiple accessible tenants found; specify tenant_id or membership_id")
		}
	}

	if !auth.MembershipStatusAccessible(membership.Status) || !auth.TenantStatusAccessible(membership.TenantStatus) {
		return MembershipSummary{}, rest.NewError(http.StatusForbidden, CodeAuthTenantAccessDenied, "target membership or tenant is not accessible")
	}
	return membership, nil
}

func (s *Service) validateClientAndRedirect(realm authctx.Realm, clientID, redirectURI string) (OAuthClient, error) {
	realmClients, ok := s.clients[realm]
	if !ok {
		return OAuthClient{}, rest.NewError(http.StatusBadRequest, CodeAuthInvalidClient, "unsupported realm")
	}
	client, ok := realmClients[strings.TrimSpace(clientID)]
	if !ok {
		return OAuthClient{}, rest.NewError(http.StatusBadRequest, CodeAuthInvalidClient, "unregistered oauth2 client_id")
	}
	redirectURI = strings.TrimSpace(redirectURI)
	if redirectURI == "" || !slices.Contains(client.RedirectURIs, redirectURI) {
		return OAuthClient{}, rest.NewError(http.StatusBadRequest, CodeAuthInvalidClient, "unregistered oauth2 redirect_uri")
	}
	return client, nil
}

func indexClients(list []OAuthClient) (map[string]OAuthClient, error) {
	if len(list) == 0 {
		return nil, errors.New("at least one oauth2 client must be registered")
	}
	out := make(map[string]OAuthClient, len(list))
	for _, c := range list {
		cid := strings.TrimSpace(c.ClientID)
		if cid == "" {
			return nil, errors.New("oauth2 client_id must not be empty")
		}
		if _, dup := out[cid]; dup {
			return nil, fmt.Errorf("duplicate oauth2 client_id %q", cid)
		}
		if len(c.RedirectURIs) == 0 {
			return nil, fmt.Errorf("oauth2 client %q must declare at least one redirect_uri", cid)
		}
		cleanURIs := make([]string, 0, len(c.RedirectURIs))
		for _, rawURI := range c.RedirectURIs {
			trimmed := strings.TrimSpace(rawURI)
			u, err := url.Parse(trimmed)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Fragment != "" {
				return nil, fmt.Errorf("oauth2 client %q has invalid redirect_uri %q", cid, rawURI)
			}
			cleanURIs = append(cleanURIs, trimmed)
		}
		out[cid] = OAuthClient{
			ClientID:     cid,
			RedirectURIs: cleanURIs,
			Scopes:       slices.Clone(c.Scopes),
		}
	}
	return out, nil
}

func validateScope(realm authctx.Realm, client OAuthClient, rawScope string) (string, error) {
	scope := strings.TrimSpace(rawScope)
	if scope == "" {
		return string(realm), nil
	}
	if len(client.Scopes) == 0 {
		if scope != string(realm) {
			return "", rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "unsupported scope for realm")
		}
		return scope, nil
	}
	for _, item := range strings.Fields(scope) {
		if !slices.Contains(client.Scopes, item) {
			return "", rest.NewError(http.StatusBadRequest, CodeAuthInvalidGrant, "requested scope is not allowed for client")
		}
	}
	return scope, nil
}

func mergeTenantSelection(codeMem, codeTenant, reqMem, reqTenant string) (string, string, error) {
	codeMem, codeTenant = strings.TrimSpace(codeMem), strings.TrimSpace(codeTenant)
	reqMem, reqTenant = strings.TrimSpace(reqMem), strings.TrimSpace(reqTenant)

	if codeMem != "" && reqMem != "" && codeMem != reqMem {
		return "", "", rest.NewError(http.StatusForbidden, CodeAuthTenantAccessDenied, "membership_id conflicts with authorization request")
	}
	if codeTenant != "" && reqTenant != "" && codeTenant != reqTenant {
		return "", "", rest.NewError(http.StatusForbidden, CodeAuthTenantAccessDenied, "tenant_id conflicts with authorization request")
	}
	mem := reqMem
	if mem == "" {
		mem = codeMem
	}
	ten := reqTenant
	if ten == "" {
		ten = codeTenant
	}
	return mem, ten, nil
}

func toMembershipViews(items []MembershipSummary) []TenantMembershipView {
	out := make([]TenantMembershipView, 0, len(items))
	for _, m := range items {
		out = append(out, TenantMembershipView{
			MembershipID: m.MembershipID.String(),
			TenantID:     m.TenantID.String(),
			TenantCode:   m.TenantCode,
			TenantName:   m.TenantName,
			TenantStatus: m.TenantStatus,
			DisplayName:  m.DisplayName,
			IsOwner:      m.IsOwner,
		})
	}
	return out
}

// isValidPKCEVerifier 遵循 RFC 7636 第 4.1 节校验 code_verifier 长度（43..128）与合法字符集。
func isValidPKCEVerifier(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		isUnreserved := c == '-' || c == '.' || c == '_' || c == '~'
		if !isAlpha && !isDigit && !isUnreserved {
			return false
		}
	}
	return true
}

// isValidPKCEChallenge 校验 S256 模式的 code_challenge 为无填充 base64url 编码的 32 字节摘要（长度固定为 43）。
func isValidPKCEChallenge(c string) bool {
	if len(c) != 43 {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(c)
	return err == nil && len(decoded) == sha256.Size
}

// verifyPKCES256 以常量时间核对 base64url(SHA-256(verifier)) 是否等于授权阶段记录的 code_challenge。
func verifyPKCES256(verifier, expectedChallenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(expectedChallenge)) == 1
}
