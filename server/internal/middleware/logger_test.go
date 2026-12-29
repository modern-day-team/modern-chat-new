package middleware

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestLoggerAttrsOrderAndFields 固定请求日志的字段与顺序。
//
// 这些属性由 slog.LogAttrs + 栈上 Attr 数组装配（不再走 []any 装箱与
// append([]any{...}, attrs...) 的整切片复制）。本用例守住两件事：
//  1. 输出格式与属性顺序与旧实现逐字一致（request_id 必须排在最前，
//     用户报障时给的往往就是这一个值）；
//  2. uid / errors 只在存在时追加。
func TestLoggerAttrsOrderAndFields(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{} // 去掉时间戳，断言才稳定
			}
			return a
		},
	})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequestID(), Logger())
	r.GET("/probe", func(c *gin.Context) {
		c.Set("uid", uint(7))
		_ = c.Error(errors.New("boom"))
		c.String(http.StatusOK, "ok")
	})

	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req.Header.Set(RequestIDHeader, "fixed-request-id-1234")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	line := strings.TrimSpace(buf.String())
	wantOrder := []string{
		"msg=http",
		"request_id=fixed-request-id-1234",
		"method=GET",
		"path=/probe",
		"status=200",
		"duration_ms=",
		"ip=",
		"uid=7",
		"errors=",
	}
	pos := 0
	for _, want := range wantOrder {
		idx := strings.Index(line[pos:], want)
		if idx < 0 {
			t.Fatalf("日志缺少字段 %q 或顺序不对：\n%s", want, line)
		}
		pos += idx + len(want)
	}
	// 非慢请求不带 slow 标记（慢请求才追加）
	if strings.Contains(line, "slow=") {
		t.Fatalf("普通请求不应带 slow 字段：\n%s", line)
	}
}

// TestLoggerWithoutRequestID 没有关联 ID（未挂 RequestID 中间件）时
// 第一个字段直接是 method，不能留下空的 request_id。
func TestLoggerWithoutRequestID(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Logger())
	r.GET("/probe", func(c *gin.Context) { c.Status(http.StatusNotFound) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/probe", nil))

	line := strings.TrimSpace(buf.String())
	if strings.Contains(line, "request_id") {
		t.Fatalf("没有关联 ID 时不应输出 request_id：\n%s", line)
	}
	if !strings.Contains(line, "status=404") {
		t.Fatalf("状态码未记录：\n%s", line)
	}
}

// TestNewRequestIDConcurrent 并发取 ID 不能重复、不能有数据竞争
// （CI 用 -race 跑）。ID 生成保持逐请求 crypto/rand.Read：Go 1.24+ 的
// crypto/rand 已是进程内 DRBG，批量取随机在 4 核并行下没有收益（见设计文档 §14.9）。
func TestNewRequestIDConcurrent(t *testing.T) {
	const workers, perWorker = 16, 200
	var mu sync.Mutex
	seen := make(map[string]bool, workers*perWorker)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([]string, 0, perWorker)
			for j := 0; j < perWorker; j++ {
				local = append(local, newRequestID())
			}
			mu.Lock()
			for _, id := range local {
				if seen[id] {
					t.Errorf("并发取到重复 id：%q", id)
				}
				seen[id] = true
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(seen) != workers*perWorker {
		t.Fatalf("共取到 %d 个不同 id，期望 %d", len(seen), workers*perWorker)
	}
}
