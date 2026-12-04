package service

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	ses "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ses/v20201002"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
)

// 腾讯云 SES 通道。
//
// SES 官方 SendEmail 接口只接受两种正文形态：
//   - Template：模板 ID + 变量（默认可用）
//   - Simple：base64 的纯文本 / HTML（需向腾讯云申请非模板发送权限）
//
// 腾讯云对模板有硬性审核要求：必须体现具体业务、变量与文字比不超过 1:5、
// 不接受「全内容」变量（会被判为「业务场景模糊、变量可填充范围过宽」）。
// 因此验证码与重置密码各用一个模板，变量分别是 code / token；
// 未配置模板 ID 时退回 Simple。
// 密钥只用于构造 SDK 凭证，不写入日志，也不回传给客户端。

// 默认地域：香港（跨境部署常见）。国内站部署请显式填 ap-guangzhou / ap-shanghai。
const sesDefaultRegion = "ap-hongkong"

// sesMail 描述一封 SES 邮件的模板化内容。
type sesMail struct {
	templateID string            // 模板 ID；空则走 Simple
	vars       map[string]string // 模板变量
	text       string            // Simple 通道正文
}

// sesConfigured 校验 SES 通道配置是否完整（与 config.SMTPConfig.Enabled 保持一致）。
func sesConfigured(cfg config.SMTPConfig) bool {
	return cfg.Provider == "ses" && cfg.SESSecretID != "" && cfg.SESSecretKey != "" && cfg.From != ""
}

// sendSESMail 通过腾讯云 SES 发送一封邮件。
func sendSESMail(cfg config.SMTPConfig, to, subject string, m sesMail) error {
	region := strings.TrimSpace(cfg.SESRegion)
	if region == "" {
		region = sesDefaultRegion
	}
	cpf := profile.NewClientProfile()
	cpf.HttpProfile.ReqTimeout = int(mailTimeout.Seconds())

	client, err := ses.NewClient(common.NewCredential(cfg.SESSecretID, cfg.SESSecretKey), region, cpf)
	if err != nil {
		return fmt.Errorf("ses client: %w", err)
	}

	req := ses.NewSendEmailRequest()
	req.FromEmailAddress = common.StringPtr(cfg.From)
	req.Subject = common.StringPtr(subject)
	req.Destination = common.StringPtrs([]string{to})
	// 验证码 / 重置链接属于触发类即时邮件，走触发型通道
	req.TriggerType = common.Uint64Ptr(1)

	if id := strings.TrimSpace(m.templateID); id != "" {
		templateID, err := strconv.ParseUint(id, 10, 64)
		if err != nil {
			return fmt.Errorf("SES 模板 ID 必须是数字")
		}
		data, err := json.Marshal(m.vars)
		if err != nil {
			return fmt.Errorf("encode ses template data: %w", err)
		}
		req.Template = &ses.Template{
			TemplateID:   common.Uint64Ptr(templateID),
			TemplateData: common.StringPtr(string(data)),
		}
	} else {
		// Simple.Text 要求 base64 编码的纯文本
		req.Simple = &ses.Simple{
			Text: common.StringPtr(base64.StdEncoding.EncodeToString([]byte(m.text))),
		}
	}

	if _, err := client.SendEmail(req); err != nil {
		// SDK 错误里含请求 ID 与错误码，不含密钥；只回一段便于排查的摘要
		return fmt.Errorf("ses send: %w", err)
	}
	return nil
}
