package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// ---- 统一登录（聚合登录中心 login.example.com）----
//
// 登录态由聚合登录中心签发，本站只做「一次性票据」中转：
//
//	GET  /api/auth/sso/start     → 302 到聚合登录中心的授权页
//	GET  /api/auth/sso/callback  → code 换 access_token → 取用户资料 → 本地账号关联
//	                                → 签发一次性票据 → 302 回本站 /sso/callback?ticket=…
//	POST /api/auth/sso/exchange  → 用票据换本站 JWT（票据一次性）
//
// 为什么不用「直接回传长期 JWT」：那样令牌会出现在浏览器地址栏与
// Referer 链里；一次性票据用完即废，泄漏窗口只有一次跳转。

// ssoTicketTTL 一次性票据有效期（5 分钟）。
const ssoTicketTTL = 5 * time.Minute

type ssoProfile struct {
	// Sub 聚合账号唯一标识（中心返回的是数字，JSON 解码成 any 再转字符串）
	Sub      any    `json:"sub"`
	Username string `json:"username"`
	Nickname string `json:"nickname"`
	Email    string `json:"email"`
	// EmailVerified 聚合中心是否证明该邮箱归属；缺失/未验证一律不能用于认领已有账号。
	EmailVerified bool   `json:"email_verified"`
	Avatar        string `json:"avatar"`
}

type ssoTicketEntry struct {
	userID  uint
	expires time.Time
	used    bool
	// bind 绑定发起浏览器：票据必须与同一浏览器持有的 mc_sso_bind cookie 一致才可核销。
	// 否则「把带 ?ticket= 的链接转给受害者」即可直接完成换号（登录 CSRF / 会话固定）。
	bind string
}

// ssoNewTicketBind 生成票据与浏览器的绑定串。
func ssoNewTicketBind() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// ssoTickets 一次性票据表（进程内）。站点为单实例部署，
// 票据只在一次跳转里存活，无需落库；重启后未用票据自然作废。
var ssoTickets = struct {
	sync.Mutex
	m map[string]ssoTicketEntry
}{m: map[string]ssoTicketEntry{}}

// ssoIssueTicket 签发一次性票据，返回明文票据（只此一次可见）。
func ssoIssueTicket(userID uint, bind string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	ssoTickets.Lock()
	defer ssoTickets.Unlock()
	now := time.Now()
	// 顺手清理过期票据，避免长期运行内存增长。
	for k, v := range ssoTickets.m {
		if now.After(v.expires) {
			delete(ssoTickets.m, k)
		}
	}
	ssoTickets.m[token] = ssoTicketEntry{userID: userID, expires: now.Add(ssoTicketTTL), bind: bind}
	return token, nil
}

// ssoConsumeTicket 核销票据（一次性）：票据须与浏览器持有的 bind 一致，返回用户 ID。
func ssoConsumeTicket(token, bind string) (uint, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return 0, fmt.Errorf("缺少登录票据")
	}
	ssoTickets.Lock()
	defer ssoTickets.Unlock()
	e, ok := ssoTickets.m[token]
	if !ok || e.used || time.Now().After(e.expires) {
		return 0, fmt.Errorf("登录票据无效或已过期")
	}
	if e.bind == "" || subtle.ConstantTimeCompare([]byte(e.bind), []byte(bind)) != 1 {
		return 0, fmt.Errorf("登录票据不属于当前浏览器")
	}
	e.used = true
	ssoTickets.m[token] = e
	return e.userID, nil
}

// ssoSignState 给回跳地址签名（HMAC-SHA256，用 JWT_SECRET 派生）。
// 载荷含一次性随机串 n，绑定本次浏览器（服务端登记后才可校验通过）。
func (h *AuthHandler) ssoSignState(redirect, nonce string) string {
	raw, _ := json.Marshal(map[string]any{
		"r": redirect,
		"t": time.Now().Unix(),
		"n": nonce,
	})
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(h.cfg.JWTSecret))
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

// ssoStateNonces 记录已签发的 state 随机串（一次性，10 分钟内有效）。
var ssoStateNonces = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

// ssoIssueStateNonce 登记一个新的 state 随机串。
func ssoIssueStateNonce() string {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	nonce := hex.EncodeToString(raw)
	now := time.Now()
	ssoStateNonces.Lock()
	defer ssoStateNonces.Unlock()
	for k, v := range ssoStateNonces.m {
		if now.After(v) {
			delete(ssoStateNonces.m, k)
		}
	}
	ssoStateNonces.m[nonce] = now.Add(10 * time.Minute)
	return nonce
}

// ssoStateCookie 保存本次浏览器会话持有的 state 随机串。
const ssoStateCookie = "mc_sso_state"

// ssoTicketBindCookie 把票据与发起浏览器绑定（同浏览器才能核销票据）。
const ssoTicketBindCookie = "mc_sso_bind"

// ssoConsumeStateNonce 校验并作废 state 随机串（一次性，防登录 CSRF）。
func ssoConsumeStateNonce(nonce string) bool {
	if nonce == "" {
		return false
	}
	ssoStateNonces.Lock()
	defer ssoStateNonces.Unlock()
	exp, ok := ssoStateNonces.m[nonce]
	if !ok || time.Now().After(exp) {
		return false
	}
	delete(ssoStateNonces.m, nonce)
	return true
}

// ssoSafeNext 校验回跳地址：只允许站内相对路径，防开放重定向。
func ssoSafeNext(raw string) string {
	r := strings.TrimSpace(raw)
	if r == "" || !strings.HasPrefix(r, "/") {
		return "/chat"
	}
	if strings.HasPrefix(r, "//") || strings.HasPrefix(r, "/\\") {
		return "/chat"
	}
	if strings.ContainsAny(r, "\r\n\t") {
		return "/chat"
	}
	return r
}

// ssoVerifyState 校验 state 签名并取回原始回跳地址。
func (h *AuthHandler) ssoVerifyState(state, expectedNonce string) (string, error) {
	parts := strings.SplitN(strings.TrimSpace(state), ".", 2)
	if len(parts) != 2 {
		return "", fmt.Errorf("state 格式错误")
	}
	mac := hmac.New(sha256.New, []byte(h.cfg.JWTSecret))
	mac.Write([]byte(parts[0]))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(parts[1])) {
		return "", fmt.Errorf("state 签名不匹配")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", err
	}
	var payload struct {
		R string `json:"r"`
		T int64  `json:"t"`
		N string `json:"n"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", fmt.Errorf("state 格式错误")
	}
	now := time.Now().Unix()
	if payload.T <= 0 || now-payload.T > 600 || payload.T-now > 60 {
		return "", fmt.Errorf("state 已过期")
	}
	if payload.N == "" || !hmac.Equal([]byte(payload.N), []byte(expectedNonce)) {
		return "", fmt.Errorf("state 与当前浏览器不匹配")
	}
	if !ssoConsumeStateNonce(payload.N) {
		return "", fmt.Errorf("state 无效或已被使用")
	}
	redirect := ssoSafeNext(payload.R)
	return redirect, nil
}

// ssoRedirectURI 本站在聚合登录中心登记的回调地址。
func (h *AuthHandler) ssoRedirectURI() string {
	return strings.TrimRight(h.cfg.SSOSiteURL, "/") + "/api/auth/sso/callback"
}

// ssoCallbackPage 回跳页面（站内 SPA 路由）。
func (h *AuthHandler) ssoCallbackPage() string {
	return strings.TrimRight(h.cfg.SSOSiteURL, "/") + h.cfg.SSOAppBase + "/sso/callback"
}

// SSOStatus GET /api/auth/sso/status —— 免鉴权：前端据此决定是否展示「统一登录」入口。
// 只暴露开关布尔值，不泄露中心地址与凭据。
func (h *AuthHandler) SSOStatus(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"enabled": h.cfg.SSOEnabled()})
}

// SSOStart 跳转聚合登录中心的授权页。
func (h *AuthHandler) SSOStart(c *gin.Context) {
	if !h.cfg.SSOEnabled() {
		httpx.Fail(c, http.StatusNotFound, "统一登录未启用")
		return
	}
	redirect := ssoSafeNext(c.Query("redirect"))
	nonce := ssoIssueStateNonce()
	if nonce == "" {
		httpx.Fail(c, http.StatusInternalServerError, "登录请求生成失败，请重试")
		return
	}
	// 随机串同时写入 Cookie，回调时要求浏览器带回同一个值：
	// 这样别人拿到的 state 无法在别的浏览器里使用（防登录 CSRF）。
	secureCookie := strings.HasPrefix(strings.ToLower(h.cfg.SSOSiteURL), "https://")
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(ssoStateCookie, nonce, 600, "/", "", secureCookie, true)
	q := url.Values{}
	q.Set("client_id", h.cfg.SSOClientID)
	q.Set("redirect_uri", h.ssoRedirectURI())
	q.Set("state", h.ssoSignState(redirect, nonce))
	q.Set("scope", "profile")
	c.Redirect(http.StatusFound, strings.TrimRight(h.cfg.SSOHubURL, "/")+"/oauth/authorize?"+q.Encode())
}

// SSOCallback 聚合登录中心回调：用 code 换令牌、取资料、关联本地账号、签一次性票据。
func (h *AuthHandler) SSOCallback(c *gin.Context) {
	if !h.cfg.SSOEnabled() {
		httpx.Fail(c, http.StatusNotFound, "统一登录未启用")
		return
	}
	// 本流程所有 SSO cookie（state / 票据绑定）用同一套 Secure 策略。
	secureCookie := strings.HasPrefix(strings.ToLower(h.cfg.SSOSiteURL), "https://")
	stateCookie, _ := c.Cookie(ssoStateCookie)
	redirect, err := h.ssoVerifyState(c.Query("state"), stateCookie)
	if err != nil {
		httpx.Fail(c, http.StatusBadRequest, "登录请求已失效，请重新发起")
		return
	}
	// state 已核销，清掉浏览器里的副本。清理同样会下发 Set-Cookie，
	// Secure 策略必须与写入时一致（不能用字面 false）。
	c.SetCookie(ssoStateCookie, "", -1, "/", "", secureCookie, true)
	if e := strings.TrimSpace(c.Query("error")); e != "" {
		q := url.Values{}
		q.Set("redirect", redirect)
		q.Set("error", "授权被拒绝")
		c.Redirect(http.StatusFound, h.ssoCallbackPage()+"?"+q.Encode())
		return
	}
	code := strings.TrimSpace(c.Query("code"))
	if code == "" {
		httpx.Fail(c, http.StatusBadRequest, "缺少授权码")
		return
	}
	access, err := h.ssoExchangeCode(code)
	if err != nil {
		slog.Warn("sso token exchange failed", "err", err.Error())
		httpx.Fail(c, http.StatusBadGateway, "统一登录失败，请重试")
		return
	}
	profile, err := h.ssoFetchProfile(access)
	if err != nil {
		slog.Warn("sso userinfo failed", "err", err.Error())
		httpx.Fail(c, http.StatusBadGateway, "统一登录失败，请重试")
		return
	}
	u, err := h.ssoLinkUser(profile)
	if err != nil {
		slog.Warn("sso link user failed", "err", err.Error())
		httpx.Internal(c, err)
		return
	}
	bind, err := ssoNewTicketBind()
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	ticket, err := ssoIssueTicket(u.ID, bind)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	// 票据只对发起本次登录的浏览器有效：把绑定串写进 HttpOnly cookie，
	// 路径限定在换取接口，5 分钟后过期（与 ssoTicketTTL 一致）。
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(ssoTicketBindCookie, bind, 300, "/api/auth/sso/exchange", "", secureCookie, true)
	slog.Info("sso login", "uid", u.ID, "username", u.Username)
	q := url.Values{}
	q.Set("ticket", ticket)
	q.Set("redirect", redirect)
	c.Redirect(http.StatusFound, h.ssoCallbackPage()+"?"+q.Encode())
}

// SSOExchange 用一次性票据换本站 JWT。
func (h *AuthHandler) SSOExchange(c *gin.Context) {
	var req struct {
		Ticket string `json:"ticket"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	bindCookie, _ := c.Cookie(ssoTicketBindCookie)
	// 清理 cookie 沿用写入时的 Secure 策略，避免下发不安全的 Set-Cookie。
	secureCookie := strings.HasPrefix(strings.ToLower(h.cfg.SSOSiteURL), "https://")
	c.SetCookie(ssoTicketBindCookie, "", -1, "/api/auth/sso/exchange", "", secureCookie, true)
	uid, err := ssoConsumeTicket(req.Ticket, bindCookie)
	if err != nil {
		httpx.Fail(c, http.StatusUnauthorized, "登录票据无效或已过期，请重新登录")
		return
	}
	u, err := h.users.ByID(uid)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if u == nil {
		httpx.Fail(c, http.StatusUnauthorized, "账号不存在")
		return
	}
	if u.IsBanned() {
		httpx.Fail(c, http.StatusForbidden, "账号已被封禁")
		return
	}
	// 聚合登录只完成第一因子；开启 2FA 的账号必须再走 /auth/2fa/verify，
	// 否则 SSO 会成为绕过两步验证的后门。
	if u.TwofaEnabled {
		ticket, tErr := twofaIssueTicket(u.ID)
		if tErr != nil {
			httpx.Internal(c, tErr)
			return
		}
		slog.Info("2fa required via sso", "uid", u.ID, "method", u.TwofaMethod)
		c.JSON(http.StatusOK, gin.H{"twofa": true, "ticket": ticket, "method": u.TwofaMethod})
		return
	}
	token, err := h.issueLoginToken(c, u)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "token": token, "user": u})
}

// ssoExchangeCode 用授权码换聚合登录中心的访问令牌。
func (h *AuthHandler) ssoExchangeCode(code string) (string, error) {
	body, _ := json.Marshal(map[string]string{
		"client_id":     h.cfg.SSOClientID,
		"client_secret": h.cfg.SSOClientSecret,
		"code":          code,
		"redirect_uri":  h.ssoRedirectURI(),
	})
	req, err := http.NewRequest(http.MethodPost,
		strings.TrimRight(h.cfg.SSOHubURL, "/")+"/api/oauth/token", strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("解析令牌响应失败")
	}
	if resp.StatusCode != http.StatusOK || out.AccessToken == "" {
		return "", fmt.Errorf("换取令牌失败：%s", out.Error)
	}
	return out.AccessToken, nil
}

// ssoFetchProfile 用访问令牌取聚合账号资料。
func (h *AuthHandler) ssoFetchProfile(access string) (*ssoProfile, error) {
	req, err := http.NewRequest(http.MethodGet,
		strings.TrimRight(h.cfg.SSOHubURL, "/")+"/api/oauth/userinfo", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var p ssoProfile
	dec := json.NewDecoder(resp.Body)
	// sub 常是 64 位数字 ID，必须保留原始文本，否则解码成 float64 会丢精度。
	dec.UseNumber()
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("解析用户资料失败")
	}
	if strings.TrimSpace(p.Username) == "" {
		return nil, fmt.Errorf("聚合账号缺少用户名")
	}
	if strings.TrimSpace(ssoProfileSub(&p)) == "" {
		return nil, fmt.Errorf("聚合账号缺少唯一标识")
	}
	return &p, nil
}

// ssoProfileSub 把 sub 字段转成字符串（中心可能返回数字或字符串）。
func ssoProfileSub(p *ssoProfile) string {
	switch v := p.Sub.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case json.Number:
		return strings.TrimSpace(v.String())
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

// ssoLinkUser 把聚合账号关联到本站账号。
// 查找顺序：已绑定的聚合标识（sub）→ 用户名（要求邮箱一致）→ 邮箱 → 建号。
// 用 sub 优先是为了两件事：聚合侧改名后仍认得同一个本站账号；
// 同名但不同人（聚合中心邮箱可选）不会被顶替。本站角色（含站长）以本地为准，
// 这里只补写聚合标识，绝不覆盖 role。
func (h *AuthHandler) ssoLinkUser(p *ssoProfile) (*model.User, error) {
	username := strings.TrimSpace(p.Username)
	email := strings.ToLower(strings.TrimSpace(p.Email))
	sub := ssoProfileSub(p)

	// 已绑定：直接命中，并且顺手补齐聚合侧新增的邮箱/昵称（只补空值）。
	if u, err := h.users.BySSOSub(sub); err == nil && u != nil {
		h.bindSSOSub(u, sub)
		return u, nil
	} else if err != nil {
		slog.Warn("sso lookup sub failed", "err", err.Error())
	}

	if u, err := h.users.ByUsername(username); err == nil && u != nil {
		// 命中用户名：必须邮箱一致才允许绑定（聚合中心邮箱可选，
		// 无邮箱时无法证明同一身份，拒绝以免顶替他人账号）。
		if email == "" || u.Email == nil || !p.EmailVerified || !u.EmailVerified || strings.ToLower(strings.TrimSpace(*u.Email)) != email {
			return nil, fmt.Errorf("该用户名已被其它账号占用，请使用原账号登录后再绑定统一登录")
		}
		h.bindSSOSub(u, sub)
		return u, nil
	} else if err != nil {
		slog.Warn("sso lookup username failed", "err", err.Error())
	}
	// 不再仅凭聚合中心返回的邮箱自动认领已有账号：
	// 邮箱必须具备「聚合中心已验证 + 本站邮箱已验证 + 字符串一致」三个条件，
	// 否则攻击者可用受害者邮箱在聚合中心建号后接管本地账号。
	if email != "" && p.EmailVerified {
		if u, err := h.users.ByEmail(email); err == nil && u != nil {
			if u.EmailVerified && u.Email != nil && strings.EqualFold(strings.TrimSpace(*u.Email), email) {
				h.bindSSOSub(u, sub)
				return u, nil
			}
			return nil, fmt.Errorf("该邮箱属于已有账号但尚未在本站验证，请先用原账号登录并绑定统一登录")
		}
	}
	// 维护模式下不再创建新账号（已绑定/已存在账号仍可登录）。
	ops := store.DefaultOps()
	if h.settings != nil {
		ops = h.settings.Ops()
	}
	if ops.MaintenanceMode {
		return nil, fmt.Errorf("站点正在维护，暂时无法创建新账号")
	}
	// 建号：用户名按本站规则清洗，密码为随机值（用户只在聚合登录中心设密码）。
	local := ssoSafeUsername(username)
	hash, err := bcrypt.GenerateFromPassword([]byte(ssoRandomPassword()), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	nickname := strings.TrimSpace(p.Nickname)
	if nickname == "" {
		nickname = local
	}
	if len([]rune(nickname)) > 20 {
		nickname = string([]rune(nickname)[:20])
	}
	u := &model.User{
		Username:     local,
		PasswordHash: string(hash),
		Nickname:     nickname,
		TokenVersion: 1,
	}
	// 建号时就把聚合标识写进去：否则下一次登录又要靠用户名/邮箱重新配对。
	if sub != "" {
		u.SSOSub = &sub
	}
	if email != "" {
		u.Email = &email
		u.EmailVerified = p.EmailVerified
	}
	if err := h.users.Create(u); err != nil {
		return nil, fmt.Errorf("创建账号失败：%v", err)
	}
	h.joinDefaultGroup(u.ID)
	slog.Info("sso account created", "uid", u.ID, "username", u.Username)
	return u, nil
}

// bindSSOSub 把聚合标识补写进本站账号：已绑定且一致时不动库，写失败只记日志——
// 绑定失败不该挡住本次登录（下次登录还会重试）。
func (h *AuthHandler) bindSSOSub(u *model.User, sub string) {
	if u == nil || sub == "" {
		return
	}
	if u.SSOSub != nil && *u.SSOSub == sub {
		return
	}
	if err := h.users.SetSSOSub(u.ID, sub); err != nil {
		slog.Warn("sso bind sub failed", "uid", u.ID, "err", err.Error())
		return
	}
	u.SSOSub = &sub
}

// ssoSafeUsername 把聚合账号用户名收敛成本站可用格式（3-20 位字母数字下划线连字符）。
func ssoSafeUsername(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 20 {
		out = out[:20]
	}
	if len(out) < 3 {
		sum := sha256.Sum256([]byte(raw))
		out = "u" + hex.EncodeToString(sum[:])[:8]
	}
	return out
}

// ssoRandomPassword 生成随机初始密码（聚合登录中心才是密码来源）。
func ssoRandomPassword() string {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return "sso-" + hex.EncodeToString([]byte(time.Now().String()))
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}
