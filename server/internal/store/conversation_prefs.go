package store

import (
	"errors"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Rename 群主改群名。
// SetPrefs 更新「我对这个会话」的个人设置（置顶 / 免打扰）。
//
// 存在 user_conversations 而不是 conversations：这是每人一份的偏好，
// 我置顶不代表别人也置顶。nil 表示该项不修改。
func (s *ConversationStore) SetPrefs(userID, convID uint, pinned, muted, archived *bool) error {
	updates := map[string]any{}
	if pinned != nil {
		updates["pinned"] = *pinned
	}
	if muted != nil {
		updates["muted"] = *muted
	}
	if archived != nil {
		updates["archived"] = *archived
	}
	if len(updates) == 0 {
		return nil
	}
	return s.db.Model(&model.UserConversation{}).
		Where("user_id = ? AND conversation_id = ?", userID, convID).
		Updates(updates).Error
}

// DeleteInbox 从该用户的会话列表移除（不退出群、不删除消息）。
// 之后该会话再来新消息时，UpsertInbox 会重新创建收件箱行。
//
// 收件行上还存着「清空记录水位」（ClearHistory），物理删除会连水位一起丢掉：
// 行没了之后水位子查询退化为 0，用户清空过的历史会整段复活。因此删除前先把
// 水位以下的消息固化成逐条「仅自己删除」标记（历史分页与搜索都按标记过滤）：
// ≤ 水位的清空历史不再复活，> 水位的新消息按设计仍会重新出现。
func (s *ConversationStore) DeleteInbox(userID, convID uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 先锁收件行再读水位：与 ClearHistory（更新同一行）串行化，
		// 避免读到旧水位后行被并发清空，固化出的标记缺一段。
		var uc model.UserConversation
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND conversation_id = ?", userID, convID).
			First(&uc).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if uc.ClearedBeforeID > 0 {
			// created_at 显式带上：开发期 AutoMigrate 建的列没有 DEFAULT CURRENT_TIMESTAMP
			if err := tx.Exec(
				"INSERT IGNORE INTO message_deletions (user_id, message_id, created_at) "+
					"SELECT ?, m.id, ? FROM messages m WHERE m.conversation_id = ? AND m.id <= ?",
				userID, time.Now(), convID, uc.ClearedBeforeID,
			).Error; err != nil {
				return err
			}
		}
		return tx.Where("user_id = ? AND conversation_id = ?", userID, convID).
			Delete(&model.UserConversation{}).Error
	})
}

// ClearHistory 清空该用户在该会话的聊天记录：设置水位并重置预览/未读。
func (s *ConversationStore) ClearHistory(userID, convID uint, upTo uint64) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var uc model.UserConversation
		if err := tx.Where("user_id = ? AND conversation_id = ?", userID, convID).
			First(&uc).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		// 水位只进不退：传更小的 upTo 不能回退已清空的历史。
		cleared := upTo
		if uc.ClearedBeforeID > cleared {
			cleared = uc.ClearedBeforeID
		}
		// 已读游标同样只进不退，避免过期 upTo 把游标拽回去。
		cursor := upTo
		if uc.LastReadMessageID > cursor {
			cursor = uc.LastReadMessageID
		}
		// 清空水位可能高于已读游标：被清空区间 (cursor, cleared] 的消息已不可见，
		// 不能继续计入未读或回填为预览；统计游标取两者较大值。
		if cleared > cursor {
			cursor = cleared
		}
		// 清空后仍有并发新消息（id > cursor）时保留其未读，不能被清零吞掉；
		// 只统计对本人可见（未删除/未管理员删除）且非本人发送的消息。
		var remaining int64
		if err := tx.Model(&model.Message{}).
			Where("conversation_id = ? AND id > ? AND admin_deleted_at IS NULL AND sender_id <> ? "+
				"AND NOT EXISTS (SELECT 1 FROM message_deletions d WHERE d.user_id = ? AND d.message_id = messages.id)",
				convID, cursor, userID, userID).
			Count(&remaining).Error; err != nil {
			return err
		}
		updates := map[string]any{
			"cleared_before_id":    cleared,
			"unread_count":         remaining,
			"mention_unread":       false,
			"last_read_message_id": cursor,
			"last_message_id":      nil,
			"last_message_at":      nil,
		}
		if remaining > 0 {
			// 还有更新消息：回填收件箱预览为最新一条可见消息
			var last struct {
				ID        uint64
				CreatedAt time.Time
			}
			if err := tx.Raw(`
				SELECT m.id, m.created_at FROM messages m
				LEFT JOIN message_deletions d ON d.message_id = m.id AND d.user_id = ?
				WHERE m.conversation_id = ? AND m.id > ? AND d.message_id IS NULL AND m.admin_deleted_at IS NULL
				ORDER BY m.id DESC LIMIT 1`, userID, convID, cursor).Scan(&last).Error; err != nil {
				return err
			}
			if last.ID > 0 {
				updates["last_message_id"] = last.ID
				updates["last_message_at"] = last.CreatedAt
			}
		}
		return tx.Model(&model.UserConversation{}).
			Where("user_id = ? AND conversation_id = ?", userID, convID).
			Updates(updates).Error
	})
}

// LatestMessageID 会话当前最新消息 id（用于清空水位）。
func (s *ConversationStore) LatestMessageID(convID uint) (uint64, error) {
	var id uint64
	err := s.db.Model(&model.Message{}).Where("conversation_id = ?", convID).
		Select("COALESCE(MAX(id), 0)").Scan(&id).Error
	return id, err
}

// LatestVisibleMessage 会话当前最新可见消息的 id 与时间。
// 新成员加入 / 注册自动入群时用它初始化收件箱预览：不做的话列表里会显示
// 「暂无消息」，而打开会话又能看到历史，二者自相矛盾。
// 返回值 time 为零值表示会话暂无可见消息（id 同时为 0），不存在成功却返回
// nil 指针的情况；调用方仅在 id > 0 时才使用该时间。
func (s *ConversationStore) LatestVisibleMessage(convID uint) (uint64, time.Time, error) {
	var row struct {
		ID        uint64
		CreatedAt time.Time
	}
	err := s.db.Model(&model.Message{}).
		Select("id, created_at").
		Where("conversation_id = ? AND admin_deleted_at IS NULL", convID).
		Order("id DESC").
		Limit(1).
		Scan(&row).Error
	if err != nil || row.ID == 0 {
		return 0, time.Time{}, err
	}
	return row.ID, row.CreatedAt, nil
}

// PrefsOf 读取会话的个人设置（置顶 / 免打扰）。
func (s *ConversationStore) PrefsOf(userID, convID uint) (pinned, muted, archived bool, err error) {
	var row struct {
		Pinned   bool
		Muted    bool
		Archived bool
	}
	err = s.db.Model(&model.UserConversation{}).
		Select("pinned, muted, archived").
		Where("user_id = ? AND conversation_id = ?", userID, convID).
		Scan(&row).Error
	return row.Pinned, row.Muted, row.Archived, err
}
