package service

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"syscall"
	"time"
)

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

// joinReason 拼接两个失败原因，跳过空串（避免日志里出现「（；xxx）」）。
func joinReason(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + "；" + b
	}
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
		// 两条 systemctl 路径的原因都留着：只看最后一条会把「以为没权限」
		// 误判成「没装 sudo」，排查时少一条关键线索。
		reason = joinReason(reason, tail(out, err))
	} else {
		reason = joinReason(reason, "未找到 sudo 可执行文件")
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
