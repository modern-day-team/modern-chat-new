package service

import (
	"encoding/json"
	"testing"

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

func TestSESTemplateData(t *testing.T) {
	data, err := sesTemplateData("验证码 \"通知\"", "你的验证码是 123456\n请勿转发")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["subject"] != "验证码 \"通知\"" || got["content"] != "你的验证码是 123456\n请勿转发" {
		t.Fatalf("模板变量不一致: %#v", got)
	}
	if len(got) != 2 {
		t.Fatalf("模板变量应只有 subject/content: %#v", got)
	}
}
