// Package voicegw 调用语音凭证网关（HK-2 上的 voice-wg）为登录用户签发 TURN 临时凭据。
package voicegw

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client 是语音凭证网关的 HTTP 客户端。
type Client struct {
	baseURL string
	secret  string
	http    *http.Client
}

// issueTimeout 单次签发请求的超时。/api/call/config 在通话建立前同步调用本客户端，
// 超时过长会让「点发起通话」白等 5 秒才降级；网关正常时耗时为毫秒级。
const issueTimeout = 3 * time.Second

// issueAttempts 单次 Issue 的最大尝试次数：网关偶发抖动（重启、瞬时超时）时
// 自动重试一次，避免首次签不出 TURN 凭据就把通话降级成直连。
const issueAttempts = 2

// issueRetryDelay 两次尝试之间的间隔。
const issueRetryDelay = 200 * time.Millisecond

// issueBudget 单次 Issue 的总时间预算：重试一次也不能比改动前单次 5 秒更慢
// （单次 3s + 间隔 0.2s + 再 3s = 6.2s 会把 /api/call/config 拖慢），到点统一放弃。
const issueBudget = 4 * time.Second

// New 创建客户端。baseURL 与 secret 均来自配置，为空时返回 nil（调用方需判空）。
func New(baseURL, secret string) *Client {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" || strings.TrimSpace(secret) == "" {
		return nil
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		secret:  secret,
		http:    &http.Client{Timeout: issueTimeout},
	}
}

// Credential 是网关签发的 TURN 临时凭据。
type Credential struct {
	Username   string   `json:"username"`
	Credential string   `json:"credential"`
	ExpiresAt  int64    `json:"expiresAt"`
	URLs       []string `json:"urls"`
	STUNUrls   []string `json:"stunUrls"`
}

// Issue 为指定用户申请 TURN 凭据，ttl 为有效期秒数。
//
// 传输错误与 5xx 会重试一次（issueAttempts）；4xx 是签名/参数问题，重试无意义，直接返回。
func (c *Client) Issue(ctx context.Context, user, role string, ttl int) (*Credential, error) {
	if c == nil {
		return nil, fmt.Errorf("voicegw: not configured")
	}
	// 整体预算：包含重试在内的总耗时不超过 issueBudget；调用方 ctx 更短时以调用方为准。
	ctx, cancel := context.WithTimeout(ctx, issueBudget)
	defer cancel()

	body, err := json.Marshal(map[string]any{"user": user, "role": role, "ttl": ttl})
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, []byte(c.secret))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))

	var lastErr error
	for attempt := 1; attempt <= issueAttempts; attempt++ {
		cred, retryable, err := c.issueOnce(ctx, body, sig)
		if err == nil {
			return cred, nil
		}
		lastErr = err
		if !retryable || attempt == issueAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return nil, lastErr
		case <-time.After(issueRetryDelay):
		}
	}
	return nil, lastErr
}

// issueOnce 发送一次签发请求。retryable 表示该错误值得重试（传输失败或 5xx）。
func (c *Client) issueOnce(ctx context.Context, body []byte, sig string) (*Credential, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/issue", bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Voice-Sign", sig)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, resp.StatusCode >= http.StatusInternalServerError,
			fmt.Errorf("voicegw: status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out Credential
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, true, err
	}
	return &out, false, nil
}
