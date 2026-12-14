// agentd 是 Agent 工具的独立沙箱进程：只暴露回环/私网 HTTP，凭 AGENTD_TOKEN
// 鉴权，WASM 工具通过 wazero + WASI 执行。服务端通过 AGENTD_ADDR 调用。
package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/agentd"
)

func getv(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func getInt(key string, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil || v <= 0 {
		return def
	}
	return v
}

func main() {
	addr := getv("AGENTD_ADDR", "127.0.0.1:8091")
	token := strings.TrimSpace(os.Getenv("AGENTD_TOKEN"))
	if token == "" {
		slog.Error("AGENTD_TOKEN 未设置：agentd 拒绝启动（服务端与沙箱必须共享同一令牌）")
		os.Exit(1)
	}
	wasmDir := getv("AGENTD_WASM_DIR", "data/agent-tools")
	timeout := time.Duration(getInt("AGENTD_TIMEOUT_SECONDS", 10)) * time.Second
	maxMemory := getInt("AGENTD_MAX_MEMORY_MB", 64)
	concurrency := getInt("AGENTD_MAX_CONCURRENCY", 8)
	allowed := strings.Split(getv("AGENTD_ALLOWED_TOOLS", "echo"), ",")
	for i := range allowed {
		allowed[i] = strings.TrimSpace(allowed[i])
	}

	if host, _, err := net.SplitHostPort(addr); err == nil {
		if ip := net.ParseIP(host); host != "" && (ip == nil || !ip.IsLoopback()) {
			slog.Warn("agentd 监听非回环地址，请确保只在内网/容器网络暴露", "addr", addr)
		}
	}

	executor := agentd.NewWASMExecutor(wasmDir, timeout, maxMemory, concurrency)
	handler := agentd.NewHandler(executor, token, allowed)

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      timeout + 10*time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	slog.Info("agentd listening", "addr", addr, "wasmDir", wasmDir, "tools", strings.Join(allowed, ","),
		"timeout", timeout.String(), "maxMemoryMB", maxMemory, "concurrency", concurrency)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("agentd exited", "err", err.Error())
		os.Exit(1)
	}
}
