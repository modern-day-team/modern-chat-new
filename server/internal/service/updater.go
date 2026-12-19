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

	// 目录布局与部署方式探测（见 updater_dirs.go）。
	dirsMu      sync.RWMutex
	sourceDir   string // 源码目录（原地构建的工作区，默认 rootDir）
	binaryDir   string // 编译物目录（默认 rootDir/bin）
	frontendDir string // 前端页面持续目录（默认 rootDir/web/dist）
	gitURL      string // 源码仓库地址（空则用官方仓库）
	unit        string // 承载本进程的 systemd 单元名（探测或显式配置）

	// GitHub 登录态（见 updater_github.go）。
	ghMu           sync.Mutex
	ghState        *githubSession
	ghClientID     string
	ghClientSecret string

	// beforeRestart 重启前回调：重启会断开所有在线连接，由 main 注入
	// 「向所有已连接客户端广播提示」的能力（service 包不能反向导入 ws）。
	beforeRestart func()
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

// systemdOK 本进程是否由 systemd 托管（在线更新的自重启与重启后拉起都依赖它）。
//
// 不再硬编码 install.sh 的模板单元 modernchat@.service：单元名由 detectUnit
// 探测（见 updater_dirs.go），否则任何自定义单元的部署都会被误判为不可用。
func (u *Updater) systemdOK() bool {
	if u.Unit() == "" {
		return false
	}
	_, err := os.Stat("/run/systemd/system")
	return err == nil
}

// modeCapable 部署是否具备指定更新方式的产物条件：
//   - release（二进制更新）：编译物目录里有 modernchat-server，发行包直接替换二进制
//   - source（源码更新）：配了源码仓库地址（可先克隆再构建）或源码目录已是 git 仓库，
//     两者满足其一即可——后者覆盖「刚部署、还没有 .git」的一键部署入口。
func (u *Updater) modeCapable(mode string) bool {
	switch mode {
	case "release":
		bin := u.BinaryDir()
		if bin == "" {
			return false
		}
		return fileExists(filepath.Join(bin, "modernchat-server"))
	case "source":
		if g := u.GitURL(); g != "" && gitURLAllowed(g) == nil {
			return true
		}
		src := u.SourceDir()
		if src == "" {
			return false
		}
		return fileExists(filepath.Join(src, ".git"))
	}
	return false
}

// ModeAvailable 当前部署是否支持指定更新方式（前端据此提示不可用选项）。
func (u *Updater) ModeAvailable(mode string) bool {
	return u.systemdOK() && u.modeCapable(mode)
}

// rootDirOK 是否支持图形化更新：systemd 部署 + 至少一种更新方式可用。
func (u *Updater) rootDirOK() bool {
	if !u.systemdOK() {
		return false
	}
	return u.modeCapable("release") || u.modeCapable("source")
}

// Available 是否支持图形化更新。
//
// 只有容器内一律不可用；二进制 / 裸机部署也允许进入面板——此时提供「一键部署」
// （拉全量源码、装工具链、编译、安装），由前端按 DeployKind 分流交互。
func (u *Updater) Available() bool {
	if u.rootDir == "" {
		return false
	}
	return u.DeployKind() != DeployDocker
}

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
	// 无持久化偏好：按部署形态决定默认值——systemd 部署默认源码更新（本功能的主
	// 用途就是实时跟进源码），否则默认二进制更新，最后再按产物形态兜底。
	if u.systemdOK() {
		if u.ModeAvailable("source") {
			return "source"
		}
		if u.ModeAvailable("release") {
			return "release"
		}
	}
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
		if !u.restartInstance() {
			u.markRestartSkipped()
		}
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
	return swapDir(filepath.Join(webDir, "dist"))
}

// swapDir 把一个持续目录与它的 .new 兄弟目录原子交换：dir ↔ dir.new，
// 旧目录先挪到 dir.old 再删。前端页面目录可配置，故按目标目录直接交换，
// 不再假设它一定叫 <root>/web/dist。
func swapDir(dir string) error {
	dirNew := dir + ".new"
	dirOld := dir + ".old"
	if _, err := os.Stat(dirNew); err != nil {
		return fmt.Errorf("构建产物缺失：%s", dirNew)
	}
	if err := os.RemoveAll(dirOld); err != nil {
		return err
	}
	if _, err := os.Stat(dir); err == nil {
		if err := os.Rename(dir, dirOld); err != nil {
			return err
		}
	}
	if err := os.Rename(dirNew, dir); err != nil {
		// 新目录没能就位：先把旧目录原样换回来，否则线上前端页面直接丢失。
		if _, statErr := os.Stat(dir); statErr != nil {
			if backErr := os.Rename(dirOld, dir); backErr != nil {
				return fmt.Errorf("切换前端目录失败（%v），且回滚旧目录失败（%v）；旧页面保留在 %s，请手动改回 %s", err, backErr, dirOld, dir)
			}
			return fmt.Errorf("切换前端目录失败：%v；已回滚到旧页面", err)
		}
		return err
	}
	return os.RemoveAll(dirOld)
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
			msg := fmt.Sprintf("后端二进制替换失败：%v", err)
			if hadCur {
				if backErr := os.Rename(binBak, binCur); backErr != nil {
					msg += fmt.Sprintf("；且回滚旧二进制失败（%v），旧二进制保留在 %s，请手动改回 %s", backErr, binBak, binCur)
				}
			}
			return fmt.Errorf("%s", msg)
		}
	}
	if frontend {
		if err := swapDist(webDir); err != nil {
			if backend {
				// 前端切换失败：把刚换上的新二进制退回 .new，再把旧二进制还原；
				// 回滚失败必须显式暴露，不能静默留下一半新一半旧的状态。
				rollbackErrs := make([]string, 0, 2)
				if backErr := os.Rename(binCur, binNew); backErr != nil {
					slog.Warn("回滚新二进制失败", "err", backErr, "from", binCur, "to", binNew)
					rollbackErrs = append(rollbackErrs, fmt.Sprintf("新二进制回滚失败（%v），保留在 %s，请手动改回 %s", backErr, binCur, binNew))
				}
				if hadCur {
					if backErr := os.Rename(binBak, binCur); backErr != nil {
						slog.Warn("回滚旧二进制失败", "err", backErr, "from", binBak, "to", binCur)
						rollbackErrs = append(rollbackErrs, fmt.Sprintf("旧二进制回滚失败（%v），保留在 %s，请手动改回 %s", backErr, binBak, binCur))
					}
				}
				if len(rollbackErrs) > 0 {
					return fmt.Errorf("%v；二进制回滚不完整：%s", err, strings.Join(rollbackErrs, "；"))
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

// SetBeforeRestart 注册「重启前回调」。回调由 cmd/server 注入，用于在真正
// 重启之前向所有在线客户端广播一条提示（重启会断开全部 WebSocket 连接）。
// service 包不能反向导入 ws，故用回调解耦。
func (u *Updater) SetBeforeRestart(fn func()) {
	u.mu.Lock()
	u.beforeRestart = fn
	u.mu.Unlock()
}

// notifyBeforeRestart 触发重启前回调（若有）。回调自身负责给写协程留出
// 投递时间，失败不得影响重启流程。
func (u *Updater) notifyBeforeRestart() {
	u.mu.Lock()
	fn := u.beforeRestart
	u.mu.Unlock()
	if fn == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Error("before restart hook panicked", "err", fmt.Sprintf("%v", r))
		}
	}()
	fn()
}

// restartInstance 触发当前实例重启。
//
// 依次尝试 systemctl restart → sudo -n systemctl restart →
// sudo -n systemctl --no-block restart 三条路径；全部失败时退化为向自身发送
// SIGTERM 触发优雅停机，由 unit 的 Restart=always 拉起新二进制（不需要任何特权）。
//
// 生产部署以 www 身份运行，直接 systemctl 会被 systemd 拒绝（Access denied），
// 故 sudo 两条是主机侧 sudoers 白名单放行后的主路径；--no-block 版本可让调用方
// 在单元被停掉之前先拿到成功。
//
// 返回 false 表示「无法自动重启」：调用方必须据此把状态收尾为「需手动重启」，
// 不能把任务标成更新完成（否则前端会误报新版本已生效）。
// 返回 true 表示已重启（systemctl/sudo systemctl 成功，或已发出 SIGTERM）。
func (u *Updater) restartInstance() bool {
	unit := u.unitName()
	if unit == "" {
		// 裸机 / nohup 部署没有 systemd 单元：SIGTERM 之后无人拉起进程，
		// 服务会永久下线。这里只提示，绝不向自身发信号。
		u.log("%s", "!! 更新失败：未识别到 systemd 单元，已跳过自动重启；请手动重启进程以加载新版本")
		return false
	}

	// 重启提示只在「确认重启会被执行」之后广播：任何失败分支都不得广播，
	// 否则客户端会收到「即将重启」而服务其实没重启。

	// 方式 1：systemctl --no-block restart（以 root 运行时可用）。
	// 必须用 --no-block：阻塞式 restart 会让当前进程随单元一起被终止，
	// 既拿不到退出码，也无法在确认重启被接受之后再广播提示。
	reason := ""
	{
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		out, err := u.run(ctx, u.rootDir, "systemctl", "--no-block", "restart", unit)
		cancel()
		if err == nil {
			// 重启任务已被 systemd 接受：先广播提示，再留给 main 的 500ms 投递时间。
			u.notifyBeforeRestart()
			u.log("%s", "==> 已通过 systemctl 重启 systemd 单元："+unit)
			return true
		}
		reason = tail(out, err)
	}

	// 方式 2：服务以非 root 运行时 systemctl 会被 systemd 拒绝（Access denied）。
	// 主机侧 sudoers 白名单放行本 unit 的 restart 后，可用 sudo -n 重试。
	if sudo := u.which("sudo"); sudo != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		out, err := u.run(ctx, u.rootDir, sudo, "-n", "systemctl", "--no-block", "restart", unit)
		cancel()
		if err == nil {
			u.notifyBeforeRestart()
			u.log("%s", "==> 已通过 sudo systemctl 重启 systemd 单元："+unit)
			return true
		}
		reason = tail(out, err)
	} else {
		reason = "未找到 sudo 可执行文件"
	}

	// 所有 systemctl 路径都不可用时退化为进程自重启：这是正常降级，
	// 用普通信息级别记录（非 root 下的 Access denied 不再打 !! 误报）。
	u.log("%s", "==> systemctl 重启不可用（"+reason+"），改用进程自重启：发送 SIGTERM 优雅停机，由 systemd（Restart=always）拉起新二进制")
	if p, perr := os.FindProcess(os.Getpid()); perr == nil {
		if serr := p.Signal(syscall.SIGTERM); serr != nil {
			u.fail("更新失败：发送 SIGTERM 失败：%v", serr)
			return false
		}
	} else {
		u.fail("更新失败：获取自身进程句柄失败：%v", perr)
		return false
	}
	// 信号已发出，进程会被 systemd 拉起：此时才广播重启提示。
	u.notifyBeforeRestart()
	// 优雅停机通常 1–2 秒完成；保留兜底强退，避免信号被忽略时新版本永不上线。
	time.Sleep(20 * time.Second)
	os.Exit(0)
	// 不可达：os.Exit 不会返回。保留 return 只为满足签名，重启成功后进程已经退出。
	return true
}

// markRestartSkipped 把任务收尾为「产物已安装、需手动重启」：phase 落到
// "restart_skipped"（编译与安装确实成功，但新版本尚未生效），并清空 busy，
// 让前端停止等待自动重连、直接展示手动重启提示。
func (u *Updater) markRestartSkipped() {
	u.mu.Lock()
	// 自动重启失败时 restartInstance 已用 fail() 把任务落到 failed，
	// 这里不得再覆盖成 restart_skipped（调用方是「失败就调用本函数」的写法）。
	if u.phase == "failed" {
		u.mu.Unlock()
		return
	}
	u.phase = "restart_skipped"
	u.busy = false
	u.mu.Unlock()
	u.log("%s", "!! 更新失败：新版本已安装，但需要手动重启服务后才会生效（当前未识别到可自动重启的方式）")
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

// prepareSourceRepo 确保实时更新的源码目录是一个可拉取的 git 仓库：目录不是
// 仓库时把源码仓库克隆到目录里（首次部署时目录可能还是空的或不存在）。
//
// 注意：源码目录本身可能是「安装目录 /data/modern-chat-new」这类混合布局（.env
// 在 server/ 下），因此这里只在目录里**缺少 .git 且缺少 server/ 与 web/ 两个
// 源码目录**时才克隆，绝不清空目录——已有的一半布局保持原样，等待栈上构建。
func (u *Updater) prepareSourceRepo() (string, error) {
	srcDir := u.SourceDir()
	if srcDir == "" {
		return "", fmt.Errorf("未配置源码目录")
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		return "", fmt.Errorf("创建源码目录失败：%v", err)
	}
	if dirExists(filepath.Join(srcDir, ".git")) {
		return "", nil
	}
	if dirExists(filepath.Join(srcDir, "server")) && dirExists(filepath.Join(srcDir, "web")) {
		// 源码已在目录里，只是没有 git 元数据（例如手工上传）。把它初始化为跟踪
		// 上游 main 的仓库，之后即可正常 fetch/reset 做增量更新。
		base := u.sourceWorkspaceBase()
		if err := os.MkdirAll(base, 0o755); err != nil {
			return "", fmt.Errorf("创建源码工作区根目录失败：%v", err)
		}
		if err := u.gitInitInto(srcDir); err != nil {
			return "", err
		}
		return "", nil
	}
	// 目录里没有源码：克隆到临时目录再搬到源码目录（保持临时目录可丢弃）。
	base := u.sourceWorkspaceBase()
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", fmt.Errorf("创建源码工作区根目录失败：%v", err)
	}
	work, err := os.MkdirTemp(base, "src-clone-")
	if err != nil {
		return "", fmt.Errorf("创建源码工作区失败：%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	repoURL, err := u.sourceRepoURL()
	if err != nil {
		_ = os.RemoveAll(work)
		return "", err
	}
	u.log("==> 克隆源码仓库到 %s", srcDir)
	cloneInto := filepath.Join(work, "repo")
	out, err := u.run(ctx, work, "env", "GIT_TERMINAL_PROMPT=0", "git", "clone", "--branch", "main", "--depth", "1", repoURL, cloneInto)
	if err != nil {
		_ = os.RemoveAll(work)
		return "", fmt.Errorf("git clone 失败：%s", tail(out, err))
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		_ = os.RemoveAll(work)
		return "", fmt.Errorf("读取源码目录失败：%v", err)
	}
	if len(entries) == 0 {
		if err := os.Remove(srcDir); err != nil {
			_ = os.RemoveAll(work)
			return "", fmt.Errorf("清空源码目录失败：%v", err)
		}
		if err := os.Rename(cloneInto, srcDir); err != nil {
			_ = os.RemoveAll(work)
			return "", fmt.Errorf("放置源码目录失败：%v", err)
		}
	} else {
		// 目录里已有其它文件（.env 等配置）：逐项搬进去，不覆盖已有文件。
		if err := copyDirNoOverwrite(cloneInto, srcDir); err != nil {
			_ = os.RemoveAll(work)
			return "", err
		}
	}
	_ = os.RemoveAll(work)
	return cloneInto, nil
}

// gitInitInto 把已存在的源码目录初始化为跟踪上游的 git 仓库（无 .git 的手工
// 上传布局）。
func (u *Updater) gitInitInto(srcDir string) error {
	u.log("==> 源码目录缺少 .git，初始化为上游仓库的跟踪仓库")
	// git fetch 是网络操作，必须带超时，否则远端不可达时整个更新任务会永久挂起。
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if out, err := u.run(ctx, srcDir, "git", "init", "-b", "main"); err != nil {
		return fmt.Errorf("git init 失败：%s", tail(out, err))
	}
	repoURL, err := u.sourceRepoURL()
	if err != nil {
		return err
	}
	if out, err := u.run(ctx, srcDir, "git", "remote", "add", "origin", repoURL); err != nil {
		return fmt.Errorf("git remote 失败：%s", tail(out, err))
	}
	if out, err := u.run(ctx, srcDir, "git", "fetch", "--depth", "1", "origin", "main"); err != nil {
		return fmt.Errorf("git fetch 失败：%s", tail(out, err))
	}
	if out, err := u.run(ctx, srcDir, "git", "reset", "--mixed", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("git reset 失败：%s", tail(out, err))
	}
	return nil
}

// refreshSourceRepo 把源码目录同步到远端 main 的最新提交（增量拉取）。
// 工作区文件被 reset --hard 覆盖回仓库内容（保留未跟踪文件与 build 产物目录）。
func (u *Updater) refreshSourceRepo(srcDir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	u.log("==> 拉取源码更新（git fetch origin main）")
	out, err := u.run(ctx, srcDir, "env", "GIT_TERMINAL_PROMPT=0", "git", "fetch", "--depth", "1", "origin", "main")
	if err != nil {
		return "", fmt.Errorf("git fetch 失败：%s", tail(out, err))
	}
	if out, err := u.run(ctx, srcDir, "git", "reset", "--hard", "FETCH_HEAD"); err != nil {
		return "", fmt.Errorf("git reset 失败：%s", tail(out, err))
	}
	_ = out
	headRaw, _ := u.gitOutput(srcDir, "rev-parse", "FETCH_HEAD")
	head := strings.TrimSpace(headRaw)
	return head, nil
}

// copyDirNoOverwrite 递归复制目录，目标已存在的文件跳过（保留服务器上的 .env 等）。
func copyDirNoOverwrite(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		sp := filepath.Join(src, e.Name())
		dp := filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := copyDirNoOverwrite(sp, dp); err != nil {
				return err
			}
			continue
		}
		if _, err := os.Stat(dp); err == nil {
			continue
		}
		raw, err := os.ReadFile(sp)
		if err != nil {
			return err
		}
		info, _ := e.Info()
		perm := os.FileMode(0o644)
		if info != nil {
			perm = info.Mode().Perm()
		}
		if err := os.WriteFile(dp, raw, perm); err != nil {
			return err
		}
	}
	return nil
}

// buildSource 在源码目录里按变更范围选择性编译并安装产物，返回新的 HEAD 是否已
// 安装。force 为 true 时忽略变更范围，全部重建（首次部署、一键部署用）。
// 调用方负责 busy/日志阶段；此处不切换 phase，也不重启实例。
func (u *Updater) buildSource(srcRoot string, force bool) (installedBackend bool, err error) {
	root := u.rootDir
	webDir := filepath.Join(root, "web")
	serverDir := filepath.Join(srcRoot, "server")
	webSrcDir := filepath.Join(srcRoot, "web")
	binDir := u.BinaryDir()
	frontDir := u.FrontendDir()
	if binDir == "" {
		binDir = filepath.Join(root, "bin")
	}
	if frontDir == "" {
		frontDir = webDir + string(os.PathSeparator) + "dist"
	}

	workTmp := filepath.Join(u.sourceWorkspaceBase(), "tmp")
	_ = os.MkdirAll(workTmp, 0o755)
	// systemd 服务的 PATH 通常不含 /usr/local/go/bin，直接 exec "go" 会报
	// 「executable file not found in $PATH」。这里把探测到的工具目录补进 PATH。
	// 同时把 Go / npm 的缓存固定到工作区内：服务以 www 身份运行，HOME 可能是
	// nologin 账户下不可写的位置，系统级 npm 缓存目录（如宝塔的
	// /www/server/nodejs/cache）也往往属 root，默认配置会让 npm ci 直接失败。
	cacheBase := filepath.Join(u.sourceWorkspaceBase(), "buildcache")
	_ = os.MkdirAll(cacheBase, 0o755)
	npmCache := filepath.Join(cacheBase, "npm")
	_ = os.MkdirAll(npmCache, 0o755)
	buildEnv := []string{
		"TMPDIR=" + workTmp,
		"GOTMPDIR=" + workTmp,
		"PATH=" + u.buildPath(),
		"GOCACHE=" + filepath.Join(cacheBase, "go-build"),
		"GOMODCACHE=" + filepath.Join(cacheBase, "go-mod"),
		"GOPATH=" + filepath.Join(cacheBase, "gopath"),
		"npm_config_cache=" + npmCache,
		"npm_config_update_notifier=false",
	}

	commit, _ := u.gitOutput(srcRoot, "rev-parse", "HEAD")
	commit = strings.TrimSpace(commit)
	if commit == "" {
		commit = "unknown"
	}
	u.setJobTarget(commit)
	base := u.BuiltSHA()
	if base == "" {
		if d := u.SourceDir(); d != "" {
			if head, _ := u.gitOutput(d, "rev-parse", "HEAD"); strings.TrimSpace(head) != "" {
				base = strings.TrimSpace(head)
			}
		}
	}
	scope := BuildScope{Backend: true, Frontend: true}
	if !force && base != "" && base != commit {
		scope = u.decideBuildScope(srcRoot, base, commit)
	}
	if !scope.Backend && !scope.Frontend {
		u.log("%s", "==> 源码无变更，跳过构建")
		u.markBuiltSHA(commit)
		return false, nil
	}

	commitShort := short(commit)
	u.mu.Lock()
	u.phase = "building"
	u.mu.Unlock()

	if scope.Backend {
		u.log("%s", "==> 编译服务端（受影响的 Go 包）")
		if !dirExists(serverDir) {
			return false, fmt.Errorf("源码目录缺少 server 子目录：%s", srcRoot)
		}
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			return false, fmt.Errorf("创建编译物目录失败：%v", err)
		}
		ver := time.Now().Format("20060102.150405")
		build := fmt.Sprintf(
			`-s -w -X github.com/modern-day-team/modern-chat-new/server/internal/version.Version=%s -X github.com/modern-day-team/modern-chat-new/server/internal/version.Commit=%s -X github.com/modern-day-team/modern-chat-new/server/internal/version.BuildTime=%s`,
			ver, commitShort, time.Now().Format(time.RFC3339),
		)
		outBin := filepath.Join(binDir, ".modernchat-server.new")
		ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Minute)
		out, err := u.runIn(ctx2, serverDir, buildEnv, "go", "build", "-trimpath", "-ldflags", build, "-o", outBin, "./cmd/server")
		cancel2()
		if err != nil {
			return false, fmt.Errorf("go build 失败：%s", tail(out, err))
		}
	}

	if scope.Frontend {
		u.log("%s", "==> 编译前端（Vue 增量构建）")
		if !dirExists(webSrcDir) {
			return false, fmt.Errorf("源码目录缺少 web 子目录：%s", srcRoot)
		}
		ctx3, cancel3 := context.WithTimeout(context.Background(), 10*time.Minute)
		out, err := u.runIn(ctx3, webSrcDir, buildEnv, "npm", "ci", "--no-audit", "--no-fund")
		cancel3()
		if err != nil {
			return false, fmt.Errorf("npm ci 失败：%s", tail(out, err))
		}
		ctx4, cancel4 := context.WithTimeout(context.Background(), 10*time.Minute)
		out, err = u.runIn(ctx4, webSrcDir, buildEnv, "npx", "vite", "build", "--outDir", "dist", "--emptyOutDir")
		cancel4()
		if err != nil {
			return false, fmt.Errorf("vite build 失败：%s", tail(out, err))
		}
		_ = out
		ctx5, cancel5 := context.WithTimeout(context.Background(), 5*time.Minute)
		u.runIn(ctx5, webSrcDir, buildEnv, "node", "scripts/precompress.mjs", "dist")
		cancel5()

		// 把产物准备成 frontDir.new，再与 frontDir 原子交换。
		frontNew := frontDir + ".new"
		_ = os.RemoveAll(frontNew)
		if err := os.MkdirAll(filepath.Dir(frontDir), 0o755); err != nil {
			return false, fmt.Errorf("创建前端目录的父目录失败：%v", err)
		}
		if err := os.Rename(filepath.Join(webSrcDir, "dist"), frontNew); err != nil {
			if err := copyDirNoOverwrite(filepath.Join(webSrcDir, "dist"), frontNew); err != nil {
				return false, fmt.Errorf("搬运前端产物失败：%v", err)
			}
		}
		if err := swapDir(frontDir); err != nil {
			return false, fmt.Errorf("切换前端目录失败：%v", err)
		}
		u.log("==> 前端页面已安装到 %s", frontDir)
	}

	if scope.Backend {
		binNew := filepath.Join(binDir, ".modernchat-server.new")
		binCur := filepath.Join(binDir, "modernchat-server")
		binBak := filepath.Join(binDir, ".modernchat-server.old")
		if !fileExists(binNew) {
			return false, fmt.Errorf("后端产物缺失：%s", binNew)
		}
		hadCur := false
		if fileExists(binCur) {
			if err := os.Rename(binCur, binBak); err != nil {
				return false, fmt.Errorf("备份当前二进制失败：%v", err)
			}
			hadCur = true
		}
		if err := os.Rename(binNew, binCur); err != nil {
			msg := fmt.Sprintf("后端二进制替换失败：%v", err)
			if hadCur {
				if backErr := os.Rename(binBak, binCur); backErr != nil {
					msg += fmt.Sprintf("；且回滚旧二进制失败（%v），旧二进制保留在 %s，请手动改回 %s", backErr, binBak, binCur)
				}
			}
			return false, fmt.Errorf("%s", msg)
		}
		_ = os.Remove(binBak)
		u.log("==> 服务端二进制已安装到 %s", binCur)
	}

	if !scope.Backend && !scope.Frontend {
		// 两侧都没构建（理论上不会走到这里）
	} else {
		u.markBuiltSHA(commit)
	}
	return scope.Backend, nil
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

	srcDir := u.SourceDir()
	if srcDir == "" {
		u.fail("未配置源码目录")
		return
	}

	// 1) 源码更新：每次在一次性工作区重新克隆 main，避免在安装目录的源码仓库里
	//    git fetch/reset 受到目录权限、遗留 .git 或脏工作区影响。
	u.log("%s", "==> 拉取源码更新（git clone main 到临时工作区）")
	u.mu.Lock()
	u.phase = "checking"
	u.mu.Unlock()
	work, err := u.newSourceWorkspace()
	if err != nil {
		u.fail("%v", err)
		return
	}
	defer u.cleanupSourceWorkspace(work)
	srcDir = filepath.Join(work, "src")

	// 2) 安装产物（只在变更范围内构建）。
	backendChanged, err := u.buildSource(srcDir, false)
	if err != nil {
		u.fail("%v", err)
		return
	}

	// 3) 后端变更才重启实例。
	if !backendChanged {
		u.log("%s", "==> 仅前端变更，静态资源已切换，无需重启后端进程")
		return
	}
	u.mu.Lock()
	u.phase = "restarting"
	u.mu.Unlock()
	u.log("%s", "==> 重启实例（优雅停机，客户端自动重连）")
	go func() {
		time.Sleep(1500 * time.Millisecond) // 给 HTTP 响应送达留时间
		if !u.restartInstance() {
			u.markRestartSkipped()
		}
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
	// systemd 单元的 PATH 不含 /usr/local/go/bin，直接 exec.LookPath("go") 会失败，
	// 故先按 which（PATH + 常见安装前缀）解析成绝对路径再执行。
	if !strings.ContainsRune(name, os.PathSeparator) && !strings.Contains(name, "/") {
		if resolved := u.which(name); resolved != "" {
			name = resolved
		}
	}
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
