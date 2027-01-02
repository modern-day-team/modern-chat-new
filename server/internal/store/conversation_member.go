package store

import (
	"errors"
	"strconv"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AddMembers 批量插入成员（调用方先做重复校验）。
func (s *ConversationStore) AddMembers(rows []model.ConversationMember) error {
	if len(rows) == 0 {
		return nil
	}
	return s.db.Create(&rows).Error
}

// CountMembers 成员数。
func (s *ConversationStore) CountMembers(convID uint) (int64, error) {
	var n int64
	err := s.db.Model(&model.ConversationMember{}).Where("conversation_id = ?", convID).Count(&n).Error
	return n, err
}

// ErrGroupFull 群成员已达上限。
var ErrGroupFull = errors.New("group is full")

// JoinGroup 原子入群：锁会话行 → 数成员 → 插入成员行，全程在同一事务内。
// 修复缺陷：原实现先 CountMembers 再 AddMembers，两步之间没有互斥，
// 并发入群可让成员数突破 200 上限；这里用 SELECT ... FOR UPDATE 把「判容量」
// 与「写入」串行化到同一会话行上。
func (s *ConversationStore) JoinGroup(convID, userID uint, maxMembers int64) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var conv model.Conversation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&conv, convID).Error; err != nil {
			return err
		}
		var n int64
		if err := tx.Model(&model.ConversationMember{}).
			Where("conversation_id = ?", convID).Count(&n).Error; err != nil {
			return err
		}
		if n >= maxMembers {
			return ErrGroupFull
		}
		return tx.Create(&model.ConversationMember{
			ConversationID: convID, UserID: userID, Role: "member",
		}).Error
	})
}

// InviteMembers 批量拉人入群。与 JoinGroup 共用同一把会话行锁，
// 保证「数成员 → 判容量 → 写成员」在并发邀请/入群下不会突破上限。
// 已在群中的人会被忽略（幂等）；返回本次实际新增的用户 id。
func (s *ConversationStore) InviteMembers(convID uint, userIDs []uint, maxMembers int64) ([]uint, error) {
	var added []uint
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var conv model.Conversation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&conv, convID).Error; err != nil {
			return err
		}
		var existing []uint
		if err := tx.Model(&model.ConversationMember{}).
			Where("conversation_id = ? AND user_id IN ?", convID, userIDs).
			Pluck("user_id", &existing).Error; err != nil {
			return err
		}
		seen := make(map[uint]bool, len(existing))
		for _, id := range existing {
			seen[id] = true
		}
		pending := make([]uint, 0, len(userIDs))
		for _, id := range userIDs {
			if !seen[id] {
				pending = append(pending, id)
			}
		}
		if len(pending) == 0 {
			return nil
		}

		var n int64
		if err := tx.Model(&model.ConversationMember{}).
			Where("conversation_id = ?", convID).Count(&n).Error; err != nil {
			return err
		}
		// 整批放不下就整体拒绝，避免「邀请 5 人只进来 2 个」这种难以解释的部分成功
		if n+int64(len(pending)) > maxMembers {
			return ErrGroupFull
		}

		rows := make([]model.ConversationMember, 0, len(pending))
		for _, id := range pending {
			rows = append(rows, model.ConversationMember{
				ConversationID: convID, UserID: id, Role: "member",
			})
		}
		if err := tx.Create(&rows).Error; err != nil {
			return err
		}
		added = pending
		return nil
	})
	return added, err
}

// SetMemberRole 设置成员角色（owner 转让走 SetOwner；这里用于 admin/member）。
func (s *ConversationStore) SetMemberRole(convID, userID uint, role string) error {
	return s.db.Model(&model.ConversationMember{}).
		Where("conversation_id = ? AND user_id = ?", convID, userID).
		Update("role", role).Error
}

// SetMute 设置/解除禁言。until=nil 表示解除。
func (s *ConversationStore) SetMute(convID, userID uint, until *time.Time) error {
	return s.db.Model(&model.ConversationMember{}).
		Where("conversation_id = ? AND user_id = ?", convID, userID).
		Update("mute_until", until).Error
}

// RemoveMember 踢人 / 退群时删除成员行。
func (s *ConversationStore) RemoveMember(convID, userID uint) error {
	return s.db.Where("conversation_id = ? AND user_id = ?", convID, userID).
		Delete(&model.ConversationMember{}).Error
}

// RemoveMemberWithInbox 在同一事务里移除成员行与收件箱行，避免中途失败留下
// 「已不是成员但收件箱仍存在」或相反的永久不一致。
func (s *ConversationStore) RemoveMemberWithInbox(convID, userID uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("conversation_id = ? AND user_id = ?", convID, userID).
			Delete(&model.ConversationMember{}).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ? AND conversation_id = ?", userID, convID).
			Delete(&model.UserConversation{}).Error
	})
}

// OtherMemberID 单聊里除指定用户外的另一方 id（拉黑拦截用）。
func (s *ConversationStore) OtherMemberID(convID, userID uint) (uint, error) {
	var id uint
	err := s.db.Model(&model.ConversationMember{}).
		Where("conversation_id = ? AND user_id <> ?", convID, userID).
		Limit(1).
		Pluck("user_id", &id).Error
	return id, err
}

// MemberUserIDs 全部成员 id（fan-out 用）。
func (s *ConversationStore) MemberUserIDs(convID uint) ([]uint, error) {
	var ids []uint
	err := s.db.Model(&model.ConversationMember{}).
		Where("conversation_id = ?", convID).
		Pluck("user_id", &ids).Error
	return ids, err
}

// ConvIDsOfUser 用户所在的全部会话 id。
func (s *ConversationStore) ConvIDsOfUser(userID uint) ([]uint, error) {
	var ids []uint
	err := s.db.Model(&model.ConversationMember{}).
		Where("user_id = ?", userID).
		Pluck("conversation_id", &ids).Error
	return ids, err
}

// MemberIDsOfConvs 一组会话的全部成员（去重）。
func (s *ConversationStore) MemberIDsOfConvs(convIDs []uint) ([]uint, error) {
	var ids []uint
	if len(convIDs) == 0 {
		return ids, nil
	}
	err := s.db.Model(&model.ConversationMember{}).
		Where("conversation_id IN ?", convIDs).
		Distinct().
		Pluck("user_id", &ids).Error
	return ids, err
}

// MembersView 成员列表（含用户摘要）。
func (s *ConversationStore) MembersView(convID uint) ([]model.MemberView, error) {
	var rows []struct {
		UserID      uint       `gorm:"column:user_id"`
		Role        string     `gorm:"column:role"`
		MutedUntil  *time.Time `gorm:"column:mute_until"`
		JoinedAt    time.Time  `gorm:"column:joined_at"`
		ID          uint       `gorm:"column:id"`
		Username    string     `gorm:"column:username"`
		Nickname    string     `gorm:"column:nickname"`
		AvatarColor string     `gorm:"column:avatar_color"`
		AvatarThumb string     `gorm:"column:avatar_thumb"`
		Avatar      string     `gorm:"column:avatar"`
	}
	err := s.db.Table("conversation_members cm").
		Select("cm.user_id, cm.role, cm.mute_until, cm.joined_at, u.id, u.username, u.nickname, u.avatar_color, u.avatar_thumb, u.avatar").
		Joins("JOIN users u ON u.id = cm.user_id").
		Where("cm.conversation_id = ?", convID).
		Order("cm.id ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]model.MemberView, 0, len(rows))
	for _, r := range rows {
		out = append(out, model.MemberView{
			UserID:     r.UserID,
			Role:       r.Role,
			JoinedAt:   r.JoinedAt,
			MutedUntil: r.MutedUntil,
			User: model.UserBrief{
				ID:          r.ID,
				Username:    r.Username,
				Nickname:    r.Nickname,
				AvatarColor: r.AvatarColor,
				AvatarThumb: r.AvatarThumb,
				Avatar:      r.Avatar,
			},
		})
	}
	return out, nil
}

// AddMembersIgnoreDuplicate 批量加成员，已存在则跳过（公告把全站用户拉进系统会话时需要）。
func (s *ConversationStore) AddMembersIgnoreDuplicate(rows []model.ConversationMember) error {
	return addMembersIgnoreDuplicate(s.db, rows)
}

func addMembersIgnoreDuplicate(db *gorm.DB, rows []model.ConversationMember) error {
	if len(rows) == 0 {
		return nil
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

// MaxGroupMembers 群成员上限（控制 fan-out 写放大）。
const MaxGroupMembers int64 = 200

// memberWithConvRow 是「成员行 + 会话热路径字段」的平面行。
//
// 会话侧只取上行校验真正用到的列（类型 / 群名 / 全员禁言 / 群主 / E2EE）：
// avatar 与 announcement 不在其中——公告是使用者每次发消息都要跟着传输的无用载荷。
// 字段都显式标 column，避免依赖命名策略把 E2EE 之类缩写猜错。
type memberWithConvRow struct {
	ID                uint       `gorm:"column:id"`
	ConversationID    uint       `gorm:"column:conversation_id"`
	UserID            uint       `gorm:"column:user_id"`
	Role              string     `gorm:"column:role"`
	MuteUntil         *time.Time `gorm:"column:mute_until"`
	LastReadMessageID uint64     `gorm:"column:last_read_message_id"`
	JoinedAt          time.Time  `gorm:"column:joined_at"`

	ConvType    int8    `gorm:"column:conv_type"`
	ConvName    *string `gorm:"column:conv_name"`
	ConvMuteAll bool    `gorm:"column:conv_mute_all"`
	ConvOwnerID *uint   `gorm:"column:conv_owner_id"`
	ConvE2EE    bool    `gorm:"column:conv_e2ee_enabled"`
}

// MemberWithConversation 一次查询取回「成员行 + 会话校验字段」。
//
// 上行帧（chat / edit / delivered）都必须先判成员再判会话属性（是否系统会话 /
// 全员禁言 / 是否单聊），分成 MemberOf + ByID 就是两次数据库往返。发消息是全站
// 最热的写路径，delivered 更是逐消息逐读者触发，每次多一次往返纯属浪费。
// 这里用一次 INNER JOIN 把两次点查合成一次；成员行不存在（含会话不存在）时
// 两个返回值都是 nil，语义与原两次查询完全一致。
func (s *ConversationStore) MemberWithConversation(convID, userID uint) (*model.ConversationMember, *model.Conversation, error) {
	if convID == 0 || userID == 0 {
		return nil, nil, nil
	}
	var row memberWithConvRow
	err := s.db.Raw(`
		SELECT m.id, m.conversation_id, m.user_id, m.role, m.mute_until,
		       m.last_read_message_id, m.joined_at,
		       c.type AS conv_type, c.name AS conv_name, c.mute_all AS conv_mute_all,
		       c.owner_id AS conv_owner_id, c.e2ee_enabled AS conv_e2ee_enabled
		FROM conversation_members m
		JOIN conversations c ON c.id = m.conversation_id
		WHERE m.conversation_id = ? AND m.user_id = ?
		LIMIT 1`, convID, userID).Scan(&row).Error
	if err != nil {
		return nil, nil, err
	}
	if row.ID == 0 {
		return nil, nil, nil
	}
	member := &model.ConversationMember{
		ID:                row.ID,
		ConversationID:    row.ConversationID,
		UserID:            row.UserID,
		Role:              row.Role,
		MuteUntil:         row.MuteUntil,
		LastReadMessageID: row.LastReadMessageID,
		JoinedAt:          row.JoinedAt,
	}
	// 只回填定位字段：调用方只能读这些属性做判定，不能拿它 Save 落库。
	conv := &model.Conversation{
		ID:          row.ConversationID,
		Type:        row.ConvType,
		Name:        row.ConvName,
		MuteAll:     row.ConvMuteAll,
		OwnerID:     row.ConvOwnerID,
		E2EEEnabled: row.ConvE2EE,
	}
	return member, conv, nil
}

// ReadCursors 返回会话各成员当前的已读游标（key 为用户 ID 字符串，value 为已读到的最大消息 ID）。
// 游标存在 user_conversations.last_read_message_id（每人一行，由 MarkRead 只进不退地维护）；
// 还没有收件箱行的成员不出现在结果里（按 0 处理）。客户端离线补齐「已读 / 已发送」用。
func (s *ConversationStore) ReadCursors(convID uint) (map[string]uint64, error) {
	var rows []struct {
		UserID uint   `gorm:"column:user_id"`
		Cursor uint64 `gorm:"column:cursor"`
	}
	err := s.db.Model(&model.UserConversation{}).
		Select("user_id, COALESCE(last_read_message_id, 0) AS cursor").
		Where("conversation_id = ?", convID).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[string]uint64, len(rows))
	for _, r := range rows {
		out[strconv.FormatUint(uint64(r.UserID), 10)] = r.Cursor
	}
	return out, nil
}

// CanBypassMuteAll 全员禁言豁免判定。
// 普通群：群主 / 管理员（conversation_members.role）；
// 公共聊天室没有真实群主，权限按系统角色划分（users.role：owner=站长 / admin=管理员）。
func (s *ConversationStore) CanBypassMuteAll(conv *model.Conversation, member *model.ConversationMember) bool {
	if member != nil && (member.Role == "owner" || member.Role == "admin") {
		return true
	}
	if !IsPublicGroup(conv) || member == nil {
		return false
	}
	var role string
	if err := s.db.Model(&model.User{}).Where("id = ?", member.UserID).Pluck("role", &role).Error; err != nil {
		return false
	}
	return role == "owner" || role == "admin"
}
