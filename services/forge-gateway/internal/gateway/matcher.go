package gateway

import (
	"path"
	"strings"
)

// pathMatchKind 表示声明式匿名白名单规则的路径匹配模式。
type pathMatchKind uint8

const (
	pathMatchExact         pathMatchKind = iota // 精确匹配整条规范化路径
	pathMatchSingleSegment                      // 单段通配（以 "/*" 结尾，不跨越斜杠）
	pathMatchMultiSegment                       // 多段通配（以 "/**" 结尾，匹配前缀自身及其全部子路径）
)

// compiledAnonymousRule 将声明式匿名路径编译为高效的方法集合与路径匹配器。
type compiledAnonymousRule struct {
	methods map[string]bool // 为空表示允许任意 HTTP 方法
	kind    pathMatchKind
	pattern string // 规范化后的匹配目标或前缀（不含通配后缀）
}

func compileAnonymousRule(rule AnonymousRule) compiledAnonymousRule {
	raw := strings.TrimSpace(rule.Path)
	c := compiledAnonymousRule{}
	if len(rule.Methods) > 0 {
		c.methods = make(map[string]bool, len(rule.Methods))
		for _, m := range rule.Methods {
			c.methods[strings.ToUpper(strings.TrimSpace(m))] = true
		}
	}

	switch {
	case strings.HasSuffix(raw, "/**"):
		c.kind = pathMatchMultiSegment
		c.pattern = canonicalRequestPath(strings.TrimSuffix(raw, "/**"))
	case strings.HasSuffix(raw, "/*"):
		c.kind = pathMatchSingleSegment
		c.pattern = canonicalRequestPath(strings.TrimSuffix(raw, "/*"))
	default:
		c.kind = pathMatchExact
		c.pattern = canonicalRequestPath(raw)
	}
	return c
}

// matches 判断给定的请求方法与规范化路径是否命中该匿名白名单规则。
func (c compiledAnonymousRule) matches(method, cleanPath string) bool {
	if len(c.methods) > 0 && !c.methods[strings.ToUpper(method)] {
		return false
	}
	switch c.kind {
	case pathMatchMultiSegment:
		if c.pattern == "/" {
			return true
		}
		return cleanPath == c.pattern || strings.HasPrefix(cleanPath, c.pattern+"/")
	case pathMatchSingleSegment:
		if c.pattern == "/" {
			rest := strings.TrimPrefix(cleanPath, "/")
			return rest != "" && !strings.Contains(rest, "/")
		}
		if !strings.HasPrefix(cleanPath, c.pattern+"/") {
			return false
		}
		rest := strings.TrimPrefix(cleanPath, c.pattern+"/")
		return rest != "" && !strings.Contains(rest, "/")
	default:
		return cleanPath == c.pattern
	}
}

// canonicalRequestPath 将请求路径规范化为以 "/" 开头且不含 ".." 与多余斜杠的标准形式，
// 防止路径穿越绕过 /internal/ 阻断或匿名白名单边界。
func canonicalRequestPath(p string) string {
	if p == "" {
		return "/"
	}
	return path.Clean("/" + p)
}

// isInternalPath 判断规范化路径是否落入网关必须向外部一律阻断的内部端点范围
// （覆盖根路径 /internal/** 与任意服务前缀下的 /<service_prefix>/internal/**，
// 包括 /internal/v1/**、/internal/ops/** 等所有内部与运维端点，见 ADR-0002 / ADR-0009）。
func isInternalPath(cleanPath string) bool {
	trimmed := strings.TrimPrefix(cleanPath, "/")
	if trimmed == "" {
		return false
	}
	segs := strings.Split(trimmed, "/")
	if segs[0] == "internal" {
		return true
	}
	if len(segs) >= 2 && segs[1] == "internal" {
		return true
	}
	return false
}
