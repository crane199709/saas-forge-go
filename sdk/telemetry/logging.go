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
// redacts built-in sensitive fields (including fields inside sensitive groups),
// applies any custom Redactor hooks, and attaches top-level trace_id / span_id
// from context.Context on *Context log calls even when WithGroup is used.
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
			if a.Value.Kind() != slog.KindGroup && (isSensitiveKey(a.Key, fragments) || hasSensitiveGroup(groups, fragments)) {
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

	var handler slog.Handler = &contextLogHandler{
		base:   base,
		frames: []groupFrame{{}},
	}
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

func hasSensitiveGroup(groups []string, fragments []string) bool {
	for _, g := range groups {
		if isSensitiveKey(g, fragments) {
			return true
		}
	}
	return false
}

type groupFrame struct {
	name  string
	attrs []slog.Attr
}

// contextLogHandler keeps base ungrouped so trace_id and span_id are always
// emitted at the top level of the JSON log object even after WithGroup calls.
type contextLogHandler struct {
	base   slog.Handler
	frames []groupFrame
}

func (h *contextLogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.base.Enabled(ctx, level)
}

func (h *contextLogHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)

	// Top-level pre-bound attrs and trace correlation fields always sit at root.
	if len(h.frames[0].attrs) > 0 {
		out.AddAttrs(h.frames[0].attrs...)
	}
	if traceID := TraceIDFromContext(ctx); traceID != "" {
		out.AddAttrs(slog.String("trace_id", traceID))
	}
	if spanID := SpanIDFromContext(ctx); spanID != "" {
		out.AddAttrs(slog.String("span_id", spanID))
	}

	if len(h.frames) == 1 {
		r.Attrs(func(a slog.Attr) bool {
			out.AddAttrs(a)
			return true
		})
		return h.base.Handle(ctx, out)
	}

	// Collect record attrs and fold them through nested WithGroup frames from innermost out.
	leafAttrs := make([]slog.Attr, 0, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		leafAttrs = append(leafAttrs, a)
		return true
	})

	nested := leafAttrs
	for i := len(h.frames) - 1; i >= 1; i-- {
		frame := h.frames[i]
		combined := make([]any, 0, len(frame.attrs)+len(nested))
		for _, a := range frame.attrs {
			combined = append(combined, a)
		}
		for _, a := range nested {
			combined = append(combined, a)
		}
		nested = []slog.Attr{slog.Group(frame.name, combined...)}
	}
	out.AddAttrs(nested...)
	return h.base.Handle(ctx, out)
}

func (h *contextLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	frames := make([]groupFrame, len(h.frames))
	copy(frames, h.frames)
	last := len(frames) - 1
	merged := make([]slog.Attr, 0, len(frames[last].attrs)+len(attrs))
	merged = append(merged, frames[last].attrs...)
	merged = append(merged, attrs...)
	frames[last].attrs = merged
	return &contextLogHandler{base: h.base, frames: frames}
}

func (h *contextLogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	frames := make([]groupFrame, len(h.frames)+1)
	copy(frames, h.frames)
	frames[len(frames)-1] = groupFrame{name: name}
	return &contextLogHandler{base: h.base, frames: frames}
}
