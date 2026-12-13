package ws

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestUintSliceFlightCoalesces 同一 key 的并发查询只执行一次；完成后条目删除，
// 下一次调用重新执行（成员/好友变更仍能即时生效）。
func TestUintSliceFlightCoalesces(t *testing.T) {
	g := newUintSliceFlight()
	var calls atomic.Int64
	started := make(chan struct{})
	release := make(chan struct{})

	leader := make(chan []uint, 1)
	go func() {
		ids, _ := g.Do(7, func() ([]uint, error) {
			calls.Add(1)
			close(started)
			<-release
			return []uint{1, 2, 7}, nil
		})
		leader <- ids
	}()
	<-started

	const n = 30
	results := make([][]uint, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _ = g.Do(7, func() ([]uint, error) {
				t.Errorf("waiter must not run fn")
				return nil, nil
			})
		}(i)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if ids := <-leader; len(ids) != 3 {
		t.Fatalf("leader result = %v", ids)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("fn calls = %d, want 1", got)
	}
	for i, ids := range results {
		if len(ids) != 3 {
			t.Fatalf("waiter %d result = %v", i, ids)
		}
	}

	// 不同 key 各执行一次；同 key 完成后再次调用会重新执行。
	var calls2 atomic.Int64
	_, _ = g.Do(8, func() ([]uint, error) { calls2.Add(1); return []uint{8}, nil })
	_, _ = g.Do(9, func() ([]uint, error) { calls2.Add(1); return []uint{9}, nil })
	if calls2.Load() != 2 {
		t.Fatalf("distinct keys calls = %d, want 2", calls2.Load())
	}
	_, _ = g.Do(7, func() ([]uint, error) { calls.Add(1); return []uint{7}, nil })
	if got := calls.Load(); got != 2 {
		t.Fatalf("after completion calls = %d, want 2", got)
	}
}
