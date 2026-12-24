package router

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/avatar"
)

// TestAvatarsRouteIsPublic 直接调用生产注册函数 registerAvatarRoutes，
// 确保真实路由没有被加上鉴权中间件、没漏 HEAD，且缓存头为 public。
func TestAvatarsRouteIsPublic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dataDir := t.TempDir()
	base := filepath.Join(dataDir, "avatars", "2026", "12")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	want := []byte("\x89PNG\r\n\x1a\navatar-bytes")
	if err := os.WriteFile(filepath.Join(base, "a.png"), want, 0o644); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	registerAvatarRoutes(r, dataDir)

	// 不带任何 Cookie / Authorization，必须直接 200
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/avatars/2026/12/a.png", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("anonymous avatar GET = %d, want 200", w.Code)
	}
	if w.Body.Len() != len(want) {
		t.Fatalf("avatar body length = %d, want %d", w.Body.Len(), len(want))
	}

	// HEAD 必须被注册
	wh := httptest.NewRecorder()
	r.ServeHTTP(wh, httptest.NewRequest(http.MethodHead, "/avatars/2026/12/a.png", nil))
	if wh.Code != http.StatusOK {
		t.Fatalf("anonymous avatar HEAD = %d, want 200", wh.Code)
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
		"/avatars/2026/12/evil.html",
		"/avatars/2026/12/evil.svg",
		"/avatars/2026/12/note.txt",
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
		if !avatar.IsSafeRel(ok) {
			t.Fatalf("avatar.IsSafeRel(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{
		"", "/a.png", "a/../b.png", "a//b.png", "a/./b.png", ".hidden", "a/b/",
		"a b.png", "a\\b.png", "c:/a.png", "a%2e%2e/b", "a\x00b",
	} {
		if avatar.IsSafeRel(bad) {
			t.Fatalf("avatar.IsSafeRel(%q) = true, want false", bad)
		}
	}
}
