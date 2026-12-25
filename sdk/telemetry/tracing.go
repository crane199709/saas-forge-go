package telemetry

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
)

// TraceIDHeader is the HTTP response header carrying the request trace ID on
// every response, including 204 No Content and error responses.
const TraceIDHeader = "X-Trace-Id"

// TraceConfig configures OpenTelemetry tracing initialization.
type TraceConfig struct {
	ServiceName    string
	ServiceVersion string
	Exporter       sdktrace.SpanExporter
	Sampler        sdktrace.Sampler
}

// InitTracing initializes an OpenTelemetry TracerProvider, registers it as the
// global provider, and installs W3C TraceContext + Baggage propagation.
func InitTracing(ctx context.Context, cfg TraceConfig) (func(context.Context) error, *sdktrace.TracerProvider, error) {
	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		return nil, nil, fmt.Errorf("telemetry: service_name is required")
	}

	attrs := []attribute.KeyValue{
		semconv.ServiceName(serviceName),
	}
	if v := strings.TrimSpace(cfg.ServiceVersion); v != "" {
		attrs = append(attrs, semconv.ServiceVersion(v))
	}

	res, err := resource.New(ctx, resource.WithAttributes(attrs...))
	if err != nil {
		return nil, nil, fmt.Errorf("telemetry: build resource: %w", err)
	}

	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(res),
	}
	if cfg.Sampler != nil {
		opts = append(opts, sdktrace.WithSampler(cfg.Sampler))
	} else {
		opts = append(opts, sdktrace.WithSampler(sdktrace.AlwaysSample()))
	}
	if cfg.Exporter != nil {
		opts = append(opts, sdktrace.WithBatcher(cfg.Exporter))
	}

	tp := sdktrace.NewTracerProvider(opts...)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(defaultPropagator())

	return tp.Shutdown, tp, nil
}

func defaultPropagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)
}

type fallbackTraceIDKey struct{}

// TraceIDFromContext returns the active 32-hex W3C trace ID from ctx, falling
// back to a middleware-generated trace ID when no OTel SDK provider is active.
func TraceIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		return sc.TraceID().String()
	}
	if fallback, ok := ctx.Value(fallbackTraceIDKey{}).(string); ok {
		return fallback
	}
	return ""
}

// SpanIDFromContext returns the active 16-hex W3C span ID from ctx, if valid.
func SpanIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		return sc.SpanID().String()
	}
	return ""
}

// InjectHTTPHeaders injects W3C traceparent/tracestate/baggage headers from ctx
// into outbound HTTP headers.
func InjectHTTPHeaders(ctx context.Context, h http.Header) {
	if h == nil {
		return
	}
	prop := otel.GetTextMapPropagator()
	if prop == nil || len(prop.Fields()) == 0 {
		prop = defaultPropagator()
	}
	prop.Inject(ctx, propagation.HeaderCarrier(h))
}

// HTTPMiddlewareOption customizes HTTPMiddleware behavior.
type HTTPMiddlewareOption func(*httpMiddlewareOptions)

type httpMiddlewareOptions struct {
	tracerProvider trace.TracerProvider
	propagator     propagation.TextMapPropagator
}

// WithTracerProvider binds an explicit TracerProvider instead of the global one.
func WithTracerProvider(tp trace.TracerProvider) HTTPMiddlewareOption {
	return func(o *httpMiddlewareOptions) {
		if tp != nil {
			o.tracerProvider = tp
		}
	}
}

// WithPropagator binds an explicit TextMapPropagator instead of the global one.
func WithPropagator(p propagation.TextMapPropagator) HTTPMiddlewareOption {
	return func(o *httpMiddlewareOptions) {
		if p != nil {
			o.propagator = p
		}
	}
}

// HTTPMiddleware extracts incoming W3C traceparent headers, starts an OTel
// server span, guarantees X-Trace-Id is written to every response (including
// 204 No Content), and propagates the trace context to downstream handlers.
func HTTPMiddleware(serviceName string, opts ...HTTPMiddlewareOption) func(http.Handler) http.Handler {
	cfg := httpMiddlewareOptions{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			prop := cfg.propagator
			if prop == nil {
				prop = otel.GetTextMapPropagator()
			}
			// Always fall back to W3C TraceContext even if InitTracing was not called.
			if len(prop.Fields()) == 0 {
				prop = defaultPropagator()
			}

			tp := cfg.tracerProvider
			if tp == nil {
				tp = otel.GetTracerProvider()
			}

			ctx := prop.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
			tracer := tp.Tracer(serviceName)
			spanName := r.Method + " " + r.URL.Path
			ctx, span := tracer.Start(ctx, spanName,
				trace.WithSpanKind(trace.SpanKindServer),
				trace.WithAttributes(
					semconv.HTTPRequestMethodKey.String(r.Method),
					semconv.URLPath(r.URL.Path),
				),
			)
			defer span.End()

			traceID := TraceIDFromContext(ctx)
			if traceID == "" {
				traceID = generateTraceID()
				ctx = context.WithValue(ctx, fallbackTraceIDKey{}, traceID)
			}

			// Set X-Trace-Id before invoking downstream handlers so 204/error/streaming
			// responses always emit the header.
			w.Header().Set(TraceIDHeader, traceID)

			srw := &statusResponseWriter{ResponseWriter: w, status: http.StatusOK}
			panicked := true
			defer func() {
				if panicked {
					span.SetAttributes(semconv.HTTPResponseStatusCode(http.StatusInternalServerError))
					span.SetStatus(codes.Error, "handler panic")
				}
			}()
			next.ServeHTTP(srw, r.WithContext(ctx))
			panicked = false

			span.SetAttributes(semconv.HTTPResponseStatusCode(srw.status))
			if srw.status >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, http.StatusText(srw.status))
			}
		})
	}
}

func generateTraceID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type statusResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
