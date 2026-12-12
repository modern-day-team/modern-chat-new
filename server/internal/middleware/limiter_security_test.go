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
	newEntry := func(last time.Time) *limiterEntry {
		return &limiterEntry{lim: rate.NewLimiter(rate.Limit(1), 1), last: last}
	}
	l.mu.Lock()
	l.items["old"] = newEntry(now.Add(-20 * time.Minute))
	l.items["idle"] = newEntry(now.Add(-10 * time.Minute))
	l.items["hot"] = newEntry(now)
	l.evictLocked(now)
	l.mu.Unlock()

	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.items["hot"]; !ok {
		t.Fatal("刚访问过的桶被误删，攻击者可重置配额")
	}
	if _, ok := l.items["old"]; ok {
		t.Fatal("应优先淘汰最久未访问的桶")
	}
	if _, ok := l.items["idle"]; !ok {
		t.Fatal("未超出淘汰份额的桶不应被删")
	}
}

func TestLimiterStoreBounded(t *testing.T) {
	l := NewLimiterStore(60, 1)
	l.maxEntries = 3
	for i := 0; i < 20; i++ {
		l.Allow("ip:probe-" + string(rune('a'+i)))
	}
	l.mu.Lock()
	n := len(l.items)
	l.mu.Unlock()
	if n > 3 {
		t.Fatalf("限流键表必须有界，got %d", n)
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
