package ws

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// handleTyping 转发正在输入（不落库）。
func (h *Hub) handleTyping(c *Client, f *clientFrame) {
	if !h.requireMember(c, f.ConvID) {
		return
	}
	ids, err := h.MemberUserIDsCached(f.ConvID)
	if err != nil {
		return
	}
	h.ToUsers(withoutID(ids, c.UserID), ginH{"type": "typing", "convId": f.ConvID, "userId": c.UserID})
}

// handleRead 已读上报。
//
// 修复缺陷：此前只校验了 upToId != 0 与成员身份，未校验该消息是否属于本会话，
// 客户端上报 9e18 之类的伪造 ID 即可把 last_read_message_id 永久推到未来，
// 从而废掉撤回时的未读回退（RecallUnreadAdjust 以 last_read_message_id < msgID
// 为条件），并伪造「已读到最新」。现在落库前先按 id 反查消息，要求存在且
// ConversationID 与上报的 convId 一致，否则回 error 帧并丢弃。
func (h *Hub) handleRead(c *Client, f *clientFrame) {
	if f.UpToID == 0 || !h.requireMember(c, f.ConvID) {
		return
	}
	// upToId 归属校验：必须真实存在且属于本会话（防止伪造超大 ID 污染已读游标）。
	if h.deps == nil || h.deps.Messages == nil {
		return
	}
	// 归属校验只需要定位列，用 ByIDMeta 避开正文读放大（read 逐消息逐读者触发）
	msg, err := h.deps.Messages.ByIDMeta(uint(f.UpToID))
	if err != nil {
		slog.Error("ws read lookup", "err", err.Error(), "uid", c.UserID, "conv", f.ConvID)
		h.sendError(c, "服务器开小差了，请稍后再试")
		return
	}
	if msg == nil || msg.ConversationID != f.ConvID {
		slog.Warn("ws read rejected: upToId not in conversation",
			"uid", c.UserID, "conv", f.ConvID, "upToId", f.UpToID)
		h.sendError(c, "已读位置不合法")
		return
	}
	affected, err := h.deps.Messages.MarkRead(c.UserID, f.ConvID, f.UpToID)
	if err != nil {
		slog.Error("ws mark read", "err", err.Error())
		return
	}
	if affected == 0 {
		return
	}
	ids, err := h.MemberUserIDsCached(f.ConvID)
	if err != nil {
		return
	}
	// 广播给包括自己在内的所有端：同账号其他设备也要把未读清掉
	h.ToUsers(ids, ginH{
		"type": "read", "convId": f.ConvID, "userId": c.UserID, "upToId": f.UpToID,
	})
}

// handleRecall 撤回：本人 + 2 分钟内；未读接收者回退。
func (h *Hub) handleRecall(c *Client, f *clientFrame) {
	if f.MessageID == 0 {
		return
	}
	msg, err := h.deps.Messages.ByIDMeta(uint(f.MessageID))
	if err != nil || msg == nil || msg.SenderID != c.UserID || msg.AdminDeletedAt != nil {
		return
	}
	// 退群/被踢后不能再撤回：撤回会给当前成员广播 message_update，
	// 与 edit/reaction 一致，必须先校验当前成员身份。
	if member, mErr := h.deps.Convs.MemberOf(msg.ConversationID, c.UserID); mErr != nil || member == nil {
		h.sendError(c, "你已不在该会话中，无法撤回")
		return
	}
	// 撤回时限可配（0 表示禁止撤回）
	recallMinutes := store.DefaultOps().RecallMinutes
	if h.deps.Settings != nil {
		recallMinutes = h.deps.Settings.Ops().RecallMinutes
	}
	if recallMinutes <= 0 {
		h.sendError(c, "本站已关闭消息撤回")
		return
	}
	if time.Since(msg.CreatedAt) > time.Duration(recallMinutes)*time.Minute {
		h.sendError(c, fmt.Sprintf("超过 %d 分钟，无法撤回", recallMinutes))
		return
	}
	// 幂等：已经撤回过的直接返回，既不重复扣未读、也不重复广播
	changed, recalledAt, err := h.deps.Messages.RecallWithUnreadAdjust(
		msg.ID, msg.ConversationID, c.UserID, uint64(msg.ID))
	if err != nil {
		slog.Error("ws recall", "err", err.Error())
		return
	}
	if !changed {
		return
	}
	slog.Info("message recalled", "msg", msg.ID, "conv", msg.ConversationID, "by", c.UserID)
	ids, err := h.MemberUserIDsCached(msg.ConversationID)
	if err != nil {
		return
	}
	// 广播带上服务端撤回时间：所有端用同一个时间点计算「提示显示满 3 分钟」
	h.ToUsers(ids, ginH{
		"type":       "recall",
		"messageId":  msg.ID,
		"convId":     msg.ConversationID,
		"recalledAt": recalledAt.UTC().Format(time.RFC3339Nano),
	})
}

// handleDelivered 单聊送达回执：接收方客户端确认已收到，转发给发送者用于展示「已送达」。
func (h *Hub) handleDelivered(c *Client, f *clientFrame) {
	if f.MessageID == 0 || h.deps == nil || h.deps.Messages == nil {
		return
	}
	msg, err := h.deps.Messages.ByIDMeta(uint(f.MessageID))
	if err != nil || msg == nil || msg.SenderID == c.UserID {
		return
	}
	if !h.requireMember(c, msg.ConversationID) {
		return
	}
	conv, err := h.deps.Convs.ByID(msg.ConversationID)
	if err != nil || conv == nil || conv.Type != 1 {
		return
	}
	h.ToUsers([]uint{msg.SenderID}, ginH{
		"type": "message_delivered", "messageId": msg.ID, "convId": msg.ConversationID,
		"userId": c.UserID,
	})
}

// handleEdit 编辑自己的文本消息：5 分钟内、未撤回、仅文本。
func (h *Hub) handleEdit(c *Client, f *clientFrame) {
	if f.MessageID == 0 || h.deps == nil || h.deps.Messages == nil {
		return
	}
	// 编辑只校验归属 / 类型 / 时间，不读正文：ByIDMeta 不拉最多 5000 字的
	// content（edit 是逐条人工操作，仍省一次大字段传输与序列化）。
	msg, err := h.deps.Messages.ByIDMeta(uint(f.MessageID))
	if err != nil {
		slog.Error("ws edit lookup", "err", err.Error(), "uid", c.UserID)
		h.sendError(c, "服务器开小差了，请稍后再试")
		return
	}
	if msg == nil || msg.SenderID != c.UserID {
		h.sendError(c, "只能编辑自己的消息")
		return
	}
	if msg.IsRecalled {
		h.sendError(c, "已撤回的消息不能编辑")
		return
	}
	if msg.AdminDeletedAt != nil {
		h.sendError(c, "消息已被删除，不能编辑")
		return
	}
	if msg.MsgType != "text" {
		h.sendError(c, "只有文本消息可以编辑")
		return
	}
	if time.Since(msg.CreatedAt) > EditWindow {
		h.sendError(c, "超过 5 分钟，无法编辑")
		return
	}
	// 成员行一次取足：此前 requireMember + 下方 MemberOf 各查一次，重复两次。
	member, ok := h.memberForFrame(c, msg.ConversationID)
	if !ok {
		return
	}
	if h.memberMuted(member) {
		h.sendError(c, "你已被禁言，暂时不能编辑消息")
		return
	}
	if conv, cErr := h.deps.Convs.ByID(msg.ConversationID); cErr == nil && conv != nil && conv.MuteAll &&
		!h.deps.Convs.CanBypassMuteAll(conv, member) {
		h.sendError(c, "群已开启全员禁言，只有群主和管理员可以编辑消息")
		return
	}
	ops := store.DefaultOps()
	if h.deps.Settings != nil {
		ops = h.deps.Settings.Ops()
	}
	maxLen := ops.MaxMessageLength
	cipher := isEncryptedContent(f.Content)
	if cipher {
		if len(f.Content) < 5 || len(f.Content) > maxCipherContentBytes {
			h.sendError(c, "加密消息内容不合法或过大")
			return
		}
	} else if !validPlainContentLength(f.Content, maxLen) {
		h.sendError(c, fmt.Sprintf("消息需为 1-%d 个字符", maxLen))
		return
	}
	content := f.Content
	if !cipher && hitBlockedWord(ops.BlockedWords, content) {
		h.sendError(c, "消息包含敏感词，请修改后重发")
		return
	}
	now, err := h.deps.Messages.UpdateContent(msg.ID, content)
	if err != nil {
		if errors.Is(err, store.ErrMessageGone) {
			h.sendError(c, "消息已撤回或被删除，不能编辑")
			return
		}
		slog.Error("ws edit update", "err", err.Error(), "msg", msg.ID)
		h.sendError(c, "服务器开小差了，请稍后再试")
		return
	}
	ids, err := h.MemberUserIDsCached(msg.ConversationID)
	if err != nil {
		return
	}
	h.ToUsers(ids, ginH{
		"type":     "message_update",
		"id":       msg.ID,
		"convId":   msg.ConversationID,
		"content":  content,
		"editedAt": now.UTC().Format(time.RFC3339Nano),
	})
	slog.Debug("message edited", "msg", msg.ID, "conv", msg.ConversationID, "uid", c.UserID)
}

// handleReaction 表情回应：每人每条消息最多一个表情；action=set|remove。
func (h *Hub) handleReaction(c *Client, f *clientFrame) {
	if f.MessageID == 0 || h.deps == nil || h.deps.Messages == nil {
		return
	}
	msg, err := h.deps.Messages.ByIDMeta(uint(f.MessageID))
	if err != nil || msg == nil || msg.IsRecalled || msg.AdminDeletedAt != nil {
		return
	}
	if !h.requireMember(c, msg.ConversationID) {
		return
	}
	emoji := strings.TrimSpace(f.Emoji)
	if n := utf8.RuneCountInString(emoji); n < 1 || n > 4 {
		h.sendError(c, "表情不合法")
		return
	}
	ids, err := h.MemberUserIDsCached(msg.ConversationID)
	if err != nil {
		return
	}
	if f.Action == "remove" {
		if err := h.deps.Messages.RemoveReaction(msg.ID, c.UserID); err != nil {
			slog.Error("ws reaction remove", "err", err.Error())
			return
		}
		h.ToUsers(ids, ginH{
			"type": "reaction", "messageId": msg.ID, "convId": msg.ConversationID,
			"emoji": emoji, "userId": c.UserID, "action": "remove",
		})
		return
	}
	before, err := h.deps.Messages.SetReaction(msg.ID, c.UserID, emoji)
	if err != nil {
		slog.Error("ws reaction set", "err", err.Error())
		h.sendError(c, "服务器开小差了，请稍后再试")
		return
	}
	// 已经就是这个表情：幂等，不重复广播
	if before == emoji {
		return
	}
	h.ToUsers(ids, ginH{
		"type": "reaction", "messageId": msg.ID, "convId": msg.ConversationID,
		"emoji": emoji, "before": before, "userId": c.UserID, "action": "set",
	})
}
