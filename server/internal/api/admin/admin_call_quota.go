package admin

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// CallQuotaAdminStore 站长侧语音通话配额读写（由 store.CallQuotaStore 实现）。
type CallQuotaAdminStore interface {
	Get(userID uint64, period string) (uint32, error)
	Add(userID uint64, period string, seconds uint32) (uint32, error)
	Reset(userID uint64, period string) error
}

// SetCallQuotaStore 注入语音通话配额存储（可为 nil：语音通话未启用）。
func (h *AdminHandler) SetCallQuotaStore(s CallQuotaAdminStore) { h.callQuota = s }

func (h *AdminHandler) callQuotaLimitMinutes() int {
	if h.settings == nil {
		return 300
	}
	ops := h.settings.Ops()
	if ops.CallQuotaMinutes > 0 {
		return ops.CallQuotaMinutes
	}
	return 300
}

type callQuotaView struct {
	UserID          uint   `json:"userId"`
	Period          string `json:"period"`
	LimitMinutes    int    `json:"limitMinutes"`
	UsedSeconds     int    `json:"usedSeconds"`
	RemainingSecond int    `json:"remainingSeconds"`
}

func (h *AdminHandler) buildQuotaView(id uint) callQuotaView {
	period := time.Now().Format("2006-01")
	limit := h.callQuotaLimitMinutes()
	used := 0
	if h.callQuota != nil {
		if v, err := h.callQuota.Get(uint64(id), period); err == nil {
			used = int(v)
		}
	}
	remain := limit*60 - used
	if remain < 0 {
		remain = 0
	}
	return callQuotaView{UserID: id, Period: period, LimitMinutes: limit, UsedSeconds: used, RemainingSecond: remain}
}

// CallQuota GET /api/admin/users/:id/call-quota
func (h *AdminHandler) CallQuota(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"quota": h.buildQuotaView(uint(id))})
}

// SetCallQuota PUT /api/admin/users/:id/call-quota
//
// 站长编辑普通用户的语音通话时长：
//   - limitMinutes：该用户本月可用分钟数（-1 表示不限）；缺省不改。
//   - reset：为 true 时清零本月已用时长。
//
// 由于配额表只有「已用秒数」一列，调整上限通过把已用秒数重写为
// （新上限 - 剩余秒数）实现，保证用户已用/剩余都正确。
func (h *AdminHandler) SetCallQuota(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}
	var req struct {
		LimitMinutes *int `json:"limitMinutes"`
		Reset        bool `json:"reset"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	if h.callQuota == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "voice call not enabled"})
		return
	}
	period := time.Now().Format("2006-01")
	curUsed := 0
	if v, err := h.callQuota.Get(id, period); err == nil {
		curUsed = int(v)
	}
	if req.Reset {
		curUsed = 0
	}
	if req.LimitMinutes != nil && *req.LimitMinutes >= 0 {
		newUsed := curUsed - *req.LimitMinutes*60
		if newUsed < 0 {
			newUsed = 0
		}
		if err := h.callQuota.Reset(id, period); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if newUsed > 0 {
			if _, err := h.callQuota.Add(id, period, uint32(newUsed)); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
		}
	} else if req.Reset {
		if err := h.callQuota.Reset(id, period); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}
	h.audit(c, "set_call_quota", "user", uint(id), strconv.Itoa(int(id)), "调整语音通话时长")
	c.JSON(http.StatusOK, gin.H{"quota": h.buildQuotaView(uint(id))})
}

var _ = store.Period
