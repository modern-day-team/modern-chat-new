package handler

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// AdminUpdateHandler 站长后台的图形化更新（检查 / 启动 / 状态轮询）。
// 仅站长可用；命令固定参数无注入面；部署方式不支持时接口返回 400 + 原因。
type AdminUpdateHandler struct {
	updater *service.Updater
	audits  *store.AuditStore
	auto    *service.AutoScheduler
	watch   *service.SourceWatcher
}

func NewAdminUpdateHandler(updater *service.Updater, audits *store.AuditStore, auto *service.AutoScheduler, watch *service.SourceWatcher) *AdminUpdateHandler {
	return &AdminUpdateHandler{updater: updater, audits: audits, auto: auto, watch: watch}
}

// audit 记录更新操作（写失败不影响主流程）。
func (h *AdminUpdateHandler) audit(c *gin.Context, action, detail string) {
	admin := middleware.UserFrom(c)
	if admin == nil || h.audits == nil {
		return
	}
	if err := h.audits.Record(store.AuditEntry{
		AdminID:    admin.ID,
		Action:     action,
		TargetType: "system",
		TargetName: "web_update",
		Detail:     detail,
		IP:         c.ClientIP(),
	}); err != nil {
		slog.Warn("admin audit write failed", "action", action, "err", err.Error())
	}
}

// ensureAvailable 部署方式不支持时统一 400。
func (h *AdminUpdateHandler) ensureAvailable(c *gin.Context) bool {
	if h.updater == nil || !h.updater.Available() {
		fail(c, http.StatusBadRequest, "当前部署方式不支持在线更新（需要 scripts/install.sh 的 systemd 部署；Docker / 裸机请用 scripts/update.sh）")
		return false
	}
	return true
}

// updateStatusView 更新状态 + 自动更新运行态（合并成单个响应，前端一次拿到）。
type updateStatusView struct {
	service.StatusView
	Auto  service.AutoUpdateState  `json:"auto"`
	Watch service.SourceWatchState `json:"watch"`
}

// Status 更新状态与最近日志（前端 2s 轮询）。
func (h *AdminUpdateHandler) Status(c *gin.Context) {
	view := updateStatusView{
		Auto:  service.AutoUpdateState{Result: "idle"},
		Watch: service.SourceWatchState{Result: "idle", SkipReason: "实时源码更新未装配"},
	}
	if h.updater != nil {
		view.StatusView = h.updater.Status()
	}
	if h.auto != nil {
		view.Auto = h.auto.State()
	}
	if h.watch != nil {
		view.Watch = h.watch.State()
	}
	c.JSON(http.StatusOK, view)
}

// Check 检查远端是否有新版本。
func (h *AdminUpdateHandler) Check(c *gin.Context) {
	if !h.ensureAvailable(c) {
		return
	}
	res, err := h.updater.Check()
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// Start 启动更新任务（异步执行；前端轮询 Status 看进度）。
// 请求体可选 {"mode":"release"|"source"}，省略时按当前部署方式。
func (h *AdminUpdateHandler) Start(c *gin.Context) {
	if !h.ensureAvailable(c) {
		return
	}
	var req struct {
		Mode string `json:"mode"`
	}
	_ = c.ShouldBindJSON(&req)
	if !h.updater.Start(req.Mode) {
		fail(c, http.StatusConflict, "有更新任务正在进行中，请稍候")
		return
	}
	detail := "站长触发了在线更新（拉取最新代码并重启服务）"
	if req.Mode == "release" {
		detail = "站长触发了在线更新（下载 Release 发行包并重启服务）"
	}
	h.audit(c, "web_update", detail)
	c.JSON(http.StatusOK, gin.H{"started": true})
}

// queryInt 解析可选的整数查询参数，非法/缺省时返回 0。
func queryInt(c *gin.Context, key string) int {
	n, err := strconv.Atoi(strings.TrimSpace(c.DefaultQuery(key, "0")))
	if err != nil {
		return 0
	}
	return n
}

// Log 当前更新任务的日志窗口（默认最后 30 行，before 游标分页）。
func (h *AdminUpdateHandler) Log(c *gin.Context) {
	if h.updater == nil {
		fail(c, http.StatusBadRequest, "更新功能未装配")
		return
	}
	c.JSON(http.StatusOK, h.updater.LogWindow(queryInt(c, "before"), queryInt(c, "limit")))
}

// Jobs 最近更新任务索引（默认 20 条，最多 50 条）。
func (h *AdminUpdateHandler) Jobs(c *gin.Context) {
	if h.updater == nil {
		fail(c, http.StatusBadRequest, "更新功能未装配")
		return
	}
	limit := queryInt(c, "limit")
	if limit <= 0 {
		limit = 20
	}
	c.JSON(http.StatusOK, gin.H{"jobs": h.updater.Jobs(limit)})
}

// JobLog 历史任务日志窗口（任务结束 / 进程重启后仍可读）。
func (h *AdminUpdateHandler) JobLog(c *gin.Context) {
	if h.updater == nil {
		fail(c, http.StatusBadRequest, "更新功能未装配")
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	window, ok := h.updater.JobLogWindow(id, queryInt(c, "before"), queryInt(c, "limit"))
	if !ok {
		fail(c, http.StatusNotFound, "更新任务不存在")
		return
	}
	c.JSON(http.StatusOK, window)
}

// requireOwner 实时源码更新的启用开关仅站长可操作。
func (h *AdminUpdateHandler) requireOwner(c *gin.Context) bool {
	admin := middleware.UserFrom(c)
	if admin == nil || !admin.IsOwner {
		fail(c, http.StatusForbidden, "仅站长可操作实时源码更新")
		return false
	}
	return true
}

// WatchEnable 启用实时源码更新。必须：站长 + 当前登录密码校验通过。
func (h *AdminUpdateHandler) WatchEnable(c *gin.Context) {
	if !h.requireOwner(c) {
		return
	}
	if h.watch == nil {
		fail(c, http.StatusBadRequest, "实时源码更新未装配（WEB_UPDATE=false 或非源码部署）")
		return
	}
	if st := h.watch.State(); !st.Available {
		fail(c, http.StatusBadRequest, "实时源码更新不可用："+st.SkipReason)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Password) == "" {
		fail(c, http.StatusBadRequest, "请输入当前登录密码")
		return
	}
	admin := middleware.UserFrom(c)
	if admin == nil || bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(req.Password)) != nil {
		fail(c, http.StatusForbidden, "密码校验失败")
		return
	}
	h.watch.SetEnabled(true)
	h.audit(c, "web_update_watch", "站长校验密码后启用实时源码编译更新")
	c.JSON(http.StatusOK, gin.H{"enabled": true})
}

// WatchDisable 关闭实时源码更新。
func (h *AdminUpdateHandler) WatchDisable(c *gin.Context) {
	if !h.requireOwner(c) {
		return
	}
	if h.watch == nil {
		fail(c, http.StatusBadRequest, "实时源码更新未装配")
		return
	}
	h.watch.SetEnabled(false)
	h.audit(c, "web_update_watch", "站长关闭实时源码编译更新")
	c.JSON(http.StatusOK, gin.H{"enabled": false})
}
