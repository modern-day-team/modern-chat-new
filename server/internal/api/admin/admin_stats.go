package admin

import (
	"github.com/gin-gonic/gin"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"net/http"
	"runtime"
	"time"
)

// statsSnapshot 单飞加载计数：并发请求在锁内只跑一轮查询，失败不写缓存。
func (h *AdminHandler) statsSnapshot() (adminStatsSnapshot, error) {
	h.statsMu.Lock()
	defer h.statsMu.Unlock()
	if !h.statsAt.IsZero() && time.Since(h.statsAt) < adminStatsTTL {
		return h.statsSnap, nil
	}
	var s adminStatsSnapshot
	var err error
	if s.usersTotal, err = h.users.Count(); err != nil {
		return s, err
	}
	if s.usersToday, err = h.users.CountToday(); err != nil {
		return s, err
	}
	if s.usersBanned, err = h.users.CountBanned(); err != nil {
		return s, err
	}
	if s.admins, err = h.users.CountByRole("admin"); err != nil {
		return s, err
	}
	if s.single, s.group, err = h.convs.CountByType(); err != nil {
		return s, err
	}
	if s.msgsTotal, err = h.msgs.Count(); err != nil {
		return s, err
	}
	if s.msgsToday, err = h.msgs.CountToday(); err != nil {
		return s, err
	}
	if s.installed, s.enabled, s.disabled, err = h.plugins.AdminStats(); err != nil {
		return s, err
	}
	h.statsSnap = s
	h.statsAt = time.Now()
	return s, nil
}

// Stats 后台概览：用户 / 会话 / 消息 / 插件 / 在线数 / 运行时长。
// DB 计数走 15 秒缓存；在线数与运行时长每次实时计算。

// Stats 后台概览：用户 / 会话 / 消息 / 插件 / 在线数 / 运行时长。
// DB 计数走 15 秒缓存；在线数与运行时长每次实时计算。
func (h *AdminHandler) Stats(c *gin.Context) {
	s, err := h.statsSnapshot()
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"users": gin.H{
			"total":  s.usersTotal,
			"today":  s.usersToday,
			"banned": s.usersBanned,
			"admins": s.admins,
		},
		"conversations": gin.H{"single": s.single, "group": s.group},
		"messages":      gin.H{"total": s.msgsTotal, "today": s.msgsToday},
		"plugins":       gin.H{"installed": s.installed, "enabled": s.enabled, "disabled": s.disabled},
		"online":        httpx.NotifyFor(c).OnlineCount(),
		"uptimeSeconds": int64(time.Since(adminStartedAt).Seconds()),
		"goVersion":     runtime.Version(),
	})
}

// UserDetail 单个用户详情：基础资料 + 会话 / 消息 / 插件计数 + 是否在线。
