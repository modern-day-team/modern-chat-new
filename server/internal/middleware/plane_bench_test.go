package middleware_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/metrics"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
)

func newPlaneRouter(withLogger bool) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(middleware.RequestID())
	if withLogger {
		r.Use(middleware.Logger())
	}
	r.Use(metrics.Middleware())
	r.Use(middleware.SecurityHeaders())
	r.Use(middleware.BodyLimit(1<<20, map[string]int64{}))
	r.GET("/api/ping", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	return r
}

// 请求平面（中间件链）固定开销基准：不含业务 handler、不连数据库。
// 回归护栏：全链路 ns/op 与 allocs/op 记在 docs/architecture/设计文档.md §14.9，
// 改中间件后跑一遍就能看出有没有把固定开销打回去。
func BenchmarkPlaneFull(b *testing.B) {
	benchPlane(b, newPlaneRouter(true))
}

func BenchmarkPlaneNoLogger(b *testing.B) {
	benchPlane(b, newPlaneRouter(false))
}

func benchPlane(b *testing.B, r *gin.Engine) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prev)
	req := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	w := httptest.NewRecorder()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.ServeHTTP(w, req)
	}
}

// BenchmarkLoggerAttrs 是当前实现：栈上 [10]slog.Attr + LogAttrs。
func BenchmarkLoggerAttrs(b *testing.B) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prev)
	attrs := []slog.Attr{
		slog.String("request_id", "0123456789abcdef0123456789abcdef"),
		slog.String("method", "GET"),
		slog.String("path", "/api/ping"),
		slog.Int("status", 200),
		slog.Int64("duration_ms", 1),
		slog.String("ip", "127.0.0.1"),
		slog.Any("uid", uint(7)),
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		slog.Default().LogAttrs(ctx, slog.LevelInfo, "http", attrs...)
	}
}

// BenchmarkLoggerAnyArgs 是对照组：旧实现的 []any + 两次切片分配。
func BenchmarkLoggerAnyArgs(b *testing.B) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prev)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		attrs := []any{
			"method", "GET",
			"path", "/api/ping",
			"status", 200,
			"duration_ms", int64(1),
			"ip", "127.0.0.1",
		}
		attrs = append([]any{"request_id", "0123456789abcdef0123456789abcdef"}, attrs...)
		attrs = append(attrs, "uid", uint(7))
		slog.Log(ctx, slog.LevelInfo, "http", attrs...)
	}
}
