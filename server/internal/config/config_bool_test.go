package config

import "testing"

// Config 的布尔判定方法：TurnEnabled / LegacyEnabled / SSOEnabled / AIEnabled。
// 这些是「配置齐全才启用」的安全门，覆盖核心（齐全即启用）、边界（缺任一项即禁用）、异常（空串/空白）。

func TestCallConfig_TurnEnabled(t *testing.T) {
	// TURN 三项都配置才启用
	if (CallConfig{}).TurnEnabled() {
		t.Fatal("全空时 TURN 应禁用")
	}
	// 只配部分：缺任一项即禁用
	if (CallConfig{TURNServer: "turn.example.com"}).TurnEnabled() {
		t.Fatal("缺 TURNUser 应禁用")
	}
	if (CallConfig{TURNServer: "turn.example.com", TURNUser: "user"}).TurnEnabled() {
		t.Fatal("缺 TURNPass 应禁用")
	}
	if (CallConfig{TURNUser: "user", TURNPass: "pass"}).TurnEnabled() {
		t.Fatal("缺 TURNServer 应禁用")
	}
	// 三项齐全：启用
	if !(CallConfig{TURNServer: "turn.example.com", TURNUser: "user", TURNPass: "pass"}).TurnEnabled() {
		t.Fatal("三项齐全时 TURN 应启用")
	}
}

func TestConfig_LegacyEnabled(t *testing.T) {
	// 旧站迁移：两个配置项都非空才启用
	if (Config{}).LegacyEnabled() {
		t.Fatal("全空时迁移应禁用")
	}
	if (Config{LegacyAPISecret: "secret"}).LegacyEnabled() {
		t.Fatal("缺 LegacyDBDSN 应禁用")
	}
	if (Config{LegacyDBDSN: "dsn"}).LegacyEnabled() {
		t.Fatal("缺 LegacyAPISecret 应禁用")
	}
	if !(Config{LegacyAPISecret: "secret", LegacyDBDSN: "dsn"}).LegacyEnabled() {
		t.Fatal("两项齐全时迁移应启用")
	}
}

func TestConfig_LegacyEnabled_WhitespaceOnly(t *testing.T) {
	// 异常：纯空白视为未配置（TrimSpace 后为空），应禁用
	if (Config{LegacyAPISecret: "   ", LegacyDBDSN: "  "}).LegacyEnabled() {
		t.Fatal("纯空白配置应视为未启用")
	}
}

func TestConfig_SSOEnabled(t *testing.T) {
	// 统一登录：站点地址、中心地址、客户端 ID、客户端密钥都非空才启用
	full := Config{
		SSOSiteURL:      "https://chat.example.com",
		SSOHubURL:       "https://hub.example.com",
		SSOClientID:     "client-id",
		SSOClientSecret: "client-secret",
	}
	if !full.SSOEnabled() {
		t.Fatal("四项齐全时 SSO 应启用")
	}

	// 缺任一项即禁用
	cases := []struct {
		name string
		cfg  Config
	}{
		{"缺站点地址", Config{SSOHubURL: "h", SSOClientID: "i", SSOClientSecret: "s"}},
		{"缺中心地址", Config{SSOSiteURL: "s", SSOClientID: "i", SSOClientSecret: "s"}},
		{"缺客户端ID", Config{SSOSiteURL: "s", SSOHubURL: "h", SSOClientSecret: "s"}},
		{"缺客户端密钥", Config{SSOSiteURL: "s", SSOHubURL: "h", SSOClientID: "i"}},
	}
	for _, tc := range cases {
		if tc.cfg.SSOEnabled() {
			t.Fatalf("%s：应禁用", tc.name)
		}
	}
}

func TestConfig_AIEnabled(t *testing.T) {
	// 服务端 AI 代理：BaseURL、APIKey、Model 都非空才启用
	full := Config{AIBaseURL: "https://api.example.com/v1", AIAPIKey: "key", AIModel: "gpt-4o-mini"}
	if !full.AIEnabled() {
		t.Fatal("三项齐全时 AI 应启用")
	}

	cases := []struct {
		name string
		cfg  Config
	}{
		{"缺BaseURL", Config{AIAPIKey: "k", AIModel: "m"}},
		{"缺APIKey", Config{AIBaseURL: "u", AIModel: "m"}},
		{"缺Model", Config{AIBaseURL: "u", AIAPIKey: "k"}},
	}
	for _, tc := range cases {
		if tc.cfg.AIEnabled() {
			t.Fatalf("%s：应禁用", tc.name)
		}
	}
}

func TestConfig_AIEnabled_WhitespaceOnly(t *testing.T) {
	// 异常：纯空白视为未配置
	if (Config{AIBaseURL: " ", AIAPIKey: "  ", AIModel: " "}).AIEnabled() {
		t.Fatal("纯空白 AI 配置应视为未启用")
	}
}
