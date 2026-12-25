package gateway_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	sdkcfg "github.com/crane199709/saas-forge-go/sdk/config"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/crane199709/saas-forge-go/services/forge-gateway/internal/gateway"
)

func TestLoadConfigFailFastAndEnvOverride(t *testing.T) {
	// 缺少必填的环境相关地址（监听地址、Redis、双 Realm Issuer/JWKS）时必须启动失败。
	if _, _, err := gateway.LoadConfig(sdkcfg.WithEnvLookup(func(string) (string, bool) { return "", false })); err == nil {
		t.Fatalf("expected LoadConfig to fail when required fields are missing")
	}

	dir := t.TempDir()
	routesFile := filepath.Join(dir, "routes.yaml")
	routesYAML := `
services:
  - prefix: /iam
    upstream: http://forge-core:8101
    realm: tenant
    anonymous_paths:
      - methods: [POST]
        path: /iam/v1/auth/login
      - methods: [GET]
        path: /iam/.well-known/**
  - prefix: /platform
    upstream: http://forge-core:8101
    realm: platform
`
	if err := os.WriteFile(routesFile, []byte(routesYAML), 0o600); err != nil {
		t.Fatalf("write routes file: %v", err)
	}

	env := map[string]string{
		"FORGE_GATEWAY_LISTEN_ADDR":             ":18080",
		"FORGE_GATEWAY_ROUTES_FILE":             routesFile,
		"FORGE_REDIS_ADDR":                      "redis:6379",
		"FORGE_AUTH_TENANT_ISSUER":              "https://auth.example.com/iam",
		"FORGE_AUTH_TENANT_JWKS_URL":            "http://forge-core:8101/oauth2/jwks",
		"FORGE_AUTH_PLATFORM_ISSUER":            "https://auth.example.com/platform",
		"FORGE_AUTH_PLATFORM_JWKS_URL":          "http://forge-core:8101/platform/oauth2/jwks",
		"FORGE_GATEWAY_RATELIMIT_DEFAULT_LIMIT": "50",
	}

	cfg, routes, err := gateway.LoadConfig(sdkcfg.WithEnvLookup(func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}))
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.Server.ListenAddr != ":18080" {
		t.Errorf("ListenAddr = %q, want :18080", cfg.Server.ListenAddr)
	}
	if cfg.Redis.Addr != "redis:6379" {
		t.Errorf("Redis.Addr = %q, want redis:6379", cfg.Redis.Addr)
	}
	if cfg.RateLimit.DefaultLimit != 50 {
		t.Errorf("DefaultLimit = %d, want 50", cfg.RateLimit.DefaultLimit)
	}
	if len(routes.Services) != 2 {
		t.Fatalf("expected 2 service routes, got %d", len(routes.Services))
	}
	if routes.Services[0].Prefix != "/iam" || routes.Services[0].Realm != authctx.RealmTenant {
		t.Errorf("unexpected first service route: %+v", routes.Services[0])
	}

	// 验证声明式路由校验会拒绝路径穿越到 /internal/** 以及 /internal/ops/** 的匿名白名单配置。
	for _, badPath := range []string{"/iam/internal/v1/ops", "/iam/internal/ops/tasks", "/iam/v1/../internal/v1/ops"} {
		bad := gateway.RoutesConfig{
			Services: []gateway.ServiceRoute{
				{
					Prefix:   "/iam",
					Upstream: "http://forge-core:8101",
					Realm:    authctx.RealmTenant,
					AnonymousPaths: []gateway.AnonymousRule{
						{Methods: []string{"GET"}, Path: badPath},
					},
				},
			},
		}
		if err := bad.Validate(); err == nil {
			t.Errorf("expected Validate to reject internal anonymous path %q", badPath)
		}
	}

	// 验证仓库提供的示例配置与路由清单可直接被 LoadConfig 解析并通过全部校验，防止文档示例漂移。
	_, exampleRoutes, err := gateway.LoadConfig(
		sdkcfg.WithYAMLFile(filepath.Join("..", "..", "..", "..", "deploy", "forge-gateway.example.yaml")),
		sdkcfg.WithEnvLookup(func(k string) (string, bool) {
			if k == "FORGE_GATEWAY_ROUTES_FILE" {
				return filepath.Join("..", "..", "..", "..", "deploy", "forge-gateway.routes.example.yaml"), true
			}
			return "", false
		}),
	)
	if err != nil {
		t.Fatalf("LoadConfig example yaml failed: %v", err)
	}
	if len(exampleRoutes.Services) < 3 {
		t.Errorf("expected at least 3 example services, got %d", len(exampleRoutes.Services))
	}
}

func TestDeclarativeRoutingAnonymousAndHotReloadPreservesInFlight(t *testing.T) {
	// 启动两个上游服务：upstreamA 模拟在途长请求（且故意回写不同的 X-Trace-Id 验证不会产生重复头），upstreamB 作为热重载后的新上游。
	inFlightEntered := make(chan struct{})
	releaseInFlight := make(chan struct{})

	upstreamA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(telemetry.TraceIDHeader, "upstream-should-be-stripped")
		if r.URL.Path == "/demo/v1/public/slow" {
			close(inFlightEntered)
			<-releaseInFlight
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"upstream":"A","path":"` + r.URL.Path + `"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"upstream":"A","path":"` + r.URL.Path + `"}`))
	}))
	defer upstreamA.Close()

	upstreamB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"upstream":"B","path":"` + r.URL.Path + `"}`))
	}))
	defer upstreamB.Close()

	routesFile := filepath.Join(t.TempDir(), "routes.yaml")
	writeRoutes := func(upstreamURL string) {
		t.Helper()
		content := `
services:
  - prefix: /demo
    upstream: ` + upstreamURL + `
    realm: tenant
    anonymous_paths:
      - methods: [GET]
        path: /demo/v1/public/**
`
		if err := os.WriteFile(routesFile, []byte(content), 0o600); err != nil {
			t.Fatalf("write routes file: %v", err)
		}
	}
	writeRoutes(upstreamA.URL)

	routesCfg, err := gateway.LoadRoutesFile(routesFile)
	if err != nil {
		t.Fatalf("LoadRoutesFile: %v", err)
	}

	gw, err := gateway.New(gateway.Options{
		Routes: routesCfg,
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}
	defer gw.Close()

	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// 1. 匿名白名单路径 GET /demo/v1/public/ping 应直接转发到上游 A，且仅携带唯一一条网关 X-Trace-Id 响应头。
	resp, err := http.Get(srv.URL + "/demo/v1/public/ping")
	if err != nil {
		t.Fatalf("GET public ping: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	traceVals := resp.Header.Values(telemetry.TraceIDHeader)
	if len(traceVals) != 1 || traceVals[0] == "" || traceVals[0] == "upstream-should-be-stripped" {
		t.Errorf("expected single gateway %s header, got %v", telemetry.TraceIDHeader, traceVals)
	}
	if !strings.Contains(string(body), `"upstream":"A"`) {
		t.Errorf("expected upstream A, got %s", body)
	}

	// 2. 同路径换用未声明在白名单中的方法 POST，应落入默认强制认证并拒绝（401 RFC 9457）。
	postResp, err := http.Post(srv.URL+"/demo/v1/public/ping", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST public ping: %v", err)
	}
	defer func() { _ = postResp.Body.Close() }()
	assertProblemResponse(t, postResp, http.StatusUnauthorized, rest.CodeAuthUnauthenticated)

	// 3. 内置端点（/healthz、/openapi.json）收到非 GET 请求应返回 405 Method Not Allowed。
	for _, builtinPath := range []string{"/healthz", "/openapi.json"} {
		badMethodResp, mErr := http.Post(srv.URL+builtinPath, "application/json", strings.NewReader(`{}`))
		if mErr != nil {
			t.Fatalf("POST %s: %v", builtinPath, mErr)
		}
		assertProblemResponse(t, badMethodResp, http.StatusMethodNotAllowed, rest.CodeRequestMethod)
		_ = badMethodResp.Body.Close()
	}

	// 4. 未注册的 Service Prefix 应返回 404 RFC 9457。
	notFoundResp, err := http.Get(srv.URL + "/unknown/v1/items")
	if err != nil {
		t.Fatalf("GET unknown prefix: %v", err)
	}
	defer func() { _ = notFoundResp.Body.Close() }()
	assertProblemResponse(t, notFoundResp, http.StatusNotFound, rest.CodeResourceNotFound)

	// 5. 验证热重载不中断在途连接：先发起一个阻塞在上游 A 的慢请求，再热重载切换到上游 B。
	var wg sync.WaitGroup
	var slowStatus int
	var slowBody string
	wg.Add(1)
	go func() {
		defer wg.Done()
		r, reqErr := http.Get(srv.URL + "/demo/v1/public/slow")
		if reqErr != nil {
			t.Errorf("in-flight request failed during reload: %v", reqErr)
			return
		}
		defer func() { _ = r.Body.Close() }()
		slowStatus = r.StatusCode
		b, _ := io.ReadAll(r.Body)
		slowBody = string(b)
	}()

	select {
	case <-inFlightEntered:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for in-flight request to reach upstream A")
	}

	// 热重载写入非法配置时，必须报错并保留旧路由表不中断服务。
	if err := os.WriteFile(routesFile, []byte("services:\n  - prefix: invalid_no_slash\n"), 0o600); err != nil {
		t.Fatalf("write invalid routes: %v", err)
	}
	if err := gw.ReloadRoutesFile(routesFile); err == nil {
		t.Fatalf("expected ReloadRoutesFile to reject invalid config")
	}

	// 热重载为合法的新配置（指向上游 B）。
	writeRoutes(upstreamB.URL)
	if err := gw.ReloadRoutesFile(routesFile); err != nil {
		t.Fatalf("ReloadRoutesFile to upstream B failed: %v", err)
	}

	// 新请求应立即命中上游 B。
	newResp, err := http.Get(srv.URL + "/demo/v1/public/after-reload")
	if err != nil {
		t.Fatalf("GET after reload: %v", err)
	}
	newBody, _ := io.ReadAll(newResp.Body)
	_ = newResp.Body.Close()
	if newResp.StatusCode != http.StatusOK || !strings.Contains(string(newBody), `"upstream":"B"`) {
		t.Fatalf("after reload expected 200 from upstream B, got %d: %s", newResp.StatusCode, newBody)
	}

	// 放行旧的在途慢请求，确认其无损完成并返回上游 A 的响应。
	close(releaseInFlight)
	wg.Wait()
	if slowStatus != http.StatusOK || !strings.Contains(slowBody, `"upstream":"A"`) {
		t.Fatalf("in-flight request expected 200 from upstream A, got %d: %s", slowStatus, slowBody)
	}
}

func assertProblemResponse(t *testing.T, resp *http.Response, wantStatus int, wantCode string) rest.ProblemDetails {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != wantStatus {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, wantStatus, body)
	}
	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "application/problem+json") {
		t.Errorf("Content-Type = %q, want application/problem+json", ct)
	}
	traceVals := resp.Header.Values(telemetry.TraceIDHeader)
	if len(traceVals) != 1 || traceVals[0] == "" {
		t.Errorf("expected single non-empty %s header, got %v", telemetry.TraceIDHeader, traceVals)
	}
	traceID := resp.Header.Get(telemetry.TraceIDHeader)

	var problem rest.ProblemDetails
	if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
		t.Fatalf("decode problem details: %v", err)
	}
	if problem.Code != wantCode {
		t.Errorf("problem.code = %q, want %q (detail=%q)", problem.Code, wantCode, problem.Detail)
	}
	if problem.Status != wantStatus {
		t.Errorf("problem.status = %d, want %d", problem.Status, wantStatus)
	}
	if problem.TraceID != traceID {
		t.Errorf("problem.trace_id = %q, want header %q", problem.TraceID, traceID)
	}
	if problem.UserTip == "" {
		t.Errorf("expected non-empty user_tip for code %q", problem.Code)
	}
	return problem
}

type stubRoundTripper struct{}

func (stubRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, http.ErrNotSupported
}

// TestNewDoesNotPanicWhenDefaultTransportIsCustom 验证当全局 http.DefaultTransport
// 被替换为非 *http.Transport 实现时，gateway.New 不应因类型断言失败而 panic。
func TestNewDoesNotPanicWhenDefaultTransportIsCustom(t *testing.T) {
	orig := http.DefaultTransport
	http.DefaultTransport = stubRoundTripper{}
	t.Cleanup(func() {
		http.DefaultTransport = orig
	})

	gw, err := gateway.New(gateway.Options{
		Routes: gateway.RoutesConfig{
			Services: []gateway.ServiceRoute{
				{
					Prefix:   "/demo",
					Upstream: "http://127.0.0.1:8102",
					Realm:    authctx.RealmTenant,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New failed: %v", err)
	}
	gw.Close()
}
