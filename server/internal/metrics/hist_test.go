package metrics

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// parseBuckets 从渲染结果里取出某个直方图的 le → 累计计数，
// 顺带校验 _sum / _count 存在（histogram_quantile 依赖三者齐全）。
func parseBuckets(t *testing.T, out, name string) (map[string]uint64, float64, uint64) {
	t.Helper()
	buckets := map[string]uint64{}
	var sum float64
	var count uint64
	prefix := name + "_bucket{le=\""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, prefix) {
			rest := strings.TrimPrefix(line, prefix)
			idx := strings.Index(rest, "\"}")
			if idx < 0 {
				t.Fatalf("bucket line malformed: %s", line)
			}
			le := rest[:idx]
			v, err := strconv.ParseUint(strings.TrimSpace(rest[idx+2:]), 10, 64)
			if err != nil {
				t.Fatalf("bucket value malformed: %s", line)
			}
			buckets[le] = v
			continue
		}
		if strings.HasPrefix(line, name+"_sum ") {
			v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(line, name+"_sum ")), 64)
			if err != nil {
				t.Fatalf("sum line malformed: %s", line)
			}
			sum = v
			continue
		}
		if strings.HasPrefix(line, name+"_count ") {
			v, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, name+"_count ")), 10, 64)
			if err != nil {
				t.Fatalf("count line malformed: %s", line)
			}
			count = v
		}
	}
	if len(buckets) == 0 {
		t.Fatalf("no buckets rendered for %s", name)
	}
	return buckets, sum, count
}

// TestHistCumulativeBuckets 直方图的 _bucket 必须是累计值：
// Prometheus 的 histogram_quantile 直接假定 le 单调不减，写成本段计数会让
// P95 算成负值或明显偏低。
func TestHistCumulativeBuckets(t *testing.T) {
	h := newHist()
	// 三个样本落在三个不同桶：5ms（<=0.01）、100ms（<=0.1）、800ms（<=1）。
	h.observe(5 * time.Millisecond)
	h.observe(100 * time.Millisecond)
	h.observe(800 * time.Millisecond)

	var b strings.Builder
	h.write(&b, "test_duration_seconds", "test")
	buckets, sum, count := parseBuckets(t, b.String(), "test_duration_seconds")

	if count != 3 {
		t.Fatalf("count = %d, want 3", count)
	}
	if sum < 0.9 || sum > 0.91 {
		t.Fatalf("sum = %f, want ~0.905", sum)
	}
	// 累计口径：0.01 桶只有 1 个，0.1 桶累计 2 个。
	if got := buckets["0.01"]; got != 1 {
		t.Fatalf("le=0.01 = %d, want 1", got)
	}
	if got := buckets["0.1"]; got != 2 {
		t.Fatalf("le=0.1 = %d, want 2", got)
	}
	if got := buckets["1"]; got != 3 {
		t.Fatalf("le=1 = %d, want 3", got)
	}
	if got := buckets["+Inf"]; got != 3 {
		t.Fatalf("le=+Inf = %d, want 3", got)
	}
	// 单调不减。
	var prev uint64
	for _, ub := range durationBuckets {
		le := strconv.FormatFloat(ub, 'g', -1, 64)
		cur := buckets[le]
		if cur < prev {
			t.Fatalf("bucket le=%s regressed: %d < %d", le, cur, prev)
		}
		prev = cur
	}
}

// TestHistBoundaryAndOverflow 边界取「小于等于」：正好等于上界落进该桶，
// 超过最大上界的样本进 +Inf，不能被丢掉。
func TestHistBoundaryAndOverflow(t *testing.T) {
	h := newHist()
	h.observe(100 * time.Millisecond) // 正好等于 0.1
	h.observe(10 * time.Minute)       // 远大于最大上界 300s

	var b strings.Builder
	h.write(&b, "boundary_seconds", "test")
	buckets, _, count := parseBuckets(t, b.String(), "boundary_seconds")

	if count != 2 {
		t.Fatalf("count = %d, want 2", count)
	}
	if got := buckets["0.1"]; got != 1 {
		t.Fatalf("le=0.1 = %d, want 1 (boundary must be inclusive)", got)
	}
	last := strconv.FormatFloat(durationBuckets[len(durationBuckets)-1], 'g', -1, 64)
	if buckets[last] != 1 {
		t.Fatalf("le=%s = %d, want 1", last, buckets[last])
	}
	if buckets["+Inf"] != 2 {
		t.Fatalf("le=+Inf = %d, want 2", buckets["+Inf"])
	}
}

// TestHistNegativeClamped 负耗时按 0 记：计时器精度问题不该造出负桶。
func TestHistNegativeClamped(t *testing.T) {
	h := newHist()
	h.observe(-5 * time.Millisecond)

	var b strings.Builder
	h.write(&b, "clamp_seconds", "test")
	buckets, sum, count := parseBuckets(t, b.String(), "clamp_seconds")
	if count != 1 {
		t.Fatalf("count = %d, want 1", count)
	}
	if sum != 0 {
		t.Fatalf("sum = %f, want 0", sum)
	}
	if buckets["0.01"] != 1 {
		t.Fatalf("le=0.01 = %d, want 1", buckets["0.01"])
	}
}

// TestRenderExposesHistograms 端到端确认三个耗时指标都以直方图形式出现，
// 且旧的 _sum / _count 仍在（既有看板按这两个名字查询，不能改名）。
func TestRenderExposesHistograms(t *testing.T) {
	ObserveOutboxDispatch(30*time.Millisecond, false)
	ObserveAgentRunEnd("done", 2*time.Second)
	ObserveAgentFirstToken(150 * time.Millisecond)

	out := render()
	for _, name := range []string{
		"modernchat_outbox_dispatch_duration_seconds",
		"modernchat_agent_slo_run_duration_seconds",
		"modernchat_agent_slo_first_token_seconds",
	} {
		if !strings.Contains(out, "# TYPE "+name+" histogram") {
			t.Fatalf("%s 未声明为 histogram", name)
		}
		buckets, _, count := parseBuckets(t, out, name)
		if count == 0 {
			t.Fatalf("%s 没有样本", name)
		}
		if buckets["+Inf"] != count {
			t.Fatalf("%s +Inf 桶 %d 与 count %d 不一致", name, buckets["+Inf"], count)
		}
	}
}
