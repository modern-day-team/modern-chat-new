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
		rel := strings.TrimPrefix(c.Param("filepath"), "/")
		if !isSafeAvatarRel(rel) {
			c.Status(http.StatusNotFound)
			return
		}
		servePublicFile(c, base, rel)
	}
	r.GET("/avatars/*filepath", serve)
	r.HEAD("/avatars/*filepath", serve)

	// 不带任何 Cookie / Authorization，必须直接 200
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/avatars/2026/12/a.png", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("anonymous avatar GET = %d, want 200", w.Code)
	}
	if w.Body.Len() != len(want) {
		t.Fatalf("avatar body length = %d, want %d", w.Body.Len(), len(want))
	}

	// 缓存头要允许 CDN / 浏览器直接复用
	cc := w.Header().Get("Cache-Control")
	if cc == "" || !strings.Contains(cc, "public") {
		t.Fatalf("Cache-Control = %q, want public", cc)
	}
	if v := w.Header().Get("Vary"); strings.Contains(v, "Cookie") {
		t.Fatalf("Vary = %q, must not vary on Cookie for public avatars", v)
	}

	// 目录穿越、点文件与非法字符必须被挡住
	for _, p := range []string{
		"/avatars/../../etc/passwd",
		"/avatars/2026/12/.hidden",
		"/avatars/2026/12/a%00.png",
		"/avatars/",
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		if w.Code == http.StatusOK {
			t.Fatalf("unsafe avatar path %q returned 200", p)
		}
	}
}

// TestIsSafeAvatarRel 白名单必须只放行安全字符，避免把任意请求路径拼进磁盘路径。
func TestIsSafeAvatarRel(t *testing.T) {
	for _, ok := range []string{"a.png", "2026/12/a_b-c.webp", "2026/12/abc123.jpg"} {
		if !isSafeAvatarRel(ok) {
			t.Fatalf("isSafeAvatarRel(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{
		"", "/a.png", "a/../b.png", "a//b.png", "a/./b.png", ".hidden", "a/b/",
		"a b.png", "a\\b.png", "c:/a.png", "a%2e%2e/b", "a\x00b",
	} {
		if isSafeAvatarRel(bad) {
			t.Fatalf("isSafeAvatarRel(%q) = true, want false", bad)
		}
	}
}
