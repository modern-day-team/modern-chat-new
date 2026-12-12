package admin

import (
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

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

// ResetPassword 生成 12 位随机密码；tv+1 强制下线。
func (h *AdminHandler) ResetPassword(c *gin.Context) {
	id, ok := httpx.ParseUserID(c)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	target, tErr := h.users.ByID(id)
	if tErr != nil {
		httpx.Internal(c, tErr)
		return
	}
	if target == nil {
		httpx.Fail(c, http.StatusNotFound, "用户不存在")
		return
	}
	// 只有站长能重置站长/其他管理员密码，普通管理员只能重置普通用户。
	if (target.IsOwner || target.Role == "admin") && (me == nil || !me.IsOwner) && id != me.ID {
		httpx.Fail(c, http.StatusForbidden, "只有站长可以重置站长或其他管理员的密码")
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
