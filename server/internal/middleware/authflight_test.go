package middleware

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// TestUserFlightGroupCoalescesConcurrentCalls 同一 uid/sid 的并发鉴权只查一次库；
// 不同 key 仍各自执行，错误原样传递给所有等待者。
func TestUserFlightGroupCoalescesConcurrentCalls(t *testing.T) {
	g := newUserFlightGroup()
	var calls atomic.Int64
	started := make(chan struct{})
	release := make(chan struct{})

	leader := make(chan *model.User, 1)
	go func() {
		u, _ := g.Do(7, "sid-1", func() (*model.User, error) {
			calls.Add(1)
			close(started)
			<-release
			return &model.User{ID: 7}, nil
		})
		leader <- u
	}()
	<-started

	const n = 30
	results := make([]*model.User, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _ = g.Do(7, "sid-1", func() (*model.User, error) {
				t.Errorf("waiter must not run fn")
				return nil, nil
			})
		}(i)
	}
	// 给等待者进入 Do 的时间，再放行 leader（避免竞态导致个别调用晚到）。
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if u := <-leader; u == nil || u.ID != 7 {
		t.Fatalf("leader result = %#v", u)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("fn calls = %d, want 1", got)
	}
	for i, u := range results {
		if u == nil || u.ID != 7 {
			t.Fatalf("waiter %d result = %#v", i, u)
		}
	}

	// 不同 key 必须各查一次；错误也原样返回。
	var calls2 atomic.Int64
	boom := errors.New("db down")
	_, err1 := g.Do(8, "sid-2", func() (*model.User, error) {
		calls2.Add(1)
		return nil, boom
	})
	_, err2 := g.Do(9, "sid-3", func() (*model.User, error) {
		calls2.Add(1)
		return nil, boom
	})
	if calls2.Load() != 2 {
		t.Fatalf("distinct keys calls = %d, want 2", calls2.Load())
	}
	if !errors.Is(err1, boom) || !errors.Is(err2, boom) {
		t.Fatalf("errors = %v, %v", err1, err2)
	}
	// 条目在完成后立即删除：下一次同 key 调用重新执行。
	_, _ = g.Do(7, "sid-1", func() (*model.User, error) {
		calls.Add(1)
		return &model.User{ID: 7}, nil
	})
	if got := calls.Load(); got != 2 {
		t.Fatalf("after completion calls = %d, want 2", got)
	}
}
