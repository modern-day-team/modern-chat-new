package store

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"gorm.io/gorm"
)

// CreateInvite 生成群邀请链接。expiresAt=nil 表示永久有效。
func (s *ConversationStore) CreateInvite(convID, by uint, expiresAt *time.Time) (*model.ConversationInvite, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	inv := &model.ConversationInvite{
		Token:          hex.EncodeToString(b),
		ConversationID: convID,
		CreatedBy:      by,
		ExpiresAt:      expiresAt,
	}
	if err := s.db.Create(inv).Error; err != nil {
		return nil, err
	}
	return inv, nil
}

// RevokeInvite 作废邀请链接（只标记 revoked，不物理删除，保留审计线索）。
func (s *ConversationStore) RevokeInvite(convID uint, token string) (bool, error) {
	res := s.db.Model(&model.ConversationInvite{}).
		Where("token = ? AND conversation_id = ? AND revoked = ?", token, convID, false).
		Update("revoked", true)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// InviteByToken 按 token 查邀请链接（不存在返回 nil,nil）。
func (s *ConversationStore) InviteByToken(token string) (*model.ConversationInvite, error) {
	var inv model.ConversationInvite
	err := s.db.Where("token = ?", token).First(&inv).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &inv, nil
}
