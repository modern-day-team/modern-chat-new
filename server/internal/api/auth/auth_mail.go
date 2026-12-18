package auth

import (
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// mailGuard 发信前闸门：日限额（单邮箱 24h）与「邮箱+IP」发送间隔。
// 命中时直接写 429 与产品统一的提示文案并返回 false。
// 风控自身故障（查库失败）时 fail-closed：邮件计数表被清空或故障期间，
// 注册/重置/验证码接口不能被当成无配额的批量发信通道。
func (h *AuthHandler) mailGuard(c *gin.Context, email, kind string) bool {
	if h.mailSends == nil || h.settings == nil {
		return true
	}
	restriction, err := h.mailSends.Guard(h.settings.Ops(), email, c.ClientIP(), time.Now())
	if err != nil {
		slog.Error("mail guard unavailable, fail closed", "err", err, "kind", kind)
		httpx.Fail(c, http.StatusTooManyRequests, "操作过于频繁，请稍后再试")
		return false
	}
	if restriction == nil {
		return true
	}
	slog.Warn("mail send restricted", "email", email, "ip", c.ClientIP(), "kind", kind,
		"reason", restriction.Reason, "until", restriction.Until)
	httpx.Fail(c, http.StatusTooManyRequests, restriction.Message())
	return false
}

// mailRecord 记一封成功发出的邮件（失败的不占额度）。
func (h *AuthHandler) mailRecord(email, ip, kind string) {
	if h.mailSends == nil {
		return
	}
	if err := h.mailSends.Record(email, ip, kind); err != nil {
		slog.Warn("mail record failed", "err", err, "kind", kind)
	}
}

// mailerReady 邮件服务是否可用（SES 或 SMTP 任一可用；都不可用时注册不强制验证）。
func (h *AuthHandler) mailerReady() bool {
	return h.mailer != nil && h.mailer.Ready()
}

// afterLogin 登录成功后的收尾：记录来源 IP，并异步发登录类邮件。
//
// 顺序很关键：先取旧的 last_login_* 再落库，否则「异地」永远判不出来。
// 任何失败都只记日志——登录成功不能被邮件链路拖累。
func (h *AuthHandler) afterLogin(c *gin.Context, u *model.User) {
	if u == nil {
		return
	}
	ip := c.ClientIP()
	prevIP, prevAt := u.LastLoginIP, u.LastLoginAt
	if err := h.users.TouchLogin(u.ID, ip, time.Now()); err != nil {
		slog.Warn("record login source failed", "err", err.Error(), "uid", u.ID)
	}
	if !h.mailerReady() {
		return
	}
	go h.mailLoginNotice(u, ip, c.Request.UserAgent(), prevIP, prevAt)
}

// mailLoginNotice 登录通知邮件（异步）。
//
//  1. 异地登录提醒：上一次登录与本跳 IP 的 IPv4 前两段不同才发，用「通知」模板（240871），
//     内容信息量更大，所以优先，且不受「N 分钟去重」限制（异地是安全事件）；
//  2. 账号登录通知：常规通知，同一邮箱在去重窗口内只发一封。
//
// 两封都要过发信风控（单邮箱日上限 / 邮箱+IP 间隔）。
func (h *AuthHandler) mailLoginNotice(u *model.User, ip, ua, prevIP string, prevAt *time.Time) {
	if u == nil || u.Email == nil || *u.Email == "" || h.mailSends == nil {
		return
	}
	to := *u.Email
	device := deviceSummary(ua)
	location := service.LookupIPLocation(ip).String()

	// 异地登录：先把位置信息发出去（同一登录通知模板，登录地点即为异地归属地），
	// 这一步不受「去重窗口」约束，保证换网络环境时一定收到提醒。
	if isFreshIP(prevIP, ip) {
		if h.mailGuardByEmail(to, ip, "login") {
			if err := h.mailer.SendLoginNotice(to, u.Username, ip, device, location); err != nil {
				slog.Error("remote login notice failed", "user", u.Username, "err", err)
			} else {
				h.mailRecord(to, ip, "login")
			}
		}
	}

	// 常规登录通知：窗口内只发一次，避免刷新页面/多次登录把邮箱打爆。
	if dup, err := h.mailSends.DuplicateNotice(h.settings.Ops(), to, "login", time.Now()); err == nil && dup {
		return
	}
	if !h.mailGuardByEmail(to, ip, "login") {
		return
	}
	if err := h.mailer.SendLoginNotice(to, u.Username, ip, device, location); err != nil {
		slog.Error("login notice failed", "user", u.Username, "err", err)
		return
	}
	h.mailRecord(to, ip, "login")
}

// mailGuardByEmail 只读风控判定（不写响应），供邮件 goroutine 使用。
// 返回 true 表示允许发送。
func (h *AuthHandler) mailGuardByEmail(email, ip, kind string) bool {
	if h.mailSends == nil {
		return true
	}
	ops := store.DefaultOps()
	if h.settings != nil {
		ops = h.settings.Ops()
	}
	r, err := h.mailSends.Guard(ops, email, ip, time.Now())
	if err != nil {
		// 与 mailGuard 保持一致 fail-closed：计数表故障期间不能放开批量发信。
		slog.Error("mail guard unavailable, fail closed", "err", err.Error(), "kind", kind)
		return false
	}
	if r != nil {
		slog.Warn("mail restricted", "kind", kind, "reason", r.Reason, "until", r.Until)
		return false
	}
	return true
}

// reserveMailGuard 同步完成风控判定并立即占额（guard + record 在同一把进程锁内），
// 避免并发请求都在前一个请求异步 record 之前通过 guard 绕过限额。
func (h *AuthHandler) reserveMailGuard(email, ip, kind string) bool {
	h.mailMu.Lock()
	defer h.mailMu.Unlock()
	if !h.mailGuardByEmail(email, ip, kind) {
		return false
	}
	h.mailRecord(email, ip, kind)
	return true
}

// isFreshIP IPv4 前两段变化即视为异地；首次登录（无历史 IP）返回 false。
func isFreshIP(prevIP, curIP string) bool {
	prevIP, curIP = strings.TrimSpace(prevIP), strings.TrimSpace(curIP)
	if prevIP == "" || curIP == "" || prevIP == curIP {
		return false
	}
	p, pok := prefix16(prevIP)
	c, cok := prefix16(curIP)
	if pok && cok {
		return p != c
	}
	return prevIP != curIP
}

// prefix16 取 IPv4 前两段（203.0.113.7 → "203.0"）。
func prefix16(ip string) (string, bool) {
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return "", false
	}
	return parts[0] + "." + parts[1], true
}

// deviceSummary 把 User-Agent 概括成一句人能看懂的话（浏览器 / 系统）。
func deviceSummary(ua string) string {
	browser := ""
	switch {
	case strings.Contains(ua, "MicroMessenger"):
		browser = "微信"
	case strings.Contains(ua, "Edg"):
		browser = "Edge"
	case strings.Contains(ua, "Firefox"):
		browser = "Firefox"
	case strings.Contains(ua, "Chrome") || strings.Contains(ua, "CriOS"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari"):
		browser = "Safari"
	}
	osName := ""
	switch {
	case strings.Contains(ua, "Windows"):
		osName = "Windows"
	case strings.Contains(ua, "Android"):
		osName = "Android"
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"):
		osName = "iOS"
	case strings.Contains(ua, "Mac OS X"):
		osName = "macOS"
	case strings.Contains(ua, "Linux"):
		osName = "Linux"
	}
	switch {
	case browser == "" && osName == "":
		return "未知设备"
	case browser == "":
		return osName
	case osName == "":
		return browser
	default:
		return browser + " / " + osName
	}
}
