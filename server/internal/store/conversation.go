package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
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

// SetAvatar 设置群头像（空串表示恢复默认头像）。
func (s *ConversationStore) SetAvatar(convID uint, avatar string) error {
	var value any
	if avatar != "" {
		value = avatar
	}
	return s.db.Model(&model.Conversation{}).Where("id = ?", convID).Update("avatar", value).Error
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

// singleExists 查找两人已存在的 type=1 会话（单聊幂等复用）。
func singleExists(db *gorm.DB, a, b uint) (*model.Conversation, error) {
	var c model.Conversation
	err := db.Raw(`
		SELECT c.* FROM conversations c
		JOIN conversation_members m1 ON m1.conversation_id = c.id AND m1.user_id = ?
		JOIN conversation_members m2 ON m2.conversation_id = c.id AND m2.user_id = ?
		WHERE c.type = 1
		LIMIT 1`, a, b).Scan(&c).Error
	if err != nil {
		return nil, err
	}
	if c.ID == 0 {
		return nil, nil
	}
	return &c, nil
}

// directKey 单聊去重键：与创建顺序无关，同一对用户始终得到同一个键。
func directKey(a, b uint) string {
	lo, hi := a, b
	if lo > hi {
		lo, hi = hi, lo
	}
	return fmt.Sprintf("%d:%d", lo, hi)
}

// EnsureSingle 原子地取得或创建单聊，返回该会话以及是否本次新建。
//
// 修复缺陷：原实现「查重 → 建会话 → 加成员 → 初始化收件箱」多步无事务，
// 两个并发请求（双击、两端同时发起）会各自创建一个单聊。现在整个流程包在
// 事务里，并用 direct_key 唯一索引兜底：并发插入时只有一个成功，失败方
// 回滚后重查拿到已建好的会话。
func (s *ConversationStore) EnsureSingle(a, b uint) (*model.Conversation, bool, error) {
	key := directKey(a, b)
	var conv *model.Conversation
	created := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		existing, err := singleExists(tx, a, b)
		if err != nil {
			return err
		}
		if existing != nil {
			conv = existing
			return nil
		}
		c := &model.Conversation{Type: 1, DirectKey: &key}
		if err := tx.Create(c).Error; err != nil {
			return err
		}
		members := []model.ConversationMember{
			{ConversationID: c.ID, UserID: a, Role: "member"},
			{ConversationID: c.ID, UserID: b, Role: "member"},
		}
		if err := tx.Create(&members).Error; err != nil {
			return err
		}
		// 新会话没有历史消息，收件箱行全部为默认值；DoNothing 保证可重试
		inboxes := []model.UserConversation{
			{UserID: a, ConversationID: c.ID},
			{UserID: b, ConversationID: c.ID},
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&inboxes).Error; err != nil {
			return err
		}
		conv = c
		created = true
		return nil
	})
	if err != nil {
		// 唯一键冲突说明另一并发请求已建好会话：重查后直接复用
		if existing, e := singleExists(s.db, a, b); e == nil && existing != nil {
			return existing, false, nil
		}
		return nil, false, err
	}
	return conv, created, nil
}

// ---- 列表组装 ----

type convRow struct {
	ID                uint
	Type              int8
	Name              *string
	Avatar            string
	OwnerID           *uint
	LastMessageID     *uint64
	LastMessageAt     *time.Time
	LastReadMessageID uint64
	UnreadCount       int
	Pinned            bool
	Muted             bool
	Archived          bool
	MuteAll           bool
	MyRole            string
	MentionUnread     bool
	Announcement      *string
	AnnouncementAt    *time.Time
	AnnouncementBy    *uint
	AnnouncementWho   *string
}

// ListFor 用户会话列表：收件箱行 join 会话，再聚合预览 / 成员数 / peer。
func (s *ConversationStore) ListFor(userID uint) ([]model.ConversationView, error) {
	var rows []convRow
	err := s.db.Raw(`
		SELECT c.id, c.type, c.name, COALESCE(c.avatar, '') AS avatar, c.owner_id,
		       uc.last_message_id, uc.last_message_at, uc.last_read_message_id, uc.unread_count,
		       uc.pinned, uc.muted, uc.archived, uc.mention_unread,
		       c.mute_all,
		       COALESCE(cm.role, '') AS my_role,
		       c.announcement, c.announcement_at, c.announcement_by,
		       COALESCE(au.nickname, '') AS announcement_who
		FROM user_conversations uc
		JOIN conversations c ON c.id = uc.conversation_id
		LEFT JOIN conversation_members cm ON cm.conversation_id = c.id AND cm.user_id = uc.user_id
		LEFT JOIN users au ON au.id = c.announcement_by
		WHERE uc.user_id = ?
		ORDER BY uc.pinned DESC, uc.last_message_at DESC`, userID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	convIDs := make([]uint, 0, len(rows))
	rawLastIDs := make([]uint64, 0, len(rows))
	for _, r := range rows {
		convIDs = append(convIDs, r.ID)
		if r.LastMessageID != nil {
			rawLastIDs = append(rawLastIDs, *r.LastMessageID)
		}
	}

	// 「仅自己删除 / 管理员删除」：收件箱指向的最后一条若不可见，回退到仍可见的最近一条，
	// 否则会话列表会继续显示一条聊天记录里已经看不到的消息。
	// 预览内容与删除标记一次查回（正常路径 1 条查询）；只有确实需要回退时，
	// 才对回退后的 id 补一次预览查询——旧实现固定先 deletedLastIDs(UNION) 再 previewMap。
	previews, err := s.previewMap(rawLastIDs, userID)
	if err != nil {
		return nil, err
	}

	fallbackIDs := make([]uint, 0)
	for i := range rows {
		if rows[i].LastMessageID == nil {
			continue
		}
		p, ok := previews[*rows[i].LastMessageID]
		// 预览缺失 = 消息已被物理清理；Deleted = 本人或管理员删除，均需回退。
		if !ok || p.Deleted {
			fallbackIDs = append(fallbackIDs, rows[i].ID)
		}
	}
	fallback, err := s.latestVisibleMap(userID, fallbackIDs)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].LastMessageID == nil {
			continue
		}
		p, ok := previews[*rows[i].LastMessageID]
		if ok && !p.Deleted {
			continue
		}
		f, ok := fallback[rows[i].ID]
		if !ok {
			rows[i].LastMessageID = nil
			rows[i].LastMessageAt = nil
			continue
		}
		id := f.id
		at := f.at
		rows[i].LastMessageID = &id
		rows[i].LastMessageAt = &at
	}

	lastIDs := make([]uint64, 0, len(rows))
	for _, r := range rows {
		if r.LastMessageID != nil {
			lastIDs = append(lastIDs, *r.LastMessageID)
		}
	}
	// 回退后的消息还没有预览内容：只补缺失的 id（无删除时这里是空集）。
	missing := make([]uint64, 0, len(lastIDs))
	for _, id := range lastIDs {
		if _, ok := previews[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		more, err := s.previewMap(missing, userID)
		if err != nil {
			return nil, err
		}
		for id, p := range more {
			previews[id] = p
		}
	}
	// 只取「成员数」和「单聊对方」：
	// 旧实现把用户所有会话的全部成员行 JOIN users 拉回来，只为 len() 求成员数，
	// 20 个 200 人群就是 4000 行/次列表请求。成员摘要由详情面板按需拉取。
	counts, err := s.memberCounts(convIDs)
	if err != nil {
		return nil, err
	}
	singleIDs := make([]uint, 0, len(rows))
	for _, r := range rows {
		if r.Type == 1 {
			singleIDs = append(singleIDs, r.ID)
		}
	}
	peers, err := s.singlePeers(singleIDs, userID)
	if err != nil {
		return nil, err
	}

	out := make([]model.ConversationView, 0, len(rows))
	for _, r := range rows {
		v := model.ConversationView{
			ID:                r.ID,
			Type:              r.Type,
			Name:              r.Name,
			Avatar:            r.Avatar,
			OwnerID:           r.OwnerID,
			LastMessageID:     r.LastMessageID,
			LastMessageAt:     r.LastMessageAt,
			LastReadMessageID: r.LastReadMessageID,
			UnreadCount:       r.UnreadCount,
			Pinned:            r.Pinned,
			Muted:             r.Muted,
			Archived:          r.Archived,
			MuteAll:           r.MuteAll,
			MyRole:            r.MyRole,
			MentionUnread:     r.MentionUnread,
		}
		if r.Announcement != nil {
			v.Announcement = *r.Announcement
		}
		v.AnnouncementAt = r.AnnouncementAt
		if r.AnnouncementWho != nil {
			v.AnnouncementBy = *r.AnnouncementWho
		}
		if r.LastMessageID != nil {
			if p, ok := previews[*r.LastMessageID]; ok {
				content := p.Content
				msgType := p.MsgType
				v.LastMessagePreview = &content
				v.LastMessageType = &msgType
			}
		}
		v.MemberCount = counts[r.ID]
		if r.Type == 1 {
			if p, ok := peers[r.ID]; ok {
				peer := p
				v.Peer = &peer
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// latestVisibleMap 批量取每个会话里该用户仍可见的最近一条消息（排除本人/管理员删除的）。
// 一次 IN 查询 + ROW_NUMBER 替代逐会话 LIMIT 1，避免会话列表的 N+1。
func (s *ConversationStore) latestVisibleMap(userID uint, convIDs []uint) (map[uint]latestVisible, error) {
	out := make(map[uint]latestVisible, len(convIDs))
	if len(convIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		ConversationID uint      `gorm:"column:conversation_id"`
		ID             uint64    `gorm:"column:id"`
		CreatedAt      time.Time `gorm:"column:created_at"`
	}
	err := s.db.Raw(`
		SELECT conversation_id, id, created_at FROM (
			SELECT m.conversation_id, m.id, m.created_at,
			       ROW_NUMBER() OVER (PARTITION BY m.conversation_id ORDER BY m.id DESC) AS rn
			FROM messages m
			LEFT JOIN message_deletions d ON d.message_id = m.id AND d.user_id = ?
			WHERE m.conversation_id IN ? AND d.message_id IS NULL AND m.admin_deleted_at IS NULL
		  AND m.id > COALESCE((SELECT uc.cleared_before_id FROM user_conversations uc
			WHERE uc.user_id = ? AND uc.conversation_id = m.conversation_id), 0)
		) ranked WHERE rn = 1`, userID, convIDs, userID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ConversationID] = latestVisible{id: r.ID, at: r.CreatedAt}
	}
	return out, nil
}

type latestVisible struct {
	id uint64
	at time.Time
}

// previewInfo 列表预览内容 + 删除标记（viewer 私有删除 / 管理员删除）。
type previewInfo struct {
	Content string
	MsgType string
	Deleted bool
}

// previewMap 一次查询取消息预览与删除标记（viewer 维度）。
// 之前固定先跑 deletedLastIDs（UNION）再跑 previewMap；合并后正常路径少一条查询。
func (s *ConversationStore) previewMap(ids []uint64, viewerID uint) (map[uint64]previewInfo, error) {
	out := make(map[uint64]previewInfo, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct {
		ID           uint64 `gorm:"column:id"`
		Content      string `gorm:"column:content"`
		MsgType      string `gorm:"column:msg_type"`
		IsRecalled   bool   `gorm:"column:is_recalled"`
		AdminDeleted bool   `gorm:"column:admin_deleted"`
		SelfDeleted  bool   `gorm:"column:self_deleted"`
	}
	// 列表只需 80 字预览，不必把最长 5000 字的正文整列拉回内存；
	// LEFT JOIN 只在 message_id IN (...) 的结果集上做，索引命中 message_id。
	if err := s.db.Raw(`
		SELECT m.id, LEFT(m.content, 80) AS content, m.msg_type, m.is_recalled,
		       (m.admin_deleted_at IS NOT NULL) AS admin_deleted,
		       (d.message_id IS NOT NULL) AS self_deleted
		FROM messages m
		LEFT JOIN message_deletions d ON d.message_id = m.id AND d.user_id = ?
		WHERE m.id IN ?`, viewerID, ids).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.AdminDeleted || r.SelfDeleted {
			// 不可见的最后一条需要回退；这里只带标记，内容在回退后补查。
			out[r.ID] = previewInfo{Deleted: true}
			continue
		}
		if r.IsRecalled {
			// 不写死中文：文案由前端按当前语言渲染（英文界面刷新后不该冒出中文）。
			// MsgType 用合成的 "recalled"，前端据此显示「消息已撤回」。
			out[r.ID] = previewInfo{Content: "", MsgType: "recalled"}
			continue
		}
		// E2EE 密文：绝不把信封下发到会话列表预览。前端按 msgType=encrypted 显示占位。
		if strings.HasPrefix(r.Content, "enc1.") || strings.HasPrefix(r.Content, "enc2.") {
			out[r.ID] = previewInfo{Content: "", MsgType: "encrypted"}
			continue
		}
		// 图片/语音的 content 是文件地址，直接当预览会把 URL 显示在列表里
		out[r.ID] = previewInfo{Content: r.Content, MsgType: r.MsgType}
	}
	return out, nil
}

// memberCounts convID -> 成员数（一条 GROUP BY，避免物化全部成员行）。
func (s *ConversationStore) memberCounts(convIDs []uint) (map[uint]int, error) {
	out := make(map[uint]int, len(convIDs))
	if len(convIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		ConversationID uint `gorm:"column:conversation_id"`
		N              int  `gorm:"column:n"`
	}
	if err := s.db.Table("conversation_members").
		Select("conversation_id, COUNT(*) AS n").
		Where("conversation_id IN ?", convIDs).
		Group("conversation_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ConversationID] = r.N
	}
	return out, nil
}

// singlePeers convID -> 单聊对方资料（群聊不查，群成员由详情面板按需拉取）。
func (s *ConversationStore) singlePeers(convIDs []uint, userID uint) (map[uint]model.UserBrief, error) {
	out := make(map[uint]model.UserBrief, len(convIDs))
	if len(convIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		ConversationID uint   `gorm:"column:conversation_id"`
		ID             uint   `gorm:"column:id"`
		Username       string `gorm:"column:username"`
		Nickname       string `gorm:"column:nickname"`
		AvatarColor    string `gorm:"column:avatar_color"`
		AvatarThumb    string `gorm:"column:avatar_thumb"`
		Avatar         string `gorm:"column:avatar"`
	}
	if err := s.db.Table("conversation_members cm").
		Select("cm.conversation_id, u.id, u.username, u.nickname, u.avatar_color, u.avatar_thumb, u.avatar").
		Joins("JOIN users u ON u.id = cm.user_id").
		Where("cm.conversation_id IN ? AND cm.user_id <> ?", convIDs, userID).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ConversationID] = model.UserBrief{
			ID: r.ID, Username: r.Username, Nickname: r.Nickname,
			AvatarColor: r.AvatarColor, AvatarThumb: r.AvatarThumb, Avatar: r.Avatar,
		}
	}
	return out, nil
}

// SearchGroups 群名模糊搜索（公开可加入）。
func (s *ConversationStore) SearchGroups(kw string, limit int) ([]model.ConversationView, error) {
	var cs []model.Conversation
	pat := "%" + likeEscape(kw) + "%"
	if err := s.db.Where("type = 2 AND name LIKE ? ESCAPE '!'", pat).Order("id ASC").Limit(limit).Find(&cs).Error; err != nil {
		return nil, err
	}
	// 一次 GROUP BY 拿全部成员数：旧实现是「命中 N 个群就查 N 次 COUNT」，
	// 20 个结果就是 21 次数据库往返
	ids := make([]uint, 0, len(cs))
	for i := range cs {
		ids = append(ids, cs[i].ID)
	}
	counts, err := s.memberCounts(ids)
	if err != nil {
		return nil, err
	}
	out := make([]model.ConversationView, 0, len(cs))
	for i := range cs {
		c := cs[i]
		// 头像也一并下发：搜索结果里直接显示群头像
		out = append(out, model.ConversationView{
			ID: c.ID, Type: c.Type, Name: c.Name, Avatar: c.Avatar,
			OwnerID: c.OwnerID, MemberCount: counts[c.ID],
		})
	}
	return out, nil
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

// MaxGroupMembers 群成员上限（控制 fan-out 写放大）。
const MaxGroupMembers int64 = 200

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
