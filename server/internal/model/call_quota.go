package model

import "time"

// CallQuota 语音通话月度配额（每用户每月一行，表见迁移 0050_call_quota）。
// LimitMinutes 是站长给该用户单独配置的每月上限（0 表示沿用站点默认值，
// 负数不在此列；站长配置「不限」时由 store 写入哨兵值 -1，见 model.CallQuotaUnlimited）。
type CallQuota struct {
	UserID       uint64    `gorm:"primaryKey" json:"userId"`
	Period       string    `gorm:"size:7;primaryKey" json:"period"`
	UsedSeconds  uint32    `gorm:"not null;default:0" json:"usedSeconds"`
	LimitMinutes int       `gorm:"not null;default:0" json:"limitMinutes"`
	UpdatedAt    time.Time `gorm:"autoUpdateTime" json:"updatedAt"`
}

// CallQuotaUnlimited 是 limit_minutes 的哨兵值：该用户本月不限时长。
const CallQuotaUnlimited = -1

func (CallQuota) TableName() string { return "call_quota" }
