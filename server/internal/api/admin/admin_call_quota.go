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

// CallQuotaAdminStore 站长侧通话配额读写（由 store.CallQuotaStore 实现）。
type CallQuotaAdminStore interface {
	Limit(userID uint64, period string) (used uint32, limitMinutes int, err error)
	GetUsage(userID uint64, period string) (voice uint32, video uint32, err error)
	SetLimit(userID uint64, period string, limitMinutes int) error
	Reset(userID uint64, period string) error
}

// SetCallQuotaStore 注入通话配额存储（可为 nil：通话未启用）。
func (h *AdminHandler) SetCallQuotaStore(s CallQuotaAdminStore) { h.callQuota = s }

func (h *AdminHandler) siteCallLimitMinutes() int {
	if h.settings == nil {
		return 300
	}
	return h.settings.Ops().CallQuotaMinutes
}

func (h *AdminHandler) siteCallVideoLimitMinutes() int {
	if h.settings == nil {
		return 60
	}
	return h.settings.Ops().CallVideoQuotaMinutes
}

// callMediaQuota 单个媒体类型（语音或视频）的额度视图。
type callMediaQuota struct {
	LimitMinutes     int  `json:"limitMinutes"`
	Unlimited        bool `json:"unlimited"`
	UsedSeconds      int  `json:"usedSeconds"`
	RemainingSeconds int  `json:"remainingSeconds"`
}

type callQuotaView struct {
	UserID           uint   `json:"userId"`
	Period           string `json:"period"`
	SiteLimitMinutes int    `json:"siteLimitMinutes"`
	LimitMinutes     int    `json:"limitMinutes"`
	Unlimited        bool   `json:"unlimited"`
	UsedSeconds      int    `json:"usedSeconds"`
	RemainingSeconds int    `json:"remainingSeconds"`
	// Voice / Video 分媒体维度的额度（语音含站长单独配置的按用户上限）。
	Voice callMediaQuota `json:"voice"`
	Video callMediaQuota `json:"video"`
	// RemainingTotalSeconds 语音 + 视频剩余合计；任一维度不限时取另一维度剩余。
	RemainingTotalSeconds int `json:"remainingTotalSeconds"`
	// TotalUnlimited 语音与视频都不限时为 true（前端显示「无限制」）。
	TotalUnlimited bool `json:"totalUnlimited"`
}

func mediaQuota(limitMinutes int, used uint32, unlimited bool) callMediaQuota {
	q := callMediaQuota{
		LimitMinutes: limitMinutes,
		Unlimited:    unlimited,
		UsedSeconds:  int(used),
	}
	if unlimited {
		return q
	}
	q.RemainingSeconds = limitMinutes*60 - int(used)
	if q.RemainingSeconds < 0 {
		q.RemainingSeconds = 0
	}
	return q
}

// quotaView 组装某个用户的额度视图。
//
// exempt 表示该用户是管理员 / 站长：按产品规则一律不限时长（与 /api/call/quota、
// WS 侧结算口径一致），此时语音与视频都标记 unlimited，剩余秒数置 0，
// 前端据此显示「无限制」而不是把站点默认额度当成剩余时长。
func (h *AdminHandler) quotaView(id uint, exempt bool, usedVoice, usedVideo uint32, userLimit int) callQuotaView {
	siteVoice := h.siteCallLimitMinutes()
	siteVideo := h.siteCallVideoLimitMinutes()

	voiceLimit := siteVoice
	voiceUnlimited := siteVoice <= 0
	if exempt {
		voiceLimit = 0
		voiceUnlimited = true
	} else if userLimit == model.CallQuotaUnlimited {
		voiceUnlimited = true
		voiceLimit = 0
	} else if userLimit > 0 {
		voiceLimit = userLimit
		voiceUnlimited = false
	}
	videoLimit := siteVideo
	videoUnlimited := exempt || siteVideo <= 0
	if exempt {
		videoLimit = 0
	}
	voice := mediaQuota(voiceLimit, usedVoice, voiceUnlimited)
	video := mediaQuota(videoLimit, usedVideo, videoUnlimited)

	view := callQuotaView{
		UserID:           id,
		Period:           store.Period(time.Now()),
		SiteLimitMinutes: siteVoice,
		LimitMinutes:     voice.LimitMinutes,
		Unlimited:        voice.Unlimited,
		UsedSeconds:      voice.UsedSeconds,
		RemainingSeconds: voice.RemainingSeconds,
		Voice:            voice,
		Video:            video,
	}
	// 合计剩余：只累加未限制维度的剩余；两者都不限则标记 TotalUnlimited。
	if voice.Unlimited && video.Unlimited {
		view.TotalUnlimited = true
	} else {
		if !voice.Unlimited {
			view.RemainingTotalSeconds += voice.RemainingSeconds
		}
		if !video.Unlimited {
			view.RemainingTotalSeconds += video.RemainingSeconds
		}
	}
	return view
}

func (h *AdminHandler) loadQuota(id uint) (callQuotaView, error) {
	if h.callQuota == nil {
		return callQuotaView{}, nil
	}
	period := store.Period(time.Now())
	usedVoice, usedVideo, err := h.callQuota.GetUsage(uint64(id), period)
	if err != nil {
		return callQuotaView{}, err
	}
	_, userLimit, err := h.callQuota.Limit(uint64(id), period)
	if err != nil {
		return callQuotaView{}, err
	}
	return h.quotaView(id, h.quotaExempt(id), usedVoice, usedVideo, userLimit), nil
}

// quotaExempt 判断被查看的用户是否属于不限时长的管理员 / 站长。
//
// 通话时长对管理员与站长不限（/api/call/quota 与 WS 结算都按这个口径豁免），
// 后台「查看语音/视频通话时长」弹窗必须同口径，否则会把站点默认额度
// （语音 300 分钟 + 视频 60 分钟）显示成「剩余 6 小时」，与「无限制」自相矛盾。
// 查不到用户（已注销或存储缺失）时按普通用户处理，不误标为无限制。
func (h *AdminHandler) quotaExempt(id uint) bool {
	if id == 0 || h.users == nil {
		return false
	}
	u, err := h.users.ByID(id)
	if err != nil || u == nil {
		return false
	}
	return u.IsOwner || u.Role == "admin" || u.Role == "owner"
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
