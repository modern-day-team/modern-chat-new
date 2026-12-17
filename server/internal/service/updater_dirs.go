package service

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// 部署方式常量（前端「版本更新」页展示 + 按方式分流交互）。
const (
	DeploySource = "source" // systemd 部署：可实时拉取源码、构建、重启
	DeployBinary = "binary" // 裸机二进制：只能下载发行包 / 一键部署源码
	DeployDocker = "docker" // 容器内：在线更新一律不可用
	DeployNone   = "none"   // 无法识别
)

// 目录配置持久化（DATA_DIR/logs/update-dirs.json），站长在「实时源码更新」设置窗口里
// 填写的源码/编译物存储目录与前端页面存储目录。环境变量 UPDATE_* 作为初始默认值，
// 面板保存后优先生效。
const updateDirsFile = "update-dirs.json"

// updateDirs 目录配置快照。
type updateDirs struct {
	SourceDir   string `json:"sourceDir"`   // 源码目录：应当是含 .git 的仓库根，构建时在其原地进行
	BinaryDir   string `json:"binaryDir"`   // 编译物目录：编译出的服务端二进制落位处
	FrontendDir string `json:"frontendDir"` // 前端页面持续目录：web/dist 的安装位置
	GitURL      string `json:"gitUrl"`      // 源码仓库地址（空则用官方仓库 https://github.com/<repo>.git）
}

// DirOptions 目录配置的初始值（来自环境变量）。
type DirOptions struct {
	SourceDir   string // UPDATE_SOURCE_DIR
	BinaryDir   string // UPDATE_BINARY_DIR
	FrontendDir string // UPDATE_FRONTEND_DIR
	GitURL      string // UPDATE_GIT_URL
	Unit        string // UPDATE_UNIT 显式指定 systemd 单元名
}

// InitDirs 装配目录配置并探测部署方式。必须在 LoadModePref 之前调用：
// LoadModePref 依赖部署方式判断偏好是否可用。
func (u *Updater) InitDirs(opt DirOptions) {
	u.dirsMu.Lock()
	u.sourceDir = strings.TrimSpace(opt.SourceDir)
	u.binaryDir = strings.TrimSpace(opt.BinaryDir)
	u.frontendDir = strings.TrimSpace(opt.FrontendDir)
	u.gitURL = strings.TrimSpace(opt.GitURL)
	u.unit = strings.TrimSpace(opt.Unit)
	u.dirsMu.Unlock()

	u.loadDirsFile()
	u.detectUnit()
	u.dirsMu.Lock()
	if u.sourceDir == "" {
		u.sourceDir = u.rootDir
	}
	if u.binaryDir == "" && u.rootDir != "" {
		u.binaryDir = filepath.Join(u.rootDir, "bin")
	}
	if u.frontendDir == "" && u.rootDir != "" {
		u.frontendDir = filepath.Join(u.rootDir, "web", "dist")
	}
	sourceDir, binaryDir, frontendDir, gitURL, unit := u.sourceDir, u.binaryDir, u.frontendDir, u.gitURL, u.unit
	u.dirsMu.Unlock()

	slog.Info("web update layout",
		"deploy", u.DeployKind(),
		"unit", unit,
		"source", sourceDir,
		"binary", binaryDir,
		"frontend", frontendDir,
		"git", gitURL,
	)
}

// dirsPath 目录配置持久化路径。
func (u *Updater) dirsPath() string {
	return filepath.Join(u.effectiveLogDir(), updateDirsFile)
}

// loadDirsFile 读取站长保存的目录配置（存在即覆盖环境变量默认值）。
func (u *Updater) loadDirsFile() {
	raw, err := os.ReadFile(u.dirsPath())
	if err != nil {
		return
	}
	var d updateDirs
	if err := json.Unmarshal(raw, &d); err != nil {
		slog.Warn("update dirs file invalid", "err", err.Error())
		return
	}
	u.dirsMu.Lock()
	defer u.dirsMu.Unlock()
	if v := strings.TrimSpace(d.SourceDir); v != "" {
		u.sourceDir = v
	}
	if v := strings.TrimSpace(d.BinaryDir); v != "" {
		u.binaryDir = v
	}
	if v := strings.TrimSpace(d.FrontendDir); v != "" {
		u.frontendDir = v
	}
	if v := strings.TrimSpace(d.GitURL); v != "" {
		u.gitURL = v
	}
}

// SaveDirs 校验并持久化站长填写的目录配置。源码目录需已存在（实时更新是按目录
// 原地构建）；仓库地址只接受 https / 本地 file 路径。
func (u *Updater) SaveDirs(src, bin, front string) error {
	src = strings.TrimSpace(src)
	bin = strings.TrimSpace(bin)
	front = strings.TrimSpace(front)
	if src == "" || bin == "" || front == "" {
		return fmt.Errorf("源码目录、编译物目录与前端页面目录都不能为空")
	}
	if !filepath.IsAbs(src) {
		return fmt.Errorf("源码目录必须使用绝对路径")
	}
	if !filepath.IsAbs(bin) || !filepath.IsAbs(front) {
		return fmt.Errorf("编译物目录与前端页面目录必须使用绝对路径")
	}
	abs := filepath.Clean(src)
	if abs == string(filepath.Separator) || abs == "." {
		return fmt.Errorf("源码目录不合法：%s", abs)
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return fmt.Errorf("源码目录不存在：%s", abs)
	}
	d := updateDirs{
		SourceDir:   abs,
		BinaryDir:   filepath.Clean(bin),
		FrontendDir: filepath.Clean(front),
	}
	u.dirsMu.Lock()
	d.GitURL = u.gitURL
	u.dirsMu.Unlock()

	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	dir := u.effectiveLogDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, updateDirsFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	u.dirsMu.Lock()
	u.sourceDir, u.binaryDir, u.frontendDir = d.SourceDir, d.BinaryDir, d.FrontendDir
	u.dirsMu.Unlock()
	slog.Info("update dirs saved", "source", d.SourceDir, "binary", d.BinaryDir, "frontend", d.FrontendDir)
	return nil
}

// SourceDir 源码目录（实时构建的原地工作区）。
func (u *Updater) SourceDir() string {
	u.dirsMu.RLock()
	defer u.dirsMu.RUnlock()
	return u.sourceDir
}

// BinaryDir 编译物目录。
func (u *Updater) BinaryDir() string {
	u.dirsMu.RLock()
	defer u.dirsMu.RUnlock()
	return u.binaryDir
}

// FrontendDir 前端页面持续目录。
func (u *Updater) FrontendDir() string {
	u.dirsMu.RLock()
	defer u.dirsMu.RUnlock()
	return u.frontendDir
}

// GitURL 配置的源码仓库地址（空表示用官方仓库派生）。
func (u *Updater) GitURL() string {
	u.dirsMu.RLock()
	defer u.dirsMu.RUnlock()
	return u.gitURL
}

// Unit 实际使用的 systemd 单元名（空表示未识别 / 非 systemd）。
func (u *Updater) Unit() string {
	u.dirsMu.RLock()
	defer u.dirsMu.RUnlock()
	return u.unit
}

// unitName systemd 操作使用的单元名：显式配置优先，其次启动参数里的实例后缀，
// 最后用探测到的单元文件。
func (u *Updater) unitName() string {
	u.dirsMu.RLock()
	unit := u.unit
	u.dirsMu.RUnlock()
	if unit != "" {
		return unit
	}
	// 兼容旧的模板单元 modernchat@<port>.service
	if u.port != "" {
		return "modernchat@" + u.port + ".service"
	}
	return ""
}

// detectUnit 探测承载本进程的 systemd 单元。
//
// 旧实现硬编码 modernchat@.service，凡是 install.sh 之外的部署（含非模板单元
// modernchat-new.service）都会被判为「当前部署方式不支持在线更新」。这里改为：
//  1. 扫描 /etc/systemd/system 与 /lib/systemd/system 下的 *.service；
//  2. 读取 ExecStart=，与当前可执行文件绝对路径一致的单元优先；
//  3. 退一步匹配可执行文件名；
//  4. 最后回落到模板单元 modernchat@<port>.service / modernchat.service。
//
// 显式配置了 UPDATE_UNIT 时不做探测。
func (u *Updater) detectUnit() {
	u.dirsMu.Lock()
	explicit := u.unit
	port := u.port
	u.dirsMu.Unlock()
	if explicit != "" {
		return
	}

	self := ""
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			self = resolved
		} else {
			self = exe
		}
	}
	base := filepath.Base(self)

	var exact, byName string
	for _, root := range []string{"/etc/systemd/system", "/lib/systemd/system"} {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".service") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(root, name))
			if err != nil {
				continue
			}
			bin := execStartBinary(string(raw))
			if bin == "" {
				continue
			}
			if self != "" && bin == self {
				exact = name
				break
			}
			if base != "" && filepath.Base(bin) == base && byName == "" {
				byName = name
			}
		}
		if exact != "" {
			break
		}
	}

	unit := exact
	if unit == "" {
		unit = byName
	}
	if unit == "" {
		candidates := []string{}
		if port != "" {
			candidates = append(candidates, "modernchat@"+port+".service")
		}
		candidates = append(candidates, "modernchat@.service", "modernchat.service")
		for _, c := range candidates {
			if _, err := os.Stat(filepath.Join("/etc/systemd/system", c)); err == nil {
				unit = c
				break
			}
		}
	}

	u.dirsMu.Lock()
	u.unit = unit
	u.dirsMu.Unlock()
	if unit == "" {
		slog.Warn("systemd unit not detected", "self", self)
	}
}

// execStartBinary 从单元文件里取 ExecStart 的可执行文件路径（支持 systemd 的
// @ - + ! : 前缀修饰符）。
func execStartBinary(unit string) string {
	for _, line := range strings.Split(unit, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "ExecStart=") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "ExecStart="))
		if len(fields) == 0 {
			continue
		}
		return strings.TrimLeft(fields[0], "@-+!:")
	}
	return ""
}

// DeployKind 部署方式：source / binary / docker / none。
//
//   - docker：容器环境（/.dockerenv 或 /run/.containerenv），在线更新一律不可用；
//   - source：systemd 管理的部署，可实时拉取源码后原地构建；
//   - binary：能跑但不在 systemd 下（裸机 / nohup），只能下载发行包或一键部署；
func (u *Updater) DeployKind() string {
	if inContainer() {
		return DeployDocker
	}
	if u.systemdOK() {
		return DeploySource
	}
	return DeployBinary
}

// inContainer 是否运行在容器里。
func inContainer() bool {
	for _, p := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	raw, err := os.ReadFile("/proc/1/cgroup")
	if err == nil {
		s := string(raw)
		if strings.Contains(s, "docker") || strings.Contains(s, "kubepods") || strings.Contains(s, "containerd") {
			return true
		}
	}
	return false
}

// sourceRepoURL 实时更新的源码仓库地址：显式配置优先，否则用官方仓库。
// 返回值经过 gitURLAllowed 校验，拒绝把不支持的协议（如 http 外网、ext::）
// 带进 git 参数，避免 SSRF 与命令注入。
func (u *Updater) sourceRepoURL() (string, error) {
	raw := strings.TrimSpace(u.GitURL())
	if raw == "" {
		raw = "https://github.com/" + u.repo + ".git"
	}
	if err := gitURLAllowed(raw); err != nil {
		return "", err
	}
	return raw, nil
}

// gitURLAllowed 校验仓库地址可用：https / http（仅本机回环）/ ssh / 本地路径。
func gitURLAllowed(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "file://") {
		return nil
	}
	if !strings.Contains(raw, "://") && strings.Contains(raw, "@") {
		return nil // scp 形态：git@host:owner/repo.git
	}
	if !strings.Contains(raw, "://") && !strings.Contains(raw, ":") {
		return nil // 相对路径
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return err
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https", "ssh", "git":
		return nil
	case "http":
		switch parsed.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return nil
		}
		return fmt.Errorf("源码仓库地址必须是 https：%s", raw)
	}
	return fmt.Errorf("源码仓库地址协议不支持：%s", raw)
}

// SourceHead 源码目录当前的 git HEAD（不超过 40 字符），失败返回空。
func (u *Updater) SourceHead() string {
	dir := u.SourceDir()
	if dir == "" {
		return ""
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return ""
	}
	if sha, _ := u.gitOutput(dir, "rev-parse", "HEAD"); strings.TrimSpace(sha) != "" {
		return strings.TrimSpace(sha)
	}
	return ""
}

// which 在 PATH 与常见安装位置里查找可执行文件，找不到返回空串。
//
// systemd 服务的 PATH 往往不含 /usr/local/go/bin，直接 exec.LookPath 会误判
// 「未安装 Go」，故补一份常见前缀。
func (u *Updater) which(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range []string{
		"/usr/local/go/bin",
		"/usr/local/bin",
		"/usr/bin",
		"/bin",
		"/usr/local/node/bin",
		"/opt/node/bin",
	} {
		p := filepath.Join(dir, name)
		if fileExists(p) {
			return p
		}
	}
	return ""
}

// buildPath 返回供构建子进程使用的 PATH：父进程 PATH 之后补上工具链常见目录。
// systemd 单元的 PATH 通常只有 /usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin，
// 而 Go 常装在 /usr/local/go/bin，Node 也可能在 /usr/local/node/bin。
func (u *Updater) buildPath() string {
	parts := []string{os.Getenv("PATH")}
	for _, dir := range []string{
		"/usr/local/go/bin",
		"/usr/local/node/bin",
		"/opt/node/bin",
		"/usr/local/bin",
		"/usr/bin",
		"/bin",
	} {
		if fileExists(dir) {
			parts = append(parts, dir)
		}
	}
	out := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if out == "" {
			out = p
			continue
		}
		out += string(os.PathListSeparator) + p
	}
	return out
}

// UpdateSettingsView 目录与部署方式快照（前端设置窗口回填用）。
type UpdateSettingsView struct {
	Deploy      string    `json:"deploy"`
	Unit        string    `json:"unit"`
	SourceDir   string    `json:"sourceDir"`
	BinaryDir   string    `json:"binaryDir"`
	FrontendDir string    `json:"frontendDir"`
	GitURL      string    `json:"gitUrl"`
	SourceReady bool      `json:"sourceReady"` // 源码目录已是 git 仓库
	BinaryReady bool      `json:"binaryReady"` // 编译物目录已有可执行文件
	GoAvailable bool      `json:"goAvailable"`
	NodeReady   bool      `json:"nodeReady"`
	SavedAt     time.Time `json:"savedAt,omitempty"`
}

// Settings 返回目录/部署方式快照。
func (u *Updater) Settings() UpdateSettingsView {
	src, bin, front := u.SourceDir(), u.BinaryDir(), u.FrontendDir()
	view := UpdateSettingsView{
		Deploy:      u.DeployKind(),
		Unit:        u.Unit(),
		SourceDir:   src,
		BinaryDir:   bin,
		FrontendDir: front,
		GitURL:      u.GitURL(),
		SourceReady: src != "" && dirExists(filepath.Join(src, ".git")),
		BinaryReady: bin != "" && fileExists(filepath.Join(bin, "modernchat-server")),
		GoAvailable: u.which("go") != "",
		NodeReady:   u.which("npm") != "",
	}
	if st, err := os.Stat(u.dirsPath()); err == nil {
		view.SavedAt = st.ModTime()
	}
	return view
}
