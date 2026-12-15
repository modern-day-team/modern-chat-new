package mcp

import "testing"

func TestParseConfig(t *testing.T) {
	cfg, err := ParseConfig(`{"servers":[{"name":"fake","url":"https://mcp.example.com/mcp","allowedHosts":["mcp.example.com"],"token":"t"}]}`)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if len(cfg.Servers) != 1 || cfg.Servers[0].Risk != "external" || cfg.Servers[0].TimeoutSeconds != 15 {
		t.Fatalf("默认值错误: %#v", cfg.Servers)
	}
}

func TestParseConfigRejects(t *testing.T) {
	cases := []string{
		`{"servers":[{"name":"a","url":"https://x.example/mcp","allowedHosts":["x.example"]},{"name":"a","url":"https://y.example/mcp","allowedHosts":["y.example"]}]}`,
		`{"servers":[{"name":"a","url":"https://x.example/mcp","allowedHosts":["other.example"]}]}`,
		`{"servers":[{"name":"a","url":"https://x.example/mcp"}]}`,
		`{"servers":[{"name":"a","url":"http://127.0.0.1:1/mcp","allowedHosts":["127.0.0.1"]}]}`,
		`{"servers":[{"name":"a","url":"https://x.example/mcp","allowedHosts":["x.example"],"risk":"read"}]}`,
		`not-json`,
	}
	for _, raw := range cases {
		if _, err := ParseConfig(raw); err == nil {
			t.Fatalf("应拒绝: %s", raw)
		}
	}
	if cfg, err := ParseConfig(""); err != nil || len(cfg.Servers) != 0 {
		t.Fatalf("空配置应合法: %#v %v", cfg, err)
	}
}
