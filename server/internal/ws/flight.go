package ws

import "sync"

// uintSliceFlight 合并同一 key 的在途 []uint 查询（singleflight）。
// 只共享「正在进行」的那次查询：查询结束条目即删除，下一次 miss 仍重新查库，
// 因此成员/好友变更的即时失效语义不受影响。
// 典型场景：大群同一帧扇出、或缓存刚失效时多连接同时触发 MemberUserIDs；
// 没有合并时 N 个并发请求就是 N 次相同的数据库查询。
type uintSliceFlight struct {
	mu    sync.Mutex
	calls map[uint]*uintSliceCall
}

type uintSliceCall struct {
	done chan struct{}
	ids  []uint
	err  error
}

func newUintSliceFlight() *uintSliceFlight {
	return &uintSliceFlight{calls: make(map[uint]*uintSliceCall)}
}

// Do 执行 fn；同 key 的并发调用等待首个调用并复用结果。
// 返回的切片是共享只读数据，调用方不得修改。
func (g *uintSliceFlight) Do(key uint, fn func() ([]uint, error)) ([]uint, error) {
	g.mu.Lock()
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-c.done
		return c.ids, c.err
	}
	c := &uintSliceCall{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	c.ids, c.err = fn()

	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()
	close(c.done)
	return c.ids, c.err
}
