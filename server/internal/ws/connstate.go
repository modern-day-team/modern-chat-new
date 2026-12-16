package ws

import (
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

// connStateCacheEntry 同一登录会话共享的连接复核结果。
// key 含 uid + sid + token_version：同账号的不同设备、不同 token 版本
// 不会互相复用；命中窗口仍以真实查库时刻计算，不能靠续期把 5 秒拖成更长。
type connStateCacheEntry struct {
	result    connStateResult
	checkedAt time.Time
}

type connStateCall struct {
	done      chan struct{}
	result    connStateResult
	checkedAt time.Time
}

// connStateFlights 合并同一登录会话的并发复核查询。
// 缓存过期瞬间可能有同一账号的多个标签页同时收到帧；singleflight 保证
// 只让一个连接查库，其余等待并复用结果。
type connStateFlights struct {
	mu    sync.Mutex
	calls map[connStateKey]*connStateCall
}

func newConnStateFlights() *connStateFlights {
	return &connStateFlights{calls: make(map[connStateKey]*connStateCall)}
}

func (g *connStateFlights) Do(
	key connStateKey,
	fn func() (connStateResult, time.Time),
) (result connStateResult, checkedAt time.Time) {
	g.mu.Lock()
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-c.done
		return c.result, c.checkedAt
	}
	c := &connStateCall{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	completed := false
	defer func() {
		// fn panic / Goexit 时也必须删除 in-flight 项并唤醒等待者，否则同会话
		// 的其它连接会永久阻塞在 <-c.done。这里把异常转换为错误结果，沿用
		// checkConnState 的「查询失败不缓存、下一帧重试」路径。命名返回值
		// 保证 leader 与等待者看到同一份失败结果，不会把 panic 当成功放行。
		if !completed {
			panicValue := recover()
			if panicValue == nil {
				slog.Error("conn state flight aborted")
				result = connStateResult{err: fmt.Errorf("conn state lookup aborted")}
			} else {
				slog.Error("conn state flight panic",
					"panic", panicValue, "stack", string(debug.Stack()))
				result = connStateResult{err: fmt.Errorf("conn state lookup panic: %v", panicValue)}
			}
			checkedAt = time.Now()
			c.result, c.checkedAt = result, checkedAt
		}

		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(c.done)
	}()

	result, checkedAt = fn()
	completed = true
	c.result, c.checkedAt = result, checkedAt
	return result, checkedAt
}

// cachedConnState 返回连接状态复核结果和「真实查库时刻」。
// 调用方必须用 checkedAt 更新连接自己的 connStateAt；若直接写 now，
// 缓存末尾命中会把整体失效窗口从 5 秒延长到接近 10 秒。
func (h *Hub) cachedConnState(key connStateKey, load func() (string, error)) (connStateResult, time.Time) {
	if h == nil {
		return connStateResult{}, time.Time{}
	}
	now := time.Now()
	if v, ok := h.connStates.Load(key); ok {
		if e, ok := v.(*connStateCacheEntry); ok && now.Sub(e.checkedAt) < connStateTTL {
			return e.result, e.checkedAt
		}
		h.connStates.Delete(key)
	}
	return h.connStateFlights.Do(key, func() (connStateResult, time.Time) {
		// 等待成为 leader 期间，别的连接可能已经完成一次复核。
		now := time.Now()
		if v, ok := h.connStates.Load(key); ok {
			if e, ok := v.(*connStateCacheEntry); ok && now.Sub(e.checkedAt) < connStateTTL {
				return e.result, e.checkedAt
			}
			h.connStates.Delete(key)
		}
		reason, err := load()
		checkedAt := time.Now()
		result := connStateResult{reason: reason, err: err}
		// 查询失败不缓存，下一帧立即重试；成功与明确拒绝都可共享 5 秒，
		// 与原先每连接 TTL 的最大失效窗口一致。
		if err == nil {
			h.connStates.Store(key, &connStateCacheEntry{result: result, checkedAt: checkedAt})
		}
		return result, checkedAt
	})
}

// evictExpiredConnStates 清理已过期条目，防止长期运行时会话键无限累积。
func (h *Hub) evictExpiredConnStates(now time.Time) {
	h.connStates.Range(func(key, value any) bool {
		if e, ok := value.(*connStateCacheEntry); ok && now.Sub(e.checkedAt) >= connStateTTL {
			h.connStates.Delete(key)
		}
		return true
	})
}
