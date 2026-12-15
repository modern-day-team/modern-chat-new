package mcp

import (
	"context"
	"testing"
)

func TestDiscoverAndCall(t *testing.T) {
	srv := fakeMCPServer(t, "secret")
	defer srv.Close()
	m := Discover(context.Background(), &Config{Servers: []ServerConfig{{
		Name: "fake", URL: srv.URL, Token: "secret",
		AllowedHosts: []string{"127.0.0.1"}, AllowPrivate: true, TimeoutSeconds: 5, Risk: "external",
	}}})
	tools := m.Tools()
	if len(tools) != 1 {
		t.Fatalf("tools len=%d", len(tools))
	}
	tool := tools[0]
	if tool.ModelName != "mcp_fake_echo" || tool.Server != "fake" || tool.RemoteName != "echo" || tool.Risk != "external" {
		t.Fatalf("tool=%#v", tool)
	}
	out, err := m.Call(context.Background(), tool.ModelName, map[string]any{"input": "hi"})
	if err != nil || out != "echo:hi" {
		t.Fatalf("Call: %q err=%v", out, err)
	}
	if _, err := m.Call(context.Background(), "missing", nil); err == nil {
		t.Fatal("未知工具应报错")
	}
}
