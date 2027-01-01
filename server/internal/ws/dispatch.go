package ws

import (
	"encoding/json"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"golang.org/x/time/rate"
)

// EditWindow 消息编辑时限（与前端 canEdit 的判断保持一致）。
const EditWindow = 5 * time.Minute

// 合并转发卡片是结构化快照（content 存 JSON），20 条摘要远超普通文本上限，
// 用独立上限；字节数仍受 serve.go 的 64KB 帧限制兜底。数值与前端
// web/src/components/chat/mergeCard.ts 的预算对齐（前端留了余量）。
const (
	maxCardContentChars = 12000
	maxCardContentBytes = 60000
	maxCardItems        = 20
)

// 非聊天上行帧限流阈值（F2）：前端 typing 每 2 秒至多一帧（MessageComposer
// 节流）、read 带已上报水位去重、recall/edit/reaction/delivered 均为人类操作
// 或被动回执频率，20 帧/秒 + 突发 40 只会命中脚本刷帧，不会误伤正常使用。
const (
	// frameRate/frameBurst 是每连接所有上行帧的硬上限（含 chat）。
	frameRate  = rate.Limit(40)
	frameBurst = 80

	ctrlFrameRate  = rate.Limit(20)
	ctrlFrameBurst = 40
	// connStateTTL 连接级复核结果复用窗口：封禁 / 重置密码 / 强制下线均由
	// KickUser 立即断连兜底（handler/admin.go、auth.go），这里只是把防御性
	// 复核从「每帧一次查库」降频，不改变安全语义。
	connStateTTL = 5 * time.Second
)

// allowCtrlFrame 非聊天上行帧每连接令牌桶。Dispatch 只由 readPump 串行调用，
// 惰性创建不存在并发竞争。
func (c *Client) allowCtrlFrame() bool {
	if c.ctrl == nil {
		c.ctrl = rate.NewLimiter(ctrlFrameRate, ctrlFrameBurst)
	}
	return c.ctrl.Allow()
}

// allowFrame 所有上行帧的统一入口限流：必须在 Unmarshal / 解压前执行。
func (c *Client) allowFrame() bool {
	if c.frame == nil {
		c.frame = rate.NewLimiter(frameRate, frameBurst)
	}
	return c.frame.Allow()
}

// 上行帧（§7）：宽松解析，按 type 路由。
type clientFrame struct {
	Type        string `json:"type"`
	ConvID      uint   `json:"convId"`
	ClientMsgID string `json:"clientMsgId"`
	Content     string `json:"content"`
	MsgType     string `json:"msgType"`
	UpToID      uint64 `json:"upToId"`
	MessageID   uint64 `json:"messageId"`
	// ReplyToID 引用消息 id；Mentions 被 @ 的用户 id（均为可选）
	ReplyToID *uint64 `json:"replyToId"`
	Mentions  []uint  `json:"mentions"`
	// Forwarded 标记这是一条转发消息（只影响展示，不改变投递逻辑）
	Forwarded bool `json:"forwarded"`
	// Emoji / Action 用于表情回应：action=set|remove
	Emoji  string `json:"emoji"`
	Action string `json:"action"`
	// 通话信令（§3.3.1）：callId 一路通话 ID；toUserId / mediaType 用于 invite；
	// sdp / candidate 为 WebRTC 信令载荷。目标设备由服务端按 callId 与发送方身份推导。
	CallID    string `json:"callId"`
	ToUserID  uint   `json:"toUserId"`
	MediaType string `json:"mediaType"`
	SDP       string `json:"sdp"`
	Candidate string `json:"candidate"`
	// Seconds 通话进行中上报的已用秒数（call.usage），用于挂断结算时去重。
	Seconds uint32 `json:"seconds"`
	// Video 通话中一方上报自己的摄像头/屏幕共享是否开启（call.video-state）。
	Video bool `json:"video"`
	// Protocol / Port / CandidateType / RelayKind：call.transport 上报的当前媒体连接信息。
	Protocol      string `json:"protocol"`
	Port          int    `json:"port"`
	CandidateType string `json:"candidateType"`
	RelayKind     string `json:"relayKind"`
	// call.diag：服务器中转（SFU）连接失败时的重试进度与诊断信息（原样转发给对端，
	// 用于双方同步「正在重试 n/10」提示与最终失败时的责任划分）。
	Phase    string `json:"phase"`
	Attempt  int    `json:"attempt"`
	Reason   string `json:"reason"`
	HasRelay *bool  `json:"hasRelay"`
	RelayMs  int    `json:"relayMs"`
	Score    int    `json:"score"`
	// Agent 运行时：agent.invoke 带 agentId；agent.cancel/agent.approve 带 runId/approvalId。
	AgentID    uint64 `json:"agentId"`
	RunID      uint64 `json:"runId"`
	ApprovalID uint64 `json:"approvalId"`
	Decision   string `json:"decision"`
}

// Dispatch 上行帧路由：先复核连接状态，再按类型分发。
//
// 修复缺陷：此前只有 chat 帧做封禁 / token_version 复核，被封禁或强制下线的
// 用户仍可用 typing/read/recall/edit/reaction/delivered 等帧继续写库与广播。
// 现在所有上行帧（含 ping）都先走连接级复核，失败即回 error 帧并断开。
//
// 修复缺陷（F2）：除 chat 外的上行帧此前零限流，认证用户单连接即可高频驱动
// 查库与全员广播。typing/read/recall/edit/reaction/delivered 六类帧、通话信令、
// ping 与未知类型帧都先过每连接令牌桶再分发（后两者虽无库操作，但会回写帧，
// 同样可被脚本放大）。
func (h *Hub) Dispatch(c *Client, data []byte) {
	var f clientFrame
	if err := json.Unmarshal(data, &f); err != nil {
		h.sendError(c, "帧格式错误")
		return
	}
	if !h.checkConnState(c, f.ConvID) {
		return
	}
	switch f.Type {
	case "ping":
		// ping 回帧会触发一次网络写；不设限时客户端可高频刷 ping 放大写压力。
		// 心跳 25s 一次，20/s 的桶不会误伤；超限直接丢弃，不回 error。
		if !c.allowCtrlFrame() {
			return
		}
		c.trySend(mustJSON(ginH{"type": "pong"}))
	case "chat":
		h.handleChat(c, &f)
	case "typing", "read", "recall", "edit", "reaction", "delivered":
		if !c.allowCtrlFrame() {
			// typing/read/delivered 是尽力而为的信号（下一条自然帧会补上），
			// 静默丢弃，避免错误帧在前端刷 toast；recall/edit/reaction 是
			// 用户显式操作，回 error 帧给出反馈。
			if f.Type == "recall" || f.Type == "edit" || f.Type == "reaction" {
				h.sendError(c, "操作过于频繁，请稍后再试")
			}
			return
		}
		h.dispatchControl(c, &f)
	case "call.invite", "call.accept", "call.reject", "call.offer", "call.answer", "call.ice", "call.hangup", "call.usage", "call.switch", "call.video-state", "call.transport", "call.diag":
		// 通话信令同走控制帧令牌桶（20/s + burst 40，trickle ICE 足够）：
		// 被限流时静默丢弃，下一帧 candidate 会补上，避免刷 toast。
		if !c.allowCtrlFrame() {
			return
		}
		h.dispatchCall(c, &f)
	case "call.group.join", "call.group.leave", "call.group.offer", "call.group.answer", "call.group.cand", "call.group.relay", "call.group.invite":
		// 群聊语音通话信令（mesh）：同一控制帧令牌桶。
		if !c.allowCtrlFrame() {
			return
		}
		h.dispatchGroupCall(c, &f)
	case "agent.invoke", "agent.cancel", "agent.approve":
		// Agent 触发与取消：同一控制帧桶；触发还要再走消息限流（handleChat 内）。
		if !c.allowCtrlFrame() {
			if f.Type == "agent.invoke" {
				h.sendAgentInvokeError(c, &f, "操作过于频繁，请稍后再试")
			}
			return
		}
		switch f.Type {
		case "agent.invoke":
			h.handleAgentInvoke(c, &f)
		case "agent.cancel":
			h.handleAgentCancel(c, &f)
		default:
			h.handleAgentApprove(c, &f)
		}
	default:
		// 未知类型每帧回一个 error，同样是可被脚本放大的写压力，纳入同一令牌桶。
		if !c.allowCtrlFrame() {
			return
		}
		h.sendError(c, "未知帧类型")
	}
}

// dispatchControl 已过限流的控制帧路由。
func (h *Hub) dispatchControl(c *Client, f *clientFrame) {
	switch f.Type {
	case "typing":
		h.handleTyping(c, f)
	case "read":
		h.handleRead(c, f)
	case "recall":
		h.handleRecall(c, f)
	case "edit":
		h.handleEdit(c, f)
	case "reaction":
		h.handleReaction(c, f)
	case "delivered":
		h.handleDelivered(c, f)
	}
}

// sendError 回 error 帧。clientMsgID 可选（F33）：chat 发送被拒时原样回传被拒
// 帧的 clientMsgId（camelCase，与 message 帧一致），前端据此把对应的乐观消息
// 立即置为失败，而不用等 8 秒超时兜底；其余帧不携带该字段。
func (h *Hub) sendError(c *Client, reason string, clientMsgID ...string) {
	frame := ginH{"type": "error", "reason": reason}
	if len(clientMsgID) > 0 && clientMsgID[0] != "" {
		frame["clientMsgId"] = clientMsgID[0]
	}
	c.trySend(mustJSON(frame))
}

func messageFrame(m *model.Message, clientMsgID string) ginH {
	from := ginH{"id": m.SenderID}
	if m.SenderKind == "agent" {
		// Agent 不是 users 行：from.id=0，昵称/头像色用发送时快照，
		// 前端据 kind=agent 走独立渲染分支，不去成员表查 senderId。
		from["kind"] = "agent"
		if m.SenderAgentID != nil {
			from["agentId"] = *m.SenderAgentID
		}
		from["nickname"] = m.SenderAgentName
		from["avatarColor"] = m.SenderAgentAvatarColor
	}
	frame := ginH{
		"type":      "message",
		"id":        m.ID,
		"convId":    m.ConversationID,
		"from":      from,
		"content":   m.Content,
		"msgType":   m.MsgType,
		"createdAt": m.CreatedAt,
	}
	if clientMsgID != "" {
		frame["clientMsgId"] = clientMsgID
	}
	// 引用摘要随帧下发：接收方不用再回查，直接能渲染引用块
	if m.ReplyTo != nil {
		frame["replyTo"] = m.ReplyTo
	}
	if m.ReplyToID != nil {
		frame["replyToId"] = *m.ReplyToID
	}
	if len(m.Mentions) > 0 {
		frame["mentions"] = m.Mentions
	}
	if m.Forwarded {
		frame["forwarded"] = true
	}
	return frame
}

func ukey(uid uint) string {
	// 稳定字符串 key（避免 rune 转换歧义）
	const digits = "0123456789"
	if uid == 0 {
		return "u0"
	}
	buf := [20]byte{}
	i := len(buf)
	for uid > 0 {
		i--
		buf[i] = digits[uid%10]
		uid /= 10
	}
	return "u" + string(buf[i:])
}
