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

// Updater 站长后台的图形化更新（web update）。
//
// 统一从 GitHub Release 拉取预编译发行包：查询目标 Release → 下载 → sha256
// 校验 → 原子替换产物 → 重启，服务器无需 Go / Node / git。支持两个更新通道：
//
//   - 稳定版（stable）：GitHub 最新正式 Release（/releases/latest）；
//   - 尝鲜版（beta）：GitHub 预发行版（Prerelease，vX.Y.Z-pre.NNN），
//     在正式版与预发行版中取版本号最新者。
//
// 安全边界（设计文档原稿反对应用内升级，用户明确要求提供；此实现收敛风险面）：
//   - 仅站长可触发（router 的 Admin 中间件），操作写审计；
//   - 命令/URL 全部固定（发行版模式只请求配置好或派生的 API 与下载前缀，
//     版本号来自 Release 服务端返回），无用户输入注入面；
//   - 仅支持 install.sh 的 systemd 模板单元部署（进程内检测），Docker / 裸机
//     直接返回"不可用"，避免在容器里半更新；
//   - WEB_UPDATE=false 可整体关闭。
type Updater struct {
	rootDir string // 仓库根 / 安装目录（server 的父目录）
	port    string // 当前实例端口（systemd 单元名 modernchat@<port>）

	releaseAPI     string // releases/latest API（稳定版）
	releaseListAPI string // releases?per_page=… API（尝鲜版候选列表）
	releaseDL      string // 下载前缀（…/releases/download）
	repo           string // Release 托管仓库（owner/repo），展示用
	token          string // GITHUB_TOKEN（可选，防匿名 API 限流；不落日志）
	explicit       bool   // RELEASE_API_URL / RELEASE_DL_URL 是否显式配置（区别于兜底派生）

	mu     sync.Mutex
	busy   bool
	phase  string // idle / checking / downloading / swapping / restarting / done / failed
	lines  []string
	errMsg string

	// channelPref 站长选择的更新通道（stable | beta），持久化到
	// DATA_DIR/logs/update-channel。
	channelPref string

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
	binaryDir   string // 编译物目录（默认 rootDir/bin）
	frontendDir string // 前端页面持续目录（默认 rootDir/web/dist）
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

// 更新通道取值。
const (
	ChannelStable = "stable" // 稳定版：最新正式 Release
	ChannelBeta   = "beta"   // 尝鲜版：预发行版（Prerelease）
)

const (
	maxLogLines = 600
	// updateChannelFile 更新通道偏好文件名（落在 DATA_DIR/logs）。
	updateChannelFile = "update-channel"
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

// deriveReleaseListURL 由托管仓库派生 Release 列表 API（尝鲜版候选集）。
func deriveReleaseListURL(repo string) string {
	return "https://api.github.com/repos/" + repo + "/releases?per_page=100"
}

// listURLFromLatestAPI 从显式 releases/latest API 推导列表 API；形态不匹配时返回空。
func listURLFromLatestAPI(api string) string {
	if strings.HasSuffix(api, "/releases/latest") {
		return strings.TrimSuffix(api, "/latest") + "?per_page=100"
	}
	return ""
}

// NewUpdater rootDir 为安装目录。src 为发行版更新源：API+DL 都配置时按显式地址
// 更新；否则按 Repo（或默认官方仓库）派生。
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
	if u.explicit {
		u.releaseListAPI = listURLFromLatestAPI(u.releaseAPI)
	}
	if !u.explicit || u.releaseListAPI == "" {
		// 只配了一半、地址不合法、或无法从显式 API 推导列表：
		// 稳定版走仓库派生，列表兜底也按仓库派生（避免「新 API + 旧 DL」拼错）。
		if !u.explicit {
			u.releaseAPI, u.releaseDL = deriveReleaseURLs(u.repo)
		}
		u.releaseListAPI = deriveReleaseListURL(u.repo)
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
	Channel   string    `json:"channel"`        // stable | beta
	Repo      string    `json:"repo,omitempty"` // Release 托管仓库
	Progress  Progress  `json:"progress"`
}

// Progress 下载/解压进度快照。
type Progress struct {
	Percent float64 `json:"percent"`
	Phase   string  `json:"phase"`
	Bytes   int64   `json:"bytes"`
	Total   int64   `json:"total"`
}

// systemdOK 本进程是否由 systemd 托管（在线更新的自重启与重启后拉起都依赖它）。
func (u *Updater) systemdOK() bool {
	if u.Unit() == "" {
		return false
	}
	_, err := os.Stat("/run/systemd/system")
	return err == nil
}

// releaseCapable 部署是否具备发行版更新的产物条件：编译物目录里有 modernchat-server。
func (u *Updater) releaseCapable() bool {
	bin := u.BinaryDir()
	if bin == "" {
		return false
	}
	return fileExists(filepath.Join(bin, "modernchat-server"))
}

// rootDirOK 是否支持图形化更新：systemd 部署 + 发行版产物存在。
func (u *Updater) rootDirOK() bool {
	return u.systemdOK() && u.releaseCapable()
}

// Available 是否支持图形化更新。
//
// 只有容器内一律不可用；具体检查/更新时再要求 systemd 与发行版产物。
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

// Repo Release 托管仓库（owner/repo；实际更新源）。
func (u *Updater) Repo() string { return u.repo }

// Channel 当前生效的更新通道（stable | beta）。
func (u *Updater) Channel() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.channelPref == ChannelBeta {
		return ChannelBeta
	}
	return ChannelStable
}

// ChannelLabel 更新通道的中文名（错误信息 / 审计 / 日志用）。
func ChannelLabel(channel string) string {
	switch channel {
	case ChannelBeta:
		return "尝鲜版（预发行版）"
	case ChannelStable:
		return "稳定版"
	}
	return channel
}

// SetChannel 保存站长选择的更新通道（持久化到 DATA_DIR/logs/update-channel）。
func (u *Updater) SetChannel(channel string) error {
	channel = strings.ToLower(strings.TrimSpace(channel))
	if channel != ChannelStable && channel != ChannelBeta {
		return fmt.Errorf("更新通道只能是 stable（稳定版）或 beta（尝鲜版）")
	}
	u.mu.Lock()
	u.channelPref = channel
	u.mu.Unlock()
	return u.writeChannelPref(channel)
}

// channelPrefPath 偏好文件路径；无日志目录时返回空（无法持久化）。
func (u *Updater) channelPrefPath() string {
	dir := u.effectiveLogDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, updateChannelFile)
}

// writeChannelPref 原子写偏好文件（临时文件 + rename）。
func (u *Updater) writeChannelPref(channel string) error {
	p := u.channelPrefPath()
	if p == "" {
		return nil // 无持久化目录：内存生效即可，不阻断使用
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(channel+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// LoadChannelPref 读取偏好文件；缺失 / 非法时保持稳定版。
// 必须在 SetLogDir 之后调用，否则读不到 DATA_DIR/logs/update-channel。
func (u *Updater) LoadChannelPref() {
	p := u.channelPrefPath()
	if p == "" {
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	v := strings.ToLower(strings.TrimSpace(string(data)))
	if v != ChannelStable && v != ChannelBeta {
		return
	}
	u.mu.Lock()
	u.channelPref = v
	u.mu.Unlock()
}

// Status 当前状态快照。
func (u *Updater) Status() StatusView {
	channel := u.Channel()
	u.mu.Lock()
	defer u.mu.Unlock()
	progress := Progress{Phase: u.phase}
	if u.phase == "downloading" && u.downloadTotal > 0 {
		progress.Percent = float64(u.downloadBytes) / float64(u.downloadTotal) * 100
		progress.Bytes = u.downloadBytes
		progress.Total = u.downloadTotal
	}
	return StatusView{
		Available: u.rootDirOK(),
		Busy:      u.busy,
		Phase:     u.phase,
		Log:       u.LogWindow(0, defaultLogLimit),
		Error:     u.errMsg,
		Version:   version.Current().Version,
		Commit:    version.Current().Commit,
		Channel:   channel,
		Repo:      u.repo,
		Progress:  progress,
	}
}

// compareVersion 比较两个语义版本号（忽略 v/V 前缀与 -beta 等后缀）。
// 返回值：a>b 为 1，a<b 为 -1，相等为 0。
func compareVersion(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	return compareIntParts(pa, pb)
}

func compareIntParts(pa, pb []int) int {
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

// parseReleaseTag 拆分发布 tag：主体数字段 + 预发行标识（- 后的点分标识）。
func parseReleaseTag(tag string) (core []int, pre []string, hasPre bool) {
	s := strings.TrimSpace(tag)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if i := strings.Index(s, "+"); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, "-"); i >= 0 {
		if raw := s[i+1:]; raw != "" {
			hasPre = true
			pre = strings.Split(raw, ".")
		}
		s = s[:i]
	}
	return versionParts(s), pre, hasPre
}

// compareReleaseVersion 按本项目发布口径比较版本：
//   - 主体数字段优先（按数值）；
//   - 主体相同时，预发行版视为正式版之后的构建（预发行版 > 正式版）：
//     预发行版编号 vX.Y.Z-pre.000 由合并进 main 的提交自动递增，代表本轮
//     正式版之后的新改动；
//   - 两个预发行版之间按标识逐段比较（纯数字按数值，否则按字典序）。
//
// 返回值：a>b 为 1，a<b 为 -1，相等为 0。
func compareReleaseVersion(a, b string) int {
	ca, pa, ha := parseReleaseTag(a)
	cb, pb, hb := parseReleaseTag(b)
	if c := compareIntParts(ca, cb); c != 0 {
		return c
	}
	switch {
	case !ha && !hb:
		return 0
	case ha && !hb:
		return 1
	case !ha && hb:
		return -1
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		if i >= len(pa) {
			return -1
		}
		if i >= len(pb) {
			return 1
		}
		if c := comparePreIdent(pa[i], pb[i]); c != 0 {
			return c
		}
	}
	return 0
}

func comparePreIdent(a, b string) int {
	na, ea := strconv.Atoi(a)
	nb, eb := strconv.Atoi(b)
	switch {
	case ea == nil && eb == nil:
		if na < nb {
			return -1
		}
		if na > nb {
			return 1
		}
		return 0
	case ea == nil && eb != nil:
		return -1
	case ea != nil && eb == nil:
		return 1
	}
	return strings.Compare(a, b)
}

// isNewerRelease 判断目标版本是否应被安装：
//   - 默认按 compareReleaseVersion 判断（尝鲜版同主体预发行版更新于正式版）；
//   - 稳定版通道下，若本地是预发行版而远端是同主体正式版，视为可回到稳定版。
func isNewerRelease(channel, remote, local string) bool {
	if compareReleaseVersion(remote, local) > 0 {
		return true
	}
	if channel != ChannelStable {
		return false
	}
	cr, _, hr := parseReleaseTag(remote)
	cl, _, hl := parseReleaseTag(local)
	return !hr && hl && compareIntParts(cr, cl) == 0
}

// pickLatestRelease 从候选 Release 中选出版本号最高者（忽略 draft / 非法 tag）。
func pickLatestRelease(list []releaseInfo) (releaseInfo, bool) {
	var best releaseInfo
	found := false
	for _, r := range list {
		if r.Draft || strings.TrimSpace(r.TagName) == "" {
			continue
		}
		if !looksLikeVersion(r.TagName) {
			continue
		}
		if !found || compareReleaseVersion(r.TagName, best.TagName) > 0 {
			best = r
			found = true
		}
	}
	return best, found
}
