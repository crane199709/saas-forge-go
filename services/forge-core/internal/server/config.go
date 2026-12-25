// Package server 负责 forge-core 的强类型配置加载、嵌入式迁移执行、双连接池初始化及 HTTP 路由装配。
package server

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	sdkcfg "github.com/crane199709/saas-forge-go/sdk/config"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/iam"
)

// Config 是 forge-core 进程的完整启动配置。
// 随环境变化的监听地址、数据库连接串、Redis 地址、Issuer 与私钥均不设默认值，漏配立即启动失败。
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Database DatabaseConfig `yaml:"database"`
	Redis    RedisConfig    `yaml:"redis"`
	Auth     AuthConfig     `yaml:"auth"`
	LogLevel string         `yaml:"log_level" env:"FORGE_LOG_LEVEL" default:"info"`
}

// ServerConfig 配置 forge-core HTTP 监听地址与连接超时参数。
type ServerConfig struct {
	ListenAddr        string        `yaml:"listen_addr" env:"FORGE_CORE_LISTEN_ADDR" required:"true"`
	ReadHeaderTimeout time.Duration `yaml:"read_header_timeout" env:"FORGE_CORE_READ_HEADER_TIMEOUT" default:"10s"`
	IdleTimeout       time.Duration `yaml:"idle_timeout" env:"FORGE_CORE_IDLE_TIMEOUT" default:"120s"`
	ShutdownTimeout   time.Duration `yaml:"shutdown_timeout" env:"FORGE_CORE_SHUTDOWN_TIMEOUT" default:"15s"`
}

// DatabaseConfig 配置 forge-core 的三类受控数据库连接参数：
// 迁移连接（core_migrator，仅启动迁移使用）、运行期业务池（core_app）与受控认证发现池（未建立 Active Tenant 前只读发现使用）。
type DatabaseConfig struct {
	MigratorDSN       sdkcfg.Secret `yaml:"migrator_dsn" env:"FORGE_CORE_DB_MIGRATOR_DSN" required:"true"`
	AppDSN            sdkcfg.Secret `yaml:"app_dsn" env:"FORGE_CORE_DB_APP_DSN" required:"true"`
	DiscoveryDSN      sdkcfg.Secret `yaml:"discovery_dsn" env:"FORGE_CORE_DB_DISCOVERY_DSN"`
	MaxConns          int32         `yaml:"max_conns" env:"FORGE_CORE_DB_MAX_CONNS" default:"20"`
	DiscoveryMaxConns int32         `yaml:"discovery_max_conns" env:"FORGE_CORE_DB_DISCOVERY_MAX_CONNS" default:"8"`
}

// RedisConfig 配置 forge-core 依赖的 Redis 连接（用于登录票据、授权码、Refresh 轮换族及网关实时认证状态）。
type RedisConfig struct {
	Addr         string        `yaml:"addr" env:"FORGE_REDIS_ADDR" required:"true"`
	Password     sdkcfg.Secret `yaml:"password" env:"FORGE_REDIS_PASSWORD"`
	DB           int           `yaml:"db" env:"FORGE_REDIS_DB" default:"0"`
	KeyPrefix    string        `yaml:"key_prefix" env:"FORGE_REDIS_KEY_PREFIX"`
	DialTimeout  time.Duration `yaml:"dial_timeout" env:"FORGE_REDIS_DIAL_TIMEOUT" default:"3s"`
	ReadTimeout  time.Duration `yaml:"read_timeout" env:"FORGE_REDIS_READ_TIMEOUT" default:"2s"`
	WriteTimeout time.Duration `yaml:"write_timeout" env:"FORGE_REDIS_WRITE_TIMEOUT" default:"2s"`
}

// AuthConfig 配置双 Realm OAuth2.1 + PKCE 签名参数、客户端白名单与令牌有效期。
type AuthConfig struct {
	AccessTokenTTL  time.Duration        `yaml:"access_token_ttl" env:"FORGE_AUTH_ACCESS_TOKEN_TTL" default:"15m"`
	RefreshTokenTTL time.Duration        `yaml:"refresh_token_ttl" env:"FORGE_AUTH_REFRESH_TOKEN_TTL" default:"168h"`
	AuthCodeTTL     time.Duration        `yaml:"auth_code_ttl" env:"FORGE_AUTH_CODE_TTL" default:"60s"`
	LoginTicketTTL  time.Duration        `yaml:"login_ticket_ttl" env:"FORGE_AUTH_LOGIN_TICKET_TTL" default:"5m"`
	Tenant          TenantIssuerConfig   `yaml:"tenant"`
	Platform        PlatformIssuerConfig `yaml:"platform"`
}

// TenantIssuerConfig 描述 Tenant Realm 独立的签发者、RS256 私钥来源与注册 OAuth2 客户端（支持环境变量注入）。
type TenantIssuerConfig struct {
	Issuer         string              `yaml:"issuer" env:"FORGE_AUTH_TENANT_ISSUER" required:"true"`
	KeyID          string              `yaml:"key_id" env:"FORGE_AUTH_TENANT_KEY_ID" required:"true"`
	PrivateKeyPEM  sdkcfg.Secret       `yaml:"private_key_pem" env:"FORGE_AUTH_TENANT_PRIVATE_KEY_PEM"`
	PrivateKeyFile string              `yaml:"private_key_file" env:"FORGE_AUTH_TENANT_PRIVATE_KEY_FILE"`
	Audience       string              `yaml:"audience" env:"FORGE_AUTH_TENANT_AUDIENCE"`
	Clients        []OAuthClientConfig `yaml:"clients"`
}

// PlatformIssuerConfig 描述 Platform Realm 独立的签发者、RS256 私钥来源与注册 OAuth2 客户端（支持环境变量注入）。
type PlatformIssuerConfig struct {
	Issuer         string              `yaml:"issuer" env:"FORGE_AUTH_PLATFORM_ISSUER" required:"true"`
	KeyID          string              `yaml:"key_id" env:"FORGE_AUTH_PLATFORM_KEY_ID" required:"true"`
	PrivateKeyPEM  sdkcfg.Secret       `yaml:"private_key_pem" env:"FORGE_AUTH_PLATFORM_PRIVATE_KEY_PEM"`
	PrivateKeyFile string              `yaml:"private_key_file" env:"FORGE_AUTH_PLATFORM_PRIVATE_KEY_FILE"`
	Audience       string              `yaml:"audience" env:"FORGE_AUTH_PLATFORM_AUDIENCE"`
	Clients        []OAuthClientConfig `yaml:"clients"`
}

// OAuthClientConfig 描述单个 OAuth2.1 公共客户端的标识与精确回调白名单。
type OAuthClientConfig struct {
	ClientID     string   `yaml:"client_id"`
	RedirectURIs []string `yaml:"redirect_uris"`
	Scopes       []string `yaml:"scopes"`
}

// LoadConfig 加载并校验 forge-core 启动配置；必填项缺失或跨字段校验不通过时立即报错。
func LoadConfig(opts ...sdkcfg.Option) (Config, error) {
	return sdkcfg.Load[Config](opts...)
}

// Validate 校验跨字段业务不变量（由 sdk/config.Load 自动调用）。
func (c Config) Validate() error {
	var errs []error
	if c.Server.ShutdownTimeout <= 0 {
		errs = append(errs, errors.New("server.shutdown_timeout must be positive"))
	}
	if c.Database.MaxConns <= 0 {
		errs = append(errs, errors.New("database.max_conns must be positive"))
	}
	if c.Database.DiscoveryMaxConns <= 0 {
		errs = append(errs, errors.New("database.discovery_max_conns must be positive"))
	}
	if c.Auth.AccessTokenTTL <= 0 {
		errs = append(errs, errors.New("auth.access_token_ttl must be positive"))
	}
	if c.Auth.RefreshTokenTTL <= c.Auth.AccessTokenTTL {
		errs = append(errs, errors.New("auth.refresh_token_ttl must exceed auth.access_token_ttl"))
	}
	if c.Auth.AuthCodeTTL <= 0 {
		errs = append(errs, errors.New("auth.auth_code_ttl must be positive"))
	}
	if c.Auth.LoginTicketTTL <= 0 {
		errs = append(errs, errors.New("auth.login_ticket_ttl must be positive"))
	}

	if err := validateIssuerFields("auth.tenant", c.Auth.Tenant.Issuer, c.Auth.Tenant.PrivateKeyPEM, c.Auth.Tenant.PrivateKeyFile, c.Auth.Tenant.Clients); err != nil {
		errs = append(errs, err)
	}
	if err := validateIssuerFields("auth.platform", c.Auth.Platform.Issuer, c.Auth.Platform.PrivateKeyPEM, c.Auth.Platform.PrivateKeyFile, c.Auth.Platform.Clients); err != nil {
		errs = append(errs, err)
	}
	if strings.TrimRight(strings.TrimSpace(c.Auth.Tenant.Issuer), "/") ==
		strings.TrimRight(strings.TrimSpace(c.Auth.Platform.Issuer), "/") {
		errs = append(errs, errors.New("auth.tenant.issuer and auth.platform.issuer must be distinct"))
	}
	return errors.Join(errs...)
}

func validateIssuerFields(prefix, issuer string, keyPEM sdkcfg.Secret, keyFile string, clients []OAuthClientConfig) error {
	var errs []error
	u, err := url.Parse(strings.TrimSpace(issuer))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, fmt.Errorf("%s.issuer must be a valid http/https URL", prefix))
	}
	if strings.TrimSpace(keyPEM.Value()) == "" && strings.TrimSpace(keyFile) == "" {
		errs = append(errs, fmt.Errorf("%s requires either private_key_pem or private_key_file", prefix))
	}
	if len(clients) == 0 {
		errs = append(errs, fmt.Errorf("%s.clients must declare at least one oauth2 client", prefix))
	}
	return errors.Join(errs...)
}

// BuildRealmSigner 按 TenantIssuerConfig 加载私钥并构造 Tenant Realm 签名器。
func (rc TenantIssuerConfig) BuildRealmSigner(realm authctx.Realm) (*iam.RealmSigner, error) {
	return buildRealmSigner(realm, rc.Issuer, rc.KeyID, rc.Audience, rc.PrivateKeyPEM, rc.PrivateKeyFile)
}

// BuildRealmSigner 按 PlatformIssuerConfig 加载私钥并构造 Platform Realm 签名器。
func (rc PlatformIssuerConfig) BuildRealmSigner(realm authctx.Realm) (*iam.RealmSigner, error) {
	return buildRealmSigner(realm, rc.Issuer, rc.KeyID, rc.Audience, rc.PrivateKeyPEM, rc.PrivateKeyFile)
}

func buildRealmSigner(realm authctx.Realm, issuer, keyID, audience string, keyPEM sdkcfg.Secret, keyFile string) (*iam.RealmSigner, error) {
	var pemBytes []byte
	if raw := strings.TrimSpace(keyPEM.Value()); raw != "" {
		pemBytes = []byte(raw)
	} else {
		var err error
		pemBytes, err = os.ReadFile(strings.TrimSpace(keyFile))
		if err != nil {
			return nil, fmt.Errorf("server: read %s private key file: %w", realm, err)
		}
	}
	return iam.NewRealmSignerFromPEM(realm, issuer, keyID, audience, pemBytes)
}

func toIAMClients(list []OAuthClientConfig) []iam.OAuthClient {
	out := make([]iam.OAuthClient, 0, len(list))
	for _, c := range list {
		out = append(out, iam.OAuthClient{
			ClientID:     c.ClientID,
			RedirectURIs: c.RedirectURIs,
			Scopes:       c.Scopes,
		})
	}
	return out
}
