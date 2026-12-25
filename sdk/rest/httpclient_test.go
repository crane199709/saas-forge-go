package rest_test

import (
	"net/http"
	"testing"

	"github.com/crane199709/saas-forge-go/sdk/rest"
)

type customRoundTripper struct{}

func (customRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, http.ErrNotSupported
}

// TestCloneDefaultTransport_ClonesOrFallsBackWithSafeTimeouts 验证：
// 1. 默认情况下返回独立克隆的 *http.Transport（与全局实例分离）；
// 2. 当全局 http.DefaultTransport 被替换为非 *http.Transport 时不会 panic，且保留完整超时与连接池默认值。
func TestCloneDefaultTransport_ClonesOrFallsBackWithSafeTimeouts(t *testing.T) {
	tr := rest.CloneDefaultTransport()
	if tr == nil {
		t.Fatal("expected non-nil transport")
	}
	if orig, ok := http.DefaultTransport.(*http.Transport); ok && tr == orig {
		t.Fatal("expected CloneDefaultTransport to return a distinct clone, not the global instance")
	}

	orig := http.DefaultTransport
	http.DefaultTransport = customRoundTripper{}
	t.Cleanup(func() {
		http.DefaultTransport = orig
	})

	fb := rest.CloneDefaultTransport()
	if fb == nil {
		t.Fatal("expected non-nil fallback transport")
	}
	if fb.DialContext == nil {
		t.Error("expected fallback transport to configure DialContext timeout")
	}
	if fb.TLSHandshakeTimeout <= 0 {
		t.Errorf("expected positive TLSHandshakeTimeout, got %v", fb.TLSHandshakeTimeout)
	}
	if fb.IdleConnTimeout <= 0 {
		t.Errorf("expected positive IdleConnTimeout, got %v", fb.IdleConnTimeout)
	}
	if fb.MaxIdleConns <= 0 {
		t.Errorf("expected positive MaxIdleConns, got %d", fb.MaxIdleConns)
	}
}
