package rest

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"

	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/trace"
)

var installHumaErrorsOnce sync.Once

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

// APIConfig configures a chi + huma REST API instance.
type APIConfig struct {
	Title          string
	Version        string
	ServiceName    string
	OpenAPIPath    string
	DocsPath       string
	Catalog        *Catalog
	Logger         *slog.Logger
	TracerProvider trace.TracerProvider
	DisableTracing bool
}

// API wraps a huma.API bound to a chi.Router with Forge REST conventions,
// tracing, and OpenAPI 3.1 export helpers.
type API struct {
	huma    huma.API
	router  chi.Router
	catalog *Catalog
}

// NewAPI configures router with Forge telemetry, i18n Problem Details error
// handling, and a huma OpenAPI 3.1 API without $schema response noise.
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

	// Recover from handler panics inside the tracing span and emit a safe
	// RFC 9457 Problem Details response with X-Trace-Id instead of plain text.
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					if rec == http.ErrAbortHandler {
						panic(rec)
					}
					if cfg.Logger != nil {
						cfg.Logger.ErrorContext(r.Context(), "http handler panic recovered", "path", r.URL.Path, "method", r.Method)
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
	})

	if mux, ok := router.(*chi.Mux); ok {
		mux.NotFound(func(w http.ResponseWriter, r *http.Request) {
			WriteProblem(w, r, catalog, NewError(http.StatusNotFound, CodeResourceNotFound, "route not found"))
		})
		mux.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
			WriteProblem(w, r, catalog, NewError(http.StatusMethodNotAllowed, CodeRequestMethod, "method not allowed"))
		})
	}

	humaCfg := huma.DefaultConfig(title, version)
	// Strip the default $schema link transformer so response bodies remain clean REST JSON.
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

// Huma returns the underlying huma.API for registering typed operations.
func (a *API) Huma() huma.API {
	return a.huma
}

// Catalog returns the Error Code i18n catalog attached to this API.
func (a *API) Catalog() *Catalog {
	return a.catalog
}

// OpenAPIJSON serializes the API's OpenAPI 3.1 specification as indented JSON.
func (a *API) OpenAPIJSON() ([]byte, error) {
	return json.MarshalIndent(a.huma.OpenAPI(), "", "  ")
}

// OpenAPIYAML serializes the API's OpenAPI 3.1 specification as YAML.
func (a *API) OpenAPIYAML() ([]byte, error) {
	return a.huma.OpenAPI().YAML()
}
