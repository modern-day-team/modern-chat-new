package service

import (
	"testing"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
)

func TestSESConfigured(t *testing.T) {
	base := config.SMTPConfig{
		Provider:     "ses",
		SESSecretID:  "AKIDEXAMPLE",
		SESSecretKey: "secret",
		From:         "noreply@example.com",
	}
	if !sesConfigured(base) {
		t.Fatal("完整 SES 配置应判定为可用")
	}
	for _, tc := range []struct {
		name string
		mut  func(*config.SMTPConfig)
	}{
		{"非 SES 通道", func(c *config.SMTPConfig) { c.Provider = "smtp" }},
		{"缺 SecretId", func(c *config.SMTPConfig) { c.SESSecretID = "" }},
		{"缺 SecretKey", func(c *config.SMTPConfig) { c.SESSecretKey = "" }},
		{"缺发件人", func(c *config.SMTPConfig) { c.From = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mut(&cfg)
			if sesConfigured(cfg) {
				t.Fatal("配置不完整却判定为可用")
			}
			if cfg.Enabled() != sesConfigured(cfg) {
				t.Fatal("Enabled() 与 sesConfigured() 判定不一致")
			}
		})
	}
}

func TestSESTemplateVars(t *testing.T) {
	cfg := config.SMTPConfig{
		Provider:           "ses",
		SESTemplateID:      "240868",
		SESResetTemplateID: "240870",
		From:               "noreply@example.com",
	}

	verify := sesVerifyMail(cfg, "user@example.com", "123456", 10*time.Minute)
	if verify.templateID != "240868" {
		t.Fatalf("验证码模板 ID 错误: %s", verify.templateID)
	}
	if verify.vars["code"] != "123456" || verify.vars["minutes"] != "10" ||
		verify.vars["email"] != "user@example.com" || verify.vars["username"] != "user" {
		t.Fatalf("验证码模板变量错误: %#v", verify.vars)
	}
	if verify.vars["year"] == "" {
		t.Fatal("验证码模板缺少 year")
	}

	reset := sesResetMail(cfg, "user@example.com", "tok123")
	if reset.templateID != "240870" {
		t.Fatalf("重置模板 ID 错误: %s", reset.templateID)
	}
	if reset.vars["token"] != "tok123" || reset.vars["minutes"] != "15" ||
		reset.vars["username"] != "user" {
		t.Fatalf("重置模板变量错误: %#v", reset.vars)
	}

	// 未配置重置模板时退回 Simple，正文兜底仍在
	plain := sesResetMail(config.SMTPConfig{Provider: "ses"}, "user@example.com", "tok123")
	if plain.templateID != "" || plain.text == "" {
		t.Fatal("未配模板应退回 Simple 并保留正文")
	}
}

func TestUsernameOfEmail(t *testing.T) {
	if got := usernameOfEmail("abc@example.com"); got != "abc" {
		t.Fatalf("应取 @ 前部分: %q", got)
	}
	if got := usernameOfEmail("plainaddress"); got != "plainaddress" {
		t.Fatalf("无 @ 时原样返回: %q", got)
	}
}
