// Package auth 提供基于本地 JWKS 缓存的 JWT 验签器与 net/http 认证中间件，
// 强制隔离 Platform Realm 与 Tenant Realm，并将校验后的主体与当前租户（Active Tenant）注入上下文。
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
	// Platform Core 与各 Business Service 约定的标准 Forge JWT 私有声明（claim）键名。
	ClaimRealm             = "realm"
	ClaimTenantID          = "tenant_id"
	ClaimIdentityID        = "identity_id"
	ClaimMembershipID      = "membership_id"
	ClaimMembershipVersion = "membership_version"
	ClaimOperatorID        = "operator_id"
	ClaimOperatorVersion   = "operator_version"
	ClaimSessionID         = "sid"

	defaultRefreshInterval    = 5 * time.Minute  // JWKS 正常缓存有效期
	defaultMinRefreshInterval = 10 * time.Second // 触发强制刷新的最小冷却时间，防止恶意伪造 kid 打爆 JWKS 接口
	defaultJWKSHTTPTimeout    = 5 * time.Second  // 拉取远程 JWKS 的默认 HTTP 超时
	maxJWKSBodyBytes          = 1 << 20          // 限制 JWKS 响应体最大为 1 MiB，防止大包耗尽内存
)

// RealmConfig 描述单个认证域（Realm）的本地 JWKS 验签配置。
type RealmConfig struct {
	Realm              authctx.Realm // 认证域：RealmPlatform 或 RealmTenant
	Issuer             string        // 受信任的 JWT 签发者（iss），必须与令牌内的 iss 精确匹配
	JWKSURL            string        // 远程公钥集（JWKS）拉取地址；与 StaticSet 至少配置其一
	StaticSet          jwk.Set       // 静态公钥集（常用于离线场景或单元测试）
	Audience           string        // 可选的受众（aud）校验值
	RefreshInterval    time.Duration // 定时刷新 JWKS 缓存的间隔（默认 5 分钟）
	MinRefreshInterval time.Duration // 两次远程拉取之间的最小冷却间隔（默认 10 秒）
	HTTPClient         *http.Client  // 自定义 HTTP 客户端（可选）
	Clock              jwt.Clock     // 自定义时钟接口（测试时可注入固定时间）
}

// Verifier 使用本地缓存的 JWKS 校验一个或多个认证域的 JWT，并返回可信的 authctx.Principal。
// 内部可安全地被多个 HTTP goroutine 并发调用。
type Verifier struct {
	byIssuer map[string]*realmVerifier // 按 Issuer 索引到对应域的验签器，构建后只读，无需额外加锁
}

// realmVerifier 维护单个认证域的 JWKS 缓存与并发刷新控制。
type realmVerifier struct {
	cfg        RealmConfig
	httpClient *http.Client

	// cacheMu 保护内存中的 JWKS 缓存快照（读多写少场景用读写锁 sync.RWMutex 提升并发吞吐）。
	cacheMu     sync.RWMutex
	cachedSet   jwk.Set
	fetchedAt   time.Time
	lastRefresh time.Time

	// fetchMu 串行化远程 HTTP 拉取，配合双重检查把并发缓存未命中合并为单次网络请求。
	fetchMu sync.Mutex
}

// NewVerifier 创建本地 JWT 验签器。
// 典型场景：Business Service 仅配置 Tenant Realm；forge-gateway 与 forge-core 同时配置 Platform Realm 和 Tenant Realm。
// 若存在重复的 Realm 或重复的 Issuer，将直接返回错误，保证双域严格隔离。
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

// Verify 解析并密码学校验 rawToken，校验通过后构造 authctx.Principal。
// 若传入了 allowedRealms 且令牌来自受信任但不在白名单内的域，则返回 403（auth.realm_mismatch）。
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

	// 这里先不验签地读取 iss（Issuer），仅用于路由到对应的受信任 RealmConfig；
	// 真正的签名验证与 iss 匹配会在下方 rv.verifyToken 中严格通过密码学校验完成。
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

// verifyToken 使用缓存的 JWKS 验证 JWT；若因密钥轮换导致验签失败，会触发至多一次受冷却保护的 JWKS 刷新并重试。
func (rv *realmVerifier) verifyToken(ctx context.Context, rawBytes []byte, kid string) (jwt.Token, error) {
	keySet, err := rv.getKeySet(ctx, kid, false)
	if err != nil {
		return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "unable to load jwks").WithCause(err)
	}

	tok, err := rv.parseAndVerify(rawBytes, keySet)
	if err != nil {
		// 签名已通过后的声明校验失败（如 exp 过期、nbf 未生效、缺少必填声明等），
		// 刷新 JWKS 也不可能修复，应直接返回错误，避免无意义的远程请求。
		if errors.Is(err, jwt.TokenExpiredError()) {
			return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthExpiredToken, "access token expired").WithCause(err)
		}
		if errors.Is(err, jwt.ValidateError()) {
			return nil, rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "token claim validation failed").WithCause(err)
		}

		// 密钥轮换兜底：当认证中心刚切换签名密钥时，执行至多一次受冷却期保护的强制刷新再重试验签。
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

// parseAndVerify 执行 JWT 密码学验签与标准声明校验，强制要求存在 exp（禁止永不过期令牌）与 sub。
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

// jwksCacheSnapshot 是在读锁下拍摄的一份无锁快照，用来判断当前是否可以直接复用缓存。
type jwksCacheSnapshot struct {
	set           jwk.Set // 当前缓存的公钥集
	fresh         bool    // 缓存是否仍在 RefreshInterval 有效期内
	hasKid        bool    // 缓存中是否包含当前 JWT 头部指定的 kid
	canRefreshNow bool    // 是否已经过了 MinRefreshInterval 冷却期，允许再次发起远程拉取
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
	// 即使缓存已过期或找不到 kid，如果尚未超过冷却期，也返回现有缓存以保护上游 JWKS 服务。
	return !s.canRefreshNow
}

// getKeySet 获取用于验签的公钥集，采用「读锁快路径 + 互斥锁双重检查（Double-Checked Locking）」减少锁竞争和重复网络请求。
func (rv *realmVerifier) getKeySet(ctx context.Context, kid string, forceRefresh bool) (jwk.Set, error) {
	if rv.cfg.JWKSURL == "" {
		return rv.cfg.StaticSet, nil
	}

	// 快路径：大多数请求只需获取读锁即可命中缓存，不阻塞其他并发请求。
	if snap := rv.cacheSnapshot(rv.now(), kid); snap.shouldReturnCached(forceRefresh) {
		return snap.set, nil
	}

	rv.fetchMu.Lock()
	defer rv.fetchMu.Unlock()

	// 拿到 fetchMu 后再次检查（双重检查）：若前一个 goroutine 刚刚完成刷新，直接复用其结果，避免并发击穿。
	if snap := rv.cacheSnapshot(rv.now(), kid); snap.shouldReturnCached(forceRefresh) {
		return snap.set, nil
	}

	// 使用 context.WithoutCancel 将共享 JWKS 刷新与单个调用方的请求取消解耦：
	// 防止某个客户端提前断开连接，导致共享刷新失败并连带触发冷却期影响其他正常请求。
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
	// 非主动取消导致的拉取失败才记录冷却时间，避免上游抖动时请求风暴重试。
	if !errors.Is(err, context.Canceled) {
		rv.lastRefresh = now
	}
	fallback := rv.cachedSet
	rv.cacheMu.Unlock()

	// 远程刷新失败但本地仍有旧缓存时，优雅降级继续使用旧公钥集。
	if fallback != nil {
		return fallback, nil
	}
	return nil, err
}

// fetchJWKS 通过 HTTP GET 拉取并解析远程 JWKS JSON 文档，使用 io.LimitReader 防止超大响应体攻击。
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
	// 在 Go 中消费完 HTTP 响应后必须关闭 resp.Body，否则底层 TCP 连接无法复用会导致连接泄漏。
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("auth: jwks endpoint %q returned status %d", rv.cfg.JWKSURL, resp.StatusCode)
	}

	// 多读 1 字节用于判断是否超过上限（maxJWKSBodyBytes）。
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

// extractKeyID 从 JWS 受保护头部中提取签名密钥标识 kid，便于检查本地缓存是否已包含对应公钥。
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

// buildPrincipal 将已验签的 jwt.Token 转换为强类型的 authctx.Principal，并再次核对 realm 声明与签发域一致。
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
		p.OperatorVersion = int64Claim(tok, ClaimOperatorVersion)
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

// int64Claim 兼容 JSON 反序列化后可能出现的多种数值类型（标准 encoding/json 默认将数字解码为 float64）。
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
