package auth

import (
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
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
	// mailMu 序列化「发信风控判定 + 占额」，防止并发请求同时通过检查。
	mailMu sync.Mutex
}

// reauthPassword 校验当前密码并将失败计入独立的账号锁定键（scope:username）。
// 仅有登录会话的攻击者不能靠不限次数的再认证接口爆破当前密码。
func (h *AuthHandler) reauthPassword(c *gin.Context, u *model.User, password, scope, wrongMsg, lockedMsg string) bool {
	if u == nil {
		httpx.Fail(c, http.StatusUnauthorized, "用户不存在")
		return false
	}
	ops := store.DefaultOps()
	if h.settings != nil {
		ops = h.settings.Ops()
	}
	key := scope + ":" + u.Username
	if h.loginAttempts != nil && ops.LoginMaxAttempts > 0 {
		if locked, remaining, err := h.loginAttempts.IsLocked(key); err != nil {
			httpx.Internal(c, err)
			return false
		} else if locked {
			httpx.Fail(c, http.StatusTooManyRequests,
				fmt.Sprintf("%s，请 %d 分钟后重试", lockedMsg, int(remaining.Minutes())+1))
			return false
		}
	}
	if password == "" || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		if h.loginAttempts != nil && ops.LoginMaxAttempts > 0 {
			_ = h.loginAttempts.Fail(key, ops.LoginMaxAttempts, ops.LoginLockMinutes)
		}
		httpx.Fail(c, http.StatusBadRequest, wrongMsg)
		return false
	}
	if h.loginAttempts != nil {
		_ = h.loginAttempts.Reset(key)
	}
	return true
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

// dummyHash 恒定时间路径用：用户不存在时也执行一次 bcrypt 比对，抹平主要时序差异。
var dummyHash = func() string {
	h, _ := bcrypt.GenerateFromPassword([]byte("timing-equalizer"), 10)
	return string(h)
}()

// issueLoginToken 登录签发统一入口：按设备指纹生成稳定 sid，并在签发前激活会话行。
// 所有登录/注册/2FA/扫码/SSO/迁移路径都必须走这里，否则仍会刷出重复设备。
func (h *AuthHandler) issueLoginToken(c *gin.Context, u *model.User) (string, error) {
	platform := middleware.ClientPlatform(firstNonEmpty(c.GetHeader("X-Client-Platform"), "web"))
	clientType := middleware.SanitizeHeader(c.GetHeader("X-Client-Type"))
	appVersion := middleware.SanitizeHeader(c.GetHeader("X-Client-Version"))
	// 旧客户端没有设备 ID 时为空串，指纹退化为平台 + UA，行为保持兼容。
	deviceID := middleware.SanitizeHeader(c.GetHeader("X-Client-Device-ID"))
	if h.sessions != nil {
		// 每次登录都用独立随机 sid：不再按设备指纹复用，旧 JWT 不能靠
		// 同设备重新登录触发 Activate 复活。deviceID 仍用于客户端标识展示。
		_ = deviceID
		sid := middleware.NewSessionID()
		if _, err := h.sessions.Activate(u.ID, sid, platform, clientType, appVersion, c.ClientIP()); err != nil {
			return "", err
		}
		return middleware.IssueTokenWithSID(u.ID, u.TokenVersion, h.cfg.JWTSecret, sid)
	}
	return middleware.IssueToken(u.ID, u.TokenVersion, h.cfg.JWTSecret)
}

// _ 保留 time 导入（auth_mail.go 的 afterLogin 使用 time.Now）。
var _ = time.Now

// _ 保留 slog 导入（auth_mail.go 的 mailGuard 使用 slog.Error）。
var _ = slog.Error
