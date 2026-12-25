package auth

import (
	"net/http"
	"strings"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
)

// MiddlewareOption configures the JWT authentication HTTP middleware.
type MiddlewareOption func(*middlewareOptions)

type middlewareOptions struct {
	allowedRealms       []authctx.Realm
	requireActiveTenant bool
	catalog             *rest.Catalog
}

// WithAllowedRealms restricts the route group to tokens issued for the given
// Realm(s), returning 403 auth.realm_mismatch for valid tokens from another
// Realm.
func WithAllowedRealms(realms ...authctx.Realm) MiddlewareOption {
	return func(o *middlewareOptions) {
		o.allowedRealms = append([]authctx.Realm(nil), realms...)
	}
}

// WithRequireActiveTenant rejects authenticated Tenant Realm requests that do
// not carry an Active Tenant (for example, pre-Tenant-Switch discovery tokens).
func WithRequireActiveTenant() MiddlewareOption {
	return func(o *middlewareOptions) {
		o.requireActiveTenant = true
	}
}

// WithCatalog overrides the Error Code i18n catalog used when writing RFC 9457
// Problem Details responses on auth failure.
func WithCatalog(c *rest.Catalog) MiddlewareOption {
	return func(o *middlewareOptions) {
		if c != nil {
			o.catalog = c
		}
	}
}

// Middleware verifies incoming Bearer JWTs locally using verifier, enforces
// Realm and Active Tenant constraints, injects authctx.Principal into the
// request context, and writes extended RFC 9457 Problem Details on failure.
func Middleware(verifier *Verifier, opts ...MiddlewareOption) func(http.Handler) http.Handler {
	cfg := middlewareOptions{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return func(next http.Handler) http.Handler {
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

			ctx := authctx.WithPrincipal(r.Context(), principal)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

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
