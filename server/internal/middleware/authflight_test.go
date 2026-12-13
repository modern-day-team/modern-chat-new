package middleware

import (
	"context"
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
		u, _ := g.Do(context.Background(), 7, "sid-1", func(context.Context) (*model.User, error) {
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
			results[i], _ = g.Do(context.Background(), 7, "sid-1", func(context.Context) (*model.User, error) {
				t.Errorf("waiter must not run fn")
				return nil, nil
			})
		}(i)
	}
	// 给等待者进入 Do 的时间，再放行 leader（避免竞态导致个别调用晚到）。
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	leaderUser := <-leader
	if leaderUser == nil || leaderUser.ID != 7 {
		t.Fatalf("leader result = %#v", leaderUser)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("fn calls = %d, want 1", got)
	}
	// singleflight 只共享查询结果，不能把同一个可变指针交给多个请求。
	if results[0] == nil {
		t.Fatalf("waiter result is nil")
	}
	if results[0] == leaderUser {
		t.Fatal("leader and waiter must receive distinct *model.User copies")
	}
	for i, u := range results {
		if u == nil || u.ID != 7 {
			t.Fatalf("waiter %d result = %#v", i, u)
		}
	}

	// 不同 key 必须各查一次；错误也原样返回。
	var calls2 atomic.Int64
	boom := errors.New("db down")
	_, err1 := g.Do(context.Background(), 8, "sid-2", func(context.Context) (*model.User, error) {
		calls2.Add(1)
		return nil, boom
	})
	_, err2 := g.Do(context.Background(), 9, "sid-3", func(context.Context) (*model.User, error) {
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
	_, _ = g.Do(context.Background(), 7, "sid-1", func(context.Context) (*model.User, error) {
		calls.Add(1)
		return &model.User{ID: 7}, nil
	})
	if got := calls.Load(); got != 2 {
		t.Fatalf("after completion calls = %d, want 2", got)
	}
}

// TestUserFlightGroupWaiterHonorsContext 等待方 ctx 取消后必须立即返回，
// 不能因为 leader 未完成而无限挂起。
func TestUserFlightGroupWaiterHonorsContext(t *testing.T) {
	g := newUserFlightGroup()
	started := make(chan struct{})
	release := make(chan struct{})
	go func() {
		_, _ = g.Do(context.Background(), 1, "sid-x", func(context.Context) (*model.User, error) {
			close(started)
			<-release
			return &model.User{ID: 1}, nil
		})
	}()
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	_, err := g.Do(ctx, 1, "sid-x", func(context.Context) (*model.User, error) {
		t.Error("waiter must not run fn")
		return nil, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("waiter blocked for %v after ctx cancellation", elapsed)
	}
	close(release)
}
