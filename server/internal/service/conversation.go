// Package service 的会话生命周期业务规则：单聊/建群的准入校验、邀请链接有效性、
// 退群的群主约束与收件箱初始化。handler 只做参数解析、状态码映射与通知副作用。
package service

import (
	"errors"
	"strings"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// 会话域哨兵错误（handler 映射 HTTP 状态码）。
var (
	ErrConvSelfChat         = errors.New("不能和自己发起单聊")
	ErrConvUserNotFound     = errors.New("用户不存在")
	ErrConvNotFound         = errors.New("会话不存在")
	ErrConvNotFriend        = errors.New("只能与好友发起单聊")
	ErrConvBlocked          = errors.New("对方已将你拉黑，无法发起会话")
	ErrConvGroupName        = errors.New("群名称需为 1-30 个字符")
	ErrConvInviteNotFound   = errors.New("邀请链接不存在")
	ErrConvInviteExpired    = errors.New("邀请链接已失效")
	ErrConvOwnerCannotLeave = errors.New("群主不能退群，请先转让")
	ErrConvLeaveForbidden   = errors.New("单聊和系统会话不能退出")
)

// convStore 消费方定义的窄接口（由 store.ConversationStore 实现）。
type convStore interface {
	Create(c *model.Conversation) error
	ByID(id uint) (*model.Conversation, error)
	MemberOf(convID, userID uint) (*model.ConversationMember, error)
	AddMembers(rows []model.ConversationMember) error
	RemoveMember(convID, userID uint) error
	EnsureSingle(a, b uint) (*model.Conversation, bool, error)
	LatestVisibleMessage(convID uint) (uint64, time.Time, error)
	InviteByToken(token string) (*model.ConversationInvite, error)
	MemberUserIDs(convID uint) ([]uint, error)
}

type convUserStore interface {
	ByID(id uint) (*model.User, error)
}

type convFriendStore interface {
	PendingBetween(a, b uint, status int8) ([]model.Friend, error)
}

type convBlockStore interface {
	BlockedEither(a, b uint) (bool, error)
}

type convMessageStore interface {
	UpsertInbox(rows []model.UserConversation) error
	RemoveInbox(userID, convID uint) error
}

// ConversationService 会话生命周期业务规则唯一归属。
type ConversationService struct {
	convs    convStore
	users    convUserStore
	friends  convFriendStore
	blocks   convBlockStore // 可为 nil
	messages convMessageStore
}

func NewConversationService(convs convStore, users convUserStore, friends convFriendStore, blocks convBlockStore, messages convMessageStore) *ConversationService {
	return &ConversationService{convs: convs, users: users, friends: friends, blocks: blocks, messages: messages}
}

// CreateSingle 发起（或复用）单聊：双方须为好友且未互相拉黑。
// 返回会话、是否新建、目标用户（供 handler 构造视图）与错误。
func (s *ConversationService) CreateSingle(meID, targetID uint) (*model.Conversation, bool, *model.User, error) {
	if targetID == meID {
		return nil, false, nil, ErrConvSelfChat
	}
	target, err := s.users.ByID(targetID)
	if err != nil {
		return nil, false, nil, err
	}
	if target == nil {
		return nil, false, nil, ErrConvUserNotFound
	}
	friends, err := s.friends.PendingBetween(meID, target.ID, 1)
	if err != nil {
		return nil, false, nil, err
	}
	if len(friends) == 0 {
		return nil, false, nil, ErrConvNotFriend
	}
	// 拉黑即互不打扰：任一方向拉黑都不允许发起（或复用）单聊
	if s.blocks != nil {
		blocked, err := s.blocks.BlockedEither(meID, target.ID)
		if err != nil {
			return nil, false, nil, err
		}
		if blocked {
			return nil, false, nil, ErrConvBlocked
		}
	}
	// 查重、建会话、加成员、初始化收件箱在同一事务内完成（由 store 保证）；
	// direct_key 唯一索引兜底并发双击/两端同时发起，只会留下一个单聊。
	conv, created, err := s.convs.EnsureSingle(meID, target.ID)
	if err != nil {
		return nil, false, nil, err
	}
	return conv, created, target, nil
}

// CreateGroup 建群（创建者为群主，校验群名 1-30 字符）。
func (s *ConversationService) CreateGroup(meID uint, rawName string) (*model.Conversation, error) {
	name := strings.TrimSpace(rawName)
	if n := len([]rune(name)); n < 1 || n > 30 {
		return nil, ErrConvGroupName
	}
	conv := &model.Conversation{Type: 2, Name: &name, OwnerID: &meID}
	if err := s.convs.Create(conv); err != nil {
		return nil, err
	}
	if err := s.convs.AddMembers([]model.ConversationMember{
		{ConversationID: conv.ID, UserID: meID, Role: "owner"},
	}); err != nil {
		return nil, err
	}
	if err := s.InitInboxes(conv.ID, meID); err != nil {
		return nil, err
	}
	return conv, nil
}

// ValidateInvite 校验邀请 token 长度、存在性、过期与撤销状态。
func (s *ConversationService) ValidateInvite(token string) (*model.ConversationInvite, error) {
	if len(token) != 32 {
		return nil, ErrConvInviteNotFound
	}
	inv, err := s.convs.InviteByToken(token)
	if err != nil {
		return nil, err
	}
	if inv == nil {
		return nil, ErrConvInviteNotFound
	}
	if !inv.Valid() {
		return nil, ErrConvInviteExpired
	}
	return inv, nil
}

// Leave 退群（群主须先转让；仅群聊可退出），返回退群后的剩余成员 ID 供 handler 广播。
func (s *ConversationService) Leave(convID, meID uint) ([]uint, error) {
	conv, err := s.convs.ByID(convID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, ErrConvNotFound
	}
	// 先校验成员身份：非成员统一返回 ErrConvNotFound，避免用错误文案区分
	// 「会话不存在」与「单聊/系统会话不能退」，从而枚举会话存在性与类型。
	m, err := s.convs.MemberOf(convID, meID)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, ErrConvNotFound
	}
	if conv.Type != 2 {
		// 单聊退出会留下唯一键被占用的残余会话，导致这对用户永久无法再发起单聊；
		// 系统会话退出会收不到公告。两者都不允许主动退出。
		return nil, ErrConvLeaveForbidden
	}
	if m.Role == "owner" {
		return nil, ErrConvOwnerCannotLeave
	}
	if err := s.LeaveCleanup(convID, meID); err != nil {
		return nil, err
	}
	ids, err := s.convs.MemberUserIDs(convID)
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// InitInboxes 初始化收件箱行（无历史未读）。
//
// 新成员加入时同步当前最新一条消息作为预览，并把 last_read 推到最新：
// 只插入空行会让会话列表显示「暂无消息」，而点进去又能看到历史消息。
// unread 仍为 0（不追溯加入前的历史未读）。
func (s *ConversationService) InitInboxes(convID uint, userIDs ...uint) error {
	latestID, latestAt, err := s.convs.LatestVisibleMessage(convID)
	if err != nil {
		return err
	}
	rows := make([]model.UserConversation, 0, len(userIDs))
	for _, uid := range userIDs {
		row := model.UserConversation{UserID: uid, ConversationID: convID}
		if latestID > 0 {
			row.LastMessageID = &latestID
			at := latestAt
			row.LastMessageAt = &at
			row.LastReadMessageID = latestID
		}
		rows = append(rows, row)
	}
	return s.messages.UpsertInbox(rows)
}

// convMemberInboxRemover 由 store.ConversationStore 实现：成员与收件箱同事务移除。
type convMemberInboxRemover interface {
	RemoveMemberWithInbox(convID, userID uint) error
}

// LeaveCleanup 移除成员与其收件箱行。
func (s *ConversationService) LeaveCleanup(convID, userID uint) error {
	if r, ok := s.convs.(convMemberInboxRemover); ok {
		return r.RemoveMemberWithInbox(convID, userID)
	}
	if err := s.convs.RemoveMember(convID, userID); err != nil {
		return err
	}
	return s.messages.RemoveInbox(userID, convID)
}
