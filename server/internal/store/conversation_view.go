package store

import (
	"strings"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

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
