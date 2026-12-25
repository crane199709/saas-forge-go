package rest

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/danielgtaylor/huma/v2"
)

const (
	// ProblemContentType 是 RFC 9457 Problem Details 标准响应媒体类型。
	ProblemContentType = "application/problem+json; charset=utf-8"

	// DefaultLocale 是查询国际化 user_tip 时的兜底语言。
	DefaultLocale = "zh-CN"

	// 平台预置的标准错误码（Error Code），遵循「<领域>.<原因>」点分命名规范。
	CodeSystemError                = "system.error"
	CodeSystemInternal             = "system.internal_error"
	CodeSystemUnavailable          = "system.unavailable"
	CodeGatewayUpstreamUnavailable = "gateway.upstream_unavailable"
	CodeRequestBadRequest          = "request.bad_request"
	CodeRequestMethod       = "request.method_not_allowed"
	CodeRequestUnsupported  = "request.unsupported_media_type"
	CodeValidationFailed    = "validation.failed"
	CodeValidationInvalid   = "validation.invalid"
	CodeAuthUnauthenticated = "auth.unauthenticated"
	CodeAuthInvalidToken    = "auth.invalid_token"
	CodeAuthExpiredToken    = "auth.expired_token"
	CodeAuthRealmMismatch   = "auth.realm_mismatch"
	CodeAuthForbidden       = "auth.forbidden"
	CodeResourceNotFound    = "resource.not_found"
	CodeResourceConflict    = "resource.conflict"
	CodeRateLimitExceeded   = "rate_limit.exceeded"
)

// FieldError 描述 RFC 9457 Problem Details 响应中的单字段参数校验错误。
type FieldError struct {
	Field   string `json:"field" doc:"Input field name that failed validation"`
	Code    string `json:"code" doc:"Dot-separated field error code"`
	UserTip string `json:"user_tip,omitempty" doc:"Localized user-facing validation message"`
}

// ProblemDetails 实现 ADR-0005 定义的扩展 RFC 9457 错误响应契约。
// 同时通过实现 Error()、GetStatus() 与 ContentType() 三个方法，满足标准 error、huma.StatusError
// 和 huma.ContentTypeFilter 接口，使 huma 能自动生成对应的 OpenAPI 3.1 Schema 并以 application/problem+json 输出。
type ProblemDetails struct {
	Type     string       `json:"type,omitempty" doc:"URI reference identifying the problem type"`
	Title    string       `json:"title,omitempty" doc:"Short human-readable summary of the problem"`
	Status   int          `json:"status,omitempty" doc:"HTTP status code"`
	Detail   string       `json:"detail,omitempty" doc:"Developer-facing explanation of this error occurrence"`
	Instance string       `json:"instance,omitempty" doc:"Request path identifying this error occurrence"`
	Code     string       `json:"code" doc:"Dot-separated Forge Error Code (<domain>.<reason>)"`
	UserTip  string       `json:"user_tip,omitempty" doc:"Localized message safe for end-user display"`
	TraceID  string       `json:"trace_id,omitempty" doc:"Request trace identifier matching X-Trace-Id"`
	Errors   []FieldError `json:"errors,omitempty" doc:"Per-field validation error details"`
}

// Error 实现 Go 内置 error 接口。
func (p *ProblemDetails) Error() string {
	if p.Detail != "" {
		return p.Detail
	}
	return p.Code
}

// GetStatus 实现 huma.StatusError 接口，告知框架该错误对应的 HTTP 状态码。
func (p *ProblemDetails) GetStatus() int {
	if p.Status == 0 {
		return http.StatusInternalServerError
	}
	return p.Status
}

// ContentType 实现 huma.ContentTypeFilter 接口，把默认的 application/json 替换为 application/problem+json。
func (p *ProblemDetails) ContentType(ct string) string {
	if ct == "application/json" || ct == "" {
		return "application/problem+json"
	}
	return ct
}

// Error 表示业务 handler 或中间件返回的结构化领域/传输错误。
// 关键设计：它刻意「不」实现 huma.StatusError 接口。
// 这样 huma 捕获到 *rest.Error 时不会直接原样序列化，而是先交给 ensureHumaErrorBridge 注册的
// NewErrorWithContext 钩子，结合请求的 Accept-Language、trace_id 和路径补充国际化 user_tip 后再输出 ProblemDetails。
type Error struct {
	Status      int          // HTTP 状态码（4xx/5xx）
	Code        string       // 点分错误码（<领域>.<原因>）
	Detail      string       // 面向开发者的排查说明（不会直接作为面向用户的 user_tip 暴露）
	Type        string       // 可选的 RFC 9457 type URI
	FieldErrors []FieldError // 字段级校验失败明细
	Headers     http.Header  // 需要附加到错误响应上的额外响应头（如 Retry-After）
	Cause       error        // 底层原始错误（仅供服务端内部错误链排查，不对外序列化）
}

// NewError 构造一个结构化业务错误，指定 HTTP 状态码、点分错误码（<领域>.<原因>）与开发者说明。
func NewError(status int, code, detail string) *Error {
	if status < 400 || status > 599 {
		status = http.StatusInternalServerError
	}
	if strings.TrimSpace(code) == "" {
		code = defaultCodeForStatus(status)
	}
	return &Error{
		Status: status,
		Code:   strings.TrimSpace(code),
		Detail: detail,
	}
}

// WithFieldErrors 向错误对象追加字段级校验错误列表（链式调用）。
func (e *Error) WithFieldErrors(fields ...FieldError) *Error {
	e.FieldErrors = append(e.FieldErrors, fields...)
	return e
}

// WithCause 关联底层原始错误，便于通过 errors.Is / errors.As 排查根因（链式调用）。
func (e *Error) WithCause(cause error) *Error {
	e.Cause = cause
	return e
}

// WithRetryAfter 为错误响应设置 Retry-After 响应头（单位：秒，常用于 429 限流场景）。
func (e *Error) WithRetryAfter(seconds int) *Error {
	if seconds < 0 {
		seconds = 0
	}
	if e.Headers == nil {
		e.Headers = make(http.Header)
	}
	e.Headers.Set("Retry-After", strconv.Itoa(seconds))
	return e
}

// Error 实现 Go 内置 error 接口。
func (e *Error) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Detail)
	}
	return e.Code
}

// Unwrap 暴露底层错误 Cause，使标准库 errors.Is 与 errors.As 能够沿着错误链向下匹配。
func (e *Error) Unwrap() error {
	return e.Cause
}

// GetHeaders 实现 huma.HeadersError 接口，使 huma 在写出错误响应时自动拷贝 Retry-After 等自定义响应头。
func (e *Error) GetHeaders() http.Header {
	return e.Headers
}

// Catalog 维护「点分错误码 -> 语言标签 -> 用户可读提示文案（user_tip）」的线程安全词典。
type Catalog struct {
	mu       sync.RWMutex
	messages map[string]map[string]string
	fallback map[string]string
}

// NewCatalog 创建一个空的错误码词典，并预置通用的中英文安全兜底文案。
func NewCatalog() *Catalog {
	return &Catalog{
		messages: make(map[string]map[string]string),
		fallback: map[string]string{
			"zh-CN": "请求处理失败，请稍后重试",
			"en":    "Request failed, please try again later",
		},
	}
}

// Register 为指定的点分错误码新增或更新多语言提示文案。
func (c *Catalog) Register(code string, tips map[string]string) {
	code = strings.TrimSpace(code)
	if code == "" || len(tips) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	dst, ok := c.messages[code]
	if !ok {
		dst = make(map[string]string, len(tips))
		c.messages[code] = dst
	}
	for lang, tip := range tips {
		if norm := normalizeLocaleKey(lang); norm != "" && strings.TrimSpace(tip) != "" {
			dst[norm] = tip
		}
	}
}

// Clone 返回当前词典的独立深拷贝。
// 各业务服务应先调用 DefaultCatalog().Clone() 再注册自己的业务错误码，避免污染全局共享词典。
func (c *Catalog) Clone() *Catalog {
	c.mu.RLock()
	defer c.mu.RUnlock()

	cp := &Catalog{
		messages: make(map[string]map[string]string, len(c.messages)),
		fallback: make(map[string]string, len(c.fallback)),
	}
	for code, langs := range c.messages {
		m := make(map[string]string, len(langs))
		for k, v := range langs {
			m[k] = v
		}
		cp.messages[code] = m
	}
	for k, v := range c.fallback {
		cp.fallback[k] = v
	}
	return cp
}

// Resolve 根据请求头 Accept-Language 为错误码查找最匹配的本地化 user_tip。
// 查找回退顺序：
//  1. 按 Accept-Language 中的权重 q 从高到低依次查找该错误码对应的文案；
//  2. 回退到该错误码的默认语言（zh-CN）；
//  3. 若错误码未注册，按请求偏好语言返回通用安全兜底文案（最终回退至 zh-CN），绝不泄露内部错误细节。
func (c *Catalog) Resolve(code, acceptLanguage string) string {
	prefs := parseAcceptLanguage(acceptLanguage)

	c.mu.RLock()
	defer c.mu.RUnlock()

	if langs, ok := c.messages[code]; ok {
		for _, pref := range prefs {
			if tip, found := lookupLocale(langs, pref); found {
				return tip
			}
		}
		if tip, found := langs[DefaultLocale]; found {
			return tip
		}
	}

	for _, pref := range prefs {
		if tip, found := lookupLocale(c.fallback, pref); found {
			return tip
		}
	}
	return c.fallback[DefaultLocale]
}

// 使用 sync.Once 懒加载全局默认词典单例，既线程安全又避免在 init() 中做重初始化。
var (
	defaultCatalogOnce sync.Once
	defaultCatalogInst *Catalog
)

// DefaultCatalog 返回平台内置的标准错误码词典（含 zh-CN 与 en 文案）。
// 如需扩展业务服务专属错误码，请先调用 Clone()。
func DefaultCatalog() *Catalog {
	defaultCatalogOnce.Do(func() {
		c := NewCatalog()
		c.Register(CodeSystemError, map[string]string{
			"zh-CN": "请求处理失败，请稍后重试",
			"en":    "Request failed, please try again later",
		})
		c.Register(CodeSystemInternal, map[string]string{
			"zh-CN": "服务暂时不可用，请稍后重试",
			"en":    "Service is temporarily unavailable, please try again later",
		})
		c.Register(CodeSystemUnavailable, map[string]string{
			"zh-CN": "服务暂时不可用，请稍后重试",
			"en":    "Service is temporarily unavailable, please try again later",
		})
		c.Register(CodeGatewayUpstreamUnavailable, map[string]string{
			"zh-CN": "上游服务暂时不可用，请稍后重试",
			"en":    "Upstream service is temporarily unavailable, please try again later",
		})
		c.Register(CodeRequestBadRequest, map[string]string{
			"zh-CN": "请求格式不正确，请检查后重试",
			"en":    "The request is malformed, please check and try again",
		})
		c.Register(CodeRequestMethod, map[string]string{
			"zh-CN": "当前接口不支持该请求方式",
			"en":    "HTTP method is not allowed for this endpoint",
		})
		c.Register(CodeRequestUnsupported, map[string]string{
			"zh-CN": "不支持的请求内容格式",
			"en":    "Unsupported media type",
		})
		c.Register(CodeValidationFailed, map[string]string{
			"zh-CN": "提交的数据校验未通过，请检查标红字段",
			"en":    "Validation failed, please check the highlighted fields",
		})
		c.Register(CodeValidationInvalid, map[string]string{
			"zh-CN": "字段格式或取值不符合要求",
			"en":    "Invalid field value",
		})
		c.Register(CodeAuthUnauthenticated, map[string]string{
			"zh-CN": "请先登录后再继续操作",
			"en":    "Authentication is required",
		})
		c.Register(CodeAuthInvalidToken, map[string]string{
			"zh-CN": "登录凭证无效，请重新登录",
			"en":    "Invalid authentication token, please sign in again",
		})
		c.Register(CodeAuthExpiredToken, map[string]string{
			"zh-CN": "登录已过期，请重新登录",
			"en":    "Your session has expired, please sign in again",
		})
		c.Register(CodeAuthRealmMismatch, map[string]string{
			"zh-CN": "当前身份无权访问该域接口",
			"en":    "Your account realm cannot access this endpoint",
		})
		c.Register(CodeAuthForbidden, map[string]string{
			"zh-CN": "没有权限执行该操作",
			"en":    "You do not have permission to perform this action",
		})
		c.Register(CodeResourceNotFound, map[string]string{
			"zh-CN": "请求的资源不存在或已被删除",
			"en":    "The requested resource was not found",
		})
		c.Register(CodeResourceConflict, map[string]string{
			"zh-CN": "资源状态冲突，请刷新后重试",
			"en":    "Resource conflict, please refresh and try again",
		})
		c.Register(CodeRateLimitExceeded, map[string]string{
			"zh-CN": "请求过于频繁，请稍后再试",
			"en":    "Too many requests, please try again later",
		})
		defaultCatalogInst = c
	})
	return defaultCatalogInst
}

type catalogCtxKey struct{}

// WithCatalog 将服务级 Catalog 绑定到 ctx，使 huma 错误桥接和中间件能够解析该服务的自定义错误码。
func WithCatalog(ctx context.Context, c *Catalog) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, catalogCtxKey{}, c)
}

// CatalogFrom 从 ctx 提取错误码词典；若未绑定则回退到 DefaultCatalog()。
func CatalogFrom(ctx context.Context) *Catalog {
	if ctx != nil {
		if c, ok := ctx.Value(catalogCtxKey{}).(*Catalog); ok && c != nil {
			return c
		}
	}
	return DefaultCatalog()
}

// WriteProblem 在普通 net/http 中间件或原生 chi handler（非 huma 注册的操作）中直接输出
// 扩展 RFC 9457 Problem Details 响应，并自动补齐自定义响应头、X-Trace-Id 与 Content-Type。
func WriteProblem(w http.ResponseWriter, r *http.Request, catalog *Catalog, err error) {
	acceptLang := ""
	instance := ""
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
		acceptLang = r.Header.Get("Accept-Language")
		if r.URL != nil {
			instance = r.URL.Path
		}
	}
	if catalog == nil {
		catalog = CatalogFrom(ctx)
	}

	// 若错误实现了 huma.HeadersError（如 *rest.Error 携带 Retry-After），将其响应头复制到 HTTP 响应中。
	var headers http.Header
	if he, ok := errors.AsType[huma.HeadersError](err); ok {
		headers = he.GetHeaders()
	}
	for k, vals := range headers {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}

	problem := buildProblem(ctx, catalog, acceptLang, instance, http.StatusInternalServerError, "", err)
	if problem.TraceID != "" && w.Header().Get(telemetry.TraceIDHeader) == "" {
		w.Header().Set(telemetry.TraceIDHeader, problem.TraceID)
	}
	w.Header().Set("Content-Type", ProblemContentType)
	w.WriteHeader(problem.GetStatus())
	_ = json.NewEncoder(w).Encode(problem)
}

// buildProblem 是核心错误转换函数，按优先级依次识别：
// 1. 已构造好的 *ProblemDetails（补全缺失的 trace_id、user_tip 等元数据）；
// 2. 业务层返回的 *rest.Error（转换为对应状态码与国际化 user_tip）；
// 3. 普通错误或 huma 参数校验错误（提取字段级 ErrorDetailer 列表并映射默认错误码）。
func buildProblem(
	ctx context.Context,
	catalog *Catalog,
	acceptLang, instance string,
	status int,
	msg string,
	errs ...error,
) *ProblemDetails {
	if catalog == nil {
		catalog = DefaultCatalog()
	}
	traceID := telemetry.TraceIDFromContext(ctx)

	// 若调用方直接传入了预构造的 *ProblemDetails，复制一份并补全未填写的字段，避免修改入参指针。
	for _, err := range errs {
		var existing *ProblemDetails
		if errors.As(err, &existing) && existing != nil {
			cp := *existing
			if cp.Status == 0 {
				cp.Status = status
			}
			if cp.Status == 0 {
				cp.Status = http.StatusInternalServerError
			}
			if cp.Title == "" {
				cp.Title = http.StatusText(cp.Status)
			}
			if cp.Code == "" {
				cp.Code = defaultCodeForStatus(cp.Status)
			}
			if cp.Instance == "" {
				cp.Instance = instance
			}
			if cp.TraceID == "" {
				cp.TraceID = traceID
			}
			if cp.UserTip == "" {
				cp.UserTip = catalog.Resolve(cp.Code, acceptLang)
			}
			cp.Errors = localizeFieldErrors(cp.Errors, catalog, acceptLang)
			return &cp
		}
	}

	// 若错误链中包含结构化的 *rest.Error，提取其业务状态码、错误码与字段明细。
	for _, err := range errs {
		var re *Error
		if errors.As(err, &re) {
			fields := localizeFieldErrors(re.FieldErrors, catalog, acceptLang)
			return &ProblemDetails{
				Type:     re.Type,
				Title:    http.StatusText(re.Status),
				Status:   re.Status,
				Detail:   re.Detail,
				Instance: instance,
				Code:     re.Code,
				UserTip:  catalog.Resolve(re.Code, acceptLang),
				TraceID:  traceID,
				Errors:   fields,
			}
		}
	}

	if status == 0 {
		status = http.StatusInternalServerError
	}
	code := defaultCodeForStatus(status)
	fieldErrors := extractHumaFieldErrors(errs, catalog, acceptLang)

	detail := msg
	if status >= http.StatusInternalServerError && detail == "" {
		detail = "internal server error"
	}

	return &ProblemDetails{
		Title:    http.StatusText(status),
		Status:   status,
		Detail:   detail,
		Instance: instance,
		Code:     code,
		UserTip:  catalog.Resolve(code, acceptLang),
		TraceID:  traceID,
		Errors:   fieldErrors,
	}
}

// localizeFieldErrors 为每条字段校验错误补全默认错误码与国际化提示文案。
func localizeFieldErrors(in []FieldError, catalog *Catalog, acceptLang string) []FieldError {
	if len(in) == 0 {
		return nil
	}
	out := make([]FieldError, len(in))
	for i, fe := range in {
		out[i] = fe
		if out[i].Code == "" {
			out[i].Code = CodeValidationInvalid
		}
		if out[i].UserTip == "" {
			out[i].UserTip = catalog.Resolve(out[i].Code, acceptLang)
		}
	}
	return out
}

// extractHumaFieldErrors 从 huma 校验产生的错误切片中提取所有实现了 huma.ErrorDetailer 的字段错误。
func extractHumaFieldErrors(errs []error, catalog *Catalog, acceptLang string) []FieldError {
	var fields []FieldError
	for _, err := range errs {
		if err == nil {
			continue
		}
		var detailer huma.ErrorDetailer
		if errors.As(err, &detailer) {
			d := detailer.ErrorDetail()
			if d == nil {
				continue
			}
			field := cleanHumaLocation(d.Location)
			if field == "" {
				continue
			}
			fields = append(fields, FieldError{
				Field:   field,
				Code:    CodeValidationInvalid,
				UserTip: catalog.Resolve(CodeValidationInvalid, acceptLang),
			})
		}
	}
	return fields
}

// cleanHumaLocation 去除 huma 校验位置中的请求来源前缀（如 "body.email" -> "email"），方便前端直接高亮表单字段。
func cleanHumaLocation(loc string) string {
	loc = strings.TrimSpace(loc)
	for _, prefix := range []string{"body.", "query.", "path.", "header."} {
		if strings.HasPrefix(loc, prefix) {
			return strings.TrimPrefix(loc, prefix)
		}
	}
	return loc
}

// defaultCodeForStatus 在未显式指定业务错误码时，根据 HTTP 状态码映射到平台标准错误码。
func defaultCodeForStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return CodeRequestBadRequest
	case http.StatusUnauthorized:
		return CodeAuthUnauthenticated
	case http.StatusForbidden:
		return CodeAuthForbidden
	case http.StatusNotFound:
		return CodeResourceNotFound
	case http.StatusMethodNotAllowed:
		return CodeRequestMethod
	case http.StatusConflict:
		return CodeResourceConflict
	case http.StatusUnsupportedMediaType:
		return CodeRequestUnsupported
	case http.StatusUnprocessableEntity:
		return CodeValidationFailed
	case http.StatusTooManyRequests:
		return CodeRateLimitExceeded
	case http.StatusBadGateway:
		return CodeGatewayUpstreamUnavailable
	case http.StatusServiceUnavailable:
		return CodeSystemUnavailable
	default:
		if status >= http.StatusInternalServerError {
			return CodeSystemInternal
		}
		return CodeSystemError
	}
}

type langPref struct {
	tag   string
	q     float64
	order int
}

// parseAcceptLanguage 解析 HTTP Accept-Language 请求头（如 "en-US,en;q=0.9,zh-CN;q=0.8"），
// 过滤非法权重（如 NaN/Inf/<=0）与通配符，并按权重 q 降序（权重相同时保持原先后顺序）返回语言标签列表。
func parseAcceptLanguage(header string) []string {
	if strings.TrimSpace(header) == "" {
		return nil
	}
	parts := strings.Split(header, ",")
	prefs := make([]langPref, 0, len(parts))
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		tag := part
		q := 1.0
		if semi := strings.IndexByte(part, ';'); semi >= 0 {
			tag = strings.TrimSpace(part[:semi])
			params := strings.Split(part[semi+1:], ";")
			for _, p := range params {
				p = strings.TrimSpace(p)
				if strings.HasPrefix(strings.ToLower(p), "q=") {
					if parsed, err := strconv.ParseFloat(strings.TrimSpace(p[2:]), 64); err == nil {
						q = parsed
					}
				}
			}
		}
		if tag == "" || tag == "*" || math.IsNaN(q) || math.IsInf(q, 0) || q <= 0 {
			continue
		}
		prefs = append(prefs, langPref{tag: tag, q: q, order: i})
	}
	slices.SortStableFunc(prefs, func(a, b langPref) int {
		if c := cmp.Compare(b.q, a.q); c != 0 {
			return c
		}
		return cmp.Compare(a.order, b.order)
	})
	out := make([]string, 0, len(prefs))
	for _, p := range prefs {
		out = append(out, p.tag)
	}
	return out
}

// lookupLocale 在语言映射表中查找文案：先尝试完整匹配（如 zh-tw），再回退到主语言前缀（如 zh）。
func lookupLocale(m map[string]string, rawTag string) (string, bool) {
	if norm := normalizeLocaleKey(rawTag); norm != "" {
		if tip, ok := m[norm]; ok {
			return tip, true
		}
		if idx := strings.IndexByte(norm, '-'); idx > 0 {
			if tip, ok := m[normalizeLocaleKey(norm[:idx])]; ok {
				return tip, true
			}
		}
	}
	return "", false
}

// normalizeLocaleKey 将各种大小写或下划线写法的 BCP-47 语言标签统一映射为规范键，
// 确保 Register 写入与 Accept-Language 查找始终大小写无关且简体中文/英语变体能正确归并。
func normalizeLocaleKey(tag string) string {
	lower := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tag, "_", "-")))
	if lower == "" {
		return ""
	}
	switch {
	case lower == "zh" || lower == "zh-cn" || lower == "zh-sg" || strings.HasPrefix(lower, "zh-hans"):
		return DefaultLocale
	case lower == "en" || strings.HasPrefix(lower, "en-"):
		return "en"
	default:
		return lower
	}
}
