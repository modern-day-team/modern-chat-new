package admin

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// CallQuotaAdminStore 站长侧语音通话配额读写（由 store.CallQuotaStore 实现）。
type CallQuotaAdminStore interface {
	Limit(userID uint64, period string) (used uint32, limitMinutes int, err error)
	SetLimit(userID uint64, period string, limitMinutes int) error
	Reset(userID uint64, period string) error
}

// SetCallQuotaStore 注入语音通话配额存储（可为 nil：语音通话未启用）。
func (h *AdminHandler) SetCallQuotaStore(s CallQuotaAdminStore) { h.callQuota = s }

func (h *AdminHandler) siteCallLimitMinutes() int {
	if h.settings == nil {
		return 300
	}
	if v := h.settings.Ops().CallQuotaMinutes; v > 0 {
		return v
	}
	return 300
}

type callQuotaView struct {
	UserID           uint   `json:"userId"`
	Period           string `json:"period"`
	SiteLimitMinutes int    `json:"siteLimitMinutes"`
	LimitMinutes     int    `json:"limitMinutes"`
	Unlimited        bool   `json:"unlimited"`
	UsedSeconds      int    `json:"usedSeconds"`
	RemainingSeconds int    `json:"remainingSeconds"`
}

func (h *AdminHandler) quotaView(id uint, used uint32, userLimit int) callQuotaView {
	siteLimit := h.siteCallLimitMinutes()
	view := callQuotaView{
		UserID:           id,
		Period:           store.Period(time.Now()),
		SiteLimitMinutes: siteLimit,
		LimitMinutes:     siteLimit,
		UsedSeconds:      int(used),
	}
	switch {
	case userLimit == model.CallQuotaUnlimited:
		view.LimitMinutes = 0
		view.Unlimited = true
		view.RemainingSeconds = 0
	case userLimit > 0:
		view.LimitMinutes = userLimit
		view.RemainingSeconds = userLimit*60 - int(used)
	default:
		view.RemainingSeconds = siteLimit*60 - int(used)
	}
	if view.RemainingSeconds < 0 {
		view.RemainingSeconds = 0
	}
	return view
}

func (h *AdminHandler) loadQuota(id uint) (callQuotaView, error) {
	if h.callQuota == nil {
		return callQuotaView{}, nil
	}
	used, userLimit, err := h.callQuota.Limit(uint64(id), store.Period(time.Now()))
	if err != nil {
		return callQuotaView{}, err
	}
	return h.quotaView(id, used, userLimit), nil
}

// CallQuota GET /api/admin/users/:id/call-quota
func (h *AdminHandler) CallQuota(c *gin.Context) {
	id, ok := parseQuotaUserID(c)
	if !ok {
		return
	}
	view, err := h.loadQuota(uint(id))
	if err != nil {
		slog.Warn("admin call quota read failed", "err", err.Error(), "user", id)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取通话时长失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"quota": view})
}

// SetCallQuota PUT /api/admin/users/:id/call-quota
//
//   - limitMinutes：>=0 表示该用户每月可用分钟数（0 表示沿用站点默认值），
//     -1 表示不限；缺省则不改上限。
//   - reset=true 时清零该用户本月已用时长（保留已配置的上限）。
func (h *AdminHandler) SetCallQuota(c *gin.Context) {
	id, ok := parseQuotaUserID(c)
	if !ok {
		return
	}
	var req struct {
		LimitMinutes *int `json:"limitMinutes"`
		Reset        bool `json:"reset"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}
	if h.callQuota == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "语音通话未启用"})
		return
	}
	if req.LimitMinutes != nil && *req.LimitMinutes < model.CallQuotaUnlimited {
		c.JSON(http.StatusBadRequest, gin.H{"error": "通话时长不能为负数"})
		return
	}
	period := store.Period(time.Now())
	if req.LimitMinutes != nil {
		if err := h.callQuota.SetLimit(id, period, *req.LimitMinutes); err != nil {
			slog.Warn("admin call quota write failed", "err", err.Error(), "user", id)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存通话时长失败"})
			return
		}
	}
	if req.Reset {
		if err := h.callQuota.Reset(id, period); err != nil {
			slog.Warn("admin call quota reset failed", "err", err.Error(), "user", id)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "重置通话时长失败"})
			return
		}
	}
	h.audit(c, "set_call_quota", "user", uint(id), strconv.FormatUint(uint64(id), 10), "调整语音通话时长")
	view, err := h.loadQuota(uint(id))
	if err != nil {
		slog.Warn("admin call quota reload failed", "err", err.Error(), "user", id)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取通话时长失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"quota": view})
}

func parseQuotaUserID(c *gin.Context) (uint64, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "用户 ID 不合法"})
		return 0, false
	}
	return id, true
}
