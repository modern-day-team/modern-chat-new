package ws

import (
	"errors"
	"time"
)

// ---- 会话成员列表缓存 ----
//
// typing / read / recall / edit / reaction / 消息 fan-out 每帧都要
// MemberUserIDs，群越大单查越重，而成员列表只在成员增减时变化。
// 所有变更入口（REST 邀请 / 踢出 / 退群 / 公告补员）都经
// Notifier.InvalidateMembers 即时失效，短 TTL 只是兜底未接线的变更路径
// （如迁移脚本、后台运维操作直改库）。消息 fan-out 同样走缓存：失效后
// 下一次调用即恢复直查，不存在长期漏投 / 多投窗口。

const membersCacheTTL = 30 * time.Second

type membersEntry struct {
	ids []uint
	at  time.Time
}

// MemberUserIDsCached 会话成员 id 列表（短 TTL 缓存）。
// 返回值是共享的内部切片，调用方只读，不得修改或追加。
func (h *Hub) MemberUserIDsCached(convID uint) ([]uint, error) {
	if h.deps == nil || h.deps.Convs == nil {
		return nil, errors.New("ws: deps not ready")
	}
	now := time.Now()
	if v, ok := h.membersCache.Load(convID); ok {
		e := v.(*membersEntry)
		if now.Sub(e.at) < membersCacheTTL {
			return e.ids, nil
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		epoch := h.membersEpoch.Load()
		ids, err := h.memberFlights.Do(convID, func() ([]uint, error) {
			return h.deps.Convs.MemberUserIDs(convID)
		})
		if err != nil {
			return nil, err
		}
		if h.membersEpoch.Load() == epoch {
			h.membersCache.Store(convID, &membersEntry{ids: ids, at: time.Now()})
			return ids, nil
		}
		// 查询期间成员发生变更：结果可能已过期，不写缓存并重查。
	}
	ids, err := h.deps.Convs.MemberUserIDs(convID)
	if err != nil {
		return nil, err
	}
	h.membersCache.Store(convID, &membersEntry{ids: ids, at: time.Now()})
	return ids, nil
}

// InvalidateMembers 成员增减后失效缓存（Notifier 接口，REST 变更入口调用）。
// 同时失效这些成员的相关受众缓存——会话成员变化会改变 presence / user_change
// 的广播目标，不失效的话新成员最长 20 秒收不到在线状态。
func (h *Hub) InvalidateMembers(convID uint) {
	// 代次自增让在途的成员/相关受众查询结果失效，不会在失效后被写回缓存。
	h.membersEpoch.Add(1)
	h.relatedEpoch.Add(1)
	h.membersCache.Delete(convID)
	// 成员变化可能涉及新成员（旧缓存里没有他），无法只删旧成员的相关缓存，
	// 直接清空整张相关受众缓存（条目本来就短 TTL、规模有限）。
	h.relatedCache.Range(func(key, _ any) bool {
		h.relatedCache.Delete(key)
		return true
	})
}
