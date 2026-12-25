// Package telemetry provides structured JSON logging with sensitive-field
// redaction and OpenTelemetry W3C trace propagation with guaranteed X-Trace-Id
// HTTP response headers.
package telemetry

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
)

const redactedValue = "[REDACTED]"

var defaultSensitiveKeyFragments = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"authorization",
	"cookie",
	"credential",
	"api_key",
	"apikey",
	"private_key",
	"privatekey",
	"dsn",
	"connection_string",
}

// Redactor transforms or masks a single slog.Attr before emission.
// groups contains the enclosing slog group names, matching slog.HandlerOptions.ReplaceAttr.
type Redactor func(groups []string, a slog.Attr) slog.Attr

// LogConfig configures structured JSON logging produced by NewLogger.
type LogConfig struct {
	Level         slog.Leveler
	Writer        io.Writer
	AddSource     bool
	Service       string
	SensitiveKeys []string
	Redactors     []Redactor
}

// NewLogger constructs a structured JSON *slog.Logger that automatically
// redacts built-in sensitive fields, applies any custom Redactor hooks, and
// attaches trace_id / span_id from context.Context on *Context log calls.
func NewLogger(cfg LogConfig) *slog.Logger {
	writer := cfg.Writer
	if writer == nil {
		writer = os.Stdout
	}
	level := cfg.Level
	if level == nil {
		level = slog.LevelInfo
	}

	fragments := make([]string, 0, len(defaultSensitiveKeyFragments)+len(cfg.SensitiveKeys))
	fragments = append(fragments, defaultSensitiveKeyFragments...)
	for _, k := range cfg.SensitiveKeys {
		if normalized := strings.ToLower(strings.TrimSpace(k)); normalized != "" {
			fragments = append(fragments, normalized)
		}
	}

	redactors := append([]Redactor(nil), cfg.Redactors...)

	base := slog.NewJSONHandler(writer, &slog.HandlerOptions{
		AddSource: cfg.AddSource,
		Level:     level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if a.Value.Kind() != slog.KindGroup && isSensitiveKey(a.Key, fragments) {
				a.Value = slog.StringValue(redactedValue)
			}
			for _, r := range redactors {
				if r != nil {
					a = r(groups, a)
				}
			}
			return a
		},
	})

	var handler slog.Handler = &contextLogHandler{next: base}
	if svc := strings.TrimSpace(cfg.Service); svc != "" {
		handler = handler.WithAttrs([]slog.Attr{slog.String("service", svc)})
	}
	return slog.New(handler)
}

func isSensitiveKey(key string, fragments []string) bool {
	lower := strings.ToLower(key)
	for _, frag := range fragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

type contextLogHandler struct {
	next slog.Handler
}

func (h *contextLogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *contextLogHandler) Handle(ctx context.Context, r slog.Record) error {
	traceID := TraceIDFromContext(ctx)
	spanID := SpanIDFromContext(ctx)
	if traceID != "" || spanID != "" {
		r = r.Clone()
		if traceID != "" {
			r.AddAttrs(slog.String("trace_id", traceID))
		}
		if spanID != "" {
			r.AddAttrs(slog.String("span_id", spanID))
		}
	}
	return h.next.Handle(ctx, r)
}

func (h *contextLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &contextLogHandler{next: h.next.WithAttrs(attrs)}
}

func (h *contextLogHandler) WithGroup(name string) slog.Handler {
	return &contextLogHandler{next: h.next.WithGroup(name)}
}
