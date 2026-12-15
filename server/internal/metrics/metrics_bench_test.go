package metrics

import (
	"fmt"
	"sync/atomic"
	"testing"
)

// 性能基线：/api/metrics 在 Prometheus 抓取时调用 render，读全局原子计数与
// runtime 状态后格式化成文本。空计数覆盖固定开销，128 条 HTTP 序列覆盖
// 路由快照、排序与格式化开销；真实连接/数据库数据量仍由 k6 压测脚本覆盖。
func BenchmarkRender(b *testing.B) {
	for _, series := range []int{0, 128} {
		b.Run(fmt.Sprintf("http_series_%d", series), func(b *testing.B) {
			counts := make(map[counterKey]*atomic.Uint64, series)
			for i := 0; i < series; i++ {
				key := counterKey{Method: "GET", Path: fmt.Sprintf("/api/route/%03d", i), Status: "OK"}
				counts[key] = new(atomic.Uint64)
			}
			mu.Lock()
			httpCounts = counts
			mu.Unlock()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = render()
			}
		})
	}
}
