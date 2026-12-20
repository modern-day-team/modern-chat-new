package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// builtSHAFile 记录「当前线上版本由哪个源码 commit 构建」。源码更新改为在临时
// 工作区克隆编译后即删除，安装目录不再 git pull、HEAD 不再反映线上版本，故以
// 该文件作为本地版本依据（SourceWatcher 与检查更新都优先读它）。
const builtSHAFile = "update-built-sha"

// sourceWorkspaceBase 源码编译一次性工作区的根目录。放在安装目录下的 .cache：
// 与安装目录同分区，产物目录才能用 rename 原子切换。
func (u *Updater) sourceWorkspaceBase() string {
	return filepath.Join(u.rootDir, ".cache")
}

// cloneURL 克隆地址：优先沿用安装目录 origin 的 remote URL（部署可能是镜像或私
// 有仓库），取不到时回退到托管仓库的 GitHub 地址。
func (u *Updater) cloneURL() string {
	if out, err := u.gitOutput(u.rootDir, "remote", "get-url", "origin"); err == nil {
		if s := strings.TrimSpace(out); s != "" {
			return s
		}
	}
	return "https://github.com/" + u.repo + ".git"
}

// newSourceWorkspace 创建一次性工作区并把 main 分支克隆到其中的 src 目录。
// 克隆得到的仓库副本、node_modules、dist 等生成物都落在该目录，编译结束整目录
// 删除，服务器上不保留「获取的仓库」。
func (u *Updater) newSourceWorkspace() (string, error) {
	base := u.sourceWorkspaceBase()
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", fmt.Errorf("创建源码工作区根目录失败：%v", err)
	}
	work, err := os.MkdirTemp(base, "update-src-")
	if err != nil {
		return "", fmt.Errorf("创建源码工作区失败：%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	out, err := u.run(ctx, work, "env", "GIT_TERMINAL_PROMPT=0", "git", "clone", "--branch", "main", u.cloneURL(), filepath.Join(work, "src"))
	if err != nil {
		_ = os.RemoveAll(work)
		return "", fmt.Errorf("git clone 失败：%s", tail(out, err))
	}
	return work, nil
}

// cleanupSourceWorkspace 删除一次性工作区：克隆的仓库副本、node_modules、dist
// 等生成文件随之全部删除。删除失败只记日志，不影响已安装的产物。
func (u *Updater) cleanupSourceWorkspace(work string) {
	if strings.TrimSpace(work) == "" {
		return
	}
	if err := os.RemoveAll(work); err != nil {
		u.log("!! 清理源码工作区失败（%s）：%v", work, err)
		return
	}
	u.log("%s", "==> 已清理源码工作区（仓库副本与生成文件已删除）")
}

// builtSHAPath 已构建 commit 记录文件路径；无日志目录时返回空串。
func (u *Updater) builtSHAPath() string {
	dir := u.effectiveLogDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, builtSHAFile)
}

// BuiltSHA 返回当前线上版本对应的源码 commit；无记录返回空串（调用方可回退到
// 安装目录的 git HEAD）。
func (u *Updater) BuiltSHA() string {
	p := u.builtSHAPath()
	if p == "" {
		return ""
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// markBuiltSHA 原子记录本次构建安装的 commit。
func (u *Updater) markBuiltSHA(sha string) {
	sha = strings.TrimSpace(sha)
	p := u.builtSHAPath()
	if sha == "" || p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		u.log("!! 写入构建 commit 记录失败：%v", err)
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(sha+"\n"), 0o644); err != nil {
		u.log("!! 写入构建 commit 记录失败：%v", err)
		return
	}
	if err := os.Rename(tmp, p); err != nil {
		u.log("!! 写入构建 commit 记录失败：%v", err)
	}
}

// buildSource 在源码目录里按变更范围选择性编译并安装产物，返回新的 HEAD 是否已
// 安装。force 为 true 时忽略变更范围，全部重建（首次部署、一键部署用）。
// 调用方负责 busy/日志阶段；此处不切换 phase，也不重启实例。
func (u *Updater) buildSource(srcRoot string, force bool) (installedBackend bool, err error) {
	root := u.rootDir
	webDir := filepath.Join(root, "web")
	serverDir := filepath.Join(srcRoot, "server")
	webSrcDir := filepath.Join(srcRoot, "web")
	binDir := u.BinaryDir()
	frontDir := u.FrontendDir()
	if binDir == "" {
		binDir = filepath.Join(root, "bin")
	}
	if frontDir == "" {
		frontDir = webDir + string(os.PathSeparator) + "dist"
	}

	workTmp := filepath.Join(u.sourceWorkspaceBase(), "tmp")
	_ = os.MkdirAll(workTmp, 0o755)
	// systemd 服务的 PATH 通常不含 /usr/local/go/bin，直接 exec "go" 会报
	// 「executable file not found in $PATH」。这里把探测到的工具目录补进 PATH。
	// 同时把 Go / npm 的缓存固定到工作区内：服务以 www 身份运行，HOME 可能是
	// nologin 账户下不可写的位置，系统级 npm 缓存目录（如宝塔的
	// /www/server/nodejs/cache）也往往属 root，默认配置会让 npm ci 直接失败。
	cacheBase := filepath.Join(u.sourceWorkspaceBase(), "buildcache")
	_ = os.MkdirAll(cacheBase, 0o755)
	npmCache := filepath.Join(cacheBase, "npm")
	_ = os.MkdirAll(npmCache, 0o755)
	buildEnv := []string{
		"TMPDIR=" + workTmp,
		"GOTMPDIR=" + workTmp,
		"PATH=" + u.buildPath(),
		"GOCACHE=" + filepath.Join(cacheBase, "go-build"),
		"GOMODCACHE=" + filepath.Join(cacheBase, "go-mod"),
		"GOPATH=" + filepath.Join(cacheBase, "gopath"),
		"npm_config_cache=" + npmCache,
		"npm_config_update_notifier=false",
	}

	commit, _ := u.gitOutput(srcRoot, "rev-parse", "HEAD")
	commit = strings.TrimSpace(commit)
	if commit == "" {
		commit = "unknown"
	}
	u.setJobTarget(commit)
	base := u.BuiltSHA()
	if base == "" {
		if d := u.SourceDir(); d != "" {
			if head, _ := u.gitOutput(d, "rev-parse", "HEAD"); strings.TrimSpace(head) != "" {
				base = strings.TrimSpace(head)
			}
		}
	}
	scope := BuildScope{Backend: true, Frontend: true}
	if !force && base != "" && base != commit {
		scope = u.decideBuildScope(srcRoot, base, commit)
	}
	if !scope.Backend && !scope.Frontend {
		u.log("%s", "==> 源码无变更，跳过构建")
		u.markBuiltSHA(commit)
		return false, nil
	}
	// 把「为什么只编这一侧」写进任务日志：只改文档却重编后端、
	// 或只改前端却重编后端时，这条记录是唯一的追溯线索。
	u.logBuildScope(scope)

	commitShort := short(commit)
	u.mu.Lock()
	u.phase = "building"
	u.mu.Unlock()

	if scope.Backend {
		u.log("%s", "==> 编译服务端（受影响的 Go 包）")
		if !dirExists(serverDir) {
			return false, fmt.Errorf("源码目录缺少 server 子目录：%s", srcRoot)
		}
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			return false, fmt.Errorf("创建编译物目录失败：%v", err)
		}
		ver := time.Now().Format("20060102.150405")
		build := fmt.Sprintf(
			`-s -w -X github.com/modern-day-team/modern-chat-new/server/internal/version.Version=%s -X github.com/modern-day-team/modern-chat-new/server/internal/version.Commit=%s -X github.com/modern-day-team/modern-chat-new/server/internal/version.BuildTime=%s`,
			ver, commitShort, time.Now().Format(time.RFC3339),
		)
		outBin := filepath.Join(binDir, ".modernchat-server.new")
		ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Minute)
		out, err := u.runIn(ctx2, serverDir, buildEnv, "go", "build", "-trimpath", "-ldflags", build, "-o", outBin, "./cmd/server")
		cancel2()
		if err != nil {
			return false, fmt.Errorf("go build 失败：%s", tail(out, err))
		}
	}

	if scope.Frontend {
		u.log("%s", "==> 编译前端（Vue 增量构建）")
		if !dirExists(webSrcDir) {
			return false, fmt.Errorf("源码目录缺少 web 子目录：%s", srcRoot)
		}
		ctx3, cancel3 := context.WithTimeout(context.Background(), 10*time.Minute)
		out, err := u.runIn(ctx3, webSrcDir, buildEnv, "npm", "ci", "--no-audit", "--no-fund")
		cancel3()
		if err != nil {
			return false, fmt.Errorf("npm ci 失败：%s", tail(out, err))
		}
		ctx4, cancel4 := context.WithTimeout(context.Background(), 10*time.Minute)
		out, err = u.runIn(ctx4, webSrcDir, buildEnv, "npx", "vite", "build", "--outDir", "dist", "--emptyOutDir")
		cancel4()
		if err != nil {
			return false, fmt.Errorf("vite build 失败：%s", tail(out, err))
		}
		_ = out
		ctx5, cancel5 := context.WithTimeout(context.Background(), 5*time.Minute)
		u.runIn(ctx5, webSrcDir, buildEnv, "node", "scripts/precompress.mjs", "dist")
		cancel5()

		// 把产物准备成 frontDir.new，再与 frontDir 原子交换。
		frontNew := frontDir + ".new"
		_ = os.RemoveAll(frontNew)
		if err := os.MkdirAll(filepath.Dir(frontDir), 0o755); err != nil {
			return false, fmt.Errorf("创建前端目录的父目录失败：%v", err)
		}
		if err := os.Rename(filepath.Join(webSrcDir, "dist"), frontNew); err != nil {
			if err := copyDirNoOverwrite(filepath.Join(webSrcDir, "dist"), frontNew); err != nil {
				return false, fmt.Errorf("搬运前端产物失败：%v", err)
			}
		}
		if err := swapDir(frontDir); err != nil {
			return false, fmt.Errorf("切换前端目录失败：%v", err)
		}
		u.log("==> 前端页面已安装到 %s", frontDir)
	}

	if scope.Backend {
		binNew := filepath.Join(binDir, ".modernchat-server.new")
		binCur := filepath.Join(binDir, "modernchat-server")
		binBak := filepath.Join(binDir, ".modernchat-server.old")
		if !fileExists(binNew) {
			return false, fmt.Errorf("后端产物缺失：%s", binNew)
		}
		hadCur := false
		if fileExists(binCur) {
			if err := os.Rename(binCur, binBak); err != nil {
				return false, fmt.Errorf("备份当前二进制失败：%v", err)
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
			return false, fmt.Errorf("%s", msg)
		}
		_ = os.Remove(binBak)
		u.log("==> 服务端二进制已安装到 %s", binCur)
	}

	if !scope.Backend && !scope.Frontend {
		// 两侧都没构建（理论上不会走到这里）
	} else {
		u.markBuiltSHA(commit)
	}
	return scope.Backend, nil
}
