package chat

import (
	"errors"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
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
		groupMod:  service.NewGroupModerationService(convs, msgs).WithSystemRoles(users),
	}
}

// List 会话列表。
func (h *ConversationHandler) List(c *gin.Context) {
	rows, err := h.convs.ListFor(middleware.UserFrom(c).ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// SearchGroups 搜群。
func (h *ConversationHandler) SearchGroups(c *gin.Context) {
	kw := c.Query("kw")
	if len([]rune(kw)) == 0 || len([]rune(kw)) > 50 {
		httpx.Fail(c, http.StatusBadRequest, "关键词需为 1-50 个字符")
		return
	}
	rows, err := h.convs.SearchGroups(kw, 20)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// convFail 把会话域哨兵错误映射为状态码，其余按 500。
func convFail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrConvSelfChat), errors.Is(err, service.ErrConvNotFriend),
		errors.Is(err, service.ErrConvOwnerCannotLeave), errors.Is(err, service.ErrConvLeaveForbidden):
		httpx.Fail(c, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, service.ErrConvUserNotFound), errors.Is(err, service.ErrConvNotFound),
		errors.Is(err, service.ErrConvInviteNotFound), errors.Is(err, service.ErrConvInviteExpired):
		httpx.Fail(c, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrConvBlocked):
		httpx.Fail(c, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrConvGroupName):
		httpx.Fail(c, http.StatusBadRequest, err.Error())
	default:
		httpx.Internal(c, err)
	}
}

// groupFail 把群治理域哨兵错误映射为状态码，返回 false 表示非业务错误（调用方按 500 处理）。
func groupFail(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, service.ErrGroupNotFound):
		httpx.Fail(c, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrGroupNotMember), errors.Is(err, service.ErrGroupOwnerOnly),
		errors.Is(err, service.ErrGroupManagerOnly), errors.Is(err, service.ErrGroupAdminPeer),
		errors.Is(err, service.ErrGroupMuteAdminPeer):
		httpx.Fail(c, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrGroupName), errors.Is(err, service.ErrGroupAnnouncementLong),
		errors.Is(err, service.ErrGroupMuteMinutes), errors.Is(err, service.ErrGroupAvatarURL),
		errors.Is(err, service.ErrGroupAnnouncementOnly):
		httpx.Fail(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrGroupAvatarOnly):
		httpx.Fail(c, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, service.ErrGroupTargetNotMember), errors.Is(err, service.ErrGroupSelfKick),
		errors.Is(err, service.ErrGroupKickOwner), errors.Is(err, service.ErrGroupSelfRole),
		errors.Is(err, service.ErrGroupRoleOwner), errors.Is(err, service.ErrGroupSelfMute),
		errors.Is(err, service.ErrGroupMuteOwner), errors.Is(err, service.ErrGroupTransferSelf):
		httpx.Fail(c, http.StatusUnprocessableEntity, err.Error())
	default:
		return false
	}
	return true
}

// Messages 历史分页（游标 beforeId，降序）。
func (h *ConversationHandler) Messages(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	if !h.requireMember(c, convID) {
		return
	}
	beforeID := httpx.ParseUint64(c.Query("beforeId"))
	limit := int(httpx.ParseUint64Default(c.Query("limit"), 30))
	afterID := httpx.ParseUint64(c.Query("afterId"))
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
		httpx.Internal(c, err)
		return
	}
	// 空会话时 rows 可能是 nil → 序列化成 "messages": null，
	// 前端拿到后 .slice() 会崩（打开空会话直接白屏）。统一给空数组。
	if rows == nil {
		rows = []model.Message{}
	}
	// 历史消息里可能残留对象存储直连地址（桶私有时必然 403）：配置了对外域名后，
	// 读取时统一改写成对外地址，老消息才能重新打开；写路径同样做一次归一化。
	for i := range rows {
		rows[i].Content = service.NormalizeStorageURL(h.storage, rows[i].Content)
	}
	// 表情回应是聚合数据，随历史分页一并下发，避免前端逐条请求
	if err := h.msgs.AttachReactions(rows, middleware.UserFrom(c).ID); err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"messages": rows, "hasMore": hasMore})
}

// DeleteMessage 仅自己删除：只从调用者的聊天记录移除，对方与其它成员仍可见。
func (h *ConversationHandler) DeleteMessage(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	msgID, ok := httpx.ParseMessageID(c)
	if !ok {
		return
	}
	if !h.requireMember(c, convID) {
		return
	}
	msg, err := h.msgs.ByID(msgID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if msg == nil || msg.ConversationID != convID {
		httpx.Fail(c, http.StatusNotFound, "消息不存在")
		return
	}
	me := middleware.UserFrom(c)
	if err := h.msgs.DeleteForUser(me.ID, msg); err != nil {
		httpx.Internal(c, err)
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
		httpx.Internal(c, err)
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
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// SearchMessages 消息搜索。convId 可选：传了就是会话内搜索，不传是全局搜索。
func (h *ConversationHandler) SearchMessages(c *gin.Context) {
	kw := strings.TrimSpace(c.Query("kw"))
	if n := len([]rune(kw)); n < 1 || n > 50 {
		httpx.Fail(c, http.StatusBadRequest, "关键词需为 1-50 个字符")
		return
	}
	convID := httpx.ParseUint32(c.Query("convId"))
	if convID > 0 && !h.requireMember(c, convID) {
		return
	}
	limit := httpx.ParseUint64Default(c.Query("limit"), 30)
	if limit < 1 || limit > 100 {
		limit = 30
	}
	rows, err := h.msgs.Search(middleware.UserFrom(c).ID, convID, kw, limit)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// Favorites 收藏列表（按收藏时间倒序）。
func (h *ConversationHandler) Favorites(c *gin.Context) {
	limit := httpx.ParseUint64Default(c.Query("limit"), 100)
	rows, err := h.favorites.Favorites(middleware.UserFrom(c).ID, limit)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// ownedMessage 取路径里的消息并校验调用者是该会话成员。
func (h *ConversationHandler) ownedMessage(c *gin.Context) (*model.Message, bool) {
	msgID, ok := httpx.ParseMessageID(c)
	if !ok {
		return nil, false
	}
	msg, err := h.favorites.MessageByID(msgID)
	if err != nil {
		if errors.Is(err, service.ErrMessageNotFound) {
			httpx.Fail(c, http.StatusNotFound, "消息不存在")
		} else {
			httpx.Internal(c, err)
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
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	if !h.requireMember(c, convID) {
		return
	}
	rows, err := h.convs.MembersView(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// ReadCursors 会话各成员当前的已读游标（离线补齐用）。
//
// GET /api/conversations/:id/read-cursors —— 需登录且为会话成员。
// 实时 read 帧只在 MarkRead 生效时广播，客户端重启 / 断线期间错过的 read 帧无法恢复，
// 只能在进入会话时调用本接口拉一次历史游标并合并。
// 响应：{"cursors": {"<userId>": <lastReadMessageId>, ...}}（来自 user_conversations.last_read_message_id）。
func (h *ConversationHandler) ReadCursors(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	if !h.requireMember(c, convID) {
		return
	}
	cursors, err := h.convs.ReadCursors(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"cursors": cursors})
}
