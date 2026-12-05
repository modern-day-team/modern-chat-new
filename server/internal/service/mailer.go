// Package service 业务服务：邮件发送等。
package service

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
)

// mailTimeout 单个连接的建连/读写上限，避免 SMTP 故障拖住请求。
const mailTimeout = 10 * time.Second

// Mailer 找回密码邮件：未配置 SMTP 时仅打日志（开发期约定）。
//
// 配置可在运行时被后台修改（系统设置页），因此读写都要加锁：
// SendResetLink 可能正被请求协程调用，而另一个协程在保存新配置。
type Mailer struct {
	mu  sync.RWMutex
	cfg config.SMTPConfig
}

func NewMailer(cfg config.SMTPConfig) *Mailer { return &Mailer{cfg: cfg} }

// SetConfig 热更新配置（后台保存系统设置后调用）。
func (m *Mailer) SetConfig(cfg config.SMTPConfig) {
	m.mu.Lock()
	m.cfg = cfg
	m.mu.Unlock()
}

// Config 返回当前配置快照（用于后台回显与连通性测试）。
func (m *Mailer) Config() config.SMTPConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

// SendResetLink 发送重置链接；失败只记日志，不影响响应（不泄露邮箱是否存在）。
//
// 兼容两种常见服务商形态：
//   - 465：隐式 TLS（QQ / 163 等），连接即加密
//   - 587 / 25：明文连接后 STARTTLS 升级，再认证
func (m *Mailer) SendResetLink(to, link, token string) {
	cfg := m.Config()
	if !cfg.Enabled() {
		// 令牌绝不进入日志（无论放在 query 还是 path）：能读日志的人不应
		// 因此获得账户接管入口。LOG_RESET_LINK 仅保留旧配置兼容，开启时
		// 也只记录目标站点的 scheme + host，便于排查走错前端。
		if cfg.LogResetLink {
			slog.Warn("mail(SMTP 未配置) 重置邮件未发送", "to", to, "target", resetTarget(link))
		} else {
			slog.Warn("mail(SMTP 未配置) 重置邮件未发送；令牌不会写入日志，请配置 SMTP 后重试", "to", to)
		}
		return
	}
	if err := deliver(cfg, to, "ModernChat 密码重置", resetBody(link, token), sesResetMail(cfg, to, token)); err != nil {
		slog.Error("mail send failed", "to", to, "provider", cfg.Provider, "err", err.Error())
		return
	}
	slog.Info("mail sent", "to", to)
}

// SendVerifyCode 发送注册验证码。
//
// 与重置链接不同，这里**返回错误**：注册接口必须能明确告诉用户
// 「邮件没发出去」，否则用户会一直等一封永远不来的邮件。
func (m *Mailer) SendVerifyCode(to, code string, ttl time.Duration) error {
	cfg := m.Config()
	if !cfg.Enabled() {
		slog.Warn("mail(SMTP 未配置) 验证码未发送", "to", to)
		return errors.New("SMTP 未配置")
	}
	body := "你的注册验证码是：" + code + "\r\n\r\n" +
		fmt.Sprintf("有效期 %d 分钟，仅可使用一次，请勿转发给他人。\r\n\r\n", int(ttl.Minutes())) +
		"若非本人操作，请忽略本邮件。\r\n"
	if err := deliver(cfg, to, "ModernChat 注册验证码", body, sesVerifyMail(cfg, to, code, ttl)); err != nil {
		slog.Error("mail send failed", "to", to, "provider", cfg.Provider, "err", err.Error())
		return err
	}
	slog.Info("mail sent", "to", to, "kind", "verify-code")
	return nil
}

// SendTest 给指定地址发一封测试邮件，返回具体错误供后台展示。
// 与找回密码不同：这里必须把失败原因暴露给站长，否则配错了也看不出。
func (m *Mailer) SendTest(to string) error {
	cfg := m.Config()
	if !cfg.Enabled() {
		return errors.New("SMTP 尚未配置（host / from 为空）")
	}
	testBody := "这是一封来自 ModernChat 后台的测试邮件。\r\n\r\n收到它说明邮件服务配置可用。\r\n"
	return deliver(cfg, to, "ModernChat 邮件测试", testBody, sesTestMail(cfg, to, testBody))
}

// deliver 按 Provider 分派：smtp 用原 net/smtp 实现，api 用通用 HTTP JSON 通道，
// ses 走腾讯云官方 SDK。配置不完整时回落 SMTP，保留原有安全语义（调用点决定失败是静默还是返回错误）。
//
// body 是 SMTP / API 通道的完整正文；ses 是给 SES 的模板化内容。
// 腾讯云要求模板体现具体业务、变量占比不超过 1:5，因此验证码与重置密码各用一个模板。
func deliver(cfg config.SMTPConfig, to, subject, body string, ses sesMail) error {
	switch cfg.Provider {
	case "api":
		if apiConfigured(cfg) {
			return sendAPIMail(cfg, to, subject, body)
		}
	case "ses":
		if sesConfigured(cfg) {
			return sendSESMail(cfg, to, subject, ses)
		}
	}
	return sendMail(cfg, to, buildPlainMessage(cfg, to, subject, body))
}

// sesVerifyMail 注册验证码邮件的模板内容（模板 240868 一类，变量 code / minutes）。
func sesVerifyMail(cfg config.SMTPConfig, to, code string, ttl time.Duration) sesMail {
	minutes := int(ttl.Minutes())
	return sesMail{
		templateID: cfg.SESTemplateID,
		vars: map[string]string{
			"code":     code,
			"email":    to,
			"minutes":  strconv.Itoa(minutes),
			"username": usernameOfEmail(to),
			"year":     strconv.Itoa(time.Now().Year()),
		},
		text: "您的注册验证码是 " + code + "，" + strconv.Itoa(minutes) + " 分钟内有效，仅可使用一次，请勿转发给他人。",
	}
}

// sesResetMail 重置密码邮件的模板内容（模板 240870 一类，变量 token / minutes）。
//
// 模板正文里由站长写死站点域名，变量只放令牌：腾讯云要求 URL 域名必须确定，
// 而部署域名随站点而变，整条链接放进变量会被判为「变量可填充范围过宽」。
func sesResetMail(cfg config.SMTPConfig, to, token string) sesMail {
	return sesMail{
		templateID: cfg.SESResetTemplateID,
		vars: map[string]string{
			"token":    token,
			"email":    to,
			"minutes":  "15",
			"username": usernameOfEmail(to),
			"year":     strconv.Itoa(time.Now().Year()),
		},
		text: "请打开 ModernChat 网站的「忘记密码」页面，把下面的重置令牌粘贴到输入框（15 分钟内有效）：\r\n\r\n" + token,
	}
}

// sesTestMail 测试邮件复用验证码模板（目的是确认通道可用，不追求业务语义）。
func sesTestMail(cfg config.SMTPConfig, to, text string) sesMail {
	return sesMail{
		templateID: cfg.SESTemplateID,
		vars: map[string]string{
			"code":     "000000",
			"email":    to,
			"minutes":  "10",
			"username": usernameOfEmail(to),
			"year":     strconv.Itoa(time.Now().Year()),
		},
		text: text,
	}
}

// resetTarget 只保留 URL 的 scheme + host；token 可能在 query 也可能在 path，
// 两者都不写入日志。解析失败返回固定占位，不回显原始链接。
func resetTarget(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "(无效地址)"
	}
	return u.Scheme + "://" + u.Host
}

// usernameOfEmail 模板里用于称呼的昵称：取邮箱 @ 前的部分。
func usernameOfEmail(email string) string {
	if i := strings.Index(email, "@"); i > 0 {
		return email[:i]
	}
	return email
}

// resetBody 重置邮件正文（链接 + 令牌原文，兼容客户端改写链接的场景）。
func resetBody(link, token string) string {
	return "请在 15 分钟内点击以下链接重置密码：\r\n\r\n" + link +
		"\r\n\r\n若链接无法点击，可打开「忘记密码」页面并把下面的令牌粘贴进去：\r\n\r\n" + token +
		"\r\n\r\n若非本人操作，请忽略本邮件。\r\n"
}

// buildResetMessage 组装 MIME 邮件：主题 RFC 2047 编码、正文 base64，避免中文乱码。
//
// 正文同时给出「链接」与「令牌原文」：邮件客户端把链接转成不可点、或被安全网关
// 改写时，用户仍能把令牌粘到找回密码页面，不至于整条流程断死。
func buildResetMessage(cfg config.SMTPConfig, to, link, token string) []byte {
	body := "请在 15 分钟内点击以下链接重置密码：\r\n\r\n" + link +
		"\r\n\r\n若链接无法点击，可打开「忘记密码」页面并把下面的令牌粘贴进去：\r\n\r\n" + token +
		"\r\n\r\n若非本人操作，请忽略本邮件。\r\n"
	return buildPlainMessage(cfg, to, "ModernChat 密码重置", body)
}

// buildPlainMessage 通用纯文本邮件组装。
func buildPlainMessage(cfg config.SMTPConfig, to, subject, body string) []byte {
	var b strings.Builder
	b.WriteString("From: ModernChat <" + cfg.From + ">\r\n")
	b.WriteString("To: <" + to + ">\r\n")
	b.WriteString("Subject: " + mime.BEncoding.Encode("UTF-8", subject) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")

	enc := base64.StdEncoding.EncodeToString([]byte(body))
	for len(enc) > 76 { // RFC 2045：每行不超过 76 字符
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return []byte(b.String())
}

func sendMail(cfg config.SMTPConfig, to string, msg []byte) error {
	host := cfg.Host
	addr := net.JoinHostPort(host, cfg.Port)
	tlsCfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	dialer := &net.Dialer{Timeout: mailTimeout}

	var conn net.Conn
	var err error
	if cfg.Port == "465" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("dial %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(mailTimeout))

	c, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp client: %w", err)
	}
	defer func() { _ = c.Close() }()

	if cfg.Port != "465" {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("starttls: %w", err)
			}
		} else if cfg.User != "" {
			// 明文连接上不允许发送凭据（smtp.PlainAuth 也会拒绝），直接报错更清晰
			return fmt.Errorf("server does not support STARTTLS; use port 465 for implicit TLS")
		}
	}

	if cfg.User != "" {
		auth := smtp.PlainAuth("", cfg.User, cfg.Pass, host)
		if err := c.Auth(auth); err != nil {
			return fmt.Errorf("auth: %w", err)
		}
	}
	if err := c.Mail(cfg.From); err != nil {
		return fmt.Errorf("mail from: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("rcpt to: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close body: %w", err)
	}
	return c.Quit()
}

// NormalizeEmail 去空格小写。
func NormalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
