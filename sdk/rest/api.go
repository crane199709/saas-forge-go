package rest

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"

	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/trace"
)

// installHumaErrorsOnce 确保全局替换 huma 错误构造器的逻辑在进程生命周期内只执行一次（并发安全）。
var installHumaErrorsOnce sync.Once

// ensureHumaErrorBridge 将 huma 的默认错误工厂桥接到 Forge 的 RFC 9457 Problem Details 构造器。
// 这样无论是业务 handler 返回 *rest.Error，还是 huma 内置参数校验失败，都会统一输出带错误码、国际化 user_tip 与 trace_id 的响应。
func ensureHumaErrorBridge() {
	installHumaErrorsOnce.Do(func() {
		huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
			return buildProblem(context.Background(), DefaultCatalog(), "", "", status, msg, errs...)
		}
		huma.NewErrorWithContext = func(ctx huma.Context, status int, msg string, errs ...error) huma.StatusError {
			reqCtx := ctx.Context()
			catalog := CatalogFrom(reqCtx)
			acceptLang := ctx.Header("Accept-Language")
			instance := ctx.URL().Path
			return buildProblem(reqCtx, catalog, acceptLang, instance, status, msg, errs...)
		}
	})
}

// APIConfig 配置 chi + huma REST API 实例的元信息、错误码词典、日志与链路追踪选项。
type APIConfig struct {
	Title          string               // OpenAPI 文档标题
	Version        string               // OpenAPI 文档版本号
	ServiceName    string               // 上报给 OpenTelemetry 链路追踪的服务名
	OpenAPIPath    string               // 自定义 OpenAPI JSON 暴露路径（留空使用 huma 默认 /openapi）
	DocsPath       string               // 自定义交互文档路径（留空使用 huma 默认 /docs）
	Catalog        *Catalog             // 服务级错误码国际化词典（留空使用 DefaultCatalog）
	Logger         *slog.Logger         // 用于记录 panic 恢复等服务端异常日志
	TracerProvider trace.TracerProvider // 可选的自定义 TracerProvider（测试时常传入内存导出器）
	DisableTracing bool                 // 若外部已经挂载了 telemetry.HTTPMiddleware，可置为 true 避免重复包裹
}

// API 封装绑定在 chi.Router 上的 huma.API，统一提供 Forge REST 约定、链路追踪与 OpenAPI 3.1 导出能力。
type API struct {
	huma    huma.API
	router  chi.Router
	catalog *Catalog
}

// NewAPI 在 router 上按顺序挂载 Forge 基础中间件并初始化 huma OpenAPI 3.1 实例：
// 1. 链路追踪中间件（保障 X-Trace-Id 响应头）；
// 2. 错误码词典注入中间件；
// 3. Panic 兜底恢复中间件（在追踪 span 内部捕获，安全返回 500 Problem Details）；
// 4. 404 / 405 统一 Problem Details 处理器；
// 5. 关闭 huma 默认的 $schema 链接注入，保持响应 JSON 干净。
func NewAPI(router chi.Router, cfg APIConfig) *API {
	ensureHumaErrorBridge()

	catalog := cfg.Catalog
	if catalog == nil {
		catalog = DefaultCatalog()
	}
	serviceName := cfg.ServiceName
	if serviceName == "" {
		serviceName = cfg.Title
	}
	title := cfg.Title
	if title == "" {
		title = "SaaS Forge API"
	}
	version := cfg.Version
	if version == "" {
		version = "0.1.0"
	}

	if !cfg.DisableTracing {
		var traceOpts []telemetry.HTTPMiddlewareOption
		if cfg.TracerProvider != nil {
			traceOpts = append(traceOpts, telemetry.WithTracerProvider(cfg.TracerProvider))
		}
		router.Use(telemetry.HTTPMiddleware(serviceName, traceOpts...))
	}

	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(WithCatalog(r.Context(), catalog)))
		})
	})

	// 在追踪 span 内捕获下游 handler 触发的 panic，避免进程崩溃或输出不安全的纯文本堆栈，
	// 而是统一返回携带 X-Trace-Id 的 500 RFC 9457 Problem Details。
	router.Use(RecoverMiddleware(catalog, cfg.Logger))

	// 若传入的是顶层 *chi.Mux，则覆盖默认的纯文本 404/405 响应，统一改为 Problem Details 格式。
	if mux, ok := router.(*chi.Mux); ok {
		mux.NotFound(func(w http.ResponseWriter, r *http.Request) {
			WriteProblem(w, r, catalog, NewError(http.StatusNotFound, CodeResourceNotFound, "route not found"))
		})
		mux.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
			WriteProblem(w, r, catalog, NewError(http.StatusMethodNotAllowed, CodeRequestMethod, "method not allowed"))
		})
	}

	humaCfg := huma.DefaultConfig(title, version)
	// 清空默认的 $schema 链接转换钩子，避免在每个响应体中额外注入 "$schema" 字段。
	humaCfg.CreateHooks = nil
	humaCfg.SchemasPath = ""
	if cfg.OpenAPIPath != "" {
		humaCfg.OpenAPIPath = cfg.OpenAPIPath
	}
	if cfg.DocsPath != "" {
		humaCfg.DocsPath = cfg.DocsPath
	}

	api := humachi.New(router, humaCfg)
	return &API{
		huma:    api,
		router:  router,
		catalog: catalog,
	}
}

// RecoverMiddleware 返回全仓统一的 HTTP panic 恢复中间件，供基于 chi/huma 的业务服务与原生 net/http 网关共同复用：
// 1. 识别并原样重新抛出 Go net/http 哨兵 panic（http.ErrAbortHandler）；
// 2. 其余未捕获 panic 记录脱敏结构化日志，并输出携带 X-Trace-Id 的 500 RFC 9457 Problem Details。
func RecoverMiddleware(catalog *Catalog, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					// http.ErrAbortHandler 是 Go net/http 用来主动静默中断连接的哨兵 panic，
					// 必须原样重新抛出，不能吞掉。
					if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
						panic(rec)
					}
					if logger != nil {
						logger.ErrorContext(r.Context(), "http handler panic recovered", "path", r.URL.Path, "method", r.Method)
					}
					WriteProblem(w, r, catalog, NewError(
						http.StatusInternalServerError,
						CodeSystemInternal,
						"internal server error",
					))
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// Huma 返回底层的 huma.API，业务功能包可通过 huma.Register 注册强类型 HTTP 接口。
func (a *API) Huma() huma.API {
	return a.huma
}

// Catalog 返回当前 API 实例绑定的错误码国际化词典。
func (a *API) Catalog() *Catalog {
	return a.catalog
}

// OpenAPIJSON 将当前注册的全部接口导出为带缩进的 OpenAPI 3.1 JSON 规范（供前端 @crane199709/sdk 生成客户端）。
func (a *API) OpenAPIJSON() ([]byte, error) {
	return json.MarshalIndent(a.huma.OpenAPI(), "", "  ")
}

// OpenAPIYAML 将当前注册的全部接口导出为 OpenAPI 3.1 YAML 规范。
func (a *API) OpenAPIYAML() ([]byte, error) {
	return a.huma.OpenAPI().YAML()
}
