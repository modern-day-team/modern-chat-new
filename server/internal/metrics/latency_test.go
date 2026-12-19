package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// resetLatency 清空路由级耗时序列，避免用例之间互相污染。
func resetLatency() {
	latencyMu.Lock()
	latencies = map[latencyKey]*hist{}
	latencyMu.Unlock()
	latencyDropped.Store(0)
}

// TestHTTPLatencyPerRoute 同一路由的多次观测要累加到同一条 series 上，
// 不同路由互不干扰（否则 P95 会被别的接口摊平）。
func TestHTTPLatencyPerRoute(t *testing.T) {
	resetLatency()
	ObserveHTTPLatency(http.MethodGet, "/api/conversations", 10*time.Millisecond)
	ObserveHTTPLatency(http.MethodGet, "/api/conversations", 800*time.Millisecond)
	ObserveHTTPLatency(http.MethodPost, "/api/messages", 3*time.Second)

	out := render()
	vals := map[string]uint64{}
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "modernchat_http_request_duration_seconds_count{") {
			continue
		}
		switch {
		case strings.Contains(line, `path="/api/conversations"`):
			vals["conv"] = parseTrailingUint(t, line)
		case strings.Contains(line, `path="/api/messages"`):
			vals["msg"] = parseTrailingUint(t, line)
		}
	}
	if vals["conv"] != 2 {
		t.Fatalf("/api/conversations count = %d, want 2", vals["conv"])
	}
	if vals["msg"] != 1 {
		t.Fatalf("/api/messages count = %d, want 1", vals["msg"])
	}
	if !strings.Contains(out, `modernchat_http_request_duration_seconds_bucket{method="GET",path="/api/conversations",le="+Inf"} 2`) {
		t.Fatalf("缺少 +Inf 桶或标签格式不对：\n%s", out)
	}
}

// TestHTTPLatencySeriesCap series 超过上限后丢弃新序列并计数，
// 不能无限增长（Prometheus 的 series 数是有限资源）。
func TestHTTPLatencySeriesCap(t *testing.T) {
	resetLatency()
	for i := 0; i < maxLatencySeries+20; i++ {
		ObserveHTTPLatency(http.MethodGet, "/api/dyn/"+strings.Repeat("x", i%5)+string(rune('a'+i%26))+itoa(i), time.Millisecond)
	}
	latencyMu.RLock()
	n := len(latencies)
	latencyMu.RUnlock()
	if n > maxLatencySeries {
		t.Fatalf("series 数 %d 超过上限 %d", n, maxLatencySeries)
	}
	if got := latencyDropped.Load(); got == 0 {
		t.Fatal("超限后应累加 dropped 计数，否则静默丢数据无法被发现")
	}
	if !strings.Contains(render(), "modernchat_http_latency_dropped_series_total ") {
		t.Fatal("dropped 指标没有导出")
	}
}

// TestMiddlewareRecordsLatency 端到端：中间件要按 FullPath（路由模板）记账，
// 而不是真实 URL——否则 /api/conversations/123 每条都会新开一条 series。
func TestMiddlewareRecordsLatency(t *testing.T) {
	resetLatency()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Middleware())
	r.GET("/api/conversations/:id", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, id := range []string{"1", "2", "3"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/conversations/"+id, nil))
	}
	latencyMu.RLock()
	defer latencyMu.RUnlock()
	if len(latencies) != 1 {
		t.Fatalf("三条不同 id 的请求应聚合成 1 条 series，实际 %d", len(latencies))
	}
	for k := range latencies {
		if k.Path != "/api/conversations/:id" {
			t.Fatalf("series path = %q，应为路由模板", k.Path)
		}
	}
}

// TestMiddlewareConcurrentSafe 并发写同一 series 不能丢计数或竞态
// （CI 用 -race 跑，这条同时验证原子计数是否有数据竞争）。
func TestMiddlewareConcurrentSafe(t *testing.T) {
	resetLatency()
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ObserveHTTPLatency(http.MethodGet, "/api/concurrent", time.Millisecond)
		}()
	}
	wg.Wait()
	latencyMu.RLock()
	h := latencies[latencyKey{Method: http.MethodGet, Path: "/api/concurrent"}]
	latencyMu.RUnlock()
	if h == nil || h.total.Load() != 64 {
		t.Fatalf("并发观测丢失：total = %v，want 64", h.total.Load())
	}
}

func parseTrailingUint(t *testing.T, line string) uint64 {
	t.Helper()
	idx := strings.LastIndex(line, " ")
	if idx < 0 {
		t.Fatalf("行格式异常：%s", line)
	}
	var v uint64
	for _, ch := range strings.TrimSpace(line[idx+1:]) {
		if ch < '0' || ch > '9' {
			t.Fatalf("行尾不是整数：%s", line)
		}
		v = v*10 + uint64(ch-'0')
	}
	return v
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var buf []byte
	for i > 0 {
		buf = append([]byte{byte('0' + i%10)}, buf...)
		i /= 10
	}
	return string(buf)
}
