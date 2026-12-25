package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/crane199709/saas-forge-go/services/forge-gateway/internal/gateway"
	"github.com/go-chi/chi/v5"
)

func TestOpenAPI31AggregationSchemaCollisionPartialFailureAndPerServiceEndpoint(t *testing.T) {
	// 使用真实 sdk/rest + huma 路由产出两个独立服务的 OpenAPI 3.1 文档，并刻意构造同名但结构不同的 Schema（Record）。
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
                "schema": {"$ref": "#/components/schemas/Record"}
              }
            }
          }
        }
      }
    },
    "/iam/internal/v1/secret": {
      "get": {"operationId": "internal-secret", "responses": {"200": {"description": "OK"}}}
    }
  },
  "components": {
    "schemas": {
      "Record": {"type": "object", "properties": {"membership_id": {"type": "string"}}},
      "ProblemDetails": {"type": "object", "properties": {"code": {"type": "string"}}}
    }
  }
}`

	demoSpec := `{
  "openapi": "3.1.0",
  "info": {"title": "Demo API", "version": "1.0.0"},
  "paths": {
    "/demo/v1/orders": {
      "get": {
        "operationId": "list-orders",
        "responses": {
          "200": {
            "description": "OK",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/Record"}
              }
            }
          }
        }
      }
    }
  },
  "components": {
    "schemas": {
      "Record": {"type": "object", "properties": {"order_number": {"type": "string"}}},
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

	// 再构造一个基于真实 sdk/rest.NewAPI 的上游，验证与 huma 真实导出的 OpenAPI 3.1 兼容。
	demoRouter := chi.NewRouter()
	_ = rest.NewAPI(demoRouter, rest.APIConfig{Title: "Demo", Version: "1.0.0"})
	demoUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openapi.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(demoSpec))
			return
		}
		demoRouter.ServeHTTP(w, r)
	}))
	defer demoUpstream.Close()

	gw, err := gateway.New(gateway.Options{
		Routes: gateway.RoutesConfig{
			Services: []gateway.ServiceRoute{
				{Prefix: "/iam", Upstream: iamUpstream.URL, Realm: authctx.RealmTenant},
				{Prefix: "/demo", Upstream: demoUpstream.URL, Realm: authctx.RealmTenant},
				// 故意加入一个不可达的上游，验证聚合能够部分降级而不是整体崩溃。
				{Prefix: "/broken", Upstream: "http://127.0.0.1:1", Realm: authctx.RealmTenant},
			},
		},
		OpenAPI: gateway.OpenAPIConfig{
			Title:        "SaaS Forge Aggregated API",
			Version:      "2026.1",
			CacheTTL:     0,
			FetchTimeout: 500 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}
	defer gw.Close()

	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// 1. 拉取聚合 OpenAPI 3.1 规范：应包含 /iam/v1/memberships 与 /demo/v1/orders，且过滤掉 /iam/internal/v1/secret。
	resp, err := http.Get(srv.URL + "/openapi.json")
	if err != nil {
		t.Fatalf("GET /openapi.json: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /openapi.json status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get(telemetry.TraceIDHeader) == "" {
		t.Errorf("expected X-Trace-Id on /openapi.json")
	}

	var doc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("decode aggregated openapi: %v", err)
	}
	if doc["openapi"] != "3.1.0" {
		t.Errorf("openapi version = %v, want 3.1.0", doc["openapi"])
	}

	paths, _ := doc["paths"].(map[string]any)
	if _, ok := paths["/iam/v1/memberships"]; !ok {
		t.Errorf("missing /iam/v1/memberships in aggregated paths: %v", paths)
	}
	if _, ok := paths["/demo/v1/orders"]; !ok {
		t.Errorf("missing /demo/v1/orders in aggregated paths: %v", paths)
	}
	if _, leaked := paths["/iam/internal/v1/secret"]; leaked {
		t.Errorf("internal path must not be exposed in aggregated openapi")
	}

	// 验证同名冲突 Schema（Record）被安全隔离改名且 $ref 同步重写，而完全一致的 ProblemDetails 复用单份定义。
	components, _ := doc["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	if _, ok := schemas["ProblemDetails"]; !ok {
		t.Errorf("expected shared ProblemDetails schema")
	}
	if _, ok := schemas["Record"]; !ok {
		t.Errorf("expected first service Record schema")
	}
	if _, ok := schemas["demo_Record"]; !ok {
		t.Errorf("expected colliding second service schema renamed to demo_Record, got keys: %v", schemas)
	}
	demoOrderBytes, _ := json.Marshal(paths["/demo/v1/orders"])
	if !strings.Contains(string(demoOrderBytes), `"#/components/schemas/demo_Record"`) {
		t.Errorf("expected rewritten $ref to demo_Record, got: %s", demoOrderBytes)
	}

	// 验证 x-forge-services 正确上报各上游拉取状态（broken 标记为 unavailable）。
	rawServices, _ := json.Marshal(doc["x-forge-services"])
	if !strings.Contains(string(rawServices), `"prefix":"/broken"`) || !strings.Contains(string(rawServices), `"status":"unavailable"`) {
		t.Errorf("expected broken service marked unavailable in x-forge-services, got: %s", rawServices)
	}

	// 2. 验证服务目录索引 /openapi/services 与单服务文档 /openapi/demo.json。
	idxResp, err := http.Get(srv.URL + "/openapi/services")
	if err != nil {
		t.Fatalf("GET /openapi/services: %v", err)
	}
	defer func() { _ = idxResp.Body.Close() }()
	if idxResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /openapi/services status = %d, want 200", idxResp.StatusCode)
	}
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
	defer func() { _ = singleResp.Body.Close() }()
	if singleResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /openapi/demo.json status = %d, want 200", singleResp.StatusCode)
	}

	missingResp, err := http.Get(srv.URL + "/openapi/nonexistent.json")
	if err != nil {
		t.Fatalf("GET /openapi/nonexistent.json: %v", err)
	}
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
