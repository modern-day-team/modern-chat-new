// Package metrics 轻量 Prometheus 指标导出（不引入额外依赖）。
//
// 暴露四类指标：
//   - HTTP 请求计数（按方法 / 路由 / 状态码）
//   - WS 在线连接数
//   - 用户 / 消息总量与进程运行时长
//   - Outbox 积压、最老待处理延迟与投递耗时（无高基数标签）
//
// 刻意不做高基数标签（不记录 URL 查询串、不做真实路径），
// 否则一次扫描就能把 Prometheus 的 time series 撑爆。
package metrics

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"fmt"
	"net/http"
	"net/netip"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

type counterKey struct {
	Method string
	Path   string
	Status string
}

var (
	// httpCounts 是 counterKey → *atomic.Uint64 的无锁读表（sync.Map）。
	//
	// 此前是「一把 RWMutex + 普通 map」：每个请求要拿两次读锁（计数一次、耗时
	// 直方图一次），且与 /api/metrics 的渲染互斥。与 middleware.LimiterStore
	// 同款做法：读路径只走 sync.Map.Load + 原子自增，insertMu 只保护「首次建桶」
	// （每个 series 一生一次）。
	httpCounts   sync.Map // counterKey -> *atomic.Uint64
	httpInsertMu sync.Mutex

	db        *gorm.DB
	onlineFn  func() int
	startedAt = time.Now()

	// 用户 / 消息总量 gauge 的短 TTL 缓存：Prometheus 默认 15-30s 抓取一次，
	// 每次都对 messages 全表 COUNT 在千万级时是秒级扫描，还会周期性挤占
	// buffer pool。60s TTL 把抓取风暴变成每分钟最多一次查询——总量 gauge
	// 短期不精确，运维指标可接受。
	countsMu       sync.Mutex
	countsAt       time.Time
	countsUsers    int64
	countsMessages int64
	countsOutbox   outboxCounts

	// Outbox 投递计数由 ws worker 直接累加，不查库、无高基数标签。
	outboxDispatchTotal  atomic.Uint64
	outboxDispatchFailed atomic.Uint64
	outboxDispatchDur    = newHist()

	// Agent SLO（P5）：run 状态、首 token、工具/审批计数。进程内原子量，无高基数标签。
	agentRunsStarted  atomic.Uint64
	agentRunsDone     atomic.Uint64
	agentRunsFailed   atomic.Uint64
	agentRunsCanceled atomic.Uint64
	agentToolCalls    atomic.Uint64
	agentApprovals    atomic.Uint64
	agentRunDur       = newHist()
	agentFirstTokDur  = newHist()
)

// durationBuckets 是所有耗时直方图共用的固定上界（秒）。
//
// 设计文档 §13.36 留的口子就是「只有 sum/count，高精度分位数留给直方图」：
// sum/count 只能算均值，P95 会被长尾拉平。桶太少会让分位数跳变，
// 太多则放大每次抓取的体积——这组覆盖「毫秒级到 5 分钟」的实际区间，
// 且刻意不带 user/conv 标签（高基数会撑爆 Prometheus 的 series）。
var durationBuckets = []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}

// hist 是手写的 Prometheus 直方图：每个桶一个原子计数，读侧无锁，
// 与项目「不引入额外依赖」的口径一致（未引入 client_golang）。
type hist struct {
	// counts 比 durationBuckets 多一格，最后一格是 +Inf（超过最大上界）。
	counts []atomic.Uint64
	sumNS  atomic.Uint64
	total  atomic.Uint64
}

func newHist() *hist {
	return &hist{counts: make([]atomic.Uint64, len(durationBuckets)+1)}
}

// observe 记录一次观测。负值按 0 处理：计时器精度问题不该造出负桶。
func (h *hist) observe(d time.Duration) {
	if d < 0 {
		d = 0
	}
	sec := d.Seconds()
	idx := len(durationBuckets)
	for i, ub := range durationBuckets {
		if sec <= ub {
			idx = i
			break
		}
	}
	h.counts[idx].Add(1)
	h.sumNS.Add(uint64(d))
	h.total.Add(1)
}

// write 按 Prometheus 文本格式输出：_bucket 必须是**累计**计数（le 为「小于等于」），
// 否则 histogram_quantile 算出来的分位数没有意义。
func (h *hist) write(b *strings.Builder, name, help string) {
	fmt.Fprintf(b, "# HELP %s %s\n", name, help)
	fmt.Fprintf(b, "# TYPE %s histogram\n", name)
	var cum uint64
	for i, ub := range durationBuckets {
		cum += h.counts[i].Load()
		fmt.Fprintf(b, "%s_bucket{le=%q} %d\n", name, strconv.FormatFloat(ub, 'g', -1, 64), cum)
	}
	cum += h.counts[len(durationBuckets)].Load()
	fmt.Fprintf(b, "%s_bucket{le=\"+Inf\"} %d\n", name, cum)
	fmt.Fprintf(b, "%s_sum %.6f\n", name, float64(h.sumNS.Load())/float64(time.Second))
	fmt.Fprintf(b, "%s_count %d\n", name, h.total.Load())
}

// writeSamples 只输出样本行（HELP/TYPE 由调用方写一次）：labels 是已经格式化好的
// `method="GET",path="/api/x"`，为空时不加标签组。用于同一指标族下的多条 series。
func (h *hist) writeSamples(b *strings.Builder, name, labels string) {
	sep := ""
	if labels != "" {
		sep = ","
	}
	bucket := func(le string, v uint64) {
		fmt.Fprintf(b, "%s_bucket{%s%sle=%q} %d\n", name, labels, sep, le, v)
	}
	var cum uint64
	for i, ub := range durationBuckets {
		cum += h.counts[i].Load()
		bucket(strconv.FormatFloat(ub, 'g', -1, 64), cum)
	}
	cum += h.counts[len(durationBuckets)].Load()
	bucket("+Inf", cum)
	fmt.Fprintf(b, "%s_sum{%s} %.6f\n", name, labels, float64(h.sumNS.Load())/float64(time.Second))
	fmt.Fprintf(b, "%s_count{%s} %d\n", name, labels, h.total.Load())
}

type outboxCounts struct {
	Pending          int64
	Processing       int64
	Failed           int64
	OldestPendingAge float64
}

const countsTTL = time.Minute

// ObserveOutboxDispatch 记录一次 outbox 投递结果，供 /api/metrics 暴露延迟分布与失败率。
func ObserveOutboxDispatch(d time.Duration, failed bool) {
	outboxDispatchTotal.Add(1)
	if failed {
		outboxDispatchFailed.Add(1)
	}
	if d > 0 {
		outboxDispatchDur.observe(d)
	}
}

// ObserveAgentRunStart 记录一次 run 启动（用于 SLO 成功率分母）。
func ObserveAgentRunStart() { agentRunsStarted.Add(1) }

// ObserveAgentRunEnd 记录终态与耗时；done/failed/canceled 分开计数。
func ObserveAgentRunEnd(status string, d time.Duration) {
	switch status {
	case "done":
		agentRunsDone.Add(1)
	case "canceled":
		agentRunsCanceled.Add(1)
	default:
		agentRunsFailed.Add(1)
	}
	if d > 0 {
		agentRunDur.observe(d)
	}
}

// ObserveAgentFirstToken 记录 run 首个增量到达耗时（SLO：首 token 延迟）。
func ObserveAgentFirstToken(d time.Duration) {
	if d <= 0 {
		return
	}
	agentFirstTokDur.observe(d)
}

// ObserveAgentToolCall / ObserveAgentApproval 记录工具与审批次数。
func ObserveAgentToolCall() { agentToolCalls.Add(1) }
func ObserveAgentApproval() { agentApprovals.Add(1) }

// cachedCounts 过期即重查，查询失败沿用旧值（与原实现「失败记 0」不同但更稳）。
func cachedCounts() (users int64, messages int64, outbox outboxCounts) {
	countsMu.Lock()
	defer countsMu.Unlock()
	if countsAt.IsZero() || time.Since(countsAt) >= countsTTL {
		var u, m int64
		db.Model(&model.User{}).Count(&u)
		db.Model(&model.Message{}).Count(&m)
		var oc outboxCounts
		db.Model(&model.MessageOutbox{}).Where("status = ?", "pending").Count(&oc.Pending)
		db.Model(&model.MessageOutbox{}).Where("status = ?", "processing").Count(&oc.Processing)
		db.Model(&model.MessageOutbox{}).Where("status = ?", "failed").Count(&oc.Failed)
		var oldest sql.NullTime
		db.Model(&model.MessageOutbox{}).
			Where("status = ?", "pending").
			Select("MIN(next_attempt_at)").
			Scan(&oldest)
		if oldest.Valid {
			oc.OldestPendingAge = time.Since(oldest.Time).Seconds()
			if oc.OldestPendingAge < 0 {
				oc.OldestPendingAge = 0
			}
		}
		countsUsers, countsMessages, countsOutbox, countsAt = u, m, oc, time.Now()
	}
	return countsUsers, countsMessages, countsOutbox
}

// Init 注入依赖。online 可为 nil（未启用 WS 时）。
func Init(database *gorm.DB, online func() int) {
	db = database
	onlineFn = online
}

// ObserveHTTP 记录一次请求。
func ObserveHTTP(method, path string, status int) {
	k := counterKey{Method: method, Path: path, Status: http.StatusText(status)}
	if k.Status == "" {
		k.Status = strconv.Itoa(status)
	}
	if v, ok := httpCounts.Load(k); ok {
		v.(*atomic.Uint64).Add(1)
		return
	}
	// 慢路径：新 series 首次出现时建计数器（双重检查，并发首次只建一个）
	httpInsertMu.Lock()
	v, ok := httpCounts.Load(k)
	if !ok {
		c := new(atomic.Uint64)
		httpCounts.Store(k, c)
		v = c
	}
	httpInsertMu.Unlock()
	v.(*atomic.Uint64).Add(1)
}

// Middleware HTTP 指标采集中间件。必须在路由匹配之后才能拿到 FullPath，
// 因此用 c.Next() 之后再记录。
func Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		path := c.FullPath()
		if path == "" {
			path = "unmatched"
		}
		ObserveHTTP(c.Request.Method, path, c.Writer.Status())
		ObserveHTTPLatency(c.Request.Method, path, time.Since(start))
	}
}

// latencyKey 只带 method + 路由模板：把查询串或真实 id 拼进来会立刻产生
// 无限多条 series，而 Prometheus 的 series 数是有限资源。
type latencyKey struct {
	Method string
	Path   string
}

// maxLatencySeries 是路由级耗时直方图的 series 上限。正常路由表在百级，
// 512 足够；超限说明有非模板路径漏进来了（例如把 unmatched 写成真实 URL），
// 此时丢弃新序列并计数，而不是让 series 数随流量无限增长。
const maxLatencySeries = 512

var (
	latencies sync.Map // latencyKey -> *hist
	// latencySeries 与 latencies 同步增减，供「series 上限」判定用（sync.Map 没有 Len）。
	latencySeries atomic.Int64
	// latencyInsertMu 只保护「上限判定 + 首次插入」，读路径不取。
	latencyInsertMu sync.Mutex
	latencyDropped  atomic.Uint64
)

// latencyFor 取或新建某条路由的耗时直方图；超过 series 上限时返回 nil（调用方丢弃并计数）。
func latencyFor(k latencyKey) *hist {
	latencyInsertMu.Lock()
	defer latencyInsertMu.Unlock()
	if v, ok := latencies.Load(k); ok {
		return v.(*hist)
	}
	if latencySeries.Load() >= maxLatencySeries {
		latencyDropped.Add(1)
		return nil
	}
	h := newHist()
	latencies.Store(k, h)
	latencySeries.Add(1)
	return h
}

// ObserveHTTPLatency 记录一次请求耗时（按路由模板与方法聚合）。
//
// 只记耗时分布、不带状态码：状态码已经在 modernchat_http_requests_total 里，
// 再乘一个维度只会让 series 数量翻几倍，而排查延迟时几乎总是看 2xx 的成功路径。
func ObserveHTTPLatency(method, path string, d time.Duration) {
	// 不跳过 0 时长：Windows 等平台的时钟粒度可能让极快请求测出 0，
	// 跳过会把「快请求」从分母里悄悄抹掉，让分位数系统性偏高。
	// 负值由 hist.observe 内部归零。
	k := latencyKey{Method: method, Path: path}
	v, ok := latencies.Load(k)
	var h *hist
	if ok {
		h = v.(*hist)
	} else if h = latencyFor(k); h == nil {
		// 超过 series 上限：丢弃并计数（已在 latencyFor 内累加）
		return
	}
	h.observe(d)
}

// isLoopbackIP 判断来源是否本机回环（开发环境无 token 时的唯一放行条件）。
func isLoopbackIP(raw string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	return err == nil && addr.IsLoopback()
}

// Handler 指标导出端点。token 非空时要求 Authorization: Bearer <token>；
// token 为空时仅 allowEmpty 为真（开发环境）才放行，生产不得裸暴露运营指标。
func Handler(token string, allowEmpty bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if token == "" {
			// 空 token 只允许开发环境的本机访问：即便没配 METRICS_TOKEN，
			// 非 release 部署也不能把路由表/调用统计暴露给整个内网。
			if !allowEmpty || !isLoopbackIP(c.ClientIP()) {
				c.String(http.StatusUnauthorized, "unauthorized")
				return
			}
		}
		if token != "" {
			// 先各自哈希再定长比较，避免按字节比较 token 带来的时序侧信道。
			got := sha256.Sum256([]byte(c.GetHeader("Authorization")))
			want := sha256.Sum256([]byte("Bearer " + token))
			if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
				c.String(http.StatusUnauthorized, "unauthorized")
				return
			}
		}
		c.Header("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		c.String(http.StatusOK, render())
	}
}

func render() string {
	var b strings.Builder

	var keys []counterKey
	httpCounts.Range(func(k, _ any) bool {
		keys = append(keys, k.(counterKey))
		return true
	})
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Path != keys[j].Path {
			return keys[i].Path < keys[j].Path
		}
		if keys[i].Method != keys[j].Method {
			return keys[i].Method < keys[j].Method
		}
		return keys[i].Status < keys[j].Status
	})

	b.WriteString("# HELP modernchat_http_requests_total HTTP 请求总数（按路由与状态码）\n")
	b.WriteString("# TYPE modernchat_http_requests_total counter\n")
	for _, k := range keys {
		v, ok := httpCounts.Load(k)
		if !ok {
			continue
		}
		n := v.(*atomic.Uint64).Load()
		fmt.Fprintf(&b, "modernchat_http_requests_total{method=%q,path=%q,status=%q} %d\n",
			k.Method, k.Path, k.Status, n)
	}

	// 路由级耗时分布：单消息 P99 < 100ms 这类验收指标必须有可按路由切分的分位数，
	// 否则只能看全局均值，热点接口会被其它接口摊平。
	var lkeys []latencyKey
	latencies.Range(func(k, _ any) bool {
		lkeys = append(lkeys, k.(latencyKey))
		return true
	})
	sort.Slice(lkeys, func(i, j int) bool {
		if lkeys[i].Path != lkeys[j].Path {
			return lkeys[i].Path < lkeys[j].Path
		}
		return lkeys[i].Method < lkeys[j].Method
	})
	b.WriteString("# HELP modernchat_http_request_duration_seconds HTTP 请求耗时分布（秒，按路由模板与方法）\n")
	b.WriteString("# TYPE modernchat_http_request_duration_seconds histogram\n")
	for _, k := range lkeys {
		v, ok := latencies.Load(k)
		if !ok {
			continue
		}
		v.(*hist).writeSamples(&b, "modernchat_http_request_duration_seconds",
			fmt.Sprintf("method=%q,path=%q", k.Method, k.Path))
	}
	b.WriteString("# HELP modernchat_http_latency_dropped_series_total 因超过 series 上限而未记录耗时的请求数\n")
	b.WriteString("# TYPE modernchat_http_latency_dropped_series_total counter\n")
	fmt.Fprintf(&b, "modernchat_http_latency_dropped_series_total %d\n", latencyDropped.Load())

	online := 0
	if onlineFn != nil {
		online = onlineFn()
	}
	b.WriteString("# HELP modernchat_ws_online_connections 当前 WS 连接数\n")
	b.WriteString("# TYPE modernchat_ws_online_connections gauge\n")
	fmt.Fprintf(&b, "modernchat_ws_online_connections %d\n", online)

	var users, messages int64
	var outbox outboxCounts
	if db != nil {
		users, messages, outbox = cachedCounts()
	}
	b.WriteString("# HELP modernchat_users_total 用户总数\n")
	b.WriteString("# TYPE modernchat_users_total gauge\n")
	fmt.Fprintf(&b, "modernchat_users_total %d\n", users)
	b.WriteString("# HELP modernchat_messages_total 消息总数\n")
	b.WriteString("# TYPE modernchat_messages_total gauge\n")
	fmt.Fprintf(&b, "modernchat_messages_total %d\n", messages)

	b.WriteString("# HELP modernchat_outbox_pending 待投递事件数\n")
	b.WriteString("# TYPE modernchat_outbox_pending gauge\n")
	fmt.Fprintf(&b, "modernchat_outbox_pending %d\n", outbox.Pending)
	b.WriteString("# HELP modernchat_outbox_processing 处理中事件数\n")
	b.WriteString("# TYPE modernchat_outbox_processing gauge\n")
	fmt.Fprintf(&b, "modernchat_outbox_processing %d\n", outbox.Processing)
	b.WriteString("# HELP modernchat_outbox_failed 超过重试上限的事件数\n")
	b.WriteString("# TYPE modernchat_outbox_failed gauge\n")
	fmt.Fprintf(&b, "modernchat_outbox_failed %d\n", outbox.Failed)
	b.WriteString("# HELP modernchat_outbox_oldest_pending_age_seconds 最老待投递事件已等待秒数\n")
	b.WriteString("# TYPE modernchat_outbox_oldest_pending_age_seconds gauge\n")
	fmt.Fprintf(&b, "modernchat_outbox_oldest_pending_age_seconds %.2f\n", outbox.OldestPendingAge)
	b.WriteString("# HELP modernchat_outbox_dispatch_total Outbox 投递尝试总数\n")
	b.WriteString("# TYPE modernchat_outbox_dispatch_total counter\n")
	fmt.Fprintf(&b, "modernchat_outbox_dispatch_total %d\n", outboxDispatchTotal.Load())
	b.WriteString("# HELP modernchat_outbox_dispatch_failed_total Outbox 投递失败总数\n")
	b.WriteString("# TYPE modernchat_outbox_dispatch_failed_total counter\n")
	fmt.Fprintf(&b, "modernchat_outbox_dispatch_failed_total %d\n", outboxDispatchFailed.Load())
	outboxDispatchDur.write(&b, "modernchat_outbox_dispatch_duration_seconds", "Outbox 投递耗时分布（秒）")

	b.WriteString("# HELP modernchat_agent_slo_runs_total Agent run 总数（按终态）\n")
	b.WriteString("# TYPE modernchat_agent_slo_runs_total counter\n")
	fmt.Fprintf(&b, "modernchat_agent_slo_runs_total{status=\"started\"} %d\n", agentRunsStarted.Load())
	fmt.Fprintf(&b, "modernchat_agent_slo_runs_total{status=\"done\"} %d\n", agentRunsDone.Load())
	fmt.Fprintf(&b, "modernchat_agent_slo_runs_total{status=\"failed\"} %d\n", agentRunsFailed.Load())
	fmt.Fprintf(&b, "modernchat_agent_slo_runs_total{status=\"canceled\"} %d\n", agentRunsCanceled.Load())
	agentRunDur.write(&b, "modernchat_agent_slo_run_duration_seconds", "Agent run 耗时分布（秒）")
	agentFirstTokDur.write(&b, "modernchat_agent_slo_first_token_seconds", "Agent 首 token 耗时分布（秒）")
	b.WriteString("# HELP modernchat_agent_slo_tool_calls_total 工具调用总数\n")
	b.WriteString("# TYPE modernchat_agent_slo_tool_calls_total counter\n")
	fmt.Fprintf(&b, "modernchat_agent_slo_tool_calls_total %d\n", agentToolCalls.Load())
	b.WriteString("# HELP modernchat_agent_slo_approvals_total 审批请求总数\n")
	b.WriteString("# TYPE modernchat_agent_slo_approvals_total counter\n")
	fmt.Fprintf(&b, "modernchat_agent_slo_approvals_total %d\n", agentApprovals.Load())

	b.WriteString("# HELP modernchat_uptime_seconds 进程运行时长（秒）\n")
	b.WriteString("# TYPE modernchat_uptime_seconds gauge\n")
	fmt.Fprintf(&b, "modernchat_uptime_seconds %.0f\n", time.Since(startedAt).Seconds())

	b.WriteString("# HELP modernchat_goroutines 当前 goroutine 数\n")
	b.WriteString("# TYPE modernchat_goroutines gauge\n")
	fmt.Fprintf(&b, "modernchat_goroutines %d\n", runtime.NumGoroutine())

	// 堆内存与 DB 池等待是性能基线的两个关键维度：前者看内存增长/泄漏趋势，
	// 后者在连接池打满时先于慢查询暴露饱和（WaitCount 持续上涨 = 请求在排队等连接）。
	// 两者都是 O(1) 读取（Stats 内部快照 / ReadMemStats 无 STW），可每次抓取直接取。
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	b.WriteString("# HELP modernchat_heap_alloc_bytes 当前堆分配字节数\n")
	b.WriteString("# TYPE modernchat_heap_alloc_bytes gauge\n")
	fmt.Fprintf(&b, "modernchat_heap_alloc_bytes %d\n", mem.HeapAlloc)
	b.WriteString("# HELP modernchat_heap_sys_bytes 从系统申请的堆字节数\n")
	b.WriteString("# TYPE modernchat_heap_sys_bytes gauge\n")
	fmt.Fprintf(&b, "modernchat_heap_sys_bytes %d\n", mem.Sys)

	if db != nil {
		if sqlDB, e := db.DB(); e == nil {
			st := sqlDB.Stats()
			b.WriteString("# HELP modernchat_db_pool_open_connections 连接池已建立连接数\n")
			b.WriteString("# TYPE modernchat_db_pool_open_connections gauge\n")
			fmt.Fprintf(&b, "modernchat_db_pool_open_connections %d\n", st.OpenConnections)
			b.WriteString("# HELP modernchat_db_pool_in_use_connections 连接池使用中连接数\n")
			b.WriteString("# TYPE modernchat_db_pool_in_use_connections gauge\n")
			fmt.Fprintf(&b, "modernchat_db_pool_in_use_connections %d\n", st.InUse)
			b.WriteString("# HELP modernchat_db_pool_wait_count_total 等待空闲连接的累计次数\n")
			b.WriteString("# TYPE modernchat_db_pool_wait_count_total counter\n")
			fmt.Fprintf(&b, "modernchat_db_pool_wait_count_total %d\n", st.WaitCount)
			b.WriteString("# HELP modernchat_db_pool_wait_duration_seconds_total 等待空闲连接的累计时长（秒）\n")
			b.WriteString("# TYPE modernchat_db_pool_wait_duration_seconds_total counter\n")
			fmt.Fprintf(&b, "modernchat_db_pool_wait_duration_seconds_total %.6f\n", st.WaitDuration.Seconds())
		}
	}

	return b.String()
}

// resetLatencySeries 清空路由级耗时序列并归零 dropped 计数（测试用）。
func resetLatencySeries() {
	latencies.Range(func(k, _ any) bool {
		latencies.Delete(k)
		return true
	})
	latencySeries.Store(0)
	latencyDropped.Store(0)
}

// setHTTPCounts 替换 HTTP 请求计数表（测试用；传 nil 即清空）。
func setHTTPCounts(m map[counterKey]*atomic.Uint64) {
	httpCounts.Range(func(k, _ any) bool {
		httpCounts.Delete(k)
		return true
	})
	for k, v := range m {
		httpCounts.Store(k, v)
	}
}
