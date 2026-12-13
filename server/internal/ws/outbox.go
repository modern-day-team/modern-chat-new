package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/metrics"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

const (
	outboxBatch = 20
	// outboxPollInterval 只是兜底：正常路径由 NotifyOutbox 在事务提交后唤醒，
	// 轮询只负责收尾漏通知的事件（每轮 Claim 是 2 次 DB 往返）。
	outboxPollInterval = 2 * time.Second
)

// RunOutbox 后台消费 message_outbox，把落库消息异步分发到各连接 / 离线推送 / 插件事件。
// 单实例内顺序处理，保证同一会话的消息按 outbox id 顺序广播。
func (h *Hub) RunOutbox(ctx context.Context) {
	if h == nil || h.deps == nil || h.deps.Outbox == nil {
		return
	}
	ticker := time.NewTicker(outboxPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.drainOutbox()
		case <-h.outboxWake:
			h.drainOutbox()
		}
	}
}

// NotifyOutbox 落库事务提交后唤醒 worker。缓冲 1，并发唤醒合并成一次。
func (h *Hub) NotifyOutbox() {
	if h == nil {
		return
	}
	select {
	case h.outboxWake <- struct{}{}:
	default:
	}
}

func (h *Hub) drainOutbox() {
	for {
		events, err := h.deps.Outbox.Claim(outboxBatch)
		if err != nil {
			slog.Warn("message outbox claim failed", "err", err.Error())
			return
		}
		if len(events) == 0 {
			return
		}
		for i := range events {
			started := time.Now()
			err := h.dispatchOutbox(&events[i])
			metrics.ObserveOutboxDispatch(time.Since(started), err != nil)
			if err != nil {
				slog.Warn("message outbox dispatch failed", "id", events[i].ID, "msg", events[i].MessageID, "err", err.Error())
				if ferr := h.deps.Outbox.Fail(events[i].ID, events[i].Attempts+1, err.Error()); ferr != nil {
					slog.Error("message outbox mark failed", "id", events[i].ID, "err", ferr.Error())
				}
				continue
			}
			if derr := h.deps.Outbox.Done(events[i].ID); derr != nil {
				slog.Error("message outbox mark done", "id", events[i].ID, "err", derr.Error())
			}
		}
		if len(events) < outboxBatch {
			return
		}
	}
}

// OutboxEnabled 表示当前 Hub 是否由 outbox worker 负责分发。
func (h *Hub) OutboxEnabled() bool {
	return h != nil && h.deps != nil && h.deps.Outbox != nil
}

// DispatchNow 在未启用 outbox 的环境（集成测试 / 降级）同步分发一条已落库消息。
func (h *Hub) DispatchNow(msg *model.Message, memberIDs []uint, clientMsgID, pluginPayload string) {
	if h == nil || msg == nil {
		return
	}
	ev := model.NewMessageOutbox(memberIDs, msg.SenderID, clientMsgID, pluginPayload)
	ev.MessageID = uint64(msg.ID)
	ev.ConversationID = msg.ConversationID
	if err := h.dispatchOutbox(ev); err != nil {
		slog.Warn("message direct dispatch failed", "msg", msg.ID, "err", err.Error())
	}
}

func (h *Hub) dispatchOutbox(ev *model.MessageOutbox) error {
	if ev == nil {
		return nil
	}
	var recipients []uint
	if err := json.Unmarshal([]byte(ev.RecipientsJSON), &recipients); err != nil {
		return fmt.Errorf("decode recipients: %w", err)
	}
	msg, err := h.deps.Messages.ByID(uint(ev.MessageID))
	if err != nil {
		return fmt.Errorf("load message %d: %w", ev.MessageID, err)
	}
	if msg == nil {
		// 消息已被物理清理，事件没有分发价值。
		return nil
	}
	one := []model.Message{*msg}
	if aErr := h.deps.Messages.AttachReply(one); aErr == nil {
		msg.ReplyTo = one[0].ReplyTo
	}

	frame := messageFrame(msg, ev.ClientMsgID)
	if ev.PluginPayload != "" {
		var payload any
		if json.Unmarshal([]byte(ev.PluginPayload), &payload) == nil {
			frame["pluginPayload"] = payload
		}
	}
	others := withoutID(recipients, ev.SenderID)
	h.ToUsers(recipients, frame)
	h.ToUsers(others, ginH{"type": "conv_change", "convId": ev.ConversationID})
	h.notifyPush(others, msg)
	if h.deps.Events != nil {
		h.deps.Events.Emit("message:new", ginH{
			"id":        msg.ID,
			"convId":    msg.ConversationID,
			"from":      msg.SenderID,
			"msgType":   msg.MsgType,
			"content":   msg.Content,
			"createdAt": msg.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	return nil
}
