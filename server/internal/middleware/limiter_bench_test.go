package middleware

import "testing"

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
