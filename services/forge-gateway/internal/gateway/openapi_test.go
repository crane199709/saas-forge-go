package gateway_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/crane199709/saas-forge-go/services/forge-gateway/internal/gateway"
	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
)

func TestOpenAPI31AggregationSchemaCollisionSiblingRefsPartialFailureAndDocs(t *testing.T) {
	// 1. 构造 IAM 规范：包含 Record、引用 Record 的包装组件 ListEnvelope、内部路径以及试图越权声明的 /demo 路径。
	iamSpec := `{
  "openapi": "3.1.0",
  "info": {"title": "IAM API", "version": "1.0.0"},
  "paths": {
    "/iam/v1/memberships": {
      "get": {
        "operationId": "list-memberships",
        "responses": {
          "200": {
            "description": "OK",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/ListEnvelope"}
              }
            }
          }
        }
      }
    },
    "/iam/internal/v1/secret": {
      "get": {"operationId": "internal-secret", "responses": {"200": {"description": "OK"}}}
    },
    "/demo/v1/hijacked": {
      "get": {"operationId": "hijacked", "responses": {"200": {"description": "OK"}}}
    }
  },
  "components": {
    "schemas": {
      "Record": {"type": "object", "properties": {"membership_id": {"type": "string"}}},
      "ListEnvelope": {"type": "object", "properties": {"item": {"$ref": "#/components/schemas/Record"}}},
      "ProblemDetails": {"type": "object", "properties": {"code": {"type": "string"}}}
    }
  }
}`

	// 2. 构造 Billing 规范：包含同名冲突组件 Record、引用 Record 的未冲突兄弟组件 BillingSummary、
	// 以及同名包装组件 ListEnvelope（传递引用自己的 Record，因此必须随 Record 一并重命名，绝不能误合并到 IAM 的 ListEnvelope）。
	billingSpec := `{
  "openapi": "3.1.0",
  "info": {"title": "Billing API", "version": "1.0.0"},
  "paths": {
    "/billing/v1/invoices": {
      "get": {
        "operationId": "list-invoices",
        "responses": {
          "200": {
            "description": "OK",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/BillingSummary"}
              }
            }
          }
        }
      }
    }
  },
  "components": {
    "schemas": {
      "Record": {"type": "object", "properties": {"invoice_no": {"type": "string"}}},
      "BillingSummary": {"type": "object", "properties": {"latest": {"$ref": "#/components/schemas/Record"}}},
      "ListEnvelope": {"type": "object", "properties": {"item": {"$ref": "#/components/schemas/Record"}}},
      "ProblemDetails": {"type": "object", "properties": {"code": {"type": "string"}}}
    }
  }
}`

	iamUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openapi.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(iamSpec))
			return
		}
		http.NotFound(w, r)
	}))
	defer iamUpstream.Close()

	billingUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openapi.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(billingSpec))
			return
		}
		http.NotFound(w, r)
	}))
	defer billingUpstream.Close()

	// 3. 构造真正由 sdk/rest.NewAPI + huma 实时生成的 OpenAPI 3.1 上游，并支持模拟短暂故障恢复验证缓存不被故障投毒。
	type demoOrder struct {
		OrderNumber string `json:"order_number"`
	}
	type demoOrderOut struct {
		Body demoOrder
	}
	demoRouter := chi.NewRouter()
	demoAPI := rest.NewAPI(demoRouter, rest.APIConfig{Title: "Demo", Version: "1.0.0"})
	huma.Get(demoAPI.Huma(), "/demo/v1/orders", func(_ context.Context, _ *struct{}) (*demoOrderOut, error) {
		return &demoOrderOut{Body: demoOrder{OrderNumber: "SO-001"}}, nil
	})

	var demoDown atomic.Bool
	demoDown.Store(true)
	demoUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if demoDown.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		demoRouter.ServeHTTP(w, r)
	}))
	defer demoUpstream.Close()

	gw, err := gateway.New(gateway.Options{
		Routes: gateway.RoutesConfig{
			Services: []gateway.ServiceRoute{
				{Prefix: "/iam", Upstream: iamUpstream.URL, Realm: authctx.RealmTenant},
				{Prefix: "/billing", Upstream: billingUpstream.URL, Realm: authctx.RealmTenant},
				{Prefix: "/demo", Upstream: demoUpstream.URL, Realm: authctx.RealmTenant},
			},
		},
		OpenAPI: gateway.OpenAPIConfig{
			Title:        "SaaS Forge Aggregated API",
			Version:      "2026.1",
			CacheTTL:     30 * time.Second,
			FetchTimeout: 500 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}
	defer gw.Close()

	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// 首次拉取时 /demo 暂时返回 503：聚合文档仍应返回 200 降级结果，不泄露内网地址，且不写入 30s 缓存。
	degradedResp, err := http.Get(srv.URL + "/openapi.json")
	if err != nil {
		t.Fatalf("GET degraded /openapi.json: %v", err)
	}
	degradedRaw, _ := io.ReadAll(degradedResp.Body)
	_ = degradedResp.Body.Close()
	if degradedResp.StatusCode != http.StatusOK {
		t.Fatalf("degraded /openapi.json status = %d, want 200", degradedResp.StatusCode)
	}
	if strings.Contains(string(degradedRaw), demoUpstream.URL) || strings.Contains(string(degradedRaw), "127.0.0.1") {
		t.Errorf("public /openapi.json must not leak internal upstream address: %s", degradedRaw)
	}
	if !strings.Contains(string(degradedRaw), `"status": "unavailable"`) {
		t.Errorf("expected unavailable status for /demo, got: %s", degradedRaw)
	}

	// 恢复 /demo 后立即再次请求：因降级结果未污染缓存，必须立刻看到真实 huma 产出的 /demo/v1/orders。
	demoDown.Store(false)
	resp, err := http.Get(srv.URL + "/openapi.json")
	if err != nil {
		t.Fatalf("GET recovered /openapi.json: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /openapi.json status = %d, want 200", resp.StatusCode)
	}
	if vals := resp.Header.Values(telemetry.TraceIDHeader); len(vals) != 1 || vals[0] == "" {
		t.Errorf("expected single X-Trace-Id on /openapi.json, got %v", vals)
	}

	var doc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("decode aggregated openapi: %v", err)
	}
	if doc["openapi"] != "3.1.0" {
		t.Errorf("openapi version = %v, want 3.1.0", doc["openapi"])
	}

	paths, _ := doc["paths"].(map[string]any)
	for _, wantPath := range []string{"/iam/v1/memberships", "/billing/v1/invoices", "/demo/v1/orders"} {
		if _, ok := paths[wantPath]; !ok {
			t.Errorf("missing %s in aggregated paths: %v", wantPath, paths)
		}
	}
	if _, leaked := paths["/iam/internal/v1/secret"]; leaked {
		t.Errorf("internal path must not be exposed in aggregated openapi")
	}
	if _, hijacked := paths["/demo/v1/hijacked"]; hijacked {
		t.Errorf("cross-prefix path declared by iam must not leak into /demo paths")
	}

	// 验证冲突组件 Record、未冲突兄弟组件 BillingSummary 与传递性冲突包装组件 billing_ListEnvelope 的 $ref 全部正确重写。
	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	for _, wantSchema := range []string{"ProblemDetails", "Record", "ListEnvelope", "billing_Record", "BillingSummary", "billing_ListEnvelope"} {
		if _, ok := schemas[wantSchema]; !ok {
			t.Errorf("expected schema %q in aggregated components, got keys: %v", wantSchema, schemas)
		}
	}
	summaryBytes, _ := json.Marshal(schemas["BillingSummary"])
	if !strings.Contains(string(summaryBytes), `"#/components/schemas/billing_Record"`) {
		t.Errorf("sibling component BillingSummary $ref must point to billing_Record, got: %s", summaryBytes)
	}
	billingEnvBytes, _ := json.Marshal(schemas["billing_ListEnvelope"])
	if !strings.Contains(string(billingEnvBytes), `"#/components/schemas/billing_Record"`) {
		t.Errorf("transitive colliding component billing_ListEnvelope $ref must point to billing_Record, got: %s", billingEnvBytes)
	}

	// 验证统一文档入口页 GET /docs 与服务索引 GET /openapi/services 及单服务 GET /openapi/demo.json。
	docsResp, err := http.Get(srv.URL + "/docs")
	if err != nil {
		t.Fatalf("GET /docs: %v", err)
	}
	docsBody, _ := io.ReadAll(docsResp.Body)
	_ = docsResp.Body.Close()
	if docsResp.StatusCode != http.StatusOK || !strings.Contains(string(docsBody), "/openapi.json") || !strings.Contains(string(docsBody), "/openapi/demo.json") {
		t.Fatalf("unexpected /docs response (%d): %s", docsResp.StatusCode, docsBody)
	}

	idxResp, err := http.Get(srv.URL + "/openapi/services")
	if err != nil {
		t.Fatalf("GET /openapi/services: %v", err)
	}
	defer func() { _ = idxResp.Body.Close() }()
	var idx struct {
		Items []struct {
			Prefix  string `json:"prefix"`
			SpecURL string `json:"spec_url"`
		} `json:"items"`
	}
	if err := json.NewDecoder(idxResp.Body).Decode(&idx); err != nil {
		t.Fatalf("decode services index: %v", err)
	}
	if len(idx.Items) != 3 {
		t.Fatalf("expected 3 services in index, got %d", len(idx.Items))
	}

	singleResp, err := http.Get(srv.URL + "/openapi/demo.json")
	if err != nil {
		t.Fatalf("GET /openapi/demo.json: %v", err)
	}
	singleRaw, _ := io.ReadAll(singleResp.Body)
	_ = singleResp.Body.Close()
	if singleResp.StatusCode != http.StatusOK || !strings.Contains(string(singleRaw), `"/demo/v1/orders"`) {
		t.Fatalf("unexpected /openapi/demo.json (%d): %s", singleResp.StatusCode, singleRaw)
	}

	missingResp, err := http.Get(srv.URL + "/openapi/nonexistent.json")
	if err != nil {
		t.Fatalf("GET /openapi/nonexistent.json: %v", err)
	}
	defer func() { _ = missingResp.Body.Close() }()
	assertProblemResponse(t, missingResp, http.StatusNotFound, rest.CodeResourceNotFound)
}

func TestWatchRoutesFileHotReloadsAutomatically(t *testing.T) {
	up1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"v":1}`))
	}))
	defer up1.Close()

	up2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"v":2}`))
	}))
	defer up2.Close()

	routesFile := filepath.Join(t.TempDir(), "routes.yaml")
	writeYAML := func(target string) {
		t.Helper()
		content := "services:\n  - prefix: /demo\n    upstream: " + target + "\n    realm: tenant\n    anonymous_paths:\n      - methods: [GET]\n        path: /demo/v1/ping\n"
		if err := os.WriteFile(routesFile, []byte(content), 0o600); err != nil {
			t.Fatalf("write routes: %v", err)
		}
	}
	writeYAML(up1.URL)

	routesCfg, err := gateway.LoadRoutesFile(routesFile)
	if err != nil {
		t.Fatalf("LoadRoutesFile: %v", err)
	}
	gw, err := gateway.New(gateway.Options{Routes: routesCfg})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}
	defer gw.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gw.WatchRoutesFile(ctx, routesFile, 30*time.Millisecond)

	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// 改写磁盘上的路由文件，等待后台监听自动完成热重载。
	writeYAML(up2.URL)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		resp, reqErr := http.Get(srv.URL + "/demo/v1/ping")
		if reqErr == nil {
			var payload map[string]int
			_ = json.NewDecoder(resp.Body).Decode(&payload)
			_ = resp.Body.Close()
			if payload["v"] == 2 {
				return
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for WatchRoutesFile to switch traffic to upstream 2")
}
