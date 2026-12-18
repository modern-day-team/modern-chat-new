// Package service 业务服务：邮件发送等。
package service

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/smtp"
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
	// ses 腾讯云 SES 模板通道（凭据只来自环境变量，后台改不了）。
	ses config.SESConfig
}

func NewMailer(cfg config.SMTPConfig, ses config.SESConfig) *Mailer {
	return &Mailer{cfg: cfg, ses: ses}
}

// SetConfig 热更新配置（后台保存系统设置后调用）。
func (m *Mailer) SetConfig(cfg config.SMTPConfig) {
	m.mu.Lock()
	m.cfg = cfg
	m.mu.Unlock()
}

// MergeSESConfig 将库里保存的 SES 模板/区域/发件人合并到环境变量基准配置：
// 凭据以环境变量为准，库里旧凭据只在环境变量缺失时兜底；区域/模板/发件人以后台配置为准。
func MergeSESConfig(base config.SESConfig, cfg config.SMTPConfig) config.SESConfig {
	ses := base
	if ses.SecretID == "" && cfg.SESSecretID != "" {
		ses.SecretID = cfg.SESSecretID
	}
	if ses.SecretKey == "" && cfg.SESSecretKey != "" {
		ses.SecretKey = cfg.SESSecretKey
	}
	if cfg.SESRegion != "" {
		ses.Region = cfg.SESRegion
	}
	if ses.From == "" && cfg.From != "" {
		ses.From = cfg.From
	}
	if cfg.SESTemplateID != "" {
		ses.TemplateCode = cfg.SESTemplateID
	}
	if cfg.SESResetTemplateID != "" {
		ses.TemplateReset = cfg.SESResetTemplateID
	}
	if cfg.SESNoticeTemplateID != "" {
		ses.TemplateNotice = cfg.SESNoticeTemplateID
	}
	if cfg.SESLoginTemplateID != "" {
		ses.TemplateLogin = cfg.SESLoginTemplateID
	}
	if cfg.SESAnnounceTemplateID != "" {
		ses.TemplateAnnounce = cfg.SESAnnounceTemplateID
	}
	return ses
}

// SetSESConfig 热更新 SES 通道配置（后台保存系统设置后调用）。
func (m *Mailer) SetSESConfig(ses config.SESConfig) {
	m.mu.Lock()
	m.ses = ses
	m.mu.Unlock()
}

// Config 返回当前配置快照（用于后台回显与连通性测试）。
func (m *Mailer) Config() config.SMTPConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

// Ready 邮件服务是否具备真实投递能力：SES 或 SMTP/API 任一可用即算可用。
//
// 业务判断「站点是否配置了邮件」统一走这里（注册需邮箱验证的开关、
// 二次验证发码、改邮箱），不能只看 SMTP —— 否则配了 SES 的站点会被误判成没配邮件。
func (m *Mailer) Ready() bool {
	m.mu.RLock()
	cfg, ses := m.cfg, m.ses
	m.mu.RUnlock()
	return ses.Enabled() || cfg.Enabled()
}

// sesReady SES 通道是否可用（凭据齐全）。
func (m *Mailer) sesReady() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ses.Enabled()
}

// sesConfig 取 SES 配置快照。
func (m *Mailer) sesConfig() config.SESConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ses
}

// SendResetLink 发送重置链接；失败只记日志，不影响响应（不泄露邮箱是否存在）。
//
// 通道优先级：腾讯云 SES 模板 → 通用 API → SMTP。SES 失败且没有别的通道时
// 只记日志（调用点不回滚令牌，用户可再次发起）。
// username 用于模板里的称呼，取不到时用邮箱前缀兜底。
func (m *Mailer) SendResetLink(to, username, link, token string) {
	cfg := m.Config()
	if m.sesReady() && m.sesConfig().TemplateReset != "" {
		if err := sendSES(m.sesConfig(), config.SESPurposeReset, to, "ModernChat 密码重置",
			sesResetData(to, username, token)); err != nil {
			slog.Error("mail send failed", "to", to, "channel", "ses", "err", err.Error())
			if !cfg.Enabled() {
				return
			}
		} else {
			slog.Info("mail sent", "to", to, "channel", "ses", "purpose", "reset")
			return
		}
	}
	if !cfg.Enabled() {
		// 日志里出现完整链接 = 把可用的重置令牌暴露给所有能读日志的人
		//（日志平台、运维脚本、备份）。生产默认只记「未配置」，需要排查时
		// 显式设置 LOG_RESET_LINK=true。
		if cfg.LogResetLink {
			// 只记录链接指纹，避免任何有日志读取权限的人直接拿到可用重置令牌。
			sum := sha256.Sum256([]byte(link))
			slog.Warn("mail(邮件未配置) password reset link fingerprint", "to", to,
				"link_sha256", fmt.Sprintf("%x", sum)[:16])
		} else {
			slog.Warn("mail(邮件未配置) 重置邮件未发送；如需在日志中查看链接请设置 LOG_RESET_LINK=true",
				"to", to)
		}
		return
	}
	if err := deliverHTML(cfg, to, "ModernChat 密码重置", "reset", sesResetData(to, username, token), resetBody(link, token)); err != nil {
		slog.Error("mail send failed", "to", to, "host", cfg.Host, "port", cfg.Port, "err", err.Error())
		return
	}
	slog.Info("mail sent", "to", to)
}

// SendVerifyCode 发送验证码（注册 / 换绑邮箱 / 邮箱二次验证）。
//
// 与重置链接不同，这里**返回错误**：注册接口必须能明确告诉用户
// 「邮件没发出去」，否则用户会一直等一封永远不来的邮件。
func (m *Mailer) SendVerifyCode(to, username, code string, ttl time.Duration) error {
	if m.sesReady() && m.sesConfig().TemplateCode != "" {
		err := sendSES(m.sesConfig(), config.SESPurposeCode, to, "ModernChat 验证码",
			sesCodeData(to, username, code, ttl))
		if err == nil {
			slog.Info("mail sent", "to", to, "channel", "ses", "kind", "verify-code")
			return nil
		}
		slog.Error("mail send failed", "to", to, "channel", "ses", "err", err.Error())
		if !m.Config().Enabled() {
			return err
		}
	}
	cfg := m.Config()
	if !cfg.Enabled() {
		slog.Warn("mail(邮件未配置) 验证码未发送", "to", to)
		return errors.New("SMTP 未配置")
	}
	body := "你的注册验证码是：" + code + "\r\n\r\n" +
		fmt.Sprintf("有效期 %d 分钟，仅可使用一次，请勿转发给他人。\r\n\r\n", int(ttl.Minutes())) +
		"若非本人操作，请忽略本邮件。\r\n"
	if err := deliverHTML(cfg, to, "ModernChat 注册验证码", "code", sesCodeData(to, username, code, ttl), body); err != nil {
		slog.Error("mail send failed", "to", to, "host", cfg.Host, "port", cfg.Port, "err", err.Error())
		return err
	}
	slog.Info("mail sent", "to", to, "kind", "verify-code")
	return nil
}

// SendNotice 给单个用户发一条通知（模板 240871，变量见 sesNoticeData）。
//
// path 是站内相对路径（如 /app/notice/xxx），模板正文只保留域名 + 这个路径，
// 与 SES 审核要求一致（完整链接的域名必须是确定的）。
func (m *Mailer) SendNotice(to, username, title, content, path string) error {
	if !m.sesReady() || m.sesConfig().TemplateNotice == "" {
		return errors.New("未配置腾讯云 SES 通知模板")
	}
	if err := sendSES(m.sesConfig(), config.SESPurposeNotice, to, title,
		sesNoticeData(to, username, title, content, path)); err != nil {
		slog.Error("mail send failed", "to", to, "channel", "ses", "purpose", "notice", "err", err.Error())
		return err
	}
	slog.Info("mail sent", "to", to, "channel", "ses", "purpose", "notice")
	return nil
}

// SendAnnounce 给单个收件人发全站公告（模板 240872）。
// 群发由调用方遍历用户逐个调用 —— 模板是「发给所有人」的口径，不含收件人称呼。
func (m *Mailer) SendAnnounce(to, title, content, path string) error {
	if !m.sesReady() || m.sesConfig().TemplateAnnounce == "" {
		return errors.New("未配置腾讯云 SES 公告模板")
	}
	if err := sendSES(m.sesConfig(), config.SESPurposeAnnounce, to, title,
		sesAnnounceData(to, title, content, path)); err != nil {
		slog.Error("mail send failed", "to", to, "channel", "ses", "purpose", "announce", "err", err.Error())
		return err
	}
	slog.Info("mail sent", "to", to, "channel", "ses", "purpose", "announce")
	return nil
}

// SendTest 给指定地址发一封测试邮件，返回具体错误供后台展示。
// 与找回密码不同：这里必须把失败原因暴露给站长，否则配错了也看不出。
//
// SES 是模板发送制，没有「测试模板」：借用「通知」模板（TENCENT_SES_TEMPLATE_NOTICE）
// 发一封内容固定的测试信，验证的仍是真实链路（凭据 / 地域 / 发件域 / 模板审核）。
// 未配置通知模板时才回退到 SMTP / API 通道。
func (m *Mailer) SendTest(to string) error {
	cfg := m.Config()
	if m.sesReady() {
		ses := m.sesConfig()
		if ses.TemplateNotice != "" {
			err := sendSES(ses, config.SESPurposeNotice, to, "ModernChat 邮件测试",
				sesNoticeData(to, "", "ModernChat 邮件测试",
					"这是一封来自 ModernChat 后台的测试邮件，收到它说明腾讯云 SES 通道可用。", "/app"))
			if err != nil {
				slog.Error("mail send failed", "to", to, "channel", "ses", "purpose", "test", "err", err.Error())
				return fmt.Errorf("腾讯云 SES 发送失败：%w", err)
			}
			slog.Info("mail sent", "to", to, "channel", "ses", "purpose", "test")
			return nil
		}
		if !cfg.Enabled() {
			return errors.New("已配置腾讯云 SES 凭据，但未配置通知模板 ID（TENCENT_SES_TEMPLATE_NOTICE），无法发送测试邮件")
		}
	}
	if !cfg.Enabled() {
		return errors.New("SMTP 尚未配置（host / from 为空）")
	}
	return deliver(cfg, to, "ModernChat 邮件测试",
		"这是一封来自 ModernChat 后台的测试邮件。\r\n\r\n收到它说明邮件服务配置可用。\r\n")
}

// deliverHTML SMTP 优先本地 HTML 模板（缺失时自动下载），API 通道保持纯文本。
func deliverHTML(cfg config.SMTPConfig, to, subject, kind string, vars map[string]string, plain string) error {
	if apiConfigured(cfg) {
		return sendAPIMail(cfg, to, subject, plain)
	}
	if html, err := RenderMailTemplate(kind, vars); err == nil && html != "" {
		return sendMail(cfg, to, buildHTMLMessage(cfg, to, subject, html))
	}
	// 模板不可用（下载失败且无内置）→ 退回纯文本，保证能发信。
	return sendMail(cfg, to, buildPlainMessage(cfg, to, subject, plain))
}

// headerValue 去掉 CR/LF：邮件头必须单行，防止地址/主题里夹带的换行
// 注入额外头部（CWE-93）。收件地址在上游已用邮箱正则校验，这里是兜底。
func headerValue(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

// buildHTMLMessage 组装 HTML 邮件（正文 base64，每行 ≤76 字符）。
func buildHTMLMessage(cfg config.SMTPConfig, to, subject, html string) []byte {
	var b strings.Builder
	b.WriteString("From: ModernChat <" + headerValue(cfg.From) + ">\r\n")
	b.WriteString("To: <" + headerValue(to) + ">\r\n")
	b.WriteString("Subject: " + mime.BEncoding.Encode("UTF-8", subject) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")

	enc := base64.StdEncoding.EncodeToString([]byte(html))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return []byte(b.String())
}

// deliver 按 Provider 分派：smtp 用原 net/smtp 实现，api 用通用 HTTP JSON 通道。
// 两种通道都保留原来的安全语义（调用点决定失败是静默还是返回错误）。
func deliver(cfg config.SMTPConfig, to, subject, body string) error {
	if apiConfigured(cfg) {
		return sendAPIMail(cfg, to, subject, body)
	}
	return sendMail(cfg, to, buildPlainMessage(cfg, to, subject, body))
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
	b.WriteString("From: ModernChat <" + headerValue(cfg.From) + ">\r\n")
	b.WriteString("To: <" + headerValue(to) + ">\r\n")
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

// CanonicalEmail 去掉 + 后缀别名，仅用于发信风控/验证码计数键。
// 实际投递仍使用用户输入的原始地址，避免改变邮件路由语义。
func CanonicalEmail(s string) string {
	n := NormalizeEmail(s)
	at := strings.LastIndex(n, "@")
	if at <= 0 {
		return n
	}
	local := n[:at]
	if i := strings.Index(local, "+"); i > 0 {
		local = local[:i]
	}
	return local + n[at:]
}

// SendLoginNotice 发送「账号登录通知」（模板 240879）：SES 可用时走模板通道，
// 否则退回普通 SMTP/API 纯文本，保证只配了 SMTP 的部署也能收到登录提醒。
func (m *Mailer) SendLoginNotice(to, username, ip, device, location string) error {
	cfg := m.sesConfig()
	if cfg.Enabled() && cfg.TemplateFor(config.SESPurposeLogin) != "" {
		return sendSES(cfg, config.SESPurposeLogin, to, "账号登录通知", sesLoginData(to, username, ip, device, location))
	}
	body := "你的账号刚刚登录。\n\n" +
		"登录时间：" + time.Now().Format("2006-01-02 15:04:05") + "\n" +
		"登录设备：" + emptyTo(device, "未知设备") + "\n" +
		"登录地点：" + emptyTo(location, "未知地区") + "\n" +
		"登录 IP：" + emptyTo(ip, "未知") + "\n\n" +
		"如果这不是你本人操作，请立即修改密码。\n"
	return deliverHTML(m.Config(), to, "账号登录通知", "login", sesLoginData(to, username, ip, device, location), body)
}
