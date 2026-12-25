package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"go.opentelemetry.io/otel/trace"
)

// StateChecker 抽象已验签主体的实时状态校验接口（默认实现为 Redis MGET 实时核对）。
type StateChecker interface {
	Verify(ctx context.Context, principal authctx.Principal) error
}

// RateLimiter 抽象按租户（Active Tenant）的窗口限流接口，返回是否放行以及被拒绝时建议的 Retry-After 秒数。
type RateLimiter interface {
	Allow(ctx context.Context, tenantID string, limit int) (allowed bool, retryAfterSec int, err error)
}

// Options 配置 Gateway 实例的运行时依赖。
type Options struct {
	Routes         RoutesConfig
	Verifier       *auth.Verifier
	StateChecker   StateChecker
	RateLimiter    RateLimiter
	RateLimit      RateLimitConfig
	OpenAPI        OpenAPIConfig
	TrustedProxies []string
	Catalog        *rest.Catalog
	Logger         *slog.Logger
	TracerProvider trace.TracerProvider
	Transport      http.RoundTripper
	HTTPClient     *http.Client
}

// Gateway 是 forge-gateway 的核心请求处理器，持有可原子热切换的路由快照与共享连接池。
type Gateway struct {
	reloadMu       sync.Mutex // 串行化 WatchRoutesFile 与 SIGHUP 并发热重载，避免旧快照晚写覆盖新快照
	snapshot       atomic.Pointer[routeSnapshot]
	verifier       *auth.Verifier
	stateChecker   StateChecker
	rateLimiter    RateLimiter
	defaultRateCfg RateLimitConfig
	openAPICfg     OpenAPIConfig
	clientIP       *clientIPResolver
	catalog        *rest.Catalog
	logger         *slog.Logger
	tracerProvider trace.TracerProvider
	transport      http.RoundTripper
	ownedTransport *http.Transport
	httpClient     *http.Client
	openAPI        *openAPIAggregator
	handler        http.Handler
}

// routeSnapshot 是一份不可变的编译后路由快照；热重载时整体构造并原子替换指针，
// 从而确保在途请求无锁完成、已有连接不被中断。
type routeSnapshot struct {
	byPrefix         map[string]*compiledService
	orderedServices  []*compiledService
	tenantRateLimits map[string]int
}

type compiledService struct {
	route          ServiceRoute
	upstreamURL    *url.URL
	proxy          *httputil.ReverseProxy
	anonymousRules []compiledAnonymousRule
}

// New 构造并初始化 Gateway；若初始路由配置非法将直接返回错误。
func New(opts Options) (*Gateway, error) {
	catalog := opts.Catalog
	if catalog == nil {
		catalog = rest.DefaultCatalog()
	}
	logger := opts.Logger
	if logger == nil {
		logger = telemetry.NewLogger(telemetry.LogConfig{Service: "forge-gateway"})
	}
	rateCfg := opts.RateLimit
	if rateCfg.DefaultLimit <= 0 {
		rateCfg.DefaultLimit = 100
	}
	if rateCfg.Window <= 0 {
		rateCfg.Window = time.Second
	}
	openAPICfg := opts.OpenAPI
	if openAPICfg.Title == "" {
		openAPICfg.Title = "SaaS Forge API"
	}
	if openAPICfg.Version == "" {
		openAPICfg.Version = "1.0.0"
	}
	if openAPICfg.FetchTimeout <= 0 {
		openAPICfg.FetchTimeout = 3 * time.Second
	}

	transport := opts.Transport
	var ownedTransport *http.Transport
	if transport == nil {
		// 优先克隆默认 *http.Transport 以在热重载路由快照时复用连接池；
		// 若全局 http.DefaultTransport 已被替换为自定义 RoundTripper，则回退到带完整超时与连接池保护的新建 Transport。
		if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
			ownedTransport = base.Clone()
		} else {
			ownedTransport = newFallbackTransport()
		}
		transport = ownedTransport
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{
			Transport: transport,
			Timeout:   openAPICfg.FetchTimeout,
		}
	}

	g := &Gateway{
		verifier:       opts.Verifier,
		stateChecker:   opts.StateChecker,
		rateLimiter:    opts.RateLimiter,
		defaultRateCfg: rateCfg,
		openAPICfg:     openAPICfg,
		clientIP:       newClientIPResolver(opts.TrustedProxies),
		catalog:        catalog,
		logger:         logger,
		tracerProvider: opts.TracerProvider,
		transport:      transport,
		ownedTransport: ownedTransport,
		httpClient:     httpClient,
		openAPI:        newOpenAPIAggregator(openAPICfg, httpClient, catalog, logger),
	}

	if err := g.ReloadRoutes(opts.Routes); err != nil {
		if ownedTransport != nil {
			ownedTransport.CloseIdleConnections()
		}
		return nil, err
	}

	g.handler = g.buildHandler()
	return g, nil
}

// Handler 返回可直接挂载到 http.Server 或 httptest.NewServer 的顶层 HTTP 处理器。
func (g *Gateway) Handler() http.Handler {
	return g.handler
}

// Close 释放网关自建的空闲上游连接。
func (g *Gateway) Close() {
	if g.ownedTransport != nil {
		g.ownedTransport.CloseIdleConnections()
	}
}

// ReloadRoutes 校验并编译新的路由配置，校验全部通过后再原子替换在线快照；
// 若新配置非法，保留原有快照不变并返回错误。
func (g *Gateway) ReloadRoutes(routes RoutesConfig) error {
	g.reloadMu.Lock()
	defer g.reloadMu.Unlock()

	snap, err := g.compileSnapshot(routes)
	if err != nil {
		return err
	}
	g.snapshot.Store(snap)
	if g.openAPI != nil {
		g.openAPI.Invalidate()
	}
	return nil
}

// ReloadRoutesBytes 从已读取的 YAML 字节解析并原子热重载在线路由快照（消除文件监听二次读盘 TOCTOU）。
func (g *Gateway) ReloadRoutesBytes(raw []byte) error {
	routes, err := LoadRoutesBytes(raw)
	if err != nil {
		return err
	}
	return g.ReloadRoutes(routes)
}

// ReloadRoutesFile 从磁盘读取声明式路由 YAML 文件并热重载在线路由快照。
func (g *Gateway) ReloadRoutesFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("gateway: read routes file %q: %w", path, err)
	}
	return g.ReloadRoutesBytes(raw)
}

// WatchRoutesFile 以固定轮询间隔比对路由文件内容摘要（SHA-256），在文件变更时触发热重载。
// 相比内核事件监听，摘要轮询能稳定兼容 Kubernetes ConfigMap 符号链接原子替换；
// 单次读盘同时用于摘要比较与热重载解析，彻底避免 TOCTOU。
func (g *Gateway) WatchRoutesFile(ctx context.Context, path string, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	var lastSum [32]byte
	hasLastSum := false

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			raw, err := os.ReadFile(path)
			if err != nil {
				g.logger.WarnContext(ctx, "读取网关路由文件失败，保留当前路由快照", "path", path, "error", err.Error())
				continue
			}
			sum := sha256.Sum256(raw)
			if hasLastSum && sum == lastSum {
				continue
			}
			if err := g.ReloadRoutesBytes(raw); err != nil {
				g.logger.ErrorContext(ctx, "热重载网关路由失败，已回退保留旧快照", "path", path, "error", err.Error())
				continue
			}
			lastSum = sum
			hasLastSum = true
			g.logger.InfoContext(ctx, "网关路由配置热重载成功", "path", path)
		}
	}
}

func (g *Gateway) compileSnapshot(routes RoutesConfig) (*routeSnapshot, error) {
	if err := routes.Validate(); err != nil {
		return nil, err
	}

	byPrefix := make(map[string]*compiledService, len(routes.Services))
	ordered := make([]*compiledService, 0, len(routes.Services))

	for _, svc := range routes.Services {
		prefix := strings.TrimSpace(svc.Prefix)
		upstreamURL, err := parseHTTPURL(svc.Upstream)
		if err != nil {
			return nil, fmt.Errorf("gateway: parse upstream for %s: %w", prefix, err)
		}
		realm := svc.Realm
		if realm == "" {
			realm = authctx.RealmTenant
		}
		openAPIPath := strings.TrimSpace(svc.OpenAPIPath)
		if openAPIPath == "" {
			openAPIPath = "/openapi.json"
		}
		normalized := svc
		normalized.Prefix = prefix
		normalized.Realm = realm
		normalized.OpenAPIPath = openAPIPath

		rules := make([]compiledAnonymousRule, 0, len(svc.AnonymousPaths))
		for _, r := range svc.AnonymousPaths {
			rules = append(rules, compileAnonymousRule(r))
		}

		compiled := &compiledService{
			route:          normalized,
			upstreamURL:    upstreamURL,
			anonymousRules: rules,
		}
		compiled.proxy = g.buildReverseProxy(compiled)
		byPrefix[prefix] = compiled
		ordered = append(ordered, compiled)
	}

	overrides := make(map[string]int, len(routes.TenantRateLimits))
	for k, v := range routes.TenantRateLimits {
		overrides[k] = v
	}

	return &routeSnapshot{
		byPrefix:         byPrefix,
		orderedServices:  ordered,
		tenantRateLimits: overrides,
	}, nil
}

func (g *Gateway) buildReverseProxy(svc *compiledService) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport: g.transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(svc.upstreamURL)
			pr.SetXForwarded()
			// 强制清除任何客户端自带的网关保留安全头，随后仅写入经本次请求校验通过的可信上下文。
			stripSecurityHeaders(pr.Out.Header)
			if clientIP := g.clientIP.Resolve(pr.In); clientIP != "" {
				pr.Out.Header.Set(auth.HeaderClientIP, clientIP)
			}
			if p, ok := authctx.PrincipalFrom(pr.In.Context()); ok {
				writeSecurityHeaders(pr.Out.Header, p)
			}
			// 向下游注入 W3C traceparent / tracestate / baggage，延续全链路追踪。
			telemetry.InjectHTTPHeaders(pr.In.Context(), pr.Out.Header)
		},
		ModifyResponse: func(resp *http.Response) error {
			// telemetry.HTTPMiddleware 已在 ResponseWriter 上写入网关统一的 X-Trace-Id；
			// ReverseProxy 拷贝上游响应头时使用 Header.Add，因此必须剔除上游响应中的 X-Trace-Id，
			// 防止最终响应出现重复的 X-Trace-Id 头或被上游覆盖。
			resp.Header.Del(telemetry.TraceIDHeader)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, proxyErr error) {
			if errors.Is(proxyErr, context.Canceled) {
				return
			}
			g.logger.WarnContext(r.Context(), "代理转发上游服务失败",
				"prefix", svc.route.Prefix,
				"upstream", svc.route.Upstream,
				"path", r.URL.Path,
				"error", proxyErr.Error(),
			)
			rest.WriteProblem(w, r, g.catalog, rest.NewError(
				http.StatusBadGateway,
				rest.CodeGatewayUpstreamUnavailable,
				"upstream service unavailable",
			).WithCause(proxyErr))
		},
	}
}

func (g *Gateway) buildHandler() http.Handler {
	var traceOpts []telemetry.HTTPMiddlewareOption
	if g.tracerProvider != nil {
		traceOpts = append(traceOpts, telemetry.WithTracerProvider(g.tracerProvider))
	}

	core := http.HandlerFunc(g.serveHTTP)
	recovered := g.recoverMiddleware(core)
	return telemetry.HTTPMiddleware("forge-gateway", traceOpts...)(recovered)
}

func (g *Gateway) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(rec)
				}
				g.logger.ErrorContext(r.Context(), "网关请求处理发生未捕获 panic",
					"method", r.Method,
					"path", r.URL.Path,
				)
				rest.WriteProblem(w, r, g.catalog, rest.NewError(
					http.StatusInternalServerError,
					rest.CodeSystemInternal,
					"internal server error",
				))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (g *Gateway) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// 规范化路径（消除 ".." 与重复斜杠），防止路径穿越绕过 /internal/** 拦截或匿名白名单边界。
	cleanPath := canonicalRequestPath(r.URL.Path)

	// 1. 网关内置健康检查与统一 OpenAPI 3.1 文档入口（仅允许 GET，其他方法返回 405）。
	if handled := g.tryServeBuiltin(w, r, cleanPath); handled {
		return
	}

	// 2. 无论任何路由配置或认证状态，一律阻断外部访问 /internal/**（含 /internal/v1/** 与 /<prefix>/internal/**）。
	if isInternalPath(cleanPath) || isInternalPath(canonicalRequestPath(r.URL.EscapedPath())) {
		rest.WriteProblem(w, r, g.catalog, rest.NewError(
			http.StatusForbidden,
			rest.CodeAuthForbidden,
			"external access to internal endpoints is forbidden",
		))
		return
	}

	snap, ok := g.loadSnapshotOrError(w, r)
	if !ok {
		return
	}

	svc := snap.matchService(cleanPath)
	if svc == nil {
		rest.WriteProblem(w, r, g.catalog, rest.NewError(
			http.StatusNotFound,
			rest.CodeResourceNotFound,
			"no service route matched request prefix",
		))
		return
	}

	// 将规范化后的路径写回请求（保留原查询串），避免下游收到含 ".." 的非规范路径。
	req := r
	if cleanPath != r.URL.Path {
		cloned := r.Clone(r.Context())
		cloned.URL.Path = cleanPath
		cloned.URL.RawPath = ""
		req = cloned
	}

	if svc.isAnonymous(req.Method, cleanPath) {
		svc.proxy.ServeHTTP(w, req)
		return
	}

	// 3. 未命中显式匿名白名单的请求默认一律强制认证。
	rawToken, ok := auth.ExtractBearerToken(req.Header.Get("Authorization"))
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="forge-gateway"`)
		rest.WriteProblem(w, req, g.catalog, rest.NewError(
			http.StatusUnauthorized,
			rest.CodeAuthUnauthenticated,
			"missing or malformed Authorization Bearer header",
		))
		return
	}
	if g.verifier == nil || g.stateChecker == nil {
		// 依据安全边界约定，JWT 验签器与 Redis 实时状态校验器均不得静默降级跳过（必须 fail-closed）。
		rest.WriteProblem(w, req, g.catalog, rest.NewError(
			http.StatusServiceUnavailable,
			rest.CodeSystemUnavailable,
			"gateway authentication pipeline is not configured",
		))
		return
	}

	principal, err := g.verifier.Verify(req.Context(), rawToken, svc.route.Realm)
	if err != nil {
		g.writeAuthProblem(w, req, err)
		return
	}

	// 4. 实时核对 Redis 中的 Membership version / 状态、Tenant 状态（及 Platform Realm 的 Operator 状态）。
	if err := g.stateChecker.Verify(req.Context(), principal); err != nil {
		g.writeAuthProblem(w, req, err)
		return
	}

	// 5. 基于已验签 Token 中的 tenant_id（Active Tenant）执行按租户公平限流；Platform Realm 无租户不参与租户限流。
	if g.rateLimiter != nil && principal.Realm == authctx.RealmTenant && principal.ActiveTenantID != "" {
		limit := g.defaultRateCfg.DefaultLimit
		if override, exists := snap.tenantRateLimits[principal.ActiveTenantID]; exists && override > 0 {
			limit = override
		}
		allowed, retryAfter, rlErr := g.rateLimiter.Allow(req.Context(), principal.ActiveTenantID, limit)
		if rlErr != nil {
			rest.WriteProblem(w, req, g.catalog, rest.NewError(
				http.StatusServiceUnavailable,
				rest.CodeSystemUnavailable,
				"rate limit store unavailable",
			).WithCause(rlErr))
			return
		}
		if !allowed {
			if retryAfter <= 0 {
				retryAfter = 1
			}
			rest.WriteProblem(w, req, g.catalog, rest.NewError(
				http.StatusTooManyRequests,
				rest.CodeRateLimitExceeded,
				"tenant rate limit exceeded",
			).WithRetryAfter(retryAfter))
			return
		}
	}

	ctx := authctx.WithPrincipal(req.Context(), principal)
	svc.proxy.ServeHTTP(w, req.WithContext(ctx))
}

func (g *Gateway) tryServeBuiltin(w http.ResponseWriter, r *http.Request, cleanPath string) bool {
	isHealth := cleanPath == "/healthz" || cleanPath == "/health"
	isDocs := cleanPath == "/docs"
	isOpenAPIAgg := cleanPath == "/openapi.json"
	isOpenAPIIndex := cleanPath == "/openapi/services"
	isOpenAPISingle := strings.HasPrefix(cleanPath, "/openapi/") && strings.HasSuffix(cleanPath, ".json")

	if !isHealth && !isDocs && !isOpenAPIAgg && !isOpenAPIIndex && !isOpenAPISingle {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		rest.WriteProblem(w, r, g.catalog, rest.NewError(
			http.StatusMethodNotAllowed,
			rest.CodeRequestMethod,
			"method not allowed for builtin gateway endpoint",
		))
		return true
	}

	if isHealth {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		return true
	}

	snap, ok := g.loadSnapshotOrError(w, r)
	if !ok {
		return true
	}

	switch {
	case isDocs:
		g.openAPI.ServeDocs(w, r, snap)
	case isOpenAPIAgg:
		g.openAPI.ServeAggregated(w, r, snap)
	case isOpenAPIIndex:
		g.openAPI.ServeServicesIndex(w, snap)
	default:
		svcName := strings.TrimSuffix(strings.TrimPrefix(cleanPath, "/openapi/"), ".json")
		if svcName == "" || strings.Contains(svcName, "/") {
			rest.WriteProblem(w, r, g.catalog, rest.NewError(
				http.StatusNotFound,
				rest.CodeResourceNotFound,
				"openapi document not found",
			))
			return true
		}
		g.openAPI.ServeSingleService(w, r, snap, svcName)
	}
	return true
}

func (g *Gateway) loadSnapshotOrError(w http.ResponseWriter, r *http.Request) (*routeSnapshot, bool) {
	snap := g.snapshot.Load()
	if snap == nil {
		rest.WriteProblem(w, r, g.catalog, rest.NewError(
			http.StatusServiceUnavailable,
			rest.CodeSystemUnavailable,
			"gateway routing table not initialized",
		))
		return nil, false
	}
	return snap, true
}

func (g *Gateway) writeAuthProblem(w http.ResponseWriter, r *http.Request, err error) {
	var re *rest.Error
	if errors.As(err, &re) && re.Status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	}
	rest.WriteProblem(w, r, g.catalog, err)
}

func (s *routeSnapshot) matchService(cleanPath string) *compiledService {
	trimmed := strings.TrimPrefix(cleanPath, "/")
	if trimmed == "" {
		return nil
	}
	seg, _, _ := strings.Cut(trimmed, "/")
	if seg == "" {
		return nil
	}
	return s.byPrefix["/"+seg]
}

func (s *compiledService) isAnonymous(method, cleanPath string) bool {
	for _, rule := range s.anonymousRules {
		if rule.matches(method, cleanPath) {
			return true
		}
	}
	return false
}

// newFallbackTransport 构造与标准库 http.DefaultTransport 对等的独立连接池与超时默认值，
// 避免裸 &http.Transport{} 缺失拨号/TLS 握手超时与空闲连接回收。
func newFallbackTransport() *http.Transport {
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

func stripSecurityHeaders(h http.Header) {
	for _, name := range auth.ForwardedSecurityHeaders() {
		h.Del(name)
	}
}

func writeSecurityHeaders(h http.Header, p authctx.Principal) {
	h.Set(auth.HeaderRealm, string(p.Realm))
	if p.Subject != "" {
		h.Set(auth.HeaderSubject, p.Subject)
	}
	if p.SessionID != "" {
		h.Set(auth.HeaderSessionID, p.SessionID)
	}
	switch p.Realm {
	case authctx.RealmTenant:
		if p.ActiveTenantID != "" {
			h.Set(auth.HeaderTenantID, p.ActiveTenantID)
		}
		if p.IdentityID != "" {
			h.Set(auth.HeaderIdentityID, p.IdentityID)
		}
		if p.MembershipID != "" {
			h.Set(auth.HeaderMembershipID, p.MembershipID)
		}
		if p.MembershipVersion > 0 {
			h.Set(auth.HeaderMembershipVersion, strconv.FormatInt(p.MembershipVersion, 10))
		}
	case authctx.RealmPlatform:
		if p.OperatorID != "" {
			h.Set(auth.HeaderOperatorID, p.OperatorID)
		}
		if p.OperatorVersion > 0 {
			h.Set(auth.HeaderOperatorVersion, strconv.FormatInt(p.OperatorVersion, 10))
		}
	}
}
