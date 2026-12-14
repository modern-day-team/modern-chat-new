package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/textutil"
)

// ErrAgentRunClosed 表示 run 已进入终态（成功/失败/取消/超时），
// 流式写入与最终落消息都必须停止，避免取消后又被上游回调覆盖。
var ErrAgentRunClosed = errors.New("agent run 已结束")

// AgentStore 管理 Agent 身份、会话绑定、运行记录、流式事件与审计。
// P0 全部为行级操作；哈希链与分区在 P1/P2 叠加。
type AgentStore struct {
	db *gorm.DB
}

func NewAgentStore(db *gorm.DB) *AgentStore { return &AgentStore{db: db} }

// Create 新建 Agent。同一 owner 下重名由唯一索引拦截（gorm.ErrDuplicatedKey）。
func (s *AgentStore) Create(a *model.Agent) error {
	return s.db.Create(a).Error
}

// ByID 按 id 取 Agent；不存在返回 (nil, nil)。
func (s *AgentStore) ByID(id uint64) (*model.Agent, error) {
	var row model.Agent
	err := s.db.Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ByOwner 列出我创建的 Agent（含停用的，前端可恢复/删除）。
func (s *AgentStore) ByOwner(ownerID uint) ([]model.Agent, error) {
	var rows []model.Agent
	err := s.db.Where("owner_id = ?", ownerID).Order("id DESC").Find(&rows).Error
	return rows, err
}

// Update 保存 owner 自己的 Agent。调用方已做归属校验；GORM 只更新已变更列。
func (s *AgentStore) Update(a *model.Agent) error {
	return s.db.Save(a).Error
}

// Disable 软删除：停用并解除全部会话绑定，历史消息保留发送者快照。
// 先查归属由 handler 完成，这里只保证两个写操作同事务。
func (s *AgentStore) Disable(id uint64, ownerID uint) (bool, error) {
	var affected bool
	err := s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.Agent{}).
			Where("id = ? AND owner_id = ?", id, ownerID).
			Updates(map[string]any{"enabled": false})
		if res.Error != nil {
			return res.Error
		}
		affected = res.RowsAffected > 0
		if !affected {
			return nil
		}
		return tx.Where("agent_id = ?", id).Delete(&model.ConversationAgent{}).Error
	})
	return affected, err
}

// Bind 绑定 Agent 到会话；重复绑定幂等。
func (s *AgentStore) Bind(convID uint, agentID uint64, addedBy uint) error {
	row := model.ConversationAgent{
		ConversationID: convID,
		AgentID:        agentID,
		AddedBy:        addedBy,
		CreatedAt:      time.Now(),
	}
	return s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}

// Unbind 解除绑定；返回是否确实删除了行。
func (s *AgentStore) Unbind(convID uint, agentID uint64) (bool, error) {
	res := s.db.Where("conversation_id = ? AND agent_id = ?", convID, agentID).
		Delete(&model.ConversationAgent{})
	return res.RowsAffected > 0, res.Error
}

// Bound 返回会话内已绑定且启用的 Agent（完整行，handler 负责裁剪为 AgentBrief）。
func (s *AgentStore) Bound(convID uint) ([]model.Agent, error) {
	var rows []model.Agent
	err := s.db.Table("agents").
		Select("agents.*").
		Joins("JOIN conversation_agents ca ON ca.agent_id = agents.id").
		Where("ca.conversation_id = ? AND agents.enabled = 1", convID).
		Order("ca.id ASC").
		Find(&rows).Error
	return rows, err
}

// IsBound 判断 Agent 是否已绑定到会话（不校验 enabled，调用方按需再查）。
func (s *AgentStore) IsBound(convID uint, agentID uint64) (bool, error) {
	var count int64
	err := s.db.Model(&model.ConversationAgent{}).
		Where("conversation_id = ? AND agent_id = ?", convID, agentID).
		Count(&count).Error
	return count > 0, err
}

// CreateRun 创建一次运行；同一 prompt 的唯一索引冲突由调用方回放已有 run。
func (s *AgentStore) CreateRun(r *model.AgentRun) error {
	return s.db.Create(r).Error
}

// RunByID 按 id 取 run；不存在返回 (nil, nil)。
func (s *AgentStore) RunByID(id uint64) (*model.AgentRun, error) {
	var row model.AgentRun
	err := s.db.Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// RunByTrigger 按 prompt 消息取 run；用于 clientMsgId 重试幂等。
func (s *AgentStore) RunByTrigger(convID uint, messageID uint64) (*model.AgentRun, error) {
	var row model.AgentRun
	err := s.db.Where("conversation_id = ? AND trigger_message_id = ?", convID, messageID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// RecentRuns 返回会话最近 runs（新→旧），用于断线后查找运行中的 run。
func (s *AgentStore) RecentRuns(convID uint, limit int) ([]model.AgentRun, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var rows []model.AgentRun
	err := s.db.Where("conversation_id = ?", convID).Order("id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// AppendEvents 在同一个事务里推进 last_seq 并写入增量事件。
// 若 run 已不在 running（被取消/超时/完成），返回 ErrAgentRunClosed，
// 由调用方停止流式写入，避免取消后的尾部 token 落库。
func (s *AgentStore) AppendEvents(runID uint64, events []model.AgentRunEvent, lastSeq int) error {
	if len(events) == 0 {
		return nil
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.AgentRun{}).
			Where("id = ? AND status = ?", runID, model.AgentRunRunning).
			Update("last_seq", lastSeq)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrAgentRunClosed
		}
		return tx.Create(&events).Error
	})
}

// EventsAfter 取 seq > afterSeq 的事件，按 seq 升序。
func (s *AgentStore) EventsAfter(runID uint64, afterSeq int) ([]model.AgentRunEvent, error) {
	var rows []model.AgentRunEvent
	err := s.db.Where("run_id = ? AND seq > ?", runID, afterSeq).
		Order("seq ASC").Find(&rows).Error
	return rows, err
}

// FinishRun 将 running 的 run 置为终态。返回是否命中；未命中说明已被取消/完成，
// 调用方不应覆盖终态或再落消息。
func (s *AgentStore) FinishRun(id uint64, status, errMsg string, messageID *uint64, lastSeq int, endedAt time.Time) (bool, error) {
	updates := map[string]any{
		"status":   status,
		"error":    textutil.TruncateRunes(errMsg, 500),
		"ended_at": endedAt,
	}
	if messageID != nil {
		updates["message_id"] = *messageID
	}
	if lastSeq > 0 {
		updates["last_seq"] = lastSeq
	}
	res := s.db.Model(&model.AgentRun{}).
		Where("id = ? AND status = ?", id, model.AgentRunRunning).
		Updates(updates)
	return res.RowsAffected > 0, res.Error
}

// CountRunsToday 统计某调用者当天对某 Agent 的 run 数（dailyLimit 配额）。
func (s *AgentStore) CountRunsToday(agentID uint64, userID uint, since time.Time) (int64, error) {
	var count int64
	err := s.db.Model(&model.AgentRun{}).
		Where("agent_id = ? AND user_id = ? AND created_at >= ?", agentID, userID, since).
		Count(&count).Error
	return count, err
}

// RecordAudit 写一行运行审计。失败不影响主流程，由调用方决定是否记日志。
func (s *AgentStore) RecordAudit(a *model.AgentAudit) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	return s.db.Create(a).Error
}

// Audits 返回 owner 自己 Agent 的审计行（新→旧），只给哈希不返回正文。
func (s *AgentStore) Audits(agentID uint64, ownerID uint, limit int) ([]model.AgentAudit, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows []model.AgentAudit
	err := s.db.Where("agent_id = ? AND owner_id = ?", agentID, ownerID).
		Order("id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}
