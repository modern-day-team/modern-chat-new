package metrics

import (
	"net/http"
	"sync"
	"testing"
	"time"
)

// legacyLatency 是重构前的实现（一把 RWMutex + 普通 map），仅作对照基准。
type legacyLatency struct {
	mu sync.RWMutex
	m  map[latencyKey]*hist
}

func newLegacyLatency() *legacyLatency {
	return &legacyLatency{m: map[latencyKey]*hist{}}
}

func (l *legacyLatency) observe(k latencyKey, d time.Duration) {
	l.mu.RLock()
	h := l.m[k]
	l.mu.RUnlock()
	if h == nil {
		l.mu.Lock()
		if h = l.m[k]; h == nil {
			if len(l.m) >= maxLatencySeries {
				l.mu.Unlock()
				return
			}
			h = newHist()
			l.m[k] = h
		}
		l.mu.Unlock()
	}
	h.observe(d)
}

// BenchmarkObserveHTTPLatency 当前实现：sync.Map 读路径无锁。
func BenchmarkObserveHTTPLatency(b *testing.B) {
	resetLatencySeries()
	defer resetLatencySeries()
	k := latencyKey{Method: http.MethodGet, Path: "/api/conversations"}
	// 预热：把 series 建好，测的是稳态热路径
	ObserveHTTPLatency(k.Method, k.Path, time.Millisecond)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			ObserveHTTPLatency(k.Method, k.Path, time.Millisecond)
		}
	})
}

// BenchmarkObserveHTTPLatencyLegacy 对照：RWMutex + map。
func BenchmarkObserveHTTPLatencyLegacy(b *testing.B) {
	l := newLegacyLatency()
	k := latencyKey{Method: http.MethodGet, Path: "/api/conversations"}
	l.observe(k, time.Millisecond)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			l.observe(k, time.Millisecond)
		}
	})
}
