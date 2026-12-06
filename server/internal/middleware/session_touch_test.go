package middleware

import (
	"testing"
	"time"
)

func TestTouchThrottlerInterval(t *testing.T) {
	th := newTouchThrottler(60 * time.Second)
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	if !th.shouldTouch("sid-1", now) {
		t.Fatal("first touch must pass")
	}
	if th.shouldTouch("sid-1", now.Add(59*time.Second)) {
		t.Fatal("touch within interval must be skipped")
	}
	if !th.shouldTouch("sid-1", now.Add(60*time.Second)) {
		t.Fatal("touch at interval boundary must pass")
	}
	if !th.shouldTouch("sid-2", now.Add(60*time.Second)) {
		t.Fatal("different sid must touch independently")
	}
	if th.shouldTouch("", now) {
		t.Fatal("empty sid must not touch")
	}
}

func TestTouchThrottlerEvictsStaleSIDs(t *testing.T) {
	th := newTouchThrottler(time.Second)
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	// 造 5000 个 SID（时间递增），触发机会式清理。
	for i := 0; i < 5000; i++ {
		th.shouldTouch(string(rune('a'+i%26))+time.Duration(i).String(), now.Add(time.Duration(i)*time.Second))
	}
	// 清理后 map 不应无限增长到 5000 以上。
	if len(th.last) > 4096 {
		t.Fatalf("stale SIDs not evicted: %d", len(th.last))
	}
}
