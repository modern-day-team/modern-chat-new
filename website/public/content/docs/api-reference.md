# ModernChat API 文档

> 面向对接者的接口手册：REST + WebSocket 全量端点、参数、响应与错误。
> 本文是 `docs/backend/后端需求规格.md` §3 契约的对接视图——语义与校验规则的完整口径以需求规格为准；
> 字段类型与 `web/src/types/proto.ts` 完全一致（前后端共用口径）。
> 最后更新：2026-12-17（新增 E2EE、Agent 运行时与定时任务、outbox 死信重放、最新 WS 帧）

---

## 1. 通用约定

| 项 | 约定 |
|---|---|
| Base URL | 同源 `/api`（前端部署在 `/app/` 时 API 仍在站点根）；WS 为同源 `/ws` |
| 字段命名 | JSON 一律 **camelCase** |
| 时间 | ISO8601 UTC（如 `2026-10-24T08:30:00.123Z`） |
| 成功响应 | 直接返回业务体，**不包 `{code, data}` 壳** |
| 错误响应 | 统一 `{"error": "<中文消息>"}`（见 §9 错误码） |
| 鉴权 | `Authorization: Bearer <JWT>`；另登录/WS 握手会下发同源 `mc_auth` HttpOnly cookie（静态资源 `/uploads` 依赖它，REST 也可用） |
| JWT | HS256，claims `{uid, tv, iat, exp}`，有效期 7 天；`tv`（token_version）变化即全端失效 |
| 空集合 | 列表为空时返回 `[]`，**不返回 `null`** |
| 分页 | 消息分页走 `(conversation_id, id)` 游标（`beforeId`/`afterId`），禁止 OFFSET；管理列表用 `page`/`pageSize` |

**免鉴权端点**：`auth/register`、`auth/login`、`auth/forgot`、`auth/reset`、`auth/logout`、`auth/migrate-login`、`auth/sso/*`、`auth/qr/start`、`auth/qr/status`、`auth/2fa/verify`、`auth/2fa/email-code`、`site`、`client/version`、`invite/:token`（GET）、`health`、`version`；`metrics` 配置了 `METRICS_TOKEN` 时需 Bearer。

**限流**（内存令牌桶或 Redis，按 key 分桶，命中返回 429）：

| 维度 | 限额 |
|---|---|
| 登录 / 注册 / 找回 / SSO / 2FA verify | 每 IP 10 次/分 |
| 扫码轮询 `auth/qr/status` | 每 IP 60 次/分 |
| 发消息（WS chat 帧） | 每用户 20 条/分 |
| 媒体上传 / 表情 | 每用户 10 次/分 |
| 插件安装 / URL 安装 / validate | 每用户 5 次/分 |
| 换绑邮箱验证码 / 2FA 设置 | 每用户 5–10 次/分 |
| E2EE 接口 | 每用户 30 次/分 |
| Agent 管理与定时任务 | 每用户 30 次/分；每次 `agent.invoke` 另受 Agent `ratePerMin` / `dailyLimit` 约束 |
| AI 代理 | 每用户 20 次/分 |
| 旧站迁移接口 | 每 IP 120 次/分 |

---

## 2. 快速上手

```bash
# 1) 登录拿 token
curl -X POST https://站点/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"alice","password":"secret"}'
# → {"token":"eyJhbGciOi...","user":{"id":1,"username":"alice","nickname":"Alice","avatarColor":"#0052d9",...}}

# 2) 带 token 调接口
curl https://站点/api/conversations -H 'Authorization: Bearer <token>'
# → [ { id:7, type:2, name:"公共聊天室", unreadCount:0, ... } ]

# 3) 发消息走 WebSocket（见 §8）；上传走 multipart（见 §6）
```

---

## 3. 认证与账号

| 方法 路径 | 请求 | 响应 / 说明 |
|---|---|---|
| POST `/api/auth/register` | `{username, password, nickname, inviteCode?, email?, emailCode?}` | `{token, user}`；首个注册者自动成为站长。注册开关关闭→403；需邀请码→400；需邮箱验证时 `email`+`emailCode` 必填，验证码错→422；SMTP 未配置且要求验证→503（首账号豁免） |
| POST `/api/auth/login` | `{username, password}` | `{token, user}`，并下发 `mc_auth` cookie；开启 2FA 时只返回 `{twofa:true, ticket, method}`，需继续 `/api/auth/2fa/verify`。连续失败达阈值锁定（429），错误文案恒定不泄露账号是否存在 |
| POST `/api/auth/logout` | — | `{ok:true}`；**免鉴权**，只清 cookie，不吊销 JWT、不踢 WS |
| POST `/api/auth/forgot` | `{email}` | `{ok:true}`（无此邮箱也返回成功，防枚举） |
| POST `/api/auth/reset` | `{token, newPassword}` | `{ok:true}`；`token_version+1` 全端失效 |
| POST `/api/auth/email-code` | `{email}` | `{ok:true, cooldownSeconds}`；同邮箱 60s 冷却（冷却期内仍 200 并返回剩余秒数）；邮箱已绑定→409 |
| GET `/api/auth/sso/status` | — | `{enabled}`；**免鉴权**。统一登录未启用时下列 sso 端点一律 404 |
| GET `/api/auth/sso/start` | `?redirect=`（站内相对路径） | 302 → 聚合登录中心授权页 |
| GET `/api/auth/sso/callback` | 中心回跳 `?code&state` | 校验 → 关联/建号 → 302 回 `/sso/callback?ticket&redirect` |
| POST `/api/auth/sso/exchange` | `{ticket}` | `{token, user}`；开启 2FA 时返回 `{twofa:true,ticket,method}`，需继续 `/api/auth/2fa/verify`。**免鉴权**，票据一次性、5 分钟有效 |
| POST `/api/auth/qr/start` | — | `{token, expiresAt, bind}`；**免鉴权**。桌面端生成扫码会话（5 分钟），前端渲染成指向 `/app/qr/<token>` 的二维码；同时下发 `mc_qr_bind` HttpOnly cookie（浏览器路径），响应体 `bind` 供 Tauri/原生客户端在 status body 回传 |
| POST `/api/auth/qr/status` | `{token, bind?}` | `{status, token?, user?, twofa?, ticket?, method?}`；**免鉴权**，桌面 2.5s 轮询（限流 60/min）。发起方绑定校验：cookie 或 body `bind` 任一与 `start` 签发值一致，否则 confirmed 也作废返回 expired。confirmed 一次性下发桌面 JWT；开启 2FA 时改为返回 `{status:"confirmed", twofa:true, ticket, method}`，需继续 `/api/auth/2fa/verify` |
| POST `/api/auth/qr/confirm` | `{token}` | `{ok:true}`；**需手机端 JWT**。授权桌面登录；二维码无效/过期→400 |
| POST `/api/auth/migrate-login` | `{token, key}` | `{token, user}`；**免鉴权**，旧站迁移一次性票据（10 分钟），失败提示用原密码登录 |
| POST `/api/auth/2fa/verify` | `{ticket, code}` | `{token, user}`；**免鉴权**。两步验证第二因子校验：6 位 = TOTP / 邮箱码（按开启方式），8 位十六进制（可带连字符）= 一次性恢复码；每票据最多 5 次校验尝试 |
| POST `/api/auth/2fa/email-code` | `{ticket}` | `{ok:true, cooldownSeconds}`；**免鉴权**，登录两步验证阶段向本人邮箱发码（60s 冷却）；不消耗 verify 的 5 次尝试额度 |
| GET `/api/me` | — | `User`（本人含 email / emailVerified） |
| PATCH `/api/me` | `{nickname?, email?, avatar?, avatarThumb?, emailCode?}` | 更新后 `User`。换绑邮箱必须带 `emailCode`（发往新邮箱）；空串 `email`=解绑；avatar/avatarThumb 为 dataURL（服务端转存 Storage，DB 留 URL）或本站上传地址，空串清除。昵称/头像变更后广播 `user_change` |
| POST `/api/me/email-code` | `{email}`（新邮箱） | `{ok:true, cooldownSeconds}`；被他人占用→409 |
| POST `/api/me/logout-others` | — | `{ok:true}`；`token_version+1` 全端失效并踢线（含 WS `kicked`） |
| GET `/api/me/2fa` | — | `{enabled, method, email}`；本人两步验证状态（默认关闭，设置页展示） |
| POST `/api/me/2fa/totp/setup` | — | `{secret, otpauthUrl}`；生成 TOTP 密钥（前端本地渲染 otpauth 二维码 / 手动录入），此时未启用 |
| POST `/api/me/2fa/totp/enable` | `{code}` | `{ok:true, recoveryCodes[]}`；校验 6 位码后开启，返回 8 个一次性恢复码（明文仅此一次） |
| POST `/api/me/2fa/email/code` | — | `{ok:true, cooldownSeconds}`；向本人邮箱发开启用验证码（60s 冷却，需 SMTP） |
| POST `/api/me/2fa/email/enable` | `{code}` | `{ok:true, recoveryCodes[]}`；校验邮箱码后开启 |
| POST `/api/me/2fa/disable` | `{password}` | `{ok:true}`；关闭（需密码再认证），密钥与恢复码一并清除 |
| GET `/api/me/sessions` | — | `{sessions: SessionView[]}`；列出本人各端登录设备（平台 / 客户端类型 / 版本 / IP / 当前设备标记） |
| DELETE `/api/me/sessions/:id` | 路径参数=会话 ID | `{ok:true}`；撤销指定会话并踢该设备 WS（含 `kicked` 帧） |
| GET `/api/call/config` | — | `{enabled, iceServers:[{urls,username?,credential?}], forceRelay, forceRelayUnavailable, forceRelayReason?, sfuUrl}`；WebRTC ICE 配置，含可选 TURN（凭据只经此接口下发，不写日志、不放公开接口）与 SFU 地址（`sfuUrl` 非空时视频通话走 SFU 转发）。`site.callEnabled=false` 返回 403。开启强制中继但拿不到 TURN 时 `forceRelay=false`、`forceRelayUnavailable=true` 并给出原因码 `forceRelayReason`（`turn_not_configured` / `voicegw_config_incomplete` / `voicegw_unreachable` / `voicegw_timeout` / `voicegw_rejected` / `voicegw_server_error` / `voicegw_bad_response` / `voicegw_failed` / `turn_config_incomplete`；原始错误只写服务端日志，不在响应里回显）；前端收到后静默重试，仍不可用时有 SFU 则改走 SFU 服务器中转，没有 SFU 才按原因提示并结束通话（不回退直连/P2P） |
| GET `/api/call/quota` | — | `{exempt, limitSeconds, usedSeconds, remainingSeconds, unlimited, voice:{limitMinutes,usedSeconds,remainingSeconds,unlimited}, video:{limitMinutes,usedSeconds,remainingSeconds,unlimited}}`；本人本月语音 / 视频通话额度与已用（分媒体维度；管理员 / 站长豁免，`unlimited=true` 时 `remainingSeconds=0`） |
| POST `/api/call/usage` | `{seconds>0, mediaType:"audio"\|"video"}` | `{ok:true}`；通话中上报已用秒数（单次上限 120，非法媒体类型按 `audio`），按媒体类型累加当月已用；挂断结算时扣除已上报部分 |
| GET `/api/version` | — | `{version, commit, buildTime}`；**免鉴权** |
| GET `/api/client/version` | `?platform=&clientType=&appVersion=` | `{version, minVersion, upgradeRequired, message?}`；**免鉴权**。非 Web 端（桌面 / 移动）启动时探测，配合 `MIN_CLIENT_VERSION` 只提示不阻断；分页比较按点分数字逐段进行 |

---

## 4. 用户与好友

| 方法 路径 | 请求 | 响应 / 说明 |
|---|---|---|
| GET `/api/users/search` | `?kw=`（≤50） | `User摘要[]`（≤20 条，不含 email） |
| GET `/api/friends` | — | `FriendItem[]`（已通过好友，按对方去重） |
| GET `/api/friends/requests` | — | `FriendRequestItem[]`（指向我的待处理申请） |
| POST `/api/friends/apply` | `{toUsername}` | `{ok:true}`；已有关系/申请中→409；拉黑双向拦截 |
| POST `/api/friends/handle` | `{requestId, accept}` | `{ok:true}`；同意后双向 status=1 |
| DELETE `/api/friends/:friendId` | 路径参数=**对方 user_id** | `{ok:true}`；双向删除，单聊会话保留 |
| GET `/api/users/:id/block` | — | `{blocked}`；查询我是否拉黑了该用户 |
| POST `/api/users/:id/block` | — | `{ok:true}`；幂等；不能拉黑自己；拉黑后双向拦截单聊与申请 |
| DELETE `/api/users/:id/block` | — | `{ok:true}` |

---

## 5. 会话与消息

### 5.1 会话

| 方法 路径 | 请求 | 响应 / 说明 |
|---|---|---|
| GET `/api/conversations` | — | `Conversation[]`（含 peer、未读、置顶/免打扰/归档、@未读） |
| GET `/api/conversations/search` | `?kw=` | `Conversation[]`（type=2 群名模糊，≤20 条） |
| POST `/api/conversations/single` | `{toUserId}`（须好友） | `Conversation`；已有双人会话则复用（`direct_key` 唯一约束防并发重复） |
| POST `/api/conversations/group` | `{name}`（1-30 字） | `Conversation`；创建者为 owner |
| PATCH `/api/conversations/:id` | `{name}` | `{ok:true}`；仅群主 |
| PUT `/api/conversations/:id/avatar` | `{avatar}` | `{ok:true}`；群主/管理员；URL 须属本站存储；空串恢复默认 |
| DELETE `/api/conversations/:id` | — | `{ok:true}`；只删自己的收件箱行，不退群不删消息 |
| PATCH `/api/conversations/:id/prefs` | `{pinned?, muted?, archived?}` | `{ok:true, pinned, muted, archived}`；个人设置，只影响自己的收件箱行 |
| **PUT** `/api/conversations/:id/read-cursor` | `{upToId}` | `{ok:true}`；清未读与 @ 标记（规范端点）；游标只前进 |
| **GET** `/api/conversations/:id/read-cursors` | — | `{cursors: {"<userId>": <lastReadMessageId>}}`；会话各成员当前已读游标（来自 `user_conversations.last_read_message_id`，没有收件箱行的成员不出现）。需登录且为会话成员；客户端重连 / 重启后补齐「已读 / 已发送」，实时状态仍以 WS `read` 帧为准 |
| POST `/api/conversations/:id/read` | 同上 | 旧动作端点（deprecated） |
| **DELETE** `/api/conversations/:id/messages` | `?upToId=`（可空=清到最新） | `{ok:true, clearedBeforeId}`；只清我的记录，消息本体保留（规范端点） |
| POST `/api/conversations/:id/clear` | `{upToId?}` | 旧动作端点（deprecated） |

### 5.2 成员与群管理（仅 type=2）

| 方法 路径 | 请求 | 权限 / 说明 |
|---|---|---|
| GET `/api/conversations/:id/members` | — | `ConversationMember[]`；须为成员 |
| **POST** `/api/conversations/:id/members` | `{userIds}` | `{ok:true, added}`；批量拉人；只能邀请自己的好友，单批 ≤50（规范端点） |
| **PUT** `/api/conversations/:id/members/:userId` | — | `{ok:true}`；目标是自己=入群（已在群→409、群满→422）；他人=拉好友（规范端点） |
| **DELETE** `/api/conversations/:id/members/:userId` | — | `{ok:true}`；目标是自己=退群（群主不可退→422）；他人=踢人（规范端点） |
| **PATCH** `/api/conversations/:id/members/:userId` | `{admin?}` 或 `{minutes?}` | 改角色（仅群主）/ 禁言（群主/管理员）；一次只能改一种（规范端点） |
| **PUT** `/api/conversations/:id/owner` | `{userId}` | `{ok:true}`；双方 role 互换（规范端点） |
| **POST** `/api/conversations/:id/invite-links` | `{expiresDays:0-30}` | `{token, path, expiresAt?}`；任意成员可生成，0=永久（规范端点） |
| **DELETE** `/api/conversations/:id/invite-links/:token` | — | `{ok:true}`；仅创建者或群主/管理员可撤销，只标记 revoked（规范端点） |
| POST `/api/conversations/:id/join` / `invite` / `leave` / `kick` / `admin` / `mute` / `transfer` / `invite-link` | 同旧契约 | 旧动作端点（deprecated，保留兼容） |
| **PUT** `/api/conversations/:id/mute-all` | `{muted}` | 群主/管理员；全员禁言后群主与管理员仍可发言（规范端点） |
| POST `/api/conversations/:id/mute-all` | `{muted}` | 旧动作端点（deprecated） |
| PUT `/api/conversations/:id/announcement` | `{content}`（≤500 字） | 仅群主；空串=撤销；变更推全员 `conv_change` |

### 5.3 邀请链接（落地页）

| 方法 路径 | 说明 |
|---|---|
| GET `/api/invite/:token` | `{convId,name,avatar,memberCount}`；**免登录**；过期/撤销 404 |
| POST `/api/invite/:token/join` | `{ok:true, convId, alreadyMember?}` |

### 5.4 消息

| 方法 路径 | 请求 | 响应 / 说明 |
|---|---|---|
| GET `/api/conversations/:id/messages` | `?beforeId=&afterId=&limit=` | `{messages: Message[], hasMore}`；limit 默认 30 ≤50，`afterId` 增量补齐时 ≤200；历史只走游标分页 |
| DELETE `/api/conversations/:id/messages/:messageId` | — | `{ok:true}`；仅自己删除（对方仍可见），未读且未读到时 unread-1 |
| GET `/api/search/messages` | `?kw=&convId=&limit=` | `SearchHit[]`；`convId` 缺省=全局（本人会话）；≥2 字符走 FULLTEXT ngram；撤回/删除消息不计入 |
| **PUT** `/api/messages/:messageId/favorite` | — | `{ok:true}`；须为会话成员；幂等（规范端点） |
| **DELETE** `/api/messages/:messageId/favorite` | — | `{ok:true}`（规范端点） |
| POST `/api/messages/:messageId/favorite` | — | 旧动作端点（deprecated） |
| GET `/api/favorites` | `?limit=1..200` | `FavoriteItem[]`（倒序） |
| POST `/api/messages/:messageId/report` | `{reason:1-200 字}` | `{ok:true, duplicate?}`；已撤回→422；每人每条一次 |
| POST `/api/messages/:messageId/admin-delete` | — | `{ok:true, duplicate?}`；站点管理员或群主/管理员；广播 `message_admin_deleted` |

> 发消息 / 撤回 / 编辑 / 已读回执 / 表情回应 / 通话信令都走 **WebSocket**（见 §11）；REST 只提供查询、删除与通话配置 / 配额。通话结束后服务端会向会话写入 `msgType=call` 的通话记录消息（`content` 为快照 JSON `{peerId, mediaType, seconds, callerName}`，已接听且 ≥1 秒才写，发送者取发起方，可点击再次发起）。

### 5.5 表情包

| 方法 路径 | 说明 |
|---|---|
| GET `/api/stickers` | `Sticker[]`（`{id,url,createdAt}`） |
| POST `/api/stickers` | `{url}`；URL 须属本站存储；上限 200；同 URL 幂等 |
| DELETE `/api/stickers/:id` | 只能删自己的 |

---

## 6. 文件与上传

| 方法 路径 | 请求 | 响应 / 说明 |
|---|---|---|
| POST `/api/upload?kind=image\|audio\|sticker\|file\|video` | multipart `file` | `{kind, size, url}`。上限：图片 8MB / 语音 5MB / 表情 2MB / 群文件 20MB / 视频 30MB（后台可配）。**按文件头判真实类型**（伪装扩展名→400）；流式处理；每用户 10 次/分 |
| POST `/api/upload/presign` | `{kind,name,size,contentType}` | 对象存储直传凭据；本地存储 `{supported:false}`。S3 返回 `{supported:true,key,publicUrl,contentType,expiresIn,uploadUrl,postUrl?,postFields?,preferredMethod?}`；**新客户端优先用 `postUrl`+`postFields` 发 POST multipart**（policy 签 `content-length-range=[1,类型上限]`，`file` 字段最后）；`uploadUrl` 是无长度约束的 PUT 兼容字段，仅供旧客户端 |
| GET `/uploads/<年>/<月>/<文件名>` | — | 静态文件。**必须登录**（Bearer 或同源 `mc_auth` cookie）；未登录 401、封禁 403；维护模式非管理员不可访问；`Cache-Control: private`。S3 模式新文件由桶/CDN 直出 |
| GET `/api/upload/meta?url=` | 本站对象存储 URL（≤1024 字符） | `{size}`（字节）。须登录；`Storage.Owns` 归属校验，拒绝任意 URL 与本地 `/uploads/`；对象键逐段校验，拒绝编码穿越、斜杠/反斜杠与隐藏段；由服务端向对象存储查询，不读正文；不可查询/上游失败返回 400/502；每用户 120 次/10 秒。供自动加载视频在不支持浏览器跨域 HEAD 的对象存储上确认大小 |
| GET `/api/conversations/:id/files` | — | `ConversationFile[]`（≤100，新→旧） |
| POST `/api/conversations/:id/files` | `{name, url, size}` | `ConversationFile`；`url` 须属本站存储 |
| DELETE `/api/files/:id` | — | `{ok:true}`；上传者本人或群主 |

群文件类型白名单：pdf / zip / txt / json / jpeg / png / webp / gif——**不含 html 与 svg**（防同源脚本执行）。

---

## 7. Web Push

| 方法 路径 | 请求 | 说明 |
|---|---|---|
| GET `/api/push/key` | — | `{enabled, key}`；未配置 VAPID 时 `enabled=false` |
| POST `/api/push/subscribe` | `{endpoint, p256dh, auth}` | `{ok:true}` |
| DELETE `/api/push/subscribe` | `?endpoint=` | `{ok:true}`；按 `user_id + endpoint` 限定 |

---

## 8. 插件

沙箱模型与 SDK 见 `docs/plugins/插件开发.md`；以下为 REST 面。

| 方法 路径 | 请求 | 响应 / 说明 |
|---|---|---|
| GET `/api/plugins` | — | `Plugin[]`（本人安装记录，倒序） |
| GET `/api/plugins/active` | — | `Plugin[]`（enabled 且未全局下架） |
| GET `/api/plugins/:id/code` | — | `text/javascript` 源码；global_disabled→403 |
| POST `/api/plugins/upload` | 字节流（`application/octet-stream`，≤1MB），`?lang=ts\|js` | `Plugin`（默认 enabled=false）；本人同名=升级覆盖（响应头 `X-Plugin-Updated: true`；权限 / `allowedHosts` 集合变化时另带 `X-Plugin-Perms-Changed: true`，前端须重新确认）；安装 / 升级写入审计（`plugin_install` / `plugin_update`）；TS 由服务端 esbuild 转译，语法错误→400 含行号 |
| POST `/api/plugins/from-url` | `{url}` | `Plugin`；服务端拉取前做 SSRF 检查；升级语义同 upload（含响应头与审计） |
| PATCH `/api/plugins/:id` | `{enabled}` | 更新后 `Plugin` |
| DELETE `/api/plugins/:id` | — | `{ok:true}` |
| GET `/api/server-plugins/pages` | — | `ServerPluginPage[]`；全站插件注册的页面（需登录） |
| ANY `/api/ext/:plugin/*path` | 由插件 manifest 定义 | 登录用户经服务端插件的动态接口；仅已启用的插件 |
| ANY `/api/ext-public/:plugin/*path` | 由插件 manifest 定义 | **免鉴权**；仅 `public:true` 的插件路由，独立限流 120/min |

### 8.1 服务端 AI 代理

| 方法 路径 | 请求 | 说明 |
|---|---|---|
| GET `/api/ai/status` | — | `{enabled, model?}`；是否配置 AI 代理 |
| POST `/api/ai/chat` | `{messages:[{role,content}], temperature?}` | `{content}`；密钥只在服务端，按用户限流 20/min；未启用→422 |

### 8.2 端到端加密（E2EE）

默认所有会话启用 E2EE（`conversations.e2ee_enabled` 默认 1，管理端全局开关 `e2ee.enabled` 默认开，显式设 `false` 时全部按明文处理）。消息密文以 `content` 前缀 `enc2.` 自描述（新消息携带 keyId，兼容 `enc1.`），**消息字段名零变更**。服务端以**方案 A 托管会话密钥**：成员取 `key` 即可直接收发，换设备无需口令身份；服务端/管理员因此具备解密能力。开关变化广播下行帧 `e2ee_state`。详细威胁模型与降级矩阵见设计文档 §13.28–§13.30。

| 方法 路径 | 权限 | 请求 / 响应 |
|---|---|---|
| PUT `/api/e2ee/identity` | 登录 | `{publicKey, backup}`：`publicKey` 为 base64url X25519（恰 32 字节），`backup` 为口令加密私钥 blob（≤8KB） |
| GET `/api/e2ee/identity` | 登录 | `{backup, publicKey, registered}`：取自己的备份与已注册公钥 |
| GET `/api/e2ee/identities?userIds=1,2` | 登录 | `{identities:{userId:publicKey}}`；批量取公钥（≤500） |
| GET `/api/e2ee/conversations/:id/key` | 会话成员 | `{enabled, key?, found, fromPublicKey?, wrappedKey?}`；`enabled` 时直接返回托管会话密钥 `key`（base64url 32B，缺失则自动生成并封存） |
| PUT `/api/e2ee/conversations/:id/keys` | 会话成员 | `{fromPublicKey, keys:[{toUserId,wrappedKey}]}`；`fromPublicKey` 须等于调用者已注册公钥，目标须为本会话成员 |
| PUT `/api/e2ee/conversations/:id` | 开启=会话成员；关闭=群主/管理员 | `{enabled}`：开关会话 E2EE；关闭不删密钥；写 `admin_audits` 并广播 `e2ee_state` |
| PUT `/api/e2ee/conversations/:id/protected-urls` | 会话成员 | `{urls:[]}`：加密会话引用的 `/uploads/` 地址加入孤儿 GC 保护集（≤100） |

降级口径：密文消息跳过敏感词 / chatcard 深校验 / 媒体归属；`@` 提及强制清空；会话列表密文末条返回 `lastMessageType:"encrypted"`、`lastMessagePreview:""`；消息搜索排除 `enc1.%` / `enc2.%`。客户端发送前用 CK 加密（AES-256-GCM，AAD `mc-e2ee|<convId>|<purpose>`，新消息用 `enc2.` + base64url(`[2][keyId 4 字节大端][nonce12][ct]`)，兼容 `enc1.`），接收遇 `enc1.` / `enc2.` 按 keyId 选密钥解密；加密失败不得降级明文；加密媒体消息需上报 `protected-urls`。以上接口共用按 UID 的 `e2ee` 限流（30 次/分）。

### 8.3 Agent 运行时与定时任务

| 方法 路径 | 权限 | 说明 |
|---|---|---|
| GET `/api/agents` | 登录 | `Agent[]`：我创建的 Agent（含提示词与配额） |
| POST `/api/agents` | 登录 | `{name, model?, systemPrompt?, avatarColor?, ratePerMin?, dailyLimit?, maxTokens?}` → `Agent`；name 1–30 且同 owner 唯一 |
| GET `/api/agents/:id` | owner | `Agent`；非 owner 404 |
| PATCH `/api/agents/:id` | owner | 可选字段 + `enabled?` → `Agent` |
| DELETE `/api/agents/:id` | owner | `{ok:true}`；软删除（停用并从所有会话解绑），历史消息保留发送者快照 |
| GET `/api/conversations/:id/agents` | 会话成员 | `AgentBrief[]`：已绑定且启用的 Agent |
| POST `/api/conversations/:id/agents` | 会话成员 | `{agentId}` → `{ok:true}`；只能绑定自己创建的 Agent，成功后广播 `conv_change{meta:true}` |
| DELETE `/api/conversations/:id/agents/:agentId` | Agent owner / 群主或管理员 | `{ok:true}`；解绑不删历史消息 |
| GET `/api/conversations/:id/agent-runs?limit=20` | 会话成员 | 最近 Agent 运行记录（含 `status=running` 的续读入口） |
| GET `/api/conversations/:id/agent-runs/:runId?afterSeq=` | 会话成员 | `{run, events}`：按 `(runId, seq)` 重放流式事件 |
| GET `/api/agents/:id/audits?limit=` | owner | `{audits: AgentAudit[]}`；只返回哈希不返回正文 |
| GET `/api/agents/:id/audits/verify` | owner | 校验 append-only 哈希链 → `{ok, count, brokenAt?}` |
| GET `/api/agent-workflows?convId=` | 登录 | `AgentWorkflow[]`（当前用户创建） |
| POST `/api/agent-workflows` | 登录 | `{name,agentId,convId,prompt,intervalMinutes,enabled?}` → `AgentWorkflow`；interval 5–10080 分钟，须为会话成员且 Agent owner 并已绑定 |
| PATCH `/api/agent-workflows/:id` | owner | `{name?,prompt?,intervalMinutes?,enabled?}` → `AgentWorkflow` |
| DELETE `/api/agent-workflows/:id` | owner | `{ok:true}` |

- Agent 调用只走 WS `agent.invoke` / `agent.cancel` / `agent.approve`，不提供 REST 发消息接口；E2EE 会话拒绝服务端 Agent（前端走浏览器端侧 Agent）。
- 工具：`conv_search`（只读自动执行）、`conv_send`（写，需审批）、`sandbox_echo`（经审批由独立 `agentd` 进程执行）、MCP 工具 `mcp_<server>_<tool>`（一律 external/write 需审批）。

---

## 9. 管理后台（`role=admin`，403 拦截）

### 9.1 概览与用户

| 方法 路径 | 请求 | 说明 |
|---|---|---|
| GET `/api/admin/stats` | — | `{users, conversations, messages, plugins, online, uptimeSeconds, goVersion}` |
| GET `/api/admin/users` | `?page=&pageSize=&kw=&role=&status=` | `{users: AdminUserRow[], total, page, pageSize}` |
| GET `/api/admin/users/:id` | — | `{user, stats:{conversations,messages,plugins}, online}` |
| **PATCH** `/api/admin/users/:id` | `{nickname?, email?}` | `{user}`；规范资源端点。管理员可编辑普通用户，非站长不能编辑管理员 / 站长；邮箱唯一，改后需重新验证 |
| PUT `/api/admin/users/:id` | 同上 | 兼容旧客户端（deprecated） |
| **PUT** `/api/admin/users/:id/ban` | `{days:0-3650, reason?}` | `{ok:true}`；0=永久；tv+1 并推 `kicked`（规范端点） |
| **DELETE** `/api/admin/users/:id/ban` | — | `{ok:true}`；解除封禁（规范端点） |
| **PUT** `/api/admin/users/:id/role` | `{role:"user"\|"admin"}` | `{ok:true, changed}`；仅站长可调用；降级最后一个管理员→403（规范端点） |
| **DELETE** `/api/admin/users/:id/sessions` | — | `{ok:true, wasOnline}`；仅断线不封禁（规范端点） |
| **POST** `/api/admin/users/:id/password-resets` | — | `{newPassword}`（随机 12 位；tv+1 强制下线；规范端点） |
| GET `/api/admin/users/:id/call-quota` | — | `{quota}`；用户本月语音 / 视频通话时长、剩余与合计（`quota` 含 `voice` / `video` / `remainingTotalSeconds` / `totalUnlimited`） |
| PUT `/api/admin/users/:id/call-quota` | `{limitMinutes?: >=-1, reset?:bool}` | `{quota}`；`0`=沿用站点默认、`-1`=不限、正数=语音月度上限（仅语音维度）；`reset=true` 清零本月已用并保留上限；写审计 `set_call_quota` |
| GET `/api/admin/call/stats` | — | `{voice, video}`；当前语音 / 视频通话中人数 |
| GET `/api/admin/call/connections` | — | `{connections: CallConnectionView[]}`；通话连接明细（`callId/mediaType/group/convId/userId/userName/peerId/peerName/fromUser*/toUser*/protocol/port/candidateType/relayKind/connectedAt`） |
| POST `/api/admin/call/drop` | `{scope:"all"\|"audio"\|"video", message?}` | `{ok:true, voice, video, operator}`；批量断开通话，被断开者收 `call.ended{reason:"admin"}` 与含管理员留言的 `notice`；写审计 `drop_calls` |
| POST `/api/admin/call/drop-conn` | `{callId, userId, message?}` | `{ok:true, operator}`；断开单条连接（单聊整路结束 / 群聊移除该成员），不存在 404；写审计 `drop_call_conn` |
| POST `/api/admin/disconnect-all` | `{message?}` | `{ok:true, conns}`；断开全部连接（WS + 语音 + 视频），客户端收 `disconnected` 后提示并自动重连；写审计 `disconnect_all` |
| POST `/api/admin/users/:id/ban` / `unban` / `kick` / `reset-password` / `role` | 同旧契约 | 旧动作端点（deprecated，保留兼容） |

> 命名、方法、状态码与废弃策略见 [RESTful 规范](RESTful规范.md)。

### 9.2 公告 / 审计 / 设置 / 邀请码

| 方法 路径 | 请求 | 说明 |
|---|---|---|
| **POST** `/api/admin/announcements` | `{content}`（1-1000 字） | `{ok:true, convId, messageId, recipients}`；写系统会话并 WS 全员推送（规范端点） |
| POST `/api/admin/announce` | 同上 | 旧动作端点（deprecated） |
| GET `/api/admin/audits` | `?page=&pageSize=` | `{audits, total, page, pageSize}`；操作审计倒序 |
| GET `/api/admin/outbox/failed` | `?limit=20`（上限 200） | `MessageOutbox[]`（脱敏：`{id,messageId,conversationId,clientMsgId,status,attempts,lastError,createdAt,updatedAt}`，不含成员快照与插件数据） |
| **POST** `/api/admin/outbox/:id/replay` | — | `{ok:true, replayed:true}`；仅 `failed` 行可重放，清零 attempts 重新入队，写审计 `outbox_replay`；非 failed 返回 `{ok:false,replayed:false}` |
| GET `/api/admin/settings` | — | 分域生效值；**密钥只给 hasXxx，永不回显**；`site` 含 `callEnabled/callForceRelay/callStunServers/callQuotaMinutes/callVideoQuotaMinutes/callVoiceGwUrl/hasCallVoiceGwSecret/callTurnUrl/callTurnUser/hasCallTurnPass/callSfuUrl/e2eeEnabled/mediaDomains` |
| PUT `/api/admin/settings` | `{smtp?, redis?, storage?, site?, chat?, upload?, security?, uploadRelayFallback?}` | `{ok:true, redisNeedsRestart, storageApplied}`；密钥留空=不改；SMTP 热生效，Redis 需重启；`call*` / `e2eeEnabled` / `mediaDomains` 不传保持原值；数值越界 400；写审计 |
| POST `/api/admin/settings/smtp/test` | `{to}` | `{ok:true}`；失败 400 含原始错误；写审计 |
| GET `/api/admin/invites` | — | `InviteCode[]` |
| POST `/api/admin/invites` | `{maxUses:1-1000, expiresDays:0-365, count:1-20}` | `InviteCode[]` |
| **PATCH** `/api/admin/invites/:id` | `{disabled}` | `{ok:true}`；停用不删除（规范端点） |
| POST `/api/admin/invites/:id/disable` | `{disabled}` | 旧动作端点（deprecated） |

### 9.3 站长转让

| 方法 路径 | 请求 | 说明 |
|---|---|---|
| **GET** `/api/admin/ownership-transfers` | — | `{incoming, outgoing, isOwner}`；规范端点 |
| **POST** `/api/admin/ownership-transfers` | `{toUserId}` | `{ok:true, transfer}`；仅站长，目标须为管理员（规范端点） |
| **PATCH** `/api/admin/ownership-transfers/:id` | `{status:"accepted"\|"rejected"\|"cancelled"}` | `{ok:true, transfer?}`；目标接受/拒绝，发起方撤回（规范端点） |
| **GET** `/api/admin/ownership-transfers/staff` | — | `{staff}`；候选管理员（规范端点） |
| GET `/api/admin/ownership/pending` / POST `transfer` / `respond` / `cancel` / GET `staff` | 同旧契约 | 旧动作端点（deprecated，保留兼容） |

### 9.4 存储 / 备份 / 在线更新

| 方法 路径 | 请求 | 说明 |
|---|---|---|
| GET `/api/admin/storage/stats` | — | `{files, bytes, referenced, orphans, orphanBytes}`；仅本地存储 |
| **DELETE** `/api/admin/storage/orphans` | `?dryRun=true\|false` | `{ok:true, dryRun, deleted, freedBytes}`；清理孤儿附件（规范端点） |
| POST `/api/admin/storage/gc` | `{dryRun?}` | 旧动作端点（deprecated） |
| GET `/api/admin/settings/storage/providers` | — | 服务商预设列表（AWS S3 / MinIO / 阿里云 OSS 等），供后台下拉 |
| POST `/api/admin/settings/storage/test` | 当前存储配置 | `{ok:true}`；`HEAD Bucket` 只读自检，不写对象；失败 400 不外泄密钥 |
| GET `/api/admin/backups` | — | `{backups: BackupFile[], dir}` |
| POST `/api/admin/backups` | — | `{ok:true, file}`；依赖 mysqldump |
| GET `/api/admin/update/status` | — | `{available, busy, phase, log, error?, version, commit, channel, repo?, progress, auto, deploy, settings, github, boot}`；`channel` = 更新通道 `stable`（稳定版）/ `beta`（尝鲜版预发行版）；`progress` = 下载进度 `{percent, phase, bytes, total}`；`auto` = 自动更新运行态 `{enabled, available, channel?, intervalMin, lastCheck?, lastTag?, upToDate, result?, lastError?, nextCheck?, triggeredTag?, skipReason?}`；`log` = 当前任务日志窗口 `{start,end,total,more,lines}` |
| GET `/api/admin/update/check?channel=stable\|beta` | — | `{upToDate, local, remote, remoteTag, remoteMsg, remoteNotes?, channel, prerelease?, assets?}`；`channel` 省略或非法时按站长持久化的更新通道（`DATA_DIR/logs/update-channel`）比较；稳定版查 GitHub `/releases/latest`，尝鲜版查 Release 列表取最新预发行版；说明截断 8KB；`assets` = `[{name, size, url, sha256?}]` |
| **POST** `/api/admin/update-jobs` | `{channel?}` | `{started:true}`；创建一次更新任务；`channel` = `stable`（稳定版）/ `beta`（尝鲜版预发行版）；仅 systemd 部署；写审计 `web_update`（规范端点） |
| POST `/api/admin/update/start` | 同上 | 旧动作端点（deprecated） |
| GET `/api/admin/update/log?before=&limit=` | — | 当前任务日志窗口 `{start,end,total,more,lines}`；默认最后 30 行，`before` 游标向前翻页，`limit` 默认 30、上限 100 |
| GET `/api/admin/update/jobs?limit=20` | — | `{jobs:[{id,trigger,mode,startedAt,endedAt?,result,fromSha?,toSha?,linesTotal,logFile}]}`；最近更新任务索引（新的在前），`limit` 默认 20、最多 50 |
| GET `/api/admin/update/jobs/:id/log?before=&limit=` | — | 历史任务日志窗口 `{start,end,total,more,lines}`；任务不存在返回 404 |
| **PUT** `/api/admin/update/channel` | `{"channel":"stable"\|"beta"}` | `{channel}`；切换更新通道偏好并落盘到 `DATA_DIR/logs/update-channel`（规范端点）；仅站长；审计 `web_update_channel` |
| **PATCH** `/api/admin/update-settings` | `{"channel":"stable"\|"beta"}` | `{channel}`；更新通道偏好的兼容端点（deprecated） |
| **PUT** `/api/admin/update/auto` | `{"password"}` | `{enabled:true}`；仅站长 + 校验当前登录密码（规范端点）；自动更新跟随当前更新通道 |
| **DELETE** `/api/admin/update/auto` | — | `{enabled:false}`；仅站长；降低权限方向无需密码（规范端点） |
| POST `/api/admin/update/mode` / `auto/enable` / `auto/disable` | 同旧契约 | 旧动作端点（deprecated，保留兼容） |
| GET `/api/admin/plugins` | `?page=&pageSize=` | 按 name 聚合 `{name, version, installCount, enabledCount, globalDisabled, createdAt}` |
| **PATCH** `/api/admin/plugins/:name` | `{disabled}` | `{ok:true, affected}`；立即对所有用户生效（规范端点） |
| **DELETE** `/api/admin/plugins/:name/installations` | `{userId?:0}`（可空） | `{ok:true, affected}`；物理删除安装记录（规范端点） |
| POST `/api/admin/plugins/global-disable` | `{name, disabled}` | 旧动作端点（deprecated） |
| POST `/api/admin/plugins/purge` | `{name, userId?:0}` | 旧动作端点（deprecated） |

### 9.5 服务端插件（全站 WASM / JSON manifest）

| 方法 路径 | 请求 | 说明 |
|---|---|---|
| GET `/api/admin/server-plugins` | — | 全站插件列表（按 name 聚合） |
| POST `/api/admin/server-plugins` | JSON manifest `{runtime:"json", ...}` | 安装 JSON manifest 插件；外部地址强制 HTTPS + `allowedHosts` + SSRF 防护 |
| POST `/api/admin/server-plugins/wasm` | 字节流 `.wasm`（≤8MB）+ manifest | 安装 WASM 插件（wazero WASI 沙箱） |
| PATCH `/api/admin/server-plugins/:id` | `{enabled}` | 启停全站插件 |
| DELETE `/api/admin/server-plugins/:id` | — | `{ok:true}` |

### 9.6 群聊管理（只读；详见 `docs/architecture/旧站迁移方案.md` §8）

| 方法 路径 | 说明 |
|---|---|
| GET `/api/admin/groups` | 全站群列表（分页） |
| GET `/api/admin/groups/:id` | 群详情（成员 / 公告 / 统计） |
| GET `/api/admin/groups/:id/messages` | 群消息（只读分页） |

---

## 10. 公开端点

| 方法 路径 | 说明 |
|---|---|
| GET `/api/health` | `{"status":"ok"}`；探活 |
| GET `/api/site` | 站点公开配置：`{name, allowRegister, maintenanceMode, maintenanceMessage, requireInviteCode, requireEmail, requireEmailVerify, maxMessageLength, recallMinutes, maxGroupMembers, maxImageMB, maxAudioMB, maxFileMB, maxVideoMB, uploadRelayFallback, call:{enabled,configured}, e2eeEnabled, mediaDomains}`；`call.enabled` 只用于前端判断是否显示通话入口，`call.configured` 表示是否已配置任一通话服务器，**不含 TURN 凭据与 SFU 地址**；`mediaDomains` 为外部媒体域名白名单（空数组=不信任任何外部域名）；维护模式下仍可用 |
| GET `/api/metrics` | Prometheus 文本格式；`METRICS_TOKEN` 非空时需 Bearer |

### 10.1 旧站数据迁移（免鉴权，一次性票据）

| 方法 路径 | 请求 | 说明 |
|---|---|---|
| POST `/api/migrate/preview` | 旧站导出的 JSON | 预览解析结果（用户 / 会话 / 消息数量与冲突），不落库 |
| POST `/api/migrate/start` | `{...}` | 开始迁移，返回票据 |
| POST `/api/migrate/tick` | `{ticket}` | 分批推进，返回进度 |
| POST `/api/migrate/complete` | `{ticket}` | 完成并建号；与 `complete-existing` 二选一 |
| POST `/api/migrate/complete-existing` | `{ticket, username, password}` | 完成并关联已有账号 |

以上端点独立限流（120/min）。详见 `docs/architecture/旧站迁移方案.md`。

---

## 11. WebSocket（`/ws`）

### 11.1 连接与生命周期

- 握手：`GET /ws?token=<JWT>`（`?token=` 优先，缺失回退同源 `mc_auth` cookie）；校验签名 / tv / 封禁 / **Origin 白名单**（`FRONTEND_URL`，无 Origin 的非浏览器客户端放行）；失败 401/403/503 直接关闭
- 维护模式：非管理员握手直接 503 `{"error":"站点维护中","maintenance":true}`
- 心跳：客户端 25s 发 `{"type":"ping"}` → 服务端立即回 `{"type":"pong"}`；读超时 60s 断开
- **每一帧**路由前统一复核封禁与 tv（不通过回 `error` 帧并断开）
- 上行帧字节上限 64 KB；tv 变化 / 封禁 / 站长重置密码 → 推 `kicked` 后关闭

### 11.2 上行帧（客户端 → 服务端，含一对一 / 群聊通话信令与 Agent 帧）

| type | 载荷 | 说明 |
|---|---|---|
| `chat` | `{convId, clientMsgId, content, msgType?, replyToId?, mentions?, forwarded?}` | 发消息；每用户 20 条/分；`client_msg_id` 唯一索引幂等（重复回放原帧）；成员/封禁/敏感词/长度校验；媒体类 content 须为本站存储地址；`chatcard` 的 content 是快照 JSON（≤12000 字符），快照内敏感词与媒体 URL 同样校验 |
| `typing` | `{convId}` | 正在输入（转发给在线成员） |
| `read` | `{convId, upToId}` | 已读回执（清未读，游标只前进） |
| `recall` | `{messageId}` | 撤回；仅本人、`recallMinutes` 内（后台可配 0=关闭）；unread 回退、广播 `recall` |
| `edit` | `{messageId, content}` | 编辑；仅本人、创建后 5 分钟内、未撤回的 `text`；敏感词与长度同发消息 |
| `reaction` | `{messageId, emoji, action:"set"\|"remove"}` | 每人每条最多一个表情；广播增量 |
| `delivered` | `{messageId}` | 单聊送达回执（只转发给发送者） |
| `call.invite` | `{callId, toUserId, mediaType, convId?}` | 发起通话（在线+好友/同会话校验；忙线回 `call.busy`） |
| `call.accept` / `call.reject` | `{callId}` | 被叫接听（幂等）/拒绝 |
| `call.offer` / `call.answer` | `{callId, sdp}` | SDP 交换；**不带 toSid**，服务端按 callId 推导目标设备 |
| `call.ice` | `{callId, candidate}` | trickle ICE（单 candidate 一帧） |
| `call.hangup` | `{callId}` | 挂断；双方收 `call.ended` |
| `call.usage` | `{callId, seconds}` | 通话中每 15s 上报已用秒数；挂断结算时去重（配额另见 `POST /api/call/usage`） |
| `call.switch` | `{callId, mediaType:"audio"\|"video"}` | 任一方发起语音 ↔ 视频切换；校验双方目标维度额度，按旧媒体类型结算；广播 `call.switched` |
| `call.video-state` | `{callId, video:boolean}` | 上报本端摄像头 / 屏幕共享状态；对端收 `call.peer-state`（双方关闭超 60s 自动转语音、任一方开启自动转视频） |
| `call.transport` | `{callId, protocol:"udp"\|"tcp"\|"", port, candidateType, relayKind:"turn"\|"sfu"\|"none"\|""}` | 通话中每 3s 上报媒体传输信息，供后台「通话管理」展示（SFU 按 tcp/443 上报） |
| `call.diag` | `{callId, phase:"retry"\|"final", attempt, reason, hasRelay?, relayMs?, score?}` | SFU 连接失败重试进度 / 最终诊断（最多重试 10 次），仅转发给对端，不落库 |
| `call.group.join` | `{callId, convId, mediaType:"audio"}` | 发起或加入群聊语音通话（仅群会话；每会话同时一路、上限 32 人；单人 60s 无人加入自动结束） |
| `call.group.leave` | `{callId}` | 离开群通话；广播新成员快照并结算时长 |
| `call.group.offer` / `call.group.answer` | `{callId, toUserId, sdp}` | 群通话成员间定向 SDP 交换 |
| `call.group.cand` | `{callId, toUserId, candidate}` | 群通话成员间定向 ICE candidate |
| `call.group.relay` | `{callId}` | 任一成员连接失败时请求全员切中继并重建连接（广播 `call.group.relay`） |
| `call.group.invite` | `{callId, toUserId}` | 邀请群成员加入当前群通话（被邀请人收 `call.group.invite` 提示） |
| `agent.invoke` | `{convId, agentId, clientMsgId, content}` | 触发 Agent：content 先按普通 `chat` 规则落库广播，再启动流式 run；同一 `clientMsgId` 幂等回放 |
| `agent.cancel` | `{convId, runId}` | 取消运行中的 Agent（触发者本人或群主/管理员）；未落库的部分回复丢弃 |
| `agent.approve` | `{convId, approvalId, decision:"approve"\|"reject"}` | 审批写/外部工具（触发者本人或群主/管理员）；重复点击幂等；2 分钟超时后不执行 |
| `ping` | — | 心跳 |

### 11.3 下行帧（服务端 → 客户端，含一对一 / 群聊通话信令与 Agent 帧）

| type | 载荷 | 时机 |
|---|---|---|
| `message` | 完整消息体（含 `replyTo` 摘要与 `mentions`，无需回查） | 新消息（成员 fan-out；未读接收者另推 `conv_change`） |
| `conv_change` | `{convId, lastMessage…, unread…}` | 会话变更（新消息/公告/成员变化） |
| `typing` | `{convId, userId}` | 对方正在输入 |
| `read` | `{convId, userId, upToId}` | 成员已读 |
| `recall` | `{messageId, convId, recalledAt}` | 撤回（服务端时间，客户端提示展示 3 分钟后移除） |
| `message_update` | `{id, convId, content, editedAt}` | 编辑成功 |
| `reaction` | `{messageId, convId, emoji, userId, action}` | 表情增量 |
| `message_delivered` | `{messageId, convId, userId}` | 单聊送达 |
| `message_admin_deleted` | `{messageId, convId}` | 管理删除 |
| `e2ee_state` | `{convId, enabled, byUserId}` | 会话 E2EE 开关变化；其他端同步开关并清理本地会话密钥缓存 |
| `agent_start` | `{convId, runId, agentId, clientMsgId, seq:0, startedAt}` | Agent 流式开始 |
| `agent_delta` | `{convId, runId, seq, text}` | 增量片段（服务端 250ms/512B 聚合）；按 `(runId, seq)` 去重拼接 |
| `agent_end` | `{convId, runId, messageId, seq, endedAt}` | 成功结束；最终回复同时以普通 `message` 帧广播 |
| `agent_tool_call` | `{convId, runId, approvalId?, tool, risk, argsSummary, seq}` | 工具调用；只读工具无 `approvalId`，写/外部工具带审批 id |
| `agent_approval` | `{convId, runId, approvalId, status, expiresAt?, seq}` | 审批状态：`pending` 需人类决策，`approved/rejected/timeout/canceled` 为终态 |
| `agent_error` | `{convId, runId?, agentId?, clientMsgId?, seq?, messageId?, reason}` | invoke 级失败（无 runId）或 run 级失败/取消/超时 |
| `presence` | `{userId, online}` | 好友上下线 |
| `user_change` | `{userId, nickname, avatar, avatarColor}` | 资料变更（就地更新，无需刷新） |
| `kicked` | `{reason}` | 强制下线（封禁/重置密码/登出其他设备） |
| `call.incoming` | `{callId, fromUserId, fromSid, nickname?, avatar?, mediaType}` | 来电（响铃 60s）；`fromSid` 仅供展示，回信令不需要它 |
| `call.accepted` | `{callId, fromSid}` | 被叫已接听（主叫据此发 offer） |
| `call.rejected` / `call.busy` | `{callId}` | 被拒 / 对方忙 |
| `call.offer` / `call.answer` | `{callId, sdp}` | 对端 SDP |
| `call.ice` | `{callId, candidate}` | 对端 ICE candidate |
| `call.sfu` | `{callId, token}` | SFU 短期房间令牌（绑定 `callId` 与用户，HMAC 签发）；视频通话走 SFU 或强制中继回落 SFU 时下发 |
| `call.switched` | `{callId, mediaType, by}` | 通话已切换媒体类型（`by` 为发起切换的用户 id） |
| `call.peer-state` | `{callId, video}` | 对端摄像头 / 屏幕共享状态（用于自动切换媒体类型） |
| `call.diag` | `{callId, fromUserId, phase, attempt, reason, hasRelay?, relayMs?, score?}` | 对端 SFU 连接失败重试 / 最终诊断，双方据此判定责任方 |
| `call.ended` | `{callId, reason?}` | 通话结束（`hangup` / `timeout` / `disconnect` / `error` / `rejected` / `accepted-elsewhere` / `admin`）；管理员批量断开时另附 `notice` |
| `call.group.state` | `{callId, convId, mediaType, members:[{userId,nickname,avatar?}]}` | 群通话成员快照（加入 / 离开 / 断线后广播） |
| `call.group.peer` | `{callId, convId, fromUserId, peerType:"offer"\|"answer"\|"cand", sdp?, candidate?}` | 群通话成员间定向信令 |
| `call.group.relay` | `{callId}` | 通知全员切换中继并重建连接 |
| `call.group.ended` | `{callId, reason?}` | 群通话结束（`timeout` / `admin` / `disconnect` 等） |
| `call.group.invite` | `{callId, convId, convName, inviterId, inviterName, mediaType}` | 群通话邀请提示（被邀请人可加入或忽略） |
| `notice` | `{level?, message}` | 管理员留言提示（如批量断开连接 / 通话）；`level` 取 `info` / `warning` |
| `disconnected` | `{message?}` | 管理员断开全部连接；客户端提示后自动重连、不退出登录 |
| `server_restart` | `{message}` | 服务即将重启，所有在线连接会被断开 |
| `error` | `{reason, clientMsgId?}` | 业务拒绝（校验失败等；带 clientMsgId 时前端把乐观消息标失败） |

---

## 12. 错误码汇总

| 状态码 | 语义 | 典型 `error` 文案 |
|---|---|---|
| 400 | 参数/业务校验失败 | `请输入关键词`、`内容需为 1-N 个字符`、`文件类型不符合` |
| 401 | 未登录 / token 失效 | `登录已过期，请重新登录`（前端统一跳登录页） |
| 403 | 越权 / 封禁 / 维护 | `账号已被封禁：<原因>`、`没有权限执行此操作` |
| 404 | 资源不存在 | `会话不存在，无法发送消息` |
| 409 | 状态冲突 | `用户名已被占用`、`对方已是好友或申请中`、`你已在群中`、`邮箱已被绑定` |
| 413 | 体积超限 | `插件文件超过 1MB` |
| 422 | 业务规则不允许 | `不能添加自己为好友`、`超过 2 分钟，无法撤回`、`群主不能退群，请先转让` |
| 429 | 限流 | `操作过于频繁，请稍后再试` |
| 500 | 内部错误 | `服务器开小差了，请稍后再试`（真实原因只进日志） |
| 503 | 依赖不可用 / 维护 | `站点维护中`、`站点要求邮箱验证但邮件服务未配置` |

限流统一返回 429；登录失败不泄露账号是否存在（文案恒定）；500 的真实原因只写日志，不进响应体。

---

## 13. 实体形状速查

与 `web/src/types/proto.ts` 完全一致，完整定义见该文件与 `docs/backend/后端需求规格.md` §3.1：

```
User                { id, username, nickname, avatarColor, avatar?, avatarThumb?, email?, role:"user"|"admin", bannedUntil?, banReason? }
User 摘要            { id, username, nickname, avatarColor, avatarThumb?, avatar? }
Conversation        { id, type:1|2|3, name, avatar?, peer?, ownerId, memberCount, lastMessageId, lastMessageAt,
                      lastMessagePreview, lastMessageType, lastReadMessageId, unreadCount, pinned, muted,
                      archived?, muteAll?, mentionUnread, announcement, announcementAt, announcementBy }
ConversationMember  { userId, role:"owner"|"admin"|"member", mutedUntil?, joinedAt, user:User摘要 }
Message             { id, conversationId, senderId, senderKind?:"user"|"agent", senderAgentId?,
                      senderAgentName?, senderAgentAvatarColor?, clientMsgId, msgType, content, isRecalled,
                      recalledAt, editedAt, replyToId?, replyTo?, mentions?, forwarded?, reactions?,
                      adminDeletedAt?, createdAt }
FriendItem          { id, friend:User摘要, status:0|1|2, createdAt }
Plugin              { id, name, version, description, permissions[], allowedHosts[], enabled, globalDisabled, installedBy, createdAt }
Agent               { id, ownerId, name, avatarColor, model, systemPrompt?, enabled, ratePerMin, dailyLimit, maxTokens, createdAt }
AgentBrief          { id, ownerId, name, avatarColor, enabled }
AgentRun            { id, convId, agentId, userId, triggerMessageId, status:"running"|"done"|"failed"|"canceled"|"timeout",
                      lastSeq, error?, messageId?, startedAt, endedAt? }
AgentRunEvent       { seq, kind:"delta"|"tool_call"|"approval"|"error", text?, payload?, createdAt }
AgentAudit          { id, runId, agentId, conversationId, actorId, action, risk, status, prevHash, hash, inputHash, outputHash, detail, createdAt }
AgentApproval       { id, runId, agentId, conversationId, requesterId, tool, risk, status:"pending"|"approved"|"rejected"|"timeout"|"canceled", decidedBy?, createdAt, decidedAt?, expiresAt? }
AgentWorkflow       { id, ownerId, agentId, convId, name, prompt, intervalMinutes, enabled, nextRunAt, lastRunAt?, lastError?, createdAt }
SearchHit           { messageId, conversationId, convType, convName, senderId, senderNickname, msgType, content, createdAt }
```

> `Conversation.type`：1=单聊、2=群聊、3=系统公告会话（不入会话列表展示）。
> `Message.msgType`：内置 `text` / `image` / `audio` / `sticker` / `video` / `chatcard`（合并转发卡片快照）/ `call`（通话记录，`content` 为 `{peerId, mediaType, seconds, callerName}` 快照 JSON），其余为插件自定义类型（≤32 字符，`^[a-z0-9_-]+$`）。

> 语音 / 视频通话部署与端口见 [语音视频通话服务器配置](../ops/语音视频通话服务器配置.md)；信令语义与配额规则见 [后端需求规格 §3.3.1](后端需求规格.md)。
