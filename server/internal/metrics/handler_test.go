package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRenderHTTPSeriesSorted(t *testing.T) {
	counts := map[counterKey]*atomic.Uint64{}
	for key, value := range map[counterKey]uint64{
		{Method: http.MethodGet, Path: "/b", Status: "OK"}:                    3,
		{Method: http.MethodPost, Path: "/a", Status: "Bad Request"}:          2,
		{Method: http.MethodGet, Path: "/a", Status: "OK"}:                    1,
		{Method: http.MethodGet, Path: "/a", Status: "Internal Server Error"}: 4,
	} {
		counter := new(atomic.Uint64)
		counter.Store(value)
		counts[key] = counter
	}
	saved := map[counterKey]*atomic.Uint64{}
	httpCounts.Range(func(k, v any) bool {
		saved[k.(counterKey)] = v.(*atomic.Uint64)
		return true
	})
	setHTTPCounts(counts)
	t.Cleanup(func() { setHTTPCounts(saved) })

	out := render()
	start := strings.Index(out, "# HELP modernchat_http_requests_total")
	// 计数器族之后紧跟路由级耗时直方图，因此这一段以它作为结束边界
	end := strings.Index(out, "# HELP modernchat_http_request_duration_seconds")
	if start < 0 || end <= start {
		t.Fatalf("HTTP metrics section not found:\n%s", out)
	}
	want := "# HELP modernchat_http_requests_total HTTP 请求总数（按路由与状态码）\n" +
		"# TYPE modernchat_http_requests_total counter\n" +
		"modernchat_http_requests_total{method=\"GET\",path=\"/a\",status=\"Internal Server Error\"} 4\n" +
		"modernchat_http_requests_total{method=\"GET\",path=\"/a\",status=\"OK\"} 1\n" +
		"modernchat_http_requests_total{method=\"POST\",path=\"/a\",status=\"Bad Request\"} 2\n" +
		"modernchat_http_requests_total{method=\"GET\",path=\"/b\",status=\"OK\"} 3\n"
	if got := out[start:end]; got != want {
		t.Fatalf("HTTP metrics mismatch:\n--- got ---\n%s--- want ---\n%s", got, want)
	}
}

func TestHandlerTokenPolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name       string
		token      string
		allowEmpty bool
		auth       string
		remote     string
		want       int
	}{
		{name: "production without token is closed", want: http.StatusUnauthorized},
		// 开发环境只在回环地址无 token 放行；来自内网的匿名请求仍拒绝
		{name: "development non-loopback without token is closed", allowEmpty: true, remote: "203.0.113.5:1234", want: http.StatusUnauthorized},
		{name: "development loopback without token is open", allowEmpty: true, remote: "127.0.0.1:1234", want: http.StatusOK},
		{name: "configured token requires bearer", token: "secret", want: http.StatusUnauthorized},
		{name: "configured token accepts bearer", token: "secret", auth: "Bearer secret", want: http.StatusOK},
		{name: "wrong bearer rejected", token: "secret", auth: "Bearer wrong", want: http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/metrics", nil)
			if tc.remote != "" {
				c.Request.RemoteAddr = tc.remote
			}
			if tc.auth != "" {
				c.Request.Header.Set("Authorization", tc.auth)
			}
			Handler(tc.token, tc.allowEmpty)(c)
			if w.Code != tc.want {
				t.Fatalf("want %d, got %d", tc.want, w.Code)
			}
		})
	}
}
