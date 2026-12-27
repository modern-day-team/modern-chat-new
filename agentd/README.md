# agentd（Rust + Wasmtime 版，试点）

ModernChat 的 Agent 工具沙箱进程，用 **Rust + Wasmtime** 重写了原有的 Go + wazero 实现。

之所以拿它当「引入 Rust 的第一个试点」，是因为它的边界最干净、收益最直接：

- **契约已是现成的**：Go 版 `server/cmd/agentd` 与主服务之间只有 3 个 HTTP 端点 + 1 个共享令牌，主服务通过 `AGENTD_ADDR` 调用。Rust 版只要照抄这个面，**主服务零改动**即可切换，试点不碰聊天主链路。
- **隔离天然在进程外**：沙箱工具与 Hub 的消息分发不在同一进程，Rust 版崩溃/卡死不会传染服务端。
- **Wasmtime 是这块最成熟的选择**：持续维护、epoch 中断（硬超时）、`StoreLimits`（内存上限）、编译缓存/AOT 都在标准用法里。
- **风险可控**：白名单默认只有 `echo`，且 `sandbox_echo` 在工具注册表里是 `external` 风险，必须人类审批才执行；不通过就整条链路回退到 Go 版（同一个 `AGENTD_ADDR`）。

## 与 Go 版逐项对齐的契约

| 项 | 行为 |
|---|---|
| 监听 | 默认 `127.0.0.1:8091`（`AGENTD_ADDR`），只应绑回环/内网 |
| 鉴权 | `Authorization: Bearer $AGENTD_TOKEN`，常量时间比较；令牌为空拒绝启动 |
| `GET /healthz` | 免鉴权，`{"status":"ok"}`；其他方法 `405` |
| `GET /metrics` | 需鉴权（与 Go 版一致，任意方法都导出）；`text/plain; version=0.0.4` |
| `POST /v1/execute` | 需鉴权，请求体 `{"tool","input"}`，未知字段 `400` |
| 工具失败 | 一律 `200` + `{"ok":false,"output":"","error":"..."}`，避免调用方按传输失败重试 |
| 白名单外工具 | `403 tool not allowed` |
| 输入超限 | `413 input too large`（≤64 KiB） |
| 指标 | `agentd_tool_total` / `agentd_tool_errors` / `agentd_active`，同名同义 |
| 环境变量 | `AGENTD_TOKEN` / `AGENTD_ADDR` / `AGENTD_WASM_DIR` / `AGENTD_TIMEOUT_SECONDS` / `AGENTD_MAX_MEMORY_MB` / `AGENTD_MAX_CONCURRENCY` / `AGENTD_ALLOWED_TOOLS` |
| 默认值 | 与 Go 版一致：`data/agent-tools`、10s、64 MiB、8 路、`echo` |

响应体里 `Server: tiny-http (Rust)` 头是唯一可见的差异，协议本身不变。

## 构建与运行

前置：Rust ≥1.94（Wasmtime 47 的 MSRV）与一份 C 工具链（`wasmtime-fiber` 的构建脚本需要 `cc` + `make`）。

```bash
cd agentd
cargo build --release                     # 产物：target/release/agentd

mkdir -p /var/lib/modernchat/agent-tools
# 示例工具（WASI 模块，stdin 进、stdout 出）
rustup target add wasm32-wasip1
cargo build --release --target wasm32-wasip1 \
  --manifest-path tools/echo-wasi/Cargo.toml
cp tools/echo-wasi/target/wasm32-wasip1/release/echo-wasi.wasm \
   /var/lib/modernchat/agent-tools/echo.wasm

AGENTD_TOKEN='<与主服务一致的随机串>' \
AGENTD_ADDR=127.0.0.1:8091 \
AGENTD_WASM_DIR=/var/lib/modernchat/agent-tools \
AGENTD_ALLOWED_TOOLS=echo \
./target/release/agentd
```

### Windows 本地构建（踩过的坑）

CI 跑的是 Linux，本地想在 Windows 上跑测试按下面来（都不是代码问题，是工具链行为）：

- 没有 MSVC 的 `cl.exe` 时用 MinGW：`cargo +stable-x86_64-pc-windows-gnu ...`，示例工具也要给这个 toolchain 装 target：`rustup target add wasm32-wasip1 --toolchain stable-x86_64-pc-windows-gnu`。
- `wasmtime-fiber` 的 `cc` 编译在 MinGW 下会报 `Cannot create temporary file …: Permission denied` 并**以 `0xc0000409` 退出**——加 `CFLAGS=-pipe` 让 gcc 走管道、不落临时文件即可：

```powershell
$env:CC='gcc'; $env:CFLAGS='-pipe'
cargo +stable-x86_64-pc-windows-gnu test --all-targets
```

- 测试与编译都不写系统 Temp（单测用 `target/tmp`，集成测试用 `CARGO_TARGET_TMPDIR`），系统 Temp 被清理工具接管时也不会误报失败。

主服务侧不需要任何改动：

```bash
AGENTD_ADDR=127.0.0.1:8091
AGENTD_TOKEN=<同一随机串>
AGENTD_TIMEOUT_SECONDS=15
```

回退同样简单：把 `AGENTD_ADDR` 指回 Go 版，或直接停掉 Rust 进程（`sandbox_echo` 会返回「agentd 未配置」，内置 `conv_search` / `conv_send` 不受影响）。

## 写一个工具模块

工具 = 一个 WASI 模块，文件名必须等于工具名（`<tool>.wasm`，`[a-z0-9_-]{1,64}`）：

- **stdin**：调用参数（JSON 或纯文本，≤64 KiB）；
- **stdout**：工具结果（≤64 KiB，超出整次调用判失败）；
- **stderr**：丢弃（只在内存里留前 64 KiB，绝不进日志，避免工具把正文写进日志）；
- **入口**：`_start`，`proc_exit(0)` 视为成功结束；
- **能力**：WASI 默认没有网络、没有宿主文件系统、没有环境变量继承。

```rust
// tools/echo-wasi/src/main.rs 的最小形态
use std::io::{Read, Write};
fn main() {
    let mut input = Vec::new();
    std::io::stdin().read_to_end(&mut input).unwrap();
    std::io::stdout().write_all(&input).unwrap();
}
```

Go 等其他语言产出的 WASI 模块（`GOOS=wasip1 GOARCH=wasm`）同样可以直接放进来，上一行的 Go 版部署说明照旧有效。

## 与 Go 版的有意差异

| 项 | Go + wazero | Rust + Wasmtime |
|---|---|---|
| 模块加载 | 每次执行都从磁盘读 + 重新编译 | 进程内按 `mtime + 长度` 缓存 **`InstancePre`**（编译 + 导入链接一起缓存）；启动时**预热**白名单工具；模块替换后下一次调用自动重编译，**不用重启** |
| 并发冷启动 | 每路请求各自编译 | 每工具一把编译锁：8 路并发首次调用只编译**一次**，其余线程排队后命中缓存 |
| 编译失败 | 每次执行都失败 | 失败的那一次报错并**清掉旧缓存**，不会继续跑旧版本（编译/链接失败同样清） |
| 超时 | `context` 取消（`WithCloseOnContextDone`） | Wasmtime epoch 中断，后台每 100ms 递增一格；`tools::timeout_ticks` 向上取整，实际中断不早于预算，精度约 100ms |
| 内存上限 | `WithMemoryLimitPages`（64 MiB/1024 pages） | `StoreLimitsBuilder::memory_size`（每 store 线性内存上限） |
| 编译超时 | 独立 30s 预算 | 没有独立编译超时：编译发生在首次调用/预热，管理员放置模块即可控；预热失败只告警不阻塞启动 |
| 并发 | HTTP 无上限 + 8 路闸门 + 1s 排队 | 同左：每请求一线程 + 8 路闸门 + 1s 排队后返回「agentd 繁忙」；**额外**在 accept 循环里限 256 个活跃请求（Rust 是每请求一个 OS 线程，必须在建线程前就拒绝） |
| 闸门归还 | `defer` | RAII 凭证（`GatePermit`），执行路径 panic 也不会泄漏名额 |
| 输出超限 | 返回时判定（cappedWriter 继续消费） | 管道容量为「上限 + 64KiB 余量」，分块写也能判出超限；管道被写满（=容量）且执行报错时**同样**归为「输出超过上限」 |
| 优雅退出 | `srv.Shutdown(10s)` | 停止接收新请求后等活跃执行收尾（预算 + 10s），超时才强制退出 |
| HTTP 栈 | `net/http` | `tiny_http`（同步、无 tokio runtime；Wasmtime 的阻塞执行模型与之一致） |

## 测试

```bash
cd agentd
cargo test                     # 单元 + 端到端（HTTP 契约 / 真实 WASI 模块 / proc_exit / 输出上限 / epoch 超时）
cargo clippy --all-targets -- -D warnings
cargo fmt --all -- --check
```

`tests/e2e.rs` 覆盖：

- `/healthz`、`/metrics`、`/v1/execute` 的状态码、鉴权、白名单、未知字段、指标计数；
- 真实 `echo.wasm` 回显（找不到 wasm32 产物时打印跳过原因，CI 会先构建）；
- `fill.wasm`（`tools/fill-wasi`）的输出上限三态：**恰好 64 KiB 成功**、略超上限（分块落进管道）、远超上限（写满管道导致 trap），后两者都必须报「工具输出超过上限」而不是「执行失败」；
- 手写的最小 WASI 模块：`proc_exit(0)` 视为成功、`proc_exit(1)` 报 `Exited with i32 exit status 1`；
- 手写的最小 WASI 模块（`loop br 0 end`）验证 epoch 超时中断确实生效；
- 坏模块编译失败后换回好模块能立刻生效（缓存不串版本）。

本地跑基准（可选，感受执行路径开销）：release 下回显调用单次约 190µs，8 路并发约 8.8k 次/秒（Windows/MinGW + gnu toolchain 实测，仅作量级参考）。

## 安全边界（与 Go 版同一套）

- 工具名正则 `^[a-z0-9_-]{1,64}$` + `fs::canonicalize` 后必须仍在 `AGENTD_WASM_DIR` 内（比 Go 版的 `Abs/Rel` 更严：符号链接也会被拦）；
- 单次执行：线性内存上限、时间预算、64 KiB 输入 / 输出、8 路闸门；
- WASI 不 `inherit_*`：没有宿主 stdin/stdout/stderr、环境变量与文件系统；
- 日志只记录工具名与错误，不记录输入正文；
- agentd 只应监听回环/内网，令牌为空拒绝启动。

试点阶段仍未做的：模块签名/来源校验、per-module 配额、多租户隔离（与 Go 版同一代边界）。这些是接入第二个、第三个 Rust 服务之前需要补齐的部分。

## 版本与发布

`agentd` 是独立 crate，版本号（`Cargo.toml` 的 `0.1.0`）**不参与**仓库根 `scripts/check-version.sh` 的产品版本校验——产品版本基准仍是 `CHANGELOG.md`。试点转正、开始随发行版出二进制时，再把它纳入版本校验与 `release.yml` 的打包流程。