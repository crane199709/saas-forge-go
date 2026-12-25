package iam

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
)

const (
	tenantLoginCookieName   = "forge_tenant_login"
	platformLoginCookieName = "forge_platform_login"
	loginTokenHeader        = "X-Forge-Login-Token"
	maxOAuthFormBytes       = 64 * 1024
)

// RegisterRoutes 将双 Realm OAuth2.1 + PKCE、OIDC Discovery、JWKS 及 REST 认证端点挂载到 chi 与 huma API。
// 协议端点（/.well-known/*、/oauth2/*）严格遵循 OIDC / OAuth2.1 协议格式；
// /iam/v1/auth/* 与 /platform/v1/auth/* 经 huma 注册自动导出 OpenAPI 3.1 规范。
func RegisterRoutes(router chi.Router, api *rest.API, svc *Service, verifier *auth.Verifier) {
	catalog := api.Catalog()

	// 1. 双 Realm 独立的 OIDC Discovery、JWKS 与 OAuth2.1 协议端点（互不共用路径与密钥）。
	registerProtocolRoutes(router, catalog, svc, authctx.RealmTenant, "/iam", tenantLoginCookieName)
	registerProtocolRoutes(router, catalog, svc, authctx.RealmPlatform, "/platform", platformLoginCookieName)

	// 2. 双 Realm REST JSON 认证端点（由 huma 统一生成 OpenAPI 3.1 与扩展 RFC 9457 错误契约）。
	registerTenantRESTRoutes(api.Huma(), svc, verifier)
	registerPlatformRESTRoutes(api.Huma(), svc, verifier)
}

func registerProtocolRoutes(
	router chi.Router,
	catalog *rest.Catalog,
	svc *Service,
	realm authctx.Realm,
	prefix, cookieName string,
) {
	router.Get(prefix+"/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		doc, err := svc.OIDCDiscovery(realm)
		if err != nil {
			rest.WriteProblem(w, r, catalog, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(doc)
	})

	router.Get(prefix+"/oauth2/jwks", func(w http.ResponseWriter, r *http.Request) {
		jwks, err := svc.JWKS(realm)
		if err != nil {
			rest.WriteProblem(w, r, catalog, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(jwks)
	})

	router.Get(prefix+"/oauth2/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		loginToken := resolveLoginToken(r, cookieName)
		redirectTarget, err := svc.Authorize(r.Context(), realm, AuthorizeRequest{
			ResponseType:        q.Get("response_type"),
			ClientID:            q.Get("client_id"),
			RedirectURI:         q.Get("redirect_uri"),
			Scope:               q.Get("scope"),
			State:               q.Get("state"),
			Nonce:               q.Get("nonce"),
			CodeChallenge:       q.Get("code_challenge"),
			CodeChallengeMethod: q.Get("code_challenge_method"),
			LoginToken:          loginToken,
			MembershipID:        q.Get("membership_id"),
			TenantID:            q.Get("tenant_id"),
		})
		if err != nil {
			rest.WriteProblem(w, r, catalog, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		http.Redirect(w, r, redirectTarget, http.StatusFound)
	})

	router.Post(prefix+"/oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")

		rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxOAuthFormBytes+1))
		if err != nil || len(rawBody) > maxOAuthFormBytes {
			writeOAuth2Error(w, http.StatusBadRequest, "invalid_request", "malformed or oversized token request body")
			return
		}
		values, err := url.ParseQuery(string(rawBody))
		if err != nil {
			writeOAuth2Error(w, http.StatusBadRequest, "invalid_request", "invalid form-encoded body")
			return
		}

		grantType := strings.TrimSpace(values.Get("grant_type"))
		var session TokenSession
		switch grantType {
		case "authorization_code":
			session, err = svc.ExchangeCode(r.Context(), realm, ExchangeCodeRequest{
				Code:         values.Get("code"),
				CodeVerifier: values.Get("code_verifier"),
				ClientID:     values.Get("client_id"),
				RedirectURI:  values.Get("redirect_uri"),
				MembershipID: values.Get("membership_id"),
				TenantID:     values.Get("tenant_id"),
			})
		case "refresh_token":
			session, err = svc.Refresh(r.Context(), realm, values.Get("refresh_token"), values.Get("client_id"))
		default:
			writeOAuth2Error(w, http.StatusBadRequest, "unsupported_grant_type", "only authorization_code and refresh_token are supported")
			return
		}

		if err != nil {
			writeMappedOAuth2Error(w, err)
			return
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  session.AccessToken,
			"token_type":    session.TokenType,
			"expires_in":    session.ExpiresIn,
			"refresh_token": session.RefreshToken,
			"scope":         session.Scope,
		})
	})
}

// --- REST 请求/响应 DTO（严禁复用数据库结构体，字段统一 snake_case） ---

type loginRequest struct {
	Body struct {
		Username string `json:"username" minLength:"1" doc:"Username or email"`
		Password string `json:"password" minLength:"1" doc:"Account password"`
	}
}

type tenantLoginResponse struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      LoginTenantResult
}

type platformLoginResponse struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      LoginPlatformResult
}

type exchangeRequest struct {
	Body struct {
		Code         string `json:"code" minLength:"1" doc:"Single-use OAuth2 authorization code"`
		CodeVerifier string `json:"code_verifier" minLength:"43" maxLength:"128" doc:"PKCE S256 code verifier"`
		ClientID     string `json:"client_id" minLength:"1" doc:"Registered OAuth2 client identifier"`
		RedirectURI  string `json:"redirect_uri" minLength:"1" doc:"Registered exact redirect URI"`
		MembershipID string `json:"membership_id,omitempty" doc:"Optional target membership ID (Tenant Realm only)"`
		TenantID     string `json:"tenant_id,omitempty" doc:"Optional target tenant ID (Tenant Realm only)"`
	}
}

type refreshRequest struct {
	Body struct {
		RefreshToken string `json:"refresh_token" minLength:"1" doc:"Current active refresh token"`
		ClientID     string `json:"client_id,omitempty" doc:"Optional OAuth2 client identifier for binding verification"`
	}
}

type tokenSessionResponse struct {
	CacheControl string `header:"Cache-Control"`
	Pragma       string `header:"Pragma"`
	Body         TokenSession
}

type membershipsResponse struct {
	Body rest.Page[TenantMembershipView]
}

type switchTenantRequest struct {
	Body struct {
		TenantID     string `json:"tenant_id,omitempty" doc:"Target Active Tenant ID"`
		MembershipID string `json:"membership_id,omitempty" doc:"Target Membership ID"`
	}
}

type logoutRequest struct {
	LoginToken string `header:"X-Forge-Login-Token"`
	Cookie     string `header:"Cookie"`
}

type logoutResponse struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
}

func registerTenantRESTRoutes(api huma.API, svc *Service, verifier *auth.Verifier) {
	requireTenant := requireRealmMiddleware(api, verifier, svc, authctx.RealmTenant)
	secureCookie := isHTTPSIssuer(svc.RealmIssuer(authctx.RealmTenant))

	huma.Register(api, huma.Operation{
		OperationID: "iam-auth-login",
		Method:      http.MethodPost,
		Path:        "/iam/v1/auth/login",
		Summary:     "Tenant Realm first-factor password login",
		Tags:        []string{"IAM Auth"},
	}, func(ctx context.Context, input *loginRequest) (*tenantLoginResponse, error) {
		res, err := svc.LoginTenant(ctx, input.Body.Username, input.Body.Password)
		if err != nil {
			return nil, err
		}
		return &tenantLoginResponse{
			SetCookie: buildLoginCookie(tenantLoginCookieName, "/iam", res.LoginToken, int(maxSeconds(svc.LoginTicketTTL())), secureCookie),
			Body:      res,
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "iam-auth-exchange",
		Method:      http.MethodPost,
		Path:        "/iam/v1/auth/exchange",
		Summary:     "Tenant Realm PKCE authorization code exchange",
		Tags:        []string{"IAM Auth"},
	}, func(ctx context.Context, input *exchangeRequest) (*tokenSessionResponse, error) {
		session, err := svc.ExchangeCode(ctx, authctx.RealmTenant, ExchangeCodeRequest{
			Code:         input.Body.Code,
			CodeVerifier: input.Body.CodeVerifier,
			ClientID:     input.Body.ClientID,
			RedirectURI:  input.Body.RedirectURI,
			MembershipID: input.Body.MembershipID,
			TenantID:     input.Body.TenantID,
		})
		if err != nil {
			return nil, err
		}
		return &tokenSessionResponse{
			CacheControl: "no-store",
			Pragma:       "no-cache",
			Body:         session,
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "iam-auth-refresh",
		Method:      http.MethodPost,
		Path:        "/iam/v1/auth/refresh",
		Summary:     "Tenant Realm refresh token rotation",
		Tags:        []string{"IAM Auth"},
	}, func(ctx context.Context, input *refreshRequest) (*tokenSessionResponse, error) {
		session, err := svc.Refresh(ctx, authctx.RealmTenant, input.Body.RefreshToken, input.Body.ClientID)
		if err != nil {
			return nil, err
		}
		return &tokenSessionResponse{
			CacheControl: "no-store",
			Pragma:       "no-cache",
			Body:         session,
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "iam-auth-memberships",
		Method:      http.MethodGet,
		Path:        "/iam/v1/auth/memberships",
		Summary:     "List accessible memberships for current authenticated Identity",
		Tags:        []string{"IAM Auth"},
		Middlewares: huma.Middlewares{requireTenant},
	}, func(ctx context.Context, _ *struct{}) (*membershipsResponse, error) {
		p, ok := authctx.PrincipalFrom(ctx)
		if !ok {
			return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthUnauthenticated, "unauthenticated")
		}
		items, err := svc.ListMyMemberships(ctx, p)
		if err != nil {
			return nil, err
		}
		pageSize := len(items)
		if pageSize < 1 {
			pageSize = 1
		}
		return &membershipsResponse{
			Body: rest.NewPage(items, 1, pageSize, int64(len(items))),
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "iam-auth-switch-tenant",
		Method:      http.MethodPost,
		Path:        "/iam/v1/auth/switch",
		Summary:     "Switch Active Tenant without re-entering credentials",
		Tags:        []string{"IAM Auth"},
		Middlewares: huma.Middlewares{requireTenant},
	}, func(ctx context.Context, input *switchTenantRequest) (*tokenSessionResponse, error) {
		p, ok := authctx.PrincipalFrom(ctx)
		if !ok {
			return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthUnauthenticated, "unauthenticated")
		}
		session, err := svc.SwitchTenant(ctx, p, SwitchTenantRequest{
			TenantID:     input.Body.TenantID,
			MembershipID: input.Body.MembershipID,
		})
		if err != nil {
			return nil, err
		}
		return &tokenSessionResponse{
			CacheControl: "no-store",
			Pragma:       "no-cache",
			Body:         session,
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "iam-auth-logout",
		Method:        http.MethodPost,
		Path:          "/iam/v1/auth/logout",
		Summary:       "Logout current Tenant Realm session and immediately revoke it",
		Tags:          []string{"IAM Auth"},
		DefaultStatus: http.StatusNoContent,
		Middlewares:   huma.Middlewares{requireTenant},
	}, func(ctx context.Context, input *logoutRequest) (*logoutResponse, error) {
		p, ok := authctx.PrincipalFrom(ctx)
		if !ok {
			return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthUnauthenticated, "unauthenticated")
		}
		token := extractLoginTokenFromHeaders(input.LoginToken, input.Cookie, tenantLoginCookieName)
		if err := svc.Logout(ctx, authctx.RealmTenant, p, token); err != nil {
			return nil, err
		}
		return &logoutResponse{
			SetCookie: buildLoginCookie(tenantLoginCookieName, "/iam", "", -1, secureCookie),
		}, nil
	})
}

func registerPlatformRESTRoutes(api huma.API, svc *Service, verifier *auth.Verifier) {
	requirePlatform := requireRealmMiddleware(api, verifier, svc, authctx.RealmPlatform)
	secureCookie := isHTTPSIssuer(svc.RealmIssuer(authctx.RealmPlatform))

	huma.Register(api, huma.Operation{
		OperationID: "platform-auth-login",
		Method:      http.MethodPost,
		Path:        "/platform/v1/auth/login",
		Summary:     "Platform Realm first-factor password login",
		Tags:        []string{"Platform Auth"},
	}, func(ctx context.Context, input *loginRequest) (*platformLoginResponse, error) {
		res, err := svc.LoginPlatform(ctx, input.Body.Username, input.Body.Password)
		if err != nil {
			return nil, err
		}
		return &platformLoginResponse{
			SetCookie: buildLoginCookie(platformLoginCookieName, "/platform", res.LoginToken, int(maxSeconds(svc.LoginTicketTTL())), secureCookie),
			Body:      res,
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "platform-auth-exchange",
		Method:      http.MethodPost,
		Path:        "/platform/v1/auth/exchange",
		Summary:     "Platform Realm PKCE authorization code exchange",
		Tags:        []string{"Platform Auth"},
	}, func(ctx context.Context, input *exchangeRequest) (*tokenSessionResponse, error) {
		session, err := svc.ExchangeCode(ctx, authctx.RealmPlatform, ExchangeCodeRequest{
			Code:         input.Body.Code,
			CodeVerifier: input.Body.CodeVerifier,
			ClientID:     input.Body.ClientID,
			RedirectURI:  input.Body.RedirectURI,
		})
		if err != nil {
			return nil, err
		}
		return &tokenSessionResponse{
			CacheControl: "no-store",
			Pragma:       "no-cache",
			Body:         session,
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "platform-auth-refresh",
		Method:      http.MethodPost,
		Path:        "/platform/v1/auth/refresh",
		Summary:     "Platform Realm refresh token rotation",
		Tags:        []string{"Platform Auth"},
	}, func(ctx context.Context, input *refreshRequest) (*tokenSessionResponse, error) {
		session, err := svc.Refresh(ctx, authctx.RealmPlatform, input.Body.RefreshToken, input.Body.ClientID)
		if err != nil {
			return nil, err
		}
		return &tokenSessionResponse{
			CacheControl: "no-store",
			Pragma:       "no-cache",
			Body:         session,
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "platform-auth-logout",
		Method:        http.MethodPost,
		Path:          "/platform/v1/auth/logout",
		Summary:       "Logout current Platform Realm session and immediately revoke it",
		Tags:          []string{"Platform Auth"},
		DefaultStatus: http.StatusNoContent,
		Middlewares:   huma.Middlewares{requirePlatform},
	}, func(ctx context.Context, input *logoutRequest) (*logoutResponse, error) {
		p, ok := authctx.PrincipalFrom(ctx)
		if !ok {
			return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthUnauthenticated, "unauthenticated")
		}
		token := extractLoginTokenFromHeaders(input.LoginToken, input.Cookie, platformLoginCookieName)
		if err := svc.Logout(ctx, authctx.RealmPlatform, p, token); err != nil {
			return nil, err
		}
		return &logoutResponse{
			SetCookie: buildLoginCookie(platformLoginCookieName, "/platform", "", -1, secureCookie),
		}, nil
	})
}

// requireRealmMiddleware 为 huma 端点提供纵深防御的本地 JWKS 验签、严格 Realm 隔离及 Redis 实时状态核对，
// 即使请求绕过网关直达 forge-core，已登出、重放撤销或版本过期的令牌也无法继续换票或访问受保护端点。
func requireRealmMiddleware(api huma.API, verifier *auth.Verifier, svc *Service, realm authctx.Realm) func(ctx huma.Context, next func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if verifier == nil {
			_ = huma.WriteErr(api, ctx, http.StatusInternalServerError, "auth verifier not configured",
				rest.NewError(http.StatusInternalServerError, rest.CodeSystemInternal, "auth verifier is not configured"))
			return
		}
		rawToken, ok := auth.ExtractBearerToken(ctx.Header("Authorization"))
		if !ok {
			ctx.SetHeader("WWW-Authenticate", `Bearer realm="forge-core"`)
			_ = huma.WriteErr(api, ctx, http.StatusUnauthorized, "unauthenticated",
				rest.NewError(http.StatusUnauthorized, rest.CodeAuthUnauthenticated, "missing or malformed Authorization Bearer header"))
			return
		}
		principal, err := verifier.Verify(ctx.Context(), rawToken, realm)
		if err != nil {
			writeHumaAuthErr(api, ctx, err)
			return
		}
		if err := svc.VerifyActiveSession(ctx.Context(), principal); err != nil {
			writeHumaAuthErr(api, ctx, err)
			return
		}
		next(huma.WithContext(ctx, authctx.WithPrincipal(ctx.Context(), principal)))
	}
}

func writeHumaAuthErr(api huma.API, ctx huma.Context, err error) {
	status := http.StatusUnauthorized
	if re, ok := errors.AsType[*rest.Error](err); ok {
		status = re.Status
	}
	if status == http.StatusUnauthorized {
		ctx.SetHeader("WWW-Authenticate", `Bearer error="invalid_token"`)
	}
	_ = huma.WriteErr(api, ctx, status, err.Error(), err)
}

// resolveLoginToken 仅从专用请求头或同源 HttpOnly Cookie 提取登录票据，禁止从 URL Query 接收敏感凭据以防日志泄露。
func resolveLoginToken(r *http.Request, cookieName string) string {
	if headerVal := strings.TrimSpace(r.Header.Get(loginTokenHeader)); headerVal != "" {
		return headerVal
	}
	if cookie, err := r.Cookie(cookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
		return strings.TrimSpace(cookie.Value)
	}
	return ""
}

func extractLoginTokenFromHeaders(headerVal, cookieHeader, cookieName string) string {
	if v := strings.TrimSpace(headerVal); v != "" {
		return v
	}
	if cookieHeader == "" {
		return ""
	}
	// 使用标准库 net/http 解析 Cookie 请求头，避免手工切分边界错误。
	req := &http.Request{Header: http.Header{"Cookie": []string{cookieHeader}}}
	if c, err := req.Cookie(cookieName); err == nil {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func isHTTPSIssuer(issuer string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(issuer)), "https://")
}

func buildLoginCookie(name, path, value string, maxAge int, secure bool) http.Cookie {
	return http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
}

func writeOAuth2Error(w http.ResponseWriter, status int, oauthErr, description string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":             oauthErr,
		"error_description": description,
	})
}

// writeMappedOAuth2Error 按 RFC 6749 §5.2 / OAuth 2.1 规范将领域错误映射为标准 /oauth2/token 错误响应。
func writeMappedOAuth2Error(w http.ResponseWriter, err error) {
	re, ok := errors.AsType[*rest.Error](err)
	if !ok {
		writeOAuth2Error(w, http.StatusInternalServerError, "server_error", "internal server error")
		return
	}
	switch re.Code {
	case CodeAuthInvalidClient:
		writeOAuth2Error(w, http.StatusBadRequest, "invalid_client", re.Detail)
	case CodeAuthInvalidGrant, rest.CodeAuthInvalidToken, rest.CodeAuthExpiredToken,
		CodeAuthTenantAccessDenied, CodeAuthAccountDisabled, CodeAuthTenantSelectionRequired:
		writeOAuth2Error(w, http.StatusBadRequest, "invalid_grant", re.Detail)
	case rest.CodeSystemUnavailable:
		writeOAuth2Error(w, http.StatusServiceUnavailable, "temporarily_unavailable", re.Detail)
	default:
		writeOAuth2Error(w, http.StatusBadRequest, "invalid_request", re.Detail)
	}
}
