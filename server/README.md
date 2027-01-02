# ModernChat Server

Go 后端（Gin + GORM + MySQL + gorilla/websocket）。接口契约见 [docs/backend/后端需求规格.md](../docs/backend/后端需求规格.md)。

## 依赖

- Go：以 `go.mod` 的 `go` 指令为准（当前依赖链要求 1.26+）
- MySQL 8.0（utf8mb4）

> 生产环境必须设置 `JWT_SECRET`（`GIN_MODE=release` 时缺省会拒绝启动）与 `FRONTEND_URL`（WS Origin 白名单 + 找回密码链接）。

## 十分钟跑起来

```bash
# 1. 启动 MySQL（Docker 示例）
docker run -d --name modernchat-mysql \
  -e MYSQL_ROOT_PASSWORD=root -e MYSQL_DATABASE=modernchat \
  -p 3306:3306 mysql:8.0

# 2. 配置
cd server
cp .env.example .env       # 默认 DSN 即对应上面的 Docker MySQL

# 3. 运行（开发：AutoMigrate 自动建表）
go run ./cmd/server        # 监听 :8080

# 4. 验证
curl http://localhost:8080/api/health    # {"status":"ok"}
curl http://localhost:8080/api/version   # {"version":"dev","commit":"unknown",...}
```

前端联调：`cd web && npm run dev`（Vite 已代理 `/api` 与 `/ws` 到 `:8080`）。
第一个注册的账号自动成为站长，可访问前端 `/admin`（用户管理 / 插件全局下架）。

## 配置

全部环境变量见 [`.env.example`](.env.example)，关键项：

| 键 | 说明 |
|---|---|
| `JWT_SECRET` | ≥32 字节；release 模式缺省即拒绝启动；**更换会导致 secretbox 加密的 SMTP / SES / Redis / 对象存储凭据无法解密** |
| `FRONTEND_URL` | 前端来源，逗号分隔；用于 WS Origin 白名单、CORS 与找回密码链接 |
| `MIN_CLIENT_VERSION` | 最低客户端版本（如 `0.2.0`）；`GET /api/client/version` 据此提示升级，留空不限制 |
| `MIGRATE` | `true` 走 `migrations/` 版本化 SQL（生产，`ExpectedVersion=52`）；`false` 用 AutoMigrate（开发） |
| `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` / `DB_CONN_MAX_LIFETIME_MINUTES` | DB 连接池（默认 200 / 50 / 60min）；多实例之和须 ≤ MySQL `max_connections` 预算 |
| `PLUGIN_MAX_SIZE` | 插件文件上限，默认 1MB |
| `LOG_DIR` | 日志目录，默认 `logs`（相对运行目录）；留空则只输出 stdout |
| `LOG_RETAIN_DAYS` | 日志保留天数，默认 **15**；超期文件自动删除 |
| `REDIS_ADDR` / `REDIS_PASSWORD` / `REDIS_DB` | 可选。配置后限流走 Redis 共享配额（支持多实例），且封禁/单设备下线/退出所有设备经 Redis Pub/Sub 即时广播到全部实例（`mc:ws:kick`）；**连接失败自动降级为内存限流 + 单实例踢线并打 WARN 日志**，不影响启动。消息 outbox 广播仍在单实例完成（见 ADR-0001） |
| `SMTP_*` / `MAIL_PROVIDER` | 邮件三通道：`smtp`（默认，端口 `465` 隐式 TLS、`587` STARTTLS；QQ/163 用授权码且 `SMTP_FROM` 须与 `SMTP_USER` 一致）、`api`（`MAIL_API_URL/MAIL_API_KEY`）、`ses`（腾讯云 SDK，`MAIL_SES_SECRET_ID/SECRET_KEY/REGION/TEMPLATE_ID/RESET_TEMPLATE_ID`；**香港服务器 `REGION` 填 `ap-hongkong`**，验证码与重置密码各用一个模板，变量分别为 `code` / `token`）。留空时找回密码链接打印到日志 |
| `DATA_DIR` | 上传文件目录（默认 `data`），图片 / 语音 / 视频 / 群文件落 `DATA_DIR/uploads/年/月/` |
| `TRUSTED_PROXIES` | 可信反代网段（默认 `127.0.0.1,::1`）；显式空串 = 不信任任何代理 |
| `METRICS_TOKEN` | 非空时 `/api/metrics` 需 Bearer |
| `BACKUP_DIR` / `BACKUP_INTERVAL_HOURS` / `BACKUP_RETAIN` / `MYSQLDUMP_PATH` | 数据库备份目录 / 自动间隔（0=关闭）/ 保留份数 / mysqldump 路径 |
| `VAPID_PUBLIC_KEY` / `VAPID_PRIVATE_KEY` / `VAPID_SUBJECT` | Web Push（可选），两项密钥都配置才启用 |
| `WEB_UPDATE` / `RELEASE_API_URL` / `RELEASE_DL_URL` | 站长后台在线更新开关与 GitHub Release 更新源（install.sh 写入）；两者都空时按 `RELEASE_REPO_GITHUB`（或默认官方仓库）派生；更新通道（稳定版 / 尝鲜版预发行版）落盘 `DATA_DIR/logs/update-channel` |
| `RELEASE_REPO_GITHUB` / `GITHUB_TOKEN` | Release 托管仓库（owner/repo）与 GitHub API 令牌（可选，防匿名 60 次/小时限流）；详见 `server/.env.example` |
| `SSO_SITE_URL` / `SSO_APP_BASE` / `SSO_HUB_URL` / `SSO_CLIENT_ID` / `SSO_CLIENT_SECRET` | 统一登录（聚合登录中心）；全部配置才启用，见 `api/auth/sso.go` |
| `AI_BASE_URL` / `AI_API_KEY` / `AI_MODEL` / `AI_TIMEOUT_SECONDS` / `AI_ALLOW_PRIVATE` | OpenAI 兼容 AI 网关（三项非空才启用），供 `/api/ai/chat` 与 Agent 运行时使用；非流式/流式超时共用同一配置 |
| `AGENTD_ADDR` / `AGENTD_TOKEN` / `AGENTD_TIMEOUT_SECONDS` | Agent WASM 工具沙箱独立进程（`cmd/agentd`）；未配置时 `sandbox_echo` 不可用，内置工具不受影响 |
| `MCP_SERVERS` | MCP 外部工具源 JSON（≤64KB，每个 server 必须带 `allowedHosts`）；启动时发现工具，修改后需重启 |
| `SITE_URL` / `E2EE_MASTER_KEY` / `E2EE_MASTER_KEY_PREVIOUS` | 邮件模板 `{{siteUrl}}` 占位符（缺省回退 `FRONTEND_URL` 第一项）；E2EE 托管密钥主密钥（缺省由 `JWT_SECRET` 派生）与轮换旧主密钥环 |
| `STUN_SERVER` / `TURN_SERVER` / `TURN_USER` / `TURN_PASS` | 语音 / 视频通话 STUN 与静态 TURN 中继（可选，后台配置优先）；TURN 凭据只经登录后的 `/api/call/config` 下发 |
| `VOICE_GW_URL` / `VOICE_GW_SECRET` / `SFU_URL` | 语音凭据网关（签发临时 TURN 凭据）与视频 SFU 地址（`wss://...`，与 SFU 共用 `JWT_SECRET` 签名）；均可被后台「语音 / 视频通话配置」覆盖 |

## 日志

- **双通道**：同时写 stdout（容器/服务管理器）与 `logs/app-YYYYMMDD.log`（按天自动切换，追加写入）。
- **自动清理**：启动时清理一次，之后每小时检查；只删除本目录内 `app-*.log` 且日期超过 `LOG_RETAIN_DAYS`（默认 15 天）的文件，不会误删其他内容。
- **级别约定**：
  - `info`：业务动作（注册、登录成功、好友关系变更、会话创建/加入/退出/转让、插件安装/升级/启停/卸载、消息撤回）
  - `warn`：安全与异常信号（登录失败、封禁、限流命中、WS Origin 拒绝、WS 鉴权失败、Redis 降级、慢请求 >500ms、4xx 请求）
  - `error`：服务端故障（5xx 请求、数据库写失败）
  - `debug`：消息落库元数据（conv/msg/sender/字数）
- **隐私边界**：不记录密码、令牌、消息正文；登录失败只记用户名与 IP。
- 排查示例：

```bash
# 看某个用户当天做了什么
grep '"uid":42' logs/app-$(date +%Y%m%d).log | jq -r '.msg + " " + (.path // "")'

# 看限流/安全事件
grep -E '"level":"WARN"' logs/app-*.log | jq -r 'select(.msg=="rate limited") | .key'
```

启动时会读取同目录的 `.env`（已被 gitignore）；同名环境变量优先于 `.env`。
启动日志会明确输出当前限流后端：`rate limiting backed by redis` 或 `redis unavailable, falling back to in-memory limiter`。

## 生产部署

1. 环境变量：`JWT_SECRET`、`DB_DSN`、`GIN_MODE=release`、`MIGRATE=true`、`FRONTEND_URL`
2. 建表：`MIGRATE=true` 启动时自动执行 `migrations/`（也可用 golang-migrate CLI 手动执行）
3. 构建：`go build -o modernchat-server ./cmd/server`（版本注入见下）
4. Nginx：参考 `../deploy/nginx.conf.example`（`/api` 反代 + `/ws` 升级）
5. 停机：`SIGTERM` 后 10s 内排空连接

### 版本注入与升级

构建时注入版本，便于核对升级是否生效：

```bash
go build -trimpath \
  -ldflags "-X github.com/modern-day-team/modern-chat-new/server/internal/version.Version=$(git describe --tags --always) \
            -X github.com/modern-day-team/modern-chat-new/server/internal/version.Commit=$(git rev-parse --short HEAD) \
            -X github.com/modern-day-team/modern-chat-new/server/internal/version.BuildTime=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -o modernchat-server ./cmd/server
```

日常升级不用手敲：仓库根目录执行 `../scripts/update.sh`（拉远端仓库 → 构建前后端 → 重启，详见根 README）。

## 测试

```bash
go test ./...                          # 单元测试（manifest/SSRF/限流/校验/帧工具/agent/mcp 等）
go test -tags integration ./tests/integration/ -count=1   # 集成测试：需要本机 MySQL（读 DB_DSN，默认本地 3306）
go vet ./... && gofmt -l .             # 静态检查
```

集成测试覆盖：注册（首注册者=站长）→ 好友申请/同意 → 单聊幂等 → WS 收发 → `clientMsgId` 重发幂等 → 已读回执 → 撤回 → 未读数 → 群聊/加入/成员 → 封禁踢线 → 插件上传/同名升级/代码下发/SSRF 拒绝/全局下架；以及 outbox 死信/重放、E2EE 零明文断言、Agent 运行/审批/审计链等近期链路。

> **集成测试无可用 MySQL 时默认直接失败**（已设 `DB_DSN` / `CI` 时连不上也失败）；只有显式 `MC_ALLOW_DB_SKIP=true` 才 `t.Skip`，不要靠它伪造绿色。用 `scripts/coverage.sh` 做单测 + 集成合并统计，脚本会自动检测并告警 SKIP。

### 覆盖率（单测 + 集成合并）

```bash
# Linux / macOS / Git Bash（在 server/ 目录）
DB_DSN='root:密码@tcp(127.0.0.1:3306)/modernchat_test?charset=utf8mb4&parseTime=True&loc=Local' ../scripts/coverage.sh

# HTML 报告
go tool cover -html=cover.out -o coverage.html
```

要点：
- 集成测试库需提前创建：`CREATE DATABASE modernchat_test CHARACTER SET utf8mb4;`
- 覆盖率必须用 `-coverpkg=./internal/...` 指定被统计的包，否则 `go test ./...` 只报"各包自己单测"的数字（store/handler 会假性显示 0%）
- 覆盖率基线以 `scripts/coverage.sh` 实际输出为准（当前不写死百分比；集成测试依赖本机 MySQL，缺少数据库时统计会明显偏低）
- 覆盖较薄弱的是 handler（主要靠集成测试覆盖）与 logx（日志轮转，依赖文件系统）

## 结构

```
cmd/server/main.go        入口：config → db → hub → router → 优雅停机
cmd/agentd/main.go        Agent WASM 工具沙箱独立进程（HTTP + AGENTD_TOKEN）
cmd/wsbench/main.go       单机万连接 WS 基线工具
internal/config           环境变量解析
internal/version          构建版本（ldflags 注入）
internal/model            GORM 模型 + 响应视图（ConversationView / PluginView 等）
internal/store            数据访问（user/friend/conversation/message/moderation/plugin/setting/push/e2ee/agent/outbox…）
                          + migrations 执行器（RunMigrations）+ secretbox（AES-GCM）+ Redis
internal/api/<domain>     HTTP 传输层，按域拆包：
                          auth / admin / chat / plugin / upload / site / user / migrate
                          —— 领域边界见 internal/README.md
internal/httpx            共享 HTTP 工具（fail/bind/parse/validate/notifier）
internal/middleware       logger / jwt / ban / admin / limiter / maintenance / guard / cors
internal/ws               hub(64 分片) / serve(握手+读写 pump，上行 64KB) / dispatch / presence / outbox / agent / call（一对一、群语音、通话记录、连接明细）
internal/sfutoken         SFU 短期房间令牌签发（绑定 callId 与用户，HMAC，密钥取自 JWT_SECRET）
internal/voicegw          语音凭据网关客户端（签发临时 TURN 凭据）
internal/agentd           独立进程客户端（WASM 工具执行）
internal/agenttool        Agent 工具注册表与 OpenAI tool_calls 解析
internal/mcp              MCP Streamable HTTP 客户端（tools/list / tools/call）
internal/cluster          Redis Pub/Sub 跨实例总线（踢线 / presence）
internal/bounded          有界异步队列（服务端插件事件与定时任务出站）
internal/plugin           用户插件 manifest/转译 + URL 拉取（SSRF：逐跳公网 IP 校验）
internal/serverplugin     服务端插件运行时（JSON manifest / WASM）
internal/service          mailer / storage（本地+S3）/ push / backup / updater
internal/logx metrics     日志轮转 / Prometheus 指标
internal/router           全部路由与中间件装配
migrations/               版本化 SQL（0001_init … 0052_call_quota_video，ExpectedVersion=52）
tests/integration/        集成测试（//go:build integration）
Dockerfile                多阶段构建（含 migrations；支持 BUILDPLATFORM 交叉编译多架构）
```

## 与前端的契约

- JSON 字段一律 camelCase；时间 ISO8601 UTC
- REST 请求/响应形状：`docs/backend/后端需求规格.md` §3.2（与 `web/src/api/` 接口层逐项对齐，barrel `@/api`）
- WS 帧：`web/src/types/proto.ts` 的 `ClientFrame` / `ServerFrame`（与 `contracts/ws-frames.json` 金样本同步）
- 错误统一 `{"error": "<中文消息>"}`，401 会触发前端跳转登录
- 插件上传/URL 安装命中同名时返回 `X-Plugin-Updated: true`（升级覆盖）
