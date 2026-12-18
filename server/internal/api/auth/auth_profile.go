package auth

import (
	"encoding/base64"
	"fmt"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/passhash"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// Logout 撤销当前会话并清除登录 cookie。
//
// JWT 本身无状态、TTL 7 天，只清 cookie 等于没有退出：localStorage 里那份
// token（以及任何副本）在服务端仍然有效。这里自己解析 token 拿到 sid，
// 把对应会话行标记 revoked_at，并踢掉该设备的 WS；token 过期/无效时仍清 cookie
// （退出接口保持免鉴权，过期状态下也能完成清理）。
func (h *AuthHandler) Logout(c *gin.Context) {
	token := ""
	if hv := c.GetHeader("Authorization"); strings.HasPrefix(hv, "Bearer ") {
		token = strings.TrimPrefix(hv, "Bearer ")
	} else if v, err := c.Cookie(middleware.AuthCookieName); err == nil {
		token = v
	}
	if token != "" && h.sessions != nil {
		if cl, err := middleware.ParseToken(token, h.cfg.JWTSecret); err == nil && cl.SID != "" {
			u, uErr := h.users.ByIDBasic(cl.UID)
			if uErr != nil {
				// 查库失败时不能假装已退出：否则会话未被撤销，旧 JWT 在 TTL 内仍可使用。
				slog.Error("logout load user failed", "uid", cl.UID, "err", uErr.Error())
				httpx.Fail(c, http.StatusInternalServerError, "退出登录失败，请稍后重试")
				return
			}
			// 已被 token_version 作废的历史令牌不能撤销当前会话/踢线。
			if u == nil || u.TokenVersion != cl.TV {
				middleware.ClearAuthCookie(c)
				c.JSON(http.StatusOK, gin.H{"ok": true})
				return
			}
			sess, sErr := h.sessions.ActiveBySID(cl.SID)
			if sErr != nil {
				slog.Error("logout load session failed", "uid", cl.UID, "err", sErr.Error())
				httpx.Fail(c, http.StatusInternalServerError, "退出登录失败，请稍后重试")
				return
			}
			if sess != nil && sess.UserID == cl.UID {
				if _, rErr := h.sessions.Revoke(cl.UID, sess.ID); rErr != nil {
					slog.Error("logout revoke session failed", "uid", cl.UID, "err", rErr.Error())
					httpx.Fail(c, http.StatusInternalServerError, "退出登录失败，请稍后重试")
					return
				}
			}
			// 撤销只影响后续 HTTP 鉴权；已建立的 WS 仍缓存着握手时的身份，
			// 必须显式断开，否则该设备还能继续收发消息。
			httpx.NotifyFor(c).KickSession(cl.SID, "该设备已退出登录")
		}
	}
	middleware.ClearAuthCookie(c)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Me 当前用户（Auth 后）。Auth 中间件只装载鉴权所需的最小行，
// 这里需要 avatar 等完整资料，按 ID 单独取一次（低频端点，不影响热路径）。
func (h *AuthHandler) Me(c *gin.Context) {
	me := middleware.UserFrom(c)
	if me == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录"})
		return
	}
	full, err := h.users.ByID(me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if full == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "用户不存在"})
		return
	}
	c.JSON(http.StatusOK, full)
}

// storeAvatarDataURL 把前端裁好的 data URL 转存到当前 Storage，返回可访问 URL。
// maxChars 用 data URL 的字符长度上限（含 base64 头），解码后按真实字节交给
// Storage.Save 再校验一次文件头与体积。
func (h *AuthHandler) storeAvatarDataURL(dataURL string, maxChars int) (string, error) {
	if h.storage == nil {
		return "", fmt.Errorf("文件存储未初始化，无法保存头像")
	}
	comma := strings.IndexByte(dataURL, ',')
	if comma < 0 || comma+1 >= len(dataURL) {
		return "", fmt.Errorf("头像 data URL 格式错误")
	}
	if len(dataURL) > maxChars {
		return "", fmt.Errorf("头像过大")
	}
	raw, err := base64.StdEncoding.DecodeString(dataURL[comma+1:])
	if err != nil {
		return "", fmt.Errorf("头像 data URL 解码失败: %w", err)
	}
	return h.storage.Save("image", raw, int64(maxChars))
}

// UpdateMe 改昵称 / 头像 / 邮箱。
//
// 换绑/解绑邮箱必须同时满足：带当前密码再认证 + 新邮箱收到的验证码核销通过。
// 只校验唯一性就落库的话，任何人都能把资料邮箱改成别人的地址（抢占唯一索引 +
// 让重置链接寄给别人）；只验会话令牌则挡不住被盗 token。
func (h *AuthHandler) UpdateMe(c *gin.Context) {
	var req struct {
		Nickname *string `json:"nickname"`
		Email    *string `json:"email"`
		Avatar   *string `json:"avatar"`
		// AvatarThumb 同一头像的 64×64 缩略图，列表接口只读它。
		// 允许缺省（老客户端升级期间仍只传 avatar），此时按主图回退。
		AvatarThumb *string `json:"avatarThumb"`
		// EmailCode 换绑邮箱时必填：发到新邮箱的 6 位验证码
		EmailCode string `json:"emailCode"`
		// Password 换绑/解绑邮箱时的再认证：仅凭会话令牌不足以改登录邮箱。
		Password string `json:"password"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	// Auth 只装载鉴权最小行；Save(u) 会写回所有列，必须取完整行再改，
	// 否则半缺字段的 avatar / password_hash 会被零值覆盖。
	me := middleware.UserFrom(c)
	if me == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "未登录"})
		return
	}
	u, err := h.users.ByID(me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if u == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "用户不存在"})
		return
	}

	if req.Avatar != nil {
		a := strings.TrimSpace(*req.Avatar)
		if a == "" {
			u.Avatar = ""
		} else if !httpx.ValidAvatarDataURL(a) && !httpx.ValidAvatarThumbDataURL(a) {
			// 已经上传好的本站 URL（新客户端先 upload 再 PATCH）也允许，
			// 只要归属本站——否则可把头像换成任意外链，泄露访客 IP。
			if h.storage == nil || !h.storage.Owns(a) {
				httpx.Fail(c, http.StatusBadRequest, "头像格式不支持（仅 png/jpeg/webp 或本站上传地址）")
				return
			}
			u.Avatar = a
		} else {
			// data URL：服务端转存到当前存储实现（本地磁盘 / 对象存储），
			// 数据库只留 URL。这样头像跟着 storage 配置走，不再把 256KB
			// base64 塞进用户行，也避免每次 GET /me 都拉一遍大字段。
			stored, err := h.storeAvatarDataURL(a, httpx.MaxAvatarLen)
			if err != nil {
				httpx.Internal(c, err)
				return
			}
			u.Avatar = stored
		}
		// 换主图时若客户端没带缩略图，清掉旧的，避免新旧头像混显。
		u.AvatarThumb = ""
	}
	if req.AvatarThumb != nil {
		th := strings.TrimSpace(*req.AvatarThumb)
		if th == "" {
			u.AvatarThumb = ""
		} else if !httpx.ValidAvatarThumbDataURL(th) {
			if h.storage == nil || !h.storage.Owns(th) {
				httpx.Fail(c, http.StatusBadRequest, "头像缩略图格式不支持（仅 png/jpeg/webp 或本站上传地址）")
				return
			}
			u.AvatarThumb = th
		} else {
			stored, err := h.storeAvatarDataURL(th, httpx.MaxAvatarThumbLen)
			if err != nil {
				httpx.Internal(c, err)
				return
			}
			u.AvatarThumb = stored
		}
	}

	if req.Nickname != nil {
		n := strings.TrimSpace(*req.Nickname)
		if msg := httpx.ValidateNickname(n); msg != "" {
			httpx.Fail(c, http.StatusBadRequest, msg)
			return
		}
		u.Nickname = n
	}
	emailChanged := false
	if req.Email != nil {
		e := service.NormalizeEmail(*req.Email)
		if msg := httpx.ValidateEmail(e); msg != "" {
			httpx.Fail(c, http.StatusBadRequest, msg)
			return
		}
		emailChanged = e == "" || u.Email == nil || *u.Email != e
		// 换绑/解绑登录邮箱必须再认证当前密码：会话令牌可能是偷来的
		// （XSS / 恶意扩展 / 共用机器的残留登录），只验新邮箱归属的话，
		// 拿到会话就能把账号邮箱改成攻击者的地址，再走忘记密码接管账号。
		if emailChanged {
			if !h.reauthPassword(c, u, req.Password, "email-change", "密码不正确", "密码错误次数过多") {
				return
			}
		}
		if e == "" {
			// 解绑：不需要验证码，但要清掉验证状态
			u.Email = nil
			u.EmailVerified = false
		} else if emailChanged {
			// 换绑：必须验证新邮箱归属
			if !h.mailerReady() {
				httpx.Fail(c, http.StatusBadRequest, "站点未配置邮件服务，暂不支持修改邮箱")
				return
			}
			existing, err := h.users.ByEmail(e)
			if err != nil {
				httpx.Internal(c, err)
				return
			}
			if existing != nil && existing.ID != u.ID {
				httpx.Fail(c, http.StatusConflict, "邮箱已被绑定")
				return
			}
			code := strings.TrimSpace(req.EmailCode)
			if code == "" {
				httpx.Fail(c, http.StatusBadRequest, "请先获取新邮箱的验证码")
				return
			}
			if h.emailCodes == nil {
				httpx.Internal(c, fmt.Errorf("email code store not initialized"))
				return
			}
			ok, err := h.emailCodes.Verify(service.CanonicalEmail(e), store.EmailVerifyPurposeChange, code)
			if err != nil {
				httpx.Internal(c, err)
				return
			}
			if !ok {
				httpx.Fail(c, http.StatusUnprocessableEntity, "验证码错误或已过期，请重新获取")
				return
			}
			u.Email = &e
			u.EmailVerified = true
		}
		// 邮箱没变化：什么都不做（不改验证状态，避免「只改昵称」把它清掉）
	}
	// 只按本次请求实际改动的字段做字段级 UPDATE：头像转存可能耗时数百毫秒，
	// 期间管理员可能已封禁/重置密码/改 2FA，整行 Save 会把安全字段覆盖回旧值。
	updates := make(map[string]any)
	if req.Nickname != nil {
		updates["nickname"] = u.Nickname
	}
	if req.Avatar != nil {
		updates["avatar"] = u.Avatar
		// 换主图时 AvatarThumb 可能被清空，必须一并带上
		updates["avatar_thumb"] = u.AvatarThumb
	}
	if req.AvatarThumb != nil {
		updates["avatar_thumb"] = u.AvatarThumb
	}
	if emailChanged {
		updates["email"] = u.Email
		updates["email_verified"] = u.EmailVerified
	}
	if len(updates) > 0 {
		if err := h.users.UpdateProfileFields(me.ID, updates); err != nil {
			httpx.Internal(c, err)
			return
		}
	}
	fresh, err := h.users.ByID(me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if fresh == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "用户不存在"})
		return
	}
	u = fresh
	// 资料变更实时同步：广播给好友与同会话成员（含本人多端），
	// 否则对方会话列表里的昵称/头像要刷新页面才更新。
	httpx.NotifyFor(c).NotifyUserChange(u.ID, u.Nickname, u.Avatar, u.AvatarColor)
	c.JSON(http.StatusOK, u)
}

// EmailCodeChange 发送换绑邮箱验证码（登录后；验证码发往**新邮箱**）。
//
// 与注册发码分开：注册要检查「站点是否开放注册」，换绑只需要登录态，
// 且必须排除「新邮箱与当前邮箱相同」「新邮箱已被别人占用」。
// 发码前校验当前密码：否则被盗会话可以把接口当成向任意邮箱发信的跳板。
func (h *AuthHandler) EmailCodeChange(c *gin.Context) {
	if !h.mailerReady() {
		httpx.Fail(c, http.StatusServiceUnavailable, "站点未配置邮件服务，暂不支持修改邮箱")
		return
	}
	u := middleware.UserFrom(c)
	// 中间件只装载轻量行（ByIDBasic 会 Omit password_hash），密码再认证必须重载整行，
	// 否则 bcrypt 比对的是空哈希，换绑邮箱在这里恒 400，整条链路死锁。
	full, fErr := h.users.ByID(u.ID)
	if fErr != nil {
		httpx.Internal(c, fErr)
		return
	}
	if full == nil {
		httpx.Fail(c, http.StatusUnauthorized, "用户不存在")
		return
	}
	u = full
	var req struct {
		Email string `json:"email"`
		// Password 发码前再认证：避免被盗会话当成向任意邮箱发信的跳板，
		// 也让换绑链路从第一步起就要求本人凭据。
		Password string `json:"password"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if !h.reauthPassword(c, u, req.Password, "email-change", "密码不正确", "密码错误次数过多") {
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
	if u.Email != nil && *u.Email == email {
		httpx.Fail(c, http.StatusBadRequest, "新邮箱与当前邮箱相同")
		return
	}
	if existing, err := h.users.ByEmail(email); err != nil {
		httpx.Internal(c, err)
		return
	} else if existing != nil && existing.ID != u.ID {
		httpx.Fail(c, http.StatusConflict, "邮箱已被绑定")
		return
	}
	if h.emailCodes == nil {
		httpx.Internal(c, fmt.Errorf("email code store not initialized"))
		return
	}

	if !h.mailGuard(c, email, "code") {
		return
	}
	code, retryAfter, err := h.emailCodes.Issue(service.CanonicalEmail(email), store.EmailVerifyPurposeChange)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if code == "" {
		c.JSON(http.StatusOK, gin.H{"ok": true, "cooldownSeconds": int(retryAfter.Seconds()) + 1})
		return
	}
	if err := h.mailer.SendVerifyCode(email, u.Username, code, store.EmailCodeTTL); err != nil {
		httpx.Fail(c, http.StatusServiceUnavailable, "验证邮件发送失败，请稍后重试")
		return
	}
	h.mailRecord(email, c.ClientIP(), "code")
	slog.Info("email change code sent", "uid", u.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "cooldownSeconds": int(store.EmailCodeCooldown.Seconds())})
}
