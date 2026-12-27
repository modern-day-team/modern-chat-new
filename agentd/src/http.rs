//! agentd 的 HTTP 面：与 Go 版 `internal/agentd/server.go` 的路由、状态码、
//! 响应体文本逐项对齐，确保主服务（Go）零改动即可切换实现。
//!
//! * `/healthz`：GET，免鉴权探活；
//! * `/metrics`：需鉴权（与 Go 版一致，任意方法都导出指标）；
//! * `/v1/execute`：POST + 鉴权，工具失败统一 200 + `{ok:false,error}`。

use std::collections::HashSet;
use std::io::Read;
use std::sync::Arc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{Duration, Instant};

use serde::{Deserialize, Serialize};
use subtle::ConstantTimeEq;
use tiny_http::{Header, Method, Request, Response, Server};

use crate::executor::Executor;
use crate::metrics::Metrics;

/// 请求体上限：与 Go 版 `MaxBytesReader(128KiB)` 一致。
const MAX_BODY: usize = 128 << 10;
/// 单进程活跃请求上限（防慢客户端把线程吃光）。
///
/// Go 版的 `net/http` 不设这个上限，但 Go 的 goroutine 便宜；Rust 是每请求一个
/// OS 线程，所以必须在**创建线程之前**就拒绝——否则超限请求只会把线程数堆上去。
const MAX_INFLIGHT: usize = 256;
/// `Authorization` 头的前缀（非秘密部分，可用普通比较）。
const BEARER_PREFIX: &[u8] = b"Bearer ";
/// 退出时等待活跃请求收尾的轮询间隔，不抢 CPU。
const IDLE_POLL: Duration = Duration::from_millis(5);

/// 请求体形状：`{"tool": "...", "input": "..."}`，未知字段一律拒绝（对齐 DisallowUnknownFields）。
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ExecuteRequest {
    pub tool: String,
    pub input: String,
}

/// 响应体形状：字段顺序与 Go 版 `executeResponse` 一致，`error` 始终出现。
#[derive(Debug, Serialize)]
pub struct ExecuteResponse {
    pub ok: bool,
    pub output: String,
    pub error: String,
}

pub struct Handler {
    executor: Arc<dyn Executor>,
    token: String,
    allowed: HashSet<String>,
    metrics: Arc<Metrics>,
    inflight: AtomicUsize,
}

impl Handler {
    pub fn new(executor: Arc<dyn Executor>, token: String, allowed: &[String]) -> Self {
        let allowed = allowed
            .iter()
            .filter(|name| crate::executor::valid_tool_name(name))
            .cloned()
            .collect();
        Self {
            executor,
            token,
            allowed,
            metrics: Arc::new(Metrics::new()),
            inflight: AtomicUsize::new(0),
        }
    }

    pub fn metrics(&self) -> Arc<Metrics> {
        Arc::clone(&self.metrics)
    }

    /// 尝试占一个活跃请求名额（accept 循环在创建线程之前调用）。
    pub fn try_enter(&self) -> bool {
        let mut current = self.inflight.load(Ordering::Relaxed);
        loop {
            if current >= MAX_INFLIGHT {
                return false;
            }
            match self.inflight.compare_exchange_weak(
                current,
                current + 1,
                Ordering::AcqRel,
                Ordering::Relaxed,
            ) {
                Ok(_) => return true,
                Err(actual) => current = actual,
            }
        }
    }

    /// 归还一个活跃请求名额。
    pub fn leave(&self) {
        self.inflight.fetch_sub(1, Ordering::AcqRel);
    }

    /// 当前活跃请求数。
    pub fn inflight(&self) -> usize {
        self.inflight.load(Ordering::Acquire)
    }

    /// 等待活跃请求归零（退出时用，与 Go 版的 `Shutdown` 对齐）。
    ///
    /// 返回 `false` 表示到点仍未清空（有工具卡在预算里）。
    pub fn wait_idle(&self, timeout: Duration) -> bool {
        let deadline = Instant::now() + timeout;
        while self.inflight() > 0 {
            if Instant::now() >= deadline {
                return false;
            }
            std::thread::sleep(IDLE_POLL);
        }
        true
    }

    /// 处理一个请求。调用方负责把它放到独立线程里（与 Go 的 net/http 模型一致：
    /// HTTP 层不设并发上限，真正的闸门在执行器里），并在完成后调用 `leave`。
    pub fn handle(&self, request: Request) {
        let path = request.url().split('?').next().unwrap_or("").to_owned();
        match (request.method().clone(), path.as_str()) {
            (Method::Get, "/healthz") => {
                respond_json(request, 200, r#"{"status":"ok"}"#.to_owned())
            }
            (_, "/healthz") => respond_text(request, 405, "method not allowed\n"),
            // 与 Go 版一致：/metrics 不做方法检查，任意方法都导出指标。
            (_, "/metrics") => {
                if self.authorized(&request) {
                    let body = self.metrics.prometheus_text();
                    respond_text_with_type(request, 200, body, "text/plain; version=0.0.4");
                } else {
                    respond_text(request, 401, "unauthorized\n");
                }
            }
            (Method::Post, "/v1/execute") => {
                if !self.authorized(&request) {
                    respond_text(request, 401, "unauthorized\n");
                } else {
                    self.execute(request);
                }
            }
            (_, "/v1/execute") => respond_text(request, 405, "method not allowed\n"),
            _ => respond_text(request, 404, "404 page not found\n"),
        }
    }

    /// 常量时间比较 `Authorization: Bearer <token>`；空 token 一律拒绝。
    ///
    /// 只比较 token 部分，且不分配临时字符串（每条请求都会走这里）。
    fn authorized(&self, request: &Request) -> bool {
        if self.token.is_empty() {
            return false;
        }
        let Some(header) = request
            .headers()
            .iter()
            .find(|header| header.field.equiv("Authorization"))
        else {
            return false;
        };
        let got = header.value.as_str().as_bytes();
        let token = self.token.as_bytes();
        // 长度先比（与 Go 的 subtle.ConstantTimeCompare 行为一致）。
        got.len() == BEARER_PREFIX.len() + token.len()
            && got.starts_with(BEARER_PREFIX)
            && bool::from(got[BEARER_PREFIX.len()..].ct_eq(token))
    }

    fn execute(&self, mut request: Request) {
        // 先看 Content-Length：超限直接拒绝，不读 body。
        if request.body_length().is_some_and(|len| len > MAX_BODY) {
            respond_text(request, 400, "invalid json\n");
            return;
        }
        let mut raw = Vec::new();
        let read = request
            .as_reader()
            .take(MAX_BODY as u64 + 1)
            .read_to_end(&mut raw);
        if read.is_err() || raw.len() > MAX_BODY {
            respond_text(request, 400, "invalid json\n");
            return;
        }
        let parsed: ExecuteRequest = match serde_json::from_slice(&raw) {
            Ok(parsed) => parsed,
            Err(_) => {
                respond_text(request, 400, "invalid json\n");
                return;
            }
        };
        if !self.allowed.contains(&parsed.tool) {
            respond_text(request, 403, "tool not allowed\n");
            return;
        }
        if parsed.input.len() > crate::executor::MAX_INPUT {
            respond_text(request, 413, "input too large\n");
            return;
        }

        self.metrics.begin();
        let outcome = self.executor.execute(&parsed.tool, parsed.input.as_bytes());
        self.metrics.end(outcome.is_err());
        if let Err(err) = &outcome {
            // 只记录工具名与错误（错误信息由执行器生成，不含输入正文）。
            eprintln!("agentd tool failed tool={} err={err}", parsed.tool);
        }
        let response = match outcome {
            Ok(output) => ExecuteResponse {
                ok: true,
                output: String::from_utf8_lossy(&output).into_owned(),
                error: String::new(),
            },
            Err(err) => ExecuteResponse {
                ok: false,
                output: String::new(),
                error: err,
            },
        };
        respond_json(
            request,
            200,
            serde_json::to_string(&response).unwrap_or_default(),
        );
    }
}

fn respond_text(request: Request, status: u16, body: impl Into<String>) {
    respond_text_with_type(request, status, body, "text/plain; charset=utf-8");
}

fn respond_text_with_type(
    request: Request,
    status: u16,
    body: impl Into<String>,
    content_type: &str,
) {
    let header = Header::from_bytes(&b"Content-Type"[..], content_type.as_bytes())
        .expect("Content-Type 头一定是合法的 ASCII");
    let _ = request.respond(
        Response::from_string(body.into())
            .with_status_code(status)
            .with_header(header),
    );
}

fn respond_json(request: Request, status: u16, body: String) {
    respond_text_with_type(request, status, body, "application/json");
}

/// 接收循环：每个请求一个线程，交给 `Handler`。
///
/// 走 `thread::spawn` 而不是固定线程池，是为了复刻 Go 版「HTTP 不设并发上限、
/// 闸门在执行器里」的语义：超过名额的请求能走完鉴权并拿到「繁忙」响应，
/// 而不是在 TCP 层排队等到超时。多出来的一层保护是 `MAX_INFLIGHT`：它在
/// 线程创建之前生效，避免慢请求把 OS 线程堆到不可控。
pub fn serve(server: Arc<Server>, handler: Arc<Handler>) -> std::io::Result<()> {
    loop {
        match server.recv() {
            Ok(request) => {
                if !handler.try_enter() {
                    // 名额已满：直接响应，不再为这次请求创建线程。
                    respond_text(request, 503, "服务繁忙，请稍后再试\n");
                    continue;
                }
                let worker = Arc::clone(&handler);
                if let Err(err) = std::thread::Builder::new()
                    .name("agentd-http".to_owned())
                    .spawn(move || {
                        worker.handle(request);
                        worker.leave();
                    })
                {
                    handler.leave();
                    eprintln!("agentd 请求线程创建失败: {err}");
                }
            }
            // `unblock()` 之后 recv 返回错误，视为正常退出信号。
            Err(_) => return Ok(()),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn 请求体字段顺序与_go_版一致() {
        let json = serde_json::to_string(&ExecuteResponse {
            ok: true,
            output: "hi".to_owned(),
            error: String::new(),
        })
        .unwrap();
        assert_eq!(json, r#"{"ok":true,"output":"hi","error":""}"#);
    }

    #[test]
    fn 未知字段被拒绝() {
        let err =
            serde_json::from_slice::<ExecuteRequest>(br#"{"tool":"echo","input":"x","extra":1}"#);
        assert!(err.is_err(), "deny_unknown_fields 必须生效");
    }

    #[test]
    fn 白名单过滤非法工具名() {
        let handler = Handler::new(
            Arc::new(crate::executor::tests_support::StubExecutor),
            "t".to_owned(),
            &["echo".to_owned(), "Bad Name".to_owned()],
        );
        assert!(handler.allowed.contains("echo"));
        assert_eq!(handler.allowed.len(), 1);
    }

    #[test]
    fn 活跃请求名额可占满并可归零() {
        let handler = Handler::new(
            Arc::new(crate::executor::tests_support::StubExecutor),
            "t".to_owned(),
            &["echo".to_owned()],
        );
        for _ in 0..MAX_INFLIGHT {
            assert!(handler.try_enter(), "名额应当可以逐个占到上限");
        }
        assert!(!handler.try_enter(), "超过上限必须拒绝");
        assert_eq!(handler.inflight(), MAX_INFLIGHT);
        for _ in 0..MAX_INFLIGHT {
            handler.leave();
        }
        assert_eq!(handler.inflight(), 0);
        assert!(handler.wait_idle(Duration::from_millis(10)));
        assert!(handler.try_enter(), "归零后名额应当可再占");
    }
}
