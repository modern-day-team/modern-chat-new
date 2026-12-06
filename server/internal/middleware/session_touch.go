package middleware

import (
	"sync"
	"time"
)

// 会话活跃时间不需要每请求都落库：登录时 Activate 已创建会话行，
// Touch 只更新 last_seen_at / 客户端信息。按 SID 每进程节流 60 秒，
// 多实例下每个 SID 每分钟最多 N 次写（N=实例数），读校验仍逐请求执行。
const sessionTouchInterval = 60 * time.Second

type touchThrottler struct {
	mu       sync.Mutex
	last     map[string]time.Time
	interval time.Duration
}

func newTouchThrottler(interval time.Duration) *touchThrottler {
	return &touchThrottler{last: make(map[string]time.Time), interval: interval}
}

// shouldTouch 返回本次是否需要写库；now 注入便于单测时间边界。
func (t *touchThrottler) shouldTouch(sid string, now time.Time) bool {
	if sid == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if last, ok := t.last[sid]; ok && now.Sub(last) < t.interval {
		return false
	}
	t.last[sid] = now
	// 机会式清理，避免 map 随历史 SID 无限增长。
	if len(t.last) > 4096 {
		cutoff := now.Add(-5 * t.interval)
		for k, v := range t.last {
			if v.Before(cutoff) {
				delete(t.last, k)
			}
		}
	}
	return true
}

var authTouch = newTouchThrottler(sessionTouchInterval)
