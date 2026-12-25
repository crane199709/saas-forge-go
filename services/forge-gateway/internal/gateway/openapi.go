package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
)

const maxOpenAPIBodyBytes = 8 << 20 // 限制单个上游 OpenAPI 文档最大为 8 MiB，防止大包拖垮网关内存

// openAPIAggregator 并发拉取各注册上游服务的 OpenAPI 3.1 规范，完成冲突安全的合并与短时缓存。
type openAPIAggregator struct {
	cfg        OpenAPIConfig
	httpClient *http.Client

	mu        sync.RWMutex
	cached    []byte
	cachedAt  time.Time
	cacheGen  uint64
	fetchLock sync.Mutex
}

func newOpenAPIAggregator(cfg OpenAPIConfig, client *http.Client) *openAPIAggregator {
	return &openAPIAggregator{
		cfg:        cfg,
		httpClient: client,
	}
}

// Invalidate 在路由快照热重载时清空聚合文档缓存，确保新上线或下线的服务文档立即反映到入口。
func (a *openAPIAggregator) Invalidate() {
	a.mu.Lock()
	a.cached = nil
	a.cachedAt = time.Time{}
	a.cacheGen++
	a.mu.Unlock()
}

type openAPIServiceIndexItem struct {
	Prefix  string        `json:"prefix"`
	Realm   authctx.Realm `json:"realm"`
	SpecURL string        `json:"spec_url"`
}

type openAPIServiceStatus struct {
	Prefix  string        `json:"prefix"`
	Realm   authctx.Realm `json:"realm"`
	SpecURL string        `json:"spec_url"`
	Status  string        `json:"status"`
	Error   string        `json:"error,omitempty"`
}

type fetchedServiceSpec struct {
	svc  *compiledService
	doc  map[string]any
	raw  []byte
	err  error
}

// ServeServicesIndex 返回所有启用了 OpenAPI 聚合的上游服务目录及单服务文档地址。
func (a *openAPIAggregator) ServeServicesIndex(w http.ResponseWriter, snap *routeSnapshot) {
	items := make([]openAPIServiceIndexItem, 0, len(snap.orderedServices))
	for _, svc := range snap.orderedServices {
		if svc.route.OpenAPIDisabled {
			continue
		}
		name := strings.TrimPrefix(svc.route.Prefix, "/")
		items = append(items, openAPIServiceIndexItem{
			Prefix:  svc.route.Prefix,
			Realm:   svc.route.Realm,
			SpecURL: "/openapi/" + name + ".json",
		})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
}

// ServeSingleService 拉取并返回指定 Service Prefix 对应上游服务的原始 OpenAPI 3.1 规范。
func (a *openAPIAggregator) ServeSingleService(w http.ResponseWriter, r *http.Request, catalog *rest.Catalog, snap *routeSnapshot, serviceName string) {
	svc, ok := snap.byPrefix["/"+serviceName]
	if !ok || svc.route.OpenAPIDisabled {
		rest.WriteProblem(w, r, catalog, rest.NewError(
			http.StatusNotFound,
			rest.CodeResourceNotFound,
			"openapi document not found for service",
		))
		return
	}

	raw, doc, err := a.fetchUpstreamSpec(r.Context(), svc)
	if err != nil {
		rest.WriteProblem(w, r, catalog, rest.NewError(
			http.StatusBadGateway,
			rest.CodeGatewayUpstreamUnavailable,
			"failed to fetch upstream openapi document",
		).WithCause(err))
		return
	}

	// 若上游文档意外包含 /internal/v1/** 路径，在对外暴露前同样过滤。
	if paths, ok := doc["paths"].(map[string]any); ok {
		removed := false
		for p := range paths {
			if isInternalPath(canonicalRequestPath(p)) {
				delete(paths, p)
				removed = true
			}
		}
		if removed {
			if sanitized, mErr := json.Marshal(doc); mErr == nil {
				raw = sanitized
			}
		}
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// ServeAggregated 输出聚合全部上游服务后的统一 OpenAPI 3.1 JSON 文档。
func (a *openAPIAggregator) ServeAggregated(w http.ResponseWriter, r *http.Request, catalog *rest.Catalog, snap *routeSnapshot) {
	if a.cfg.CacheTTL > 0 {
		a.mu.RLock()
		if len(a.cached) > 0 && time.Since(a.cachedAt) < a.cfg.CacheTTL {
			payload := a.cached
			a.mu.RUnlock()
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return
		}
		a.mu.RUnlock()
	}

	// 对聚合构建过程加锁并使用 context.WithoutCancel 避免单个客户端提前取消打断共享文档刷新。
	a.fetchLock.Lock()
	defer a.fetchLock.Unlock()

	if a.cfg.CacheTTL > 0 {
		a.mu.RLock()
		if len(a.cached) > 0 && time.Since(a.cachedAt) < a.cfg.CacheTTL {
			payload := a.cached
			a.mu.RUnlock()
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return
		}
		genBefore := a.cacheGen
		a.mu.RUnlock()

		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), a.cfg.FetchTimeout)
		defer cancel()

		payload, err := a.aggregate(fetchCtx, snap)
		if err != nil {
			rest.WriteProblem(w, r, catalog, rest.NewError(
				http.StatusInternalServerError,
				rest.CodeSystemInternal,
				"failed to encode aggregated openapi document",
			).WithCause(err))
			return
		}

		a.mu.Lock()
		// 仅在聚合期间未发生路由热重载（版本号未变）时才写入缓存，防止旧路由的文档污染新快照。
		if a.cacheGen == genBefore {
			a.cached = payload
			a.cachedAt = time.Now()
		}
		a.mu.Unlock()

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
		return
	}

	fetchCtx, cancel := context.WithTimeout(r.Context(), a.cfg.FetchTimeout)
	defer cancel()
	payload, err := a.aggregate(fetchCtx, snap)
	if err != nil {
		rest.WriteProblem(w, r, catalog, rest.NewError(
			http.StatusInternalServerError,
			rest.CodeSystemInternal,
			"failed to encode aggregated openapi document",
		).WithCause(err))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func (a *openAPIAggregator) aggregate(ctx context.Context, snap *routeSnapshot) ([]byte, error) {
	targets := make([]*compiledService, 0, len(snap.orderedServices))
	for _, svc := range snap.orderedServices {
		if !svc.route.OpenAPIDisabled {
			targets = append(targets, svc)
		}
	}

	results := make([]fetchedServiceSpec, len(targets))
	var wg sync.WaitGroup
	for i, svc := range targets {
		wg.Add(1)
		go func(idx int, s *compiledService) {
			defer wg.Done()
			raw, doc, err := a.fetchUpstreamSpec(ctx, s)
			results[idx] = fetchedServiceSpec{
				svc: s,
				doc: doc,
				raw: raw,
				err: err,
			}
		}(i, svc)
	}
	wg.Wait()

	mergedPaths := make(map[string]any)
	mergedComponents := make(map[string]map[string]any)
	mergedTags := make([]any, 0)
	seenTags := make(map[string]bool)
	statuses := make([]openAPIServiceStatus, 0, len(results))

	componentSections := []string{"schemas", "responses", "parameters", "headers", "requestBodies", "securitySchemes"}

	for _, res := range results {
		svcName := strings.TrimPrefix(res.svc.route.Prefix, "/")
		status := openAPIServiceStatus{
			Prefix:  res.svc.route.Prefix,
			Realm:   res.svc.route.Realm,
			SpecURL: "/openapi/" + svcName + ".json",
			Status:  "ok",
		}
		if res.err != nil {
			status.Status = "unavailable"
			status.Error = res.err.Error()
			statuses = append(statuses, status)
			continue
		}
		statuses = append(statuses, status)

		// 1. 合并各组件节并收集发生结构冲突时被重命名的 $ref 映射表。
		refRewrites := make(map[string]string)
		if comps, ok := res.doc["components"].(map[string]any); ok {
			for _, section := range componentSections {
				srcMap, ok := comps[section].(map[string]any)
				if !ok || len(srcMap) == 0 {
					continue
				}
				dstMap, exists := mergedComponents[section]
				if !exists {
					dstMap = make(map[string]any, len(srcMap))
					mergedComponents[section] = dstMap
				}
				for name, def := range srcMap {
					existing, taken := dstMap[name]
					if !taken {
						dstMap[name] = def
						continue
					}
					// 若两个服务定义了完全相同的共享 Schema（例如统一的 ProblemDetails），直接复用单份定义。
					if canonicalJSONEqual(existing, def) {
						continue
					}
					// 结构存在差异时自动加服务前缀隔离，并记录 $ref 重写映射防止跨服务定义串台。
					renamed := svcName + "_" + name
					for _, dup := dstMap[renamed]; dup; _, dup = dstMap[renamed] {
						renamed = svcName + "_" + renamed
					}
					dstMap[renamed] = def
					refRewrites["#/components/"+section+"/"+name] = "#/components/" + section + "/" + renamed
				}
			}
		}

		// 若该服务触发了组件重命名，先将新写入该服务组件内部的嵌套 $ref 同步重写。
		if len(refRewrites) > 0 {
			for _, section := range componentSections {
				dstMap := mergedComponents[section]
				for _, newRef := range refRewrites {
					prefix := "#/components/" + section + "/"
					if strings.HasPrefix(newRef, prefix) {
						renamedKey := strings.TrimPrefix(newRef, prefix)
						if val, ok := dstMap[renamedKey]; ok {
							dstMap[renamedKey] = rewriteRefs(val, refRewrites)
						}
					}
				}
			}
		}

		// 2. 合并路径项：过滤内部路径，必要时补齐 Service Prefix，并重写 $ref。
		if paths, ok := res.doc["paths"].(map[string]any); ok {
			for rawPath, pathItem := range paths {
				clean := canonicalRequestPath(rawPath)
				if isInternalPath(clean) {
					continue
				}
				exposedPath := rawPath
				if res.svc.route.StripPrefix && !strings.HasPrefix(clean, res.svc.route.Prefix+"/") && clean != res.svc.route.Prefix {
					exposedPath = res.svc.route.Prefix + clean
				}
				if len(refRewrites) > 0 {
					pathItem = rewriteRefs(pathItem, refRewrites)
				}
				mergedPaths[exposedPath] = pathItem
			}
		}

		// 3. 合并去重后的 tags。
		if tags, ok := res.doc["tags"].([]any); ok {
			for _, rawTag := range tags {
				if tagMap, ok := rawTag.(map[string]any); ok {
					if name, _ := tagMap["name"].(string); name != "" && !seenTags[name] {
						seenTags[name] = true
						mergedTags = append(mergedTags, tagMap)
					}
				}
			}
		}
	}

	aggregated := map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   a.cfg.Title,
			"version": a.cfg.Version,
		},
		"paths":            mergedPaths,
		"x-forge-services": statuses,
	}
	if len(mergedComponents) > 0 {
		aggregated["components"] = mergedComponents
	}
	if len(mergedTags) > 0 {
		aggregated["tags"] = mergedTags
	}

	return json.MarshalIndent(aggregated, "", "  ")
}

func (a *openAPIAggregator) fetchUpstreamSpec(ctx context.Context, svc *compiledService) ([]byte, map[string]any, error) {
	specURL := strings.TrimRight(svc.upstreamURL.String(), "/") + "/" + strings.TrimLeft(svc.route.OpenAPIPath, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, specURL, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("build openapi request %q: %w", specURL, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("fetch openapi %q: %w", specURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("openapi endpoint %q returned status %d", specURL, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOpenAPIBodyBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read openapi body %q: %w", specURL, err)
	}
	if int64(len(body)) > maxOpenAPIBodyBytes {
		return nil, nil, fmt.Errorf("openapi document %q exceeded %d bytes", specURL, maxOpenAPIBodyBytes)
	}

	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, nil, fmt.Errorf("parse openapi json %q: %w", specURL, err)
	}
	return body, doc, nil
}

func canonicalJSONEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return bytes.Equal(ab, bb)
}

func rewriteRefs(node any, rewrites map[string]string) any {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, val := range v {
			if k == "$ref" {
				if refStr, ok := val.(string); ok {
					if replaced, found := rewrites[refStr]; found {
						out[k] = replaced
						continue
					}
				}
			}
			out[k] = rewriteRefs(val, rewrites)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, elem := range v {
			out[i] = rewriteRefs(elem, rewrites)
		}
		return out
	default:
		return node
	}
}
