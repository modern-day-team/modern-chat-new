package middleware

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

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
