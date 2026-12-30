package service

import (
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// 部署方式常量（前端「版本更新」页展示 + 按方式分流交互）。
const (
	DeploySource = "source" // systemd 托管部署：可在线更新并自动重启
	DeployBinary = "binary" // 裸机二进制：仅展示，不支持自动重启
	DeployDocker = "docker" // 容器内：在线更新一律不可用
	DeployNone   = "none"   // 无法识别
)

// 目录配置持久化（DATA_DIR/logs/update-dirs.json），站长在后台保存的编译物
// 存储目录与前端页面存储目录。环境变量 UPDATE_* 作为初始默认值，面板保存后优先生效。
const updateDirsFile = "update-dirs.json"

// updateDirs 目录配置快照。
type updateDirs struct {
	BinaryDir   string `json:"binaryDir"`   // 编译物目录：发行包替换服务端二进制的落位处
	FrontendDir string `json:"frontendDir"` // 前端页面持续目录：web/dist 的安装位置
}

// DirOptions 目录配置的初始值（来自环境变量）。
type DirOptions struct {
	BinaryDir   string // UPDATE_BINARY_DIR
	FrontendDir string // UPDATE_FRONTEND_DIR
	Unit        string // UPDATE_UNIT 显式指定 systemd 单元名
}

// InitDirs 装配目录配置并探测部署方式。必须在 LoadChannelPref 之前调用。
func (u *Updater) InitDirs(opt DirOptions) {
	u.dirsMu.Lock()
	u.binaryDir = strings.TrimSpace(opt.BinaryDir)
	u.frontendDir = strings.TrimSpace(opt.FrontendDir)
	u.unit = strings.TrimSpace(opt.Unit)
	u.dirsMu.Unlock()

	u.loadDirsFile()
	u.detectUnit()
	u.dirsMu.Lock()
	if u.binaryDir == "" && u.rootDir != "" {
		u.binaryDir = filepath.Join(u.rootDir, "bin")
	}
	if u.frontendDir == "" && u.rootDir != "" {
		u.frontendDir = filepath.Join(u.rootDir, "web", "dist")
	}
	binaryDir, frontendDir, unit := u.binaryDir, u.frontendDir, u.unit
	u.dirsMu.Unlock()

	slog.Info("web update layout",
		"deploy", u.DeployKind(),
		"unit", unit,
		"binary", binaryDir,
		"frontend", frontendDir,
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
	if v := strings.TrimSpace(d.BinaryDir); v != "" {
		u.binaryDir = v
	}
	if v := strings.TrimSpace(d.FrontendDir); v != "" {
		u.frontendDir = v
	}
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

// DeployKind 部署方式：source（systemd 托管）/ binary / docker / none。
//
//   - docker：容器环境（/.dockerenv 或 /run/.containerenv），在线更新一律不可用；
//   - source：systemd 管理的部署，可在线更新并自动重启；
//   - binary：能跑但不在 systemd 下（裸机 / nohup），不支持自动重启；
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

// which 在 PATH 与常见安装位置里查找可执行文件，找不到返回空串。
func (u *Updater) which(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range []string{
		"/usr/local/bin",
		"/usr/bin",
		"/bin",
	} {
		p := filepath.Join(dir, name)
		if fileExists(p) {
			return p
		}
	}
	return ""
}

// UpdateSettingsView 目录与部署方式快照。
type UpdateSettingsView struct {
	Deploy      string    `json:"deploy"`
	Unit        string    `json:"unit"`
	BinaryDir   string    `json:"binaryDir"`
	FrontendDir string    `json:"frontendDir"`
	BinaryReady bool      `json:"binaryReady"` // 编译物目录已有可执行文件
	SavedAt     time.Time `json:"savedAt,omitempty"`
}

// Settings 返回目录/部署方式快照。
func (u *Updater) Settings() UpdateSettingsView {
	bin, front := u.BinaryDir(), u.FrontendDir()
	view := UpdateSettingsView{
		Deploy:      u.DeployKind(),
		Unit:        u.Unit(),
		BinaryDir:   bin,
		FrontendDir: front,
		BinaryReady: bin != "" && fileExists(filepath.Join(bin, "modernchat-server")),
	}
	if st, err := os.Stat(u.dirsPath()); err == nil {
		view.SavedAt = st.ModTime()
	}
	return view
}
