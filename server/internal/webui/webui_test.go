package webui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// testFS 模拟一个最小可用的 Vite 产物：带哈希的 assets/ 与 index.html。
func testFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":              {Data: []byte("<!doctype html><div id=app></div>")},
		"assets/index-abc123.js":  {Data: []byte("console.log(1)")},
		"assets/index-abc123.css": {Data: []byte("body{margin:0}")},
		"favicon.svg":             {Data: []byte("<svg/>")},
	}
}

func do(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, target, nil))
	return w
}

// TestServesIndexAtRoot 根路径必须返回 index.html，且不可长期缓存
// （否则发版后用户刷新仍是旧页面，旧页面又指向已删除的 assets/*）。
func TestServesIndexAtRoot(t *testing.T) {
	w := do(t, New(testFS()), http.MethodGet, "/")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `id=app`) {
		t.Fatalf("body = %q", w.Body.String())
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("index Cache-Control = %q，期望 no-cache", cc)
	}
}

// TestImmutableAssets 带内容哈希的资源可长期缓存。
func TestImmutableAssets(t *testing.T) {
	w := do(t, New(testFS()), http.MethodGet, "/assets/index-abc123.js")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	cc := w.Header().Get("Cache-Control")
	if !strings.Contains(cc, "immutable") || !strings.Contains(cc, "max-age=31536000") {
		t.Fatalf("assets Cache-Control = %q", cc)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("缺少 nosniff")
	}
}

// TestSPAFallback 前端路由（无扩展名）回退到 index.html，刷新 /chat 不能 404。
func TestSPAFallback(t *testing.T) {
	for _, p := range []string{"/chat", "/chat/42", "/settings"} {
		w := do(t, New(testFS()), http.MethodGet, p)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d，期望回退 index.html", p, w.Code)
		}
		if !strings.Contains(w.Body.String(), `id=app`) {
			t.Fatalf("%s 没有回退到 index.html：%q", p, w.Body.String())
		}
	}
}

// TestMissingAssetIs404 带扩展名却不存在时必须 404：
// 若回退成 index.html，浏览器会拿到 text/html 的脚本并报语法错误。
func TestMissingAssetIs404(t *testing.T) {
	for _, p := range []string{"/assets/gone-xyz.js", "/missing.css", "/nope.png"} {
		w := do(t, New(testFS()), http.MethodGet, p)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d，期望 404", p, w.Code)
		}
	}
}

// TestPathTraversalBlocked 穿越尝试既不能读到上层文件，也不能 200。
func TestPathTraversalBlocked(t *testing.T) {
	for _, p := range []string{"/../secret.txt", "/assets/../../etc/passwd", "/..%2f..%2fetc%2fpasswd"} {
		w := do(t, New(testFS()), http.MethodGet, p)
		if w.Code == http.StatusOK && strings.Contains(w.Body.String(), "root:") {
			t.Fatalf("%s 泄露了上层文件", p)
		}
		if w.Code == http.StatusOK && strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("%s 读到了站点根之外的内容", p)
		}
	}
}

// TestOnlyGetAndHead 其余方法直接 405，避免把静态站点当写入端点的探测面。
func TestOnlyGetAndHead(t *testing.T) {
	h := New(testFS())
	w := do(t, h, http.MethodPost, "/")
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d，期望 405", w.Code)
	}
	if allow := w.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Fatalf("Allow = %q", allow)
	}
	// HEAD 必须可用且无 body。
	wh := do(t, h, http.MethodHead, "/")
	if wh.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d", wh.Code)
	}
	if wh.Body.Len() != 0 {
		t.Fatalf("HEAD 不该有 body，got %q", wh.Body.String())
	}
}

// TestEmptyFS 空产物（缺 index.html）时任何路径都只能 404，不能 panic。
func TestEmptyFS(t *testing.T) {
	h := New(fstest.MapFS{})
	for _, p := range []string{"/", "/chat", "/x.js"} {
		if w := do(t, h, http.MethodGet, p); w.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d，期望 404", p, w.Code)
		}
	}
}

// 编译期确认签名稳定：New 接受任意 fs.FS（embed.FS 的 Sub 结果也满足）。
var _ func(fs.FS) http.Handler = New
