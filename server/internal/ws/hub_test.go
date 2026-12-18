package ws

import (
	"strings"
	"testing"
)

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

func TestHubBroadcastAllNoConnections(t *testing.T) {
	h := NewHub(nil)
	// 空 Hub 没有任何连接：不能 panic，也不能给空分片留下垃圾条目。
	h.BroadcastAll(ginH{"type": "server_restart"})
	if h.Online(1) {
		t.Fatal("空 Hub 广播不应产生在线记录")
	}
}

func TestHubBroadcastAllDeliversToAllShards(t *testing.T) {
	h := NewHub(nil)
	// 选两个落在不同分片的用户，验证 BroadcastAll 确实遍历全部分片。
	a := &Client{UserID: 1, send: make(chan []byte, 4), kickCh: make(chan struct{})}
	b := &Client{UserID: 2, send: make(chan []byte, 4), kickCh: make(chan struct{})}
	h.Register(a)
	h.Register(b)

	h.BroadcastAll(ginH{"type": "server_restart", "message": "服务器即将重启更新，您的连接会暂时断开。"})

	for i, c := range []*Client{a, b} {
		select {
		case data := <-c.send:
			if !strings.Contains(string(data), "server_restart") {
				t.Fatalf("连接 %d 收到的帧缺少 type：%s", i, data)
			}
		default:
			t.Fatalf("连接 %d 未收到广播", i)
		}
	}
}

func TestHubBroadcastAllMarksSlowConsumer(t *testing.T) {
	h := NewHub(nil)
	// send 缓冲先塞满：BroadcastAll 必须把该连接标为慢消费者并请求断开，
	// 而不是静默丢弃这一帧。
	slow := &Client{UserID: 3, send: make(chan []byte, 1), kickCh: make(chan struct{})}
	slow.send <- []byte("busy")
	h.Register(slow)

	h.BroadcastAll(ginH{"type": "server_restart"})

	if !slow.pendingClose.Load() {
		t.Fatal("发送缓冲已满的连接应被标记 pendingClose")
	}
	select {
	case <-slow.kickCh:
	default:
		t.Fatal("慢消费者应收到 kick 信号")
	}
}

func TestHubBroadcastAllIgnoresMarshalError(t *testing.T) {
	h := NewHub(nil)
	c := &Client{UserID: 4, send: make(chan []byte, 1), kickCh: make(chan struct{})}
	h.Register(c)

	// chan 无法序列化：BroadcastAll 记录日志后直接返回，不 panic、不投递。
	h.BroadcastAll(make(chan int))

	select {
	case data := <-c.send:
		t.Fatalf("序列化失败时不应投递任何帧，收到 %q", data)
	default:
	}
}

func TestHubBroadcastAllSlowConsumerKickIsIdempotent(t *testing.T) {
	h := NewHub(nil)
	// 多分片上的多个慢消费者：重复广播只能各触发一次 kick（kickOnce 幂等），
	// 且第二次广播不能 panic。
	clients := make([]*Client, 0, 8)
	for i := 0; i < 8; i++ {
		c := &Client{UserID: uint(i + 1), send: make(chan []byte, 1), kickCh: make(chan struct{})}
		c.send <- []byte("busy")
		h.Register(c)
		clients = append(clients, c)
	}

	h.BroadcastAll(ginH{"type": "server_restart"})
	h.BroadcastAll(ginH{"type": "server_restart"})

	for i, c := range clients {
		if !c.pendingClose.Load() {
			t.Fatalf("连接 %d 应被标记 pendingClose", i)
		}
		select {
		case <-c.kickCh:
		default:
			t.Fatalf("连接 %d 应收到 kick 信号", i)
		}
	}
}
