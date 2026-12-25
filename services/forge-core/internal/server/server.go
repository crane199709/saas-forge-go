package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/crane199709/saas-forge-go/sdk"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/health"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/iam"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/trace"
)

// Options 配置 forge-core HTTP 服务器的运行时依赖（便于 main 与集成测试共用同一装配入口）。
type Options struct {
	AppPool        *pgxpool.Pool
	IAMService     *iam.Service
	Logger         *slog.Logger
	TracerProvider trace.TracerProvider
}

// Server 承载装配完成的 forge-core 顶层 HTTP 路由器与 OpenAPI 3.1 契约实例。
type Server struct {
	router chi.Router
	api    *rest.API
	iamSvc *iam.Service
}

// New 装配 forge-core 的全部 HTTP 路由（健康检查、双 Realm OAuth2.1/OIDC/JWKS 与 REST 认证接口）。
func New(opts Options) (*Server, error) {
	if opts.AppPool == nil {
		return nil, errors.New("server: AppPool is required")
	}
	if opts.IAMService == nil {
		return nil, errors.New("server: IAMService is required")
	}
	logger := opts.Logger
	if logger == nil {
		logger = telemetry.NewLogger(telemetry.LogConfig{Service: "forge-core"})
	}

	verifier, err := opts.IAMService.BuildVerifier()
	if err != nil {
		return nil, fmt.Errorf("server: build dual-realm verifier: %w", err)
	}

	catalog := rest.DefaultCatalog().Clone()
	iam.RegisterErrorCatalog(catalog)

	router := chi.NewRouter()
	api := rest.NewAPI(router, rest.APIConfig{
		Title:          "SaaS Forge Core API",
		Version:        sdk.Version,
		ServiceName:    "forge-core",
		Catalog:        catalog,
		Logger:         logger,
		TracerProvider: opts.TracerProvider,
	})

	// 平台健康检查端点遵循协议标准格式（不走业务错误包络），校验核心数据库连接可用性。
	healthHandler := func(w http.ResponseWriter, r *http.Request) {
		if _, pingErr := health.Ping(r.Context(), opts.AppPool); pingErr != nil {
			rest.WriteProblem(w, r, catalog, rest.NewError(
				http.StatusServiceUnavailable,
				rest.CodeSystemUnavailable,
				"core database unavailable",
			).WithCause(pingErr))
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	}
	router.Get("/healthz", healthHandler)
	router.Get("/health", healthHandler)

	iam.RegisterRoutes(router, api, opts.IAMService, verifier)

	return &Server{
		router: router,
		api:    api,
		iamSvc: opts.IAMService,
	}, nil
}

// Handler 返回可挂载到 http.Server 或 httptest.NewServer 的顶层 HTTP 处理器。
func (s *Server) Handler() http.Handler {
	return s.router
}

// API 返回底层的 rest.API（可用于导出 OpenAPI 3.1 规范）。
func (s *Server) API() *rest.API {
	return s.api
}

// IAM 返回装配好的 IAM 认证服务实例。
func (s *Server) IAM() *iam.Service {
	return s.iamSvc
}

// BuildIAMServiceFromConfig 从强类型配置与已初始化的数据库连接池、RedisStore 构造双 Realm IAM 服务。
func BuildIAMServiceFromConfig(cfg Config, store *iam.Store, redisStore *iam.RedisStore) (*iam.Service, error) {
	tenantSigner, err := cfg.Auth.Tenant.BuildRealmSigner(authctx.RealmTenant)
	if err != nil {
		return nil, fmt.Errorf("server: build tenant realm signer: %w", err)
	}
	platformSigner, err := cfg.Auth.Platform.BuildRealmSigner(authctx.RealmPlatform)
	if err != nil {
		return nil, fmt.Errorf("server: build platform realm signer: %w", err)
	}
	hasher, err := iam.NewPasswordHasher(iam.DefaultArgon2Params())
	if err != nil {
		return nil, fmt.Errorf("server: build password hasher: %w", err)
	}
	return iam.NewService(store, redisStore, hasher, iam.ServiceConfig{
		TenantSigner:    tenantSigner,
		PlatformSigner:  platformSigner,
		TenantClients:   toIAMClients(cfg.Auth.Tenant.Clients),
		PlatformClients: toIAMClients(cfg.Auth.Platform.Clients),
		AccessTokenTTL:  cfg.Auth.AccessTokenTTL,
		RefreshTokenTTL: cfg.Auth.RefreshTokenTTL,
		AuthCodeTTL:     cfg.Auth.AuthCodeTTL,
		LoginTicketTTL:  cfg.Auth.LoginTicketTTL,
	})
}
