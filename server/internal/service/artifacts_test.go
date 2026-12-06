package service

import (
	"os"
	"path/filepath"
	"testing"
)

// newArtifactFixture 造一个最小安装目录：bin/{modernchat-server,.modernchat-server.new}
// 与 web/{dist,dist.new}，内容用不同字符串区分旧/新，方便断言只替换了需要的一侧。
func newArtifactFixture(t *testing.T) (root, webDir string) {
	t.Helper()
	root = t.TempDir()
	webDir = filepath.Join(root, "web")
	for _, d := range []string{
		filepath.Join(root, "bin"),
		filepath.Join(webDir, "dist"),
		filepath.Join(webDir, "dist.new"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	write(filepath.Join(root, "bin", "modernchat-server"), "old-bin")
	write(filepath.Join(root, "bin", ".modernchat-server.new"), "new-bin")
	write(filepath.Join(webDir, "dist", "index.html"), "old-dist")
	write(filepath.Join(webDir, "dist.new", "index.html"), "new-dist")
	return root, webDir
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

func TestInstallSourceArtifactsSelective(t *testing.T) {
	t.Run("两侧都不构建：不动任何产物", func(t *testing.T) {
		root, webDir := newArtifactFixture(t)
		if err := installSourceArtifactsSelective(root, webDir, false, false); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := readFile(t, filepath.Join(root, "bin", "modernchat-server")); got != "old-bin" {
			t.Errorf("二进制不应被替换，got %q", got)
		}
		if got := readFile(t, filepath.Join(webDir, "dist", "index.html")); got != "old-dist" {
			t.Errorf("前端不应被替换，got %q", got)
		}
	})

	t.Run("仅后端：只替换二进制，前端目录保持原样", func(t *testing.T) {
		root, webDir := newArtifactFixture(t)
		if err := installSourceArtifactsSelective(root, webDir, true, false); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := readFile(t, filepath.Join(root, "bin", "modernchat-server")); got != "new-bin" {
			t.Errorf("二进制应被替换为 new-bin，got %q", got)
		}
		if got := readFile(t, filepath.Join(webDir, "dist", "index.html")); got != "old-dist" {
			t.Errorf("前端不应被替换，got %q", got)
		}
	})

	t.Run("仅前端：只切换 dist，二进制保持原样", func(t *testing.T) {
		root, webDir := newArtifactFixture(t)
		if err := installSourceArtifactsSelective(root, webDir, false, true); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := readFile(t, filepath.Join(root, "bin", "modernchat-server")); got != "old-bin" {
			t.Errorf("二进制不应被替换，got %q", got)
		}
		if got := readFile(t, filepath.Join(webDir, "dist", "index.html")); got != "new-dist" {
			t.Errorf("前端应被替换为 new-dist，got %q", got)
		}
	})

	t.Run("两侧都构建：二进制与前端都替换", func(t *testing.T) {
		root, webDir := newArtifactFixture(t)
		if err := installSourceArtifactsSelective(root, webDir, true, true); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := readFile(t, filepath.Join(root, "bin", "modernchat-server")); got != "new-bin" {
			t.Errorf("二进制应被替换，got %q", got)
		}
		if got := readFile(t, filepath.Join(webDir, "dist", "index.html")); got != "new-dist" {
			t.Errorf("前端应被替换，got %q", got)
		}
	})

	t.Run("缺少后端产物：报错", func(t *testing.T) {
		root, webDir := newArtifactFixture(t)
		if err := os.Remove(filepath.Join(root, "bin", ".modernchat-server.new")); err != nil {
			t.Fatal(err)
		}
		if err := installSourceArtifactsSelective(root, webDir, true, false); err == nil {
			t.Error("缺少后端产物时应报错")
		}
	})

	t.Run("缺少前端产物：报错", func(t *testing.T) {
		root, webDir := newArtifactFixture(t)
		if err := os.RemoveAll(filepath.Join(webDir, "dist.new")); err != nil {
			t.Fatal(err)
		}
		if err := installSourceArtifactsSelective(root, webDir, false, true); err == nil {
			t.Error("缺少前端产物时应报错")
		}
	})
}
