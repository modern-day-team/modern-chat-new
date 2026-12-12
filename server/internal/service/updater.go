package service

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/version"
)

// Updater 站长后台的图形化更新（web update）。两种模式：
//
//   - 发行版模式（RELEASE_API_URL / RELEASE_DL_URL 已配置，install.sh 默认）：
//     从 GitHub Release 下载预编译包 → sha256 校验 → 原子替换产物 → 重启。
//     服务器无需 Go / Node / git。两者都未配置时按 RELEASE_REPO_GITHUB（或默认
//     官方仓库）派生地址兜底——非 git clone 部署开箱即用，无需先跑 install.sh。
//   - 源码模式（未显式配置 URL 且 rootDir 是 git clone 部署）：把 main 分支克隆到
//     一次性临时工作区 → 在克隆里编译前后端 → 产物原子替换 → 删除工作区（不留
//     仓库副本与 node_modules / dist）→ 重启。安装目录不再 git pull。
//
// 共同安全边界（设计文档原稿反对应用内升级，用户明确要求提供；此实现收敛风险面）：
//   - 仅站长可触发（router 的 Admin 中间件），操作写审计；
//   - 命令/URL 全部固定（发行版模式只请求配置好或派生的 API 与下载前缀，版本号来自
//     Release 服务端返回；源码模式分支锁 origin/main），无用户输入注入面；
//   - 仅支持 install.sh 的 systemd 模板单元部署（进程内检测），Docker / 裸机
//     直接返回"不可用"，避免在容器里半更新；
//   - WEB_UPDATE=false 可整体关闭。
type Updater struct {
	rootDir string // 仓库根 / 安装目录（server 的父目录）
	port    string // 当前实例端口（systemd 单元名 modernchat@<port>）

	// 发行版模式（显式配置或按仓库派生；源码 git 模式不使用）
	releaseAPI string // releases/latest API（GitHub）
	releaseDL  string // 下载前缀（…/releases/download）
	repo       string // Release 托管仓库（owner/repo），展示用
	token      string // GITHUB_TOKEN（可选，防匿名 API 限流；不落日志）
	explicit   bool   // RELEASE_API_URL / RELEASE_DL_URL 是否显式配置（区别于兜底派生）

	mu     sync.Mutex
	busy   bool
	mode   string // release | source
	phase  string // idle / checking / pulling / downloading / building / swapping / restarting / done / failed
	lines  []string
	errMsg string

	// modePref 站长选择的更新方式偏好（release | source），持久化到
	// DATA_DIR/logs/update-mode；与「当前任务方式」mode 分离，任务结束不污染偏好。
	modePref string

	// 发行版下载进度（供 Status 快照使用）
	downloadBytes int64
	downloadTotal int64

	// 更新任务持久化（见 updatelog.go）。logDir 为空时回退 DATA_DIR/logs。
	logDir string
	jobsMu sync.Mutex
	jobs   []UpdateJob
	jobID  string // 当前（或最近一次）任务 id
}

const (
	maxLogLines = 600
	// updateModeFile 更新方式偏好文件名（落在 DATA_DIR/logs）。
	updateModeFile = "update-mode"
)

// DefaultReleaseRepo 官方发行版托管仓库。RELEASE_API_URL / RELEASE_DL_URL /
// RELEASE_REPO_GITHUB 都未配置时的兜底更新源，与 install.sh 默认值保持一致。
const DefaultReleaseRepo = "modern-day-team/modern-chat-new"

// ReleaseSource 发行版更新源配置（来自环境变量，见 internal/config）。
type ReleaseSource struct {
	API   string // RELEASE_API_URL 显式 releases/latest API 地址
	DL    string // RELEASE_DL_URL 显式下载前缀（…/releases/download）
	Repo  string // RELEASE_REPO_GITHUB 托管仓库（owner/repo）；API/DL 未配置时派生
	Token string // GITHUB_TOKEN GitHub API 令牌（可选）
}

// repoPattern owner/repo 形态校验：RELEASE_REPO_GITHUB 写错（如整段 URL）时
// 不能拼进下载地址，否则会把不可信输入带进请求 URL。
var repoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

// resolveRepo 校验托管仓库参数，为空或非法时回退官方仓库；容忍误粘的克隆地址
// （剥掉结尾 .git），其余形态（整段 URL、路径等）不接受。
func resolveRepo(repo string) string {
	repo = strings.TrimSuffix(strings.TrimSpace(repo), ".git")
	if repoPattern.MatchString(repo) {
		return repo
	}
	return DefaultReleaseRepo
}

// deriveReleaseURLs 由托管仓库派生 Release API 与下载前缀（GitHub 官方域名）。
func deriveReleaseURLs(repo string) (api, dl string) {
	return "https://api.github.com/repos/" + repo + "/releases/latest",
		"https://github.com/" + repo + "/releases/download"
}

// NewUpdater rootDir 为安装目录。src 为发行版更新源：API+DL 都配置时按显式地址
// 更新；否则按 Repo（或默认官方仓库）派生。模式选择见 isReleaseMode。
func NewUpdater(rootDir string, port string, src ReleaseSource) *Updater {
	u := &Updater{
		rootDir: rootDir,
		port:    port,
		repo:    resolveRepo(src.Repo),
		token:   strings.TrimSpace(src.Token),
		phase:   "idle",
	}
	api := strings.TrimSpace(src.API)
	dl := strings.TrimSpace(src.DL)
	if api != "" && dl != "" {
		// 更新源必须 https：明文通道可被中间人替换，而 .sha256 清单与包走同源，
		// 只能防损坏、防不了主动篡改。非 https 一律退回官方派生地址。
		if err := requireHTTPS(api); err != nil {
			slog.Warn("release api url rejected", "err", err.Error())
		} else if err := requireHTTPS(dl); err != nil {
			slog.Warn("release download url rejected", "err", err.Error())
		} else {
			u.releaseAPI, u.releaseDL = api, dl
			u.explicit = true
		}
	}
	if !u.explicit {
		// 只配了一半、或地址不合法：整体退回仓库派生，避免「API 新地址 + DL 旧前缀」拼错。
		u.releaseAPI, u.releaseDL = deriveReleaseURLs(u.repo)
	}
	return u
}

// requireHTTPS 只接受 https 更新源；本机回环地址（测试/本地镜像）除外。
func requireHTTPS(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if strings.EqualFold(parsed.Scheme, "https") {
		return nil
	}
	switch parsed.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return nil
	}
	return fmt.Errorf("更新源必须使用 https：%s", raw)
}

// statusView 传给 handler 的快照。
type StatusView struct {
	Available bool      `json:"available"`
	Busy      bool      `json:"busy"`
	Phase     string    `json:"phase"`
	Log       LogWindow `json:"log"`
	Error     string    `json:"error,omitempty"`
	Version   string    `json:"version"`
	Commit    string    `json:"commit"`
	Mode      string    `json:"mode"`           // release | source
	Repo      string    `json:"repo,omitempty"` // Release 托管仓库（发行版模式展示用）
	Progress  Progress  `json:"progress"`
}

// Progress 下载/解压进度快照。
type Progress struct {
	Percent float64 `json:"percent"`
	Phase   string  `json:"phase"`
	Bytes   int64   `json:"bytes"`
	Total   int64   `json:"total"`
}

func (u *Updater) isReleaseMode() bool {
	if u.explicit {
		// RELEASE_API_URL / RELEASE_DL_URL 显式配置（install.sh 写入）：始终发行版模式
		return true
	}
	// 未显式配置：git clone 部署保留源码模式（保持既有行为），其余部署
	// 兜底用官方仓库的发行版，让在线更新开箱即用。
	_, err := os.Stat(filepath.Join(u.rootDir, ".git"))
	return err != nil
}

// systemdOK systemd 模板单元是两种更新方式自重启的唯一可靠方式。
func (u *Updater) systemdOK() bool {
	if _, err := os.Stat("/etc/systemd/system/modernchat@.service"); err != nil {
		return false
	}
	_, err := os.Stat("/run/systemd/system")
	return err == nil
}

// modeCapable 部署是否具备指定更新方式的产物条件：
//   - release（二进制更新）：bin/modernchat-server 存在，发行包直接替换二进制
//   - source（源码更新）：.git 存在，拉取源码后本地编译
func (u *Updater) modeCapable(mode string) bool {
	if u.rootDir == "" {
		return false
	}
	switch mode {
	case "release":
		_, err := os.Stat(filepath.Join(u.rootDir, "bin", "modernchat-server"))
		return err == nil
	case "source":
		_, err := os.Stat(filepath.Join(u.rootDir, ".git"))
		return err == nil
	}
	return false
}

// ModeAvailable 当前部署是否支持指定更新方式（前端据此提示不可用选项）。
func (u *Updater) ModeAvailable(mode string) bool {
	return u.systemdOK() && u.modeCapable(mode)
}

// rootDirOK 是否支持图形化更新：systemd 部署 + 至少一种更新方式可用。
func (u *Updater) rootDirOK() bool {
	if u.rootDir == "" || !u.systemdOK() {
		return false
	}
	return u.modeCapable("release") || u.modeCapable("source")
}

// Available 是否支持图形化更新（Docker / 裸机 nohup 部署返回 false）。
func (u *Updater) Available() bool { return u.rootDirOK() }

// RootDir 安装目录（日志展示用）。
func (u *Updater) RootDir() string { return u.rootDir }

// Port 当前实例端口。
func (u *Updater) Port() string { return u.port }

// Repo Release 托管仓库（owner/repo；发行版模式下是实际更新源）。
func (u *Updater) Repo() string { return u.repo }

// Mode 生效的更新方式：release（二进制更新）/ source（源码更新）。
// 优先用站长保存的偏好；偏好对应方式不可用时退回另一种可用方式；
// 未保存偏好时默认 release（二进制更新），不可用再退回 source。
func (u *Updater) Mode() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.effectiveModeLocked()
}

// effectiveModeLocked 计算生效方式。调用方必须持有 u.mu。
func (u *Updater) effectiveModeLocked() string {
	if pref := u.modePref; pref == "release" || pref == "source" {
		if u.ModeAvailable(pref) {
			return pref
		}
		if u.ModeAvailable(otherMode(pref)) {
			return otherMode(pref)
		}
		return pref
	}
	// 无持久化偏好：产品默认二进制更新，不可用时退回源码更新
	if u.ModeAvailable("release") {
		return "release"
	}
	if u.ModeAvailable("source") {
		return "source"
	}
	if u.isReleaseMode() {
		return "release"
	}
	return "source"
}

// otherMode 另一种更新方式。
func otherMode(mode string) string {
	if mode == "source" {
		return "release"
	}
	return "source"
}

// ModeLabel 更新方式的中文名（错误信息 / 审计用）。
func ModeLabel(mode string) string {
	switch mode {
	case "release":
		return "二进制更新"
	case "source":
		return "源码更新"
	}
	return mode
}

// SetMode 保存站长选择的更新方式（持久化到 DATA_DIR/logs/update-mode）。
func (u *Updater) SetMode(mode string) error {
	mode = strings.TrimSpace(mode)
	if mode != "release" && mode != "source" {
		return fmt.Errorf("更新方式只能是 release（二进制更新）或 source（源码更新）")
	}
	if !u.ModeAvailable(mode) {
		return fmt.Errorf("当前部署不支持「%s」", ModeLabel(mode))
	}
	u.mu.Lock()
	u.modePref = mode
	u.mu.Unlock()
	return u.writeModePref(mode)
}

// modePrefPath 偏好文件路径；无日志目录时返回空（无法持久化）。
func (u *Updater) modePrefPath() string {
	dir := u.effectiveLogDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, updateModeFile)
}

// writeModePref 原子写偏好文件（临时文件 + rename）。
func (u *Updater) writeModePref(mode string) error {
	p := u.modePrefPath()
	if p == "" {
		return nil // 无持久化目录：内存生效即可，不阻断使用
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(mode+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// LoadModePref 读取偏好文件；缺失 / 非法时保持空（Mode() 按默认 release 处理）。
// 必须在 SetLogDir 之后调用，否则读不到 DATA_DIR/logs/update-mode。
func (u *Updater) LoadModePref() {
	p := u.modePrefPath()
	if p == "" {
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	v := strings.TrimSpace(string(data))
	if v != "release" && v != "source" {
		return
	}
	u.mu.Lock()
	u.modePref = v
	u.mu.Unlock()
}

// Status 当前状态快照。
func (u *Updater) Status() StatusView {
	// Mode() 内部持 u.mu，必须在锁定前求值，否则自锁。
	mode := u.Mode()
	u.mu.Lock()
	defer u.mu.Unlock()
	progress := Progress{Phase: u.phase}
	if u.phase == "downloading" && u.downloadTotal > 0 {
		progress.Percent = float64(u.downloadBytes) / float64(u.downloadTotal) * 100
		progress.Bytes = u.downloadBytes
		progress.Total = u.downloadTotal
	}
	view := StatusView{
		Available: u.rootDirOK(),
		Busy:      u.busy,
		Phase:     u.phase,
		Log:       u.LogWindow(0, defaultLogLimit),
		Error:     u.errMsg,
		Version:   version.Current().Version,
		Commit:    version.Current().Commit,
		Mode:      mode,
		Progress:  progress,
	}
	if mode == "release" {
		view.Repo = u.repo
	}
	return view
}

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

// compareVersion 比较两个语义版本号（忽略 v/V 前缀与 -beta 等后缀）。
// 返回值：a>b 为 1，a<b 为 -1，相等为 0。
func compareVersion(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	return 0
}

func versionParts(s string) []int {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if i := strings.IndexAny(s, "-+ "); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			n = 0
		}
		out = append(out, n)
	}
	return out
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

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if out, err := u.run(ctx, u.rootDir, "git", "fetch", "origin", "main"); err != nil {
		return res, fmt.Errorf("git fetch 失败：%s", tail(out, err))
	}
	local := u.BuiltSHA()
	if strings.TrimSpace(local) == "" {
		// 没有构建记录的老环境：回退安装目录的 git HEAD。
		head, err := u.gitOutput(u.rootDir, "rev-parse", "HEAD")
		if err != nil {
			return res, err
		}
		local = head
	}
	remote, err := u.gitOutput(u.rootDir, "rev-parse", "origin/main")
	if err != nil {
		return res, err
	}
	tag, _ := u.gitOutput(u.rootDir, "describe", "--tags", "--always", "origin/main")
	msg, _ := u.gitOutput(u.rootDir, "log", "-1", "--format=%s", "origin/main")

	res.Local = short(local)
	res.Remote = short(remote)
	res.RemoteTag = strings.TrimSpace(tag)
	res.RemoteMsg = strings.TrimSpace(msg)
	res.UpToDate = strings.TrimSpace(local) == strings.TrimSpace(remote)
	return res, nil
}

// Start 启动后台更新任务（手动触发）。返回 false 表示已在进行中或方式不可用。
// mode 取 "release"（二进制更新）或 "source"（源码更新），为空时按生效方式。
func (u *Updater) Start(mode string) bool { return u.startUpdate(mode, "manual") }

// StartAuto 自动调度触发（SourceWatcher / 自动更新），历史记录标记为 auto。
func (u *Updater) StartAuto(mode string) bool { return u.startUpdate(mode, "auto") }

func (u *Updater) startUpdate(mode, trigger string) bool {
	if !u.rootDirOK() {
		return false
	}
	// Mode() 内部持 u.mu，必须在锁定前求值，否则自锁
	if mode != "release" && mode != "source" {
		mode = u.Mode()
	}
	if !u.ModeAvailable(mode) {
		return false
	}
	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		return false
	}
	u.busy = true
	u.mode = mode
	u.phase = "pulling"
	u.errMsg = ""
	u.lines = nil
	u.mu.Unlock()
	u.beginJob(trigger, mode)

	if mode == "release" {
		go u.runReleaseUpdate()
	} else {
		go u.runSourceUpdate()
	}
	return true
}

// ==================== 发行版模式 ====================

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

func (u *Updater) runReleaseUpdate() {
	defer u.finishJob()
	defer func() {
		u.mu.Lock()
		if u.phase != "restarting" && u.phase != "failed" {
			u.phase = "done"
			u.busy = false
		}
		u.mu.Unlock()
	}()

	u.log("==> 查询最新 Release")
	info, err := u.latestRelease()
	if err != nil {
		u.fail("%v", err)
		return
	}
	tag := info.TagName
	if tag == "" || compareVersion(tag, version.Current().Version) <= 0 {
		u.fail("已是最新版本（%s），无需更新", tag)
		return
	}

	asset := pickReleaseAsset(info.Assets, tag)
	if asset == "" {
		u.fail("Release %s 未找到 linux-%s 安装包（可用资产：%s）", tag, goArch(), assetNames(info.Assets))
		return
	}
	url := strings.TrimSuffix(u.releaseDL, "/") + "/" + tag + "/" + asset
	tmp, err := os.MkdirTemp("", "mc-update-")
	if err != nil {
		u.fail("创建临时目录失败：%v", err)
		return
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	archive := filepath.Join(tmp, asset)
	u.mu.Lock()
	u.phase = "downloading"
	u.downloadBytes = 0
	u.downloadTotal = 0
	u.mu.Unlock()
	u.log("%s", "==> 下载 "+asset)
	if err := u.download(url, archive); err != nil {
		u.fail("下载失败：%v", err)
		return
	}

	// sha256 校验（发布时附带 .sha256 附件）。fail-closed：清单拉不到或为空一律
	// 按更新失败处理，绝不跳过校验——能篡改下载通道的攻击者同样能让 .sha256
	// 请求 404 或超时，跳过即等于校验可被静默绕过。
	sumURL := url + ".sha256"
	u.log("==> 校验 sha256")
	expected, err := u.fetchText(sumURL)
	if err != nil {
		u.fail("拉取 sha256 清单失败：%v（拒绝跳过校验，已中止更新）", err)
		return
	}
	expected = strings.TrimSpace(expected)
	if expected == "" {
		u.fail("sha256 清单为空，拒绝跳过校验，已中止更新")
		return
	}
	// 附件可能被平台重定向到 HTML 反盗链/登录页；64 位十六进制才算有效清单
	valid := len(expected) >= 64
	for i := 0; valid && i < 64; i++ {
		c := expected[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			valid = false
		}
	}
	if !valid {
		// 附件异常不能当成「跳过校验」继续替换产物：否则哈希失败却仍更新，
		// defer 还会把 phase 置为 done，形成「假成功」。
		u.fail("sha256 附件内容异常（下载可能被劫持或镜像返回了 HTML）")
		return
	}
	f, err := os.Open(archive)
	if err != nil {
		u.fail("打开下载文件失败：%v", err)
		return
	}
	h := sha256.New()
	_, _ = io.Copy(h, f)
	_ = f.Close()
	actual := hex.EncodeToString(h.Sum(nil))
	if expected[:64] != actual {
		u.fail("sha256 不匹配：期望 %s，实际 %s（下载损坏或被篡改）", expected[:12], actual[:12])
		return
	}
	u.log("    校验通过")

	u.mu.Lock()
	u.phase = "swapping"
	u.mu.Unlock()

	// 解压到临时目录（Go 内解压并逐条校验路径，杜绝 tar 的 ../ 或绝对路径穿越）
	extract := filepath.Join(tmp, "extract")
	if err := extractTarGz(archive, extract); err != nil {
		u.fail("解压失败：%v", err)
		return
	}

	// 原子替换产物（保留 server/.env、data/、logs/ —— 不在包里，天然不被覆盖）
	u.log("==> 替换产物")
	if err := replaceProduct(u.rootDir, extract); err != nil {
		u.fail("产物替换失败：%v", err)
		return
	}

	// 重启
	u.mu.Lock()
	u.phase = "restarting"
	u.mu.Unlock()
	u.log("%s", fmt.Sprintf("==> 重启实例 modernchat@%s（优雅停机，客户端自动重连）", u.port))
	u.log("%s", "==> 更新完成，新版本："+tag)
	go func() {
		time.Sleep(1500 * time.Millisecond) // 给 HTTP 响应送达留时间
		u.restartInstance()
	}()
}

// maxExtractBytes 解压总量上限：防止压缩炸弹把磁盘写满。
const maxExtractBytes = 1 << 30 // 1 GB

// extractTarGz 解压发行包，逐条校验目标路径必须落在 dest 内。
//
// 修复缺陷：原实现直接调用外部 `tar -xzf`，恶意/损坏包里的 `../` 或绝对路径
// 可以写到安装目录之外；链接条目也可能被后续写入利用再次越界。这里拒绝
// 越界路径、拒绝符号/硬链接，并限制总解压体积。
func extractTarGz(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()

	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(hdr.Name)
		if name == "." {
			continue
		}
		// 绝对路径在 Linux 与 Windows 的表现不同（如 "/tmp/x" 在 Windows 不算 IsAbs），
		// 这里同时检查两种分隔符与卷名，避免校验被平台差异绕过。
		if strings.HasPrefix(hdr.Name, "/") || strings.HasPrefix(hdr.Name, `\`) ||
			filepath.IsAbs(name) || filepath.VolumeName(name) != "" ||
			name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			return fmt.Errorf("压缩包包含越界路径 %q", hdr.Name)
		}
		// 上方已拒绝越界条目；这里再把名字钉到根内，作为写入前最后一道归一化
		// （同时也是静态扫描可识别的净化点）。
		safeName := filepath.Clean("/" + hdr.Name)
		safeName = strings.TrimPrefix(safeName, "/")
		safeName = strings.TrimPrefix(safeName, `\`)
		target := filepath.Join(dest, safeName)
		rel, err := filepath.Rel(dest, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("压缩包包含越界路径 %q", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if hdr.Size < 0 || total+hdr.Size > maxExtractBytes {
				return fmt.Errorf("压缩包解压体积超过上限")
			}
			total += hdr.Size
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, io.LimitReader(tr, hdr.Size)); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink, tar.TypeLink:
			return fmt.Errorf("压缩包包含链接条目 %q，已拒绝", hdr.Name)
		default:
			// 设备文件/命名管道等一律跳过
		}
	}
}

// replaceProduct 用解压出的发行包内容替换安装目录中的产物。
func replaceProduct(root, extract string) error {
	// 后端：临时名 + rename（老进程继续用老 inode）
	newBin := filepath.Join(extract, "bin", "modernchat-server")
	binDst := filepath.Join(root, "bin", "modernchat-server")
	if _, err := os.Stat(newBin); err == nil {
		if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
			return err
		}
		if err := os.Rename(newBin, binDst); err != nil {
			// 跨设备（临时目录与安装目录不同分区，如 /tmp 为 tmpfs）：拷贝兜底。
			// 不能直接写 binDst——老进程正执行该 inode，Linux 会报 ETXTBSY；
			// 先拷到同分区临时名再 rename 回正式名，仍保持老 inode 存活
			tmpBin := binDst + ".new"
			if err := copyTree(newBin, tmpBin); err != nil {
				return err
			}
			if err := os.Rename(tmpBin, binDst); err != nil {
				return err
			}
		}
		// 发行包可能在 Windows 上打包（NTFS 无执行位），补齐可执行权限
		if err := os.Chmod(binDst, 0o755); err != nil {
			return err
		}
	}
	// 前端：dist.new → 原子交换
	if newDist := filepath.Join(extract, "web", "dist"); dirExists(newDist) {
		distNew := filepath.Join(root, "web", "dist.new")
		if err := os.RemoveAll(distNew); err != nil {
			return err
		}
		if err := os.Rename(newDist, distNew); err != nil {
			// 跨设备：拷贝兜底（dist 是普通目录，直接整树拷贝重建）
			if err := copyTree(newDist, distNew); err != nil {
				return err
			}
		}
		if err := swapDist(filepath.Join(root, "web")); err != nil {
			return err
		}
	}
	// 迁移 / 部署模板 / 更新脚本：直接覆盖（rename 跨分区时退化为拷贝）
	for _, rel := range []string{"server/migrations", "deploy", "scripts/update.sh"} {
		if err := replaceTree(root, extract, rel); err != nil {
			return err
		}
	}
	return nil
}

// replaceTree 覆盖单个文件/目录；优先 rename（同分区原子），失败退化为拷贝+清理。
func replaceTree(root, extract, rel string) error {
	src := filepath.Join(extract, rel)
	if !dirExists(src) && !fileExists(src) {
		return nil
	}
	dst := filepath.Join(root, rel)
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		// 跨设备（临时目录与安装目录不同分区）：拷贝兜底
		return copyTree(src, dst)
	}
	return nil
}

func copyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, info.Mode().Perm())
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// download 下载 URL 到本地文件（10 分钟超时）；github.com 域自动带令牌（见 newGitHubReq）。
func (u *Updater) download(url, dst string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	req, err := u.newGitHubReq(ctx, url)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d（Release 是否有该架构附件？）", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	u.mu.Lock()
	u.downloadBytes = 0
	u.downloadTotal = resp.ContentLength
	u.mu.Unlock()

	buf := make([]byte, 32*1024)
	var written int64
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := f.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			written += int64(n)
			u.mu.Lock()
			u.downloadBytes = written
			u.mu.Unlock()
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	return nil
}

// fetchText 拉取小文本（sha256 清单）；任何失败返回空串与错误。
// 调用方（发行版更新）对清单缺失采取 fail-closed，不再降级跳过校验。
func (u *Updater) fetchText(url string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := u.newGitHubReq(ctx, url)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return string(data), err
}

// swapDist dist ↔ dist.new 原子交换（rename 同分区原子；nginx 按路径打开文件）。
func swapDist(webDir string) error {
	dist := filepath.Join(webDir, "dist")
	distNew := filepath.Join(webDir, "dist.new")
	distOld := filepath.Join(webDir, "dist.old")
	if _, err := os.Stat(distNew); err != nil {
		return fmt.Errorf("构建产物缺失：dist.new")
	}
	if err := os.RemoveAll(distOld); err != nil {
		return err
	}
	if _, err := os.Stat(dist); err == nil {
		if err := os.Rename(dist, distOld); err != nil {
			return err
		}
	}
	if err := os.Rename(distNew, dist); err != nil {
		return err
	}
	return os.RemoveAll(distOld)
}

// installSourceArtifacts 源码模式产物替换。只安装本次实际构建的侧：
// backend 为 true 时替换 Go 二进制，frontend 为 true 时切换前端目录。
//
// 顺序：先备份当前二进制、把 .modernchat-server.new 换成正式名（rename
// 同分区原子），再 swapDist 切换前端目录；swapDist 失败时回滚二进制，
// 线上继续用旧版本。两侧都未构建时直接返回，不动任何线上产物。
func installSourceArtifacts(root, webDir string) error {
	return installSourceArtifactsSelective(root, webDir, true, true)
}

// installSourceArtifactsSelective 按实际构建侧选择性安装产物：只有构建过的一侧
// 会被替换，未构建的一侧保持线上原样（仅前端更新时不碰二进制，仅后端更新时
// 不碰前端目录）。
func installSourceArtifactsSelective(root, webDir string, backend, frontend bool) error {
	if !backend && !frontend {
		return nil
	}
	binDir := filepath.Join(root, "bin")
	binNew := filepath.Join(binDir, ".modernchat-server.new")
	binCur := filepath.Join(binDir, "modernchat-server")
	binBak := filepath.Join(binDir, ".modernchat-server.old")
	if backend {
		if _, err := os.Stat(binNew); err != nil {
			return fmt.Errorf("后端产物缺失：%s", binNew)
		}
	}
	if frontend {
		if _, err := os.Stat(filepath.Join(webDir, "dist.new")); err != nil {
			return fmt.Errorf("前端产物缺失：dist.new")
		}
	}
	hadCur := false
	if backend {
		if _, err := os.Stat(binCur); err == nil {
			if err := os.Rename(binCur, binBak); err != nil {
				return fmt.Errorf("备份当前二进制失败：%v", err)
			}
			hadCur = true
		}
		if err := os.Rename(binNew, binCur); err != nil {
			if hadCur {
				_ = os.Rename(binBak, binCur)
			}
			return fmt.Errorf("后端二进制替换失败：%v", err)
		}
	}
	if frontend {
		if err := swapDist(webDir); err != nil {
			if backend {
				_ = os.Rename(binCur, binNew)
				if hadCur {
					_ = os.Rename(binBak, binCur)
				}
			}
			return err
		}
	}
	if backend {
		_ = os.Remove(binBak)
	}
	return nil
}

// restartInstance 触发当前实例重启。
//
// 首选 systemctl restart（有 polkit 授权时最干净）。生产部署以 www 身份运行，
// 而 polkit 0.105 的 localauthority 不加载 rules.d 下的 JS 规则、无法按 unit
// 收窄放行，这一步通常失败；退化方案是向自身发送 SIGTERM 触发优雅停机，由
// unit 的 Restart=always 拉起新二进制（不需要任何特权）。
func (u *Updater) restartInstance() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	out, err := u.run(ctx, u.rootDir, "systemctl", "restart", "modernchat@"+u.port+".service")
	cancel()
	if err == nil {
		return
	}
	u.log("!! systemctl restart 不可用：%s", tail(out, err))
	u.log("%s", "==> 改为进程自重启：发送 SIGTERM 优雅停机，由 systemd（Restart=always）拉起新二进制")
	if p, perr := os.FindProcess(os.Getpid()); perr == nil {
		if serr := p.Signal(syscall.SIGTERM); serr != nil {
			u.log("!! 发送 SIGTERM 失败：%v", serr)
		}
	}
	// 优雅停机通常 1–2 秒完成；保留兜底强退，避免信号被忽略时新版本永不上线。
	time.Sleep(20 * time.Second)
	os.Exit(0)
}

// ==================== 源码模式 ====================

// builtSHAFile 记录「当前线上版本由哪个源码 commit 构建」。源码更新改为在临时
// 工作区克隆编译后即删除，安装目录不再 git pull、HEAD 不再反映线上版本，故以
// 该文件作为本地版本依据（SourceWatcher 与检查更新都优先读它）。
const builtSHAFile = "update-built-sha"

// sourceWorkspaceBase 源码编译一次性工作区的根目录。放在安装目录下的 .cache：
// 与安装目录同分区，产物目录才能用 rename 原子切换。
func (u *Updater) sourceWorkspaceBase() string {
	return filepath.Join(u.rootDir, ".cache")
}

// cloneURL 克隆地址：优先沿用安装目录 origin 的 remote URL（部署可能是镜像或私
// 有仓库），取不到时回退到托管仓库的 GitHub 地址。
func (u *Updater) cloneURL() string {
	if out, err := u.gitOutput(u.rootDir, "remote", "get-url", "origin"); err == nil {
		if s := strings.TrimSpace(out); s != "" {
			return s
		}
	}
	return "https://github.com/" + u.repo + ".git"
}

// newSourceWorkspace 创建一次性工作区并把 main 分支克隆到其中的 src 目录。
// 克隆得到的仓库副本、node_modules、dist 等生成物都落在该目录，编译结束整目录
// 删除，服务器上不保留「获取的仓库」。
func (u *Updater) newSourceWorkspace() (string, error) {
	base := u.sourceWorkspaceBase()
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", fmt.Errorf("创建源码工作区根目录失败：%v", err)
	}
	work, err := os.MkdirTemp(base, "update-src-")
	if err != nil {
		return "", fmt.Errorf("创建源码工作区失败：%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	out, err := u.run(ctx, work, "env", "GIT_TERMINAL_PROMPT=0", "git", "clone", "--branch", "main", u.cloneURL(), filepath.Join(work, "src"))
	if err != nil {
		_ = os.RemoveAll(work)
		return "", fmt.Errorf("git clone 失败：%s", tail(out, err))
	}
	return work, nil
}

// cleanupSourceWorkspace 删除一次性工作区：克隆的仓库副本、node_modules、dist
// 等生成文件随之全部删除。删除失败只记日志，不影响已安装的产物。
func (u *Updater) cleanupSourceWorkspace(work string) {
	if strings.TrimSpace(work) == "" {
		return
	}
	if err := os.RemoveAll(work); err != nil {
		u.log("!! 清理源码工作区失败（%s）：%v", work, err)
		return
	}
	u.log("%s", "==> 已清理源码工作区（仓库副本与生成文件已删除）")
}

// builtSHAPath 已构建 commit 记录文件路径；无日志目录时返回空串。
func (u *Updater) builtSHAPath() string {
	dir := u.effectiveLogDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, builtSHAFile)
}

// BuiltSHA 返回当前线上版本对应的源码 commit；无记录返回空串（调用方可回退到
// 安装目录的 git HEAD）。
func (u *Updater) BuiltSHA() string {
	p := u.builtSHAPath()
	if p == "" {
		return ""
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// markBuiltSHA 原子记录本次构建安装的 commit。
func (u *Updater) markBuiltSHA(sha string) {
	sha = strings.TrimSpace(sha)
	p := u.builtSHAPath()
	if sha == "" || p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		u.log("!! 写入构建 commit 记录失败：%v", err)
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(sha+"\n"), 0o644); err != nil {
		u.log("!! 写入构建 commit 记录失败：%v", err)
		return
	}
	if err := os.Rename(tmp, p); err != nil {
		u.log("!! 写入构建 commit 记录失败：%v", err)
	}
}

func (u *Updater) runSourceUpdate() {
	defer u.finishJob()
	defer func() {
		u.mu.Lock()
		if u.phase != "restarting" && u.phase != "failed" {
			u.phase = "done"
			u.busy = false
		}
		u.mu.Unlock()
	}()

	root := u.rootDir
	webDir := filepath.Join(root, "web")

	// 1) 一次性工作区：把 main 分支克隆到临时目录，编译结束后整目录删除，
	//    服务器上不保留「获取的仓库」与 node_modules / dist 等生成文件。
	u.log("==> 准备源码工作区（克隆 main 分支到临时目录，编译完成后自动删除）")
	work, err := u.newSourceWorkspace()
	if err != nil {
		u.fail("%v", err)
		return
	}
	cleaned := false
	defer func() {
		if !cleaned {
			u.cleanupSourceWorkspace(work)
		}
	}()
	srcRoot := filepath.Join(work, "src")
	serverDir := filepath.Join(srcRoot, "server")
	webSrcDir := filepath.Join(srcRoot, "web")

	// 构建临时目录固定在工作区内：不依赖服务的私有 /tmp（可能被清理工具删掉，
	// 导致 go build 报 mkdir /tmp/go-build...: no such file or directory），
	// 且编译结束随工作区一并删除，不在服务器留残留。
	workTmp := filepath.Join(work, "tmp")
	if err := os.MkdirAll(workTmp, 0o755); err != nil {
		u.fail("创建构建临时目录失败：%v", err)
		return
	}
	buildEnv := []string{"TMPDIR=" + workTmp, "GOTMPDIR=" + workTmp}

	// 2) 先算本次要编译哪些侧：只改后端就只编后端，只改前端就只编前端，只改
	//    文档等不参与构建的文件则两侧都不编（详见 selective.go）。
	fullCommit, _ := u.gitOutput(srcRoot, "rev-parse", "HEAD")
	fullCommit = strings.TrimSpace(fullCommit)
	// 记录本次任务的目标 commit，任务历史列表据此显示真实版本号。
	u.setJobTarget(fullCommit)
	base := strings.TrimSpace(u.BuiltSHA())
	baseSource := "构建记录 update-built-sha"
	if base == "" {
		// 没有构建记录时回退安装目录 HEAD（老部署升级上来时的首帧）。
		// 安装目录已不再 git pull，其 HEAD 可能落后于线上二进制，仅作兜底；
		// 该基线来源会写进日志，便于解释为何触发了全量编译。
		baseSource = "安装目录 git HEAD（回退，可能已过期）"
		base, _ = u.gitOutput(root, "rev-parse", "HEAD")
		base = strings.TrimSpace(base)
	}
	if base == "" {
		baseSource = "无（首次更新，全量编译）"
	}
	scope := u.decideBuildScope(srcRoot, base, fullCommit)
	scope.BaseSource = baseSource
	u.logBuildScope(scope)

	// 没有任何一侧需要编译：只推进已构建 commit 记录（避免实时监控反复触发），
	// 不替换任何线上产物、不重启进程。
	if !scope.Backend && !scope.Frontend {
		if fullCommit != "" {
			u.markBuiltSHA(fullCommit)
		}
		u.cleanupSourceWorkspace(work)
		cleaned = true
		u.log("%s", "==> 本次无需要编译的变更，更新结束（未重启服务）")
		return
	}

	u.mu.Lock()
	u.phase = "building"
	u.mu.Unlock()

	// ver 供最终日志展示；后端未重编时保持旧值语义，这里默认按目标 commit 展示。
	ver := fullCommit
	commit := short(fullCommit)

	// 3) 后端（仅在有后端变更时）：构建到临时名再 mv 原子替换（老进程继续用老 inode）
	if scope.Backend {
		if described, _ := u.gitOutput(srcRoot, "describe", "--tags", "--always"); strings.TrimSpace(described) != "" {
			ver = strings.TrimSpace(described)
		}
		if ver == "" {
			ver = commit
		}
		u.log("%s", "==> 构建后端 "+ver)
		if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
			u.fail("创建 bin 目录失败：%v", err)
			return
		}
		ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Minute)
		build := fmt.Sprintf(
			"-s -w -X github.com/modern-day-team/modern-chat-new/server/internal/version.Version=%s -X github.com/modern-day-team/modern-chat-new/server/internal/version.Commit=%s -X github.com/modern-day-team/modern-chat-new/server/internal/version.BuildTime=%s",
			ver, commit, time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		)
		out, err := u.runIn(ctx2, serverDir, buildEnv, "go", "build", "-trimpath", "-ldflags", build, "-o", filepath.Join(root, "bin", ".modernchat-server.new"), "./cmd/server")
		cancel2()
		if err != nil {
			u.fail("go build 失败：%s", tail(out, err))
			return
		}
		// 注意：这里只产出 bin/.modernchat-server.new，不立即替换运行中的二进制；
		// 前端（若有变更）也构建成功后才统一原子替换，避免半成品。
	} else {
		u.log("%s", "==> 未检测到后端变更，跳过 go build（节省编译时间）")
	}

	// 4) 前端（仅在有前端变更时）：在克隆出的源码树里构建，再把产物搬到 dist.new
	if scope.Frontend {
		u.log("==> 构建前端（npm ci + vite build，约 1-3 分钟）")
		ctx3, cancel3 := context.WithTimeout(context.Background(), 20*time.Minute)
		out, err := u.runIn(ctx3, webSrcDir, buildEnv, "npm", "ci", "--no-audit", "--no-fund")
		if err == nil {
			out, err = u.runIn(ctx3, webSrcDir, buildEnv, "npx", "vite", "build", "--outDir", "dist", "--emptyOutDir")
		}
		if err == nil {
			out, err = u.runIn(ctx3, webSrcDir, buildEnv, "node", "scripts/precompress.mjs", "dist")
		}
		cancel3()
		if err != nil {
			u.fail("前端构建失败：%s", tail(out, err))
			return
		}
		// 产物搬到安装目录（同一分区，rename 原子），随后统一原子替换
		if err := os.RemoveAll(filepath.Join(webDir, "dist.new")); err != nil {
			u.fail("清理旧 dist.new 失败：%v", err)
			return
		}
		if err := os.Rename(filepath.Join(webSrcDir, "dist"), filepath.Join(webDir, "dist.new")); err != nil {
			u.fail("前端产物搬运失败：%v", err)
			return
		}
	} else {
		u.log("%s", "==> 未检测到前端变更，跳过 npm ci + vite build（节省构建时间）")
	}

	u.mu.Lock()
	u.phase = "swapping"
	u.mu.Unlock()
	switch {
	case scope.Backend && scope.Frontend:
		u.log("%s", "==> 编译完成（后端二进制与前端产物均已生成）；即将原子替换并重启实例（页面会短暂断开并自动重连）")
	case scope.Backend:
		u.log("%s", "==> 编译完成（仅后端）；即将原子替换并重启实例（页面会短暂断开并自动重连）")
	default:
		u.log("%s", "==> 编译完成（仅前端）；即将原子替换静态资源（无需重启后端进程）")
	}
	if err := installSourceArtifactsSelective(root, webDir, scope.Backend, scope.Frontend); err != nil {
		u.fail("产物替换失败：%v", err)
		return
	}

	// 记录本次已部署的 commit：安装目录不再 git pull，其 HEAD 不再代表线上版本，
	// 检查更新与实时监控都以此文件为准（缺失时才回退 git HEAD）。
	if fullCommit != "" {
		u.markBuiltSHA(fullCommit)
	}

	// 清理一次性工作区（克隆的仓库副本 + node_modules + 构建产物）。
	// 必须同步执行且早于重启：restartInstance 的兜底路径会 os.Exit(0)，
	// 放到 defer 里会被中途截断，导致残留。
	u.cleanupSourceWorkspace(work)
	cleaned = true

	// 5) 只有后端变更才需要重启：Go 进程不托管前端，nginx 直接读取 web/dist，
	//    仅前端变更切换静态资源即可，无需打断在线会话。
	if !scope.Backend {
		u.log("%s", "==> 仅前端变更，静态资源已切换，无需重启后端进程")
		return
	}

	// 6) 自重启：优先 systemd restart；不可用时由进程自退，让 systemd 拉起新二进制。
	u.mu.Lock()
	u.phase = "restarting"
	u.mu.Unlock()
	u.log("%s", fmt.Sprintf("==> 重启实例 modernchat@%s（优雅停机，客户端自动重连）", u.port))
	u.log("%s", "==> 更新完成，新版本："+ver+" ("+commit+")")
	go func() {
		time.Sleep(1500 * time.Millisecond) // 给 HTTP 响应送达留时间
		u.restartInstance()
	}()
}

// ==================== 公共工具 ====================

func (u *Updater) log(format string, args ...any) {
	line := time.Now().Format("15:04:05") + "  " + fmt.Sprintf(format, args...)
	u.mu.Lock()
	u.lines = append(u.lines, line)
	if len(u.lines) > maxLogLines {
		u.lines = u.lines[len(u.lines)-maxLogLines:]
	}
	u.mu.Unlock()
	u.appendJobLine(line)
}

func (u *Updater) fail(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	u.log("%s", "!! "+msg)
	u.mu.Lock()
	u.phase = "failed"
	u.errMsg = msg
	u.busy = false
	u.mu.Unlock()
}

// run 执行命令并把输出行记入日志。
func (u *Updater) run(ctx context.Context, dir string, name string, args ...string) (string, error) {
	return u.runIn(ctx, dir, nil, name, args...)
}

// runIn 与 run 相同，但可追加环境变量（在父进程环境之上覆盖）。构建类命令用它把
// TMPDIR / GOTMPDIR 固定到工作区内：服务单元开了 PrivateTmp，若私有 /tmp 目录被
// 清理（systemd 不会重建正在运行实例的目录），进程在 /tmp 下 mkdir 会报
// 「no such file or directory」，源码更新就会卡在 go build 创建 work dir 这一步。
func (u *Updater) runIn(ctx context.Context, dir string, extraEnv []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	outBytes, err := cmd.CombinedOutput()
	out := string(outBytes)
	if strings.TrimSpace(out) != "" {
		for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			u.log("%s", "    "+line)
		}
	}
	return out, err
}

func (u *Updater) gitOutput(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return string(out), err
}

func tail(out string, err error) string {
	msg := strings.TrimSpace(out)
	if err != nil {
		if msg != "" {
			msg += "；" + err.Error()
		} else {
			msg = err.Error()
		}
	}
	if len(msg) > 300 {
		msg = msg[len(msg)-300:]
	}
	return msg
}

func short(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 7 {
		s = s[:7]
	}
	return s
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
