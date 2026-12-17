package ws

import "testing"

func TestHubOnlineIndexIsIdempotent(t *testing.T) {
	h := NewHub(nil)
	c := &Client{UserID: 7, send: make(chan []byte, 1)}
	h.Register(c)
	h.Register(c)
	if !h.Online(7) {
		t.Fatal("重复 Register 后用户应在线")
	}

	h.Unregister(c)
	h.Unregister(c)
	if h.Online(7) {
		t.Fatal("重复 Unregister 不能把连接计数减成负数并留下在线状态")
	}
}

func TestHubOnlineIndexTracksMultipleConnections(t *testing.T) {
	h := NewHub(nil)
	a := &Client{UserID: 9, send: make(chan []byte, 1)}
	b := &Client{UserID: 9, send: make(chan []byte, 1)}
	h.Register(a)
	h.Register(b)
	if !h.Online(9) {
		t.Fatal("同一用户两条连接应在线")
	}

	h.Unregister(a)
	if !h.Online(9) {
		t.Fatal("仍有一条连接时用户应保持在线")
	}
	h.Unregister(b)
	if h.Online(9) {
		t.Fatal("最后一条连接注销后用户应离线")
	}
}

func TestHubToUsersSkipsOfflineUsers(t *testing.T) {
	h := NewHub(nil)
	online := &Client{UserID: 1, send: make(chan []byte, 1)}
	h.Register(online)

	h.ToUsers([]uint{1, 2, 3}, ginH{"type": "presence"})
	select {
	case <-online.send:
	default:
		t.Fatal("在线用户应收到帧")
	}

	h.shards[2%ShardCount].mu.RLock()
	_, hasOffline := h.shards[2%ShardCount].conns[2]
	h.shards[2%ShardCount].mu.RUnlock()
	if hasOffline {
		t.Fatal("ToUsers 不应为离线用户创建注册表条目")
	}
}
