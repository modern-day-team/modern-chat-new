package ws

import (
	"encoding/json"
	"log/slog"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
)

// CallStats 是 httpx 包定义的通话统计类型别名（ws 与 httpx 共用同一结构）。
type CallStats = httpx.CallStatsView

// CallStats 统计当前语音/视频通话中的人数（单聊 + 群聊，按用户去重）。
func (h *Hub) CallStats() CallStats {
	var st CallStats
	voiceUsers := map[uint]bool{}
	videoUsers := map[uint]bool{}
	count := func(uid uint, mediaType string) {
		if uid == 0 {
			return
		}
		if mediaType == "video" {
			videoUsers[uid] = true
		} else {
			voiceUsers[uid] = true
		}
	}
	for _, info := range h.calls.snapshotAll() {
		// 未接听（toSID 为空）也算主叫在通话中，避免统计与用户观感不一致。
		count(info.fromUID, info.mediaType)
		if info.toSID != "" {
			count(info.toUID, info.mediaType)
		}
	}
	for _, call := range h.groupCalls.snapshotAll() {
		for uid := range call.members {
			count(uid, call.mediaType)
		}
	}
	st.Voice = len(voiceUsers)
	st.Video = len(videoUsers)
	return st
}

// DropCalls 管理员批量断开通话：scope 为 all / audio / video。
// 命中范围之外的通话保持不动；被断开的人会收到 call.ended（reason=admin）与
// 一条 notice 提示（文案由调用方按 scope 传入）。返回涉及的语音/视频人数。
func (h *Hub) DropCalls(scope, message string) CallStats {
	match := func(mediaType string) bool {
		switch scope {
		case "audio":
			return mediaType != "video"
		case "video":
			return mediaType == "video"
		default:
			return true
		}
	}
	var dropped CallStats
	// 单聊：逐路结束并通知双方
	for _, info := range h.calls.snapshotAll() {
		if !match(info.mediaType) {
			continue
		}
		// 统计口径与 CallStats 一致：未接听（toSID 为空）只有主叫在通话中。
		n := 1
		if info.toSID != "" {
			n = 2
		}
		if info.mediaType == "video" {
			dropped.Video += n
		} else {
			dropped.Voice += n
		}
		h.finishCall(info.callID, info, "admin")
		users := []uint{info.fromUID}
		if info.toUID != 0 {
			users = append(users, info.toUID)
		}
		h.ToUsers(users, ginH{"type": "notice", "level": "warning", "message": message})
	}
	// 群聊：整路结束并通知全部成员
	for _, call := range h.groupCalls.snapshotAll() {
		if !match(call.mediaType) {
			continue
		}
		members := make([]uint, 0, len(call.members))
		for uid := range call.members {
			members = append(members, uid)
		}
		if call.mediaType == "video" {
			dropped.Video += len(members)
		} else {
			dropped.Voice += len(members)
		}
		removed := h.groupCalls.remove(call.convID)
		if removed != nil && removed.id == call.id {
			h.groupCalls.stopWaiter(call.id)
			// 管理员断开的群通话同样按加入时间结算配额（与正常离开口径一致）。
			for uid, mem := range removed.members {
				h.recordCallUsageForUser(uid, mem.joinedAt, removed.mediaType, removed.id)
			}
			h.broadcastGroupCall(removed, ginH{"type": "call.group.ended", "callId": removed.id, "reason": "admin"})
		}
		h.ToUsers(members, ginH{"type": "notice", "level": "warning", "message": message})
	}
	return dropped
}

// DisconnectAll 管理员断开所有在线连接（WS + 通话），客户端会在提示后自动重连。
// 与 KickUser（封禁踢线，客户端退出登录）不同：这里下发 disconnected 帧后关闭连接，
// 客户端不登出、不跳登录页，只是提示并重连。
func (h *Hub) DisconnectAll(message string) int {
	data, err := json.Marshal(ginH{"type": "disconnected", "message": message})
	if err != nil {
		slog.Error("ws marshal disconnected frame", "err", err.Error())
		return 0
	}
	var targets []*Client
	for i := 0; i < ShardCount; i++ {
		s := h.shards[i]
		s.mu.Lock()
		for _, set := range s.conns {
			for c := range set {
				c.trySend(data)
				targets = append(targets, c)
			}
		}
		s.mu.Unlock()
	}
	// 先下发帧再关连接：requestKick(true) 会冲刷队列，保证 disconnected 帧送达。
	for _, c := range targets {
		c.requestKick(true)
	}
	slog.Info("ws disconnected all conns by admin", "conns", len(targets))
	return len(targets)
}
