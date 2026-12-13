package middleware

import (
	"strconv"
	"sync"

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

// Do 执行 fn；同 key 的并发调用等待第一个调用完成并复用其结果。
// key 由调用方保证唯一（当前为 uid + sid，sid 每次登录随机）。
func (g *userFlightGroup) Do(uid uint, sid string, fn func() (*model.User, error)) (*model.User, error) {
	key := strconv.FormatUint(uint64(uid), 10) + "/" + sid

	g.mu.Lock()
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-c.done // 等 leader 完成；结果通过 channel close 建立 happens-before
		return c.user, c.err
	}
	c := &userFlightCall{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	c.user, c.err = fn()

	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()
	close(c.done)
	return c.user, c.err
}

// authUserFlights 供 Auth / UploadAuth 共用：同一枚 JWT 的并发 REST 与媒体请求
// 共享一次查询。不同中间件对结果的后续校验（tv / 封禁）仍在各自 goroutine 内完成。
var authUserFlights = newUserFlightGroup()
