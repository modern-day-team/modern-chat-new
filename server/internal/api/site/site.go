package site

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
	"github.com/modern-day-team/modern-chat-new/server/internal/voicegw"
)

// SiteHandler 公开的站点信息（无需登录）。
//
// 前端用它做三件事：显示站点名、决定要不要露出注册入口、
// 以及把消息长度 / 撤回时限 / 上传体积这些规则同步到输入区。
// 只暴露「能公开」的字段——SMTP、Redis、对象存储密钥一律不在这里。
type SiteHandler struct {
	settings *store.SettingStore
	mailer   *service.Mailer
	users    *store.UserStore
	call     config.CallConfig
	voice    *voicegw.Client
	// callQuota 语音通话月度配额（可为 nil：不限时长）。
	callQuota *store.CallQuotaStore
	// hasUsersSeen 单向记忆化「站点已有账号」：该事实只会 false→true，
	// 一旦观测到 true 就不再查库。前端每 30 秒轮询 /api/site，在线用户越多
	// 这条 EXISTS 查询越频繁；而首个账号之外的场景永远返回 true。
	hasUsersSeen atomic.Bool

	// turnCache 语音网关签发出的 TURN 临时凭据缓存（uid -> 凭据）。
	// TURN 凭据本身有效 1 小时，而每次通话 / 重试都打网关既慢又容易因网关抖动失败；
	// 缓存命中时直接复用最近一次有效凭据，网关瞬时故障也能照常建立强制中继（提高接通率）。
	turnCacheMu sync.Mutex
	turnCache   map[uint]cachedTurn

	// 序列化结果短 TTL 缓存 + ETag：客户端每 30 秒轮询，绝大多数响应完全没变。
	// 命中条件同时要求配置版本未变：SettingStore.Save/Invalidate 会递增 revision，
	// 后台改完配置的下一个请求立即重建，而不是等 TTL 到期。
	cacheMu   sync.Mutex
	cacheAt   time.Time
	cacheRev  uint64
	cacheETag string
	cacheBody []byte
}

// cachedTurn 缓存的 TURN 凭据（附带签发它的网关地址，后台改网关后旧凭据作废）。
type cachedTurn struct {
	cred     voicegw.Credential
	gateway  string
	expires  time.Time
}

// turnCacheMinRemaining 缓存凭据至少还要有这么久有效期才复用：太接近过期就重新签发。
const turnCacheMinRemaining = 5 * time.Minute

// cachedTurnGet 取仍在有效期内的缓存凭据。
func (h *SiteHandler) cachedTurnGet(uid uint, gateway string) (voicegw.Credential, bool) {
	if uid == 0 || gateway == "" {
		return voicegw.Credential{}, false
	}
	h.turnCacheMu.Lock()
	defer h.turnCacheMu.Unlock()
	c, ok := h.turnCache[uid]
	if !ok || c.gateway != gateway || time.Until(c.expires) < turnCacheMinRemaining {
		return voicegw.Credential{}, false
	}
	return c.cred, true
}

// cachedTurnPut 记住刚签发的凭据（有效期按网关返回的 expiresAt，缺省按 1 小时算）。
func (h *SiteHandler) cachedTurnPut(uid uint, gateway string, cred voicegw.Credential) {
	if uid == 0 || gateway == "" {
		return
	}
	expires := time.Unix(cred.ExpiresAt, 0)
	if cred.ExpiresAt <= 0 {
		expires = time.Now().Add(time.Hour)
	}
	if time.Until(expires) < turnCacheMinRemaining {
		return
	}
	h.turnCacheMu.Lock()
	defer h.turnCacheMu.Unlock()
	if h.turnCache == nil {
		h.turnCache = make(map[uint]cachedTurn)
	}
	h.turnCache[uid] = cachedTurn{cred: cred, gateway: gateway, expires: expires}
}

// siteCacheTTL 站点配置响应的 TTL 上限。配置变更由 SettingStore.Revision
// 立即失效；TTL 只兜 hasUsers / SMTP 就绪这类非配置字段的短期变化。
const siteCacheTTL = 2 * time.Second

func NewSiteHandler(settings *store.SettingStore, mailer *service.Mailer, users *store.UserStore, call config.CallConfig, voice *voicegw.Client, callQuota *store.CallQuotaStore) *SiteHandler {
	return &SiteHandler{settings: settings, mailer: mailer, users: users, call: call, voice: voice, callQuota: callQuota}
}

// Get GET /api/site
func (h *SiteHandler) Get(c *gin.Context) {
	body, etag, err := h.payload()
	if err != nil {
		// 序列化/构建失败必须是 5xx：前端 getWithEtag 只把 2xx 对象当 SiteConfig，
		// 200 + {"error":...} 会把错误体直接当成配置，导致字段全部 undefined。
		slog.Error("site payload build failed", "err", err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "站点配置读取失败"})
		return
	}
	if etag != "" && c.GetHeader("If-None-Match") == etag {
		// 304 不带响应体；前端 store 保留原 config，只把 loaded 置真。
		c.Status(http.StatusNotModified)
		return
	}
	if etag != "" {
		c.Header("ETag", etag)
	}
	// 不要用 c.Data：render.Data 会先设置 Content-Length，gin-contrib/gzip 的
	// Write 见到 Content-Length 后走快路径直接写底层 ResponseWriter 而不清理已加的
	// Content-Encoding: gzip，导致 350 字节的明文响应被标成 gzip（浏览器 ERR_CONTENT_DECODING_FAILED）。
	// 这里不预置 Content-Length，让 gzip 中间件走缓冲分支，压缩或不压缩都能正确收尾。
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(body)
}

// payload 返回 /api/site 的 JSON 与强 ETag。缓存命中要求
// 「配置 revision 未变 + 2 秒 TTL 内」；未命中时锁外构建，避免把
// 数据库查询（HasUsers）放进互斥临界区。
func (h *SiteHandler) payload() ([]byte, string, error) {
	rev := uint64(0)
	if h.settings != nil {
		rev = h.settings.Revision()
	}
	h.cacheMu.Lock()
	if h.cacheBody != nil && h.cacheRev == rev && time.Since(h.cacheAt) < siteCacheTTL {
		body, etag := h.cacheBody, h.cacheETag
		h.cacheMu.Unlock()
		return body, etag, nil
	}
	h.cacheMu.Unlock()

	body, etag, err := h.build()
	if err != nil {
		return nil, "", err
	}

	// 构建期间配置若变化，不把它挂到新 revision 上；本次仍返回构建结果，
	// 下一次请求会重新构建（避免旧内容以新 revision 缓存 2 秒）。
	revNow := rev
	if h.settings != nil {
		revNow = h.settings.Revision()
	}
	if revNow == rev {
		h.cacheMu.Lock()
		h.cacheAt, h.cacheRev, h.cacheETag, h.cacheBody = time.Now(), revNow, etag, body
		h.cacheMu.Unlock()
	}
	return body, etag, nil
}

// build 在锁外构建 JSON（含 hasUsers 的 DB 查询），调用方负责缓存写入。
func (h *SiteHandler) build() ([]byte, string, error) {

	ops := store.DefaultOps()
	if h.settings != nil {
		ops = h.settings.Ops()
	}
	// 邮箱相关报「实际生效值」，前端据此决定渲染哪些字段：
	//   requireEmail       —— 注册是否必填邮箱（开关开启即必填，首个账号也是）
	//   requireEmailVerify —— 是否还需要验证码（开关 && SMTP 可用 && 已有账号；
	//                         首个账号豁免、未配 SMTP 也不强制，否则会把部署者锁在门外）
	mailerReady := h.mailer != nil && h.mailer.Ready()
	// 只需要「是否已有账号」这一个布尔值：用 EXISTS/ LIMIT 1，避免每 30 秒
	// 每个在线客户端都触发一次 users 全表 COUNT。
	// 一旦为 true 就永久记住（只会 false→true），轮询不再打库；查询失败不缓存，
	// 仍按 false 兜底并留排查线索。
	hasUsers := h.hasUsersSeen.Load()
	if !hasUsers && h.users != nil {
		if ok, err := h.users.HasUsers(); err == nil {
			hasUsers = ok
			if ok {
				h.hasUsersSeen.Store(true)
			}
		} else {
			// 查询失败按 false 兜底会让「邮箱验证」入口无声消失，得留排查线索
			slog.Warn("site hasUsers lookup failed", "err", err.Error())
		}
	}
	body, err := json.Marshal(gin.H{
		"name":               ops.SiteName,
		"allowRegister":      ops.AllowRegister,
		"maintenanceMode":    ops.MaintenanceMode,
		"maintenanceMessage": ops.MaintenanceMessage,
		"requireInviteCode":  ops.RequireInviteCode,
		"requireEmail":       ops.RequireEmailVerify,
		"requireEmailVerify": ops.RequireEmailVerify && mailerReady && hasUsers,
		"maxMessageLength":   ops.MaxMessageLength,
		"recallMinutes":      ops.RecallMinutes,
		"maxGroupMembers":    ops.MaxGroupMembers,
		"maxImageMB":         ops.MaxImageMB,
		"maxAudioMB":         ops.MaxAudioMB,
		"maxFileMB":          ops.MaxFileMB,
		"maxVideoMB":         ops.MaxVideoMB,
		// 已配置对象存储时，直传失败是否允许回落到服务器中转（后台开关，默认关）
		"uploadRelayFallback": ops.AllowRelayFallback,
		// 只暴露开关与「是否已配置语音服务器」，TURN 凭据绝不进公开接口
		// （需登录的 /api/call/config 才下发）。configured 为假时前端不显示通话图标。
		"call": gin.H{"enabled": ops.CallEnabled, "configured": callServerConfigured(ops, h.call)},
		// 端到端加密全局开关：前端轮询据此同步在线会话的收发加密态
		"e2eeEnabled": ops.E2EEEnabled,
		// 媒体域名白名单：允许客户端把消息里这些域名（精确或 *.example.com）的 URL
		// 解析成图片/视频/语音/音频；空数组表示不信任任何外部域名。
		"mediaDomains": ops.MediaDomains,
	})
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(body)
	etag := fmt.Sprintf(`"%x"`, sum[:8])
	return body, etag, nil
}

// callServerConfigured 判断语音通话服务器是否已配置：任意一种 ICE 来源可用即视为已配置。
// 前端只在 enabled && configured 时显示通话入口，避免「点了打不通」的空白入口。
func callServerConfigured(ops store.Ops, call config.CallConfig) bool {
	if len(ops.CallStunServers) > 0 || ops.CallTurnURL != "" {
		return true
	}
	if ops.CallVoiceGWURL != "" && ops.CallVoiceGWSecret != "" {
		return true
	}
	if call.VoiceGWURL != "" && call.VoiceGWSecret != "" {
		return true
	}
	if call.TurnEnabled() {
		return true
	}
	return call.STUNServer != ""
}

// CallConfig GET /api/call/config（需登录）。
// TURN 凭据只经此接口下发给登录用户，不写日志、不放公开接口。
func (h *SiteHandler) CallConfig(c *gin.Context) {
	ops := store.DefaultOps()
	if h.settings != nil {
		ops = h.settings.Ops()
	}
	if !ops.CallEnabled {
		c.JSON(http.StatusForbidden, gin.H{"error": "站点已关闭语音/视频通话"})
		return
	}

	servers := make([]gin.H, 0, 4)

	stunList := ops.CallStunServers
	if len(stunList) == 0 && h.call.STUNServer != "" {
		stunList = []string{h.call.STUNServer}
	}
	if len(stunList) > 0 {
		servers = append(servers, gin.H{"urls": stunList})
	}

	var (
		turnIssued bool
		turnURLs   []string
		username   string
		credential string
	)
	// failReason / failDetail 记录「为什么拿不到 TURN」：failReason 会在强制中继不可用时
	// 下发给前端（前端静默重试，仍不可用时有 SFU 走 SFU 中转，否则按原因提示并取消通话）；
	// failDetail 只写服务端日志，不回显给客户端。
	var failReason, failDetail string
	setFail := func(code, detail string) {
		if code == "" || failReason != "" {
			return
		}
		failReason, failDetail = code, detail
	}

	// 语音网关优先用后台配置的地址与密钥（两项都齐全才可用，站长改完即生效不必重启）；
	// 后台没配齐时回落到环境变量 VOICE_GW_URL / VOICE_GW_SECRET（同样要两项齐全）。
	gwURL, gwSecret := "", ""
	switch {
	case ops.CallVoiceGWURL != "" && ops.CallVoiceGWSecret != "":
		gwURL, gwSecret = ops.CallVoiceGWURL, ops.CallVoiceGWSecret
	case h.call.VoiceGWURL != "" && h.call.VoiceGWSecret != "":
		gwURL, gwSecret = h.call.VoiceGWURL, h.call.VoiceGWSecret
	}
	opsGWPartial := (ops.CallVoiceGWURL != "") != (ops.CallVoiceGWSecret != "")
	envGWPartial := (h.call.VoiceGWURL != "") != (h.call.VoiceGWSecret != "")
	var u *model.User
	if v, ok := c.Get("user"); ok {
		if m, ok2 := v.(*model.User); ok2 {
			u = m
		}
	}
	if u == nil {
		u = &model.User{}
	}
	if gwURL != "" && gwSecret != "" {
		// 先看缓存：凭据本身还在有效期内就直接复用，不打网关（快且抗网关抖动）。
		if cached, ok := h.cachedTurnGet(u.ID, gwURL); ok {
			turnIssued = true
			turnURLs = cached.URLs
			username = cached.Username
			credential = cached.Credential
		} else {
			voice := voicegw.New(gwURL, gwSecret)
			name := u.Username
			if name == "" {
				name = fmt.Sprintf("u%d", u.ID)
			}
			cred, err := voice.Issue(c.Request.Context(), name, u.Role, 3600)
			switch {
			case err != nil:
				slog.Warn("voicegw issue failed", "err", err.Error(), "reason", voicegw.Reason(err))
				setFail(voicegw.Reason(err), err.Error())
			case cred == nil || len(cred.URLs) == 0:
				slog.Warn("voicegw returned no turn urls")
				setFail(voicegw.ReasonBadResponse, "gateway returned no turn urls")
			default:
				h.cachedTurnPut(u.ID, gwURL, *cred)
				turnIssued = true
				turnURLs = cred.URLs
				username = cred.Username
				credential = cred.Credential
			}
		}
	} else if opsGWPartial || envGWPartial {
		setFail("voicegw_config_incomplete", "voice gateway url/secret incomplete")
	}
	// 网关不可用时的兜底：后台配置的静态 TURN，其次环境变量里的静态 TURN。
	if !turnIssued && ops.CallTurnURL != "" && ops.CallTurnUser != "" && ops.CallTurnPass != "" {
		turnIssued = true
		turnURLs = []string{ops.CallTurnURL}
		username = ops.CallTurnUser
		credential = ops.CallTurnPass
	}
	if !turnIssued && h.call.TurnEnabled() {
		turnIssued = true
		turnURLs = []string{h.call.TURNServer}
		username = h.call.TURNUser
		credential = h.call.TURNPass
	}
	if !turnIssued {
		// 静态 TURN 配置了地址却缺用户名/密码：记为配置不完整，便于站长一眼定位。
		if ops.CallTurnURL != "" && (ops.CallTurnUser == "" || ops.CallTurnPass == "") {
			setFail("turn_config_incomplete", "callTurnUrl set without user/pass")
		}
		if h.call.TURNServer != "" && (h.call.TURNUser == "" || h.call.TURNPass == "") {
			setFail("turn_config_incomplete", "TURN_SERVER set without TURN_USER/TURN_PASS")
		}
		if failReason == "" {
			setFail("turn_not_configured", "no voice gateway or static turn configured")
		}
	}
	if turnIssued {
		servers = append(servers, gin.H{
			"urls":       turnURLs,
			"username":   username,
			"credential": credential,
		})
	}

	// 强制中继必须有 TURN 才成立：iceTransportPolicy=relay 时浏览器只收集 relay
	// candidate，如果没有下发任何 TURN 凭据，连接永远建立不起来（用户看到的就是
	// 「开了强制中继之后完全连不上」）。所以 TURN 不可用时必须把 forceRelay 降级为
	// false，并在响应里说明原因；前端收到后静默重试，仍不可用则优先改走 SFU 服务器中转，
	// 连 SFU 都没有时才按原因提示并结束通话（不回退直连/P2P）。
	forceRelay, relayUnavailable := resolveForceRelay(ops.CallForceRelay, turnIssued)

	// 视频通话的 SFU 地址：后台配置优先，其次环境变量 SFU_URL。
	// 留空表示不接入 SFU（视频仍走点对点）。这里只下发地址，不含任何凭据。
	sfuURL := ops.CallSfuURL
	if sfuURL == "" {
		sfuURL = h.call.SFUURL
	}

	resp := gin.H{
		"enabled":    true,
		"iceServers": servers,
		"forceRelay": forceRelay,
		// 站长开了强制中继但拿不到 TURN 凭据：布尔标记 + 原因码（原始错误只进服务端日志）
		"forceRelayUnavailable": relayUnavailable,
		// sfuUrl 非空时，视频通话改走 SFU 转发而非点对点。
		"sfuUrl": sfuURL,
	}
	if relayUnavailable {
		reason := failReason
		if reason == "" {
			reason = "turn_not_configured"
		}
		// 响应里只给稳定原因码，原始错误（含内部网关 URL / 网关响应体）只进服务端日志，
		// 不回显给客户端（避免向调用方泄露内部地址与第三方响应内容）。
		resp["forceRelayReason"] = reason
		if rs := []rune(failDetail); len(rs) > 240 {
			failDetail = string(rs[:240])
		}
		slog.Warn("force relay unavailable", "reason", reason, "detail", failDetail, "uid", u.ID)
	}
	c.JSON(http.StatusOK, resp)
}

// resolveForceRelay 决定是否下发强制中继：开了强制中继但没有 TURN 凭据时降级为
// false 并标记 unavailable，避免浏览器在 relay 策略下拿不到任何 candidate 而永远连不上。
func resolveForceRelay(wantRelay, turnIssued bool) (forceRelay, unavailable bool) {
	if !wantRelay {
		return false, false
	}
	if !turnIssued {
		return false, true
	}
	return true, false
}

// CallQuota GET /api/call/quota（需登录）。返回当前用户本月语音与视频通话的
// 额度、已用与剩余秒数（两个媒体类型分开统计）。
//
// 规则：管理员/站长豁免；用户单独配置的 limit_minutes = -1 表示该用户语音不限；
// 站点配置为 0 表示该媒体类型不限制（unlimited=true，remainingSeconds=0）。
func (h *SiteHandler) CallQuota(c *gin.Context) {
	ops := store.DefaultOps()
	if h.settings != nil {
		ops = h.settings.Ops()
	}

	var u *model.User
	if v, ok := c.Get("user"); ok {
		if m, ok2 := v.(*model.User); ok2 {
			u = m
		}
	}
	if u == nil {
		u = &model.User{}
	}
	exempt := u.CallQuotaExempt()

	voiceLimitMinutes := ops.CallQuotaMinutes
	videoLimitMinutes := ops.CallVideoQuotaMinutes

	usedVoice, usedVideo := 0, 0
	if h.callQuota != nil {
		v, vv, err := h.callQuota.GetUsage(uint64(u.ID), store.Period(time.Now()))
		if err != nil {
			slog.Warn("call quota read failed", "err", err.Error(), "user", u.ID)
		} else {
			usedVoice, usedVideo = int(v), int(vv)
		}
		if !exempt {
			_, userLimit, err := h.callQuota.Limit(uint64(u.ID), store.Period(time.Now()))
			if err != nil {
				slog.Warn("call quota limit read failed", "err", err.Error(), "user", u.ID)
			} else if userLimit == model.CallQuotaUnlimited {
				exempt = true
			} else if userLimit > 0 {
				voiceLimitMinutes = userLimit
			}
		}
	}

	// 0 表示不限制；豁免用户同样不限制。
	voiceUnlimited := exempt || voiceLimitMinutes <= 0
	videoUnlimited := exempt || videoLimitMinutes <= 0
	voiceRemaining := 0
	if !voiceUnlimited {
		voiceRemaining = voiceLimitMinutes*60 - usedVoice
		if voiceRemaining < 0 {
			voiceRemaining = 0
		}
	}
	videoRemaining := 0
	if !videoUnlimited {
		videoRemaining = videoLimitMinutes*60 - usedVideo
		if videoRemaining < 0 {
			videoRemaining = 0
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"exempt": exempt,
		// 兼容旧字段：语音维度
		"limitSeconds":     voiceLimitMinutes * 60,
		"usedSeconds":      usedVoice,
		"remainingSeconds": voiceRemaining,
		"unlimited":        voiceUnlimited,
		"voice": gin.H{
			"limitMinutes":     voiceLimitMinutes,
			"usedSeconds":      usedVoice,
			"remainingSeconds": voiceRemaining,
			"unlimited":        voiceUnlimited,
		},
		"video": gin.H{
			"limitMinutes":     videoLimitMinutes,
			"usedSeconds":      usedVideo,
			"remainingSeconds": videoRemaining,
			"unlimited":        videoUnlimited,
		},
	})
}

// ReportCallUsage POST /api/call/usage（需登录）。
// 通话进行中前端按固定间隔上报已产生的时长（秒），服务端累加到对应媒体类型的
// 月度已用时长；用于用户中途断线/强退时也能及时结算，避免只在挂断时记账漏计。
// 单次上报上限 120 秒（防止异常客户端刷额度），媒体类型只接受 audio / video。
func (h *SiteHandler) ReportCallUsage(c *gin.Context) {
	var u *model.User
	if v, ok := c.Get("user"); ok {
		if m, ok2 := v.(*model.User); ok2 {
			u = m
		}
	}
	if u == nil || u.ID == 0 {
		http.Error(c.Writer, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req struct {
		Seconds   int    `json:"seconds"`
		MediaType string `json:"mediaType"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}
	if req.Seconds <= 0 {
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}
	if req.Seconds > 120 {
		req.Seconds = 120
	}
	mediaType := req.MediaType
	if mediaType != "video" {
		mediaType = "audio"
	}
	if h.callQuota == nil {
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}
	if _, err := h.callQuota.AddForMedia(uint64(u.ID), store.Period(time.Now()), mediaType, uint32(req.Seconds)); err != nil {
		slog.Warn("call usage report failed", "err", err.Error(), "user", u.ID)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "上报通话时长失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
