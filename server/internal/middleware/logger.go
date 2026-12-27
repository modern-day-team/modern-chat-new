// Package middleware HTTP 中间件：日志、鉴权、封禁、限流。
package middleware

import (
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"
)

// slowRequest 慢请求阈值：超过则额外告警（排查性能问题的第一手线索）。
const slowRequest = 500 * time.Millisecond

// maxLogAttrs 是单条请求日志最多携带的属性数：
// request_id + method/path/status/duration_ms/ip + uid + errors + slow = 9。
const maxLogAttrs = 10

// Logger 结构化请求日志：method path status duration uid ip。
// 级别按结果分级：5xx → error，4xx → warn，慢请求 → warn，其余 info。
//
// 属性用栈上定长数组 + slog.Attr + LogAttrs 装配：
// 旧的 []any 写法每个请求要分配两次切片（字面量一次，request_id 插到最前时
// append([]any{...}, attrs...) 再复制一次），且数字要装箱成 any；
// LogAttrs 直接收 Attr，两个开销一起省掉，输出格式与属性顺序完全不变。
func Logger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		status := c.Writer.Status()
		cost := time.Since(start)
		var buf [maxLogAttrs]slog.Attr
		attrs := buf[:0]
		// 关联 ID 放在最前面：用户报障时给的往往就是这一个值，
		// 日志里没有它就只能靠时间窗口猜。
		if id := RequestIDFrom(c); id != "" {
			attrs = append(attrs, slog.String("request_id", id))
		}
		attrs = append(attrs,
			slog.String("method", c.Request.Method),
			slog.String("path", c.Request.URL.Path),
			slog.Int("status", status),
			slog.Int64("duration_ms", cost.Milliseconds()),
			slog.String("ip", c.ClientIP()),
		)
		if v, ok := c.Get("uid"); ok {
			attrs = append(attrs, slog.Any("uid", v))
		}
		if len(c.Errors) > 0 {
			attrs = append(attrs, slog.String("errors", c.Errors.String()))
		}

		level := slog.LevelInfo
		switch {
		case status >= 500:
			level = slog.LevelError
		case status >= 400:
			level = slog.LevelWarn
		}
		if cost >= slowRequest {
			attrs = append(attrs, slog.Bool("slow", true))
			if level < slog.LevelWarn {
				level = slog.LevelWarn
			}
		}
		slog.Default().LogAttrs(c.Request.Context(), level, "http", attrs...)
	}
}
