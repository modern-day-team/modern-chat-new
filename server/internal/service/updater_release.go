package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/version"
)

// maxNotesBytes Release 说明截断上限（防止异常巨大的 body 撑爆轮询响应）。
const maxNotesBytes = 8192

// CheckResult 检查更新结果。
type CheckResult struct {
	UpToDate    bool    `json:"upToDate"`
	Local       string  `json:"local"`
	Remote      string  `json:"remote"`
	RemoteTag   string  `json:"remoteTag"`
	RemoteMsg   string  `json:"remoteMsg"`
	RemoteNotes string  `json:"remoteNotes,omitempty"` // Release 说明（纯文本展示，已截断）
	Assets      []Asset `json:"assets"`
}

// Asset 可供下载的发行版资产。
type Asset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256,omitempty"`
}

// Check 按生效的更新方式检查是否有新版本。
func (u *Updater) Check() (CheckResult, error) { return u.CheckMode("") }

// CheckMode 检查指定更新方式（mode 为空时用生效方式）：
// release 查询 Release API；source 对比 origin/main。
func (u *Updater) CheckMode(mode string) (CheckResult, error) {
	var res CheckResult
	mode = strings.TrimSpace(mode)
	if mode != "release" && mode != "source" {
		mode = u.Mode()
	}
	if !u.rootDirOK() {
		return res, fmt.Errorf("当前部署方式不支持在线更新（需要 install.sh 的 systemd 部署）")
	}
	if !u.ModeAvailable(mode) {
		return res, fmt.Errorf("当前部署不支持「%s」", ModeLabel(mode))
	}
	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		return res, fmt.Errorf("有更新任务正在进行中")
	}
	u.mu.Unlock()

	if mode == "release" {
		info, err := u.latestRelease()
		if err != nil {
			return res, err
		}
		res.RemoteTag = info.TagName
		res.RemoteMsg = info.Name
		res.RemoteNotes = truncateNotes(info.Body)
		res.Remote = info.TagName
		res.Local = version.Current().Version
		res.UpToDate = info.TagName == "" || compareVersion(info.TagName, version.Current().Version) <= 0
		for _, a := range info.Assets {
			res.Assets = append(res.Assets, Asset{Name: a.Name, Size: a.Size, URL: a.BrowserDownloadURL})
		}
		return res, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	// 检查远端更新不能依赖在线源码安装目录里的 .git：源码更新已改用临时工作区，
	// 安装目录可能没有仓库、.git 不完整或没有写权限。
	sw := &SourceWatcher{updater: u, repo: DefaultSourceRepo, token: u.token, client: &http.Client{Timeout: 20 * time.Second}}
	remote, err := sw.fetchRemoteSHA(ctx)
	if err != nil {
		return res, fmt.Errorf("查询远程源码提交失败：%w", err)
	}
	srcDir := u.SourceDir()
	if srcDir == "" {
		srcDir = u.rootDir
	}
	local := u.BuiltSHA()
	if strings.TrimSpace(local) == "" {
		// 没有构建记录的老环境：回退安装目录的 git HEAD。
		head, err := u.gitOutput(srcDir, "rev-parse", "HEAD")
		if err != nil {
			return res, err
		}
		local = head
	}
	tag, msg := short(remote), sw.RemoteMessage()
	if dirExists(filepath.Join(srcDir, ".git")) {
		if tagOut, err := u.gitOutput(srcDir, "describe", "--tags", "--always", remote); err == nil {
			tag = strings.TrimSpace(tagOut)
		}
		if msgOut, err := u.gitOutput(srcDir, "log", "-1", "--format=%s", remote); err == nil {
			msg = strings.TrimSpace(msgOut)
		}
	}

	res.Local = short(local)
	res.Remote = short(remote)
	res.RemoteTag = strings.TrimSpace(tag)
	res.RemoteMsg = msg
	res.UpToDate = strings.TrimSpace(local) == strings.TrimSpace(remote)
	return res, nil
}

// githubAPIAccept / githubAPIVersion GitHub REST API 的标准请求头。
const (
	githubAPIAccept  = "application/vnd.github+json"
	githubAPIVersion = "2022-11-28"
)

// newGitHubReq 构造 GitHub 请求。对 github.com 域（API 查询与 Release 附件下载）
// 附加 Accept / API 版本与可选的 Bearer 令牌：匿名调用 api.github.com 限流
// 60 次/小时/IP，配置 GITHUB_TOKEN 后提升到 5000 次/小时，并支持私有仓库检查。
// 令牌不写日志；跨域重定向（下载附件会 302 到 objects.githubusercontent.com）
// 时 net/http 会自动剥离 Authorization，不会外泄；非 GitHub 域（自建镜像）不携带。
func (u *Updater) newGitHubReq(ctx context.Context, url string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if host := req.URL.Host; host == "github.com" || host == "api.github.com" {
		req.Header.Set("Accept", githubAPIAccept)
		req.Header.Set("X-GitHub-Api-Version", githubAPIVersion)
		if u.token != "" {
			req.Header.Set("Authorization", "Bearer "+u.token)
		}
	}
	return req, nil
}

type releaseInfo struct {
	TagName string         `json:"tag_name"`
	Name    string         `json:"name"`
	Body    string         `json:"body"` // Release 说明（Markdown 源文本，前端按纯文本展示）
	Assets  []releaseAsset `json:"assets"`
}

// releaseAsset 发行版资产（GitHub Release 附件）。
type releaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// latestRelease 查询最新 Release 的 tag / 名称 / 说明。
func (u *Updater) latestRelease() (releaseInfo, error) {
	var info releaseInfo
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := u.newGitHubReq(ctx, u.releaseAPI)
	if err != nil {
		return info, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return info, fmt.Errorf("查询 Release 失败：%w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		// 继续解析
	case http.StatusForbidden:
		return info, fmt.Errorf("查询 Release 失败：HTTP 403（GitHub API 限流：匿名 60 次/小时/IP；可在 .env 配置 GITHUB_TOKEN 后重启服务）")
	case http.StatusNotFound:
		return info, fmt.Errorf("查询 Release 失败：HTTP 404（仓库 %s 是否存在、是否已发布 Release？）", u.repo)
	default:
		return info, fmt.Errorf("查询 Release 失败：HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return info, fmt.Errorf("解析 Release 响应失败：%w", err)
	}
	if info.TagName == "" {
		return info, fmt.Errorf("仓库还没有发布任何 Release")
	}
	return info, nil
}

// truncateNotes 限制 Release 说明长度（按字节粗截，截断处可能落在多字节字符中间，
// 仅作展示用途可接受；前端按纯文本渲染，无注入面）。
func truncateNotes(s string) string {
	if len(s) <= maxNotesBytes {
		return s
	}
	return s[:maxNotesBytes] + "\n…（说明过长已截断）"
}

// goArch 当前进程架构映射（发行包资产命名用）。
func goArch() string {
	switch runtime.GOARCH {
	case "arm64":
		return "arm64"
	default:
		return "amd64"
	}
}

// pickReleaseAsset 从 Release 资产中挑出当前平台可用的安装包。
// 优先匹配带版本号的 modernchat-<ver>-linux-<arch>.tar.gz；找不到时退回
// 任意 *-linux-<arch>.tar.gz，避免发布方改名前缀导致更新中断。
func pickReleaseAsset(assets []releaseAsset, tag string) string {
	suffix := "-linux-" + goArch() + ".tar.gz"
	ver := strings.TrimPrefix(strings.TrimPrefix(tag, "v"), "V")
	preferred := "modernchat-" + ver + suffix
	var fallback string
	for _, a := range assets {
		if !strings.HasSuffix(a.Name, suffix) {
			continue
		}
		if a.Name == preferred {
			return a.Name
		}
		if fallback == "" || strings.HasPrefix(a.Name, "modernchat-") {
			fallback = a.Name
		}
	}
	return fallback
}

// assetNames 汇总资产名，用于失败提示（最多 5 个，避免日志过长）。
func assetNames(assets []releaseAsset) string {
	names := make([]string, 0, len(assets))
	for _, a := range assets {
		if len(names) >= 5 {
			break
		}
		names = append(names, a.Name)
	}
	if len(names) == 0 {
		return "无"
	}
	return strings.Join(names, ", ")
}
