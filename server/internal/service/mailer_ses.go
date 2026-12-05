package service

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	ses "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ses/v20201002"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
)

// 腾讯云 SES（邮件推送）模板通道。
//
// 为什么单独一条通道：SES 是**模板发送制**——正文在控制台审核通过后固定，
// 服务端只能传「模板 ID + 变量」，不能自由写 HTML。所以这里不做正文拼装，
// 只负责：按用途选模板、按模板里的 {{变量名}} 填一份变量表、调一次 SendEmail。
//
// 变量名必须与模板正文逐字一致，改模板就必须同步改这里的 data 构造：
//   验证码    240868  {{code}} {{email}} {{minutes}} {{username}} {{year}}
//   重置密码  240870  {{token}} {{email}} {{minutes}} {{username}} {{year}}
//   通知      240871  {{noticeTitle}} {{noticeContent}} {{noticePath}} {{username}} {{email}} {{time}} {{year}}
//   公告      240872  {{noticeTitle}} {{noticeContent}} {{noticePath}} {{email}} {{time}} {{year}}
//
// 走官方 SDK（tencentcloud-sdk-go/tencentcloud/ses），签名、重试、区域端点都由 SDK 处理，
// 这里只保留「哪个用途用哪个模板 ID」这层业务映射。

const (
	sesResetTTL   = 15 // 分钟，与 password_reset 的 15 分钟有效期一致
	sesTimeLayout = "2006-01-02 15:04:05"
)

// sendSES 按用途选模板发送一封信。返回错误供调用方决定「静默」还是「明说」。
// TriggerType：验证码/重置这类点对点触发邮件用 1（触发类），通知/公告用 0（群发类）。
func sendSES(cfg config.SESConfig, purpose config.SESPurpose, to, subject string, data map[string]string) error {
	tplRaw := strings.TrimSpace(cfg.TemplateFor(purpose))
	if tplRaw == "" {
		return fmt.Errorf("腾讯云 SES 未配置 %s 用途的模板 ID", purpose)
	}
	tplID, err := strconv.ParseUint(tplRaw, 10, 64)
	if err != nil {
		return fmt.Errorf("腾讯云 SES 模板 ID 非法（%s）：%w", tplRaw, err)
	}
	dataJSON, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode ses template data: %w", err)
	}

	credential := common.NewCredential(cfg.SecretID, cfg.SecretKey)
	clientProfile := profile.NewClientProfile()
	clientProfile.HttpProfile.ReqTimeout = int(mailTimeout / time.Second)
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "ap-guangzhou"
	}
	client, err := ses.NewClient(credential, region, clientProfile)
	if err != nil {
		return fmt.Errorf("init ses client: %w", err)
	}

	req := ses.NewSendEmailRequest()
	req.FromEmailAddress = common.StringPtr(cfg.From)
	req.Destination = common.StringPtrs([]string{to})
	if s := strings.TrimSpace(subject); s != "" {
		req.Subject = common.StringPtr(s)
	}
	trigger := sesTriggerType(purpose)
	req.TriggerType = common.Uint64Ptr(trigger)
	req.Template = &ses.Template{
		TemplateID:   common.Uint64Ptr(tplID),
		TemplateData: common.StringPtr(string(dataJSON)),
	}

	resp, err := client.SendEmail(req)
	if err != nil {
		// SDK 已把 {"Response":{"Error":{...}}} 转成 *errors.APIError，错误串里自带 Code/Message。
		return fmt.Errorf("ses sendemail: %w", err)
	}
	if resp == nil || resp.Response == nil {
		return fmt.Errorf("ses sendemail: 空响应")
	}
	if resp.Response.MessageId == nil || *resp.Response.MessageId == "" {
		return fmt.Errorf("ses sendemail: 未返回 MessageId")
	}
	return nil
}

// sesTriggerType 点对点触发邮件 = 1；群发/通知类 = 0。
func sesTriggerType(purpose config.SESPurpose) uint64 {
	switch purpose {
	case config.SESPurposeCode, config.SESPurposeReset:
		return 1
	}
	return 0
}

// ---- 模板变量表（与模板正文逐字对应） ----

// sesDisplayName 模板里的 {{username}}：注册阶段还没有账号名，用邮箱前缀兜底，
// 免得邮件里出现空白称呼。
func sesDisplayName(username, email string) string {
	if u := strings.TrimSpace(username); u != "" {
		return u
	}
	if at := strings.IndexByte(email, '@'); at > 0 {
		return email[:at]
	}
	return email
}

// sesYear 模板页脚里的版权年份。
func sesYear(now time.Time) string { return strconv.Itoa(now.Year()) }

// sesCodeData 验证码模板变量：code / email / minutes / username / year
func sesCodeData(to, username, code string, ttl time.Duration) map[string]string {
	now := time.Now()
	return map[string]string{
		"code":     code,
		"email":    to,
		"minutes":  strconv.Itoa(int(ttl.Minutes())),
		"username": sesDisplayName(username, to),
		"year":     sesYear(now),
	}
}

// sesResetData 重置密码模板变量：token / email / minutes / username / year
func sesResetData(to, username, token string) map[string]string {
	now := time.Now()
	return map[string]string{
		"token":    token,
		"email":    to,
		"minutes":  strconv.Itoa(sesResetTTL),
		"username": sesDisplayName(username, to),
		"year":     sesYear(now),
	}
}

// sesNoticeData 单人通知模板变量：noticeTitle / noticeContent / noticePath / username / email / time / year
func sesNoticeData(to, username, title, content, path string) map[string]string {
	now := time.Now()
	return map[string]string{
		"noticeTitle":   title,
		"noticeContent": content,
		"noticePath":    path,
		"username":      sesDisplayName(username, to),
		"email":         to,
		"time":          now.Format(sesTimeLayout),
		"year":          sesYear(now),
	}
}

// sesAnnounceData 全站公告模板变量：noticeTitle / noticeContent / noticePath / email / time / year
// 公告是「发给所有人」的口径，所以不区分收件人用户名。
func sesAnnounceData(to, title, content, path string) map[string]string {
	now := time.Now()
	return map[string]string{
		"noticeTitle":   title,
		"noticeContent": content,
		"noticePath":    path,
		"email":         to,
		"time":          now.Format(sesTimeLayout),
		"year":          sesYear(now),
	}
}

// sesLoginData 组装「账号登录通知」模板（240879）的变量：变量名必须与后台审核通过的模板逐字一致。
func sesLoginData(to, username, ip, device, location string) map[string]string {
	now := time.Now()
	return map[string]string{
		"username":      sesDisplayName(username, to),
		"email":         to,
		"loginTime":     now.Format("2006-01-02 15:04:05"),
		"loginDevice":   emptyTo(device, "未知设备"),
		"loginLocation": emptyTo(location, "未知地区"),
		"loginIp":       emptyTo(ip, "未知"),
		"year":          sesYear(now),
	}
}

// emptyTo 空串时给一个占位值，避免模板里出现空白单元格。
func emptyTo(v, fallback string) string {
	if len(v) == 0 {
		return fallback
	}
	return v
}
