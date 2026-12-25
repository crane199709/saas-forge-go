package auth

import (
	"net/http"
	"strings"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
)

// MiddlewareOption 使用函数式选项模式配置 JWT 认证 HTTP 中间件的行为。
type MiddlewareOption func(*middlewareOptions)

type middlewareOptions struct {
	allowedRealms       []authctx.Realm // 允许访问该路由组的认证域（Realm）白名单；为空表示允许 Verifier 已配置的任意域
	requireActiveTenant bool            // 是否强制要求请求携带当前租户（Active Tenant）
	catalog             *rest.Catalog   // 认证失败时生成国际化 user_tip 所用的错误码词典
}

// WithAllowedRealms 限制路由组仅接受指定域（Realm）签发的令牌；
// 若令牌本身有效但属于其他域，将返回 403 与错误码 auth.realm_mismatch。
func WithAllowedRealms(realms ...authctx.Realm) MiddlewareOption {
	return func(o *middlewareOptions) {
		// 复制一份切片，避免调用方后续修改原切片影响中间件内部状态。
		o.allowedRealms = append([]authctx.Realm(nil), realms...)
	}
}

// WithRequireActiveTenant 拒绝未携带当前租户（Active Tenant）的 Tenant Realm 请求
// （例如刚完成第一因素登录、尚未执行 Tenant Switch 选定租户时的发现令牌）。
func WithRequireActiveTenant() MiddlewareOption {
	return func(o *middlewareOptions) {
		o.requireActiveTenant = true
	}
}

// WithCatalog 覆盖认证失败输出 RFC 9457 Problem Details 时使用的错误码国际化词典。
func WithCatalog(c *rest.Catalog) MiddlewareOption {
	return func(o *middlewareOptions) {
		if c != nil {
			o.catalog = c
		}
	}
}

// Middleware 返回标准的 net/http 中间件函数（func(http.Handler) http.Handler），可直接挂载到 chi 路由：
// 1. 从 Authorization 请求头提取 Bearer JWT；
// 2. 使用 verifier 本地完成 JWKS 验签并校验域（Realm）限制；
// 3. 按需检查是否携带 Active Tenant；
// 4. 将校验通过的 authctx.Principal 注入请求 context 后放行；失败时统一输出扩展 RFC 9457 Problem Details。
func Middleware(verifier *Verifier, opts ...MiddlewareOption) func(http.Handler) http.Handler {
	cfg := middlewareOptions{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return func(next http.Handler) http.Handler {
		// http.HandlerFunc 是适配器类型：将普通函数包装成实现了 http.Handler 接口的对象。
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if verifier == nil {
				rest.WriteProblem(w, r, cfg.catalog, rest.NewError(
					http.StatusInternalServerError,
					rest.CodeSystemInternal,
					"auth verifier is not configured",
				))
				return
			}

			rawToken, ok := extractBearerToken(r.Header.Get("Authorization"))
			if !ok {
				rest.WriteProblem(w, r, cfg.catalog, rest.NewError(
					http.StatusUnauthorized,
					rest.CodeAuthUnauthenticated,
					"missing or malformed Authorization Bearer header",
				))
				return
			}

			principal, err := verifier.Verify(r.Context(), rawToken, cfg.allowedRealms...)
			if err != nil {
				rest.WriteProblem(w, r, cfg.catalog, err)
				return
			}

			if cfg.requireActiveTenant && principal.ActiveTenantID == "" {
				rest.WriteProblem(w, r, cfg.catalog, rest.NewError(
					http.StatusForbidden,
					rest.CodeAuthForbidden,
					"active tenant context is required for this endpoint",
				))
				return
			}

			// r.WithContext 会浅拷贝 *http.Request 并替换其 context，把 Principal 传递给下游 handler。
			ctx := authctx.WithPrincipal(r.Context(), principal)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// extractBearerToken 解析形如 "Bearer <token>" 的 Authorization 请求头（协议名不区分大小写）。
func extractBearerToken(header string) (string, bool) {
	header = strings.TrimSpace(header)
	if header == "" {
		return "", false
	}
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	return token, true
}
