package admin

import (
	"net/http"
	"strings"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"

	"github.com/gin-gonic/gin"
)

// requestBaseURL 取本站对外地址，用于拼回调 redirect_uri。
// 只信任启动时的配置（FRONTEND_URL 第一个来源，其次 SSO_SITE_URL），
// 绝不读取 Host / X-Forwarded-* 请求头：否则攻击者可伪造 Host 让 GitHub
// 把授权码发到自己的域名（redirect_uri 劫持）。
func (h *AdminUpdateHandler) requestBaseURL() (string, bool) {
	for _, u := range h.cfg.FrontendURLs {
		if u = strings.TrimSuffix(strings.TrimSpace(u), "/"); u != "" {
			return u, true
		}
	}
	if u := strings.TrimSuffix(strings.TrimSpace(h.cfg.SSOSiteURL), "/"); u != "" {
		return u, true
	}
	return "", false
}

// GitHubLoginURL 返回 GitHub 授权页地址（前端 window.open 跳转）。
func (h *AdminUpdateHandler) GitHubLoginURL(c *gin.Context) {
	if h.updater == nil {
		httpx.Fail(c, http.StatusBadRequest, "在线更新未装配")
		return
	}
	if !h.requireOwner(c) {
		return
	}
	base, ok := h.requestBaseURL()
	if !ok {
		httpx.Fail(c, http.StatusBadRequest, "未配置站点对外地址（FRONTEND_URL / SSO_SITE_URL），无法登录 GitHub")
		return
	}
	redirect := base + "/api/admin/update/github/callback"
	target, err := h.updater.GitHubBegin(redirect)
	if err != nil {
		httpx.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"url": target, "redirect": redirect})
}

// GitHubCallback GitHub 授权回调：校验 state、换取令牌、读取用户名并保存。
func (h *AdminUpdateHandler) GitHubCallback(c *gin.Context) {
	if h.updater == nil {
		c.String(http.StatusBadRequest, "在线更新未装配")
		return
	}
	code := strings.TrimSpace(c.Query("code"))
	state := strings.TrimSpace(c.Query("state"))
	if code == "" {
		c.String(http.StatusBadRequest, "GitHub 授权未返回 code")
		return
	}
	base, ok := h.requestBaseURL()
	if !ok {
		c.String(http.StatusBadRequest, "未配置站点对外地址（FRONTEND_URL / SSO_SITE_URL），无法完成 GitHub 登录")
		return
	}
	redirect := base + "/api/admin/update/github/callback"
	st, err := h.updater.GitHubComplete(code, state, redirect)
	if err != nil {
		c.String(http.StatusBadRequest, err.Error())
		return
	}
	h.audit(c, "github.login", "站长登录 GitHub 账号 "+st.Login)
	c.String(http.StatusOK, "GitHub 登录成功："+st.Login+"，请关闭此页面返回后台。")
}

// GitHubLogout 清除本地 GitHub 登录态。
func (h *AdminUpdateHandler) GitHubLogout(c *gin.Context) {
	if h.updater == nil {
		httpx.Fail(c, http.StatusBadRequest, "在线更新未装配")
		return
	}
	if !h.requireOwner(c) {
		return
	}
	if err := h.updater.GitHubLogout(); err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, h.updater.GitHubState())
}

// GitHubSetApp 由站长在后台直接配置 GitHub OAuth App（Client ID / Client Secret）。
// 密钥只落盘（0600），不回显、不进日志。
func (h *AdminUpdateHandler) GitHubSetApp(c *gin.Context) {
	if h.updater == nil {
		httpx.Fail(c, http.StatusBadRequest, "在线更新未装配")
		return
	}
	if !h.requireOwner(c) {
		return
	}
	var req struct {
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Fail(c, http.StatusBadRequest, "请求参数无效")
		return
	}
	st, err := h.updater.SetGitHubAppCreds(req.ClientID, req.ClientSecret)
	if err != nil {
		httpx.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	h.audit(c, "github.config", "配置 GitHub OAuth App（Client ID "+maskTail(st.ClientID)+"）")
	c.JSON(http.StatusOK, st)
}

// GitHubConnectToken 由站长用个人访问令牌（PAT）直接登录 GitHub。
func (h *AdminUpdateHandler) GitHubConnectToken(c *gin.Context) {
	if h.updater == nil {
		httpx.Fail(c, http.StatusBadRequest, "在线更新未装配")
		return
	}
	if !h.requireOwner(c) {
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Fail(c, http.StatusBadRequest, "请求参数无效")
		return
	}
	st, err := h.updater.ConnectGitHubToken(req.Token)
	if err != nil {
		httpx.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	h.audit(c, "github.token", "使用个人访问令牌登录 GitHub 账号 "+st.Login)
	c.JSON(http.StatusOK, st)
}

// maskTail 只暴露凭据尾部 4 位，避免审计日志记录完整密钥。
func maskTail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 4 {
		return "****"
	}
	return "****" + s[len(s)-4:]
}

var _ = service.GitHubState{}
