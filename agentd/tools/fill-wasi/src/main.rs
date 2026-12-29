//! agentd 的测试用 WASI 工具：按 stdin 里的十进制字节数，分块往 stdout 写 `x`。
//!
//! 存在的意义是覆盖「输出上限」的三种形态（`tests/e2e.rs` 用）：
//! * 恰好 `MAX_OUTPUT` 字节 → 成功；
//! * 略超上限（分块写完最后一笔）→ 报「工具输出超过上限」；
//! * 远超上限（把 agentd 的输出管道写满）→ 同样是「工具输出超过上限」。
//!
//! 构建（需要 `rustup target add wasm32-wasip1`）：
//! ```bash
//! cd agentd/tools/fill-wasi
//! cargo build --release --target wasm32-wasip1
//! ```

use std::io::{Read, Write};

/// 单次写入的块大小：模拟真实工具（libc/标准库）的分块写，而不是一笔写满。
const CHUNK: usize = 4 << 10;

fn main() {
    let mut input = String::new();
    if std::io::stdin().read_to_string(&mut input).is_err() {
        std::process::exit(1);
    }
    let total: usize = match input.trim().parse() {
        Ok(total) => total,
        Err(_) => {
            eprintln!("fill-wasi: stdin 需要十进制字节数");
            std::process::exit(1);
        }
    };

    let chunk = [b'x'; CHUNK];
    let stdout = std::io::stdout();
    let mut lock = stdout.lock();
    let mut written = 0;
    while written < total {
        let take = (total - written).min(CHUNK);
        // 写满 agentd 的管道时并不返回错误，而是把实例直接 trap 掉。
        if lock.write_all(&chunk[..take]).is_err() || lock.flush().is_err() {
            std::process::exit(1);
        }
        written += take;
    }
}
