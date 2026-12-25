// Package auth provides local JWKS-cached JWT verification and net/http
// authentication middleware with strict Platform Realm / Tenant Realm
// isolation and Active Tenant context injection.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jws"
	"github.com/lestrrat-go/jwx/v3/jwt"
)

const (
	// Standard Forge JWT private claim keys shared across Platform Core and Business Services.
	ClaimRealm             = "realm"
	ClaimTenantID          = "tenant_id"
	ClaimIdentityID        = "identity_id"
	ClaimMembershipID      = "membership_id"
	ClaimMembershipVersion = "membership_version"
	ClaimOperatorID        = "operator_id"
	ClaimSessionID         = "sid"

	defaultRefreshInterval    = 5 * time.Minute
	defaultMinRefreshInterval = 10 * time.Second
	defaultJWKSHTTPTimeout    = 5 * time.Second
	maxJWKSBodyBytes          = 1 << 20 // 1 MiB
)

// RealmConfig configures local JWKS verification for one authentication Realm.
type RealmConfig struct {
	Realm              authctx.Realm
	Issuer             string
	JWKSURL            string
	StaticSet          jwk.Set
	Audience           string
	RefreshInterval    time.Duration
	MinRefreshInterval time.Duration
	HTTPClient         *http.Client
	Clock              jwt.Clock
}

// Verifier validates JWTs locally against one or more configured Realm JWKS
// caches and returns a verified authctx.Principal.
type Verifier struct {
	byIssuer map[string]*realmVerifier
}

type realmVerifier struct {
	cfg        RealmConfig
	httpClient *http.Client

	cacheMu     sync.RWMutex
	cachedSet   jwk.Set
	fetchedAt   time.Time
	lastRefresh time.Time

	fetchMu sync.Mutex
}

// NewVerifier creates a local JWT verifier supporting one Realm (typical for a
// Business Service) or both Platform Realm and Tenant Realm (typical for
// forge-gateway and forge-core). Duplicate realms or issuers are rejected.
func NewVerifier(realms ...RealmConfig) (*Verifier, error) {
	if len(realms) == 0 {
		return nil, errors.New("auth: at least one RealmConfig is required")
	}

	byIssuer := make(map[string]*realmVerifier, len(realms))
	seenRealms := make(map[authctx.Realm]bool, len(realms))

	for _, rc := range realms {
		if rc.Realm != authctx.RealmTenant && rc.Realm != authctx.RealmPlatform {
			return nil, fmt.Errorf("auth: unsupported realm %q", rc.Realm)
		}
		if seenRealms[rc.Realm] {
			return nil, fmt.Errorf("auth: duplicate realm %q", rc.Realm)
		}
		seenRealms[rc.Realm] = true

		rc.Issuer = strings.TrimSpace(rc.Issuer)
		if rc.Issuer == "" {
			return nil, fmt.Errorf("auth: issuer is required for realm %q", rc.Realm)
		}
		if _, dup := byIssuer[rc.Issuer]; dup {
			return nil, fmt.Errorf("auth: duplicate issuer %q", rc.Issuer)
		}

		rc.JWKSURL = strings.TrimSpace(rc.JWKSURL)
		if rc.JWKSURL == "" && rc.StaticSet == nil {
			return nil, fmt.Errorf("auth: either JWKSURL or StaticSet is required for realm %q", rc.Realm)
		}
		if rc.RefreshInterval <= 0 {
			rc.RefreshInterval = defaultRefreshInterval
		}
		if rc.MinRefreshInterval <= 0 {
			rc.MinRefreshInterval = defaultMinRefreshInterval
		}

		client := rc.HTTPClient
		if client == nil {
			client = &http.Client{Timeout: defaultJWKSHTTPTimeout}
		}

		rv := &realmVerifier{
			cfg:        rc,
			httpClient: client,
			cachedSet:  rc.StaticSet,
		}
		if rc.StaticSet != nil {
			rv.fetchedAt = rv.now()
		}
		byIssuer[rc.Issuer] = rv
	}

	return &Verifier{byIssuer: byIssuer}, nil
}

// Verify parses and cryptographically verifies rawToken against the matching
// Realm's cached JWKS. If allowedRealms is non-empty, tokens belonging to a
// valid but disallowed Realm are rejected with 403 auth.realm_mismatch.
func (v *Verifier) Verify(ctx context.Context, rawToken string, allowedRealms ...authctx.Realm) (authctx.Principal, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return authctx.Principal{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthUnauthenticated, "missing bearer token")
	}

	rawBytes := []byte(rawToken)
	kid, err := extractKeyID(rawBytes)
	if err != nil {
		return authctx.Principal{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "malformed jwt header").WithCause(err)
	}

	// Read unverified issuer strictly to select the trusted RealmConfig; the
	// signature and issuer claim are verified cryptographically below.
	unverified, err := jwt.Parse(rawBytes, jwt.WithVerify(false), jwt.WithValidate(false))
	if err != nil {
		return authctx.Principal{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "malformed jwt payload").WithCause(err)
	}
	issuer, ok := unverified.Issuer()
	if !ok || strings.TrimSpace(issuer) == "" {
		return authctx.Principal{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "missing token issuer")
	}

	rv, ok := v.byIssuer[issuer]
	if !ok {
		return authctx.Principal{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "untrusted token issuer")
	}

	tok, err := rv.verifyToken(ctx, rawBytes, kid)
	if err != nil {
		return authctx.Principal{}, err
	}

	if len(allowedRealms) > 0 && !slices.Contains(allowedRealms, rv.cfg.Realm) {
		return authctx.Principal{}, rest.NewError(http.StatusForbidden, rest.CodeAuthRealmMismatch, "token realm not allowed for this endpoint")
	}

	return buildPrincipal(rv.cfg.Realm, tok)
}

func (rv *realmVerifier) now() time.Time {
	if rv.cfg.Clock != nil {
		return rv.cfg.Clock.Now()
	}
	return time.Now()
}

func (rv *realmVerifier) verifyToken(ctx context.Context, rawBytes []byte, kid string) (jwt.Token, error) {
	keySet, err := rv.getKeySet(ctx, kid, false)
	if err != nil {
		return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "unable to load jwks").WithCause(err)
	}

	tok, err := rv.parseAndVerify(rawBytes, keySet)
	if err != nil {
		// Any post-signature claim validation failure (exp, nbf, iat, iss, aud, missing required claims)
		// cannot be cured by refreshing JWKS.
		if errors.Is(err, jwt.TokenExpiredError()) {
			return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthExpiredToken, "access token expired").WithCause(err)
		}
		if errors.Is(err, jwt.ValidateError()) {
			return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "token claim validation failed").WithCause(err)
		}

		// Key rotation fallback: perform at most one cooldown-guarded JWKS refresh and retry.
		if rv.cfg.JWKSURL != "" {
			refreshedSet, refreshErr := rv.getKeySet(ctx, kid, true)
			if refreshErr == nil && refreshedSet != nil && refreshedSet != keySet {
				tok, err = rv.parseAndVerify(rawBytes, refreshedSet)
			}
		}
	}

	if err != nil {
		if errors.Is(err, jwt.TokenExpiredError()) {
			return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthExpiredToken, "access token expired").WithCause(err)
		}
		return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "token verification failed").WithCause(err)
	}
	return tok, nil
}

func (rv *realmVerifier) parseAndVerify(rawBytes []byte, keySet jwk.Set) (jwt.Token, error) {
	opts := []jwt.ParseOption{
		jwt.WithKeySet(keySet, jws.WithInferAlgorithmFromKey(true)),
		jwt.WithIssuer(rv.cfg.Issuer),
		jwt.WithRequiredClaim(jwt.ExpirationKey),
		jwt.WithRequiredClaim(jwt.SubjectKey),
		jwt.WithValidate(true),
	}
	if rv.cfg.Audience != "" {
		opts = append(opts, jwt.WithAudience(rv.cfg.Audience))
	}
	if rv.cfg.Clock != nil {
		opts = append(opts, jwt.WithClock(rv.cfg.Clock))
	}
	return jwt.Parse(rawBytes, opts...)
}

type jwksCacheSnapshot struct {
	set           jwk.Set
	fresh         bool
	hasKid        bool
	canRefreshNow bool
}

func (rv *realmVerifier) cacheSnapshot(now time.Time, kid string) jwksCacheSnapshot {
	rv.cacheMu.RLock()
	defer rv.cacheMu.RUnlock()

	hasKid := true
	if rv.cachedSet != nil && kid != "" {
		_, hasKid = rv.cachedSet.LookupKeyID(kid)
	}
	return jwksCacheSnapshot{
		set:           rv.cachedSet,
		fresh:         rv.cachedSet != nil && now.Sub(rv.fetchedAt) < rv.cfg.RefreshInterval,
		hasKid:        hasKid,
		canRefreshNow: rv.lastRefresh.IsZero() || now.Sub(rv.lastRefresh) >= rv.cfg.MinRefreshInterval,
	}
}

func (s jwksCacheSnapshot) shouldReturnCached(forceRefresh bool) bool {
	if s.set == nil {
		return false
	}
	if s.fresh && s.hasKid && !forceRefresh {
		return true
	}
	return !s.canRefreshNow
}

func (rv *realmVerifier) getKeySet(ctx context.Context, kid string, forceRefresh bool) (jwk.Set, error) {
	if rv.cfg.JWKSURL == "" {
		return rv.cfg.StaticSet, nil
	}

	if snap := rv.cacheSnapshot(rv.now(), kid); snap.shouldReturnCached(forceRefresh) {
		return snap.set, nil
	}

	rv.fetchMu.Lock()
	defer rv.fetchMu.Unlock()

	// Double-check after acquiring fetchMu so concurrent misses coalesce into one HTTP request.
	if snap := rv.cacheSnapshot(rv.now(), kid); snap.shouldReturnCached(forceRefresh) {
		return snap.set, nil
	}

	// Decouple shared JWKS refresh from an individual caller's cancellation so one
	// aborted request cannot poison the refresh cooldown for other requests.
	fetchTimeout := rv.httpClient.Timeout
	if fetchTimeout <= 0 {
		fetchTimeout = defaultJWKSHTTPTimeout
	}
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fetchTimeout)
	defer cancel()

	fetched, err := rv.fetchJWKS(fetchCtx)
	rv.cacheMu.Lock()
	now := rv.now()
	if err == nil {
		rv.cachedSet = fetched
		rv.fetchedAt = now
		rv.lastRefresh = now
		rv.cacheMu.Unlock()
		return fetched, nil
	}
	if !errors.Is(err, context.Canceled) {
		rv.lastRefresh = now
	}
	fallback := rv.cachedSet
	rv.cacheMu.Unlock()

	if fallback != nil {
		return fallback, nil
	}
	return nil, err
}

func (rv *realmVerifier) fetchJWKS(ctx context.Context) (jwk.Set, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rv.cfg.JWKSURL, nil)
	if err != nil {
		return nil, fmt.Errorf("auth: build jwks request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := rv.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("auth: fetch jwks %q: %w", rv.cfg.JWKSURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("auth: jwks endpoint %q returned status %d", rv.cfg.JWKSURL, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("auth: read jwks body: %w", err)
	}
	if int64(len(body)) > maxJWKSBodyBytes {
		return nil, fmt.Errorf("auth: jwks response exceeded %d bytes", maxJWKSBodyBytes)
	}

	set, err := jwk.Parse(body)
	if err != nil {
		return nil, fmt.Errorf("auth: parse jwks: %w", err)
	}
	return set, nil
}

func extractKeyID(raw []byte) (string, error) {
	msg, err := jws.Parse(raw)
	if err != nil {
		return "", err
	}
	sigs := msg.Signatures()
	if len(sigs) == 0 {
		return "", errors.New("jwt has no signature")
	}
	kid, _ := sigs[0].ProtectedHeaders().KeyID()
	return kid, nil
}

func buildPrincipal(expectedRealm authctx.Realm, tok jwt.Token) (authctx.Principal, error) {
	if rawRealm := stringClaim(tok, ClaimRealm); rawRealm != "" && authctx.Realm(rawRealm) != expectedRealm {
		return authctx.Principal{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "token realm claim does not match issuer realm")
	}

	sub, _ := tok.Subject()
	sub = strings.TrimSpace(sub)
	if sub == "" {
		return authctx.Principal{}, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "missing token subject")
	}
	iss, _ := tok.Issuer()
	jti, _ := tok.JwtID()

	p := authctx.Principal{
		Realm:     expectedRealm,
		Subject:   sub,
		Issuer:    strings.TrimSpace(iss),
		SessionID: stringClaim(tok, ClaimSessionID),
		TokenID:   strings.TrimSpace(jti),
	}

	switch expectedRealm {
	case authctx.RealmTenant:
		p.IdentityID = stringClaim(tok, ClaimIdentityID)
		if p.IdentityID == "" {
			p.IdentityID = p.Subject
		}
		p.MembershipID = stringClaim(tok, ClaimMembershipID)
		p.MembershipVersion = int64Claim(tok, ClaimMembershipVersion)
		p.ActiveTenantID = stringClaim(tok, ClaimTenantID)
	case authctx.RealmPlatform:
		p.OperatorID = stringClaim(tok, ClaimOperatorID)
		if p.OperatorID == "" {
			p.OperatorID = p.Subject
		}
	}

	return p, nil
}

func stringClaim(tok jwt.Token, key string) string {
	var val string
	if err := tok.Get(key, &val); err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

func int64Claim(tok jwt.Token, key string) int64 {
	var raw any
	if err := tok.Get(key, &raw); err != nil {
		return 0
	}
	switch v := raw.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	default:
		return 0
	}
}
