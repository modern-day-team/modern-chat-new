package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func newRequestIDRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequestID())
	r.GET("/probe", func(c *gin.Context) {
		c.String(http.StatusOK, RequestIDFrom(c))
	})
	return r
}

// TestRequestIDGenerated 没有上游头时生成 32 位十六进制 ID，并回写响应头。
func TestRequestIDGenerated(t *testing.T) {
	r := newRequestIDRouter(t)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/probe", nil))

	got := w.Header().Get(RequestIDHeader)
	if len(got) != 32 {
		t.Fatalf("响应头 request id = %q，期望 32 位十六进制", got)
	}
	if !requestIDRe.MatchString(got) {
		t.Fatalf("生成的 id 不满足格式校验：%q", got)
	}
	if body := w.Body.String(); body != got {
		t.Fatalf("上下文里的 id = %q，与响应头 %q 不一致", body, got)
	}
}

// TestRequestIDHonorsUpstream 反代已经生成合法 ID 时必须沿用，
// 否则反代访问日志与应用日志对不上，关联就失去意义。
func TestRequestIDHonorsUpstream(t *testing.T) {
	r := newRequestIDRouter(t)
	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req.Header.Set(RequestIDHeader, "abc-123_def.456")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if got := w.Header().Get(RequestIDHeader); got != "abc-123_def.456" {
		t.Fatalf("应沿用上游 id，得到 %q", got)
	}
}

// TestRequestIDRejectsUnsafeInbound 非法上游值必须被替换：
// 换行会伪造日志行，引号会破坏结构化字段，过短过长都会污染日志。
func TestRequestIDRejectsUnsafeInbound(t *testing.T) {
	bad := []string{
		"short",                     // 少于 8 字符
		strings.Repeat("a", 65),     // 超过 64 字符
		"id with spaces",            // 含空格
		"evil\ninjected-log-line",   // 换行（日志注入）
		`quote"injection`,           // 引号
		"<script>alert(1)</script>", // 非常规字符
	}
	for _, in := range bad {
		r := newRequestIDRouter(t)
		req := httptest.NewRequest(http.MethodGet, "/probe", nil)
		req.Header.Set(RequestIDHeader, in)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		got := w.Header().Get(RequestIDHeader)
		if got == in {
			t.Fatalf("非法上游值 %q 被原样沿用", in)
		}
		if !requestIDRe.MatchString(got) {
			t.Fatalf("替换后的 id 仍不合法：%q", got)
		}
	}
}

// TestRequestIDUnique 两次请求不能拿到同一个 ID（否则关联等于没有）。
func TestRequestIDUnique(t *testing.T) {
	r := newRequestIDRouter(t)
	seen := map[string]bool{}
	for i := 0; i < 32; i++ {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/probe", nil))
		id := w.Header().Get(RequestIDHeader)
		if seen[id] {
			t.Fatalf("重复的 request id：%q", id)
		}
		seen[id] = true
	}
}

// TestRequestIDFromContext 标准 context 也要能取到同一个 ID（service 层用）。
func TestRequestIDFromContext(t *testing.T) {
	var captured string
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequestID())
	r.GET("/probe", func(c *gin.Context) {
		captured = RequestIDFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req.Header.Set(RequestIDHeader, "ctx-id-12345678")
	r.ServeHTTP(httptest.NewRecorder(), req)

	if captured != "ctx-id-12345678" {
		t.Fatalf("context 中的 id = %q", captured)
	}
	if got := RequestIDFromContext(context.Background()); got != "" {
		t.Fatalf("空 context 应返回空串，得到 %q", got)
	}
}
