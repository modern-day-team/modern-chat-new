package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// 群成员上限见 store.MaxGroupMembers（§3.2）。

// FavoriteManager 消费方定义的窄接口（由 service.FavoriteService 实现）。
// 收藏域的业务规则归位 service，handler 只做参数解析与状态码映射。
type FavoriteManager interface {
	MessageByID(messageID uint) (*model.Message, error)
	Favorite(userID, messageID uint) error
	Unfavorite(userID, messageID uint) error
	Favorites(userID uint, limit int) ([]model.FavoriteView, error)
}

// ConversationManager 会话生命周期业务窄接口（由 service.ConversationService 实现）。
// 创建 / 邀请校验 / 退群 / 收件箱规则归内核，handler 只做传输层与通知副作用。
type ConversationManager interface {
	CreateSingle(meID, targetID uint) (*model.Conversation, bool, *model.User, error)
	CreateGroup(meID uint, rawName string) (*model.Conversation, error)
	ValidateInvite(token string) (*model.ConversationInvite, error)
	Leave(convID, meID uint) ([]uint, error)
	InitInboxes(convID uint, userIDs ...uint) error
	LeaveCleanup(convID, userID uint) error
}

// GroupModerationManager 群成员治理业务窄接口（由 service.GroupModerationService 实现）。
// 角色层级 / 踢人 / 禁言 / 转让 / 群配置规则归内核，handler 只做参数解析、状态码映射与通知。
type GroupModerationManager interface {
	SetMuteAll(convID, callerID uint, muted bool) ([]uint, error)
	SetAvatar(convID, callerID uint, avatar string, owns func(string) bool) ([]uint, error)
	Rename(convID, callerID uint, rawName string) ([]uint, error)
	SetAnnouncement(convID, callerID uint, rawContent string) ([]uint, error)
	Kick(convID, callerID, targetID uint) ([]uint, error)
	SetAdmin(convID, callerID, targetID uint, admin bool) ([]uint, error)
	Mute(convID, callerID, targetID uint, minutes int, now time.Time) (*time.Time, []uint, error)
	Transfer(convID, callerID, targetID uint) ([]uint, error)
}

// ConversationHandler 会话与消息 REST。
type ConversationHandler struct {
	users   *store.UserStore
	friends *store.FriendStore
	convs   *store.ConversationStore
	msgs    *store.MessageStore
	// favorites 收藏业务窄接口（构造时由 service.FavoriteService 实现）。
	favorites FavoriteManager
	// lifecycle 会话生命周期业务窄接口（构造时由 service.ConversationService 实现）。
	lifecycle ConversationManager
	// groupMod 群成员治理业务窄接口（构造时由 service.GroupModerationService 实现）。
	groupMod GroupModerationManager
	// mod 拉黑关系：单聊发起前双向拦截
	mod *store.ModerationStore
	// settings 用于读取群人数上限等可运营规则（可为 nil，回落到内置默认值）
	settings *store.SettingStore
	// storage 校验群头像 URL 归属（可为 nil，回落本地前缀判断）
	storage service.Storage
}

// maxGroupMembers 当前生效的群人数上限。
func (h *ConversationHandler) maxGroupMembers() int {
	if h.settings == nil {
		return store.DefaultOps().MaxGroupMembers
	}
	return h.settings.Ops().MaxGroupMembers
}

func NewConversationHandler(
	users *store.UserStore,
	friends *store.FriendStore,
	convs *store.ConversationStore,
	msgs *store.MessageStore,
	mod *store.ModerationStore,
	settings *store.SettingStore,
	storage service.Storage,
) *ConversationHandler {
	return &ConversationHandler{
		users: users, friends: friends, convs: convs, msgs: msgs, mod: mod,
		settings: settings, storage: storage,
		favorites: service.NewFavoriteService(msgs),
		lifecycle: service.NewConversationService(convs, users, friends, mod, msgs),
		groupMod:  service.NewGroupModerationService(convs, msgs),
	}
}

// List 会话列表。
func (h *ConversationHandler) List(c *gin.Context) {
	rows, err := h.convs.ListFor(middleware.UserFrom(c).ID)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// SearchGroups 搜群。
func (h *ConversationHandler) SearchGroups(c *gin.Context) {
	kw := c.Query("kw")
	if len([]rune(kw)) == 0 || len([]rune(kw)) > 50 {
		fail(c, http.StatusBadRequest, "关键词需为 1-50 个字符")
		return
	}
	rows, err := h.convs.SearchGroups(kw, 20)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// convFail 把会话域哨兵错误映射为状态码，其余按 500。
func convFail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrConvSelfChat), errors.Is(err, service.ErrConvNotFriend),
		errors.Is(err, service.ErrConvOwnerCannotLeave):
		fail(c, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, service.ErrConvUserNotFound), errors.Is(err, service.ErrConvNotFound),
		errors.Is(err, service.ErrConvInviteNotFound), errors.Is(err, service.ErrConvInviteExpired):
		fail(c, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrConvBlocked):
		fail(c, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrConvGroupName):
		fail(c, http.StatusBadRequest, err.Error())
	default:
		internal(c, err)
	}
}

// groupFail 把群治理域哨兵错误映射为状态码，返回 false 表示非业务错误（调用方按 500 处理）。
func groupFail(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, service.ErrGroupNotFound):
		fail(c, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrGroupNotMember), errors.Is(err, service.ErrGroupOwnerOnly),
		errors.Is(err, service.ErrGroupManagerOnly), errors.Is(err, service.ErrGroupAdminPeer),
		errors.Is(err, service.ErrGroupMuteAdminPeer):
		fail(c, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrGroupName), errors.Is(err, service.ErrGroupAnnouncementLong),
		errors.Is(err, service.ErrGroupMuteMinutes), errors.Is(err, service.ErrGroupAvatarURL),
		errors.Is(err, service.ErrGroupAnnouncementOnly):
		fail(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrGroupAvatarOnly):
		fail(c, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, service.ErrGroupTargetNotMember), errors.Is(err, service.ErrGroupSelfKick),
		errors.Is(err, service.ErrGroupKickOwner), errors.Is(err, service.ErrGroupSelfRole),
		errors.Is(err, service.ErrGroupRoleOwner), errors.Is(err, service.ErrGroupSelfMute),
		errors.Is(err, service.ErrGroupMuteOwner), errors.Is(err, service.ErrGroupTransferSelf):
		fail(c, http.StatusUnprocessableEntity, err.Error())
	default:
		return false
	}
	return true
}

// CreateSingle 发起（或复用）单聊：双方须为好友。
func (h *ConversationHandler) CreateSingle(c *gin.Context) {
	var req struct {
		ToUserID uint `json:"toUserId"`
	}
	if !bind(c, &req) {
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
		notifyFor(c).ToUsers([]uint{target.ID}, convMetaFrame(conv.ID))
		slog.Info("conversation created", "type", "single", "conv", conv.ID, "a", me.ID, "b", target.ID)
	}
	c.JSON(http.StatusOK, h.buildSingleView(conv, target, me.ID))
}

// CreateGroup 建群（创建者为群主）。
func (h *ConversationHandler) CreateGroup(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if !bind(c, &req) {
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

// Messages 历史分页（游标 beforeId，降序）。
func (h *ConversationHandler) Messages(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	if !h.requireMember(c, convID) {
		return
	}
	beforeID := parseUint64(c.Query("beforeId"))
	limit := int(parseUint64Default(c.Query("limit"), 30))
	afterID := parseUint64(c.Query("afterId"))
	maxLimit := 50
	if afterID > 0 {
		// 增量补齐一次可以多取一些，减少离线恢复时的往返次数
		maxLimit = 200
	}
	if limit < 1 || limit > maxLimit {
		limit = 30
	}
	var rows []model.Message
	var hasMore bool
	var err error
	if afterID > 0 {
		// 增量补齐：只取 afterId 之后的消息（升序），用于离线/断线场景
		rows, hasMore, err = h.msgs.AfterID(convID, middleware.UserFrom(c).ID, afterID, limit)
	} else {
		rows, hasMore, err = h.msgs.PageBefore(convID, middleware.UserFrom(c).ID, beforeID, limit)
	}
	if err != nil {
		internal(c, err)
		return
	}
	// 空会话时 rows 可能是 nil → 序列化成 "messages": null，
	// 前端拿到后 .slice() 会崩（打开空会话直接白屏）。统一给空数组。
	if rows == nil {
		rows = []model.Message{}
	}
	// 表情回应是聚合数据，随历史分页一并下发，避免前端逐条请求
	if err := h.msgs.AttachReactions(rows, middleware.UserFrom(c).ID); err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"messages": rows, "hasMore": hasMore})
}

// DeleteMessage 仅自己删除：只从调用者的聊天记录移除，对方与其它成员仍可见。
func (h *ConversationHandler) DeleteMessage(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	msgID, ok := parseMessageID(c)
	if !ok {
		return
	}
	if !h.requireMember(c, convID) {
		return
	}
	msg, err := h.msgs.ByID(msgID)
	if err != nil {
		internal(c, err)
		return
	}
	if msg == nil || msg.ConversationID != convID {
		fail(c, http.StatusNotFound, "消息不存在")
		return
	}
	me := middleware.UserFrom(c)
	if err := h.msgs.DeleteForUser(me.ID, msg); err != nil {
		internal(c, err)
		return
	}
	slog.Info("message deleted for user", "msg", msgID, "conv", convID, "uid", me.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Favorite 收藏消息。
func (h *ConversationHandler) Favorite(c *gin.Context) {
	msg, ok := h.ownedMessage(c)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	if err := h.favorites.Favorite(me.ID, msg.ID); err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Unfavorite 取消收藏。
func (h *ConversationHandler) Unfavorite(c *gin.Context) {
	msg, ok := h.ownedMessage(c)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	if err := h.favorites.Unfavorite(me.ID, msg.ID); err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SearchMessages 消息搜索。convId 可选：传了就是会话内搜索，不传是全局搜索。
func (h *ConversationHandler) SearchMessages(c *gin.Context) {
	kw := strings.TrimSpace(c.Query("kw"))
	if n := len([]rune(kw)); n < 1 || n > 50 {
		fail(c, http.StatusBadRequest, "关键词需为 1-50 个字符")
		return
	}
	convID := uint(parseUint64(c.Query("convId")))
	if convID > 0 && !h.requireMember(c, convID) {
		return
	}
	limit := parseUint64Default(c.Query("limit"), 30)
	if limit < 1 || limit > 100 {
		limit = 30
	}
	rows, err := h.msgs.Search(middleware.UserFrom(c).ID, convID, kw, limit)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// Favorites 收藏列表（按收藏时间倒序）。
func (h *ConversationHandler) Favorites(c *gin.Context) {
	limit := parseUint64Default(c.Query("limit"), 100)
	rows, err := h.favorites.Favorites(middleware.UserFrom(c).ID, limit)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// ownedMessage 取路径里的消息并校验调用者是该会话成员。
func (h *ConversationHandler) ownedMessage(c *gin.Context) (*model.Message, bool) {
	msgID, ok := parseMessageID(c)
	if !ok {
		return nil, false
	}
	msg, err := h.favorites.MessageByID(msgID)
	if err != nil {
		if errors.Is(err, service.ErrMessageNotFound) {
			fail(c, http.StatusNotFound, "消息不存在")
		} else {
			internal(c, err)
		}
		return nil, false
	}
	if !h.requireMember(c, msg.ConversationID) {
		return nil, false
	}
	return msg, true
}

// Members 成员列表。
func (h *ConversationHandler) Members(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	if !h.requireMember(c, convID) {
		return
	}
	rows, err := h.convs.MembersView(convID)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// Join 加群。
func (h *ConversationHandler) Join(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	conv, err := h.convs.ByID(convID)
	if err != nil {
		internal(c, err)
		return
	}
	if conv == nil {
		fail(c, http.StatusNotFound, "会话不存在")
		return
	}
	if conv.Type != 2 {
		fail(c, http.StatusUnprocessableEntity, "单聊无需加入")
		return
	}
	if m, err := h.convs.MemberOf(convID, me.ID); err != nil {
		internal(c, err)
		return
	} else if m != nil {
		fail(c, http.StatusConflict, "你已在群中")
		return
	}
	// 原子入群：容量判断与插入在同一事务内（SELECT ... FOR UPDATE 锁会话行），
	// 修复并发入群可突破 200 人上限的缺陷。
	maxMembers := int64(h.maxGroupMembers())
	if err := h.convs.JoinGroup(convID, me.ID, maxMembers); err != nil {
		if errors.Is(err, store.ErrGroupFull) {
			fail(c, http.StatusUnprocessableEntity,
				fmt.Sprintf("群成员已满（%d 人上限）", maxMembers))
			return
		}
		internal(c, err)
		return
	}
	if err := h.initInboxes(convID, me.ID); err != nil {
		internal(c, err)
		return
	}
	// WS 控制帧与消息 fan-out 走成员列表短 TTL 缓存；不失效的话新成员
	// 最长 30 秒内收不到新消息帧，收件箱也不在 fan-out 目标里。
	notifyFor(c).InvalidateMembers(convID)
	ids, err := h.convs.MemberUserIDs(convID)
	if err != nil {
		internal(c, err)
		return
	}
	notifyFor(c).ToUsers(ids, convMetaFrame(convID))
	slog.Info("conversation joined", "conv", convID, "uid", me.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Invite 拉好友入群：任意群成员都可以邀请，但只能邀请自己的好友。
// 已在群中的人会被忽略（幂等），整批超出人数上限则整体拒绝。
func (h *ConversationHandler) Invite(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UserIDs []uint `json:"userIds"`
	}
	if !bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	if !h.requireMember(c, convID) {
		return
	}
	conv, err := h.convs.ByID(convID)
	if err != nil {
		internal(c, err)
		return
	}
	if conv == nil {
		fail(c, http.StatusNotFound, "会话不存在")
		return
	}
	if conv.Type != 2 {
		fail(c, http.StatusUnprocessableEntity, "只有群聊可以拉人")
		return
	}

	// 去重并排除自己
	ids := make([]uint, 0, len(req.UserIDs))
	seen := make(map[uint]bool, len(req.UserIDs))
	for _, id := range req.UserIDs {
		if id == 0 || id == me.ID || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		fail(c, http.StatusBadRequest, "请选择要邀请的好友")
		return
	}
	if len(ids) > 50 {
		fail(c, http.StatusBadRequest, "一次最多邀请 50 人")
		return
	}

	// 只能拉自己的好友：避免任意用户被陌生人强行拉进群
	friendIDs, err := h.friends.FriendIDs(me.ID)
	if err != nil {
		internal(c, err)
		return
	}
	isFriend := make(map[uint]bool, len(friendIDs))
	for _, id := range friendIDs {
		isFriend[id] = true
	}
	for _, id := range ids {
		if !isFriend[id] {
			fail(c, http.StatusUnprocessableEntity, "只能邀请自己的好友")
			return
		}
	}

	maxMembers := int64(h.maxGroupMembers())
	added, err := h.convs.InviteMembers(convID, ids, maxMembers)
	if err != nil {
		if errors.Is(err, store.ErrGroupFull) {
			fail(c, http.StatusUnprocessableEntity,
				fmt.Sprintf("群成员已满（%d 人上限）", maxMembers))
			return
		}
		internal(c, err)
		return
	}
	if len(added) > 0 {
		if err := h.initInboxes(convID, added...); err != nil {
			internal(c, err)
			return
		}
	}
	allIDs, err := h.convs.MemberUserIDs(convID)
	if err != nil {
		internal(c, err)
		return
	}
	slog.Info("members invited", "conv", convID, "by", me.ID, "added", len(added))
	// WS 控制帧与 fan-out 走成员列表短 TTL 缓存，成员增减后立即失效
	notifyFor(c).InvalidateMembers(convID)
	// 新成员也要收到：他们的会话列表需要立刻出现这个群
	notifyFor(c).ToUsers(allIDs, convMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true, "added": len(added)})
}

// CreateInviteLink 生成群邀请链接（任意群成员可用，与「拉人」的权限一致）。
func (h *ConversationHandler) CreateInviteLink(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	if !h.requireMember(c, convID) {
		return
	}
	conv, err := h.convs.ByID(convID)
	if err != nil {
		internal(c, err)
		return
	}
	if conv == nil {
		fail(c, http.StatusNotFound, "会话不存在")
		return
	}
	if conv.Type != 2 {
		fail(c, http.StatusUnprocessableEntity, "只有群聊可以生成邀请链接")
		return
	}
	var req struct {
		// ExpiresDays 有效期（天）；0 表示永久有效
		ExpiresDays int `json:"expiresDays"`
	}
	if c.Request.ContentLength > 0 && !bind(c, &req) {
		return
	}
	if req.ExpiresDays < 0 || req.ExpiresDays > 30 {
		fail(c, http.StatusBadRequest, "有效期需为 0-30 天")
		return
	}
	var expiresAt *time.Time
	if req.ExpiresDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpiresDays) * 24 * time.Hour)
		expiresAt = &t
	}
	inv, err := h.convs.CreateInvite(convID, middleware.UserFrom(c).ID, expiresAt)
	if err != nil {
		internal(c, err)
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
		internal(c, err)
		return
	}
	if conv == nil || conv.Type != 2 {
		fail(c, http.StatusNotFound, "群聊不存在")
		return
	}
	n, err := h.convs.CountMembers(conv.ID)
	if err != nil {
		internal(c, err)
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
		internal(c, err)
		return
	}
	if conv == nil || conv.Type != 2 {
		fail(c, http.StatusNotFound, "群聊不存在")
		return
	}
	if m, err := h.convs.MemberOf(conv.ID, me.ID); err != nil {
		internal(c, err)
		return
	} else if m != nil {
		c.JSON(http.StatusOK, gin.H{"ok": true, "convId": conv.ID, "alreadyMember": true})
		return
	}
	maxMembers := int64(h.maxGroupMembers())
	if err := h.convs.JoinGroup(conv.ID, me.ID, maxMembers); err != nil {
		if errors.Is(err, store.ErrGroupFull) {
			fail(c, http.StatusUnprocessableEntity,
				fmt.Sprintf("群成员已满（%d 人上限）", maxMembers))
			return
		}
		internal(c, err)
		return
	}
	if err := h.initInboxes(conv.ID, me.ID); err != nil {
		internal(c, err)
		return
	}
	// 与 Join 同理：成员列表缓存必须失效，否则新成员短 TTL 内收不到消息帧。
	notifyFor(c).InvalidateMembers(conv.ID)
	ids, err := h.convs.MemberUserIDs(conv.ID)
	if err != nil {
		internal(c, err)
		return
	}
	notifyFor(c).ToUsers(ids, convMetaFrame(conv.ID))
	slog.Info("conversation joined by invite", "conv", conv.ID, "uid", me.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "convId": conv.ID})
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
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.lifecycle.Leave(convID, me.ID)
	if err != nil {
		convFail(c, err)
		return
	}
	// WS 控制帧与 fan-out 走成员列表短 TTL 缓存，成员增减后立即失效
	notifyFor(c).InvalidateMembers(convID)
	notifyFor(c).ToUsers(ids, convMetaFrame(convID))
	slog.Info("conversation left", "conv", convID, "uid", me.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Read 上报已读。
// SetPrefs 会话个人设置：置顶 / 免打扰。
//
// 存在 user_conversations（每人一份），我置顶不代表别人也置顶。
// 字段用指针接收：不传表示「不改这项」，显式 false 才会取消。
func (h *ConversationHandler) SetPrefs(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		Pinned   *bool `json:"pinned"`
		Muted    *bool `json:"muted"`
		Archived *bool `json:"archived"`
	}
	if !bind(c, &req) {
		return
	}
	if req.Pinned == nil && req.Muted == nil && req.Archived == nil {
		fail(c, http.StatusBadRequest, "没有要修改的设置")
		return
	}
	me := middleware.UserFrom(c)
	if !h.requireMember(c, convID) {
		return
	}
	if err := h.convs.SetPrefs(me.ID, convID, req.Pinned, req.Muted, req.Archived); err != nil {
		internal(c, err)
		return
	}
	pinned, muted, archived, err := h.convs.PrefsOf(me.ID, convID)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "pinned": pinned, "muted": muted, "archived": archived})
}

// Delete 从自己的会话列表移除（不退出群、不删除消息）；之后新消息会重新出现。
func (h *ConversationHandler) Delete(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	if !h.requireMember(c, convID) {
		return
	}
	if err := h.convs.DeleteInbox(me.ID, convID); err != nil {
		internal(c, err)
		return
	}
	notifyFor(c).ToUsers([]uint{me.ID}, gin.H{"type": "conv_change", "meta": true, "convId": convID})
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Clear 清空我在该会话的聊天记录：消息本体保留，仅设置个人水位。
func (h *ConversationHandler) Clear(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UpToID uint64 `json:"upToId"`
	}
	// 清空允许空 body（默认清到最新）；只有确实带了 body 才解析
	if c.Request.ContentLength > 0 && !bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	if !h.requireMember(c, convID) {
		return
	}
	upTo := req.UpToID
	if upTo == 0 {
		latest, err := h.convs.LatestMessageID(convID)
		if err != nil {
			internal(c, err)
			return
		}
		upTo = latest
	} else {
		msg, err := h.msgs.ByID(uint(upTo))
		if err != nil {
			internal(c, err)
			return
		}
		if msg == nil || msg.ConversationID != convID {
			fail(c, http.StatusBadRequest, "upToId 不合法")
			return
		}
	}
	if err := h.convs.ClearHistory(me.ID, convID, upTo); err != nil {
		internal(c, err)
		return
	}
	notifyFor(c).ToUsers([]uint{me.ID}, gin.H{"type": "conv_change", "meta": true, "convId": convID})
	c.JSON(http.StatusOK, gin.H{"ok": true, "clearedBeforeId": upTo})
}

// SetMuteAll 群全员禁言（群主 / 管理员）。
func (h *ConversationHandler) SetMuteAll(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		Muted bool `json:"muted"`
	}
	if !bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.groupMod.SetMuteAll(convID, me.ID, req.Muted)
	if err != nil {
		if !groupFail(c, err) {
			internal(c, err)
		}
		return
	}
	slog.Info("group mute all changed", "conv", convID, "muted", req.Muted, "by", me.ID)
	notifyFor(c).ToUsers(ids, convMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *ConversationHandler) Read(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UpToID uint64 `json:"upToId"`
	}
	if !bind(c, &req) || req.UpToID == 0 {
		fail(c, http.StatusBadRequest, "upToId 不合法")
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
		internal(c, err)
		return
	}
	if msg == nil || msg.ConversationID != convID {
		fail(c, http.StatusBadRequest, "upToId 不合法")
		return
	}
	affected, err := h.msgs.MarkRead(me.ID, convID, req.UpToID)
	if err != nil {
		internal(c, err)
		return
	}
	if affected > 0 {
		if ids, err := h.convs.MemberUserIDs(convID); err == nil {
			// 包括调用的账号自身：同账号其他在线端需要同步清未读
			notifyFor(c).ToUsers(ids, gin.H{
				"type": "read", "convId": convID, "userId": me.ID, "upToId": req.UpToID,
			})
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetAvatar 修改群头像：群主 / 管理员可操作，空串表示恢复默认头像。
// 头像地址必须来自本站上传接口，防止把群头像换成任意外链（会泄露成员 IP）。
func (h *ConversationHandler) SetAvatar(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		Avatar string `json:"avatar"`
	}
	if !bind(c, &req) {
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
			internal(c, err)
		}
		return
	}
	avatar := strings.TrimSpace(req.Avatar)
	slog.Info("group avatar updated", "conv", convID, "by", me.ID, "empty", avatar == "")
	notifyFor(c).ToUsers(ids, convMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Rename 群主改群名。
func (h *ConversationHandler) Rename(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.groupMod.Rename(convID, me.ID, req.Name)
	if err != nil {
		if !groupFail(c, err) {
			internal(c, err)
		}
		return
	}
	slog.Info("conversation renamed", "conv", convID, "by", me.ID, "name", strings.TrimSpace(req.Name))
	notifyFor(c).ToUsers(ids, convMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetAnnouncement 群公告：仅群主可设，传空串表示撤销。
//
// 公告存在 conversations 表上（所有成员共享同一份），
// 与系统公告会话（type=3）不是一回事。
func (h *ConversationHandler) SetAnnouncement(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		Content string `json:"content"`
	}
	if !bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.groupMod.SetAnnouncement(convID, me.ID, req.Content)
	if err != nil {
		if !groupFail(c, err) {
			internal(c, err)
		}
		return
	}
	slog.Info("group announcement updated", "conv", convID, "by", me.ID, "len", len([]rune(strings.TrimSpace(req.Content))))

	// 通知所有成员刷新（公告显示在聊天页顶部，实时生效比等下拉刷新自然）
	notifyFor(c).ToUsers(ids, convMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Kick 群主 / 管理员移出成员。
func (h *ConversationHandler) Kick(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UserID uint `json:"userId"`
	}
	if !bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.groupMod.Kick(convID, me.ID, req.UserID)
	if err != nil {
		if !groupFail(c, err) {
			internal(c, err)
		}
		return
	}
	// WS 控制帧与 fan-out 走成员列表短 TTL 缓存，成员增减后立即失效
	notifyFor(c).InvalidateMembers(convID)
	slog.Info("member kicked", "conv", convID, "target", req.UserID, "by", me.ID)
	notifyFor(c).ToUsers(append(ids, req.UserID), convMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SetAdmin 群主设置 / 取消管理员。
func (h *ConversationHandler) SetAdmin(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UserID uint `json:"userId"`
		Admin  bool `json:"admin"`
	}
	if !bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.groupMod.SetAdmin(convID, me.ID, req.UserID, req.Admin)
	if err != nil {
		if !groupFail(c, err) {
			internal(c, err)
		}
		return
	}
	role := "member"
	if req.Admin {
		role = "admin"
	}
	slog.Info("group admin changed", "conv", convID, "target", req.UserID, "role", role, "by", me.ID)
	notifyFor(c).ToUsers(ids, convMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Mute 群主 / 管理员禁言成员。minutes=0 表示解除禁言。
func (h *ConversationHandler) Mute(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UserID  uint `json:"userId"`
		Minutes int  `json:"minutes"`
	}
	if !bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	until, ids, err := h.groupMod.Mute(convID, me.ID, req.UserID, req.Minutes, time.Now())
	if err != nil {
		if !groupFail(c, err) {
			internal(c, err)
		}
		return
	}
	slog.Info("group member mute changed", "conv", convID, "target", req.UserID, "minutes", req.Minutes, "by", me.ID)
	notifyFor(c).ToUsers(ids, convMetaFrame(convID))
	resp := gin.H{"ok": true}
	if until != nil {
		resp["mutedUntil"] = until.UTC().Format(time.RFC3339Nano)
	}
	c.JSON(http.StatusOK, resp)
}

// Transfer 转让群主。
func (h *ConversationHandler) Transfer(c *gin.Context) {
	convID, ok := parseConvID(c)
	if !ok {
		return
	}
	var req struct {
		UserID uint `json:"userId"`
	}
	if !bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	ids, err := h.groupMod.Transfer(convID, me.ID, req.UserID)
	if err != nil {
		if !groupFail(c, err) {
			internal(c, err)
		}
		return
	}
	slog.Info("conversation owner transferred", "conv", convID, "from", me.ID, "to", req.UserID)
	notifyFor(c).ToUsers(ids, convMetaFrame(convID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ---- 内部辅助 ----

// requireMember 会话存在且调用者是成员；否则 404 / 403。
func (h *ConversationHandler) requireMember(c *gin.Context, convID uint) bool {
	conv, err := h.convs.ByID(convID)
	if err != nil {
		internal(c, err)
		return false
	}
	if conv == nil {
		fail(c, http.StatusNotFound, "会话不存在")
		return false
	}
	me := middleware.UserFrom(c)
	m, err := h.convs.MemberOf(convID, me.ID)
	if err != nil {
		internal(c, err)
		return false
	}
	if m == nil {
		fail(c, http.StatusForbidden, "无权访问该会话")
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
