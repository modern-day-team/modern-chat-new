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

// New 创建客户端。baseURL 与 secret 均来自配置，为空时返回 nil（调用方需判空）。
func New(baseURL, secret string) *Client {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" || strings.TrimSpace(secret) == "" {
		return nil
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		secret:  secret,
		http:    &http.Client{Timeout: 5 * time.Second},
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
func (c *Client) Issue(ctx context.Context, user, role string, ttl int) (*Credential, error) {
	if c == nil {
		return nil, fmt.Errorf("voicegw: not configured")
	}
	body, err := json.Marshal(map[string]any{"user": user, "role": role, "ttl": ttl})
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, []byte(c.secret))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/issue", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Voice-Sign", sig)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("voicegw: status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out Credential
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}
