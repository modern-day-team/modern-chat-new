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

// Period 返回时间对应的账期（YYYY-MM）。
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

// Limit 读取用户当前账期的已用秒数与按用户上限（分钟，0 表示沿用站点默认，-1 表示不限）。
func (s *CallQuotaStore) Limit(userID uint64, period string) (uint32, int, error) {
	var row model.CallQuota
	err := s.db.Where("user_id = ? AND period = ?", userID, period).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	return row.UsedSeconds, row.LimitMinutes, nil
}

// Add 累加用户当前账期的已用秒数，返回累加后的总秒数。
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

// SetLimit 单独设置某用户某账期的按用户上限（分钟）。
// limitMinutes 0 表示沿用站点默认上限，-1 表示不限（见 model.CallQuotaUnlimited）。
// 该行不存在时只写上限、不动已用时长。
func (s *CallQuotaStore) SetLimit(userID uint64, period string, limitMinutes int) error {
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "period"}},
		DoUpdates: clause.Assignments(map[string]any{"limit_minutes": limitMinutes}),
	}).Create(&model.CallQuota{UserID: userID, Period: period, LimitMinutes: limitMinutes}).Error
}

// Reset 把某用户某账期的已用秒数归零，保留站长配置的上限。
func (s *CallQuotaStore) Reset(userID uint64, period string) error {
	return s.db.Model(&model.CallQuota{}).Where("user_id = ? AND period = ?", userID, period).Update("used_seconds", 0).Error
}
