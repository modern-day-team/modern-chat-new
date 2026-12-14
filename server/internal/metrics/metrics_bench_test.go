package metrics

import "testing"

// 性能基线：/api/metrics 在 Prometheus 抓取时调用 render，读全局原子计数与
// runtime 状态后格式化成文本。这里在默认（空计数）状态下测纯读取+格式化开销，
// 便于跨提交比较 ns/op 与分配是否退化；真实数据量由 k6 压测脚本覆盖。
func BenchmarkRender(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = render()
	}
}
