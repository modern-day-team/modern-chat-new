package router

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestAvatarsRouteIsPublic 头像路由必须不依赖登录态：其它账号与 CDN 回源都不带
// Cookie/JWT，被拦成 401 就会全部回落默认头像。
func TestAvatarsRouteIsPublic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "2026", "12"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := []byte("\x89PNG\r\n\x1a\navatar-bytes")
	if err := os.WriteFile(filepath.Join(base, "2026", "12", "a.png"), want, 0o644); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	serve := func(c *gin.Context) {
		rel := c.Param("filepath")
		for len(rel) > 0 && rel[0] == '/' {
			rel = rel[1:]
		}
		servePublicFile(c, base, rel)
	}
	r.GET("/avatars/*filepath", serve)
	r.HEAD("/avatars/*filepath", serve)

	// 不带任何 Cookie / Authorization，必须直接 200
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/avatars/2026/12/a.png", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("anonymous avatar GET = %d, want 200", w.Code)
	}
	if w.Body.Len() != len(want) {
		t.Fatalf("avatar body length = %d, want %d", w.Body.Len(), len(want))
	}

	// 缓存头要允许 CDN / 浏览器直接复用
	if cc := w.Header().Get("Cache-Control"); cc == "" || !strings.Contains(cc, "public") {
		t.Fatal("missing Cache-Control on avatar response")
	}

	// 目录穿越必须被挡住
	for _, p := range []string{"/avatars/../../etc/passwd", "/avatars/2026/12/.hidden"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		if w.Code == http.StatusOK {
			t.Fatalf("unsafe avatar path %q returned 200", p)
		}
	}
}
