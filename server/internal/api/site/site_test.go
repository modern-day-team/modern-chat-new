package site

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
)

// TestSiteGetETagAnd304 /api/site 的轮询优化：首次返回带 ETag 的完整 JSON，
// 携带同一 ETag 的后续请求必须 304 且没有响应体。
func TestSiteGetETagAnd304(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewSiteHandler(nil, nil, nil, config.CallConfig{}, nil, nil)
	r := gin.New()
	r.GET("/api/site", h.Get)

	first := httptest.NewRecorder()
	r.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/api/site", nil))
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d, want 200", first.Code)
	}
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("first response missing ETag")
	}
	if !strings.Contains(first.Body.String(), `"name"`) {
		t.Fatalf("unexpected body: %s", first.Body.String())
	}
	if !strings.Contains(first.Body.String(), `"e2eeEnabled":true`) {
		t.Fatalf("site payload missing e2eeEnabled: %s", first.Body.String())
	}

	second := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/site", nil)
	req.Header.Set("If-None-Match", etag)
	r.ServeHTTP(second, req)
	if second.Code != http.StatusNotModified {
		t.Fatalf("second status = %d, want 304", second.Code)
	}
	if second.Body.Len() != 0 {
		t.Fatalf("304 must not carry a body, got %d bytes", second.Body.Len())
	}

	// 不匹配的 ETag 必须返回完整响应，避免错误命中缓存。
	third := httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/site", nil)
	req.Header.Set("If-None-Match", `"stale"`)
	r.ServeHTTP(third, req)
	if third.Code != http.StatusOK {
		t.Fatalf("stale etag status = %d, want 200", third.Code)
	}
}

// 强制中继必须依赖 TURN：没有 TURN 凭据时 iceTransportPolicy=relay 让浏览器
// 拿不到任何 candidate，连接永远建立不起来。resolveForceRelay 必须在此时降级。
func TestResolveForceRelay(t *testing.T) {
	cases := []struct {
		name       string
		wantRelay  bool
		turnIssued bool
		wantForce  bool
		wantPrompt bool
	}{
		{"未开强制中继", false, false, false, false},
		{"开了强制中继且有 TURN", true, true, true, false},
		{"开了强制中继但 TURN 不可用：必须降级并提示", true, false, false, true},
	}
	for _, c := range cases {
		force, unavailable := resolveForceRelay(c.wantRelay, c.turnIssued)
		if force != c.wantForce || unavailable != c.wantPrompt {
			t.Errorf("%s: got (%v,%v), want (%v,%v)", c.name, force, unavailable, c.wantForce, c.wantPrompt)
		}
	}
}
