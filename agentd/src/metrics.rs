//! 进程级指标：与 Go 版 `/metrics` 导出的三个指标同名同义，Prometheus 文本格式。

use std::sync::atomic::{AtomicU64, Ordering};

#[derive(Debug, Default)]
pub struct Metrics {
    /// 受理的执行请求数（通过鉴权与白名单校验之后）。
    total: AtomicU64,
    /// 工具执行失败数（含超时、输出超限）。
    errors: AtomicU64,
    /// 当前正在执行的工具数。
    active: AtomicU64,
}

impl Metrics {
    pub fn new() -> Self {
        Self::default()
    }

    /// 一次执行开始：total +1，active +1。
    pub fn begin(&self) {
        self.total.fetch_add(1, Ordering::Relaxed);
        self.active.fetch_add(1, Ordering::Relaxed);
    }

    /// 一次执行结束：失败时 errors +1，active -1。
    pub fn end(&self, failed: bool) {
        if failed {
            self.errors.fetch_add(1, Ordering::Relaxed);
        }
        self.active.fetch_sub(1, Ordering::Relaxed);
    }

    pub fn total(&self) -> u64 {
        self.total.load(Ordering::Relaxed)
    }

    pub fn errors(&self) -> u64 {
        self.errors.load(Ordering::Relaxed)
    }

    pub fn active(&self) -> u64 {
        self.active.load(Ordering::Relaxed)
    }

    /// Prometheus 文本导出，逐行对齐 Go 版 `Handler` 的输出。
    pub fn prometheus_text(&self) -> String {
        format!(
            "# TYPE agentd_tool_total counter\n\
             agentd_tool_total {}\n\
             # TYPE agentd_tool_errors counter\n\
             agentd_tool_errors {}\n\
             # TYPE agentd_active gauge\n\
             agentd_active {}\n",
            self.total(),
            self.errors(),
            self.active()
        )
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn 计数与导出格式() {
        let m = Metrics::new();
        m.begin();
        m.begin();
        m.end(false);
        m.end(true);
        assert_eq!((m.total(), m.errors(), m.active()), (2, 1, 0));
        let text = m.prometheus_text();
        assert!(text.contains("agentd_tool_total 2\n"), "{text}");
        assert!(text.contains("agentd_tool_errors 1\n"), "{text}");
        assert!(text.ends_with("agentd_active 0\n"), "{text}");
    }

    #[test]
    fn 空进程也输出完整指标() {
        let text = Metrics::new().prometheus_text();
        assert_eq!(
            text,
            "# TYPE agentd_tool_total counter\nagentd_tool_total 0\n\
             # TYPE agentd_tool_errors counter\nagentd_tool_errors 0\n\
             # TYPE agentd_active gauge\nagentd_active 0\n"
        );
    }
}
