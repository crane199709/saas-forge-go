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
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			if p, err := netip.ParsePrefix(entry); err == nil {
				r.trustedPrefixes = append(r.trustedPrefixes, p)
			}
			continue
		}
		if addr, err := netip.ParseAddr(entry); err == nil {
			r.trustedPrefixes = append(r.trustedPrefixes, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return r
}

func (r *clientIPResolver) isTrusted(rawIP string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range r.trustedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Resolve 返回可信客户端 IP：仅当直连远端属于受信任代理时，才从右向左扫描 X-Forwarded-For，
// 取第一个非受信任代理地址；否则直接使用 TCP 远端地址。
func (r *clientIPResolver) Resolve(req *http.Request) string {
	remoteIP := extractHost(req.RemoteAddr)
	if remoteIP == "" {
		return ""
	}
	if !r.isTrusted(remoteIP) {
		return remoteIP
	}

	var hops []string
	for _, header := range req.Header.Values("X-Forwarded-For") {
		for _, part := range strings.Split(header, ",") {
			if ip := strings.TrimSpace(part); ip != "" {
				hops = append(hops, ip)
			}
		}
	}
	candidate := remoteIP
	for i := len(hops) - 1; i >= 0; i-- {
		candidate = hops[i]
		if !r.isTrusted(candidate) {
			return candidate
		}
	}
	return candidate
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
