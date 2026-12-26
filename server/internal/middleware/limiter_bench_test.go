package middleware

import (
	"strconv"
	"testing"
)

// 性能基线：NormalizeIP 在每次限流（登录 / 消息 / WS 全帧）的热路径上调用，
// IPv6 还要做 /64 前缀归一。这里固定输入，便于跨提交比较 ns/op 是否退化。
func BenchmarkNormalizeIP(b *testing.B) {
	cases := map[string]string{
		"ipv4":         "203.0.113.42",
		"ipv6":         "2001:db8:abcd:1234:5678:90ab:cdef:1",
		"invalid":      "not-an-ip",
		"ipv4-in-ipv6": "::ffff:192.0.2.1",
	}
	for name, raw := range cases {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_ = NormalizeIP(raw)
			}
		})
	}
}

// BenchmarkLimiterAllow 是限流键表的并发护栏。
//
// 两个子基准分别对应两种真实负载：
//   - same-key：单个账号/单 IP 被高频请求（同桶串行是 rate.Limiter 自身的锁，不可避免）；
//   - distinct-keys：大量不同用户/来路同时打限流点，这条才能看出键表是否把
//     互斥锁变成了全局瓶颈。改动 LimiterStore 时用 -cpu=1,4,8 对比，
//     后者若随核数升高而 ns/op 变大，就是又回到了全局串行。
func BenchmarkLimiterAllow(b *testing.B) {
	newStore := func() *LimiterStore {
		// 额度开得很大，保证基准测的是查表开销而不是被拦。
		return NewLimiterStore(1<<30, 1<<24)
	}

	b.Run("same-key", func(b *testing.B) {
		l := newStore()
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				l.Allow("u:1")
			}
		})
	})

	b.Run("distinct-keys", func(b *testing.B) {
		l := newStore()
		keys := make([]string, 256)
		for i := range keys {
			keys[i] = "ip:203.0.113." + strconv.Itoa(i)
		}
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			n := 0
			for pb.Next() {
				l.Allow(keys[n&255])
				n++
			}
		})
	})
}
