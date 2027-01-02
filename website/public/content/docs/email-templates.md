# 邮件模板

仓库 `docs/backend/email-templates/` 收录 7 个 HTML 邮件模板：SMTP 通道发信时会读取并渲染这些模板（见 `docs/backend/email-templates/README.md`），也可以复制到腾讯云 SES「发信模板」控制台作为 SES 模板正文。模板里的站点地址**不写死域名**，统一用 `{{siteUrl}}` 占位符；`{{siteUrl}}` 由环境变量 `SITE_URL` 提供（未配置时回退 `FRONTEND_URL` 的第一个来源），换域名只需改环境变量。

## 文件与变量

| 文件 | 用途 | 模板变量 |
|---|---|---|
| `验证码.html` | 主站注册 / 改邮箱验证码 | `code` / `minutes` / `username` / `year` / `email` / `siteUrl` |
| `账号中心-验证码.html` | SSO / Hub 账号中心验证码 | `code` / `minutes` / `username` / `year` / `email` / `siteUrl` |
| `重置密码.html` | 主站找回密码 | `token` / `minutes` / `username` / `year` / `email` / `siteUrl` |
| `账号中心-重置密码.html` | SSO / Hub 账号中心找回密码 | `token` / `minutes` / `username` / `year` / `email` / `siteUrl` |
| `公告.html` | 站点公告 | `time` / `noticeTitle` / `noticeContent` / `noticePath` / `year` / `email` / `siteUrl` |
| `通知.html` | 站点通知 | `username` / `noticeTitle` / `noticeContent` / `time` / `year` / `email` / `siteUrl` |
| `账号登录通知.html` | 新设备登录提醒 | `username` / `loginTime` / `loginDevice` / `loginLocation` / `loginIp` / `year` / `email` / `siteUrl` |

## 使用方式

1. 在腾讯云 SES 控制台新建发信模板，把对应 HTML 粘贴到模板正文。
2. 模板 ID 填进后台「系统设置 → 邮件服务」：
   - 主站验证码 → `MAIL_SES_TEMPLATE_ID` / `sesTemplateId`
   - 主站重置密码 → `MAIL_SES_RESET_TEMPLATE_ID` / `sesResetTemplateId`
3. 账号中心、公告、通知、登录提醒目前**没有发信代码**，先作为模板资源存档；后续接入时需要新增对应模板 ID 配置。

## 注意事项

- 站点地址不写死在 HTML 里：统一用 `{{siteUrl}}`，由环境变量 `SITE_URL`（未配置时取 `FRONTEND_URL` 第一项）注入；换域名只改环境变量即可。若把模板复制到腾讯云 SES 控制台使用，需把 `{{siteUrl}}` 一并加入控制台模板变量并在发送模板数据中传入。
- 变量只放短值（`code` / `token` / 时间 / 标题等），**不要把整条链接或整段正文塞进变量**；链接由 `{{siteUrl}}` + 路径 + token 查询参数组成。
- 腾讯云要求模板体现具体业务、变量与文字比例不超过 1:5；审核通常一个工作日。改模板后需重新提交审核。
- 模板中的 `{{email}}` 只用于页脚“此邮件发送至”，不是收件地址参数；收件人由 `SendEmail` 的 `Destination` 指定。
