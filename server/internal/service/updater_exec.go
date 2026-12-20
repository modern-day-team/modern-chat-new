package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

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
