package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 实时源码编译更新（SourceWatch）。
//
// 与 AutoScheduler 的分工：
//   - AutoScheduler 面向发行版 tag，源码部署显式不自动更新；
//   - SourceWatcher 面向源码部署，轮询 GitHub main 分支 commit，发现新提交后
//     触发既有 Updater 的源码更新链路（git pull → go build → vite build →
//     原子替换 → systemd 重启）。
//
// 安全边界（默认关闭）：
//   - 默认不启用；启用必须由站长在后台输入当前登录密码（handler 校验），
//     开关落盘到 DATA_DIR/logs/update-watch.enabled，重启后保持；
//   - 只接受固定仓库 main 分支；触发的是既有 Updater.Start，不新写更新链路；
//   - 更新进行中（busy）跳过本轮，不排队；同一 commit 不重复触发。

// DefaultSourceRepo 实时源码更新的轮询仓库（main 分支）。
const DefaultSourceRepo = "modern-day-team/modern-chat-new"

const watchEnabledFile = "update-watch.enabled"

// SourceWatchState 实时源码更新运行态（并入 /api/admin/update/status）。
type SourceWatchState struct {
	Enabled      bool   `json:"enabled"`
	Available    bool   `json:"available"`
	HostScoped   bool   `json:"hostScoped"` // 本机专属（SOURCE_WATCH_DEFAULT_ON）：其余机器前端不显示该区块
	IntervalSec  int    `json:"intervalSec"`
	LastCheck    string `json:"lastCheck,omitempty"`
	NextCheck    string `json:"nextCheck,omitempty"`
	LocalSHA     string `json:"localSha,omitempty"`
	RemoteSHA    string `json:"remoteSha,omitempty"`
	UpToDate     bool   `json:"upToDate"`
	Result       string `json:"result,omitempty"` // idle / up_to_date / triggered / trigger_failed / check_failed / skipped
	LastError    string `json:"lastError,omitempty"`
	SkipReason   string `json:"skipReason,omitempty"`
	TriggeredSHA string `json:"triggeredSha,omitempty"`
}

// SourceWatcher 定时检查远端 main 分支并触发源码更新。
// fetch/localSHA/start 可注入，便于单测驱动核心判定（不依赖网络与 git）。
type SourceWatcher struct {
	updater         *Updater
	interval        time.Duration
	repo            string
	token           string
	remoteMessage   string
	remoteMessageMu sync.Mutex
	logDir          string
	client          *http.Client

	fetch    func(ctx context.Context) (string, error)
	localSHA func() (string, error)
	start    func() bool

	mu      sync.Mutex
	state   SourceWatchState
	enabled bool
	cancel  context.CancelFunc
}

// NewSourceWatcher 构造轮询器。interval <= 0 时回退 2 分钟。
func NewSourceWatcher(u *Updater, interval time.Duration, logDir string) *SourceWatcher {
	if interval <= 0 {
		interval = 2 * time.Minute
	}
	if interval < 30*time.Second {
		interval = 30 * time.Second
	}
	logDir = strings.TrimSpace(logDir)
	if logDir == "" && u != nil {
		logDir = u.effectiveLogDir()
	}
	s := &SourceWatcher{
		updater:  u,
		interval: interval,
		repo:     DefaultSourceRepo,
		logDir:   logDir,
		client:   &http.Client{Timeout: 20 * time.Second},
	}
	if u != nil {
		s.token = u.token
		s.fetch = s.fetchRemoteSHA
		s.localSHA = s.localHeadSHA
		s.start = func() bool { return u.StartAuto("source") }
	}
	s.state = SourceWatchState{
		IntervalSec: int(interval / time.Second),
		Result:      "idle",
	}
	s.enabled = s.readEnabled()
	s.state.Enabled = s.enabled
	return s
}

// SetHostScoped 标记本机专属部署（SOURCE_WATCH_DEFAULT_ON=1）。
//
// 语义：只有该机器在后台显示「实时源码编译更新」区块；首次启动自动写入
// 已启用（落盘 update-watch.enabled=1），之后站长手动关闭仍然尊重落盘状态
// ——「默认开启」只作用于开关文件尚不存在的首次启动。
func (s *SourceWatcher) SetHostScoped(on bool) {
	if !on {
		return
	}
	s.mu.Lock()
	s.state.HostScoped = true
	enabled := s.enabled
	path := s.enabledPath()
	s.mu.Unlock()

	if !enabled {
		if _, err := os.Stat(path); err != nil {
			s.SetEnabled(true)
			slog.Info("source watch enabled by host default", "path", path)
		}
	}
}

// SetRepo 覆盖轮询仓库（保持 owner/repo 形态由 resolveRepo 校验）。
func (s *SourceWatcher) SetRepo(repo string) {
	if r := resolveRepo(repo); r != "" {
		s.mu.Lock()
		s.repo = r
		s.mu.Unlock()
	}
}

// Start 启动轮询。只有 git clone 部署（仓库根有 .git）才可用；与站长选择的
// 「更新方式」无关——选了二进制更新时，实时源码更新仍可独立开启。
func (s *SourceWatcher) Start() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return true
	}
	if s.updater == nil {
		s.state.Available = false
		s.state.SkipReason = "更新功能未装配（WEB_UPDATE=false）"
		return false
	}
	if !s.updater.ModeAvailable("source") {
		s.state.Available = false
		s.state.SkipReason = "当前部署不具备源码构建条件（需要源码目录或源码仓库地址）"
		return false
	}
	// 源码目录还不是 git 仓库时也可用：首次启用会用「一键部署」把源码拉到
	// 配置的源码目录（见 updater_bootstrap.go），拉到后即可增量更新。
	if _, err := os.Stat(filepath.Join(s.updater.SourceDir(), ".git")); err != nil && s.updater.GitURL() == "" {
		s.state.Available = false
		s.state.SkipReason = "源码目录缺少 .git 且未配置源码仓库地址，实时源码更新不可用"
		return false
	}
	s.state.Available = true
	s.state.SkipReason = ""
	s.state.Enabled = s.enabled
	s.state.NextCheck = rfc3339(time.Now().Add(s.interval))
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	go s.loop(ctx)
	slog.Info("source watch started",
		"enabled", s.enabled, "intervalSec", int(s.interval/time.Second), "repo", s.repo)
	return true
}

// Stop 停止轮询。
func (s *SourceWatcher) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Enabled 当前是否已授权启用。
func (s *SourceWatcher) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

// SetEnabled 由 handler 在密码校验成功后调用；开关落盘，重启保持。
func (s *SourceWatcher) SetEnabled(on bool) {
	s.mu.Lock()
	s.enabled = on
	s.state.Enabled = on
	if on {
		s.state.SkipReason = ""
	} else {
		s.state.Result = "skipped"
		s.state.SkipReason = "实时源码更新已关闭"
	}
	s.mu.Unlock()
	s.writeEnabled(on)
}

// State 返回状态快照。
func (s *SourceWatcher) State() SourceWatchState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *SourceWatcher) setState(mut func(*SourceWatchState)) {
	s.mu.Lock()
	mut(&s.state)
	s.mu.Unlock()
}

// loop 启动即检查一次，之后按 interval 轮询。
func (s *SourceWatcher) loop(ctx context.Context) {
	s.tickContext(ctx)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tickContext(ctx)
		}
	}
}

// tick 单次检查（测试入口）。
func (s *SourceWatcher) tick() { s.tickContext(context.Background()) }

func (s *SourceWatcher) tickContext(ctx context.Context) {
	next := rfc3339(time.Now().Add(s.interval))
	s.mu.Lock()
	s.state.NextCheck = next
	enabled := s.enabled
	updater := s.updater
	s.mu.Unlock()

	if !enabled {
		s.setState(func(st *SourceWatchState) {
			st.Result = "skipped"
			st.SkipReason = "实时源码更新未启用（默认关闭）"
		})
		return
	}
	if updater == nil {
		s.setState(func(st *SourceWatchState) {
			st.Result = "check_failed"
			st.LastError = "更新器未装配"
		})
		return
	}
	if updater.Busy() {
		s.setState(func(st *SourceWatchState) {
			st.Result = "skipped"
			st.SkipReason = "更新任务进行中，本轮跳过"
		})
		return
	}

	remote, err := s.fetch(ctx)
	if err != nil {
		s.setState(func(st *SourceWatchState) {
			st.LastCheck = rfc3339(time.Now())
			st.Result = "check_failed"
			st.LastError = err.Error()
			st.UpToDate = false
		})
		slog.Warn("source watch check failed", "err", err.Error())
		return
	}
	local, err := s.localSHA()
	if err != nil {
		s.setState(func(st *SourceWatchState) {
			st.LastCheck = rfc3339(time.Now())
			st.Result = "check_failed"
			st.LastError = err.Error()
		})
		return
	}
	remote = strings.TrimSpace(remote)
	local = strings.TrimSpace(local)
	s.setState(func(st *SourceWatchState) {
		st.LastCheck = rfc3339(time.Now())
		st.LocalSHA = short(local)
		st.RemoteSHA = short(remote)
		st.LastError = ""
	})

	if remote == local {
		s.setState(func(st *SourceWatchState) {
			st.Result = "up_to_date"
			st.UpToDate = true
			st.SkipReason = ""
		})
		return
	}

	s.mu.Lock()
	already := s.state.TriggeredSHA == remote
	s.mu.Unlock()
	if already {
		s.setState(func(st *SourceWatchState) {
			st.Result = "skipped"
			st.SkipReason = "该提交已触发过更新，等待其完成"
			st.UpToDate = false
		})
		return
	}

	if s.start == nil || !s.start() {
		s.setState(func(st *SourceWatchState) {
			st.Result = "trigger_failed"
			st.LastError = "更新任务繁忙或部署已不可用，未能触发"
			st.UpToDate = false
		})
		return
	}
	s.setState(func(st *SourceWatchState) {
		st.Result = "triggered"
		st.TriggeredSHA = remote
		st.UpToDate = false
		st.SkipReason = ""
	})
	slog.Info("source watch triggered update", "local", short(local), "remote", short(remote))
}

// fetchRemoteSHA 查询 GitHub main 分支最新 commit（per_page=1）。
func (s *SourceWatcher) fetchRemoteSHA(ctx context.Context) (string, error) {
	s.remoteMessageMu.Lock()
	s.remoteMessage = ""
	s.remoteMessageMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	url := fmt.Sprintf("https://api.github.com/repos/%s/commits?sha=main&per_page=1", s.repo)
	var req *http.Request
	var err error
	if s.updater != nil {
		req, err = s.updater.newGitHubReq(ctx, url)
	} else {
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err == nil {
			req.Header.Set("Accept", githubAPIAccept)
			req.Header.Set("X-GitHub-Api-Version", githubAPIVersion)
			if s.token != "" {
				req.Header.Set("Authorization", "Bearer "+s.token)
			}
		}
	}
	if err != nil {
		return "", err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("查询 GitHub 失败：%w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		return "", fmt.Errorf("查询 GitHub 失败：HTTP 403（API 限流，可配置 GITHUB_TOKEN）")
	case http.StatusNotFound:
		return "", fmt.Errorf("查询 GitHub 失败：HTTP 404（仓库 %s 或 main 分支不存在）", s.repo)
	default:
		return "", fmt.Errorf("查询 GitHub 失败：HTTP %d", resp.StatusCode)
	}
	var commits []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&commits); err != nil {
		return "", fmt.Errorf("解析 GitHub 响应失败：%w", err)
	}
	if len(commits) == 0 || strings.TrimSpace(commits[0].SHA) == "" {
		return "", fmt.Errorf("GitHub 未返回 main 分支提交")
	}
	s.remoteMessageMu.Lock()
	s.remoteMessage = strings.TrimSpace(commits[0].Commit.Message)
	s.remoteMessageMu.Unlock()
	return strings.TrimSpace(commits[0].SHA), nil
}

// localHeadSHA 读取本地版本 commit。
//
// 源码更新改为在一次性工作区克隆编译后即删除，安装目录不再 git pull、HEAD 不再
// 反映线上版本，因此优先读「已构建 commit」记录；没有记录时才回退安装目录的
// git HEAD（例如首次部署、尚未走过源码更新的老环境）。
func (s *SourceWatcher) localHeadSHA() (string, error) {
	if s.updater == nil {
		return "", fmt.Errorf("更新器未装配")
	}
	if sha := s.updater.BuiltSHA(); sha != "" {
		return sha, nil
	}
	out, err := s.updater.gitOutput(s.updater.SourceDir(), "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("读取本地 commit 失败：%w", err)
	}
	return strings.TrimSpace(out), nil
}

func (s *SourceWatcher) enabledPath() string {
	dir := strings.TrimSpace(s.logDir)
	if dir == "" && s.updater != nil {
		dir = s.updater.effectiveLogDir()
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, watchEnabledFile)
}

func (s *SourceWatcher) readEnabled() bool {
	p := s.enabledPath()
	if p == "" {
		return false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(string(data)))
	return v == "1" || v == "true" || v == "on"
}

func (s *SourceWatcher) writeEnabled(on bool) {
	p := s.enabledPath()
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	val := "0"
	if on {
		val = "1"
	}
	_ = os.WriteFile(p, []byte(val+"\n"), 0o644)
}

func (s *SourceWatcher) RemoteMessage() string {
	s.remoteMessageMu.Lock()
	defer s.remoteMessageMu.Unlock()
	return s.remoteMessage
}
