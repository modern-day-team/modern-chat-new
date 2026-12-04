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
//   - Template：模板 ID + {{subject}} / {{content}} 变量（默认可用）
//   - Simple：base64 的纯文本 / HTML（需向腾讯云申请非模板发送权限）
//
// 因此配置 TemplateID 时走模板，留空时走 Simple；上层调用点不感知差异。
// 密钥只用于构造 SDK 凭证，不写入日志，也不回传给客户端。

const sesDefaultRegion = "ap-guangzhou"

// sesConfigured 校验 SES 通道配置是否完整（与 config.SMTPConfig.Enabled 保持一致）。
func sesConfigured(cfg config.SMTPConfig) bool {
	return cfg.Provider == "ses" && cfg.SESSecretID != "" && cfg.SESSecretKey != "" && cfg.From != ""
}

// sendSESMail 通过腾讯云 SES 发送一封纯文本邮件。
func sendSESMail(cfg config.SMTPConfig, to, subject, body string) error {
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

	if id := strings.TrimSpace(cfg.SESTemplateID); id != "" {
		templateID, err := strconv.ParseUint(id, 10, 64)
		if err != nil {
			return fmt.Errorf("SES 模板 ID 必须是数字")
		}
		data, err := sesTemplateData(subject, body)
		if err != nil {
			return err
		}
		req.Template = &ses.Template{
			TemplateID:   common.Uint64Ptr(templateID),
			TemplateData: common.StringPtr(string(data)),
		}
	} else {
		// Simple.Text 要求 base64 编码的纯文本
		req.Simple = &ses.Simple{
			Text: common.StringPtr(base64.StdEncoding.EncodeToString([]byte(body))),
		}
	}

	if _, err := client.SendEmail(req); err != nil {
		// SDK 错误里含请求 ID 与错误码，不含密钥；只回一段便于排查的摘要
		return fmt.Errorf("ses send: %w", err)
	}
	return nil
}

// sesTemplateData 生成 SES 模板变量 JSON：模板内容需包含 {{subject}} 与 {{content}}。
func sesTemplateData(subject, body string) ([]byte, error) {
	data, err := json.Marshal(map[string]string{"subject": subject, "content": body})
	if err != nil {
		return nil, fmt.Errorf("encode ses template data: %w", err)
	}
	return data, nil
}
