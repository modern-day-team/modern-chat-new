package site

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/voicegw"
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

// TURN 凭据缓存：同一网关且在有效期内复用；换网关或临近过期不再复用。
func TestTurnCredentialCache(t *testing.T) {
	h := &SiteHandler{}
	future := time.Now().Add(30 * time.Minute).Unix()
	cred := voicegw.Credential{Username: "1:bob", Credential: "c", URLs: []string{"turn:1.2.3.4:3478"}, ExpiresAt: future}
	h.cachedTurnPut(7, "https://gw.example", cred)
	if got, ok := h.cachedTurnGet(7, "https://gw.example"); !ok || got.Username != "1:bob" {
		t.Fatalf("期望命中缓存，实际 ok=%v got=%+v", ok, got)
	}
	if _, ok := h.cachedTurnGet(8, "https://gw.example"); ok {
		t.Fatal("不同用户不应共用缓存")
	}
	if _, ok := h.cachedTurnGet(7, "https://other.example"); ok {
		t.Fatal("网关地址变化后旧凭据不应复用")
	}
	// 临近过期（< 5 分钟）不缓存、也不复用
	h.cachedTurnPut(9, "https://gw.example", voicegw.Credential{Username: "old", ExpiresAt: time.Now().Add(2 * time.Minute).Unix()})
	if _, ok := h.cachedTurnGet(9, "https://gw.example"); ok {
		t.Fatal("临近过期的凭据不应复用")
	}
}
