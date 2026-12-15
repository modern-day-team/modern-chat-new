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
	mu         sync.RWMutex
	httpCounts = map[counterKey]*atomic.Uint64{}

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
	outboxDispatchTotal    atomic.Uint64
	outboxDispatchFailed   atomic.Uint64
	outboxDispatchDurSumNS atomic.Uint64
	outboxDispatchDurCount atomic.Uint64

	// Agent SLO（P5）：run 状态、首 token、工具/审批计数。进程内原子量，无高基数标签。
	agentRunsStarted   atomic.Uint64
	agentRunsDone      atomic.Uint64
	agentRunsFailed    atomic.Uint64
	agentRunsCanceled  atomic.Uint64
	agentRunDurSumNS   atomic.Uint64
	agentRunDurCount   atomic.Uint64
	agentFirstTokSumNS atomic.Uint64
	agentFirstTokCount atomic.Uint64
	agentToolCalls     atomic.Uint64
	agentApprovals     atomic.Uint64
)

type outboxCounts struct {
	Pending          int64
	Processing       int64
	Failed           int64
	OldestPendingAge float64
}

const countsTTL = time.Minute

// ObserveOutboxDispatch 记录一次 outbox 投递结果，供 /api/metrics 暴露延迟与失败率。
func ObserveOutboxDispatch(d time.Duration, failed bool) {
	outboxDispatchTotal.Add(1)
	if failed {
		outboxDispatchFailed.Add(1)
	}
	if d > 0 {
		outboxDispatchDurSumNS.Add(uint64(d))
		outboxDispatchDurCount.Add(1)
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
		agentRunDurSumNS.Add(uint64(d))
		agentRunDurCount.Add(1)
	}
}

// ObserveAgentFirstToken 记录 run 首个增量到达耗时（SLO：首 token 延迟）。
func ObserveAgentFirstToken(d time.Duration) {
	if d <= 0 {
		return
	}
	agentFirstTokSumNS.Add(uint64(d))
	agentFirstTokCount.Add(1)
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
		k.Status = fmt.Sprintf("%d", status)
	}
	mu.RLock()
	c := httpCounts[k]
	mu.RUnlock()
	if c != nil {
		c.Add(1)
		return
	}
	mu.Lock()
	// 双重检查：并发首次写入只保留一个计数器
	if c = httpCounts[k]; c == nil {
		c = new(atomic.Uint64)
		httpCounts[k] = c
	}
	mu.Unlock()
	c.Add(1)
}

// Middleware HTTP 指标采集中间件。必须在路由匹配之后才能拿到 FullPath，
// 因此用 c.Next() 之后再记录。
func Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		path := c.FullPath()
		if path == "" {
			path = "unmatched"
		}
		ObserveHTTP(c.Request.Method, path, c.Writer.Status())
	}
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

	mu.RLock()
	keys := make([]counterKey, 0, len(httpCounts))
	for k := range httpCounts {
		keys = append(keys, k)
	}
	mu.RUnlock()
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
		mu.RLock()
		n := httpCounts[k].Load()
		mu.RUnlock()
		fmt.Fprintf(&b, "modernchat_http_requests_total{method=%q,path=%q,status=%q} %d\n",
			k.Method, k.Path, k.Status, n)
	}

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
	b.WriteString("# HELP modernchat_outbox_dispatch_duration_seconds_sum Outbox 投递耗时总和（秒）\n")
	b.WriteString("# TYPE modernchat_outbox_dispatch_duration_seconds_sum counter\n")
	fmt.Fprintf(&b, "modernchat_outbox_dispatch_duration_seconds_sum %.6f\n", float64(outboxDispatchDurSumNS.Load())/float64(time.Second))
	b.WriteString("# HELP modernchat_outbox_dispatch_duration_seconds_count Outbox 投递耗时样本数\n")
	b.WriteString("# TYPE modernchat_outbox_dispatch_duration_seconds_count counter\n")
	fmt.Fprintf(&b, "modernchat_outbox_dispatch_duration_seconds_count %d\n", outboxDispatchDurCount.Load())

	b.WriteString("# HELP modernchat_agent_slo_runs_total Agent run 总数（按终态）\n")
	b.WriteString("# TYPE modernchat_agent_slo_runs_total counter\n")
	fmt.Fprintf(&b, "modernchat_agent_slo_runs_total{status=\"started\"} %d\n", agentRunsStarted.Load())
	fmt.Fprintf(&b, "modernchat_agent_slo_runs_total{status=\"done\"} %d\n", agentRunsDone.Load())
	fmt.Fprintf(&b, "modernchat_agent_slo_runs_total{status=\"failed\"} %d\n", agentRunsFailed.Load())
	fmt.Fprintf(&b, "modernchat_agent_slo_runs_total{status=\"canceled\"} %d\n", agentRunsCanceled.Load())
	b.WriteString("# HELP modernchat_agent_slo_run_duration_seconds_sum Agent run 总耗时（秒）\n")
	b.WriteString("# TYPE modernchat_agent_slo_run_duration_seconds_sum counter\n")
	fmt.Fprintf(&b, "modernchat_agent_slo_run_duration_seconds_sum %.6f\n", float64(agentRunDurSumNS.Load())/float64(time.Second))
	b.WriteString("# HELP modernchat_agent_slo_run_duration_seconds_count Agent run 耗时样本数\n")
	b.WriteString("# TYPE modernchat_agent_slo_run_duration_seconds_count counter\n")
	fmt.Fprintf(&b, "modernchat_agent_slo_run_duration_seconds_count %d\n", agentRunDurCount.Load())
	b.WriteString("# HELP modernchat_agent_slo_first_token_seconds_sum 首 token 耗时总和（秒）\n")
	b.WriteString("# TYPE modernchat_agent_slo_first_token_seconds_sum counter\n")
	fmt.Fprintf(&b, "modernchat_agent_slo_first_token_seconds_sum %.6f\n", float64(agentFirstTokSumNS.Load())/float64(time.Second))
	b.WriteString("# HELP modernchat_agent_slo_first_token_seconds_count 首 token 样本数\n")
	b.WriteString("# TYPE modernchat_agent_slo_first_token_seconds_count counter\n")
	fmt.Fprintf(&b, "modernchat_agent_slo_first_token_seconds_count %d\n", agentFirstTokCount.Load())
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
