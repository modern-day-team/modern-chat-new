package model

import (
	"encoding/json"
	"time"
)

// MessageOutbox 是消息落库后待分发的持久事件。
//
// 与 messages / user_conversations 在同一事务内写入，保证「消息已入库但没广播」
// 不会因为进程崩溃而永久丢失。worker 消费后删除；失败按 next_attempt_at 退避重试。
type MessageOutbox struct {
	ID uint64 `gorm:"primaryKey"`
	// MessageID / ConversationID / SenderID 由 CreateWithInbox 在消息插入后回填。
	MessageID      uint64 `gorm:"not null;index"`
	ConversationID uint   `gorm:"not null;index"`
	SenderID       uint   `gorm:"not null"`
	ClientMsgID    string `gorm:"size:36"`
	// RecipientsJSON 是落库时的成员快照（[]uint），避免 worker 再查一次成员表。
	RecipientsJSON string `gorm:"type:text;not null"`
	// PluginPayload 仅服务端插件 message.send 使用，原样透传到实时帧。
	PluginPayload string    `gorm:"type:longtext"`
	Status        string    `gorm:"size:16;not null;default:pending;index:idx_outbox_claim,priority:1"`
	Attempts      int       `gorm:"not null;default:0"`
	NextAttemptAt time.Time `gorm:"not null;index:idx_outbox_claim,priority:2"`
	// ClaimedAt 兼顾租约：worker 崩溃后，处理中超过 2 分钟的事件可被重新领取。
	ClaimedAt *time.Time `gorm:"index:idx_outbox_claim,priority:3"`
	LastError string     `gorm:"type:text"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (MessageOutbox) TableName() string { return "message_outbox" }

// NewMessageOutbox 构造待入队事件；MessageID 由事务在消息插入后回填。
func NewMessageOutbox(memberIDs []uint, senderID uint, clientMsgID, pluginPayload string) *MessageOutbox {
	raw, _ := json.Marshal(memberIDs)
	return &MessageOutbox{
		SenderID:       senderID,
		ClientMsgID:    clientMsgID,
		RecipientsJSON: string(raw),
		PluginPayload:  pluginPayload,
		Status:         "pending",
		NextAttemptAt:  time.Now(),
	}
}
