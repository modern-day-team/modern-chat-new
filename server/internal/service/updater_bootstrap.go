package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// 工具链与一键部署（bootstrap）。
//
// 「一键部署」面向从二进制 / 裸机起步的部署：目标源码目录里还没有完整源码时
// 先克隆，缺 Go / Node.js 时用 apt 安装，然后全量编译服务端与前端并安装产物，
// 最后重启实例（若由 systemd 托管）。整个过程复用更新任务日志（beginJob /
// log / finishJob），前端轮询 /admin/update/status 的 phase 与日志即可实时
// 看到进度，结束时展示「安装完成！」。

// StartBootstrap 启动一键部署任务；已有任务在跑时返回 false。
func (u *Updater) StartBootstrap() bool {
	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		return false
	}
	u.busy = true
	u.mode = "source"
	u.phase = "pulling"
	u.errMsg = ""
	u.lines = nil
	u.mu.Unlock()
	u.beginJob("manual", "source")
	go u.runBootstrap()
	return true
}

// runBootstrap 一键部署主流程。
func (u *Updater) runBootstrap() {
	defer u.finishJob()
	deferred := true
	defer func() {
		u.mu.Lock()
		if u.phase != "restarting" && u.phase != "failed" {
			u.phase = "done"
			u.busy = false
		}
		u.mu.Unlock()
	}()
	_ = deferred

	srcDir := u.SourceDir()
	if srcDir == "" {
		u.fail("未配置源码目录")
		return
	}

	// 1) 源码：目录里没有源码时克隆；有源码但缺 .git 时初始化为上游跟踪仓库。
	u.log("==> 准备源码目录：%s", srcDir)
	if _, err := u.prepareSourceRepo(); err != nil {
		u.fail("%v", err)
		return
	}
	if dirExists(filepath.Join(srcDir, ".git")) && u.GitURL() != "" {
		if _, err := u.refreshSourceRepo(srcDir); err != nil {
			u.log("!! 同步远端失败，按本地源码继续：%v", err)
		}
	}

	// 2) 工具链：缺 Go / Node.js 时通过 apt 安装。
	u.mu.Lock()
	u.phase = "preparing"
	u.mu.Unlock()
	if err := u.ensureToolchain(); err != nil {
		u.fail("%v", err)
		return
	}

	// 3) 全量编译并安装产物（首次部署不做增量判断）。
	if _, err := u.buildSource(srcDir, true); err != nil {
		u.fail("%v", err)
		return
	}

	// 4) 重启实例（非 systemd 部署只提示手动重启）。
	u.mu.Lock()
	u.phase = "restarting"
	u.mu.Unlock()
	u.log("%s", "==> 安装完成！重启服务以应用新版本")
	go func() {
		time.Sleep(1500 * time.Millisecond)
		if !u.restartInstance() {
			u.markRestartSkipped()
		}
	}()
}

// ensureToolchain 检查 go / npm（node）是否可用，缺失则 apt 安装。
func (u *Updater) ensureToolchain() error {
	if err := u.ensureGo(); err != nil {
		return err
	}
	return u.ensureNode()
}

// ensureGo 保证 go 可用；缺失时 apt 安装 golang-go。
func (u *Updater) ensureGo() error {
	if p := u.which("go"); p != "" {
		u.log("==> 已检测到 Go：%s", p)
		return nil
	}
	u.log("%s", "==> 未检测到 Go，尝试通过 apt 安装 golang-go")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if err := u.aptRun(ctx, "install", "-y", "golang-go"); err != nil {
		return err
	}
	if p := u.which("go"); p == "" {
		return errTool("安装 Go 失败：apt 安装后仍找不到 go 可执行文件")
	}
	u.log("==> Go 已安装")
	return nil
}

// ensureNode 保证 npm 可用；缺失时 apt 安装 nodejs 与 npm。
func (u *Updater) ensureNode() error {
	if p := u.which("npm"); p != "" {
		u.log("==> 已检测到 Node.js/npm：%s", p)
		return nil
	}
	u.log("%s", "==> 未检测到 Node.js，尝试通过 apt 安装 nodejs 与 npm")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if err := u.aptRun(ctx, "install", "-y", "nodejs", "npm"); err != nil {
		return err
	}
	if p := u.which("npm"); p == "" {
		return errTool("安装 Node.js 失败：apt 安装后仍找不到 npm 可执行文件")
	}
	u.log("==> Node.js 已安装")
	return nil
}

// errTool 统一包装工具链错误。
func errTool(msg string) error { return &toolError{msg: msg} }

type toolError struct{ msg string }

func (e *toolError) Error() string { return e.msg }

// aptRun 执行 apt-get <args>：先尝试免交互直接执行，权限不足时补 sudo -n。
// 每条输出行实时记入任务日志，失败时返回可读错误。
func (u *Updater) aptRun(ctx context.Context, args ...string) error {
	env := append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	name := "apt-get"
	argv := append([]string{"-q", "-y"}, args...)
	if os.Geteuid() != 0 {
		if _, err := exec.LookPath("sudo"); err == nil {
			argv = append([]string{"-n", name}, argv...)
			name = "sudo"
		}
	}
	u.log("$ %s %s", name, strings.Join(argv, " "))
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) != "" {
			u.log("%s", line)
		}
	}
	if err != nil {
		return errTool("apt-get " + strings.Join(args, " ") + " 失败：" + err.Error())
	}
	return nil
}
