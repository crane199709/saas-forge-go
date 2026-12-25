package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/danielgtaylor/huma/v2"
)

const (
	// ProblemContentType is the RFC 9457 Problem Details media type.
	ProblemContentType = "application/problem+json; charset=utf-8"

	// DefaultLocale is the fallback language for localized user_tip lookup.
	DefaultLocale = "zh-CN"

	// Standard platform Error Codes (<domain>.<reason>).
	CodeSystemError         = "system.error"
	CodeSystemInternal      = "system.internal_error"
	CodeRequestBadRequest   = "request.bad_request"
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

// FieldError describes a single field-level validation failure in RFC 9457
// Problem Details responses.
type FieldError struct {
	Field   string `json:"field" doc:"Input field name that failed validation"`
	Code    string `json:"code" doc:"Dot-separated field error code"`
	UserTip string `json:"user_tip,omitempty" doc:"Localized user-facing validation message"`
}

// ProblemDetails implements the extended RFC 9457 error contract defined in
// ADR-0005. It also implements huma.StatusError and huma.ContentTypeFilter so
// huma generates the matching OpenAPI 3.1 schema and emits application/problem+json.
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

// Error implements the error interface.
func (p *ProblemDetails) Error() string {
	if p.Detail != "" {
		return p.Detail
	}
	return p.Code
}

// GetStatus implements huma.StatusError.
func (p *ProblemDetails) GetStatus() int {
	if p.Status == 0 {
		return http.StatusInternalServerError
	}
	return p.Status
}

// ContentType implements huma.ContentTypeFilter so huma serves application/problem+json.
func (p *ProblemDetails) ContentType(ct string) string {
	if ct == "application/json" || ct == "" {
		return "application/problem+json"
	}
	return ct
}

// Error represents a structured domain or transport error returned by handlers
// and middleware. It deliberately does NOT implement huma.StatusError so that
// huma routes it through NewErrorWithContext, enriching it with request locale
// (user_tip), trace_id, and instance before serializing ProblemDetails.
type Error struct {
	Status      int
	Code        string
	Detail      string
	Type        string
	FieldErrors []FieldError
	Headers     http.Header
	Cause       error
}

// NewError constructs a structured domain error with an HTTP status, a
// dot-separated Error Code (<domain>.<reason>), and a developer-facing detail.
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

// WithFieldErrors attaches field-level validation errors to e.
func (e *Error) WithFieldErrors(fields ...FieldError) *Error {
	e.FieldErrors = append(e.FieldErrors, fields...)
	return e
}

// WithCause attaches the underlying error cause for internal inspection.
func (e *Error) WithCause(cause error) *Error {
	e.Cause = cause
	return e
}

// WithRetryAfter sets the Retry-After response header in seconds.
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

// Error implements the error interface.
func (e *Error) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Detail)
	}
	return e.Code
}

// Unwrap exposes the underlying cause for errors.Is / errors.As.
func (e *Error) Unwrap() error {
	return e.Cause
}

// GetHeaders implements huma.HeadersError so huma copies headers such as
// Retry-After onto the error response.
func (e *Error) GetHeaders() http.Header {
	return e.Headers
}

// Catalog stores localized user_tip messages keyed by dot-separated Error Code
// and BCP-47 language tag.
type Catalog struct {
	mu       sync.RWMutex
	messages map[string]map[string]string
	fallback map[string]string
}

// NewCatalog creates an empty Catalog with default generic fallback messages.
func NewCatalog() *Catalog {
	return &Catalog{
		messages: make(map[string]map[string]string),
		fallback: map[string]string{
			"zh-CN": "请求处理失败，请稍后重试",
			"en":    "Request failed, please try again later",
		},
	}
}

// Register adds or updates localized tips for a dot-separated Error Code.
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

// Clone returns an independent deep copy of the catalog so services can extend
// DefaultCatalog without mutating shared state.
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

// Resolve looks up the localized user_tip for code using Accept-Language.
// Resolution order:
//  1. Preferred languages from Accept-Language (highest q first)
//  2. DefaultLocale ("zh-CN") for the given code
//  3. Generic safe fallback tip in the preferred supported language (defaulting to zh-CN)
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

var (
	defaultCatalogOnce sync.Once
	defaultCatalogInst *Catalog
)

// DefaultCatalog returns the built-in platform Error Code catalog with zh-CN
// and en messages. Call Clone() before registering service-specific codes.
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

// WithCatalog attaches a Catalog to ctx so huma error conversion and
// middleware helpers resolve service-specific Error Codes.
func WithCatalog(ctx context.Context, c *Catalog) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, catalogCtxKey{}, c)
}

// CatalogFrom returns the Catalog stored in ctx or DefaultCatalog().
func CatalogFrom(ctx context.Context) *Catalog {
	if ctx != nil {
		if c, ok := ctx.Value(catalogCtxKey{}).(*Catalog); ok && c != nil {
			return c
		}
	}
	return DefaultCatalog()
}

// WriteProblem writes an extended RFC 9457 Problem Details response directly
// from net/http middleware or chi handlers (outside huma operations).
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

	// Preserve pre-built *ProblemDetails when passed directly to WriteProblem.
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

	// Unwrap structured *rest.Error if present.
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

func cleanHumaLocation(loc string) string {
	loc = strings.TrimSpace(loc)
	for _, prefix := range []string{"body.", "query.", "path.", "header."} {
		if strings.HasPrefix(loc, prefix) {
			return strings.TrimPrefix(loc, prefix)
		}
	}
	return loc
}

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
	sort.SliceStable(prefs, func(i, j int) bool {
		if prefs[i].q == prefs[j].q {
			return prefs[i].order < prefs[j].order
		}
		return prefs[i].q > prefs[j].q
	})
	out := make([]string, 0, len(prefs))
	for _, p := range prefs {
		out = append(out, p.tag)
	}
	return out
}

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

// normalizeLocaleKey maps BCP-47 tags to a single canonical key so Register
// and Accept-Language lookup always match case-insensitively.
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
