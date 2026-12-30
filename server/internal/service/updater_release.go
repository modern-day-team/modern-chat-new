package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
	Channel     string  `json:"channel"`               // stable | beta
	Prerelease  bool    `json:"prerelease,omitempty"`  // 命中的是否为预发行版
	Assets      []Asset `json:"assets"`
}

// Asset 可供下载的发行版资产。
type Asset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256,omitempty"`
}

// Check 按当前生效的更新通道检查是否有新版本。
func (u *Updater) Check() (CheckResult, error) { return u.CheckChannel("") }

// CheckChannel 按指定通道检查（channel 为空/非法时用当前生效通道）：
//   - stable：GitHub 最新正式 Release（/releases/latest）；
//   - beta：预发行版与正式版中版本号最新者（预发行版优先于同主体正式版）。
func (u *Updater) CheckChannel(channel string) (CheckResult, error) {
	var res CheckResult
	channel = strings.ToLower(strings.TrimSpace(channel))
	if channel != ChannelStable && channel != ChannelBeta {
		channel = u.Channel()
	}
	if !u.rootDirOK() {
		return res, fmt.Errorf("当前部署方式不支持在线更新（需要 install.sh 的 systemd 部署）")
	}
	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		return res, fmt.Errorf("有更新任务正在进行中")
	}
	u.mu.Unlock()

	info, err := u.latestReleaseForChannel(channel)
	if err != nil {
		return res, err
	}
	local := version.Current().Version
	res.Channel = channel
	res.Prerelease = info.Prerelease
	res.RemoteTag = info.TagName
	res.RemoteMsg = info.Name
	res.RemoteNotes = truncateNotes(info.Body)
	res.Remote = info.TagName
	res.Local = local
	res.UpToDate = info.TagName == "" || !isNewerRelease(channel, info.TagName, local)
	for _, a := range info.Assets {
		res.Assets = append(res.Assets, Asset{Name: a.Name, Size: a.Size, URL: a.BrowserDownloadURL})
	}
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
	TagName    string         `json:"tag_name"`
	Name       string         `json:"name"`
	Body       string         `json:"body"` // Release 说明（Markdown 源文本，前端按纯文本展示）
	Prerelease bool           `json:"prerelease"`
	Draft      bool           `json:"draft"`
	Assets     []releaseAsset `json:"assets"`
}

// releaseAsset 发行版资产（GitHub Release 附件）。
type releaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// latestReleaseForChannel 按通道查询目标 Release。
func (u *Updater) latestReleaseForChannel(channel string) (releaseInfo, error) {
	if channel == ChannelBeta {
		return u.latestBetaRelease()
	}
	return u.latestRelease()
}

// latestRelease 查询最新正式 Release（GitHub /releases/latest 只返回非预发行版）。
func (u *Updater) latestRelease() (releaseInfo, error) {
	return u.fetchReleaseInfo(u.releaseAPI, "查询 Release 失败")
}

// latestBetaRelease 查询尝鲜版：读取 Release 列表，在正式版与预发行版中取
// 版本号最新者（同主体时预发行版更新）。
func (u *Updater) latestBetaRelease() (releaseInfo, error) {
	var list []releaseInfo
	if err := u.fetchReleaseJSON(u.releaseListAPI, &list, "查询预发行版列表失败"); err != nil {
		return releaseInfo{}, err
	}
	info, ok := pickLatestRelease(list)
	if !ok {
		return releaseInfo{}, fmt.Errorf("仓库还没有发布任何 Release 或预发行版")
	}
	return info, nil
}

// fetchReleaseInfo 拉取单个 Release 对象（稳定版端点）。
func (u *Updater) fetchReleaseInfo(endpoint, prefix string) (releaseInfo, error) {
	var info releaseInfo
	if err := u.fetchReleaseJSON(endpoint, &info, prefix); err != nil {
		return info, err
	}
	if info.TagName == "" {
		return info, fmt.Errorf("仓库还没有发布任何 Release")
	}
	return info, nil
}

// fetchReleaseJSON 请求 GitHub Release API 并解析 JSON；对常见状态码给出中文提示。
func (u *Updater) fetchReleaseJSON(endpoint string, out any, prefix string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := u.newGitHubReq(ctx, endpoint)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s：%w", prefix, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		// 继续解析
	case http.StatusForbidden:
		return fmt.Errorf("%s：HTTP 403（GitHub API 限流：匿名 60 次/小时/IP；可在 .env 配置 GITHUB_TOKEN 后重启服务）", prefix)
	case http.StatusNotFound:
		return fmt.Errorf("%s：HTTP 404（仓库 %s 是否存在、是否已发布 Release？）", prefix, u.repo)
	default:
		return fmt.Errorf("%s：HTTP %d", prefix, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("解析 Release 响应失败：%w", err)
	}
	return nil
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
