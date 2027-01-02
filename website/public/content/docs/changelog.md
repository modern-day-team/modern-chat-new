# 更新日志

本文件记录 ModernChat 的重要变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

已发布版本在此仅保留摘要（分类 + 主题要点）与归档链接，完整记录按版本存放在 [docs/changelog/README.md](docs/changelog/README.md)；`[未发布]` 保留完整条目，发版时再归档。

> 项目当前处于 `0.x` 阶段，`0.MINOR.PATCH` 中 MINOR 递增表示可能不兼容的变更。

---

## [未发布]

> **本次更新摘要**（含 Kimi Code 前期完成的通话系列改动 PR #271–#291，以及随后 11 轮修复 PR #292–#302）
> - **通话体验**：后台新增「通话管理」页签（连接明细 + 逐条/批量断开）；语音/视频时长按维度独立限额、管理端显示「无限制」；通话窗口可拖动/调大小/独立小窗，支持屏幕共享与语音↔视频切换；视频画质三档（默认 360P / 可切 720P / 管理员 1080P）并按网络环境自动升降档；通话记录与路线展示，记录改用发起方名称（callerName）并可点击再次发起。
> - **中转与成功率**：视频通话接入 SFU（按通话房间令牌隔离）；开启强制中继时语音也统一走 SFU 服务器中转；配置接口静默重试 + 服务端 TURN 凭据缓存；SFU 通道修复 RTCP / NACK / 关键帧请求，失败自动重试 10 次，只有全失败才弹出按原因归责的提示卡片。
> - **稳定性与安全**：修复 SFU 远端黑屏、画面卡顿延迟、双份声音、接听 60 秒误报「无人接听」、手机挂断按钮溢出、语音网关并发阻塞与偶发超时；E2EE 解密卡住与引用密文/引用「无法解密」修复；托管密钥 v2 封装与主密钥环轮换；插件链路加固与内核分层重构。
> - **账号与界面**：修复多端 / 多标签页刷新掉登录与首屏「加载会话失败」（401 只认当前令牌、自动重试）；浮层层级、tooltip 定位、品牌图标、移动端布局与全站 UI 打磨。

### 新增

**视频通话画质档位与自适应**：默认 360P、可手动切到 720P，管理员 / 站长额外支持 1080P，并可按网络环境自动升降档
- **三档画质**：360P（640×360@24fps，码率上限 800 kbps，默认档）、720P（1280×720@30fps，1.5 Mbps，普通用户可切换的最高档）、1080P（1920×1080@30fps，3 Mbps，仅管理员 / 站长可选）。档位同时作用于采集约束（`getUserMedia` / `track.applyConstraints` 改分辨率与帧率）和视频发送码率上限（`RTCRtpSender.setParameters`，受限时以 `maintain-framerate` 优先保帧率），P2P 与 SFU（服务器中转）视频通话都生效；切换档位无需重新协商 SDP
- **自动画质（默认）**：以 360P 起步，每 4 秒从 `RTCPeerConnection.getStats()` 采样可用发送带宽、RTT、丢包率与编码器受限原因（`qualityLimitationReason`），连续 2 次达标才升一档（360P → 720P，管理员可到 1080P），一旦带宽受限 / 丢包 ≥10% / RTT 过高立即降一档并冷却 20 秒，避免来回跳档；无 `availableOutgoingBitrate` 的浏览器用 Network Information 的 `downlink` 折算兜底。升降档时给出「网络良好，视频画质已自动提升为 720P / 网络波动，视频画质已自动降至 360P」提示
- **通话中切换入口**：视频浮窗控制栏新增画质按钮（显示当前「自动 360P」或「720P」等），点开可选 自动 / 360P / 720P（管理员多一项 1080P），选择结果持久化到本地；语音通话不显示该入口
- **说明**：1080P 仅对管理员 / 站长开放（前端按 `/api/me` 的角色与站长标记判定，非管理员即使本地存了 1080P 也会回落 720P）

**后台「通话管理」页签**：配置了语音/视频通话后，后台管理新增「通话管理」页签，列出当前已建立的连接（哪个用户到哪个用户、语音还是视频、协议与端口、经 TURN/SFU 中转或直连），并支持批量与逐条断开
- **连接明细上报**：前端通话中每 3 秒从 `RTCPeerConnection.getStats()` 选中候选对推导协议（UDP/TCP）、端口、候选类型与中转类型（TURN / SFU / 直连 / 内网），通过 `call.transport` 帧上报（SFU 模式按 wss 的 tcp/443 上报）；服务端为单聊双方与群聊每个成员分别保存
- **管理接口**：`GET /api/admin/call/connections` 返回全部连接；`POST /api/admin/call/drop-conn` 断开单条连接（单聊整路结束，群聊移除该成员并结算配额），受影响用户收到 `call.ended`（reason=admin）与含管理员留言的 `notice` 提示
- **批量断开迁移**：「断开全部语音/视频通话」「断开语音通话」「断开视频通话」三个按钮从用户管理移入「通话管理」页签（同样弹窗填写留言）；用户管理保留「断开所有连接」（WS + 通话）
- **设置页修复**：管理端站点设置独立为 `AdminSettingsSite` 类型（`mediaDomains` 为换行分隔字符串），修复系统设置读取时报 `mediaDomains.join is not a function` 的问题

**通话服务器文档、媒体域名白名单、通话窗口与语音/视频切换**：补充通话服务器配置文档与后台端口提示；`/api/site` 下发媒体域名白名单；通话窗口可拖动/调大小、支持独立窗口与屏幕共享；支持语音与视频通话互相切换
- **文档与提示**：新增 `docs/ops/语音视频通话服务器配置.md`（TURN/SFU 部署、需要放行的端口与排障，同步到官网文档 `call-servers.md`）；后台「语音 / 视频通话配置」顶部提示「请到语音/视频通话服务器上开启必要端口的访问，否则中转无法连接！」并附「点击查看文档」链接
- **媒体域名白名单**：站点设置新增 `site.mediaDomains`（换行/逗号分隔，支持 `*.example.com`），`/api/site` 下发 `mediaDomains`；后台站点信息新增编辑项；空数组表示不信任任何外部域名
- **后台通话管理**：`/api/admin/call/stats` 返回当前语音/视频通话人数，用户管理顶部展示「语音通话服务器连接 / 视频通话服务器连接」；新增「断开所有连接」「断开所有语音/视频通话连接」「断开语音通话」「断开视频通话」按钮（弹窗填写断开原因 → 用户收到含管理员留言的提示），断开所有连接会下发 `disconnected` 帧并自动重连
- **通话窗口**：设置页新增「通话窗口」偏好（页面上 / 独立窗口，下次通话生效，独立窗口使用 Document Picture-in-Picture，不支持时回退页面上）；浮窗可拖动（顶部拖动条）与四角调整大小，最小 340×150（语音）/ 350×280（视频），位置与尺寸限制在视口内并持久化
- **屏幕共享**：视频通话新增「共享屏幕」按钮（`getDisplayMedia`），通过 `replaceTrack` 替换视频轨，停止后切回摄像头
- **语音 ↔ 视频切换**：新增 `call.switch` / `call.switched` 帧，任一方可发起切换（双方额度校验、按旧媒体类型结算时长、视频切换下发新的 SFU 令牌、语音切换重新领取 TURN 凭据）；双方关闭摄像头/屏幕共享超过 60 秒自动转语音并提示，任一方开启摄像头/屏幕共享自动转视频并提示；切换完成提示「切换完毕！线路：{线路}」

**语音/视频通话时长额度与群聊语音通话增强**：语音与视频通话按媒体维度分开限额（0 表示不限制），群聊语音通话增加至少 2 人、60 秒无人加入自动关闭与邀请成员
- **配额模型**：`call_quota` 表新增 `video_used_seconds`（迁移 `0052_call_quota_video`），语音已用记入 `used_seconds`，视频已用记入 `video_used_seconds`；单聊、群聊与前端定期上报都按媒体类型分开累计
- **站点配置**：`site.callVideoQuotaMinutes` 默认 60 分钟；`site.callQuotaMinutes` 改为 0 表示不限制（默认 300）；后台管理新增独立分组「语音 / 视频通话配置」，位于对象存储之下
- **配额接口**：`/api/call/quota` 新增 `voice` / `video` 两个维度（已用秒数、剩余秒数、是否不限）；`/api/call/usage` 供通话中上报已用秒数（WS 挂断结算时扣除已上报部分，避免重复计数）；管理端 `/api/admin/users/:id/call-quota` 返回语音/视频已用、剩余与合计剩余
- **提醒文案**：语音 30/10 分钟提醒沿用原逻辑；视频通话 30 分钟提示「您的视频通话时长还剩30分钟，请注意时长！」，剩余 10 分钟起常驻倒计时并每 15 秒提示实时剩余时长，用尽后自动结束
- **设置页**：新增「剩余时长」分组，显示语音/视频通话剩余与已用时长（来自服务器，无限制显示「无限制」）
- **用户管理**：每个用户新增「查看语音/视频通话时长」按钮与弹窗，显示用户名、剩余总时长、语音剩余、视频剩余、已用时长
- **群聊语音通话**：发起后只有 1 人时 60 秒无人加入自动关闭（`call.group.ended` reason=timeout）；群聊消息区顶部显示「正在进行语音通话——{n}人」；浮窗新增「邀请成员」按钮，被邀请人收到「来自：{群聊}的{邀请人}邀请你进行群聊语音通话」提示并可加入或忽略

**视频通话接入 SFU（可选）**：站长配置 `wss://` 的 SFU 地址后，视频通话改由 SFU 统一收流与转发，语音通话默认仍走 P2P / TURN（开启强制中继时也统一走 SFU，见下方修复条目）
- **配置入口**：新增站点设置 `site.callSfuUrl`（环境变量 `SFU_URL` 兜底），后台「视频通话 SFU 地址」一栏可填 `wss://video.example.com/websocket`，留空则视频仍走点对点
- **下发与校验**：`/api/call/config` 新增 `sfuUrl` 字段（只下发地址，不含凭据）；后台保存校验必须为 `ws://` 或 `wss://` 绝对地址
- **前端**：新增 `web/src/components/call/sfu.ts`——连 SFU 的 WebSocket，接收 SFU 下发的 offer 并回 answer、双向转发 ICE candidate；`CallOverlay` 在「视频 + 已配置 SFU」时走 SFU（SDP 不再点对点交换），失败提示「视频中转服务器连接失败，请稍后重试」；通话路线固定显示「服务器中转」

**通话记录消息与通话路线显示**：语音/视频通话结束后在会话里留一条通话记录，通话中显示当前连接路线
- **通话记录**：通话结束（已接听且时长 ≥1 秒）时，服务端在会话里写入 `msgType=call` 的消息，content 为 JSON 快照（`peerId/mediaType/seconds/callerName`，`callerName` 为发起方显示名称；后续把原来的 `callerId` 替换掉了，见下方修复条目），发送者取发起方——记录归属发起方一侧，双方都在会话里可见
- **再次发起**：记录卡片显示「呼出/呼入 + 对方昵称 + 时长」，只有发起方一侧可点击（按原媒体类型再次发起）；「谁发起谁留痕」的归属由消息的发送者 `senderId`（即发起方）决定
- **路线显示**：通话中每 3 秒读 `RTCPeerConnection.getStats()` 的选中候选对，按两端 `candidateType` 推导当前路线并在浮窗状态栏显示：两端都是 host 为「内网直连」，任一端是 relay 为「服务器中转」，其余为「P2P」；群聊 mesh 取所有连接里最差的一条汇总显示
- **兼容处理**：会话列表预览、搜索命中、系统通知、插件渲染管线都补了 `msgType=call` 的分支，不再落成「未知类型消息」

### 安全

**E2EE 托管密钥封装升级与轮换加固**：托管会话密钥从「主密钥直接 AES-GCM」升级为按会话派生 KEK 的 v2 封装，并支持主密钥环平滑轮换
- **v2 封装 + 按会话 HKDF**：新封存值格式为 `v2:base64url(nonce12 || AES-256-GCM(KEK, ck))`，`KEK = HKDF-SHA256(主密钥, salt=convId 4 字节大端, info="mc-escrow-ck-v2")`，AAD 改为 `mc-escrow-ck-v2|<convId>`；不同会话使用相互独立的密钥加密密钥。无前缀旧封装仍可解封，并在读取时惰性重封为 v2
- **主密钥环**：新增 `E2EE_MASTER_KEY_PREVIOUS`（逗号/分号/空白分隔，可多把），轮换主密钥时旧封装先用旧主密钥解出再自动重封为新主密钥，无需停服批量迁移；主密钥配置错误会在首次取钥时报错而非静默失败
- **修复历史版本残留丢密钥**：关闭后重新开启且无历史密文时，`SetEnabledWithRotate` 原本只删 `e2ee_conv_secrets`、残留 `e2ee_conv_secret_versions`，重新从 keyId=1 生成的新密钥在后续轮换归档时会被 `ON CONFLICT DO NOTHING` 吞掉导致旧密钥永久丢失；现在两表同事务清空，轮换新版本号按「当前 + 历史最大 keyId」+1 计算，更新条件同时校验 `wrapped_key`，并兼容历史版本号被占用时把当前密钥归档到新的空闲版本号
- **密文前缀精确判定**：`HasEncryptedMessages` 从 `LIKE 'enc%'` 收紧为精确匹配 `enc1.%` / `enc2.%`，避免以 "enc" 开头的普通明文被误判为已有密文而阻止安全轮换
- **测试**：新增 v2 封装往返/会话绑定、legacy 兼容、主密钥环轮换与重封标记、错误配置校验等单测；`go test ./...` 全绿

**插件链路加固与资源边界收口**：修复插件宿主/服务端插件的资源上限缺口与同源 XSS 面，补齐强制卸载的数据清理
- **修复 `api.message.edit` 必失败**：`usePluginHost` 调用异步 `editMessage()` 未 `await`，`postMessage` 克隆 Promise 直接抛 `DataCloneError`，插件永远收到失败；现等待结果后回传 boolean
- **用户插件资源上限**：`api.storage` 限制 key 1-120 字符、每插件最多 500 键，key 与 value 都计入 256KB 配额（堵住超长空值 key 绕过配额）；`api.request` 增加 15 秒超时、方法白名单与 ≤1MB 请求体，响应体统一按 2MB 截断；`registerMessageRenderer` 限制类型格式与最多 50 个；`theme.apply` 单次最多 64 个变量；每插件宿主并发调用上限 32、沙箱在途 RPC 上限 128
- **服务端插件动态响应防同源 XSS**：`/api/ext/*` 与 `/api/ext-public/*` 只允许 `application/json` 或 `text/plain` 响应并统一加 `X-Content-Type-Options: nosniff`，代理上游或 WASM 返回的 `text/html` / `image/svg+xml` 不再被浏览器作为同源文档执行；插件代码下发增加 `nosniff` + `no-store`
- **WASM 非 JSON 请求体兼容**：请求体不是合法 JSON 时编码为 JSON 字符串放入 stdin 信封 `body`，不再导致整个请求 502
- **站长强制卸载清理孤儿 KV**：`PurgeByName` 改为事务内按被删插件 id 同步清理 `plugin_user_data`；卸载服务端插件时同时清理 `auth.qr` / `db.query` 限流器状态
- **服务端插件清单校验**：拒绝重复的 `pages.id`、`routes(method+path)`、`jobs.name` 声明
- **测试**：新增动态响应 Content-Type 收敛、清单重复声明、沙箱 RPC 上限等单测

### 修复

**客户端已读游标接入：新增 `GET /api/conversations/:id/read-cursors`**
- **接口**：返回会话各成员当前的已读游标 `{"cursors": {"<userId>": <lastReadMessageId>}}`（读 `user_conversations.last_read_message_id`，没有收件箱行的成员不出现）；需登录且为会话成员（会话不存在 404、非成员 403、非法会话 id 400）
- **用途**：实时 `read` 帧只在 `MarkRead` 生效时广播，桌面客户端重启或断线期间错过的 `read` 帧无法恢复，只能把历史消息显示为「已发送」；客户端进入会话时调用本接口合并历史游标即可补齐「已读 / 已发送」，实时状态仍以 `read` 帧为准
- **实现**：`ConversationStore.ReadCursors` + `ConversationHandler.ReadCursors`，路由注册在已登录会话组；新增 store 与 handler 单测（成员 200、非成员 403 且不查询游标、会话不存在 404、非法 id 400），`API文档` 与 `后端需求规格` 同步

**源码不再写死站点与通话服务器地址：改由环境变量注入**
- **邮件模板站点地址环境变量化**：`docs/backend/email-templates/` 的 7 个 HTML 模板里的 `https://<主站域名>` / `https://<账号中心域名>` 全部替换为 `{{siteUrl}}` 占位符；`RenderMailTemplate` 自动注入该变量——优先环境变量 `SITE_URL`，未配置时回退 `FRONTEND_URL` 的第一个来源（新增单测）；`scripts/install.sh` 与 `docker-compose.yml` 写入 `SITE_URL`，运维手册补充该环境变量说明；模板文档同步说明「换域名只改环境变量」
- **源码注释 / 单测示例里的真实地址清理**：配置注释与地址校验单测中出现的语音网关真实 IP、SFU 真实域名示例，统一改为 `example.com` 与文档保留网段 `203.0.113.10`；主站源码中不再出现真实服务器地址（域名只存在于历史更新日志与迁移文档中）

**视频通话两端画面都更流畅：去掉 SFU 周期性强制关键帧、摄像头轨按运动优化、360P 码率上限提高**
- **SFU 不再每 3 秒强制关键帧**：此前 `sfu-ws` 每 3 秒给房间里所有连接下发一次 PLI 关键帧请求，编码器被迫周期性产出大关键帧，在限速链路上形成码率尖峰与周期性卡顿（「自己看自己流畅、对方看自己却一顿一顿」）；现在只在「新订阅方拿到轨道」时请求一次关键帧，之后完全按需——订阅端解码器发出的 PLI/FIR（丢包 / 起播）经 `drainSenderRTCP → requestKeyFrame` 实时转发给发布者（500ms 合并防风暴），其余时间不再打扰编码器
- **摄像头轨 `contentHint = 'motion'`**：采集到的摄像头视频轨标记为运动优先，弱网 / 限码率时编码器优先保帧率与运动流畅度，而不是把码率花在静态细节上（屏幕共享轨不标记，仍以清晰度优先）
- **360P 发送码率上限 500 kbps → 800 kbps**：默认档位（自动模式基线）在人物活动时 500 kbps 不够用，编码器被迫丢帧或画面糊成一片；提高到 800 kbps 让默认档更跟手（720P / 1080P 仍为 1.5 / 3 Mbps，自动升降档「跑满」判据随新上限同步，单测已更新）

**视频通话本地预览停在一帧（小窗里自己的画面不动）**：对方收到的仍是实时视频，但自己小窗只显示一张静止画面
- **原因**：本地预览 `<video>` 在浮窗条件渲染 + Teleport 挂载的瞬间就绑定 `srcObject` 并调用 `play()`，此时元素可能尚未真正进入文档，`play()` 被浏览器拒绝且没有重试，元素停在第一帧；摄像头采集与 SFU 发送不受影响，所以对端看到的是实时画面（双方表现一致）
- **修复**：新增本地预览「播放自愈」`ensureLocalPreviewPlaying()`——统一保证 `muted` / `playsInline`、按需补绑 `srcObject`（屏幕共享期间不覆盖预览），发现 `paused` 就重新 `play()`；调用点覆盖元素挂载后的 `nextTick`、接通（`enterActive`）、通话中每秒计时器、页面 `visibilitychange` 回到可见、画质切换重建摄像头轨以及屏幕共享结束切回摄像头时；另外点击本地小窗也会用这次用户手势手动恢复播放（自动播放策略拦截时的兜底）

**强制中继连接更可靠、减少弹窗：静默重试 + SFU 回落 + TURN 凭据缓存**；系统设置「查看文档」改为 GitHub 链接
- **少弹提示、提高成功率**：`/api/call/config` 请求失败或回报强制中继拿不到 TURN 时，客户端不再立刻弹错/取消，而是**静默重试**（最多 4 次、总预算 5 秒，期间不弹任何提示）；重试后仍拿不到 TURN 且配置了 SFU 时**改走 SFU 服务器中转**（视频本来就走 SFU；语音此时也切到 SFU，仍是服务器中转而非 P2P），正常接通不弹提示；只有既没有 TURN 又没有 SFU（或配置接口彻底不可达）时，才按具体原因弹出「连接失败，原因：…问题在你…」最终提示卡片并结束通话；SFU 连接失败重试的进度改为在浮窗状态栏显示，不再每次重试都弹 toast，仅 10 次都失败才弹最终责任提示
- **服务端 TURN 凭据缓存**：`/api/call/config` 记忆每个用户最近一次由语音网关签发的 TURN 凭据（按网关地址校验、到期前 5 分钟自动重新签发），网关瞬时抖动时直接复用有效凭据，显著提高强制中继接通成功率并减少每次通话的网关往返
- **语音通话支持 SFU 服务器中转回落**：服务端接听与媒体切换时也为语音通话签发 SFU 房间令牌，客户端在强制中继不可用时用 SFU 承载语音（远端音频挂隐藏 `<audio>`），复用已有的 SFU 10 次重试与责任判定机制
- **接口安全**：`/api/call/config` 不再在响应里返回 `forceRelayDetail`（含内部网关 URL / 网关响应体），原始错误只写服务端 WARN 日志；`voicegw.Reason` 把 `context.Canceled` 归为通用失败而不是「网关超时」，并补单测
- **admin 设置「查看文档」**：链接由官网镜像地址改为 GitHub 上对应文档 `docs/ops/语音视频通话服务器配置.md` 的链接

**强制中继不可用时直接给出具体原因并结束通话（不再回退 P2P）**，并修复语音网关签发偶发超时
- **不再回退直连/P2P**：站长开启「强制全部走中继」但拿不到 TURN 凭据时，此前只弹一句提示然后把 `forceRelay` 降级、按直连/P2P 继续通话；现在一对一的发起 / 接听、通话中切回语音、以及群聊语音的发起 / 加入在检测到 `forceRelayUnavailable` 时不再静默走直连（清空已缓存的 ICE 配置，避免下一次因缓存跳过检查）。**该项在后续改动中进一步优化为：先静默重试、有 SFU 时语音也走 SFU 服务器中转，仅彻底无法建立中转时才取消通话并按原因弹出最终提示卡片（见上方条目）**
- **具体原因**：`GET /api/call/config` 在强制中继不可用时新增 `forceRelayReason` 原因码（原始错误只记服务端 WARN 日志，后续不再在响应里回显 `forceRelayDetail`）：`turn_not_configured`（未配置任何 TURN）、`voicegw_config_incomplete`（网关地址/密钥缺一项）、`voicegw_unreachable`（连不上网关）、`voicegw_timeout`（网关超时）、`voicegw_rejected`（网关 4xx，密钥或签名错误）、`voicegw_server_error`（网关 5xx）、`voicegw_bad_response`（返回内容异常或无 TURN 地址）、`voicegw_failed`（其它失败）、`turn_config_incomplete`（静态 TURN 缺用户名/密码）；前端按原因码翻译成具体文案「无法建立服务器中转：{原因}，已取消本次通话」（中英文各一套）
- **语音网关客户端健壮性**：`voicegw.Client` 改为每次签发新建短连接并禁用 HTTP/2（线上出现过复用的空闲连接被静默断开后请求一直挂到 4 秒超时、网关侧却查不到请求记录，导致 `forceRelayUnavailable`）；新增 `voicegw.Reason(err)` 把错误归类为上述原因码并补单测（超时 / 4xx / 5xx / 非 JSON / 不可达 / 其它）
- **测试与文档**：前端新增原因码 → 文案键单测；`docs/backend/API文档.md` 与官网 `api-reference` 补充 `/api/call/config` 新字段与取值说明

**呼入通话记录在 callerName 缺失时可能显示成自己的名字**：旧记录 / 服务端查不到用户名时回落逻辑取错用户
- **前端**（`MessageRow.vue` / `messageRules.ts`）：呼入记录的「对方」是发起方（消息 `senderId`），此前 `callerName` 为空时会回落到按 `peerId` 查成员名——而呼入记录里的 `peerId` 是接收方（当前用户自己），群聊场景会把自己的名字当成对方。新增 `callRecordCounterpartId()`：呼出取 `peerId`，呼入取消息 `senderId`（缺失时返回 `null`，模板只显示「视频通话」等标题不再硬拼名字）；呼入名称优先用 `callerName`，缺失时按发起方 id 反查会话成员名，模板中「· 对方名」在名称为空时不再输出分隔符。补充对应单测

**通话记录内容改用发起方名称（callerName）**：语音与视频通话记录不再写入发起方用户 id（callerId）
- **服务端**（`server/internal/ws/call_record.go`）：通话记录消息的 JSON 快照字段由 `callerId`（发起方 uid）改为 `callerName`（发起方显示名称，昵称优先、缺省退回用户名），语音与视频通话一视同仁；写入前经 `UserStore.ByIDBasic` 取名称，查不到时留空。单测更新并锁住「载荷里不再出现 callerId」
- **前端**：`parseCallRecord()` 改为读取 `callerName`（缺失/旧记录含 `callerId` 时仍可解析，`callerName` 为空串，不会丢弃整条记录）；记录归属哪一侧改由消息 `senderId`（服务端一直写成发起方 uid）判断，`isOutgoingCallRecord()` 签名相应调整；呼入记录的对方名称可直接回退到 `callerName` 展示。历史记录无需迁移，旧数据照常显示

**视频通话画面卡顿 / 延迟高、手机端挂断按钮不可见、刷新掉登录与 AI 审查项修复**
- **视频通话卡顿 / 延迟（服务端 SFU）**：HK-2 上的 `sfu-ws` 此前从不读取 RTCP，Pion 默认拦截器不生效——订阅端的 NACK 丢包重传不会被响应、解码器发来的 PLI/FIR 也不会转给发布者（只能等每 3 秒一次的全房间关键帧请求），丢一个包画面就卡到下一个关键帧。现为每个 sender 持续 `ReadRTCP()`（启用 NACK 丢失重传 + 把 PLI/FIR 按轨转发回发布者请求关键帧，500ms 合并防风暴），并持续读走 receiver RTCP；客户端远端接收设置 `jitterBufferTarget = 0` / `playoutDelayHint = 0` 压低播放缓冲
- **P2P 远端流与 SFU 一致**：非 SFU 的 `pc.ontrack` 也改为把所有远端轨累积进同一个 `MediaStream`（SDP 不带 msid 时不再互相覆盖导致有声无画 / 有画无声），同样应用低延迟接收设置
- **手机端挂断按钮超出屏幕**：通话浮窗控制栏改为两行（第一行状态 / 线路 / 剩余时长，第二行画质与操作按钮）且两行都可换行，浮窗加 `max-width: calc(100vw - 8px)`，窄屏上挂断按钮不再被 `overflow: hidden` 裁掉
- **刷新后登录失效 / 加载会话失败**：`fetchMe` 遇到 401 时若本地令牌已被别处新登录替换（多标签页 / 网页与 PC 客户端并用），改用最新令牌重试一次而不是把新登录态清掉；首屏 `fetchMe` 重试 5 次（退避 ~4.2s），失败后仍在后台自动退避重试最多 10 次（1s→5s），网络/ CDN 瞬时故障恢复后自动自愈，不再停在半死的「加载会话失败」页面
- **自动画质健壮性**：画质应用函数改为永不 reject 并返回是否生效（失败回滚自动档位并提示「视频画质切换失败，已保持原画质」）；`canUpgradeTo` 增加「目标档必须严格高于当前档」防御，避免公共 API 被误用
- **AI 审查项修复**：引用摘要密文加 16KB 宽松上限（超限返回空串由客户端回落到本地明文/占位，防止载荷放大）；引用解密回填统一经 `reactive()` 代理并修复本地被引用消息正文为空时不清快照的边界；回显路径 `ownTarget` 回退到响应式代理；解密回填 sink 异常记录日志；`voicegw` 客户端给 `Issue` 加 4s 总时间预算（重试最坏耗时不再超过改动前）；管理员 / 站长通话时长豁免口径收敛为 `model.User.CallQuotaExempt()` 供三处复用；`sfu.ts` 的 `ended` 监听器只在首次加入轨道时注册；设计文档补充 `call.sfu` / `call.switch` / `call.transport` / `call.diag` 等帧说明

**加密会话的引用块显示「无法在当前设备解密」**：被引用消息正文已正常解密，引用块却始终解不开
- **根因**：服务端 `AttachReply` 给引用块生成摘要时，一律把被引用消息内容按普通文本截断到 60 字并追加「…」。E2EE 会话里这段内容其实是完整密文信封（`enc1./enc2.…`），截断后密文损坏、永远无法解密，客户端引用块只能显示占位文案；原来被引用的那条消息本身因为拿到的是完整密文，所以正文正常解密
- **服务端**：`AttachReply` 改用 `replyBriefContent()`：已撤回 / 管理员删除仍返回空串；**`enc1./enc2.` 密文原样下发、不再截断**（交给客户端解密后再按同一规则生成摘要）；普通文本仍截断到 60 字 + 省略号。新增 `replyBriefContent` 单测（密文原样 / 撤回置空 / 超长截断 / 短文本不动）
- **客户端**：`decryptReplyBrief()` 优先跟随**本地这条被引用消息**的解密状态与结果（明文直接生成 60 字摘要；仍在解密就复用消息正文同一个解密任务，不重复解密），因此旧服务端 / 旧缓存里已被截断的引用密文也能恢复显示；只有本地找不到被引用消息时才退回解密引用摘要自带的完整密文。新增 `quotePreviewText()`（rune 计数，与服务端同口径）及单测，编辑消息回填引用块也统一走它

**接听后 60 秒误报「无人接听」并断开已接通通话、自动画质判定更稳**：修复被叫响铃超时定时器未在接听时撤销，以及无带宽反馈环境下自动画质不升档
- **接听后 60 秒误报「无人接听」**：被叫端 `call.incoming` 启动的 60 秒响铃超时（`incomingTimer`）在 `accept()` 时没有撤销，通话接通正常进行到第 60 秒时，旧定时器触发 `finish('timeout')` 把正在进行的通话挂断并提示「无人接听」（通话记录时长恰好停在 60 秒内，例如 00:57）；现在 `accept()` 一开始就清除响铃定时器，超时回调还会再确认 `state === 'incoming'` 才结束，已接通的通话不可能再被误结束
- **自动画质更可靠地通知与升档**：升级阈值从目标码率 1.5 倍放宽到 1.25 倍（720P 需约 1.9 Mbps、1080P 需约 3.8 Mbps）；新增实际收发视频码率差分采样（`outbound-rtp.bytesSent` / `inbound-rtp.bytesReceived`）与接收侧丢包纳入判定 —— 当浏览器 / SFU 不提供 `availableOutgoingBitrate` 且无 `downlink` 时，若当前档位实际发送码率已达上限 75% 且未报带宽受限，则视为链路可承载而试探升一档（升档后若受限，下次采样立即降档并冷却 20 秒）；画质切换提示改为先提示再应用约束，避免个别设备 `applyConstraints` 耗时导致提示延迟或不出现

**视频通话记录误显示为语音、刷新掉登录、中转视频延迟高与中转失败重试**：修复通话记录类型展示、多端/多标签页令牌互相误清，优化 SFU 视频链路并加入 10 次重试与责任判定提示
- **视频通话记录显示成「语音通话」**：服务端落库的 `mediaType` 一直正确（`video`），是前端通话记录卡片、会话预览与搜索结果一律写死 `call.recordTitle`；现按记录的 `mediaType` 显示「语音通话 / 视频通话」，视频记录改用摄像头图标
- **登录后刷新掉登录态（多标签页 / 网页与 PC 客户端并用）**：旧会话被撤销或退出后，它在途请求迟到的 401 与 WS `kicked` 帧会无条件清空 localStorage 里的令牌并调用登出接口——把别处刚登录写入的新令牌一起清掉/撤销（表现为刷新即掉登录、加载会话失败）。现在 401 只认「用当前令牌发出的请求」（`handleUnauthorized(usedToken)`），`auth.logout()` 只清属于自己的令牌并用该令牌调登出，旧标签页收到 `kicked` 发现本地已换新令牌时只刷新沿用新会话；首屏 `fetchMe` 对网络抖动/超时/5xx/429 重试 3 次再报「加载会话失败」
- **中转视频延迟高 / 只有一方画面清晰**：SFU 媒体通道不再强制走 TURN 中转（`forceRelay: false`，直连 SFU 公网候选优先、TURN 仅作兜底），避免音视频多绕一跳同机 coturn 造成带宽翻倍与排队延迟；同时把 SFU 视频发送码率上限设为 800 kbps 并优先保帧率（`maintain-framerate`）
- **服务器中转失败重试 10 次 + 双方提示 + 责任划分**：SFU 连接失败/掉线不再直接结束通话，自动重试最多 10 次（单次 10 秒超时兜底），每次失败在浮窗状态栏显示「正在重试（第 n/10 次）」并通过新增 `call.diag` 帧让对端同步显示进度（不再每次重试弹提示，只在 10 次全失败后弹最终卡片）；10 次都失败后两端互换诊断（能否拿到 TURN 中继候选、探测耗时、健康分、原因码），按同一规则判定问题方并只在此时给出最终提示：没问题的一方看到「原因 + 问题在于对方 + 这和你没关系，请把这段信息发给对方」，有问题的一方看到「原因 + 问题在你 + 请发给管理员/站长排查」并附第三方 NAT 检测网页超链接（https://17nas.com/nat-test.php），提示卡片挂断后保留可手动关闭
- **契约**：`contracts/ws-frames.json` / `ws-frames.schema.json` 新增 `call.diag`（客户端 / 服务端）样本与 schema，指纹已刷新；`proto.ts` 同步帧类型；新增责任判定与 401 竞态单测

**E2EE 解密卡在「正在解密…」与引用块显示密文**：修复历史消息解密回填后界面不刷新、上翻历史页不解密、引用摘要把密文直接显示出来
- **解密回填不触发视图更新（根因）**：服务端分页 / 本地缓存合并进来的消息是普通对象，异步解密完成后把明文写回普通对象，Vue 收不到 set 触发，气泡一直停在「正在解密…」（只有实时新消息会正常刷新，表现为「解密极慢」）；现在消息索引（`indexMsg`）与合并目标统一转成响应式代理（`reactiveTarget`），解密回填经代理写入，气泡即时更新
- **引用块显示 `enc1./enc2.` 密文**：服务端 `AttachReply` 给的是被引用消息的当前内容（加密会话里是密文），前端此前从不处理引用摘要；新增 `decryptReplyBrief()` 随消息一起异步解密引用正文（解密中显示「正在解密…」，解不开置空由渲染层兜底），消息气泡 / 本地引用条 / Agent 回复 / 编辑推送 / 历史分页全部接入
- **上翻历史页不解密**：`loadMore` 只合并列表、没有触发解密回填，旧消息会一直停在密文占位；现在与首屏一致逐个按历史优先级解密
- **渲染兜底**：`MessageRow` 的正文与引用改用 `isEncrypted` 判定（同时覆盖 enc1. 与 enc2.），任何未解开的密文只显示占位文案，不再把原始密文渲染到界面上；单条消息回填抛错不再连累同批其它消息

**通话时长显示、视频画面全黑与语音服务器连接修复**
- **管理员 / 站长通话时长显示「无限制」**：后台用户管理「查看语音/视频通话时长」弹窗对管理员与站长仍按站点默认额度算出「剩余 6 小时」，与「管理员 / 站长不限时长」的规则自相矛盾；管理端配额接口现在与 `/api/call/quota`、WS 结算同口径按角色豁免（`IsOwner || Role == admin`），语音、视频与合计剩余一律标记 `unlimited`，弹窗显示「无限制」，已用时长仍如实回显
- **视频通话对端画面全黑**：SFU 模式下远端音轨与视频轨分别触发 `ontrack`，此前每次都用 `e.streams[0]` 直接覆盖 `<video>.srcObject`，最后一次赋值只剩音轨（或 SDP 未带 msid 时音视频分属两个 `MediaStream` 互相覆盖），表现为双方都开了摄像头却只看到黑色画面；现在 SFU 会话把所有远端轨收进同一个 `MediaStream`（`ended` 时移除），`CallOverlay` 统一经 `attachRemoteStream()` 绑定到 `<video>` / `<audio>`，元素重建（切换媒体类型、转入 / 转出独立小窗）后自动重绑，赋值后主动 `play()` 兼容 iOS Safari 与自动播放策略，点击远端画面可再次恢复播放
- **部分用户无法连接语音通话服务器**：HK-2 上的 TURN 凭据网关 `voice-gw` 是单线程 `HTTPServer` 且没有套接字超时，被扫描器或慢连接占住后整个网关阻塞（nginx 到 8099 的建连都卡在队列里），主站 `/api/call/config` 的签发请求 5 秒超时 → TURN 凭据下发失败、强制中继被降级为直连，对称 NAT / 运营商网络下的用户直接连不上；网关改为 `ThreadingHTTPServer` + 读写超时 + 请求体上限 + 仅处理 `/health`、`/issue` + 仅监听 `127.0.0.1`，主站 `voicegw` 客户端超时 5s→3s 且对传输错误 / 5xx 自动重试一次（4xx 不重试）
- **通话记录写不进去**：通话记录消息的 `client_msg_id` 由 `call-` + 36 位 UUID 拼成 41 位，超过 `VARCHAR(36)` 报 `Data too long for column 'client_msg_id'`，通话结束后会话里始终没有通话记录；改为压缩到 36 位以内（UUID 去连字符，其余截断 + 短哈希）并保持同一 callId 幂等
- **测试**：新增管理端配额豁免 / 普通用户口径、`voicegw` 5xx 重试与 4xx 不重试、通话记录幂等键列宽与唯一性等单测

**SFU 通话审查修复与房间隔离**：修复视频 SFU 模式的双份声音、计时器泄漏与挂断后连接泄漏，并为 SFU 增加按通话的房间令牌鉴权
- `CallOverlay`：SFU 远端流只挂到 `<video>`（不再同时挂 `<audio>` 双份出声）；`enterActive` 增加幂等守卫并清理已有计时器，已结束通话不因迟到 `connected` 复活；`cleanup` 通过 `AbortController` 取消握手中的 SFU 连接，WebSocket 握手 15 秒超时
- `sfutoken`：主服务器为每次视频通话签发绑定 `callId` 的 HMAC 短期令牌，`call.sfu` 帧只下发给本次通话的主叫与接听设备；前端把令牌拼到 SFU 地址（`?token=`）；HK-2 上的 SFU 服务端校验令牌并按 `room` 隔离音视频轨，无令牌/坏令牌/过期一律 401 拒绝
- 管理端 `callSfuUrl` 改为指针字段：旧前端整体 PUT 未带该字段时保持原值，不误清空

**前端 UI 整体打磨**：逐页截图审计主站与官网，修复可见性、布局错位与文案重复问题
- **找回密码步骤条数字不可见**：当前步数字徽章底误用 `--td-brand-color-light`（亮色主题下接近白色），反白「1」与底同色；改用 `--td-brand-color-hover`，亮/暗主题都清晰
- **设置页导航与滚动联动**：点击靠近底部的「插件」等锚点时，触底判断把高亮抢到「危险操作」；新增锚点锁定（点击后保持高亮，滚轮/触摸/键盘滚动时释放），`scroll-margin-top` 72→60 隐藏上一张卡片露出的边缘；分组标题「关于」与菜单项重复，分组改名「其他」
- **登录设备空态误显示**：`v-else-if="!sessionsLoading"` 错挂在「展开更多」分支上，1–3 台设备时列表下方仍显示「暂无会话记录」；改为独立 `v-if="!sessions.length && !sessionsLoading"`
- **上传缓存按钮文案混淆**：清空上传文件缓存的按钮原显示「清空本地缓存」，新增 `settings.uploadCacheClearBtn`（清空上传缓存 / Clear upload cache）
- **后台表格与移动端**：用户表操作列宽 300→560、按钮间距 4→6px，六项操作（含查看通话时长）不再折行；审计表操作列 120→170、对象列 140→160，补齐插件安装/升级、服务端插件、站长转让、E2EE、在线更新通道、GitHub 配置等 20+ 动作中文映射，超长动作名省略显示；移动端全站公告输入框被 `flex: 1` 压成 20px 高并与按钮重叠，恢复自然高度并收起装饰图标；站长转让横幅标题不再折成「本站 / 站长」；插件聚合面板去掉与页签描述重复的提示
- **独立页面视觉统一**：`/join/:token` 与 `/qr/:token` 改用与登录/SSO 回跳页同构的 `AuthScene` 背景 + 窄档容器 + 品牌行卡片（含 QuickPrefs）；扫码确认页补拉 `/api/me`，刷新后不再显示空账号，确认文案拆成两行避免姓名被折断
- **手机聊天页让出宽度**：`<768` 进入会话后隐藏 56px 图标栏（回列表靠消息头返回键），消息区与输入框获得全宽；`docs/frontend/前端技术方案.md` §8.9 同步
- **官网插件市场页头错位**：`.mkt__head` 补 `display: block`，标题不再被 `mc-page-head` 的三段式 flex 挤到中间
- **验证**：主站登录/注册/找回/扫码/入群/维护/聊天亮暗/设置/后台各页签/官网三页截图审计；`npm run type-check`、`oxlint`、`eslint`、`npm test`（51 文件 507 用例）、`npm run build` 与官网 `type-check`/`build` 全部通过

**浮层层级与提示定位修复**：嵌套浮层按 Esc 会连下层一起关闭、模态框里的下拉被遮罩压住、右上角 tooltip 被视口裁切
- `useOverlay.ts` 新增浮层层级栈（`registerOverlay` / `unregisterOverlay` / `isTopOverlay` / `isTopModal`）：`UiDialog`、`UiDrawer`、`UiPopup`、`UiDialogHost` 统一登记；Esc 只关最上层，Tab 焦点环只由最上层模态浮层接管
- `UiDialogHost`（全局确认框）补齐 body 滚动锁、焦点环与关闭后焦点归还，避免确认框盖在抽屉上时 Esc 同时关掉抽屉
- `UiPopup` z-index 2000 → 2700，修复 `AgentManagerDialog` / `DetailPanel` 等模态框内的 `UiSelect` 下拉被遮罩压住、看不见也点不到
- `UiTooltip` 顶部空间不足时自动翻到元素下方、左右夹在视口内，并支持长文案换行（认证页右上角快捷按钮不再把提示裁出屏幕）
- `UiSelect` 鼠标点开下拉时同步初始化键盘高亮项，点开后直接按 Enter 也能选中当前项
- E2E 新增 tooltip 视口边界断言；Vitest 新增浮层栈单元测试

**修复开启强制中继后语音通话完全无法连接**：站长把语音网关地址误填成裸主机名（`xmh`）后 voicegw 签发 TURN 凭据全部失败，`/api/call/config` 只下发 STUN，而强制中继要求 `iceTransportPolicy=relay` —— 浏览器拿不到任何 relay candidate，连接永远建立不起来
- **强制中继前置条件**：`/api/call/config` 新增 `resolveForceRelay` 判定，TURN 凭据未签发时不再下发 `forceRelay=true`（降级为直连/P2P），并在响应中返回 `forceRelayUnavailable: true` 供前端提示，不再出现「开了强制中继反而打不通」
- **后台保存校验语音网关地址**：`callVoiceGwUrl` 必须是带主机名的 `http://` 或 `https://` 绝对地址，填成裸主机名/错别字时直接拒绝并提示正确格式
- **前端提示**：一对一通话与群通话在收到 `forceRelayUnavailable` 时给出提示（该提示在后续改动中升级为：先静默重试，仍不可用时改走 SFU 服务器中转；彻底无法中转才按具体原因弹出最终提示卡片，详见上方条目）

**修复品牌图标在登录页 / 聊天空态 / 官网导航显示破图**：`<img>` 直接引用 `favicon.ico` 时 Chromium 无法解码 ICO（`naturalWidth=0`），登录卡片、忘记密码、SSO 回调、聊天空态与官网导航/页脚都显示浏览器破图占位
- 统一改用 `icon-192.png`（32/22px 显示，浏览器正常缩放）：`ChatLayout.vue`、`AuthView.vue`、`ForgotView.vue`、`SsoCallbackView.vue` 改引用 `${BASE_URL}icon-192.png`
- 官网新增 `website/public/icon-192.png`，`SiteNav.vue` / `SiteFooter.vue` 品牌图改引用 `/icon-192.png`
- E2E 冒烟新增品牌图解码断言（`naturalWidth > 0`），防止回归

**群聊通话并发安全与 E2EE 预览修复**：修复群通话状态 map 并发读写、群通话时长未计配额，以及密文编辑/删除时侧栏预览泄露密文或占位文本
- **群通话并发崩溃**：`groupCallManager` 的 `calls`/`members` map 原先没有锁，多个 WS 读循环并发 join/leave/relay 会触发 Go 运行时 `concurrent map read and map write`；现所有访问在互斥锁内完成，对外返回成员副本，成员快照按 userId 排序
- **群通话配额漏记**：加入群通话只检查剩余额度但离开/断线时从未写入用量；现按成员加入时间在离开时统一结算月度配额（与单聊 `recordCallUsageForUser` 同一口径）
- **E2EE 编辑/删除预览泄露**：密文 `message_update` 同步把 `enc2.` 写进会话 `lastMessagePreview` 与编辑框，且异步解密占位文本「正在解密…」会短暂进入预览/引用快照；管理员删除最后一条消息时也可能把密文或本地乐观消息的负 id 写进 `lastMessageId`。现密文状态统一显示加密占位，仅在解密出真实明文后回填预览/引用/编辑内容，删除后向前找最近一条已落库消息
- **WS 旁路监听隔离**：单个插件宿主 `onFrame` 监听器抛错不再中断主状态机处理该帧

**修复语音/视频通话无法获取麦克风与摄像头权限**：nginx 响应头 `Permissions-Policy` 把 `camera=()` / `microphone=()` 写成了空列表（空列表表示对任何来源彻底禁用），浏览器在弹出授权框前就拒绝 `getUserMedia`
- `deploy/nginx.conf.example` 与 `deploy/nginx.compose.conf` 的三处 `Permissions-Policy` 改为 `geolocation=(), camera=(self), microphone=(self)`，并加注释说明不能写成空列表
- **移动端手势内先采集**：`CallOverlay.startCall/accept` 与 `GroupCallOverlay.startGroupCall` 改为在用户点击的手势内先调 `getUserMedia`，再 `await` ICE 配置；iOS Safari 与部分安卓浏览器在网络等待后手势会失效，之前的顺序会被直接拒绝（NotAllowedError）
- **错误提示按原因区分**：新增 `classifyMediaError()`（`web/src/components/call/logic.ts`），按 `DOMException.name` 区分拒绝授权 / 无设备 / 设备被占用 / 非 HTTPS 安全上下文 / 浏览器不支持 / 未知，通话与语音录制统一使用细分提示，不再都笼统提示「请检查浏览器权限」

**上传链路超时与取消加固**：连接半挂不再永远停在「上传中」，取消能真正中断直传签发与确认
- **XHR 上传超时**：`uploadWithProgress` 现在设置 `xhr.timeout`（默认 300s，可按次覆盖），此前 `ontimeout` 永不触发；超时按网络层失败进入直传重试，耗尽后给出可读提示（新增 `upload.timeout` / `upload.networkFailed` 词条）
- **PUT 直传超时**：`putToPresigned` 的 fetch 自带超时中止（默认同 300s），超时转成可重试的网络错误，不再永久 pending
- **取消贯通签发 / 确认**：`requestPresign` / `confirmUpload` 接收 `AbortSignal`，上传卡片取消时连同在途签发、confirm 请求一并中断；`AbortError` 原样透传，不再被吞成「直传失败」
- **统一 HTTP 出口**：presign / confirm 改走 `rawFetch`（带设备头、15s 超时、401 清登录态并跳转）；直传遇到 401 直接上抛，不再误报为「直传失败」再回退中转

**内核并发与热路径收口**：并发 401 只清理与跳转一次，WS 主动断开后不再被重连拉起，上传卡片不再每个进度事件各重渲一次
- **401 单飞**：`request()` / `rawFetch()` 共用 `handleUnauthorized()`，同一失效会话下多个并发 401 只清一次 token、只回调一次 auth store、只跳转一次；写入新 token 时复位，下次会话失效仍正常处理
- **WS 重连竞态**：握手失败阈值回调里若同步调用 `disconnect()`（探测判定被踢），`onclose` 不再排重连；`scheduleReconnect()` 入口与定时器回调都检查 `closedByUser`
- **上传进度节流**：进度事件按整数百分比去重，同一百分比内不重复写 reactive 的 `loaded` / `percent`（首次 `loaded=0` 例外），非上传态迟到事件忽略；上传卡片重渲降到最多每 1% 一次

### 重构

**内核分层收口：上传层不再反向依赖应用层**：`core/network/upload` 不再静态 import stores / composables / i18n，`http ↔ upload` 循环依赖消除
- **依赖注入**：新增 `core/network/upload/deps.ts`（`configureUploadDeps`），站点中转开关、上传文案与本地 Blob 缓存由 `main.ts` 启动时注入；未注入时使用与中文词条一致的保守默认值
- **上传入口下沉**：`http.upload`（仅 `mediaApi.upload` 使用）改为上传层的 `uploadForm`，`http.ts` 只做 REST 传输；上传层直接从统一出口读取 token，删除 `setAuthTokenProvider` 注入
- **闸门加严**：`scripts/check-layers.mjs` 新增「`core/` 不得静态引用应用层（stores / composables / i18n / components / views / features / router）」校验，CI 前端 job 自动生效
- **测试**：上传单测去掉对 i18n / stores / uploadCache 的 mock，新增超时、取消、统一 401 处理等 9 个用例；`npm test` 48 文件 472 用例、type-check、oxlint / eslint、build 全绿，契约指纹未变

**内核瘦身（第一批）：REST 用例清单迁出内核**：`core/network/endpoints/` 整体迁到 `web/src/api/`（`@/api` barrel），内核只保留传输原语（`http` / `ws` / `uuid` / `safeRedirect`）
- **搬迁**：10 个源文件（`index/types/paths/auth/user/chat/agent/plugin/admin/site`）与单测随迁；文件内 `../http` 改 `@/core/network/http`；`chat.ts` 的 `uploadForm` 暂留 `@/core/network/upload`（下一批随 upload 迁入 `api/upload`）
- **业务侧零逻辑改动**：38 个 stores / composables / components / views / tests 仅把 `@/core/network/endpoints` 改为 `@/api`；`paths.test.ts` 的 mock 同步指向 `@/core/network/http`
- **闸门升级**：`scripts/check-layers.mjs` 改为白名单 `LAYER_RULES`——`core/` 只允许依赖 `core/` 与 `types/`，新增 `api/` 只允许依赖 `api/` / `core/` / `types/`（均不得静态引 optional 与应用层）；探针验证三类违规均被拦截

**内核瘦身（第二批）：上传层迁入接口层**：`core/network/upload/` 整体迁到 `web/src/api/upload/`，内核只剩传输原语（`http` / `ws` / `uuid` / `safeRedirect`，约 650 行）
- **搬迁**：9 个文件（`deps/env/index/index.test/presign/retry/task/tracked/xhr`）随迁；文件内 `../http` 改 `@/core/network/http`
- **引用点 3 处**：`api/chat.ts`（`uploadForm`，上一批遗留的跨层引用归零）、`components/chat/UploadProgressStack.vue`、`main.ts`（`configureUploadDeps` 改 `./api/upload`）
- **闸门无需改动**：`api/upload` 只依赖 `api/` / `core/` / `types/` 与 `vue`，落回既有白名单；`npm test` 48 文件 476 用例、type-check、oxlint / eslint、build（gzip 387.8 KB）、contracts 全绿

**内核瘦身（第三批）：缓存原语与字节工具下沉**：`core/storage/` 迁到 `lib/storage/`，`core/codec/bytes.ts` 迁到 `optional/e2ee/bytes.ts`；内核只剩 6 个文件（`network/{http,ws,uuid,safeRedirect}` + `message/{envelope,agentEnvelope}`，约 648 行）
- **缓存原语**：`idb.ts` / `boundedCache.ts` 及两个测试 `git mv` 到 `web/src/lib/storage/`；5 个引用点（`VoiceMessage.vue`、`voiceWaveform.ts`、`uploadCache.ts`、`videoPosterCache.ts`、`messageCache.ts`）改 `@/lib/storage/*`；`lib/` 不在 `core/` / `api/` 白名单内，闸门无需改代码
- **字节工具**：`bytes.ts` 迁入 `optional/e2ee/`（E2EE 是唯一消费方）；`optional/e2ee/{conversation,identity,message,crypto.test}.ts` 改 `./bytes`，`stores/e2ee.ts` 与测试改 `@/optional/e2ee/bytes`（沿用既有 `ALLOW` 豁免）
- **验证**：`npm test` 48 文件 476 用例、type-check、oxlint / eslint、build（gzip 387.8 KB）、contracts、`check-layers` 全绿

**内核瘦身（第四批）：http 传输层去业务化**：UA 解析、设备 ID 与版本号从 `core/network/http.ts` 抽到 `lib/clientIdentity.ts`，由 `main.ts` 通过 `configureHttpDeps()` 注入请求头
- **抽离**：`detectClientType` / `getDeviceId` / `CLIENT_IDENTITY` / `clientRequestHeaders` 移到 `web/src/lib/clientIdentity.ts`（`appVersion` 从 `package.json` 读）；`http.ts` 不再读 `navigator`、`localStorage` 与 `package.json`，只保留传输逻辑
- **注入**：`configureHttpDeps({ clientHeaders })` 写入拷贝后的请求头，`request()` 与 `rawFetch()` 共用；未注入（如单测）不带 `X-Client-*` 头；`main.ts` 在 `app.use(pinia)` 之前装配；`stores/ws.ts` 的 `CLIENT_IDENTITY` 改从 `@/lib/clientIdentity` 导入
- **测试**：新增 `lib/clientIdentity.test.ts`（7 个用例：UA 解析、设备 ID 持久化与降级、请求头生成）；`http.test.ts` 新增 3 个注入用例（未注入不带头、`request()` / `rawFetch()` 共用、赋值时拷贝）；`api/upload/index.test.ts` 的签发用例显式注入请求头后再断言；`npm test` 49 文件 486 用例、type-check、oxlint / eslint、build（gzip 388.6 KB）、contracts、`check-layers` 全绿

**分层解耦：前端应用层反向依赖收口 + 后端分层护栏**：修掉 `stores` / `composables` 对 `components` 的反向依赖，前端分层闸门扩到应用层，新增后端 Go 包依赖校验
- **轻提示窄接口**：新增 `lib/notice.ts`（`setNoticeHandler`），`main.ts` 注册 `MessagePlugin`；`stores/ws.ts`、`stores/conversations.ts`、`composables/usePluginHost.ts` 改依赖 `@/lib/notice`，不再 import `@/components/ui/feedback`
- **纯规则下沉**：`components/chat/messageRules.ts` 及测试迁到 `lib/messageRules.ts`，`stores/conversations.ts` 与 chat 组件/工具改 `@/lib/messageRules`
- **前端闸门扩展**：`scripts/check-layers.mjs` 的 `LAYER_RULES` 新增 `lib` 白名单与 `stores` / `composables` / `components` 反向约束（不得依赖 components / views / router / features 等）；探针验证四类越层均被拦截
- **后端分层护栏**：新增 `scripts/check-layers-server.mjs`（214 个 Go 文件）校验 api 域间互导 / service→Gin / store→net/http / model 叶子 / 平台包等规则，接入 CI `repo` job 与 pre-push 常跑组；`server/internal/README.md` 同步
- **测试**：新增 `lib/notice.test.ts`（3 用例）；`npm test` 50 文件 494 用例、type-check、oxlint / eslint、build（gzip 389.5 KB）、contracts、两套 check-layers 全绿

### 文档

**更新日志精简与历史归档**：`CHANGELOG.md` 只保留 `[未发布]` 完整条目与各已发布版本摘要，完整原文按版本移入 `docs/changelog/`（英文镜像放 `docs/changelog/en/`）
- **摘要规则**：按分类保留主题要点（每类最多 8 条，超出标注「另有 N 项」），并在每个版本末尾给出 `完整记录` 链接；归档文件标题改为 `# 更新日志详细记录 · v<版本>（日期）`、正文 `###` 提到 `##`、仓库内相对链接按目录层级改写
- **校验豁免与官网链接**：`website/scripts/check-docs-sync.mjs` 对 `docs/changelog/` 豁免官网映射与死链检查（历史快照）；`DocsView.vue` 把未收录但位于仓库 `docs/` 下的 md 链接改写为 GitHub 原文地址，归档链接在官网可点且不再 404
- **维护约定**：见 `docs/changelog/README.md`（发版时把未发布全文归档，再在主文件补摘要）

## [0.19.0] - 2026-12-30

### 新增

- 群聊语音通话（mesh）

### 修复

- 后台系统设置面板样式丢失（运维卡片文字挤在一起）
- 站长可在后台配置语音通话服务器

完整记录：[docs/changelog/0.19.0.md](docs/changelog/0.19.0.md)

## [0.18.0] - 2026-12-30

### 新增

- 每次 PR 合并进 main 自动发布预发行版
- 本地开发一键启动 `scripts/dev.mjs`（后端热重载）
- 一键 push 前自检 `scripts/pre-push-check.sh`
- 语音通话接入 TURN 凭证网关与月度时长配额
- 语音消息波形与拖动进度
- 插件管理抽屉的「功能设置」更可用
- 官网文档站：本页目录 / 标题锚点 / 代码复制 / 侧栏筛选
- GitHub Actions 工作流详细日志

### 变更

- 在线更新改为统一从 GitHub 拉取发行版，新增稳定版 / 尝鲜版（预发行版）通道

### 修复

- 前端内核（`web/src/core`）健壮性：请求取消、上传与存储边界收口
- agentd（Rust 试点）：输出超限被误报成「执行失败」、退出时切断在跑的工具
- AI PR 审查不再被一次网络抖动刷红
- 手机端（<768）体验修复

### 性能

- AI PR 审查提速：按生产代码分档、收缩送审 diff、压缩网关等待
- WS 连接恢复提速与 E2EE 解密热路径
- 前端内核本地缓存去重复解析（`core/storage/boundedCache`）
- AI PR Review 升级 Gatekeeper 0.9.4
- AI PR Review 按风险分档推理
- PR 门禁与 CI 提速
- 本地自检与单测复跑提速
- Gatekeeper 第二遍专项审查改按高风险路径触发
- ……另有 3 项见完整记录

### 重构

- Web 端移除 Naive UI，UI 层完全自有
- 内核瘦身：E2EE 与端侧 Agent 下沉为可选层（`web/src/optional/`）
- 拆分两个超大模块

完整记录：[docs/changelog/0.18.0.md](docs/changelog/0.18.0.md)

## [0.16.0261226] - 2026-12-26

### 修复

- 头像改为公共 /avatars 路由

### 新增

- 服务端插件 `db.read` 只读数据库能力
- 官网首页体验完善
- 会话密钥版本化轮换（enc2 信封）
- 端到端加密本地体验

### 性能

- 后端鉴权热路径不再反射（约 2.1x）
- 后端限流键表去掉全局互斥锁（8 核 6.5x）
- 后端发消息链路少一次数据库往返（1.76x）
- 端到端加密解密热路径
- 消息合并热路径
- 本地消息搜索
- 会话侧栏排序

### 重构

- 后端超长文件按职责拆分（零行为变更）
- 前端网络层归位
- 会话存储按职责拆分
- 补会话规则测试
- 接口层按域拆分
- 本地缓存打开逻辑统一
- 版本逻辑补测试

完整记录：[docs/changelog/0.16.0261226.md](docs/changelog/0.16.0261226.md)

## [0.16.0] - 2026-12-20

### 修复

- API 响应被共享缓存导致后台列表为空、提示「服务返回了无法解析的响应」、其他账号看到默认头像
- 视频首帧每次刷新都要重新下载整段视频
- 缓存队列 thenable 告警

### 新增

- 在线视频预览支持音量调节

完整记录：[docs/changelog/0.16.0.md](docs/changelog/0.16.0.md)

## [0.15.0] - 2026-12-19

### 修复

- 代码审查缺陷修复 PR 门禁（#162 rebase + 回归修复）
- 跨端认证与文档口径对齐（扫码 `bind` 令牌 / 2FA 邮箱发码 / E2EE 托管说明）
- 文档口径与代码对齐（迁移版本号 / 自动更新默认值）
- 升级 Go 工具链与 x/net，修复 5 个已知漏洞并接入 govulncheck 门禁
- 接入 staticcheck 并修掉它报出的 12 处问题
- AI 审查升级到 Gatekeeper 0.9.2 并切换模型到 `sensenova-6.9-flash`
- 对象存储直传经加速域名失败（400 / 403 / `ERR_HTTP2_PROTOCOL_ERROR`）
- 用户侧 E2EE 开关与身份面板移除
- ……另有 16 项见完整记录

### 新增

- WS 契约补 JSON Schema 并接入 CI 逐帧校验
- 可选单二进制部署（`-tags embedweb`）
- 视频首帧海报捕获工具
- 三端同步开发（门禁 / 契约 / E2EE 行为）
- HTTP/2 与 HTTP/3（QUIC）部署支持
- 前端 Playwright 浏览器冒烟并接入 CI
- 自动加载视频偏好与内存保护
- 存活 / 就绪探针拆分
- ……另有 15 项见完整记录

### 变更

- Web 前端 UI 组件库由 TDesign 切换为 Naive UI

### 性能

- 路由级请求耗时直方图
- 耗时指标从 sum/count 升级为 Prometheus 直方图
- 会话侧栏虚拟化
- E2EE 历史解密不再重复取钥
- 贴底滚动请求按帧合并
- WS 扇出跳过离线用户
- WS 发消息热路径再省 1–2 次查库
- 聊天低频弹窗按需加载
- ……另有 9 项见完整记录

完整记录：[docs/changelog/0.15.0.md](docs/changelog/0.15.0.md)

## [0.14.0] - 2026-12-16

### 修复

- E2EE 表名与迁移不一致
- Gatekeeper 大 PR 审查预算不足
- E2EE 会话列名与迁移不一致
- 断线补齐不再误判全局 ID 空洞
- WS 重连加入 full jitter
- 优雅停机给 WS 明确的排水关闭码
- `/api/site` 缓存不再让配置变更滞后
- 侧栏搜索结果恢复语义化按钮
- ……另有 9 项见完整记录

### 新增

- 单机万连接基线工具
- Agent 会话运行时（P0）
- Agent 审计链（P1 第一批）
- Agent 工具审批（P1 第三批）
- Agent WASM 沙箱 agentd（P2）
- Agent SLO 指标（P5 第一批）
- 端侧 Agent（P4）
- Agent 市场深链（P5 第二批）
- ……另有 9 项见完整记录

### 变更

- AI 审查升级到 Gatekeeper 0.9.1 并切换到 SenseNova
- AI 审查全量双遍 + critical 三票校验
- 明确多实例只覆盖限流与踢线
- AI 审查与自动合并仅对项目成员开放
- AI 审查升级到 Gatekeeper 0.7.2
- AI 审查升级到 Gatekeeper 0.7.5 并针对 524 超时调优
- AI 审查升级到 Gatekeeper 0.7.7 并加整轮超时兜底
- AI 审查升级到 Gatekeeper 0.7.9 并按「关不掉的思考」调优
- ……另有 9 项见完整记录

### 性能

- E2EE 密码学按需加载
- 发消息热路径去掉全量 rune 切片
- 插件宿主改为按需加载
- WS 巡检一轮一查
- 登录页二维码库按需加载
- 合并转发卡片按需加载
- 会话活跃时间只写不读
- WS 握手改为一次轻量 JOIN
- ……另有 18 项见完整记录

### 安全加固

- E2EE 身份安全加固
- 插件宿主与出站请求
- 上传与接口
- 后台密钥回显
- 自动更新默认关闭，更新源强制 https
- WASM 单实例内存上限 256 MiB
- 内存限流改为按最后访问时间淘汰
- 安装器校验数据库密码字符集
- ……另有 13 项见完整记录

完整记录：[docs/changelog/0.14.0.md](docs/changelog/0.14.0.md)

## [0.13.2] - 2026-12-11

### 新增

- 视频消息自绘播放器
- 图片预览可缩放
- 好友申请幂等与撤回
- 聚合登录按 `sub` 绑定

### 变更

- Gatekeeper 门禁策略显式化
- AI PR 审查从 PR-Agent 切换为 Gatekeeper
- `api/admin` 按职责拆包
- 鉴权热路径跳过用户大字段
- 插件列表不再读 WASM 大字段
- 会话活跃时间写库节流
- 后台概览计数缓存

### 修复

- 系统设置首次进入/切换页签不加载或覆盖修改
- 对象存储服务商预设未加载
- 设置页布局行串用页面栅格类
- 设置页锚点滚动乱跳
- 对象存储配置不完整时回退本地
- LIKE 转义补全
- metrics token 定长比较
- 合并后 head 分支删除恢复
- ……另有 10 项见完整记录

### 安全加固

- 代码扫描告警修复（CodeQL）
- 在线更新执行仅站长可执行
- 全文搜索收敛 BOOLEAN 操作符
- LIKE 转义显式化
- 迁移密钥比较无固定长度侧信道
- 生产指标端点默认关闭匿名访问
- 前端依赖安全升级
- 预签名直传绑定文件大小

完整记录：[docs/changelog/0.13.2.md](docs/changelog/0.13.2.md)

## [0.13.1] - 2026-12-06

### 新功能

- 源码更新按变更范围选择性编译

### 项目结构治理

- 文档按域拆分
- 文档检查入 CI
- 测试目录归位
- 前端视图分域
- WASM 示例归位
- 后端领域边界说明
- 后端按域拆包（Phase 2）
- 删除拆包兼容层（Phase 3）
- ……另有 4 项见完整记录

完整记录：[docs/changelog/0.13.1.md](docs/changelog/0.13.1.md)

## [0.13.0] - 2026-12-05

### 新功能

- 邮件模板本地化与云端同步
- SES 模板 ID 后台可视化编辑
- 实时源码编译更新（调试功能，默认关闭，站长密码授权；轮询 main 分支提交，编译完成后才替换并重启）
- 在线更新支持 release / source 双模式与下载进度
- 源码更新改用一次性工作区，不再污染安装目录
- 官网插件市场「一键装进应用」闭环
- 市场元数据单一真源
- 升级版本过渡可见
- ……另有 5 项见完整记录

### 修复

- 注册页验证码按钮溢出卡片
- 启用聚合登录时隐藏本机注册入口
- 全部登录路径强制两步验证
- 两步验证恢复码与文案
- 上传全类型直传对象存储
- 文件地址走后台 CDN 域名
- 上传进度小窗深浅适配
- 后台角色边界
- ……另有 41 项见完整记录

### 重构与清理

- 前端时间格式化收敛
- 头像兜底色常量化
- 后端 handler 公共工具收敛
- 文本截断工具下沉

### 重构与解耦

- 好友域业务规则归位内核
- 会话生命周期业务规则归位内核
- 群成员治理归位内核
- 代码结构优化
- 用户治理归位内核

### 可观测性与健壮性收敛

- 静默失败补齐服务端日志
- 插件出站错误不再泄漏底层细节
- Docker Compose 探活
- 令牌收敛续补
- 纯逻辑单测补齐

### 文档与协同

- 新增《项目组架构与集成》总览文档
- 新增跨端契约金样本
- 新增《Git 开发与提交规范》
- Git 流程补齐分支与 PR
- 新增《代码审查技能》
- 新增《邮件模板》

### 性能优化

- 聊天首屏体积下降
- 站点配置轮询不再触发整屏重渲

### 代码结构优化（纯重构）

- 后端通话：合并 `endCall` / `endCallForDevice` 的公共收尾为 `finishCall`（清理状态 + 双方广播 ended），删除未被调用的 `newCallID` 死代码；结束路径只有一处实现。
- 前端通话：抽取 `components/call/logic.ts`（类型 / 帧过滤规则 `shouldHandleFrame` / `formatDuration` / `normalizeMediaType`），`CallOverlay.vue` 改为消费纯函数，过滤规则从散落各分支的 if 收敛为单一可测函数；新增 7 个 vitest 用例（过滤规则与格式化）。
- 测试：提取 `newCallTestHub` 消除后端通话测试里重复的 Hub/Client 构造样板。
- 以上均为结构优化，**功能行为与站长开关保持不变**。
- 本轮整理继续收敛重复实现：推送预览文案统一为 `service.PushPreview`（WS 通知与服务端插件宿主共用），撤回判定抽为 `messageRules.canRecallMessage`（消息主区与行组件共用），单聊对方昵称查询抽为 `MessageStore.singleConvPeerNames`。
- 死代码清理：删除未再被引用的 store/handler/middleware/plugin 包装方法与兼容回退（含 `favoriteFallback`、多处未调用导出函数）、图片缩略图服务及测试、前端未使用的类型与 CSS 规则；`Hub.IsOnline` 收敛为 `Online` 别名。
- 测试补齐：新增验证码冷却、推送预览、站点轮询浅比较、撤回规则 4 组单测/回归；集成测试清理 `login_attempts` 避免重复跑套件后账号被锁。
- 本轮均为结构与测试整理，REST/WS 契约无变化，站长开关与功能行为不变。

### 站长通话开关

- 新增站点设置 `site.callEnabled`（默认开）：站长后台「系统设置 → 站点信息」可用 UiSwitch 关闭语音/视频通话。
- 关闭后三重生效：前端隐藏语音/视频入口；`/api/call/config` 返回 403；WS `call.*` 信令统一拒绝（不只是隐藏按钮）。
- 后台 API 用指针接收该字段，老前端整体 PUT 未传时保持原值，避免升级后误关；`/api/site` 下发 `call.enabled` 供前端消费。

### 语音通话

- 单聊主区新增「语音通话」入口（与视频按钮并排），复用同一套 `call.*` 信令，仅 `mediaType:'audio'` 不同。
- 语音模式只请求麦克风权限（不请求摄像头），通话窗展示对方头像而非黑屏视频区，远端音轨通过隐藏 `<audio>` 元素播放；`ontrack` 按轨道类型分流，避免语音通话误绑视频元素。
- 后端对 `mediaType` 做白名单归一化（仅 audio/video，未知值回落 audio），并补端到端单测验证语音邀请与归一化。
- 中英文案新增 `call.startAudio` / `call.startVideo`。

### 视频通话审查修复

- H1 被叫无法回 answer
- H2 重复 callId
- H3 timer 竞态
- H4 断线残留

### 一对一视频通话（WebRTC）

- 端到端音视频通话
- 来电弹窗 + 通话悬浮窗
- ICE 配置可部署
- 边界

### 文档与契约校准

- `API文档.md` 补齐 8 类已实现端点
- `设计文档.md` §8.3 SDK 权限表升至 v5
- 前端契约字段补齐

### 功能缺失修复

- SDK v5 权限白名单补齐
- nginx 部署示例适配 `/app/`
- 官网文档站错链修复
- 插件市场补收 conv-stats
- WS 契约字段校准

### 架构解耦与水平扩展准备

- REST 限流统一到共享配额
- 跨实例踢线广播
- 限流计数原子化
- 业务规则归位内核（第二批）
- 前端跨端依赖治理

### 插件能力全景扩展（SDK v5）

- 用户插件 API 扩展
- 描述式 UI 扩展
- 服务端 WASM 宿主 API 扩展
- 示例

### 服务端 WASM 插件与 AI 代理

- WASM 服务端运行时（迁移 0036）
- 宿主能力
- 服务端统一 AI 代理
- 示例与文档

### 插件体系（双层架构）

- 用户插件完整页面（SDK v3）
- 用户级服务端数据
- 管理员服务端插件
- 示例与文档
- 集成期修复

### 插件能力增强（SDK v2）

- 宿主 API 扩展
- 描述式 UI 扩展
- 示例与文档

### 安全与部署加固

- 找回密码令牌哈希存储（迁移 0034）
- DB_DSN 无弱默认值
- 日志脱敏
- HTTPS 与安全响应头
- 生产日志风险阻断
- 错误信息不外泄

### 性能（3Mbps 目标）

- web 首屏减重
- SW 缓存策略优化
- 预压缩产物

### 体验优化（设置页）

- 信息架构
- 控件与状态统一
- 内容细节
- 视觉与可访问性
- 设置页细节复修
- 同设备重复登录不再刷会话
- 服务端版本可注入
- 站长后台视觉重构

完整记录：[docs/changelog/0.13.0.md](docs/changelog/0.13.0.md)

## [0.12.0] - 2026-11-23

### 变更

- 图片统一转 WebP（服务端兜底）
- 音视频流传优化（流式 / 延迟 / 分层 / 按需 / 预加载）
- 前端性能优化（图片 / 分包 / 渲染路径 / 长任务）
- 业务规则归位 service 内核（第一批）
- 跨端视觉风格统一（第一批）
- 高内聚低耦合治理（第一批）
- 安全加固：单设备撤销现在真正生效
- 头像改存存储层（本地默认，接入对象存储后自动上云）

### 新增

- 桌面端聊天能力接入
- 统一登录中心（OAuth Provider）对接就绪
- 扫码登录跨端闭环落地
- 多端接入能力（面向 desktop / mobile / SSO / Hub）
- JWT 增加 `sid` 会话标识
- 对象存储服务商预设 + 连接自检
- 邮件多通道（SMTP + HTTP API）

完整记录：[docs/changelog/0.12.0.md](docs/changelog/0.12.0.md)

## [0.11.1] - 2026-11-23

### 性能

- 列表头像改用 64×64 缩略图（第五轮）
- 热路径读放大与广播受众扫描修复（第四轮）
- 热路径查询与渲染开销削减（第三轮）
- 自动更新（发现新 Release tag 自动升级）

完整记录：[docs/changelog/0.11.1.md](docs/changelog/0.11.1.md)

## [0.11.0] - 2026-11-23

### 变更

- 性能深水区:成员缓存 / 日志异步化 / 消息行组件化 / 索引化 / 反馈组件自研
- 性能：WS 与列表热路径优化（服务端查库削减 + 前端渲染热点消除）
- 插件内核信任链补强（升级重确认 / 安装审计 / 事件权限表收口）
- 安装 / 更新源改为仅 GitHub
- 图片改为「每张只存一份」
- 迁移口径改为「只迁本人数据」

### 修复

- 插件顶层变量会顶掉宿主注入的 SDK
- 描述式 UI 强制要求 props 导致纯结构面板被判非法
- 安全：清除文档中的明文凭据（含历史重写）
- 旧站迁移跳转地址写死了生产域名
- `/api/migrate/*` 四个端点没有限流
- 从根路径迁到 `/app/` 后旧 Service Worker 继续接管官网
- 401 跳登录的 `redirect` 会盲切路径前缀
- 下拉列表一滚动就整块消失
- ……另有 53 项见完整记录

### 新增

- 合并转发升级为聊天记录卡片
- 两步验证 2FA（默认关闭，可开可关）
- 扫码登录（桌面 ↔ 手机端）
- 插件内核补充与加固（SDK v1 / select / 安全面收口）+ 内核单元测试
- API 文档（对接者手册）
- CI 工作流
- 前端分层结构落地（core/network 统一网络层 + features 模块骨架 + 令牌审计闸门）
- 插件沙箱媒体能力（内核通用能力，无业务语义）
- ……另有 11 项见完整记录

### 文档

- 按当前代码回写 `docs/architecture/设计文档.md`（功能范围 / 目录 / 数据表 / 完整 REST 与 WS 帧）、`docs/backend/后端需求规格.md`、`docs/frontend/前端技术方案.md`、`docs/ops/运维手册.md`、`web/README.md`、`server/README.md`；修复对已删除的 `update.ps1` / `coverage.ps1` 的引用与 CHANGELOG 中串行的条目。
- 新增 [`docs/backend/安全与迁移指南.md`](docs/backend/安全与迁移指南.md)：把本轮修复整理成接手文档——`/uploads` 鉴权与 cookie 生命周期、登出与 `token_version`、WS 全帧复核与 token 日志风险、插件沙箱/CSP/权限与**裸 `fetch` 已失效**、上传嗅探与 GC 规则、`0023`–`0025` 迁移的上线/回滚、Docker 版本与镜像源参数。README、设计文档、后端需求规格、运维手册、插件开发、前端技术方案同步加入索引并纠正旧描述（`/uploads` 公开长缓存、SMTP 静默降级、`logout-others` 只复核不踢线、单聊“先查后插可接受”等）。

完整记录：[docs/changelog/0.11.0.md](docs/changelog/0.11.0.md)

## [0.10.3] - 2026-11-06

### 新增

- 发行版安装与更新（不再需要在服务器上编译）
- 站长后台图形化更新（在线更新页签）
- 安装/卸载体系完善
- 热更新（升级不停机）
- 一键安装脚本（宝塔面板风格）
- 安装脚本密码透明化
- 设置页本地缓存管理
- 消息流阅读辅助
- ……另有 1 项见完整记录

### 修复

- 补齐 `server/.env.example`
- 发行包二进制无可执行位（203/EXEC）
- 端口问答恒跳过导致部署失败
- sha256 校验被 Gitee 反盗链页击穿
- install.sh 自动装 MySQL 后建库失败（ERROR 1698）
- install.sh 跳过提示与 --force 参数
- install.sh 因未定义变量中断安装
- 通知抽屉文案编译失败

### 性能

- 图片消息缩略图
- 消息搜索 FULLTEXT

完整记录：[docs/changelog/0.10.3.md](docs/changelog/0.10.3.md)

## [0.10.2] - 2026-11-06

### 性能

- 上传不再整块进内存
- 本地存储配额缓存

完整记录：[docs/changelog/0.10.2.md](docs/changelog/0.10.2.md)

## [0.10.1] - 2026-11-06

### 修复

- 发送失败只能看不能重试
- 断线没有任何提示
- 手机端详情抽屉过宽
- 手机端视频气泡偏小

### 变更

- 转发与举报浮层支持 **`Esc` 关闭**，并在打开时把焦点移入面板（此前键盘用户会被困在浮层里）
- `web/package.json` 版本对齐为 `0.10.1`（不参与界面展示，仅避免与 git tag 混淆）

完整记录：[docs/changelog/0.10.1.md](docs/changelog/0.10.1.md)

## [0.10.0] - 2026-11-06

### 新增

- 视频消息
- 注册邮箱验证
- 换绑邮箱需验证
- 消息内容搜索
- 插件支持 TypeScript + 扩展点增强
- 媒体消息
- 表情包
- IM 体验增强
- ……另有 17 项见完整记录

### 变更

- 表情回应暂未开放
- 撤回提示 3 分钟后自动移除
- 信息架构重整
- 空会话门面标记改用产品 favicon

### 修复

- 会话详情抽屉点不动
- 撤回一致性
- 转发与合并转发
- 消息可靠性
- 认证链路
- 后台设置
- 群与成员
- 消息列表与搜索
- ……另有 1 项见完整记录

### 性能

- 会话列表少读一个数量级
- `/api/site` 不再全表 `COUNT`
- 补齐 `messages.sender_id` 索引
- 前端

### 安全

- 请求体大小限制
- 安全响应头
- 重置链接不再默认写入日志
- `/ws` 关闭 nginx 访问日志

完整记录：[docs/changelog/0.10.0.md](docs/changelog/0.10.0.md)

## [0.9.0] - 2026-10-25

### 新增

- 用户自定义头像
- 个人资料卡
- 飞书式四栏布局
- 认证页背景可自选
- 统一设置页
- 覆盖率工具

### 修复

- `text/plain` 等类型上传永远被拒
- 迁移版本号重复
- 同一好友重复出现两次
- 收藏夹打开即白屏
- 消息时间戳行显示不全
- UnoCSS 透明度修饰对 CSS 变量无效
- 有 admin 权限却进不去后台
- 详情面板「退群」按钮被压扁成细线
- ……另有 10 项见完整记录

### 性能

- TDesign 改为按需引入（移除 `app.use(TDesign)` 全量注册），组件随路由分包：**首屏 gzip 262 kB → 104 kB**
- `vite-plugin-vue-devtools` 仅开发环境启用

完整记录：[docs/changelog/0.9.0.md](docs/changelog/0.9.0.md)

## [0.8.0] - 2026-10-24

### 新增

- 统一动效系统：路由 / 会话切换过渡、消息入场与微交互
- 聊天界面体验优化与「添加好友」弹窗（会话列表、新建菜单、空会话页、资料区四处入口）
- 单聊资料面板的「添加好友 / 同意申请」操作
- 会话列表分组筛选（全部 / 未读 / 单聊 / 群聊）
- 头像 / 昵称变更通过 WebSocket 实时同步到会话、好友与群成员列表

完整记录：[docs/changelog/0.8.0.md](docs/changelog/0.8.0.md)

## [0.7.0] - 2026-10-24

### 新增

- 沉浸式登录页：背景场景组件 `AuthScene`（可换自定义背景图）、居中卡片、注册改链接切换
- 找回密码页重做：复用同一套场景、两步进度指示、保留已填邮箱
- 协议同意勾选框：登录态默认勾选、注册态要求主动勾选、状态本地记忆
- favicon 接入与移动端 `theme-color`（随亮暗主题切换）

### 变更

- 界面文案去开发化：注册副标题、找回密码提示、邮箱说明、后台版本提示改为面向用户的表述，内部规则集中到 README
- 《用户协议》《隐私协议》入口只保留在登录 / 注册页

完整记录：[docs/changelog/0.7.0.md](docs/changelog/0.7.0.md)

## [0.6.0] - 2026-10-24

### 修复

- 撤回时未读数可能为负
- 群主转让后权限判断不一致
- 重复入群返回 500
- 登录 / 注册限流绕过（收紧可信代理网段）
- GORM 日志明文打印 SQL 参数

### 新增

- 统一动效与主题令牌体系（`--mc-*`）
- 插件面板的声明式渲染白名单

完整记录：[docs/changelog/0.6.0.md](docs/changelog/0.6.0.md)
