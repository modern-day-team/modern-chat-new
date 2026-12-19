package auth

import (
	"errors"
	"fmt"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/passhash"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// Login 登录；封禁用户直接拒绝。
func (h *AuthHandler) Login(c *gin.Context) {
	var req credentials
	if !httpx.Bind(c, &req) {
		return
	}
	username := strings.TrimSpace(req.Username)

	// 账号级锁定（阈值配 0 即关闭）；IP 限流在中间件层照常生效，两者互补
	ops := store.DefaultOps()
	if h.settings != nil {
		ops = h.settings.Ops()
	}
	locking := ops.LoginMaxAttempts > 0 && h.loginAttempts != nil

	u, err := h.users.ByUsername(username)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	bad := true
	if u == nil {
		// 用户不存在也执行一次等价哈希，抹平用户名枚举的时序差。
		_ = passhash.Check(passhash.Dummy(), req.Password)
	} else if passhash.Check(u.PasswordHash, req.Password) {
		bad = false
		// 历史 bcrypt（含旧站迁移）在此在线升级；失败不影响本次登录，
		// 下次登录会再试一次。
		if passhash.NeedsRehash(u.PasswordHash) {
			if newHash, hErr := passhash.Hash(req.Password); hErr == nil {
				if sErr := h.users.UpdatePasswordHash(u.ID, newHash); sErr != nil {
					slog.Warn("password rehash failed", "uid", u.ID, "err", sErr.Error())
				}
			} else {
				slog.Warn("password rehash failed", "uid", u.ID, "err", hErr.Error())
			}
		}
	}
	if bad {
		if locking {
			if fErr := h.loginAttempts.Fail(username, ops.LoginMaxAttempts, ops.LoginLockMinutes); fErr != nil {
				// 计数失败不该让登录接口变成 500（否则等于给攻击者一个禁用手段）
				slog.Error("record login failure failed", "err", fErr.Error())
			}
			// 锁定只影响错误口令；正确口令在上面已经放行，避免匿名者把账号永久锁死。
			if locked, remaining, lErr := h.loginAttempts.IsLocked(username); lErr == nil && locked {
				slog.Warn("login locked", "username", req.Username, "ip", c.ClientIP())
				httpx.Fail(c, http.StatusTooManyRequests,
					fmt.Sprintf("登录失败次数过多，账号已锁定，请 %d 分钟后重试", int(remaining.Minutes())+1))
				return
			}
		}
		// 登录失败是安全审计要点（撞库/暴力破解的早期信号），只记用户名与来源，不记密码
		slog.Warn("login failed", "username", req.Username, "ip", c.ClientIP())
		httpx.Fail(c, http.StatusBadRequest, "用户名或密码错误")
		return
	}
	// 凭据正确即清零：封禁与否不影响，避免被封用户解锁后还背着旧计数
	if h.loginAttempts != nil {
		_ = h.loginAttempts.Reset(username)
	}
	// bcrypt 耗时几十到上百毫秒，期间账号可能被开启 2FA、封禁或重置密码。
	// 落库/签票前重读最新行，避免按旧快照绕过刚开启的两步验证或封禁。
	fresh, fErr := h.users.ByID(u.ID)
	if fErr != nil {
		httpx.Internal(c, fErr)
		return
	}
	if fresh == nil {
		httpx.Fail(c, http.StatusBadRequest, "用户名或密码错误")
		return
	}
	u = fresh
	if u.IsBanned() {
		slog.Warn("login rejected: banned", "uid", u.ID, "username", u.Username, "ip", c.ClientIP())
		msg := "账号已被封禁"
		if u.BanReason != nil && *u.BanReason != "" {
			msg += "：" + *u.BanReason
		}
		if u.BannedUntil != nil && u.BannedUntil.Year() < 2100 {
			msg += "（至 " + u.BannedUntil.Format("2006-01-02 15:04") + "）"
		}
		httpx.Fail(c, http.StatusForbidden, msg)
		return
	}
	// 两步验证（默认关闭，用户在设置页自行开启）：密码正确后还要第二因子。
	// 这里只发短寿命的 2FA 票据（绑定 uid，5 分钟），真正的 JWT 等 verify 通过才签。
	// 响应形状与常规登录不同（无 token/user），前端据此切到两步验证表单。
	if u.TwofaEnabled {
		ticket, tErr := twofaIssueTicket(u.ID)
		if tErr != nil {
			httpx.Internal(c, tErr)
			return
		}
		slog.Info("2fa required", "uid", u.ID, "method", u.TwofaMethod)
		c.JSON(http.StatusOK, gin.H{"twofa": true, "ticket": ticket, "method": u.TwofaMethod})
		return
	}
	token, err := h.issueLoginToken(c, u)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	middleware.SetAuthCookie(c.Writer, c.Request, token)
	slog.Info("user login", "uid", u.ID)
	h.afterLogin(c, u)
	c.JSON(http.StatusOK, gin.H{"token": token, "user": u})
}

// MigrateLogin 旧站迁移完成后的免密登录（契约 §4.5）。
//
// 公开接口：不带 JWT，靠一次性 token+key 换取新站登录态；成功响应与 Login
// 完全一致（JWT + user），并同样写 mc_auth Cookie。票据由 complete /
// complete-existing 签发，10 分钟有效且只能消费一次（used_at）。
func (h *AuthHandler) MigrateLogin(c *gin.Context) {
	if h.migrate == nil || !h.migrate.Enabled() {
		httpx.Fail(c, http.StatusServiceUnavailable, "迁移功能未启用")
		return
	}
	var req struct {
		Token string `json:"token"`
		Key   string `json:"key"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	u, err := h.migrate.LoginByTicket(req.Token, req.Key)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrTicketInvalid):
			httpx.Fail(c, http.StatusUnauthorized, "登录票据无效或已过期")
		case errors.Is(err, service.ErrMigrateDisabled):
			httpx.Fail(c, http.StatusServiceUnavailable, "迁移功能未启用")
		default:
			httpx.Internal(c, err)
		}
		return
	}
	if u.IsBanned() {
		httpx.Fail(c, http.StatusForbidden, "账号已被封禁")
		return
	}
	// 迁移票据只证明旧站身份；新站 2FA 仍需第二因子校验，避免绕过。
	if u.TwofaEnabled {
		ticket, tErr := twofaIssueTicket(u.ID)
		if tErr != nil {
			httpx.Internal(c, tErr)
			return
		}
		slog.Info("2fa required via migration", "uid", u.ID, "method", u.TwofaMethod)
		c.JSON(http.StatusOK, gin.H{"twofa": true, "ticket": ticket, "method": u.TwofaMethod})
		return
	}
	token, err := h.issueLoginToken(c, u)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	middleware.SetAuthCookie(c.Writer, c.Request, token)
	slog.Info("user login via migration ticket", "uid", u.ID, "ip", c.ClientIP())
	c.JSON(http.StatusOK, gin.H{"token": token, "user": u})
}

// _ 保留 time 导入（MigrateLogin 的 afterLogin 使用 time.Now）。
var _ = time.Now
