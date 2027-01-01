package ws

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// 通话记录消息（msgType=call）：通话结束后由服务端写入双方所在的会话，
// 让「打了多久、跟谁打的」在聊天记录里可见，并可点击再次发起通话。
//
// 消息 content 是 JSON 快照（与 chatcard 同思路），字段：
//
//	{"peerId":7,"mediaType":"audio","seconds":93,"callerName":"张三"}
//
// callerName 是发起方的显示名称（昵称优先，退回用户名）：语音与视频通话记录都写这个字段，
// 不再写入发起方 uid（callerId）。记录归属哪一侧由消息本身的 senderId（= 发起方）决定。
//
// 为什么不落库成独立表：通话记录只用于展示与再次发起，挂在会话消息流里最自然，
// 也让「最近消息预览」与消息列表共用同一套逻辑。

// callRecordContent 通话记录消息的 JSON 内容。
type callRecordContent struct {
	// PeerID 对方用户 id（相对发起方）。
	PeerID uint `json:"peerId"`
	// MediaType audio / video。
	MediaType string `json:"mediaType"`
	// Seconds 通话时长（秒）。
	Seconds int `json:"seconds"`
	// CallerName 发起方显示名称（昵称优先，缺省退回用户名）。
	CallerName string `json:"callerName"`
}

// callRecordMessageType 是通话记录消息的 msgType。
const callRecordMessageType = "call"

// callRecordClientMsgID 生成通话记录消息的幂等键（client_msg_id）。
//
// messages.client_msg_id（以及 message_outbox.trigger_client_msg_id）是 VARCHAR(36)，
// 而 callId 是 36 位 UUID：直接拼 "call-<uuid>" 会变成 41 位，写库时报
// 「Data too long for column 'client_msg_id'」导致通话记录永远缺失。
// 这里把键压缩到 36 位以内，并保持「同一 callId → 同一键」的幂等语义。
func callRecordClientMsgID(callID string) string {
	const maxLen = 36
	clean := strings.TrimSpace(callID)
	if clean == "" {
		return "call-"
	}
	// 短 callId（测试数据、旧客户端）直接拼前缀
	if len("call-")+len(clean) <= maxLen {
		return "call-" + clean
	}
	// 36 位 UUID：去掉连字符后 "call" + 32 位 = 36 位，完整保留原 id（唯一且可回溯）
	compact := strings.ReplaceAll(clean, "-", "")
	if len("call")+len(compact) <= maxLen {
		return "call" + compact
	}
	// 仍超长（非标准 callId）：截断 + 短哈希，既满足列宽也保持唯一与幂等
	sum := sha256.Sum256([]byte(clean))
	hash := hex.EncodeToString(sum[:4])
	keep := maxLen - len("call-") - len(hash) - 1
	if keep < 0 {
		keep = 0
	}
	if len(compact) < keep {
		keep = len(compact)
	}
	return "call-" + compact[:keep] + "-" + hash
}

// callRecordPayload 把通话信息序列化成通话记录消息的 content JSON。
// 抽成独立函数便于单测（writeCallRecord 依赖数据库与 Hub 状态）。
func callRecordPayload(info callInfo, callerName string, seconds int) (string, error) {
	payload, err := json.Marshal(callRecordContent{
		PeerID:     info.toUID,
		MediaType:  info.mediaType,
		Seconds:    seconds,
		CallerName: strings.TrimSpace(callerName),
	})
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

// callRecordCallerName 取发起方的显示名称（昵称优先，缺省退回用户名）。
// 通话记录里写名称而不是 uid：用户看记录时直接可读，也避免历史记录因用户改名/删号
// 只剩一串数字。查不到用户时返回空串，由前端回落到会话成员名 / 占位文案。
func (h *Hub) callRecordCallerName(uid uint) string {
	if uid == 0 || h.deps == nil || h.deps.Users == nil {
		return ""
	}
	u, err := h.deps.Users.ByIDBasic(uid)
	if err != nil {
		slog.Warn("call record: resolve caller name failed", "uid", uid, "err", errText(err))
		return ""
	}
	if u == nil {
		return ""
	}
	if name := strings.TrimSpace(u.Nickname); name != "" {
		return name
	}
	return strings.TrimSpace(u.Username)
}

// shouldSkipCallRecord 是否跳过写通话记录：未接听（acceptedAt 为零）或时长不足 1 秒。
// 与 recordCallUsage 同一口径，避免留下「0 秒通话」的空记录。
func shouldSkipCallRecord(info callInfo, seconds int) bool {
	return info.acceptedAt.IsZero() || seconds < 1
}

// writeCallRecord 在会话里写一条通话记录消息并广播给会话成员。
//
// 只在「真正通话过」时写：未接听（acceptedAt 为零）不写，避免留下空记录。
// 失败只记日志：通话已经结束，记录写不进去不能反过来影响通话收尾。
func (h *Hub) writeCallRecord(info callInfo, seconds int) {
	if h.deps == nil || h.deps.Messages == nil || h.deps.Convs == nil {
		return
	}
	if shouldSkipCallRecord(info, seconds) {
		return
	}
	convID := info.convID
	if convID == 0 {
		// 发起时没带会话 id：按两人找到（或建）单聊会话再写记录。
		conv, _, err := h.deps.Convs.EnsureSingle(info.fromUID, info.toUID)
		if err != nil || conv == nil {
			slog.Warn("call record: resolve conversation failed", "err", errText(err))
			return
		}
		convID = conv.ID
	}
	// 通话记录写在单聊会话里；若发起时带的是别的会话（理论上不会），以会话成员为准。
	members, err := h.MemberUserIDsCached(convID)
	if err != nil || len(members) == 0 {
		slog.Warn("call record: resolve members failed", "conv", convID, "err", errText(err))
		return
	}
	payload, err := callRecordPayload(info, h.callRecordCallerName(info.fromUID), seconds)
	if err != nil {
		slog.Warn("call record: marshal failed", "err", err.Error())
		return
	}
	msg := &model.Message{
		ConversationID: convID,
		// SenderID 用发起方：记录归属在发起方一侧，与「谁发起谁留痕」一致。
		SenderID:    info.fromUID,
		ClientMsgID: callRecordClientMsgID(info.callID),
		MsgType:     callRecordMessageType,
		Content:     payload,
		CreatedAt:   time.Now(),
	}
	var outbox *model.MessageOutbox
	if h.OutboxEnabled() {
		outbox = model.NewMessageOutbox(members, msg.SenderID, msg.ClientMsgID, "")
	}
	if err := h.deps.Messages.CreateWithInbox(msg, members, outbox); err != nil {
		slog.Warn("call record: create failed", "err", err.Error(), "conv", convID)
		return
	}
	if outbox == nil {
		h.DispatchNow(msg, members, msg.ClientMsgID, "")
	} else {
		h.NotifyOutbox()
	}
}

// errText 把 error 转成可记录文本，nil 时返回空串。
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
