package chat

import (
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// SetPrefs 会话个人设置：置顶 / 免打扰 / 归档。
//
// 存在 user_conversations（每人一份），我置顶不代表别人也置顶。
// 字段用指针接收：不传表示「不改这项」，显式 false 才会取消。
func (h *ConversationHandler) SetPrefs(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		Pinned   *bool `json:"pinned"`
		Muted    *bool `json:"muted"`
		Archived *bool `json:"archived"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if req.Pinned == nil && req.Muted == nil && req.Archived == nil {
		httpx.Fail(c, http.StatusBadRequest, "没有要修改的设置")
		return
	}
	me := middleware.UserFrom(c)
	if !h.requireMember(c, convID) {
		return
	}
	if err := h.convs.SetPrefs(me.ID, convID, req.Pinned, req.Muted, req.Archived); err != nil {
		httpx.Internal(c, err)
		return
	}
	pinned, muted, archived, err := h.convs.PrefsOf(me.ID, convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "pinned": pinned, "muted": muted, "archived": archived})
}

// Delete 从自己的会话列表移除（不退出群、不删除消息）；之后新消息会重新出现。
func (h *ConversationHandler) Delete(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	if !h.requireMember(c, convID) {
		return
	}
	if err := h.convs.DeleteInbox(me.ID, convID); err != nil {
		httpx.Internal(c, err)
		return
	}
	httpx.NotifyFor(c).ToUsers([]uint{me.ID}, gin.H{"type": "conv_change", "meta": true, "convId": convID})
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Clear 清空我在该会话的聊天记录：消息本体保留，仅设置个人水位。
func (h *ConversationHandler) Clear(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UpToID uint64 `json:"upToId"`
	}
	// 清空允许空 body（默认清到最新）；只有确实带了 body 才解析
	if c.Request.ContentLength > 0 && !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	if !h.requireMember(c, convID) {
		return
	}
	upTo := req.UpToID
	// RESTful DELETE 不建议带 body：支持 ?upToId= 查询参数。
	if q := c.Query("upToId"); q != "" {
		upTo = httpx.ParseUint64(q)
	}
	if upTo == 0 {
		latest, err := h.convs.LatestMessageID(convID)
		if err != nil {
			httpx.Internal(c, err)
			return
		}
		upTo = latest
	} else if upTo > math.MaxUint32 {
		// 下转到 uint 之前先卡上界，避免 32 位平台截断出错误的消息 ID。
		httpx.Fail(c, http.StatusBadRequest, "upToId 不合法")
		return
	} else {
		msg, err := h.msgs.ByID(uint(upTo))
		if err != nil {
			httpx.Internal(c, err)
			return
		}
		if msg == nil || msg.ConversationID != convID {
			httpx.Fail(c, http.StatusBadRequest, "upToId 不合法")
			return
		}
	}
	if err := h.convs.ClearHistory(me.ID, convID, upTo); err != nil {
		httpx.Internal(c, err)
		return
	}
	httpx.NotifyFor(c).ToUsers([]uint{me.ID}, gin.H{"type": "conv_change", "meta": true, "convId": convID})
	c.JSON(http.StatusOK, gin.H{"ok": true, "clearedBeforeId": upTo})
}

// SetMuteAll 群全员禁言（群主 / 管理员）。
func (h *ConversationHandler) SetMuteAll(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		Muted bool `json:"muted"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.groupMod.SetMuteAll(convID, me.ID, req.Muted)
	if err != nil {
		if !groupFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	slog.Info("group mute all changed", "conv", convID, "muted", req.Muted, "by", me.ID)
	httpx.NotifyFor(c).ToUsers(ids, httpx.ConvMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Read 上报已读。
func (h *ConversationHandler) Read(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UpToID uint64 `json:"upToId"`
	}
	if !httpx.Bind(c, &req) || req.UpToID == 0 {
		httpx.Fail(c, http.StatusBadRequest, "upToId 不合法")
		return
	}
	me := middleware.UserFrom(c)
	if !h.requireMember(c, convID) {
		return
	}
	// 修复缺陷：原实现不校验 upToId 归属，可把别的会话的消息 id 当作本会话已读游标，
	// 造成 last_read_message_id 被写成越界值（未读计数错乱）。要求该消息存在且属于本会话。
	msg, err := h.msgs.ByID(uint(req.UpToID))
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if msg == nil || msg.ConversationID != convID {
		httpx.Fail(c, http.StatusBadRequest, "upToId 不合法")
		return
	}
	affected, err := h.msgs.MarkRead(me.ID, convID, req.UpToID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if affected > 0 {
		if ids, err := h.convs.MemberUserIDs(convID); err == nil {
			// 包括调用的账号自身：同账号其他在线端需要同步清未读
			httpx.NotifyFor(c).ToUsers(ids, gin.H{
				"type": "read", "convId": convID, "userId": me.ID, "upToId": req.UpToID,
			})
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetAvatar 修改群头像：群主 / 管理员可操作，空串表示恢复默认头像。
// 头像地址必须来自本站上传接口，防止把群头像换成任意外链（会泄露成员 IP）。
func (h *ConversationHandler) SetAvatar(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		Avatar string `json:"avatar"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	owns := func(url string) bool {
		if h.storage != nil {
			return h.storage.Owns(url)
		}
		return strings.HasPrefix(url, "/uploads/") && !strings.Contains(url, "..")
	}
	ids, err := h.groupMod.SetAvatar(convID, me.ID, req.Avatar, owns)
	if err != nil {
		if !groupFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	avatar := strings.TrimSpace(req.Avatar)
	slog.Info("group avatar updated", "conv", convID, "by", me.ID, "empty", avatar == "")
	httpx.NotifyFor(c).ToUsers(ids, httpx.ConvMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Rename 群主改群名。
func (h *ConversationHandler) Rename(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.groupMod.Rename(convID, me.ID, req.Name)
	if err != nil {
		if !groupFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	slog.Info("conversation renamed", "conv", convID, "by", me.ID, "name", strings.TrimSpace(req.Name))
	httpx.NotifyFor(c).ToUsers(ids, httpx.ConvMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetAnnouncement 群公告：仅群主可设，传空串表示撤销。
//
// 公告存在 conversations 表上（所有成员共享同一份），
// 与系统公告会话（type=3）不是一回事。
func (h *ConversationHandler) SetAnnouncement(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		Content string `json:"content"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.groupMod.SetAnnouncement(convID, me.ID, req.Content)
	if err != nil {
		if !groupFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	slog.Info("group announcement updated", "conv", convID, "by", me.ID, "len", len([]rune(strings.TrimSpace(req.Content))))

	// 通知所有成员刷新（公告显示在聊天页顶部，实时生效比等下拉刷新自然）
	httpx.NotifyFor(c).ToUsers(ids, httpx.ConvMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Kick 群主 / 管理员移出成员。
func (h *ConversationHandler) Kick(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UserID uint `json:"userId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	h.kickCore(c, convID, middleware.UserFrom(c).ID, req.UserID)
}

// kickCore 踢人核心：Kick / RemoveMember（target != self）共用。
func (h *ConversationHandler) kickCore(c *gin.Context, convID, callerID, targetID uint) {
	ids, err := h.groupMod.Kick(convID, callerID, targetID)
	if err != nil {
		if !groupFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	// WS 控制帧与 fan-out 走成员列表短 TTL 缓存，成员增减后立即失效
	httpx.NotifyFor(c).InvalidateMembers(convID)
	slog.Info("member kicked", "conv", convID, "target", targetID, "by", callerID)
	httpx.NotifyFor(c).ToUsers(append(ids, targetID), httpx.ConvMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetAdmin 群主设置 / 取消管理员。
func (h *ConversationHandler) SetAdmin(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UserID uint `json:"userId"`
		Admin  bool `json:"admin"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	h.setAdminCore(c, convID, middleware.UserFrom(c).ID, req.UserID, req.Admin)
}

// setAdminCore 角色设置核心：SetAdmin / PatchMember（admin）共用。
func (h *ConversationHandler) setAdminCore(c *gin.Context, convID, callerID, targetID uint, admin bool) {
	ids, err := h.groupMod.SetAdmin(convID, callerID, targetID, admin)
	if err != nil {
		if !groupFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	role := "member"
	if admin {
		role = "admin"
	}
	slog.Info("group admin changed", "conv", convID, "target", targetID, "role", role, "by", callerID)
	httpx.NotifyFor(c).ToUsers(ids, httpx.ConvMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Mute 群主 / 管理员禁言成员。minutes=0 表示解除禁言。
func (h *ConversationHandler) Mute(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UserID  uint `json:"userId"`
		Minutes int  `json:"minutes"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	h.muteCore(c, convID, middleware.UserFrom(c).ID, req.UserID, req.Minutes)
}

// muteCore 禁言核心：Mute / PatchMember（minutes）共用。
func (h *ConversationHandler) muteCore(c *gin.Context, convID, callerID, targetID uint, minutes int) {
	until, ids, err := h.groupMod.Mute(convID, callerID, targetID, minutes, time.Now())
	if err != nil {
		if !groupFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	slog.Info("group member mute changed", "conv", convID, "target", targetID, "minutes", minutes, "by", callerID)
	httpx.NotifyFor(c).ToUsers(ids, httpx.ConvMetaFrame(convID))
	resp := gin.H{"ok": true}
	if until != nil {
		resp["mutedUntil"] = until.UTC().Format(time.RFC3339Nano)
	}
	c.JSON(http.StatusOK, resp)
}

// Transfer 转让群主。
func (h *ConversationHandler) Transfer(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UserID uint `json:"userId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.groupMod.Transfer(convID, me.ID, req.UserID)
	if err != nil {
		if !groupFail(c, err) {
			httpx.Internal(c, err)
		}
		return
	}
	slog.Info("conversation owner transferred", "conv", convID, "from", me.ID, "to", req.UserID)
	httpx.NotifyFor(c).ToUsers(ids, httpx.ConvMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ---- 内部辅助 ----

// requireMember 会话存在且调用者是成员；否则 404 / 403。
func (h *ConversationHandler) requireMember(c *gin.Context, convID uint) bool {
	conv, err := h.convs.ByID(convID)
	if err != nil {
		httpx.Internal(c, err)
		return false
	}
	if conv == nil {
		httpx.Fail(c, http.StatusNotFound, "会话不存在")
		return false
	}
	me := middleware.UserFrom(c)
	m, err := h.convs.MemberOf(convID, me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return false
	}
	if m == nil {
		httpx.Fail(c, http.StatusForbidden, "无权访问该会话")
		return false
	}
	return true
}

// initInboxes 初始化收件箱行（薄包装，业务规则归 service.ConversationService）。
func (h *ConversationHandler) initInboxes(convID uint, userIDs ...uint) error {
	return h.lifecycle.InitInboxes(convID, userIDs...)
}

// leaveCleanup 移除成员与其收件箱行（薄包装，业务规则归 service.ConversationService）。
func (h *ConversationHandler) leaveCleanup(convID, userID uint) error {
	return h.lifecycle.LeaveCleanup(convID, userID)
}

// buildSingleView 单聊响应视图。
func (h *ConversationHandler) buildSingleView(conv *model.Conversation, target *model.User, meID uint) model.ConversationView {
	peer := target.Brief()
	v := model.ConversationView{
		ID: conv.ID, Type: 1, Peer: &peer, MemberCount: 2,
	}
	if inbox, err := h.msgs.InboxOf(meID, conv.ID); err == nil && inbox != nil {
		v.LastMessageID = inbox.LastMessageID
		v.LastMessageAt = inbox.LastMessageAt
		v.UnreadCount = inbox.UnreadCount
		if inbox.LastMessageID != nil {
			if msg, err := h.msgs.ByID(uint(*inbox.LastMessageID)); err == nil && msg != nil {
				// 预览的文案/占位交给前端本地化：
				// 严格按 is_recalled / msg_type 输出，不要在这里写死中文
				if msg.IsRecalled {
					empty := ""
					recalled := "recalled"
					v.LastMessagePreview = &empty
					v.LastMessageType = &recalled
				} else if strings.HasPrefix(msg.Content, "enc1.") {
					empty := ""
					encrypted := "encrypted"
					v.LastMessagePreview = &empty
					v.LastMessageType = &encrypted
				} else {
					s := msg.Content
					mt := msg.MsgType
					v.LastMessagePreview = &s
					v.LastMessageType = &mt
				}
			}
		}
	}
	return v
}
