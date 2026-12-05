package handler

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// AuthHandler 认证相关。
type AuthHandler struct {
	cfg    config.Config
	users  *store.UserStore
	resets *store.PasswordResetStore
	mailer *service.Mailer
	convs  *store.ConversationStore
	msgs   *store.MessageStore
	// storage 头像落地层：本地部署写 DATA_DIR/uploads，配置了对象存储就写对象存储。
	// 可为 nil（测试 / 未装配），此时 UpdateMe 拒绝 data URL 头像并给出明确错误。
	storage service.Storage
	// settings 用于读取「是否开放注册」这类可运营开关（可为 nil）
	settings *store.SettingStore
	// mailSends 发信风控计数（日限额 / 发送间隔；可为 nil）
	mailSends *store.MailSendStore
	// invites 邀请码核销（注册需要邀请码时使用）
	invites *store.InviteStore
	// loginAttempts 账号级登录失败锁定
	loginAttempts *store.LoginAttemptStore
	// emailCodes 注册邮箱验证码
	emailCodes *store.EmailCodeStore
	// twofaCodes 两步验证一次性恢复码（两步验证关闭时也持有，动作幂等）
	twofaCodes *store.TwofaRecoveryCodeStore
	// migrate 旧站迁移服务（迁移功能关闭时也可为 nil，MigrateLogin 返回 503）
	migrate *service.MigrateService
	// sessions 登录会话存储：登录时按设备指纹激活会话行，nil 时退化为随机 sid（测试）
	sessions *store.SessionStore
}

func NewAuthHandler(
	cfg config.Config,
	users *store.UserStore,
	resets *store.PasswordResetStore,
	mailer *service.Mailer,
	convs *store.ConversationStore,
	msgs *store.MessageStore,
	settings *store.SettingStore,
	invites *store.InviteStore,
	loginAttempts *store.LoginAttemptStore,
	emailCodes *store.EmailCodeStore,
	twofaCodes *store.TwofaRecoveryCodeStore,
	migrate *service.MigrateService,
) *AuthHandler {
	return &AuthHandler{
		cfg: cfg, users: users, resets: resets, mailer: mailer,
		convs: convs, msgs: msgs, settings: settings,
		invites: invites, loginAttempts: loginAttempts, twofaCodes: twofaCodes,
		emailCodes: emailCodes, migrate: migrate,
	}
}

// SetStorage 注入头像存储实现（router 装配时调用；nil 时头像上传返回明确错误）。
func (h *AuthHandler) SetStorage(s service.Storage) { h.storage = s }

// SetSessions 注入会话存储（router 装配时调用）。
func (h *AuthHandler) SetSessions(s *store.SessionStore) { h.sessions = s }

// SetMailGuard 装配发信风控（可为 nil：测试环境不限流）。
func (h *AuthHandler) SetMailGuard(g *store.MailSendStore) { h.mailSends = g }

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
		fail(c, http.StatusTooManyRequests, "操作过于频繁，请稍后再试")
		return false
	}
	if restriction == nil {
		return true
	}
	slog.Warn("mail send restricted", "email", email, "ip", c.ClientIP(), "kind", kind,
		"reason", restriction.Reason, "until", restriction.Until)
	fail(c, http.StatusTooManyRequests, restriction.Message())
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

// issueLoginToken 登录签发统一入口：按设备指纹生成稳定 sid，并在签发前激活会话行。
// 所有登录/注册/2FA/扫码/SSO/迁移路径都必须走这里，否则仍会刷出重复设备。
func (h *AuthHandler) issueLoginToken(c *gin.Context, u *model.User) (string, error) {
	platform := middleware.ClientPlatform(firstNonEmpty(c.GetHeader("X-Client-Platform"), "web"))
	clientType := middleware.SanitizeHeader(c.GetHeader("X-Client-Type"))
	appVersion := middleware.SanitizeHeader(c.GetHeader("X-Client-Version"))
	// 旧客户端没有设备 ID 时为空串，指纹退化为平台 + UA，行为保持兼容。
	deviceID := middleware.SanitizeHeader(c.GetHeader("X-Client-Device-ID"))
	if h.sessions != nil {
		sid := middleware.DeviceSID(u.ID, h.cfg.JWTSecret, platform, clientType, deviceID)
		if _, err := h.sessions.Activate(u.ID, sid, platform, clientType, appVersion, c.ClientIP()); err != nil {
			return "", err
		}
		return middleware.IssueTokenWithSID(u.ID, u.TokenVersion, h.cfg.JWTSecret, sid)
	}
	return middleware.IssueToken(u.ID, u.TokenVersion, h.cfg.JWTSecret)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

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
		fail(c, http.StatusForbidden, "站点已关闭注册，请联系管理员")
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
	if !bind(c, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if msg := validateUsername(req.Username); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	nickname := strings.TrimSpace(req.Nickname)
	if msg := validateNickname(nickname); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}

	if existing, err := h.users.ByUsername(req.Username); err != nil {
		internal(c, err)
		return
	} else if existing != nil {
		fail(c, http.StatusConflict, "用户名已被占用")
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
			fail(c, http.StatusBadRequest, "请填写邀请码")
			return
		}
		if h.invites == nil {
			internal(c, fmt.Errorf("invite store not initialized"))
			return
		}
		ok, err := h.invites.Consume(code)
		if err != nil {
			internal(c, err)
			return
		}
		if !ok {
			fail(c, http.StatusBadRequest, "邀请码无效、已用完或已过期")
			return
		}
		inviteUsed = code
	}

	// 只需要布尔语义（是否首个账号）：用 EXISTS 而不是 COUNT(*)，
	// 注册路径同样不该为一次判空扫全表
	hasUsers, err := h.users.HasUsers()
	if err != nil {
		internal(c, err)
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
			fail(c, http.StatusBadRequest, "请填写邮箱")
			return
		}
		if msg := validateEmail(email); msg != "" {
			fail(c, http.StatusBadRequest, msg)
			return
		}
		if existing, err := h.users.ByEmail(email); err != nil {
			internal(c, err)
			return
		} else if existing != nil {
			fail(c, http.StatusConflict, "邮箱已被绑定")
			return
		}
		if needCode {
			if h.emailCodes == nil {
				internal(c, fmt.Errorf("email code store not initialized"))
				return
			}
			code := strings.TrimSpace(req.EmailCode)
			if code == "" {
				fail(c, http.StatusBadRequest, "请填写邮箱验证码")
				return
			}
			ok, err := h.emailCodes.Verify(email, store.EmailVerifyPurposeRegister, code)
			if err != nil {
				internal(c, err)
				return
			}
			if !ok {
				fail(c, http.StatusUnprocessableEntity, "验证码错误或已过期，请重新获取")
				return
			}
			emailVerified = true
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
		fail(c, http.StatusServiceUnavailable, "站点要求邮箱验证但邮件服务未配置，请联系站长")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), 10)
	if err != nil {
		internal(c, err)
		return
	}

	u := &model.User{
		Username:     req.Username,
		PasswordHash: string(hash),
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
			fail(c, http.StatusConflict, "用户名已被占用")
			return
		}
		internal(c, err)
		return
	}
	// 用户已落库：邀请码不再退还（后续发欢迎消息/签发 token 失败也不该重复占名额）
	registrationDone = true

	// 新用户自动加入初始公开群；失败只记日志，不阻断注册
	h.joinDefaultGroup(u.ID)

	token, err := h.issueLoginToken(c, u)
	if err != nil {
		internal(c, err)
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

// Login 登录；封禁用户直接拒绝。
func (h *AuthHandler) Login(c *gin.Context) {
	var req credentials
	if !bind(c, &req) {
		return
	}
	username := strings.TrimSpace(req.Username)

	// 账号级锁定（阈值配 0 即关闭）；IP 限流在中间件层照常生效，两者互补
	ops := store.DefaultOps()
	if h.settings != nil {
		ops = h.settings.Ops()
	}
	locking := ops.LoginMaxAttempts > 0 && h.loginAttempts != nil
	if locking {
		locked, remaining, lErr := h.loginAttempts.IsLocked(username)
		if lErr != nil {
			internal(c, lErr)
			return
		}
		if locked {
			fail(c, http.StatusTooManyRequests,
				fmt.Sprintf("登录失败次数过多，账号已锁定，请 %d 分钟后重试", int(remaining.Minutes())+1))
			return
		}
	}

	u, err := h.users.ByUsername(username)
	if err != nil {
		internal(c, err)
		return
	}
	if u == nil || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.Password)) != nil {
		if locking {
			if fErr := h.loginAttempts.Fail(username, ops.LoginMaxAttempts, ops.LoginLockMinutes); fErr != nil {
				// 计数失败不该让登录接口变成 500（否则等于给攻击者一个禁用手段）
				slog.Error("record login failure failed", "err", fErr.Error())
			}
		}
		// 登录失败是安全审计要点（撞库/暴力破解的早期信号），只记用户名与来源，不记密码
		slog.Warn("login failed", "username", req.Username, "ip", c.ClientIP())
		fail(c, http.StatusBadRequest, "用户名或密码错误")
		return
	}
	// 凭据正确即清零：封禁与否不影响，避免被封用户解锁后还背着旧计数
	if h.loginAttempts != nil {
		_ = h.loginAttempts.Reset(username)
	}
	if u.IsBanned() {
		slog.Warn("login rejected: banned", "uid", u.ID, "username", u.Username, "ip", c.ClientIP())
		msg := "账号已被封禁"
		if u.BanReason != nil && *u.BanReason != "" {
			msg += "：" + *u.BanReason
		}
		if u.BannedUntil != nil && u.BannedUntil.Year() < 2100 {
			msg += "（至 " + u.BannedUntil.Format("2006-01-02 15:04") + "）"
		}
		fail(c, http.StatusForbidden, msg)
		return
	}
	// 两步验证（默认关闭，用户在设置页自行开启）：密码正确后还要第二因子。
	// 这里只发短寿命的 2FA 票据（绑定 uid，5 分钟），真正的 JWT 等 verify 通过才签。
	// 响应形状与常规登录不同（无 token/user），前端据此切到两步验证表单。
	if u.TwofaEnabled {
		ticket, tErr := twofaIssueTicket(u.ID)
		if tErr != nil {
			internal(c, tErr)
			return
		}
		slog.Info("2fa required", "uid", u.ID, "method", u.TwofaMethod)
		c.JSON(http.StatusOK, gin.H{"twofa": true, "ticket": ticket, "method": u.TwofaMethod})
		return
	}
	token, err := h.issueLoginToken(c, u)
	if err != nil {
		internal(c, err)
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
		fail(c, http.StatusServiceUnavailable, "迁移功能未启用")
		return
	}
	var req struct {
		Token string `json:"token"`
		Key   string `json:"key"`
	}
	if !bind(c, &req) {
		return
	}
	u, err := h.migrate.LoginByTicket(req.Token, req.Key)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrTicketInvalid):
			fail(c, http.StatusUnauthorized, "登录票据无效或已过期")
		case errors.Is(err, service.ErrMigrateDisabled):
			fail(c, http.StatusServiceUnavailable, "迁移功能未启用")
		default:
			internal(c, err)
		}
		return
	}
	if u.IsBanned() {
		fail(c, http.StatusForbidden, "账号已被封禁")
		return
	}
	// 迁移票据只证明旧站身份；新站 2FA 仍需第二因子校验，避免绕过。
	if u.TwofaEnabled {
		ticket, tErr := twofaIssueTicket(u.ID)
		if tErr != nil {
			internal(c, tErr)
			return
		}
		slog.Info("2fa required via migration", "uid", u.ID, "method", u.TwofaMethod)
		c.JSON(http.StatusOK, gin.H{"twofa": true, "ticket": ticket, "method": u.TwofaMethod})
		return
	}
	token, err := h.issueLoginToken(c, u)
	if err != nil {
		internal(c, err)
		return
	}
	middleware.SetAuthCookie(c.Writer, c.Request, token)
	slog.Info("user login via migration ticket", "uid", u.ID, "ip", c.ClientIP())
	c.JSON(http.StatusOK, gin.H{"token": token, "user": u})
}

// dummyHash 恒定时间路径用：用户不存在时也执行一次 bcrypt 比对，抹平主要时序差异。
var dummyHash = func() string {
	h, _ := bcrypt.GenerateFromPassword([]byte("timing-equalizer"), 10)
	return string(h)
}()

// Forgot 提交邮箱：始终返回 ok 且保持近似恒定耗时（不泄露邮箱是否存在）。
func (h *AuthHandler) Forgot(c *gin.Context) {
	var req struct {
		Email string `json:"email"`
	}
	if !bind(c, &req) {
		return
	}
	req.Email = service.NormalizeEmail(req.Email)
	if msg := validateEmail(req.Email); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	u, err := h.users.ByEmail(req.Email)
	if err != nil {
		internal(c, err)
		return
	}
	if u != nil {
		// 风控在生成令牌之前：被限额拦下的请求不该往库里写一条可用令牌
		if !h.mailGuard(c, req.Email, "reset") {
			return
		}
		token := randomToken(32)
		if err := h.resets.Create(u.ID, token); err != nil {
			internal(c, err)
			return
		}
		link := h.cfg.FrontendURLs[0] + "/forgot?token=" + token
		h.mailer.SendResetLink(req.Email, u.Username, link, token)
		h.mailRecord(req.Email, c.ClientIP(), "reset")
	} else {
		// 均衡耗时：执行一次等价的 bcrypt 比对
		_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(req.Email))
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Reset 用令牌设新密码；成功后 token_version+1 全端失效。
func (h *AuthHandler) Reset(c *gin.Context) {
	var req struct {
		Token       string `json:"token"`
		NewPassword string `json:"newPassword"`
	}
	if !bind(c, &req) {
		return
	}
	if msg := validatePassword(req.NewPassword); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	pr, err := h.resets.Valid(req.Token)
	if err != nil {
		internal(c, err)
		return
	}
	if pr == nil {
		fail(c, http.StatusUnprocessableEntity, "重置令牌无效或已过期")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), 10)
	if err != nil {
		internal(c, err)
		return
	}
	u, err := h.users.ByID(pr.UserID)
	if err != nil {
		internal(c, err)
		return
	}
	if u == nil {
		fail(c, http.StatusNotFound, "用户不存在")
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
			fail(c, http.StatusBadRequest, "重置链接已失效，请重新申请")
			return
		}
		internal(c, err)
		return
	}
	slog.Info("password reset", "uid", u.ID)
	// 密码重置后旧连接仍缓存着握手时的 tv，必须主动断开（否则可继续收发）。
	notifyFor(c).KickUser(u.ID, "密码已被重置，请重新登录")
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
		fail(c, http.StatusForbidden, "站点已关闭注册，请联系管理员")
		return
	}
	if !ops.RequireEmailVerify {
		fail(c, http.StatusBadRequest, "本站未开启邮箱验证")
		return
	}

	var req struct {
		Email string `json:"email"`
	}
	if !bind(c, &req) {
		return
	}
	email := service.NormalizeEmail(req.Email)
	if email == "" {
		fail(c, http.StatusBadRequest, "请填写邮箱")
		return
	}
	if msg := validateEmail(email); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	if existing, err := h.users.ByEmail(email); err != nil {
		internal(c, err)
		return
	} else if existing != nil {
		fail(c, http.StatusConflict, "邮箱已被绑定")
		return
	}
	if h.emailCodes == nil {
		internal(c, fmt.Errorf("email code store not initialized"))
		return
	}

	if !h.mailerReady() {
		fail(c, http.StatusServiceUnavailable, "站点尚未配置邮件服务，暂时无法发送验证码")
		return
	}

	// 发信风控先于发码：被限额时不生成可用验证码，也不留冷却状态
	if !h.mailGuard(c, email, "code") {
		return
	}
	code, retryAfter, err := h.emailCodes.Issue(email, store.EmailVerifyPurposeRegister)
	if err != nil {
		internal(c, err)
		return
	}
	if code == "" {
		c.JSON(http.StatusOK, gin.H{"ok": true, "cooldownSeconds": int(retryAfter.Seconds()) + 1})
		return
	}
	if err := h.mailer.SendVerifyCode(email, "", code, store.EmailCodeTTL); err != nil {
		// 发不出去必须明说：否则用户会一直等一封不会来的邮件
		fail(c, http.StatusServiceUnavailable, "验证邮件发送失败，请联系管理员检查邮件服务")
		return
	}
	h.mailRecord(email, c.ClientIP(), "code")
	slog.Info("email verify code sent", "ip", c.ClientIP())
	c.JSON(http.StatusOK, gin.H{"ok": true, "cooldownSeconds": int(store.EmailCodeCooldown.Seconds())})
}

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
			sess, sErr := h.sessions.ActiveBySID(cl.SID)
			if sErr != nil {
				// 撤销失败不该让退出接口 500：cookie 仍会被清，前端也会清本地 token
				slog.Warn("logout load session failed", "err", sErr.Error())
			} else if sess != nil && sess.UserID == cl.UID {
				if _, rErr := h.sessions.Revoke(cl.UID, sess.ID); rErr != nil {
					slog.Warn("logout revoke session failed", "uid", cl.UID, "err", rErr.Error())
				}
			}
			// 撤销只影响后续 HTTP 鉴权；已建立的 WS 仍缓存着握手时的身份，
			// 必须显式断开，否则该设备还能继续收发消息。
			notifyFor(c).KickSession(cl.SID, "该设备已退出登录")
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
		internal(c, err)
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
	if !bind(c, &req) {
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
		internal(c, err)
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
		} else if !validAvatarDataURL(a) && !validAvatarThumbDataURL(a) {
			// 已经上传好的本站 URL（新客户端先 upload 再 PATCH）也允许，
			// 只要归属本站——否则可把头像换成任意外链，泄露访客 IP。
			if h.storage == nil || !h.storage.Owns(a) {
				fail(c, http.StatusBadRequest, "头像格式不支持（仅 png/jpeg/webp 或本站上传地址）")
				return
			}
			u.Avatar = a
		} else {
			// data URL：服务端转存到当前存储实现（本地磁盘 / 对象存储），
			// 数据库只留 URL。这样头像跟着 storage 配置走，不再把 256KB
			// base64 塞进用户行，也避免每次 GET /me 都拉一遍大字段。
			stored, err := h.storeAvatarDataURL(a, maxAvatarLen)
			if err != nil {
				internal(c, err)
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
		} else if !validAvatarThumbDataURL(th) {
			if h.storage == nil || !h.storage.Owns(th) {
				fail(c, http.StatusBadRequest, "头像缩略图格式不支持（仅 png/jpeg/webp 或本站上传地址）")
				return
			}
			u.AvatarThumb = th
		} else {
			stored, err := h.storeAvatarDataURL(th, maxAvatarThumbLen)
			if err != nil {
				internal(c, err)
				return
			}
			u.AvatarThumb = stored
		}
	}

	if req.Nickname != nil {
		n := strings.TrimSpace(*req.Nickname)
		if msg := validateNickname(n); msg != "" {
			fail(c, http.StatusBadRequest, msg)
			return
		}
		u.Nickname = n
	}
	emailChanged := false
	if req.Email != nil {
		e := service.NormalizeEmail(*req.Email)
		if msg := validateEmail(e); msg != "" {
			fail(c, http.StatusBadRequest, msg)
			return
		}
		emailChanged = e == "" || u.Email == nil || *u.Email != e
		// 换绑/解绑登录邮箱必须再认证当前密码：会话令牌可能是偷来的
		// （XSS / 恶意扩展 / 共用机器的残留登录），只验新邮箱归属的话，
		// 拿到会话就能把账号邮箱改成攻击者的地址，再走忘记密码接管账号。
		if emailChanged {
			if req.Password == "" || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.Password)) != nil {
				fail(c, http.StatusBadRequest, "密码不正确")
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
				fail(c, http.StatusBadRequest, "站点未配置邮件服务，暂不支持修改邮箱")
				return
			}
			existing, err := h.users.ByEmail(e)
			if err != nil {
				internal(c, err)
				return
			}
			if existing != nil && existing.ID != u.ID {
				fail(c, http.StatusConflict, "邮箱已被绑定")
				return
			}
			code := strings.TrimSpace(req.EmailCode)
			if code == "" {
				fail(c, http.StatusBadRequest, "请先获取新邮箱的验证码")
				return
			}
			if h.emailCodes == nil {
				internal(c, fmt.Errorf("email code store not initialized"))
				return
			}
			ok, err := h.emailCodes.Verify(e, store.EmailVerifyPurposeChange, code)
			if err != nil {
				internal(c, err)
				return
			}
			if !ok {
				fail(c, http.StatusUnprocessableEntity, "验证码错误或已过期，请重新获取")
				return
			}
			u.Email = &e
			u.EmailVerified = true
		}
		// 邮箱没变化：什么都不做（不改验证状态，避免「只改昵称」把它清掉）
	}
	// 落库前重新读整行：上面的头像转存（落盘 / 对象存储）可能耗时数百毫秒，
	// 期间管理员可能已封禁或重置密码。沿用函数开头读到的旧行整行 Save 会把
	// banned_until / token_version / password_hash 覆盖回旧值。用最新行承载
	// 安全字段，只覆盖本次请求实际改动的资料列，把并发窗口缩到一次查询。
	fresh, err := h.users.ByID(me.ID)
	if err != nil {
		internal(c, err)
		return
	}
	if fresh == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "用户不存在"})
		return
	}
	if req.Nickname != nil {
		fresh.Nickname = u.Nickname
	}
	if req.Avatar != nil {
		fresh.Avatar = u.Avatar
		// 换主图时 AvatarThumb 可能被清空，必须一并带上
		fresh.AvatarThumb = u.AvatarThumb
	}
	if req.AvatarThumb != nil {
		fresh.AvatarThumb = u.AvatarThumb
	}
	if emailChanged {
		fresh.Email = u.Email
		fresh.EmailVerified = u.EmailVerified
	}
	u = fresh
	if err := h.users.Save(u); err != nil {
		internal(c, err)
		return
	}
	// 资料变更实时同步：广播给好友与同会话成员（含本人多端），
	// 否则对方会话列表里的昵称/头像要刷新页面才更新。
	notifyFor(c).NotifyUserChange(u.ID, u.Nickname, u.Avatar, u.AvatarColor)
	c.JSON(http.StatusOK, u)
}

// EmailCodeChange 发送换绑邮箱验证码（登录后；验证码发往**新邮箱**）。
//
// 与注册发码分开：注册要检查「站点是否开放注册」，换绑只需要登录态，
// 且必须排除「新邮箱与当前邮箱相同」「新邮箱已被别人占用」。
// 发码前校验当前密码：否则被盗会话可以把接口当成向任意邮箱发信的跳板。
func (h *AuthHandler) EmailCodeChange(c *gin.Context) {
	if !h.mailerReady() {
		fail(c, http.StatusServiceUnavailable, "站点未配置邮件服务，暂不支持修改邮箱")
		return
	}
	u := middleware.UserFrom(c)
	var req struct {
		Email string `json:"email"`
		// Password 发码前再认证：避免被盗会话当成向任意邮箱发信的跳板，
		// 也让换绑链路从第一步起就要求本人凭据。
		Password string `json:"password"`
	}
	if !bind(c, &req) {
		return
	}
	if req.Password == "" || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.Password)) != nil {
		fail(c, http.StatusBadRequest, "密码不正确")
		return
	}
	email := service.NormalizeEmail(req.Email)
	if email == "" {
		fail(c, http.StatusBadRequest, "请填写邮箱")
		return
	}
	if msg := validateEmail(email); msg != "" {
		fail(c, http.StatusBadRequest, msg)
		return
	}
	if u.Email != nil && *u.Email == email {
		fail(c, http.StatusBadRequest, "新邮箱与当前邮箱相同")
		return
	}
	if existing, err := h.users.ByEmail(email); err != nil {
		internal(c, err)
		return
	} else if existing != nil && existing.ID != u.ID {
		fail(c, http.StatusConflict, "邮箱已被绑定")
		return
	}
	if h.emailCodes == nil {
		internal(c, fmt.Errorf("email code store not initialized"))
		return
	}

	if !h.mailGuard(c, email, "code") {
		return
	}
	code, retryAfter, err := h.emailCodes.Issue(email, store.EmailVerifyPurposeChange)
	if err != nil {
		internal(c, err)
		return
	}
	if code == "" {
		c.JSON(http.StatusOK, gin.H{"ok": true, "cooldownSeconds": int(retryAfter.Seconds()) + 1})
		return
	}
	if err := h.mailer.SendVerifyCode(email, u.Username, code, store.EmailCodeTTL); err != nil {
		fail(c, http.StatusServiceUnavailable, "验证邮件发送失败，请稍后重试")
		return
	}
	h.mailRecord(email, c.ClientIP(), "code")
	slog.Info("email change code sent", "uid", u.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "cooldownSeconds": int(store.EmailCodeCooldown.Seconds())})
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
		slog.Warn("mail guard unavailable, allow", "err", err.Error(), "kind", kind)
		return true
	}
	if r != nil {
		slog.Warn("mail restricted", "kind", kind, "reason", r.Reason, "until", r.Until)
		return false
	}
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
