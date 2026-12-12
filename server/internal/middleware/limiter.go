package middleware

import (
	"log/slog"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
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
	// maxEntries 防止匿名来源轮换 IP 时 map 无界增长；超过后淘汰最久未访问项。
	maxEntries int
}

const limiterMaxEntries = 100000

// NewLimiterStore 每分钟 perMin 次、突发 burst。
// 每 10 分钟只清理超过 30 分钟未访问的空闲桶，活跃桶的令牌不会被重置。
func NewLimiterStore(perMin, burst int) *LimiterStore {
	l := &LimiterStore{
		items:      make(map[string]*limiterEntry),
		perMin:     rate.Limit(float64(perMin) / 60.0),
		burst:      burst,
		maxEntries: limiterMaxEntries,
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
		if len(l.items) >= l.maxEntries {
			l.evictLocked(now)
		}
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

// evictLocked 先清空闲项；仍超限时按最后访问时间淘汰最旧的 10%，保证 map 有界。
// 不能随机删 map 元素：那样可能删掉正在计数的桶，让攻击者靠键洪水重置配额。
func (l *LimiterStore) evictLocked(now time.Time) {
	cutoff := now.Add(-30 * time.Minute)
	for key, e := range l.items {
		if e.last.Before(cutoff) {
			delete(l.items, key)
		}
	}
	if len(l.items) < l.maxEntries {
		return
	}
	target := len(l.items) - l.maxEntries + l.maxEntries/10 + 1
	if target <= 0 {
		return
	}
	type victim struct {
		key  string
		last time.Time
	}
	victims := make([]victim, 0, len(l.items))
	for key, e := range l.items {
		victims = append(victims, victim{key: key, last: e.last})
	}
	sort.Slice(victims, func(i, j int) bool { return victims[i].last.Before(victims[j].last) })
	for i := 0; i < target && i < len(victims); i++ {
		delete(l.items, victims[i].key)
	}
}

// NormalizeIP 把 IPv6 归一到 /64，避免攻击者在单个前缀内轮换地址刷桶。
func NormalizeIP(raw string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return strings.TrimSpace(raw)
	}
	if addr.Is6() && !addr.Is4In6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}

// KeyByIP 按 IP 限流（登录/注册/找回）。
func KeyByIP(c *gin.Context) string { return "ip:" + NormalizeIP(c.ClientIP()) }

// KeyByUID 按用户限流（发消息 / 插件安装；须置于 Auth 之后）。
func KeyByUID(c *gin.Context) string {
	if u := UserFrom(c); u != nil {
		return "u:" + strconv.FormatUint(uint64(u.ID), 10)
	}
	return "ip:" + c.ClientIP()
}
