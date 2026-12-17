package service

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// BootState 开机自启状态。
//
// systemd 的 enable 状态本身就持久化在 /etc/systemd/system/*.wants 下，更新过程
// （替换二进制、重启单元）不会改动它，所以这里不需要再存一份偏好文件：切换开关
// 直接落到 systemd 上，读回也用 systemctl is-enabled。
type BootState struct {
	Available bool   `json:"available"`        // 是否支持开关（systemd 单元存在且非 Docker 部署）
	Enabled   bool   `json:"enabled"`          // 当前是否已启用开机自启
	Unit      string `json:"unit"`             // 单元名
	Reason    string `json:"reason,omitempty"` // 不可用原因
}

// 不可用原因（前端直接展示，保持中文）。
const (
	bootReasonDocker = "当前部署方式不支持开机自启（Docker 部署由容器编排管理）"
	bootReasonNoUnit = "未识别到 systemd 单元，无法设置开机自启（裸机 / 进程直启部署请先配置 systemd 服务）"
)

// BootState 读取当前开机自启状态。只读，不需要 root：systemctl is-enabled
// 对普通用户同样可用。
func (u *Updater) BootState() BootState {
	unit := u.unitName()
	st := BootState{Unit: unit}
	if u.DeployKind() == DeployDocker {
		st.Reason = bootReasonDocker
		return st
	}
	if unit == "" {
		st.Reason = bootReasonNoUnit
		return st
	}
	st.Available = true
	st.Enabled = u.bootEnabled(unit)
	return st
}

// bootEnabled 单元是否已启用开机自启。
//
// 退出码 0 且输出含 enabled 视为已启用（enabled / enabled-runtime）；
// disabled / static / masked / 命令失败均视为未启用。
func (u *Updater) bootEnabled(unit string) bool {
	// 依次尝试：systemctl is-enabled <unit> / sudo -n systemctl is-enabled <unit>。
	// 两者都是只读查询，不需要密码；directEnableForbidden() 让内层 sudo 免密。
	paths := [][]string{{"systemctl", "is-enabled", unit}}
	if sudo := u.which("sudo"); sudo != "" {
		paths = append(paths, []string{sudo, "-n", "systemctl", "is-enabled", unit})
	}
	for _, argv := range paths {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		out, err := u.run(ctx, u.rootDir, argv[0], argv[1:]...)
		cancel()
		if err == nil && strings.Contains(strings.ToLower(out), "enabled") {
			return true
		}
	}
	return false
}

// SetBootEnabled 切换开机自启。
//
// 先试不带 sudo 的 systemctl enable/disable（root 运行时可用），失败再用
// sudo -n 重试（主机侧 sudoers 白名单放行本 unit 的 enable/disable 后，
// www 身份可用）。全部失败时返回带原因的中文错误。
//
// 成功后由调用方（管理接口）用 BootState() 复查一遍再回给前端。
func (u *Updater) SetBootEnabled(enabled bool) error {
	st := u.BootState()
	if !st.Available {
		return fmt.Errorf("%s", st.Reason)
	}
	verb := "disable"
	if enabled {
		verb = "enable"
	}

	// 依次尝试：systemctl <verb> <unit> / sudo -n systemctl <verb> <unit>。
	paths := [][]string{{"systemctl", verb, st.Unit}}
	if sudo := u.which("sudo"); sudo != "" {
		paths = append(paths, []string{sudo, "-n", "systemctl", verb, st.Unit})
	}

	reasons := make([]string, 0, len(paths))
	for _, argv := range paths {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		out, err := u.run(ctx, u.rootDir, argv[0], argv[1:]...)
		cancel()
		if err == nil {
			u.log("%s", "==> 已设置开机自启："+st.Unit+" → "+verb)
			return nil
		}
		reasons = append(reasons, tail(out, err))
	}

	reason := strings.Join(reasons, "；")
	if reason == "" {
		reason = "无可用的 systemctl 调用方式"
	}
	return fmt.Errorf("设置开机自启失败：%s", reason)
}
