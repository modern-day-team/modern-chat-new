package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client 是服务端调用 agentd 的 HTTP 客户端。Addr 形如 127.0.0.1:8091，
// Token 与 agentd 的 AGENTD_TOKEN 一致；仅应走回环/私网，不暴露公网。
type Client struct {
	addr  string
	token string
	http  *http.Client
}

func NewClient(addr, token string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Client{
		addr:  strings.TrimRight(strings.TrimSpace(addr), "/"),
		token: token,
		http:  &http.Client{Timeout: timeout},
	}
}

type executeRequest struct {
	Tool  string `json:"tool"`
	Input string `json:"input"`
}

type executeResponse struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
	Error  string `json:"error"`
}

// Execute 调用 agentd 执行白名单工具；输出上限与调用方 timeout 由 agentd 侧再限制一次。
func (c *Client) Execute(ctx context.Context, tool string, input []byte) ([]byte, error) {
	body, err := json.Marshal(executeRequest{Tool: tool, Input: string(input)})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+c.addr+"/v1/execute", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("agentd 请求失败")
	}
	defer resp.Body.Close()
	const maxRespBytes = 128 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes+1))
	if err != nil {
		return nil, fmt.Errorf("agentd 响应读取失败")
	}
	if len(raw) > maxRespBytes {
		// JSON 转义可能把接近 64KB 的输出膨胀到 128KB 以上：必须明确报错，
		// 不能把截断后的半截 JSON 当完整响应用，否则工具结果会静默丢失。
		return nil, fmt.Errorf("agentd 响应超过 %dKB 上限", maxRespBytes>>10)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("agentd 返回 %d", resp.StatusCode)
	}
	var out executeResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("agentd 响应无法解析")
	}
	if !out.OK {
		if out.Error == "" {
			out.Error = "工具执行失败"
		}
		return nil, fmt.Errorf("%s", out.Error)
	}
	return []byte(out.Output), nil
}
