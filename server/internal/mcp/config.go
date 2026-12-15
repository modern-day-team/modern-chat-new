// Package mcp 实现最小 MCP（Model Context Protocol）客户端：Streamable HTTP 上的
// JSON-RPC 2.0 —— initialize / tools/list / tools/call。只允许管理员配置的 HTTPS
// 端点，域名必须命中 allowedHosts；网络请求复用 plugin.SafeRequestFull 的 SSRF 防护。
package mcp

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
)

var (
	serverNameRe = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	toolNameRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
)

type ServerConfig struct {
	Name           string   `json:"name"`
	URL            string   `json:"url"`
	Token          string   `json:"token"`
	AllowedHosts   []string `json:"allowedHosts"`
	TimeoutSeconds int      `json:"timeoutSeconds"`
	AllowPrivate   bool     `json:"allowPrivate"`
	Risk           string   `json:"risk"`
}

type Config struct {
	Servers []ServerConfig `json:"servers"`
}

// ParseConfig 解析 MCP_SERVERS JSON 并做静态校验；运行期仍需 SafeRequestFull 的
// 拨号级 SSRF 校验（防 DNS rebinding / 重定向越界）。
func ParseConfig(raw string) (*Config, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return &Config{}, nil
	}
	if len(raw) > 64<<10 {
		return nil, fmt.Errorf("MCP_SERVERS 超过 64KB")
	}
	var cfg Config
	dec := json.NewDecoder(strings.NewReader(raw))
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("MCP_SERVERS 不是合法 JSON: %w", err)
	}
	seen := map[string]bool{}
	for i := range cfg.Servers {
		s := &cfg.Servers[i]
		if !serverNameRe.MatchString(s.Name) {
			return nil, fmt.Errorf("MCP server 名 %q 非法", s.Name)
		}
		if seen[s.Name] {
			return nil, fmt.Errorf("MCP server 名 %q 重复", s.Name)
		}
		seen[s.Name] = true
		u, err := url.Parse(strings.TrimSpace(s.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return nil, fmt.Errorf("MCP server %s URL 非法", s.Name)
		}
		if len(s.AllowedHosts) == 0 {
			return nil, fmt.Errorf("MCP server %s 必须配置 allowedHosts", s.Name)
		}
		if !hostAllowed(u.Hostname(), s.AllowedHosts) {
			return nil, fmt.Errorf("MCP server %s 的 URL host %q 不在 allowedHosts", s.Name, u.Hostname())
		}
		if !s.AllowPrivate {
			if ip := net.ParseIP(u.Hostname()); ip != nil {
				if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
					return nil, fmt.Errorf("MCP server %s 不允许私网地址（allowPrivate=false）", s.Name)
				}
			}
		}
		if s.TimeoutSeconds <= 0 {
			s.TimeoutSeconds = 15
		}
		if s.TimeoutSeconds > 120 {
			s.TimeoutSeconds = 120
		}
		if s.Risk == "" {
			s.Risk = "external"
		}
		if s.Risk != "external" && s.Risk != "write" {
			return nil, fmt.Errorf("MCP server %s risk 仅支持 external/write（均需审批）", s.Name)
		}
	}
	return &cfg, nil
}

func hostAllowed(host string, allowed []string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	for _, h := range allowed {
		h = strings.ToLower(strings.TrimSpace(h))
		if strings.HasPrefix(h, "*.") {
			base := h[2:]
			if host == base || strings.HasSuffix(host, "."+base) {
				return true
			}
		} else if h != "" && host == h {
			return true
		}
	}
	return false
}
