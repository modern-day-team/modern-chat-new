# Email templates

`docs/backend/email-templates/` contains 7 HTML email templates: the SMTP channel reads and renders them when sending (see `docs/backend/email-templates/README.md`), and they can also be copied into Tencent Cloud SES "email templates" in the console. Site addresses are **never hard-coded**: templates use the `{{siteUrl}}` placeholder, supplied by the `SITE_URL` environment variable (falling back to the first `FRONTEND_URL` entry), so changing domains only needs an env change.

## Files and variables

| File | Purpose | Variables |
|---|---|---|
| `验证码.html` | Main-site registration / email-change code | `code` / `minutes` / `username` / `year` / `email` / `siteUrl` |
| `账号中心-验证码.html` | SSO / Hub account-center code | `code` / `minutes` / `username` / `year` / `email` / `siteUrl` |
| `重置密码.html` | Main-site password reset | `token` / `minutes` / `username` / `year` / `email` / `siteUrl` |
| `账号中心-重置密码.html` | SSO / Hub account-center password reset | `token` / `minutes` / `username` / `year` / `email` / `siteUrl` |
| `公告.html` | Site announcement | `time` / `noticeTitle` / `noticeContent` / `noticePath` / `year` / `email` / `siteUrl` |
| `通知.html` | Site notification | `username` / `noticeTitle` / `noticeContent` / `time` / `year` / `email` / `siteUrl` |
| `账号登录通知.html` | New-device login alert | `username` / `loginTime` / `loginDevice` / `loginLocation` / `loginIp` / `year` / `email` / `siteUrl` |

## Usage

1. Create a template in Tencent Cloud SES and paste the corresponding HTML into the template body.
2. Put the template ID into Admin → System Settings → Email:
   - Main-site code → `MAIL_SES_TEMPLATE_ID` / `sesTemplateId`
   - Main-site password reset → `MAIL_SES_RESET_TEMPLATE_ID` / `sesResetTemplateId`
3. Account-center, announcement, notification and login-alert templates have **no sending code yet**; they are stored as template resources. Future integration will need additional template-ID settings.

## Notes

- Site addresses are not hard-coded in the HTML: they use `{{siteUrl}}`, injected from the `SITE_URL` environment variable (falling back to the first `FRONTEND_URL` entry), so changing domains only needs an env change. When copying a template into the Tencent Cloud SES console, declare `{{siteUrl}}` as a template variable and pass it in the template data.
- Keep variables short (`code` / `token` / time / title). **Never put a whole link or full body text into a variable**; links are built from `{{siteUrl}}` + path + token query parameter.
- Tencent Cloud requires concrete business scenarios and a variable-to-text ratio of at most 1:5; review usually takes one business day. Re-submit for review after editing a template.
- `{{email}}` is only used for the footer "sent to" line. The recipient comes from `SendEmail` `Destination`.
