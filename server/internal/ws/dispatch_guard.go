package ws

import (
	"log/slog"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// checkConnState 连接级封禁 / token_version / 会话撤销复核（每个上行帧调用）。
//
// 修复缺陷：IsBanned / TokenVersion 此前只在 serve.go 握手段校验，连接建立后
// admin 封禁或重置密码（tv+1）对既有连接无效 —— 忽略 kicked 帧即可继续发消息、
// 写库、fan-out。本函数在每次上行帧分发前复核一次：
//   - 用户已封禁 → error 帧 + 断开；
//   - 库中 tv 与握手缓存 tv 不一致 → error 帧 + 断开（密码被重置 / 强制重登）；
//   - 会话表存在时，sid 已撤销（revoked_at 非空）→ error 帧 + 断开。
//
// 会话撤销此前只靠一次性的 KickSession 广播，广播丢失（多实例未配 Redis、
// pub/sub 故障）或与握手竞态漏踢时连接会永久有效；这里补上连接级兜底。
//
// deps.Users / sessions 都可能为 nil（NewHub(nil) 单测 / 未注入），此时跳过对应检查。
//
// 修复缺陷（F2 伴随优化）：本函数对每个上行帧都会执行，typing 等高频帧每帧
// 一次 Users.ByID 是可观的固定 DB 开销。成功复核结果在 connStateTTL 内复用，
// 失败路径（封禁 / tv 变更 / 用户已删除 / 会话撤销）不缓存且都会断开连接，不影响时效。
func (h *Hub) checkConnState(c *Client, convID uint) bool {
	if h.deps == nil && h.sessions.Load() == nil {
		return true
	}
	if time.Since(time.Unix(0, c.connStateAt.Load())) < connStateTTL {
		return true
	}
	key := connStateKey{uid: c.UserID, sid: c.sid, tv: c.tv}
	result, checkedAt := h.cachedConnState(key, func() (string, error) {
		return h.loadConnState(c)
	})
	if result.err != nil {
		slog.Error("ws conn state lookup", "err", result.err.Error(), "uid", c.UserID)
		h.sendError(c, "服务器开小差了，请稍后再试")
		return false
	}
	if result.reason != "" {
		slog.Warn("ws frame rejected: conn state changed",
			"uid", c.UserID, "conv", convID, "sid", c.sid, "reason", result.reason)
		h.denyConn(c, convID, result.reason)
		return false
	}
	// 记录真实查库时刻而非 now：共享缓存的末尾命中不能把下一次复核继续向后推。
	c.connStateAt.Store(checkedAt.UnixNano())
	return true
}

// loadConnState 查询并判断连接是否仍有效：reason 为空表示通过；
// err 非 nil 表示查询失败、本次无法判定（调用方不应据此断连）。
// 只读不发送，因此可安全地在分片锁外 / 定时巡检里调用。
func (h *Hub) loadConnState(c *Client) (reason string, err error) {
	sessions := h.sessions.Load()
	if h.deps == nil || h.deps.Users == nil {
		if sessions != nil && c.sid != "" {
			sess, sErr := sessions.ActiveBySID(c.sid)
			if sErr != nil {
				return "", sErr
			}
			if sess == nil {
				return "该设备已退出登录，请重新登录", nil
			}
		}
		return "", nil
	}

	// 启用会话表时，用一次 JOIN 同时校验「会话未撤销 + 用户轻量行」，
	// 把每次巡检的两次查询压成一次。10k 在线 × 每 45 秒一轮时，
	// 这条路径会放大到数百 QPS，省下的一半是实打实的连接池占用。
	combined := sessions != nil && c.sid != ""
	var u *model.User
	if combined {
		u, err = h.deps.Users.ByIDSession(c.UserID, c.sid)
		if err != nil {
			return "", err
		}
		if u == nil {
			// 失败路径才回退区分原因（账号删除 / 封禁 / tv 失效 / 会话撤销）。
			// 旧实现的判定顺序是用户 → 封禁 → tv → 会话，这里保持一致。
			fallback, fErr := h.deps.Users.ByIDBasic(c.UserID)
			if fErr != nil {
				return "", fErr
			}
			if fallback == nil {
				return "登录已失效，请重新登录", nil
			}
			if fallback.IsBanned() {
				return "账号已被封禁", nil
			}
			if fallback.TokenVersion != c.tv {
				return "登录已失效，请重新登录", nil
			}
			// 旧实现先判维护模式再判会话，这里保持同样顺序，避免「维护中 + 会话已撤销」
			// 时提示从「站点正在维护」变成「已退出登录」。
			ops := store.DefaultOps()
			if h.deps.Settings != nil {
				ops = h.deps.Settings.Ops()
			}
			if ops.MaintenanceMode && !fallback.IsOwner && fallback.Role != "admin" {
				return "站点正在维护，请稍后再试", nil
			}
			return "该设备已退出登录，请重新登录", nil
		}
	} else {
		u, err = h.deps.Users.ByIDBasic(c.UserID)
		if err != nil {
			return "", err
		}
		if u == nil {
			// 账号已被删除：旧连接必须立即失效
			return "登录已失效，请重新登录", nil
		}
	}
	if u.IsBanned() {
		return "账号已被封禁", nil
	}
	if u.TokenVersion != c.tv {
		return "登录已失效，请重新登录", nil
	}
	ops := store.DefaultOps()
	if h.deps.Settings != nil {
		ops = h.deps.Settings.Ops()
	}
	if ops.MaintenanceMode && !u.IsOwner && u.Role != "admin" {
		return "站点正在维护，请稍后再试", nil
	}
	return "", nil
}

// denyConn 回 error 帧并强制断开该连接（连接级复核失败时使用）。
// requestKick 幂等；这里不 close(c.send)，所有权仍属 Unregister。
func (h *Hub) denyConn(c *Client, convID uint, reason string) {
	h.sendError(c, reason)
	// 先冲刷队列把 error 帧送达，再关闭连接（与 KickUser 语义一致）。
	c.requestKick(true)
}

// memberMuted 该成员行是否处于禁言期。只做纯判定（成员行由调用方取好），
// 供 chat / edit 等上行路径复用同一行，避免同一帧重复查 MemberOf。
func (h *Hub) memberMuted(m *model.ConversationMember) bool {
	return m != nil && m.MuteUntil != nil && m.MuteUntil.After(time.Now())
}

// memberForFrame 上行帧的「取成员行 + 取会话校验字段 + 校验」三合一：
// 只需要判空时用 requireMember，需要成员行做禁言 / 角色判定、或需要 conv 做
// 系统会话 / 全员禁言 / 单聊判定时用本函数。
//
// 这里用一次 INNER JOIN 同时取回成员行与会话定位字段：此前 chat / edit / delivered
// 都是 MemberOf 之后再单独 ByID 一次会话行，一帧两次数据库往返，而发消息是全站
// 最热的写路径、delivered 更是逐消息逐读者触发。
// clientMsgID 可选：chat 发送被拒时回传被拒帧的 clientMsgId（F33）。
func (h *Hub) memberForFrame(c *Client, convID uint, clientMsgID ...string) (*model.ConversationMember, *model.Conversation, bool) {
	if convID == 0 || c == nil || h.deps == nil || h.deps.Convs == nil {
		h.sendError(c, "无权访问该会话", clientMsgID...)
		return nil, nil, false
	}
	m, conv, err := h.deps.Convs.MemberWithConversation(convID, c.UserID)
	if err != nil {
		slog.Error("ws frame member lookup failed", "uid", c.UserID, "conv", convID, "err", err)
		h.sendError(c, "服务器开小差了，请稍后再试", clientMsgID...)
		return nil, nil, false
	}
	if m == nil {
		// 非成员上行帧可能来自被踢后的残留客户端，也可能是越权探测：记 info 便于排查
		slog.Info("ws frame rejected: not member", "uid", c.UserID, "conv", convID)
		h.sendError(c, "无权访问该会话", clientMsgID...)
		return nil, nil, false
	}
	return m, conv, true
}

// requireMember 上行帧的会话成员校验（只要判空、不复用成员行时用）。
func (h *Hub) requireMember(c *Client, convID uint, clientMsgID ...string) bool {
	_, _, ok := h.memberForFrame(c, convID, clientMsgID...)
	return ok
}
