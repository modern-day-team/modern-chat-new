package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/textutil"
)

// AgentWorkflowStore 管理跨会话 Agent 定时任务。
type AgentWorkflowStore struct {
	db *gorm.DB
}

func NewAgentWorkflowStore(db *gorm.DB) *AgentWorkflowStore { return &AgentWorkflowStore{db: db} }

func (s *AgentWorkflowStore) Create(w *model.AgentWorkflow) error {
	if w.CreatedAt.IsZero() {
		w.CreatedAt = time.Now()
	}
	w.UpdatedAt = time.Now()
	return s.db.Create(w).Error
}

func (s *AgentWorkflowStore) ByID(id uint64) (*model.AgentWorkflow, error) {
	var row model.AgentWorkflow
	err := s.db.Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *AgentWorkflowStore) List(ownerID uint, convID uint) ([]model.AgentWorkflow, error) {
	q := s.db.Where("owner_id = ?", ownerID)
	if convID > 0 {
		q = q.Where("conversation_id = ?", convID)
	}
	var rows []model.AgentWorkflow
	err := q.Order("id DESC").Find(&rows).Error
	return rows, err
}

func (s *AgentWorkflowStore) Save(w *model.AgentWorkflow) error {
	w.UpdatedAt = time.Now()
	return s.db.Save(w).Error
}

func (s *AgentWorkflowStore) Delete(id uint64, ownerID uint) (bool, error) {
	res := s.db.Where("id = ? AND owner_id = ?", id, ownerID).Delete(&model.AgentWorkflow{})
	return res.RowsAffected > 0, res.Error
}

// ClaimDue 原子领取到期任务，并立刻把 next_run_at 推到下一个周期，
// 避免慢 Agent 跑完前被同一轮/下一轮重复领取。MySQL 8 的 SKIP LOCKED 保证多 worker 不抢同一行。
func (s *AgentWorkflowStore) ClaimDue(now time.Time, limit int) ([]model.AgentWorkflow, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	var out []model.AgentWorkflow
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("enabled = 1 AND next_run_at <= ?", now).
			Order("next_run_at ASC").Limit(limit).
			Find(&out).Error; err != nil {
			return err
		}
		for i := range out {
			next := now.Add(time.Duration(out[i].IntervalMinutes) * time.Minute)
			if err := tx.Model(&model.AgentWorkflow{}).Where("id = ?", out[i].ID).
				Updates(map[string]any{"next_run_at": next, "updated_at": now}).Error; err != nil {
				return err
			}
			out[i].NextRunAt = next
		}
		return nil
	})
	return out, err
}

// MarkRun 记录任务执行结果（不改变 next_run_at，领取时已推进）。
func (s *AgentWorkflowStore) MarkRun(id uint64, at time.Time, errMsg string) error {
	return s.db.Model(&model.AgentWorkflow{}).Where("id = ?", id).
		Updates(map[string]any{"last_run_at": at, "last_error": textutil.TruncateRunes(errMsg, 500)}).Error
}
