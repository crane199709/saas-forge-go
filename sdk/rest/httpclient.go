package rest

import (
	"net"
	"net/http"
	"time"
)

// CloneDefaultTransport 安全克隆独立且带完整超时与连接池保护的 *http.Transport，
// 作为全仓唯一的默认 HTTP Transport 获取入口：
//  1. 优先复用并克隆标准库 http.DefaultTransport，避免多组件共享同一可变 Transport；
//  2. 若全局 http.DefaultTransport 已被替换为非 *http.Transport 实现，则安全构造具备对等超时与连接回收参数的新实例，
//     避免无检查类型断言 panic 或回退到无超时的裸 &http.Transport{}。
func CloneDefaultTransport() *http.Transport {
	//nolint:forbidigo // 唯一受控的 http.DefaultTransport 安全克隆入口；reason="封装默认 Transport 类型检查与超时回退" expires="2027-12-31" approved="liuhuan"
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		return base.Clone()
	}
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}
