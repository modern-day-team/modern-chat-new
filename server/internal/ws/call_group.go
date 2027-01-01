package ws

import (
	"sort"
	"strconv"
	"sync"
	"time"
)

// 群聊语音通话（mesh）：一个会话同时最多只有一路群通话，成员可随时加入/离开。
// 服务端只做状态校验与信令转发，不落库、不解码媒体流。
//
// 信令帧（在原有 call.* 基础上扩展，沿用同一套 clientFrame 字段）：
//
//	call.group.join   {callId, convId, mediaType}  加入（或发起）群通话
//	call.group.leave  {callId}                     离开群通话
//	call.group.offer  {callId, toUserId, sdp}      向指定成员发 offer
//	call.group.answer {callId, toUserId, sdp}      回 answer
//	call.group.cand   {callId, toUserId, cand}     转发 ICE candidate
//
// 下行：
//
//	call.group.state  {callId, convId, members:[{userId,nickname,avatar}], mediaType}  全量成员快照
//	call.group.peer   {callId, type:"offer"|"answer"|"cand", fromUserId, sdp|candidate}
//	call.group.ended  {callId, reason}
const (
	// groupCallMaxTTL 群通话的兜底清理：孤儿通话最多存活这么久（正常结束会提前移除）。
	groupCallMaxTTL = 12 * time.Hour
	// groupCallMaxMembers 单路群通话的成员上限，避免全站拉群后单点广播放大。
	groupCallMaxMembers = 32
	// groupCallWaitTimeout 群通话只有 1 人（发起者）时的等待时长：超时仍无人加入则自动关闭。
	groupCallWaitTimeout = 60 * time.Second
)

// groupCallInfo 一路群通话的内存状态。
type groupCallInfo struct {
	id        string
	convID    uint
	mediaType string
	created   time.Time
	// members 参与成员 uid -> 成员摘要（昵称/头像用于前端列表展示）。
	members map[uint]groupCallMember
	// waitTimer 单人等待计时器：发起后 60 秒无人加入则自动关闭（≥2 人时停止）。
	// 只在管理器 mu 保护下读写（由 Hub 在 join/leave 后统一设置/停止）。
	waitTimer *time.Timer
}

type groupCallMember struct {
	UserID   uint   `json:"userId"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
	// joinedAt 加入通话的时刻：离开/断线时用于结算该成员的通话时长配额。
	joinedAt time.Time
	// transport 该成员最近一次上报的传输信息（协议/端口/候选类型/中转类型），仅供后台展示。
	transport callTransport
}

// groupCallManager 群通话状态：convID -> 通话。每个会话同时只允许一路群通话。
// 所有方法都在 mu 保护下访问 calls/members；对外返回的 groupCallInfo 是副本，
// 调用方在锁外广播不会与并发 join/leave 产生 map 竞态。
type groupCallManager struct {
	mu    sync.Mutex
	calls map[uint]*groupCallInfo
}

func newGroupCallManager() *groupCallManager {
	return &groupCallManager{calls: map[uint]*groupCallInfo{}}
}

// callByConvLocked 取会话当前群通话（持有 m.mu 时调用；过期条目顺手清理）。
func (m *groupCallManager) callByConvLocked(convID uint) *groupCallInfo {
	c := m.calls[convID]
	if c == nil {
		return nil
	}
	if time.Since(c.created) > groupCallMaxTTL {
		delete(m.calls, convID)
		return nil
	}
	return c
}

// clone 返回通话状态副本：成员 map 单独复制，调用方在锁外读取/广播不会与
// 并发 join/leave 产生 map 竞态。
func (c *groupCallInfo) clone() *groupCallInfo {
	if c == nil {
		return nil
	}
	members := make(map[uint]groupCallMember, len(c.members))
	for uid, mem := range c.members {
		members[uid] = mem
	}
	return &groupCallInfo{id: c.id, convID: c.convID, mediaType: c.mediaType, created: c.created, members: members}
}

// callByConv 取会话当前群通话的只读副本（并做超时兜底清理）。
func (m *groupCallManager) callByConv(convID uint) *groupCallInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.callByConvLocked(convID).clone()
}

// callByIDLocked 按 callId 查群通话（持有 m.mu 时调用）。
func (m *groupCallManager) callByIDLocked(id string) *groupCallInfo {
	if id == "" {
		return nil
	}
	for _, c := range m.calls {
		if c.id != id {
			continue
		}
		if time.Since(c.created) > groupCallMaxTTL {
			delete(m.calls, c.convID)
			return nil
		}
		return c
	}
	return nil
}

// callByID 按 callId 查群通话的只读副本（跨会话定位，用于 join/leave 的幂等校验）。
func (m *groupCallManager) callByID(id string) *groupCallInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.callByIDLocked(id).clone()
}

// armsSingleWaiterLocked 单人等待计时器管理（调用方须持有 m.mu）。
// 成员数 < 2 时在剩余等待期内触发 onTimeout（由 Hub 传入，负责广播 ended 并移除通话）；
// 成员数 ≥ 2 时停掉计时器（已有人加入，不再是「无人加入」场景）。
// 返回新建/保留的计时器（无则 nil）。
func (m *groupCallManager) armSingleWaiter(callID string, onTimeout func(convID uint)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.callByIDLocked(callID)
	if c == nil {
		return
	}
	if len(c.members) >= 2 {
		if c.waitTimer != nil {
			c.waitTimer.Stop()
			c.waitTimer = nil
		}
		return
	}
	if c.waitTimer != nil {
		return // 已在计时中，不重复启动（避免每次 join 刷新 60s）
	}
	convID := c.convID
	c.waitTimer = time.AfterFunc(groupCallWaitTimeout, func() {
		// 到期仍只有 1 人：自动关闭该路群通话。先清计时器引用再回调，避免回调里再动它。
		m.mu.Lock()
		cur := m.callByIDLocked(callID)
		if cur == nil || len(cur.members) >= 2 {
			m.mu.Unlock()
			return
		}
		cur.waitTimer = nil
		m.mu.Unlock()
		onTimeout(convID)
	})
}

// stopWaiter 停止指定通话的等待计时器（通话结束时清理，避免计时器在已结束的通话上触发）。
func (m *groupCallManager) stopWaiter(callID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.calls {
		if c.id == callID && c.waitTimer != nil {
			c.waitTimer.Stop()
			c.waitTimer = nil
			return
		}
	}
}

// join 把成员加入群通话；返回加入后的成员快照与是否为新加入。
// 返回的是副本：调用方在锁外广播时不会与并发 join/leave 竞态。
func (m *groupCallManager) join(convID uint, callID, mediaType string, creator groupCallMember) (*groupCallInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.callByConvLocked(convID)
	if c == nil {
		if creator.joinedAt.IsZero() {
			creator.joinedAt = time.Now()
		}
		c = &groupCallInfo{
			id: callID, convID: convID, mediaType: mediaType,
			created: time.Now(), members: map[uint]groupCallMember{creator.UserID: creator},
		}
		m.calls[convID] = c
		return c.clone(), true
	}
	if c.id != callID {
		return c.clone(), false
	}
	existing, existed := c.members[creator.UserID]
	if len(c.members) >= groupCallMaxMembers && !existed {
		return c.clone(), false
	}
	if existed && creator.joinedAt.IsZero() {
		creator.joinedAt = existing.joinedAt
	}
	if creator.joinedAt.IsZero() {
		creator.joinedAt = time.Now()
	}
	c.members[creator.UserID] = creator
	return c.clone(), true
}

// setMemberTransport 记录群成员上报的传输信息（成员不存在时忽略）。
func (m *groupCallManager) setMemberTransport(callID string, uid uint, t callTransport) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.callByIDLocked(callID)
	if c == nil {
		return
	}
	mem, ok := c.members[uid]
	if !ok {
		return
	}
	mem.transport = t
	c.members[uid] = mem
}

// leave 移除成员；成员清空时删除整路通话（保留给单元测试/简单调用）。
func (m *groupCallManager) leave(convID, userID uint) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.calls[convID]
	if c == nil {
		return
	}
	delete(c.members, userID)
	if len(c.members) == 0 {
		delete(m.calls, convID)
	}
}

// leaveByCall 按 callId 移除成员，返回被移除成员（含加入时间，用于配额结算）与
// 剩余通话快照；callId 不匹配时不动状态，避免误删同会话新发起的通话。
func (m *groupCallManager) leaveByCall(callID string, userID uint) (groupCallMember, bool, *groupCallInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.callByIDLocked(callID)
	if c == nil {
		return groupCallMember{}, false, nil
	}
	member, ok := c.members[userID]
	if !ok {
		return groupCallMember{}, false, c.clone()
	}
	delete(c.members, userID)
	if len(c.members) == 0 {
		delete(m.calls, c.convID)
		return member, true, nil
	}
	return member, true, c.clone()
}

// snapshotAll 返回全部群通话的当前副本（断线清理用，调用方不持有管理器锁）。
func (m *groupCallManager) snapshotAll() []*groupCallInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*groupCallInfo, 0, len(m.calls))
	for _, c := range m.calls {
		if time.Since(c.created) > groupCallMaxTTL {
			delete(m.calls, c.convID)
			continue
		}
		out = append(out, c.clone())
	}
	return out
}

// remove 结束并移除整路群通话。
func (m *groupCallManager) remove(convID uint) *groupCallInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.calls[convID]
	if c != nil {
		delete(m.calls, convID)
	}
	return c.clone()
}

// snapshotMembers 返回成员列表快照（按 userId 排序，便于前端 diff）。
func (c *groupCallInfo) snapshotMembers() []groupCallMember {
	out := make([]groupCallMember, 0, len(c.members))
	for _, mem := range c.members {
		out = append(out, mem)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UserID < out[j].UserID })
	return out
}

// has 判断成员是否在通话中。
func (c *groupCallInfo) has(userID uint) bool {
	_, ok := c.members[userID]
	return ok
}

// broadcast 向群通话全体成员（在线者）广播一帧。
func (h *Hub) broadcastGroupCall(c *groupCallInfo, frame any) {
	if h == nil || c == nil {
		return
	}
	members := make([]uint, 0, len(c.members))
	for uid := range c.members {
		members = append(members, uid)
	}
	h.ToUsers(members, frame)
}

// groupCallStateFrame 构造成员快照帧。
func groupCallStateFrame(c *groupCallInfo) ginH {
	return ginH{
		"type":      "call.group.state",
		"callId":    c.id,
		"convId":    c.convID,
		"mediaType": c.mediaType,
		"members":   c.snapshotMembers(),
	}
}

// groupCallMemberFor 读取成员摘要（昵称/头像），失败时回退为用户名/id。
func (h *Hub) groupCallMemberFor(uid uint) groupCallMember {
	out := groupCallMember{UserID: uid, Nickname: "用户 " + strconv.FormatUint(uint64(uid), 10)}
	if h.deps != nil && h.deps.Users != nil {
		if u, err := h.deps.Users.ByID(uid); err == nil && u != nil {
			if u.Nickname != "" {
				out.Nickname = u.Nickname
			}
			out.Avatar = u.AvatarThumb
		}
	}
	return out
}

// dispatchGroupCall 群聊通话信令路由。
func (h *Hub) dispatchGroupCall(c *Client, f *clientFrame) {
	switch f.Type {
	case "call.group.join":
		h.handleGroupCallJoin(c, f)
	case "call.group.leave":
		h.handleGroupCallLeave(c, f)
	case "call.group.offer", "call.group.answer", "call.group.cand":
		h.handleGroupCallRelay(c, f)
	case "call.group.relay":
		h.handleGroupCallForceRelay(c, f)
	case "call.group.invite":
		h.handleGroupCallInvite(c, f)
	}
}

// handleGroupCallInvite 邀请群成员加入当前群通话：
// 邀请人必须在通话中、被邀请人必须是同一群的成员（在线时收到邀请帧）；
// 被邀请人前端弹出「来自：{群聊}的{邀请人}邀请你进行群聊语音通话」提示，可加入或忽略。
func (h *Hub) handleGroupCallInvite(c *Client, f *clientFrame) {
	call := h.groupCalls.callByID(f.CallID)
	if call == nil || !call.has(c.UserID) {
		return
	}
	if f.ToUserID == 0 || f.ToUserID == c.UserID {
		return
	}
	// 被邀请人必须是该群会话的成员（不能拉非群成员进入群通话）。
	if h.deps == nil || h.deps.Convs == nil {
		return
	}
	m, _, err := h.deps.Convs.MemberWithConversation(call.convID, f.ToUserID)
	if err != nil || m == nil {
		return
	}
	// 已经在通话里的成员不用再邀请。
	if call.has(f.ToUserID) {
		return
	}
	inviter := h.groupCallMemberFor(c.UserID)
	convName := ""
	if conv, err := h.deps.Convs.ByID(call.convID); err == nil && conv != nil && conv.Name != nil {
		convName = *conv.Name
	}
	if convName == "" {
		convName = "群聊"
	}
	h.ToUsers([]uint{f.ToUserID}, ginH{
		"type":        "call.group.invite",
		"callId":      call.id,
		"convId":      call.convID,
		"convName":    convName,
		"inviterId":   c.UserID,
		"inviterName": inviter.Nickname,
		"mediaType":   call.mediaType,
	})
}

// handleGroupCallJoin 加入（或发起）群通话。
func (h *Hub) handleGroupCallJoin(c *Client, f *clientFrame) {
	if _, ok := h.callQuotaRemaining(uint64(c.UserID), "audio"); !ok {
		h.sendError(c, "本月通话时长已用尽！")
		return
	}
	if f.CallID == "" || f.ConvID == 0 {
		h.sendError(c, "通话参数无效")
		return
	}
	// 必须是会话成员；同时校验会话存在（memberForFrame 里已做）
	if _, conv, ok := h.memberForFrame(c, f.ConvID); !ok {
		return
	} else if conv.Type != 2 {
		// 单聊走 call.invite 的点对点流程，群聊入口只接受群会话（Type=2）
		h.sendError(c, "只能为群聊发起群语音通话")
		return
	}
	mediaType := f.MediaType
	if mediaType != "video" && mediaType != "audio" {
		mediaType = "audio"
	}
	call, ok := h.groupCalls.join(f.ConvID, f.CallID, mediaType, h.groupCallMemberFor(c.UserID))
	if !ok || call == nil {
		// 会话里已有另一路群通话（不同 callId）：直接回忙线
		if call != nil && call.id != f.CallID {
			c.trySend(mustJSON(ginH{"type": "call.busy", "callId": f.CallID}))
			return
		}
		h.sendError(c, "群通话已满或无法加入")
		return
	}
	// 单人等待 60 秒：发起后若始终只有 1 人加入则自动关闭；≥2 人后自动停表。
	h.groupCalls.armSingleWaiter(call.id, func(convID uint) {
		h.endGroupCall(convID, call.id, "timeout")
	})
	// 全员广播最新成员快照：新成员据此与每个既有成员建立连接
	h.broadcastGroupCall(call, groupCallStateFrame(call))
}

// handleGroupCallLeave 离开群通话；最后一人离开时广播 ended。
func (h *Hub) handleGroupCallLeave(c *Client, f *clientFrame) {
	call := h.groupCalls.callByID(f.CallID)
	if call == nil || !call.has(c.UserID) {
		return
	}
	h.removeGroupCallMember(call, c.UserID, "hangup")
}

// removeGroupCallMember 从群通话移除成员并广播状态；最后一人移除时广播 ended。
func (h *Hub) removeGroupCallMember(call *groupCallInfo, userID uint, reason string) {
	member, removed, left := h.groupCalls.leaveByCall(call.id, userID)
	if !removed {
		return
	}
	// 群通话按成员加入时间结算月度配额（群语音属于 audio 维度）。
	h.recordCallUsageForUser(userID, member.joinedAt, "audio", call.id)
	if left == nil {
		// 最后一人离开：先停等待计时器再通知 ended。
		h.groupCalls.stopWaiter(call.id)
		h.broadcastGroupCall(call, ginH{"type": "call.group.ended", "callId": call.id, "reason": reason})
		return
	}
	h.broadcastGroupCall(left, groupCallStateFrame(left))
	// 从 ≥2 人回到 1 人：重新开始 60 秒等待，届时仍无人加入则自动关闭。
	h.groupCalls.armSingleWaiter(left.id, func(convID uint) {
		h.endGroupCall(convID, left.id, "timeout")
	})
}

// endGroupCall 结束整路群通话：清计时器、广播 ended、移除状态。
func (h *Hub) endGroupCall(convID uint, callID, reason string) {
	call := h.groupCalls.remove(convID)
	if call == nil || call.id != callID {
		return
	}
	h.groupCalls.stopWaiter(callID)
	h.broadcastGroupCall(call, ginH{"type": "call.group.ended", "callId": call.id, "reason": reason})
}

// endGroupCallForUser 设备断开时把用户从所有群通话移除（通知其余成员清理连接）。
func (h *Hub) endGroupCallForUser(userID uint) {
	for _, call := range h.groupCalls.snapshotAll() {
		if call.has(userID) {
			h.removeGroupCallMember(call, userID, "disconnect")
		}
	}
}

// handleGroupCallRelay 转发 offer/answer/candidate 给指定成员（必须同在一个群通话里）。
func (h *Hub) handleGroupCallRelay(c *Client, f *clientFrame) {
	call := h.groupCalls.callByID(f.CallID)
	if call == nil || !call.has(c.UserID) || !call.has(f.ToUserID) || f.ToUserID == c.UserID {
		return
	}
	frame := ginH{
		"type":       "call.group.peer",
		"callId":     call.id,
		"convId":     call.convID,
		"fromUserId": c.UserID,
	}
	switch f.Type {
	case "call.group.offer":
		frame["peerType"] = "offer"
		frame["sdp"] = f.SDP
	case "call.group.answer":
		frame["peerType"] = "answer"
		frame["sdp"] = f.SDP
	default:
		frame["peerType"] = "cand"
		frame["candidate"] = f.Candidate
	}
	h.ToUsers([]uint{f.ToUserID}, frame)
}

// handleGroupCallForceRelay 某成员发现无法 P2P 时请求全员切中继：
// 广播给群通话所有成员（含发起者），各自用 relay 策略重建全部连接。
func (h *Hub) handleGroupCallForceRelay(c *Client, f *clientFrame) {
	call := h.groupCalls.callByID(f.CallID)
	if call == nil || !call.has(c.UserID) {
		return
	}
	h.broadcastGroupCall(call, ginH{"type": "call.group.relay", "callId": call.id})
}
