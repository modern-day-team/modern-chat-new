package middleware

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	jwt "github.com/golang-jwt/jwt/v5"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

const TokenTTL = 7 * 24 * time.Hour

// AuthCookieName 与 localStorage 里的 token 是同一个 JWT。
// 浏览器 <img>/<video> 无法附带 Authorization 头，上传文件访问只能靠同源 cookie；
// WebSocket 握手也支持用它替代 query token（避免 token 出现在代理访问日志里）。
const AuthCookieName = "mc_auth"

// UserFrom 从上下文取当前用户（Auth 之后可用）。
func UserFrom(c *gin.Context) *model.User {
	u, _ := c.Get("user")
	if u == nil {
		return nil
	}
	return u.(*model.User)
}

// Claims 解析出的身份。
type Claims struct {
	UID uint
	TV  int64
	// SID 会话 ID（128 位随机）。老 token 无此字段时为空串：
	// 为兼容存量登录态，空 SID 不做会话校验，退化为 tv 单因子。
	SID string
}

// IssueToken 签发 HS256 JWT（claims: uid, tv, sid）。
// sid 在签发时生成，但会话行由 Auth / WS 握手首次见到时 lazy 落库——
// 这样登录链路（密码 / 2FA / 扫码 / SSO / 迁移）7 处签发点不用逐个改。
func IssueToken(uid uint, tv int64, secret string) (string, error) {
	return IssueTokenWithSID(uid, tv, secret, newSessionID())
}

// DeviceSID 按设备指纹生成稳定 sid（HMAC-SHA256，64 hex）。
// 指纹只取用户 + 平台 + 客户端类型：应用版本与 IP 是元数据，变化后只更新同一行，
// 不会因为升级客户端或切换网络就多出一条“设备”。用 JWT_SECRET 做 HMAC 密钥，
// 避免外部猜测设备指纹。
func DeviceSID(uid uint, secret, platform, clientType, deviceID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d|%s|%s|%s", uid, platform, clientType, deviceID)
	return hex.EncodeToString(mac.Sum(nil))
}

// IssueTokenWithSID 签发带指定 sid 的 JWT；登录链路用它复用设备会话行。
func IssueTokenWithSID(uid uint, tv int64, secret, sid string) (string, error) {
	if sid == "" {
		sid = newSessionID()
	}
	now := time.Now()
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"uid": uid,
		"tv":  tv,
		"sid": sid,
		"iat": now.Unix(),
		"exp": now.Add(TokenTTL).Unix(),
	})
	return t.SignedString([]byte(secret))
}

// newSessionID 生成 128 位随机会话 ID（hex，32 字符）。
// NewSessionID 生成每次登录独立的随机会话 ID（不再按设备指纹复用）。
func NewSessionID() string { return newSessionID() }

func newSessionID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand 失败是系统级故障；退化为时间+计数也只影响会话粒度，
		// 不降低 JWT 签名强度（签名仍是 HS256）。
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

// ParseToken 校验并解析 JWT（REST 中间件与 WS 握手共用）。
func ParseToken(tokenStr, secret string) (*Claims, error) {
	tok, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(secret), nil
	})
	if err != nil || !tok.Valid {
		return nil, err
	}
	claims, ok := tok.Claims.(jwt.MapClaims)
	if !ok {
		return nil, jwt.ErrTokenInvalidClaims
	}
	uidF, okU := claims["uid"].(float64)
	tvF, okT := claims["tv"].(float64)
	if !okU || !okT {
		return nil, jwt.ErrTokenInvalidClaims
	}
	sid, _ := claims["sid"].(string) // 老 token 无 sid，容错为空
	return &Claims{UID: uint(uidF), TV: int64(tvF), SID: sid}, nil
}

// Auth 认证中间件：解析 Bearer token、校验 token_version 与会话、装载 user。
// 任何失败一律 401（前端统一跳登录）。
//
// sessions 为可选参数（保持既有调用点兼容）：非 nil 时做会话登记与撤销校验。
// 会话登记是 lazy 的——签发 JWT 的 7 个入口不用逐个改，首次请求自然落库。
func Auth(users *store.UserStore, secret string, sessions ...*store.SessionStore) gin.HandlerFunc {
	var sessionStore *store.SessionStore
	if len(sessions) > 0 {
		sessionStore = sessions[0]
	}
	return func(c *gin.Context) {
		h := c.GetHeader("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			abort401(c)
			return
		}
		cl, err := ParseToken(strings.TrimPrefix(h, "Bearer "), secret)
		if err != nil {
			abort401(c)
			return
		}
		// 鉴权热路径只取必要列，跳过 password_hash / avatar / avatar_thumb。
		// 需要整行写回的 handler（2FA）必须自行 ByID 重载，不能直接 Save 本结果。
		var u *model.User
		if sessionStore != nil {
			// 会话校验：sid 已撤销 → 401（单设备下线立即生效）。
			// 安全收紧：启用会话表后，无 sid 的存量老 token 一律拒绝——
			// 否则单设备撤销只改 revoked_at、不改 tv，老 token 在 7 天 TTL 内
			// 仍可绕过撤销。升级后需重新登录一次（文档已说明）。
			if cl.SID == "" {
				abort401With(c, "登录态需要更新，请重新登录")
				return
			}
			// lazy 登记：签发时只把 sid 写进 JWT，首次认证请求才落库。
			// 必须先 Touch 再校验会话，否则新登录的第一个请求会被误判为
			// "该设备已退出登录"（2026-11-24 集成测试发现的真实缺陷）。
			// 会话活跃时间按 SID 节流写库，避免每请求一次 UPSERT；撤销仍由
			// JOIN 的 revoked_at IS NULL 逐请求校验。
			if authTouch.shouldTouch(cl.SID, time.Now()) {
				if err := sessionStore.TouchOnly(cl.UID, cl.SID,
					ClientPlatform(c.GetHeader("X-Client-Platform")),
					SanitizeHeader(c.GetHeader("X-Client-Type")),
					SanitizeHeader(c.GetHeader("X-Client-Version")),
					c.ClientIP()); err != nil {
					// 会话登记失败不阻断业务（老部署未跑新迁移时表不存在也能继续登录）
					slog.Warn("auth touch session failed", "err", err.Error())
				}
			}
			// 一次 JOIN 同时取「未撤销会话」与用户轻量行（原本两条 SELECT）。
			// 并发到达的同 token 请求（媒体页 N 张图 / 首屏并行 REST）合并为一次查询；
			// 结果不缓存，撤销仍由下一次请求重新校验。
			// 撤销/用户不存在都返回 nil：失败路径再回查一次，仅为保留区分提示。
			u, err = authUserFlights.Do(c.Request.Context(), cl.UID, cl.SID, func(ctx context.Context) (*model.User, error) {
				return users.ByIDSessionCtx(ctx, cl.UID, cl.SID)
			})
			if err != nil {
				slog.Error("auth load user+session", "err", err.Error())
				abort401(c)
				return
			}
			if u == nil {
				fallback, ferr := users.ByIDBasic(cl.UID)
				if ferr != nil {
					slog.Error("auth load user", "err", ferr.Error())
					abort401(c)
					return
				}
				if fallback == nil || fallback.TokenVersion != cl.TV {
					abort401(c)
					return
				}
				abort401With(c, "该设备已退出登录，请重新登录")
				return
			}
			c.Set("sid", cl.SID)
		} else {
			u, err = users.ByIDBasic(cl.UID)
			if err != nil {
				slog.Error("auth load user", "err", err)
				abort401(c)
				return
			}
		}
		if u == nil || u.TokenVersion != cl.TV {
			abort401(c)
			return
		}
		// 顺带写入 HttpOnly cookie，供同源的 <img>/<video> 读取 /uploads 时鉴权。
		// 只用于只读文件访问；REST 接口仍只认 Authorization，避免引入 CSRF 面。
		setAuthCookie(c, strings.TrimPrefix(h, "Bearer "))
		c.Set("user", u)
		c.Set("uid", u.ID)
		c.Next()
	}
}

// UploadAuth 上传文件访问鉴权。
//
// 与 Auth 的区别：额外接受 HttpOnly cookie（浏览器加载 <img>/<video> 时无法带
// Authorization 头）。历史消息里的 /uploads/... 不含签名，登录用户打开旧消息时
// 同源请求会自动带上 cookie，因此不需要迁移数据；未登录访问一律 401。
func UploadAuth(users *store.UserStore, secret string, sessions ...*store.SessionStore) gin.HandlerFunc {
	var sessionStore *store.SessionStore
	if len(sessions) > 0 {
		sessionStore = sessions[0]
	}
	return func(c *gin.Context) {
		token := ""
		if h := c.GetHeader("Authorization"); strings.HasPrefix(h, "Bearer ") {
			token = strings.TrimPrefix(h, "Bearer ")
		} else if v, err := c.Cookie(AuthCookieName); err == nil {
			token = v
		}
		if token == "" {
			abort401(c)
			return
		}
		cl, err := ParseToken(token, secret)
		if err != nil {
			abort401(c)
			return
		}
		// 媒体请求是最热的一条鉴权路径（一页图片消息 = N 次 /uploads 鉴权），
		// 用 Basic 查询避开 avatar MEDIUMTEXT 与密码哈希的读放大；
		// 该链路只判封禁态与身份，不返回资料。
		// 启用会话表时用一次 JOIN 同时校验「会话未撤销 + 用户轻量行」，
		// 把每个附件请求原本的两次 SELECT 压成一次；一页媒体并发请求再经
		// singleflight 合并为一次查询（不缓存，撤销仍即时生效）。
		var u *model.User
		if sessionStore != nil {
			if cl.SID == "" {
				abort401With(c, "登录态需要更新，请重新登录")
				return
			}
			u, err = authUserFlights.Do(c.Request.Context(), cl.UID, cl.SID, func(ctx context.Context) (*model.User, error) {
				return users.ByIDSessionCtx(ctx, cl.UID, cl.SID)
			})
			if err != nil {
				slog.Error("upload auth load user+session", "err", err)
				abort401(c)
				return
			}
			if u == nil {
				// 失败路径回查以保留原有区分：先封禁（403）再会话撤销（401）。
				fallback, ferr := users.ByIDBasic(cl.UID)
				if ferr != nil {
					slog.Error("upload auth load user", "err", ferr.Error())
					abort401(c)
					return
				}
				if fallback == nil || fallback.TokenVersion != cl.TV {
					abort401(c)
					return
				}
				if fallback.IsBanned() {
					c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "账号已被封禁"})
					return
				}
				abort401With(c, "该设备已退出登录，请重新登录")
				return
			}
		} else {
			u, err = users.ByIDBasic(cl.UID)
			if err != nil {
				slog.Error("upload auth load user", "err", err)
				abort401(c)
				return
			}
		}
		if u == nil || u.TokenVersion != cl.TV {
			abort401(c)
			return
		}
		if u.IsBanned() {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "账号已被封禁"})
			return
		}
		// 用 Authorization 头访问文件的客户端（下载器 / 旧前端）也补发 cookie，
		// 下次 <img>/<video> 直接加载同源地址时即可带上。
		setAuthCookie(c, token)
		c.Set("user", u)
		c.Set("uid", u.ID)
		c.Next()
	}
}

// setAuthCookie 写入与 Bearer token 相同的 HttpOnly cookie。
// Secure 仅在 HTTPS（含反代 X-Forwarded-Proto）时开启，避免 HTTP 部署拿不到 cookie。
func setAuthCookie(c *gin.Context, token string) {
	if v, err := c.Cookie(AuthCookieName); err == nil && v == token {
		return
	}
	SetAuthCookie(c.Writer, c.Request, token)
}

// CookieDomain 非空时登录 cookie 的作用域放宽到父域（例如 .example.com）。
// 同一父域下的管理面板（admin.example.com）需要在服务端读取当前聊天站登录态，
// 才能做到「登录过聊天站就自动进入管理面板」；留空则保持 host-only，跨站不可见。
var CookieDomain string

// ChatBridgeCookieName 是给同父域其它站点（管理面板）识别的会话 cookie。
// 与 mc_auth 同名会在管理面板自己的同源 cookie 面前产生歧义，故单独一个名字；
// 值就是同一枚 JWT，管理面板拿它作 Authorization 回调聊天站的 /api/me 换取身份。
const ChatBridgeCookieName = "mc_chat_sess"

// SetAuthCookie 写入登录 cookie（gin 之外的场景：WS 握手、登录/注册响应）。
// 每次带 Authorization 的已登录请求也会经 Auth 中间件补发一次，
// 因此存量用户（localStorage 有 token、浏览器无 cookie）在升级后
// 第一次调用任意已登录接口就会自动获得 cookie，无需重新登录。
func SetAuthCookie(w http.ResponseWriter, r *http.Request, token string) {
	if token == "" {
		return
	}
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     AuthCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(TokenTTL.Seconds()),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	// 跨子域桥接 cookie：只在配置了父域时下发，方便管理面板自动登录
	if CookieDomain != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     ChatBridgeCookieName,
			Value:    token,
			Path:     "/",
			Domain:   CookieDomain,
			MaxAge:   int(TokenTTL.Seconds()),
			HttpOnly: true,
			Secure:   secure,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

// ClearAuthCookie 清除登录 cookie（主动退出登录时调用）。
// 只清 localStorage 的话 cookie 仍有效，退出后 7 天内 /uploads 仍能被同浏览器访问。
func ClearAuthCookie(c *gin.Context) {
	secure := c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https"
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(AuthCookieName, "", -1, "/", "", secure, true)
	// 桥接 cookie 有父域作用域，必须带同样的 Domain 才能删掉
	if CookieDomain != "" {
		c.SetCookie(ChatBridgeCookieName, "", -1, "/", CookieDomain, secure, true)
	}
}

func abort401(c *gin.Context) {
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "登录已失效，请重新登录"})
}
