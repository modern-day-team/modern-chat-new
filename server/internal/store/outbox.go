package store

import (
	"database/sql"
	"time"

	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

const (
	outboxStatusPending    = "pending"
	outboxStatusProcessing = "processing"
	outboxStatusFailed     = "failed"
	// 处理中超过该时长视为 worker 崩溃遗留，允许重新领取。
	outboxLease = 2 * time.Minute
	// 达到该次数后不再重试，保留 failed 行便于排查。
	outboxMaxAttempts = 10
)

// MessageOutboxStore 持久化消息分发事件。
type MessageOutboxStore struct{ db *gorm.DB }

func NewMessageOutboxStore(db *gorm.DB) *MessageOutboxStore {
	return &MessageOutboxStore{db: db}
}

// Claim 以 SKIP LOCKED 领取一批待分发事件，避免多 worker / 多实例重复消费。
// pending 到期事件与租约过期的 processing 事件都可领取。
//
// 领取时直接 SELECT 全行（而不再先查 id、更新、再按 id 回查一次）：
// 每批少一条 SQL，50 条一批的分发路径从「3 条领取查询 + 1 条消息预取 + 1 条确认」
// 降到 4 条。扫描完必须先关闭游标再发 UPDATE（MySQL 驱动不允许同连接未读完结果集）。
func (s *MessageOutboxStore) Claim(limit int) ([]model.MessageOutbox, error) {
	if limit <= 0 {
		limit = 20
	}
	now := time.Now()
	stale := now.Add(-outboxLease)
	var events []model.MessageOutbox
	var ids []uint64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		rows, err := tx.Raw(
			`SELECT id, message_id, conversation_id, sender_id,
			        COALESCE(client_msg_id, '') AS client_msg_id,
			        recipients_json,
			        COALESCE(plugin_payload, '') AS plugin_payload,
			        status, attempts, next_attempt_at, claimed_at,
			        COALESCE(last_error, '') AS last_error,
			        created_at, updated_at
			 FROM message_outbox
			 WHERE (status = ? AND next_attempt_at <= ?)
			    OR (status = ? AND claimed_at IS NOT NULL AND claimed_at < ?)
			 ORDER BY id LIMIT ? FOR UPDATE SKIP LOCKED`,
			outboxStatusPending, now, outboxStatusProcessing, stale, limit,
		).Rows()
		if err != nil {
			return err
		}
		for rows.Next() {
			var ev model.MessageOutbox
			if err := rows.Scan(
				&ev.ID, &ev.MessageID, &ev.ConversationID, &ev.SenderID,
				&ev.ClientMsgID, &ev.RecipientsJSON, &ev.PluginPayload,
				&ev.Status, &ev.Attempts, &ev.NextAttemptAt, &ev.ClaimedAt,
				&ev.LastError, &ev.CreatedAt, &ev.UpdatedAt,
			); err != nil {
				_ = rows.Close()
				return err
			}
			ids = append(ids, ev.ID)
			events = append(events, ev)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		// 必须先关闭游标再发 UPDATE：MySQL 驱动不允许同一连接上还有未读完的结果集。
		if err := rows.Close(); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		return tx.Model(&model.MessageOutbox{}).
			Where("id IN ?", ids).
			Updates(map[string]any{
				"status":     outboxStatusProcessing,
				"claimed_at": now,
				"updated_at": now,
			}).Error
	})
	if err != nil {
		return nil, err
	}
	return events, nil
}

// Done 删除已完成事件；outbox 只承担投递中转，不保留历史。
func (s *MessageOutboxStore) Done(id uint64) error {
	return s.db.Where("id = ?", id).Delete(&model.MessageOutbox{}).Error
}

// DoneBatch 批量删除已完成事件（一批一次 DELETE，替代逐条往返）。
// 删除失败不影响正确性：行会停留在 processing，租约（2 分钟）到期后被重新领取，
// 分发语义仍是至少一次，前端按 message id / clientMsgId 去重。
func (s *MessageOutboxStore) DoneBatch(ids []uint64) error {
	if len(ids) == 0 {
		return nil
	}
	return s.db.Where("id IN ?", ids).Delete(&model.MessageOutbox{}).Error
}

// Fail 记录失败并按退避时间重试；超过上限转为 failed 不再自动领取。
func (s *MessageOutboxStore) Fail(id uint64, attempts int, errMsg string) error {
	if attempts < 1 {
		attempts = 1
	}
	updates := map[string]any{
		"attempts":   attempts,
		"claimed_at": nil,
		"last_error": errMsg,
		"updated_at": time.Now(),
	}
	if attempts >= outboxMaxAttempts {
		updates["status"] = outboxStatusFailed
	} else {
		updates["status"] = outboxStatusPending
		backoff := time.Duration(1<<min(attempts, 6)) * time.Second
		updates["next_attempt_at"] = time.Now().Add(backoff)
	}
	return s.db.Model(&model.MessageOutbox{}).Where("id = ?", id).Updates(updates).Error
}

// OutboxMaxAttempts 是重试上限，供后台展示「毒消息」阈值。
func OutboxMaxAttempts() int { return outboxMaxAttempts }

// Backlog 返回待分发事件条数与最早一条的逾期时长。
//
// 就绪探针要的是**未缓存**的实时值，而 /api/metrics 那份统计带 60 秒 TTL，
// 探针拿它会在 worker 挂掉后一分钟内继续报健康，因此这里单独一条查询。
// 逾期时长以 next_attempt_at 计：退避中的事件到期时间在未来，按 0 处理，
// 只有真正该发却迟迟没发的事件才会把「最老积压」推高。
func (s *MessageOutboxStore) Backlog() (pending int64, oldest time.Duration, err error) {
	if s == nil || s.db == nil {
		return 0, 0, nil
	}
	var row struct {
		Total  int64
		Oldest sql.NullTime
	}
	err = s.db.Model(&model.MessageOutbox{}).
		Where("status = ?", outboxStatusPending).
		Select("COUNT(*) AS total, MIN(next_attempt_at) AS oldest").
		Scan(&row).Error
	if err != nil {
		return 0, 0, err
	}
	if row.Oldest.Valid {
		if d := time.Since(row.Oldest.Time); d > 0 {
			oldest = d
		}
	}
	return row.Total, oldest, nil
}

// ListFailed 列出超过重试上限的死信事件（按 id 倒序，带上限防止全表扫描）。
// 运营据此定位毒消息；前端按 message id / clientMsgId 去重，重放是安全的。
func (s *MessageOutboxStore) ListFailed(limit int) ([]model.MessageOutbox, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	var rows []model.MessageOutbox
	err := s.db.Where("status = ?", outboxStatusFailed).
		Order("id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// Replay 把一条死信重新入队：清零计数、清掉旧错误，立即参与下一轮领取。
// 只放行 failed 行——pending / processing 的事件由 worker 正常处理，重复重放
// 会导致同一消息被多次 fan-out（虽前端幂等，但没必要放大流量）。
func (s *MessageOutboxStore) Replay(id uint64) (bool, error) {
	res := s.db.Model(&model.MessageOutbox{}).
		Where("id = ? AND status = ?", id, outboxStatusFailed).
		Updates(map[string]any{
			"status":          outboxStatusPending,
			"attempts":        0,
			"claimed_at":      nil,
			"last_error":      "",
			"next_attempt_at": time.Now(),
			"updated_at":      time.Now(),
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}
