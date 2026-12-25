// Package gateway 实现独立的 Go 边缘网关（forge-gateway），承担按 Service Prefix 转发、
// 声明式配置热重载、外部访问 /internal/** 阻断、双 Realm JWT 验签与 Redis 即时失效、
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
	Tenant   TenantAuthConfig   `yaml:"tenant"`
	Platform PlatformAuthConfig `yaml:"platform"`
}

// TenantAuthConfig 描述 Tenant Realm 的受信任签发者（Issuer）与 JWKS 公钥集配置。
type TenantAuthConfig struct {
	Issuer             string        `yaml:"issuer" env:"FORGE_AUTH_TENANT_ISSUER" required:"true"`
	JWKSURL            string        `yaml:"jwks_url" env:"FORGE_AUTH_TENANT_JWKS_URL" required:"true"`
	Audience           string        `yaml:"audience" env:"FORGE_AUTH_TENANT_AUDIENCE"`
	RefreshInterval    time.Duration `yaml:"refresh_interval" default:"5m"`
	MinRefreshInterval time.Duration `yaml:"min_refresh_interval" default:"10s"`
}

// PlatformAuthConfig 描述 Platform Realm 的受信任签发者（Issuer）与 JWKS 公钥集配置。
type PlatformAuthConfig struct {
	Issuer             string        `yaml:"issuer" env:"FORGE_AUTH_PLATFORM_ISSUER" required:"true"`
	JWKSURL            string        `yaml:"jwks_url" env:"FORGE_AUTH_PLATFORM_JWKS_URL" required:"true"`
	Audience           string        `yaml:"audience" env:"FORGE_AUTH_PLATFORM_AUDIENCE"`
	RefreshInterval    time.Duration `yaml:"refresh_interval" default:"5m"`
	MinRefreshInterval time.Duration `yaml:"min_refresh_interval" default:"10s"`
}

// RateLimitConfig 配置基于已验签 Token 中 tenant_id 的按租户固定窗口限流策略。
// 每个 Tenant 在单个 Window 内最多允许 DefaultLimit 次请求（默认 100 次 / 1s）。
type RateLimitConfig struct {
	DefaultLimit int           `yaml:"default_limit" env:"FORGE_GATEWAY_RATELIMIT_DEFAULT_LIMIT" default:"100"`
	Window       time.Duration `yaml:"window" env:"FORGE_GATEWAY_RATELIMIT_WINDOW" default:"1s"`
}

// OpenAPIConfig 配置网关聚合各上游服务 OpenAPI 3.1 规范的文档元信息与拉取缓存参数。
type OpenAPIConfig struct {
	Title        string        `yaml:"title" env:"FORGE_GATEWAY_OPENAPI_TITLE" default:"SaaS Forge API"`
	Version      string        `yaml:"version" env:"FORGE_GATEWAY_OPENAPI_VERSION" default:"1.0.0"`
	CacheTTL     time.Duration `yaml:"cache_ttl" env:"FORGE_GATEWAY_OPENAPI_CACHE_TTL" default:"30s"`
	FetchTimeout time.Duration `yaml:"fetch_timeout" env:"FORGE_GATEWAY_OPENAPI_FETCH_TIMEOUT" default:"3s"`
}

// RoutesConfig 是可热重载的声明式路由配置，集中管理 Service Prefix、上游基地址、匿名白名单与租户限流覆盖。
type RoutesConfig struct {
	Services         []ServiceRoute `yaml:"services"`
	TenantRateLimits map[string]int `yaml:"tenant_rate_limits,omitempty"`
}

// ServiceRoute 定义单个 Service Prefix 的路由目标、Realm 与显式匿名白名单。
type ServiceRoute struct {
	Prefix          string          `yaml:"prefix"`
	Upstream        string          `yaml:"upstream"`
	Realm           authctx.Realm   `yaml:"realm"`
	OpenAPIPath     string          `yaml:"openapi_path"`
	OpenAPIDisabled bool            `yaml:"openapi_disabled"`
	AnonymousPaths  []AnonymousRule `yaml:"anonymous_paths"`
}

// AnonymousRule 显式声明一条允许匿名放行的接口路径规则；未命中的路径一律默认要求有效认证。
type AnonymousRule struct {
	Methods []string `yaml:"methods"`
	Path    string   `yaml:"path"`
}

// LoadConfig 加载并严格校验网关主配置及声明式路由文件；任一必填项缺失或非法均立即报错。
func LoadConfig(opts ...sdkcfg.Option) (Config, RoutesConfig, error) {
	cfg, err := sdkcfg.Load[Config](opts...)
	if err != nil {
		return Config{}, RoutesConfig{}, err
	}
	cfg.RoutesFile = strings.TrimSpace(cfg.RoutesFile)

	routes, err := LoadRoutesFile(cfg.RoutesFile)
	if err != nil {
		return Config{}, RoutesConfig{}, err
	}
	return cfg, routes, nil
}

// Validate 检查网关主配置的跨字段业务不变量（由 sdk/config.Load 自动触发）。
func (c Config) Validate() error {
	var errs []error
	if _, err := parseHTTPURL(c.Auth.Tenant.JWKSURL); err != nil {
		errs = append(errs, fmt.Errorf("auth.tenant.jwks_url invalid: %w", err))
	}
	if _, err := parseHTTPURL(c.Auth.Platform.JWKSURL); err != nil {
		errs = append(errs, fmt.Errorf("auth.platform.jwks_url invalid: %w", err))
	}
	if c.Server.ShutdownTimeout <= 0 {
		errs = append(errs, errors.New("server.shutdown_timeout must be positive"))
	}
	if c.ReloadInterval <= 0 {
		errs = append(errs, errors.New("reload_interval must be positive"))
	}
	if c.RateLimit.DefaultLimit <= 0 {
		errs = append(errs, errors.New("rate_limit.default_limit must be positive"))
	}
	if c.RateLimit.Window <= 0 {
		errs = append(errs, errors.New("rate_limit.window must be positive"))
	}
	if c.OpenAPI.CacheTTL < 0 {
		errs = append(errs, errors.New("openapi.cache_ttl must be non-negative"))
	}
	if c.OpenAPI.FetchTimeout <= 0 {
		errs = append(errs, errors.New("openapi.fetch_timeout must be positive"))
	}
	for _, proxy := range c.TrustedProxies {
		if strings.TrimSpace(proxy) == "" {
			continue
		}
		if _, err := parseTrustedProxy(proxy); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// parseTrustedProxy 将单 IP 或 CIDR 字符串解析为规范化后的 netip.Prefix（IPv4 映射地址自动 Unmap）。
func parseTrustedProxy(entry string) (netip.Prefix, error) {
	entry = strings.TrimSpace(entry)
	if strings.Contains(entry, "/") {
		p, err := netip.ParsePrefix(entry)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("invalid trusted_proxies cidr %q: %w", entry, err)
		}
		return p.Masked(), nil
	}
	addr, err := netip.ParseAddr(entry)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("invalid trusted_proxies ip %q: %w", entry, err)
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// LoadRoutesFile 从指定 YAML 文件加载并校验声明式路由配置。
func LoadRoutesFile(path string) (RoutesConfig, error) {
	return sdkcfg.Load[RoutesConfig](sdkcfg.WithYAMLFile(path))
}

// LoadRoutesBytes 从已读取的 YAML 字节内容加载并校验声明式路由配置，避免文件监听产生二次读盘 TOCTOU。
func LoadRoutesBytes(data []byte) (RoutesConfig, error) {
	return sdkcfg.Load[RoutesConfig](sdkcfg.WithYAMLBytes(data))
}

// Validate 校验声明式路由表：确保 Service Prefix 格式规范唯一、上游地址为合法 HTTP(S) URL、
// Realm 合法，且匿名白名单绝对不允许尝试放行 /internal/**（含路径穿越变体）。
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
			// 先规范化路径（剔除通配后缀与 ".." 路径穿越），再拦截任何试图放行 /internal/** 的配置。
			basePath := strings.TrimSuffix(strings.TrimSuffix(p, "/**"), "/*")
			if isInternalPath(canonicalRequestPath(basePath)) {
				errs = append(errs, fmt.Errorf("routes.services[%d].anonymous_paths[%d]: internal path %q cannot be whitelisted", i, j, p))
			}
			for _, m := range rule.Methods {
				if strings.TrimSpace(m) == "" {
					errs = append(errs, fmt.Errorf("routes.services[%d].anonymous_paths[%d]: empty http method", i, j))
				}
			}
		}
	}

	for tenantID, limit := range rc.TenantRateLimits {
		if strings.TrimSpace(tenantID) == "" || limit <= 0 {
			errs = append(errs, fmt.Errorf("routes.tenant_rate_limits: invalid override %q=%d", tenantID, limit))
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
	case "internal", "openapi", "docs", "healthz", "health":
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
