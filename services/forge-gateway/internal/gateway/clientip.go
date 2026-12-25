package gateway

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// clientIPResolver 根据受信任代理列表（CIDR 或单 IP）安全解析真实客户端 IP，
// 防止外部客户端伪造 X-Forwarded-For 绕过 Tenant IP Allowlist 或登录限速。
type clientIPResolver struct {
	trustedPrefixes []netip.Prefix
}

func newClientIPResolver(entries []string) *clientIPResolver {
	r := &clientIPResolver{}
	for _, raw := range entries {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if p, err := parseTrustedProxy(raw); err == nil {
			r.trustedPrefixes = append(r.trustedPrefixes, p)
		}
	}
	return r
}

func (r *clientIPResolver) isTrusted(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range r.trustedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Resolve 返回规范化后的可信客户端 IP：仅当直连远端属于受信任代理时，才从右向左扫描 X-Forwarded-For，
// 跳过畸形非 IP 项并取第一个非受信任代理的合法 IP；否则直接使用 TCP 远端地址。
func (r *clientIPResolver) Resolve(req *http.Request) string {
	remoteHost := extractHost(req.RemoteAddr)
	if remoteHost == "" {
		return ""
	}
	remoteAddr, err := netip.ParseAddr(remoteHost)
	if err != nil {
		return remoteHost
	}
	remoteAddr = remoteAddr.Unmap()
	if !r.isTrusted(remoteAddr) {
		return remoteAddr.String()
	}

	var hops []netip.Addr
	for _, header := range req.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(header, ",") {
			hopStr := strings.TrimSpace(part)
			if hopStr == "" {
				continue
			}
			// 仅采信合法 IP 地址，忽略 "unknown" 或伪造的非 IP 文本，防止脏值流入下游。
			if parsed, parseErr := netip.ParseAddr(hopStr); parseErr == nil {
				hops = append(hops, parsed.Unmap())
			}
		}
	}
	candidate := remoteAddr
	for i := len(hops) - 1; i >= 0; i-- {
		candidate = hops[i]
		if !r.isTrusted(candidate) {
			return candidate.String()
		}
	}
	return candidate.String()
}

func extractHost(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	return remoteAddr
}
