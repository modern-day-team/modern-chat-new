// Package site 站点级 HTTP 接口（健康检查 / 版本）。
package site

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/version"
)

// readinessTimeout 单次就绪检查的上限：探针通常每 10 秒一次，
// 卡死的数据库连接不能把 /readyz 也拖成超时，否则编排器看到的是
// 「探针无响应」而不是明确的 503。
const readinessTimeout = 2 * time.Second

// DefaultOutboxMaxLag 是就绪探针容忍的最老 outbox 积压时长。
// 超过它多半意味着 worker 停滞或事件持续失败：新消息仍能入库，
// 但在线广播已经不可靠，编排器应把实例摘流而不是继续把用户分进来。
const DefaultOutboxMaxLag = 5 * time.Minute

// Pinger 就绪探针需要的最小数据库能力（*sql.DB 直接满足）。
type Pinger interface {
	PingContext(ctx context.Context) error
}

// Prober 就绪检查依赖。
// Backlog 为 nil 表示未启用 outbox（同步分发 / 集成测试），跳过积压检查。
type Prober struct {
	DB      Pinger
	Backlog func() (pending int64, oldest time.Duration, err error)
	MaxLag  time.Duration // <=0 时取 DefaultOutboxMaxLag
}

// Health 探活端点（免鉴权）。保留给既有部署与 uptime 监控；
// 与 Livez 等价，新增编排器请用 /api/livez 与 /api/readyz。
func Health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Livez GET /api/livez
// 存活探针：只回答「进程还能处理请求」，不碰任何外部依赖。
// 刻意不和就绪探针合并——数据库抖一下不该让编排器重启进程。
func Livez(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// Readyz GET /api/readyz
// 就绪探针：数据库可达且 outbox 未长期积压才算就绪，否则 503。
// 维护模式不影响本接口：维护中的实例对「摘流」这件事仍是就绪的。
func (p Prober) Readyz(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), readinessTimeout)
	defer cancel()

	checks := gin.H{}
	ready := true

	switch {
	case p.DB == nil:
		checks["database"] = "unconfigured"
	case p.DB.PingContext(ctx) != nil:
		checks["database"] = "unreachable"
		ready = false
	default:
		checks["database"] = "ok"
	}

	if p.Backlog != nil {
		pending, oldest, err := p.Backlog()
		if err != nil {
			checks["outbox"] = gin.H{"state": "unreadable"}
			ready = false
		} else {
			maxLag := p.MaxLag
			if maxLag <= 0 {
				maxLag = DefaultOutboxMaxLag
			}
			state := "ok"
			if oldest > maxLag {
				state = "lagging"
				ready = false
			}
			checks["outbox"] = gin.H{
				"state":         state,
				"pending":       pending,
				"oldestSeconds": int64(oldest.Seconds()),
			}
		}
	}

	if !ready {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"status": "unavailable",
			"checks": checks,
			"error":  "服务未就绪",
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "checks": checks})
}

// Version 当前构建版本（免鉴权；用于运维核对升级是否生效）。
func Version(c *gin.Context) {
	c.JSON(http.StatusOK, version.Current())
}
