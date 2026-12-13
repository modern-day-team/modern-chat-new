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
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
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
	// hasUsersSeen 单向记忆化「站点已有账号」：该事实只会 false→true，
	// 一旦观测到 true 就不再查库。前端每 30 秒轮询 /api/site，在线用户越多
	// 这条 EXISTS 查询越频繁；而首个账号之外的场景永远返回 true。
	hasUsersSeen atomic.Bool

	// 序列化结果短 TTL 缓存 + ETag：客户端每 30 秒轮询，绝大多数响应完全没变。
	// 命中条件同时要求配置版本未变：SettingStore.Save/Invalidate 会递增 revision，
	// 后台改完配置的下一个请求立即重建，而不是等 TTL 到期。
	cacheMu   sync.Mutex
	cacheAt   time.Time
	cacheRev  uint64
	cacheETag string
	cacheBody []byte
}

// siteCacheTTL 站点配置响应的 TTL 上限。配置变更由 SettingStore.Revision
// 立即失效；TTL 只兜 hasUsers / SMTP 就绪这类非配置字段的短期变化。
const siteCacheTTL = 2 * time.Second

func NewSiteHandler(settings *store.SettingStore, mailer *service.Mailer, users *store.UserStore, call config.CallConfig) *SiteHandler {
	return &SiteHandler{settings: settings, mailer: mailer, users: users, call: call}
}

// Get GET /api/site
func (h *SiteHandler) Get(c *gin.Context) {
	body, etag := h.payload()
	if etag != "" && c.GetHeader("If-None-Match") == etag {
		// 304 不带响应体；前端 store 保留原 config，只把 loaded 置真。
		c.Status(http.StatusNotModified)
		return
	}
	if etag != "" {
		c.Header("ETag", etag)
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}

// payload 返回 /api/site 的 JSON 与强 ETag（2 秒内复用）。
// 缓存键只需要「内容」：配置与 hasUsers 都在构建时取最新值，
// 构建结果变化会自然生成新的 ETag。
func (h *SiteHandler) payload() ([]byte, string) {
	h.cacheMu.Lock()
	defer h.cacheMu.Unlock()
	rev := uint64(0)
	if h.settings != nil {
		rev = h.settings.Revision()
	}
	if h.cacheBody != nil && h.cacheRev == rev && time.Since(h.cacheAt) < siteCacheTTL {
		return h.cacheBody, h.cacheETag
	}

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
		// 只暴露开关，TURN 凭据绝不进公开接口（需登录的 /api/call/config 才下发）
		"call": gin.H{"enabled": ops.CallEnabled},
	})
	if err != nil {
		// 纯标量 map 理论上不会失败；兜底返回 500 由上层日志记录。
		slog.Error("site payload marshal failed", "err", err.Error())
		return []byte(`{"error":"站点配置读取失败"}`), ""
	}
	sum := sha256.Sum256(body)
	etag := fmt.Sprintf(`"%x"`, sum[:8])
	h.cacheAt, h.cacheRev, h.cacheETag, h.cacheBody = time.Now(), rev, etag, body
	return body, etag
}

// CallConfig GET /api/call/config（需登录）。
// TURN 凭据只经此接口下发给登录用户，不写日志、不放公开接口。
func (h *SiteHandler) CallConfig(c *gin.Context) {
	enabled := store.DefaultOps().CallEnabled
	if h.settings != nil {
		enabled = h.settings.Ops().CallEnabled
	}
	if !enabled {
		c.JSON(http.StatusForbidden, gin.H{"error": "站点已关闭语音/视频通话"})
		return
	}
	servers := []gin.H{}
	if h.call.STUNServer != "" {
		servers = append(servers, gin.H{"urls": h.call.STUNServer})
	}
	if h.call.TurnEnabled() {
		servers = append(servers, gin.H{
			"urls":       h.call.TURNServer,
			"username":   h.call.TURNUser,
			"credential": h.call.TURNPass,
		})
	}
	c.JSON(http.StatusOK, gin.H{"enabled": enabled, "iceServers": servers})
}
