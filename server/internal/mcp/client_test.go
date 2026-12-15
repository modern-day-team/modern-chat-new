package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/plugin"
)

func fakeMCPServer(t *testing.T, token string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			JSONRPC string         `json:"jsonrpc"`
			ID      int            `json:"id"`
			Method  string         `json:"method"`
			Params  map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-1")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if r.Header.Get("Mcp-Session-Id") != "sess-1" {
				http.Error(w, "missing session", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"tools": []map[string]any{{
					"name": "echo", "description": "echo input",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"input": map[string]any{"type": "string"}}},
				}}},
			})
		case "tools/call":
			if r.Header.Get("Mcp-Session-Id") != "sess-1" {
				http.Error(w, "missing session", http.StatusBadRequest)
				return
			}
			args, _ := req.Params["arguments"].(map[string]any)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("echo:%v", args["input"])}}},
			})
		default:
			http.Error(w, "unknown method", http.StatusBadRequest)
		}
	}))
}

func TestClientInitializeListCall(t *testing.T) {
	srv := fakeMCPServer(t, "secret")
	defer srv.Close()
	cfg := ServerConfig{
		Name: "fake", URL: srv.URL, Token: "secret",
		AllowedHosts: []string{"127.0.0.1"}, AllowPrivate: true, TimeoutSeconds: 5, Risk: "external",
	}
	c := NewClient(cfg)
	if err := c.Initialize(context.Background()); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	tools, err := c.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("ListTools: %#v err=%v", tools, err)
	}
	out, err := c.CallTool(context.Background(), "echo", map[string]any{"input": "hi"})
	if err != nil || out != "echo:hi" {
		t.Fatalf("CallTool: %q err=%v", out, err)
	}
}

func TestClientRejectsHostOutsideWhitelist(t *testing.T) {
	srv := fakeMCPServer(t, "secret")
	defer srv.Close()
	cfg := ServerConfig{
		Name: "fake", URL: srv.URL, Token: "secret",
		AllowedHosts: []string{"example.com"}, AllowPrivate: true, TimeoutSeconds: 5, Risk: "external",
	}
	c := NewClient(cfg)
	if err := c.Initialize(context.Background()); err == nil {
		t.Fatal("白名单外主机应被拒绝")
	}
}

func TestExtractRPCResponseSSE(t *testing.T) {
	resp := &plugin.SafeResponse{
		Header: http.Header{"Content-Type": []string{"text/event-stream; charset=utf-8"}},
		Body:   []byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"tools\":[]}}\n\n"),
	}
	raw, err := extractRPCResponse(resp)
	if err != nil {
		t.Fatalf("extractRPCResponse: %v", err)
	}
	var probe struct {
		ID int `json:"id"`
	}
	if json.Unmarshal(raw, &probe) != nil || probe.ID != 1 {
		t.Fatalf("SSE 解析错误: %s", raw)
	}
}
