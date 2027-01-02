# 邮件模板（Email Templates）

本目录存放 **SMTP 通道** 发信时使用的本地 HTML 邮件模板。程序按 `kind`
读取对应文件；本地缺失时自动从云端下载（见下文“下载器”），下载失败退回内置
最小模板，保证仍能发信。

> **用 API 发信（腾讯云 SES / SendGrid 等）不读本目录。**
> API 通道的模板必须在厂商控制台自行上传、审核并取得模板 ID，再写入站点
> 环境变量（如 `TENCENT_SES_TEMPLATE_CODE`）。本目录只服务 SMTP 通道。

## 目录与文件名

运行时目录：`data/email-templates/`（可用环境变量 `EMAIL_TEMPLATE_DIR` 覆盖）。

| kind | 中文名（云端文件名） | 本地文件名 | 用途 |
| --- | --- | --- | --- |
| `code` | 验证码 | `code.html` | 注册 / 换绑邮箱 / 二次验证的验证码 |
| `reset` | 重置密码 | `reset.html` | 找回密码链接与令牌 |
| `login` | 账号登录通知 | `login.html` | 异地/新设备登录提醒 |
| `notice` | 通知 | `notice.html` | 站内通知转邮件 |
| `announce` | 公告 | `announce.html` | 全站公告群发 |

云端 URL 规则：

```
https://raw.githubusercontent.com/modern-day-team/modern-chat-new/refs/heads/main/docs/backend/email-templates/<云端文件名>.html
```

文件名经 `url.PathEscape` 处理，中文名可直接作为 URL 路径。

## 占位符（模板变量）

不同 kind 的占位符不同，渲染时用 `strings.ReplaceAll` 替换 `{{key}}`：

- `code`：`{{code}}` `{{minutes}}` `{{username}}` `{{year}}` `{{email}}`
- `reset`：`{{token}}` `{{minutes}}` `{{username}}`
- `login`：`{{time}}` `{{loginDevice}}` `{{loginLocation}}` `{{loginIp}}`
- `notice` / `announce`：`{{noticeTitle}}` `{{noticeContent}}` `{{noticePath}}` `{{time}}`
- **所有 kind 通用**：`{{siteUrl}}` —— 站点对外根地址（如 `https://chat.example.com`），由环境变量 `SITE_URL` 提供（未配置时回退 `FRONTEND_URL` 的第一个来源）。模板里不写死任何域名，换域名只需改环境变量

> 新增变量时必须同步修改服务端 `mail_template.go` 的 `RenderMailTemplate`
> 调用处，否则占位符原样保留。

## 下载器 / 同步接口

后台接口（需 admin 登录）：

- `GET /api/v1/admin/mail-templates` — 列出全部模板的本地状态
  （kind、文件名、用途、是否存在、字节数、云端 URL）。
- `POST /api/v1/admin/mail-templates/sync` — 下载缺失模板。
  - 请求体 `{ "kind": "code" }` 只同步一类；`kind` 省略则同步全部 5 类。
  - 返回 `{ ok: true, items: [ { kind, status, bytes } ] }`，
    `status` 为 `local`（本地已有）/ `downloaded`（本次下载）/
    `builtin`（下载失败退回内置）/ `failed`（出错）。

后台“邮件模板”分组提供逐项“下载 / 重新下载”和“同步全部模板”按钮，
同步过程中实时显示 `下载中 n/total`，结束后显示 `下载完成`。

## 修改模板

1. 直接编辑本目录对应的 `.html` 文件（本地优先，不会被云端下载覆盖）。
2. 若要让所有部署共享，提交到本仓库 `docs/backend/email-templates/` 并推送 main。
3. 修改后无需重启；下一次发信即读取新文件。

## 注意事项

- 模板正文会被组装为 `Content-Type: text/html; charset=UTF-8`，并按
  RFC 2045 以 base64 每行不超过 76 字符编码。
- SMTP 通道若配置为 `api` provider，则完全走 API 通道，不读本目录。
- API 通道模板审核严格：完整链接的域名必须是已备案/确定的域名，正文不要
  包含会被判定为营销的内容。