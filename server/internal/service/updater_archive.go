package service

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// maxExtractBytes 解压总量上限：防止压缩炸弹把磁盘写满。
const maxExtractBytes = 1 << 30 // 1 GB

// extractTarGz 解压发行包，逐条校验目标路径必须落在 dest 内。
//
// 修复缺陷：原实现直接调用外部 `tar -xzf`，恶意/损坏包里的 `../` 或绝对路径
// 可以写到安装目录之外；链接条目也可能被后续写入利用再次越界。这里拒绝
// 越界路径、拒绝符号/硬链接，并限制总解压体积。
func extractTarGz(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()

	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(hdr.Name)
		if name == "." {
			continue
		}
		// 绝对路径在 Linux 与 Windows 的表现不同（如 "/tmp/x" 在 Windows 不算 IsAbs），
		// 这里同时检查两种分隔符与卷名，避免校验被平台差异绕过。
		if strings.HasPrefix(hdr.Name, "/") || strings.HasPrefix(hdr.Name, `\`) ||
			filepath.IsAbs(name) || filepath.VolumeName(name) != "" ||
			name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			return fmt.Errorf("压缩包包含越界路径 %q", hdr.Name)
		}
		// 上方已拒绝越界条目；这里再把名字钉到根内，作为写入前最后一道归一化
		// （同时也是静态扫描可识别的净化点）。
		safeName := filepath.Clean("/" + hdr.Name)
		safeName = strings.TrimPrefix(safeName, "/")
		safeName = strings.TrimPrefix(safeName, `\`)
		target := filepath.Join(dest, safeName)
		rel, err := filepath.Rel(dest, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("压缩包包含越界路径 %q", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if hdr.Size < 0 || total+hdr.Size > maxExtractBytes {
				return fmt.Errorf("压缩包解压体积超过上限")
			}
			total += hdr.Size
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, io.LimitReader(tr, hdr.Size)); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink, tar.TypeLink:
			return fmt.Errorf("压缩包包含链接条目 %q，已拒绝", hdr.Name)
		default:
			// 设备文件/命名管道等一律跳过
		}
	}
}

// replaceProduct 用解压出的发行包内容替换安装目录中的产物。
func replaceProduct(root, extract string) error {
	// 后端：临时名 + rename（老进程继续用老 inode）
	newBin := filepath.Join(extract, "bin", "modernchat-server")
	binDst := filepath.Join(root, "bin", "modernchat-server")
	if _, err := os.Stat(newBin); err == nil {
		if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
			return err
		}
		if err := os.Rename(newBin, binDst); err != nil {
			// 跨设备（临时目录与安装目录不同分区，如 /tmp 为 tmpfs）：拷贝兜底。
			// 不能直接写 binDst——老进程正执行该 inode，Linux 会报 ETXTBSY；
			// 先拷到同分区临时名再 rename 回正式名，仍保持老 inode 存活
			tmpBin := binDst + ".new"
			if err := copyTree(newBin, tmpBin); err != nil {
				return err
			}
			if err := os.Rename(tmpBin, binDst); err != nil {
				return err
			}
		}
		// 发行包可能在 Windows 上打包（NTFS 无执行位），补齐可执行权限
		if err := os.Chmod(binDst, 0o755); err != nil {
			return err
		}
	}
	// 前端：dist.new → 原子交换
	if newDist := filepath.Join(extract, "web", "dist"); dirExists(newDist) {
		distNew := filepath.Join(root, "web", "dist.new")
		if err := os.RemoveAll(distNew); err != nil {
			return err
		}
		if err := os.Rename(newDist, distNew); err != nil {
			// 跨设备：拷贝兜底（dist 是普通目录，直接整树拷贝重建）
			if err := copyTree(newDist, distNew); err != nil {
				return err
			}
		}
		if err := swapDist(filepath.Join(root, "web")); err != nil {
			return err
		}
	}
	// 迁移 / 部署模板 / 更新脚本：直接覆盖（rename 跨分区时退化为拷贝）
	for _, rel := range []string{"server/migrations", "deploy", "scripts/update.sh"} {
		if err := replaceTree(root, extract, rel); err != nil {
			return err
		}
	}
	return nil
}

// replaceTree 覆盖单个文件/目录；优先 rename（同分区原子），失败退化为拷贝+清理。
func replaceTree(root, extract, rel string) error {
	src := filepath.Join(extract, rel)
	if !dirExists(src) && !fileExists(src) {
		return nil
	}
	dst := filepath.Join(root, rel)
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		// 跨设备（临时目录与安装目录不同分区）：拷贝兜底
		return copyTree(src, dst)
	}
	return nil
}

func copyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, info.Mode().Perm())
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// download 下载 URL 到本地文件（10 分钟超时）；github.com 域自动带令牌（见 newGitHubReq）。
func (u *Updater) download(url, dst string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	req, err := u.newGitHubReq(ctx, url)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d（Release 是否有该架构附件？）", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	u.mu.Lock()
	u.downloadBytes = 0
	u.downloadTotal = resp.ContentLength
	u.mu.Unlock()

	buf := make([]byte, 32*1024)
	var written int64
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := f.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			written += int64(n)
			u.mu.Lock()
			u.downloadBytes = written
			u.mu.Unlock()
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	return nil
}

// fetchText 拉取小文本（sha256 清单）；任何失败返回空串与错误。
// 调用方（发行版更新）对清单缺失采取 fail-closed，不再降级跳过校验。
func (u *Updater) fetchText(url string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := u.newGitHubReq(ctx, url)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return string(data), err
}

// swapDist dist ↔ dist.new 原子交换（rename 同分区原子；nginx 按路径打开文件）。
func swapDist(webDir string) error {
	return swapDir(filepath.Join(webDir, "dist"))
}

// swapDir 把一个持续目录与它的 .new 兄弟目录原子交换：dir ↔ dir.new，
// 旧目录先挪到 dir.old 再删。前端页面目录可配置，故按目标目录直接交换，
// 不再假设它一定叫 <root>/web/dist。
func swapDir(dir string) error {
	dirNew := dir + ".new"
	dirOld := dir + ".old"
	if _, err := os.Stat(dirNew); err != nil {
		return fmt.Errorf("构建产物缺失：%s", dirNew)
	}
	if err := os.RemoveAll(dirOld); err != nil {
		return err
	}
	if _, err := os.Stat(dir); err == nil {
		if err := os.Rename(dir, dirOld); err != nil {
			return err
		}
	}
	if err := os.Rename(dirNew, dir); err != nil {
		// 新目录没能就位：先把旧目录原样换回来，否则线上前端页面直接丢失。
		if _, statErr := os.Stat(dir); statErr != nil {
			if backErr := os.Rename(dirOld, dir); backErr != nil {
				return fmt.Errorf("切换前端目录失败（%v），且回滚旧目录失败（%v）；旧页面保留在 %s，请手动改回 %s", err, backErr, dirOld, dir)
			}
			return fmt.Errorf("切换前端目录失败：%v；已回滚到旧页面", err)
		}
		return err
	}
	return os.RemoveAll(dirOld)
}

// installSourceArtifactsSelective 源码模式产物替换：只安装本次实际构建的侧，
// 未构建的一侧保持线上原样（仅前端更新时不碰二进制，仅后端更新时不碰前端目录）。
//
// 顺序：先备份当前二进制、把 .modernchat-server.new 换成正式名（rename 同分区
// 原子），再 swapDist 切换前端目录；swapDist 失败时回滚二进制，线上继续用旧版本。
// 两侧都未构建时直接返回，不动任何线上产物。
func installSourceArtifactsSelective(root, webDir string, backend, frontend bool) error {
	if !backend && !frontend {
		return nil
	}
	binDir := filepath.Join(root, "bin")
	binNew := filepath.Join(binDir, ".modernchat-server.new")
	binCur := filepath.Join(binDir, "modernchat-server")
	binBak := filepath.Join(binDir, ".modernchat-server.old")
	if backend {
		if _, err := os.Stat(binNew); err != nil {
			return fmt.Errorf("后端产物缺失：%s", binNew)
		}
	}
	if frontend {
		if _, err := os.Stat(filepath.Join(webDir, "dist.new")); err != nil {
			return fmt.Errorf("前端产物缺失：dist.new")
		}
	}
	hadCur := false
	if backend {
		if _, err := os.Stat(binCur); err == nil {
			if err := os.Rename(binCur, binBak); err != nil {
				return fmt.Errorf("备份当前二进制失败：%v", err)
			}
			hadCur = true
		}
		if err := os.Rename(binNew, binCur); err != nil {
			msg := fmt.Sprintf("后端二进制替换失败：%v", err)
			if hadCur {
				if backErr := os.Rename(binBak, binCur); backErr != nil {
					msg += fmt.Sprintf("；且回滚旧二进制失败（%v），旧二进制保留在 %s，请手动改回 %s", backErr, binBak, binCur)
				}
			}
			return fmt.Errorf("%s", msg)
		}
	}
	if frontend {
		if err := swapDist(webDir); err != nil {
			if backend {
				// 前端切换失败：把刚换上的新二进制退回 .new，再把旧二进制还原；
				// 回滚失败必须显式暴露，不能静默留下一半新一半旧的状态。
				rollbackErrs := make([]string, 0, 2)
				if backErr := os.Rename(binCur, binNew); backErr != nil {
					slog.Warn("回滚新二进制失败", "err", backErr, "from", binCur, "to", binNew)
					rollbackErrs = append(rollbackErrs, fmt.Sprintf("新二进制回滚失败（%v），保留在 %s，请手动改回 %s", backErr, binCur, binNew))
				}
				if hadCur {
					if backErr := os.Rename(binBak, binCur); backErr != nil {
						slog.Warn("回滚旧二进制失败", "err", backErr, "from", binBak, "to", binCur)
						rollbackErrs = append(rollbackErrs, fmt.Sprintf("旧二进制回滚失败（%v），保留在 %s，请手动改回 %s", backErr, binBak, binCur))
					}
				}
				if len(rollbackErrs) > 0 {
					return fmt.Errorf("%v；二进制回滚不完整：%s", err, strings.Join(rollbackErrs, "；"))
				}
			}
			return err
		}
	}
	if backend {
		_ = os.Remove(binBak)
	}
	return nil
}

// copyDirNoOverwrite 递归复制目录，目标已存在的文件跳过（保留服务器上的 .env 等）。
func copyDirNoOverwrite(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		sp := filepath.Join(src, e.Name())
		dp := filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := copyDirNoOverwrite(sp, dp); err != nil {
				return err
			}
			continue
		}
		if _, err := os.Stat(dp); err == nil {
			continue
		}
		raw, err := os.ReadFile(sp)
		if err != nil {
			return err
		}
		info, _ := e.Info()
		perm := os.FileMode(0o644)
		if info != nil {
			perm = info.Mode().Perm()
		}
		if err := os.WriteFile(dp, raw, perm); err != nil {
			return err
		}
	}
	return nil
}
