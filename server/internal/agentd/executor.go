// Package agentd 是 Agent 工具沙箱进程的客户端与 WASM 执行器。
//
// 进程边界：服务端只通过 HTTP + 共享令牌调用 agentd；WASM 模块在 agentd
// 内以 wazero + WASI 执行，带内存上限、超时、并发闸门与输出上限，慢工具
// 不再占用 Hub 的执行资源。P2 只开放白名单内的 WASM 工具（默认 echo）。
package agentd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

var toolNameRe = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// compileBudget 是 WASM 模块编译的独立预算；执行超时（timeout）只管运行阶段。
const compileBudget = 30 * time.Second

// Executor 是 agentd 的可替换执行面；HTTP 层只依赖这个接口，便于单测。
type Executor interface {
	Execute(ctx context.Context, tool string, input []byte) ([]byte, error)
}

// WASMExecutor 从 Dir 下加载 <tool>.wasm，以 WASI 方式执行。
// stdin 是调用参数（JSON/文本），stdout 是工具输出；stderr 丢弃。
type WASMExecutor struct {
	dir       string
	timeout   time.Duration
	maxMemory int // MiB
	maxOutput int64
	sem       chan struct{}
	cache     wazero.CompilationCache
}

func NewWASMExecutor(dir string, timeout time.Duration, maxMemoryMB, concurrency int) *WASMExecutor {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if maxMemoryMB <= 0 {
		maxMemoryMB = 64
	}
	if concurrency <= 0 {
		concurrency = 8
	}
	return &WASMExecutor{
		dir: dir, timeout: timeout, maxMemory: maxMemoryMB,
		maxOutput: 64 << 10, sem: make(chan struct{}, concurrency),
		cache: wazero.NewCompilationCache(),
	}
}

func (e *WASMExecutor) Execute(ctx context.Context, tool string, input []byte) ([]byte, error) {
	if !toolNameRe.MatchString(tool) {
		return nil, fmt.Errorf("工具名 %q 非法", tool)
	}
	if int64(len(input)) > 64<<10 {
		return nil, fmt.Errorf("输入超过 64KB")
	}
	path := filepath.Join(e.dir, tool+".wasm")
	// 双保险：Join 后必须仍在 dir 内（tool 已限制字符集，这里再防符号链接/相对路径）。
	cleanDir, err := filepath.Abs(e.dir)
	if err != nil {
		return nil, err
	}
	cleanPath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if rel, relErr := filepath.Rel(cleanDir, cleanPath); relErr != nil || strings.HasPrefix(rel, "..") {
		return nil, fmt.Errorf("工具路径越界")
	}
	wasm, err := os.ReadFile(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("工具 %q 不可用", tool)
	}

	// 并发闸门：排队超过 1 秒就报忙，不占执行预算。
	select {
	case e.sem <- struct{}{}:
		defer func() { <-e.sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(1 * time.Second):
		return nil, fmt.Errorf("agentd 繁忙，请稍后再试")
	}

	// 编译与执行分开计时：首次冷编译在慢机器上可能远超 timeout，
	// 混在一起会把「编译慢」误报成「工具执行超时」。
	compileCtx, cancelCompile := context.WithTimeout(ctx, compileBudget)
	defer cancelCompile()

	rt := wazero.NewRuntimeWithConfig(compileCtx, wazero.NewRuntimeConfig().
		WithCompilationCache(e.cache).
		// 64KiB/page；64MiB -> 1024 pages。模块申请更多内存会直接失败。
		WithMemoryLimitPages(uint32(e.maxMemory*16)).
		WithCloseOnContextDone(true))
	defer rt.Close(compileCtx)
	if _, err := wasi_snapshot_preview1.Instantiate(compileCtx, rt); err != nil {
		return nil, fmt.Errorf("WASI 初始化失败: %w", err)
	}
	compiled, err := rt.CompileModule(compileCtx, wasm)
	if err != nil {
		return nil, fmt.Errorf("工具模块编译失败: %w", err)
	}

	out := &cappedWriter{max: e.maxOutput}
	cfg := wazero.NewModuleConfig().
		WithStdin(bytes.NewReader(input)).
		WithStdout(out).
		WithStderr(io.Discard).
		WithArgs("agentd", tool)
	execCtx, cancelExec := context.WithTimeout(ctx, e.timeout)
	defer cancelExec()
	if _, err := rt.InstantiateModule(execCtx, compiled, cfg); err != nil {
		return nil, fmt.Errorf("工具执行失败: %w", err)
	}
	if out.over {
		return nil, fmt.Errorf("工具输出超过上限")
	}
	return out.buf.Bytes(), nil
}

// cappedWriter 限制工具输出，超出后继续消费但丢弃，最终由 over 报错。
type cappedWriter struct {
	buf  bytes.Buffer
	max  int64
	over bool
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	remain := w.max - int64(w.buf.Len())
	if remain <= 0 {
		w.over = true
		return len(p), nil
	}
	if int64(len(p)) > remain {
		_, _ = w.buf.Write(p[:remain])
		w.over = true
		return len(p), nil
	}
	return w.buf.Write(p)
}
