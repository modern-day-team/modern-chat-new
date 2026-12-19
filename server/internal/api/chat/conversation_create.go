package chat

import (
	"errors"
	"fmt"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// CreateSingle 发起（或复用）单聊：双方须为好友。
func (h *ConversationHandler) CreateSingle(c *gin.Context) {
	var req struct {
		ToUserID uint `json:"toUserId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	conv, created, target, err := h.lifecycle.CreateSingle(me.ID, req.ToUserID)
	if err != nil {
		convFail(c, err)
		return
	}
	if created {
		// 通知对方刷新列表
		httpx.NotifyFor(c).ToUsers([]uint{target.ID}, httpx.ConvMetaFrame(conv.ID))
		slog.Info("conversation created", "type", "single", "conv", conv.ID, "a", me.ID, "b", target.ID)
	}
	c.JSON(http.StatusOK, h.buildSingleView(conv, target, me.ID))
}

// CreateGroup 建群（创建者为群主）。
func (h *ConversationHandler) CreateGroup(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	conv, err := h.lifecycle.CreateGroup(me.ID, req.Name)
	if err != nil {
		convFail(c, err)
		return
	}
	slog.Info("conversation created", "type", "group", "conv", conv.ID, "owner", me.ID, "name", *conv.Name)
	c.JSON(http.StatusOK, model.ConversationView{
		ID: conv.ID, Type: conv.Type, Name: conv.Name, OwnerID: conv.OwnerID, MemberCount: 1,
	})
}

// Join 加群。
func (h *ConversationHandler) Join(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	h.joinCore(c, convID, middleware.UserFrom(c).ID)
}

// joinCore 入群核心：Join / AddMember（self）共用。
func (h *ConversationHandler) joinCore(c *gin.Context, convID, userID uint) {
	conv, err := h.convs.ByID(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if conv == nil {
		httpx.Fail(c, http.StatusNotFound, "会话不存在")
		return
	}
	if conv.Type != 2 {
		httpx.Fail(c, http.StatusUnprocessableEntity, "单聊无需加入")
		return
	}
	if m, err := h.convs.MemberOf(convID, userID); err != nil {
		httpx.Internal(c, err)
		return
	} else if m != nil {
		// 已在群中：顺手补齐缺失的收件箱行（历史失败可能留下有成员无收件箱）。
		// 初始化失败说明数据不一致仍在，返回可重试的 500 而不是恒定 409 把用户锁在群外。
		if err := h.initInboxes(convID, userID); err != nil {
			httpx.Internal(c, err)
			return
		}
		httpx.Fail(c, http.StatusConflict, "你已在群中")
		return
	}
	// 原子入群：容量判断与插入在同一事务内（SELECT ... FOR UPDATE 锁会话行），
	// 修复并发入群可突破 200 人上限的缺陷。
	maxMembers := int64(h.maxGroupMembers())
	if err := h.convs.JoinGroup(convID, userID, maxMembers); err != nil {
		if errors.Is(err, store.ErrGroupFull) {
			httpx.Fail(c, http.StatusUnprocessableEntity,
				fmt.Sprintf("群成员已满（%d 人上限）", maxMembers))
			return
		}
		httpx.Internal(c, err)
		return
	}
	if err := h.initInboxes(convID, userID); err != nil {
		// 收件箱初始化失败则回滚成员行，避免留下「已入群但无收件箱」的永久不一致。
		if rbErr := h.lifecycle.LeaveCleanup(convID, userID); rbErr != nil {
			slog.Error("join rollback failed", "conv", convID, "uid", userID, "err", rbErr.Error())
		}
		httpx.NotifyFor(c).InvalidateMembers(convID)
		httpx.Internal(c, err)
		return
	}
	// WS 控制帧与消息 fan-out 走成员列表短 TTL 缓存；不失效的话新成员
	// 最长 30 秒内收不到新消息帧，收件箱也不在 fan-out 目标里。
	httpx.NotifyFor(c).InvalidateMembers(convID)
	ids, err := h.convs.MemberUserIDs(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	httpx.NotifyFor(c).ToUsers(ids, httpx.ConvMetaFrame(convID))
	slog.Info("conversation joined", "conv", convID, "uid", userID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Invite 拉好友入群：任意群成员都可以邀请，但只能邀请自己的好友。
// 已在群中的人会被忽略（幂等），整批超出人数上限则整体拒绝。
func (h *ConversationHandler) Invite(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UserIDs []uint `json:"userIds"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	h.inviteCore(c, convID, middleware.UserFrom(c).ID, req.UserIDs)
}

// inviteCore 拉人核心：Invite / AddMember（target != self）共用。
func (h *ConversationHandler) inviteCore(c *gin.Context, convID, callerID uint, rawIDs []uint) {
	if !h.requireMember(c, convID) {
		return
	}
	conv, err := h.convs.ByID(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if conv == nil {
		httpx.Fail(c, http.StatusNotFound, "会话不存在")
		return
	}
	if conv.Type != 2 {
		httpx.Fail(c, http.StatusUnprocessableEntity, "只有群聊可以拉人")
		return
	}
	// 被禁言/全员禁言期间与生成邀请链接同口径：普通成员不能继续拉人扩充群成员。
	{
		member, mErr := h.convs.MemberOf(convID, callerID)
		if mErr != nil {
			httpx.Internal(c, mErr)
			return
		}
		if member == nil {
			httpx.Fail(c, http.StatusForbidden, "无权访问该会话")
			return
		}
		if conv.MuteAll && !h.convs.CanBypassMuteAll(conv, member) {
			httpx.Fail(c, http.StatusForbidden, "群已开启全员禁言，只有群主和管理员可以邀请成员")
			return
		}
		if member.MuteUntil != nil && time.Now().Before(*member.MuteUntil) {
			httpx.Fail(c, http.StatusForbidden, "你已被禁言，暂时不能邀请成员")
			return
		}
	}

	// 去重并排除自己
	ids := make([]uint, 0, len(rawIDs))
	seen := make(map[uint]bool, len(rawIDs))
	for _, id := range rawIDs {
		if id == 0 || id == callerID || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		httpx.Fail(c, http.StatusBadRequest, "请选择要邀请的好友")
		return
	}
	if len(ids) > 50 {
		httpx.Fail(c, http.StatusBadRequest, "一次最多邀请 50 人")
		return
	}

	// 只能拉自己的好友：避免任意用户被陌生人强行拉进群
	friendIDs, err := h.friends.FriendIDs(callerID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	isFriend := make(map[uint]bool, len(friendIDs))
	for _, id := range friendIDs {
		isFriend[id] = true
	}
	for _, id := range ids {
		if !isFriend[id] {
			httpx.Fail(c, http.StatusUnprocessableEntity, "只能邀请自己的好友")
			return
		}
	}

	maxMembers := int64(h.maxGroupMembers())
	added, err := h.convs.InviteMembers(convID, ids, maxMembers)
	if err != nil {
		if errors.Is(err, store.ErrGroupFull) {
			httpx.Fail(c, http.StatusUnprocessableEntity,
				fmt.Sprintf("群成员已满（%d 人上限）", maxMembers))
			return
		}
		httpx.Internal(c, err)
		return
	}
	if len(added) > 0 {
		if err := h.initInboxes(convID, added...); err != nil {
			// 回滚本轮新增成员，避免成员行与收件箱状态永久不一致。
			for _, id := range added {
				if rbErr := h.lifecycle.LeaveCleanup(convID, id); rbErr != nil {
					slog.Error("invite rollback failed", "conv", convID, "uid", id, "err", rbErr.Error())
				}
			}
			httpx.NotifyFor(c).InvalidateMembers(convID)
			httpx.Internal(c, err)
			return
		}
	}
	allIDs, err := h.convs.MemberUserIDs(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	slog.Info("members invited", "conv", convID, "by", callerID, "added", len(added))
	// WS 控制帧与 fan-out 走成员列表短 TTL 缓存，成员增减后立即失效
	httpx.NotifyFor(c).InvalidateMembers(convID)
	// 新成员也要收到：他们的会话列表需要立刻出现这个群
	httpx.NotifyFor(c).ToUsers(allIDs, httpx.ConvMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true, "added": len(added)})
}

// CreateInviteLink 生成群邀请链接（任意群成员可用，与「拉人」的权限一致）。
func (h *ConversationHandler) CreateInviteLink(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	if !h.requireMember(c, convID) {
		return
	}
	conv, err := h.convs.ByID(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if conv == nil {
		httpx.Fail(c, http.StatusNotFound, "会话不存在")
		return
	}
	if conv.Type != 2 {
		httpx.Fail(c, http.StatusUnprocessableEntity, "只有群聊可以生成邀请链接")
		return
	}
	// 邀请链接等同「把外部人拉进群」：被禁言/全员禁言期间的普通成员不应绕过
	// 发送限制继续扩充群成员（发送链路已经拦了，入口也要拦）。
	me := middleware.UserFrom(c)
	member, mErr := h.convs.MemberOf(convID, me.ID)
	if mErr != nil {
		httpx.Internal(c, mErr)
		return
	}
	if member == nil {
		httpx.Fail(c, http.StatusForbidden, "无权访问该会话")
		return
	}
	if conv.MuteAll && !h.convs.CanBypassMuteAll(conv, member) {
		httpx.Fail(c, http.StatusForbidden, "群已开启全员禁言，只有群主和管理员可以生成邀请链接")
		return
	}
	if member.MuteUntil != nil && time.Now().Before(*member.MuteUntil) {
		httpx.Fail(c, http.StatusForbidden, "你已被禁言，暂时不能生成邀请链接")
		return
	}
	var req struct {
		// ExpiresDays 有效期（天）；0 表示永久有效
		ExpiresDays int `json:"expiresDays"`
	}
	if c.Request.ContentLength > 0 && !httpx.Bind(c, &req) {
		return
	}
	if req.ExpiresDays < 0 || req.ExpiresDays > 30 {
		httpx.Fail(c, http.StatusBadRequest, "有效期需为 0-30 天")
		return
	}
	var expiresAt *time.Time
	if req.ExpiresDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpiresDays) * 24 * time.Hour)
		expiresAt = &t
	}
	inv, err := h.convs.CreateInvite(convID, middleware.UserFrom(c).ID, expiresAt)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	resp := gin.H{"token": inv.Token, "path": "/join/" + inv.Token}
	if inv.ExpiresAt != nil {
		resp["expiresAt"] = inv.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	c.JSON(http.StatusOK, resp)
}

// InviteInfo 邀请链接的群信息（免登录可看，便于落地页展示）。
func (h *ConversationHandler) InviteInfo(c *gin.Context) {
	token := strings.TrimSpace(c.Param("token"))
	inv, ok := h.validInvite(c, token)
	if !ok {
		return
	}
	conv, err := h.convs.ByID(inv.ConversationID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if conv == nil || conv.Type != 2 {
		httpx.Fail(c, http.StatusNotFound, "群聊不存在")
		return
	}
	n, err := h.convs.CountMembers(conv.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"convId": conv.ID, "name": conv.Name, "avatar": conv.Avatar, "memberCount": n,
	})
}

// JoinByInvite 通过邀请链接加群。
func (h *ConversationHandler) JoinByInvite(c *gin.Context) {
	token := strings.TrimSpace(c.Param("token"))
	inv, ok := h.validInvite(c, token)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	conv, err := h.convs.ByID(inv.ConversationID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if conv == nil || conv.Type != 2 {
		httpx.Fail(c, http.StatusNotFound, "群聊不存在")
		return
	}
	if m, err := h.convs.MemberOf(conv.ID, me.ID); err != nil {
		httpx.Internal(c, err)
		return
	} else if m != nil {
		c.JSON(http.StatusOK, gin.H{"ok": true, "convId": conv.ID, "alreadyMember": true})
		return
	}
	maxMembers := int64(h.maxGroupMembers())
	if err := h.convs.JoinGroup(conv.ID, me.ID, maxMembers); err != nil {
		if errors.Is(err, store.ErrGroupFull) {
			httpx.Fail(c, http.StatusUnprocessableEntity,
				fmt.Sprintf("群成员已满（%d 人上限）", maxMembers))
			return
		}
		httpx.Internal(c, err)
		return
	}
	if err := h.initInboxes(conv.ID, me.ID); err != nil {
		httpx.Internal(c, err)
		return
	}
	// 与 Join 同理：成员列表缓存必须失效，否则新成员短 TTL 内收不到消息帧。
	httpx.NotifyFor(c).InvalidateMembers(conv.ID)
	ids, err := h.convs.MemberUserIDs(conv.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	httpx.NotifyFor(c).ToUsers(ids, httpx.ConvMetaFrame(conv.ID))
	slog.Info("conversation joined by invite", "conv", conv.ID, "uid", me.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "convId": conv.ID})
}

// RevokeInviteLink DELETE /conversations/:id/invite-links/:token
// 仅创建者或群主/管理员可撤销；只标记 revoked，不物理删除。
func (h *ConversationHandler) RevokeInviteLink(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	token := strings.TrimSpace(c.Param("token"))
	if token == "" {
		httpx.Fail(c, http.StatusBadRequest, "邀请链接 token 不能为空")
		return
	}
	if !h.requireMember(c, convID) {
		return
	}
	inv, err := h.convs.InviteByToken(token)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if inv == nil || inv.ConversationID != convID {
		httpx.Fail(c, http.StatusNotFound, "邀请链接不存在")
		return
	}
	me := middleware.UserFrom(c)
	if inv.CreatedBy != me.ID {
		m, err := h.convs.MemberOf(convID, me.ID)
		if err != nil {
			httpx.Internal(c, err)
			return
		}
		if m == nil || (m.Role != "owner" && m.Role != "admin") {
			httpx.Fail(c, http.StatusForbidden, "只能撤销自己创建的邀请链接")
			return
		}
	}
	changed, err := h.convs.RevokeInvite(convID, token)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if !changed {
		httpx.Fail(c, http.StatusNotFound, "邀请链接不存在或已撤销")
		return
	}
	slog.Info("invite link revoked", "conv", convID, "by", me.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// validInvite 校验 token 长度、存在性、过期与撤销状态；失败时已写响应。
func (h *ConversationHandler) validInvite(c *gin.Context, token string) (*model.ConversationInvite, bool) {
	inv, err := h.lifecycle.ValidateInvite(token)
	if err != nil {
		convFail(c, err)
		return nil, false
	}
	return inv, true
}

// Leave 退群（群主须先转让）。
func (h *ConversationHandler) Leave(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	h.leaveCore(c, convID, middleware.UserFrom(c).ID)
}

// leaveCore 退群核心：Leave / RemoveMember（self）共用。
func (h *ConversationHandler) leaveCore(c *gin.Context, convID, userID uint) {
	ids, err := h.lifecycle.Leave(convID, userID)
	if err != nil {
		convFail(c, err)
		return
	}
	// WS 控制帧与 fan-out 走成员列表短 TTL 缓存，成员增减后立即失效
	httpx.NotifyFor(c).InvalidateMembers(convID)
	httpx.NotifyFor(c).ToUsers(ids, httpx.ConvMetaFrame(convID))
	slog.Info("conversation left", "conv", convID, "uid", userID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
