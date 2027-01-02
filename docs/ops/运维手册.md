# ModernChat 运维手册

> 面向**部署与维护**的人：环境变量、部署形态、备份升级、日志与排障。
> 接口契约见 [后端需求规格.md](后端需求规格.md)，前端见 [前端技术方案.md](前端技术方案.md)。

---

## 1. 部署形态

**技术前提**：单实例自托管。MySQL 8.0 是唯一必需依赖；Redis（限流共享配额 + 跨实例踢线广播）与 SMTP（找回密码邮件）都是**可选**，缺省时自动降级。多实例部署需配 Redis：限流共享配额，且封禁/单设备下线通过 Pub/Sub 即时广播到全部实例（详见 §2.1 `REDIS_ADDR`）；在线状态当前仍为本进程内存、不做跨实例聚合（设计文档 §9.5 二期边界）。

> **消息链路仍只支持单实例**：`message_outbox` 由各进程自己的 worker 消费，`message` / `conv_change` 帧也只写到本进程的 Hub。多副本时，连在实例 B 的用户收不到实例 A 上发出的消息（Redis 只解决限流与踢线，不承担消息投递）。生产要么保持单实例，要么在前置代理按会话/用户做粘性路由；真正的跨实例广播列入二期。

```
浏览器 ──HTTPS──▶ nginx（静态资源 + /api 反代 + /ws 升级）
                        │
                        └──▶ modernchat-server（:8080）──▶ MySQL 8.0
```

配置样例：

- `deploy/nginx.conf.example` —— 裸机部署（systemd + nginx）
- `deploy/nginx.compose.conf` —— Docker Compose 部署

**nginx 必须为 `/ws` 配置 Upgrade 头**，否则 WebSocket 握手失败（见 §7）。

### 1.0 单二进制部署（可选，`embedweb`）

默认构建**不嵌入**前端，静态资源仍由 nginx 托管。需要「下载一个文件就能跑」时（内网试跑、单板机、演示环境），可以用构建标签把 `web/dist` 打进二进制：

```bash
cd web && npm ci && npm run build        # 产出 web/dist（含预压缩的 .gz/.br）
cp -r web/dist server/internal/webui/site   # 该目录已 gitignore
cd ../server && go build -tags embedweb -o bin/modernchat-server ./cmd/server
```

- 未使用 `-tags embedweb` 时 `webui.Assets()` 返回 `nil`，进程不注册兜底路由，行为与改造前一致；用标签构建后，未匹配的路径会按 SPA 规则回退 `index.html`。
- `site/` 未填充（只有 `.gitkeep`）或没有 `index.html` 时不会 panic：`Assets()` 记一条 error 日志并返回 `nil`，服务照常启动（只是不提供前端页面）。
- **缓存语义**：`assets/` 前缀按「内容哈希 ⇒ 不可变」给一年 `immutable`；`index.html` 与其余文件 `no-cache`，保证发版后立刻生效。
- **`/api/`、`/ws`、`/uploads/` 下的未匹配路径仍返回 404**，绝不回退成 HTML——否则前端会把 HTML 当 JSON 解析，报出与真实原因无关的错误。
- **压缩**：单二进制模式下前端响应会经过应用的 gzip 中间件（BestSpeed，<1KB 不压），路径与 nginx 的 `gzip_static` 不同但结果可用。公网大流量仍建议用 nginx 托管静态资源（brotli + CDN + 长缓存），单二进制适合内网与低频访问。
- **不适用**：需要按文件名做边缘缓存规则、或要把前端发到 CDN 的场景——嵌入后前端与二进制同生命周期，改前端必须重新发版二进制。


### 1.1 官网 + 聊天室同域部署（本实例采用）

官网与聊天前端可以部署在同一个域名下，聊天室挂在子路径 `/app/`：

```
https://chat.example.com/            → 官网静态产物（website/dist，history 路由）
https://chat.example.com/app/        → 聊天前端（web/dist，vite base '/app/'）
https://chat.example.com/api/ /ws    → modernchat-server
https://chat.example.com/qiniu/<key> → 对象存储 CDN（私有空间，需签名）
```

要点：

- 聊天前端构建时 `base` 必须是 `/app/`，否则 `assets/`、`sw.js`、`manifest.webmanifest` 全部 404；
- `/app/` 用 `try_files $uri $uri/ /app/index.html` 做 SPA 回退，且 `index.html` / `sw.js` 必须禁缓存；
- 静态资源的正则缓存规则（`~* \.(js|css|png|...)$`）要能命中 `/app/assets/*`，所以 `/app/` 用普通前缀而不是 `^~`；
- 官网文档镜像在 `/content/docs/`（公开内容）：宝塔面板默认的「禁止访问敏感文件」正则（`~*`，大小写不敏感匹配 `CHANGELOG.md` / `README.md` / `LICENSE`）会把镜像里同名的 `changelog.md`、`*-readme.md` 以及文档站路由 `/docs/` 下同样以这些名字结尾的 URL 一起拦成 404（文档页显示「文档加载失败」、刷新 404），必须加 `location ^~ /content/docs/` 与 `location ^~ /docs` 两个前缀块绕开（`^~` 优先于正则）；官网 history 回退的 `location /` 同样必须有。站点根目录的 `CHANGELOG.md` / `README.md` / `LICENSE` / `.env` 等仍按原规则拒绝访问；
- 反代对象存储时，**不要把域名写死在 `proxy_pass`**：nginx 加载配置时就会解析它，域名解析失败会让 `nginx -t`
  直接 emerg（整站 reload 失败）。用 `resolver` + 变量形式延迟解析。

---

## 2. 环境变量全表

> **反向代理（2026-12 安全加固）**：`TRUSTED_PROXIES` 必须覆盖 nginx 地址/网段；nginx 所有 location（含 `/ws`）都要覆盖 `X-Forwarded-For`，不要透传客户端原值。compose 默认网段为 `172.28.0.0/16`。安装目录的 `/server/`、`/data/`、`/.git/`、`.env` 已在示例 vhost 中拒绝访问。



后端从环境变量读取全部配置（`server/internal/config/config.go`），`.env` 文件在 `server/` 目录（已被 gitignore，**不要提交**）。

| 变量 | 默认值 | 必填 | 说明 |
|---|---|---|---|
| `PORT` | `8080` | 否 | 后端监听端口 |
| `GIN_MODE` | `release` | 否 | 生产固定 `release`；`debug` 时允许自动生成随机 `JWT_SECRET` |
| `DB_DSN` | `root:root@tcp(127.0.0.1:3306)/modernchat?...` | **是** | MySQL 连接串，建议带 `utf8mb4&parseTime=True&loc=Local` |
| `DB_MAX_OPEN_CONNS` | `200` | 否 | 连接池最大打开连接数；多实例时须保证所有实例之和 ≤ MySQL `max_connections` 预算，非法值回退 200 |
| `DB_MAX_IDLE_CONNS` | `50` | 否 | 最大空闲连接数；大于 `DB_MAX_OPEN_CONNS` 或为负时回退 `MaxOpen/4` |
| `DB_CONN_MAX_LIFETIME_MINUTES` | `60` | 否 | 连接最大存活分钟数；≤0 回退 60。配合指标 `modernchat_db_pool_wait_count_total` 观察饱和 |
| `JWT_SECRET` | 无 | **是**（生产） | 签名密钥，**≥32 字节**；生产未设置会拒绝启动。生成：`openssl rand -hex 32`。**更换它会导致后台已保存的 SMTP / 腾讯云 SES / Redis / 对象存储密钥无法解密**（详见 §2.1） |
| `MIGRATE` | `false` | 否 | `true` / `1` / `yes` / `on` 时启动自动执行 `migrations/`（生产建议用版本化 SQL 手工执行） |
| `E2EE_MASTER_KEY` | 空（由 `JWT_SECRET` 派生） | 否（强烈建议设置） | E2EE 托管会话密钥的主密钥，32 字节 base64/hex；未设置时启动日志告警。**直接更换它或更换 `JWT_SECRET` 会导致旧托管密钥无法解封**（历史密文不可解）；轮换时先把旧值填入 `E2EE_MASTER_KEY_PREVIOUS`，读取旧封装时会自动重封为新主密钥 |
| `E2EE_MASTER_KEY_PREVIOUS` | 空 | 否 | 旧 E2EE 主密钥环（逗号/分号/空白分隔，可多把），仅用于轮换过渡期解封历史托管密钥并惰性重封；确认全部旧封装已重封后可移除 |
| `FRONTEND_URL` | `http://localhost:5173` | **是** | 允许的前端来源，逗号分隔。用于 **WS Origin 白名单 + CORS 白名单 + 找回密码链接**里的站点地址。多端接入时把各端来源都列入（如桌面端开发 `http://localhost:1420`、移动端调试地址）；漏配会导致该端 WS 握手被拒、REST 跨源被浏览器拦截 |
| `SITE_URL` | 同 `FRONTEND_URL` 第一项 | 否 | 站点对外根地址，用于本地 HTML 邮件模板里的 `{{siteUrl}}` 占位符（重置密码 / 验证码 / 通知等模板的链接与页脚，模板不再写死域名）。未设置时回退 `FRONTEND_URL` 的第一个来源 |
| `MIN_CLIENT_VERSION` | 空 | 否 | 最低客户端版本（如 `0.2.0`）。各端通过 `GET /api/client/version` 探测并提示升级；**空 = 不限制**，不阻断旧端登录 |
| `TRUSTED_PROXIES` | `127.0.0.1,::1` | 否 | 可信反向代理网段；**显式设为空串 = 不信任任何代理**（此时不使用 XFF 判定来源 IP） |
| `PLUGIN_MAX_SIZE` | `1048576`（1 MB） | 否 | 插件上传大小上限（字节） |
| `LOG_LEVEL` | `info` | 否 | `debug` / `info` / `warn` / `error` |
| `LOG_DIR` | `logs` | 否 | 日志目录；留空则只输出 stdout |
| `DATA_DIR` | `data` | 否 | 数据目录，上传的图片 / 语音 / 视频存于 `DATA_DIR/uploads/年/月/`。**用对象存储时可忽略**（文件不落本地） |
| `LOG_RETAIN_DAYS` | `15` | 否 | 日志保留天数 |
| `REDIS_ADDR` | 空 | 否 | 配置后：① REST/WS/插件限流使用 Redis 共享配额（多实例）；② 封禁/单设备下线经 Redis Pub/Sub（频道 `mc:ws:kick`）即时广播到全部实例。连接失败自动降级为内存限流 + 单实例踢线（远端由 5s 连接级复核兜底）；订阅断开后指数退避（200ms～30s）自动重连，无需重启。**可在后台改**（需重启） |
| `REDIS_PASSWORD` | 空 | 否 | Redis 密码。**可在后台改**（需重启，加密存储） |
| `REDIS_DB` | `0` | 否 | Redis 库号。**可在后台改**（需重启） |
| `SMTP_HOST` | 空 | 否 | 留空时找回密码链接只打印到服务端日志（**用户收不到邮件**）。**可在后台改** |
| `SMTP_PORT` | `587` | 否 | `465` = 隐式 TLS（QQ / 163 推荐）；`587` = STARTTLS 升级。**可在后台改** |
| `SMTP_USER` | 空 | 否 | 登录用户名；QQ / 163 填**授权码**不是登录密码。**可在后台改** |
| `SMTP_PASS` | 空 | 否 | 授权码 / 密码。**可在后台改**（加密存储） |
| `SMTP_FROM` | `modernchat@localhost` | 否 | 发件人，**QQ / 163 必须与 `SMTP_USER` 一致**，否则被拒信。**可在后台改** |
| `MAIL_PROVIDER` | `smtp` | 否 | 邮件通道：`smtp`（用上方 `SMTP_*`）、`api`（通用 HTTP API）或 `ses`（腾讯云 SES 官方 SDK）。后台配置优先 |
| `MAIL_API_URL` / `MAIL_API_KEY` | 空 | 否 | `MAIL_PROVIDER=api` 时必填：通用 JSON 投递地址与 Bearer 令牌。可填 SendGrid / Resend / Mailgun 等端点；后台配置加密落库、不回显 |
| `MAIL_SES_SECRET_ID` / `MAIL_SES_SECRET_KEY` | 空 | 否 | `MAIL_PROVIDER=ses` 时必填：腾讯云访问管理的 SecretId / SecretKey。后台配置加密落库、不回显 |
| `MAIL_SES_REGION` | `ap-hongkong` | 否 | SES 所在地域，默认香港；国内站填 `ap-guangzhou` / `ap-shanghai`。模板与发件域名按地域隔离，填错会报找不到模板；后台可改 |
| `MAIL_SES_TEMPLATE_ID` | 空 | 否 | **验证码模板** ID（数字），变量：`code` / `minutes` / `email` / `username` / `year`。腾讯云要求模板体现具体业务、变量:文字 ≤ 1:5，不接受全变量模板；留空走 Simple 正文（需申请非模板发送权限） |
| `MAIL_SES_RESET_TEMPLATE_ID` | 空 | 否 | **重置密码模板** ID（数字），变量：`token` / `minutes` / `email` / `username` / `year`。站点域名由模板正文写死（腾讯云要求 URL 域名确定）；留空走 Simple 正文。可复制的 HTML 模板见 [邮件模板.md](邮件模板.md) |
| `LOG_RESET_LINK` | `false` | 否 | 旧配置兼容项：开启时未配置邮件服务也**只记录目标站点**（scheme + host），令牌与完整链接永不写入日志。排查邮件通道请用后台「发送测试邮件」，不要依赖日志取令牌 |
| `WEB_UPDATE` | `true` | 否 | 站长后台「在线更新」开关。`false` 时 `/api/admin/update/*` 全部不可用，自动更新也一并关闭；Docker / 非 systemd 部署自动不可用（见 §4.2） |
| `AUTO_UPDATE` | `false` | 否 | 自动更新默认开关：systemd 托管部署按站长选择的更新通道（稳定版 / 尝鲜版）定时查 GitHub Release，发现新版本自动升级（与后台一键更新同一条链路）。**默认关闭**——发行包只有同源 `.sha256`、没有签名，托管账号被接管时同源校验挡不住替换，无人值守升级等于把仓库账号变成服务器 RCE。需要时设 `true`（作为默认值），并保证 `RELEASE_*` 为 https；站长也可在后台「在线更新」页签凭当前密码启停（`PUT/DELETE /api/admin/update/auto`，偏好持久化到 `DATA_DIR/logs/update-auto`，重启后仍生效）。通道偏好持久化到 `DATA_DIR/logs/update-channel`，自动更新跟随当前通道。仅 systemd 部署生效，Docker / 裸机自动跳过；每次触发写 `auto_update` 审计 |
| `AUTO_UPDATE_INTERVAL` | `30` | 否 | 自动更新检查间隔（分钟），下限 5、上限 1440；低于 5 或非法值回退 30。GitHub 匿名 API 限流 60 次/小时/IP，多实例同 IP 建议配 `GITHUB_TOKEN` 或调大间隔 |
| `RELEASE_API_URL` / `RELEASE_DL_URL` | 空 | 否 | 发行版更新源：GitHub Release 最新正式版 API 与下载前缀，由 `install.sh` 写入 `.env`；两值为空时按 `RELEASE_REPO_GITHUB`（或默认官方仓库）派生 GitHub 地址兜底。尝鲜版通道从同一 API 的 `/releases` 列表取预发行版（显式 API 非 `/releases/latest` 形态时列表回退仓库派生地址）。**显式地址必须是 https**：非 https 会被拒绝并退回官方派生地址（sha256 清单与包同源，明文通道可同时篡改）；仅回环地址允许 http（本地镜像/测试） |
| 对象存储服务商 | 后台配置 | 否 | 后台「系统设置 → 对象存储」新建「服务商」下拉（AWS S3 / MinIO / OSS / COS / OBS / BOS / TOS / KS3 / UCloud / 自定义），选中后自动带出端点 / 区域模板并正确设置 path-style / 虚拟主机寻址。改完需重启才切换上传实现，保存后可点「测试连接」只读自检。详见 [对象存储服务商接入手册](storage-providers.md) |
| `RELEASE_REPO_GITHUB` | `modern-day-team/modern-chat-new` | 否 | Release 托管仓库（`owner/repo`）：显式 URL 未配置时用它派生更新源，Release 放在 fork / 镜像仓库时配置 |
| `GITHUB_TOKEN` | 空 | 否 | GitHub API 令牌（可选）：匿名 `api.github.com` 限流 60 次/小时/IP，配置后提升到 5000 次/小时，并支持私有仓库检查。仅随 GitHub 域更新请求发送，不落日志 |
| `SSO_SITE_URL` / `SSO_APP_BASE` / `SSO_HUB_URL` / `SSO_CLIENT_ID` / `SSO_CLIENT_SECRET` | 空 / `/app` | 否 | 统一登录（聚合登录中心）：全部配置才启用，未启用时 `/api/auth/sso/*` 一律 404。`SSO_APP_BASE` 与前端挂载前缀一致（站点根部署设为空）。Provider 是 `Modernchat-Hub`（不是 SSO 服务）：`SSO_HUB_URL` 填 Hub 对外地址，`SSO_CLIENT_ID/SECRET` 在 Hub 概览页由管理员注册获取（secret 仅显示一次），详见 `docs/ops/客户端接入指南.md` |
| `METRICS_TOKEN` | 空 | 生产必填 | 非空时 `GET /api/metrics` 需 `Authorization: Bearer <token>`；留空时 `GIN_MODE=release` 直接 401，开发环境也只放行本机回环（内网匿名请求仍 401） |
| `LEGACY_API_SECRET` | 空 | 否 | 旧站迁移密钥（≥32 字节），必须与旧站 `chat/migrate_config.php` 的 `MC_MIGRATE_SECRET` 完全一致。留空则 `/api/migrate/*` 全部返回「迁移未启用」 |
| `LEGACY_DB_DSN` | 空 | 否 | 旧站库（**只读账号**）连接串，迁移程序只读不写。生产示例：`legacy_ro:<密码>@tcp(127.0.0.1:3306)/chat?charset=utf8mb4&parseTime=True&loc=Local` |
| `LEGACY_UPLOAD_BASE` | 空 | 否 | 旧站上传目录的公网前缀（如 `https://legacy.example.com/chat/`），用于把旧站头像的相对路径改写成可访问地址。为空时相对路径头像按未设置处理（返回空）；已是 `http(s)://` 的绝对地址原样保留 |
| `LEGACY_TZ` | 空 | 否 | 旧站数据库时间列所在时区（IANA 名称，如 `Asia/Shanghai`）。留空使用服务器本地时区；旧库时间无时区信息，跨时区迁移时显式设置可避免整体偏移 |
| `BACKUP_DIR` | `<DATA_DIR>/backups` | 否 | 数据库备份输出目录 |
| `BACKUP_INTERVAL_HOURS` | `0` | 否 | 自动备份间隔小时数，`0` = 只保留后台手动「立即备份」 |
| `BACKUP_RETAIN` | `7` | 否 | 自动备份保留份数（超出后删最旧） |
| `MYSQLDUMP_PATH` | `mysqldump` | 否 | `mysqldump` 可执行文件路径（不在 PATH 时填绝对路径） |
| `VAPID_PUBLIC_KEY` / `VAPID_PRIVATE_KEY` | 空 | 否 | Web Push 密钥对；两项都配置才启用，未配置时推送静默跳过 |
| `VAPID_SUBJECT` | `mailto:admin@localhost` | 否 | Web Push 联系邮箱（`mailto:` 前缀） |
| `STUN_SERVER` | `stun:stun.l.google.com:19302` | 否 | 语音 / 视频通话 STUN 服务器（后台 `site.callStunServers` 可配多台，优先后台） |
| `TURN_SERVER` / `TURN_USER` / `TURN_PASS` | 空 | 否 | 静态 TURN 中继（三项都配才生效，对称 NAT / 严格防火墙下必需；后台静态 TURN 优先）。凭据只经登录后的 `/api/call/config` 下发，**严禁写入公开 `/api/site`**，也不要提交到仓库 |
| `VOICE_GW_URL` / `VOICE_GW_SECRET` | 空 | 否 | 语音凭据网关（签发 TURN 临时凭据，两项齐全才生效；后台 `site.callVoiceGwUrl` / `site.callVoiceGwSecret` 优先）。网关不可用时回落静态 TURN，原始错误只写服务端日志 |
| `SFU_URL` | 空 | 否 | 视频通话 SFU 地址（如 `wss://video.example.com/websocket`；后台 `site.callSfuUrl` 优先）。SFU 与主站须共用 `JWT_SECRET` 作为房间令牌签名密钥；部署与端口见 [语音视频通话服务器配置](语音视频通话服务器配置.md) |
| `AI_BASE_URL` / `AI_API_KEY` / `AI_MODEL` | 空 / 空 / `gpt-4o-mini` | 否 | OpenAI 兼容的 AI 网关（三项都非空才启用，用于 `/api/ai/chat` 代理与 Agent 运行时，完整 URL 例如 `https://api.openai.com/v1/chat/completions`）；相关 `AI_TIMEOUT_SECONDS=60`、`AI_ALLOW_PRIVATE=false` 见 `.env.example` |
| `AGENTD_ADDR` / `AGENTD_TOKEN` / `AGENTD_TIMEOUT_SECONDS` | 空 / 空 / `15` | 否 | Agent WASM 沙箱独立进程 `agentd` 的地址（如 `127.0.0.1:8091`）、共享 Bearer token 与调用超时；未配置时 `sandbox_echo` 不可用。agentd 自身配置 `AGENTD_WASM_DIR` / `AGENTD_ALLOWED_TOOLS` / `AGENTD_MAX_MEMORY_MB` / `AGENTD_MAX_CONCURRENCY` 见 §10 |
| `MCP_SERVERS` | 空 | 否 | MCP 外部工具源 JSON（≤64KB）：每项需 `name` / `url` / `allowedHosts`，`risk` 默认 `external` 且一律走审批；首跳与重定向都校验白名单，修改后需重启主服务。格式与示例见 §11 |

> `FRONTEND_URL` 写法注意：逗号分隔、每项**不要带尾随空格**，可以带结尾斜杠（后端会去掉）。
> 例：`FRONTEND_URL=https://chat.example.com,https://intranet.example.com`

### 2.1 后台可配置项（数据库覆盖环境变量）

站长在「后台 → 系统设置」页签里改的值会写入 `system_settings` 表，**优先级高于环境变量**：

| 优先级 | 来源 | 何时生效 |
|---|---|---|
| 高 | 后台「系统设置」 | 邮件（SMTP / API / SES）：**保存即热生效**；Redis：需重启；**站点 / 聊天规则 / 上传上限 / 登录安全：即时生效（无需重启）** |
| 低 | 环境变量 | 启动时读取 |

所以环境变量仍可作为兜底（容器化部署不改数据库也能跑），但**只要后台配过，就以数据库为准**。启动日志里会打印 `smtp config loaded from database` 表示走了数据库配置。

**可运营参数一览**（后台改完立即生效，无需重启）：

| 分组 | 配置项 | 范围 / 默认 | 生效位置 |
|---|---|---|---|
| 站点 | 站点名称 | ≤40 字，默认 `ModernChat` | 浏览器标题、登录页 |
| 站点 | 开放注册 | 开 / 关（默认开） | 注册接口 403、登录页隐藏入口 |
| 站点 | 维护模式 + 提示文案 | 默认关 | 非管理员 503 + 维护页（见下） |
| 站点 | 语音 / 视频通话 | 开 / 关（默认开） | 关闭后：前端隐藏入口、`GET /api/call/config` 403、WS `call.*` 信令拒绝（即时生效，无需重启） |
| 站点 | 语音 / 视频通话配置 | 独立分组：STUN 列表、静态 TURN（地址/账号/密码）、语音网关（地址/共享密钥）、强制全部走中继、SFU 地址（`callSfuUrl`）、语音月度时长（默认 300，0=不限）、视频月度时长（默认 60，0=不限） | 后台保存即时生效，覆盖对应环境变量；密钥字段只写不读、加密落库；`callSfuUrl` 必须是 `ws://` / `wss://` 地址 |
| 站点 | 媒体域名白名单（`mediaDomains`） | 换行 / 逗号分隔，支持 `*.example.com`；空 = 不信任任何外部域名 | `/api/site` 下发，客户端据此放行外部图片 / 视频 / 音频地址 |
| 站点 | 端到端加密开关（`e2ee.enabled`） | 默认开 | 关闭后全部会话按明文收发，`/api/site` 的 `e2eeEnabled` 同步 |
| 站点 | 注册需邀请码 | 默认关 | 注册必须携带有效邀请码 |
| 站点 | 注册需邮箱验证 | 默认开（需邮件服务） | 注册页出现邮箱（必填）+ 验证码；同邮箱 60 秒冷却、10 分钟有效、连错 5 次作废。**未配邮件服务时不再静默降级**：除首账号豁免外注册直接 503；后台在未配邮件服务时开启该开关会被 400 拒绝。首个账号免验证码但**仍必须填邮箱**（邮箱会保存，便于日后找回密码）。用户「改邮箱」同样走验证码（发往新邮箱），未配置邮件服务时该操作会被拒绝 |
| 聊天 | 单条消息长度 | 100–5000，默认 1000 | WS 校验 + 输入框计数 |
| 聊天 | 撤回时限 | 0–60 分钟，默认 2；**0 = 关闭撤回** | WS 校验 + 右键菜单 |
| 聊天 | 群成员上限 | 2–2000，默认 200 | 入群事务校验 |
| 上传 | 图片 / 语音 / 群文件 / 视频体积 | 1–32 / 1–32 / 1–200 / **1–100** MB，默认 8 / 5 / 20 / **30**；直传失败是否回落服务器中转（`uploadRelayFallback`，默认关） | 上传接口（请求体中间件用 200 MB 天花板放宽） |
| 安全 | 登录失败次数阈值 | 0（关闭）或 2–20，默认 5 | 登录接口 429 |
| 安全 | 锁定时长 | 1–1440 分钟，默认 15 | 同上 |

**安全设计**：

- **密钥类字段加密落库**（`smtp.pass` / `mail.apiKey` / `mail.sesSecretKey` / `redis.pass` / `storage.secretKey` / `site.callVoiceGwSecret` / `site.callTurnPass`），算法 AES-256-GCM，密钥由 `JWT_SECRET` 派生。
- 接口**永不回显**密钥明文，只返回 `hasPass` / `hasApiKey` / `hasSesSecretKey` / `hasCallVoiceGwSecret` / `hasCallTurnPass` 等布尔标记；提交时留空表示「不修改」。`mail.sesSecretId` 只是公开标识，会正常回显。
- 所有保存与测试发信都会写入操作审计（`admin_audits`）。
- 数值越界**直接返回 400**（不静默收敛）；读取时缺失 / 脏值回落默认，不会因一个错值卡死功能。

> ⚠️ **更换 `JWT_SECRET` 的副作用**：加密密钥由它派生，换掉之后**已保存的密钥无法解密**，表现为这些配置项读不出来、SMTP / SES 失效、Redis 密码丢失。
> 处理方式：换 `JWT_SECRET` 后，去后台把 SMTP 密码 / API Key / SES SecretKey / Redis 密码 / 对象存储 SecretKey **重新填一遍**。
> 如果只是想让所有人重新登录，用「重置密码」或改 `token_version` 即可，**不需要**换 `JWT_SECRET`。

### 2.2 对象存储（图片 / 语音存哪）

聊天里的图片与语音**只存 URL**，文件落哪由配置决定：

| 情况 | 存储位置 | URL 形态 |
|---|---|---|
| 后台未填 Endpoint + Bucket | 本地磁盘 `DATA_DIR/uploads/年/月/` | `/uploads/2026/11/xxx.png`（后端静态服务） |
| 后台填了 Endpoint + Bucket | S3 兼容存储（AWS S3 / MinIO / 阿里云 OSS / 腾讯云 COS） | `<publicBase>/2026/11/xxx.png` 或自动拼接的 endpoint/bucket |

要点：

- **`storage.publicBase`**：对外访问前缀（CDN 域名），留空则按 `endpoint/bucket` 自动拼接。
- **对象存储配置不完整（bucket 已填但 endpoint / AccessKey / SecretKey 缺失）时回退本地存储**，避免上传整体不可用；配置完整但初始化或上传失败仍直接报错，不回退本地——避免出现"以为在云端、实际在本机"的数据分裂。
- **切换存储不迁移历史文件**：老消息里的 `/uploads/...` 仍由本地静态服务提供（前提是 `uploads/` 目录还在），新消息走新存储。要全量迁移需自行用 `mc`/`rclone` 搬文件并批量改 `messages.content`。
- **`/uploads` 必须登录**：支持 `Authorization: Bearer` 或同源 `mc_auth` cookie（`UploadAuth`）；目录列举一律 404；响应为 `Cache-Control: private, max-age=3600` + `nosniff`，不再使用 `public/immutable`，私人附件不会进共享代理缓存。
- **跨域部署注意**：`mc_auth` 是 `SameSite=Lax`，前端与 API 不同 site 时 `<img src=".../uploads/...">` 不会带 cookie，会 401。推荐同域反代；完全跨站请改用 S3/CDN 公开域名，或由前端带 `Authorization` 拉 blob。
- **S3 模式边界**：新文件是 `publicBase` 绝对 URL，不经过 `/uploads` 鉴权，访问控制由桶策略/CDN 负责；历史 `/uploads/` 仍由本地静态服务提供。详见 [安全与迁移指南.md](安全与迁移指南.md) §1。
- **类型按文件头判定**：把 HTML 改名成 `.png` 会被拒（防存储型 XSS）；音频兼容浏览器录音产生的 `video/webm` / `application/ogg` / `video/mp4` 容器。各类型体积上限在「系统设置 → 上传上限」里可调，表情固定 2 MB。
- **每张图只存一份**：上传前前端已把图压到最大边 1600 / webp，服务端**不再**派生 `_t.jpg` 缩略图——气泡、灯箱、保存、下载全部用同一份主图。早期生成的 `_t.jpg` 遗留文件不再被任何消息引用，会随「清理孤儿附件」按普通孤儿回收（受 24 小时保护期约束）。
- **总配额与孤儿清理**：`upload.maxStorageMB`（0=不限）限制本地上传目录总量；后台「存储」页签可查看用量并清理孤儿文件。GC 按 `/uploads/` 前缀收集消息正文、表情、群文件、群头像、用户头像的引用，**不按消息类型枚举**；遗留 `_t.jpg` 缩略图不再被标记为引用，按普通孤儿回收；24 小时内的新文件不删；只扫描本地 `DATA_DIR/uploads`，S3 孤儿对象不在范围内。

### 2.3 维护模式（升级 / 故障时的标准操作）

入口：后台 → 系统设置 → 站点信息 → 维护模式。

开启后：

| 对象 | 表现 |
|---|---|
| 普通用户（已登录） | 页面 30 秒内自动切到维护页；业务接口返回 **503** + 自定义文案 |
| 匿名访问者 | 直接看到维护页，注册 / 找回密码也被拦 |
| 管理员 | **不受影响**：可正常登录、访问后台与全部接口 |
| WebSocket | 非管理员握手直接拒绝；已有连接无法继续收发 |

保持可用的路径（设计上刻意的，不要改动）：

- `/api/auth/login` —— **管理员登录的唯一入口**，必须保留
- `/api/site` —— 前端维护页要靠它拿站点名与文案
- `/api/health`、`/api/version` —— 探活
- `/api/livez`、`/api/readyz` —— 存活 / 就绪探针（就绪探针在维护模式下仍可用，摘流与维护是两件事）

**标准流程**：

1. 后台开启维护模式，填上预计恢复时间（用户看得到）；
2. 执行升级 / 修复；
3. 后台关闭维护模式，用户端 30 秒内自动恢复。

**排障**：

- **用户报 503**：先查 `GET /api/site` 的 `maintenanceMode`——大概率是维护模式忘了关。
- **管理员也被挡在门外**：登录接口在维护下始终可用，用管理员账号从登录页进入即可；若连登录都失败，那是别的问题（查后端日志与数据库连通性），与维护模式无关。
- **调大了上传上限还是传不上去**：检查前面是否有 nginx——`client_max_body_size` 小于应用上限时会先被 nginx 413（应用提示与 nginx 行为不一致时优先怀疑这一层）。

---

## 3. 首次部署

### 3.1 一键安装脚本（推荐，宝塔面板风格）

> **日志**：全程输出镜像到 `/var/log/modernchat/install-<时间戳>.log`（`install-latest.log` 软链指向最新）；`scripts/update.sh` 的日志在仓库 `logs/update-*.log`。
>
> **断点续跑**：安装失败后重新运行同一命令，已完成的阶段自动跳过、参数不再重复询问（进度与参数存 `/var/lib/modernchat/install-state`，权限 600）。每个「跳过已完成阶段」提示都会附带重跑方法：**只重跑该阶段**——`sed -i '/^STAGE_阶段名=done$/d' /var/lib/modernchat/install-state` 后重新运行；**全部重跑**——`FORCE=1 bash install.sh` 或 `bash install.sh --force`。数据库建库与用户创建都是幂等操作，中断在哪一步就在哪一步继续。
>
> **面板路径适配**：自动探测 nginx 二进制与 vhost 目录 —— 标准安装（`/etc/nginx/conf.d`）、宝塔（`/www/server/panel/vhost/nginx`，二进制 `/www/server/nginx/sbin/nginx`）、1Panel / OpenResty；都没识别到时允许手动输入 `nginx.conf` include 的目录。reload 用探测到的二进制（面板编译版 nginx 不走 systemd）。注意：面板『网站』列表不会显示脚本写入的站点（不影响运行与访问）。

在**全新的 Linux 服务器**（Ubuntu / Debian / CentOS 系，root）上执行：

```bash
curl -fsSL https://github.com/modern-day-team/modern-chat-new/raw/main/scripts/install.sh -o install.sh
bash install.sh
```

脚本按「宝塔面板」的方式完成全部流程，只需回答几个问题：

1. **环境自检与补装**：缺什么装什么 —— curl/tar 基础工具、MySQL 8、nginx。**无需 Go / Node / git**（不再本地编译）。
2. **下载发行版**：从 GitHub Release 下载预编译包 `modernchat-<版本>-linux-<架构>.tar.gz`（sha256 校验；含后端二进制 + 前端 dist + 迁移 SQL + 部署脚本）。`RELEASE_TAG=v0.10.3` 指定版本（默认 latest）。
3. **数据库自动创建**：本机没有 MySQL 时可自动安装；已有实例（宝塔 / 云数据库）选「external」填连接信息。自动建 `modernchat` 库 + 专用账号，同时创建 `'localhost'` 与 `'%'` 两个 host 兼容宝塔的限制。**应用数据库密码**可用环境变量 `DB_PASS` 预设或在问答里输入，直接回车则自动生成随机密码——安装完成的摘要会**明示**数据库账号与密码（同时存于 `server/.env` 与 `/var/lib/modernchat/install-state`，均 600 权限；安装日志同为 600，仅 root 可读）。自动安装模式下 MySQL root 为**免密（auth_socket）**，摘要里给出设置 root 密码的命令（设密码不影响应用运行，应用用的是专用账号）。
4. **配置与常驻**：自动生成 `JWT_SECRET`、写 `server/.env`（含 `RELEASE_API_URL` / `RELEASE_DL_URL`，供在线更新使用）、注册 systemd 服务 `modernchat@<端口>`、生成并加载 nginx 配置（静态托管 + `/api` 反代 + `/ws` 升级 + `/ws` 关闭访问日志）。
5. **输出站点链接**：有域名 → `http://域名`（非 80 端口带端口号）；没域名 → `http://公网IP:端口`。首个注册账号自动成为站长。

支持环境变量免交互（未给的项仍会询问）：

```bash
INSTALL_DIR=/opt/modernchat DOMAIN=chat.example.com SITE_PORT=80 BACKEND_PORT=8080 \
DB_MODE=external DB_HOST=127.0.0.1 DB_PORT=3306 DB_ROOT_USER=root DB_ROOT_PASS=xxx \
RELEASE_TAG=latest bash install.sh
```

**预发行版**（每次 PR 合并自动发布）：`.github/workflows/prerelease.yml` 在 PR 合并进 `main` 后自动打包并发布 GitHub Pre-release，tag 为 `v<CHANGELOG 最新正式版>-pre.<NNN>`（`pre.` + 三位预发布编号，从 `000` 开始按该稳定版递增，如 `v0.16.0261226-pre.000`），附件与正式版同构（`modernchat-<tag>-linux-{amd64,arm64}.tar.gz` + `.sha256`）。预发行版标记为 `prerelease`，GitHub `/releases/latest` 只返回最新正式版，因此安装脚本默认 `latest`、后台在线更新与自动更新都不会选中它。完整机制（触发路径、编号分配、幂等、权限与排障）见 [预发行版](预发行版.md)。只在测试环境用显式 tag 安装 / 更新：

```bash
RELEASE_TAG=v0.16.0261226-pre.000 bash install.sh   # 安装指定预发行版
./scripts/update.sh v0.16.0261226-pre.000           # 发行版更新到指定预发行版
```

**正式发版流程**（发布新版本供安装 / 更新）：

1. 更新 `CHANGELOG.md` 定版，并把 `web/`、`website/` 的 `package.json` / `package-lock.json` 与官网版本常量 `website/src/links.ts` 的 `VERSION` 对齐到同一版本；运行 `sh scripts/check-version.sh` 校验通过（基准为 CHANGELOG 最新正式版本）；
2. 打 tag（如 `v0.10.3`）并推送——**推送后 GitHub Actions 会自动完成后面两步**（`.github/workflows/release.yml`：校验版本一致性 → 运行 `scripts/package-release.sh` 打包双架构附件 → 发布 GitHub Release 并上传附件）；
3. 手动发版（无 Actions 或需重打）时：在构建机（需 Go + Node）运行 `scripts/package-release.sh`——产出 `dist-release/modernchat-<版本>-linux-{amd64,arm64}.tar.gz` 与对应 `.sha256`，再上传为 GitHub 的 Release 附件（安装脚本与后台在线更新自动从这里下载）。

日常提交由 CI 把关（`.github/workflows/ci.yml`，推送 main / PR 触发）：版本一致性、契约金样本、后端 gofmt / vet / test（CI 显式提供 `DB_DSN` 时连接失败直接 FAIL，本地无库需显式 `MC_ALLOW_DB_SKIP=true` 才 SKIP）、前端 vue-tsc / oxlint / eslint（只检查不改写）/ 令牌审计 / 构建、官网 type-check 与构建；同分支连推自动取消过期运行。PR 上应用组（后端 / 前端 / 官网 / Rust / E2E / nginx）按改动路径条件触发（filter job，见 §9）：纯文档 / 变更日志 / 根级脚本的 PR 只跑「版本一致性」，再等 Gatekeeper 与 Merge Authorization 即可合并。

注意事项：

- **云服务器安全组**：脚本会放行 ufw / firewalld，但云控制台的安全组需要手动放行站点端口（宝塔用户：安全 → 端口规则）。
- **HTTP/2 与 HTTP/3**：脚本生成的是纯 HTTP 站点（TLS 由你自行配置），不带 h2 / h3。启用 HTTPS 后按 §3.4 加 `http2 on` 与 QUIC 监听，并额外放行 **UDP 443**。
- **宝塔面板用户**：也可以不用脚本装 nginx —— 先在软件商店装好 MySQL 8.0 与 nginx，再跑脚本选「external」数据库；脚本生成的 nginx 配置（`/etc/nginx/conf.d/modernchat.conf`）可复制进宝塔的站点配置。
- **Debian 12 注意**：apt 源只有 MariaDB（不支持 MySQL 8 的 ngram 全文索引，消息搜索迁移 0022 不可用），建议选「external」填宝塔装的 MySQL 8。
- SMTP 找回密码 / Web Push / 对象存储 / Redis 都是可选能力，装完在「后台 → 系统设置」里补配即可。

### 3.2 完整卸载

```bash
bash /opt/modernchat/scripts/uninstall.sh            # 交互确认
bash /opt/modernchat/scripts/uninstall.sh /opt/modernchat   # 显式指定安装目录
AUTO_CONFIRM=yes PURGE_DB=yes DELETE_FILES=yes bash scripts/uninstall.sh   # 免交互彻底卸载
```

卸载内容与默认行为：

| 项目 | 行为 | 默认 |
|---|---|---|
| 后端服务 | 停止并删除 `modernchat@<端口>` 模板单元（含热更新的新旧实例）与旧式单元 | 必删 |
| nginx 配置 | 只删除**带生成标记**的配置文件（绝不误删手写配置），并 reload | 必删 |
| 数据库 | `DROP DATABASE` + 删除专用用户（`'localhost'` 与 `'%'` 一起删） | **默认保留**，需确认 |
| 安装目录 | 含代码、`server/.env`、上传文件、日志 | **默认保留**，需确认 |
| 安装/更新日志 | 随安装目录删除；`/var/log/modernchat/` 保留 | 保留 |

不卸载 Go / Node / MySQL / nginx 等系统级组件（可能被其它应用使用）。

### 3.3 手工部署

```bash
# 1. 拉代码
git clone https://github.com/modern-day-team/modern-chat-new.git && cd modern-chat-new

# 2. 准备数据库
mysql -uroot -p -e "CREATE DATABASE modernchat CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"

# 3. 配置
cp server/.env.example server/.env
# 编辑 server/.env：至少填 DB_DSN / JWT_SECRET / FRONTEND_URL

# 4. 构建并启动
cd server && go build -o ../bin/modernchat-server ./cmd/server   # Windows 加 .exe
../bin/modernchat-server

# 5. 构建前端并交给 nginx
cd ../web && npm ci && npm run build     # 产物在 web/dist，同时生成 .gz / .br 预压缩文件

# 6. 校验
curl http://127.0.0.1:8080/api/health     # {"status":"ok"}
curl http://127.0.0.1:8080/api/version
```

**首个注册账号自动成为站长**（`role=admin`），之后注册的均为普通用户。注册入口在登录页「立即注册」。

### 静态资源压缩（部署必看）

`npm run build` 除了产出 `dist/`，还会为每个文本资源生成同名的 `.gz` 与 `.br`（由 `scripts/precompress.mjs` 负责，Node 内置 zlib，无额外依赖）。

nginx 侧对应两项配置（`deploy/nginx.*.conf` 已包含）：

```nginx
gzip_static on;   # 有 .gz 就直接发，零运行时 CPU
gzip on;          # 没有预压缩文件时实时压缩兜底
```

实测效果（全量 assets）：

| 形式 | 体积 | 占比 |
|---|---|---|
| 原始 | 1288 KB | 100% |
| gzip | 358 KB | 28% |
| brotli | 311 KB | 24% |

首屏实际传输从 **161 KB 降到约 65 KB**。

> **brotli 需要额外模块**：官方 nginx 未内置 `ngx_brotli`，启用前先 `nginx -V 2>&1 | grep -i brotli` 确认，否则配置会导致 nginx 启动失败。配置文件里相关行默认注释。即便不启用，`.br` 文件留着也无害（不占带宽，只在装了模块时被读取）。

> 单独重压（不重新构建）：`cd web && npm run compress`。

### 3.4 HTTP/2 与 HTTP/3（QUIC）

TLS 在 nginx 终止，`deploy/nginx.conf.example` 与 `deploy/nginx.compose.conf` 在 TCP 443 上默认开启 **HTTP/2**，并同时监听 **UDP 443 提供 HTTP/3**：

```nginx
listen 443 ssl;
http2 on;
listen 443 quic reuseport;                  # HTTP/3（QUIC）
http3 on;
add_header Alt-Svc 'h3=":443"; ma=86400' always;
```

**前置条件**

| 条件 | 说明 |
|---|---|
| nginx 版本 | ≥ 1.25.0 才有 HTTP/3（`http2 on` 语法要求 ≥ 1.25.1）；官方 1.26+ 包默认编译 `http_v3_module`，用 `nginx -V 2>&1 \| grep -o with-http_v3_module` 确认。没有该模块时删掉 QUIC 三行即可退回 HTTP/2 |
| TLS | 必须 HTTPS + TLS 1.3（配置里 `ssl_protocols` 已含）；HTTP/3 不在明文端口工作 |
| 端口 | 放行 **UDP 443**：`ufw allow 443/udp` 或 `firewall-cmd --permanent --add-port=443/udp && firewall-cmd --reload`，云厂商安全组同样要放行。只开 TCP 时 HTTP/2 正常、HTTP/3 无法协商（浏览器静默回落） |
| CDN / 负载均衡 | 前置 CDN 可能改写或剥离 `Alt-Svc`；HTTP/3 需要在 CDN 侧开启，本配置只覆盖直连 nginx 的链路 |
| 对外端口 | `Alt-Svc` 里的 `:443` 是对外端口；容器 8443:443 之类映射要改成实际对外端口 |

**Alt-Svc 与 add_header 的坑**：nginx 的 `add_header` 不跨层级继承——location 一旦自己声明了 `add_header`，server 级响应头全部失效。`/app/`、`/app/assets/`、`/app/sw.js` 这些自带 `add_header` 的 location 都重复写了 `Alt-Svc`；新增带 `add_header` 的 location 时要一并补，否则那条路径不下发 h3 通告。

**验证**

```bash
curl -sI --http2 https://你的域名/ | head -n 3         # HTTP/2 200
curl -sI --http3 https://你的域名/ | head -n 3         # 需 curl ≥ 7.88 且编译了 HTTP/3
curl -sI --http2 https://你的域名/ | grep -i alt-svc   # h3=":443"; ma=86400
```

浏览器：DevTools → Network 打开 Protocol 列，刷新后静态资源显示 `h2` / `h3`。

**边界**

- 只作用于**浏览器 ↔ nginx**：nginx 回源 Go 进程始终是明文 HTTP/1.1，Go 侧不需要任何配置。
- **WebSocket 不跑在 h2/h3 上**：`/ws` 固定 `proxy_http_version 1.1`，浏览器同样用 HTTP/1.1 完成升级；开 HTTP/3 不影响聊天长连接。
- 上传仍走流式 multipart（`/api/upload`）；HTTP/2 多路复用不会改变服务端逐类型体积上限。
- `ssl_early_data`（0-RTT）默认**不开**：0-RTT 请求可被重放，对 POST / 上传类接口风险大于收益。

---

## 4. 版本升级

```bash
# Linux / macOS
./scripts/update.sh            # 默认热更新（不停机）
./scripts/update.sh --cold     # 强制旧式重启
./scripts/update.sh --no-restart  # 只构建并原子替换产物，稍后手动切换
```

### 4.1 热更新（不停机，install.sh 部署的默认行为）

原理是**蓝绿双实例**：

1. 拉取代码后构建新二进制到临时文件，`mv` 原子替换（运行中的老进程继续用老 inode，所以构建期间服务不受影响；直接 `go build -o` 覆盖运行中的二进制会 `ETXTBSH`）。前端构建到 `dist.new` 后原子交换 `dist`（nginx 按路径打开文件，无缓存问题）。
2. 新实例起在**备用端口**（`8080`↔`8081` 对偶，由 `modernchat@<端口>.service` 模板单元承载，双实例并存），健康检查通过才继续。
3. 改 nginx 配置里的 `upstream modernchat_backend` 端口 → `nginx -t` → `nginx -s reload`（reload 对已建立连接零中断，新请求进新实例）。
4. `systemctl stop` 老实例：SIGTERM 触发后端**优雅停机**（在途 HTTP 请求 ≤10s 收尾、WS 断开），在线客户端自动重连到新实例，并按 `clientMsgId` 增量补齐断线期间的消息，消息不丢。
5. 任何一步失败都自动回滚：新实例停掉、upstream 回滚、老实例继续服务。

状态记录在仓库根 `.hotupdate`（`BASE_PORT` / `ACTIVE_PORT`），由 install.sh 生成、update.sh 维护。

### 4.2 图形化更新（站长后台 → 在线更新）

站长后台「在线更新」页签：选择更新通道 → 检查更新 → 一键更新，全程在页签内显示实时日志，进行中每 5 秒轮询状态。更新统一从 GitHub Release 下载预编译发行版：查询目标 Release → 下载 → sha256 校验 → 解压路径校验 → 原子替换产物 → 重启，**服务器无需 Go / Node / git**。

| 更新通道 | 数据来源 | 行为 |
|---|---|---|
| **稳定版**（`stable`，默认） | GitHub `/releases/latest` | 最新正式 Release（不包含预发行版） |
| **尝鲜版**（`beta`） | GitHub `/releases` 列表 | 最新预发行版（Prerelease，`vX.Y.Z-pre.NNN`）与最新正式版中版本号最高者；同一主体版本下预发行版视为正式版之后的构建（`vX.Y.Z-pre.NNN` > `vX.Y.Z`） |

- 通道偏好由站长在后台切换并落盘到 `DATA_DIR/logs/update-channel`，手动检查、立即更新与自动更新共用；切换通道后自动更新调度立即按新通道重新评估。
- 更新方式不再区分「二进制 / 源码」：源码在线编译、实时源码监控（旧 `update/watch`）与一键部署（旧 `update/dirs`、`update/bootstrap`）已移除；命令行走仓库源的升级仍可用仓库内 `scripts/update.sh`。
- 发行包校验口径与此前一致：`.sha256` 清单缺失 / 异常 / 不匹配一律 fail-closed 中止更新。

旧「更新方式」相关端点与偏好已下线：`PUT/DELETE /api/admin/update/watch`、`PUT /api/admin/update/dirs`、`POST /api/admin/update/bootstrap` 不再注册；更新方式端点 `PATCH /api/admin/update-settings` / `POST /api/admin/update/mode` 保留为兼容别名，入参改为 `{"channel":"stable"|"beta"}`（旧 `{"mode":"release"}` 视为 `stable`），规范端点为 `PUT /api/admin/update/channel`。检查接口改为 `GET /api/admin/update/check?channel=stable|beta`，状态响应字段 `mode` 改为 `channel`，自动更新状态 `auto.channel` 记录跟随通道，任务历史 `mode` 记录本次使用的通道。

与 `scripts/update.sh`（发行版包内脚本，支持指定 tag）等价，边界：

| 部署方式 | 是否可用 |
|---|---|
| install.sh（systemd 模板单元） | 可用 |
| Docker Compose | 不可用（容器内无 systemd，界面会提示） |
| 裸机 nohup（无 systemd 单元） | 不可用（重启依赖 systemd） |

安全边界：仅站长（`middleware.Admin`）可触发；命令与 URL 全部固定——版本号来自 Release 服务端，不接收用户输入；每次触发写操作审计（`admin_audits`，action=`web_update`）；切换通道写 `web_update_channel`；`WEB_UPDATE=false` 环境变量可整体关闭接口。接口本质仍是"站长账号可触发代码更新"，账号泄露等同服务器可控——保管好管理员凭据，或在不信任多管理员时用 `WEB_UPDATE=false` 关闭。

**自动更新**：systemd 托管部署下**默认关闭**（`AUTO_UPDATE=false`）。需要时设 `AUTO_UPDATE=true`（默认值）或在后台「在线更新」页签凭当前登录密码开启；服务启动后每隔 `AUTO_UPDATE_INTERVAL`（默认 30 分钟，下限 5）按当前更新通道查一次 GitHub Release，发现新版本自动走与后台一键更新**同一条**链路（下载 → sha256 校验 → 解压路径校验 → 原子替换 → 优雅重启），每次自动触发写一条 `auto_update` 审计（`admin_id=0`，`ip=system`）。默认关的原因：发行包只有同源 `.sha256`、没有签名，托管账号被接管或 `RELEASE_*` 被指向明文镜像时，同源校验挡不住替换；自动升级会把这种风险放大成无人值守的服务器 RCE。后台「在线更新」页签可查看开启状态、跟随通道、上次/下次检查时间与最近结果，并可凭当前登录密码启停（`PUT /api/admin/update/auto` / `DELETE /api/admin/update/auto`，偏好写入 `DATA_DIR/logs/update-auto`，重启后仍生效）：

| 场景 | 行为 |
|---|---|
| systemd 托管部署 | 默认关闭；`AUTO_UPDATE=true` 或后台开启后生效，跟随后台选择的更新通道（稳定版 / 尝鲜版） |
| 裸机部署（无 systemd 单元） | 不可用（重启依赖 systemd），后台显示 skipReason |
| Docker | 不可用（依赖 systemd 重启），后台显示 skipReason |
| `WEB_UPDATE=false` | 图形化与自动更新一起关闭（`updater` 不装配），即使 `AUTO_UPDATE=true` 也不生效 |

自动更新的默认值由 `AUTO_UPDATE` 控制，站长可在后台凭当前登录密码启停（关闭无需密码），偏好持久化覆盖环境变量默认值；这样即使账号泄露，开启外部代码自动进生产仍需重新输入当前登录密码。启动后先等一个完整间隔才首次检查，给健康检查留启动时间；检查失败不阻塞下一轮，手动更新进行中（`busy`）则跳过本轮不排队。GitHub 匿名 API 限额 60 次/小时/IP，多实例同 IP 部署建议配 `GITHUB_TOKEN` 或把间隔调到 ≥30 分钟。

- **旧式单端口部署自动迁移**：检测到旧的 `modernchat.service`（install.sh v1）会自动改写为模板单元并写入 `.hotupdate`，本次升级即走热更新。
- `--cold` 强制走旧式 `systemctl restart`（有数秒中断，WS 全部重连）。
- **Docker Compose 部署暂不支持热更新**：`docker compose up -d --build` 会重建容器，有秒级中断（前端断线重连机制兜底，消息不丢）。
- **Docker Compose 后端探活**：`docker-compose.yml` 已为后端配置 `/api/health` 健康检查（busybox wget，10s 间隔、6 次重试、15s 启动宽限），`docker compose ps` 可据此判断后端是否就绪，异常容器由 compose 按策略重启。
- **Docker 构建的版本号**：`docker compose` 把环境变量 `VERSION` / `COMMIT` / `BUILD_TIME` 作为 build args 传给 `server/Dockerfile`（未设置时回退 `dev` / `unknown`）；容器内 `curl http://127.0.0.1:8080/api/version` 可核对。
- **Docker 构建镜像源可配置**：`GO_IMAGE` / `RUNTIME_IMAGE` / `GOPROXY` / `APK_MIRROR` 四个 build arg 默认均为官方源，不传参时行为不变；国内网络示例见 README 的 Docker 章节（第三方源需自行确认可信度）。
- **预构建 Docker 镜像（GHCR）**：正式 tag 与预发行 tag 会由 `.github/workflows/docker-publish.yml`（由 `release.yml` / `prerelease.yml` 调用）构建 `linux/amd64` + `linux/arm64` 后端镜像并推送 `ghcr.io/modern-day-team/modern-chat-new`；tag 规则：正式版 `vX.Y.Z` / `X.Y.Z` / `X.Y` / `latest`，预发行版 `vX.Y.Z-pre.NNN` / `edge`，均附 `sha-<短哈希>`。仅含后端（不含 MySQL 与前端静态文件），容器内非 root、监听 8080；首次发布后需确认 Packages 可见性为 Public（工作流会尝试自动设置，权限不足时仅告警）。
- **容器内的附件持久化**：`docker-compose.yml` 默认**没有**为 `DATA_DIR`（默认 `data`）挂载卷，`docker compose up -d --build` 重建容器后本地上传附件会丢失。生产必须挂持久卷，或改用 S3；`/uploads` 静态服务本身在容器内可正常工作。
- `--no-restart`：只构建并原子替换产物。运行中的老进程继续跑老版本，下次执行 `update.sh`（不带参数）时再完成切换。

脚本会：拉取远端仓库 → 构建后端（注入版本号）→ 构建前端 → 切换/重启服务。也可手工执行：

```bash
cd server
go build -ldflags "-X github.com/modern-day-team/modern-chat-new/server/internal/version.Version=v1.0.0 \
  -X github.com/modern-day-team/modern-chat-new/server/internal/version.Commit=$(git rev-parse --short HEAD) \
  -X github.com/modern-day-team/modern-chat-new/server/internal/version.BuildTime=$(date -u +%FT%TZ)" \
  -o ../bin/modernchat-server ./cmd/server
```

版本号在设置页「关于」与 `/api/version` 可见（`scripts/update.sh` 用 `git describe --tags` 取版本，所以发版即打 tag）。

> **0.10.0 升级必读（历史说明）**：① 执行迁移 `0021_message_sender_index`（低峰）；② nginx `client_max_body_size` ≥ **32 MB**（视频默认 30 MB）；③ 「注册需邮箱验证」默认开启、首个账号豁免。注意：未配 SMTP 时的“自动降级”已在后续版本取消，现改为除首账号外直接 503，详见 [安全与迁移指南.md](安全与迁移指南.md) 与 CHANGELOG「未发布」。

---

## 5. 数据备份与恢复

需要备份**两处**：数据库 + 上传文件目录。

```bash
# 1) 数据库（用户、消息、插件代码、系统设置等）
mysqldump -uroot -p --single-transaction --default-character-set=utf8mb4 modernchat > backup_$(date +%F).sql

# 2) 上传的图片 / 语音 / 视频（只在用本地存储时需要）
tar czf uploads_$(date +%F).tar.gz -C server/data uploads

# 恢复
mysql -uroot -p modernchat < backup_2026-10-25.sql
tar xzf uploads_2026-10-25.tar.gz -C server/data
```

- 建议每日一次，保留 7–30 天；也可在后台「备份」页签点「立即备份」，或设置 `BACKUP_INTERVAL_HOURS` / `BACKUP_RETAIN` 让服务自动备份（依赖 `mysqldump`，不在 PATH 时用 `MYSQLDUMP_PATH` 指定）
- **消息里只存 URL**（`/uploads/2026/11/xxx.png`）。只备份数据库不备份 `uploads/` 的话，恢复后所有图片和语音都会 404——消息记录还在，但内容打不开
- **用对象存储时不需要备份 `uploads/`**，由云厂商负责；此时数据库备份仍必须
- 用户头像现转存到当前 Storage（本地 `uploads/` 或对象存储），`users.avatar` / `avatar_thumb` 只存 URL；升级前的存量 data URL 仍可显示，用户下次换图自动转为 URL。备份策略与消息附件一致：本地部署需备份 `uploads/`，对象存储由云厂商负责
- 升级前建议先备份一次（脚本不会动数据，但迁移 SQL 会改表结构）
- **新增索引的迁移要在低峰期执行**：如 `0021_message_sender_index`（为 `messages.sender_id` 建索引）。MySQL 8 默认 Online DDL 不锁表，但大表建索引仍会占用 IO；消息表很大时建议放在业务低峰，并观察 `SHOW PROCESSLIST`

### 5.1 迁移 0023 / 0024 / 0025 / 0031 / 0032 一次性说明

| 迁移 | 内容 | 影响 | 回滚风险 |
|---|---|---|---|
| `0023_message_content_text` | `messages.content` 由 `VARCHAR(1000)` 扩为 `TEXT` | 支持后台最高 5000 字符消息；大表 `ALTER` 可能耗时 | 回滚为 `VARCHAR(1000)` 会截断/失败，回滚前先查 `CHAR_LENGTH(content) > 1000` |
| `0024_conversation_direct_key` | `conversations.direct_key` + 唯一索引；`EnsureSingle` 事务化 | 并发建单聊不再产生重复会话；存量单聊保持 `NULL` | 删索引再删列，并发重复问题回归 |
| `0025_friend_email_unique` | `friends` / `email_codes` 唯一索引，含重复好友清理 | 清理按“已通过 > 待处理 > 已拒绝、同状态保留最早 id”；被删行不可恢复 | 只能删索引，脏数据不会回来，**必须备份** |

| `0031_friend_friend_index` | `friends (friend_id, status)` 复合索引 | 只建索引，无数据变更；低峰执行即可（MySQL 8 Online DDL 不锁表） | 删索引即可，好友反查退回全表扫描（性能退化，无数据风险） |
| `0032_user_avatar_thumb` | `users.avatar_thumb` 可空 TEXT 列 | 只加列，无数据变更；存量用户缩略图为空，前端回退到完整图 | 删列即可；存量缩略图不恢复，用户下次换头像会重新生成 |

> 编号说明：仓库现存迁移从 0001 到 0052（含 0026 `legacy_migration`、0027 `twofa`，**0028–0030 无迁移文件**）。历史文档中的「0029 旧站迁移表 / 0030 群聊管理列」由旧站升级脚本记录在 `schema_migrations`，并非仓库文件，不新增占位迁移。`golang-migrate` 按版本号执行、不要求连续；新库以 `server/migrations/` 现有文件为准，执行顺序见下方。
>
> 从 2026-12-05 起迁移 SQL 通过 `go:embed` 编入二进制，不再依赖进程工作目录或外部 `migrations/` 目录。启动时若迁移源缺失、`schema_migrations` 版本低于代码期望（当前 `ExpectedVersion=52`）或处于 dirty 状态，服务会直接拒绝启动并打印明确错误；修复后再启动，不再“看起来成功但跑在旧 schema 上”。

执行顺序：停写/低峰 → 备份（0025 建议整库）→ 0023 → 0024 → 0025 → 0031 → 0032 → 启动新版本（`MIGRATE=true` 会自动按序执行）。
手工执行使用 `golang-migrate`，版本记录在 `schema_migrations`；回滚顺序相反（0032 → 0031 → 0025 → 0024 → 0023）。
完整动机与验证项见 [安全与迁移指南.md](安全与迁移指南.md) §6。

### 5.2 0033–0052 增量迁移概览

| 迁移 | 内容 | 运行影响 |
|---|---|---|
| `0033_user_sessions` | 登录会话表（JWT `sid`） | 新表，低峰无锁风险；未配置会话校验前的老 token 仍可走兼容分支 |
| `0034_password_reset_token_hash` | 密码重置令牌改存哈希 | 存量明文令牌失效（用户重新找回即可） |
| `0035_plugin_extensions` / `0036_server_plugin_wasm` / `0037_plugin_distribution` | 插件扩展列、服务端插件表、分发依赖/引擎字段 | 新列/新表，均向后兼容；0026–0030 缺口仍按上文说明处理 |
| `0038_user_last_login` / `0039_ownership_transfers` / `0040_user_sso_sub` | 最近登录时间 / 站长转让 / SSO `sub` 绑定 | 只加列与新表，无破坏性变更 |
| `0041_message_outbox` | 消息可靠分发队列 | 新表；启动后 worker 自动消费，无需手工补数据 |
| `0042_e2ee` | E2EE 身份 / 会话密钥 / 保护 URL 三表 + `conversations.e2ee_enabled` | 只加新表与新列，默认关闭；**必须按迁移建库以匹配模型显式表名/列名** |
| `0043_agent_runtime` – `0045_agent_approvals` | Agent 身份、绑定、运行事件、审计（含哈希链与链头）、审批，以及 `messages.sender_kind/sender_agent_*` | 新表与可空新列，历史消息默认 `sender_kind='user'` |
| `0046_agent_workflows` | Agent 跨会话定时任务 | 新表；调度器每 30s 领取到期任务 |
| `0047_e2ee_escrow` | 会话密钥托管表；`conversations.e2ee_enabled` 默认值改为 1 并回填 | 存量会话一并切到 E2EE；托管密钥可让服务端代解，回滚需先确认没有已托管的会话 |
| `0048_password_hash_length` | `users.password_hash` 放宽为 `VARCHAR(255)` | 只放宽列宽、不改数据；回滚到 `VARCHAR(60)` 会让已升级的哈希在严格模式下写入失败 |
| `0049_e2ee_key_versions` | `e2ee_conv_secrets.key_id` 列 + `e2ee_conv_secret_versions` 表 | 会话密钥轮换保留历史版本用于解旧密文；回滚前需确认无 `enc2.` 密文与历史版本数据 |
| `0050_call_quota` | `call_quota` 表（`user_id, period, used_seconds, updated_at`） | 语音 / 视频月度时长配额；新表，轻量无锁风险 |
| `0051_call_quota_user_limit` | `call_quota.limit_minutes` 列（默认 0 沿用站点默认，-1 不限） | 只加列，向后兼容；回滚会丢失按用户配置的上限 |
| `0052_call_quota_video` | `call_quota.video_used_seconds` 列 | 语音 / 视频已用时长拆分统计；存量行默认 0，回滚前视频已用数据会丢失 |

> 0033–0052 均随 `MIGRATE=true` 自动执行（0047–0052 已随 0.19.0 正式版发布；下次发版新增的迁移以 `server/migrations/` 为准）；生产升级前请备份，若版本落后于 `ExpectedVersion=52` 或 dirty 会拒绝启动。

> 禁止在生产库执行 `go test -tags integration ./tests/integration/`：集成测试会先 DELETE 全部业务表。

---

## 6. 日志与监控

- 结构化日志（JSON 行），默认写到 `server/logs/`（`LOG_DIR`），同时输出 stdout
- 轮转与保留：`LOG_RETAIN_DAYS`（默认 15 天）
- 请求关联 ID：每个请求行都带 `request_id`，同一个值同时出现在响应头 `X-Request-Id`。
  - 上游是 nginx 时用内置变量透传（示例配置里每个回源 location 都有 `proxy_set_header X-Request-Id $request_id;`）。这样 nginx access log 与应用的 `http` 日志能用同一个值对上；
  - 应用只接受 `^[A-Za-z0-9._-]{8,64}$` 的上游值，其余（含换行、引号、超长）一律替换为新生成的值——这个头会原样写进日志，不校验等于开放日志注入；
  - 用户报障时先要 `X-Request-Id`，再 `grep '<id>' logs/app-*.log`，就能拿到该次请求的完整链路（同一次请求内的业务日志目前不自动带该字段，超时/慢请求排查以 `http` 行为主）
- 关键事件：

| 日志关键字 | 含义 |
|---|---|
| `mail sent` / `mail send failed` | 邮件发送结果 |
| `password reset link` | 未配 SMTP 时重置链接只出现在这里（去日志里取） |
| `ws slow consumer, closing conn` | 客户端消费过慢被断开 |
| `ws disconnected` | 连接断开 |
| `message recalled` | 撤回 |
| `gorm` | SQL 警告（参数已脱敏，不打印参数值） |

- 健康检查：`GET /api/health`（无需鉴权）
- 存活探针：`GET /api/livez`（无需鉴权），恒返回 `{"status":"ok"}`，**不访问数据库**。用途只有一个：判断进程是否还活着，值得被重启
- 就绪探针：`GET /api/readyz`（无需鉴权），返回 200 表示可以接流量，503 表示应当摘流：
  - `checks.database`：`ok` / `unreachable` / `unconfigured`（数据库 ping 失败即 503）
  - `checks.outbox`：`{state,pending,oldestSeconds}`，`state=lagging` 表示最早一条待分发事件已逾期超过 5 分钟（worker 停摆或事件持续失败），此时 503；未启用 outbox 的降级环境不输出该检查项，也不会因此判失败
  - 探针单次检查有 2 秒超时，数据库卡死时快速返回 503 而不是把探针一起拖到超时
  - 典型配置：systemd 用 `ExecStartPost`/`systemd-notify` 之外的 HTTP 探针交由上层（Caddy/Nginx/K8s）调用；K8s 用 `livenessProbe: /api/livez`、`readinessProbe: /api/readyz`；docker-compose 的健康检查可继续用 `/api/health`
  ```bash
  curl -fsS http://127.0.0.1:8080/api/readyz || echo "未就绪，先看 outbox 与数据库"
  ```
  注意 `/api/readyz` 返回 503 时**不要**配成重启条件——数据库短暂不可用时重启只会让恢复更慢；重启条件应只看 `/api/livez`
- 版本信息：`GET /api/version`
- agentd：`GET /metrics`（Bearer）导出 `agentd_tool_total` / `agentd_tool_errors` / `agentd_active`；Agent SLO 见 `modernchat_agent_slo_*`（runs/duration/first_token/tool_calls/approvals）。
- Prometheus：`GET /api/metrics`（`METRICS_TOKEN` 非空时需 `Authorization: Bearer <token>`；生产留空直接 401），导出路由级请求计数、在线连接数，以及 Outbox 的 `pending` / `processing` / `failed` / `oldest_pending_age_seconds` 与 `dispatch_total` / `dispatch_failed_total` / `dispatch_duration_seconds`（直方图）。积压时优先看 `oldest_pending_age_seconds`，它比计数更早暴露 worker 停摆；计数类指标沿用 60s TTL 缓存，不带 `message_id` / `convId` 高基标签
- 耗时指标是 **Prometheus 直方图**，不是 sum/count 对：`modernchat_outbox_dispatch_duration_seconds`、`modernchat_agent_slo_run_duration_seconds`、`modernchat_agent_slo_first_token_seconds`、`modernchat_http_request_duration_seconds{method,path}` 都带 `_bucket{le}`。看均值用 `rate(..._sum)/rate(..._count)`，看长尾必须用分位数，均值会被长尾拉平：
  ```promql
  # Agent 首 token P95（5 分钟窗口）
  histogram_quantile(0.95, sum(rate(modernchat_agent_slo_first_token_seconds_bucket[5m])) by (le))
  # Outbox 投递 P99
  histogram_quantile(0.99, sum(rate(modernchat_outbox_dispatch_duration_seconds_bucket[5m])) by (le))
  # 某个接口的 P99（热路径验收用；path 是路由模板，不是真实 URL）
  histogram_quantile(0.99, sum(rate(modernchat_http_request_duration_seconds_bucket{path="/api/conversations"}[5m])) by (le))
  # 全站 P95（所有路由合并）
  histogram_quantile(0.95, sum(rate(modernchat_http_request_duration_seconds_bucket[5m])) by (le))
  ```
  路由级耗时只按 `method + path` 聚合、不带状态码：状态码已在 `modernchat_http_requests_total` 里，再乘一维会让 series 翻几倍。路由模板数量本身有上限（正常百级），超过 512 条序列后新路由会被丢弃并累加到 `modernchat_http_latency_dropped_series_total`——**这个计数持续上涨说明有非模板路径漏进来**（例如 unmatched 用了真实 URL），不是正常的容量告警
  桶上界固定为 `0.01/0.025/0.05/0.1/0.25/0.5/1/2.5/5/10/30/60/120/300` 秒：落在 +Inf 桶的比例偏高时，说明真实耗时已超出这组上界，需要重新评估桶配置而不是相信分位数
- 运行时基线：`modernchat_goroutines`（goroutine 数）、`modernchat_heap_alloc_bytes` / `modernchat_heap_sys_bytes`（堆分配与系统申请量），以及 DB 池 `modernchat_db_pool_open_connections` / `in_use_connections` / `wait_count_total` / `wait_duration_seconds_total`。`wait_count_total` 持续上涨说明请求在排队等连接（连接池饱和），配合慢查询日志定位；这些指标每次抓取直接读 `Stats()` / `ReadMemStats`，无额外查询

### 6.1 性能与故障基线（可证伪验收）

任何性能优化都要在**同一负载、同一部署形态**下对比基线，不能只看平均分。基线由三部分组成：

1. **微基准**：`cd server && go test -run '^$' -bench . -benchmem ./internal/middleware ./internal/metrics ./internal/ws`。覆盖限流 `NormalizeIP`（IPv4/IPv6/非法）、`/api/metrics` 的 `render`、WS 明文长度校验与扇出路由，对比 `ns/op`、`B/op` 与 `allocs/op` 是否退化。
2. **WS 压测**：`scripts/baseline-ws.k6.js`（需 k6 ≥ 0.50，在独立压测机运行，**不要压生产的唯一实例**）：

   ```bash
   K6_WS_URL='wss://your-host/ws?platform=k6&clientType=Chrome&appVersion=0.19.0' \
   K6_TOKEN='<已登录用户 JWT>' \
   k6 run --vus 100 --duration 2m scripts/baseline-ws.k6.js
   ```

   三个场景用 `K6_SCENARIO` 切换：`steady_ping`（并发爬坡下的心跳 RTT p95/p99）、`reconnect`（同时断线重连，观察握手 QPS 峰值）、`drain`（配合服务端优雅停机，验证 1001 关闭码后客户端按退避恢复）。脚本只发 `ping`，测连接与帧处理热路径，**不代表消息吞吐容量**。

3. **单机万连接（没有 k6 / 压测机时）**：`server/cmd/wsbench` 按账号与来源 IP 的准入配额建连，支持用 `X-Forwarded-For` 模拟多来源（要求服务端 `TRUSTED_PROXIES` 含 `127.0.0.1`，默认满足）：

   ```bash
   cd server
   go run ./cmd/wsbench -dsn "$DB_DSN" -secret "$JWT_SECRET" \
     -base ws://127.0.0.1:8080 -conns 10000 -ips 600 -hold 20s -pairs 10 -msgs 10
   ```

   服务端准入上限是 `maxConnsPerUser=8`、`maxConnsPerIP=50`、握手 2 次/秒/IP；单机回环要跑 1 万连接，必须用 XFF 模拟 ≥200 个来源 IP（工具默认 `-ips 600`）并播种对应账号，否则会在 50 连接处被 403。输出握手 p50/p95/p99、ping RTT、消息分发 P99 与失败数；`-pairs` 是并发收发会话对数（每对两个账号，样本数 = pairs×msgs），`-msgs 0` 只测连接。

   **本机实测参考（2026-12-15，Windows + MySQL 8.0.19 同机、loopback）**：`-conns 10000 -ips 600 -hold 10s -pairs 10 -msgs 10 -gap 5s`，main 与 P5 合并树各跑多轮：

   | 指标 | main | 合并树 |
   |---|---|---|
   | 建连成功 | 10000/10000 | 10000/10000 |
   | 握手 p99 | 18.2–34.1ms | 19.5–28.5ms |
   | ping RTT p99 | 3.6–4.7ms | 4.3–9.0ms |
   | 消息 P99（10×10 样本） | 100.1 / 114.9ms | 86.8 / 106.1ms（另有 1 次 395ms 抖动） |

   结论：万连接无握手失败；消息 P99 中位数 106.1ms vs 107.5ms，劣化 -1.4ms，满足「<10ms」；一次 395ms 抖动不可复现，按环境噪声记录。数字只代表本机回环，不代表生产容量。

4. **Agent SLO**：`scripts/agent-slo-bench.mjs` 对已绑定 Agent 的测试会话连续触发 `N` 次 `agent.invoke`，输出首 delta/总耗时 P50/P95/P99，并抓取 `modernchat_agent_slo_*`：

   ```bash
   BASE_URL=http://127.0.0.1:8080 TOKEN='<JWT>' CONV_ID=2 AGENT_ID=1 N=20 GAP_MS=1000 \
     node scripts/agent-slo-bench.mjs
   ```

   先用测试会话把 Agent 的 `ratePerMin` 调到 ≥60（否则默认 6 次/分会限流），并在**真实 AI 上游**下跑；首 token P95 <800ms 是目标值，未达标时先记录基线，不修改阈值。万级 WS 仍用第 2 步 k6 脚本，Agent SLO 不替代连接基线。

5. **配套观测**：压测期间抓取 `/api/metrics`，记录 `modernchat_goroutines`、`heap_alloc_bytes`、`db_pool_wait_count_total`、`outbox_oldest_pending_age_seconds` 的曲线；结合 `scripts/coverage.sh` 与慢查询日志统计 SQL 次数。

**验收口径**：相同负载下，发送 ACK P99、重连流量、SQL 次数、堆内存与 goroutine 峰值必须较基线改善或持平，不能只改善平均分；过载时队列、连接、插件与 DB 等待均有上限，故障不得演变为无界资源增长。拒绝编造容量或性能提升数字——没跑过的场景不写结论。

```bash
# 看某个用户当天做了什么
grep '"uid":12' server/logs/*.log | tail -50
# 看限流与安全事件
grep -E 'rate|ban|kick' server/logs/*.log | tail -30
```

---

## 7. 常见问题（FAQ）

**Q1：用户说没收到重置密码邮件**
先确认邮件通道。`MAIL_PROVIDER=smtp` 要配 `SMTP_HOST/PORT/USER/PASS/FROM`，其中 `SMTP_FROM` 必须与 `SMTP_USER` 一致，QQ / 163 用**授权码**；`api` 要配 `MAIL_API_URL/MAIL_API_KEY`；`ses` 要配 SecretId / SecretKey / 发件人，并在腾讯云控制台验证发件人身份。后台「系统设置 → 邮件服务」可点「发送测试邮件」直接看错误。

未配置邮件服务时，重置邮件不会发出；**令牌和完整链接永不写入日志**（即使 `LOG_RESET_LINK=true` 也只记目标站点 scheme + host）。排查请核对 SMTP/SES 配置并用后台「系统设置 → 邮件服务 → 发送测试邮件」，不要试图从日志取令牌。

**Q1b：腾讯云 SES 报 `MissingTemplate` / `Simple` 相关错误**
SES 官方 `SendEmail` 默认只接受模板发送。后台模板 ID 留空会走 Simple 纯文本通道，**需先向腾讯云申请非模板发送权限**。正常配置是**两个模板**：验证码模板（变量 `code` / `minutes` / `email` / `username` / `year`）填进「验证码模板 ID」，重置密码模板（变量 `token` / `minutes` / `email` / `username` / `year`）填进「重置密码模板 ID」，无需改代码。

**Q1c：SES 模板审核被拒**
最常见原因是**业务场景模糊**（一个通用模板同时承载验证码、重置、测试）或**变量可填充范围过宽**（用一个 `content` 变量装整篇正文）。腾讯云要求：模板必须体现具体业务，变量与文字比例不超过 1:5，不支持全变量模板；URL 的域名必须确定（如 `https://站点域名/reset?token={{token}}`），整条链接放进变量会被拒。因此**验证码与重置密码要分别建模板**，变量只放 `code` / `token` 这类短值。触发类邮件无字数下限，但比例要求同样适用。审核通常在一个工作日内完成，结果可在控制台「邮件配置 → 发信模板」红色感叹号处查看原因。

**Q1d：模板建好了，发信仍报找不到模板**
模板与发件域名**按地域隔离**。服务部署在香港时地域必须填 `ap-hongkong`，填成 `ap-guangzhou` 会查不到香港建的模板。发件地址同样要在对应地域完成验证。`SecretKey` 加密落库，更换 `JWT_SECRET` 后必须重填。

**Q1e：重置密码邮件里的链接怎么来的**
模板正文里由站长写死站点域名与路径（如 `https://你的域名/reset?token={{token}}`），程序只负责把令牌填进 `token` 变量。这样既满足腾讯云「URL 域名必须确定」的要求，又让链接可点击。SMTP / API 通道则发送程序拼好的完整链接。

**Q2：WebSocket 连不上，控制台报 403**
`FRONTEND_URL` 没包含实际访问的域名。浏览器的 Origin 必须与白名单**完全一致**（不带尾斜杠）。另外 nginx 的 `/ws` 必须配 `Upgrade` / `Connection` 头。

**Q3：登录后立刻掉线 / 提示令牌失效**
`JWT_SECRET` 每次重启都变（生产未设置会直接拒绝启动，开发模式会随机生成）。生产必须显式配置并保持不变。管理员重置密码会让 `token_version` 递增，所有端被强制下线。

**Q4：注册提示"用户已存在"，换名字也不行**
用户名唯一且不可修改（用于登录）。昵称可以重复。

**Q5：提示 429 / 请求太频繁**
触发了限流。登录、注册、发消息、忘记密码各有限流档位，等窗口结束即可。**多实例部署时需配置 Redis**，否则各实例独立计数。Redis 可在「后台 → 系统设置」里配，但**改完需重启服务**才生效（限流器在启动时创建）。

**Q5.1：SMTP 在哪里配？改完要重启吗？**
两个地方，**优先「后台 → 系统设置」**（保存即热生效，不用重启）：
- 后台配过 → 以数据库为准，重启后依然生效；
- 没配过 → 用环境变量 `SMTP_*`（启动时读取）。

配完可以点「发送测试邮件」验证，失败会把邮件服务器返回的原始错误显示出来（例如 `auth: 535 Login fail`），比翻日志快。

**Q5.2：换过 `JWT_SECRET` 后 SMTP 失效 / 后台配置项全空**
密钥类字段（SMTP 密码、Redis 密码、对象存储 SecretKey）用 `JWT_SECRET` 派生的密钥加密存储，**换掉 `JWT_SECRET` 就解不开了**。去后台把密码重新填一遍即可（其余字段不受影响）。详见 §2.1。

**Q6：插件上传失败**
检查 `PLUGIN_MAX_SIZE`（默认 1 MB）与 nginx 的 `client_max_body_size`（默认可能只有 1 MB，需同步调大）。同名文件再次上传视为**升级**。

**Q7：想找回忘记的用户名**
系统不提供用户名找回。站长可在后台为该用户重置密码，再线下告知。

**Q8：后台进不去**
`/admin` 需要 `role=admin`。只有**首个注册账号**是站长。若站长账号丢失，只能进库把 `users.role` 改为 `admin`。

**Q9：集成测试跑不起来 / 显示 SKIP**
集成测试无可用 MySQL 时**默认直接失败**（已设 `DB_DSN` / `CI` 时连不上也失败），只有显式 `MC_ALLOW_DB_SKIP=true` 才 SKIP——不要靠它伪造绿色。正确做法：设置 `DB_DSN` 指向测试库（库需存在：`CREATE DATABASE modernchat_test`），并用 `scripts/coverage.sh`（Linux / macOS / Git Bash），脚本会检测 SKIP 并告警。

**Q10：升级后页面还是旧的**
nginx 若缓存了静态资源，检查 `dist/assets` 的文件名哈希是否更新；浏览器强制刷新（Ctrl+F5）。前端是纯静态资源，重启后端不会刷新页面。

**Q11：头像存哪了，会不会把库撑爆**
头像转存到当前 Storage，库里只留 URL：未配对象存储时落在 `DATA_DIR/uploads/2026/11/xxx.webp`，配了对象存储就在对应桶 / CDN，和消息附件走同一套。升级前的存量 data URL 仍显示，用户下次换图自动转为 URL。切换存储不会搬迁老头像，与消息附件口径一致。

**Q12：找回密码邮件里的链接打不开**
链接域名取自 `FRONTEND_URL`。生产环境务必改成真实域名，否则用户点开是 `localhost`。

**Q13：插件面板在聊天区不显示**
插件需在「插件管理」里处于**启用**状态；被站长全局下架的插件即使启用也不下发。

**Q14：语音 / 视频通话打不通或提示中转不可用**
先看后台「系统设置 → 语音 / 视频通话配置」与 [语音视频通话服务器配置](语音视频通话服务器配置.md)：
- 通话入口不显示：`site.callEnabled` 关闭，或未配置任何 STUN / TURN / 语音网关（`/api/site` 的 `call.configured=false`）。
- 强制中继开启但拿不到 TURN：`GET /api/call/config` 会返回 `forceRelayUnavailable=true` 与 `forceRelayReason`（如 `voicegw_unreachable` / `voicegw_timeout` / `voicegw_rejected` / `turn_config_incomplete`），原始错误在服务端 WARN 日志（关键字 `force relay unavailable`）；前端会静默重试，配置了 SFU 时语音也会改走 SFU，否则提示原因并结束通话。
- 视频走 SFU 失败：确认 `callSfuUrl`（或 `SFU_URL`）为 `wss://` 且 SFU 与主站共用同一个 `JWT_SECRET`（房间令牌签名密钥），并放行 SFU 信令端口与 ICE UDP 端口段；失败诊断经 `call.diag` 在通话浮窗提示。
- 用户提示「本月通话时长已用尽」：查看后台用户管理「查看通话时长」或 `GET /api/admin/users/:id/call-quota`，可在同一弹窗调整上限或重置本月已用；语音 / 视频配额默认 300 / 60 分钟，0 表示不限制。
- 需要断开某路通话或查看连接明细：后台「通话管理」页签（`GET /api/admin/call/connections`、`POST /api/admin/call/drop-conn`、`POST /api/admin/call/drop`）。

---

## 8. 上线前检查清单

- [ ] `JWT_SECRET` 已设置且 ≥32 字节（生产未设置会拒绝启动）
- [ ] `GIN_MODE=release`
- [ ] `FRONTEND_URL` 包含真实域名且无尾随空格
- [ ] `TRUSTED_PROXIES` 按实际反代网段配置（不确定就留默认回环）
- [ ] `SMTP_*` 已配置并**实测过一封邮件**（也可在后台「系统设置」里配并点「发送测试邮件」）
- [ ] nginx 已开 `gzip on` + `gzip_static on`（构建产物已预压缩，首屏约 65 KB）
- [ ] nginx `/ws` 已配 Upgrade 头，且 `access_log off`（token 在 query 里，默认日志会留下可用令牌）
- [ ] nginx 已配 `X-Frame-Options` / `X-Content-Type-Options` / `Referrer-Policy`（防点击劫持与类型嗅探）
- [ ] `MIGRATE=false`（生产用版本化 SQL），或确认迁移已执行
- [ ] 备份策略覆盖**数据库 + `DATA_DIR/uploads`**（用对象存储时后者可省）
- [ ] nginx `client_max_body_size` ≥ **32 MB**（视频默认上限 30 MB；nginx 默认 1 MB 会直接 413。调大视频上限时要同步调大这一项，建议留 2 MB 余量）
- [ ] 防火墙只暴露 80/443，后端 8080 仅本机可达
- [ ] `server/.env` 未被提交进版本库（`git check-ignore server/.env` 应有输出）

---

## 9. CI 与 AI PR 审查

仓库通过 `.github/workflows/ai-review.yml` 在**项目成员的同仓库 PR** 打开/更新时调用 `gatekeeper==0.9.5`（从 CNB 私有 PyPI 索引安装；版本号以工作流固定值为准）分析 diff、回贴中文审查评论并给出门禁信号。Gatekeeper 是 CLI，不修改代码、不自动合并。0.4.0 在 0.3.1 的深度审查与文件上下文之上，增加 OSV 依赖扫描、风险分级与 `.gatekeeper.yml` policy；0.6.0 增加 `--fail-closed`、`--incremental`、SARIF、独立 verifier，并把 YAML 与 `package-lock.json` / `poetry.lock` / `Cargo.lock` 纳入依赖扫描；0.7.0 增加多 key / 多线路 LLM 故障转移与启动延迟探测、DeepSeek 推理档位、语言与框架专项规则、技能开关，并把默认规则文件扩展到 `AGENTS.md` 等；0.7.2 记录每次线路尝试（url / error / status / elapsed）并在异常路径写入 `degraded_reason`，同时切断慢失败、每条线路只试一次；0.9.x 改为显式单模型接口（`GATEKEEPER_LLM_BASE_URL` / `GATEKEEPER_LLM_API_KEY` / `GATEKEEPER_LLM_MODEL` 必填，其余参数走 `GATEKEEPER_LLM_EXTRA`），移除多 key / 多线路故障转移与流式/调用预算调优，新增超大 diff 防护（默认 1 MiB 上限、折叠 >64 KiB 的删除文件）、BEFORE/AFTER 结构化 diff、证据核对与人工裁定台账；0.9.2 修复本地无变更时 JSON / SARIF 输出缺失、锁文件判定过宽（文件名含 lock 即跳过）与依赖扫描误跳过行、BEFORE/AFTER 行号偏移等问题；0.9.3 移除了 `GATEKEEPER_ACCESS_KEY` 门禁软锁鉴权（不再需要该 Secret）；0.9.4 并发化第一遍 / 第二遍审查、critical 多票校验（跨 finding 共享 4 路并发池）、变更文件上下文读取与 OSV 依赖扫描，并把 OpenAI SDK 自动重试显式关闭（`max_retries=0`）；0.9.5 把 critical 多票校验改为三态投票（`confirmed` / `denied` / `insufficient_evidence`，任一票 denied 才降 warning，证据不足保留 critical 并标「待确认」，票数与理由进 `verify_status` / `verify_notes` 折叠区，不再拼进正文），新增 `scope=pr` 的 PR 级流程 / 规范观察（不虚构文件行号、单独成节、不计入风险与阻断），评论瘦身（元信息行、通过的确定性扫描合并一行、忽略清单折叠、无变更不回贴），收敛先于校验、`evidence` 按文件核验，并在 GitHub 上把带行号的发现发成 diff 行内 review comments（默认开，每轮最多 10 条）及输出与上轮审查的 finding ID 生命周期对比（已解决 / 仍未处理）；仓库继续用 `.gatekeeper.yml` 保持「仅 critical 阻断」。

### 9.1 配置

1. **Settings → Secrets and variables → Actions → New repository secret**：只需 `SENSENOVA_API_KEY`（工作流作为 `GATEKEEPER_LLM_API_KEY` 使用；SenseNova OpenAI 兼容接口，0.9.x 单 key、无故障转移）。Gatekeeper 0.9.3 起已移除 `GATEKEEPER_ACCESS_KEY` 门禁软锁鉴权，旧 Secret 可直接删除。
2. 工作流固定安装源：`https://pypi.cnb.cool/modern_team/ssc/gatekeeper/-/packages/simple`，版本固定 `0.9.5`（与 `.github/workflows/ai-review.yml` 的安装步、`cache-warm.yml` 的缓存预热 job 保持一致，升级时两处一起改）；该版本要求 Python ≥ 3.12，工作流用 `actions/setup-python` 固定 `3.12`，不要依赖 runner 默认解释器。
3. 审查规则放在 `docs/collaboration/代码审查技能.md`，工作流用 `GATEKEEPER_RULE_FILES` 从**基线分支**读取；改规则只改该文件，无需改工作流。
4. 门禁策略显式写在 `.gatekeeper.yml`（同样从基线分支读取）：当前 `block_on: [critical]`、`require_approval_on: []`、`max_risk: null`，保持「仅 critical 阻断」；0.4.1 默认会要求 warning 审批（exit 4），已显式覆盖为仅 critical 阻断。
5. 旧的 `AI_REVIEW_API_KEY`、`AI_REVIEW_API_BASE`、`AI_REVIEW_MODEL` 与 `.pr_agent.toml` 已移除，不再需要配置。
6. 模型调用失败或执行异常时由 `--fail-closed` 让 job 失败并阻断合并，而不是在未产出审查结论时自动合并；0.9.x 为单线路、单 key，不再配置 `GATEKEEPER_LLM_FAILOVER_AFTER`，失败原因仍写入评论与 `--json`。工作流自己补了两层容错（不改 Gatekeeper 语义）：审查前先用 `curl` 对 `${GATEKEEPER_LLM_BASE_URL}/models` 做最多 3 次可达性预检（每次 5s 超时、间隔 5s，`000` 视为不可达，401/404 都算通，最坏空等 25s），不可达就直接 fail-closed 失败，不再白等 7 分钟才超时；审查本身只在「执行异常 / `--json` 里没有 verdict」时重试，最多 2 次、退避 10s→20s，一旦拿到真实结论就按结论处理（critical 绝不会被重试刷绿）。
7. 工作流顶层 `permissions` 必须含 `checks: write`：Gatekeeper 需要读取 check-runs 信号，缺该项时日志出现 403，`--fail-closed` 虽能挡住合并，但门禁信号本身缺失。
8. 模型参数全部显式给出：`GATEKEEPER_LLM_BASE_URL=https://token.sensenova.cn/v1`、`GATEKEEPER_LLM_MODEL=sensenova-6.9-flash`、`GATEKEEPER_LLM_EXTRA` 由「判断推理档位」step 按改动路径输出：高风险 `{"reasoning_effort":"low","timeout":180}`，其余 `{"reasoning_effort":"none","timeout":120}`（关闭思考压低推理 token；按档位缩短单次请求超时，避免长 prompt 在 300s 上白等超时；0.9.4 起关闭 SDK 自动重试，失败原样抛出由工作流按执行异常重试）；保留 `GATEKEEPER_FILE_CONTEXT=0`；第二遍专项审查仅在「判断推理档位」输出 `deep=1` 时开启（路径见 §9.2），`GATEKEEPER_VERIFY_PASSES=3`（critical 候选 3 票确认，降低轻量模型误报）。0.8.x 的 `GATEKEEPER_LLM_TOTAL_SECONDS` / `CALL_SECONDS` / `FAILOVER_AFTER` / `REASONING_EFFORT` 与多 key 链在 0.9.x 已不存在。`.gatekeeper.yml` 的 `ignore` 从基线分支读取，忽略 `CHANGELOG.md`、`docs/**`、`website/public/content/docs/*.md`、`website/public/content/docs/en/*.md`、`website/public/content/plugins/**`、`contracts/*.sha256` 等文档/生成副本，以及 `**/*_test.go` / `**/*.test.ts` / `**/*.spec.ts` / `web/e2e/**` / `**/__tests__/**` 等测试文件——文档一致性由 CI `repo` job 机械校验，测试由 CI 单测/竞态测试保障，生产代码全部送审；超大 diff 默认超过 1 MiB 直接返回 2（`GATEKEEPER_MAX_DIFF_BYTES`），不调用模型。

### 9.2 触发与行为

- 触发：PR `opened` / `reopened` / `ready_for_review` / `synchronize`；draft、Bot、fork PR 跳过——fork 读不到 secrets，改用 `pull_request_target` 会把密钥暴露给不可信代码。
- `Merge Authorization` 同步作为必过检查：只放行本仓库且作者在 `DEVELOPERS` 白名单的 PR；fork / 外部作者直接失败，不进入 AI 审查与自动合并。
- 执行 `gatekeeper review --ci --fail-closed --json`：回贴幂等中文评论，并输出机器可读 JSON（含降级原因与覆盖度）。
- 0.9.4 内置并发与请求复用：第一遍主审查与第二遍专项审查并发执行（合并按 `finding_key` 去重）；critical 多票校验跨 finding 共享 4 路并发池；变更文件上下文 4 路并发读取；OSV 依赖扫描与主模型调用重叠；GitHub 元数据与 diff 并发、评论 id 复用、基线配置 / ledger / rules 并行读取；OpenAI SDK 自动重试关闭（`max_retries=0`）。
- 0.9.5 评论与门禁细节：评论开头增加元信息行（版本 / 模型 / 降级环节），确定性安全 / 依赖扫描通过时合并一行，忽略文件清单超过 3 个折叠进 `<details>`；diff 为空、忽略后为空或增量无新变更时不再回贴评论（旧评论保留在原地，不会被清空）。PR 级流程 / 规范观察以 `scope=pr` 独立成节、不计入风险与阻断。GitHub 上带行号的 critical / warning 发现额外发成行内 review comments（最多 10 条，需要 `pull-requests: write`；行内回复 `gatekeeper ignore gk-xxxxxxxx` 同样生效），总评论末尾给出与上轮评论的 finding ID「已解决 / 仍未处理」对比（可选环节，失败只记降级）。注意 verifier 的目标文件全文来自变更文件上下文，本工作流保留 `GATEKEEPER_FILE_CONTEXT=0`，因此核验通常只拿到 diff 片段。
- 增量审查：先按最近一条「## Gatekeeper AI 审查」评论记录的 `审查对象` head，以及该 commit 上 Gatekeeper 的两条 check（job 的 `Gatekeeper` 与 CLI 的 `gatekeeper`）结论判断——只有 head 已变化且全部 `success` 时才设置 `GATEKEEPER_INCREMENTAL=true`（只审上次 head..当前 head）；上次有 critical、执行异常、被取消或尚无审查记录时一律全量重审，避免未修复的阻断项被「只审新提交」绕过。首次审查自动全量；force-push 导致 compare 失败时 Gatekeeper 自身回退全量并记降级。
- 推理分档：工作流按 PR 改动文件列表判定（`GATEKEEPER_DEEP_REVIEW_PATHS` 上移到 job 级 env，第二遍专项审查与推理分档共用）——先按 `GATEKEEPER_NON_CODE_PATHS`（`*.md`、`*.txt`、`*.sha256`、`CHANGELOG.md`、`docs/*`、`website/public/content/**`、`*_test.go`、`*.test.ts`、`*.spec.ts`、`web/e2e/**`、`**/__tests__/**` 与锁文件）剔除纯文档 / 镜像 / 测试改动，且 `.github/**`、`.gatekeeper.yml`、审查技能清单始终豁免该过滤；再对剩余生产代码判路径：命中 `GATEKEEPER_DEEP_REVIEW_PATHS` 时走完整推理（`reasoning_effort=low`）+ 第二遍专项审查（`deep=1`），仅命中 `GATEKEEPER_FULL_REASONING_EXTRA_PATHS`（`.github/**`、`agentd/**`、`web/src/optional/**`、`.gatekeeper.yml`、`docs/collaboration/代码审查技能.md`）时走 `low` 但不跑第二遍（`deep=0`）；其余 PR（UI 组件 / 官网 / 文档 / 测试 / 开发脚本 / 插件示例等）走快速档（`reasoning_effort=none` 关闭思考，只跑一遍主审查）。因此「后端 PR 只补测试或 changelog」不再付 7 分钟双遍成本。实测单遍 completion 1~2 万 token 中绝大多数是推理 token，快速档把 2~4 分钟压到数十秒；结合 `.gatekeeper.yml` 的 `ignore` 送审前裁剪，PR #255 的 14 个改动文件只有 3 个生产代码文件进入 prompt（从 ~54k 字符大幅收缩），避免第二遍因长 prompt 超时白等。文档一致性由 CI `repo` job、测试由 CI 单测保障；生产代码全量送审，确定性安全扫描、依赖扫描与 critical 3 票校验不变，取不到文件列表时按高风险处理（fail-safe）；快速档未产出有效 verdict 时不消耗重试配额，立即回退 `reasoning_effort=low` 重跑一次，保证提速档不会让门禁失效。若发现某类改动需要更深审查，把路径补进 job 级 `GATEKEEPER_FULL_REASONING_EXTRA_PATHS` 即可恢复 low（deep 路径仍加第二遍）。
- 退出码：0 = 审查完成且无 critical；1 = 存在 critical，或（`--fail-closed` 下）执行异常 / 配置错误，阻断合并；2 = `--fail-closed` 下执行异常的实测退出码（0.9.x 网络超时即此值，旧文写的 1 是 0.9.0 之前的观测）；0.9.3 起已移除访问 key 鉴权，不再有退出码 3。重试判定不看退出码，只看 `--json` 的 `degraded` / `verdict` 字段——同一条 2 既可能是网络超时（该重试）也可能是执行期崩溃（同样该重试），而 1 可能是 critical（绝不能重试）。
- 上游模型网络抖动（`APITimeoutError` / `ConnectTimeout`，多为 `token.sensenova.cn` 从 GitHub runner 连不上）不再一次就刷红：先预检可用性（最多 3 次 × 5s 超时、间隔 5s，最坏空等 25s），再最多 2 次带退避重试（10s→20s），全部失败才按 fail-closed 阻断并提示「稍后重跑」。job `timeout-minutes` 为 40，容纳快速档回退 + 2 次尝试（单次请求上限：完整档 180s、快速档 120s；实测正常审查约 2 分钟）。重试只看 `--json` 的 `verdict`：verdict 缺失或为 `UNKNOWN` 才重试；带降级备注（如增量回退、深度审查不可用）但已产出非 `UNKNOWN` 结论时按结论处理，不再重复调用模型。
- 第二遍专项审查仅在「判断推理档位」输出 `deep=1` 时跑，即生产代码命中 `GATEKEEPER_DEEP_REVIEW_PATHS`（`server/internal/**`、`server/cmd/**`、`server/migrations/**`、`contracts/**`、`web/src/core/**`、`web/src/types/proto.ts`、`web/src/stores/e2ee.ts`、`deploy/**`——认证 / 会话 / 可靠分发 / 跨端契约 / E2EE / 安全配置面）；未命中只跑一遍并在评论标注「跳过第二遍专项审查」。需要给某个 PR 补双遍时把对应路径加进工作流的该变量（glob 语义：`**` 跨目录、`*` 单级、整体锚定，同 `.gatekeeper.yml` 的 ignore）。
- 为什么用 `--fail-closed`：默认 `--ci` 会把执行异常当成功放行，上游模型故障期间 PR 会在没有审查结论的情况下被自动合并；宁可失败等重跑。管理员 bypass 仍是紧急口子。
- 不再保留 PR-Agent 的评论抓取门禁脚本；critical 判定完全交给 Gatekeeper CLI，避免两套口径。
- 同一 PR 新推送会取消上一轮运行（`concurrency`），控制重复调用成本。
- head 分支清理由 `delete-merged-branch.yml` 在 `AI PR Review` 完成后执行（`workflow_run`），并有每 6 小时定时兜底；不要依赖 Auto Merge job 长时间轮询，否则它会以自身 in_progress 把 PR 卡成 UNSTABLE。
- `Auto Merge` job 与 Gatekeeper 并行运行（不再 `needs: review`）：PR 事件到来即调用 `gh pr merge --auto --squash` 开启原生 auto-merge；是否真正合并仍由规则集必过检查（Gatekeeper、Merge Authorization 与四项 CI 全绿）决定，不会在审查通过前合并，Gatekeeper 一通过即可立即 Squash（省去等 review 结束后再调度本 job 的 10~15 秒）。项目成员无需人工 approve；fork/外部 PR 因缺少或失败 Merge Authorization 而无法合并。
- 规则集已关闭 `required_review_thread_resolution`，避免普通 AI 评论/建议本身成为合并门禁；真正的 bug 拦截交给 Gatekeeper job。
- `server` job 的静态检查链：`gofmt -l`（未格式化即失败）→ `go vet ./...` → `staticcheck ./...`（固定 `honnef.co/go/tools@v0.8.2`）→ `go test -race ./...` → 集成测试。`staticcheck` 补的是 `go vet` 不覆盖的一类问题：未使用的函数/字段（U1000）、赋值后再未读取（SA4006）、恒真比较（SA4000，典型是 `if x() == x()` 这种把纯函数调用写重复的断言）、错误文案以大写英文开头（ST1005）。版本固定是因为分析器升级会引入新检查，不能让它悄悄改变门禁口径；升级 `staticcheck` 要单独走 PR 并说明新增了哪类检测。
- `e2e` job 跑前端 Playwright 冒烟（`web/e2e/`）：`/api` 全部打桩、不需要 MySQL 与后端进程，只验证「应用能在真浏览器启动 + 未登录访问控制 + 无未捕获异常」。失败时上传 `web/test-results` 的 trace，可本地 `npx playwright show-trace <zip>` 回放。**新增 job 默认不在必过规则集里**，要让它真正挡合并需在仓库 Ruleset 里加进 required checks
- `nginx` job 用官方 `nginx:1.27-alpine` 镜像对 `deploy/nginx.conf.example` 与 `deploy/nginx.compose.conf` 跑 `nginx -t`（临时自签证书 + `--add-host server:127.0.0.1` 让 compose 里的 `server:8080` 可解析），真正校验 `listen ... quic`、`http3` 与 `Alt-Svc` 语法；它同样默认不在必过规则集里。
- `ci.yml` 的 filter job 按改动路径条件触发应用组（PR 上）：`server/`、`contracts/` → 后端（Go）；`web/`、`contracts/` → 前端（web）+ E2E；`website/` → 官网；`agentd/` → Rust agentd；`deploy/` → nginx；`.github/` 变更按文件细分——只改工作流定义（`*.yml`，除 `ci.yml` 自身）时不强制全组（应用代码未变，把 runner 让给 Gatekeeper；工作流自身、Gatekeeper 与常跑组照跑），改 `ci.yml` 或 `.github/` 其他未知路径仍强制全组（fail-safe）；push main 全量照跑。跳过的 job 上报 "Success"，不阻塞必过检查（GitHub 官方语义），6 个必过 check 名在每个 PR 上都有上报。因此**不要**再拆成按 `on.pull_request.paths` 触发的多 workflow：整个 workflow 不跑时 check 变「未上报」，PR 会永久卡红；filter 任何异常（取不到 diff 等）全组置 true，等价旧全量行为。
- CI 耗时与缓存：`server` job 与 `release.yml` 的 `actions/setup-go` 显式指定 `cache-dependency-path: server/go.sum`（仓库根没有 go.sum，缺省会 `Restore cache failed: Dependencies file is not found` 导致 Go 模块与构建缓存每次冷启动，`go vet` / `staticcheck` / `go test -race` 从零编译全部依赖）；MySQL health-interval 5s→2s；`merge-authorization.yml` 打开 `cancel-in-progress`，同一 PR 连推时取消旧提交的授权运行避免排队。Gatekeeper CLI 安装走 actions/cache 的 wheelhouse：默认分支的 `cache-warm.yml`（每周一定时 + 手动 `workflow_dispatch`）预热 `~/.cache/gatekeeper-wheels`，`ai-review.yml` 恢复后用 `pip install --no-index --find-links` 本地安装（每次约 26s→4s，缓存缺失自动联网下载）；因为 auto-merge 用 GITHUB_TOKEN 合并后不触发 push 工作流，预热不能放在 `ci.yml` 的 `if: push` job 里（首次启用或升级 Gatekeeper 版本后可手动 `gh workflow run cache-warm.yml --ref main` 立即预热）。

### 9.3 CodeQL 代码扫描

仓库使用 `.github/workflows/codeql.yml`（高级配置）分析 `go` / `javascript-typescript` / `actions` 三种语言。

- Go 用 `build-mode: manual`，在 `server/` 下执行 `go build ./...`。默认设置的 autobuild 找不到子目录里的 Go 模块，会报「Go files were found but not processed」，扫描结果为空。
- 仓库设置里的 CodeQL default setup 已停用（`state=not-configured`），避免同一语言重复分析；重新启用 default setup 前先删除该工作流。
- 运行时机：推 `main`、PR 到 `main`、每周一 03:17（UTC）定时扫描，以及手动 `workflow_dispatch`。CodeQL 结果不参与合并门禁，门禁仍是 Gatekeeper + Merge Authorization + 四项 CI。
- 默认分支基线刷新：auto-merge 用 `GITHUB_TOKEN` 合并产生的 push 不会触发 `push` 工作流（main 上的 CI 同理），所以合并后要立刻刷新结果就跑 `gh workflow run codeql.yml --ref main`；否则只能等每周定时任务。

### 9.3 成本与边界

- 每次审查消耗模型 token；超大 diff 可能被截断，Gatekeeper 会在评论与 JSON 中标注覆盖不完整的文件。建议把大改动拆成小 PR。
- `GATEKEEPER_ACCESS_KEY` 已在 0.9.3 移除（旧 Secret 可删）；只需 `SENSENOVA_API_KEY`，未配置时模型调用失败并按 `--fail-closed` 阻断。
- 执行异常（网络 / 模型返回不合 schema）在 `--ci` 下降级放行，但会在评论与 `--json` 里标记，需人工复核。

### 9.4 依赖与标准库漏洞扫描（govulncheck）

`server` job 在 `go vet` 之后执行 `govulncheck@v1.11.0 ./...`，发现问题直接让 job 失败，属合并门禁的一部分。

- **为什么固定版本**：扫描器自身升级不应改变门禁口径；升级 `govulncheck` 要单独走 PR 并在描述里说明新增了哪类检测。
- **为什么用默认 source 模式**：它只报「代码实际调用到」的漏洞。模块清单里有几十个间接依赖，用 `-scan=module` 会把从未被调用的 CVE 也刷进来，门禁很快会被人习惯性绕过。
- **修复路径**：报 `Standard library` 时升 `server/go.mod` 的 `go` 指令（CI 的 `setup-go` 读的就是 `go-version-file`，升它等于升 CI 工具链）；报具体模块时 `go get <module>@<fixed>` 后 `go mod tidy`。
- **本地复现**：
  ```bash
  cd server
  go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
  ```
- **首次接入结果（2026-12-18）**：扫出 5 个标准库漏洞（GO-2026-7037 / 7039 / 7049 / 7051 / 7052，受影响路径含 `net/http`、`mime/multipart`、`golang.org/x/net` 的 HTTP/2 实现），均在 `go 1.26.12` 与 `golang.org/x/net@v0.64.0` 修复；现已升到该版本并复扫为 `No vulnerabilities found`。
- **注意**：`govulncheck` 依赖 `vuln.go.dev` 的在线数据库，内网或断网构建机会直接失败；这类环境应在 CI（有外网）里跑，而不是把扫描塞进离线发版脚本。

### 9.5 工作流日志与排障

7 个工作流（`ci.yml` / `ai-review.yml` / `merge-authorization.yml` / `delete-merged-branch.yml` / `release.yml` / `codeql.yml` / `cache-warm.yml`）统一输出中文详细日志，口径一致（预发行版流水线 `prerelease.yml` 的日志与排障另见 [预发行版](预发行版.md)）：

- **运行上下文**：每个 job 的第一步是「日志：运行上下文」，在 `::group::` 折叠组里打印 UTC 时间、工作流与 job、事件与 action、PR 号/作者/head、ref/sha、run id、runner OS/架构，并写入 job 起始时间戳供收尾计算耗时。
- **判定依据**：`ci.yml` filter 打印改动文件数（最多列 100 个）、六个应用组各自的 true/false 与首个命中路径，异常退化全量时写明原因；`ai-review.yml` 打印增量审查基线/结论、推理档位命中文件与 glob、Gatekeeper 生效配置（API key 只显示是否已配置）；`merge-authorization.yml` 打印作者与白名单判定；`delete-merged-branch.yml` 打印每次轮询与每个分支的删除/跳过原因；`release.yml` 打印 tag/CHANGELOG 版本、打包耗时与「发布 GitHub Release」产物清单。
- **关键步骤耗时**：Gatekeeper 每次尝试（含重试）、wheelhouse 安装/下载、发行包打包、工具链版本均输出耗时或版本。
- **结果汇总**：每个 job 最后一步是「日志：结果汇总」（`if: always()`），输出状态/耗时/事件/提交/运行链接，并写入 `$GITHUB_STEP_SUMMARY`（Actions 页面顶部摘要区域）。
- **排障入口**：失败先看 Step Summary 的状态与耗时，再展开 `::error::` / `::warning::` 注解与第一个失败步骤的输出。
- **不打印密钥**：`SENSENOVA_API_KEY` 只显示是否已配置；`DB_DSN` 脱敏成 `user:***@...`（`server` job 的环境信息步）。
- **改工作流后的自检**：本地可用 `bash -n` 对每个 `run:` 脚本做语法检查，并确保 `${{ }}` 只出现在 `env:` / `with:` / `if:`，不要直接插进 shell 脚本——这条既是注入面，也是 shell 语法错误来源。

## 10. Agent WASM 工具沙箱（agentd）

`agentd` 是独立于主服务的工具执行进程，只承载 Agent 的 WASM 工具（当前白名单 `echo`），避免模型工具执行占用 Hub 的 CPU / 内存。主服务通过 `AGENTD_ADDR` + `AGENTD_TOKEN` 调它；未配置时 `sandbox_echo` 直接返回「agentd 未配置」，内置的 `conv_search` / `conv_send` 不受影响。

**部署**（与主服务同机 / 同容器网络，仅监听回环或内网）：

```bash
cd server
go build -o bin/agentd ./cmd/agentd
mkdir -p /var/lib/modernchat/agent-tools
# 用任意 WASI 模块实现 stdin -> stdout；示例用 Go：
GOOS=wasip1 GOARCH=wasm CGO_ENABLED=0 \
  go build -o /var/lib/modernchat/agent-tools/echo.wasm ./path/to/echo
AGENTD_TOKEN='<与主服务一致的随机串>' \
AGENTD_ADDR=127.0.0.1:8091 \
AGENTD_WASM_DIR=/var/lib/modernchat/agent-tools \
AGENTD_ALLOWED_TOOLS=echo \
AGENTD_MAX_MEMORY_MB=64 AGENTD_MAX_CONCURRENCY=8 \
  ./bin/agentd
```

主服务对应配置：

```bash
AGENTD_ADDR=127.0.0.1:8091
AGENTD_TOKEN=<同一随机串>
AGENTD_TIMEOUT_SECONDS=15
```

**Rust + Wasmtime 版（试点）**

同一进程边界另有一版 Rust + Wasmtime 实现（仓库根 `agentd/`），作为「引入 Rust」的第一个试点。它的 HTTP 契约、`AGENTD_*` 环境变量与三个指标名都与 Go 版逐项一致，**主服务零改动**即可切换或回退；沙箱边界不变，差异只在执行面：模块按 mtime 在进程内缓存并在启动时预热（替换模块不再重启）、每工具一把编译锁（并发冷启动只编译一次）、缓存存 `InstancePre`（执行时不再重复做导入链接）、超时走 Wasmtime epoch 中断（100ms 粒度）、内存上限走 `StoreLimits`、收到退出信号后先停接收再等活跃执行收尾（对齐 Go 版的 `srv.Shutdown`）。构建、差异清单与安全边界见 `agentd/README.md`。

```bash
cd agentd
cargo build --release
AGENTD_TOKEN='<与主服务一致的随机串>' \
AGENTD_ADDR=127.0.0.1:8091 \
AGENTD_WASM_DIR=/var/lib/modernchat/agent-tools \
AGENTD_ALLOWED_TOOLS=echo \
  ./target/release/agentd
```

- 回退：把 `AGENTD_ADDR` 指回 Go 版，或直接停掉 Rust 进程（`sandbox_echo` 会返回「agentd 未配置」，内置 `conv_search` / `conv_send` 不受影响）。
- 试点期 Rust 产物**不进发行包**，`scripts/check-version.sh` 也不校验它的 crate 版本（产品版本基准仍是 `CHANGELOG.md`）。
- Linux 构建需要 C 工具链（Wasmtime 的 fiber 构建脚本调用 `cc` + `make`），CI 的 `后端（Rust agentd 试点）` job 负责 `fmt` / `clippy` / 测试与示例 WASI 工具构建。

**安全边界**
- agentd 只应监听回环/内网，不要直接暴露公网；令牌为空时进程拒绝启动。
- 每次执行：单模块独立 Runtime、内存上限 64 MiB（可调）、10s 默认超时（可调）、并发闸门 8（可调）、输出上限 64 KiB；WASI 默认无网络、无宿主文件系统访问。
- 工具名只允许 `[a-z0-9_-]{1,64}`，模块路径必须落在 `AGENTD_WASM_DIR` 内；Go 版替换模块后需重启 agentd（编译缓存在进程内按字节码复用，不会串版本），Rust 版按 mtime 自动重编译，无需重启，但编译失败的缓存条目会被清掉，不会继续跑旧模块。
- 沙箱工具 `sandbox_echo` 风险等级 `external`，仍然需要人类审批；拒绝/超时不会执行。

**观测与排障**
- `GET /healthz` 免鉴权探活；`GET /metrics`（Bearer）导出 `agentd_tool_total` / `agentd_tool_errors` / `agentd_active`。
- 失败日志含 tool 与错误，不含输入正文；主服务侧只看到「沙箱执行失败」。
- 常见失败：模块不存在（工具名与文件名不一致）、模块不是 WASI（缺少 `_start`）、内存/超时超限、并发满（1s 内未拿到闸门返回「agentd 繁忙」）。

## 11. MCP 外部工具源

ModernChat 支持把管理员配置的 MCP server（Streamable HTTP，JSON-RPC 2.0）作为 Agent 的外部工具源。启动时对每个 server 做 `initialize` + `tools/list`，把工具注册为模型可见的 `mcp_<server>_<tool>`；发现失败只跳过该 server，不阻塞主服务。

**配置**（单个 server ≤ 30 行 JSON）：

```bash
MCP_SERVERS='{"servers":[
  {"name":"weather","url":"https://mcp.example.com/mcp","token":"<optional>",
   "allowedHosts":["mcp.example.com"],"timeoutSeconds":15}
]}'
```

- `name`：`[a-z0-9_-]{1,32}`，全局唯一；用于工具名前缀。
- `url`：`http(s)` 完整端点；**host 必须命中 `allowedHosts`**（支持 `*.example.com`），首跳与每一跳重定向都会复检；`allowPrivate=true` 才允许私网地址（默认关闭）。
- `token`：可选 Bearer；只存服务端配置，不进入日志。
- `risk`：默认 `external`，仅允许 `external`/`write`——MCP 工具一律走人类审批，不因 server 声明只读而自动执行。
- `timeoutSeconds`：默认 15，上限 120。

**安全边界**
- MCP 请求复用 `plugin.SafeRequestFull`：拨号级 SSRF、DNS rebinding 防护、重定向逐跳白名单、响应体 4MB 上限。
- 工具参数与结果都按不可信数据处理；工具结果只回填模型，不拼 HTML。
- MCP server 不可用 / 超时 / 协议错误只影响该工具调用，Agent 会把错误作为工具结果继续回复；不会让聊天不可用。

**排障**
- 启动日志 `MCP tools discovered` 给出 server/工具数；失败日志含 server 名与错误。
- 常见失败：`allowedHosts` 不匹配、TLS/DNS、MCP 版本不兼容、`tools/call` 返回 `isError`。
- 修改 `MCP_SERVERS` 后需重启主服务（工具在启动时发现）。

ModernChat 支持把管理员配置的 MCP server（Streamable HTTP，JSON-RPC 2.0）作为 Agent 的外部工具源。启动时对每个 server 做 `initialize` + `tools/list`，把工具注册为模型可见的 `mcp_<server>_<tool>`；发现失败只跳过该 server，不阻塞主服务。

**配置**（单个 server ≤ 30 行 JSON）：

```bash
MCP_SERVERS='{"servers":[
  {"name":"weather","url":"https://mcp.example.com/mcp","token":"<optional>",
   "allowedHosts":["mcp.example.com"],"timeoutSeconds":15}
]}'
```

- `name`：`[a-z0-9_-]{1,32}`，全局唯一；用于工具名前缀。
- `url`：`http(s)` 完整端点；**host 必须命中 `allowedHosts`**（支持 `*.example.com`），首跳与每一跳重定向都会复检；`allowPrivate=true` 才允许私网地址（默认关闭）。
- `token`：可选 Bearer；只存服务端配置，不进入日志。
- `risk`：默认 `external`，仅允许 `external`/`write`——MCP 工具一律走人类审批，不因 server 声明只读而自动执行。
- `timeoutSeconds`：默认 15，上限 120。

**安全边界**
- MCP 请求复用 `plugin.SafeRequestFull`：拨号级 SSRF、DNS rebinding 防护、重定向逐跳白名单、响应体 4MB 上限。
- 工具参数与结果都按不可信数据处理；工具结果只回填模型，不拼 HTML。
- MCP server 不可用 / 超时 / 协议错误只影响该工具调用，Agent 会把错误作为工具结果继续回复；不会让聊天不可用。

**排障**
- 启动日志 `MCP tools discovered` 给出 server/工具数；失败日志含 server 名与错误。
- 常见失败：`allowedHosts` 不匹配、TLS/DNS、MCP 版本不兼容、`tools/call` 返回 `isError`。
- 修改 `MCP_SERVERS` 后需重启主服务（工具在启动时发现）。
