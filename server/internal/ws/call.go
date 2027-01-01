package ws

import (
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/sfutoken"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// 通话信令只做中继与状态校验：媒体流端到端走浏览器 RTCPeerConnection，
// 服务端不落库、不解码、不记录通话内容（后端需求规格 §3.3.1）。
const (
	callInviteTTL = 60 * time.Second // 未接听自动超时
	// callMaxTTL 未接听通话的兜底清理（正常挂断会提前删除）。
	callMaxTTL = 5 * time.Minute
	// callMaxActiveTTL 已接听通话的兜底清理。不能用 callMaxTTL：gcLocked 在
	// add/snapshot 时全局触发，超过 5 分钟的**正常**通话会被静默删除，
	// 之后挂断查不到状态，双方收不到 call.ended、忙线也提前释放。
	callMaxActiveTTL = 12 * time.Hour
	// callInviteCooldown 同一主叫对被叫的呼叫冷却：挂断/拒绝后立即重呼是
	// 典型的呼死骚扰，且每次都会让对方响铃。冷却期内直接拒绝，间隔足够被叫反应。
	callInviteCooldown = 5 * time.Second
)

// callInfo 一路通话的内存状态。
type callInfo struct {
	// callID 通话 ID（同时用于生成通话记录消息的 clientMsgId，保证幂等）。
	callID     string
	fromUID    uint
	fromSID    string // 发起设备的 sid：answer/ice/accept 精确回传给它
	toUID      uint
	toSID      string // 接听设备的 sid：accept 时填充，offer/ice 精确回传给它
	created    time.Time
	timer      *time.Timer // 60s 未接超时；accept 后停止
	acceptedAt time.Time   // 接听时刻（配额计时起点）
	// convID 通话所在会话（发起时带的会话 id；0 表示未指定）。
	// 通话结束后要在这个会话里留一条通话记录消息。
	convID uint
	// mediaType 通话媒体类型（audio / video），用于通话记录展示。
	mediaType string
	// fromTransport / toTransport 双方最近一次上报的传输信息（协议/端口/候选类型/中转类型）。
	// 仅在后台「通话管理」展示用，未上报时为零值（fresh() 为 false）。
	fromTransport callTransport
	toTransport   callTransport
}

// callManager 通话状态：callID -> 状态，uid -> callID（忙线判定）。
// 单实例内存态；多实例不共享（二期边界，见设计文档 §7）。
type callManager struct {
	mu    sync.Mutex
	calls map[string]*callInfo
	byUID map[uint]string
	// cooldowns 主叫→被叫的冷却截止时刻：仅在对方挂断/拒接后设置，
	// 防止「挂断即重呼」的呼死骚扰（超时/掉线不冷却，重连后可立即重呼）。
	cooldowns map[callPair]time.Time
}

// callPair 呼叫冷却键（方向敏感：只约束同一主叫重复骚扰同一被叫）。
type callPair struct{ from, to uint }

func newCallManager() *callManager {
	return &callManager{
		calls:     map[string]*callInfo{},
		byUID:     map[uint]string{},
		cooldowns: map[callPair]time.Time{},
	}
}

// add 登记一路通话；callId 已存在或任一方忙时返回 false。
// callId 必须服务端校验去重：客户端可控的 ID 若重复 add 会覆盖旧状态并留下永久忙线。
func (m *callManager) add(id string, from, to uint, fromSID string, timer *time.Timer, convID uint, mediaType string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gcLocked()
	if _, exists := m.calls[id]; exists {
		return false
	}
	if _, busy := m.byUID[from]; busy {
		return false
	}
	if _, busy := m.byUID[to]; busy {
		return false
	}
	m.calls[id] = &callInfo{
		callID: id, fromUID: from, fromSID: fromSID, toUID: to,
		created: time.Now(), timer: timer, convID: convID, mediaType: mediaType,
	}
	m.byUID[from] = id
	m.byUID[to] = id
	return true
}

// inviteTooSoon 该主叫对被叫是否仍处于呼叫冷却期（对方刚挂断/拒接）。
func (m *callManager) inviteTooSoon(from, to uint) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gcLocked()
	return time.Now().Before(m.cooldowns[callPair{from, to}])
}

// coolDown 对方挂断/拒接后给该主叫→被叫方向加冷却，抑制立即重呼。
func (m *callManager) coolDown(from, to uint) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cooldowns[callPair{from, to}] = time.Now().Add(callInviteCooldown)
}

// snapshot 返回通话状态副本（调用方读到的字段不会被后续写操作改动）。
func (m *callManager) snapshot(id string) (callInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gcLocked()
	info, ok := m.calls[id]
	if !ok {
		return callInfo{}, false
	}
	return *info, true
}

// setToSID 记录接听设备 sid，幂等：已有接听设备时返回 false（多端重复接听忽略）。
func (m *callManager) setToSID(id, sid string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	info := m.calls[id]
	if info == nil || info.toSID != "" {
		return false
	}
	info.toSID = sid
	return true
}

// markAccepted 记录被叫接听时刻，作为配额计时的起点。
func (m *callManager) markAccepted(id string, t time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.calls[id]
	if !ok || !info.acceptedAt.IsZero() {
		return
	}
	info.acceptedAt = t
	m.calls[id] = info
}

// findByDevice 找出指定用户/设备参与的通话，供断线清理。
// 主叫设备断开：未接听（fromSID 匹配）或已建立通话（任一侧 sid 匹配）都要结束；
// 被叫只在自己接听设备上断开时才结束（其它在线设备不应影响）。
func (m *callManager) findByDevice(uid uint, sid string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gcLocked()
	var out []string
	for id, info := range m.calls {
		if uid == info.fromUID && info.fromSID == sid {
			out = append(out, id)
		} else if uid == info.toUID && info.toSID == sid {
			out = append(out, id)
		}
	}
	return out
}

// setTransport 记录某一方上报的传输信息（uid 必须是通话参与方）。
func (m *callManager) setTransport(id string, uid uint, t callTransport) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info := m.calls[id]
	if info == nil {
		return
	}
	switch uid {
	case info.fromUID:
		info.fromTransport = t
	case info.toUID:
		info.toTransport = t
	}
}

// setMediaType 通话中切换媒体类型（语音 <-> 视频）；通话不存在时返回 false。
func (m *callManager) setMediaType(id, mediaType string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	info := m.calls[id]
	if info == nil {
		return false
	}
	info.mediaType = mediaType
	return true
}

// snapshotAll 返回全部单聊通话的状态副本（后台统计 / 管理端批量断开用）。
func (m *callManager) snapshotAll() []callInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gcLocked()
	out := make([]callInfo, 0, len(m.calls))
	for _, info := range m.calls {
		out = append(out, *info)
	}
	return out
}

// remove 删除通话并释放双方忙线。
func (m *callManager) remove(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if info := m.calls[id]; info != nil {
		if info.timer != nil {
			info.timer.Stop()
		}
		delete(m.byUID, info.fromUID)
		delete(m.byUID, info.toUID)
	}
	delete(m.calls, id)
}

// gcLocked 清理僵尸通话（持有 mu 时调用）：未接听超过 callMaxTTL，或已接听
// 超过 callMaxActiveTTL（防御性兜底，正常挂断 / 断线都会提前删除）。
// 并清掉早已过期的呼叫冷却记录，避免 map 随用户对无限增长。
func (m *callManager) gcLocked() {
	now := time.Now()
	for id, info := range m.calls {
		ttl := callMaxTTL
		if info.toSID != "" {
			ttl = callMaxActiveTTL
		}
		if now.Sub(info.created) > ttl {
			if info.timer != nil {
				info.timer.Stop()
			}
			delete(m.byUID, info.fromUID)
			delete(m.byUID, info.toUID)
			delete(m.calls, id)
		}
	}
	for k, until := range m.cooldowns {
		if now.After(until) {
			delete(m.cooldowns, k)
		}
	}
}

// ToSid 向指定用户的指定设备（sid）发帧；没有匹配连接时静默返回。
// 与 kickSessionLocal（hub.go）同构：只序列化一次，锁内 trySend，不持锁做网络操作。
func (h *Hub) ToSid(userID uint, sid string, frame any) bool {
	data, err := json.Marshal(frame)
	if err != nil {
		slog.Error("ws marshal call frame", "err", err.Error())
		return false
	}
	if sid == "" {
		return false
	}
	s := h.shards[userID%ShardCount]
	s.mu.RLock()
	defer s.mu.RUnlock()
	for c := range s.conns[userID] {
		if c.sid == sid {
			c.trySend(data)
			return true
		}
	}
	return false
}

// ToUserExcept 向指定用户除某设备外的全部连接发帧。
// accept 时通知被叫其它设备停止响铃；与 ToSid 同构：只序列化一次，锁内 trySend。
func (h *Hub) ToUserExcept(userID uint, exceptSID string, frame any) {
	data, err := json.Marshal(frame)
	if err != nil {
		slog.Error("ws marshal call frame", "err", err.Error())
		return
	}
	s := h.shards[userID%ShardCount]
	s.mu.RLock()
	defer s.mu.RUnlock()
	for c := range s.conns[userID] {
		if c.sid != exceptSID {
			c.trySend(data)
		}
	}
}

// finishCall 结束一路通话的公共收尾：清理状态 + 向双方全部连接广播 ended。
// 挂断 / 超时 / 断线走这里；拒绝是另一种语义（给主叫 rejected），单独处理。
func (h *Hub) finishCall(id string, info callInfo, reason string) {
	h.recordCallUsage(info)
	// 通话记录：只有真正通话过（已接听且时长 ≥1s）才留痕，未接听不写。
	if !info.acceptedAt.IsZero() {
		h.writeCallRecord(info, int(time.Since(info.acceptedAt).Seconds()))
	}
	h.calls.remove(id)
	// 任一方主动挂断才加冷却；超时/掉线属于自然结束，重连或重试应放行。
	if reason == "hangup" {
		h.calls.coolDown(info.fromUID, info.toUID)
	}
	frame := ginH{"type": "call.ended", "callId": id, "reason": reason}
	h.ToUsers([]uint{info.fromUID}, frame)
	h.ToUsers([]uint{info.toUID}, frame)
}

// endCall 按 callId 结束通话（挂断 / 拒绝 / 超时）。
func (h *Hub) endCall(id, reason string) {
	if info, ok := h.calls.snapshot(id); ok {
		h.finishCall(id, info, reason)
	}
}

// endCallForDevice 设备断开时结束其参与的通话（对端会收到 ended）。
func (h *Hub) endCallForDevice(uid uint, sid, reason string) {
	for _, id := range h.calls.findByDevice(uid, sid) {
		if info, ok := h.calls.snapshot(id); ok {
			h.finishCall(id, info, reason)
		}
	}
}

// dispatchCall 通话信令路由（已过控制帧令牌桶）。
// 站长可在后台关闭通话：关闭后所有 call.* 信令被拒，不只是隐藏前端入口。
func (h *Hub) dispatchCall(c *Client, f *clientFrame) {
	if h.deps != nil && h.deps.Settings != nil && !h.deps.Settings.Ops().CallEnabled {
		c.trySend(mustJSON(ginH{"type": "error", "reason": "站点已关闭语音/视频通话"}))
		return
	}
	switch f.Type {
	case "call.invite":
		h.handleCallInvite(c, f)
	case "call.accept":
		h.handleCallAccept(c, f)
	case "call.reject":
		h.handleCallReject(c, f)
	case "call.offer", "call.answer", "call.ice":
		h.handleCallSignal(c, f)
	case "call.hangup":
		h.handleCallHangup(c, f)
	case "call.usage":
		h.handleCallUsage(c, f)
	case "call.switch":
		h.handleCallSwitch(c, f)
	case "call.video-state":
		h.handleCallVideoState(c, f)
	case "call.transport":
		h.handleCallTransport(c, f)
	case "call.diag":
		h.handleCallDiag(c, f)
	}
}

// handleCallTransport 记录前端上报的当前媒体连接传输信息（协议/端口/候选类型/中转类型）。
// 单聊按 callId 匹配单聊通话；否则按群聊通话匹配（群成员上报）。
func (h *Hub) handleCallTransport(c *Client, f *clientFrame) {
	if f.CallID == "" {
		return
	}
	t := callTransport{
		Protocol:      normalizeTransportProtocol(f.Protocol),
		Port:          f.Port,
		CandidateType: normalizeCandidateType(f.CandidateType),
		RelayKind:     normalizeRelayKind(f.RelayKind),
	}
	// 端口范围防御：非法值直接丢弃上报（避免后台展示异常数字）
	if t.Port < 0 || t.Port > 65535 {
		t.Port = 0
	}
	if _, ok := h.calls.snapshot(f.CallID); ok {
		h.reportCallTransport(f.CallID, c.UserID, t)
		return
	}
	h.reportGroupCallTransport(f.CallID, c.UserID, t)
}

func normalizeTransportProtocol(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "tcp":
		return "tcp"
	case "udp":
		return "udp"
	default:
		return ""
	}
}

func normalizeCandidateType(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "host":
		return "host"
	case "srflx":
		return "srflx"
	case "prflx":
		return "prflx"
	case "relay":
		return "relay"
	default:
		return ""
	}
}

func normalizeRelayKind(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "turn":
		return "turn"
	case "sfu":
		return "sfu"
	case "none":
		return "none"
	default:
		return ""
	}
}

// handleCallSwitch 通话中切换媒体类型（语音 <-> 视频）。
//
// 语音转视频：校验双方视频时长额度 → 更新通话媒体类型 → 广播 call.switched，
// 并为双方各签发一枚新的 SFU 房间令牌（call.sfu）。
// 视频转语音：校验双方语音额度 → 更新媒体类型 → 广播 call.switched；TURN 凭据由
// 前端重新调用 /api/call/config 领取（旧凭据不再使用）。
func (h *Hub) handleCallSwitch(c *Client, f *clientFrame) {
	info, _, ok := h.callPeer(c, f.CallID)
	if !ok || info.toSID == "" || info.acceptedAt.IsZero() {
		return
	}
	target := f.MediaType
	if target != "video" && target != "audio" {
		return
	}
	if target == info.mediaType {
		return
	}
	// 双方都需要有目标媒体类型的剩余额度
	for _, uid := range []uint{info.fromUID, info.toUID} {
		if _, ok := h.callQuotaRemaining(uint64(uid), target); !ok {
			if uid == c.UserID {
				h.sendError(c, "本月通话时长已用尽！")
			} else {
				h.sendError(c, "对方本月通话时长已用尽！")
			}
			return
		}
	}
	if !h.calls.setMediaType(f.CallID, target) {
		return
	}
	// 先把已发生的时长按旧媒体类型结算，再把计时起点重置为切换时刻（之后按新媒体类型计）。
	h.recordCallUsage(info)
	h.calls.markAccepted(f.CallID, time.Now())
	h.ToUsers([]uint{info.fromUID, info.toUID}, ginH{
		"type": "call.switched", "callId": f.CallID, "mediaType": target, "by": c.UserID,
	})
	// 无论切到视频还是语音都补发 SFU 令牌：视频通话本来就需要；语音通话在「强制中继
	// 拿不到 TURN」时会改走 SFU 服务器中转（见前端 loadIceConfig），同样需要令牌。
	// 分别为两位参与者各签发一枚绑定其自身 uid 的房间令牌（同一枚令牌不能复用给双方）。
	if token, err := h.sfuToken(f.CallID, info.fromUID); err == nil {
		h.ToSid(info.fromUID, info.fromSID, ginH{"type": "call.sfu", "callId": f.CallID, "token": token})
	}
	if token, err := h.sfuToken(f.CallID, info.toUID); err == nil {
		h.ToSid(info.toUID, info.toSID, ginH{"type": "call.sfu", "callId": f.CallID, "token": token})
	}
}

// handleCallDiag 转发一端的连接失败重试 / 诊断信息给对端设备。
//
// 服务器中转（SFU）连接失败时两端各自重试最多 10 次：每次失败发 phase=retry（对端据此
// 同步提示「对方第 n/10 次重连」），10 次都失败后发 phase=final（带本端是否拿到 TURN 中继
// 候选、耗时与健康分），双方拿到彼此诊断后按同一规则判定问题出在哪一方。
// 服务端只做字段校验与定向转发（只发给本次通话的另一方设备），不落库、不参与判定。
func (h *Hub) handleCallDiag(c *Client, f *clientFrame) {
	info, peerUID, ok := h.callPeer(c, f.CallID)
	if !ok || info.toSID == "" {
		return
	}
	targetSID := ""
	if c.UserID == info.fromUID {
		targetSID = info.toSID
	} else if c.sid == info.toSID {
		targetSID = info.fromSID
	}
	if targetSID == "" {
		return
	}
	phase := f.Phase
	if phase != "retry" && phase != "final" {
		return
	}
	attempt := f.Attempt
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 100 {
		attempt = 100
	}
	reason := []rune(strings.TrimSpace(f.Reason))
	if len(reason) > 120 {
		reason = reason[:120]
	}
	relayMs := f.RelayMs
	if relayMs < 0 {
		relayMs = 0
	}
	if relayMs > 60000 {
		relayMs = 60000
	}
	score := f.Score
	if score < 0 {
		score = 0
	}
	if score > 100000 {
		score = 100000
	}
	frame := ginH{
		"type": "call.diag", "callId": f.CallID, "fromUserId": c.UserID,
		"phase": phase, "attempt": attempt, "reason": string(reason),
		"relayMs": relayMs, "score": score,
	}
	if f.HasRelay != nil {
		frame["hasRelay"] = *f.HasRelay
	}
	h.ToSid(peerUID, targetSID, frame)
}

// handleCallVideoState 通话中一方上报「自己的摄像头/屏幕共享是否开启」，
// 只转发给对端用于自动切换媒体类型判断。
func (h *Hub) handleCallVideoState(c *Client, f *clientFrame) {
	info, peerUID, ok := h.callPeer(c, f.CallID)
	if !ok || info.toSID == "" {
		return
	}
	targetSID := ""
	if c.UserID == info.fromUID {
		targetSID = info.toSID
	} else if c.sid == info.toSID {
		targetSID = info.fromSID
	}
	if targetSID == "" {
		return
	}
	h.ToSid(peerUID, targetSID, ginH{"type": "call.peer-state", "callId": f.CallID, "video": f.Video})
}

// handleCallUsage 记录通话进行中前端上报的已用秒数（去重表），配额由 HTTP /api/call/usage 累加。
// 单次上报上限 120 秒，避免异常客户端刷表。
func (h *Hub) handleCallUsage(c *Client, f *clientFrame) {
	if f.CallID == "" || f.Seconds == 0 {
		return
	}
	sec := f.Seconds
	if sec > 120 {
		sec = 120
	}
	h.noteCallReported(f.CallID, c.UserID, sec)
}

// handleCallInvite 发起通话。校验顺序至关重要：在线状态必须放在好友/同会话
// 鉴权与拉黑之后——否则任意登录用户对任意 user id 发一条 invite，就能用
// 「不在线」/「只能与好友…」两条不同错误探测对方的在线状态（presence 本来
// 只广播给好友与同会话成员）。
func (h *Hub) handleCallInvite(c *Client, f *clientFrame) {
	// mediaType 只接受 video / audio，未知值归一为 audio（避免客户端按异常值渲染）
	mediaType := f.MediaType
	if mediaType != "video" && mediaType != "audio" {
		mediaType = "audio"
	}
	if _, ok := h.callQuotaRemaining(uint64(c.UserID), mediaType); !ok {
		h.sendError(c, "本月通话时长已用尽！")
		return
	}
	if f.CallID == "" || f.ToUserID == 0 || f.ToUserID == c.UserID {
		h.sendError(c, "通话参数无效")
		return
	}
	if h.deps != nil && h.deps.Friends != nil {
		friends, err := h.deps.Friends.PendingBetween(c.UserID, f.ToUserID, 1)
		if err != nil {
			slog.Warn("call friend check failed", "err", err.Error())
			h.sendError(c, "无法发起通话，请稍后再试")
			return
		}
		if len(friends) == 0 && !h.sameConversation(c.UserID, f.ToUserID, f.ConvID) {
			h.sendError(c, "只能与好友或同会话成员通话")
			return
		}
	}
	// 拉黑拦截：拉黑只写 user_block 行、不解除好友关系，所以「已拉黑的好友」
	// 能通过上面的好友检查。返回模糊错误，避免把拉黑状态反馈成可探测信号。
	if h.deps != nil && h.deps.Moderation != nil {
		blocked, err := h.deps.Moderation.BlockedEither(c.UserID, f.ToUserID)
		if err != nil {
			slog.Warn("call block check failed", "err", err.Error())
			h.sendError(c, "无法发起通话，请稍后再试")
			return
		}
		if blocked {
			h.sendError(c, "无法发起通话")
			return
		}
	}
	if !h.Online(f.ToUserID) {
		h.sendError(c, "对方当前不在线")
		return
	}
	// 冷却：拒绝/挂断后立即重呼会持续让对方响铃，冷却期内不再投递邀请。
	if h.calls.inviteTooSoon(c.UserID, f.ToUserID) {
		c.trySend(mustJSON(ginH{"type": "call.busy", "callId": f.CallID}))
		return
	}
	id := f.CallID
	timer := time.AfterFunc(callInviteTTL, func() {
		// snapshot 在锁内读取，避免 timer 与 accept 的 toSID 竞态。
		if info, ok := h.calls.snapshot(id); ok && info.toSID == "" {
			h.endCall(id, "timeout")
		}
	})
	if !h.calls.add(id, c.UserID, f.ToUserID, c.sid, timer, f.ConvID, mediaType) {
		timer.Stop()
		c.trySend(mustJSON(ginH{"type": "call.busy", "callId": id}))
		return
	}
	frame := ginH{
		"type": "call.incoming", "callId": id,
		"fromUserId": c.UserID, "fromSid": c.sid, "mediaType": mediaType,
	}
	if h.deps != nil && h.deps.Users != nil {
		if u, err := h.deps.Users.ByID(c.UserID); err == nil && u != nil {
			frame["nickname"] = u.Nickname
			frame["avatar"] = u.AvatarThumb
		}
	}
	if frame["nickname"] == nil {
		frame["nickname"] = "用户 " + strconv.FormatUint(uint64(c.UserID), 10)
	}
	h.ToUsers([]uint{f.ToUserID}, frame)
}

// sameConversation 校验双方是否为同一会话成员（convID 为 0 时放弃该路径）。
func (h *Hub) sameConversation(a, b, convID uint) bool {
	if convID == 0 || h.deps == nil || h.deps.Convs == nil {
		return false
	}
	ma, err := h.deps.Convs.MemberOf(convID, a)
	if err != nil || ma == nil {
		return false
	}
	mb, err := h.deps.Convs.MemberOf(convID, b)
	return err == nil && mb != nil
}

// callPeer 校验通话存在且 c 是参与方，返回状态副本与对端 uid。
func (h *Hub) callPeer(c *Client, id string) (callInfo, uint, bool) {
	info, ok := h.calls.snapshot(id)
	if !ok {
		return callInfo{}, 0, false
	}
	if c.UserID == info.fromUID && c.sid == info.fromSID {
		return info, info.toUID, true
	}
	if c.UserID == info.toUID && info.toSID != "" && c.sid == info.toSID {
		return info, info.fromUID, true
	}
	if c.UserID == info.toUID && info.toSID == "" {
		return info, info.fromUID, true // 未接听阶段，被叫任意设备可应答
	}
	return callInfo{}, 0, false
}

// handleCallAccept 被叫接听：幂等记录设备 sid，回主叫 accepted。
func (h *Hub) handleCallAccept(c *Client, f *clientFrame) {
	info, _, ok := h.callPeer(c, f.CallID)
	if !ok || c.UserID != info.toUID {
		return
	}
	if _, ok := h.callQuotaRemaining(uint64(c.UserID), info.mediaType); !ok {
		h.sendError(c, "本月通话时长已用尽！")
		return
	}
	// 多端重复接听只有第一条生效，避免改写 sid 与重复 offer。
	if !h.calls.setToSID(f.CallID, c.sid) {
		return
	}
	h.calls.markAccepted(f.CallID, time.Now())
	if info.timer != nil {
		info.timer.Stop()
	}
	h.ToSid(info.fromUID, info.fromSID, ginH{
		"type": "call.accepted", "callId": f.CallID, "fromSid": c.sid,
	})
	// 视频通话走 SFU；语音通话在「强制中继但拿不到 TURN」时也会回落到 SFU 服务器中转，
	// 因此两种媒体类型都签发 SFU 房间令牌（按 callId 隔离，只签给本次通话的双方设备）。
	// 客户端不用 SFU 时（普通语音 P2P/TURN 通话）会忽略这枚令牌，无副作用。
	if token, err := h.sfuToken(f.CallID, info.fromUID); err == nil {
		h.ToSid(info.fromUID, info.fromSID, ginH{"type": "call.sfu", "callId": f.CallID, "token": token})
		c.trySend(mustJSON(ginH{"type": "call.sfu", "callId": f.CallID, "token": token}))
	}
	// 多端响铃联动：通话已归属本设备，其余响铃设备立即停止（通话并未结束，
	// 用独立原因与挂断区分，前端据 i18n 提示「已在其他设备接听」）。
	h.ToUserExcept(c.UserID, c.sid, ginH{
		"type": "call.ended", "callId": f.CallID, "reason": "accepted-elsewhere",
	})
}

// sfuToken 为一次视频通话签发短期 SFU 房间令牌（绑定 callId 与用户）。
// 未配置 SFU 密钥时不签发（前端拿不到令牌会回落到 P2P）。
func (h *Hub) sfuToken(callID string, uid uint) (string, error) {
	if h.deps == nil || h.deps.SFUSecret == "" {
		return "", errNoSFUSecret
	}
	return sfutoken.Sign(h.deps.SFUSecret, callID, uid, sfutoken.DefaultTTL)
}

// handleCallReject 被叫拒绝：清理并回主叫 rejected。
func (h *Hub) handleCallReject(c *Client, f *clientFrame) {
	info, _, ok := h.callPeer(c, f.CallID)
	if !ok || c.UserID != info.toUID {
		return
	}
	h.calls.remove(f.CallID)
	// 被叫拒接后给该方向加冷却，避免主叫立即重呼反复响铃。
	h.calls.coolDown(info.fromUID, info.toUID)
	// 其他被叫设备（手机 + 网页/多标签页）必须同步收到结束帧，否则会一直响铃。
	h.ToUserExcept(info.toUID, c.sid, ginH{
		"type": "call.ended", "callId": f.CallID, "reason": "rejected",
	})
	h.ToSid(info.fromUID, info.fromSID, ginH{"type": "call.rejected", "callId": f.CallID})
}

// handleCallSignal 转发 SDP / ICE：目标设备由服务端根据通话状态推导，
// 客户端不需要（也不允许）指定 toSid —— 避免被叫不知道主叫 sid 导致 answer 全丢。
func (h *Hub) handleCallSignal(c *Client, f *clientFrame) {
	info, peerUID, ok := h.callPeer(c, f.CallID)
	if !ok {
		return
	}
	// 主叫发 offer/ice 前必须已被接听；被叫发 answer/ice 时主叫设备始终已知。
	var targetSID string
	if c.UserID == info.fromUID {
		targetSID = info.toSID
	} else {
		// 被叫必须是接听设备本身：响铃阶段其它设备不能替通话注入 SDP/ICE。
		// （callPeer 对未接听被叫放行所有设备，这里收紧到 toSID 精确匹配。）
		if c.sid != info.toSID {
			return
		}
		targetSID = info.fromSID
	}
	if targetSID == "" {
		return
	}
	frame := ginH{"type": f.Type, "callId": f.CallID}
	if f.Type == "call.ice" {
		frame["candidate"] = f.Candidate
	} else {
		frame["sdp"] = f.SDP
	}
	h.ToSid(peerUID, targetSID, frame)
}

// handleCallHangup 任一方挂断：向双方广播 ended 并清理状态。
func (h *Hub) handleCallHangup(c *Client, f *clientFrame) {
	if _, _, ok := h.callPeer(c, f.CallID); !ok {
		return
	}
	h.endCall(f.CallID, "hangup")
}

const defaultCallQuotaMinutes = 300

// defaultCallVideoQuotaMinutes 视频通话的站点默认额度（分钟）。
const defaultCallVideoQuotaMinutes = 60

// maxCallQuotaMinutes 上限，避免配置异常导致 uint32 溢出。
const maxCallQuotaMinutes = 100000

// errNoSFUSecret 表示未配置 SFU 令牌密钥，此时不签发房间令牌。
var errNoSFUSecret = errors.New("ws: sfu secret not configured")

// quotaExemptUser 判断用户是否免受通话时长限制（管理员、站长）。
func (h *Hub) quotaExemptUser(userID uint64) bool {
	if h.deps == nil || h.deps.Users == nil {
		return false
	}
	u, err := h.deps.Users.ByIDBasic(uint(userID))
	if err != nil || u == nil {
		return false
	}
	return u.CallQuotaExempt()
}

// callQuotaRemaining 返回用户本月该媒体类型剩余可用秒数；第二个返回值为 false 表示额度已用尽。
// mediaType 为 "video" 时按视频额度判定，其余按语音额度。
// 额度为 0（站点配置 0 表示不限制）、用户被单独设为不限、或管理员/站长均返回 (0, true)。
func (h *Hub) callQuotaRemaining(userID uint64, mediaType string) (uint32, bool) {
	if h.quotaExemptUser(userID) {
		return 0, true
	}
	if h.deps == nil || h.deps.CallQuota == nil {
		return 0, true
	}
	period := store.Period(time.Now())
	voiceUsed, videoUsed, err := h.deps.CallQuota.GetUsage(userID, period)
	if err != nil {
		slog.Warn("call quota usage read failed", "err", err.Error(), "user", userID)
		return 0, true
	}
	used := voiceUsed
	if mediaType == "video" {
		used = videoUsed
	}
	limitMinutes := h.quotaSiteLimitMinutes(mediaType)
	_, userLimit, err := h.deps.CallQuota.Limit(userID, period)
	if err != nil {
		slog.Warn("call quota limit read failed", "err", err.Error(), "user", userID)
	} else if userLimit == model.CallQuotaUnlimited {
		return 0, true
	} else if userLimit > 0 && mediaType != "video" {
		// 按用户单独配置的上限仅作用于语音（历史语义）；视频额度用站点配置。
		limitMinutes = userLimit
	}
	if limitMinutes <= 0 {
		return 0, true
	}
	limit := quotaSeconds(limitMinutes)
	if used >= limit {
		return 0, false
	}
	return limit - used, true
}

// quotaSiteLimitMinutes 返回站点配置的该媒体类型月度额度（分钟，0 表示不限制）。
func (h *Hub) quotaSiteLimitMinutes(mediaType string) int {
	if h.deps != nil && h.deps.Settings != nil {
		ops := h.deps.Settings.Ops()
		if mediaType == "video" {
			return ops.CallVideoQuotaMinutes
		}
		return ops.CallQuotaMinutes
	}
	if mediaType == "video" {
		return defaultCallVideoQuotaMinutes
	}
	return defaultCallQuotaMinutes
}

// quotaSeconds 把分钟数转成秒（带边界守卫，便于 CodeQL 识别上界）。
func quotaSeconds(minutes int) uint32 {
	if minutes >= 0 && minutes <= maxCallQuotaMinutes {
		return uint32(minutes) * 60
	}
	return maxCallQuotaMinutes * 60
}

// reportCallUsage 记录本次通话已上报的秒数（key=callId|uid），供挂断结算时扣除。
func (h *Hub) noteCallReported(callID string, userID uint, seconds uint32) {
	if callID == "" || seconds == 0 {
		return
	}
	key := callID + "|" + strconv.FormatUint(uint64(userID), 10)
	v, _ := h.callReported.LoadOrStore(key, new(atomic.Uint64))
	v.(*atomic.Uint64).Add(uint64(seconds))
}

// takeCallReported 取出并删除本次通话已上报的秒数（挂断结算时调用一次）。
func (h *Hub) takeCallReported(callID string, userID uint) uint32 {
	if callID == "" {
		return 0
	}
	key := callID + "|" + strconv.FormatUint(uint64(userID), 10)
	if v, ok := h.callReported.LoadAndDelete(key); ok {
		n := v.(*atomic.Uint64).Load()
		if n > uint64(^uint32(0)) {
			return ^uint32(0)
		}
		return uint32(n)
	}
	return 0
}

// recordCallUsageForUser 把某用户从 startedAt 起的通话时长计入当月配额（按媒体类型分开记）。
// 单聊双方与群聊每个成员离开时都走这一处，保证配额口径一致。
// callID 用于扣除通话中前端已定期上报的秒数，避免重复计数。
func (h *Hub) recordCallUsageForUser(userID uint, startedAt time.Time, mediaType, callID string) {
	if h.deps == nil || h.deps.CallQuota == nil || startedAt.IsZero() {
		return
	}
	if h.quotaExemptUser(uint64(userID)) {
		return
	}
	seconds := time.Since(startedAt).Seconds()
	if seconds < 1 {
		return
	}
	reported := h.takeCallReported(callID, userID)
	remaining := uint32(seconds)
	if reported >= remaining {
		return
	}
	remaining -= reported
	if _, err := h.deps.CallQuota.AddForMedia(uint64(userID), store.Period(time.Now()), mediaType, remaining); err != nil {
		slog.Warn("call quota record failed", "err", err.Error(), "user", userID)
	}
}

// recordCallUsage 把本次单聊通话时长累加到双方当月的配额上。
func (h *Hub) recordCallUsage(info callInfo) {
	if info.acceptedAt.IsZero() {
		return
	}
	h.recordCallUsageForUser(info.fromUID, info.acceptedAt, info.mediaType, info.callID)
	h.recordCallUsageForUser(info.toUID, info.acceptedAt, info.mediaType, info.callID)
}
