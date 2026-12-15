package plugin

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 出站请求超时与响应体默认上限。
const outboundTimeout = 10 * time.Second

var outboundMethods = map[string]bool{
	http.MethodGet: true, http.MethodPost: true, http.MethodPut: true,
	http.MethodPatch: true, http.MethodDelete: true,
}

// SafePostJSONWithAllowedHosts 以 JSON POST 调用外部端点，复用与 Fetch 相同的
// SSRF 防护：拨号时解析并校验公网地址（防 DNS rebinding）、逐跳复检重定向、
// 响应体限长。服务端插件的事件 / 定时任务端点同样只允许 manifest 的 allowedHosts。
// 传入的少量安全请求头用于带 X-MC-Plugin / X-MC-Signature；Authorization /
// Cookie / Host 等身份类头一律忽略：绝不把用户 JWT 转发给第三方。
func SafePostJSONWithAllowedHosts(rawURL string, body []byte, headers map[string]string, maxBytes int64, allowedHosts []string) (int, []byte, error) {
	return SafeRequestWithHosts(http.MethodPost, rawURL, body, headers, maxBytes, allowedHosts)
}

// SafeRequestWithHosts 通用出站请求（动态路由代理用它透传方法 / 请求体），
// 并把 manifest 的 allowedHosts 带进重定向检查。
//
// 初始 URL 只由调用方按白名单校验一次；若这里不逐跳复检，一个白名单域名
// 用 302 就能把请求带到任意公网主机，allowedHosts 形同虚设。
func SafeRequestWithHosts(method, rawURL string, body []byte, headers map[string]string, maxBytes int64, allowedHosts []string) (int, []byte, error) {
	return safeRequest(method, rawURL, body, headers, maxBytes, false, false, outboundTimeout, allowedHosts)
}

// SafeRequestWithAuthTimeout 仅供管理员配置的 AI 代理使用：允许显式
// Authorization 头，但仍然拒绝 Cookie / Host 等身份或连接级头，并保留完整
// SSRF 防护；允许 AI 长响应使用更长超时。
func SafeRequestWithAuthTimeout(method, rawURL string, body []byte, headers map[string]string, maxBytes int64, timeout time.Duration, allowPrivate bool) (int, []byte, error) {
	if timeout <= 0 {
		timeout = outboundTimeout
	}
	return safeRequest(method, rawURL, body, headers, maxBytes, true, allowPrivate, timeout, nil)
}

func safeRequest(method, rawURL string, body []byte, headers map[string]string, maxBytes int64, allowAuth, allowPrivate bool, timeout time.Duration, allowedHosts []string) (int, []byte, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return 0, nil, fmt.Errorf("%w: 仅支持 http/https 链接且不能携带用户名密码", ErrInvalid)
	}
	m := strings.ToUpper(method)
	if !outboundMethods[m] {
		return 0, nil, fmt.Errorf("%w: 不支持的请求方法 %q", ErrInvalid, method)
	}
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}

	client, cleanup := newSafeOutboundClient(allowPrivate, timeout, allowedHosts)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, m, rawURL, reader)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: 链接不合法", ErrInvalid)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		if !safeOutboundHeader(k, allowAuth) {
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		// 底层原因只记日志：错误会经 WASM 宿主回给插件、经 AI handler 回给
		// 前端，拼进去等于把服务器出站网络细节暴露给调用方。
		slog.Warn("plugin outbound request failed", "host", u.Host, "method", m, "err", err.Error())
		return 0, nil, fmt.Errorf("%w: 请求失败", ErrInvalid)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		slog.Warn("plugin outbound read failed", "host", u.Host, "err", err.Error())
		return resp.StatusCode, nil, fmt.Errorf("%w: 读取响应失败", ErrInvalid)
	}
	if int64(len(data)) > maxBytes {
		return resp.StatusCode, nil, fmt.Errorf("%w: 响应超过大小上限", ErrInvalid)
	}
	return resp.StatusCode, data, nil
}

// newSafeOutboundClient 构造带 SSRF 防护的出站客户端，供普通请求与流式请求共用，
// 避免两套拨号/重定向校验漂移。cleanup 关闭空闲连接。
func newSafeOutboundClient(allowPrivate bool, timeout time.Duration, allowedHosts []string) (*http.Client, func()) {
	dialer := &net.Dialer{Timeout: outboundTimeout, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		// 不继承环境代理：否则请求可能交给内网代理，绕过地址校验。
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			// AI_ALLOW_PRIVATE 只对管理员配置的 AI 端点生效，且不经过用户输入。
			if allowPrivate {
				return dialer.DialContext(ctx, network, addr)
			}
			host, port, e := net.SplitHostPort(addr)
			if e != nil {
				return nil, e
			}
			ip, e := resolvePublicIP(ctx, host)
			if e != nil {
				return nil, e
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		},
	}
	client := &http.Client{
		Transport: transport,
		// 调用方显式传入的超时必须生效：AI 代理允许配置长于 10s 的模型响应。
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("重定向次数过多")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return errors.New("重定向到非 http(s)")
			}
			// 白名单必须逐跳校验：初始 URL 的 manifest 校验拦不住 302 到任意主机。
			if len(allowedHosts) > 0 && !hostMatchesAllowed(req.URL.Hostname(), allowedHosts) {
				return fmt.Errorf("重定向目标 %s 不在 allowedHosts 中", req.URL.Hostname())
			}
			// 目标地址的私网校验由 DialContext 在真正连接时完成
			return nil
		},
	}
	return client, transport.CloseIdleConnections
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// SafeStreamRequest 以 OpenAI 兼容 SSE 方式请求管理员配置的 AI 端点。
// 复用 SafeRequest 的 SSRF 防护、请求头白名单与超时；每读到一条 data: 负载
// 调用 onData（[DONE] 自动跳过），onData 返回错误立即停止。仅供服务端 AI/Agent
// 使用，不暴露给用户插件，避免把长连接能力开放给沙箱。
func SafeStreamRequest(ctx context.Context, rawURL string, body []byte, headers map[string]string, maxBytes int64, timeout time.Duration, allowPrivate bool, onData func([]byte) error) (int, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return 0, fmt.Errorf("%w: 仅支持 http/https 链接且不能携带用户名密码", ErrInvalid)
	}
	if timeout <= 0 {
		timeout = outboundTimeout
	}
	if maxBytes <= 0 {
		maxBytes = 4 << 20
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client, cleanup := newSafeOutboundClient(allowPrivate, timeout, nil)
	defer cleanup()

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("%w: 链接不合法", ErrInvalid)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range headers {
		if safeOutboundHeader(k, true) {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		slog.Warn("ai stream request failed", "host", u.Host, "err", err.Error())
		return 0, fmt.Errorf("%w: 请求失败", ErrInvalid)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("%w: 上游返回 %d", ErrInvalid, resp.StatusCode)
	}
	if ct := strings.ToLower(resp.Header.Get("Content-Type")); ct != "" && !strings.Contains(ct, "text/event-stream") {
		return resp.StatusCode, fmt.Errorf("%w: 上游未返回流式响应", ErrInvalid)
	}

	cr := &countingReader{r: io.LimitReader(resp.Body, maxBytes+1)}
	scanner := bufio.NewScanner(cr)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		if onData != nil {
			if err := onData([]byte(data)); err != nil {
				return resp.StatusCode, err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return resp.StatusCode, ctx.Err()
		}
		return resp.StatusCode, fmt.Errorf("%w: 读取流式响应失败", ErrInvalid)
	}
	if cr.n > maxBytes {
		return resp.StatusCode, fmt.Errorf("%w: 响应超过大小上限", ErrInvalid)
	}
	return resp.StatusCode, nil
}

// hostMatchesAllowed 与 serverplugin.checkEndpoint / 前端 hostAllowed 同一口径：
// 精确匹配，或 "*.example.com" 匹配 base 本身及其子域。
func hostMatchesAllowed(host string, allowed []string) bool {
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

// safeOutboundHeader 过滤禁止透传的请求头：身份凭据与连接级头一律丢弃，
// 防止用户 JWT / Cookie 被转发到第三方端点。
func safeOutboundHeader(k string, allowAuth bool) bool {
	lower := strings.ToLower(strings.TrimSpace(k))
	if lower == "authorization" && !allowAuth {
		return false
	}
	switch lower {
	case "host", "cookie", "proxy-authorization",
		"connection", "content-length", "transfer-encoding":
		return false
	}
	return k != "" && !strings.ContainsAny(k, "\r\n")
}

// SafeResponse 是 SafeRequestFull 的响应快照（含 header，供 MCP session 等使用）。
type SafeResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

// SafeRequestFull 与 SafeRequest 共用 SSRF 客户端/请求头白名单，但保留响应头与非 2xx
// 状态，供 MCP 等需要读取 Mcp-Session-Id / 自行解释错误体的调用方使用。
// 仅管理员配置的端点使用，不暴露给用户插件。
func SafeRequestFull(ctx context.Context, method, rawURL string, body []byte, headers map[string]string, maxBytes int64, timeout time.Duration, allowAuth, allowPrivate bool, allowedHosts []string) (*SafeResponse, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("%w: 仅支持 http/https 链接且不能携带用户名密码", ErrInvalid)
	}
	m := strings.ToUpper(method)
	if !outboundMethods[m] {
		return nil, fmt.Errorf("%w: 不支持的请求方法 %q", ErrInvalid, method)
	}
	// 初始 URL 也必须命中 allowedHosts：重定向检查只覆盖后续跳转，
	// 不校验首跳等于把白名单开放给任意公网主机（MCP 等调用方依赖该约束）。
	if len(allowedHosts) > 0 && !hostMatchesAllowed(u.Hostname(), allowedHosts) {
		return nil, fmt.Errorf("%w: 目标主机不在 allowedHosts 中", ErrInvalid)
	}
	if maxBytes <= 0 {
		maxBytes = 4 << 20
	}
	if timeout <= 0 {
		timeout = outboundTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client, cleanup := newSafeOutboundClient(allowPrivate, timeout, allowedHosts)
	defer cleanup()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, m, rawURL, reader)
	if err != nil {
		return nil, fmt.Errorf("%w: 链接不合法", ErrInvalid)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		if safeOutboundHeader(k, allowAuth) {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		slog.Warn("safe request full failed", "host", u.Host, "method", m, "err", err.Error())
		return nil, fmt.Errorf("%w: 请求失败", ErrInvalid)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: 读取响应失败", ErrInvalid)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: 响应超过大小上限", ErrInvalid)
	}
	return &SafeResponse{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: data}, nil
}
