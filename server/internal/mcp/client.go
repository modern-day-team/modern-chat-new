package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/plugin"
)

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

// Client 是一个 MCP server 的最小 Streamable HTTP 客户端。
// 所有请求串行化（session / id 不共享并发），超时由配置控制。
type Client struct {
	cfg     ServerConfig
	timeout time.Duration

	mu      sync.Mutex
	nextID  int
	session string
}

func NewClient(cfg ServerConfig) *Client {
	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Client{cfg: cfg, timeout: timeout}
}

func (c *Client) Initialize(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	_, headers, status, err := c.postRaw(ctx, rpcRequest{
		JSONRPC: "2.0", ID: c.takeID(), Method: "initialize",
		Params: map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "modernchat", "version": "0.13.2"},
		},
	})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("initialize 返回 %d", status)
	}
	if session := headers.Get("Mcp-Session-Id"); session != "" {
		c.session = session
	}
	// initialized 是通知（无 id、无响应体）；部分 server 返回 202。
	if status, err := c.postNoResponse(ctx, rpcRequest{
		JSONRPC: "2.0", Method: "notifications/initialized",
	}); err != nil {
		return err
	} else if status < 200 || status >= 300 {
		return fmt.Errorf("initialized 返回 %d", status)
	}
	return nil
}

// RemoteTool 是 tools/list 返回的单个工具。
type RemoteTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func (c *Client) ListTools(ctx context.Context) ([]RemoteTool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	result, _, status, err := c.postRaw(ctx, rpcRequest{
		JSONRPC: "2.0", ID: c.takeID(), Method: "tools/list", Params: map[string]any{},
	})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("tools/list 返回 %d", status)
	}
	var out struct {
		Tools []RemoteTool `json:"tools"`
	}
	if err := json.Unmarshal(result, &out); err != nil {
		return nil, fmt.Errorf("tools/list 解析失败: %w", err)
	}
	valid := make([]RemoteTool, 0, len(out.Tools))
	for _, t := range out.Tools {
		if !toolNameRe.MatchString(t.Name) {
			continue
		}
		valid = append(valid, t)
	}
	return valid, nil
}

func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	result, _, status, err := c.postRaw(ctx, rpcRequest{
		JSONRPC: "2.0", ID: c.takeID(), Method: "tools/call",
		Params: map[string]any{"name": name, "arguments": args},
	})
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("tools/call 返回 %d", status)
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(result, &out); err != nil {
		return "", fmt.Errorf("tools/call 解析失败: %w", err)
	}
	var b strings.Builder
	for _, item := range out.Content {
		if item.Type == "text" && item.Text != "" {
			b.WriteString(item.Text)
		}
	}
	if out.IsError {
		return "", fmt.Errorf("%s", strings.TrimSpace(b.String()))
	}
	return b.String(), nil
}

func (c *Client) requestHeaders() map[string]string {
	headers := map[string]string{"Accept": "application/json, text/event-stream"}
	if c.cfg.Token != "" {
		headers["Authorization"] = "Bearer " + c.cfg.Token
	}
	if c.session != "" {
		headers["Mcp-Session-Id"] = c.session
	}
	return headers
}

// postRaw 发送需要 JSON-RPC 响应的请求，返回 result / 响应头 / HTTP 状态。
func (c *Client) postRaw(ctx context.Context, req rpcRequest) (json.RawMessage, http.Header, int, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, nil, 0, err
	}
	resp, err := plugin.SafeRequestFull(ctx, http.MethodPost, c.cfg.URL, body, c.requestHeaders(),
		4<<20, c.timeout, true, c.cfg.AllowPrivate, c.cfg.AllowedHosts)
	if err != nil {
		return nil, nil, 0, err
	}
	raw, err := extractRPCResponse(resp)
	if err != nil {
		return nil, resp.Header, resp.Status, err
	}
	var rpc rpcResponse
	if err := json.Unmarshal(raw, &rpc); err != nil {
		return nil, resp.Header, resp.Status, fmt.Errorf("JSON-RPC 响应解析失败")
	}
	if rpc.Error != nil {
		return nil, resp.Header, resp.Status, fmt.Errorf("MCP 错误 %d: %s", rpc.Error.Code, rpc.Error.Message)
	}
	if len(rpc.Result) == 0 {
		return nil, resp.Header, resp.Status, fmt.Errorf("MCP 未返回 result")
	}
	return rpc.Result, resp.Header, resp.Status, nil
}

// postNoResponse 发送通知，不解析响应体（部分 server 返回 202 空体）。
func (c *Client) postNoResponse(ctx context.Context, req rpcRequest) (int, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return 0, err
	}
	resp, err := plugin.SafeRequestFull(ctx, http.MethodPost, c.cfg.URL, body, c.requestHeaders(),
		1<<20, c.timeout, true, c.cfg.AllowPrivate, c.cfg.AllowedHosts)
	if err != nil {
		return 0, err
	}
	return resp.Status, nil
}

func (c *Client) takeID() int {
	c.nextID++
	return c.nextID
}

// extractRPCResponse 从 JSON 或 SSE 响应中取第一条 JSON-RPC 响应对象。
func extractRPCResponse(resp *plugin.SafeResponse) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("空响应")
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.Contains(ct, "text/event-stream") {
		if len(resp.Body) == 0 {
			return nil, fmt.Errorf("空响应体")
		}
		return resp.Body, nil
	}
	var data []string
	tryFlush := func() ([]byte, bool) {
		if len(data) == 0 {
			return nil, false
		}
		joined := strings.Join(data, "\n")
		data = nil
		var probe struct {
			ID int `json:"id"`
		}
		if json.Unmarshal([]byte(joined), &probe) == nil && probe.ID > 0 {
			return []byte(joined), true
		}
		return nil, false
	}
	for _, line := range strings.Split(string(resp.Body), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			if raw, ok := tryFlush(); ok {
				return raw, nil
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if raw, ok := tryFlush(); ok {
		return raw, nil
	}
	return nil, fmt.Errorf("SSE 响应中没有 JSON-RPC result")
}
