package middleware

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// RateLimit REST 限流中间件 + KeyByIP / KeyByUID 的 key 生成。
// 覆盖：放行、限流命中（429）、按 IP / 按用户两种 key、无用户时回退 IP。
// 用 gin 引擎 + httptest 走完整请求链路，让 c.Next() 正常推进到最终处理器。

func init() {
	gin.SetMode(gin.TestMode)
}

// newEngine 构造一个挂载了限流中间件与最终处理器的测试引擎。
// final 处理器在放行时返回 200，便于断言中间件是否放行。
func newEngine(l Limiter, keyFn func(c *gin.Context) string) *gin.Engine {
	r := gin.New()
	r.Use(RateLimit(l, keyFn))
	r.GET("/api/test", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	return r
}

func doGet(r *gin.Engine, remoteAddr string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	req.RemoteAddr = remoteAddr
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestRateLimit_AllowsUnderLimit(t *testing.T) {
	// 高配额：请求应放行并执行最终处理器（200）
	l := NewLimiterStore(6000, 100)
	r := newEngine(l, KeyByIP)

	w := doGet(r, "1.2.3.4:1234", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("配额充足时应放行返回 200，got %d", w.Code)
	}
}

func TestRateLimit_BlocksOverLimit(t *testing.T) {
	// 低配额：突发额度耗尽后应返回 429
	l := NewLimiterStore(60, 2) // 1/s，突发 2
	r := newEngine(l, KeyByIP)

	// 前两次在突发额度内，放行
	for i := 0; i < 2; i++ {
		w := doGet(r, "1.2.3.4:1234", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("第 %d 次应在突发额度内放行，got %d", i+1, w.Code)
		}
	}
	// 第三次：限流命中
	w := doGet(r, "1.2.3.4:1234", nil)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("限流命中应返回 429，got %d", w.Code)
	}
}

func TestRateLimit_DifferentKeysIndependent(t *testing.T) {
	// 不同 IP 的限流互不影响
	l := NewLimiterStore(60, 1)
	r := newEngine(l, KeyByIP)

	// 耗尽 ip A 的额度
	doGet(r, "1.1.1.1:1", nil)
	wA2 := doGet(r, "1.1.1.1:1", nil)
	if wA2.Code != http.StatusTooManyRequests {
		t.Fatal("ip A 第二次应被限流")
	}

	// ip B 不受 ip A 影响，仍可放行
	wB := doGet(r, "2.2.2.2:1", nil)
	if wB.Code != http.StatusOK {
		t.Fatalf("不同 IP 的限流应互不影响，ip B 应放行，got %d", wB.Code)
	}
}

func TestKeyByIP(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	req.RemoteAddr = "9.8.7.6:5555"
	c.Request = req

	got := KeyByIP(c)
	want := "ip:9.8.7.6"
	if got != want {
		t.Fatalf("KeyByIP = %q, want %q", got, want)
	}
}

func TestKeyByUID_WithUser(t *testing.T) {
	// 已登录：按用户 ID 限流
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/test", nil)
	c.Set("user", &model.User{ID: 42})

	got := KeyByUID(c)
	want := "u:" + strconv.FormatUint(42, 10)
	if got != want {
		t.Fatalf("KeyByUID(有用户) = %q, want %q", got, want)
	}
}

func TestKeyByUID_WithoutUserFallsBackToIP(t *testing.T) {
	// 未登录：回退到按 IP 限流
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	req.RemoteAddr = "5.6.7.8:999"
	c.Request = req
	// 不设置 user

	got := KeyByUID(c)
	want := "ip:5.6.7.8"
	if got != want {
		t.Fatalf("KeyByUID(无用户) = %q, want %q", got, want)
	}
}

func TestKeyByUID_UserZeroID(t *testing.T) {
	// 边界：用户 ID 为 0（理论上不该出现，但 key 生成不应崩溃）
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/test", nil)
	c.Set("user", &model.User{ID: 0})

	got := KeyByUID(c)
	want := "u:0"
	if got != want {
		t.Fatalf("KeyByUID(ID=0) = %q, want %q", got, want)
	}
}
