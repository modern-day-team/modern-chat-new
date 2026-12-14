package agentd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWASMExecutorRejectsTraversalAndMissing(t *testing.T) {
	e := NewWASMExecutor(t.TempDir(), time.Second, 16, 1)
	if _, err := e.Execute(context.Background(), "../x", []byte("x")); err == nil {
		t.Fatal("路径越界应报错")
	}
	if _, err := e.Execute(context.Background(), "missing", []byte("x")); err == nil {
		t.Fatal("缺失模块应报错")
	}
}

// TestWASMExecutorEcho 用 Go 现场编译一个 wasip1 模块，验证 wazero+WASI 的
// stdin/stdout 通道、内存与超时配置。构建失败（无 Go/受限环境）时跳过。
func TestWASMExecutorEcho(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过 WASM 构建")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(`package main
import ("io"; "os")
func main() { _, _ = io.Copy(os.Stdout, os.Stdin) }
`), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module wasmtest\n\ngo 1.21\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	wasmPath := filepath.Join(dir, "echo.wasm")
	cmd := exec.Command("go", "build", "-o", wasmPath, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("无法构建 wasip1 测试模块: %v\n%s", err, out)
	}

	e := NewWASMExecutor(dir, 5*time.Second, 64, 2)
	out, err := e.Execute(context.Background(), "echo", []byte("hello-wasm"))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if string(out) != "hello-wasm" {
		t.Fatalf("输出=%q", out)
	}
}
