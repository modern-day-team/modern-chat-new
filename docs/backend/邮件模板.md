# 邮件模板

仓库 `docs/backend/email-templates/` 收录 7 个 HTML 邮件模板，供腾讯云 SES「发信模板」在控制台复制粘贴使用。当前项目**没有代码直接读取这些文件**：SES 通道仍通过模板 ID 发送，模板正文在腾讯云控制台维护；SMTP / API 通道继续发送纯文本正文，不受这些 HTML 影响。

## 文件与变量

| 文件 | 用途 | 模板变量 | 写死的域名 |
|---|---|---|---|
| `验证码.html` | 主站注册 / 改邮箱验证码 | `code` / `minutes` / `username` / `year` / `email` | `newchat.modern-chat.top` |
| `账号中心-验证码.html` | SSO / Hub 账号中心验证码 | `code` / `minutes` / `username` / `year` / `email` | `login.modern-chat.top` |
| `重置密码.html` | 主站找回密码 | `token` / `minutes` / `username` / `year` / `email` | `newchat.modern-chat.top` |
| `账号中心-重置密码.html` | SSO / Hub 账号中心找回密码 | `token` / `minutes` / `username` / `year` / `email` | `login.modern-chat.top` |
| `公告.html` | 站点公告 | `time` / `noticeTitle` / `noticeContent` / `noticePath` / `year` / `email` | `newchat.modern-chat.top` |
| `通知.html` | 站点通知 | `username` / `noticeTitle` / `noticeContent` / `time` / `year` / `email` | `newchat.modern-chat.top` |
| `账号登录通知.html` | 新设备登录提醒 | `username` / `loginTime` / `loginDevice` / `loginLocation` / `loginIp` / `year` / `email` | `newchat.modern-chat.top` |

## 使用方式

1. 在腾讯云 SES 控制台新建发信模板，把对应 HTML 粘贴到模板正文。
2. 模板 ID 填进后台「系统设置 → 邮件服务」：
   - 主站验证码 → `MAIL_SES_TEMPLATE_ID` / `sesTemplateId`
   - 主站重置密码 → `MAIL_SES_RESET_TEMPLATE_ID` / `sesResetTemplateId`
3. 账号中心、公告、通知、登录提醒目前**没有发信代码**，先作为模板资源存档；后续接入时需要新增对应模板 ID 配置。

## 注意事项

- HTML 里写死了站点域名。换域名时要先改模板正文再重新上传腾讯云，不能只改环境变量。
- 变量只放短值（`code` / `token` / 时间 / 标题等），**不要把整条链接或整段正文塞进变量**；链接的域名由模板正文写死，token 只作为 query 参数拼接。
- 腾讯云要求模板体现具体业务、变量与文字比例不超过 1:5；审核通常一个工作日。改模板后需重新提交审核。
- 模板中的 `{{email}}` 只用于页脚“此邮件发送至”，不是收件地址参数；收件人由 `SendEmail` 的 `Destination` 指定。
