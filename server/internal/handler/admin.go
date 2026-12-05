package handler

import (
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// AdminHandler 站长后台。
type AdminHandler struct {
	users    *store.UserStore
	convs    *store.ConversationStore
	msgs     *store.MessageStore
	plugins  *store.PluginStore
	audits   *store.AuditStore
	settings *store.SettingStore
	mailer   *service.Mailer
	cfg      config.Config
}

// adminStartedAt 进程启动时间，用于概览里的运行时长。
var adminStartedAt = time.Now()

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
	page, pageSize := parsePaging(c)
	filter := store.AdminUserFilter{
		Keyword: strings.TrimSpace(c.Query("kw")),
		Role:    c.Query("role"),
		Status:  c.Query("status"),
	}
	rows, total, err := h.users.ListFiltered(filter, page, pageSize)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"users":    nonNil(rows),
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}

// Stats 后台概览：用户 / 会话 / 消息 / 插件 / 在线数 / 运行时长。
func (h *AdminHandler) Stats(c *gin.Context) {
	usersTotal, err := h.users.Count()
	if err != nil {
		internal(c, err)
		return
	}
	usersToday, err := h.users.CountToday()
	if err != nil {
		internal(c, err)
		return
	}
	usersBanned, err := h.users.CountBanned()
	if err != nil {
		internal(c, err)
		return
	}
	admins, err := h.users.CountByRole("admin")
	if err != nil {
		internal(c, err)
		return
	}
	single, group, err := h.convs.CountByType()
	if err != nil {
		internal(c, err)
		return
	}
	msgsTotal, err := h.msgs.Count()
	if err != nil {
		internal(c, err)
		return
	}
	msgsToday, err := h.msgs.CountToday()
	if err != nil {
		internal(c, err)
		return
	}
	installed, enabled, disabled, err := h.plugins.AdminStats()
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"users": gin.H{
			"total":  usersTotal,
			"today":  usersToday,
			"banned": usersBanned,
			"admins": admins,
		},
		"conversations": gin.H{"single": single, "group": group},
		"messages":      gin.H{"total": msgsTotal, "today": msgsToday},
		"plugins":       gin.H{"installed": installed, "enabled": enabled, "disabled": disabled},
		"online":        notifyFor(c).OnlineCount(),
		"uptimeSeconds": int64(time.Since(adminStartedAt).Seconds()),
		"goVersion":     runtime.Version(),
	})
}

// UserDetail 单个用户详情：基础资料 + 会话 / 消息 / 插件计数 + 是否在线。
func (h *AdminHandler) UserDetail(c *gin.Context) {
	id, ok := parseUserID(c)
	if !ok {
		return
	}
	u, err := h.users.ByID(id)
	if err != nil {
		internal(c, err)
		return
	}
	if u == nil {
		fail(c, http.StatusNotFound, "用户不存在")
		return
	}
	convs, err := h.convs.CountForUser(id)
	if err != nil {
		internal(c, err)
		return
	}
	msgs, err := h.msgs.CountBySender(id)
	if err != nil {
		internal(c, err)
		return
	}
	plugins, err := h.plugins.CountByUser(id)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"user": u,
		"stats": gin.H{
			"conversations": convs,
			"messages":      msgs,
			"plugins":       plugins,
		},
		"online": notifyFor(c).Online(id),
	})
}

// UpdateUser 管理员编辑用户资料：仅昵称与邮箱；角色调整仍只走 SetRole（站长专属）。
// 非站长管理员不能修改管理员 / 站长资料，避免通过改邮箱接管高权限账号。
func (h *AdminHandler) UpdateUser(c *gin.Context) {
	id, ok := parseUserID(c)
	if !ok {
		return
	}
	var req struct {
		Nickname *string `json:"nickname"`
		Email    *string `json:"email"`
	}
	if !bind(c, &req) {
		return
	}
	if req.Nickname == nil && req.Email == nil {
		fail(c, http.StatusBadRequest, "没有需要修改的字段")
		return
	}
	u, err := h.users.ByID(id)
	if err != nil {
		internal(c, err)
		return
	}
	if u == nil {
		fail(c, http.StatusNotFound, "用户不存在")
		return
	}
	me := middleware.UserFrom(c)
	if me == nil {
		fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	if u.Role == "admin" && !me.IsOwner {
		fail(c, http.StatusForbidden, "只有站长可以编辑管理员资料")
		return
	}
	if req.Nickname != nil {
		n := strings.TrimSpace(*req.Nickname)
		if msg := validateNickname(n); msg != "" {
			fail(c, http.StatusBadRequest, msg)
			return
		}
		req.Nickname = &n
	}
	if req.Email != nil {
		e := service.NormalizeEmail(*req.Email)
		if msg := validateEmail(e); msg != "" {
			fail(c, http.StatusBadRequest, msg)
			return
		}
		if e != "" {
			other, err := h.users.ByEmail(e)
			if err != nil {
				internal(c, err)
				return
			}
			if other != nil && other.ID != id {
				fail(c, http.StatusConflict, "邮箱已被其他账号使用")
				return
			}
		}
		req.Email = &e
	}
	if err := h.users.UpdateProfile(id, req.Nickname, req.Email); err != nil {
		internal(c, err)
		return
	}
	h.audit(c, "update_user", "user", u.ID, u.Username, "profile")
	updated, err := h.users.ByID(id)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"user": updated})
}

// Kick 强制下线但不封禁：断开既有连接，用户可立刻重新登录。
func (h *AdminHandler) Kick(c *gin.Context) {
	id, ok := parseUserID(c)
	if !ok {
		return
	}
	u, err := h.users.ByID(id)
	if err != nil {
		internal(c, err)
		return
	}
	if u == nil {
		fail(c, http.StatusNotFound, "用户不存在")
		return
	}
	online := notifyFor(c).Online(id)
	notifyFor(c).KickUser(id, "你已被管理员强制下线")
	h.audit(c, "kick", "user", u.ID, u.Username, fmt.Sprintf("wasOnline=%v", online))
	slog.Warn("user kicked by admin",
		"target", u.ID, "username", u.Username, "wasOnline", online,
		"by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "wasOnline": online})
}

// Ban 封禁：days=0 永久（实现为 100 年）；tv+1 并强制下线。
func (h *AdminHandler) Ban(c *gin.Context) {
	id, ok := parseUserID(c)
	if !ok {
		return
	}
	var req struct {
		Days   int    `json:"days"`
		Reason string `json:"reason"`
	}
	if !bind(c, &req) {
		return
	}
	if req.Days < 0 || req.Days > 3650 {
		fail(c, http.StatusBadRequest, "days 取值 0-3650（0 表示永久）")
		return
	}
	u, err := h.users.ByID(id)
	if err != nil {
		internal(c, err)
		return
	}
	if u == nil {
		fail(c, http.StatusNotFound, "用户不存在")
		return
	}
	if u.Role == "admin" {
		fail(c, http.StatusForbidden, "不能封禁站长账号")
		return
	}

	var until time.Time
	if req.Days == 0 {
		until = time.Now().AddDate(100, 0, 0)
	} else {
		until = time.Now().AddDate(0, 0, req.Days)
	}
	// 重新封禁时若没填原因，清掉上一次的旧原因（否则会显示与本次封禁无关的说明）
	var reason *string
	if req.Reason != "" {
		r := req.Reason
		reason = &r
	}
	if err := h.users.SetBan(u.ID, &until, reason); err != nil {
		internal(c, err)
		return
	}
	u.TokenVersion++
	// 修复缺陷：此前只推 kicked 帧，客户端忽略该帧即可继续使用既有连接；
	// 改为 KickUser —— 先入帧再强制断开，封禁立即生效且不可 bypass。
	notifyFor(c).KickUser(u.ID, "账号已被封禁")
	h.audit(c, "ban", "user", u.ID, u.Username,
		fmt.Sprintf("days=%d until=%s reason=%s", req.Days, until.Format(time.RFC3339), req.Reason))
	slog.Warn("user banned",
		"target", u.ID, "username", u.Username,
		"days", req.Days, "until", until.Format(time.RFC3339), "reason", req.Reason,
		"by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Unban 解封。
func (h *AdminHandler) Unban(c *gin.Context) {
	id, ok := parseUserID(c)
	if !ok {
		return
	}
	u, err := h.users.ByID(id)
	if err != nil {
		internal(c, err)
		return
	}
	if u == nil {
		fail(c, http.StatusNotFound, "用户不存在")
		return
	}
	if err := h.users.ClearBan(u.ID); err != nil {
		internal(c, err)
		return
	}
	h.audit(c, "unban", "user", u.ID, u.Username, "")
	slog.Info("user unbanned", "target", u.ID, "username", u.Username, "by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ResetPassword 生成 12 位随机密码；tv+1 强制下线。
func (h *AdminHandler) ResetPassword(c *gin.Context) {
	id, ok := parseUserID(c)
	if !ok {
		return
	}
	u, err := h.users.ByID(id)
	if err != nil {
		internal(c, err)
		return
	}
	if u == nil {
		fail(c, http.StatusNotFound, "用户不存在")
		return
	}
	pwd := randomPassword(12)
	hash, err := hashPassword(pwd)
	if err != nil {
		internal(c, err)
		return
	}
	if err := h.users.SetPasswordAndBumpTV(u.ID, hash); err != nil {
		internal(c, err)
		return
	}
	u.TokenVersion++
	// 修复缺陷：重置密码使 tv+1，但旧连接不会自动失效；改用 KickUser 强制断开。
	notifyFor(c).KickUser(u.ID, "密码已被站长重置")
	h.audit(c, "reset_password", "user", u.ID, u.Username, "")
	slog.Warn("user password reset by admin",
		"target", u.ID, "username", u.Username, "by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"newPassword": pwd})
}

// Plugins 插件聚合列表（按 name，含全局下架状态）。
func (h *AdminHandler) Plugins(c *gin.Context) {
	page, pageSize := parsePaging(c)
	rows, total, err := h.plugins.AdminList(page, pageSize)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"plugins":  nonNil(rows),
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}

// SetPluginGlobalDisabled 按插件名全局下架 / 恢复（对所有用户立即生效）。
func (h *AdminHandler) SetPluginGlobalDisabled(c *gin.Context) {
	var req struct {
		Name     string `json:"name"`
		Disabled bool   `json:"disabled"`
	}
	if !bind(c, &req) {
		return
	}
	if req.Name == "" || len([]rune(req.Name)) > 30 {
		fail(c, http.StatusBadRequest, "插件名不合法")
		return
	}
	affected, err := h.plugins.SetGlobalDisabledByName(req.Name, req.Disabled)
	if err != nil {
		internal(c, err)
		return
	}
	if affected == 0 {
		fail(c, http.StatusNotFound, "插件不存在")
		return
	}
	action := "restore_plugin"
	if req.Disabled {
		action = "disable_plugin"
	}
	h.audit(c, action, "plugin", 0, req.Name, fmt.Sprintf("affected=%d", affected))
	slog.Warn("plugin globally toggled",
		"name", req.Name, "disabled", req.Disabled, "affected", affected,
		"by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": affected})
}

func parseUserID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "用户 id 不合法")
		return 0, false
	}
	return uint(id), true
}

const passwordAlphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// randomPassword 生成 n 位随机密码（去除易混字符）。
func randomPassword(n int) string {
	out := make([]byte, n)
	max := big.NewInt(int64(len(passwordAlphabet)))
	for i := range out {
		r, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic("crypto/rand unavailable: " + err.Error())
		}
		out[i] = passwordAlphabet[r.Int64()]
	}
	return string(out)
}

// SetRole 调整用户角色（设 / 取消站长）。禁止把最后一个站长降级。
// SetRole 调整账号角色：只有站长能改，且只能改成「管理员」或「用户」。
// 站长自身不能在这里降级（要换站长必须走「转让站长」并由对方确认），
// 目标若是站长同样拒绝，避免出现两个站长或站点没人能管。
func (h *AdminHandler) SetRole(c *gin.Context) {
	me := middleware.UserFrom(c)
	if me == nil {
		fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	if !me.IsOwner {
		fail(c, http.StatusForbidden, store.ErrOwnerOnly.Error())
		return
	}
	id, ok := parseUserID(c)
	if !ok {
		return
	}
	var req struct {
		Role string `json:"role"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "请求参数不合法")
		return
	}
	if req.Role != "admin" && req.Role != "user" {
		fail(c, http.StatusBadRequest, "role 只能是 admin 或 user")
		return
	}
	if id == me.ID {
		fail(c, http.StatusForbidden, store.ErrSelfRoleChange.Error())
		return
	}
	raw, err := h.users.RawRole(id)
	if err != nil {
		fail(c, http.StatusInternalServerError, "读取账号失败")
		return
	}
	if raw == "owner" {
		fail(c, http.StatusForbidden, store.ErrOwnerImmutable.Error())
		return
	}
	u, err := h.users.ByID(id)
	if err != nil || u == nil {
		fail(c, http.StatusNotFound, "账号不存在")
		return
	}
	if u.Role == req.Role {
		c.JSON(http.StatusOK, gin.H{"ok": true, "changed": false})
		return
	}
	changed, err := h.users.SetRole(id, req.Role)
	if err != nil {
		if errors.Is(err, store.ErrLastAdmin) {
			fail(c, http.StatusForbidden, "至少需要保留一名管理员")
			return
		}
		fail(c, http.StatusInternalServerError, "更新角色失败")
		return
	}
	// 角色变化后让目标账号的旧会话失效，避免降级后仍带着管理员权限。
	if err := h.users.BumpTokenVersion(id); err != nil {
		slog.Warn("bump token version failed", "user", u.Username, "err", err)
	}
	h.audit(c, "set_role", "user", u.ID, u.Username, "role="+req.Role)
	slog.Warn("user role changed", "target", u.Username, "role", req.Role, "by", me.Username)
	c.JSON(http.StatusOK, gin.H{"ok": true, "changed": changed})
}
func (h *AdminHandler) PurgePlugin(c *gin.Context) {
	var req struct {
		Name   string `json:"name"`
		UserID uint   `json:"userId"`
	}
	if !bind(c, &req) {
		return
	}
	if req.Name == "" || len([]rune(req.Name)) > 30 {
		fail(c, http.StatusBadRequest, "插件名不合法")
		return
	}
	affected, err := h.plugins.PurgeByName(req.Name, req.UserID)
	if err != nil {
		internal(c, err)
		return
	}
	if affected == 0 {
		fail(c, http.StatusNotFound, "没有匹配的插件安装记录")
		return
	}
	h.audit(c, "purge_plugin", "plugin", req.UserID, req.Name,
		fmt.Sprintf("affected=%d userId=%d", affected, req.UserID))
	slog.Warn("plugin purged",
		"name", req.Name, "userId", req.UserID, "affected", affected, "by", middleware.UserFrom(c).ID)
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
	if !bind(c, &req) {
		return
	}
	content := strings.TrimSpace(req.Content)
	if content == "" || len([]rune(content)) > 1000 {
		fail(c, http.StatusBadRequest, "公告内容需为 1-1000 字")
		return
	}
	admin := middleware.UserFrom(c)
	if admin == nil {
		fail(c, http.StatusUnauthorized, "未登录")
		return
	}

	conv, msg, userIDs, err := h.convs.Announce(admin.ID, content)
	if err != nil {
		if errors.Is(err, store.ErrNoUsers) {
			fail(c, http.StatusBadRequest, "还没有用户")
			return
		}
		internal(c, err)
		return
	}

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
	notifyFor(c).InvalidateMembers(conv.ID)
	notifyFor(c).ToUsers(userIDs, frame)
	notifyFor(c).ToUsers(userIDs, gin.H{"type": "conv_change", "convId": conv.ID})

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
	page, pageSize := parsePaging(c)
	rows, total, err := h.audits.List(page, pageSize)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"audits":   nonNil(rows),
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}
