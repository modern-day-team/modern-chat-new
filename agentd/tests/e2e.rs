//! agentd 端到端测试：
//!
//! 1. HTTP 契约（与 Go 版逐项对齐的状态码 / 响应体 / 鉴权），用桩执行器，不依赖 WASM；
//! 2. 真实 WASI 模块执行（需要先构建 `tools/echo-wasi`，CI 会构建；本地缺失时跳过并打印）；
//! 3. 输出上限的三种形态（`tools/fill-wasi`，同样缺失时跳过）；
//! 4. `proc_exit` 语义（手写的最小 WASI 模块，零退为成功、非零退为失败）；
//! 5. 执行超时（手写的最小 WASI 模块，导出死循环 `_start`），验证 epoch 中断生效。

use std::io::{BufReader, Read, Write};
use std::net::TcpStream;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::{Duration, Instant};

use agentd::executor::Executor;
use agentd::{Handler, WasmExecutor};
use tiny_http::Server;

/// 只做回显的桩执行器：HTTP 层测试不关心真实 WASM。
struct Stub;

impl Executor for Stub {
    fn execute(&self, _tool: &str, input: &[u8]) -> Result<Vec<u8>, String> {
        Ok(input.to_vec())
    }
}

fn start(token: &str) -> u16 {
    let server = Arc::new(Server::http("127.0.0.1:0").expect("随机端口可监听"));
    let port = server.server_addr().to_ip().expect("绑定的是 IP:0").port();
    let handler = Arc::new(Handler::new(
        Arc::new(Stub),
        token.to_owned(),
        &["echo".to_owned()],
    ));
    std::thread::spawn(move || {
        let _ = agentd::http::serve(server, handler);
    });
    port
}

/// 发一个原始 HTTP/1.1 请求并读完整响应（请求带 `Connection: close`）。
fn call(port: u16, request: String) -> String {
    let mut stream = TcpStream::connect(("127.0.0.1", port)).expect("可连接");
    stream.write_all(request.as_bytes()).expect("可写入");
    stream.flush().expect("可刷新");
    let mut response = String::new();
    BufReader::new(stream)
        .read_to_string(&mut response)
        .expect("可读完整响应");
    response
}

fn simple(port: u16, method: &str, path: &str, token: Option<&str>) -> String {
    let auth = token
        .map(|t| format!("Authorization: Bearer {t}\r\n"))
        .unwrap_or_default();
    call(
        port,
        format!("{method} {path} HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n{auth}\r\n"),
    )
}

fn execute(port: u16, token: Option<&str>, body: &str) -> String {
    let auth = token
        .map(|t| format!("Authorization: Bearer {t}\r\n"))
        .unwrap_or_default();
    call(
        port,
        format!(
            "POST /v1/execute HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\
             Content-Type: application/json\r\nContent-Length: {}\r\n{auth}\r\n{body}",
            body.len()
        ),
    )
}

fn status(response: &str) -> u16 {
    response
        .split(' ')
        .nth(1)
        .and_then(|s| s.parse().ok())
        .unwrap_or_else(|| panic!("响应行无法解析: {response:?}"))
}

fn body(response: &str) -> &str {
    response
        .split_once("\r\n\r\n")
        .map(|(_, body)| body)
        .unwrap_or("")
}

#[test]
fn healthz_免鉴权() {
    let port = start("t0ken");
    let response = simple(port, "GET", "/healthz", None);
    assert_eq!(status(&response), 200);
    assert_eq!(body(&response), r#"{"status":"ok"}"#);
    assert_eq!(status(&simple(port, "POST", "/healthz", None)), 405);
}

#[test]
fn metrics_需要鉴权且导出三个指标() {
    let port = start("t0ken");
    assert_eq!(status(&simple(port, "GET", "/metrics", None)), 401);
    assert_eq!(status(&simple(port, "GET", "/metrics", Some("wrong"))), 401);

    let response = simple(port, "GET", "/metrics", Some("t0ken"));
    assert_eq!(status(&response), 200);
    assert!(
        body(&response).contains("agentd_tool_total"),
        "{}",
        body(&response)
    );
    assert!(
        body(&response).contains("agentd_tool_errors"),
        "{}",
        body(&response)
    );
    assert!(
        body(&response).contains("agentd_active"),
        "{}",
        body(&response)
    );
}

#[test]
fn execute_鉴权_白名单与_请求体校验() {
    let port = start("t0ken");
    let ok_body = r#"{"tool":"echo","input":"hello"}"#;

    assert_eq!(status(&execute(port, None, ok_body)), 401);
    assert_eq!(status(&execute(port, Some("wrong"), ok_body)), 401);
    assert_eq!(
        status(&execute(
            port,
            Some("t0ken"),
            r#"{"tool":"other","input":"x"}"#
        )),
        403,
        "白名单外的工具必须 403"
    );
    assert_eq!(
        status(&execute(
            port,
            Some("t0ken"),
            r#"{"tool":"echo","input":"x","extra":1}"#
        )),
        400,
        "未知字段必须拒绝"
    );
    assert_eq!(status(&execute(port, Some("t0ken"), "{not json")), 400);
    assert_eq!(
        status(&simple(port, "GET", "/v1/execute", Some("t0ken"))),
        405
    );
    assert_eq!(status(&simple(port, "GET", "/nope", Some("t0ken"))), 404);

    let response = execute(port, Some("t0ken"), ok_body);
    assert_eq!(status(&response), 200);
    assert_eq!(
        body(&response),
        r#"{"ok":true,"output":"hello","error":""}"#
    );
}

#[test]
fn execute_成功后_metrics_计数递增() {
    let port = start("t0ken");
    let before = simple(port, "GET", "/metrics", Some("t0ken"));
    assert!(
        body(&before).contains("agentd_tool_total 0"),
        "{}",
        body(&before)
    );

    assert_eq!(
        status(&execute(
            port,
            Some("t0ken"),
            r#"{"tool":"echo","input":"x"}"#
        )),
        200
    );

    let after = simple(port, "GET", "/metrics", Some("t0ken"));
    assert!(
        body(&after).contains("agentd_tool_total 1"),
        "{}",
        body(&after)
    );
    assert!(
        body(&after).contains("agentd_tool_errors 0"),
        "{}",
        body(&after)
    );
    assert!(body(&after).contains("agentd_active 0"), "{}", body(&after));
}

fn temp_dir_with(name: &str) -> PathBuf {
    // 用 cargo 给的 `target/tmp`，而不是系统 Temp：后者在部分环境（被清理工具接管、
    // 权限被改过、或与 gcc 的临时文件争用）会直接 EACCES，让测试看起来像是代码问题。
    let dir = PathBuf::from(env!("CARGO_TARGET_TMPDIR")).join(format!("agentd-rs-{name}"));
    let _ = std::fs::remove_dir_all(&dir);
    std::fs::create_dir_all(&dir).expect("可创建临时目录");
    dir
}

/// 找一个已构建的示例工具（`tools/<tool>-wasi`）；本地没构建、又没给
/// `AGENTD_TEST_WASM_DIR` 时返回 `None`。
fn locate_wasm(tool: &str) -> Option<PathBuf> {
    if let Ok(dir) = std::env::var("AGENTD_TEST_WASM_DIR") {
        let path = PathBuf::from(dir).join(format!("{tool}.wasm"));
        if path.is_file() {
            return Some(path);
        }
    }
    ["release", "debug"]
        .into_iter()
        .map(|profile| {
            PathBuf::from(format!(
                "tools/{tool}-wasi/target/wasm32-wasip1/{profile}/{tool}-wasi.wasm"
            ))
        })
        .find(|path| path.is_file())
}

/// 把某工具模块拷进独立目录并建好执行器。
fn executor_with_tool(
    tool: &str,
    source: &Path,
    timeout: Duration,
    concurrency: usize,
) -> WasmExecutor {
    let dir = temp_dir_with(tool);
    std::fs::copy(source, dir.join(format!("{tool}.wasm"))).expect("可复制模块");
    WasmExecutor::new(dir, timeout, 64, concurrency).expect("执行器可初始化")
}

#[test]
fn wasi_模块端到端执行() {
    let Some(wasm) = locate_wasm("echo") else {
        eprintln!(
            "跳过 echo 端到端：未找到 tools/echo-wasi 的 wasm32-wasip1 产物（\
             先执行 cargo build --release --target wasm32-wasip1）"
        );
        return;
    };
    let executor = executor_with_tool("echo", &wasm, Duration::from_secs(5), 2);
    let (warmed, failed) = executor.warmup(&["echo".to_owned()]);
    assert_eq!(warmed, 1, "预热失败: {failed:?}");

    assert_eq!(
        executor.execute("echo", b"hello wasm").unwrap(),
        b"hello wasm".to_vec()
    );

    // 输入上限内（64KiB）必须完整回显。
    let max_input = vec![b'a'; agentd::MAX_INPUT];
    assert_eq!(
        executor.execute("echo", &max_input).unwrap().len(),
        agentd::MAX_INPUT
    );
}

#[test]
fn 输出上限的三种形态() {
    let Some(wasm) = locate_wasm("fill") else {
        eprintln!(
            "跳过输出上限：未找到 tools/fill-wasi 的 wasm32-wasip1 产物（\
             先执行 cargo build --release --target wasm32-wasip1）"
        );
        return;
    };
    let executor = executor_with_tool("fill", &wasm, Duration::from_secs(10), 2);

    // 1) 恰好等于上限：必须成功（分块写也不能被算成超限）。
    let exact = agentd::MAX_OUTPUT.to_string();
    assert_eq!(
        executor.execute("fill", exact.as_bytes()).unwrap().len(),
        agentd::MAX_OUTPUT
    );

    // 2) 略超上限（最后一笔分块写落进管道）：必须报「超限」，
    //    而不是被管道容量顶成「工具执行失败」。
    let over = (agentd::MAX_OUTPUT + 4096).to_string();
    assert_eq!(
        executor.execute("fill", over.as_bytes()).unwrap_err(),
        "工具输出超过上限"
    );

    // 3) 远超上限（把整个输出管道写满导致 trap）：诊断结论同样是「超限」。
    let flood = (4 << 20).to_string();
    assert_eq!(
        executor.execute("fill", flood.as_bytes()).unwrap_err(),
        "工具输出超过上限"
    );
}

/// 手写的最小 WASI 模块：`proc_exit(<code>)`，用来验证退出码语义。
///
/// 等价 WAT：
/// ```wat
/// (module
///   (import "wasi_snapshot_preview1" "proc_exit" (func $exit (param i32)))
///   (func (export "_start") i32.const <code> call $exit))
/// ```
fn proc_exit_wasm(code: u8) -> Vec<u8> {
    let mut wasm = vec![
        0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, // magic + version
        // type: [(i32) -> (), () -> ()]
        0x01, 0x08, 0x02, 0x60, 0x01, 0x7f, 0x00, 0x60, 0x00, 0x00,
        // import: wasi_snapshot_preview1.proc_exit，类型 0
        0x02, 0x24, 0x01, 0x16,
    ];
    wasm.extend_from_slice(b"wasi_snapshot_preview1");
    wasm.extend_from_slice(&[0x09]);
    wasm.extend_from_slice(b"proc_exit");
    wasm.extend_from_slice(&[
        0x00, 0x00, // kind=func, typeidx=0
        // types: 一个函数，类型 1
        0x03, 0x02, 0x01, 0x01,
        // memory: 1 页（WASI p1 要求导出 `memory`，否则实例化就失败）
        0x05, 0x03, 0x01, 0x00, 0x01,
        // export: "_start" -> func 1（导入占 index 0）
        0x07, 0x13, 0x02, 0x06, b'_', b's', b't', b'a', b'r', b't', 0x00, 0x01,
        // export: "memory" -> memory 0
        0x06, b'm', b'e', b'm', b'o', b'r', b'y', 0x02, 0x00,
        // code: i32.const <code>; call 0; end
        0x0a, 0x08, 0x01, 0x06, 0x00, 0x41, code, 0x10, 0x00, 0x0b,
    ]);
    wasm
}

#[test]
fn proc_exit_零退出视为成功() {
    let dir = temp_dir_with("exit0");
    std::fs::write(dir.join("exit0.wasm"), proc_exit_wasm(0)).expect("可写入模块");
    let executor = WasmExecutor::new(dir, Duration::from_secs(5), 64, 1).expect("执行器可初始化");
    assert_eq!(executor.execute("exit0", b"").unwrap(), Vec::<u8>::new());
}

#[test]
fn proc_exit_非零退出报执行失败() {
    let dir = temp_dir_with("exit1");
    std::fs::write(dir.join("exit1.wasm"), proc_exit_wasm(1)).expect("可写入模块");
    let executor = WasmExecutor::new(dir, Duration::from_secs(5), 64, 1).expect("执行器可初始化");
    assert_eq!(
        executor.execute("exit1", b"").unwrap_err(),
        "工具执行失败: Exited with i32 exit status 1"
    );
}

/// 最小 WASI“死循环”模块：导出 `_start`，函数体是 `loop br 0 end`。
///
/// 手工构造的二进制，避免测试依赖额外工具链：
/// type(void->void) + function + export(_start) + code(loop br 0 end)。
const SPIN_WASM: &[u8] = &[
    0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, // magic + version
    0x01, 0x04, 0x01, 0x60, 0x00, 0x00, // type: () -> ()
    0x03, 0x02, 0x01, 0x00, // function: func 0 使用 type 0
    0x07, 0x0a, 0x01, 0x06, b'_', b's', b't', b'a', b'r', b't', 0x00, 0x00, // export: _start
    // code: locals 0 + `loop br 0 end` + func end（两个 end：一个关 loop，一个关函数）
    0x0a, 0x09, 0x01, 0x07, 0x00, 0x03, 0x40, 0x0c, 0x00, 0x0b, 0x0b,
];

#[test]
fn 死循环工具被执行超时中断() {
    let dir = temp_dir_with("spin");
    std::fs::write(dir.join("spin.wasm"), SPIN_WASM).expect("可写入模块");

    let executor =
        WasmExecutor::new(dir, Duration::from_millis(200), 64, 1).expect("执行器可初始化");
    let started = Instant::now();
    let err = executor.execute("spin", b"").unwrap_err();
    assert_eq!(err, "工具执行超时", "epoch 中断必须生效，实际错误: {err}");
    assert!(
        started.elapsed() < Duration::from_secs(10),
        "必须在预算附近返回"
    );
}

#[test]
fn 模块编译失败会报错并丢掉缓存() {
    let dir = temp_dir_with("broken");
    std::fs::write(dir.join("broken.wasm"), b"not a wasm module").expect("可写入模块");

    let executor =
        WasmExecutor::new(dir.clone(), Duration::from_secs(2), 64, 1).expect("执行器可初始化");
    let first = executor.execute("broken", b"").unwrap_err();
    assert!(first.starts_with("工具模块编译失败"), "{first}");
    // 换成合法模块后必须能立刻生效（失败不留下陈旧缓存）。
    std::fs::write(dir.join("broken.wasm"), SPIN_WASM).expect("可覆盖模块");
    let second = executor.execute("broken", b"").unwrap_err();
    assert_eq!(second, "工具执行超时", "{second}");
}
