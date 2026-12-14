package plugin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestSafeStreamRequestParsesSSE(t *testing.T) {
	var mu sync.Mutex
	var auth, cookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = r.Header.Get("Authorization")
		cookie = r.Header.Get("Cookie")
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = fmt.Fprint(w, "event: message\ndata: {\"choices\":[{\"delta\":{\"content\":\"你\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var got []string
	status, err := SafeStreamRequest(context.Background(), srv.URL, []byte(`{"stream":true}`),
		map[string]string{"Authorization": "Bearer test", "Cookie": "mc_auth=secret"},
		1<<20, 5*time.Second, true, func(data []byte) error {
			got = append(got, string(data))
			return nil
		})
	if err != nil {
		t.Fatalf("SafeStreamRequest: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status=%d", status)
	}
	if len(got) != 2 || got[0] != `{"choices":[{"delta":{"content":"你"}}]}` || got[1] != `{"choices":[{"delta":{"content":"好"}}]}` {
		t.Fatalf("data 回调错误: %#v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if auth != "Bearer test" {
		t.Fatalf("Authorization 未透传: %q", auth)
	}
	if cookie != "" {
		t.Fatalf("Cookie 不应透传: %q", cookie)
	}
}

func TestSafeStreamRequestRejectsNon2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = fmt.Fprint(w, `{"error":"upstream"}`)
	}))
	defer srv.Close()

	status, err := SafeStreamRequest(context.Background(), srv.URL, []byte(`{}`), nil, 1<<20, 5*time.Second, true, nil)
	if err == nil || status != http.StatusBadGateway {
		t.Fatalf("期望 502 错误: status=%d err=%v", status, err)
	}
}

func TestSafeStreamRequestRejectsNonSSEContentType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[]}`)
	}))
	defer srv.Close()

	_, err := SafeStreamRequest(context.Background(), srv.URL, []byte(`{}`), nil, 1<<20, 5*time.Second, true, nil)
	if err == nil {
		t.Fatal("非 SSE 响应应报错")
	}
}

func TestSafeStreamRequestRejectsOversize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: "+string(make([]byte, 200))+"\n\n")
	}))
	defer srv.Close()

	_, err := SafeStreamRequest(context.Background(), srv.URL, []byte(`{}`), nil, 64, 5*time.Second, true, nil)
	if err == nil {
		t.Fatal("超限响应应报错")
	}
}

func TestSafeStreamRequestRejectsPrivateByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
	}))
	defer srv.Close()

	_, err := SafeStreamRequest(context.Background(), srv.URL, []byte(`{}`), nil, 1<<20, 3*time.Second, false, nil)
	if err == nil || !errors.Is(err, ErrInvalid) {
		t.Fatalf("私网端点应被 SSRF 防护拒绝: %v", err)
	}
}

func TestSafeStreamRequestCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := SafeStreamRequest(ctx, "http://127.0.0.1:1/", []byte(`{}`), nil, 1<<20, 5*time.Second, true, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("期望 context.Canceled: %v", err)
	}
}
