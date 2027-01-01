package middleware

import (
	"log/slog"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
//
// last 用原子纳秒时间戳而不是普通字段：读路径要无锁更新它。
// （桶本身的计时状态由 rate.Limiter 内部的锁保护，那是按 key 隔离的，
// 不会像之前的全局表锁那样让不同 key 互相阻塞。）
type limiterEntry struct {
	lim  *rate.Limiter
	last atomic.Int64
}

// LimiterStore 内存令牌桶集合（按 key 分桶），按空闲时间惰性清理。
//
// 读路径不取全局锁：命中已有桶时只有一次 sync.Map.Load 与一次原子写入。
// 此前所有调用点（登录/注册/找回的按 IP 限流、发消息的按用户限流、
// 插件安装……）共用一把 sync.Mutex，同一时刻只有一个 goroutine 能在表里查桶；
// 实测 8 核下不同 key 的 Allow 从 133ns 退化到 217ns（互斥锁在核间往返）。
// 现在跨 key 完全并行，只有「首次建桶」（每个 key 一生一次）与「有界淘汰」
// 才走 insertMu，这两条都在慢路径上。
type LimiterStore struct {
	perMin     rate.Limit
	burst      int
	maxEntries int
	items      sync.Map // string -> *limiterEntry
	// count 与 items 同步增减，供「有界」判定与导出用（sync.Map 没有 Len）。
	count atomic.Int64
	// insertMu 只保护「上限判定 + 插入」与淘汰；读路径不取。
	insertMu sync.Mutex
	// stopCh / doneCh 用于 Stop 终止后台清扫 goroutine，避免被替换或测试用实例永久驻留。
	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

const (
	// limiterMaxEntries 防止匿名来源轮换 IP 时键表无界增长。
	limiterMaxEntries = 100000
	// limiterIdleTTL 空闲桶的保留时长：超过即回收（活跃桶的令牌不会被重置）。
	limiterIdleTTL = 30 * time.Minute
	// limiterSweepInterval 周期清理间隔，只收尾空闲桶，不影响配额判定。
	limiterSweepInterval = 10 * time.Minute
)

// NewLimiterStore 每分钟 perMin 次、突发 burst。
func NewLimiterStore(perMin, burst int) *LimiterStore {
	l := &LimiterStore{
		perMin:     rate.Limit(float64(perMin) / 60.0),
		burst:      burst,
		maxEntries: limiterMaxEntries,
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
	}
	go func() {
		defer close(l.doneCh)
		ticker := time.NewTicker(limiterSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				l.sweep(time.Now().UnixNano())
			case <-l.stopCh:
				return
			}
		}
	}()
	return l
}

// Stop 停止后台周期清扫 goroutine（幂等，并发安全）。
// 停止后 Allow 仍可正常使用，只是不再自动回收空闲桶；
// 用于测试回收与构造后被共享限流器替换的兜底实例。
func (l *LimiterStore) Stop() {
	l.stopOnce.Do(func() {
		close(l.stopCh)
		<-l.doneCh
	})
}

// Allow 是否放行。
func (l *LimiterStore) Allow(key string) bool {
	now := time.Now().UnixNano()
	e, ok := l.load(key)
	if !ok {
		e = l.entryFor(key, now)
	}
	e.last.Store(now)
	return e.lim.Allow()
}

func (l *LimiterStore) load(key string) (*limiterEntry, bool) {
	v, ok := l.items.Load(key)
	if !ok {
		return nil, false
	}
	return v.(*limiterEntry), true
}

// entryFor 取或新建某个 key 的桶（慢路径：每个 key 一生只在首次请求走一次）。
func (l *LimiterStore) entryFor(key string, now int64) *limiterEntry {
	l.insertMu.Lock()
	defer l.insertMu.Unlock()
	// 双重检查：并发首次请求只建一个桶，令牌额度不会被复制成多份。
	if e, ok := l.load(key); ok {
		return e
	}
	if l.count.Load() >= int64(l.maxEntries) {
		l.evictLocked(now)
	}
	e := &limiterEntry{lim: rate.NewLimiter(l.perMin, l.burst)}
	e.last.Store(now)
	l.items.Store(key, e)
	l.count.Add(1)
	return e
}

// removeLocked 删除一个条目并同步计数。调用方须持有 insertMu。
func (l *LimiterStore) removeLocked(key any) {
	if _, loaded := l.items.LoadAndDelete(key); loaded {
		l.count.Add(-1)
	}
}

// sweep 周期清理：只回收长期未访问的桶，活跃桶的令牌不会被重置。
func (l *LimiterStore) sweep(now int64) {
	l.insertMu.Lock()
	defer l.insertMu.Unlock()
	l.evictIdleLocked(now)
}

// evictIdleLocked 回收超过 limiterIdleTTL 未访问的桶。调用方须持有 insertMu。
func (l *LimiterStore) evictIdleLocked(now int64) {
	cutoff := now - int64(limiterIdleTTL)
	l.items.Range(func(key, v any) bool {
		if v.(*limiterEntry).last.Load() < cutoff {
			l.removeLocked(key)
		}
		return true
	})
}

// evictLocked 先清空闲项；仍超限时按最后访问时间淘汰最旧的 10%，保证键表有界。
// 不能随机删 map 元素：那样可能删掉正在计数的桶，让攻击者靠键洪水重置配额。
// 调用方须持有 insertMu。
func (l *LimiterStore) evictLocked(now int64) {
	l.evictIdleLocked(now)
	total := int(l.count.Load())
	if total < l.maxEntries {
		return
	}
	target := total - l.maxEntries + l.maxEntries/10 + 1
	if target <= 0 {
		return
	}
	type victim struct {
		key  any
		last int64
	}
	victims := make([]victim, 0, total)
	l.items.Range(func(key, v any) bool {
		victims = append(victims, victim{key: key, last: v.(*limiterEntry).last.Load()})
		return true
	})
	sort.Slice(victims, func(i, j int) bool { return victims[i].last < victims[j].last })
	for i := 0; i < target && i < len(victims); i++ {
		l.removeLocked(victims[i].key)
	}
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
