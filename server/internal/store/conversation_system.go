package store

import (
	"errors"
	"fmt"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"gorm.io/gorm"
)

// systemConvType 系统通知会话（单聊=1 群聊=2）。
const systemConvType = 3

// ensureSystemConversation 取系统通知会话，不存在则创建。
func ensureSystemConversation(db *gorm.DB, name string) (*model.Conversation, error) {
	var c model.Conversation
	err := db.Where("type = ?", systemConvType).Order("id ASC").First(&c).Error
	if err == nil {
		return &c, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	c = model.Conversation{Type: systemConvType, Name: &name}
	if err := db.Create(&c).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// ErrNoUsers 全站公告时库里一个用户都没有。
var ErrNoUsers = errors.New("no users")

// Announce 全站公告：在单个事务内完成「取/建系统会话 → 补齐成员 → 写消息 →
// 推进全员收件箱 → 未读 +1」。
//
// 修复缺陷：原实现是 5 次独立写入，中途失败会留下「消息已入库但成员/收件箱没更新」
// 的永久不一致；未读 +1 失败还只打日志继续广播，前端未读数与库内状态对不上。
// 事务化后任一步失败整体回滚，调用方不再广播。
func (s *ConversationStore) Announce(adminID uint, content string) (*model.Conversation, *model.Message, []uint, error) {
	var (
		conv    *model.Conversation
		msg     *model.Message
		userIDs []uint
	)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.User{}).Order("id ASC").Pluck("id", &userIDs).Error; err != nil {
			return err
		}
		if len(userIDs) == 0 {
			return ErrNoUsers
		}
		c, err := ensureSystemConversation(tx, "系统通知")
		if err != nil {
			return err
		}
		conv = c
		members := make([]model.ConversationMember, 0, len(userIDs))
		for _, uid := range userIDs {
			members = append(members, model.ConversationMember{
				ConversationID: c.ID,
				UserID:         uid,
				Role:           "member",
			})
		}
		if err := addMembersIgnoreDuplicate(tx, members); err != nil {
			return err
		}
		m := &model.Message{
			ConversationID: c.ID,
			SenderID:       adminID,
			ClientMsgID:    fmt.Sprintf("ann-%d-%d", time.Now().UnixNano(), adminID),
			MsgType:        "text",
			Content:        content,
		}
		if err := tx.Create(m).Error; err != nil {
			return err
		}
		msg = m
		msgID := uint64(m.ID)
		rows := make([]model.UserConversation, 0, len(userIDs))
		for _, uid := range userIDs {
			unread := 0
			if uid != adminID {
				unread = 1
			}
			rows = append(rows, model.UserConversation{
				UserID:         uid,
				ConversationID: c.ID,
				LastMessageID:  &msgID,
				LastMessageAt:  &m.CreatedAt,
				UnreadCount:    unread,
			})
		}
		return upsertInboxWithUnread(tx, rows, adminID)
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return conv, msg, userIDs, nil
}

// DefaultGroupName 初始公开群名称：所有人都可以加入。
const DefaultGroupName = "公共聊天室"

// IsPublicGroup 公共聊天室：唯一识别标志是「群聊 + 名字等于默认公开群」。
// 之所以不看 owner_id：历史数据里公开群可能被写入了 owner_id（线上即如此），
// 而普通群在群主退出后 owner_id 会变成 NULL，两种情况都会误判，故只认名字。
// 名字与 EnsureDefaultGroup 的查找条件一致，用户自建群撞名同样是既有隐患。
func IsPublicGroup(c *model.Conversation) bool {
	if c == nil || c.Type != 2 {
		return false
	}
	return c.Name != nil && *c.Name == DefaultGroupName
}

// EnsureDefaultGroup 取初始公开群（type=2、无群主），不存在则创建。
// created=true 表示本次新建，调用方据此决定是否把现有用户批量加入。
// 不设置 owner：任何成员都能自由退群，也不会出现「群主退不了」的例外。
func (s *ConversationStore) EnsureDefaultGroup() (*model.Conversation, bool, error) {
	var c model.Conversation
	err := s.db.Where("type = 2 AND name = ?", DefaultGroupName).Order("id ASC").First(&c).Error
	if err == nil {
		return &c, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	name := DefaultGroupName
	c = model.Conversation{Type: 2, Name: &name}
	if err := s.db.Create(&c).Error; err != nil {
		return nil, false, err
	}
	return &c, true, nil
}

// BootstrapDefaultGroup 启动时创建初始公开群，并把现有用户批量加入。
// 只在「首次创建」时批量加入：用户之后主动退群，不会被下次启动重新拉回。
func BootstrapDefaultGroup(db *gorm.DB) error {
	convs := NewConversationStore(db)
	users := NewUserStore(db)
	msgs := NewMessageStore(db)

	conv, created, err := convs.EnsureDefaultGroup()
	if err != nil {
		return err
	}
	if !created {
		return nil
	}
	ids, err := users.AllIDs()
	if err != nil {
		return err
	}
	// 初始群同样受成员上限约束，超出部分仍可后续手动加入（若已满则需等空位）。
	if int64(len(ids)) > MaxGroupMembers {
		ids = ids[:MaxGroupMembers]
	}
	if len(ids) == 0 {
		return nil
	}
	members := make([]model.ConversationMember, 0, len(ids))
	inbox := make([]model.UserConversation, 0, len(ids))
	for _, id := range ids {
		members = append(members, model.ConversationMember{
			ConversationID: conv.ID, UserID: id, Role: "member",
		})
		inbox = append(inbox, model.UserConversation{UserID: id, ConversationID: conv.ID})
	}
	if err := convs.AddMembersIgnoreDuplicate(members); err != nil {
		return err
	}
	return msgs.UpsertInbox(inbox)
}
