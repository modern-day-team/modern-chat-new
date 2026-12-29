package store

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// CallQuotaStore 管理语音通话的月度配额。
type CallQuotaStore struct {
	db *gorm.DB
}

func NewCallQuotaStore(db *gorm.DB) *CallQuotaStore {
	return &CallQuotaStore{db: db}
}

// Period 返回 t 所在账期（YYYY-MM）。
func Period(t time.Time) string {
	return fmt.Sprintf("%04d-%02d", t.Year(), int(t.Month()))
}

// Get 读取用户当前账期的已用秒数，不存在时返回 0。
func (s *CallQuotaStore) Get(userID uint64, period string) (uint32, error) {
	var row model.CallQuota
	err := s.db.Where("user_id = ? AND period = ?", userID, period).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return row.UsedSeconds, nil
}

// Add 累加用户当前账期的已用秒数，返回累加后的值。
func (s *CallQuotaStore) Add(userID uint64, period string, seconds uint32) (uint32, error) {
	if seconds == 0 {
		return s.Get(userID, period)
	}
	row := model.CallQuota{
		UserID:      userID,
		Period:      period,
		UsedSeconds: seconds,
	}
	err := s.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}, {Name: "period"}},
		DoUpdates: clause.Assignments(map[string]interface{}{
			"used_seconds": gorm.Expr("used_seconds + ?", seconds),
			"updated_at":   time.Now(),
		}),
	}).Create(&row).Error
	if err != nil {
		return 0, err
	}
	return s.Get(userID, period)
}

// Reset 清空某用户某账期的用量。
func (s *CallQuotaStore) Reset(userID uint64, period string) error {
	return s.db.Where("user_id = ? AND period = ?", userID, period).Delete(&model.CallQuota{}).Error
}
