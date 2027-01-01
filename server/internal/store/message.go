package store

import (
	"errors"
	"sort"
	"strings"
	"time"

	"log/slog"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// ErrDuplicateMessage 表示唯一键冲突：同一 client_msg_id 已被并发请求写入。
// 调用方应回查原消息并回放，而不是给用户报“发送失败”。
var ErrDuplicateMessage = errors.New("duplicate client message")

// ErrMessageGone 消息已撤回或被管理员删除，不能再编辑/回应。
var ErrMessageGone = errors.New("message recalled or deleted")

// MessageStore 消息与收件箱。
type MessageStore struct{ db *gorm.DB }

func NewMessageStore(db *gorm.DB) *MessageStore { return &MessageStore{db: db} }

func (s *MessageStore) Create(m *model.Message) error { return s.db.Create(m).Error }

func (s *MessageStore) ByID(id uint) (*model.Message, error) {
	var m model.Message
	err := s.db.First(&m, id).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// ByIDs 批量按主键取消息，供 outbox 批量分发使用。
// 返回 id → 消息指针；不存在的 id 不出现在结果里（可能已被物理清理）。
// 单条 IN 查询替代每个事件一次 First：一批 50 条消息从 50 次往返降为 1 次。
func (s *MessageStore) ByIDs(ids []uint64) (map[uint64]*model.Message, error) {
	out := make(map[uint64]*model.Message, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	// 去重：同一消息理论上只有一个 outbox 事件，但防御重复 id 造成无谓的 IN 膨胀。
	uniq := make([]uint, 0, len(ids))
	seen := make(map[uint64]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniq = append(uniq, uint(id))
	}
	var rows []model.Message
	if err := s.db.Where("id IN ?", uniq).Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		out[uint64(rows[i].ID)] = &rows[i]
	}
	return out, nil
}

// ByIDMeta 只取定位与状态列（不含 TEXT 正文），供 WS 上行的归属校验用：
// read / delivered / reaction / recall 只需要 id、会话、发送者、撤回态与时间，
// 每帧全行拉正文是纯读放大（read/delivered 是逐消息逐读者的最高频路径）。
// 需要正文或要写 Content 的路径（edit / 幂等回放）仍用 ByID。
func (s *MessageStore) ByIDMeta(id uint) (*model.Message, error) {
	var m model.Message
	err := s.db.Select("id", "conversation_id", "sender_id", "msg_type", "is_recalled", "admin_deleted_at", "created_at").
		First(&m, id).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// ByClientMsg 幂等回查。
func (s *MessageStore) ByClientMsg(convID uint, clientMsgID string) (*model.Message, error) {
	var m model.Message
	err := s.db.Where("conversation_id = ? AND client_msg_id = ?", convID, clientMsgID).First(&m).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// AfterID 增量补齐：返回 id > afterID 的消息（升序），用于离线期间按游标补齐。
func (s *MessageStore) AfterID(convID, viewerID uint, afterID uint64, limit int) ([]model.Message, bool, error) {
	var rows []model.Message
	if err := s.db.Where(
		"conversation_id = ? AND id > ? AND admin_deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM message_deletions d WHERE d.user_id = ? AND d.message_id = messages.id) AND messages.id > COALESCE((SELECT cleared_before_id FROM user_conversations WHERE user_id = ? AND conversation_id = ?), 0)",
		convID, afterID, viewerID, viewerID, convID,
	).Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, false, err
	}
	hasMore := false
	if len(rows) > limit {
		rows = rows[:limit]
		hasMore = true
	}
	// 与首屏分页保持一致：补齐的消息同样要带引用摘要，否则断线重连后
	// 增量消息里的引用块会渲染成空白，直到刷新才恢复。
	if err := s.AttachReply(rows); err != nil {
		return nil, false, err
	}
	return rows, hasMore, nil
}

// PageBefore 游标分页：按 id 降序，beforeID=0 表示从最新开始。返回 (页, 是否还有更早)。
// viewerID 的「仅自己删除」记录会被排除，避免分页里再次出现被删消息。
func (s *MessageStore) PageBefore(convID, viewerID uint, beforeID uint64, limit int) ([]model.Message, bool, error) {
	q := s.db.Where(
		"conversation_id = ? AND admin_deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM message_deletions d WHERE d.user_id = ? AND d.message_id = messages.id) AND messages.id > COALESCE((SELECT cleared_before_id FROM user_conversations WHERE user_id = ? AND conversation_id = ?), 0)",
		convID, viewerID, viewerID, convID,
	)
	if beforeID > 0 {
		q = q.Where("id < ?", beforeID)
	}
	var rows []model.Message
	if err := q.Order("id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, false, err
	}
	hasMore := false
	if len(rows) > limit {
		rows = rows[:limit]
		hasMore = true
	}
	// 引用摘要在查询层统一装配，前端拿到就能直接渲染引用块
	if err := s.AttachReply(rows); err != nil {
		return nil, false, err
	}
	return rows, hasMore, nil
}

// maxReplyBriefCipherBytes 引用摘要里允许原样携带的密文长度上限（16KB）。
// 正常 E2EE 文本消息远小于该值；设置上限是为了防止异常超长密文被大量引用时，
// 引用摘要随引用数线性放大列表分页与 WS/outbox 推送的载荷。超过上限时返回空串，
// 客户端会回落到本地同一条消息的明文（通常就在当前会话里）或占位文案。
const maxReplyBriefCipherBytes = 16 * 1024

// replyBriefContent 生成引用块的展示摘要：
//   - 已撤回 / 管理员删除：空串（前端渲染成「引用内容已撤回」）；
//   - E2EE 密文（enc1./enc2.）：必须原样返回，不能截断——截断后的密文永远解不开，
//     客户端引用块会一直显示「无法解密」，必须让客户端拿到完整信封自行解密；
//     超过 maxReplyBriefCipherBytes 的异常超长密文返回空串，避免载荷随引用数放大；
//   - 普通文本：截断到 60 字 + 省略号，避免撑破气泡。
func replyBriefContent(content string, recalled bool) string {
	if recalled {
		return ""
	}
	if strings.HasPrefix(content, "enc1.") || strings.HasPrefix(content, "enc2.") {
		if len(content) > maxReplyBriefCipherBytes {
			return ""
		}
		return content
	}
	if r := []rune(content); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return content
}

// AttachReply 为一批消息装配引用摘要。
//
// 批量查而不是逐条查：消息列表一次 30-50 条，N+1 会让翻页变慢。
// 被引用消息若已撤回，摘要里直接标记，前端渲染成「引用内容已撤回」。
func (s *MessageStore) AttachReply(rows []model.Message) error {
	ids := make([]uint64, 0, len(rows))
	for _, m := range rows {
		if m.ReplyToID != nil {
			ids = append(ids, *m.ReplyToID)
		}
	}
	if len(ids) == 0 {
		return nil
	}

	var targets []struct {
		ID             uint64
		SenderID       uint
		MsgType        string
		Content        string
		IsRecalled     bool
		AdminDeletedAt *time.Time
		Nickname       string
	}
	if err := s.db.Table("messages AS m").
		Select("m.id, m.sender_id, m.msg_type, m.content, m.is_recalled, m.admin_deleted_at, COALESCE(u.nickname, '') AS nickname").
		Joins("LEFT JOIN users u ON u.id = m.sender_id").
		Where("m.id IN ?", ids).
		Scan(&targets).Error; err != nil {
		return err
	}

	briefs := make(map[uint64]model.ReplyBrief, len(targets))
	for _, t := range targets {
		content := replyBriefContent(t.Content, t.IsRecalled || t.AdminDeletedAt != nil)
		briefs[t.ID] = model.ReplyBrief{
			ID:             t.ID,
			SenderID:       t.SenderID,
			SenderNickname: t.Nickname,
			MsgType:        t.MsgType,
			Content:        content,
			IsRecalled:     t.IsRecalled,
		}
	}
	for i := range rows {
		if rows[i].ReplyToID == nil {
			continue
		}
		if b, ok := briefs[*rows[i].ReplyToID]; ok {
			brief := b
			rows[i].ReplyTo = &brief
		}
	}
	return nil
}

// markMention 把这些用户的收件箱标记为「有未读 @我」。
// 免打扰的会话也靠它显示「有人@我」，所以不能只靠未读数。
func markMention(db *gorm.DB, convID uint, userIDs []uint) error {
	if len(userIDs) == 0 {
		return nil
	}
	return db.Model(&model.UserConversation{}).
		Where("conversation_id = ? AND user_id IN ?", convID, userIDs).
		UpdateColumn("mention_unread", true).Error
}

// RecallWithUnreadAdjust 在同一事务内完成撤回标记与未读回退。
// 原实现两步分开执行，第二步失败只记日志，撤回仍广播，重复撤回又因条件不成立
// 不再补账，最终留下永久不一致的未读数。
func (s *MessageStore) RecallWithUnreadAdjust(id uint, convID, senderID uint, msgID uint64) (bool, time.Time, error) {
	var changed bool
	var at time.Time
	err := s.db.Transaction(func(tx *gorm.DB) error {
		at = time.Now()
		res := tx.Model(&model.Message{}).
			Where("id = ? AND is_recalled = ?", id, false).
			Updates(map[string]any{"is_recalled": true, "recalled_at": at})
		if res.Error != nil {
			return res.Error
		}
		changed = res.RowsAffected > 0
		if !changed {
			return nil
		}
		return tx.Model(&model.UserConversation{}).
			Where("conversation_id = ? AND user_id <> ? AND unread_count > 0 AND last_read_message_id < ? "+
				"AND NOT EXISTS (SELECT 1 FROM message_deletions d WHERE d.message_id = ? AND d.user_id = user_conversations.user_id)",
				convID, senderID, msgID, msgID).
			UpdateColumn("unread_count", gorm.Expr("GREATEST(unread_count - 1, 0)")).Error
	})
	return changed, at, err
}

// CreateWithInbox 在一个事务里完成「写消息 + 全员收件箱 last/时间推进 +
// 未读 +1 + @ 标记 + 可选 outbox 事件」。任一步失败整体回滚，调用方不再广播——
// 否则会出现消息已入库、收件箱/未读没更新的永久不一致。
func (s *MessageStore) CreateWithInbox(m *model.Message, memberIDs []uint, outbox ...*model.MessageOutbox) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(m).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return ErrDuplicateMessage
			}
			return err
		}
		if len(outbox) > 0 && outbox[0] != nil {
			ev := outbox[0]
			ev.MessageID = uint64(m.ID)
			ev.ConversationID = m.ConversationID
			ev.SenderID = m.SenderID
			ev.ClientMsgID = m.ClientMsgID
			if ev.Status == "" {
				ev.Status = "pending"
			}
			if ev.NextAttemptAt.IsZero() {
				ev.NextAttemptAt = time.Now()
			}
			if err := tx.Create(ev).Error; err != nil {
				return err
			}
		}
		rows := make([]model.UserConversation, 0, len(memberIDs))
		for _, uid := range memberIDs {
			id := uint64(m.ID)
			// 新行（成员此前没有收件箱行）直接按「未读 1」插入；已有行走 ON CONFLICT
			// 的 unread 表达式递增。这样一次语句完成原来的 upsert + bump 两步。
			unread := 0
			if uid != m.SenderID {
				unread = 1
			}
			rows = append(rows, model.UserConversation{
				UserID:         uid,
				ConversationID: m.ConversationID,
				LastMessageID:  &id,
				LastMessageAt:  &m.CreatedAt,
				UnreadCount:    unread,
			})
		}
		if err := upsertInboxWithUnread(tx, rows, m.SenderID); err != nil {
			return err
		}
		return markMention(tx, m.ConversationID, m.Mentions)
	})
}

// UpsertInbox 批量更新收件箱行的 last_message_*（新成员行不存在则插入，unread 保持初始值）。
// 用 GREATEST 保证 last_message_id 与 last_message_at 只增不减，避免并发/乱序消息
// 让较小值覆盖较大值，导致列表排序回退、预览显示旧消息。
func (s *MessageStore) UpsertInbox(rows []model.UserConversation) error {
	if len(rows) == 0 {
		return nil
	}
	return upsertInbox(s.db, rows)
}

func upsertInbox(db *gorm.DB, rows []model.UserConversation) error {
	if len(rows) == 0 {
		return nil
	}
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}, {Name: "conversation_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			// 外层再 COALESCE 一次：新值为 NULL 时 GREATEST 会得到 NULL，
			// 那样会把已有的历史值抹掉，因此回退到旧值。
			"last_message_id": gorm.Expr(
				"COALESCE(GREATEST(COALESCE(last_message_id, 0), COALESCE(VALUES(last_message_id), 0)), last_message_id)"),
			"last_message_at": gorm.Expr(
				"COALESCE(GREATEST(COALESCE(last_message_at, VALUES(last_message_at)), VALUES(last_message_at)), last_message_at)"),
		}),
	}).Create(&rows).Error
}

// upsertInboxWithUnread 写入/更新收件箱行，并在同一条语句里给「非发送者且尚未读到
// 这条消息」的成员未读 +1。原来 upsert 后再 UPDATE 同一批行，一条群消息会对 200 行
// 加两轮行锁；合并后写放大与锁持有时间近似减半。
func upsertInboxWithUnread(db *gorm.DB, rows []model.UserConversation, senderID uint) error {
	if len(rows) == 0 {
		return nil
	}
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}, {Name: "conversation_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			// 外层再 COALESCE 一次：新值为 NULL 时 GREATEST 会得到 NULL，
			// 那样会把已有的历史值抹掉，因此回退到旧值。
			"last_message_id": gorm.Expr(
				"COALESCE(GREATEST(COALESCE(last_message_id, 0), COALESCE(VALUES(last_message_id), 0)), last_message_id)"),
			"last_message_at": gorm.Expr(
				"COALESCE(GREATEST(COALESCE(last_message_at, VALUES(last_message_at)), VALUES(last_message_at)), last_message_at)"),
			"unread_count": gorm.Expr(
				"unread_count + IF(user_id <> ? AND COALESCE(last_read_message_id, 0) < COALESCE(VALUES(last_message_id), 0), 1, 0)",
				senderID),
		}),
	}).Create(&rows).Error
}

// MarkRead 上报已读：清未读、推进 last_read_message_id（只前进不后退）。
// 返回受影响行数（0 表示重复上报，无需广播）。
func (s *MessageStore) MarkRead(userID, convID uint, upToID uint64) (int64, error) {
	// 条件里带上 `unread_count > 0`：正常路径下 last_read 与 unread 一起更新，
	// 但若两者出现不一致（历史数据 / 手工修过库 / 端上补报），只判 last_read 会跳过更新，
	// 结果是红点永远消不掉。带上未读条件即可兜住这种情况，且不影响幂等。
	// last_read 用 GREATEST 只进不退：否则补报一个更小的 upToID 会把游标拽回去，
	// 之后的历史消息会重新变成「未读」，分页取新消息也会重复。
	// 过期/乱序的小 upToID 不能清掉之后新消息的未读：只在它不小于当前
	// last_read_message_id 时才更新；等于游标时仍允许兜底清掉历史遗留不一致的未读。
	res := s.db.Model(&model.UserConversation{}).
		Where(
			"user_id = ? AND conversation_id = ? AND (COALESCE(last_read_message_id, 0) < ? OR (? > 0 AND COALESCE(last_read_message_id, 0) = ? AND unread_count > 0))",
			userID, convID, upToID, upToID, upToID,
		).
		Updates(map[string]any{
			"unread_count":         0,
			"last_read_message_id": gorm.Expr("GREATEST(COALESCE(last_read_message_id, 0), ?)", upToID),
			// 已读即清掉「有人@我」：否则提示会一直挂着
			"mention_unread": false,
		})
	return res.RowsAffected, res.Error
}

// RemoveInbox 删除成员的收件箱行（退群 / 被踢）。
func (s *MessageStore) RemoveInbox(userID, convID uint) error {
	return s.db.Where("user_id = ? AND conversation_id = ?", userID, convID).
		Delete(&model.UserConversation{}).Error
}

// InboxOf 单个成员的收件箱行。
func (s *MessageStore) InboxOf(userID, convID uint) (*model.UserConversation, error) {
	var uc model.UserConversation
	err := s.db.Where("user_id = ? AND conversation_id = ?", userID, convID).First(&uc).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &uc, nil
}

// DeleteForUser 「仅自己删除」：写入删除标记，并回退该用户的收件箱预览/未读。
// 消息本体不删除，对方仍可见；同一消息重复删除是幂等的。
func (s *MessageStore) DeleteForUser(userID uint, msg *model.Message) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		ins := tx.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&model.MessageDeletion{UserID: userID, MessageID: msg.ID})
		if ins.Error != nil {
			return ins.Error
		}
		if ins.RowsAffected == 0 {
			// 已经删过：幂等返回，不能重复扣未读/回退预览。
			return nil
		}
		// 删掉的是自己尚未读过的他人消息：未读 -1（与撤回的处理口径一致）
		if msg.SenderID != userID {
			if err := tx.Model(&model.UserConversation{}).
				Where(
					"user_id = ? AND conversation_id = ? AND unread_count > 0 AND last_read_message_id < ?",
					userID, msg.ConversationID, msg.ID,
				).
				UpdateColumn("unread_count", gorm.Expr("GREATEST(unread_count - 1, 0)")).Error; err != nil {
				return err
			}
		}
		// 回退收件箱的「最后一条消息」到该用户仍然可见的最近一条
		var last struct {
			ID        uint64
			CreatedAt time.Time
		}
		if err := tx.Raw(`
			SELECT m.id, m.created_at FROM messages m
			LEFT JOIN message_deletions d ON d.message_id = m.id AND d.user_id = ?
			WHERE m.conversation_id = ? AND d.message_id IS NULL AND m.admin_deleted_at IS NULL
			  AND m.id > COALESCE((SELECT uc.cleared_before_id FROM user_conversations uc
				WHERE uc.user_id = ? AND uc.conversation_id = ?), 0)
			ORDER BY m.id DESC LIMIT 1`, userID, msg.ConversationID, userID, msg.ConversationID).Scan(&last).Error; err != nil {
			return err
		}
		updates := map[string]any{"last_message_id": nil, "last_message_at": nil}
		if last.ID > 0 {
			updates["last_message_id"] = last.ID
			updates["last_message_at"] = last.CreatedAt
		}
		return tx.Model(&model.UserConversation{}).
			Where("user_id = ? AND conversation_id = ?", userID, msg.ConversationID).
			Updates(updates).Error
	})
}

// Favorite 收藏消息（幂等）。
func (s *MessageStore) Favorite(userID uint, messageID uint) error {
	return s.db.Clauses(clause.OnConflict{DoNothing: true}).
		Create(&model.MessageFavorite{UserID: userID, MessageID: messageID}).Error
}

// Unfavorite 取消收藏（幂等）。
func (s *MessageStore) Unfavorite(userID uint, messageID uint) error {
	return s.db.Where("user_id = ? AND message_id = ?", userID, messageID).
		Delete(&model.MessageFavorite{}).Error
}

// Favorites 收藏列表（按收藏时间倒序）。单聊没有群名，用对方昵称作为会话名。
func (s *MessageStore) Favorites(userID uint, limit int) ([]model.FavoriteView, error) {
	// 必须初始化成空切片而不是 nil：Go 的 nil slice 序列化成 JSON 是 null，
	// 前端拿到 null 后 `items.map(...)` 直接抛错（收藏夹打不开）。
	// 容量固定为页上限（上限由 service 层钳制到 100），不让入参直接决定分配量。
	rows := make([]model.FavoriteView, 0, 100)
	if err := s.db.Table("message_favorites f").
		Select(`f.message_id, m.conversation_id, c.type AS conv_type,
			COALESCE(c.name, '') AS conv_name, m.sender_id, COALESCE(u.nickname, '') AS sender_nickname,
			m.msg_type, m.content, m.is_recalled, m.created_at, f.created_at AS favorited_at`).
		Joins("JOIN messages m ON m.id = f.message_id").
		Joins("JOIN conversations c ON c.id = m.conversation_id").
		Joins("LEFT JOIN users u ON u.id = m.sender_id").
		Where("f.user_id = ? AND m.admin_deleted_at IS NULL", userID).
		// 清空水位：用户清空过的消息不再以全文形式下发（与 chat.go 的清空语义一致）
		Where("m.id > COALESCE((SELECT uc.cleared_before_id FROM user_conversations uc "+
			"WHERE uc.user_id = ? AND uc.conversation_id = m.conversation_id), 0)", userID).
		Order("f.created_at DESC").
		Limit(limit).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	// 单聊会话名：对方昵称
	convIDs := make([]uint, 0, len(rows))
	for _, r := range rows {
		if r.ConvType == 1 && r.ConversationID > 0 {
			convIDs = append(convIDs, r.ConversationID)
		}
	}
	if len(convIDs) > 0 {
		peerNames, err := s.singleConvPeerNames(convIDs, userID)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			if rows[i].ConvType == 1 {
				rows[i].ConvName = peerNames[rows[i].ConversationID]
			}
		}
	}
	return rows, nil
}

// Search 消息搜索：只搜索调用者已加入的会话，排除已撤回、本人「仅自己删除」
// 与已清空（水位以下）的消息。
// convID=0 表示全局搜索。≥2 字符的关键词走 FULLTEXT ngram 短语匹配（中文按连续
// 子串匹配），单字符回退 LIKE（ngram 最小 token 是 2 字符）；FULLTEXT 异常时也
// 回退 LIKE，保证搜索永远可用。
func (s *MessageStore) Search(userID, convID uint, kw string, limit int) ([]model.SearchHitView, error) {
	rows, err := s.searchOnce(userID, convID, kw, limit, true)
	if err != nil {
		slog.Warn("message search fulltext failed, fallback to LIKE", "err", err.Error())
		rows, err = s.searchOnce(userID, convID, kw, limit, false)
	}
	if err != nil {
		return nil, err
	}
	// 单聊没有群名：用对方昵称补全会话名
	singleIDs := make([]uint, 0, len(rows))
	for _, r := range rows {
		if r.ConvType == 1 && r.ConversationID > 0 {
			singleIDs = append(singleIDs, r.ConversationID)
		}
	}
	if len(singleIDs) > 0 {
		peerNames, err := s.singleConvPeerNames(singleIDs, userID)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			if rows[i].ConvType == 1 {
				rows[i].ConvName = peerNames[rows[i].ConversationID]
			}
		}
	}
	return rows, nil
}

// singleConvPeerNames 为单聊会话补齐对方昵称（一条 IN 查询，避免逐条查库）。
// 群聊有群名，调用方只对 ConvType==1 的会话调用。
func (s *MessageStore) singleConvPeerNames(convIDs []uint, userID uint) (map[uint]string, error) {
	out := make(map[uint]string, len(convIDs))
	if len(convIDs) == 0 {
		return out, nil
	}
	var peers []struct {
		ConversationID uint   `gorm:"column:conversation_id"`
		Nickname       string `gorm:"column:nickname"`
	}
	if err := s.db.Table("conversation_members cm").
		Select("cm.conversation_id, u.nickname").
		Joins("JOIN users u ON u.id = cm.user_id").
		Where("cm.conversation_id IN ? AND cm.user_id <> ?", convIDs, userID).
		Scan(&peers).Error; err != nil {
		return nil, err
	}
	for _, p := range peers {
		// 单聊只有唯一对端；防御性保留首个非空昵称。
		if out[p.ConversationID] == "" {
			out[p.ConversationID] = p.Nickname
		}
	}
	return out, nil
}

// searchOnce 执行一次搜索查询。fulltext=true 且关键词 ≥2 字符时走 FULLTEXT
// 短语匹配（保留 LIKE 的连续性语义），否则 LIKE。
func (s *MessageStore) searchOnce(userID, convID uint, kw string, limit int, fulltext bool) ([]model.SearchHitView, error) {
	var cond string
	var args []any
	// 合并转发卡片的 content 是 JSON 快照：不排除的话 key 名（v/title/items…）
	// 会污染全文索引，搜「title」「image」能搜出一堆无关卡片。
	// 全文索引只接受纯短语：先剔除 BOOLEAN MODE 操作符，避免 +foo / a* 改变
	// 搜索语义或触发低效的前缀扫描；清洗后为空则回退 LIKE。
	phrase := fulltextPhrase(kw)
	if fulltext && phrase != "" {
		cond = "m.is_recalled = ? AND m.admin_deleted_at IS NULL AND m.msg_type <> 'chatcard' AND m.content NOT LIKE 'enc1.%' AND m.content NOT LIKE 'enc2.%' AND MATCH(m.content) AGAINST(? IN BOOLEAN MODE)"
		args = []any{false, phrase}
	} else {
		cond = "m.is_recalled = ? AND m.admin_deleted_at IS NULL AND m.msg_type <> 'chatcard' AND m.content NOT LIKE 'enc1.%' AND m.content NOT LIKE 'enc2.%' AND m.content LIKE ? ESCAPE '!'"
		args = []any{false, "%" + likeEscape(kw) + "%"}
	}
	q := s.db.Table("messages m").
		Select(`m.id AS message_id, m.conversation_id, c.type AS conv_type,
			COALESCE(c.name, '') AS conv_name, m.sender_id, COALESCE(u.nickname, '') AS sender_nickname,
			m.msg_type, m.content, m.created_at`).
		Joins("JOIN conversations c ON c.id = m.conversation_id").
		Joins("LEFT JOIN users u ON u.id = m.sender_id").
		Where(cond, args...).
		Where("EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = m.conversation_id AND cm.user_id = ?)", userID).
		Where("NOT EXISTS (SELECT 1 FROM message_deletions d WHERE d.user_id = ? AND d.message_id = m.id)", userID).
		// 清空水位：与分页（PageBefore/AfterID）口径一致，早于水位的消息不再下发给该用户
		Where("m.id > COALESCE((SELECT uc.cleared_before_id FROM user_conversations uc "+
			"WHERE uc.user_id = ? AND uc.conversation_id = m.conversation_id), 0)", userID)
	if convID > 0 {
		q = q.Where("m.conversation_id = ?", convID)
	}
	var rows []model.SearchHitView
	err := q.Order("m.id DESC").Limit(limit).Scan(&rows).Error
	return rows, err
}

// fulltextPhrase 把关键词包装成 BOOLEAN MODE 短语：剔除操作符与引号，
// 近似 LIKE 的子串语义，避免搜 "+foo" / "a*" 改变语义或触发前缀扫描。
// 关键词不足 2 字或清洗后为空时返回空串，调用方回退 LIKE。
func fulltextPhrase(kw string) string {
	if len([]rune(strings.TrimSpace(kw))) < 2 {
		return ""
	}
	cleaned := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`+-><()~*@"`, r) {
			return -1
		}
		return r
	}, kw)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return ""
	}
	return `"` + cleaned + `"`
}

// UpdateContent 编辑消息正文并记录编辑时间。调用方先校验发送者、类型与时限。
func (s *MessageStore) UpdateContent(id uint, content string) (time.Time, error) {
	now := time.Now()
	res := s.db.Model(&model.Message{}).
		Where("id = ? AND is_recalled = ? AND admin_deleted_at IS NULL", id, false).
		Updates(map[string]any{"content": content, "edited_at": now})
	if res.Error != nil {
		return time.Time{}, res.Error
	}
	if res.RowsAffected == 0 {
		return time.Time{}, ErrMessageGone
	}
	return now, nil
}

// SetReaction 设置某人对某条消息的表情（同一人只保留一个）。
// 返回设置前该用户的表情（可能为空），供前端精确扣减旧表情的计数。
func (s *MessageStore) SetReaction(messageID, userID uint, emoji string) (string, error) {
	var prev model.MessageReaction
	err := s.db.Where("message_id = ? AND user_id = ?", messageID, userID).First(&prev).Error
	notFound := err == gorm.ErrRecordNotFound
	if err != nil && !notFound {
		return "", err
	}
	if !notFound && prev.Emoji == emoji {
		return prev.Emoji, nil
	}
	if err := s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "message_id"}, {Name: "user_id"}},
		DoUpdates: clause.Assignments(map[string]any{"emoji": emoji, "created_at": time.Now()}),
	}).Create(&model.MessageReaction{
		MessageID: messageID, UserID: userID, Emoji: emoji,
	}).Error; err != nil {
		return "", err
	}
	if notFound {
		return "", nil
	}
	return prev.Emoji, nil
}

// RemoveReaction 取消表情回应（幂等）。
func (s *MessageStore) RemoveReaction(messageID, userID uint) error {
	return s.db.Where("message_id = ? AND user_id = ?", messageID, userID).
		Delete(&model.MessageReaction{}).Error
}

// AttachReactions 为一批消息装配表情聚合（计数 + 我是否回应过）。
// 历史分页与断线重连都走这里；WS 回显的新消息没有表情，无需装配。
func (s *MessageStore) AttachReactions(msgs []model.Message, viewerID uint) error {
	if len(msgs) == 0 {
		return nil
	}
	ids := make([]uint, 0, len(msgs))
	for _, m := range msgs {
		if m.ID > 0 {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var rows []model.MessageReaction
	if err := s.db.Where("message_id IN ?", ids).Find(&rows).Error; err != nil {
		return err
	}
	counts := make(map[uint]map[string]int, len(ids))
	mine := make(map[uint]string, len(ids))
	for _, r := range rows {
		if counts[r.MessageID] == nil {
			counts[r.MessageID] = map[string]int{}
		}
		counts[r.MessageID][r.Emoji]++
		if r.UserID == viewerID {
			mine[r.MessageID] = r.Emoji
		}
	}
	for i := range msgs {
		set := counts[msgs[i].ID]
		if len(set) == 0 {
			continue
		}
		views := make([]model.ReactionView, 0, len(set))
		for emoji, n := range set {
			views = append(views, model.ReactionView{
				Emoji: emoji, Count: n, Mine: mine[msgs[i].ID] == emoji,
			})
		}
		sort.Slice(views, func(a, b int) bool {
			if views[a].Count != views[b].Count {
				return views[a].Count > views[b].Count
			}
			return views[a].Emoji < views[b].Emoji
		})
		msgs[i].Reactions = views
	}
	return nil
}

// Count 消息总数（含已撤回）。
func (s *MessageStore) Count() (int64, error) {
	var n int64
	err := s.db.Model(&model.Message{}).Count(&n).Error
	return n, err
}

// CountToday 今日新增消息数。
func (s *MessageStore) CountToday() (int64, error) {
	var n int64
	err := s.db.Model(&model.Message{}).Where("created_at >= ?", startOfToday()).Count(&n).Error
	return n, err
}

// CountBySender 某用户发送的消息数（含已撤回）。
func (s *MessageStore) CountBySender(userID uint) (int64, error) {
	var n int64
	err := s.db.Model(&model.Message{}).Where("sender_id = ?", userID).Count(&n).Error
	return n, err
}
