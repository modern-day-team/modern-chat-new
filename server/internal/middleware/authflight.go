package middleware

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// userFlightGroup 合并「同一时刻在途」的鉴权查询（singleflight）。
//
// 为什么不用短 TTL 缓存：会话撤销必须逐请求立即生效（AGENTS.md 安全不变量）。
// 这里只让并发到达、键相同的请求共享同一次 DB 查询的结果；查询一结束条目即删除，
// 下一个请求仍会重新查库。典型收益是打开一页图片/视频时，浏览器并行发出的
// N 个 /uploads 请求只触发 1 次「用户 + 会话」查询。
type userFlightGroup struct {
	mu    sync.Mutex
	calls map[string]*userFlightCall
}

type userFlightCall struct {
	done chan struct{}
	user *model.User
	err  error
}

func newUserFlightGroup() *userFlightGroup {
	return &userFlightGroup{calls: make(map[string]*userFlightCall)}
}

// authQueryTimeout 合并后的共享查询上限：单个请求断开不应让等待者永久挂起，
// 也不能让一次数据库抖动无限拖住同 key 的所有并发请求。
const authQueryTimeout = 5 * time.Second

// cloneUser 给每个调用方独立的 *model.User：singleflight 共享的只是一次查询，
// 不能把同一个可变 struct 指针塞进多个请求的 gin.Context（并发 handler 原地改字段
// 会互相串数据/产生 data race）。浅拷贝足够——调用方只能读身份字段，不可 Save。
func cloneUser(u *model.User) *model.User {
	if u == nil {
		return nil
	}
	cp := *u
	return &cp
}

// Do 执行 fn；同 key 的并发调用等待第一个调用完成并复用其结果。
// 等待方受调用方 ctx 约束：客户端断开/超时后立即返回，不再无界阻塞。
// leader 使用脱离单次请求取消的独立超时 ctx，避免「首个请求断开 → 所有等待者一起失败」，
// 同时给数据库查询一个硬上限。
func (g *userFlightGroup) Do(
	ctx context.Context,
	uid uint,
	sid string,
	fn func(context.Context) (*model.User, error),
) (*model.User, error) {
	key := strconv.FormatUint(uint64(uid), 10) + "/" + sid

	g.mu.Lock()
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		select {
		case <-c.done: // 结果通过 channel close 建立 happens-before
			return cloneUser(c.user), c.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	c := &userFlightCall{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), authQueryTimeout)
	c.user, c.err = fn(qctx)
	cancel()

	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()
	close(c.done)
	return cloneUser(c.user), c.err
}

// authUserFlights 供 Auth / UploadAuth 共用：同一枚 JWT 的并发 REST 与媒体请求
// 共享一次查询。不同中间件对结果的后续校验（tv / 封禁）仍在各自 goroutine 内完成。
var authUserFlights = newUserFlightGroup()
