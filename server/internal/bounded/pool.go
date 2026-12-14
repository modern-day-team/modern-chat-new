// Package bounded 提供有界异步任务池：把「每事件一个裸 goroutine」换成固定 worker +
// 定长队列，满载时明确拒绝并计数，避免故障时长连接 / 慢端点把 goroutine 打爆。
package bounded

import (
	"sync"
	"sync/atomic"
)

// Pool 是固定并发、定长队列的异步任务池。
//
// 语义：Submit 非阻塞——队列未满则入队并返回 true；满载或已关闭直接返回 false
// 并计数。worker 数决定并发上限，队列长度决定可缓冲的积压上限，两者共同构成
// 资源上界。Close 停止接收新任务并等待在途任务完成。
type Pool struct {
	tasks   chan func()
	wg      sync.WaitGroup
	closeMu sync.RWMutex // Submit 持读锁、Close 持写锁，杜绝 send on closed channel
	closed  bool
	dropped atomic.Uint64
}

// New 启动 size 个 worker、capacity 长度的队列。
// size<=0 视为 1，capacity<0 视为 0（同步移交，无缓冲）。
func New(size, capacity int) *Pool {
	if size <= 0 {
		size = 1
	}
	if capacity < 0 {
		capacity = 0
	}
	p := &Pool{tasks: make(chan func(), capacity)}
	for i := 0; i < size; i++ {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			for task := range p.tasks {
				task()
			}
		}()
	}
	return p
}

// Submit 尝试提交一个任务；队列已满或池已关闭时丢弃并返回 false。
func (p *Pool) Submit(task func()) bool {
	if task == nil {
		return false
	}
	p.closeMu.RLock()
	defer p.closeMu.RUnlock()
	if p.closed {
		p.dropped.Add(1)
		return false
	}
	select {
	case p.tasks <- task:
		return true
	default:
		p.dropped.Add(1)
		return false
	}
}

// Dropped 返回因队列满载或池已关闭被拒绝的任务总数。
func (p *Pool) Dropped() uint64 { return p.dropped.Load() }

// Close 关闭任务池并等待在途任务结束；可重复调用。
func (p *Pool) Close() {
	p.closeMu.Lock()
	if !p.closed {
		p.closed = true
		close(p.tasks)
	}
	p.closeMu.Unlock()
	p.wg.Wait()
}
