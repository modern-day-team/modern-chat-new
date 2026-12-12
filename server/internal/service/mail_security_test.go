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
