package agentd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakeExecutor struct {
	out   []byte
	err   error
	delay time.Duration
}

func (f fakeExecutor) Execute(ctx context.Context, tool string, input []byte) ([]byte, error) {
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.out, f.err
}

func doExec(t *testing.T, h http.Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/execute", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHandlerAuthAndExecute(t *testing.T) {
	h := NewHandler(fakeExecutor{out: []byte("sandbox-ok")}, "secret", []string{"echo"})

	if rec := doExec(t, h, "", `{"tool":"echo","input":"hi"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("缺 token 应 401: %d", rec.Code)
	}
	if rec := doExec(t, h, "wrong", `{"tool":"echo","input":"hi"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("错 token 应 401: %d", rec.Code)
	}
	rec := doExec(t, h, "secret", `{"tool":"echo","input":"hi"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("执行应 200: %d %s", rec.Code, rec.Body.String())
	}
	var out executeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.OK || out.Output != "sandbox-ok" {
		t.Fatalf("响应错误: %s err=%v", rec.Body.String(), err)
	}
}

func TestHandlerRejectsBadRequests(t *testing.T) {
	h := NewHandler(fakeExecutor{out: []byte("x")}, "secret", []string{"echo"})
	for _, tc := range []struct {
		name string
		body string
		code int
	}{
		{"非法 JSON", `{`, http.StatusBadRequest},
		{"未知字段", `{"tool":"echo","input":"x","evil":1}`, http.StatusBadRequest},
		{"工具不在白名单", `{"tool":"rm","input":"x"}`, http.StatusForbidden},
		{"输入超限", `{"tool":"echo","input":"` + strings.Repeat("a", 65<<10) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		if rec := doExec(t, h, "secret", tc.body); rec.Code != tc.code {
			t.Fatalf("%s: code=%d body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}
}

func TestHandlerToolErrorIs200(t *testing.T) {
	h := NewHandler(fakeExecutor{err: fmt.Errorf("boom")}, "secret", []string{"echo"})
	rec := doExec(t, h, "secret", `{"tool":"echo","input":"x"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("工具失败应 200: %d", rec.Code)
	}
	var out executeResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.OK || out.Error != "boom" {
		t.Fatalf("响应错误: %s", rec.Body.String())
	}
}

func TestHandlerHealthzAndMetrics(t *testing.T) {
	h := NewHandler(fakeExecutor{out: []byte("x")}, "secret", []string{"echo"})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("healthz: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("metrics 无 token 应 401: %d", rec.Code)
	}
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "agentd_tool_total") {
		t.Fatalf("metrics: %d %s", rec.Code, rec.Body.String())
	}
}

func TestClientExecute(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req executeRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Tool == "bad" {
			_ = json.NewEncoder(w).Encode(executeResponse{OK: false, Error: "boom"})
			return
		}
		_ = json.NewEncoder(w).Encode(executeResponse{OK: true, Output: "echo:" + req.Input})
	}))
	defer srv.Close()

	c := NewClient(strings.TrimPrefix(srv.URL, "http://"), "secret", 2*time.Second)
	out, err := c.Execute(context.Background(), "echo", []byte("hi"))
	if err != nil || string(out) != "echo:hi" {
		t.Fatalf("Execute: out=%q err=%v", out, err)
	}
	if _, err := c.Execute(context.Background(), "bad", nil); err == nil {
		t.Fatal("工具错误应返回 error")
	}
}
