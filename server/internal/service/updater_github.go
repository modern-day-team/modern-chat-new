package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// GitHub 登录：站长在「版本更新」页点击 GitHub 按钮走 OAuth App 授权，
// 拿到访问令牌后仅用于读取 /user（展示 GitHub 用户名）与后续的公开源访问。
// 令牌与用户名持久化到 DATA_DIR/logs/github-session.json（0600），不写日志。
const githubSessionFile = "github-session.json"

const (
	githubAuthorizeURL = "https://github.com/login/oauth/authorize"
	githubAccessURL    = "https://github.com/login/oauth/access_token"
	githubUserURL      = "https://api.github.com/user"
	githubStateFile    = "github-oauth-state.json"
)

// githubSession 登录态（持久化结构）。
type githubSession struct {
	ClientID     string    `json:"clientId"`
	ClientSecret string    `json:"clientSecret"`
	AccessToken  string    `json:"accessToken"`
	Scopes       string    `json:"scopes,omitempty"`
	Login        string    `json:"login"`
	Name         string    `json:"name,omitempty"`
	AvatarURL    string    `json:"avatarUrl,omitempty"`
	HTMLURL      string    `json:"htmlUrl,omitempty"`
	ConnectedAt  time.Time `json:"connectedAt,omitempty"`
}

// GitHubState 返回给前端的登录态视图（不含令牌与密钥）。
type GitHubState struct {
	ClientID    string    `json:"clientId"`
	Configured  bool      `json:"configured"` // 已配置 OAuth App（客户端 ID + 密钥）
	LoggedIn    bool      `json:"loggedIn"`
	Login       string    `json:"login"`
	Name        string    `json:"name,omitempty"`
	AvatarURL   string    `json:"avatarUrl,omitempty"`
	HTMLURL     string    `json:"htmlUrl,omitempty"`
	ConnectedAt time.Time `json:"connectedAt,omitempty"`
	Scopes      string    `json:"scopes,omitempty"`
}

// GitHubState 读取当前的 GitHub 登录态。
func (u *Updater) GitHubState() GitHubState {
	u.ghMu.Lock()
	defer u.ghMu.Unlock()
	u.loadGitHubSessionLocked()
	view := GitHubState{
		ClientID:   u.ghClientID,
		Configured: u.ghClientID != "" && u.ghClientSecret != "",
	}
	if u.ghState != nil && u.ghState.AccessToken != "" {
		view.LoggedIn = true
		view.Login = u.ghState.Login
		view.Name = u.ghState.Name
		view.AvatarURL = u.ghState.AvatarURL
		view.HTMLURL = u.ghState.HTMLURL
		view.ConnectedAt = u.ghState.ConnectedAt
		view.Scopes = u.ghState.Scopes
	}
	return view
}

// SetGitHubApp 由配置注入 OAuth App 凭据（GITHUB_OAUTH_CLIENT_ID / _SECRET）。
func (u *Updater) SetGitHubApp(clientID, clientSecret string) {
	u.ghMu.Lock()
	u.ghClientID = strings.TrimSpace(clientID)
	u.ghClientSecret = strings.TrimSpace(clientSecret)
	u.ghMu.Unlock()
}

// GitHubBegin 发起授权：生成一次性 state 并存盘，返回 GitHub 授权页地址。
// redirect 是回调地址（<站点根>/api/admin/update/github/callback）。
func (u *Updater) GitHubBegin(redirect string) (string, error) {
	u.ghMu.Lock()
	defer u.ghMu.Unlock()
	u.loadGitHubSessionLocked()
	if u.ghClientID == "" || u.ghClientSecret == "" {
		return "", fmt.Errorf("未配置 GitHub OAuth App（需设置 GITHUB_OAUTH_CLIENT_ID / GITHUB_OAUTH_CLIENT_SECRET）")
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	state := hex.EncodeToString(buf)
	if err := u.writeGithubStateLocked(state); err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("client_id", u.ghClientID)
	q.Set("redirect_uri", redirect)
	q.Set("scope", "read:user")
	q.Set("state", state)
	return githubAuthorizeURL + "?" + q.Encode(), nil
}

// GitHubComplete 处理 GitHub 回调：校验 state、用 code 换 token、拉用户信息并
// 持久化登录态。
func (u *Updater) GitHubComplete(code, state, redirect string) (GitHubState, error) {
	u.ghMu.Lock()
	defer u.ghMu.Unlock()
	u.loadGitHubSessionLocked()
	if u.ghClientID == "" || u.ghClientSecret == "" {
		return GitHubState{}, fmt.Errorf("未配置 GitHub OAuth App")
	}
	if !u.consumeGithubStateLocked(state) {
		return GitHubState{}, fmt.Errorf("GitHub 登录状态校验失败（state 不匹配或已过期），请重试")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tokenForm := url.Values{}
	tokenForm.Set("client_id", u.ghClientID)
	tokenForm.Set("client_secret", u.ghClientSecret)
	tokenForm.Set("code", code)
	tokenForm.Set("redirect_uri", redirect)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, githubAccessURL, strings.NewReader(tokenForm.Encode()))
	if err != nil {
		return GitHubState{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return GitHubState{}, fmt.Errorf("请求 GitHub 失败：%v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return GitHubState{}, fmt.Errorf("GitHub 换取令牌失败：HTTP %d", resp.StatusCode)
	}
	var tok struct {
		AccessToken      string `json:"access_token"`
		Scope            string `json:"scope"`
		TokenType        string `json:"token_type"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &tok); err != nil {
		return GitHubState{}, fmt.Errorf("GitHub 令牌响应解析失败：%v", err)
	}
	if tok.Error != "" {
		return GitHubState{}, fmt.Errorf("GitHub 授权失败：%s", tok.Error)
	}
	if tok.AccessToken == "" {
		return GitHubState{}, fmt.Errorf("GitHub 未返回访问令牌")
	}

	login, ok := fetchGitHubLogin(ctx, tok.AccessToken)
	if !ok {
		// 令牌拿到了但读不到账号：不保存，提示重试（避免留下看不懂的空登录态）
		return GitHubState{}, fmt.Errorf("已获取 GitHub 令牌，但无法读取账号信息（请检查网络或账户权限）")
	}
	sess := &githubSession{
		ClientID:     u.ghClientID,
		ClientSecret: u.ghClientSecret,
		AccessToken:  tok.AccessToken,
		Scopes:       tok.Scope,
		Login:        login.Login,
		Name:         login.Name,
		AvatarURL:    login.AvatarURL,
		HTMLURL:      login.HTMLURL,
		ConnectedAt:  time.Now(),
	}
	u.ghState = sess
	if err := u.writeGithubStateLocked(""); err != nil {
		return GitHubState{}, err
	}
	if err := u.writeGithubSessionLocked(sess); err != nil {
		return GitHubState{}, err
	}
	view := u.ghViewLocked()
	return view, nil
}

// GitHubLogout 清除本地登录态（不动 GitHub 上的授权），
// 但保留后台配置的 OAuth App 凭据，避免退出账号时把 App 配置一并丢了。
func (u *Updater) GitHubLogout() error {
	u.ghMu.Lock()
	defer u.ghMu.Unlock()
	u.loadGitHubSessionLocked()
	sess := &githubSession{ClientID: u.ghClientID, ClientSecret: u.ghClientSecret}
	u.ghState = sess
	return u.writeGithubSessionLocked(sess)
}

// ghViewLocked 组装登录态视图（调用方持 ghMu）。
func (u *Updater) ghViewLocked() GitHubState {
	view := GitHubState{
		ClientID:   u.ghClientID,
		Configured: u.ghClientID != "" && u.ghClientSecret != "",
	}
	if u.ghState != nil && u.ghState.AccessToken != "" {
		view.LoggedIn = true
		view.Login = u.ghState.Login
		view.Name = u.ghState.Name
		view.AvatarURL = u.ghState.AvatarURL
		view.HTMLURL = u.ghState.HTMLURL
		view.ConnectedAt = u.ghState.ConnectedAt
		view.Scopes = u.ghState.Scopes
	}
	return view
}

// SetGitHubAppCreds 在后台直接配置 OAuth App（Client ID + Client Secret）并持久化，
// 使站长无需改环境变量即可启用 GitHub 登录；密钥只落盘、不进日志与接口响应。
func (u *Updater) SetGitHubAppCreds(clientID, clientSecret string) (GitHubState, error) {
	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	if clientID == "" || clientSecret == "" {
		return GitHubState{}, fmt.Errorf("GitHub OAuth App 的 Client ID 与 Client Secret 都必须填写")
	}
	u.ghMu.Lock()
	defer u.ghMu.Unlock()
	u.loadGitHubSessionLocked()
	u.ghClientID = clientID
	u.ghClientSecret = clientSecret
	// 同步写回会话文件（保留已有登录令牌，仅更新 App 凭据）
	sess := &githubSession{}
	if u.ghState != nil {
		cp := *u.ghState
		sess = &cp
	}
	sess.ClientID = clientID
	sess.ClientSecret = clientSecret
	u.ghState = sess
	if err := u.writeGithubSessionLocked(sess); err != nil {
		return GitHubState{}, err
	}
	return u.ghViewLocked(), nil
}

// ConnectGitHubToken 用个人访问令牌（PAT）直接登录：先向 GitHub /user 校验，
// 校验通过才保存登录名、头像与令牌（0600，不写日志）。
func (u *Updater) ConnectGitHubToken(token string) (GitHubState, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return GitHubState{}, fmt.Errorf("请填写 GitHub 访问令牌")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, ok := fetchGitHubLogin(ctx, token)
	if !ok {
		return GitHubState{}, fmt.Errorf("GitHub 令牌校验失败：令牌无效、已过期或缺少 read:user 权限")
	}
	u.ghMu.Lock()
	defer u.ghMu.Unlock()
	u.loadGitHubSessionLocked()
	prevConnected := time.Time{}
	prevScopes := ""
	if u.ghState != nil && u.ghState.Login == info.Login && !u.ghState.ConnectedAt.IsZero() {
		prevConnected = u.ghState.ConnectedAt
		prevScopes = u.ghState.Scopes
	}
	connectedAt := prevConnected
	if connectedAt.IsZero() {
		connectedAt = time.Now()
	}
	scopes := prevScopes
	if scopes == "" {
		scopes = "personal-access-token"
	}
	sess := &githubSession{
		ClientID:     u.ghClientID,
		ClientSecret: u.ghClientSecret,
		AccessToken:  token,
		Scopes:       scopes,
		Login:        info.Login,
		Name:         info.Name,
		AvatarURL:    info.AvatarURL,
		HTMLURL:      info.HTMLURL,
		ConnectedAt:  connectedAt,
	}
	u.ghState = sess
	if err := u.writeGithubSessionLocked(sess); err != nil {
		return GitHubState{}, err
	}
	return u.ghViewLocked(), nil
}

type ghUserInfo struct {
	Login     string `json:"login"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
	HTMLURL   string `json:"html_url"`
}

// fetchGitHubLogin 用访问令牌读取 /user。
func fetchGitHubLogin(ctx context.Context, token string) (ghUserInfo, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, githubUserURL, nil)
	if err != nil {
		return ghUserInfo{}, false
	}
	req.Header.Set("Accept", githubAPIAccept)
	req.Header.Set("X-GitHub-Api-Version", githubAPIVersion)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ghUserInfo{}, false
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return ghUserInfo{}, false
	}
	var info ghUserInfo
	if err := json.Unmarshal(body, &info); err != nil || info.Login == "" {
		return ghUserInfo{}, false
	}
	return info, true
}

// ===== 持久化辅助 =====

func (u *Updater) githubSessionPath() string {
	return filepath.Join(u.effectiveLogDir(), githubSessionFile)
}

func (u *Updater) githubStatePath() string {
	return filepath.Join(u.effectiveLogDir(), githubStateFile)
}

// loadGitHubSessionLocked 从磁盘恢复登录态（调用方持 ghMu；已加载过则跳过）。
func (u *Updater) loadGitHubSessionLocked() {
	if u.ghState != nil {
		return
	}
	u.ghState = &githubSession{}
	raw, err := os.ReadFile(u.githubSessionPath())
	if err != nil {
		return
	}
	var sess githubSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return
	}
	if u.ghClientID == "" {
		u.ghClientID = sess.ClientID
	}
	if u.ghClientSecret == "" {
		u.ghClientSecret = sess.ClientSecret
	}
	u.ghState = &sess
}

// writeGithubSessionLocked 原子写登录态文件（0600）。
func (u *Updater) writeGithubSessionLocked(sess *githubSession) error {
	dir := u.effectiveLogDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	path := u.githubSessionPath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// writeGithubStateLocked 保存一次性 OAuth state（10 分钟有效）。
func (u *Updater) writeGithubStateLocked(state string) error {
	dir := u.effectiveLogDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	payload := map[string]any{"state": state, "at": time.Now().Unix()}
	raw, _ := json.Marshal(payload)
	tmp := u.githubStatePath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, u.githubStatePath())
}

// consumeGithubStateLocked 校验并立即作废 state（一次性、10 分钟过期）。
func (u *Updater) consumeGithubStateLocked(state string) bool {
	path := u.githubStatePath()
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	defer os.Remove(path)
	var payload struct {
		State string `json:"state"`
		At    int64  `json:"at"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return false
	}
	if time.Since(time.Unix(payload.At, 0)) > 10*time.Minute {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(payload.State), []byte(state)) == 1
}
