package plugin

import "testing"

func TestSafeDynamicContentType(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		requested string
		want      string
	}{
		{"JSON 响应自动识别", `{"ok":true}`, "", "application/json; charset=utf-8"},
		{"JSON 响应忽略上游 html 声明", `{"ok":true}`, "text/html; charset=utf-8", "application/json; charset=utf-8"},
		{"HTML 正文强制纯文本", `<script>alert(1)</script>`, "text/html", "text/plain; charset=utf-8"},
		{"HTML 正文无声明也强制纯文本", `<!doctype html><h1>x</h1>`, "", "text/plain; charset=utf-8"},
		{"SVG 正文强制纯文本", `<svg onload=alert(1)></svg>`, "image/svg+xml", "text/plain; charset=utf-8"},
		{"插件显式声明 JSON", `not-json`, "application/json; charset=utf-8", "application/json; charset=utf-8"},
		{"插件声明 +json 变体", `not-json`, "application/vnd.api+json", "application/json; charset=utf-8"},
		{"纯文本保持纯文本", `hello`, "text/plain", "text/plain; charset=utf-8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := safeDynamicContentType([]byte(tc.body), tc.requested); got != tc.want {
				t.Fatalf("safeDynamicContentType(%q, %q) = %q, want %q", tc.body, tc.requested, got, tc.want)
			}
		})
	}
}
