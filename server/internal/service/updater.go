package service

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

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
