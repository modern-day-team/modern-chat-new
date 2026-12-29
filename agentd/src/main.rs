//! agentd 进程入口：读环境变量、预热白名单工具、启动 HTTP 服务、响应 SIGINT/SIGTERM。
//!
//! 与 Go 版 `server/cmd/agentd/main.go` 的环境变量、日志字段、退出码对齐。

use std::process::ExitCode;
use std::sync::Arc;
use std::time::Duration;

use agentd::http::serve;
use agentd::{Config, Handler, WasmExecutor};
use tiny_http::Server;

fn main() -> ExitCode {
    let config = match Config::from_env() {
        Ok(config) => config,
        Err(err) => {
            eprintln!("agentd {err}");
            return ExitCode::FAILURE;
        }
    };

    if let Some(host) = config.non_loopback_host() {
        eprintln!(
            "agentd 监听非回环地址，请确保只在内网/容器网络暴露 addr={} host={}",
            config.addr, host
        );
    }

    let executor = match WasmExecutor::new(
        config.wasm_dir.clone(),
        config.timeout,
        config.max_memory_mb,
        config.max_concurrency,
    ) {
        Ok(executor) => executor,
        Err(err) => {
            eprintln!("agentd 执行器初始化失败: {err}");
            return ExitCode::FAILURE;
        }
    };
    let (warmed, warmup_failed) = executor.warmup(&config.allowed_tools);
    for failure in &warmup_failed {
        eprintln!("agentd 工具预热失败 {failure}");
    }

    let server = match Server::http(&config.addr) {
        Ok(server) => Arc::new(server),
        Err(err) => {
            eprintln!("agentd 监听失败 addr={} err={err}", config.addr);
            return ExitCode::FAILURE;
        }
    };
    eprintln!(
        "agentd listening addr={} wasmDir={} tools={} timeout={}s maxMemoryMB={} concurrency={} warmed={}",
        config.addr,
        config.wasm_dir.display(),
        config.allowed_tools.join(","),
        config.timeout.as_secs(),
        config.max_memory_mb,
        config.max_concurrency,
        warmed,
    );

    let handler = Arc::new(Handler::new(
        Arc::new(executor),
        config.token.clone(),
        &config.allowed_tools,
    ));

    // Ctrl+C / SIGTERM（Unix 由 ctrlc 一并接管）→ unblock，让 recv 循环正常退出。
    let shutdown_server = Arc::clone(&server);
    if let Err(err) = ctrlc::set_handler(move || {
        eprintln!("agentd 收到退出信号，停止接收新请求");
        shutdown_server.unblock();
    }) {
        eprintln!("agentd 信号处理注册失败: {err}");
    }

    let result = serve(server, Arc::clone(&handler));

    // 与 Go 版 `srv.Shutdown(10s)` 对齐：不再接新请求，但让正在跑的工具收尾，
    // 不要把客户端（主服务）正在等的调用直接切断成「agentd 请求失败」。
    let drain = config.timeout + Duration::from_secs(10);
    if !handler.wait_idle(drain) {
        eprintln!(
            "agentd 退出等待超时（{:?}），仍有 {} 个执行未完成，强制退出",
            drain,
            handler.inflight()
        );
    }

    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(err) => {
            eprintln!("agentd exited err={err}");
            ExitCode::FAILURE
        }
    }
}
