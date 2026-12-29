package model

import "time"

// CallQuota 语音通话月度配额（每用户每月一行，表见迁移 0050_call_quota）。
type CallQuota struct {
	UserID      uint64    `gorm:"primaryKey" json:"userId"`
	Period      string    `gorm:"size:7;primaryKey" json:"period"`
	UsedSeconds uint32    `gorm:"not null;default:0" json:"usedSeconds"`
	UpdatedAt   time.Time `gorm:"autoUpdateTime" json:"updatedAt"`
}

func (CallQuota) TableName() string { return "call_quota" }
