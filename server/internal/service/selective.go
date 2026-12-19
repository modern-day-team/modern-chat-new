package service

// 源码更新的按需编译：先算出「上次已构建 commit（基线）→ 本次目标 commit」之间
// 改了哪些文件，只有后端相关文件变化时才 go build，只有前端相关文件变化时才
// npm ci + vite build。只改文档 / 官网 / 契约等文件时两侧都不编译，仅推进已构建
// commit 记录，避免实时监控每 2 分钟重复触发同一版本。
//
// 变更文件优先用 GitHub Compare API 读取（与 GitHub 提交页一致），失败时回退到
// 一次性工作区里的 git diff（更精确，且不受 API 限流影响）；两者都不可用时保守
// 地两侧全编，宁可多编也不能漏编。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// BuildScope 一次源码更新的编译范围。
type BuildScope struct {
	Base     string   // 基线 commit（上次已构建；空 = 首次更新）
	Head     string   // 目标 commit
	Backend  bool     // 需要编译后端（Go 二进制）
	Frontend bool     // 需要编译前端（web dist）
	Files    []string // 变更文件（仓库相对路径）
	Source   string   // 变更文件来源：github-compare / git-diff / unknown
	Reason   string   // 判定说明（写入任务日志）
	// BaseSource 记录基线 commit 的来源（构建记录 / 安装目录回退 / 无），
	// 用于解释为何触发全量编译——安装目录 HEAD 可能已过期，不是可信基线。
	BaseSource string
}

// classifyChangedFiles 纯函数：按变更文件路径判断需要编译哪些侧。
//
//   - server/** 与任意 .go → 后端（server/migrations/*.sql 由 go:embed 打进
//     二进制，也归在 server/ 下）
//   - web/** → 前端
//   - docs/ website/ contracts/ deploy/ scripts/ plugins/ tests/ .github/ 以及
//     根目录说明类文件 → 不参与构建，两侧都不编译
//   - 其余未知路径 → 保守地两侧都编译
func classifyChangedFiles(files []string) (backend, frontend bool) {
	for _, raw := range files {
		// git 在 Windows 上可能输出反斜杠；统一成正斜杠再匹配。
		f := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		if f == "" {
			continue
		}
		switch {
		case strings.HasPrefix(f, "server/"):
			backend = true
		case strings.HasPrefix(f, "web/"):
			frontend = true
		case isIgnorableChange(f):
			// 不产出任何构建产物，跳过
		case strings.HasSuffix(f, ".go"):
			backend = true
		default:
			backend, frontend = true, true
		}
	}
	return backend, frontend
}

// isIgnorableChange 判断变更文件是否与构建产物无关。只列确知不参与编译的路径，
// 未列出的路径在 classifyChangedFiles 里按「保守全编」处理。
func isIgnorableChange(f string) bool {
	for _, p := range []string{
		"docs/", "website/", "contracts/", "deploy/", "scripts/",
		"plugins/", "tests/", ".github/",
	} {
		if strings.HasPrefix(f, p) {
			return true
		}
	}
	switch f {
	case ".env.example", ".gitattributes", ".gitignore", ".pr_agent.toml",
		"docker-compose.yml", "LICENSE", "README.md", "CHANGELOG.md":
		return true
	}
	// 根目录的说明文档（如 SECURITY.md）
	return !strings.Contains(f, "/") && strings.HasSuffix(f, ".md")
}

// decideBuildScope 计算本次源码更新的编译范围。任何无法确定的情形都返回两侧
// 全编，保证不会漏编。
func (u *Updater) decideBuildScope(srcRoot, base, head string) BuildScope {
	scope := BuildScope{Base: strings.TrimSpace(base), Head: strings.TrimSpace(head)}
	switch {
	case scope.Head == "":
		scope.Backend, scope.Frontend = true, true
		scope.Reason = "无法确定目标 commit，保守地全量编译"
		return scope
	case scope.Base == "":
		scope.Backend, scope.Frontend = true, true
		scope.Reason = "没有已构建 commit 记录（首次源码更新），全量编译"
		return scope
	case scope.Base == scope.Head:
		scope.Reason = "基线即目标，本次没有任何代码变更"
		return scope
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if files, err := u.compareChangedFiles(ctx, scope.Base, scope.Head); err == nil {
		scope.Files, scope.Source = files, "github-compare"
	} else {
		u.log("!! GitHub Compare 不可用（%v），改用工作区 git diff", err)
		files, gerr := gitChangedFiles(srcRoot, scope.Base, scope.Head)
		if gerr != nil {
			scope.Backend, scope.Frontend = true, true
			scope.Source = "unknown"
			scope.Reason = fmt.Sprintf("读取变更文件失败（%v），保守地全量编译", gerr)
			return scope
		}
		scope.Files, scope.Source = files, "git-diff"
	}

	scope.Backend, scope.Frontend = classifyChangedFiles(scope.Files)
	switch {
	case scope.Backend && scope.Frontend:
		scope.Reason = "前后端均有变更"
	case scope.Backend:
		scope.Reason = "仅后端有变更"
	case scope.Frontend:
		scope.Reason = "仅前端有变更"
	default:
		scope.Reason = "变更文件不参与构建（文档 / 官网 / 契约等）"
	}
	return scope
}

// compareChangedFiles 通过 GitHub Compare API 读取 base...head 的变更文件。
func (u *Updater) compareChangedFiles(ctx context.Context, base, head string) ([]string, error) {
	repo := strings.TrimSpace(u.repo)
	if repo == "" {
		repo = DefaultReleaseRepo
	}
	url := fmt.Sprintf("https://api.github.com/repos/%s/compare/%s...%s", repo, base, head)
	req, err := u.newGitHubReq(ctx, url)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 compare 接口失败：%w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("compare 接口返回 HTTP %d", resp.StatusCode)
	}
	var out struct {
		Status string `json:"status"`
		Files  []struct {
			Filename string `json:"filename"`
		} `json:"files"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("解析 Compare 响应失败：%w", err)
	}
	switch out.Status {
	case "ahead", "identical":
		// 正常：目标在基线上前进（或无实质差异的提交）
	case "diverged", "behind":
		return nil, fmt.Errorf("基线不在目标的历史上（status=%s）", out.Status)
	default:
		return nil, fmt.Errorf("compare 状态异常（status=%q）", out.Status)
	}
	// Compare API 单次最多返回 300 个文件，达到上限说明列表可能被截断，无法据它
	// 判断另一侧是否也要编译，交给 git diff 兜底。
	if len(out.Files) >= 300 {
		return nil, fmt.Errorf("变更文件达到 Compare API 上限（300），改由 git diff 判断")
	}
	files := make([]string, 0, len(out.Files))
	for _, f := range out.Files {
		if s := strings.TrimSpace(f.Filename); s != "" {
			files = append(files, s)
		}
	}
	return files, nil
}

// gitChangedFiles 在工作区克隆里读取 base..head 的变更文件：本地执行，无网络、
// 不受 API 限流与分页上限影响。
func gitChangedFiles(srcRoot, base, head string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "diff", "--name-only", "--no-renames", base+".."+head)
	cmd.Dir = srcRoot
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			if msg := strings.TrimSpace(string(ee.Stderr)); msg != "" {
				return nil, fmt.Errorf("%s", msg)
			}
		}
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	files := make([]string, 0, len(lines))
	for _, l := range lines {
		if s := strings.TrimSpace(l); s != "" {
			files = append(files, s)
		}
	}
	return files, nil
}

// logBuildScope 把变更分析与编译范围写进任务日志（文件多时只列前若干条）。
func (u *Updater) logBuildScope(scope BuildScope) {
	base := short(scope.Base)
	if base == "" {
		base = "无记录"
	}
	u.log("==> 变更分析：%s → %s（来源 %s，%d 个文件）", base, short(scope.Head), scope.Source, len(scope.Files))
	if scope.BaseSource != "" {
		u.log("==> 基线来源：%s", scope.BaseSource)
	}
	for i, f := range scope.Files {
		if i >= 10 {
			u.log("    …其余 %d 个变更文件省略", len(scope.Files)-10)
			break
		}
		u.log("    %s", f)
	}
	u.log("==> %s", scope.Reason)
	if scope.Backend {
		u.log("%s", "==> 需要编译后端（go build）")
	}
	if scope.Frontend {
		u.log("%s", "==> 需要编译前端（npm ci + vite build）")
	}
}
