package site

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// fakePinger 用固定错误模拟数据库探活，避免测试依赖真实 MySQL。
type fakePinger struct{ err error }

func (f fakePinger) PingContext(context.Context) error { return f.err }

func newProbeRouter(t *testing.T, p Prober) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/livez", Livez)
	r.GET("/api/readyz", p.Readyz)
	return r
}

func get(t *testing.T, r *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

// TestLivezIgnoresDependencies 存活探针即使数据库探测失败也必须 200：
// DB 抖动只能摘流，不能让编排器重启进程。
func TestLivezIgnoresDependencies(t *testing.T) {
	r := newProbeRouter(t, Prober{DB: fakePinger{err: errors.New("boom")}})
	w := get(t, r, "/api/livez")
	if w.Code != http.StatusOK {
		t.Fatalf("livez status = %d, want 200", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"ok"`) {
		t.Fatalf("livez body = %s", w.Body.String())
	}
}

// TestReadyzOK 数据库可达、无积压时返回 200 并带上检查详情。
func TestReadyzOK(t *testing.T) {
	r := newProbeRouter(t, Prober{
		DB:      fakePinger{},
		Backlog: func() (int64, time.Duration, error) { return 3, 2 * time.Second, nil },
	})
	w := get(t, r, "/api/readyz")
	if w.Code != http.StatusOK {
		t.Fatalf("readyz status = %d, want 200: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{`"database":"ok"`, `"state":"ok"`, `"pending":3`} {
		if !strings.Contains(body, want) {
			t.Fatalf("readyz body missing %s: %s", want, body)
		}
	}
}

// TestReadyzDatabaseDown 数据库 ping 失败必须 503。
func TestReadyzDatabaseDown(t *testing.T) {
	r := newProbeRouter(t, Prober{DB: fakePinger{err: errors.New("dial tcp: refused")}})
	w := get(t, r, "/api/readyz")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz status = %d, want 503", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"unreachable"`) {
		t.Fatalf("readyz body = %s", w.Body.String())
	}
}

// TestReadyzOutboxLag 超过容忍时长的最老积压应判未就绪；
// 同一方法在积压未超阈值时必须仍然是就绪的。
func TestReadyzOutboxLag(t *testing.T) {
	cases := []struct {
		name    string
		oldest  time.Duration
		maxLag  time.Duration
		want    int
		wantTag string
	}{
		{name: "above threshold", oldest: 10 * time.Minute, maxLag: 5 * time.Minute, want: http.StatusServiceUnavailable, wantTag: `"state":"lagging"`},
		{name: "below threshold", oldest: time.Minute, maxLag: 5 * time.Minute, want: http.StatusOK, wantTag: `"state":"ok"`},
		{name: "default threshold applies", oldest: DefaultOutboxMaxLag + time.Second, want: http.StatusServiceUnavailable, wantTag: `"state":"lagging"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oldest := tc.oldest
			r := newProbeRouter(t, Prober{
				DB:      fakePinger{},
				MaxLag:  tc.maxLag,
				Backlog: func() (int64, time.Duration, error) { return 1, oldest, nil },
			})
			w := get(t, r, "/api/readyz")
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.wantTag) {
				t.Fatalf("body missing %s: %s", tc.wantTag, w.Body.String())
			}
		})
	}
}

// TestReadyzBacklogUnreadable 积压查询失败按未就绪处理，不静默放行。
func TestReadyzBacklogUnreadable(t *testing.T) {
	r := newProbeRouter(t, Prober{
		DB:      fakePinger{},
		Backlog: func() (int64, time.Duration, error) { return 0, 0, errors.New("table missing") },
	})
	w := get(t, r, "/api/readyz")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz status = %d, want 503", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"unreadable"`) {
		t.Fatalf("readyz body = %s", w.Body.String())
	}
}

// TestReadyzWithoutOutbox 未启用 outbox 的环境不检查积压，也不因此判失败。
func TestReadyzWithoutOutbox(t *testing.T) {
	r := newProbeRouter(t, Prober{DB: fakePinger{}})
	w := get(t, r, "/api/readyz")
	if w.Code != http.StatusOK {
		t.Fatalf("readyz status = %d, want 200", w.Code)
	}
	if strings.Contains(w.Body.String(), `"outbox"`) {
		t.Fatalf("readyz should omit outbox check: %s", w.Body.String())
	}
}
