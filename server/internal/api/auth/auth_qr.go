package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service/qrsession"
)

// ---- 扫码登录（桌面展示二维码，手机端已登录会话确认）----
//
// 流程：
//
//	桌面（未登录）：POST /api/auth/qr/start → {token, expiresAt, bind}
//	               前端把 https://站点/app/qr/<token> 渲染成二维码轮播
//	               POST /api/auth/qr/status {token, bind?}（2.5s 轮询）→ pending / confirmed(token,user / 2FA 票据) / expired
//	手机（已登录）：扫码打开确认页 → POST /api/auth/qr/confirm（需手机端 JWT）→ 桌面下一次轮询拿到登录态
//
// 安全边界：
//   - token 256 位随机，不可枚举；TTL 5 分钟，过期即作废
//   - 登录态一次性消费：confirmed 后首个成功轮询拿走 token，第二个轮询（或网络重试）拿不到
//   - confirm 必须持有效手机端 JWT（走 authed 组中间件：Auth + Ban + Maintenance）
//   - status 用 POST 传 body：token 不进 URL，不落访问日志
//   - 发起方绑定：start 同时生成 bind（浏览器走 HttpOnly Cookie，桌面/native 走响应体
//     并在 status body 回传）。status 只认与发起方一致的 bind，防止票据被他人轮询截走
//     （QRLJacking）。bind 仅在 start 响应体返回给发起方，不进 URL、不落日志。
//
// 会话态存进程内（单实例部署；重启后未完成登录自然作废，与 ssoTickets 同口径）。

// 兼容旧代码与测试：具体状态机在 service/qrsession，serverplugin 也使用同一实例。
func qrIssueSession() (string, time.Time, error) { return qrsession.Default().Issue() }
func qrIssueBoundSession(bind string) (string, time.Time, error) {
	return qrsession.Default().IssueBound(bind)
}

const qrBindCookie = "mc_qr_bind"

func qrConfirmSession(token string, userID uint) bool {
	return qrsession.Default().Confirm(token, userID)
}
func qrConfirmBound(token string, userID uint, sid string, tv int64) bool {
	return qrsession.Default().ConfirmBound(token, userID, sid, tv)
}
func qrTakeSession(token string) (int, uint) { return qrsession.Default().Take(token) }
func qrTakeResult(token string) qrsession.Result {
	return qrsession.Default().TakeResult(token)
}
func qrInvalidateSession(token string) { qrsession.Default().Invalidate(token) }

// QRStart 桌面端发起扫码登录。
func (h *AuthHandler) QRStart(c *gin.Context) {
	// 绑定发起扫码的浏览器：否则攻击者可把 token 生成二维码诱导他人确认，
	// 再由任意客户端轮询取走登录态（QRLJacking）。
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		httpx.Internal(c, err)
		return
	}
	bind := hex.EncodeToString(raw)
	token, expiresAt, err := qrIssueBoundSession(bind)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	secure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(qrBindCookie, bind, int(qrsession.TTL.Seconds()), "/api/auth/qr", "", secure, true)
	// 响应体同时返回 bind：桌面端（Tauri WebView）与其它原生端跨站访问时
	// 无法依赖 Cookie，需在 /qr/status 的 body 里回传同一 bind。
	c.JSON(http.StatusOK, gin.H{"token": token, "expiresAt": expiresAt.UTC().Format(time.RFC3339), "bind": bind})
}

// qrBindMatches 校验 status 请求携带的发起方绑定串：Cookie 或 body 任一命中即可。
// 浏览器客户端继续走 HttpOnly Cookie；Tauri/原生客户端把 start 响应体里的 bind
// 放进 POST body（不落 URL/日志）。两者都缺失或不匹配都视为无效。
func qrBindMatches(sessionBind, cookieBind, bodyBind string) bool {
	if sessionBind == "" {
		return false
	}
	if cookieBind != "" && subtle.ConstantTimeCompare([]byte(sessionBind), []byte(cookieBind)) == 1 {
		return true
	}
	bodyBind = strings.TrimSpace(bodyBind)
	return bodyBind != "" && subtle.ConstantTimeCompare([]byte(sessionBind), []byte(bodyBind)) == 1
}

// QRStatus 桌面端轮询扫码结果（专用限流 60/min，POST 传 body 避免票据进访问日志）。
func (h *AuthHandler) QRStatus(c *gin.Context) {
	var req struct {
		Token string `json:"token"`
		Bind  string `json:"bind"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	// status 必须由发起扫码的同一客户端发起：token 不再是唯一凭据。
	// 插件发起的票据没有浏览器 bind，按过期处理（避免无绑定票据被任意轮询）。
	res := qrTakeResult(strings.TrimSpace(req.Token))
	bindCookie, _ := c.Cookie(qrBindCookie)
	if res.State == qrsession.Confirmed && !qrBindMatches(res.Bind, bindCookie, req.Bind) {
		qrInvalidateSession(strings.TrimSpace(req.Token))
		c.JSON(http.StatusOK, gin.H{"status": "expired"})
		return
	}
	switch res.State {
	case qrsession.Confirmed:
		u, err := h.users.ByID(res.UserID)
		if err != nil {
			httpx.Internal(c, err)
			return
		}
		if u == nil || u.IsBanned() {
			// 确认人与封禁状态之间有时间差（扫码在先、封禁在后）：作废本次登录
			qrInvalidateSession(strings.TrimSpace(req.Token))
			c.JSON(http.StatusOK, gin.H{"status": "expired"})
			return
		}
		// 复核确认时的会话：确认后、桌面取码前，手机端可能已「退出所有设备」
		// 或被单设备下线（sid 撤销 / tv+1）。不看这一步的话，排队中的轮询
		// 会照样拿到一个按当前 tv 签发的新 token，撤销等于没发生。
		// 插件确认路径没有会话上下文（bound=false），只做用户态复核。
		if !h.qrConfirmationStillValid(u, res) {
			qrInvalidateSession(strings.TrimSpace(req.Token))
			c.JSON(http.StatusOK, gin.H{"status": "expired"})
			return
		}
		// 扫码只完成第一因子；开启 2FA 的账号需继续第二因子校验。
		if u.TwofaEnabled {
			ticket, tErr := twofaIssueTicket(u.ID)
			if tErr != nil {
				httpx.Internal(c, tErr)
				return
			}
			qrInvalidateSession(strings.TrimSpace(req.Token))
			slog.Info("2fa required via qr", "uid", u.ID, "method", u.TwofaMethod)
			c.JSON(http.StatusOK, gin.H{"status": "confirmed", "twofa": true, "ticket": ticket, "method": u.TwofaMethod})
			return
		}
		jwtToken, err := h.issueLoginToken(c, u)
		if err != nil {
			httpx.Internal(c, err)
			return
		}
		slog.Info("qr login", "uid", u.ID, "username", u.Username)
		c.JSON(http.StatusOK, gin.H{"status": "confirmed", "token": jwtToken, "user": u})
	case qrsession.Expired:
		c.JSON(http.StatusOK, gin.H{"status": "expired"})
	default:
		c.JSON(http.StatusOK, gin.H{"status": "pending"})
	}
}

// qrConfirmationStillValid 确认者会话在确认之后是否仍然有效。
// tv 不一致说明期间发生过「退出所有设备 / 改密重置」；sid 查不到说明
// 该设备已被撤销。两者任一不满足都必须作废本次扫码。
func (h *AuthHandler) qrConfirmationStillValid(u *model.User, res qrsession.Result) bool {
	if !res.Bound {
		return true
	}
	if u.TokenVersion != res.TV {
		return false
	}
	if h.sessions == nil {
		// 测试 / 未装配会话表时退化为 tv 单因子（与 Auth 中间件口径一致）
		return true
	}
	sess, err := h.sessions.ActiveBySID(res.SID)
	if err != nil {
		slog.Warn("qr check session failed", "err", err.Error())
		return false
	}
	return sess != nil
}

// QRConfirm 手机端确认授权桌面登录（需本机 JWT；维护模式随 authed 组 503）。
func (h *AuthHandler) QRConfirm(c *gin.Context) {
	var req struct {
		Token string `json:"token"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "请先在本设备登录")
		return
	}
	// 确认必须落在一条仍有效的具体会话上：后续桌面端签发前会按这里的
	// sid/tv 复核，用户之后「退出所有设备 / 单设备下线」才能生效。
	sid, _ := c.Get("sid")
	sidStr, _ := sid.(string)
	if sidStr == "" {
		httpx.Fail(c, http.StatusUnauthorized, "登录态需要更新，请重新登录")
		return
	}
	if !qrConfirmBound(strings.TrimSpace(req.Token), me.ID, sidStr, me.TokenVersion) {
		httpx.Fail(c, http.StatusBadRequest, "二维码无效或已过期，请在桌面端重新生成")
		return
	}
	slog.Info("qr confirm", "uid", me.ID, "username", me.Username)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
