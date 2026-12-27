//! agentd 的示例 WASI 工具：把 stdin 原样写到 stdout。
//!
//! 构建（需要 `rustup target add wasm32-wasip1`）：
//! ```bash
//! cd agentd/tools/echo-wasi
//! cargo build --release --target wasm32-wasip1
//! cp target/wasm32-wasip1/release/echo_wasi.wasm ../data/agent-tools/echo.wasm
//! ```

use std::io::{Read, Write};

fn main() {
    let mut input = Vec::new();
    if std::io::stdin().read_to_end(&mut input).is_err() {
        eprintln!("echo-wasi: stdin 读取失败");
        std::process::exit(1);
    }
    let stdout = std::io::stdout();
    let mut lock = stdout.lock();
    if lock.write_all(&input).is_err() || lock.flush().is_err() {
        std::process::exit(1);
    }
}
