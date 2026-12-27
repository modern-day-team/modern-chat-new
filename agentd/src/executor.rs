//! Wasmtime + WASI Preview1 工具执行器。
//!
//! 隔离边界与 Go 版 `internal/agentd/executor.go` 保持一致：
//!
//! * 只读 `<wasm_dir>/<tool>.wasm`，工具名正则校验 + 规范化路径前缀双校验；
//! * 输入 ≤64 KiB（stdin），输出 ≤64 KiB（stdout），stderr 丢弃；
//! * 单次执行有线性内存上限、时间预算与并发闸门（排队超过 1s 直接报忙）；
//! * WASI 默认不提供网络与宿主文件系统（不调用 `inherit_*`）。

use std::collections::HashMap;
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Condvar, Mutex};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant, SystemTime};

use wasmtime::{
    Config as WasmConfig, Engine, Linker, Module, Store, StoreLimits, StoreLimitsBuilder,
};
use wasmtime_wasi::p1::{self, WasiP1Ctx};
use wasmtime_wasi::p2::pipe::{MemoryInputPipe, MemoryOutputPipe};
use wasmtime_wasi::{I32Exit, WasiCtxBuilder};

/// 单次调用允许的 stdin 字节数（与 Go 版 64KiB 一致）。
pub const MAX_INPUT: usize = 64 << 10;
/// 单次调用允许的 stdout 字节数（与 Go 版 64KiB 一致）。
pub const MAX_OUTPUT: usize = 64 << 10;
/// stderr 只做吞掉处理，给一个上限避免恶意模块用 stderr 撑爆内存。
const MAX_STDERR: usize = 64 << 10;
/// epoch 递增间隔：超时精度与 CPU 开销的折中。
const EPOCH_TICK: Duration = Duration::from_millis(100);
/// 并发闸门排队等待上限：超时即返回「繁忙」，不占用执行预算。
const QUEUE_WAIT: Duration = Duration::from_secs(1);

/// 工具名规则：`^[a-z0-9_-]{1,64}$`，与 Go 版 `toolNameRe` 逐字符一致。
pub fn valid_tool_name(tool: &str) -> bool {
    !tool.is_empty()
        && tool.len() <= 64
        && tool
            .bytes()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'_' || b == b'-')
}

/// agentd 的可替换执行面：HTTP 层只依赖这个 trait，便于单测与未来接入其他运行时。
pub trait Executor: Send + Sync {
    fn execute(&self, tool: &str, input: &[u8]) -> Result<Vec<u8>, String>;
}

/// 进程内模块缓存条目：mtime + 长度变化即重新编译。
struct Cached {
    modified: Option<SystemTime>,
    len: u64,
    module: Module,
}

/// WASI 上下文 + StoreLimits，作为 `Store` 的宿主状态。
struct State {
    wasi: WasiP1Ctx,
    limits: StoreLimits,
}

pub struct WasmExecutor {
    engine: Engine,
    dir: PathBuf,
    /// 规范化后的模块目录；目录不存在时为 `None`，所有工具按「不可用」处理。
    dir_canonical: Option<PathBuf>,
    timeout: Duration,
    max_memory_bytes: usize,
    max_output: usize,
    gate: Gate,
    cache: Mutex<HashMap<String, Cached>>,
    _epoch: EpochTicker,
}

impl WasmExecutor {
    pub fn new(
        dir: PathBuf,
        timeout: Duration,
        max_memory_mb: usize,
        concurrency: usize,
    ) -> Result<Self, String> {
        let timeout = if timeout.is_zero() {
            Duration::from_secs(10)
        } else {
            timeout
        };
        let max_memory_mb = if max_memory_mb == 0 {
            64
        } else {
            max_memory_mb
        };
        let concurrency = if concurrency == 0 { 8 } else { concurrency };

        let mut config = WasmConfig::new();
        // 超时靠 epoch 中断：后台线程每 100ms 递增，store 上按预算设 deadline。
        config.epoch_interruption(true);
        // 不生成 wasm 回溯：错误信息里不带宿主路径，也不把模块内部结构写进日志。
        config.wasm_backtrace_max_frames(None);
        let engine = Engine::new(&config).map_err(|e| format!("Wasmtime 引擎初始化失败: {e}"))?;

        let dir_canonical = fs::canonicalize(&dir).ok().or_else(|| {
            // 目录可能还没建：退化成绝对路径，工具一律按「不可用」处理。
            fs::canonicalize(dir.parent().unwrap_or(Path::new(".")))
                .ok()
                .map(|parent| parent.join(dir.file_name().unwrap_or_default()))
        });

        let epoch = EpochTicker::start(engine.clone());
        Ok(Self {
            engine,
            dir,
            dir_canonical,
            timeout,
            max_memory_bytes: max_memory_mb * 1024 * 1024,
            max_output: MAX_OUTPUT,
            gate: Gate::new(concurrency),
            cache: Mutex::new(HashMap::new()),
            _epoch: epoch,
        })
    }

    /// 模块目录（原样保留，用于日志）。
    pub fn dir(&self) -> &Path {
        &self.dir
    }

    /// 单次执行预算。
    pub fn timeout(&self) -> Duration {
        self.timeout
    }

    /// 启动预热：把白名单工具预先编译进缓存，首次调用不再付编译成本。
    ///
    /// 返回成功预热的工具数；失败只记录到 `failed` 里，不影响进程启动
    /// （模块可以稍后再放进目录，下一次调用会重新编译）。
    pub fn warmup(&self, tools: &[String]) -> (usize, Vec<String>) {
        let mut ok = 0;
        let mut failed = Vec::new();
        for tool in tools {
            let result = self
                .tool_path(tool)
                .and_then(|path| self.module_for(&path, tool))
                .map(|_| ());
            match result {
                Ok(()) => ok += 1,
                Err(err) => failed.push(format!("{tool}: {err}")),
            }
        }
        (ok, failed)
    }

    /// `tool` 对应的规范化绝对路径；哈希后的路径必须仍在模块目录内。
    fn tool_path(&self, tool: &str) -> Result<PathBuf, String> {
        let dir = self
            .dir_canonical
            .as_ref()
            .ok_or_else(|| format!("工具 \"{tool}\" 不可用"))?;
        let path = fs::canonicalize(dir.join(format!("{tool}.wasm")))
            .map_err(|_| format!("工具 \"{tool}\" 不可用"))?;
        if !path.starts_with(dir) {
            return Err("工具路径越界".to_owned());
        }
        Ok(path)
    }

    fn module_for(&self, path: &Path, tool: &str) -> Result<Module, String> {
        let meta = fs::metadata(path).map_err(|_| format!("工具 \"{tool}\" 不可用"))?;
        let modified = meta.modified().ok();
        let len = meta.len();
        {
            let cache = self.cache.lock().unwrap_or_else(|e| e.into_inner());
            if let Some(hit) = cache.get(tool)
                && hit.modified == modified
                && hit.len == len
            {
                return Ok(hit.module.clone());
            }
        }

        let wasm = fs::read(path).map_err(|_| format!("工具 \"{tool}\" 不可用"))?;
        let module = match Module::new(&self.engine, &wasm[..]) {
            Ok(module) => module,
            Err(err) => {
                // 编译失败必须清掉旧条目：不能因为「新模块坏了」继续跑旧版本。
                self.cache
                    .lock()
                    .unwrap_or_else(|e| e.into_inner())
                    .remove(tool);
                return Err(format!("工具模块编译失败: {err}"));
            }
        };
        let mut cache = self.cache.lock().unwrap_or_else(|e| e.into_inner());
        cache.insert(
            tool.to_owned(),
            Cached {
                modified,
                len,
                module: module.clone(),
            },
        );
        Ok(module)
    }

    /// 一次执行的完整流程：闸门 → 编译缓存 → WASI 实例 → 限时限内存 → 输出截断。
    fn run(&self, tool: &str, path: &Path, input: &[u8]) -> Result<Vec<u8>, String> {
        let module = self.module_for(path, tool)?;

        let stdout = MemoryOutputPipe::new(self.max_output + 1);
        let stderr = MemoryOutputPipe::new(MAX_STDERR);
        let wasi = WasiCtxBuilder::new()
            .args(&["agentd", tool])
            .stdin(MemoryInputPipe::new(input.to_vec()))
            .stdout(stdout.clone())
            .stderr(stderr)
            // 刻意不 inherit_*：WASI 侧不提供宿主环境变量、stdin/stdout 与文件系统。
            .build_p1();

        let limits = StoreLimitsBuilder::new()
            .memory_size(self.max_memory_bytes)
            .build();
        let mut store = Store::new(&self.engine, State { wasi, limits });
        store.limiter(|state| &mut state.limits);
        store.set_epoch_deadline(self.timeout_ticks());

        let mut linker: Linker<State> = Linker::new(&self.engine);
        p1::add_to_linker_sync(&mut linker, |state: &mut State| &mut state.wasi)
            .map_err(|e| format!("WASI 初始化失败: {e}"))?;

        let started = Instant::now();
        // 保留 wasmtime::Error（而非字符串），才能对
        // `proc_exit` 的 I32Exit 做类型回落，区分“正常退出”与真实失败。
        let outcome: wasmtime::Result<()> = (|| {
            let instance = linker.instantiate(&mut store, &module)?;
            let start = instance.get_typed_func::<(), ()>(&mut store, "_start")?;
            start.call(&mut store, ())
        })();
        let elapsed = started.elapsed();

        // 输出超限优先于其他错误：模块可能因为 stdout 写满而 trap，
        // 这时真正有诊断价值的结论是「输出超过上限」。
        let out = stdout.contents();
        if out.len() > self.max_output {
            return Err("工具输出超过上限".to_owned());
        }

        match outcome {
            Ok(()) => Ok(out.to_vec()),
            Err(err) => {
                // `proc_exit(0)` 是 WASI 的正常退出方式，等价于成功结束。
                if let Some(exit) = exit_status(&err) {
                    if exit == 0 {
                        return Ok(out.to_vec());
                    }
                    return Err(format!("工具执行失败: Exited with i32 exit status {exit}"));
                }
                if elapsed >= self.timeout {
                    return Err("工具执行超时".to_owned());
                }
                Err(format!("工具执行失败: {err}"))
            }
        }
    }

    /// epoch 是 100ms 一格：向上取整再加 1 格，保证中断不早于预算。
    fn timeout_ticks(&self) -> u64 {
        let millis = self.timeout.as_millis() as u64;
        millis.div_ceil(EPOCH_TICK.as_millis() as u64) + 1
    }
}

impl Executor for WasmExecutor {
    fn execute(&self, tool: &str, input: &[u8]) -> Result<Vec<u8>, String> {
        if !valid_tool_name(tool) {
            return Err(format!("工具名 \"{tool}\" 非法"));
        }
        if input.len() > MAX_INPUT {
            return Err("输入超过 64KB".to_owned());
        }
        let path = self.tool_path(tool)?;
        if !self.gate.acquire(QUEUE_WAIT) {
            return Err("agentd 繁忙，请稍后再试".to_owned());
        }
        let result = self.run(tool, &path, input);
        self.gate.release();
        result
    }
}

/// 从执行错误里取出 WASI 退出码。
///
/// `I32Exit` 由 `wasmtime-wasi` 在 `proc_exit` 时抛出；`wasmtime::Error` 是
/// `anyhow::Error` 的别名，可直接回落具体类型。
fn exit_status(err: &wasmtime::Error) -> Option<i32> {
    err.downcast_ref::<I32Exit>().map(|exit| exit.0)
}

/// 并发闸门：`capacity` 个名额，排队超过 `wait` 直接失败（不无限等）。
struct Gate {
    state: Mutex<usize>,
    ready: Condvar,
    capacity: usize,
}

impl Gate {
    fn new(capacity: usize) -> Self {
        Self {
            state: Mutex::new(0),
            ready: Condvar::new(),
            capacity,
        }
    }

    fn acquire(&self, wait: Duration) -> bool {
        let deadline = Instant::now() + wait;
        let mut running = self.state.lock().unwrap_or_else(|e| e.into_inner());
        while *running >= self.capacity {
            let now = Instant::now();
            if now >= deadline {
                return false;
            }
            let (guard, _) = self
                .ready
                .wait_timeout(running, deadline - now)
                .unwrap_or_else(|e| e.into_inner());
            running = guard;
        }
        *running += 1;
        true
    }

    fn release(&self) {
        let mut running = self.state.lock().unwrap_or_else(|e| e.into_inner());
        *running -= 1;
        drop(running);
        self.ready.notify_one();
    }

    #[cfg(test)]
    fn active(&self) -> usize {
        *self.state.lock().unwrap_or_else(|e| e.into_inner())
    }
}

/// epoch 后台递增线程：进程生命周期内持续运行，Drop 时停止。
struct EpochTicker {
    stop: Arc<AtomicBool>,
    handle: Option<JoinHandle<()>>,
}

impl EpochTicker {
    fn start(engine: Engine) -> Self {
        let stop = Arc::new(AtomicBool::new(false));
        let flag = Arc::clone(&stop);
        let handle = thread::Builder::new()
            .name("agentd-epoch".to_owned())
            .spawn(move || {
                while !flag.load(Ordering::Relaxed) {
                    thread::sleep(EPOCH_TICK);
                    engine.increment_epoch();
                }
            })
            .ok();
        Self { stop, handle }
    }
}

impl Drop for EpochTicker {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::Relaxed);
        if let Some(handle) = self.handle.take() {
            let _ = handle.join();
        }
    }
}

/// 供其他模块单测用的桩执行器：不加载真实 WASM，避免测试依赖 wasm32 构建产物。
#[cfg(test)]
pub mod tests_support {
    use super::Executor;

    pub struct StubExecutor;

    impl Executor for StubExecutor {
        fn execute(&self, tool: &str, input: &[u8]) -> Result<Vec<u8>, String> {
            if tool == "boom" {
                return Err("工具执行失败".to_owned());
            }
            Ok(input.to_vec())
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn executor(concurrency: usize) -> WasmExecutor {
        WasmExecutor::new(
            std::env::temp_dir().join("agentd-rs-test-tools"),
            Duration::from_secs(2),
            64,
            concurrency,
        )
        .expect("引擎可初始化")
    }

    #[test]
    fn 工具名规则与_go_版一致() {
        for ok in ["echo", "a", "ok_tool-2", &"a".repeat(64)] {
            assert!(valid_tool_name(ok), "{ok} 应当合法");
        }
        for bad in ["", "Echo", "echo.x", "a b", "..", &"a".repeat(65), "工具"] {
            assert!(!valid_tool_name(bad), "{bad} 应当非法");
        }
    }

    #[test]
    fn 非法工具名与超长输入在执行前被拒绝() {
        let ex = executor(1);
        assert!(ex.execute("Echo", b"x").is_err());
        let oversized = vec![b'x'; MAX_INPUT + 1];
        assert_eq!(ex.execute("echo", &oversized).unwrap_err(), "输入超过 64KB");
    }

    #[test]
    fn 目录不存在时工具不可用() {
        let ex = executor(1);
        let err = ex.execute("echo", b"hi").unwrap_err();
        assert!(err.starts_with("工具 \"echo\" 不可用"), "{err}");
    }

    #[test]
    fn 预热在目录缺失时不报错只记录失败() {
        let ex = executor(1);
        let (ok, failed) = ex.warmup(&["echo".to_owned()]);
        assert_eq!(ok, 0);
        assert_eq!(failed.len(), 1);
        assert!(failed[0].starts_with("echo: "), "{}", failed[0]);
    }

    #[test]
    fn 闸门满时一秒内返回繁忙() {
        let ex = executor(1);
        assert!(ex.gate.acquire(Duration::from_millis(10)));
        let started = Instant::now();
        assert!(!ex.gate.acquire(Duration::from_millis(100)));
        assert!(started.elapsed() >= Duration::from_millis(90));
        ex.gate.release();
        assert_eq!(ex.gate.active(), 0);
        assert!(ex.gate.acquire(Duration::from_millis(10)));
    }

    #[test]
    fn 超时预算按_epoch_格数向上取整() {
        let ex =
            WasmExecutor::new(std::env::temp_dir(), Duration::from_millis(250), 64, 1).unwrap();
        assert_eq!(ex.timeout_ticks(), 3 + 1);
        let ex = WasmExecutor::new(std::env::temp_dir(), Duration::from_secs(10), 64, 1).unwrap();
        assert_eq!(ex.timeout_ticks(), 100 + 1);
    }
}
