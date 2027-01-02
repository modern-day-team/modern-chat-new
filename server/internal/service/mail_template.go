// 邮件模板：本地优先 + 云端兜底。
//
// 规则：SMTP 发信需要本地 HTML 模板；模板按 kind 存于 data/email-templates/。
// 本地缺失时从 GitHub raw 下载（带进度日志），下载失败退回内置最小模板。
package service

import (
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// MailTemplateDir 本地模板目录（DATA 目录下）。
var MailTemplateDir = "data/email-templates"

func init() {
	if d := strings.TrimSpace(os.Getenv("EMAIL_TEMPLATE_DIR")); d != "" {
		MailTemplateDir = d
	}
}

const mailTemplateURLPrefix = "https://raw.githubusercontent.com/modern-day-team/modern-chat-new/refs/heads/main/docs/backend/email-templates/"

// mailTemplateFiles kind -> 本地文件名。
var mailTemplateFiles = map[string]string{
	"code":     "code.html",
	"reset":    "reset.html",
	"login":    "login.html",
	"notice":   "notice.html",
	"announce": "announce.html",
}

// mailTemplateNames kind -> 云端模板文件名（中文原名，URL 由 PathEscape 生成）。
var mailTemplateNames = map[string]string{
	"code":     "验证码",
	"reset":    "重置密码",
	"login":    "账号登录通知",
	"notice":   "通知",
	"announce": "公告",
}

type mailTemplateStore struct {
	mu sync.Mutex
}

var mailTemplates = &mailTemplateStore{}

// MailTemplateList 返回全部模板的本地状态。
func MailTemplateList() []map[string]any {
	out := make([]map[string]any, 0, len(mailTemplateFiles))
	for kind := range mailTemplateFiles {
		out = append(out, map[string]any{
			"kind":   kind,
			"name":   mailTemplateFiles[kind],
			"title":  mailTemplateNames[kind],
			"exists": templateExists(kind),
			"bytes":  templateBytes(kind),
			"url":    mailTemplateURL(kind),
		})
	}
	return out
}

// EnsureMailTemplate 确保模板可用并返回来源：local（本地已有）/ downloaded（本次下载）/ builtin（下载失败兜底）。
func EnsureMailTemplate(kind string) (body string, source string, err error) {
	raw, source, err := ensureMailTemplate(kind)
	if err != nil {
		return "", "", err
	}
	return string(raw), source, nil
}

// RenderMailTemplate 渲染模板：读取本地 HTML（缺失时下载），替换 {{var}}。
//
// 所有本地 HTML 模板都可使用 {{siteUrl}}：站点对外根地址（如 https://chat.example.com）。
// 该值来自环境变量 SITE_URL（未配置时回退 FRONTEND_URL 的第一个来源，与找回密码链接同源），
// 模板与源码里都不写死任何站点域名。
func RenderMailTemplate(kind string, vars map[string]string) (string, error) {
	raw, _, err := ensureMailTemplate(kind)
	if err != nil {
		return "", err
	}
	all := make(map[string]string, len(vars)+1)
	for k, v := range vars {
		all[k] = v
	}
	if _, ok := all["siteUrl"]; !ok {
		all["siteUrl"] = mailSiteURL()
	}
	body := string(raw)
	for k, v := range all {
		// 外部变量（邮箱、用户名）必须 HTML 转义，避免注入官方邮件正文。
		body = strings.ReplaceAll(body, "{{"+k+"}}", html.EscapeString(v))
	}
	return body, nil
}

// mailSiteURL 邮件模板 {{siteUrl}} 的取值：站点对外根地址（去掉结尾斜杠）。
// 优先环境变量 SITE_URL；未配置时取 FRONTEND_URL 的第一个来源。
// 两者都未配置时返回空串（模板里的链接退化为相对路径）。
func mailSiteURL() string {
	if v := strings.TrimSpace(os.Getenv("SITE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	for _, u := range strings.Split(os.Getenv("FRONTEND_URL"), ",") {
		if v := strings.TrimSpace(u); v != "" {
			return strings.TrimRight(v, "/")
		}
	}
	return ""
}

func templatePath(kind string) string {
	name, ok := mailTemplateFiles[kind]
	if !ok {
		return ""
	}
	return filepath.Join(MailTemplateDir, name)
}

func templateExists(kind string) bool {
	p := templatePath(kind)
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

func templateBytes(kind string) int64 {
	p := templatePath(kind)
	if p == "" {
		return 0
	}
	fi, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return fi.Size()
}

func mailTemplateURL(kind string) string {
	name, ok := mailTemplateNames[kind]
	if !ok {
		return ""
	}
	return mailTemplateURLPrefix + url.PathEscape(name) + ".html"
}

func ensureMailTemplate(kind string) ([]byte, string, error) {
	p := templatePath(kind)
	if p == "" {
		return nil, "", fmt.Errorf("未知邮件模板: %s", kind)
	}

	mailTemplates.mu.Lock()
	defer mailTemplates.mu.Unlock()

	// 本地已有 → 直接读。
	if raw, err := os.ReadFile(p); err == nil {
		return raw, "local", nil
	}

	// 本地缺失 → 云端下载。
	url := mailTemplateURL(kind)
	slog.Info("下载邮件模板", "kind", kind, "url", url)
	raw, err := downloadTemplate(url)
	if err != nil {
		slog.Error("邮件模板下载失败，使用内置模板", "kind", kind, "err", err.Error())
		return []byte(builtinTemplate(kind)), "builtin", nil
	}

	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		return nil, "", err
	}
	slog.Info("下载邮件模板完成", "kind", kind, "bytes", len(raw))
	return raw, "downloaded", nil
}

func downloadTemplate(url string) ([]byte, error) {
	if url == "" {
		return nil, errors.New("空 URL")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// builtinTemplate 内置最小模板：下载失败时的兜底，保证能发信。
func builtinTemplate(kind string) string {
	switch kind {
	case "code":
		return `<div style="font-family:sans-serif"><p>你的验证码是 <b>{{code}}</b>，{{minutes}} 分钟内有效。</p></div>`
	case "reset":
		return `<div style="font-family:sans-serif"><p>重置密码链接（{{minutes}} 分钟内有效）：</p><p><a href="{{token}}">{{token}}</a></p></div>`
	case "login":
		return `<div style="font-family:sans-serif"><p>你的账号刚刚登录。</p><p>时间：{{time}}<br>设备：{{loginDevice}}<br>地点：{{loginLocation}}<br>IP：{{loginIp}}</p></div>`
	default:
		return `<div style="font-family:sans-serif"><h3>{{noticeTitle}}</h3><p>{{noticeContent}}</p></div>`
	}
}
