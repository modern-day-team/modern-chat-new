package middleware

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

// 有界之外还要保证淘汰语义正确：键洪水顶满时只能删最久未访问的桶，
// 不能把刚访问过的桶删掉——否则攻击者可借此重置自己的配额。
func TestLimiterStoreEvictsOldestFirst(t *testing.T) {
	l := NewLimiterStore(60, 1)
	l.maxEntries = 3
	now := time.Now()
	// newEntry 直接注入给定「最后访问时间」的桶；last 是原子纳秒时间戳。
	newEntry := func(last time.Time) *limiterEntry {
		e := &limiterEntry{lim: rate.NewLimiter(rate.Limit(1), 1)}
		e.last.Store(last.UnixNano())
		return e
	}
	l.insertMu.Lock()
	l.items.Store("old", newEntry(now.Add(-20*time.Minute)))
	l.items.Store("idle", newEntry(now.Add(-10*time.Minute)))
	l.items.Store("hot", newEntry(now))
	l.count.Store(3)
	l.evictLocked(now.UnixNano())
	l.insertMu.Unlock()

	has := func(key string) bool { _, ok := l.items.Load(key); return ok }
	if !has("hot") {
		t.Fatal("刚访问过的桶被误删，攻击者可重置配额")
	}
	if has("old") {
		t.Fatal("应优先淘汰最久未访问的桶")
	}
	if !has("idle") {
		t.Fatal("未超出淘汰份额的桶不应被删")
	}
	if l.count.Load() != 2 {
		t.Fatalf("淘汰后计数应与实际条数一致，got %d", l.count.Load())
	}
}

func TestLimiterStoreBounded(t *testing.T) {
	l := NewLimiterStore(60, 1)
	l.maxEntries = 3
	for i := 0; i < 20; i++ {
		l.Allow("ip:probe-" + string(rune('a'+i)))
	}
	if n := int(l.count.Load()); n > 3 {
		t.Fatalf("限流键表必须有界，got %d", n)
	}
	// 计数与实际条数不能漂移，否则后续淘汰判定会失真。
	real := 0
	l.items.Range(func(_, _ any) bool { real++; return true })
	if real != int(l.count.Load()) {
		t.Fatalf("计数漂移：count=%d actual=%d", l.count.Load(), real)
	}
}

func TestKeyByIPNormalizesIPv6Prefix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("GET", "/", nil)
	ctx.Request.RemoteAddr = "[2001:db8:1:2::1]:1234"
	k1 := KeyByIP(ctx)
	ctx.Request.RemoteAddr = "[2001:db8:1:2::ffff]:1235"
	k2 := KeyByIP(ctx)
	if k1 != k2 {
		t.Fatalf("同一 /64 前缀应共享限流桶: %q != %q", k1, k2)
	}
	if k1 != "ip:2001:db8:1:2::/64" {
		t.Fatalf("IPv6 应归一 /64: %q", k1)
	}
}
