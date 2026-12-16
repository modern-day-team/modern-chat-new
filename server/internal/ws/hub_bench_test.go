package ws

import "testing"

// BenchmarkToUsersMostlyOffline 模拟 presence / user_change 的典型扇出：
// 相关受众上万，但真正在线的只有少数连接。ToUsers 不应为离线用户反复
// 获取分片写锁或读锁。
func BenchmarkToUsersMostlyOffline(b *testing.B) {
	h := NewHub(nil)
	for i := 1; i <= 8; i++ {
		c := &Client{UserID: uint(i), send: make(chan []byte, b.N+1)}
		h.Register(c)
	}
	recipients := make([]uint, 20000)
	for i := range recipients {
		recipients[i] = uint(i + 1)
	}
	frame := ginH{"type": "presence", "userId": 1, "online": true}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.ToUsers(recipients, frame)
	}
}

// BenchmarkToUsersGroupFanout 模拟 200 人群、其中 10 人在线的消息扇出。
func BenchmarkToUsersGroupFanout(b *testing.B) {
	h := NewHub(nil)
	for i := 1; i <= 10; i++ {
		h.Register(&Client{UserID: uint(i), send: make(chan []byte, b.N+1)})
	}
	recipients := make([]uint, 200)
	for i := range recipients {
		recipients[i] = uint(i + 1)
	}
	frame := ginH{"type": "message", "id": 1}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.ToUsers(recipients, frame)
	}
}
