package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

// UpdateRunResult 在一次 run 已抢到终态（FinishRun 返回 true）后回填最终状态与消息 id。
// 用于「先抢占终态、再落最终消息」的流程：避免取消与完成竞态时先广播了已取消的回复。
func (s *AgentStore) UpdateRunResult(id uint64, status, errMsg string, messageID *uint64) error {
	updates := map[string]any{
		"status": status,
		"error":  textutil.TruncateRunes(errMsg, 500),
	}
	if messageID != nil {
		updates["message_id"] = *messageID
	}
	return s.db.Model(&model.AgentRun{}).Where("id = ?", id).Updates(updates).Error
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
// RecordAudit 写一行运行审计，并在同一事务里推进该 Agent 的哈希链头。
// 行锁（agent_audit_heads）保证并发追加不分叉；P0 存量行 hash 为空，
// 校验时跳过，链从第一条带 hash 的行开始。
func (s *AgentStore) RecordAudit(a *model.AgentAudit) error {
	if a == nil {
		return nil
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		if a.CreatedAt.IsZero() {
			a.CreatedAt = now
		}
		// MySQL DATETIME(3) 只存毫秒；hash 必须在截断后计算，否则写入与校验
		// 会因纳秒部分不同而永远对不上。
		a.CreatedAt = a.CreatedAt.Truncate(time.Millisecond)
		// 先确保链头存在：SELECT ... FOR UPDATE 对不存在的行不加锁，
		// 并发首次追加会各插一条审计但只更新同一个头，导致分叉。
		seed := model.AgentAuditHead{AgentID: a.AgentID, UpdatedAt: now}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return err
		}
		var head model.AgentAuditHead
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("agent_id = ?", a.AgentID).First(&head).Error; err != nil {
			return err
		}
		a.PrevHash = head.LastHash
		a.Hash = auditHash(a)
		if err := tx.Create(a).Error; err != nil {
			return err
		}
		return tx.Model(&model.AgentAuditHead{}).
			Where("agent_id = ?", a.AgentID).
			Updates(map[string]any{"last_hash": a.Hash, "last_id": a.ID, "updated_at": now}).Error
	})
}

type auditChainPayload struct {
	Prev           string `json:"prev"`
	RunID          uint64 `json:"runId"`
	AgentID        uint64 `json:"agentId"`
	OwnerID        uint   `json:"ownerId"`
	ConversationID uint   `json:"conversationId"`
	ActorID        uint   `json:"actorId"`
	Action         string `json:"action"`
	Risk           string `json:"risk"`
	Status         string `json:"status"`
	InputHash      string `json:"inputHash"`
	OutputHash     string `json:"outputHash"`
	Detail         string `json:"detail"`
	CreatedAt      string `json:"createdAt"`
}

func auditHash(a *model.AgentAudit) string {
	raw, _ := json.Marshal(auditChainPayload{
		Prev: a.PrevHash, RunID: a.RunID, AgentID: a.AgentID, OwnerID: a.OwnerID,
		ConversationID: a.ConversationID, ActorID: a.ActorID,
		Action: a.Action, Risk: a.Risk, Status: a.Status,
		InputHash: a.InputHash, OutputHash: a.OutputHash, Detail: a.Detail,
		CreatedAt: a.CreatedAt.UTC().Format(time.RFC3339Nano),
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// VerifyAudits 校验某 Agent 的哈希链。返回已验证行数、断链处的审计 id 与是否完整。
// 只校验带 hash 的行；P0 存量空 hash 行视为链前历史。
func (s *AgentStore) VerifyAudits(agentID uint64, ownerID uint) (count int, brokenAt uint64, ok bool, err error) {
	var rows []model.AgentAudit
	if err := s.db.Where("agent_id = ? AND owner_id = ?", agentID, ownerID).
		Order("id ASC").Find(&rows).Error; err != nil {
		return 0, 0, false, err
	}
	var last string
	started := false
	for i := range rows {
		a := &rows[i]
		if a.Hash == "" {
			continue
		}
		if !started {
			if a.PrevHash != "" {
				return count, a.ID, false, nil
			}
			started = true
		} else if a.PrevHash != last {
			return count, a.ID, false, nil
		}
		if auditHash(a) != a.Hash {
			return count, a.ID, false, nil
		}
		last = a.Hash
		count++
	}
	var head model.AgentAuditHead
	qerr := s.db.Where("agent_id = ?", agentID).First(&head).Error
	if errors.Is(qerr, gorm.ErrRecordNotFound) {
		return count, 0, !started || last == "", nil
	}
	if qerr != nil {
		return count, 0, false, qerr
	}
	if head.LastHash != "" && head.LastHash != last {
		return count, head.LastID, false, nil
	}
	return count, 0, true, nil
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

// CreateApproval 落一条待审批的工具调用。
func (s *AgentStore) CreateApproval(a *model.AgentApproval) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	if a.Status == "" {
		a.Status = model.AgentApprovalPending
	}
	return s.db.Create(a).Error
}

// ApprovalByID 取审批行；不存在返回 (nil, nil)。
func (s *AgentStore) ApprovalByID(id uint64) (*model.AgentApproval, error) {
	var row model.AgentApproval
	err := s.db.Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// DecideApproval 把 pending 审批置为终态；返回是否命中（重复点击/已超时返回 false）。
func (s *AgentStore) DecideApproval(id uint64, status string, by uint, at time.Time) (bool, error) {
	updates := map[string]any{"status": status, "decided_at": at}
	if by > 0 {
		updates["decided_by"] = by
	}
	res := s.db.Model(&model.AgentApproval{}).
		Where("id = ? AND status = ?", id, model.AgentApprovalPending).
		Updates(updates)
	return res.RowsAffected > 0, res.Error
}

// CancelPendingApprovals run 取消/结束时把仍挂着的审批统一置 canceled，避免永远 pending。
func (s *AgentStore) CancelPendingApprovals(runID uint64, at time.Time) (int64, error) {
	res := s.db.Model(&model.AgentApproval{}).
		Where("run_id = ? AND status = ?", runID, model.AgentApprovalPending).
		Updates(map[string]any{"status": model.AgentApprovalCanceled, "decided_at": at})
	return res.RowsAffected, res.Error
}

// DeletePendingApproval 删除尚未决策的审批行（创建后事件写入失败时回滚，避免孤儿 pending）。
// 已被决策的行不删除，保留审计语义。
func (s *AgentStore) DeletePendingApproval(id uint64) (bool, error) {
	res := s.db.Where("id = ? AND status = ?", id, model.AgentApprovalPending).
		Delete(&model.AgentApproval{})
	return res.RowsAffected > 0, res.Error
}
