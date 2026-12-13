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
	outboxBatch = 50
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
		h.dispatchOutboxBatch(events)
		if len(events) < outboxBatch {
			return
		}
	}
}

// dispatchOutboxBatch 批量分发一批事件：消息与引用摘要各一次查询装载，
// 成功后用一条 DELETE 统一确认。
//
// 旧实现每事件 2 次查询（ByID + AttachReply）再 1 次 DELETE，一批 50 条就是
// 150 次往返；现在整批 2 次 SELECT + 1 次 DELETE。失败仍逐条回退退避，
// 顺序保持 Claim 的 id 升序，至少一次语义不变。
func (h *Hub) dispatchOutboxBatch(events []model.MessageOutbox) {
	ids := make([]uint64, 0, len(events))
	for i := range events {
		ids = append(ids, events[i].MessageID)
	}
	msgs, err := h.deps.Messages.ByIDs(ids)
	if err != nil {
		// 批量装载失败：逐条按失败退避（1s 起步），而不是让整批等到 2 分钟租约过期。
		slog.Warn("message outbox batch load failed", "count", len(events), "err", err.Error())
		h.failOutboxEvents(events, err)
		return
	}
	// 引用摘要一次装配（只对带 reply_to_id 的消息查一次）。
	// 失败不阻断主消息投递：引用块暂时缺失比整批消息不送达要好。
	h.attachReplyBatch(msgs)

	done := make([]uint64, 0, len(events))
	// 推送订阅查询按整批合并：每条消息一次 IN 查询会与消息速率相乘。
	var pushes []*pushItem
	for i := range events {
		ev := &events[i]
		msg := msgs[ev.MessageID]
		if msg == nil {
			// 消息已被物理清理：事件没有分发价值，随本批一起确认掉。
			done = append(done, ev.ID)
			continue
		}
		started := time.Now()
		if err := h.dispatchOutbox(ev, msg, &pushes); err != nil {
			metrics.ObserveOutboxDispatch(time.Since(started), true)
			slog.Warn("message outbox dispatch failed", "id", ev.ID, "msg", ev.MessageID, "err", err.Error())
			if ferr := h.deps.Outbox.Fail(ev.ID, ev.Attempts+1, err.Error()); ferr != nil {
				slog.Error("message outbox mark failed", "id", ev.ID, "err", ferr.Error())
			}
			continue
		}
		metrics.ObserveOutboxDispatch(time.Since(started), false)
		done = append(done, ev.ID)
	}
	h.flushPush(pushes)
	if len(done) == 0 {
		return
	}
	if derr := h.deps.Outbox.DoneBatch(done); derr != nil {
		// 删除失败不影响正确性：行留在 processing，租约到期后会重新分发，
		// 前端按消息 id / clientMsgId 去重，语义仍是至少一次。
		slog.Error("message outbox mark done batch", "count", len(done), "err", derr.Error())
	}
}

// failOutboxEvents 批量装载失败时的逐条退避，避免整批卡到租约过期。
func (h *Hub) failOutboxEvents(events []model.MessageOutbox, cause error) {
	for i := range events {
		if ferr := h.deps.Outbox.Fail(events[i].ID, events[i].Attempts+1, cause.Error()); ferr != nil {
			slog.Error("message outbox mark failed", "id", events[i].ID, "err", ferr.Error())
		}
	}
}

// attachReplyBatch 为一整批消息装配引用摘要（单条 IN 查询）。
func (h *Hub) attachReplyBatch(msgs map[uint64]*model.Message) {
	if len(msgs) == 0 {
		return
	}
	list := make([]model.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.ReplyToID != nil {
			list = append(list, *m)
		}
	}
	if len(list) == 0 {
		return
	}
	if err := h.deps.Messages.AttachReply(list); err != nil {
		slog.Warn("message outbox attach reply failed", "count", len(list), "err", err.Error())
		return
	}
	for i := range list {
		if m := msgs[uint64(list[i].ID)]; m != nil {
			m.ReplyTo = list[i].ReplyTo
		}
	}
}

// OutboxEnabled 表示当前 Hub 是否由 outbox worker 负责分发。
func (h *Hub) OutboxEnabled() bool {
	return h != nil && h.deps != nil && h.deps.Outbox != nil
}

// DispatchNow 在未启用 outbox 的环境（集成测试 / 降级）同步分发一条已落库消息。
// 调用方已经持有完整 msg，直接复用，不再按 id 回查一次（旧实现白白多一次 DB 往返）。
func (h *Hub) DispatchNow(msg *model.Message, memberIDs []uint, clientMsgID, pluginPayload string) {
	if h == nil || msg == nil {
		return
	}
	// 同步分发没有批量装载阶段，引用摘要在这里补一次（仅带引用的消息才查库）。
	// 这条路径原本由 dispatchOutbox 内部的 ByID+AttachReply 负责，改为复用调用方
	// 传入的 msg 后，只保留按需的引用查询，省掉一次按 id 回读整行。
	if msg.ReplyToID != nil && msg.ReplyTo == nil {
		one := []model.Message{*msg}
		if aErr := h.deps.Messages.AttachReply(one); aErr == nil {
			msg.ReplyTo = one[0].ReplyTo
		}
	}
	ev := model.NewMessageOutbox(memberIDs, msg.SenderID, clientMsgID, pluginPayload)
	ev.MessageID = uint64(msg.ID)
	ev.ConversationID = msg.ConversationID
	if err := h.dispatchOutbox(ev, msg, nil); err != nil {
		slog.Warn("message direct dispatch failed", "msg", msg.ID, "err", err.Error())
	}
}

// dispatchOutbox 分发单条事件。msg 由调用方提供（批量预取或刚落库的对象），
// 避免在本函数内再按 id 查一次库。pushBuf 非 nil 时离线推送只收集、由批量
// 调用方统一 flush；nil 时（DispatchNow）立即走单条推送。
func (h *Hub) dispatchOutbox(ev *model.MessageOutbox, msg *model.Message, pushBuf *[]*pushItem) error {
	if ev == nil {
		return nil
	}
	var recipients []uint
	if err := json.Unmarshal([]byte(ev.RecipientsJSON), &recipients); err != nil {
		return fmt.Errorf("decode recipients: %w", err)
	}
	if msg == nil {
		// 消息已被物理清理，事件没有分发价值。
		return nil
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
	if pushBuf != nil {
		if it := h.collectPush(others, msg); it != nil {
			*pushBuf = append(*pushBuf, it)
		}
	} else {
		h.notifyPush(others, msg)
	}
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
