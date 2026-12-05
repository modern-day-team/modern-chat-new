# Email templates

`docs/backend/email-templates/` contains 7 HTML email templates intended to be copied into Tencent Cloud SES "email templates" in the console. The current code **does not read these files directly**: SES still sends by template ID, with template bodies maintained in the Tencent Cloud console. SMTP / API channels keep sending plain-text bodies and are unaffected.

## Files and variables

| File | Purpose | Variables | Hard-coded domain |
|---|---|---|---|
| `验证码.html` | Main-site registration / email-change code | `code` / `minutes` / `username` / `year` / `email` | `newchat.modern-chat.top` |
| `账号中心-验证码.html` | SSO / Hub account-center code | `code` / `minutes` / `username` / `year` / `email` | `login.modern-chat.top` |
| `重置密码.html` | Main-site password reset | `token` / `minutes` / `username` / `year` / `email` | `newchat.modern-chat.top` |
| `账号中心-重置密码.html` | SSO / Hub account-center password reset | `token` / `minutes` / `username` / `year` / `email` | `login.modern-chat.top` |
| `公告.html` | Site announcement | `time` / `noticeTitle` / `noticeContent` / `noticePath` / `year` / `email` | `newchat.modern-chat.top` |
| `通知.html` | Site notification | `username` / `noticeTitle` / `noticeContent` / `time` / `year` / `email` | `newchat.modern-chat.top` |
| `账号登录通知.html` | New-device login alert | `username` / `loginTime` / `loginDevice` / `loginLocation` / `loginIp` / `year` / `email` | `newchat.modern-chat.top` |

## Usage

1. Create a template in Tencent Cloud SES and paste the corresponding HTML into the template body.
2. Put the template ID into Admin → System Settings → Email:
   - Main-site code → `MAIL_SES_TEMPLATE_ID` / `sesTemplateId`
   - Main-site password reset → `MAIL_SES_RESET_TEMPLATE_ID` / `sesResetTemplateId`
3. Account-center, announcement, notification and login-alert templates have **no sending code yet**; they are stored as template resources. Future integration will need additional template-ID settings.

## Notes

- Domains are hard-coded in the HTML. On a domain change, edit the template body and re-upload it; changing env vars is not enough.
- Keep variables short (`code` / `token` / time / title). **Never put a whole link or full body text into a variable**; the domain is fixed in the template body and the token is appended as a query parameter.
- Tencent Cloud requires concrete business scenarios and a variable-to-text ratio of at most 1:5; review usually takes one business day. Re-submit for review after editing a template.
- `{{email}}` is only used for the footer "sent to" line. The recipient comes from `SendEmail` `Destination`.
