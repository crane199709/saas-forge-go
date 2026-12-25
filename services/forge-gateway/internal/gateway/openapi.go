package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
)

const maxOpenAPIBodyBytes = 8 << 20 // 限制单个上游 OpenAPI 文档最大为 8 MiB，防止大包拖垮网关内存

// openAPIAggregator 并发拉取各注册上游服务的 OpenAPI 3.1 规范，完成冲突安全的合并、单服务切片与统一文档入口展示。
type openAPIAggregator struct {
	cfg        OpenAPIConfig
	httpClient *http.Client
	catalog    *rest.Catalog
	logger     *slog.Logger

	mu        sync.RWMutex
	cached    []byte
	cachedAt  time.Time
	cacheGen  uint64
	fetchLock sync.Mutex
}

func newOpenAPIAggregator(cfg OpenAPIConfig, client *http.Client, catalog *rest.Catalog, logger *slog.Logger) *openAPIAggregator {
	return &openAPIAggregator{
		cfg:        cfg,
		httpClient: client,
		catalog:    catalog,
		logger:     logger,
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
	svc *compiledService
	doc map[string]any
	err error
}

var docsPageTemplate = template.Must(template.New("gateway-docs").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>{{.Title}} - API Docs</title>
  <style>
    body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; margin: 2rem auto; max-width: 960px; padding: 0 1rem; color: #1f2937; }
    h1 { margin-bottom: 0.25rem; }
    .meta { color: #6b7280; margin-bottom: 1.5rem; }
    .links a { display: inline-block; margin-right: 1rem; color: #2563eb; text-decoration: none; }
    table { width: 100%; border-collapse: collapse; margin-top: 1.5rem; }
    th, td { border-bottom: 1px solid #e5e7eb; padding: 0.75rem; text-align: left; }
    code { background: #f3f4f6; padding: 0.15rem 0.35rem; border-radius: 4px; }
  </style>
</head>
<body>
  <h1>{{.Title}}</h1>
  <div class="meta">OpenAPI 3.1 统一聚合文档入口 · 版本 {{.Version}}</div>
  <div class="links">
    <a href="/openapi.json">聚合 OpenAPI 3.1 JSON (<code>/openapi.json</code>)</a>
    <a href="/openapi/services">服务文档索引 (<code>/openapi/services</code>)</a>
  </div>
  <table>
    <thead><tr><th>Service Prefix</th><th>Realm</th><th>独立规范入口</th></tr></thead>
    <tbody>
      {{- range .Services}}
      <tr>
        <td><code>{{.Prefix}}</code></td>
        <td><code>{{.Realm}}</code></td>
        <td><a href="{{.SpecURL}}"><code>{{.SpecURL}}</code></a></td>
      </tr>
      {{- end}}
    </tbody>
  </table>
</body>
</html>
`))

// ServeDocs 渲染统一 API 文档入口页（GET /docs），列出聚合规范与各服务独立 OpenAPI 3.1 链接。
func (a *openAPIAggregator) ServeDocs(w http.ResponseWriter, r *http.Request, snap *routeSnapshot) {
	items := a.serviceIndexItems(snap)
	var buf bytes.Buffer
	if err := docsPageTemplate.Execute(&buf, struct {
		Title    string
		Version  string
		Services []openAPIServiceIndexItem
	}{
		Title:    a.cfg.Title,
		Version:  a.cfg.Version,
		Services: items,
	}); err != nil {
		if a.logger != nil {
			a.logger.ErrorContext(r.Context(), "渲染网关 API 文档页面失败", "error", err.Error())
		}
		rest.WriteProblem(w, r, a.catalog, rest.NewError(
			http.StatusInternalServerError,
			rest.CodeSystemInternal,
			"failed to render gateway docs page",
		).WithCause(err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// ServeServicesIndex 返回所有启用了 OpenAPI 聚合的上游服务目录及单服务文档地址。
// 作为文档索引元数据端点，返回 {"items": [...]}，而非带分页的业务列表。
func (a *openAPIAggregator) ServeServicesIndex(w http.ResponseWriter, snap *routeSnapshot) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"items": a.serviceIndexItems(snap)})
}

func (a *openAPIAggregator) serviceIndexItems(snap *routeSnapshot) []openAPIServiceIndexItem {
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
	return items
}

// ServeSingleService 拉取并返回指定 Service Prefix 的 OpenAPI 3.1 规范（仅保留该前缀下且非 /internal/** 的路径）。
func (a *openAPIAggregator) ServeSingleService(w http.ResponseWriter, r *http.Request, snap *routeSnapshot, serviceName string) {
	svc, ok := snap.byPrefix["/"+serviceName]
	if !ok || svc.route.OpenAPIDisabled {
		rest.WriteProblem(w, r, a.catalog, rest.NewError(
			http.StatusNotFound,
			rest.CodeResourceNotFound,
			"openapi document not found for service",
		))
		return
	}

	doc, err := a.fetchUpstreamSpec(r.Context(), svc)
	if err != nil {
		if a.logger != nil {
			a.logger.WarnContext(r.Context(), "拉取单服务 OpenAPI 规范失败",
				"prefix", svc.route.Prefix,
				"error", err.Error(),
			)
		}
		rest.WriteProblem(w, r, a.catalog, rest.NewError(
			http.StatusBadGateway,
			rest.CodeGatewayUpstreamUnavailable,
			"failed to fetch upstream openapi document",
		).WithCause(err))
		return
	}

	if paths, ok := doc["paths"].(map[string]any); ok {
		for p := range paths {
			clean := canonicalRequestPath(p)
			if isInternalPath(clean) || !pathBelongsToPrefix(clean, svc.route.Prefix) {
				delete(paths, p)
			}
		}
	}

	payload, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		rest.WriteProblem(w, r, a.catalog, rest.NewError(
			http.StatusInternalServerError,
			rest.CodeSystemInternal,
			"failed to encode openapi document",
		).WithCause(err))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

// ServeAggregated 输出聚合全部上游服务后的统一 OpenAPI 3.1 JSON 文档。
func (a *openAPIAggregator) ServeAggregated(w http.ResponseWriter, r *http.Request, snap *routeSnapshot) {
	if payload, ok := a.loadCached(); ok {
		writeJSONBytes(w, payload)
		return
	}

	a.fetchLock.Lock()
	defer a.fetchLock.Unlock()

	if payload, ok := a.loadCached(); ok {
		writeJSONBytes(w, payload)
		return
	}

	a.mu.RLock()
	genBefore := a.cacheGen
	a.mu.RUnlock()

	// 开启缓存时脱离单请求取消上下文，防止单个客户端中断导致共享聚合失败。
	baseCtx := r.Context()
	if a.cfg.CacheTTL > 0 {
		baseCtx = context.WithoutCancel(baseCtx)
	}
	fetchCtx, cancel := context.WithTimeout(baseCtx, a.cfg.FetchTimeout)
	defer cancel()

	payload, allHealthy, err := a.aggregate(fetchCtx, snap)
	if err != nil {
		rest.WriteProblem(w, r, a.catalog, rest.NewError(
			http.StatusInternalServerError,
			rest.CodeSystemInternal,
			"failed to encode aggregated openapi document",
		).WithCause(err))
		return
	}

	// 仅在全部上游均健康且未发生路由热重载时写入缓存，避免上游短暂故障污染整个 CacheTTL 窗口。
	if a.cfg.CacheTTL > 0 && allHealthy {
		a.mu.Lock()
		if a.cacheGen == genBefore {
			a.cached = payload
			a.cachedAt = time.Now()
		}
		a.mu.Unlock()
	}

	writeJSONBytes(w, payload)
}

func (a *openAPIAggregator) loadCached() ([]byte, bool) {
	if a.cfg.CacheTTL <= 0 {
		return nil, false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.cached) > 0 && time.Since(a.cachedAt) < a.cfg.CacheTTL {
		return a.cached, true
	}
	return nil, false
}

func writeJSONBytes(w http.ResponseWriter, payload []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func (a *openAPIAggregator) aggregate(ctx context.Context, snap *routeSnapshot) ([]byte, bool, error) {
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
			doc, err := a.fetchUpstreamSpec(ctx, s)
			results[idx] = fetchedServiceSpec{
				svc: s,
				doc: doc,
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
	allHealthy := true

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
			allHealthy = false
			status.Status = "unavailable"
			// 公开接口仅返回泛化状态，详细内网地址与网络错误仅记入服务端日志，避免泄露内部拓扑。
			status.Error = "upstream openapi unavailable"
			if a.logger != nil {
				a.logger.WarnContext(ctx, "聚合拉取上游 OpenAPI 规范失败",
					"prefix", res.svc.route.Prefix,
					"error", res.err.Error(),
				)
			}
			statuses = append(statuses, status)
			continue
		}
		statuses = append(statuses, status)

		// 1. 确定性合并组件节，使用不动点迭代处理直接冲突及由 $ref 重写引发的传递性冲突。
		refRewrites := mergeServiceComponents(svcName, res.doc, componentSections, mergedComponents)

		// 2. 合并路径项：严格限制仅合并归属于当前 Service Prefix 且非内部路径的条目，防止跨服务覆盖。
		if paths, ok := res.doc["paths"].(map[string]any); ok {
			pathKeys := sortedMapKeys(paths)
			for _, rawPath := range pathKeys {
				clean := canonicalRequestPath(rawPath)
				if isInternalPath(clean) || !pathBelongsToPrefix(clean, res.svc.route.Prefix) {
					continue
				}
				pathItem := paths[rawPath]
				if len(refRewrites) > 0 {
					pathItem = rewriteRefs(pathItem, refRewrites)
				}
				mergedPaths[rawPath] = pathItem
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

	payload, err := json.MarshalIndent(aggregated, "", "  ")
	return payload, allHealthy, err
}

// mergeServiceComponents 按字典序稳定合并单个上游服务的全部 components 节，返回需要同步应用的 $ref 重写表。
// 采用不动点迭代：当某组件因冲突被重命名后，同服务内所有引用它的兄弟组件先完成 $ref 重写再参与等价性判定，
// 确保同服务所有兄弟组件的 $ref 正确指向重命名后的目标，且不会与前序服务的同名包装 Schema 发生误合并。
func mergeServiceComponents(
	svcName string,
	doc map[string]any,
	sections []string,
	merged map[string]map[string]any,
) map[string]string {
	comps, ok := doc["components"].(map[string]any)
	if !ok {
		return nil
	}

	refRewrites := make(map[string]string)
	// 记录每个 (section, origName) 当前映射的目标键名。
	targetNames := make(map[string]map[string]string)
	for _, section := range sections {
		srcMap, ok := comps[section].(map[string]any)
		if !ok || len(srcMap) == 0 {
			continue
		}
		targetNames[section] = make(map[string]string, len(srcMap))
		for _, name := range sortedMapKeys(srcMap) {
			targetNames[section][name] = name
		}
	}

	// 不动点迭代：每轮在应用当前 refRewrites 后检查每个组件是否与已合并组件冲突；一旦有新重命名则继续迭代收敛。
	for {
		changed := false
		for _, section := range sections {
			srcMap, ok := comps[section].(map[string]any)
			if !ok || len(srcMap) == 0 {
				continue
			}
			dstMap := merged[section]
			for _, origName := range sortedMapKeys(srcMap) {
				target := targetNames[section][origName]
				if target != origName {
					continue
				}
				existing, taken := dstMap[origName]
				if !taken {
					continue
				}
				candidate := rewriteRefs(srcMap[origName], refRewrites)
				if canonicalJSONEqual(existing, candidate) {
					continue
				}
				renamed := uniqueComponentName(svcName, origName, dstMap, targetNames[section])
				targetNames[section][origName] = renamed
				refRewrites["#/components/"+section+"/"+origName] = "#/components/" + section + "/" + renamed
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	// 最终将所有组件按收敛后的 refRewrites 重写并写入 merged（覆盖未冲突兄弟组件内部的 $ref）。
	for _, section := range sections {
		srcMap, ok := comps[section].(map[string]any)
		if !ok || len(srcMap) == 0 {
			continue
		}
		dstMap, exists := merged[section]
		if !exists {
			dstMap = make(map[string]any, len(srcMap))
			merged[section] = dstMap
		}
		for _, origName := range sortedMapKeys(srcMap) {
			target := targetNames[section][origName]
			rewritten := rewriteRefs(srcMap[origName], refRewrites)
			if _, taken := dstMap[target]; !taken {
				dstMap[target] = rewritten
			}
		}
	}

	return refRewrites
}

func uniqueComponentName(svcName, origName string, existing map[string]any, planned map[string]string) string {
	used := make(map[string]bool, len(existing)+len(planned))
	for k := range existing {
		used[k] = true
	}
	for _, v := range planned {
		used[v] = true
	}
	candidate := svcName + "_" + origName
	for used[candidate] {
		candidate = svcName + "_" + candidate
	}
	return candidate
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func pathBelongsToPrefix(cleanPath, prefix string) bool {
	return cleanPath == prefix || strings.HasPrefix(cleanPath, prefix+"/")
}

func (a *openAPIAggregator) fetchUpstreamSpec(ctx context.Context, svc *compiledService) (map[string]any, error) {
	specURL := strings.TrimRight(svc.upstreamURL.String(), "/") + "/" + strings.TrimLeft(svc.route.OpenAPIPath, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, specURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build openapi request %q: %w", specURL, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch openapi %q: %w", specURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openapi endpoint %q returned status %d", specURL, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOpenAPIBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read openapi body %q: %w", specURL, err)
	}
	if int64(len(body)) > maxOpenAPIBodyBytes {
		return nil, fmt.Errorf("openapi document %q exceeded %d bytes", specURL, maxOpenAPIBodyBytes)
	}

	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("parse openapi json %q: %w", specURL, err)
	}
	return doc, nil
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
	if len(rewrites) == 0 {
		return node
	}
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
