package bounded

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSubmitRunsAndBoundsConcurrency(t *testing.T) {
	p := New(2, 16)
	defer p.Close()

	var running, maxRunning, done atomic.Int64
	var mu sync.Mutex
	track := func() {
		n := running.Add(1)
		mu.Lock()
		if n > maxRunning.Load() {
			maxRunning.Store(n)
		}
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		done.Add(1)
		running.Add(-1)
	}

	for i := 0; i < 6; i++ {
		if !p.Submit(track) {
			t.Fatalf("submit %d unexpectedly rejected", i)
		}
	}
	// 2 worker × 20ms：6 个任务不会瞬时完成，并发上限必须被限制在 2
	time.Sleep(70 * time.Millisecond)
	if got := maxRunning.Load(); got > 2 {
		t.Fatalf("concurrency exceeded pool size: %d", got)
	}
	if got := done.Load(); got == 0 {
		t.Fatal("no task completed")
	}
}

func TestSubmitRejectsWhenFull(t *testing.T) {
	p := New(1, 1)
	defer p.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	// 先于 p.Close 的 defer 注册：无论断言是否失败，都先释放 worker 再等待关闭，
	// 否则失败路径会让 Close 永远卡在等待 <-release 的任务上。
	defer close(release)
	if !p.Submit(func() { close(started); <-release }) {
		t.Fatal("first submit rejected")
	}
	// 等 worker 真正取走第一个任务，队列缓冲位才空出来
	<-started
	if !p.Submit(func() {}) { // 占住队列缓冲
		t.Fatal("second submit rejected")
	}
	if p.Submit(func() {}) {
		t.Fatal("third submit should be rejected when queue full")
	}
	if got := p.Dropped(); got != 1 {
		t.Fatalf("dropped = %d, want 1", got)
	}
}

func TestCloseWaitsForInFlight(t *testing.T) {
	p := New(1, 1)
	var done atomic.Bool
	p.Submit(func() {
		time.Sleep(20 * time.Millisecond)
		done.Store(true)
	})
	p.Close()
	if !done.Load() {
		t.Fatal("Close returned before in-flight task finished")
	}
	if p.Submit(func() {}) {
		t.Fatal("Submit after Close should be rejected")
	}
}
