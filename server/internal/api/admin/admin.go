package admin

import (
	"errors"
	"fmt"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// AdminHandler 站长后台。
type AdminHandler struct {
	users     *store.UserStore
	convs     *store.ConversationStore
	msgs      *store.MessageStore
	plugins   *store.PluginStore
	audits    *store.AuditStore
	settings  *store.SettingStore
	mailer    *service.Mailer
	cfg       config.Config
	userAdmin UserAdminManager
	announce  AnnounceManager

	// 概览计数短 TTL 缓存（见 statsSnapshot）。
	statsMu   sync.Mutex
	statsAt   time.Time
	statsSnap adminStatsSnapshot
}

// adminStartedAt 进程启动时间，用于概览里的运行时长。
var adminStartedAt = time.Now()

// UserAdminManager 用户治理业务窄接口（由 service.UserAdminService 实现）。
// 封禁 / 解封 / 重置密码 / 角色调整 / 资料编辑规则归内核，handler 只做传输与通知。
type UserAdminManager interface {
	UpdateProfile(id uint, callerIsOwner bool, nickname *string, email *string) (*model.User, error)
	Ban(id uint, days int, reason string, now time.Time) (*time.Time, error)
	Unban(id uint) error
	ResetPassword(id uint, plaintext string, hashFn func(string) (string, error)) error
	SetRole(callerID uint, callerIsOwner bool, id uint, role string) (bool, error)
}

// AnnounceManager 公告业务窄接口（由 service.AnnounceService 实现）。
type AnnounceManager interface {
	Publish(adminID uint, rawContent string) (*model.Conversation, *model.Message, []uint, error)
}

func NewAdminHandler(
	cfg config.Config,
	users *store.UserStore,
	convs *store.ConversationStore,
	msgs *store.MessageStore,
	plugins *store.PluginStore,
	audits *store.AuditStore,
	settings *store.SettingStore,
	mailer *service.Mailer,
) *AdminHandler {
	return &AdminHandler{
		users: users, convs: convs, msgs: msgs, plugins: plugins,
		audits: audits, settings: settings, mailer: mailer, cfg: cfg,
		userAdmin: service.NewUserAdminService(users),
		announce:  service.NewAnnounceService(convs),
	}
}

// audit 记录一条站长操作。写失败只打日志，不影响主流程。
func (h *AdminHandler) audit(c *gin.Context, action, targetType string, targetID uint, targetName, detail string) {
	admin := middleware.UserFrom(c)
	if admin == nil {
		return
	}
	if err := h.audits.Record(store.AuditEntry{
		AdminID:    admin.ID,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		TargetName: targetName,
		Detail:     detail,
		IP:         c.ClientIP(),
	}); err != nil {
		slog.Warn("admin audit write failed", "action", action, "target", targetID, "err", err.Error())
	}
}

// Users 用户分页列表，支持关键词 / 角色 / 封禁状态筛选。
func (h *AdminHandler) Users(c *gin.Context) {
	page, pageSize := httpx.ParsePaging(c)
	filter := store.AdminUserFilter{
		Keyword: strings.TrimSpace(c.Query("kw")),
		Role:    c.Query("role"),
		Status:  c.Query("status"),
	}
	rows, total, err := h.users.ListFiltered(filter, page, pageSize)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"users":    httpx.NonNil(rows),
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}

// adminStatsTTL 后台概览 DB 计数的缓存窗口：概览允许十几秒延迟，
// 但 8 个 COUNT 不应被反复刷新页面的管理员反复触发。
const adminStatsTTL = 15 * time.Second

type adminStatsSnapshot struct {
	usersTotal, usersToday, usersBanned, admins int64
	single, group, msgsTotal, msgsToday         int64
	installed, enabled, disabled                int64
}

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
func (h *AdminHandler) UserDetail(c *gin.Context) {
	id, ok := httpx.ParseUserID(c)
	if !ok {
		return
	}
	u, err := h.users.ByID(id)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if u == nil {
		httpx.Fail(c, http.StatusNotFound, "用户不存在")
		return
	}
	convs, err := h.convs.CountForUser(id)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	msgs, err := h.msgs.CountBySender(id)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	plugins, err := h.plugins.CountByUser(id)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"user": u,
		"stats": gin.H{
			"conversations": convs,
			"messages":      msgs,
			"plugins":       plugins,
		},
		"online": httpx.NotifyFor(c).Online(id),
	})
}

// UpdateUser 管理员编辑用户资料：仅昵称与邮箱；角色调整仍只走 SetRole（站长专属）。
// 非站长管理员不能修改管理员 / 站长资料，避免通过改邮箱接管高权限账号。
func (h *AdminHandler) UpdateUser(c *gin.Context) {
	id, ok := httpx.ParseUserID(c)
	if !ok {
		return
	}
	var req struct {
		Nickname *string `json:"nickname"`
		Email    *string `json:"email"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	updated, err := h.userAdmin.UpdateProfile(id, me.IsOwner, req.Nickname, req.Email)
	if err != nil {
		if !userAdminFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	h.audit(c, "update_user", "user", updated.ID, updated.Username, "profile")
	c.JSON(http.StatusOK, gin.H{"user": updated})
}

// Kick 强制下线但不封禁：断开既有连接，用户可立刻重新登录。
func (h *AdminHandler) Kick(c *gin.Context) {
	id, ok := httpx.ParseUserID(c)
	if !ok {
		return
	}
	u, err := h.users.ByID(id)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if u == nil {
		httpx.Fail(c, http.StatusNotFound, "用户不存在")
		return
	}
	online := httpx.NotifyFor(c).Online(id)
	httpx.NotifyFor(c).KickUser(id, "你已被管理员强制下线")
	h.audit(c, "kick", "user", u.ID, u.Username, fmt.Sprintf("wasOnline=%v", online))
	slog.Warn("user kicked by admin",
		"target", u.ID, "username", u.Username, "wasOnline", online,
		"by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "wasOnline": online})
}

// Ban 封禁：days=0 永久（实现为 100 年）；tv+1 并强制下线。
func (h *AdminHandler) Ban(c *gin.Context) {
	id, ok := httpx.ParseUserID(c)
	if !ok {
		return
	}
	var req struct {
		Days   int    `json:"days"`
		Reason string `json:"reason"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	until, err := h.userAdmin.Ban(id, req.Days, req.Reason, time.Now())
	if err != nil {
		if !userAdminFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	// 修复缺陷：此前只推 kicked 帧，客户端忽略该帧即可继续使用既有连接；
	// 改为 KickUser —— 先入帧再强制断开，封禁立即生效且不可 bypass。
	httpx.NotifyFor(c).KickUser(id, "账号已被封禁")
	h.audit(c, "ban", "user", id, "", fmt.Sprintf("days=%d until=%s reason=%s", req.Days, until.Format(time.RFC3339), req.Reason))
	slog.Warn("user banned",
		"target", id, "days", req.Days, "until", until.Format(time.RFC3339), "reason", req.Reason,
		"by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Unban 解封。
func (h *AdminHandler) Unban(c *gin.Context) {
	id, ok := httpx.ParseUserID(c)
	if !ok {
		return
	}
	if err := h.userAdmin.Unban(id); err != nil {
		if !userAdminFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	h.audit(c, "unban", "user", id, "", "")
	slog.Info("user unbanned", "target", id, "by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ResetPassword 生成 12 位随机密码；tv+1 强制下线。
func (h *AdminHandler) ResetPassword(c *gin.Context) {
	id, ok := httpx.ParseUserID(c)
	if !ok {
		return
	}
	pwd := httpx.RandomPassword(12)
	if err := h.userAdmin.ResetPassword(id, pwd, httpx.HashPassword); err != nil {
		if !userAdminFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	// 修复缺陷：重置密码使 tv+1，但旧连接不会自动失效；改用 KickUser 强制断开。
	httpx.NotifyFor(c).KickUser(id, "密码已被站长重置")
	h.audit(c, "reset_password", "user", id, "", "")
	slog.Warn("user password reset by admin",
		"target", id, "by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"newPassword": pwd})
}

// Plugins 插件聚合列表（按 name，含全局下架状态）。
func (h *AdminHandler) Plugins(c *gin.Context) {
	page, pageSize := httpx.ParsePaging(c)
	rows, total, err := h.plugins.AdminList(page, pageSize)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"plugins":  httpx.NonNil(rows),
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}

// SetPluginGlobalDisabled 旧动作端点：body 携带 name + disabled。
func (h *AdminHandler) SetPluginGlobalDisabled(c *gin.Context) {
	var req struct {
		Name     string `json:"name"`
		Disabled bool   `json:"disabled"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	h.setPluginGlobalDisabled(c, req.Name, req.Disabled)
}

// SetPluginGlobalDisabledByName RESTful 资源端点：PATCH /admin/plugins/:name。
func (h *AdminHandler) SetPluginGlobalDisabledByName(c *gin.Context) {
	var req struct {
		Disabled bool `json:"disabled"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	h.setPluginGlobalDisabled(c, c.Param("name"), req.Disabled)
}

func (h *AdminHandler) setPluginGlobalDisabled(c *gin.Context, name string, disabled bool) {
	if name == "" || len([]rune(name)) > 30 {
		httpx.Fail(c, http.StatusBadRequest, "插件名不合法")
		return
	}
	affected, err := h.plugins.SetGlobalDisabledByName(name, disabled)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if affected == 0 {
		httpx.Fail(c, http.StatusNotFound, "插件不存在")
		return
	}
	action := "restore_plugin"
	if disabled {
		action = "disable_plugin"
	}
	h.audit(c, action, "plugin", 0, name, fmt.Sprintf("affected=%d", affected))
	slog.Warn("plugin globally toggled",
		"name", name, "disabled", disabled, "affected", affected,
		"by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": affected})
}

// SetRole 调整账号角色：只有站长能改，且只能改成「管理员」或「用户」。
// 站长自身不能在这里降级（要换站长必须走「转让站长」并由对方确认），
// 目标若是站长同样拒绝，避免出现两个站长或站点没人能管。
func (h *AdminHandler) SetRole(c *gin.Context) {
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	id, ok := httpx.ParseUserID(c)
	if !ok {
		return
	}
	var req struct {
		Role string `json:"role"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Fail(c, http.StatusBadRequest, "请求参数不合法")
		return
	}
	changed, err := h.userAdmin.SetRole(me.ID, me.IsOwner, id, req.Role)
	if err != nil {
		if !userAdminFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	h.audit(c, "set_role", "user", id, "", "role="+req.Role)
	slog.Warn("user role changed", "target", id, "role", req.Role, "by", me.Username)
	c.JSON(http.StatusOK, gin.H{"ok": true, "changed": changed})
}

// userAdminFail 把用户治理域哨兵错误映射为状态码，返回 false 表示非业务错误（调用方按 500 处理）。
func userAdminFail(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, service.ErrUserNotFound):
		httpx.Fail(c, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrBanOwnerOnly), errors.Is(err, service.ErrAdminProfileOnly),
		errors.Is(err, service.ErrSelfRoleChange), errors.Is(err, service.ErrOwnerImmutable),
		errors.Is(err, service.ErrLastStaff):
		httpx.Fail(c, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrBanDays), errors.Is(err, service.ErrNicknameInvalid),
		errors.Is(err, service.ErrEmailInvalid), errors.Is(err, service.ErrRoleInvalid):
		httpx.Fail(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrEmailTaken):
		httpx.Fail(c, http.StatusConflict, err.Error())
	case errors.Is(err, service.ErrNothingToUpdate):
		httpx.Fail(c, http.StatusBadRequest, err.Error())
	default:
		return false
	}
	return true
}

// PurgePlugin 旧动作端点：body 携带 name + userId。
func (h *AdminHandler) PurgePlugin(c *gin.Context) {
	var req struct {
		Name   string `json:"name"`
		UserID uint   `json:"userId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	h.purgePlugin(c, req.Name, req.UserID)
}

// PurgePluginInstallations RESTful 资源端点：DELETE /admin/plugins/:name/installations。
// 可选 body {userId}；留空表示清除所有用户。
func (h *AdminHandler) PurgePluginInstallations(c *gin.Context) {
	var req struct {
		UserID uint `json:"userId"`
	}
	if c.Request.ContentLength > 0 && !httpx.Bind(c, &req) {
		return
	}
	h.purgePlugin(c, c.Param("name"), req.UserID)
}

func (h *AdminHandler) purgePlugin(c *gin.Context, name string, userID uint) {
	if name == "" || len([]rune(name)) > 30 {
		httpx.Fail(c, http.StatusBadRequest, "插件名不合法")
		return
	}
	affected, err := h.plugins.PurgeByName(name, userID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if affected == 0 {
		httpx.Fail(c, http.StatusNotFound, "没有匹配的插件安装记录")
		return
	}
	h.audit(c, "purge_plugin", "plugin", userID, name,
		fmt.Sprintf("affected=%d userId=%d", affected, userID))
	slog.Warn("plugin purged",
		"name", name, "userId", userID, "affected", affected, "by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": affected})
}

// Announce 全站公告：写入系统会话（type=3）并向所有用户推送。
//
// 系统会话首次发送时创建，并把当时所有用户加为成员；之后新注册用户
// 在下次公告时补入（AddMembersIgnoreDuplicate 幂等）。
func (h *AdminHandler) Announce(c *gin.Context) {
	var req struct {
		Content string `json:"content"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	admin := middleware.UserFrom(c)
	if admin == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}

	conv, msg, userIDs, err := h.announce.Publish(admin.ID, req.Content)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrAnnounceContent), errors.Is(err, service.ErrAnnounceNoUsers):
			httpx.Fail(c, http.StatusBadRequest, err.Error())
		default:
			httpx.Internal(c, err)
		}
		return
	}
	content := strings.TrimSpace(req.Content)

	frame := gin.H{
		"type":      "message",
		"id":        msg.ID,
		"convId":    conv.ID,
		"from":      gin.H{"id": admin.ID, "nickname": admin.Nickname},
		"content":   content,
		"msgType":   "text",
		"createdAt": msg.CreatedAt,
	}
	// 公告可能补入新成员（AddMembersIgnoreDuplicate），失效成员列表缓存
	httpx.NotifyFor(c).InvalidateMembers(conv.ID)
	httpx.NotifyFor(c).ToUsers(userIDs, frame)
	httpx.NotifyFor(c).ToUsers(userIDs, gin.H{"type": "conv_change", "convId": conv.ID})

	h.audit(c, "announce", "system", conv.ID, "系统通知", content)
	slog.Warn("announce sent",
		"conv", conv.ID, "msg", msg.ID, "recipients", len(userIDs), "by", admin.ID)
	// 站内推送之外的邮件副本：异步发，不拖慢接口；失败只记日志（公告本身已经送达）。
	go h.mailAnnounce(conv.ID, content)
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"convId":     conv.ID,
		"messageId":  msg.ID,
		"recipients": len(userIDs),
	})
}

// mailAnnounce 把全站公告按腾讯云 SES 公告模板（240872）抄送一份到邮箱。
//
// 模板里的链接是 https://<站点>/app/{{noticePath}}，所以 noticePath 给一个能
// 定位到这次公告的稳定片段；页面侧没有对应路由时前端会回落到聊天首页。
func (h *AdminHandler) mailAnnounce(convID uint, content string) {
	if h.mailer == nil || !h.mailer.Ready() {
		return
	}
	recips, err := h.users.AnnounceRecipients()
	if err != nil {
		slog.Error("announce mail: list recipients", "err", err.Error())
		return
	}
	if len(recips) == 0 {
		return
	}
	title := "站点公告"
	path := fmt.Sprintf("system-%d", convID)
	sent, failed := 0, 0
	for _, r := range recips {
		if err := h.mailer.SendAnnounce(r.Email, title, content, path); err != nil {
			failed++
			continue
		}
		sent++
	}
	slog.Info("announce mail done", "conv", convID, "sent", sent, "failed", failed)
}

// Audits 操作审计列表（最新在前）。
func (h *AdminHandler) Audits(c *gin.Context) {
	page, pageSize := httpx.ParsePaging(c)
	rows, total, err := h.audits.List(page, pageSize)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"audits":   httpx.NonNil(rows),
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}
