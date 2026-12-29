//! 环境变量配置：逐项对齐 Go 版 `server/cmd/agentd/main.go` 的默认值语义
//! （空串回落默认值、非法/非正整数值回落默认值）。

use std::path::PathBuf;
use std::time::Duration;

/// 默认监听地址：只绑回环，不暴露公网。
pub const DEFAULT_ADDR: &str = "127.0.0.1:8091";
/// 默认模块目录（相对进程工作目录，与 Go 版一致）。
pub const DEFAULT_WASM_DIR: &str = "data/agent-tools";
/// 默认执行超时（秒）。
pub const DEFAULT_TIMEOUT_SECS: u64 = 10;
/// 默认单次执行线性内存上限（MiB）。
pub const DEFAULT_MAX_MEMORY_MB: usize = 64;
/// 默认并发闸门路数。
pub const DEFAULT_MAX_CONCURRENCY: usize = 8;
/// 默认白名单：只有 `echo`。
pub const DEFAULT_ALLOWED_TOOLS: &str = "echo";

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Config {
    /// `AGENTD_ADDR`，形如 `127.0.0.1:8091`。
    pub addr: String,
    /// `AGENTD_TOKEN`，必填；服务端与沙箱必须共享同一令牌。
    pub token: String,
    /// `AGENTD_WASM_DIR`：`<tool>.wasm` 所在目录。
    pub wasm_dir: PathBuf,
    /// `AGENTD_TIMEOUT_SECONDS`：单次执行预算。
    pub timeout: Duration,
    /// `AGENTD_MAX_MEMORY_MB`：单次执行线性内存上限。
    pub max_memory_mb: usize,
    /// `AGENTD_MAX_CONCURRENCY`：同时在执行的工具数上限。
    pub max_concurrency: usize,
    /// `AGENTD_ALLOWED_TOOLS`：允许执行的白名单（非法工具名被忽略）。
    pub allowed_tools: Vec<String>,
}

impl Config {
    /// 从进程环境变量读取配置。
    pub fn from_env() -> Result<Self, String> {
        Self::parse(|key| std::env::var(key).ok())
    }

    /// 用注入的取值函数解析配置，便于单元测试（不污染进程环境）。
    pub fn parse(get: impl Fn(&str) -> Option<String>) -> Result<Self, String> {
        let token = get("AGENTD_TOKEN").unwrap_or_default().trim().to_owned();
        if token.is_empty() {
            // 与 Go 版一致：没有共享令牌就拒绝启动，否则沙箱等于无鉴权。
            return Err(
                "AGENTD_TOKEN 未设置：agentd 拒绝启动（服务端与沙箱必须共享同一令牌）".to_owned(),
            );
        }

        let addr = getv(&get, "AGENTD_ADDR", DEFAULT_ADDR);
        let wasm_dir = PathBuf::from(getv(&get, "AGENTD_WASM_DIR", DEFAULT_WASM_DIR));
        let timeout = Duration::from_secs(get_pos_int(
            &get,
            "AGENTD_TIMEOUT_SECONDS",
            DEFAULT_TIMEOUT_SECS,
        ));
        let max_memory_mb =
            get_pos_int(&get, "AGENTD_MAX_MEMORY_MB", DEFAULT_MAX_MEMORY_MB as u64) as usize;
        let max_concurrency = get_pos_int(
            &get,
            "AGENTD_MAX_CONCURRENCY",
            DEFAULT_MAX_CONCURRENCY as u64,
        ) as usize;

        let mut allowed_tools = Vec::new();
        for name in getv(&get, "AGENTD_ALLOWED_TOOLS", DEFAULT_ALLOWED_TOOLS).split(',') {
            let name = name.trim();
            if crate::executor::valid_tool_name(name) && !allowed_tools.iter().any(|n| n == name) {
                allowed_tools.push(name.to_owned());
            }
        }

        Ok(Self {
            addr,
            token,
            wasm_dir,
            timeout,
            max_memory_mb,
            max_concurrency,
            allowed_tools,
        })
    }

    /// `addr` 的 host 部分不是回环地址时返回该 host（用于启动告警）。
    ///
    /// 与 Go 版对齐：主机名（如 `localhost`）与通配地址都算「非回环」，
    /// 因为无法证明它只在回环上暴露。
    pub fn non_loopback_host(&self) -> Option<&str> {
        let (host, _port) = split_host_port(&self.addr)?;
        if host.is_empty() {
            return None;
        }
        match host.parse::<std::net::IpAddr>() {
            Ok(ip) if ip.is_loopback() => None,
            _ => Some(host),
        }
    }
}

fn getv(get: &impl Fn(&str) -> Option<String>, key: &str, def: &str) -> String {
    match get(key) {
        Some(value) if !value.trim().is_empty() => value.trim().to_owned(),
        _ => def.to_owned(),
    }
}

fn get_pos_int(get: &impl Fn(&str) -> Option<String>, key: &str, def: u64) -> u64 {
    match get(key).and_then(|v| v.trim().parse::<i64>().ok()) {
        Some(v) if v > 0 => v as u64,
        _ => def,
    }
}

/// 拆分 `host:port`；IPv6 字面量（`[::1]:8091`）也支持。
fn split_host_port(addr: &str) -> Option<(&str, &str)> {
    if let Some(rest) = addr.strip_prefix('[') {
        let (host, tail) = rest.split_once(']')?;
        return Some((host, tail.strip_prefix(':')?));
    }
    addr.rsplit_once(':')
}

#[cfg(test)]
mod tests {
    use super::*;

    fn parse_with(pairs: &[(&str, &str)]) -> Result<Config, String> {
        let pairs: Vec<(String, String)> = pairs
            .iter()
            .map(|(k, v)| ((*k).to_owned(), (*v).to_owned()))
            .collect();
        Config::parse(|key| pairs.iter().find(|(k, _)| k == key).map(|(_, v)| v.clone()))
    }

    #[test]
    fn 缺少令牌时拒绝启动() {
        let err = parse_with(&[]).unwrap_err();
        assert!(err.contains("AGENTD_TOKEN"), "{err}");
        // 只有空白也算未设置。
        assert!(parse_with(&[("AGENTD_TOKEN", "   ")]).is_err());
    }

    #[test]
    fn 默认值与_go_版一致() {
        let cfg = parse_with(&[("AGENTD_TOKEN", "t0ken")]).unwrap();
        assert_eq!(cfg.addr, DEFAULT_ADDR);
        assert_eq!(cfg.wasm_dir, PathBuf::from(DEFAULT_WASM_DIR));
        assert_eq!(cfg.timeout, Duration::from_secs(10));
        assert_eq!(cfg.max_memory_mb, 64);
        assert_eq!(cfg.max_concurrency, 8);
        assert_eq!(cfg.allowed_tools, vec!["echo".to_owned()]);
    }

    #[test]
    fn 非法或非正数值回落默认值() {
        let cfg = parse_with(&[
            ("AGENTD_TOKEN", "t0ken"),
            ("AGENTD_TIMEOUT_SECONDS", "abc"),
            ("AGENTD_MAX_MEMORY_MB", "0"),
            ("AGENTD_MAX_CONCURRENCY", "-3"),
        ])
        .unwrap();
        assert_eq!(cfg.timeout, Duration::from_secs(10));
        assert_eq!(cfg.max_memory_mb, 64);
        assert_eq!(cfg.max_concurrency, 8);
    }

    #[test]
    fn 白名单忽略非法工具名并去重与空白() {
        let cfg = parse_with(&[
            ("AGENTD_TOKEN", "t0ken"),
            ("AGENTD_ALLOWED_TOOLS", " echo , bad name,echo, ok_tool-2 "),
        ])
        .unwrap();
        assert_eq!(
            cfg.allowed_tools,
            vec!["echo".to_owned(), "ok_tool-2".to_owned()]
        );
    }

    #[test]
    fn 非回环地址识别() {
        let mut cfg = parse_with(&[("AGENTD_TOKEN", "t")]).unwrap();
        assert_eq!(cfg.non_loopback_host(), None);
        cfg.addr = "0.0.0.0:8091".to_owned();
        assert_eq!(cfg.non_loopback_host(), Some("0.0.0.0"));
        cfg.addr = "localhost:8091".to_owned();
        // 主机名无法解析成 IP，按 Go 版语义无法证明只在回环上暴露 → 告警。
        assert_eq!(cfg.non_loopback_host(), Some("localhost"));
        cfg.addr = "[::1]:8091".to_owned();
        assert_eq!(cfg.non_loopback_host(), None);
        cfg.addr = "[::]:8091".to_owned();
        assert_eq!(cfg.non_loopback_host(), Some("::"));
    }
}
