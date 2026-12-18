package auth

import (
	"errors"
	"fmt"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/passhash"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// Register 注册。首个注册者 role=admin；avatar_color 按 id 取色板。
//
// 开启「注册需邮箱验证」时，必须带 email + 邮箱收到的 6 位验证码；
// 验证码在创建用户前核销（邀请码先核销、失败自动退还，见下方 defer）。
func (h *AuthHandler) Register(c *gin.Context) {
	// 站点开关：关闭后仍保留已有账号登录，只是不再接受新注册
	ops := store.DefaultOps()
	if h.settings != nil {
		ops = h.settings.Ops()
	}
	if !ops.AllowRegister {
		httpx.Fail(c, http.StatusForbidden, "站点已关闭注册，请联系管理员")
		return
	}

	var req struct {
		Username   string `json:"username"`
		Password   string `json:"password"`
		Nickname   string `json:"nickname"`
		InviteCode string `json:"inviteCode"`
		Email      string `json:"email"`
		EmailCode  string `json:"emailCode"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if msg := httpx.ValidateUsername(req.Username); msg != "" {
		httpx.Fail(c, http.StatusBadRequest, msg)
		return
	}
	if msg := httpx.ValidatePassword(req.Password); msg != "" {
		httpx.Fail(c, http.StatusBadRequest, msg)
		return
	}
	nickname := strings.TrimSpace(req.Nickname)
	if msg := httpx.ValidateNickname(nickname); msg != "" {
		httpx.Fail(c, http.StatusBadRequest, msg)
		return
	}

	if existing, err := h.users.ByUsername(req.Username); err != nil {
		httpx.Internal(c, err)
		return
	} else if existing != nil {
		httpx.Fail(c, http.StatusConflict, "用户名已被占用")
		return
	}

	// 邀请码：先条件 UPDATE 原子核销，再创建用户；注册中途失败则退还名额。
	// 不能「先查再用」——并发下最后一个名额会被多人同时用掉。
	inviteUsed := ""
	registrationDone := false
	defer func() {
		if inviteUsed != "" && !registrationDone && h.invites != nil {
			if err := h.invites.Refund(inviteUsed); err != nil {
				slog.Error("refund invite failed", "err", err.Error())
			}
		}
	}()
	if ops.RequireInviteCode {
		code := strings.TrimSpace(req.InviteCode)
		if code == "" {
			httpx.Fail(c, http.StatusBadRequest, "请填写邀请码")
			return
		}
		if h.invites == nil {
			httpx.Internal(c, fmt.Errorf("invite store not initialized"))
			return
		}
		ok, err := h.invites.Consume(code)
		if err != nil {
			httpx.Internal(c, err)
			return
		}
		if !ok {
			httpx.Fail(c, http.StatusBadRequest, "邀请码无效、已用完或已过期")
			return
		}
		inviteUsed = code
	}

	// 只需要布尔语义（是否首个账号）：用 EXISTS 而不是 COUNT(*)，
	// 注册路径同样不该为一次判空扫全表
	hasUsers, err := h.users.HasUsers()
	if err != nil {
		httpx.Internal(c, err)
		return
	}

	// 邮箱：开关开启时**必填并落库**——首个账号也要存，否则该账号永远无法走
	// 「忘记密码」（只能改库或让站长重置）。验证码只在「非首账号 && SMTP 可用」
	// 时才要求：首账号豁免，避免把刚部署完的部署者锁在注册页外。
	// 放在邀请码之后：验证失败时上面的 defer 会把已核销的邀请码退还。
	needCode := ops.RequireEmailVerify && h.mailerReady() && hasUsers
	var emailPtr *string
	emailVerified := false
	if ops.RequireEmailVerify {
		email := service.NormalizeEmail(req.Email)
		if email == "" {
			httpx.Fail(c, http.StatusBadRequest, "请填写邮箱")
			return
		}
		if msg := httpx.ValidateEmail(email); msg != "" {
			httpx.Fail(c, http.StatusBadRequest, msg)
			return
		}
		if needCode {
			if h.emailCodes == nil {
				httpx.Internal(c, fmt.Errorf("email code store not initialized"))
				return
			}
			code := strings.TrimSpace(req.EmailCode)
			if code == "" {
				httpx.Fail(c, http.StatusBadRequest, "请填写邮箱验证码")
				return
			}
			ok, err := h.emailCodes.Verify(service.CanonicalEmail(email), store.EmailVerifyPurposeRegister, code)
			if err != nil {
				httpx.Internal(c, err)
				return
			}
			if !ok {
				httpx.Fail(c, http.StatusUnprocessableEntity, "验证码错误或已过期，请重新获取")
				return
			}
			emailVerified = true
		}
		// 查重放在验证码校验之后：否则匿名者可用注册接口逐个邮箱探测是否已注册。
		if existing, err := h.users.ByEmail(email); err != nil {
			httpx.Internal(c, err)
			return
		} else if existing != nil {
			httpx.Fail(c, http.StatusConflict, "邮箱已被绑定")
			return
		}
		emailPtr = &email
	}
	if ops.RequireEmailVerify && !hasUsers {
		slog.Info("first account skips email verification (bootstrap)")
	}
	// 站点要求邮箱验证但 SMTP 未配置/未启用时，注册必须失败而不是静默跳过：
	// 原来的降级会让攻击者绕过「必须验证邮箱」的站点策略批量注册。
	// 首账号豁免（上面已放行），部署者不会被锁在注册页外。
	if ops.RequireEmailVerify && !h.mailerReady() && hasUsers {
		slog.Warn("registration rejected: email verification required but SMTP is not configured")
		httpx.Fail(c, http.StatusServiceUnavailable, "站点要求邮箱验证但邮件服务未配置，请联系站长")
		return
	}

	hash, err := passhash.Hash(req.Password)
	if err != nil {
		httpx.Internal(c, err)
		return
	}

	u := &model.User{
		Username:     req.Username,
		PasswordHash: hash,
		Nickname:     nickname,
	}
	if emailPtr != nil {
		u.Email = emailPtr
		u.EmailVerified = emailVerified
	}
	// 建号与「首任站长选举」在同一临界区/事务里完成：并发首注册不会各插一个 admin
	if err := h.users.CreateWithAdminElection(u); err != nil {
		// 并发同名注册落到唯一索引
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			httpx.Fail(c, http.StatusConflict, "用户名已被占用")
			return
		}
		httpx.Internal(c, err)
		return
	}
	// 用户已落库：邀请码不再退还（后续发欢迎消息/签发 token 失败也不该重复占名额）
	registrationDone = true

	// 新用户自动加入初始公开群；失败只记日志，不阻断注册
	h.joinDefaultGroup(u.ID)

	token, err := h.issueLoginToken(c, u)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	// 登录/注册响应就把 cookie 种下：用户登录后立刻能看到历史图片，
	// 不必等下一次已登录接口调用（Auth 中间件会补发，这里提前一步）。
	middleware.SetAuthCookie(c.Writer, c.Request, token)
	slog.Info("user registered", "uid", u.ID, "role", u.Role)
	c.JSON(http.StatusOK, gin.H{"token": token, "user": u})
}

// joinDefaultGroup 新注册用户自动加入初始公开群（「公共聊天室」）。
func (h *AuthHandler) joinDefaultGroup(userID uint) {
	conv, _, err := h.convs.EnsureDefaultGroup()
	if err != nil {
		slog.Warn("default group ensure failed", "uid", userID, "err", err.Error())
		return
	}
	if err := h.convs.JoinGroup(conv.ID, userID, store.MaxGroupMembers); err != nil {
		if !errors.Is(err, store.ErrGroupFull) {
			slog.Warn("join default group failed", "uid", userID, "err", err.Error())
		}
		return
	}
	// 与 ConversationHandler.initInboxes 保持一致：新注册用户进公共群时同步
	// 当前最新消息作为预览，否则会话列表显示「暂无消息」而聊天里却有历史。
	row := model.UserConversation{UserID: userID, ConversationID: conv.ID}
	if latestID, latestAt, err := h.convs.LatestVisibleMessage(conv.ID); err == nil && latestID > 0 {
		row.LastMessageID = &latestID
		at := latestAt
		row.LastMessageAt = &at
		row.LastReadMessageID = latestID
	}
	if err := h.msgs.UpsertInbox([]model.UserConversation{row}); err != nil {
		slog.Warn("default group inbox failed", "uid", userID, "err", err.Error())
	}
}
