# SMTP Email Templates (summary)

The authoritative content is the Chinese source: `docs/backend/email-templates/README.md`.

Local HTML templates in `docs/backend/email-templates/` are used **only by the SMTP transport**. The API and Tencent Cloud SES transports send templated mail configured in the admin console and do not read these files. Keep the seven HTML files (verification code, password reset, account-center variants, announcement, notification, login alert) in sync with the variable names documented in `docs/backend/邮件模板.md`.
