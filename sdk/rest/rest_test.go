package rest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
)

// 以下结构体演示 huma 声明式 REST 接口的请求/响应定义方式（禁止复用数据库模型）。
type sampleItem struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

type listItemsInput struct {
	rest.PageQuery // 匿名嵌入标准分页参数，自动绑定 ?page=&page_size=
}

type listItemsOutput struct {
	Body rest.Page[sampleItem]
}

type createItemInput struct {
	Body struct {
		DisplayName string `json:"display_name" minLength:"3"`
		Email       string `json:"email" format:"email"`
	}
}

type createItemOutput struct {
	Body sampleItem
}

type deleteItemInput struct {
	ID string `path:"id"`
}

// newTestServer 构建用于测试的 chi + huma 路由，注册列表、创建（含多种错误分支）与删除接口。
func newTestServer(t *testing.T) (*chi.Mux, *rest.API) {
	t.Helper()

	// 先 Clone 默认词典再注册业务错误码，避免污染全局 DefaultCatalog。
	catalog := rest.DefaultCatalog().Clone()
	catalog.Register("demo.item_exists", map[string]string{
		"zh-CN": "该条目名称已存在",
		"en":    "An item with this name already exists",
	})
	catalog.Register("demo.zh_only", map[string]string{
		"zh-CN": "仅中文提示",
	})

	router := chi.NewRouter()
	api := rest.NewAPI(router, rest.APIConfig{
		Title:       "Demo Service API",
		Version:     "1.0.0",
		ServiceName: "demo-service",
		Catalog:     catalog,
	})

	huma.Register(api.Huma(), huma.Operation{
		OperationID: "list-items",
		Method:      http.MethodGet,
		Path:        "/demo/v1/items",
	}, func(_ context.Context, in *listItemsInput) (*listItemsOutput, error) {
		items := []sampleItem{{ID: "1", DisplayName: "Alpha"}}
		return &listItemsOutput{
			Body: rest.NewPage(items, in.Page, in.PageSize, 25),
		}, nil
	})

	huma.Register(api.Huma(), huma.Operation{
		OperationID:   "create-item",
		Method:        http.MethodPost,
		Path:          "/demo/v1/items",
		DefaultStatus: http.StatusCreated,
	}, func(_ context.Context, in *createItemInput) (*createItemOutput, error) {
		switch in.Body.DisplayName {
		case "dup":
			return nil, rest.NewError(http.StatusConflict, "demo.item_exists", "duplicate name: dup")
		case "zhonly":
			return nil, rest.NewError(http.StatusBadRequest, "demo.zh_only", "internal detail")
		case "unregistered":
			return nil, rest.NewError(http.StatusInternalServerError, "demo.secret_boom", "sql: sensitive panic info")
		}
		return &createItemOutput{
			Body: sampleItem{ID: "new-1", DisplayName: in.Body.DisplayName},
		}, nil
	})

	huma.Register(api.Huma(), huma.Operation{
		OperationID:   "delete-item",
		Method:        http.MethodDelete,
		Path:          "/demo/v1/items/{id}",
		DefaultStatus: http.StatusNoContent,
	}, func(_ context.Context, _ *deleteItemInput) (*struct{}, error) {
		return nil, nil
	})

	return router, api
}

// TestREST_ListPaginationAndDirectResourceJSONAnd204 验证正常响应契约：
// 列表直接返回 {items, page}（无外层信封、无 $schema 噪声），删除返回 204，且全部携带 X-Trace-Id。
func TestREST_ListPaginationAndDirectResourceJSONAnd204(t *testing.T) {
	router, _ := newTestServer(t)

	// 1. 列表接口直接返回 {items, page: {number, size, total, has_more}}，不包裹额外信封。
	req := httptest.NewRequest(http.MethodGet, "/demo/v1/items?page=1&page_size=10", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get(telemetry.TraceIDHeader) == "" {
		t.Error("missing X-Trace-Id on 200 response")
	}

	var listResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, hasEnvelope := listResp["data"]; hasEnvelope {
		t.Errorf("response must not wrap payload in envelope: %s", rec.Body.String())
	}
	if _, hasSchema := listResp["$schema"]; hasSchema {
		t.Errorf("response must not inject $schema noise: %s", rec.Body.String())
	}
	pageObj, ok := listResp["page"].(map[string]any)
	if !ok {
		t.Fatalf("expected page object, got: %#v", listResp["page"])
	}
	if pageObj["number"] != float64(1) || pageObj["size"] != float64(10) || pageObj["total"] != float64(25) || pageObj["has_more"] != true {
		t.Errorf("unexpected page metadata: %#v", pageObj)
	}

	// 2. 删除接口返回 204 No Content，且响应头仍须携带 X-Trace-Id。
	delReq := httptest.NewRequest(http.MethodDelete, "/demo/v1/items/1", nil)
	delRec := httptest.NewRecorder()
	router.ServeHTTP(delRec, delReq)

	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", delRec.Code)
	}
	if delRec.Header().Get(telemetry.TraceIDHeader) == "" {
		t.Error("missing X-Trace-Id on 204 response")
	}
}

// TestREST_ProblemDetailsAndI18nFallback 使用 Go 常见的「表驱动测试（Table-Driven Tests）」
// 验证不同 Accept-Language 下的错误文案匹配、缺语言回退与未注册错误码的安全兜底。
func TestREST_ProblemDetailsAndI18nFallback(t *testing.T) {
	router, _ := newTestServer(t)

	cases := []struct {
		name        string
		body        string
		acceptLang  string
		wantStatus  int
		wantCode    string
		wantUserTip string
		forbidInTip string
	}{
		{
			name:        "English registered tip",
			body:        `{"display_name":"dup","email":"a@example.com"}`,
			acceptLang:  "en-US,en;q=0.9,zh-CN;q=0.8",
			wantStatus:  http.StatusConflict,
			wantCode:    "demo.item_exists",
			wantUserTip: "An item with this name already exists",
		},
		{
			name:        "Chinese registered tip",
			body:        `{"display_name":"dup","email":"a@example.com"}`,
			acceptLang:  "zh-CN,zh;q=0.9",
			wantStatus:  http.StatusConflict,
			wantCode:    "demo.item_exists",
			wantUserTip: "该条目名称已存在",
		},
		{
			name:        "Missing English falls back to zh-CN",
			body:        `{"display_name":"zhonly","email":"a@example.com"}`,
			acceptLang:  "en-US",
			wantStatus:  http.StatusBadRequest,
			wantCode:    "demo.zh_only",
			wantUserTip: "仅中文提示",
		},
		{
			name:        "Unregistered code falls back to generic safe tip without leaking detail",
			body:        `{"display_name":"unregistered","email":"a@example.com"}`,
			acceptLang:  "en",
			wantStatus:  http.StatusInternalServerError,
			wantCode:    "demo.secret_boom",
			wantUserTip: "Request failed, please try again later",
			forbidInTip: "sensitive panic info",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/demo/v1/items", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			if tc.acceptLang != "" {
				req.Header.Set("Accept-Language", tc.acceptLang)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
				t.Errorf("Content-Type = %q, want application/problem+json", ct)
			}

			var prob rest.ProblemDetails
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("invalid ProblemDetails JSON: %v", err)
			}
			if prob.Code != tc.wantCode {
				t.Errorf("code = %q, want %q", prob.Code, tc.wantCode)
			}
			if prob.UserTip != tc.wantUserTip {
				t.Errorf("user_tip = %q, want %q", prob.UserTip, tc.wantUserTip)
			}
			if tc.forbidInTip != "" && strings.Contains(prob.UserTip, tc.forbidInTip) {
				t.Errorf("user_tip leaked internal detail: %q", prob.UserTip)
			}
			headerTrace := rec.Header().Get(telemetry.TraceIDHeader)
			if headerTrace == "" || prob.TraceID != headerTrace {
				t.Errorf("trace_id mismatch: body=%q header=%q", prob.TraceID, headerTrace)
			}
		})
	}
}

// TestREST_ValidationErrorsMapToProblemFieldErrors 验证 huma 请求体字段校验失败时，
// 会自动映射为 422 Problem Details 并在 errors 数组中列出具体字段名。
func TestREST_ValidationErrorsMapToProblemFieldErrors(t *testing.T) {
	router, _ := newTestServer(t)

	req := httptest.NewRequest(http.MethodPost, "/demo/v1/items", bytes.NewBufferString(`{"display_name":"a","email":"not-an-email"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Language", "zh-CN")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Errorf("Content-Type = %q, want application/problem+json", ct)
	}

	var prob rest.ProblemDetails
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("invalid ProblemDetails JSON: %v", err)
	}
	if prob.Code != "validation.failed" {
		t.Errorf("code = %q, want validation.failed", prob.Code)
	}
	if prob.UserTip == "" {
		t.Error("expected non-empty localized user_tip")
	}
	if len(prob.Errors) < 2 {
		t.Fatalf("expected at least 2 field errors, got %#v", prob.Errors)
	}
	seenFields := map[string]bool{}
	for _, fe := range prob.Errors {
		seenFields[fe.Field] = true
		if fe.Code == "" {
			t.Errorf("field error %+v missing code", fe)
		}
	}
	if !seenFields["display_name"] || !seenFields["email"] {
		t.Errorf("expected field errors for display_name and email, got %#v", prob.Errors)
	}
}

// TestREST_ExportsStandardOpenAPI31Spec 验证 OpenAPI 3.1 规范导出、在线 /openapi.json 端点与 404 Problem Details 响应。
func TestREST_ExportsStandardOpenAPI31Spec(t *testing.T) {
	router, api := newTestServer(t)

	specBytes, err := api.OpenAPIJSON()
	if err != nil {
		t.Fatalf("OpenAPIJSON failed: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(specBytes, &doc); err != nil {
		t.Fatalf("invalid OpenAPI JSON: %v", err)
	}
	if doc["openapi"] != "3.1.0" {
		t.Errorf("openapi version = %v, want 3.1.0", doc["openapi"])
	}
	paths, ok := doc["paths"].(map[string]any)
	if !ok || paths["/demo/v1/items"] == nil {
		t.Errorf("expected /demo/v1/items in OpenAPI paths, got %#v", doc["paths"])
	}

	// 同时验证在线 /openapi.json 端点能正常提供文档。
	req := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /openapi.json status = %d, want 200", rec.Code)
	}

	// 验证未匹配到的未知路由会返回标准 404 RFC 9457 Problem Details 并携带 X-Trace-Id。
	notFoundReq := httptest.NewRequest(http.MethodGet, "/demo/v1/does-not-exist", nil)
	notFoundReq.Header.Set("Accept-Language", "en")
	notFoundRec := httptest.NewRecorder()
	router.ServeHTTP(notFoundRec, notFoundReq)
	if notFoundRec.Code != http.StatusNotFound {
		t.Fatalf("404 status = %d, want 404", notFoundRec.Code)
	}
	if notFoundRec.Header().Get(telemetry.TraceIDHeader) == "" {
		t.Error("missing X-Trace-Id on 404 response")
	}
	var nfProb rest.ProblemDetails
	if err := json.Unmarshal(notFoundRec.Body.Bytes(), &nfProb); err != nil {
		t.Fatalf("invalid 404 ProblemDetails: %v", err)
	}
	if nfProb.Code != rest.CodeResourceNotFound {
		t.Errorf("404 code = %q, want %q", nfProb.Code, rest.CodeResourceNotFound)
	}
}

// TestREST_PanicRecoveryAndWriteProblemEdgeCasesAndLocaleCaseInsensitive 验证边界场景：
// 1. WriteProblem 在 r/catalog 为 nil 时不 panic 并保留预构造的 *ProblemDetails；
// 2. 自定义语言标签大小写不敏感匹配与非法 q=NaN 防护；
// 3. Handler panic 会被安全恢复为 500 Problem Details 且不泄露 panic 原值。
func TestREST_PanicRecoveryAndWriteProblemEdgeCasesAndLocaleCaseInsensitive(t *testing.T) {
	// 1. WriteProblem 在 r == nil 且 catalog == nil 时不应 panic，且应保留传入的 *ProblemDetails 字段。
	recNil := httptest.NewRecorder()
	rest.WriteProblem(recNil, nil, nil, &rest.ProblemDetails{
		Status: http.StatusTeapot,
		Code:   "demo.teapot",
		Detail: "short and stout",
	})
	if recNil.Code != http.StatusTeapot {
		t.Fatalf("WriteProblem(nil req) status = %d, want 418", recNil.Code)
	}
	var pNil rest.ProblemDetails
	if err := json.Unmarshal(recNil.Body.Bytes(), &pNil); err != nil {
		t.Fatalf("invalid ProblemDetails JSON: %v", err)
	}
	if pNil.Code != "demo.teapot" || pNil.UserTip == "" {
		t.Errorf("unexpected ProblemDetails: %+v", pNil)
	}

	// 2. 大小写不敏感的自定义语言匹配，以及对非法权重 q=NaN 的容错处理。
	cat := rest.DefaultCatalog().Clone()
	cat.Register("demo.tw", map[string]string{
		"zh-TW": "繁體中文提示",
		"zh-CN": "简体中文提示",
	})
	if got := cat.Resolve("demo.tw", "fr;q=NaN, zh-tw;q=0.8"); got != "繁體中文提示" {
		t.Errorf("Resolve(zh-tw) = %q, want 繁體中文提示", got)
	}

	// 3. Handler 内部发生 panic 时会被中间件转为 500 application/problem+json 且携带 X-Trace-Id，不泄露 panic 原文。
	router := chi.NewRouter()
	_ = rest.NewAPI(router, rest.APIConfig{
		Title:       "Panic Test API",
		Version:     "1.0.0",
		ServiceName: "panic-test",
	})
	router.Get("/demo/v1/boom", func(_ http.ResponseWriter, _ *http.Request) {
		panic("secret-internal-panic-value")
	})

	req := httptest.NewRequest(http.MethodGet, "/demo/v1/boom", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Errorf("panic Content-Type = %q, want application/problem+json", ct)
	}
	if rec.Header().Get(telemetry.TraceIDHeader) == "" {
		t.Error("missing X-Trace-Id on panic response")
	}
	if strings.Contains(rec.Body.String(), "secret-internal-panic-value") {
		t.Errorf("panic response leaked panic value: %s", rec.Body.String())
	}
}

// TestRecoverMiddleware_RepanicsAbortHandler 验证共享的 RecoverMiddleware 不会吞掉
// net/http 用来静默中断连接的哨兵 panic（http.ErrAbortHandler）。
func TestRecoverMiddleware_RepanicsAbortHandler(t *testing.T) {
	handler := rest.RecoverMiddleware(nil, nil)(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		panic(http.ErrAbortHandler)
	}))

	defer func() {
		rec := recover()
		if err, ok := rec.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
			t.Fatalf("expected http.ErrAbortHandler to be re-panicked, got %v", rec)
		}
	}()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/abort", nil))
}
