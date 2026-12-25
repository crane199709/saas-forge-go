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

// TraceIDHeader 是所有 HTTP 响应（包括 204 No Content 与错误响应）必须携带的链路追踪响应头。
const TraceIDHeader = "X-Trace-Id"

// TraceConfig 配置 OpenTelemetry 链路追踪初始化参数。
type TraceConfig struct {
	ServiceName    string                // 必填，上报到追踪后端的服务名称
	ServiceVersion string                // 可选，服务版本号
	Exporter       sdktrace.SpanExporter // 可选的 Span 导出器（生产接 OTLP，测试可接内存导出器）
	Sampler        sdktrace.Sampler      // 可选的采样策略（默认 AlwaysSample 全采样）
}

// InitTracing 初始化 OpenTelemetry TracerProvider，将其注册为全局默认 Provider，
// 并安装 W3C TraceContext + Baggage 跨服务透传器。
// 返回的 shutdown 函数应在进程优雅退出前调用，确保缓冲区内的 Span 刷写完毕。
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

// defaultPropagator 构造标准的 W3C TraceContext（traceparent/tracestate）与 Baggage 组合透传器。
func defaultPropagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)
}

// fallbackTraceIDKey 在未初始化真实 OTel SDK（使用 noop TracerProvider）时，
// 用于在 context.Context 中存放中间件随机生成的 32 位十六进制兜底 trace ID。
type fallbackTraceIDKey struct{}

// TraceIDFromContext 从 ctx 中提取当前活跃的 32 位十六进制 W3C trace ID；
// 若当前没有活跃的 OTel Span，则回退读取中间件生成的兜底 trace ID。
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

// SpanIDFromContext 从 ctx 中提取当前活跃的 16 位十六进制 W3C span ID（若有效）。
func SpanIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		return sc.SpanID().String()
	}
	return ""
}

// InjectHTTPHeaders 将 ctx 中的链路追踪上下文写入出站 HTTP 请求头（traceparent/tracestate/baggage），
// 供服务间调用（如 forge-gateway 转发到下游服务）延续同一条 Trace 链路。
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

// HTTPMiddlewareOption 使用函数式选项模式定制链路追踪中间件。
type HTTPMiddlewareOption func(*httpMiddlewareOptions)

type httpMiddlewareOptions struct {
	tracerProvider trace.TracerProvider
	propagator     propagation.TextMapPropagator
}

// WithTracerProvider 为中间件绑定显式的 TracerProvider，而不依赖全局单例。
func WithTracerProvider(tp trace.TracerProvider) HTTPMiddlewareOption {
	return func(o *httpMiddlewareOptions) {
		if tp != nil {
			o.tracerProvider = tp
		}
	}
}

// WithPropagator 为中间件绑定显式的 TextMapPropagator，而不依赖全局单例。
func WithPropagator(p propagation.TextMapPropagator) HTTPMiddlewareOption {
	return func(o *httpMiddlewareOptions) {
		if p != nil {
			o.propagator = p
		}
	}
}

// HTTPMiddleware 提供 HTTP 入口链路追踪中间件：
// 1. 解析入站请求头中的 W3C traceparent，延续上游链路；
// 2. 开启服务端 OTel Span 并通过 defer 确保结束；
// 3. 在调用下游 handler 之前就写入 X-Trace-Id 响应头，保证 204/错误/流式响应都不遗漏；
// 4. 记录最终 HTTP 状态码，并在下游发生 5xx 或 panic 时将 Span 标记为 Error。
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
			// 即使调用方尚未执行 InitTracing，也强制回退到 W3C TraceContext 解析器，保证上游 traceparent 不丢失。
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

			// 必须在调用下游 handler 之前设置 X-Trace-Id，因为一旦下游调用了 WriteHeader/Write，
			// HTTP 响应头就已发出，之后再修改 Header 不会生效。
			w.Header().Set(TraceIDHeader, traceID)

			srw := &statusResponseWriter{ResponseWriter: w, status: http.StatusOK}
			// 使用 panicked 哨兵标志：若 next.ServeHTTP 正常返回则置为 false；
			// 若中途发生 panic，defer 会在不吞掉 panic 的前提下先把 Span 标记为 500 错误。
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

// generateTraceID 使用加密安全随机数生成符合 W3C 长度规范的 16 字节（32 位十六进制）trace ID。
func generateTraceID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// statusResponseWriter 包装标准 http.ResponseWriter，用于截获下游写入的 HTTP 状态码供 Span 上报。
type statusResponseWriter struct {
	http.ResponseWriter // 匿名嵌入接口，自动转发未重写的方法（如 Header）
	status              int
	wroteHeader         bool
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

// Unwrap 遵循 Go 1.20+ http.ResponseController 约定，暴露被包装的底层 ResponseWriter，
// 确保 Flusher / Hijacker 等可选接口能力不会因为中间件包装而丢失。
func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
