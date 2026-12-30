package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/version"
)

// Start 启动后台更新任务（手动触发）。返回 false 表示已在进行中或方式不可用。
// channel 取 "stable"（稳定版）或 "beta"（尝鲜版），为空时按站长保存的通道。
func (u *Updater) Start(channel string) bool { return u.startUpdate(channel, "manual") }

// StartAuto 自动调度触发（AutoScheduler），历史记录标记为 auto。
func (u *Updater) StartAuto(channel string) bool { return u.startUpdate(channel, "auto") }

func (u *Updater) startUpdate(channel, trigger string) bool {
	if !u.rootDirOK() {
		return false
	}
	channel = strings.ToLower(strings.TrimSpace(channel))
	if channel != ChannelStable && channel != ChannelBeta {
		channel = u.Channel()
	}
	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		return false
	}
	u.busy = true
	u.phase = "checking"
	u.errMsg = ""
	u.lines = nil
	u.mu.Unlock()
	u.beginJob(trigger, channel)
	go u.runReleaseUpdate(channel)
	return true
}

// runReleaseUpdate 发行版更新主流程：查询通道对应的 Release → 下载 → sha256
// 校验 → 解压路径校验 → 原子替换 → 重启。
func (u *Updater) runReleaseUpdate(channel string) {
	defer u.finishJob()
	defer func() {
		u.mu.Lock()
		if u.phase != "restarting" && u.phase != "failed" {
			u.phase = "done"
			u.busy = false
		}
		u.mu.Unlock()
	}()

	u.log("==> 更新通道：%s", ChannelLabel(channel))
	u.log("%s", "==> 查询最新 Release")
	info, err := u.latestReleaseForChannel(channel)
	if err != nil {
		u.fail("%v", err)
		return
	}
	tag := info.TagName
	if tag == "" || !isNewerRelease(channel, tag, version.Current().Version) {
		u.fail("已是当前通道最新版本（%s），无需更新", tag)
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
