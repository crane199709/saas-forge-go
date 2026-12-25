package telemetry_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// TestLogger_RedactsBuiltInAndCustomSensitiveFieldsAndInjectsTraceID 验证日志器能够：
// 1. 自动脱敏内置敏感字段（password、authorization、分组内的 dsn）；
// 2. 执行自定义 Redactor 脱敏钩子；
// 3. 自动注入当前 OTel Span 的 trace_id 与固定的 service 字段。
func TestLogger_RedactsBuiltInAndCustomSensitiveFieldsAndInjectsTraceID(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	shutdown, tp, err := telemetry.InitTracing(context.Background(), telemetry.TraceConfig{
		ServiceName: "test-svc",
		Exporter:    exporter,
	})
	if err != nil {
		t.Fatalf("InitTracing failed: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	var buf bytes.Buffer
	customRedactor := func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == "id_card_no" {
			return slog.String(a.Key, "***MASKED***")
		}
		return a
	}

	logger := telemetry.NewLogger(telemetry.LogConfig{
		Writer:    &buf,
		Level:     slog.LevelInfo,
		Service:   "test-svc",
		Redactors: []telemetry.Redactor{customRedactor},
	})

	ctx, span := tp.Tracer("test").Start(context.Background(), "op")
	expectedTraceID := span.SpanContext().TraceID().String()

	logger.InfoContext(ctx, "login attempt",
		"username", "alice",
		"password", "hunter2",
		"authorization", "Bearer eyJhbGciOi...",
		"id_card_no", "110101199001011234",
		slog.Group("db", "dsn", "postgres://user:pass@localhost/db"),
	)
	span.End()

	raw := buf.String()
	for _, leaked := range []string{"hunter2", "eyJhbGciOi", "110101199001011234", "user:pass"} {
		if strings.Contains(raw, leaked) {
			t.Errorf("log output leaked sensitive value %q: %s", leaked, raw)
		}
	}

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("log output is not valid JSON: %v\nraw=%s", err, raw)
	}
	if entry["trace_id"] != expectedTraceID {
		t.Errorf("trace_id = %v, want %q", entry["trace_id"], expectedTraceID)
	}
	if entry["username"] != "alice" {
		t.Errorf("username = %v, want alice", entry["username"])
	}
	if entry["id_card_no"] != "***MASKED***" {
		t.Errorf("id_card_no = %v, want ***MASKED***", entry["id_card_no"])
	}
	if entry["service"] != "test-svc" {
		t.Errorf("service = %v, want test-svc", entry["service"])
	}
}

// TestHTTPMiddleware_PropagatesW3CTraceparentAndWritesXTraceIDOn204 验证入站 traceparent
// 能被正确提取并继续注入到出站请求头，同时 204 无响应体接口也会返回一致的 X-Trace-Id。
func TestHTTPMiddleware_PropagatesW3CTraceparentAndWritesXTraceIDOn204(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	shutdown, tp, err := telemetry.InitTracing(context.Background(), telemetry.TraceConfig{
		ServiceName: "gateway-test",
		Exporter:    exporter,
	})
	if err != nil {
		t.Fatalf("InitTracing failed: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	incomingTraceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	incomingParent := "00-" + incomingTraceID + "-00f067aa0ba902b7-01"

	var outboundHeader http.Header
	handler := telemetry.HTTPMiddleware("gateway-test", telemetry.WithTracerProvider(tp))(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotTraceID := telemetry.TraceIDFromContext(r.Context())
			if gotTraceID != incomingTraceID {
				t.Errorf("context trace_id = %q, want %q", gotTraceID, incomingTraceID)
			}
			outboundHeader = make(http.Header)
			telemetry.InjectHTTPHeaders(r.Context(), outboundHeader)
			w.WriteHeader(http.StatusNoContent)
		}),
	)

	req := httptest.NewRequest(http.MethodDelete, "/demo/v1/items/1", nil)
	req.Header.Set("traceparent", incomingParent)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get(telemetry.TraceIDHeader); got != incomingTraceID {
		t.Errorf("X-Trace-Id = %q, want %q", got, incomingTraceID)
	}
	tpOut := outboundHeader.Get("Traceparent")
	if !strings.Contains(tpOut, incomingTraceID) {
		t.Errorf("outbound traceparent = %q, expected to carry trace_id %q", tpOut, incomingTraceID)
	}
}

// TestHTTPMiddleware_GeneratesTraceIDWhenMissing 验证请求未携带 traceparent 时，
// 中间件会自动生成 32 位十六进制的 trace_id 并写入响应头。
func TestHTTPMiddleware_GeneratesTraceIDWhenMissing(t *testing.T) {
	handler := telemetry.HTTPMiddleware("demo-svc")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if telemetry.TraceIDFromContext(r.Context()) == "" {
			t.Error("expected non-empty trace_id in context")
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/demo/v1/items", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	got := rec.Header().Get(telemetry.TraceIDHeader)
	if len(got) != 32 {
		t.Errorf("X-Trace-Id = %q (len=%d), want 32-hex trace id", got, len(got))
	}
}

// TestLogger_RedactsSensitiveGroupsAndKeepsTraceIDAtTopLevelWithGroup 验证：
// 1. 敏感分组（如 credentials）下的子字段即使键名为普通词（value）也会被脱敏；
// 2. 使用 WithGroup 后，trace_id 依然保持在 JSON 顶层而非嵌套在分组对象内。
func TestLogger_RedactsSensitiveGroupsAndKeepsTraceIDAtTopLevelWithGroup(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	shutdown, tp, err := telemetry.InitTracing(context.Background(), telemetry.TraceConfig{
		ServiceName: "group-test",
		Exporter:    exporter,
	})
	if err != nil {
		t.Fatalf("InitTracing failed: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	var buf bytes.Buffer
	logger := telemetry.NewLogger(telemetry.LogConfig{
		Writer:  &buf,
		Level:   slog.LevelInfo,
		Service: "group-test",
	})

	ctx, span := tp.Tracer("test").Start(context.Background(), "op")
	expectedTraceID := span.SpanContext().TraceID().String()

	logger.WithGroup("http").With("method", "POST").InfoContext(ctx, "request handled",
		slog.Group("credentials", "value", "super-secret-cred"),
	)
	span.End()

	raw := buf.String()
	if strings.Contains(raw, "super-secret-cred") {
		t.Fatalf("log output leaked value inside sensitive group: %s", raw)
	}

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if entry["trace_id"] != expectedTraceID {
		t.Errorf("top-level trace_id = %v, want %q; raw=%s", entry["trace_id"], expectedTraceID, raw)
	}
	httpGroup, ok := entry["http"].(map[string]any)
	if !ok {
		t.Fatalf("expected http group object, got: %#v", entry["http"])
	}
	if _, nestedTrace := httpGroup["trace_id"]; nestedTrace {
		t.Errorf("trace_id must stay top-level, not nested inside http group: %s", raw)
	}
}

// TestInjectHTTPHeaders_WorksEvenWithEmptyGlobalPropagator 验证即使全局未配置 Propagator，
// InjectHTTPHeaders 也会回退到默认 W3C TraceContext 透传器，正常写入 Traceparent。
func TestInjectHTTPHeaders_WorksEvenWithEmptyGlobalPropagator(t *testing.T) {
	prev := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	defer otel.SetTextMapPropagator(prev)

	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()

	ctx, span := tp.Tracer("test").Start(context.Background(), "outbound")
	defer span.End()

	h := make(http.Header)
	telemetry.InjectHTTPHeaders(ctx, h)
	if !strings.Contains(h.Get("Traceparent"), span.SpanContext().TraceID().String()) {
		t.Fatalf("Traceparent = %q, expected active trace_id", h.Get("Traceparent"))
	}
}
