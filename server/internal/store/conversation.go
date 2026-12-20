package store

import (
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"gorm.io/gorm"
)

// ConversationStore 会话与成员。
type ConversationStore struct{ db *gorm.DB }

func NewConversationStore(db *gorm.DB) *ConversationStore { return &ConversationStore{db: db} }

func (s *ConversationStore) Create(c *model.Conversation) error { return s.db.Create(c).Error }

func (s *ConversationStore) ByID(id uint) (*model.Conversation, error) {
	var c model.Conversation
	err := s.db.First(&c, id).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// MemberOf 某用户在某会话的成员行。
func (s *ConversationStore) MemberOf(convID, userID uint) (*model.ConversationMember, error) {
	var m model.ConversationMember
	err := s.db.Where("conversation_id = ? AND user_id = ?", convID, userID).First(&m).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// SetAvatar 设置群头像（空串表示恢复默认头像）。
func (s *ConversationStore) SetAvatar(convID uint, avatar string) error {
	var value any
	if avatar != "" {
		value = avatar
	}
	return s.db.Model(&model.Conversation{}).Where("id = ?", convID).Update("avatar", value).Error
}

// SetMuteAll 群全员禁言开关。
func (s *ConversationStore) SetMuteAll(convID uint, muted bool) error {
	return s.db.Model(&model.Conversation{}).Where("id = ?", convID).
		Update("mute_all", muted).Error
}

// SetAnnouncement 设置群公告。content 为空表示撤销公告。
// 记录发布人与时间：前端要显示「谁在什么时候发的」。
func (s *ConversationStore) SetAnnouncement(convID, byUserID uint, content string) error {
	if content == "" {
		return s.db.Model(&model.Conversation{}).
			Where("id = ?", convID).
			Updates(map[string]any{
				"announcement":    nil,
				"announcement_at": nil,
				"announcement_by": nil,
			}).Error
	}
	now := time.Now()
	return s.db.Model(&model.Conversation{}).
		Where("id = ?", convID).
		Updates(map[string]any{
			"announcement":    content,
			"announcement_at": now,
			"announcement_by": byUserID,
		}).Error
}

func (s *ConversationStore) Rename(convID uint, name string) error {
	return s.db.Model(&model.Conversation{}).Where("id = ?", convID).Update("name", name).Error
}

// SetOwner 转让群主：conversations.owner_id 与两侧成员 role 必须在同一事务内一起改，
// 否则前端（读 ownerId）与后端（判 members.role）会得出不同结论。
func (s *ConversationStore) SetOwner(convID, newOwnerID, oldOwnerID uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Conversation{}).
			Where("id = ?", convID).
			Update("owner_id", newOwnerID).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.ConversationMember{}).
			Where("conversation_id = ? AND user_id = ?", convID, newOwnerID).
			Update("role", "owner").Error; err != nil {
			return err
		}
		return tx.Model(&model.ConversationMember{}).
			Where("conversation_id = ? AND user_id = ?", convID, oldOwnerID).
			Update("role", "member").Error
	})
}

// CountByType 单聊 / 群聊数量。
func (s *ConversationStore) CountByType() (single, group int64, err error) {
	var rows []struct {
		Type  int
		Total int64
	}
	if err = s.db.Model(&model.Conversation{}).
		Select("type, COUNT(*) AS total").
		Group("type").
		Scan(&rows).Error; err != nil {
		return 0, 0, err
	}
	for _, r := range rows {
		switch r.Type {
		case 1:
			single = r.Total
		case 2:
			group = r.Total
		}
	}
	return single, group, nil
}

// CountForUser 某用户参与的会话数。
func (s *ConversationStore) CountForUser(userID uint) (int64, error) {
	var n int64
	err := s.db.Model(&model.ConversationMember{}).
		Where("user_id = ?", userID).Count(&n).Error
	return n, err
}
