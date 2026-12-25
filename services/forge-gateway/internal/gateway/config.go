// Package gateway 实现独立的 Go 边缘网关（forge-gateway），承担按 Service Prefix 转发、
// 声明式配置热重载、外部访问 /internal/v1/** 阻断、双 Realm JWT 验签与 Redis 即时失效、
// 按租户公平限流、W3C 链路与安全上下文透传以及多服务 OpenAPI 3.1 文档聚合。
package gateway

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	sdkcfg "github.com/crane199709/saas-forge-go/sdk/config"
)

// Config 是 forge-gateway 进程的完整启动配置。
// 随环境变化的监听地址、Redis 地址、双 Realm Issuer 与 JWKS 地址均不设默认值，漏配立即启动失败。
type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Redis     RedisConfig     `yaml:"redis"`
	Auth      AuthConfig      `yaml:"auth"`
	RateLimit RateLimitConfig `yaml:"rate_limit"`
	OpenAPI   OpenAPIConfig   `yaml:"openapi"`
	Routes    RoutesConfig    `yaml:"-"`

	// RoutesFile 指定独立的声明式路由与匿名白名单 YAML 文件路径，便于热重载而不影响其他启动配置。
	RoutesFile     string        `yaml:"routes_file" env:"FORGE_GATEWAY_ROUTES_FILE" required:"true"`
	ReloadInterval time.Duration `yaml:"reload_interval" env:"FORGE_GATEWAY_RELOAD_INTERVAL" default:"2s"`
	TrustedProxies []string      `yaml:"trusted_proxies" env:"FORGE_GATEWAY_TRUSTED_PROXIES"`
	LogLevel       string        `yaml:"log_level" env:"FORGE_LOG_LEVEL" default:"info"`
}

// ServerConfig 配置网关 HTTP 服务器监听地址与安全超时参数。
type ServerConfig struct {
	ListenAddr        string        `yaml:"listen_addr" env:"FORGE_GATEWAY_LISTEN_ADDR" required:"true"`
	ReadHeaderTimeout time.Duration `yaml:"read_header_timeout" env:"FORGE_GATEWAY_READ_HEADER_TIMEOUT" default:"10s"`
	IdleTimeout       time.Duration `yaml:"idle_timeout" env:"FORGE_GATEWAY_IDLE_TIMEOUT" default:"120s"`
	ShutdownTimeout   time.Duration `yaml:"shutdown_timeout" env:"FORGE_GATEWAY_SHUTDOWN_TIMEOUT" default:"15s"`
}

// RedisConfig 配置网关依赖的 Redis 连接（用于 Membership/Tenant/Operator 即时失效校验与按租户限流）。
type RedisConfig struct {
	Addr         string        `yaml:"addr" env:"FORGE_REDIS_ADDR" required:"true"`
	Password     sdkcfg.Secret `yaml:"password" env:"FORGE_REDIS_PASSWORD"`
	DB           int           `yaml:"db" env:"FORGE_REDIS_DB" default:"0"`
	KeyPrefix    string        `yaml:"key_prefix" env:"FORGE_REDIS_KEY_PREFIX"`
	DialTimeout  time.Duration `yaml:"dial_timeout" env:"FORGE_REDIS_DIAL_TIMEOUT" default:"3s"`
	ReadTimeout  time.Duration `yaml:"read_timeout" env:"FORGE_REDIS_READ_TIMEOUT" default:"2s"`
	WriteTimeout time.Duration `yaml:"write_timeout" env:"FORGE_REDIS_WRITE_TIMEOUT" default:"2s"`
}

// AuthConfig 配置网关本地验签所需的双 Realm（Tenant Realm 与 Platform Realm）JWKS 参数。
type AuthConfig struct {
	Tenant   RealmAuthConfig `yaml:"tenant"`
	Platform RealmAuthConfig `yaml:"platform"`
}

// RealmAuthConfig 描述单个认证域的受信任签发者（Issuer）与 JWKS 公钥集地址。
type RealmAuthConfig struct {
	Issuer             string        `yaml:"issuer"`
	JWKSURL            string        `yaml:"jwks_url"`
	Audience           string        `yaml:"audience"`
	RefreshInterval    time.Duration `yaml:"refresh_interval" default:"5m"`
	MinRefreshInterval time.Duration `yaml:"min_refresh_interval" default:"10s"`
}

// RateLimitConfig 配置基于已验签 Token 中 tenant_id 的按租户限流策略。
type RateLimitConfig struct {
	DefaultQPS      int            `yaml:"default_qps" env:"FORGE_GATEWAY_RATELIMIT_DEFAULT_QPS" default:"100"`
	Window          time.Duration  `yaml:"window" env:"FORGE_GATEWAY_RATELIMIT_WINDOW" default:"1s"`
	TenantOverrides map[string]int `yaml:"tenant_overrides"`
}

// OpenAPIConfig 配置网关聚合各上游服务 OpenAPI 3.1 规范的文档元信息与拉取缓存参数。
type OpenAPIConfig struct {
	Title        string        `yaml:"title" env:"FORGE_GATEWAY_OPENAPI_TITLE" default:"SaaS Forge API"`
	Version      string        `yaml:"version" env:"FORGE_GATEWAY_OPENAPI_VERSION" default:"1.0.0"`
	CacheTTL     time.Duration `yaml:"cache_ttl" env:"FORGE_GATEWAY_OPENAPI_CACHE_TTL" default:"30s"`
	FetchTimeout time.Duration `yaml:"fetch_timeout" env:"FORGE_GATEWAY_OPENAPI_FETCH_TIMEOUT" default:"3s"`
}

// RoutesConfig 是可热重载的声明式路由配置，集中管理 Service Prefix、上游基地址与匿名白名单。
type RoutesConfig struct {
	Services        []ServiceRoute `yaml:"services"`
	TenantOverrides map[string]int `yaml:"tenant_rate_limits,omitempty"`
}

// ServiceRoute 定义单个 Service Prefix 的路由目标、认证域与显式匿名白名单。
type ServiceRoute struct {
	Prefix          string          `yaml:"prefix"`
	Upstream        string          `yaml:"upstream"`
	Realm           authctx.Realm   `yaml:"realm"`
	StripPrefix     bool            `yaml:"strip_prefix"`
	OpenAPIPath     string          `yaml:"openapi_path"`
	OpenAPIDisabled bool            `yaml:"openapi_disabled"`
	AnonymousPaths  []AnonymousRule `yaml:"anonymous_paths"`
}

// AnonymousRule 显式声明一条允许匿名放行的接口路径规则；未命中的路径一律默认要求有效认证。
type AnonymousRule struct {
	Methods []string `yaml:"methods"`
	Path    string   `yaml:"path"`
}

// rawConfigWrapper 用于让双 Realm 字段也能绑定不同的环境变量名（sdk/config 在复用同一结构体时共享 tag）。
type configWithEnv struct {
	Server             ServerConfig    `yaml:"server"`
	Redis              RedisConfig     `yaml:"redis"`
	Auth               AuthConfig      `yaml:"auth"`
	RateLimit          RateLimitConfig `yaml:"rate_limit"`
	OpenAPI            OpenAPIConfig   `yaml:"openapi"`
	RoutesFile         string          `yaml:"routes_file" env:"FORGE_GATEWAY_ROUTES_FILE" required:"true"`
	ReloadInterval     time.Duration   `yaml:"reload_interval" env:"FORGE_GATEWAY_RELOAD_INTERVAL" default:"2s"`
	TrustedProxies     []string        `yaml:"trusted_proxies" env:"FORGE_GATEWAY_TRUSTED_PROXIES"`
	LogLevel           string          `yaml:"log_level" env:"FORGE_LOG_LEVEL" default:"info"`
	TenantIssuer       string          `yaml:"-" env:"FORGE_AUTH_TENANT_ISSUER"`
	TenantJWKSURL      string          `yaml:"-" env:"FORGE_AUTH_TENANT_JWKS_URL"`
	TenantAudience     string          `yaml:"-" env:"FORGE_AUTH_TENANT_AUDIENCE"`
	PlatformIssuer     string          `yaml:"-" env:"FORGE_AUTH_PLATFORM_ISSUER"`
	PlatformJWKSURL    string          `yaml:"-" env:"FORGE_AUTH_PLATFORM_JWKS_URL"`
	PlatformAudience   string          `yaml:"-" env:"FORGE_AUTH_PLATFORM_AUDIENCE"`
}

// WithEnvLookup 透传自定义环境变量查找函数，便于配置单测隔离进程环境。
func WithEnvLookup(fn func(string) (string, bool)) sdkcfg.Option {
	return sdkcfg.WithEnvLookup(fn)
}

// WithYAMLFile 指定网关主 YAML 配置文件路径。
func WithYAMLFile(path string) sdkcfg.Option {
	return sdkcfg.WithYAMLFile(path)
}

// WithYAMLBytes 直接传入内联 YAML 配置字节。
func WithYAMLBytes(data []byte) sdkcfg.Option {
	return sdkcfg.WithYAMLBytes(data)
}

// LoadConfig 加载并严格校验网关主配置及声明式路由文件；任一必填项缺失或非法均立即报错。
func LoadConfig(opts ...sdkcfg.Option) (Config, error) {
	raw, err := sdkcfg.Load[configWithEnv](opts...)
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		Server:         raw.Server,
		Redis:          raw.Redis,
		Auth:           raw.Auth,
		RateLimit:      raw.RateLimit,
		OpenAPI:        raw.OpenAPI,
		RoutesFile:     strings.TrimSpace(raw.RoutesFile),
		ReloadInterval: raw.ReloadInterval,
		TrustedProxies: raw.TrustedProxies,
		LogLevel:       raw.LogLevel,
	}

	// 环境变量优先覆盖 YAML 中的双 Realm Issuer 与 JWKS 配置。
	if v := strings.TrimSpace(raw.TenantIssuer); v != "" {
		cfg.Auth.Tenant.Issuer = v
	}
	if v := strings.TrimSpace(raw.TenantJWKSURL); v != "" {
		cfg.Auth.Tenant.JWKSURL = v
	}
	if v := strings.TrimSpace(raw.TenantAudience); v != "" {
		cfg.Auth.Tenant.Audience = v
	}
	if v := strings.TrimSpace(raw.PlatformIssuer); v != "" {
		cfg.Auth.Platform.Issuer = v
	}
	if v := strings.TrimSpace(raw.PlatformJWKSURL); v != "" {
		cfg.Auth.Platform.JWKSURL = v
	}
	if v := strings.TrimSpace(raw.PlatformAudience); v != "" {
		cfg.Auth.Platform.Audience = v
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}

	routes, err := LoadRoutesFile(cfg.RoutesFile)
	if err != nil {
		return Config{}, err
	}
	cfg.Routes = routes
	return cfg, nil
}

// Validate 检查网关主配置的跨字段业务不变量（如必填认证域、正数限流值与合法可信代理网段）。
func (c Config) Validate() error {
	var errs []error
	if err := validateRealmAuth("auth.tenant", c.Auth.Tenant); err != nil {
		errs = append(errs, err)
	}
	if err := validateRealmAuth("auth.platform", c.Auth.Platform); err != nil {
		errs = append(errs, err)
	}
	if c.RateLimit.DefaultQPS <= 0 {
		errs = append(errs, errors.New("rate_limit.default_qps must be positive"))
	}
	if c.RateLimit.Window <= 0 {
		errs = append(errs, errors.New("rate_limit.window must be positive"))
	}
	for tenantID, qps := range c.RateLimit.TenantOverrides {
		if strings.TrimSpace(tenantID) == "" || qps <= 0 {
			errs = append(errs, fmt.Errorf("invalid tenant rate limit override for %q: %d", tenantID, qps))
		}
	}
	if c.OpenAPI.FetchTimeout <= 0 {
		errs = append(errs, errors.New("openapi.fetch_timeout must be positive"))
	}
	for _, proxy := range c.TrustedProxies {
		if err := validateTrustedProxyEntry(proxy); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func validateRealmAuth(name string, rc RealmAuthConfig) error {
	var errs []error
	if strings.TrimSpace(rc.Issuer) == "" {
		errs = append(errs, fmt.Errorf("%s.issuer is required", name))
	}
	if strings.TrimSpace(rc.JWKSURL) == "" {
		errs = append(errs, fmt.Errorf("%s.jwks_url is required", name))
	} else if _, err := parseHTTPURL(rc.JWKSURL); err != nil {
		errs = append(errs, fmt.Errorf("%s.jwks_url invalid: %w", name, err))
	}
	return errors.Join(errs...)
}

func validateTrustedProxyEntry(entry string) error {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return nil
	}
	if strings.Contains(entry, "/") {
		if _, err := netip.ParsePrefix(entry); err != nil {
			return fmt.Errorf("invalid trusted_proxies cidr %q: %w", entry, err)
		}
		return nil
	}
	if _, err := netip.ParseAddr(entry); err != nil {
		return fmt.Errorf("invalid trusted_proxies ip %q: %w", entry, err)
	}
	return nil
}

// LoadRoutesFile 从指定 YAML 文件加载并校验声明式路由配置（供启动与热重载共用）。
func LoadRoutesFile(path string) (RoutesConfig, error) {
	return sdkcfg.Load[RoutesConfig](sdkcfg.WithYAMLFile(path))
}

// Validate 校验声明式路由表：确保 Service Prefix 格式规范唯一、上游地址为合法 HTTP(S) URL、
// 认证域合法，且匿名白名单绝对不允许尝试放行 /internal/v1/**。
func (rc RoutesConfig) Validate() error {
	if len(rc.Services) == 0 {
		return errors.New("routes: at least one service route is required")
	}

	seenPrefix := make(map[string]bool, len(rc.Services))
	var errs []error

	for i, svc := range rc.Services {
		prefix, err := validateServicePrefix(svc.Prefix)
		if err != nil {
			errs = append(errs, fmt.Errorf("routes.services[%d]: %w", i, err))
			continue
		}
		if seenPrefix[prefix] {
			errs = append(errs, fmt.Errorf("routes.services[%d]: duplicate prefix %q", i, prefix))
			continue
		}
		seenPrefix[prefix] = true

		if _, err := parseHTTPURL(svc.Upstream); err != nil {
			errs = append(errs, fmt.Errorf("routes.services[%d] (%s): invalid upstream: %w", i, prefix, err))
		}

		realm := svc.Realm
		if realm == "" {
			realm = authctx.RealmTenant
		}
		if realm != authctx.RealmTenant && realm != authctx.RealmPlatform {
			errs = append(errs, fmt.Errorf("routes.services[%d] (%s): unsupported realm %q", i, prefix, realm))
		}

		for j, rule := range svc.AnonymousPaths {
			p := strings.TrimSpace(rule.Path)
			if p == "" || !strings.HasPrefix(p, "/") {
				errs = append(errs, fmt.Errorf("routes.services[%d].anonymous_paths[%d]: path must start with '/'", i, j))
				continue
			}
			// 纵深防御：禁止在声明式白名单里配置指向 /internal/v1 的路径。
			if isInternalPath(p) {
				errs = append(errs, fmt.Errorf("routes.services[%d].anonymous_paths[%d]: internal path %q cannot be whitelisted", i, j, p))
			}
			for _, m := range rule.Methods {
				if strings.TrimSpace(m) == "" {
					errs = append(errs, fmt.Errorf("routes.services[%d].anonymous_paths[%d]: empty http method", i, j))
				}
			}
		}
	}

	for tenantID, qps := range rc.TenantOverrides {
		if strings.TrimSpace(tenantID) == "" || qps <= 0 {
			errs = append(errs, fmt.Errorf("routes.tenant_rate_limits: invalid override %q=%d", tenantID, qps))
		}
	}

	return errors.Join(errs...)
}

// validateServicePrefix 校验 Service Prefix 必须是单个非保留路径段（如 "/iam"、"/demo"）。
func validateServicePrefix(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if !strings.HasPrefix(p, "/") || len(p) < 2 {
		return "", fmt.Errorf("prefix %q must start with '/' and be non-empty", raw)
	}
	if strings.HasSuffix(p, "/") {
		return "", fmt.Errorf("prefix %q must not have trailing '/'", raw)
	}
	seg := strings.TrimPrefix(p, "/")
	if strings.Contains(seg, "/") || strings.Contains(seg, "..") {
		return "", fmt.Errorf("prefix %q must be a single path segment", raw)
	}
	switch seg {
	case "internal", "openapi", "healthz", "health":
		return "", fmt.Errorf("prefix %q uses reserved gateway path segment", raw)
	}
	return p, nil
}

func parseHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("url %q must have http/https scheme and non-empty host", raw)
	}
	return u, nil
}

// compiledAnonymousRule 将声明式匿名路径编译为高效的方法集合与前缀/精确匹配器。
type compiledAnonymousRule struct {
	methods  map[string]bool // 为空表示允许任意 HTTP 方法
	pattern  string
	wildcard int // 0=精确匹配，1=单段通配(/*)，2=多段通配(/**)
	prefix   string
}

func compileAnonymousRule(rule AnonymousRule) compiledAnonymousRule {
	c := compiledAnonymousRule{
		pattern: strings.TrimSpace(rule.Path),
	}
	if len(rule.Methods) > 0 {
		c.methods = make(map[string]bool, len(rule.Methods))
		for _, m := range rule.Methods {
			c.methods[strings.ToUpper(strings.TrimSpace(m))] = true
		}
	}
	switch {
	case strings.HasSuffix(c.pattern, "/**"):
		c.wildcard = 2
		c.prefix = strings.TrimSuffix(c.pattern, "/**")
	case strings.HasSuffix(c.pattern, "/*"):
		c.wildcard = 1
		c.prefix = strings.TrimSuffix(c.pattern, "/*")
	}
	return c
}

// matches 判断给定的请求方法与规范化路径是否命中该匿名白名单规则。
func (c compiledAnonymousRule) matches(method, cleanPath string) bool {
	if len(c.methods) > 0 && !c.methods[strings.ToUpper(method)] {
		return false
	}
	switch c.wildcard {
	case 2:
		// "/iam/.well-known/**" 同时匹配 "/iam/.well-known" 与 "/iam/.well-known/a/b"。
		return cleanPath == c.prefix || strings.HasPrefix(cleanPath, c.prefix+"/")
	case 1:
		// 单段通配只匹配直接子路径，不跨多层斜杠。
		if !strings.HasPrefix(cleanPath, c.prefix+"/") {
			return false
		}
		rest := strings.TrimPrefix(cleanPath, c.prefix+"/")
		return rest != "" && !strings.Contains(rest, "/")
	default:
		return cleanPath == c.pattern
	}
}

// isInternalPath 判断路径是否命中服务间内部端点（/internal/v1/** 或 /<service_prefix>/internal/v1/**）。
func isInternalPath(cleanPath string) bool {
	trimmed := strings.TrimPrefix(cleanPath, "/")
	if trimmed == "" {
		return false
	}
	segs := strings.Split(trimmed, "/")
	if len(segs) >= 2 && segs[0] == "internal" && segs[1] == "v1" {
		return true
	}
	if len(segs) >= 3 && segs[1] == "internal" && segs[2] == "v1" {
		return true
	}
	return false
}
