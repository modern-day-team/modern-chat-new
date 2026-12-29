//! agentd（Rust + Wasmtime 版）——Agent 工具的独立 WASM 沙箱进程。
//!
//! 与 Go 版 `server/cmd/agentd` 保持**完全相同的进程边界与 HTTP 契约**：
//!
//! * 只监听回环/内网，凭 `AGENTD_TOKEN` Bearer 鉴权；
//! * `GET /healthz` 免鉴权探活；
//! * `GET /metrics` 需鉴权，导出 `agentd_tool_total` / `agentd_tool_errors` /
//!   `agentd_active`（Prometheus 文本格式）；
//! * `POST /v1/execute`（`{tool, input}`）执行白名单内的 WASI 模块；工具失败
//!   一律 200 + `{ok:false,error}`，避免调用方把工具失败当传输失败重试。
//!
//! 因此主服务（Go）不需要任何改动即可切换到这个实现：`AGENTD_ADDR` 指向
//! Rust 版即可，这是把它作为「引入 Rust 的第一个试点」的前提。
//!
//! 与 Go 版的差异（有意为之，均在 `agentd/README.md` 中记录）：
//! * 模块在进程内按 mtime 缓存，启动时预热白名单工具（Go 版每次执行都重新编译）；
//! * 执行超时走 Wasmtime epoch 中断，而不是 context 取消；
//! * 内存上限走 `StoreLimits`（每 store 线性内存上限），不是 RuntimeConfig pages。

pub mod config;
pub mod executor;
pub mod http;
pub mod metrics;

pub use config::Config;
pub use executor::{Executor, MAX_INPUT, MAX_OUTPUT, WasmExecutor, valid_tool_name};
pub use http::Handler;
pub use metrics::Metrics;
