package middleware

import (
	"sync"
	"testing"
	"time"
)

func TestLimiterStoreBurst(t *testing.T) {
	l := NewLimiterStore(60, 3) // 1/s，突发 3
	t.Cleanup(l.Stop)
	// 前 3 次放行（突发额度）
	for i := 0; i < 3; i++ {
		if !l.Allow("k1") {
			t.Fatalf("request %d should pass", i+1)
		}
	}
	if l.Allow("k1") {
		t.Fatal("4th request should be blocked")
	}
	// 不同 key 互不影响
	if !l.Allow("k2") {
		t.Fatal("other key should pass")
	}
}

func TestLimiterStoreConcurrent(t *testing.T) {
	l := NewLimiterStore(6000, 100)
	t.Cleanup(l.Stop)
	var wg sync.WaitGroup
	passed := make(chan struct{}, 200)
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Allow("same") {
				passed <- struct{}{}
			}
		}()
	}
	wg.Wait()
	close(passed)
	n := len(passed)
	if n != 100 {
		t.Fatalf("expect exactly 100 pass, got %d", n)
	}
}

func TestLimiterStoreStop(t *testing.T) {
	l := NewLimiterStore(60, 1)
	done := make(chan struct{})
	go func() {
		l.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop did not return promptly")
	}
	select {
	case <-l.doneCh:
	default:
		t.Fatal("sweeper goroutine must have exited before Stop returns")
	}

	// 重复与并发调用幂等，不 panic、不阻塞。
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); l.Stop() }()
	}
	wg.Wait()

	// 停止后台清扫不影响 Allow 本身限流。
	if !l.Allow("after-stop") || l.Allow("after-stop") {
		t.Fatal("Allow after Stop should keep existing token bucket behavior")
	}
}
