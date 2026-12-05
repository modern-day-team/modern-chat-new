package middleware

import (
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

// Limiter 限流后端：内存（单实例）或 Redis（多实例共享配额）。
type Limiter interface {
	// Allow 是否放行；实现应在自身故障时放行（fail-open），避免限流组件拖垮服务。
	Allow(key string) bool
}

// limiterEntry 保存一个 key 的令牌桶与最后访问时间。
// 不再整体清空 map：整体重建会让对齐边界的调用者拿到双倍配额。
type limiterEntry struct {
	lim  *rate.Limiter
	last time.Time
}

// LimiterStore 内存令牌桶集合（按 key 分桶），按空闲时间惰性清理。
type LimiterStore struct {
	mu     sync.Mutex
	items  map[string]*limiterEntry
	perMin rate.Limit
	burst  int
}

// NewLimiterStore 每分钟 perMin 次、突发 burst。
// 每 10 分钟只清理超过 30 分钟未访问的空闲桶，活跃桶的令牌不会被重置。
func NewLimiterStore(perMin, burst int) *LimiterStore {
	l := &LimiterStore{
		items:  make(map[string]*limiterEntry),
		perMin: rate.Limit(float64(perMin) / 60.0),
		burst:  burst,
	}
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			l.mu.Lock()
			cutoff := time.Now().Add(-30 * time.Minute)
			for key, e := range l.items {
				if e.last.Before(cutoff) {
					delete(l.items, key)
				}
			}
			l.mu.Unlock()
		}
	}()
	return l
}

// Allow 是否放行。
func (l *LimiterStore) Allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	e, ok := l.items[key]
	if !ok {
		e = &limiterEntry{lim: rate.NewLimiter(l.perMin, l.burst)}
		l.items[key] = e
	}
	e.last = now
	lim := e.lim
	l.mu.Unlock()
	return lim.Allow()
}

// RateLimit REST 限流中间件；keyFn 决定按 IP 还是按用户。
func RateLimit(l Limiter, keyFn func(c *gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := keyFn(c)
		if !l.Allow(key) {
			// 限流命中是安全事件（撞库/刷接口的早期信号），单独记 warn
			slog.Warn("rate limited",
				"key", key,
				"method", c.Request.Method,
				"path", c.FullPath(),
				"ip", c.ClientIP(),
			)
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "操作过于频繁，请稍后再试"})
			return
		}
		c.Next()
	}
}

// KeyByIP 按 IP 限流（登录/注册/找回）。
func KeyByIP(c *gin.Context) string { return "ip:" + c.ClientIP() }

// KeyByUID 按用户限流（发消息 / 插件安装；须置于 Auth 之后）。
func KeyByUID(c *gin.Context) string {
	if u := UserFrom(c); u != nil {
		return "u:" + strconv.FormatUint(uint64(u.ID), 10)
	}
	return "ip:" + c.ClientIP()
}
