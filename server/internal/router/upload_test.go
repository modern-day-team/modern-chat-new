package router

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestServeUploadFile 上传文件由 ServeContent 直接发送：
// 目录/不存在/越界一律 404，普通文件带 ETag、支持 304 与 Range。
func TestServeUploadFile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.jpg"), []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	serveMethod := func(rel string, hdr map[string]string, method string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, "/uploads/"+rel, nil)
		for k, v := range hdr {
			c.Request.Header.Set(k, v)
		}
		serveUploadFile(c, root, rel)
		return w
	}
	serve := func(rel string, hdr map[string]string) *httptest.ResponseRecorder {
		return serveMethod(rel, hdr, http.MethodGet)
	}

	first := serve("a.jpg", nil)
	if first.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", first.Code)
	}
	if first.Body.String() != "0123456789" {
		t.Fatalf("body = %q", first.Body.String())
	}
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	if cc := first.Header().Get("Cache-Control"); cc == "" {
		t.Fatal("missing Cache-Control")
	}

	// HEAD 只允许响应头，绝不能写 body。
	head := serveMethod("a.jpg", nil, http.MethodHead)
	if head.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", head.Code)
	}
	if head.Body.Len() != 0 {
		t.Fatalf("HEAD must not write a body, got %d bytes", head.Body.Len())
	}
	if cl := head.Header().Get("Content-Length"); cl != "10" {
		t.Fatalf("HEAD Content-Length = %q, want 10", cl)
	}

	notModified := serve("a.jpg", map[string]string{"If-None-Match": etag})
	if notModified.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match status = %d, want 304", notModified.Code)
	}
	if notModified.Body.Len() != 0 {
		t.Fatalf("304 must not carry a body, got %q", notModified.Body.String())
	}

	ranged := serve("a.jpg", map[string]string{"Range": "bytes=0-0"})
	if ranged.Code != http.StatusPartialContent {
		t.Fatalf("Range status = %d, want 206", ranged.Code)
	}
	if ranged.Body.String() != "0" {
		t.Fatalf("Range body = %q", ranged.Body.String())
	}

	// 目录不能被列出，缺失文件与越界路径一律 404。
	for _, rel := range []string{"sub", "missing.jpg", "../a.jpg"} {
		if w := serve(rel, nil); w.Code != http.StatusNotFound {
			t.Fatalf("serve(%q) status = %d, want 404", rel, w.Code)
		}
	}
}
