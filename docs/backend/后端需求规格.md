# ModernChat 后端需求规格（server/）

> 本文档是 `docs/architecture/设计文档.md` 的实施规格，二者冲突时**以本文档为准**（字段命名已与已实现的前端对齐）。
>
> **状态：已实施完成（2026-10-24）**。前后端均按本契约实现，集成测试在真实 MySQL 上跑通全链路（注册→好友→单聊→WS 收发→幂等→已读→撤回→未读→群聊→封禁踢线→插件安装/升级/SSRF/全局下架）。
> 验证命令：`cd server && go test ./... && go test -tags integration ./tests/integration/ -count=1`；前端 `cd web && npm run type-check && npx oxlint . && npx eslint . && npm test && npm run build`。

---

## 1. 目标功能

单实例 Go 服务，模块清单：

| 模块 | 内容 |
|---|---|
| 认证 | 注册 / 登录 / 找回密码 / 重置密码；JWT（含 `sid` 会话 ID）+ `token_version` 主动失效；封禁强制下线；**两步验证 2FA**（TOTP / 邮箱码 / 恢复码，全部登录路径统一校验）；**扫码登录**；**SSO 聚合登录**；**登录会话管理** |
| 用户 | 当前用户资料、改昵称 / 邮箱、自定义头像、用户搜索 |
| 好友 | 搜索申请 / 同意 / 拒绝 / 删除；收到申请列表；拉黑与举报 |
| 会话 | 单聊（幂等复用）/ 群聊（建 / 搜 / 加 / 退）、群管理（改群名 / 管理员 / 禁言 / 转让 / 公告 / 群文件 / 邀请链接）、会话列表（最后消息 + 未读） |
| 消息 | 历史游标分页、发送（WS）、撤回（默认 2 分钟，后台可配 0–60）、5 分钟内编辑（仅文本）、已读回执、"正在输入"、在线状态、消息内容搜索（FULLTEXT ngram）、合并转发卡片、表情回应 |
| 可靠分发 | `message_outbox` 同事务写入、`SKIP LOCKED` 后台消费、指数退避、租约 2 分钟、死信列表与重放；单实例拓扑见 ADR-0001 |
| 实时 | WebSocket 管道（心跳、重连容错、outbox fan-out、presence）、Agent 流式帧 |
| 通话 | 一对一**语音 / 视频通话**与**群聊语音通话**（mesh，每会话一路、上限 32 人）：WS `call.*` 信令中继、STUN / TURN（语音网关签发临时凭据或静态 TURN）与 SFU 房间令牌（`internal/sfutoken`，绑定 `callId` / 用户）、语音 ↔ 视频切换、屏幕共享状态、连接明细上报、通话记录消息（`msgType=call`，可点击再次发起）、语音 / 视频分维度月度时长配额（`call_quota`，管理端可按用户调整）与后台「通话管理」（连接明细、逐条 / 批量断开） |
| 端到端加密 | 会话级 E2EE（`enc2.` 信封 + 历史密钥版本，兼容 `enc1.`）：文字/卡片正文加密，媒体/文件消息（image/audio/sticker/video/file）为明文 URL 直发不参与加密；托管会话密钥、开关（关闭限群主/管理员）与 GC 保护集 |
| Agent / AI | Agent 管理与会话绑定、OpenAI 兼容 SSE 流式运行、审计哈希链与校验、工具注册表与审批、WASM 沙箱 `agentd`、MCP 外部工具源、跨会话定时任务、端侧 Agent（E2EE 会话，浏览器执行） |
| 插件 | 用户插件：上传 / URL 安装（SSRF 防护）、启停 / 卸载、代码下发、全局下架、SDK v5 宿主 API；服务端插件：JSON manifest / WASM，提供页面 / 动态 API / 事件 / 定时任务与宿主能力 |
| 站长 | 用户分页列表、封禁 / 解封 / 重置密码 / 角色 / 会话，插件上下架，公告 / 审计 / 邀请码 / 系统设置 / 备份 / 对象存储 / 在线更新 / 死信重放 / 站长转让 |
| 运维 | 健康检查 `/api/health`、存活/就绪探针 `/api/livez` `/api/readyz`、版本 `/api/version`、Prometheus `/api/metrics`、结构化日志、多级限流（内存或 Redis 共享配额）、跨实例踢线 Pub/Sub、一键升级脚本 |

**接口类型**：REST（JSON，前缀 `/api`）+ WebSocket（`/ws`）。文件存储可选本地磁盘或 S3 兼容对象存储（图片 / 语音 / 视频 / 群文件 / 头像）；头像由前端裁成 256px + 64px 两张 data URL 提交，服务端转存到当前 Storage 并在 DB 只留 URL，未上传时按 id 取色生成。无强制第三方服务依赖（邮件通道 SMTP / API / 腾讯云 SES 三选一，Redis 可选）。

## 2. 技术栈与版本

| 项 | 要求 |
|---|---|
| Go | **1.26+**（`go.mod` 为 `go 1.26.0`，依赖链要求） |
| HTTP | `github.com/gin-gonic/gin` v1.10+ |
| WS | `github.com/gorilla/websocket` v1.5+ |
| ORM | `gorm.io/gorm` v1.25+ + `gorm.io/driver/mysql` v1.5+ |
| JWT | `github.com/golang-jwt/jwt/v5` v5.2+，HS256 |
| 密码 | `internal/passhash`：新口令 Argon2id（19 MiB / 2 轮 / 1 线程，PHC 字符串存 `password_hash VARCHAR(255)`）；历史 bcrypt 兼容校验，登录成功时在线升级 |
| 限流 | `golang.org/x/time/rate`（内存令牌桶）；配置 `REDIS_ADDR` 后可选 Redis 共享配额 |
| 迁移 | 开发 AutoMigrate；生产 `github.com/golang-migrate/migrate/v4` |
| DB | MySQL 8.0.x，utf8mb4 / InnoDB，时间列 `DATETIME(3)` |

**可自行选型**（按此偏好即可，无强制）：日志用标准库 `log/slog`（JSON 到 stdout）；配置读取用 `os.Getenv` 或轻量 env 库；测试断言用 `stretchr/testify`。**不要**引入框架级全家桶（go-zero、kratos 等）与 ORM 之外的数据库访问层。

## 3. 接口约定

全局约定：
- JSON 字段一律 **camelCase**（与前端 `proto.ts` 对齐）；时间 ISO8601 UTC（`2026-10-24T08:30:00.123Z`）
- 错误响应统一 `{"error": "中文消息"}`（见 §5）；成功即返回业务体，不包 `{code,data}` 壳
- 除 auth/register、auth/login、auth/forgot、auth/reset、health 外均需 `Authorization: Bearer <JWT>`

### 3.1 实体形状（与 `web/src/types/proto.ts` 一致）

```
User            { id, username, nickname, avatarColor, avatar?, avatarThumb?, email?, role:"user"|"admin",
                  bannedUntil?, banReason? }            // email/banned 仅返回本人或 admin
User 摘要        { id, username, nickname, avatarColor, avatarThumb?, avatar? }
                  // avatarThumb = 64×64 列表缩略图；老数据为空时前端回退到 avatar
Conversation    { id, type:1|2|3, name(群名,单聊 null), avatar?, peer(单聊对方摘要,群聊 null),
                  ownerId, memberCount, lastMessageId, lastMessageAt, lastMessagePreview,
                  lastMessageType, lastReadMessageId, unreadCount, pinned, muted, archived?,
                  muteAll?, mentionUnread, announcement, announcementAt, announcementBy }
                  // type=3 为系统公告会话，不在会话列表展示
                  // lastMessageType：最后一条消息的类型，媒体与撤回由前端换占位文案
                  // （image/audio/sticker/video 显示对应占位；撤回为 "recalled" 且 preview 为空串）
ConversationMember { userId, role:"owner"|"admin"|"member", mutedUntil?, joinedAt, user:User摘要 }
Message         { id, conversationId, senderId, senderKind?:"user"|"agent", senderAgentId?,
                  senderAgentName?, senderAgentAvatarColor?, clientMsgId, msgType, content, isRecalled, recalledAt, editedAt,
                  replyToId?, replyTo?, mentions?, forwarded?, reactions?, adminDeletedAt?, createdAt }
                // senderKind 缺省 user；agent 消息 senderId=0，昵称/头像色为发送时快照
                // recalledAt：服务端撤回时间（RFC3339），WS 的 recall 广播帧也带同名字段；
                // 客户端据此把撤回提示显示 3 分钟后移除，跨刷新/跨设备一致。
                // editedAt：编辑时间（RFC3339），NULL 表示从未编辑；WS 的 message_update 广播帧带同名字段。
FriendItem      { id(关系记录id), friend:User摘要, status:0|1|2, createdAt }
FriendRequestItem { id(申请记录id), from:User摘要, createdAt }
Plugin          { id, name, version, description, permissions:string[], allowedHosts:string[],
                  enabled, globalDisabled, installedBy, createdAt }
Agent           { id, ownerId, name, avatarColor, model, systemPrompt?, enabled,
                  ratePerMin, dailyLimit, maxTokens, createdAt }
AgentBrief      { id, ownerId, name, avatarColor, enabled }   // 会话内可见；不含提示词与配额
AgentRun        { id, convId, agentId, userId, triggerMessageId,
                  status:"running"|"done"|"failed"|"canceled"|"timeout",
                  lastSeq, error?, messageId?, startedAt, endedAt? }
AgentRunEvent   { seq, kind:"delta"|"tool_call"|"approval"|"error", text?, payload?, createdAt }
AgentAudit      { id, runId, agentId, conversationId, actorId, action, risk, status,
                  prevHash, hash, inputHash, outputHash, detail, createdAt }
AgentApproval   { id, runId, agentId, conversationId, requesterId, tool, risk,
                  status:"pending"|"approved"|"rejected"|"timeout"|"canceled",
                  decidedBy?, createdAt, decidedAt?, expiresAt? }
AgentWorkflow   { id, ownerId, agentId, convId, name, prompt, intervalMinutes, enabled,
                  nextRunAt, lastRunAt?, lastError?, createdAt }
VersionInfo     { version, commit, buildTime }
SearchHit       { messageId, conversationId, convType, convName, senderId, senderNickname, msgType, content, createdAt }
AdminPluginRow  { name, version, installCount, enabledCount, globalDisabled, createdAt }  // 按 name 聚合
```

### 3.2 REST 明细

| 方法 路径 | 请求体 / Query | 成功响应 |
|---|---|---|
| POST `/api/auth/register` | `{username, password, nickname, inviteCode?, email?, emailCode?}` | `{token, user}`（首个注册者 role=admin）。受维护模式（503）、注册开关（403）、邀请码（400）、邮箱验证（400/409/422）约束；邀请码核销失败自动退还名额。开启邮箱验证时 `email`+`emailCode` 必填，验证码核销失败返回 422「验证码错误或已过期」 |
| POST `/api/auth/email-code` | `{email}` | `{ok:true, cooldownSeconds}`；未开启邮箱验证→400，邮箱已绑定→409，SMTP 不可用→503；同邮箱 60 秒冷却（冷却期内仍 200，返回剩余秒数） |
| POST `/api/auth/login` | `{username, password}` | `{token, user}` 并下发 `mc_auth` cookie；账号开启 2FA 时只返回 `{twofa:true, ticket, method}`（`method` 为 `app`/`email`），需继续 `POST /api/auth/2fa/verify` 换登录态 |
| POST `/api/auth/logout` | — | `{ok:true}`；**免鉴权**（维护模式可用），只清 `mc_auth` cookie；不吊销 JWT、不踢 WS |
| POST `/api/auth/forgot` | `{email}` | `{ok:true}`（无此邮箱也返回成功；开发期打印重置链接到日志） |
| POST `/api/auth/reset` | `{token, newPassword}` | `{ok:true}`；`token_version+1` 全端失效 |
| GET `/api/auth/sso/status` | — | `{enabled}`；**免鉴权**。统一登录（聚合登录中心）是否启用：`SSO_SITE_URL`/`SSO_HUB_URL`/`SSO_CLIENT_ID`/`SSO_CLIENT_SECRET` 都非空才为 `true`；未启用时下列 sso 接口一律 404 |
| GET `/api/auth/sso/start` | `?redirect=`（站内相对路径） | 302 → 聚合中心授权页；state 由 HMAC 签名 + 一次性 nonce（Cookie 双绑定）防登录 CSRF |
| GET `/api/auth/sso/callback` | 中心回跳 `?code&state` 或 `?error` | 校验 state → code 换 token → 取资料 → **优先按聚合中心 `sub` 绑定已有账号**（`users.sso_sub`；未绑定时回落用户名（需邮箱一致）/邮箱关联，并把 `sub` 回写绑定）→ 仍无匹配则建号 → 签一次性票据 → 302 回 `SSO_SITE_URL + SSO_APP_BASE + /sso/callback?ticket&redirect` |
| POST `/api/auth/sso/exchange` | `{ticket}` | `{token, user}`；账号开启 2FA 时返回 `{twofa:true, ticket, method}`，需继续 `/api/auth/2fa/verify`；**免鉴权**，票据一次性、5 分钟有效，用后即废 |
| POST `/api/auth/2fa/verify` | `{ticket, code}` | `{token, user}`；**免鉴权**。两步验证第二因子：6 位 = TOTP / 邮箱码（按开启方式），8 位十六进制 = 恢复码（单次有效）；每票据最多 5 次校验尝试；成功签发 JWT + mc_auth cookie |
| POST `/api/auth/2fa/email-code` | `{ticket}` | `{ok:true, cooldownSeconds}`；**免鉴权**，登录期向本人邮箱发码（60s 冷却）。只校验票据有效性，不消耗 verify 的 5 次尝试额度 |
| POST `/api/auth/qr/start` | — | `{token, expiresAt, bind}`；**免鉴权**。桌面端生成扫码会话（5 分钟有效），前端渲染成指向 `/app/qr/<token>` 的二维码；同时向发起方下发 `mc_qr_bind` cookie（浏览器路径），响应体的 `bind` 供 Tauri/原生端在 `status` body 回传 |
| POST `/api/auth/qr/status` | `{token, bind?}` | `{status:"pending"\|"confirmed"\|"expired", token?, user?, twofa?, ticket?, method?}`；**免鉴权**，桌面 2.5s 轮询（专用限流 60/min；POST 传 body 防票据进访问日志）。发起方绑定校验：`mc_qr_bind` cookie 或 body `bind` 至少一个与 `start` 签发的一致，否则 confirmed 也作废返回 expired。confirmed 时一次性下发桌面端 JWT（首个成功轮询取走，重试拿 expired）；账号开启 2FA 时不带 `token/user`，改回 `{status:"confirmed", twofa:true, ticket, method}`，需继续 `POST /api/auth/2fa/verify {ticket, code}`；确认人被封禁则作废返回 expired |
| POST `/api/auth/qr/confirm` | `{token}` | `{ok:true}`；**需手机端 JWT**（authed 组）。授权桌面登录；二维码无效/过期→400 |
| GET `/api/me` | — | `User`（含 email） |
| GET `/api/me/2fa` | — | `{enabled, method, email}`；本人两步验证状态 |
| POST `/api/me/2fa/totp/setup` | — | `{secret, otpauthUrl}`；生成 TOTP 密钥（未启用，enable 通过才落开关） |
| POST `/api/me/2fa/totp/enable` | `{code}` | `{ok:true, recoveryCodes[]}`；开启 app 方式 + 8 个恢复码（sha256 落库） |
| POST `/api/me/2fa/email/code` | — | `{ok:true, cooldownSeconds}`；purpose=twofa（60s 冷却，需 SMTP） |
| POST `/api/me/2fa/email/enable` | `{code}` | `{ok:true, recoveryCodes[]}`；开启 email 方式 |
| POST `/api/me/2fa/disable` | `{password}` | `{ok:true}`；密码再认证后关闭，密钥与恢复码清除 |
| PATCH `/api/me` | `{nickname?, email?, avatar?, avatarThumb?, emailCode?}`。**换绑邮箱必须带 `emailCode`**（发往新邮箱、核销通过才落库并置 `email_verified=true`；空串 `email` 表示解绑、不需要验证）；邮箱未变化时不改动验证状态；SMTP 未配置时换绑返回 400。avatar/avatarThumb 为 `data:image/(png\|jpeg\|webp);base64,…`（前端压至 256×256 / 64×64，服务端解码后转存到当前 Storage，DB 只留 URL）或本站上传地址（`Owns` 校验，防外链），空串清除；存量 data URL 继续兼容 | 更新后 `User` |
| POST `/api/me/email-code` | `{email}`（新邮箱） | `{ok:true, cooldownSeconds}`；与当前邮箱相同→400，被他人占用→409，SMTP 不可用→503；每用户 5 次/分，同邮箱 60 秒冷却 |
| POST `/api/me/logout-others` | — | `{ok:true}`；`token_version+1`，所有旧 JWT 失效；同时主动 `KickUser` 断开该账号全部已建 WS 连接（发送 `kicked` 帧），当前设备也需重新登录 |
| GET `/api/me/sessions` | — | `{sessions: Session[]}`；当前账号的登录会话列表（新→旧），空为 `[]`。`Session = {id, platform, clientType, appVersion, ip, createdAt, lastSeenAt, current}`；`platform` ∈ `web|desktop|mobile|tablet|other`，`current=true` 表示签发本次请求的会话；IP 只展示给本人 |
| DELETE `/api/me/sessions/:id` | 路径参数 = 会话 ID | `{ok:true}`；撤销该会话：JWT `sid` 加入失效名单（该 token 再请求 REST 返回 401、WS 握手被拒），并踢掉该 `sid` 对应的已建 WS 连接；不能撤销他人会话（404）；撤销当前会话等价于退出当前设备（客户端需自行清 token） |
| GET `/api/client/version` | `?platform=&clientType=&appVersion=`（均可选，≤32 字符） | `{version, minVersion, upgradeRequired, message?}`；**免鉴权**。各端启动时探测兼容性：`minVersion` 取自 `MIN_CLIENT_VERSION`（空=不限制），`appVersion` 低于它时 `upgradeRequired=true` 并给出中文提示；比较规则为点分数字逐段比较，非数字段按 0。该接口不写库、不限流 |
| GET `/api/call/config` | — | `{enabled, iceServers:[{urls,username?,credential?}], forceRelay, forceRelayUnavailable, forceRelayReason?, sfuUrl}`；需登录。STUN / TURN（后台配置优先，环境变量 `STUN_SERVER` / `TURN_*` / `VOICE_GW_*` 兜底；语音网关签发临时 TURN 凭据并按用户缓存至到期前 5 分钟，网关不可用时回落静态 TURN）与视频 SFU 地址（后台 `site.callSfuUrl` 优先，`SFU_URL` 兜底；留空表示不接入 SFU）。`site.callEnabled=false` 返回 403。强制中继拿不到 TURN 时 `forceRelay=false`、`forceRelayUnavailable=true` 并给出稳定原因码 `forceRelayReason`（`turn_not_configured` / `voicegw_config_incomplete` / `voicegw_unreachable` / `voicegw_timeout` / `voicegw_rejected` / `voicegw_server_error` / `voicegw_bad_response` / `voicegw_failed` / `turn_config_incomplete`；原始错误只写服务端日志） |
| GET `/api/call/quota` | — | `{exempt, limitSeconds, usedSeconds, remainingSeconds, unlimited, voice:{limitMinutes,usedSeconds,remainingSeconds,unlimited}, video:{limitMinutes,usedSeconds,remainingSeconds,unlimited}}`；需登录。当前用户本月语音 / 视频时长配额与已用（`call_quota` 按月统计）；管理员 / 站长与 `limit_minutes=-1` 用户豁免；站点配置为 0 表示该维度不限制（`unlimited=true`，`remainingSeconds=0`） |
| POST `/api/call/usage` | `{seconds>0, mediaType:"audio"\|"video"}` | `{ok:true}`；通话中上报已用秒数（单次上限 120，非法媒体类型按 `audio`），按媒体类型累加当月已用，供断线 / 强退时及时结算；挂断结算扣除已上报部分，避免重复计数 |
| GET `/api/users/search` | `?kw=`（≤50） | `User摘要[]`（不含 email，≤20 条） |
| GET `/api/friends` | — | `FriendItem[]`（已通过的好友；同意后双向记录按对方去重，每人一条） |
| GET `/api/friends/requests` | — | `FriendRequestItem[]`（status=0 且指向我） |
| POST `/api/friends/apply` | `{toUsername}` | `{ok:true}`；已有 0/1 关系→409 |
| POST `/api/friends/handle` | `{requestId, accept:boolean}` | `{ok:true}`；同意后双向各插 status=1 |
| DELETE `/api/friends/:friendId` | 路径参数 = **对方 user_id** | `{ok:true}`；双向删除 status=1 记录，单聊会话保留 |
| GET `/api/conversations` | — | `Conversation[]`（含 peer 拼装、未读数） |
| GET `/api/conversations/search` | `?kw=` | `Conversation[]`（type=2 群名模糊，≤20 条） |
| POST `/api/conversations/single` | `{toUserId}`（须为好友） | `Conversation`；先查双人 type=1 会话有则复用 |
| POST `/api/conversations/group` | `{name}` | `Conversation`（创建者 owner 自动入群） |
| GET `/api/conversations/:id/messages` | `?beforeId=&afterId=&limit=`（limit 默认 30，≤50；带 `afterId` 时升序增量补齐，limit≤200） | `{messages: Message[]（beforeId=降序 / afterId=升序）, hasMore: bool}` |
| DELETE `/api/conversations/:id/messages/:messageId` | — | `{ok:true}`；仅自己删除，写 `message_deletions`，对方仍可见 |
| GET `/api/conversations/:id/members` | — | `ConversationMember[]`（须为成员） |
| POST `/api/conversations/:id/members` | `{userIds:number[]}` | `{ok:true, added}`；批量拉人；只能邀请自己的好友，最多 50 人；整批超限→422（规范端点） |
| PUT `/api/conversations/:id/members/:userId` | — | `{ok:true}`；目标自己=入群（type=2；已在群→409）；他人=拉好友（规范端点） |
| DELETE `/api/conversations/:id/members/:userId` | — | `{ok:true}`；目标自己=退群（群主不可退→422）；他人=踢人（规范端点） |
| PATCH `/api/conversations/:id/members/:userId` | `{admin?:bool}` 或 `{minutes?:0-43200}` | 改角色（仅群主）/ 禁言（群主/管理员）；一次只能改一种（规范端点） |
| PUT `/api/conversations/:id/owner` | `{userId}`（须为成员） | `{ok:true}`；双方 role 互换（规范端点） |
| POST `/api/conversations/:id/invite-links` | `{expiresDays:0-30}` | `{token, path, expiresAt?}`；任意成员可生成，0=永久（规范端点） |
| DELETE `/api/conversations/:id/invite-links/:token` | — | `{ok:true}`；仅创建者或群主/管理员可撤销，只标记 revoked（规范端点） |
| POST `/api/conversations/:id/join` / `invite` / `invite-link` / `leave` / `kick` / `admin` / `mute` / `transfer` | 同旧契约 | 旧动作端点（deprecated，保留兼容） |
| GET `/api/invite/:token` | — | `{convId,name,avatar,memberCount}`；**免登录** |
| POST `/api/invite/:token/join` | — | `{ok:true, convId, alreadyMember?}` |
| DELETE `/api/conversations/:id` | — | `{ok:true}`；只删自己的收件箱行，不退出群、不删消息 |
| DELETE `/api/conversations/:id/messages` | `?upToId=`（可空=清到最新） | `{ok:true, clearedBeforeId}`；清空我的记录（消息本体保留；规范端点） |
| POST `/api/conversations/:id/clear` | `{upToId?}` | 旧动作端点（deprecated） |
| PUT `/api/conversations/:id/read-cursor` | `{upToId}` | `{ok:true}`；清未读与 `mention_unread`、写 last_read_message_id（规范端点） |
| GET `/api/conversations/:id/read-cursors` | — | `{cursors: {"<userId>": <lastReadMessageId>}}`；各成员当前已读游标（离线补齐「已读 / 已发送」，读 `user_conversations.last_read_message_id`）；需登录且为会话成员，非成员 403 |
| POST `/api/conversations/:id/read` | 同上 | 旧动作端点（deprecated） |
| PATCH `/api/conversations/:id/prefs` | `{pinned?:bool, muted?:bool, archived?:bool}`（至少一项） | `{ok:true, pinned, muted, archived}`；**个人设置**，只影响调用者自己的收件箱行；不传表示不改 |
| PUT `/api/conversations/:id/announcement` | `{content}`（≤500 字，空串=撤销） | `{ok:true}`；仅群主、仅 `type=2`；变更后向全员推 `conv_change` |
| GET `/api/conversations/:id/files` | — | `ConversationFile[]`（`{id,conversationId,uploaderId,uploaderName,name,url,size,createdAt}`，新→旧，≤100，空为 `[]`） |
| POST `/api/conversations/:id/files` | `{name(1-120), url, size}` | `ConversationFile`；`url` 必须属于本站存储 |
| DELETE `/api/files/:id` | — | `{ok:true}`；上传者本人或群主 |
| GET `/api/stickers` | — | `Sticker[]`（`{id,url,createdAt}`，空为 `[]`） |
| POST `/api/stickers` | `{url}` | `Sticker`；同一 URL 幂等；上限 200；URL 必须属于本站存储 |
| DELETE `/api/stickers/:id` | — | `{ok:true}`；只能删自己的 |
| PATCH `/api/conversations/:id` | `{name}` | `{ok:true}`（仅群主） |
| PUT `/api/conversations/:id/avatar` | `{avatar}`（空串=恢复默认） | `{ok:true}`；群主 / 管理员；URL 必须属于本站存储 |
| PUT `/api/conversations/:id/mute-all` | `{muted:boolean}` | `{ok:true}`；群主 / 管理员；全员禁言后群主与管理员仍可发言（规范端点） |
| POST `/api/conversations/:id/mute-all` | 同上 | 旧动作端点（deprecated） |
| POST `/api/upload/presign` | `{kind,name,size,contentType}` | 对象存储直传凭据；本地存储返回 `{supported:false}`。S3 兼容存储返回 `{supported:true,key,publicUrl,contentType,expiresIn,uploadUrl,postUrl?,postFields?,preferredMethod?}`。**新客户端必须优先用 `postUrl` + `postFields` 发 multipart POST**（policy 已签 `content-length-range=[1,类型上限]`，`file` 字段最后），`uploadUrl` 为无长度约束的 PUT 兼容字段，仅供旧客户端使用；签名失败时新字段缺失，前端回退 multipart 上传 |
| POST `/api/upload?kind=image\|audio\|sticker\|file\|video` | multipart `file`（图片 ≤8 MB / 语音 ≤5 MB / 表情 ≤2 MB / 群文件 ≤20 MB / **视频 ≤30 MB，均后台可配**） | `{kind, size, url}`；**按文件头判定真实类型**（伪装扩展名 → 400）；**流式处理**（multipart 分段直接交给存储层，文件不整块进内存）；每用户 10 次/分限流。**图片服务端统一转 WebP**：`kind=image\|sticker` 的静态 JPEG/PNG 在落盘前转为 WebP（最长边 1600、质量 82、保留 alpha）；GIF 动画跳过、像素超限拒绝转换、转换失败或变大保留原图，绝不阻断上传；兼容非 Web 来源（移动端/第三方客户端）。**每张图只存一份**：服务端不再生成缩略图，气泡与灯箱同源 |
| GET `/uploads/<年>/<月>/<文件名>` | — | 静态文件（始终挂载，兼容历史 URL）。**必须登录**：`Authorization: Bearer` 或同源 `mc_auth` cookie（`UploadAuth`）；未登录 401，封禁 403；目录列举 404；`Cache-Control: private, max-age=31536000, immutable`（文件名随机不可变，仅浏览器私有缓存，禁止代理共享）、`ETag`（mtime+size，条件请求 304）、`X-Content-Type-Options: nosniff`；标准库 `FileServer` 提供 Range/206 与 `If-Modified-Since`，支撑视频拖动播放与流式传输；gzip 排除该路径避免二次压缩。维护模式下非管理员不可访问。S3 模式的新文件由桶/CDN 提供，不经过此鉴权 |
| GET `/api/upload/meta?url=` | 本站存储的对象 URL（≤1024 字符） | `{size}`（字节）。须登录；仅接受 `Storage.Owns` 认可的对象存储地址，不接受任意 URL 或历史本地 `/uploads/`；对象键逐段校验并拒绝编码穿越、斜杠/反斜杠和隐藏段；服务端向对象存储查询元信息，不拉取正文，未配置可查询的存储或上游失败返回 400/502；每用户 120 次/10 秒限流。用于对象存储 CORS 不暴露 `Content-Length` 时判断视频自动加载上限 |
| GET `/api/favorites` | `?limit=1..200`（默认 100） | `FavoriteItem[]`（按收藏时间倒序）；**空时返回 `[]` 而非 `null`** |
| PUT `/api/messages/:messageId/favorite` | — | `{ok:true}`；须为该消息所在会话的成员；幂等（规范端点） |
| DELETE `/api/messages/:messageId/favorite` | — | `{ok:true}`（规范端点） |
| POST `/api/messages/:messageId/favorite` | — | 旧动作端点（deprecated，保留兼容） |
| GET `/api/search/messages` | `?kw=（1–50 字符）&convId=&limit=（1–100，默认 30）` | `SearchHit[]`（空为 `[]`）。`convId` 传了=会话内搜索（须为成员），省略=全局搜索（只搜本人已加入的会话）；**≥2 字符关键词走 FULLTEXT ngram 短语匹配**（迁移 `0022`，启动时幂等兜底建索引），单字符与索引异常回退 LIKE；已撤回、管理员删除、本人删除的消息不计入，按 id 倒序；单聊 `convName` 用对方昵称补全 |
| GET `/api/users/:id/block` | — | `{blocked:boolean}`；查询我是否拉黑了该用户 |
| POST `/api/users/:id/block` | — | `{ok:true}`；幂等；不能拉黑自己 |
| DELETE `/api/users/:id/block` | — | `{ok:true}` |
| POST `/api/messages/:messageId/report` | `{reason:1-200 字}` | `{ok:true, duplicate?:boolean}`；须为会话成员；已撤回→422 |
| POST `/api/messages/:messageId/admin-delete` | — | `{ok:true, duplicate?:boolean}`；站点管理员或该群群主 / 管理员；广播 `message_admin_deleted` |
| GET `/api/push/key` | — | `{enabled:boolean, key:string}`；未配置 VAPID 时 `enabled=false` |
| POST `/api/push/subscribe` | `{endpoint,p256dh,auth}` | `{ok:true}` |
| DELETE `/api/push/subscribe` | `?endpoint=` | `{ok:true}` |
| GET `/api/plugins` | — | `Plugin[]`（installedBy=me，按 createdAt 降序） |
| GET `/api/plugins/active` | — | `Plugin[]`（enabled=1 且 global_disabled=0） |
| GET `/api/plugins/:id/code` | — | `text/javascript` 源码（须本人已安装；global_disabled→403） |
| POST `/api/plugins/upload` | body = 插件文件字节流（`Content-Type: application/octet-stream`，≤1MB）；`?lang=ts\|js` 指定语言，缺省按源码特征判断 | `Plugin`（默认 enabled=false）；命中"本人同名"时为升级覆盖，响应头 `X-Plugin-Updated: true`；升级后权限 / `allowedHosts` 集合有变化时另带 `X-Plugin-Perms-Changed: true`（前端须重新确认）；安装 / 升级写入审计表（`plugin_install` / `plugin_update`） |
| POST `/api/plugins/from-url` | `{url}` | `Plugin`；服务端拉取前执行 §6 SSRF 检查；同名升级语义同上（含 `X-Plugin-Perms-Changed` 与审计） |
| PATCH `/api/plugins/:id` | `{enabled:boolean}` | 更新后 `Plugin` |
| DELETE `/api/plugins/:id` | — | `{ok:true}` |
| GET `/api/admin/stats` | — | `{users:{total,today,banned,admins}, conversations:{single,group}, messages:{total,today}, plugins:{installed,enabled,disabled}, online, uptimeSeconds, goVersion}` |
| GET `/api/admin/users` | `?page=&pageSize=&kw=&role=&status=`（`kw` 匹配用户名/昵称，`role`=user\|admin，`status`=active\|banned） | `{users: AdminUserRow[], total, page, pageSize}`；AdminUserRow = User + `createdAt` |
| GET `/api/admin/users/:id` | — | `{user: AdminUserRow, stats:{conversations,messages,plugins}, online}` |
| PATCH `/api/admin/users/:id` | `{nickname?, email?}`；昵称 1-20 字，邮箱可留空解绑，非空需合法且唯一 | `{user: AdminUserRow}`；规范资源端点；管理员可编辑普通用户资料，非站长不能编辑管理员 / 站长；改邮箱会清空已验证标记 |
| PUT `/api/admin/users/:id` | 同上 | 旧端点（deprecated，保留兼容） |
| PUT `/api/admin/users/:id/ban` | `{days:0-3650, reason?}`（0=永久） | `{ok:true}`；规范端点；tv+1 并向其全部连接推 `kicked` |
| DELETE `/api/admin/users/:id/ban` | — | `{ok:true}`；规范端点 |
| DELETE `/api/admin/users/:id/sessions` | — | `{ok:true, wasOnline}`；规范端点；仅断开连接，不封禁 |
| GET `/api/admin/users/:id/call-quota` | — | `{quota:{userId, period, siteLimitMinutes, limitMinutes, unlimited, usedSeconds, remainingSeconds, voice:{limitMinutes,unlimited,usedSeconds,remainingSeconds}, video:{limitMinutes,unlimited,usedSeconds,remainingSeconds}, remainingTotalSeconds, totalUnlimited}}`；查看用户本月通话时长与剩余 |
| PUT `/api/admin/users/:id/call-quota` | `{limitMinutes?: >=-1, reset?:bool}` | `{quota}`；`limitMinutes=0` 沿用站点默认、`-1` 不限、正整数为该用户月度语音分钟上限（仅语音维度）；`reset=true` 清零本月已用并保留上限；写审计 `set_call_quota` |
| GET `/api/admin/call/stats` | — | `{voice, video}`；当前语音 / 视频通话中人数 |
| GET `/api/admin/call/connections` | — | `{connections: CallConnectionView[]}`；当前全部通话连接明细（`callId/mediaType/group/convId/userId/userName/peerId/peerName/fromUser*/toUser*/protocol/port/candidateType/relayKind/connectedAt`），空为 `[]` |
| POST `/api/admin/call/drop` | `{scope:"all"\|"audio"\|"video", message?}` | `{ok:true, voice, video, operator}`；批量断开通话，被断开者收到 `call.ended{reason:"admin"}` 与含管理员留言的 `notice`；写审计 `drop_calls` |
| POST `/api/admin/call/drop-conn` | `{callId, userId, message?}` | `{ok:true, operator}`；断开单条连接（单聊整路结束、群聊仅移除该成员），不存在返回 404；写审计 `drop_call_conn` |
| POST `/api/admin/disconnect-all` | `{message?}` | `{ok:true, conns}`；断开全部在线连接（WS + 语音 + 视频），客户端收到 `disconnected` 后提示并自动重连、不退出登录；写审计 `disconnect_all` |
| POST `/api/admin/users/:id/password-resets` | — | `{newPassword}`（随机 12 位；tv+1 强制下线；规范端点） |
| POST `/api/admin/users/:id/kick` / `ban` / `unban` / `reset-password` | 同旧契约 | 旧动作端点（deprecated，保留兼容） |
| GET `/api/admin/plugins` | `?page=&pageSize=` | `{plugins: AdminPluginRow[], total, page, pageSize}`；**按 name 聚合**：`{name, version, installCount, enabledCount, globalDisabled, createdAt}` |
| PATCH `/api/admin/plugins/:name` | `{disabled:boolean}` | `{ok:true, affected}`；更新该 name 全部安装记录，立即对所有用户生效（规范端点） |
| DELETE `/api/admin/plugins/:name/installations` | `{userId?:0}` | `{ok:true, affected}`；**物理删除**该 name 的安装记录（`userId=0` 表示所有用户）；无记录返回 404（规范端点） |
| POST `/api/admin/plugins/global-disable` | `{name, disabled:boolean}` | 旧动作端点（deprecated，保留兼容） |
| POST `/api/admin/plugins/purge` | `{name, userId?:0}` | 旧动作端点（deprecated，保留兼容） |
| PUT `/api/admin/users/:id/role` | `{role:\"user\"\|\"admin\"}` | `{ok:true, changed}`；规范端点；**仅站长可调用**；降级最后一个管理员返回 403；角色变更即时生效（鉴权中间件每次查库） |
| POST `/api/admin/users/:id/role` | 同上 | 旧动作端点（deprecated，保留兼容） |
| POST `/api/admin/announcements` | `{content}`（1-1000 字） | `{ok:true, convId, messageId, recipients}`；规范端点；写入系统会话（`conversations.type=3`）并 WS 推送给全部用户 |
| POST `/api/admin/announce` | 同上 | 旧动作端点（deprecated，保留兼容） |
| GET `/api/admin/ownership-transfers` | — | `{incoming, outgoing, isOwner}`；规范端点 |
| POST `/api/admin/ownership-transfers` | `{toUserId}` | `{ok:true, transfer}`；仅站长，目标须为管理员（规范端点） |
| PATCH `/api/admin/ownership-transfers/:id` | `{status:"accepted"\|"rejected"\|"cancelled"}` | `{ok:true, transfer?}`；规范端点 |
| GET `/api/admin/ownership-transfers/staff` | — | `{staff}`；候选管理员（规范端点） |
| GET `/api/admin/ownership/pending` / POST `transfer` / `respond` / `cancel` / GET `staff` | 同旧契约 | 旧动作端点（deprecated，保留兼容） |
| GET `/api/admin/audits` | `?page=&pageSize=` | `{audits: AdminAudit[], total, page, pageSize}`；`AdminAudit = {id, adminId, action, targetType, targetId, targetName, detail, ip, createdAt}`，倒序 |
| GET `/api/site` | **免登录** | `{name, allowRegister, maintenanceMode, maintenanceMessage, requireInviteCode, requireEmail, requireEmailVerify, maxMessageLength, recallMinutes, maxGroupMembers, maxImageMB, maxAudioMB, maxFileMB, maxVideoMB, uploadRelayFallback, call:{enabled,configured}, e2eeEnabled, mediaDomains}`；`call.enabled` 由站长后台控制语音/视频通话开关（默认开），`call.configured` 表示是否已配置任一通话服务器（STUN / TURN / 语音网关，前端仅在 `enabled && configured` 时显示通话入口）；`mediaDomains` 为允许解析的外部媒体域名白名单（空数组表示不信任任何外部域名）。只含可公开字段（TURN 凭据、SFU 地址等绝不出现在此接口），维护模式下也保持可用（前端维护页靠它拿文案）。`requireEmail` = 注册是否必填邮箱（开关开启即 true，首账号也是）；`requireEmailVerify` = 是否还需要验证码（开关 && SMTP 可用 && 已有账号，首账号豁免）。两者都是**实际生效值**。响应带强 `ETag`；请求带匹配的 `If-None-Match` 时返回 `304` 且无响应体（配置未变时前端轮询不再传整份 JSON）；序列化结果做 2 秒上限缓存，且配置版本（`SettingStore.Revision`）变化时**立即失效**；构建失败返回 `500 {"error":"站点配置读取失败"}`，不会把错误体当配置下发 |
| GET `/api/admin/settings` | — | `{smtp:{provider,apiUrl,hasApiKey,sesSecretId,hasSesSecretKey,sesRegion,sesTemplateId,sesResetTemplateId,host,port,user,from,hasPass}, redis, storage, site:{name,allowRegister,maintenanceMode,maintenanceMessage,requireInviteCode,requireEmailVerify,callEnabled,callForceRelay,callStunServers,callQuotaMinutes,callVideoQuotaMinutes,callVoiceGwUrl,hasCallVoiceGwSecret,callTurnUrl,callTurnUser,hasCallTurnPass,callSfuUrl,e2eeEnabled,mediaDomains}, chat:{maxMessageLength,recallMinutes,maxGroupMembers,blockedWords}, upload:{maxImageMB,maxAudioMB,maxFileMB,maxVideoMB,maxStorageMB}, uploadRelayFallback, security:{loginMaxAttempts,loginLockMinutes}, smtpEnabled, redisEnabled, storageApplied, redisNeedsRestart}`；**密钥只给 hasXxx，永不回显**（`sesSecretId` 为公开标识，正常回显）；站点 / 聊天 / 上传 / 安全部分显示的是**当前真实生效值**（含默认值）；`callStunServers` 为逗号分隔字符串、`mediaDomains` 为换行分隔字符串（前端拆分展示） |
| PUT `/api/admin/settings` | `{smtp?, redis?, storage?, site?, chat?, upload?, security?, uploadRelayFallback?}`，其中 `smtp.provider` ∈ `smtp` / `api` / `ses`，ses 额外接受 `sesSecretId,sesSecretKey?,sesRegion,sesTemplateId,sesResetTemplateId`；`site` 的 `call*` / `e2eeEnabled` / `mediaDomains` 不传保持原值（指针字段，兼容旧前端整体 PUT） | `{ok:true, redisNeedsRestart, storageApplied}`；**存在性感知**：请求里没出现的分区不写库，旧值保留；`smtp`（邮件通道 / SES）与 `storage`（对象存储 / CDN）两个分区再做字段级判断——分区内没提交的字段同样不写库（如只渲染 SMTP 表单不会清空已配置的 SES 模板 ID 或 `storage.publicBase`）；显式提交空串仍会写入，可用于主动清空非敏感项；密钥字段留空 = 不修改；邮件通道（SMTP / API / SES）保存后热生效，Redis 需重启；站点 / 聊天 / 上传 / 安全**即时生效**；数值越界返回 400（不静默收敛）；`callSfuUrl` 须为 `ws://` / `wss://` 绝对地址；写审计 `save_settings`。`smtp.from` 为 SES 通道必填项 |
| GET `/api/admin/invites` | — | `InviteCode[]`（`{id,code,createdBy,creator,maxUses,uses,expiresAt,disabled,createdAt}`，新→旧） |
| POST `/api/admin/invites` | `{maxUses:1-1000, expiresDays:0-365, count:1-20}` | `InviteCode[]`；码为 crypto/rand 12 字节 hex（24 位） |
| PATCH `/api/admin/invites/:id` | `{disabled}` | `{ok:true}`；规范端点；停用 / 启用，不删除（保留审计线索） |
| POST `/api/admin/invites/:id/disable` | `{disabled}` | 旧动作端点（deprecated，保留兼容） |
| POST `/api/admin/settings/smtp/test` | `{to}` | `{ok:true}`；用当前通道（SES 通知模板 / API / SMTP）发测试邮件；失败返回 400「发送失败：<具体原因>」，原因是通道返回的原始错误（不回显凭证），同时落服务端日志；写审计 `test_smtp` |
| GET `/api/admin/storage/stats` | — | `{files,bytes,referenced,orphans,orphanBytes}`；仅本地存储 |
| DELETE `/api/admin/storage/orphans` | `?dryRun=true\|false` | `{ok:true,dryRun,deleted,freedBytes}`；删除未被消息 / 表情 / 群文件 / 头像引用的文件（规范端点） |
| POST `/api/admin/storage/gc` | `{dryRun?:boolean}` | 旧动作端点（deprecated，保留兼容） |
| GET `/api/admin/backups` | — | `{backups: BackupFile[], dir}`；`BackupFile = {name,size,createdAt}` |
| POST `/api/admin/backups` | — | `{ok:true,file}`；依赖 `mysqldump`（`MYSQLDUMP_PATH`） |
| GET `/api/admin/update/status` | — | `{available,busy,phase,log,error?,version,commit,channel,repo?,progress,auto,deploy,settings,github,boot}`；前端轮询；`channel` = 更新通道 `stable`（稳定版）/ `beta`（尝鲜版预发行版）；`repo` = Release 托管仓库；`progress` = 下载进度 `{percent,phase,bytes,total}`；`auto` = 自动更新运行态（见下方实体形状）；`log` = 当前任务日志窗口 `{start,end,total,more,lines}`（默认最后 30 行，分页加载更早前需先卸载已加载内容以省内存） |
| GET `/api/admin/update/check?channel=stable\|beta` | — | `{upToDate,local,remote,remoteTag,remoteMsg,remoteNotes?,channel,prerelease?,assets?}`；普通管理员可调用（只读诊断）；`channel` 省略或非法时按站长持久化的更新通道（`DATA_DIR/logs/update-channel`）比较；稳定版查 GitHub `/releases/latest`，尝鲜版在 Release 列表中取版本号最高者（预发行版优先于同主体正式版）；`remoteNotes` = Release 说明纯文本（服务端截断 8 KB）；`assets` = Release 资产清单 `[{name,size,url,sha256?}]` |
| POST `/api/admin/update-jobs` | `{channel?: "stable"\|"beta"}` | `{started:true}`；创建更新任务（规范端点）；**仅站长可调用**；仅 systemd 部署；`WEB_UPDATE=false` 时不可用；缺省用当前通道；写审计 `web_update` |
| POST `/api/admin/update/start` | 同上 | 旧动作端点（deprecated，保留兼容） |
| GET `/api/admin/update/log?before=&limit=` | — | 当前任务日志窗口 `{start,end,total,more,lines}`；默认最后 30 行，`before` 游标向前翻页，`limit` 默认 30、上限 100 |
| GET `/api/admin/update/jobs?limit=20` | — | `{jobs:[{id,trigger,mode,startedAt,endedAt?,result,fromSha?,toSha?,linesTotal,logFile}]}`；最近更新任务索引（新的在前），`limit` 默认 20、最多 50；`mode` 记录本次更新使用的通道（`stable` / `beta`）；进程自重启后加载索引时把遗留的 `restarting` 结算为 `success`，避免任务永远停在「重启中」 |
| GET `/api/admin/update/jobs/:id/log?before=&limit=` | — | 历史任务日志窗口 `{start,end,total,more,lines}`；任务不存在返回 404 |
| PUT `/api/admin/update/channel` | `{"channel":"stable"\|"beta"}` | `{channel}`；切换更新通道偏好并落盘到 `DATA_DIR/logs/update-channel`（规范端点）；仅站长；非法 400；切换后自动更新按新通道重新评估；审计 `web_update_channel` |
| PATCH `/api/admin/update-settings` | `{"channel":"stable"\|"beta"}`（兼容旧 `{"mode":"release"}` → `stable`） | `{channel}`；更新通道偏好的兼容端点（deprecated）；审计 `web_update_channel` |
| PUT `/api/admin/update/auto` | `{"password"}` | `{enabled:true}`；仅站长且须校验当前管理员登录密码（规范端点）；`WEB_UPDATE=false` 400；当前部署不可用 400；审计 `web_update_auto` |
| DELETE `/api/admin/update/auto` | — | `{enabled:false}`；仅站长；降低权限方向无需密码（规范端点） |
| POST `/api/admin/update/mode` / `auto/enable` / `auto/disable` | 同旧契约（`mode` 入参改为 `channel`） | 旧动作端点（deprecated，保留兼容） |
| GET `/api/admin/outbox/failed?limit=20` | 站长 / 管理员 | `MessageOutbox[]`：超过重试上限（10 次）被转入 `failed` 的死信投递事件，按 id 倒序，`limit` 默认 20、上限 200。字段 `{id,messageId,conversationId,clientMsgId,status,attempts,lastError,createdAt,updatedAt}`；不含 `recipients_json` / `plugin_payload`（避免泄露成员快照与插件数据） |
| POST `/api/admin/outbox/:id/replay` | 站长 / 管理员 | `{ok:true,replayed:true}`；仅 `failed` 行可重放：清零 attempts、清空 last_error、`next_attempt_at=now` 回到 `pending`，下一轮 worker 重新投递（至少一次语义，前端按 message id / clientMsgId 幂等）。非 failed 行或不存在返回 `{ok:false,replayed:false}`；写审计 `outbox_replay` |
| GET `/api/health` | 免鉴权 | `{"status":"ok"}`（Nginx/容器探活；等价于 `livez`，保留兼容） |
| GET `/api/livez` | 免鉴权 | `{"status":"ok"}`；**存活探针**，不访问数据库等任何外部依赖。数据库抖一下只应摘流，不应让编排器重启进程 |
| GET `/api/readyz` | 免鉴权 | 就绪探针。`200 {"status":"ok","checks":{...}}`；数据库 ping 失败 / outbox 积压逾期超过 5 分钟 / 积压查询失败时 `503 {"status":"unavailable","checks":{...},"error":"服务未就绪"}`。`checks.database` 取 `ok` / `unreachable` / `unconfigured`；`checks.outbox` 为 `{state,pending,oldestSeconds}`，`state` 取 `ok` / `lagging` / `unreadable`，未启用 outbox（同步分发环境）时该检查项整体省略；`pending` 统计 pending + processing，processing 行的逾期按租约到期时刻（`claimed_at` + 2 分钟）计。维护模式不影响本接口 |
| GET `/api/version` | 免鉴权 | `{version, commit, buildTime}`（编译期 ldflags 注入；`go run` 时为 `dev/unknown`） |
| GET `/api/metrics` | `METRICS_TOKEN` 非空时需 `Authorization: Bearer`；`GIN_MODE=release` 时 token 留空直接 401 | Prometheus 文本格式 |

#### 3.2.1 端到端加密（E2EE，默认开启 + 服务端托管会话密钥）
默认所有会话启用 E2EE（迁移 `0047_e2ee_escrow` 回填既有会话，新会话默认 `e2ee_enabled=1`；管理端全局开关 `e2ee.enabled` 默认开，显式设为 `false` 时全部会话按明文收发）。消息密文以 content 前缀 `enc1.` / `enc2.` 自描述（新消息默认 `enc2.` 携带 keyId，兼容 `enc1.`），**消息字段名零变更**；会话 E2EE 开关变化广播下行帧 `e2ee_state`，已同步金样本与两端副本。

服务端采用**方案 A 托管会话密钥**：已验证的会话成员调用 `GET /api/e2ee/conversations/:id/key` 直接拿回明文会话密钥 `key`（base64url 32B），换设备/重新登录/群成员变更均无需口令身份或成员间逐人封装；代价是服务端（管理员）凭托管密钥具备解密能力。旧的 X25519 身份密钥与逐成员封装接口（`/e2ee/identity*`、`/e2ee/conversations/:id/keys`）已标记废弃，仅保留用于旧数据兼容与历史解密；新客户端只需调用 `GET /api/e2ee/conversations/:id/key` 取托管 CK，确认 desktop/mobile 全部切换后可按版本策略移除。

| 接口 | 鉴权 | 说明 |
|---|---|---|
| PUT `/api/e2ee/identity` | 登录 | `{publicKey, backup}`：公钥为 base64url X25519（解码恰 32 字节），backup 为口令加密的私钥 blob（≤8KB） |
| GET `/api/e2ee/identity` | 登录 | `{backup, publicKey, registered}`：取自己的私钥备份与已注册公钥（跨设备恢复时校验备份解出的身份） |
| GET `/api/e2ee/identities?userIds=1,2` | 登录 | `{identities:{userId:publicKey}}`：批量取公钥（≤500），未注册的缺席 |
| GET `/api/e2ee/conversations/:id/key` | 会话成员 | `{enabled, key?, keyId?, keys?:[{keyId,key}], found, fromPublicKey?, wrappedKey?}`：`enabled` 时直接下发当前托管会话密钥 `key` 与版本 `keyId`（缺失则由服务端生成并封存，初始 keyId=1）；`keys` 列出当前+历史全部版本供解密旧 `enc1./enc2.` 密文；关闭后仍只读下发已有密钥；同时保留旧 `fromPublicKey/wrappedKey` 兼容字段 |
| POST `/api/e2ee/conversations/:id/rotate` | 群聊=群主/管理员；单聊=成员 | `{ok:true, keyId}`：轮换当前会话密钥（旧当前 CK 封存 `e2ee_conv_secret_versions`，新版本号取当前与历史最大 keyId + 1；新消息用 `enc2.` 携带新 keyId），广播 `e2ee_state` 让客户端重取密钥列表，写审计 `e2ee_rotate` |
| PUT `/api/e2ee/conversations/:id/keys` | 会话成员 | `{fromPublicKey, keys:[{toUserId,wrappedKey}]}`：分发会话密钥；`fromPublicKey` 必须等于调用者已注册公钥，逐个校验目标是本会话成员（≤500） |
| PUT `/api/e2ee/conversations/:id` | 开启=会话成员；关闭=单聊成员 / 群聊群主或管理员 | `{enabled}`：开关会话 E2EE；关闭不删密钥，历史密文仍可解；重新开启且会话尚无历史密文时同事务清空当前与历史版本密钥（keyId 从 1 重新开始）；开关均写审计并广播 `e2ee_state` |
| PUT `/api/e2ee/conversations/:id/protected-urls` | 会话成员 | `{urls:[]}`：上报加密会话引用的 `/uploads/` 地址（≤100），加入孤儿 GC 保护集 |

- **密文降级**：`content` 以 `enc1.` 或 `enc2.` 开头时，服务端跳过敏感词、chatcard 深校验、媒体 URL 归属校验；`mentions` 强制清空；长度按密文字节校验（≤48KB，仍受 64KB 帧上限）；会话列表对密文末条返回 `lastMessageType:"encrypted"`、`lastMessagePreview:""`（客户端展示「[加密消息]」）；消息搜索排除 `enc1.%`/`enc2.%`；孤儿 GC 跳过上报的受保护 URL。
- **密钥体系**：会话密钥 32B。方案 A 托管：`v2:base64url(nonce12 || AES-256-GCM(KEK, ck))` 封存于 `e2ee_conv_secrets`，`KEK = HKDF-SHA256(主密钥, salt=convId 4 字节大端, info="mc-escrow-ck-v2")`，AAD 为 `mc-escrow-ck-v2|<convId>`；无前缀旧封装按 `AES-256-GCM(主密钥, nonce12, aad="mc-escrow-ck|<convId>")` 兼容解封并在读取时惰性重封。主密钥取 `E2EE_MASTER_KEY`（缺省由 `JWT_SECRET` 派生），旧主密钥放 `E2EE_MASTER_KEY_PREVIOUS`（逗号/分号/空白分隔，可多把）；兼容旧路径：X25519 身份密钥（口令 `PBKDF2-SHA256(salt16,310000) → AES-256-GCM` 备份）、`ECDH→HKDF-SHA256(salt=convId,info=mc-e2ee-ck-wrap)→AES-GCM` 逐成员包装。消息加密统一为 `AES-256-GCM(CK, nonce12, aad="mc-e2ee|<convId>|<purpose>")`，purpose=`msg`/`edit`；信封支持 `enc1.` + base64url(`[ver=1][nonce12][ciphertext+tag]`) 与版本化 `enc2.` + base64url(`[ver=2][keyId4][nonce12][ciphertext+tag]`)（keyId 大端 4 字节；AAD 不变）；轮换时旧当前密钥封存 `e2ee_conv_secret_versions` 历史版本（新版本号按当前与历史最大 keyId + 1），`e2ee_conv_secrets.key_id` 记录当前版本。详见设计文档 §13.28。
- **客户端接入**：会话收发前先确认开关并取 `key`；发送用当前版本 CK 加密后把 `enc2.`（或兼容 `enc1.`）信封放进 `content`（仅文字/chatcard 等文本类；图片/语音/视频/文件消息正文是明文 URL，不加密直发），加密失败不得降级发明文；接收遇 `enc1.`/`enc2.` 按 keyId 选择对应版本密钥解密后再按 `msgType` 渲染，解密失败显示占位；加密内容中引用的 `/uploads/` 地址（如合并转发卡片内媒体）需上报 `protected-urls` 防 GC；`e2ee_state` 帧到达时就地更新开关并清理本地会话密钥缓存。
- **端侧 Agent（P4）**：E2EE 会话拒绝服务端 Agent；客户端本地解密/生成后，把 `{v:1,kind:"agent",agent,text}` 信封用同一密文格式（优先 `enc2.`，兼容 `enc1.`）加密，作为普通 `chat` 消息发送。服务端零明文字节，WS/REST 字段不变；代价是服务端无法审计/审批端侧 Agent，旧客户端会看到 JSON。
- **限制**：无前向保密；托管模式下服务端/管理员具备解密能力（后台审查依赖此能力）；元数据（成员/时间/msgType/密文长度）对服务端可见。

#### 3.2.2 Agent 会话运行时（P0）

| 接口 | 鉴权 | 说明 |
|---|---|---|
| GET `/api/agents` | 登录 | `Agent[]`：我创建的 Agent（含提示词与配额），空为 `[]` |
| POST `/api/agents` | 登录 | `{name, model?, systemPrompt?, avatarColor?, ratePerMin?, dailyLimit?, maxTokens?}` → `Agent`；name 1–30 且同一 owner 下唯一；默认 ratePerMin=6、dailyLimit=200、maxTokens=2048 |
| GET `/api/agents/:id` | owner | `Agent`；非 owner 404 |
| PATCH `/api/agents/:id` | owner | 同上可选字段 + `enabled?` → `Agent`；配额修改立即生效 |
| DELETE `/api/agents/:id` | owner | `{ok:true}`；软删除（enabled=0 并从所有会话解绑）；历史消息保留发送者快照 |
| GET `/api/conversations/:id/agents` | 会话成员 | `AgentBrief[]`：已绑定且 enabled=1 的 Agent |
| POST `/api/conversations/:id/agents` | 会话成员 | `{agentId}` → `{ok:true}`；只能绑定自己创建的 Agent；重复绑定幂等；成功后广播 `conv_change{meta:true}` |
| DELETE `/api/conversations/:id/agents/:agentId` | Agent owner / 群主或管理员 | `{ok:true}`；解绑后不能再被调用，历史消息保留 |
| GET `/api/conversations/:id/agent-runs` | 会话成员 | `?limit=1..50`（默认 20）→ `AgentRun[]`（新→旧）；断线后据此查找运行中的 run |
| GET `/api/conversations/:id/agent-runs/:runId` | 会话成员 | `?afterSeq=0` → `{run: AgentRun, events: AgentRunEvent[]}`；events 按 seq 升序、只返回 seq>afterSeq 的增量 |
| GET `/api/agents/:id/audits` | owner | `?limit=1..200`（默认 50）→ `{audits: AgentAudit[]}`；不返回 prompt/回复正文，只给哈希 |
| GET `/api/agent-workflows` | 登录 | `?convId=`（可选）→ `AgentWorkflow[]`（当前用户创建，新→旧） |
| POST `/api/agent-workflows` | 登录 | `{name,agentId,convId,prompt,intervalMinutes,enabled?}` → `AgentWorkflow`；name 1-30 且同 owner 唯一；interval 5-10080 分钟；须为会话成员、Agent owner 且已绑定；同 owner 同名 409 |
| PATCH `/api/agent-workflows/:id` | owner | `{name?,prompt?,intervalMinutes?,enabled?}` → `AgentWorkflow`；改间隔/重新启用会把 nextRunAt 推到 now+interval |
| DELETE `/api/agent-workflows/:id` | owner | `{ok:true}`；已发送消息保留 |
| GET `/api/agents/:id/audits/verify` | owner | 校验该 Agent 的 append-only 哈希链 → `{ok, count, brokenAt?}`；`count` 为已验证的带 hash 行数，`brokenAt` 为断链处审计 id（尾部/链头不一致时为 head.last_id） |

- **调用入口只走 WS `agent.invoke`**，不提供 REST 发消息接口；REST 只负责管理、绑定与重放。
- **E2EE 会话**：`conversations.e2ee_enabled=1` 时服务端拒绝 `agent.invoke`（`agent_error.reason="加密会话暂不支持服务端 Agent"`），不创建 prompt 消息；端侧 Agent 属 P4。
- **配额**：每次 invoke 同时受消息限流（20/min）、`Agent.ratePerMin`（按调用者）与 `Agent.dailyLimit`（按调用者每日 run 数）约束；超限返回 `agent_error`，不创建 prompt 消息。
- **审计**：run 开始/结束/失败/取消各写一行 `agent_audits`；P1 起每行带 `prevHash/hash`，按 Agent 维护 `agent_audit_heads` 链头并在同一事务内行锁追加。P0 存量空 hash 行视为链前历史，校验时跳过；改字段/删中间行/删尾行都会在校验中定位到 `brokenAt`。

### 3.3 WebSocket（`/ws`）

- 连接：`GET /ws?token=<JWT>`，握手时校验签名、tv、会话 `sid` 是否撤销、封禁；失败直接关闭（401/403 响应码）
- 客户端标识：握手可带 `?platform=desktop&clientType=tauri&appVersion=0.1.0`（均可选）；服务端将其写入该 `sid` 的会话记录，供 `/api/me/sessions` 展示。浏览器客户端来源仍受 `FRONTEND_URL` Origin 白名单约束；无 Origin 的原生/Tauri 客户端放行（仍受 token 保护）
- 心跳：客户端 25s 发 `{"type":"ping"}`，服务端立即回 `{"type":"pong"}`；服务端读超时 60s 断开
- 上行帧与下行帧**字段与 `web/src/types/proto.ts` 完全一致**（`chat` 帧的 `msgType` 为 string，插件自定义类型透传存储）
- 所有上行帧先校验"发送者是 `convId` 的成员"，否则回 `{"type":"error","reason":"..."}`
- 发消息链路（§设计文档 9.1）：成员/封禁/限流校验 → `client_msg_id` 唯一索引幂等（重复则**回放原消息帧**）→ 写 messages → 批量 upsert user_conversations（非发送者 unread+1）→ 在线成员 fan-out `message` → 未读接收者额外推 `conv_change`
- 撤回：仅本人、`chat.recallMinutes` 分钟内（后台可配，**0 = 关闭撤回**，返回「本站已关闭消息撤回」）；若接收方 `last_read_message_id < 撤回消息 id` 则 unread-1；落库同时写 `recalled_at`，广播帧 `{\"type\":\"recall\",\"messageId\",\"convId\",\"recalledAt\"}` 带上服务端时间（客户端据此把提示显示 3 分钟后移除，跨设备一致）
- 编辑：上行 `{"type":"edit","messageId":<id>,"content":"<新正文>"}`；**仅发送者本人、创建后 5 分钟内、未撤回的 `text` 消息**可编辑，内容长度与敏感词校验同发消息；成功后写 `edited_at`，并向该会话全体成员广播 `{"type":"message_update","id":<id>,"convId":<id>,"content":"<新正文>","editedAt":"<RFC3339>"}`
- 送达：单聊接收方收到消息后上行 `{"type":"delivered","messageId":<id>}`，服务端只转发给发送者 `{"type":"message_delivered","messageId","convId","userId"}`
- 表情回应：上行 `{"type":"reaction","messageId","emoji","action":"set"|"remove"}`；每人每条消息最多一个表情，广播增量 `{"type":"reaction","messageId","convId","emoji","before?","userId","action"}`
- 管理员删除：REST `POST /api/messages/:id/admin-delete` 成功后广播 `{"type":"message_admin_deleted","messageId","convId"}`，各端从聊天记录移除
- 图片/语音/表情/视频：`chat` 帧的 `content` 必须是本站上传地址，否则回 `error` 帧并丢弃（防外链）
- 长度：`content` 上限为 `chat.maxMessageLength`（后台可配 100–5000），超限回 `error` 帧「消息需为 1-N 个字符」；**上行帧字节上限 64 KB**（`ws/serve.go` `maxMsgSize`，需覆盖 5000 字符 UTF-8 + JSON 开销）
- 敏感词：文本消息命中 `chat.blockedWords` 配置即拒绝（退化为 `error` 帧），编辑同样校验
- 维护模式：非管理员握手直接 503 `{"error":"站点维护中","maintenance":true}`——REST 被挡但已有连接还能收发就等于没挡，所以握手必须一起挡
- 引用与 @：`chat` 帧可带 `replyToId`（须同会话）与 `mentions`（群成员 id 数组）；下行 `message` 帧回带 `replyTo` 摘要与 `mentions`，接收方无需回查即可渲染引用块与高亮
- 下线：tv 变化 / 封禁 / 站长重置密码 → 向该用户全部连接推 `{"type":"kicked","reason":"..."}` 后关闭
- 资料变更：`PATCH /api/me` 修改昵称或头像（可选 `avatarThumb` 64×64 缩略图，≤16KB）后，向好友、同会话成员及本人其他连接推 `{"type":"user_change","userId","nickname","avatar","avatarColor"}`；前端就地更新会话列表、好友/申请列表与群成员头像，无需刷新。换主图而未带缩略图时清空旧缩略图，避免新旧混显
- E2EE 状态：`PUT /api/e2ee/conversations/:id` 成功后向会话全体成员推 `{"type":"e2ee_state","convId","enabled","byUserId"}`；关闭只允许群主/管理员，其他端据此同步开关，避免继续按旧加密态收发。开关同时写 `admin_audits`（`action=e2ee_toggle`）

#### 3.3.1 语音 / 视频通话信令（一对一 + 群聊语音）

- **后端只做信令中继、配置下发与时长结算，不处理媒体流**：媒体由浏览器 `RTCPeerConnection` 传输（内网直连 / P2P / TURN 中继 / SFU 转发），服务端不解码、不录制；持久化数据只有月度时长配额 `call_quota`，以及通话结束后写入会话的通话记录消息（`msg_type=call`，`content` 为快照 JSON `{peerId, mediaType:"audio"|"video", seconds, callerName}`，已接听且时长 ≥1 秒才写，发送者取发起方，双方在会话内可见并可点击再次发起；`callerName` 为发起方昵称（缺省用户名））。
- **站长开关**：`site.callEnabled` 默认开，后台「系统设置 → 站点信息」可关；关闭后前端隐藏入口、`GET /api/call/config` 返回 403、WS `call.*` 信令统一回 `error` 帧拒绝发起（三重生效，不能只靠藏按钮）。`/api/site` 只暴露 `call:{enabled, configured}`，**TURN 凭据与 SFU 地址绝不进入公开接口**。
- **通话配置**（`GET /api/call/config` 下发）：`iceServers` 按「后台语音网关签发临时 TURN（每用户缓存到到期前 5 分钟）→ 后台静态 TURN → 环境变量 `TURN_*`」优先级组装；STUN 取后台 `callStunServers`（多台）否则 `STUN_SERVER`。`forceRelay` 仅在确实拿到 TURN 时为真；拿不到时返回 `forceRelayUnavailable=true` + `forceRelayReason` 原因码，前端静默重试后仍不可用且配置了 SFU（`sfuUrl`）则改走 SFU 服务器中转，否则按原因提示并结束通话（**不回退直连 / P2P**）。`sfuUrl` 取后台 `site.callSfuUrl`，其次环境变量 `SFU_URL`，均为空时视频通话走 P2P / TURN。
- **时长配额**：语音默认 300 分钟 / 月，视频默认 60 分钟 / 月（`site.callQuotaMinutes` / `site.callVideoQuotaMinutes`，**0 = 不限制**）；管理端可按用户设置语音上限（`call_quota.limit_minutes`：0 沿用站点默认、-1 不限、正数为分钟数，仅作用于语音维度）；管理员 / 站长豁免。发起、接听、群通话加入、媒体切换都会校验目标媒体维度的剩余额度，用尽时回 `error` 帧「本月通话时长已用尽！」（对方用尽时为「对方本月通话时长已用尽！」）。挂断 / 离开 / 断线时按 `acceptedAt`（或加入时刻）把时长计入当月已用，并扣除通话中通过 `call.usage` 帧与 `POST /api/call/usage` 已上报的秒数，避免重复计数。
- **一对一上行帧**（均带 `callId` 128 位随机串，服务端去重；SDP / ICE 单帧仍受 64KB 上限）：
  - `{"type":"call.invite","callId","toUserId","mediaType":"audio"|"video","convId?"}` —— 发起前校验目标在线（`Hub.Online`）且双方是好友或同会话成员；向目标**全部在线连接**下发 `call.incoming`；同一时刻每个用户最多一路通话，忙线或 callId 重复回 `{"type":"call.busy","callId"}`
  - `{"type":"call.accept","callId"}` / `{"type":"call.reject","callId"}` —— 被叫应答/拒绝；服务端用连接自身的 `sid` 精确投递到发起端（前端无需知道自己的 sid）；多端重复接听只有第一条生效；超时 60s 未应答自动按拒绝处理；接听后向被叫**其余设备**下发 `call.ended{reason:"accepted-elsewhere"}` 停止响铃
  - `{"type":"call.offer","callId","sdp"}` / `{"type":"call.answer","callId","sdp"}` —— SDP 交换。**客户端不传 `toSid`**：服务端按 `callId` 与发送方身份推导目标设备（主叫→被叫接听设备，被叫→发起设备）；被叫侧只接受**接听设备**的信号，响铃阶段其它设备伪造的 SDP / ICE 一律丢弃
  - `{"type":"call.ice","callId","candidate"}` —— trickle ICE，单条 candidate 一帧；目标设备同样由服务端推导；高频但受控制帧令牌桶约束
  - `{"type":"call.hangup","callId"}` —— 任一方挂断，向双方全部连接下发 `call.ended`
  - `{"type":"call.usage","callId","seconds"}` —— 通话中每 15s 上报已用秒数，挂断结算时去重
  - `{"type":"call.switch","callId","mediaType":"audio"|"video"}` —— 任一方发起语音 ↔ 视频切换；校验双方目标维度额度，按旧媒体类型结算已用时长并重置计时起点；视频切换重新签发 SFU 令牌，语音切换重新准备 TURN 凭据
  - `{"type":"call.video-state","callId","video":boolean}` —— 上报本端摄像头 / 屏幕共享是否开启；对端收 `call.peer-state`（双方关闭超过 60s 自动转语音、任一方开启自动转视频）
  - `{"type":"call.transport","callId","protocol":"udp"|"tcp"|"","port":number,"candidateType":"host"|"srflx"|"prflx"|"relay"|"","relayKind":"turn"|"sfu"|"none"|""}` —— 通话中每 3s 上报当前媒体连接传输信息，供后台「通话管理」展示（SFU 模式按 `tcp` / 443 上报）
  - `{"type":"call.diag","callId","phase":"retry"|"final","attempt":number,"reason":string,"hasRelay?":bool,"relayMs?":number,"score?":number}` —— SFU 连接失败重试进度 / 最终诊断（最多重试 10 次、单次 10s 超时），服务端仅转发给通话对端，不落库
- **一对一 下行帧**：`call.incoming {callId,fromUserId,fromSid,nickname?,avatar?,mediaType}`（`fromSid` 供客户端展示/调试，回信令**不需要**它）、`call.accepted {callId,fromSid}`、`call.rejected {callId}`、`call.busy {callId}`、`call.offer/answer {callId,sdp}`、`call.ice {callId,candidate}`、`call.sfu {callId,token}`（SFU 短期房间令牌，绑定 `callId` 与用户，HMAC 签名，仅中转媒体）、`call.switched {callId,mediaType,by}`、`call.peer-state {callId,video}`、`call.diag {callId,fromUserId,phase,attempt,reason,hasRelay?,relayMs?,score?}`、`call.ended {callId,reason?}`（`reason` 为 `hangup` / `timeout` / `disconnect` / `error` / `rejected` / `accepted-elsewhere` / `admin`，前端据 i18n 映射中文提示；管理员断开时另附 `notice`）。
- **群聊语音通话（mesh）**：
  - 上行：`call.group.join {callId,convId,mediaType:"audio"}`（发起或加入，仅群会话；每会话同时只允许一路群通话，成员上限 32；只有 1 人时 60s 无人加入自动结束）、`call.group.leave {callId}`、`call.group.offer/answer {callId,toUserId,sdp}`、`call.group.cand {callId,toUserId,candidate}`、`call.group.relay {callId}`（任一成员连接失败时请求全员切中继并重建连接）、`call.group.invite {callId,toUserId}`（邀请群成员加入当前群通话）
  - 下行：`call.group.state {callId,convId,mediaType,members:[{userId,nickname,avatar?}]}`（加入 / 离开 / 断线后广播全量成员快照）、`call.group.peer {callId,convId,fromUserId,peerType:"offer"|"answer"|"cand",sdp?,candidate?}`、`call.group.relay {callId}`、`call.group.ended {callId,reason?}`（`timeout` / `admin` / `disconnect` 等）、`call.group.invite {callId,convId,convName,inviterId,inviterName,mediaType}`（被邀请人收到加入提示）
  - 拓扑：前端 mesh——每个成员两两建立 `RTCPeerConnection`，约定 userId 较小的一方发起 offer；路线优先级为内网直连 → P2P → TURN 中继；配额按每个加入成员的加入时长分别结算（沿用月度上限与 30 / 10 分钟提醒、用尽自动结束的既有逻辑，单人 60s 超时关闭时会广播 `call.group.ended{reason:"timeout"}`）
- **状态与多实例边界**：一对一与群通话状态仅存 Hub 内存（一对一 5 分钟 TTL 兜底、callId 去重、60s 未接超时）；**一方连接断开（含被踢）立即结束其通话 / 将其移出群通话并向对端下发 `call.ended` / `call.group.ended`**；**多实例部署下通话状态不跨实例共享**（与 presence 同属二期边界），媒体传输本身不受影响。
- **后台「通话管理」**：`GET /api/admin/call/connections` 列出全部连接明细（含 `protocol/port/candidateType/relayKind`），`POST /api/admin/call/drop-conn` 断开单条（单聊整路结束、群聊移除该成员），`POST /api/admin/call/drop` 按 `scope=all|audio|video` 批量断开，`GET /api/admin/call/stats` 返回当前语音 / 视频通话人数；被断开者收到 `call.ended{reason:"admin"}`（或群通话成员变化）与含管理员留言的 `notice`。配额管理走 `GET/PUT /api/admin/users/:id/call-quota`。详见 [运维手册 §2](../ops/运维手册.md) 与 [语音视频通话服务器配置](../ops/语音视频通话服务器配置.md)。

#### 3.3.2 Agent 流式帧（P0）

- 上行：
  - `{"type":"agent.invoke","convId","agentId","clientMsgId","content"}`：先按普通 `chat` 规则校验成员/禁言/敏感词/长度，创建调用者的 prompt 消息并广播 `message`；随后启动 run。`clientMsgId` 是 prompt 消息的幂等键，同一 key 重试只回放已有 prompt 与 run 状态，不重复调用模型。
  - `{"type":"agent.cancel","convId","runId"}`：调用者本人或群主/管理员可取消；取消后未落消息的部分回复丢弃，run 标记 `canceled` 并留审计。
- 下行（广播给会话全体成员）：
  - `agent_start {convId, runId, agentId, clientMsgId, seq:0, startedAt}`
  - `agent_delta {convId, runId, seq, text}`：`seq` 从 1 单调递增，`text` 为本次增量；服务端按 250ms/512B 聚合后写 `agent_run_events` 再广播，客户端按 `(runId, seq)` 去重。
  - `agent_end {convId, runId, messageId, seq, endedAt}`：仅成功；最终回复已按普通消息落库并随 `message` 帧广播。
  - `agent_error {convId, runId?, agentId?, clientMsgId?, seq?, messageId?, reason}`：`runId` 缺失表示 invoke 级失败（未建 run，如未配置 AI / 非成员 / 未绑定 / E2EE / 限流）；`runId` 存在表示 run 级失败、取消或超时，`seq` 为最后已广播的增量序号，`messageId` 仅在已保存部分回复时出现。
- 续读：客户端重连后调用 `GET /api/conversations/:id/agent-runs?limit=20` 找到 `status=running` 的 run，再以 `afterSeq` 拉 `GET .../agent-runs/:runId`；实时帧与重放按 seq 去重。最终回复也可由普通 `afterId` 消息补齐。
- Agent 回复消息的 `senderKind="agent"`、`senderId=0`、`senderAgentId/Name/AvatarColor` 为发送时快照；`message` 帧的 `from` 增加 `kind/agentId/nickname/avatarColor`。Agent 输出只作为不可信文本渲染，不走 `v-html`。
- 维护模式、封禁、`token_version` 校验与其他帧一致；`agent.invoke` 不绕过 `checkConnState`。

#### 3.3.3 Agent 工具与审批帧（P1）

- 上行 `{"type":"agent.approve","convId","approvalId","decision":"approve"|"reject"}`：仅触发者本人或群主/管理员可审批；审批写库后唤醒 run，重复点击幂等。
- 下行 `agent_tool_call {convId, runId, approvalId?, tool, risk:"read"|"write"|"external", argsSummary, seq}`：只读工具 `approvalId` 缺省（自动执行）；写/外部副作用工具带 `approvalId`，等待人类决定。
- 下行 `agent_approval {convId, runId, approvalId, status:"pending"|"approved"|"rejected"|"timeout"|"canceled", expiresAt?, seq}`：`pending` 时前端展示审批卡片；终态由 run 侧广播。
- 审批有效期 2 分钟；超时/取消由 run 侧把工具结果标记为「未批准/超时」继续模型循环，工具本身绝不执行。拒绝/超时均不留外部副作用。
- 工具事件（`tool_call` / `approval` / `tool_result`）与增量一起写 `agent_run_events`，重放按 `(runId, seq)` 恢复审批卡片；工具结果与用户消息一样按不可信文本处理。
- **WASM 沙箱工具**：`sandbox_echo`（risk=external）经审批后由独立 `agentd` 进程执行；服务端只发 `{tool,input}`，不加载用户代码。agentd 以 `<tool>.wasm` 从 `AGENTD_WASM_DIR` 加载，WASI stdin/stdout 传参，带内存/超时/并发/输出上限；未配置 `AGENTD_ADDR` 时返回「agentd 未配置」。
- **MCP 外部工具**：`MCP_SERVERS` JSON 配置（≤64KB），启动时 `initialize` + `tools/list` 发现工具，模型可见名为 `mcp_<server>_<tool>`；所有 MCP 工具按 `external`/`write` 风险走审批。每个 server 必须配置 `allowedHosts`，首跳与重定向都复检，白名单外域名 100% 拒绝；MCP 不可用时只跳过该 server，不影响内置工具。

## 4. 数据模型与校验规则

全部表（users / conversations / conversation_members / messages / user_conversations / message_deletions / message_favorites / message_reactions / user_blocks / message_reports / friends / plugins / password_resets / admin_audits / system_settings / stickers / conversation_files / conversation_invites / invite_codes / login_attempts / push_subscriptions / email_codes / user_sessions / ownership_transfers / message_outbox / e2ee_identities / e2ee_conv_keys / e2ee_protected_urls / agents / conversation_agents / agent_runs / agent_run_events / agent_audits / agent_audit_heads / agent_approvals / agent_workflows / call_quota / 服务端插件相关表）结构见设计文档 §5 与 `server/migrations/`，此处只定校验与关键索引。

| 字段 | 规则 |
|---|---|
| username | 3–20，`^[a-zA-Z0-9_-]+$`，唯一，唯一索引 |
| password | 6–72 字符（历史上受 bcrypt 72 字节上限约束；现算法为 Argon2id，规则保持不变以避免既有账号无法输入原口令，超长仍直接 400） |
| nickname | 1–20，trim 后非空 |
| email | ≤254，可空；非空时唯一 |
| avatar_color | 服务端从 10 色板按 id 取模生成 |
| 群名 name | 1–30 |
| content | `text`：1–`chat.maxMessageLength` 字符（按 rune 计，后台可配 100–5000，默认 1000）；`image`/`audio`/`sticker`/`video`：≤1000 字符的 URL，且必须落在 `Storage.Owns()` 认得的地址下（禁止外链）；`chatcard`：≤12000 字符 / ≤60000 字节的快照 JSON（`{v:1,title,items:[{n,t,m,c}]}`，1–20 条） |
| msg_type | ≤32，`^[a-z0-9_-]+$`；缺省 `text`；内置 `text`/`image`/`audio`/`sticker`/`video`/`chatcard`/`call`（通话记录，服务端写入），其余为插件自定义类型 |
| 上传文件 | 图片 / 语音 / 表情 / 群文件 / 视频体积上限后台可配（默认 8 / 5 / 2 / 20 / **30** MB，视频 1–100）；**真实类型以文件头为准**（image/jpeg,png,webp,gif；audio/webm,ogg,mpeg,mp4,wav；video/mp4,webm,quicktime,x-m4v——mp4/mov 家族靠 `ftyp` brand 兜底识别，纯音频 m4a 会被拒）；文件名 128 位随机 |
| 撤回 | 仅发送者本人、`chat.recallMinutes` 分钟内（后台可配 0–60，**0 = 关闭撤回**）；落库同时写 `recalled_at`（服务端时间），随 `recall` 帧广播 |
| 编辑 | 仅发送者本人、消息创建后 **5 分钟内**、且未撤回的 `text` 消息；新正文长度按 `chat.maxMessageLength` 校验并检查敏感词；落库写 `edited_at`，随 `message_update` 帧广播 |
| 注册 | 受 `site.allowRegister` 开关（关闭 → 403）与 `site.requireInviteCode`（开启 → 须携带有效邀请码，条件 UPDATE 原子核销，注册失败自动退还名额）约束；首个注册账号自动成为站长 |
| 换绑邮箱 | 与注册验证分离：`POST /api/me/email-code` 向新邮箱发码（purpose=`change_email`），`PATCH /api/me` 核销通过才落库并把 `email_verified` 置 true。只校验唯一性就落库会让任何人抢占他人邮箱（真实主人之后注册/绑定被 409，重置链接也寄错人） |
| 邮箱验证 | `site.requireEmailVerify`（默认开）+ SMTP 可用 + 非首个账号三者同时成立才**要求验证码**：注册须带 `email` + 6 位 `emailCode`（10 分钟有效、一次性、同邮箱 60 秒冷却、连错 5 次作废）。**邮箱本身只要开关开启就必填并落库**（首账号也保存，`email_verified=false`），否则该账号永远无法走「忘记密码」。**SMTP 未配置时不再静默降级**：除首账号（部署引导豁免）外直接返回 503「站点要求邮箱验证但邮件服务未配置，请联系站长」，防止绕过站点策略批量注册；后台在未配 SMTP 时开启该开关会被 400 拒绝 |
| 登录锁定 | 按 `security.loginMaxAttempts`（0 = 关闭）累计同账号失败次数，达阈值锁定 `security.loginLockMinutes` 分钟（429）；凭据正确即清零；**不泄露账号是否存在**（错误文案恒定） |
| 收藏 | 须为消息所在会话成员；同一消息重复收藏幂等 |
| 群人数 | `chat.maxGroupMembers`（后台可配 2–2000，默认 200）；入群容量判断与插入在同一事务内 |
| 引用 `replyToId` | 目标消息必须存在且**属于同一会话**（否则可引用别的会话内容造成越权泄露）；摘要服务端截断 60 字 |
| 转发 `forwarded` | 仅标记位；内容与 msgType 照搬原消息，`image/audio/sticker/video` 仍需通过「本站存储」校验 |
| 合并转发 `chatcard` | 快照 JSON 必须结构合法（v=1、items 1–20 条），标题/昵称/正文逐字段过敏感词（普通 text 分支只查整串，JSON 字段会漏），快照内的媒体 `c` 同样须通过 `Storage.Owns()`；不满足回 error 帧「聊天记录内容不合法，请减少选中消息后重试」。搜索接口排除该类型，避免 JSON 键名污染 ngram 全文索引 |
| 上传 `kind` | `image`(≤8MB) / `audio`(≤5MB) / `sticker`(≤2MB) / `file`(≤20MB) / `video`(≤30MB)；**一律按文件头判真实类型**，MIME 先去 `; charset=` 再查白名单；视频容器嗅探不全时按 `ftyp` brand / Matroska magic 兜底 |
| 群文件类型白名单 | pdf / zip(docx,xlsx,pptx 容器) / txt / json / jpeg / png / webp / gif。**不含 html 与 svg**——浏览器会当页面渲染，等于同源执行上传者的脚本 |
| @ `mentions` | 只保留「真实成员 + 去重 + 排除发送者 + 最多 20 个」；被 @ 者收件箱 `mention_unread=1`，读后清零 |
| 拉黑 / 举报 | 不能拉黑自己；拉黑双向拦截单聊与好友申请。举报须为会话成员，理由 1–200 字，每人每条一次，已撤回→422 |
| 仅自己删除 | 写 `message_deletions`，只影响本人查询 / 分页 / 收藏；未读且未读到时 unread-1 |
| 群邀请链接 | token = crypto/rand 16 字节 hex（32 位）；有效期 0–30 天（0=永久）；过期 / 撤销即 404 |
| Web Push | 未配置 VAPID 时 `enabled=false`、所有推送静默跳过；端点 410/404 时删除订阅 |
| 在线更新 | 仅 `role=admin`；`WEB_UPDATE=false` 整体关闭；统一从 GitHub Release 拉取发行版（稳定版 / 尝鲜版预发行版），命令与 URL 固定，不接受用户输入；每次触发写审计 `web_update`，切换通道写 `web_update_channel` |
| 自动更新 | `AUTO_UPDATE=true`（**默认关闭** `false`）+ systemd 托管才生效；每 `AUTO_UPDATE_INTERVAL` 分钟（默认 30、下限 5）按当前更新通道查 GitHub Release，发现新版本复用 `Updater.Start()`；启动后等一个间隔才首查，`busy` 时跳过本轮；站长可在后台「在线更新」页签凭当前登录密码启停（规范端点 `PUT /api/admin/update/auto` 需校验密码、`DELETE /api/admin/update/auto` 无需；旧 `POST /api/admin/update/auto/enable`、`/auto/disable` 保留兼容），偏好持久化到 `DATA_DIR/logs/update-auto`，通道偏好持久化到 `DATA_DIR/logs/update-channel`，重启后仍生效；每次触发写审计 `auto_update`（`admin_id=0`，`ip=system`）。状态随 `update/status.auto` 返回：`{enabled,available,channel?,intervalMin,lastCheck?,lastTag?,upToDate,result?,lastError?,nextCheck?,triggeredTag?,skipReason?}` |
| 通话配额 | `call_quota(user_id, period CHAR(7), used_seconds, video_used_seconds, limit_minutes, updated_at)` 主键 `(user_id, period)`、索引 `period`（迁移 `0050`–`0052`）；语音已用记 `used_seconds`、视频已用记 `video_used_seconds`；`limit_minutes`：0 沿用站点默认、-1 不限、正数为该用户语音月度上限；管理员 / 站长豁免；站点配额 0 表示不限制 |
| 通话记录 | 服务端在通话结束（已接听且时长 ≥1 秒）时写入 `messages`：`msg_type=call`，`content` 为快照 JSON `{peerId, mediaType, seconds, callerName}`，发送者取发起方；`client_msg_id` 由服务端生成（`call` + 32 位 UUID 去连字符，同时用于去重）；不参与敏感词 / 插件渲染 / 搜索；`callerName` 为发起方显示名称 |
| client_msg_id | UUID（≤36），索引 `(conversation_id, client_msg_id)` 唯一 |
| messages 索引 | `conversation_id`（游标分页）、`(conversation_id, client_msg_id)` 唯一、`sender_id`（后台按发送者统计，迁移 `0021`）；`content` 在迁移 `0023` 扩为 `TEXT`，支持后台最高 5000 字符 |
| Agent name | 1–30 字符，trim 后非空；同一 `owner_id` 下唯一（`uk_agents_owner_name`） |
| Agent systemPrompt | ≤4000 字符；仅 owner 可见，不下发给会话其他成员 |
| Agent 配额 | `rate_per_min` 1–60（默认 6）、`daily_limit` 1–10000（默认 200）、`max_tokens` 128–8192（默认 2048）；越界 400 |
| Agent 绑定 | 只能绑定自己创建的 Agent；同一会话重复绑定幂等；成员可调用已绑定的 enabled Agent；解绑不删除历史消息 |
| Agent run | `(conversation_id, trigger_message_id)` 唯一，同一 prompt 最多一个 run；`last_seq` 与 `agent_run_events` 在同一事务内推进 |
| Agent 消息 | `messages.sender_kind='agent'` 时 `sender_id=0`、`sender_agent_id` 非空；未读计数与普通消息一致 |
| Agent 审计 | 每次 run 开始/结束/失败/取消各一行；只存 prompt/回复的 sha256，不存正文；P1 起按 Agent 建 `prev_hash`/`hash` 链，`agent_audit_heads` 行锁追加 |
| Agent 输出 | 按不可信文本处理：只走插值渲染，禁用 `v-html`；不进入敏感词/chatcard 深校验以外的可信通道 |
| Agent 工具审批 | `write`/`external` 工具必须落 `agent_approvals` 并经触发者或群主/管理员批准；`read` 自动执行；审批 2 分钟超时，拒绝/超时不执行；参数快照只给审批人/owner |
| Agent 定时任务 | `name` 1-30 同 owner 唯一；`interval_minutes` 5-10080；调度器每 30s `SKIP LOCKED` 领取到期任务并立即推进 `next_run_at`；任务只以 owner 身份发一条 prompt 消息并启动 run；写工具无人审批会超时，不执行 |
| friends | 唯一索引 `uk_friends_pair (user_id, friend_id)`（迁移 0025）；同对可存在两条方向相反记录，但同一方向不能重复。同意好友时反向记录使用 upsert，避免互发申请撞索引。另建 `idx_friends_friend_status (friend_id, status)`（迁移 0031）服务按 `friend_id` 的反查 |
| email_codes | 唯一索引 `uk_email_codes_email_purpose (email, purpose)`（迁移 0025）；发码在事务内行锁并原地重置单行，冷却不可绕过 |
| plugin 文件 | ≤1MB；manifest 为代码首个 `/* {...} */` JSON 注释：name 1–30、version `^\d+\.\d+\.\d+$`、permissions ⊆ §SDK 十项（`message:read/send/render`、`ui:panel/actions/host/theme`、`conv:read`、`storage`、`net`）、allowedHosts 每项合法域名（支持 `*.suffix`），≤20 项。**支持 TypeScript**：`?lang=ts` 或 URL 以 `.ts` 结尾时用 esbuild 转译为 ES2020 后入库，语**法错误返回 400 并带行号**；manifest 从源码解析 |
| 分页 | page≥1，pageSize 1–100 默认 20；limit 1–50 默认 30；beforeId/upToId 正整数 |
| ban days | 0–3650 整数 |

幂等与一致性要求：
- 单聊创建走 `EnsureSingle`：事务内查重 / 建会话 / 加成员 / 初始化收件箱；`conversations.direct_key` 唯一索引保证并发只有一方成功，失败方回滚后复用已有会话（迁移 0024，存量单聊 `direct_key=NULL`）
- `user_conversations` 在建会话/入群时初始化（last_message 同步当前最新，unread=0，不追溯历史）
- 未读数以 DB 为唯一真源，WS 推送失败不回滚

## 5. 错误码规范

HTTP 状态码 + `{"error": "<中文消息>"}`。消息直接展示给用户，务必人类可读、不带堆栈。

| 状态码 | 语义 | 固定/常用消息 |
|---|---|---|
| 400 | 参数校验失败 | 具体说明，如 `群名称不能超过 30 个字` |
| 401 | 未登录 / token 失效 | `登录已失效，请重新登录`（**前端遇 401 一律清 token 跳登录页**） |
| 403 | 已登录但无权限 | `无权执行此操作`、`插件已被站长下架` |
| 404 | 资源不存在 | `会话不存在`、`用户不存在`、`插件不存在` |
| 409 | 状态冲突 | `用户名已被占用`、`对方已是好友或申请中`、`你已在群中`、`邮箱已被绑定` |
| 413 | 体积超限 | `插件文件超过 1MB` |
| 422 | 业务规则不允许 | `不能添加自己为好友`、`超过 2 分钟，无法撤回`、`群主不能退群，请先转让`、`不能移除群主`、`重置令牌无效或已过期` |
| 429 | 限流 | `操作过于频繁，请稍后再试` |
| 500 | 内部错误 | `服务器开小差了，请稍后再试`（真实原因只进日志） |

## 6. 鉴权与权限

- JWT：HS256，secret ≥32 字节（`JWT_SECRET`），claims `{uid, tv, sid, iat, exp}`，有效期 7 天；`sid` 为 128 位随机会话标识，首次经 Auth / WS 握手时落库，供会话列表与单设备撤销使用
- 跨源（CORS）：按 `FRONTEND_URL` 白名单回 `Access-Control-Allow-Origin`（精确匹配单个来源，**不用 `*`**，因需携带凭据）、`Access-Control-Allow-Credentials: true`、`Vary: Origin`；预检 `OPTIONS` 直接 204。非白名单来源不发头（浏览器自会拦截），不影响同源与原生客户端
- 客户端标识：已登录请求可带 `X-Client-Platform` / `X-Client-Type` / `X-Client-Version`（≤32 字符，非法值忽略）；Auth 首次见到某 `sid` 时按请求头落库，之后仅刷新 `lastSeenAt`。缺省 `platform=web`
- 中间件顺序：Recover → Logger → CORS → RateLimit(按路由) → JWT → Ban
- Ban 中间件：查 `banned_until`，未过期返回 403 `账号已被封禁：<原因>`
- 角色控制：`/api/admin/*` 校验 `role=admin`（403）；群管理操作校验成员表 `role=owner`（403）
- tv 触发 `+1` 的操作：改密（本期无独立入口）、重置密码、管理员重置、封禁 → 全部旧 token 401，WS 推 `kicked`
- WS 鉴权：握手时与 REST 同规则（`?token=` 优先，缺失时回退 `mc_auth` cookie）；**每一帧**在路由前统一复核封禁与 `token_version`（`Dispatch` → `checkConnState`），不通过回 `error` 帧并断开，不再只查 `chat` 帧
- WS Origin 白名单：握手校验 `Origin` 是否命中 `FRONTEND_URL`（逗号分隔，尾斜杠/大小写归一化）；无 `Origin` 的非浏览器客户端放行（仍受 token 保护）；不在白名单则拒绝升级（防跨站 WebSocket 劫持）

## 7. 性能与并发

- **单实例目标**：≥10,000 WS 并发在线；单消息端到端 P99 <100ms（同机）；历史分页 <20ms
- **列表类接口的查询约束**：会话列表的成员数只能来自 `COUNT(*) ... GROUP BY conversation_id`（禁止物化成员行）；群搜索一次 `GROUP BY` 取全部成员数（禁止逐群 COUNT）；`/api/site` 的「是否已有账号」用 `LIMIT 1` 探测而不是 `COUNT(*)`，且一旦探测到 `true` 就单向记忆化（该事实只会 false→true），轮询不再逐次打库；`/api/site` 的序列化结果带强 `ETag`，2 秒上限缓存命中需同时满足配置 revision 未变，匹配 `If-None-Match` 时返回 304 无响应体
- **鉴权热路径合并查询**：启用会话表时，`Auth` / `UploadAuth` / WS 连接巡检用一次 `JOIN user_sessions ... AND revoked_at IS NULL` 同时取「未撤销会话 + 用户轻量行」，把每个已登录请求的两次 SELECT 压成一次；撤销仍逐请求校验（JOIN 条件），失败路径才回退 `ByIDBasic + ActiveBySID` 以保留「用户失效 / 封禁 / 会话撤销」的区分提示。`ByIDSession` 与 `ByIDBasic` 一样跳过 `password_hash / avatar / avatar_thumb`，不可用于 Save 或密码校验
- **鉴权并发合并（singleflight）**：同一 `uid/sid` 的并发 Auth / UploadAuth 请求共享**在途**查询结果，查询结束立即删除条目（不缓存已完成结果，撤销/封禁仍逐请求生效）。每个调用方拿到 `*model.User` 的独立浅拷贝，避免同一可变 struct 被多个请求的 gin.Context 共享；等待方受请求 `context` 约束，客户端断开/超时即返回；leader 查询使用脱离单次请求取消的 5 秒上限 context，避免数据库挂起把所有等待者拖死。打开一页图片/视频时，浏览器并行发出的 N 个 `/uploads` 鉴权只触发 1 次「用户 + 会话」查询
- **会话活跃时间只写不读**：`SessionStore.TouchOnly` 只执行节流 UPSERT，不回读整行；Auth / WS 握手原本调用 `Touch` 并丢弃返回值，每次节流写库都白付一条 SELECT（10k 在线、60 秒节流约 167 次/秒）
- **WS 握手一次轻量 JOIN**：握手改用 `ByIDSession` 一次取「未撤销会话 + 用户轻量行」，不再 `ByID` 全行读取（旧实现会读 `password_hash` 与 `avatar` MEDIUMTEXT）；失败路径才回查以保留登录失效/封禁/会话撤销的区分提示
- **WS 巡检一轮一查**：`sweepConns` 在一轮巡检内按 `(uid, sid, tv)` 缓存 `loadConnState` 结果，同一账号的多端（最多 8 条）共享一次判定；单账号多标签页不再把巡检查询放大成 N 次
- **WS 成员/受众缓存 singleflight**：`MemberUserIDsCached` 与 `relatedUsers` 在缓存 miss 时合并同 key 的在途查询（查询结束即删，不缓存结果）；大群同帧扇出或缓存刚失效时，多连接不再重复打同一张成员表/好友表
- **上传静态文件零冗余 stat**：`/uploads` 由 `os.Open` + `Stat` 一次后直接交给 `http.ServeContent`，由标准库处理 Range/206、If-Modified-Since、If-None-Match/304 与 HEAD；HEAD 额外用丢弃 body 的 writer 兜底，确保任何包装层都不会把文件内容写给 HEAD 客户端。旧实现每个请求约 3 次 `stat` + 1 次 `open`（handler 算 ETag、`onlyFilesFS.Open`、`http.FileServer` 各一次）
- **会话列表删除检测合并**：本人「仅自己删除」与管理员删除的标记随预览内容一次 `LEFT JOIN message_deletions` 查回；正常路径会话列表从 6 次查询降到 **4 次**（只有最后一条确实被删、需要回退时才补一次预览查询）
- **Outbox 批量投递**：worker 每批（50 条）用一条 `SELECT ... FOR UPDATE SKIP LOCKED` 直接领取全行（不再先查 id、更新、再按 id 回查事件）、一次 `IN` 预取全部消息、一次装配引用摘要、一条 `DELETE ... IN` 批量确认；单批数据库往返约 **4–5 次**。失败仍逐条退避，顺序保持 Claim 的 id 升序，语义仍为至少一次；租约过期回收按一次失败尝试计（`attempts+1`，达到上限转 `failed` 死信，不再无限重领）。`DispatchNow`（无 outbox 的降级/集成测试路径）复用调用方已落库的消息对象，不再按 id 回查；仅在消息带引用时补一次摘要查询
- **离线推送订阅批量查询**：一批 outbox 的离线收件人先去重，再按 1000 个/块查询订阅，从「每条消息一次 `IN`」降为「每批若干块」；未配置 Web Push 或收件人全在线时零查询。发送端用固定 worker 池（进程级 8 路并发名额）而非「消息 × 收件人」各起一个 goroutine，突发离线推送不再制造 goroutine 尖峰
- **配置读取**：`SettingStore.Ops()` 返回解析后的缓存快照（`atomic.Pointer`），`Save/Invalidate` 必须同时失效该缓存，否则配置改动不即时生效
- **上传流式 + 配额缓存**：multipart 分段直接流到存储层（本地：临时文件 + 原子改名；S3：先落临时文件再以已知长度 PutObject）；本地配额检查走 **60s TTL 缓存 + 上传成功增量累加**，不再每次上传 `filepath.Walk` 全目录
- Hub 按 **userID** 64 分片锁（`shards[uid%64]`）；`userID -> []*Client` 多端在线，引用计数下线。按用户分片让同一用户的多端落在同一片，每次投递只锁一片
- 每连接 send channel 256 缓冲 + 10s 写超时，写满即断（慢消费者踢出）；读/写 pump 分离
- 群成员上限 `chat.maxGroupMembers`（2–2000，默认 200；入群事务内 `SELECT ... FOR UPDATE` 原子校验）
- 限流（内存令牌桶或 Redis，按 key 分桶）：登录/注册/找回 **每 IP 10 次/分**；发消息 **每用户 20 条/分**；插件安装 **每用户 5 次/分**；媒体上传 **每用户 10 次/分**；换绑邮箱验证码 **每用户 5 次/分**
- 历史分页只走 `(conversation_id, id)` 游标，**禁止 OFFSET**
- 压缩：REST `gin-contrib/gzip` 固定 1 级（BestSpeed，实测 29KB JSON 126µs vs 默认 6 级 444µs，压缩后仅多 558B；静态资源由 nginx 预压缩，不走此中间件）；WS `permessage-deflate` 可开关（默认关）

## 8. 日志与监控

- `slog` JSON **双通道**：stdout + `LOG_DIR/app-YYYYMMDD.log`（默认 `logs/`，按天轮转、追加写入）；级别 `LOG_LEVEL`（默认 info）；禁止 fmt.Println
- **日志保留**：`LOG_RETAIN_DAYS`（默认 15 天）；启动清理一次、之后每小时检查；仅删除 `app-*.log` 且文件名日期超期的文件，不误删其他内容
- 请求日志（中间件）：`request_id, method, path, status, duration_ms, uid, ip`；按结果分级（5xx→error，4xx→warn，慢请求 >500ms→warn 并标 `slow`）。`request_id` 同时通过 `X-Request-Id` 响应头返回；上游已带合法值（`^[A-Za-z0-9._-]{8,64}$`）时沿用，否则生成 32 位十六进制随机值——带换行/引号等字符的上游值会被替换，避免日志注入
- 安全事件日志（warn）：登录失败（用户名+IP，不记密码）、封禁登录拒绝、限流命中（key/path/ip）、WS Origin 拒绝、WS 握手失败（坏令牌/过期令牌/封禁）、站长封禁/重置密码/插件全局下架
- 关键业务日志（info）：注册、登录成功、好友申请/同意/拒绝/删除、会话创建/加入/退出/改名/踢人/转让、插件安装/升级/启停/卸载、消息撤回、WS connect/disconnect
- 消息落库（debug）：conv/msg/sender/类型/字数，**不记录正文**
- 慢查询：GORM `SlowThreshold=200ms` 记 warning
- panic：Recover 中间件 → 500 + error 级含堆栈
- 健康检查 `GET /api/health` 免鉴权；存活 `GET /api/livez`（不碰依赖）、就绪 `GET /api/readyz`（DB ping + outbox 积压 5 分钟阈值）同样免鉴权
- Agent SLO：`modernchat_agent_slo_runs_total{status}` / `run_duration_seconds`（直方图）/ `first_token_seconds`（直方图）/ `tool_calls_total` / `approvals_total`，进程内原子计数、无高基数标签。
- Prometheus：`GET /api/metrics` 导出路由级请求计数与在线数；`METRICS_TOKEN` 非空时需 `Authorization: Bearer <token>`；生产（`GIN_MODE=release`）未设置 token 时端点直接 401，仅开发环境允许匿名抓取。耗时类指标（outbox 投递、Agent run、首 token）为带 `_bucket{le}` 的直方图，可用 `histogram_quantile` 取 P95/P99；`_sum` / `_count` 名字沿用旧约定。另有路由级耗时直方图 `modernchat_http_request_duration_seconds{method,path}`（`path` 为路由模板，序列上限 512，超限请求计入 `modernchat_http_latency_dropped_series_total`）。

## 9. 配置与部署

`.env.example`（全键带注释）：

```
PORT=8080
GIN_MODE=release            # debug|release
DB_DSN=user:pass@tcp(127.0.0.1:3306)/modernchat?charset=utf8mb4&parseTime=True&loc=Local
DB_MAX_OPEN_CONNS=200               # 连接池上限；多实例之和须 ≤ MySQL max_connections 预算
DB_MAX_IDLE_CONNS=50                # 空闲连接上限；非法值回退 MaxOpen/4
DB_CONN_MAX_LIFETIME_MINUTES=60     # 连接最大存活分钟；≤0 回退 60
JWT_SECRET=                 # ≥32 字节；release 模式缺省拒绝启动；dev 模式随机生成并告警
FRONTEND_URL=http://localhost:5173   # 逗号分隔；WS Origin + CORS 白名单 + 找回密码链接前缀
                                    # 多端接入时把各端来源都列入（如 http://localhost:1420、http://10.0.2.2:5173）
MIN_CLIENT_VERSION=                  # 最低客户端版本（如 0.2.0）；/api/client/version 据此提示升级，空=不限制
TRUSTED_PROXIES=127.0.0.1,::1        # 可信反代；显式空串=不信任任何代理
LOG_LEVEL=info
LOG_DIR=logs
LOG_RETAIN_DAYS=15
DATA_DIR=data               # 上传文件目录；BACKUP_DIR 默认 <DATA_DIR>/backups
MIGRATE=false               # true 时启动执行 migrations/（生产）
PLUGIN_MAX_SIZE=1048576
# 服务端 AI / Agent 网关（OpenAI 兼容；BASE_URL + API_KEY + MODEL 都非空才启用）
AI_BASE_URL=                # 完整 chat/completions URL，如 https://api.openai.com/v1/chat/completions
AI_API_KEY=
AI_MODEL=gpt-4o-mini
AI_TIMEOUT_SECONDS=60
AI_ALLOW_PRIVATE=false      # 允许私网端点（本地 Ollama 等）
# Agent WASM 工具沙箱（独立进程 agentd；ADDR 为空时沙箱工具不可用）
AGENTD_ADDR=                # 如 127.0.0.1:8091
AGENTD_TOKEN=               # 服务端与 agentd 共享 Bearer token
AGENTD_TIMEOUT_SECONDS=15
# MCP 外部工具源（JSON；每个 server 必须带 allowedHosts，risk 默认 external）
MCP_SERVERS=
METRICS_TOKEN=              # 非空时 /api/metrics 需 Bearer
BACKUP_INTERVAL_HOURS=0     # 0=关闭定时备份
BACKUP_RETAIN=7
MYSQLDUMP_PATH=mysqldump
WEB_UPDATE=true             # 站长后台在线更新开关
AUTO_UPDATE=false           # 自动更新开关（默认关；仅 systemd 部署生效，跟随更新通道，站长可在后台启停）
AUTO_UPDATE_INTERVAL=30     # 检查间隔分钟（下限 5）
RELEASE_API_URL=            # 发行版更新源：GitHub Release 最新正式版 API（install.sh 写入）；
RELEASE_DL_URL=             # 都为空时按 RELEASE_REPO_GITHUB（或默认官方仓库）派生
                            # 更新通道由后台「在线更新」切换并落盘 DATA_DIR/logs/update-channel
RELEASE_REPO_GITHUB=        # Release 托管仓库（owner/repo，可选）
GITHUB_TOKEN=               # GitHub API 令牌（可选，防匿名 60 次/小时限流）
VAPID_PUBLIC_KEY= VAPID_PRIVATE_KEY= VAPID_SUBJECT=mailto:admin@localhost
# Redis 可选：配置后限流使用共享配额（多实例）；连接失败自动降级为内存
REDIS_ADDR= REDIS_PASSWORD= REDIS_DB=0
# 邮件可选；缺省时 forgot 不发信，令牌永不写日志
SMTP_HOST= SMTP_PORT= SMTP_USER= SMTP_PASS= SMTP_FROM= LOG_RESET_LINK=false
MAIL_PROVIDER=smtp             # smtp | api | ses
MAIL_API_URL= MAIL_API_KEY=    # api 通道：通用 JSON 投递地址 + Bearer
MAIL_SES_SECRET_ID= MAIL_SES_SECRET_KEY=   # ses 通道：腾讯云凭证
MAIL_SES_REGION=ap-hongkong   # ses 地域（香港填 ap-hongkong，国内站 ap-guangzhou）
MAIL_SES_TEMPLATE_ID=         # 验证码模板 ID（变量 code/minutes/email/username/year）；留空走 Simple
MAIL_SES_RESET_TEMPLATE_ID=   # 重置密码模板 ID（变量 token/minutes/email/username/year）；留空走 Simple
# 站点与 E2EE（可选；后台可改的项以数据库为准）
SITE_URL=                   # 邮件模板 {{siteUrl}} 占位符；未设回退 FRONTEND_URL 第一项
E2EE_MASTER_KEY=            # 托管会话密钥主密钥（32 字节 base64/hex；未设由 JWT_SECRET 派生）
E2EE_MASTER_KEY_PREVIOUS=   # 轮换过渡期旧主密钥（逗号/分号/空白分隔）
# 语音 / 视频通话（后台「语音 / 视频通话配置」优先，环境变量兜底）
STUN_SERVER=                # 默认公开 STUN；后台可配多台 STUN
TURN_SERVER= TURN_USER= TURN_PASS=          # 静态 TURN 中继（三项齐全才生效）
VOICE_GW_URL= VOICE_GW_SECRET=              # 语音凭据网关（签发临时 TURN 凭据，后台可配）
SFU_URL=                    # 视频 SFU WebSocket 地址（如 wss://video.example.com/websocket；需与 SFU 共用 JWT_SECRET 签名）
```

- 启动：读 env（JWT/前端来源校验）→ 连 DB（重试 10 次×2s）→ `MIGRATE=true` 跑迁移否则 AutoMigrate → 起 WS Hub → 监听
- 优雅停机：SIGTERM 后 10s 内排空 WS 写、关闭 HTTP
- Nginx：`/api` 反代 `:8080`；`/ws` 加 `Upgrade/Connection` 头，`proxy_read_timeout ≥ 300s`（`deploy/nginx.conf.example`；容器版 `deploy/nginx.compose.conf`）
- 一键环境：仓库根 `docker-compose.yml`（MySQL 8 + 后端，healthcheck 后启动，`MIGRATE=true`）
- 升级：`scripts/update.sh` 自动识别部署形态——发行版从 Release 下载校验替换、源码 `git pull` 后本地编译，默认蓝绿热更新；构建注入版本供 `/api/version` 核对

## 10. 交付内容

### 10.1 目录组织

```
server/
├── cmd/server/main.go     # 入口：config → db → hub → router → 优雅停机
├── cmd/agentd/main.go     # Agent WASM 工具沙箱独立进程（HTTP + AGENTD_TOKEN）
├── cmd/wsbench/main.go    # 单机万连接 WS 基线工具
├── internal/
│   ├── config/            # env 解析与默认值（含 JWT/前端来源校验）
│   ├── version/           # 构建版本（ldflags 注入，GET /api/version）
│   ├── model/             # GORM 模型 + 响应视图
│   ├── store/             # 数据访问 + RunMigrations（golang-migrate）+ secretbox + Redis + outbox
│   ├── api/<domain>/      # HTTP 传输层：auth/admin/chat/plugin/upload/site/user/migrate
│   ├── httpx/             # 共享 HTTP 工具（fail/bind/parse/validate/notifier）
│   ├── middleware/        # logger / jwt / ban / admin / limiter / maintenance / guard / cors
│   ├── ws/                # hub(64 分片) / serve(握手+读写 pump) / dispatch / presence / outbox / agent / call（一对一与群语音、连接明细、通话记录）
│   ├── sfutoken/ voicegw/ # SFU 短期房间令牌 / 语音凭据网关（TURN 临时凭据）
│   ├── agentd/ agenttool/ # WASM 沙箱客户端 / Agent 工具注册表
│   ├── mcp/ cluster/      # MCP Streamable HTTP 客户端 / 跨实例事件总线
│   ├── plugin/ serverplugin/ # 用户插件 manifest/转译/SSRF + 服务端插件运行时
│   ├── service/ bounded/  # mailer / storage / push / backup / updater / 有界异步队列
│   ├── logx/ metrics/     # 日志轮转 / Prometheus
│   └── router/            # 全部路由与中间件装配
├── migrations/            # 0001_init … 0052_call_quota_video（up/down SQL，ExpectedVersion=52）
├── tests/integration/     # 集成测试（//go:build integration）
├── Dockerfile             # 多阶段构建（含 migrations）
├── .env.example
└── README.md              # 运行手册（依赖/配置/迁移/测试/升级）
```

仓库根的 `deploy/`（nginx 双版配置）、`scripts/`（install / package-release / update / uninstall / coverage）、`plugins/examples/`（示例插件）、`docker-compose.yml`、`website/`（官网）见根 README。

测试与被测包同目录 `*_test.go`；跨进程集成测试加 `//go:build integration` 标签。

### 10.2 测试要求

- **单元测试**（覆盖 service / store 关键查询 / handler 校验与权限分支 / 插件 manifest 与 SSRF 拒绝规则）：核心包（service、handler、plugin、ws 分片路由）行覆盖 **≥70%**（`go test -cover`）
- **集成测试**（`-tags integration`，Docker MySQL）：注册→登录→建会话→发消息→WS 收帧→已读→撤回→未读数一致 全链路
- **并发用例**：100 并发客户端发消息无丢失；同一 `client_msg_id` 并发重发仅落一条
- `go vet ./...` 与 `gofmt` 零告警

### 10.3 文档要求

- `server/README.md`：依赖、Docker 起 MySQL、迁移、运行、联调步骤、版本注入与升级
- `.env.example` 每键注释
- `migrations/` 头部注明回滚方式
- 用户自定义头像：`migrations/0002_user_avatar`（`users.avatar` MEDIUMTEXT，存前端压缩后的 data URL）
- `scripts/update.sh`：自动识别发行版 / 源码部署（含 `--cold`、`--no-restart`、`RESTART_CMD`）

### 10.4 验收标准（Definition of Done）

1. 前端 `web/src/api/`（接口层各域用例，barrel `@/api`）中**每一个**调用的端点可用，响应形状与本文档 §3 逐项一致（联调清单逐项勾选）
2. WS 帧与 `web/src/types/proto.ts` 字段级一致；心跳 / 重连 / kicked 在真实前端上验证
3. 首个注册用户 role=admin；封禁后该用户 REST 全部 403、WS 收 kicked
4. `client_msg_id` 重发不产生重复消息；未读数与已读回执在双端表现一致
5. 撤回仅本人、在 `chat.recallMinutes` 时限内（默认 2 分钟，0=关闭）；撤回未读消息时对方 unread-1
6. §7 三条限流生效并返回 429
7. URL 安装对私网 / 回环 / 非 http(s) / 超限响应体全部拒绝（有测试）
8. `go test ./...` 全绿（含 `-tags integration`）
9. 同名上传为升级覆盖（`id` 不变、`X-Plugin-Updated: true`；权限 / `allowedHosts` 变化时 `X-Plugin-Perms-Changed: true` 且写入 `plugin_update` 审计），站长全局下架后该插件代码下发 403
10. WS 握手对非白名单 Origin 拒绝；`GET /api/version` 返回注入后的版本信息
