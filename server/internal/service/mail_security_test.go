package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCanonicalEmail(t *testing.T) {
	cases := map[string]string{
		"User+tag@Example.com": "user@example.com",
		"user@example.com":     "user@example.com",
		"a+b+c@x.test":         "a@x.test",
	}
	for in, want := range cases {
		if got := CanonicalEmail(in); got != want {
			t.Fatalf("CanonicalEmail(%q)=%q want %q", in, got, want)
		}
	}
}

func TestRenderMailTemplateEscapesVars(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "code.html"), []byte(`<p>{{email}}</p>`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := MailTemplateDir
	MailTemplateDir = dir
	t.Cleanup(func() { MailTemplateDir = old })
	body, err := RenderMailTemplate("code", map[string]string{"email": `"<b>x</b>"@example.com`})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, "<b>") || !strings.Contains(body, "&lt;b&gt;") {
		t.Fatalf("模板变量必须 HTML 转义: %s", body)
	}
}

// 邮件模板里的站点地址不写死：统一走 {{siteUrl}}，由环境变量 SITE_URL 注入
// （未配置时回退 FRONTEND_URL 的第一个来源）。
func TestRenderMailTemplateSiteURLFromEnv(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "reset.html"), []byte(`<a href="{{siteUrl}}/app/reset?token={{token}}">reset</a>`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := MailTemplateDir
	MailTemplateDir = dir
	t.Cleanup(func() { MailTemplateDir = old })

	t.Setenv("SITE_URL", "https://chat.example.com/")
	t.Setenv("FRONTEND_URL", "https://ignored.example.com")
	body, err := RenderMailTemplate("reset", map[string]string{"token": "abc"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `href="https://chat.example.com/app/reset?token=abc"`) {
		t.Fatalf("SITE_URL 应注入到 {{siteUrl}}: %s", body)
	}

	// 未配置 SITE_URL：回退 FRONTEND_URL 的第一个来源（去掉首尾空白与结尾斜杠）
	t.Setenv("SITE_URL", "")
	t.Setenv("FRONTEND_URL", " https://a.example.com , https://b.example.com")
	body, err = RenderMailTemplate("reset", map[string]string{"token": "abc"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `href="https://a.example.com/app/reset?token=abc"`) {
		t.Fatalf("未配置 SITE_URL 时应回退 FRONTEND_URL 第一项: %s", body)
	}
}
