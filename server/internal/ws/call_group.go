package ws

import (
	"strconv"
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
)

// groupCallInfo 一路群通话的内存状态。
type groupCallInfo struct {
	id        string
	convID    uint
	mediaType string
	created   time.Time
	// members 参与成员 uid -> 成员摘要（昵称/头像用于前端列表展示）。
	members map[uint]groupCallMember
}

type groupCallMember struct {
	UserID   uint   `json:"userId"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
}

// groupCallManager 群通话状态：convID -> 通话。每个会话同时只允许一路群通话。
type groupCallManager struct {
	calls map[uint]*groupCallInfo
}

func newGroupCallManager() *groupCallManager {
	return &groupCallManager{calls: map[uint]*groupCallInfo{}}
}

// callByConv 取会话当前群通话（并做超时兜底清理）。
func (m *groupCallManager) callByConv(convID uint) *groupCallInfo {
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

// callByID 按 callId 查群通话（跨会话定位，用于 join/leave 的幂等校验）。
func (m *groupCallManager) callByID(id string) *groupCallInfo {
	if id == "" {
		return nil
	}
	for _, c := range m.calls {
		if c.id == id {
			if time.Since(c.created) > groupCallMaxTTL {
				delete(m.calls, c.convID)
				return nil
			}
			return c
		}
	}
	return nil
}

// ensure 获取或创建会话的群通话；同一会话已有别的 callId 时返回已有通话（不覆盖）。
func (m *groupCallManager) ensure(convID uint, callID, mediaType string, creator groupCallMember) *groupCallInfo {
	if c := m.callByConv(convID); c != nil {
		if c.id != callID {
			return c
		}
		return c
	}
	c := &groupCallInfo{
		id:        callID,
		convID:    convID,
		mediaType: mediaType,
		created:   time.Now(),
		members:   map[uint]groupCallMember{creator.UserID: creator},
	}
	m.calls[convID] = c
	return c
}

// join 把成员加入群通话；返回加入后的成员快照与是否为新加入。
func (m *groupCallManager) join(convID uint, callID, mediaType string, creator groupCallMember) (*groupCallInfo, bool) {
	c := m.ensure(convID, callID, mediaType, creator)
	if c.id != callID {
		return c, false
	}
	_, existed := c.members[creator.UserID]
	if len(c.members) >= groupCallMaxMembers && !existed {
		return c, false
	}
	c.members[creator.UserID] = creator
	return c, true
}

// leave 移除成员；成员清空时删除整路通话。
func (m *groupCallManager) leave(convID, userID uint) {
	c := m.calls[convID]
	if c == nil {
		return
	}
	delete(c.members, userID)
	if len(c.members) == 0 {
		delete(m.calls, convID)
	}
}

// snapshotAll 返回全部群通话的当前列表（断线清理用，调用方不持有管理器锁）。
func (m *groupCallManager) snapshotAll() []*groupCallInfo {
	out := make([]*groupCallInfo, 0, len(m.calls))
	for _, c := range m.calls {
		if time.Since(c.created) > groupCallMaxTTL {
			delete(m.calls, c.convID)
			continue
		}
		out = append(out, c)
	}
	return out
}

// remove 结束并移除整路群通话。
func (m *groupCallManager) remove(convID uint) *groupCallInfo {
	c := m.calls[convID]
	if c != nil {
		delete(m.calls, convID)
	}
	return c
}

// snapshotMembers 返回成员列表快照（稳定顺序，便于前端 diff）。
func (c *groupCallInfo) snapshotMembers() []groupCallMember {
	out := make([]groupCallMember, 0, len(c.members))
	for _, mem := range c.members {
		out = append(out, mem)
	}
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
	}
}

// handleGroupCallJoin 加入（或发起）群通话。
func (h *Hub) handleGroupCallJoin(c *Client, f *clientFrame) {
	if _, ok := h.callQuotaRemaining(uint64(c.UserID)); !ok {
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
	h.groupCalls.leave(call.convID, userID)
	left := h.groupCalls.callByConv(call.convID)
	if left == nil {
		h.broadcastGroupCall(call, ginH{"type": "call.group.ended", "callId": call.id, "reason": reason})
		return
	}
	h.broadcastGroupCall(left, groupCallStateFrame(left))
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
