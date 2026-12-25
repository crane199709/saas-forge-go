// Package telemetry 提供带敏感字段自动脱敏的结构化 JSON 日志（基于标准库 log/slog），
// 以及 OpenTelemetry W3C 链路追踪透传和强制输出 X-Trace-Id 响应头的 HTTP 中间件。
package telemetry

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
)

const redactedValue = "[REDACTED]"

// defaultSensitiveKeyFragments 内置常见的敏感字段名关键词（忽略大小写做子串匹配），
// 一旦日志键名或所属分组名命中其中任意片段，其值会被统一替换为 "[REDACTED]"。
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

// Redactor 是自定义单字段日志脱敏钩子，在日志写出前转换或遮蔽单个 slog.Attr。
// 参数 groups 表示当前字段外层嵌套的 slog 分组名列表，签名与 slog.HandlerOptions.ReplaceAttr 一致。
type Redactor func(groups []string, a slog.Attr) slog.Attr

// LogConfig 配置 NewLogger 生成的结构化 JSON 日志器。
type LogConfig struct {
	Level         slog.Leveler // 最低日志级别（默认 slog.LevelInfo），支持传入 *slog.LevelVar 动态调级
	Writer        io.Writer    // 输出目标（默认 os.Stdout），测试时可传入 *bytes.Buffer
	AddSource     bool         // 是否在每条日志中记录源码文件名与行号
	Service       string       // 服务名称；非空时会作为固定顶层字段 service 附在每条日志上
	SensitiveKeys []string     // 业务额外追加的敏感字段名关键词
	Redactors     []Redactor   // 自定义脱敏钩子链（如按业务规则遮蔽手机号、证件号等 Sensitive Field）
}

// NewLogger 构建符合平台规范的结构化 JSON *slog.Logger：
//  1. 自动脱敏内置及自定义敏感字段（包括整个敏感分组下的所有子字段）；
//  2. 执行业务传入的自定义 Redactor 脱敏钩子；
//  3. 调用 InfoContext/ErrorContext 等带 ctx 方法时，自动提取 trace_id / span_id 并保证它们始终位于 JSON 顶层
//     （即使调用方先链式调用了 logger.WithGroup(...) 也不会把 trace_id 嵌套到分组里）。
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

	// 使用标准库 slog.NewJSONHandler 作为底层编码器，通过 ReplaceAttr 统一拦截脱敏。
	base := slog.NewJSONHandler(writer, &slog.HandlerOptions{
		AddSource: cfg.AddSource,
		Level:     level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			// 只对叶子字段脱敏，不对 slog.KindGroup 容器本身替换，以免抹掉整个分组结构；
			// 若外层分组名本身命中敏感词（如 credentials），其下的每个叶子字段都会被脱敏。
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

	// frames[0] 固定代表日志 JSON 的根层级，后续每次 WithGroup 都会压入一层新的 groupFrame。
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

// groupFrame 记录 WithGroup 创建的一层分组名以及绑定在该分组内的预设字段。
type groupFrame struct {
	name  string
	attrs []slog.Attr
}

// contextLogHandler 自定义 slog.Handler 包装器。
// 之所以自己维护分组栈 frames 而不是直接调用 base.WithGroup，是因为一旦 base 进入分组状态，
// 后续往 Record 里追加的 trace_id 和 span_id 也会被迫落入子分组；自己维护栈可以让 trace_id/span_id 永远保持在 JSON 顶层。
type contextLogHandler struct {
	base   slog.Handler
	frames []groupFrame
}

func (h *contextLogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.base.Enabled(ctx, level)
}

// Handle 组装最终的 slog.Record：顶层先放入全局属性与 trace_id/span_id，再将当前日志字段由内向外折叠进各层分组。
func (h *contextLogHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)

	// 顶层预设字段（如 service）与链路关联字段（trace_id / span_id）始终放在 JSON 根对象。
	if len(h.frames[0].attrs) > 0 {
		out.AddAttrs(h.frames[0].attrs...)
	}
	if traceID := TraceIDFromContext(ctx); traceID != "" {
		out.AddAttrs(slog.String("trace_id", traceID))
	}
	if spanID := SpanIDFromContext(ctx); spanID != "" {
		out.AddAttrs(slog.String("span_id", spanID))
	}

	// 若从未调用过 WithGroup，直接透传本条日志的全部字段。
	if len(h.frames) == 1 {
		r.Attrs(func(a slog.Attr) bool {
			out.AddAttrs(a)
			return true
		})
		return h.base.Handle(ctx, out)
	}

	// 收集本条日志的叶子字段，从最内层分组逐层向外包装成嵌套的 slog.Group。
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

// WithAttrs 返回派生的新 Handler，将 attrs 追加到当前最内层分组（不可变拷贝，保证并发安全）。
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

// WithGroup 返回派生的新 Handler，在分组栈顶追加一层具名分组（同样保持原 Handler 不可变）。
func (h *contextLogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	frames := make([]groupFrame, len(h.frames)+1)
	copy(frames, h.frames)
	frames[len(frames)-1] = groupFrame{name: name}
	return &contextLogHandler{base: h.base, frames: frames}
}
