package ws

import (
	"strings"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
)

// callTransport 是单方（一个用户侧）当前媒体连接的传输信息，由前端通过 call.transport
// 帧上报（从 RTCPeerConnection.getStats() 的选中候选对推导）：
//   - Protocol：udp / tcp（候选对的底层协议）
//   - Port：本地选中候选的端口（如 50200）
//   - CandidateType：host / srflx / prflx / relay（决定是否走中转）
//   - RelayKind：turn / sfu / none（走哪个中转服务）
//   - LocalIP / RemoteIP：可选，便于运维排查
type callTransport struct {
	Protocol      string `json:"protocol"`
	Port          int    `json:"port"`
	CandidateType string `json:"candidateType"`
	RelayKind     string `json:"relayKind"`
	LocalIP       string `json:"localIp,omitempty"`
	RemoteIP      string `json:"remoteIp,omitempty"`
	// UpdatedAt 最近一次上报时间：超过一定时间未更新的视为过期（不展示旧数据）。
	UpdatedAt time.Time `json:"-"`
}

// callTransportStale 超过该时长未刷新则视为过期（前端每 3~5 秒上报一次）。
const callTransportStale = 30 * time.Second

func (t callTransport) fresh() bool {
	return !t.UpdatedAt.IsZero() && time.Since(t.UpdatedAt) <= callTransportStale
}

// CallConnection 是 httpx 包定义的连接视图别名（与 Notifier 接口保持一致）。
type CallConnection = httpx.CallConnectionView

// callTransport 缓存单聊双方（按 uid）的传输信息；未上报时 map 里没有该 uid。
// 群聊成员则在 groupCallMember 里各自保存一份 transport。
type transportMap map[uint]callTransport

// reportCallTransport 保存单聊一方上报的传输信息（只接受通话参与方）。
func (h *Hub) reportCallTransport(callID string, uid uint, t callTransport) {
	info, ok := h.calls.snapshot(callID)
	if !ok {
		return
	}
	if uid != info.fromUID && uid != info.toUID {
		return
	}
	t.UpdatedAt = time.Now()
	h.calls.setTransport(callID, uid, t)
}

// reportGroupCallTransport 保存群聊成员上报的传输信息。
func (h *Hub) reportGroupCallTransport(callID string, uid uint, t callTransport) {
	call := h.groupCalls.callByID(callID)
	if call == nil || !call.has(uid) {
		return
	}
	t.UpdatedAt = time.Now()
	h.groupCalls.setMemberTransport(callID, uid, t)
}

// userName 取用户昵称（失败回落为「用户 {id}」）。
func (h *Hub) userName(uid uint) string {
	if uid == 0 {
		return ""
	}
	if h.deps != nil && h.deps.Users != nil {
		if u, err := h.deps.Users.ByID(uid); err == nil && u != nil {
			if u.Nickname != "" {
				return u.Nickname
			}
			if u.Username != "" {
				return u.Username
			}
		}
	}
	return "用户 " + itoaUint(uid)
}

// CallConnections 返回当前全部通话连接（后台「通话管理」列表）：
// 单聊：每个参与方各一行（接听前只有主叫一行）；群聊：每个成员一行。
func (h *Hub) CallConnections() []CallConnection {
	out := make([]CallConnection, 0, 16)
	for _, info := range h.calls.snapshotAll() {
		fromName := h.userName(info.fromUID)
		toName := h.userName(info.toUID)
		// 主叫
		out = append(out, CallConnection{
			CallID: info.callID, MediaType: info.mediaType, Group: false, ConvID: info.convID,
			UserID: info.fromUID, UserName: fromName,
			PeerID: info.toUID, PeerName: toName,
			FromUserID: info.fromUID, FromUserName: fromName,
			ToUserID: info.toUID, ToUserName: toName,
			Protocol:      transportField(info.fromTransport, func(t callTransport) string { return t.Protocol }),
			Port:          info.fromTransport.Port,
			CandidateType: transportField(info.fromTransport, func(t callTransport) string { return t.CandidateType }),
			RelayKind:     transportField(info.fromTransport, func(t callTransport) string { return t.RelayKind }),
			ConnectedAt:   connectedTime(info).Format(time.RFC3339),
		})
		// 被叫（已接听才算一行连接）
		if info.toSID != "" {
			out = append(out, CallConnection{
				CallID: info.callID, MediaType: info.mediaType, Group: false, ConvID: info.convID,
				UserID: info.toUID, UserName: toName,
				PeerID: info.fromUID, PeerName: fromName,
				FromUserID: info.fromUID, FromUserName: fromName,
				ToUserID: info.toUID, ToUserName: toName,
				Protocol:      transportField(info.toTransport, func(t callTransport) string { return t.Protocol }),
				Port:          info.toTransport.Port,
				CandidateType: transportField(info.toTransport, func(t callTransport) string { return t.CandidateType }),
				RelayKind:     transportField(info.toTransport, func(t callTransport) string { return t.RelayKind }),
				ConnectedAt:   connectedTime(info).Format(time.RFC3339),
			})
		}
	}
	for _, call := range h.groupCalls.snapshotAll() {
		convName := ""
		if h.deps != nil && h.deps.Convs != nil {
			if conv, err := h.deps.Convs.ByID(call.convID); err == nil && conv != nil && conv.Name != nil {
				convName = *conv.Name
			}
		}
		for uid, mem := range call.members {
			name := mem.Nickname
			if name == "" {
				name = h.userName(uid)
			}
			out = append(out, CallConnection{
				CallID: call.id, MediaType: call.mediaType, Group: true, ConvID: call.convID,
				UserID: uid, UserName: name,
				PeerID: 0, PeerName: convName,
				FromUserID: uid, FromUserName: name,
				ToUserID: 0, ToUserName: convName,
				Protocol:      transportField(mem.transport, func(t callTransport) string { return t.Protocol }),
				Port:          mem.transport.Port,
				CandidateType: transportField(mem.transport, func(t callTransport) string { return t.CandidateType }),
				RelayKind:     transportField(mem.transport, func(t callTransport) string { return t.RelayKind }),
				ConnectedAt:   mem.joinedAt.Format(time.RFC3339),
			})
		}
	}
	return out
}

// transportField 从（可能未上报/过期的）传输信息里取字段；未上报时返回空串。
func transportField(t callTransport, pick func(callTransport) string) string {
	if !t.fresh() {
		return ""
	}
	return pick(t)
}

// connectedTime 单聊连接展示时间：已接听用接听时刻，未接听用创建时刻。
func connectedTime(info callInfo) time.Time {
	if !info.acceptedAt.IsZero() {
		return info.acceptedAt
	}
	return info.created
}

// DropCallConnection 断开某一个连接（后台「通话管理」每行的「断开连接」按钮）。
// 单聊：整路结束（通知双方 call.ended reason=admin）；群聊：只移除该成员（其余成员收到
// 新成员快照与 call.group.ended reason=admin 由前端按成员变化处理）。
// 断开后向受影响用户下发 notice 提示（文案由调用方按媒体类型拼好）。返回是否命中。
func (h *Hub) DropCallConnection(callID string, userID uint, message string) bool {
	if callID == "" || userID == 0 {
		return false
	}
	// 单聊：命中的一方 → 结束整路
	if info, ok := h.calls.snapshot(callID); ok {
		if userID == info.fromUID || (info.toSID != "" && userID == info.toUID) {
			h.finishCall(info.callID, info, "admin")
			users := []uint{info.fromUID}
			if info.toUID != 0 {
				users = append(users, info.toUID)
			}
			if message != "" {
				h.ToUsers(users, ginH{"type": "notice", "level": "warning", "message": message})
			}
			return true
		}
		return false
	}
	// 群聊：只移除该成员
	call := h.groupCalls.callByID(callID)
	if call == nil || !call.has(userID) {
		return false
	}
	member, removed, left := h.groupCalls.leaveByCall(callID, userID)
	if !removed {
		return false
	}
	h.recordCallUsageForUser(userID, member.joinedAt, "audio", callID)
	if message != "" {
		h.ToUsers([]uint{userID}, ginH{"type": "notice", "level": "warning", "message": message})
	}
	if left == nil {
		h.groupCalls.stopWaiter(call.id)
		h.broadcastGroupCall(call, ginH{"type": "call.group.ended", "callId": call.id, "reason": "admin"})
		return true
	}
	h.broadcastGroupCall(left, groupCallStateFrame(left))
	h.groupCalls.armSingleWaiter(left.id, func(convID uint) {
		h.endGroupCall(convID, left.id, "timeout")
	})
	return true
}

// itoaUint 简单无符号整数转字符串（避免为调用 strconv 再引依赖时产生歧义）。
func itoaUint(n uint) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return strings.TrimSpace(string(b[i:]))
}
