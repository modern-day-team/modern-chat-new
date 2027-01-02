# 客户端接入指南

> 适用：Web（`web/`）、桌面端（`Modernchat-desktop`，Tauri 2）、移动端（`Modernchat-mobile`，Kuikly/KMP）、以及 SSO / Hub 等需要调用主站接口的组件。
> 接口契约以 `docs/backend/后端需求规格.md` 为准，本文只讲**跨端接入的共同约定与踩坑**。

## 1. 服务端地址与来源登记

所有端统一访问同一后端，REST 前缀 `/api`，WebSocket `/ws`，附件 `/uploads`。

- 浏览器内核的端（Web、Tauri WebView）会带 `Origin`，必须在服务端 `FRONTEND_URL`（逗号分隔）里登记自己的来源，否则 **WS 握手被拒、REST 跨源请求被浏览器拦截**。典型值：
  - Web dev `http://localhost:5173`；Web 生产站点同源或 `https://chat.example.com`
  - Tauri 开发 `http://localhost:1420`（`tauri.conf.json` 的 `devUrl`）
  - Tauri 生产 `tauri://localhost` / `https://tauri.localhost`（Windows 用后者）
  - Kuikly H5 调试 `http://localhost:5173` 之类
- 无 `Origin` 的原生客户端（Android 端 Kuikly/KMP 网络栈、Go 程序）不受 Origin 白名单约束，但仍必须携带合法 JWT。
- `FRONTEND_URL` 同时是找回密码链接前缀，**不要只填一个地址导致其他端邮件链接跳错站**。

## 2. 登录与令牌

- 密码登录 `POST /api/auth/login {username,password}` → `{token,user}`；账号开启 2FA 时先返回 `{twofa:true,ticket,method}`（`method` 为 `app`/`email`），再 `POST /api/auth/2fa/verify {ticket,code}` 换 token（每票据 5 次校验尝试；邮箱方式可先 `POST /api/auth/2fa/email-code {ticket}` 发码，发码不消耗校验次数）。
- 桌面端推荐扫码登录：`POST /api/auth/qr/start` → `{token, expiresAt, bind}`，把 `https://<站点>/app/qr/<token>` 渲染成二维码 → `POST /api/auth/qr/status {token, bind?}` 轮询（2.5s 一次）→ confirmed 时拿到 token；手机端 `POST /api/auth/qr/confirm {token}` 授权。票据一次性消费（首个成功轮询取走，重试拿不到），轮询请用 POST body 避免进访问日志。**账号开启 2FA 时 confirmed 响应带 `{twofa:true,ticket,method}` 而不带 token**，需继续 `POST /api/auth/2fa/verify {ticket,code}` 才能拿到登录态。
  - **二维码载荷格式**：`https://<站点>/app/qr/<票据>`（票据是 `start` 返回的 `token`，256 位随机）。桌面端可用 `VITE_QR_BASE` 指定站点前端地址，默认取 API 根地址；**手机端扫描后只需取 URL 最后一段作为票据**，不必真的打开该 URL。
  - **发起方绑定（`bind`）**：`start` 同时生成随机 `bind`，浏览器路径写入 `mc_qr_bind` HttpOnly Cookie（作用域 `/api/auth/qr`、`SameSite=Lax`），响应体也返回 `bind`。`status` 校验 Cookie 或 body `bind` 任一命中，缺失/不匹配一律作废返回 `expired`。**Tauri 桌面端与原生端跨站访问无法依赖 Cookie，必须把 `start` 得到的 `bind` 在每次 `status` 请求 body 回传**（保存在内存，不落 URL/日志）。
  - **状态机**：`pending`（待确认）/ `confirmed`（带 `token` 与 `user`；开启 2FA 时改为带 `twofa:true,ticket,method`）/ `expired`（5 分钟过期、已消费或绑定校验失败）；过期后桌面端应重新 `start`。`confirm` 需手机端有效 JWT，票据无效返回 400。
  - **已落地实现**：`Modernchat-desktop` 的 `src/hooks/useQrLogin.ts` / `src/components/QrLogin.tsx`（生成 + 轮询 + `bind` 回传 + 2FA 第二因子）；`Modernchat-mobile` 的 `shared/src/commonMain/kotlin/com/modernchat/mobile/pages/QrLoginPage.kt`（我的 → 扫码确认：相机扫描 或 粘贴二维码链接/票据，仅调用 `confirm`、不轮询 `status`）。新端接入可照此口径。
  - **E2EE 兼容**：核心默认对所有会话开启 E2EE（`enc1.`/`enc2.` 信封）。客户端应通过 `GET /api/e2ee/conversations/:id/key` 取托管会话密钥（响应 `key`/`keyId` 与历史版本 `keys:[{keyId,key}]`，均为 base64url 32B；会话/全局关闭后仍会只读下发已有 key 供历史解密）。`enc1.` 固定用当前/历史 CK 尝试；`enc2.` 格式为 `enc2.` + base64url(`[ver=2][keyId 4 字节大端][nonce12][ciphertext+tag]`)，按 keyId 在 `keys` 中选密钥，AAD 仍为 `mc-e2ee|<convId>|<purpose>`；发送新消息使用当前 `keyId` 的 `enc2.`（或兼容 `enc1.`），加解密用 `AES-256-GCM`；加密失败不得降级明文。仅文字/chatcard 等文本类消息加密；图片/语音/视频/文件消息正文为明文 URL，不参与端到端加密。「加密会话 + 非加密能力客户端」组合下，Web/已适配端发出的是密文，未适配端只能展示占位而不能当明文渲染。
    - **密钥轮换**：`POST /api/e2ee/conversations/:id/rotate` 轮换当前密钥后，服务端广播 `e2ee_state`，客户端应清空该会话密钥缓存并重新取回 `keys` 列表；历史 `enc1./enc2.` 消息用对应 keyId 或历史 CK 回退解密。
    - **解密重试与 pending（2026-12-19 核心 #181–#184；2026-12-20 优化）**：密钥拉取 / 账号解锁可能比消息到达晚几毫秒，客户端不要首次失败就闪「无法解密」。开始解密时先显示 `正在解密…` 占位，对**取钥阶段失败**做短退避重试（核心当前 `DECRYPT_RETRY_DELAYS=[100,250,450,650]`，最多 5 次尝试）；**密钥已就绪后 GCM 解密失败**属于确定性失败（密文损坏/密钥不匹配），直接落到「无法解密的加密消息」占位，不再空等退避。编辑帧同样按此口径。
- SSO 场景：`GET /api/auth/sso/start?redirect=` 跳聚合中心 → `callback` 回跳 → `POST /api/auth/sso/exchange {ticket}` 换 token；若账号开启 2FA，exchange 返回 `{twofa:true,ticket,method}`，必须继续 `POST /api/auth/2fa/verify {ticket,code}` 才能拿到 token。
- **Hub 作为 OAuth Provider（2026-11-23 已落地）**：项目组的统一登录中心是 Hub（`Modernchat-Hub`），不是 SSO 服务本身。本站作为 OAuth 客户端零代码改动，只需配置：
  - `SSO_HUB_URL` = Hub 对外基址（如 `https://hub.example.com`）
  - `SSO_CLIENT_ID` / `SSO_CLIENT_SECRET` = Hub 概览页管理员注册的客户端凭据（secret 仅显示一次）
  - `SSO_SITE_URL` = 本站对外地址，`SSO_APP_BASE` 默认 `/app`
  - 五项（`SSO_*` 四项 + `JWT_SECRET`）全非空才启用 SSO；未配齐时 `GET /api/auth/sso/status` 返回 `enabled:false`，登录页不展示 SSO 入口
  - Hub 侧端点：`GET /oauth/authorize`（需 Hub 登录态）、`POST /api/oauth/token`（JSON body 无 `grant_type`）、`GET /api/oauth/userinfo`；回调地址须精确注册，授权码 5 分钟一次性、令牌 24 小时。本站按 `username`+`email` 关联或新建账号。
- 令牌存储：
  - **必须用 `Authorization: Bearer <token>` 调 REST**。REST 中间件只认 Bearer，不认 cookie（避免 CSRF）；cookie `mc_auth` 仅用于浏览器加载 `/uploads` 图片/视频与 WS 握手回退。
  - Web 端存 `localStorage`（键 `mc_token`）；桌面/移动端存平台安全存储（Tauri 用系统钥匙串，Android 端用平台安全存储），**不要写进日志、崩溃报告或 URL**。
  - JWT 有效期 7 天；改密 / 重置 / 封禁 / `logout-others` 会让 `token_version` 失效，401 时清本地 token 并回登录页。
- 退出：`POST /api/auth/logout` 只清 cookie，不吊销 JWT；主动全端下线用 `POST /api/me/logout-others`（当前设备也需重新登录）。单设备下线用 `DELETE /api/me/sessions/:id`。

## 3. 客户端标识与会话管理

- 已登录请求可带以下请求头（均可选、≤32 字符，非法值忽略）：
  - `X-Client-Platform`：`web` | `desktop` | `mobile` | `tablet` | `other`
  - `X-Client-Type`：细分类型，如 `tauri` / `kuikly-android` / `kuikly-h5` / `browser`
  - `X-Client-Version`：应用版本，如 `0.1.0`
- 每个 JWT 含 128 位会话 ID `sid`。首次请求时服务端按请求头落库，之后只刷新活跃时间。`GET /api/me/sessions` 列出全部会话，`DELETE /api/me/sessions/:id` 撤销单条（该 token 立即失效并踢掉其 WS）。
- WS 握手也支持 `?platform=&clientType=&appVersion=`，用于扫码登录等"先拿 token 后报标识"的场景。
- 设置页里应提供会话列表入口（L3，低频、仅本人）：展示平台、版本、IP、最近活跃时间，支持"退出此设备"。

## 4. WebSocket 实时链路

- 连接 `GET /ws?token=<JWT>`；cookie 回退仅用于浏览器。浏览器来源必须在 `FRONTEND_URL` 白名单内。
- 进入主界面后建立连接；25s 发 `{"type":"ping"}`，服务端回 `pong`（读超时 60s）。
- 帧格式见 `web/src/types/proto.ts` 的 `ClientFrame` / `ServerFrame`——**这是前后端唯一口径**，各端类型定义须逐字段对齐，不要凭猜测构造。
- 幂等：发送文本消息必须带 `clientMsgId`（UUID）；重连后用游标 `/api/conversations/:id/messages?afterId=` 补齐增量。
- 已读补齐：实时 `read` 帧只在 `MarkRead` 生效时广播，断线 / 重启期间错过的帧无法恢复；进入会话或重连后调用 `GET /api/conversations/:id/read-cursors`（返回 `{cursors:{"<userId>": lastReadMessageId}}`）合并历史游标，实时状态仍以 `read` 帧为准。
- 通话：一对一与群聊通话信令帧（`call.*` / `call.group.*`）、配置与配额接口（`GET /api/call/config`、`GET /api/call/quota`、`POST /api/call/usage`）及通话记录消息（`msgType=call`，`content` 为 `{peerId, mediaType, seconds, callerName}`）均以 `proto.ts` 与后端需求规格 §3.3.1 为准；凭证（TURN / SFU 令牌）只在登录后的响应里下发。
- 收到 `kicked` 帧表示被强制下线（封禁 / 重置密码 / 会话撤销），清 token 回登录页。
- 后台刷新保留旧数据，不得切回 loading 空态；WS 事件优先局部更新。

## 5. 版本协商

`GET /api/client/version?platform=&clientType=&appVersion=`（免鉴权）返回 `{version,minVersion,upgradeRequired,message?}`。各端启动时调用：当 `upgradeRequired=true` 时提示用户升级（不强制阻断，避免旧端在离线发布期集体不可用）。`minVersion` 来自服务端 `MIN_CLIENT_VERSION`，未配置时永远为 false。

## 6. 上传与附件

- 上传走 `POST /api/upload?kind=image|audio|video|file|sticker`，multipart 字段名 `file`；不要设 `Content-Type`（让运行时补 boundary）。
- 附件读取 `/uploads/...` 必须登录：浏览器 `<img>/<video>` 依赖同源 HttpOnly cookie，原生端用 Bearer。**消息正文里的图片禁止懒加载**（虚拟列表测量依赖真实高度）。
- 服务端按文件头判真实类型；各端压缩后再上传可省带宽（Web 端图片最大边 1600 / webp）。

## 7. 多端一致性检查清单

1. REST 形状与 `docs/backend/后端需求规格.md` §3.2 对齐，错误体统一 `{"error":"中文"}`，401 统一清 token。
2. WS 帧与 `proto.ts` 逐字段对齐；`clientMsgId` 幂等；重连增量补齐；已读状态用 `read-cursors` 补齐。
3. i18n 中英双语文案同步；服务端中文错误由 `errors.ts` 映射。
4. 界面入口遵循信息架构三层（L1 主界面 / L2 详情面板 / L3 设置页），新入口先判层再放。
5. 版本更新后跑一遍：登录 → 会话列表 → 发消息 → 刷新 → 断线重连 → 附件加载；接入了通话的端再验证发起 / 接听 / 挂断与配额提示。
