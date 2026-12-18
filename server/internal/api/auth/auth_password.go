package auth

import (
	"errors"
	"fmt"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// Forgot 提交邮箱：始终返回 ok 且保持近似恒定耗时（不泄露邮箱是否存在）。
func (h *AuthHandler) Forgot(c *gin.Context) {
	var req struct {
		Email string `json:"email"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	req.Email = service.NormalizeEmail(req.Email)
	if msg := httpx.ValidateEmail(req.Email); msg != "" {
		httpx.Fail(c, http.StatusBadRequest, msg)
		return
	}
	u, err := h.users.ByEmail(req.Email)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	// 无论邮箱是否存在都执行一次 bcrypt；发信异步，避免响应码与耗时成为枚举判据。
	_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(req.Email))
	key := service.CanonicalEmail(req.Email)
	ip := c.ClientIP()
	// 风控判定与占额同步完成，避免并发请求都在异步 record 之前通过检查。
	if u != nil && h.mailerReady() && h.reserveMailGuard(key, ip, "reset") {
		go func(userID uint, to, username string) {
			token := httpx.RandomToken(32)
			if err := h.resets.Create(userID, token); err != nil {
				slog.Warn("create reset token failed", "uid", userID, "err", err.Error())
				return
			}
			link := h.cfg.FrontendURLs[0] + "/forgot?token=" + token
			h.mailer.SendResetLink(to, username, link, token)
		}(u.ID, req.Email, u.Username)
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Reset 用令牌设新密码；成功后 token_version+1 全端失效。
func (h *AuthHandler) Reset(c *gin.Context) {
	var req struct {
		Token       string `json:"token"`
		NewPassword string `json:"newPassword"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if msg := httpx.ValidatePassword(req.NewPassword); msg != "" {
		httpx.Fail(c, http.StatusBadRequest, msg)
		return
	}
	pr, err := h.resets.Valid(req.Token)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if pr == nil {
		httpx.Fail(c, http.StatusUnprocessableEntity, "重置令牌无效或已过期")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), 10)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	u, err := h.users.ByID(pr.UserID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if u == nil {
		httpx.Fail(c, http.StatusNotFound, "用户不存在")
		return
	}
	err = h.resets.Use(pr, func(tx *gorm.DB) error {
		// 只写本操作真正变更的两列，且 token_version 用 SQL 自增：
		// 整行 Save 会把外面读到的旧 banned_until / password_hash 写回去，
		// 与并发封禁、其他改密请求互相覆盖。
		return tx.Model(&model.User{}).Where("id = ?", pr.UserID).
			Updates(map[string]any{
				"password_hash": string(hash),
				"token_version": gorm.Expr("token_version + 1"),
			}).Error
	})
	if err != nil {
		if errors.Is(err, store.ErrResetTokenUsed) {
			httpx.Fail(c, http.StatusBadRequest, "重置链接已失效，请重新申请")
			return
		}
		httpx.Internal(c, err)
		return
	}
	slog.Info("password reset", "uid", u.ID)
	// 密码重置后旧连接仍缓存着握手时的 tv，必须主动断开（否则可继续收发）。
	httpx.NotifyFor(c).KickUser(u.ID, "密码已被重置，请重新登录")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// EmailCode 发送注册邮箱验证码（注册页「发送验证码」）。
//
// 冷却期内不重复发信，但仍回 200 + 剩余秒数：前端据此继续倒计时，
// 也避免该接口被用来探测「这个邮箱是不是刚请求过」。
func (h *AuthHandler) EmailCode(c *gin.Context) {
	ops := store.DefaultOps()
	if h.settings != nil {
		ops = h.settings.Ops()
	}
	if !ops.AllowRegister {
		httpx.Fail(c, http.StatusForbidden, "站点已关闭注册，请联系管理员")
		return
	}
	if !ops.RequireEmailVerify {
		httpx.Fail(c, http.StatusBadRequest, "本站未开启邮箱验证")
		return
	}

	var req struct {
		Email string `json:"email"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	email := service.NormalizeEmail(req.Email)
	if email == "" {
		httpx.Fail(c, http.StatusBadRequest, "请填写邮箱")
		return
	}
	if msg := httpx.ValidateEmail(email); msg != "" {
		httpx.Fail(c, http.StatusBadRequest, msg)
		return
	}
	// 不在这里回显邮箱是否已注册：否则匿名者可批量枚举。
	// 已注册邮箱同样走发码流程，最终注册阶段再拒绝。
	key := service.CanonicalEmail(email)
	if h.emailCodes == nil {
		httpx.Internal(c, fmt.Errorf("email code store not initialized"))
		return
	}

	if !h.mailerReady() {
		httpx.Fail(c, http.StatusServiceUnavailable, "站点尚未配置邮件服务，暂时无法发送验证码")
		return
	}

	// 发信风控先于发码：被限额时不生成可用验证码，也不留冷却状态
	if !h.mailGuard(c, key, "code") {
		return
	}
	code, retryAfter, err := h.emailCodes.Issue(key, store.EmailVerifyPurposeRegister)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if code == "" {
		c.JSON(http.StatusOK, gin.H{"ok": true, "cooldownSeconds": int(retryAfter.Seconds()) + 1})
		return
	}
	if err := h.mailer.SendVerifyCode(email, "", code, store.EmailCodeTTL); err != nil {
		// 发不出去必须明说：否则用户会一直等一封不会来的邮件
		httpx.Fail(c, http.StatusServiceUnavailable, "验证邮件发送失败，请联系管理员检查邮件服务")
		return
	}
	h.mailRecord(key, c.ClientIP(), "code")
	slog.Info("email verify code sent", "ip", c.ClientIP())
	c.JSON(http.StatusOK, gin.H{"ok": true, "cooldownSeconds": int(store.EmailCodeCooldown.Seconds())})
}

// _ 保留 middleware 导入（Reset 的 notifyFor 使用 middleware 包）。
var _ = middleware.AuthCookieName
