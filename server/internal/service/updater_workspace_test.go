package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestSourceWorkspaceBaseUnderRootCache 一次性工作区必须落在安装目录下的 .cache：
// 与安装目录同分区，前端产物才能用 rename 原子搬进 web/dist.new。
func TestSourceWorkspaceBaseUnderRootCache(t *testing.T) {
	root := t.TempDir()
	u := NewUpdater(root, "0", ReleaseSource{})
	if got, want := u.sourceWorkspaceBase(), filepath.Join(root, ".cache"); got != want {
		t.Fatalf("sourceWorkspaceBase()=%q, want %q", got, want)
	}
}

// TestNewSourceWorkspaceBaseFailureIsError 工作区根目录不可创建（此处被同名普通
// 文件占位）时必须直接报错，不得联网克隆。
func TestNewSourceWorkspaceBaseFailureIsError(t *testing.T) {
	root := t.TempDir()
	u := NewUpdater(root, "0", ReleaseSource{})
	if err := os.WriteFile(u.sourceWorkspaceBase(), []byte("x"), 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	if _, err := u.newSourceWorkspace(); err == nil {
		t.Fatal("expected error when workspace base is a file")
	}
}

// TestCleanupSourceWorkspaceRemovesEverything 清理必须把克隆的仓库、node_modules、
// dist 等生成文件一并删除（用户要求「不留获取的仓库和生成文件」）。
func TestCleanupSourceWorkspaceRemovesEverything(t *testing.T) {
	root := t.TempDir()
	u := NewUpdater(root, "0", ReleaseSource{})
	u.SetLogDir(filepath.Join(root, "logs"))

	work := filepath.Join(u.sourceWorkspaceBase(), "update-src-test")
	for _, rel := range []string{
		"src/.git/config",
		"src/server/go.mod",
		"src/web/node_modules/pkg/index.js",
		"src/web/dist/index.html",
	} {
		p := filepath.Join(work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	u.cleanupSourceWorkspace(work)

	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatalf("expected workspace removed, stat err=%v", err)
	}
}

// TestCleanupSourceWorkspaceEmptyIsNoop 空路径不得触发任何删除。
func TestCleanupSourceWorkspaceEmptyIsNoop(t *testing.T) {
	u := NewUpdater(t.TempDir(), "0", ReleaseSource{})
	u.SetLogDir(t.TempDir())
	u.cleanupSourceWorkspace("")
	u.cleanupSourceWorkspace("   ")
}

// TestMarkBuiltSHAAndBuiltSHA 记录/读取已构建 commit；写入内容去掉换行与空白。
func TestMarkBuiltSHAAndBuiltSHA(t *testing.T) {
	root := t.TempDir()
	logDir := filepath.Join(root, "logs")
	u := NewUpdater(root, "0", ReleaseSource{})
	u.SetLogDir(logDir)

	if got := u.BuiltSHA(); got != "" {
		t.Fatalf("expected empty before mark, got %q", got)
	}

	const sha = "e5fb7e0a42b4bfcf74c64a61f7f427b1ea0fd54e"
	u.markBuiltSHA("  " + sha + "\n")

	if got := u.BuiltSHA(); got != sha {
		t.Fatalf("BuiltSHA()=%q, want %q", got, sha)
	}

	// 重启后仍是同一个值（持久化到日志目录，进程无关）。
	u2 := NewUpdater(root, "0", ReleaseSource{})
	u2.SetLogDir(logDir)
	if got := u2.BuiltSHA(); got != sha {
		t.Fatalf("BuiltSHA after reload=%q, want %q", got, sha)
	}

	// 不留 .tmp 中间文件。
	if _, err := os.Stat(filepath.Join(logDir, builtSHAFile+".tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected no tmp file, stat err=%v", err)
	}
}

// TestMarkBuiltSHASkipsEmptyAndNoLogDir 空 sha / 无日志目录时不得落盘。
func TestMarkBuiltSHASkipsEmptyAndNoLogDir(t *testing.T) {
	root := t.TempDir()
	u := NewUpdater(root, "0", ReleaseSource{})
	if p := u.builtSHAPath(); p != "" {
		t.Fatalf("expected empty path without log dir, got %q", p)
	}
	u.markBuiltSHA("abc")
	if got := u.BuiltSHA(); got != "" {
		t.Fatalf("expected empty without log dir, got %q", got)
	}

	u.SetLogDir(filepath.Join(root, "logs"))
	u.markBuiltSHA("   ")
	if got := u.BuiltSHA(); got != "" {
		t.Fatalf("expected empty after blank mark, got %q", got)
	}
}

// TestLocalHeadSHAPrefersBuiltSHA 安装目录不再 git pull，实时监控必须以已构建
// commit 判断本地版本，否则每 2 分钟重复触发一轮完整编译。
func TestLocalHeadSHAPrefersBuiltSHA(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, "0", ReleaseSource{})
	u.SetLogDir(dir)
	w := NewSourceWatcher(u, time.Minute, dir)

	const sha = "8647477aa11bb22cc33dd44ee55ff6677889900a"
	u.markBuiltSHA(sha)

	got, err := w.localHeadSHA()
	if err != nil {
		t.Fatalf("localHeadSHA: %v", err)
	}
	if got != sha {
		t.Fatalf("localHeadSHA()=%q, want built sha %q", got, sha)
	}
}
