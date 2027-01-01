package voicegw

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestClientIssueSignsRequest(t *testing.T) {
	const secret = "s3cret"

	var gotBody []byte
	var gotSign string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody = readAll(r)
		gotSign = r.Header.Get("X-Voice-Sign")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Credential{
			Username:   "1700000000:alice",
			Credential: "cred",
			ExpiresAt:  1700000000,
			URLs:       []string{"turn:1.2.3.4:3478?transport=udp"},
			STUNUrls:   []string{"stun:1.2.3.4:3478"},
		})
	}))
	defer srv.Close()

	c := New(srv.URL, secret)
	if c == nil {
		t.Fatal("New returned nil for configured client")
	}
	cred, err := c.Issue(context.Background(), "alice", "user", 3600)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	if cred.Username != "1700000000:alice" {
		t.Fatalf("unexpected username: %q", cred.Username)
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(gotBody)
	want := hex.EncodeToString(mac.Sum(nil))
	if gotSign != want {
		t.Fatalf("signature mismatch: got %q want %q", gotSign, want)
	}

	var payload map[string]any
	if err := json.Unmarshal(gotBody, &payload); err != nil {
		t.Fatalf("body is not valid json: %v", err)
	}
	if payload["user"] != "alice" || payload["role"] != "user" {
		t.Fatalf("unexpected payload: %v", payload)
	}
}

func TestNewReturnsNilWhenNotConfigured(t *testing.T) {
	if New("", "secret") != nil {
		t.Fatal("expected nil client for empty url")
	}
	if New("http://x", "") != nil {
		t.Fatal("expected nil client for empty secret")
	}
}

func TestIssuePropagatesServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("bad_signature"))
	}))
	defer srv.Close()

	c := New(srv.URL, "secret")
	if _, err := c.Issue(context.Background(), "alice", "user", 60); err == nil {
		t.Fatal("expected error for 401 response")
	}
}

func readAll(r *http.Request) []byte {
	buf := make([]byte, 0, 512)
	tmp := make([]byte, 512)
	for {
		n, err := r.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	return buf
}

// 网关 5xx / 传输错误属于瞬时故障：应自动重试一次并最终拿到凭据。
// 背景：语音网关曾因单线程阻塞导致主站 /issue 5 秒超时、TURN 凭据下发失败，
// 开启强制中继时用户直接连不上语音通话。
func TestIssueRetriesOnceOnServerError(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("bad gateway"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Credential{Username: "1:bob", Credential: "cred"})
	}))
	defer srv.Close()

	cred, err := New(srv.URL, "secret").Issue(context.Background(), "bob", "user", 3600)
	if err != nil {
		t.Fatalf("第二次尝试应成功，实际 %v", err)
	}
	if cred == nil || cred.Username != "1:bob" {
		t.Fatalf("返回凭据不符合预期：%+v", cred)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("期望请求 2 次（首次 502 + 重试 1 次），实际 %d", got)
	}
}

// 4xx（签名/参数问题）不应重试：重试只会放大错误且拖慢通话建立。
func TestIssueDoesNotRetryOnClientError(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("bad_signature"))
	}))
	defer srv.Close()

	if _, err := New(srv.URL, "secret").Issue(context.Background(), "bob", "user", 60); err == nil {
		t.Fatal("401 应返回错误")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("4xx 不应重试，期望请求 1 次，实际 %d", got)
	}
}

// 签发失败原因码：前端要按它展示「具体无法中转的原因」，不能让所有错误都变成一句笼统提示。
func TestReasonMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"deadline", context.DeadlineExceeded, ReasonTimeout},
		{"canceled", fmt.Errorf("Post \"x\": %w", context.Canceled), ReasonFailed},
		{"wrapped-deadline", fmt.Errorf("Post \"x\": %w", context.DeadlineExceeded), ReasonTimeout},
		{"4xx", &StatusError{Code: 401, Body: "bad_signature"}, ReasonRejected},
		{"5xx", &StatusError{Code: 503, Body: "boom"}, ReasonServer},
		{"bad-json", fmt.Errorf("%w: unexpected EOF", errBadResponse), ReasonBadResponse},
		{"unreachable", &url.Error{Op: "Post", URL: "https://voice.invalid/issue", Err: errors.New("dial tcp: connection refused")}, ReasonUnreachable},
		{"other", errors.New("some weird failure"), ReasonFailed},
	}
	for _, c := range cases {
		if got := Reason(c.err); got != c.want {
			t.Fatalf("%s: Reason(%v) = %q, want %q", c.name, c.err, got, c.want)
		}
	}
}

// 网关返回非 JSON 时应归类为 bad_response（且重试一次）。
func TestIssueBadResponseReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("not-json"))
	}))
	defer srv.Close()
	_, err := New(srv.URL, "secret").Issue(context.Background(), "bob", "user", 60)
	if err == nil {
		t.Fatal("非 JSON 响应应返回错误")
	}
	if got := Reason(err); got != ReasonBadResponse {
		t.Fatalf("Reason = %q, want %q (err=%v)", got, ReasonBadResponse, err)
	}
}

// 网关拒绝（401）应归类为 rejected。
func TestIssueRejectedReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("bad_signature"))
	}))
	defer srv.Close()
	_, err := New(srv.URL, "secret").Issue(context.Background(), "bob", "user", 60)
	if got := Reason(err); got != ReasonRejected {
		t.Fatalf("Reason = %q, want %q (err=%v)", got, ReasonRejected, err)
	}
}
