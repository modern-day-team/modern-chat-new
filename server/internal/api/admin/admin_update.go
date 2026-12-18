package admin

import (
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/passhash"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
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
	users   *store.UserStore
	cfg     config.Config
}

func NewAdminUpdateHandler(updater *service.Updater, audits *store.AuditStore, auto *service.AutoScheduler, watch *service.SourceWatcher, users *store.UserStore, cfg config.Config) *AdminUpdateHandler {
	return &AdminUpdateHandler{updater: updater, audits: audits, auto: auto, watch: watch, users: users, cfg: cfg}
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
		httpx.Fail(c, http.StatusBadRequest, "当前部署方式不支持在线更新（Docker 部署请用镜像内脚本更新；其余部署请先在设置中完成一键部署）")
		return false
	}
	return true
}

// updateWatchExclusiveHint 实时源码更新与原更新逻辑互斥的提示（前端文案保持一致）。
const updateWatchExclusiveHint = "已开启实时源码更新，原更新逻辑不可用，若要使用则需要关闭 实时源码更新。"

// watchEnabled 实时源码更新是否已开启；开启后原更新逻辑（检查/开始更新/更新方式）与自动更新一律不可用。
func (h *AdminUpdateHandler) watchEnabled() bool {
	return h.watch != nil && h.watch.Enabled()
}

// ensureNotWatchBlocked 实时源码更新开启时拒绝原更新逻辑，返回 409 + 提示。
func (h *AdminUpdateHandler) ensureNotWatchBlocked(c *gin.Context) bool {
	if h.watchEnabled() {
		httpx.Fail(c, http.StatusConflict, updateWatchExclusiveHint)
		return false
	}
	return true
}

// updateStatusView 更新状态 + 自动更新运行态（合并成单个响应，前端一次拿到）。
type updateStatusView struct {
	service.StatusView
	Auto     service.AutoUpdateState    `json:"auto"`
	Watch    service.SourceWatchState   `json:"watch"`
	Deploy   string                     `json:"deploy"`
	Settings service.UpdateSettingsView `json:"settings"`
	GitHub   service.GitHubState        `json:"github"`
	Boot     service.BootState          `json:"boot"`
}

// Status 更新状态与最近日志（前端每 5s 轮询）。
func (h *AdminUpdateHandler) Status(c *gin.Context) {
	view := updateStatusView{
		Auto:   service.AutoUpdateState{Result: "idle"},
		Watch:  service.SourceWatchState{Result: "idle", SkipReason: "实时源码更新未装配"},
		Deploy: service.DeployNone,
		Boot:   service.BootState{Reason: "更新功能未装配"},
	}
	if h.updater != nil {
		view.StatusView = h.updater.Status()
		view.Deploy = h.updater.DeployKind()
		view.Settings = h.updater.Settings()
		view.GitHub = h.updater.GitHubState()
		view.Boot = h.updater.BootState()
	}
	if h.auto != nil {
		view.Auto = h.auto.State()
	}
	if h.watch != nil {
		view.Watch = h.watch.State()
	}
	c.JSON(http.StatusOK, view)
}

// Check 检查远端是否有新版本。可选 ?mode=release|source 指定按哪种方式检查
// （缺省/非法时按站长持久化的更新方式）。
func (h *AdminUpdateHandler) Check(c *gin.Context) {
	if !h.ensureAvailable(c) {
		return
	}
	if !h.ensureNotWatchBlocked(c) {
		return
	}
	res, err := h.updater.CheckMode(c.Query("mode"))
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// Start 启动更新任务（异步执行；前端轮询 Status 看进度）。
// 请求体可选 {"mode":"release"|"source"}，省略时按当前部署方式。
func (h *AdminUpdateHandler) Start(c *gin.Context) {
	// 先判可用性：不可用环境统一 400（与既有集成测试契约一致），
	// 可用环境再收紧到站长，避免普通管理员触发拉代码 / 重启服务。
	if !h.ensureAvailable(c) {
		return
	}
	if !h.requireOwner(c) {
		return
	}
	if !h.ensureNotWatchBlocked(c) {
		return
	}
	var req struct {
		Mode string `json:"mode"`
	}
	_ = c.ShouldBindJSON(&req)
	mode := req.Mode
	if mode != "" && mode != "release" && mode != "source" {
		httpx.Fail(c, http.StatusBadRequest, "更新方式只能是 release（二进制更新）或 source（源码更新）")
		return
	}
	if mode != "" && !h.updater.ModeAvailable(mode) {
		httpx.Fail(c, http.StatusBadRequest, "当前部署不支持「"+service.ModeLabel(mode)+"」")
		return
	}
	if !h.updater.Start(mode) {
		httpx.Fail(c, http.StatusConflict, "有更新任务正在进行中，请稍候")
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
		httpx.Fail(c, http.StatusBadRequest, "更新功能未装配")
		return
	}
	c.JSON(http.StatusOK, h.updater.LogWindow(queryInt(c, "before"), queryInt(c, "limit")))
}

// Jobs 最近更新任务索引（默认 20 条，最多 50 条）。
func (h *AdminUpdateHandler) Jobs(c *gin.Context) {
	if h.updater == nil {
		httpx.Fail(c, http.StatusBadRequest, "更新功能未装配")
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
		httpx.Fail(c, http.StatusBadRequest, "更新功能未装配")
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	window, ok := h.updater.JobLogWindow(id, queryInt(c, "before"), queryInt(c, "limit"))
	if !ok {
		httpx.Fail(c, http.StatusNotFound, "更新任务不存在")
		return
	}
	c.JSON(http.StatusOK, window)
}

// checkPassword 校验站长当前登录密码。
// 注意：鉴权中间件用 store.ByIDBasic 装载用户，密码列被 Omit（上下文里的
// PasswordHash 恒为空串），直接比对会永远失败，因此必须按 id 重新读完整用户。
func (h *AdminUpdateHandler) checkPassword(admin *model.User, password string) bool {
	if admin == nil || h.users == nil {
		return false
	}
	u, err := h.users.ByID(admin.ID)
	if err != nil || u == nil || u.PasswordHash == "" {
		return false
	}
	return passhash.Check(u.PasswordHash, password)
}

// requireOwner 在线更新执行与设置（启动更新、更新方式、自动更新、实时源码更新）仅站长可操作。
// Check / Log / Jobs / JobLog 是只读诊断端点，普通管理员仍可访问。
func (h *AdminUpdateHandler) requireOwner(c *gin.Context) bool {
	admin := middleware.UserFrom(c)
	if admin == nil || !admin.IsOwner {
		httpx.Fail(c, http.StatusForbidden, "仅站长可操作在线更新")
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
		httpx.Fail(c, http.StatusBadRequest, "实时源码更新未装配（WEB_UPDATE=false 或非源码部署）")
		return
	}
	if st := h.watch.State(); !st.Available {
		httpx.Fail(c, http.StatusBadRequest, "实时源码更新不可用："+st.SkipReason)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Password) == "" {
		httpx.Fail(c, http.StatusBadRequest, "请输入当前登录密码")
		return
	}
	admin := middleware.UserFrom(c)
	if !h.checkPassword(admin, req.Password) {
		httpx.Fail(c, http.StatusForbidden, "密码校验失败")
		return
	}
	h.watch.SetEnabled(true)
	// 实时源码更新与原更新逻辑互斥：开启即停用自动更新，避免两条链路抢同一个任务槽。
	if h.auto != nil {
		h.auto.SetEnabled(false)
	}
	h.audit(c, "web_update_watch", "站长校验密码后启用实时源码编译更新（原更新逻辑与自动更新已停用）")
	c.JSON(http.StatusOK, gin.H{"enabled": true})
}

// WatchDisable 关闭实时源码更新。
func (h *AdminUpdateHandler) WatchDisable(c *gin.Context) {
	if !h.requireOwner(c) {
		return
	}
	if h.watch == nil {
		httpx.Fail(c, http.StatusBadRequest, "实时源码更新未装配")
		return
	}
	h.watch.SetEnabled(false)
	h.audit(c, "web_update_watch", "站长关闭实时源码编译更新")
	c.JSON(http.StatusOK, gin.H{"enabled": false})
}

// BootSet 切换开机自启（源码 / 二进制部署可用）。必须：站长 + 当前登录密码校验通过。
//
// 真实状态落在 systemd 上（enable/disable），不需要额外持久化：更新过程不会改动它。
func (h *AdminUpdateHandler) BootSet(c *gin.Context) {
	if !h.requireOwner(c) {
		return
	}
	if h.updater == nil {
		httpx.Fail(c, http.StatusBadRequest, "更新功能未装配（WEB_UPDATE=false）")
		return
	}
	var req struct {
		Enabled  *bool  `json:"enabled"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Enabled == nil {
		httpx.Fail(c, http.StatusBadRequest, "请求格式不正确")
		return
	}
	if strings.TrimSpace(req.Password) == "" {
		httpx.Fail(c, http.StatusBadRequest, "请输入当前登录密码")
		return
	}
	admin := middleware.UserFrom(c)
	if !h.checkPassword(admin, req.Password) {
		httpx.Fail(c, http.StatusForbidden, "密码校验失败")
		return
	}
	enabled := *req.Enabled
	if err := h.updater.SetBootEnabled(enabled); err != nil {
		httpx.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	detail := "站长开启开机自启"
	if !enabled {
		detail = "站长关闭开机自启"
	}
	h.audit(c, "web_update_boot", detail)
	c.JSON(http.StatusOK, gin.H{"ok": true, "boot": h.updater.BootState()})
}

// SetMode 站长切换「更新方式」偏好（release=二进制更新 / source=源码更新）。
// 偏好持久化到 DATA_DIR/logs/update-mode，并让自动更新按新方式重新评估。
func (h *AdminUpdateHandler) SetMode(c *gin.Context) {
	if !h.requireOwner(c) {
		return
	}
	if h.updater == nil {
		httpx.Fail(c, http.StatusBadRequest, "更新功能未装配")
		return
	}
	if !h.ensureNotWatchBlocked(c) {
		return
	}
	var req struct {
		Mode string `json:"mode"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Fail(c, http.StatusBadRequest, "请求格式不正确")
		return
	}
	if err := h.updater.SetMode(req.Mode); err != nil {
		httpx.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if h.auto != nil {
		h.auto.Reapply()
	}
	h.audit(c, "web_update_mode", "站长切换更新方式为 "+service.ModeLabel(h.updater.Mode()))
	c.JSON(http.StatusOK, gin.H{"mode": h.updater.Mode()})
}

// AutoEnable 启用自动更新。必须：站长 + 当前登录密码校验通过。
func (h *AdminUpdateHandler) AutoEnable(c *gin.Context) {
	if !h.requireOwner(c) {
		return
	}
	if h.auto == nil || h.updater == nil {
		httpx.Fail(c, http.StatusBadRequest, "自动更新未装配（WEB_UPDATE=false）")
		return
	}
	if !h.ensureNotWatchBlocked(c) {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Password) == "" {
		httpx.Fail(c, http.StatusBadRequest, "请输入当前登录密码")
		return
	}
	admin := middleware.UserFrom(c)
	if !h.checkPassword(admin, req.Password) {
		httpx.Fail(c, http.StatusForbidden, "密码校验失败")
		return
	}
	h.audit(c, "web_update_auto", "站长启用自动更新（跟随"+service.ModeLabel(h.updater.Mode())+"）")
	ok, reason := h.auto.SetEnabled(true)
	if !ok {
		httpx.Fail(c, http.StatusBadRequest, "已记录开启意图，但当前无法运行："+reason)
		return
	}
	c.JSON(http.StatusOK, gin.H{"enabled": true})
}

// AutoDisable 关闭自动更新（降低权限的方向，无需密码）。
func (h *AdminUpdateHandler) AutoDisable(c *gin.Context) {
	if !h.requireOwner(c) {
		return
	}
	if h.auto == nil {
		httpx.Fail(c, http.StatusBadRequest, "自动更新未装配")
		return
	}
	h.auto.SetEnabled(false)
	h.audit(c, "web_update_auto", "站长关闭自动更新")
	c.JSON(http.StatusOK, gin.H{"enabled": false})
}
