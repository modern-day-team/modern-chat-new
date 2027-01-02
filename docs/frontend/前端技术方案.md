# ModernChat 前端技术方案（web/）

> 面向"要改前端"的人：讲清**结构、状态、实时链路、性能约定与易踩的坑**。
> 接口契约见 [后端需求规格.md](后端需求规格.md)，产品与架构取舍见 [设计文档.md](设计文档.md)。

---

## 1. 范围与技术栈

前端是 Vue 3 单页应用，**不依赖任何后端渲染**：所有数据来自 REST（`/api/*`）与一条长连接（`/ws`）。

| 层 | 选型 | 版本 |
|---|---|---|
| 框架 | Vue 3（`<script setup>` + Composition API） | ^3.5.42 |
| 构建 | Vite | ^8.2.2 |
| 语言 | TypeScript | ~6.0.0 |
| 状态 | Pinia | ^4.0.3 |
| 路由 | Vue Router | ^5.3.1 |
| 国际化 | vue-i18n | ^11.4.16 |
| 样式 | **UnoCSS** | ^66（原子类，颜色映射 `--td-*` / `--mc-*` 变量） |
| 组件 | **`components/ui/Ui*`（自研）** | 18 个 `Ui*` 控件覆盖全部界面（含表单字段壳 `UiFormField`、表格 `UiTable`、分页 `UiPagination`）；**无第三方组件库依赖**：TDesign（2026-12-19）与 Naive UI（2026-12-27）均已移除 |
| 图标 | 本地 `components/ui/icons.ts` | 项目内联 SVG 图标集（39 个，无外部依赖） |
| 大列表 | vue-virtual-scroller | ^3.0.5 |


设计原则：**内核尽量薄**。账号 / 好友 / 会话 / 文本 + 图片 + 语音 + 视频消息 / 插件运行时属于内核；表情回复、Markdown、主题皮肤、机器人等增强由插件提供，前端提供 **22 个**白名单声明式组件给插件渲染（`text / image / button / input / select / textarea / checkbox / switch / segmented / card / list / divider / link / table / progress / badge / tabs / steps / empty / loading / upload / markdown`，清单与 `web/src/composables/plugin/uiDesc.ts` 的 `ALLOWED_COMPONENTS` 保持一致）。

---

## 2. 目录结构

```
web/src/
├── main.ts                 # 应用装配：pinia / i18n / router、依赖注入（upload deps / http 客户端标识）；不注册任何组件库插件（见 §7）
├── App.vue                 # 根组件：RouterView + 全局样式
├── core/                   # 【内核】传输原语；同步可用、不含业务与密码学库/浏览器 AI
│   ├── network/            # 网络层（统一出口，业务只经此对接后端）
│   │   ├── http.ts         # fetch 封装：Bearer 注入、错误归一化、401 清 token；透传调用方 AbortSignal；客户端标识经依赖注入
│   │   ├── ws.ts           # WebSocket 传输内核：连接/心跳/退避重连（full jitter）/握手超时/online 快速恢复/握手统计
│   │   ├── uuid.ts         # UUID v4（非安全上下文回退 getRandomValues / Math.random）
│   │   └── safeRedirect.ts # 站内跳转白名单
│   └── message/            # 消息信封的**判定与解析**（无密码学原语）
│       ├── envelope.ts     # enc1./enc2. 前缀与 isEncrypted（渲染必须同步判断）
│       └── agentEnvelope.ts# 端侧 Agent 回复信封的 JSON 编解码
├── api/                    # 【接口层】后端交互用例：只依赖 core/ 与 types/，应用能力走注入
│   ├── {auth,user,chat,agent,plugin,admin,site}.ts  # 按域拆分的 REST 用例
│   ├── upload/             # 上传编排：task（卡片/并发闸门）/ xhr（进度传输）/ retry（退避重试）
│   │                       #   / presign（直传签发→直传→confirm）/ env（信封解包）/ deps（依赖注入）
│   │                       #   / tracked（主流程 + uploadForm 入口）；超时 / 取消 / 统一 rawFetch
│   ├── types.ts            # 接口类型集中定义
│   ├── paths.ts            # 路径拼装（encodeURIComponent 口径）
│   └── index.ts            # barrel：业务代码统一从 '@/api' 导入（上传从 '@/api/upload' 导入）
├── lib/                    # 【客户端基础设施】共享原语与依赖倒置接口（core/ 与 api/ 不得引用）
│   ├── clientIdentity.ts   # 客户端标识：UA 解析 / 设备 ID / 版本号（main.ts 注入 http 请求头；WS 握手共用）
│   ├── notice.ts           # 轻提示窄接口（stores / composables 用它，main.ts 注册 MessagePlugin 实现）
│   ├── messageRules.ts     # 消息规则纯函数（撤回时限 / @ 成员识别 / 媒体类型判定 / 通话记录对方 id）
│   └── storage/            # 本地缓存原语（原 core/storage）
│       ├── idb.ts          # IndexedDB 打开器（消息/上传/首帧缓存共用；密钥库独立）
│       └── boundedCache.ts # 带上限 localStorage JSON 缓存（语音时长/波形共用；解析镜像）
├── optional/               # 【可选层】只能被动态 import，不进主包
│   ├── e2ee/               # X25519 身份、会话密钥包装、AES-GCM 信封（noble 曲线独立分包）；bytes.ts 零依赖字节工具
│   └── agent/              # 端侧 Agent：ondevice/（浏览器内置模型适配）+ preset.ts（市场深链）
├── features/               # 业务模块（独立开发、互不侵入，各含 README 边界规则）
│   ├── chat/               # 聊天（现有 components/chat 逐步迁入）
│   ├── contacts/           # 联系人（好友关系；现嵌在聊天侧栏呈现）
│   └── settings/           # 设置（外观/偏好/账号安全）
├── stores/                 # Pinia（见 §3）
│   ├── auth.ts             # token + 当前用户 + isAdmin
│   ├── ws.ts               # WS 业务状态机：在线集合、断线横幅、帧分发、会话探测
│   ├── conversations.ts    # 会话列表、消息缓存、未读、筛选、发送与乐观消息
│   ├── conversations/      # 从 conversations.ts 抽出的子系统：indexing（索引与缓存队列）/
│   │                       #   drafts（草稿去抖与输入态）/ members（成员缓存）
│   ├── friends.ts          # 好友与申请
│   ├── favorites.ts        # 收藏 id 集合与抽屉数据
│   ├── e2ee.ts             # E2EE 身份私钥、会话密钥环、加解密与开关
│   ├── agents.ts           # Agent 管理 / 绑定 / 审计 REST 与 AgentBrief 缓存
│   ├── badge.ts            # 标签页未读角标（轻量，不进 conversations chunk）
│   ├── plugins.ts          # 插件清单
│   ├── layout.ts           # 三块区域的宽度 / 常驻 / 抽屉形态（localStorage）
│   ├── site.ts             # 站点公开配置（30s 轮询、可见性暂停）
│   ├── messageCache.ts     # 消息本地缓存（IndexedDB，按会话增量持久化）
│   ├── callLauncher.ts / groupCall.ts / videoAutoLoad.ts # 通话发起编排 / 群语音通话状态 / 视频自动加载策略
│   └── prefs.ts            # 语言 / 主题 / 认证页背景 / 全站页面背景 / 通话窗口偏好（持久化）
├── composables/
│   ├── useWebSocket.ts     # 连接生命周期：挂载连接、卸载断开、绑定上行出口
│   ├── plugin/             # 插件宿主子模块：uiDesc（描述校验）/ permissions（权限表）
│   │                       # / sandbox（CSP 与引导 HTML）；usePluginHost.ts 为编排器
│   ├── pluginHostLazy.ts   # 没有启用插件时不下载宿主 chunk
│   ├── usePluginHost.ts    # 插件宿主编排：iframe 沙箱生命周期、postMessage 协议、事件总线
│   ├── notifications.ts    # 桌面通知 / Web Push 开关与发送
│   ├── announcement.ts     # 全站公告本地已读位置
│   ├── localCache.ts       # 本地缓存统计与清理（Cache Storage，不碰偏好）
│   ├── format.ts           # 时间/时长格式化唯一出口（formatHm / formatDateLabel / formatDuration…）
│   ├── clipboard.ts        # 剪贴板写入 + execCommand 回退（http 内网可用）
│   ├── download.ts         # 附件/图片下载辅助
│   ├── uploadCache.ts / useUploadCacheUrl.ts # 上传后本地 IndexedDB 数据 URL 缓存与读取
│   ├── videoPoster.ts / videoPosterCache.ts / videoPreview.ts / videoMetaQueue.ts # 视频首帧封面、探测与元数据并发队列
│   ├── videoMemoryGuard.ts / singleVideoPlayback.ts / useCallWindowTarget.ts / useFloatingWindow.ts
│   │                       # 视频内存保护 / 全局单视频播放互斥（通话视频豁免）/ 通话独立窗口 / 浮窗拖动调大小
│   ├── useMediaQuery.ts    # 与 assets/grid.css 同一套断点的 JS 侧
│   ├── useOverlay.ts       # 浮层焦点圈定 / body 滚动锁 / 层级栈
│   └── useAppI18n.ts       # t / te（错误消息映射）
├── components/
│   ├── chat/               # AppRail / GroupPane / ConvSidebar / ConversationRow / MessagePane /
│   │                       # MessageComposer / MessageRow / DetailPanel / PluginDrawer (+ pluginDeps / pluginSettings 纯逻辑) / FavoriteDrawer /
│   │                       # NotificationDrawer / AnnouncementDialog / VoiceMessage / VoiceWaveform /
│   │                       # VideoPlayer (+ VideoThumb) / MergeForwardCard / ProfileCard / AddFriendDialog / E2EEPanel /
│   │                       # AgentManagerDialog / AgentApprovalDialog / UploadProgressStack
│   ├── common/             # AuthScene（认证页背景场景）/ AvatarBadge（头像统一入口）/ QuickPrefs /
│   │                       # AppBackgroundPicker（全站页面背景）/ PaneResizer / ContextMenu /
│   │                       # ImageLightbox / VideoLightbox
│   ├── call/               # CallOverlay / GroupCallOverlay（一对一与群聊通话浮层）/ logic.ts / quality.ts（画质档位与自适应）/ sfu.ts（SFU 连接）
│   ├── admin/              # OwnerTransferPanel
│   ├── ui/                 # 自研控件层（见 §8.1）：UiButton / UiInput / UiTag / UiBadge /
│   │                       # UiSelect / UiSlider / UiSwitch / UiCheckbox / UiInputNumber /
│   │                       # UiTooltip / UiPopup / UiDialog / UiDialogHost / UiDrawer / UiMessageHost
│   │                       # + SettingsRow / SettingsSegmented 辅助组件 + UiFormField / UiTable / UiPagination
│   │                       # + icons（本地图标集）
│   └── declarative/        # 插件声明式 UI 渲染器（22 个白名单组件，含 markdown 解析器）
├── views/                  # auth（Auth/Forgot/QrConfirm/SsoCallback/Maintenance）/ chat（ChatLayout/Join/
│                           # PluginPage/ServerPluginPage）/ settings / legal / admin（含 AdminCallPanel 通话管理、设置各分组）
├── router/index.ts         # 路由 + 登录态与站长守卫
├── i18n/                   # zh-CN.ts / en-US.ts / errors.ts（服务端中文错误 → 英文）
├── content/legal.ts        # 用户协议 / 隐私协议正文
├── types/proto.ts          # WS 帧与业务实体的类型契约（与后端共用口径）
└── assets/                 # tokens.css（项目自有 --td-* 令牌）+ main.css（--mc-* 辅助令牌/工具类/动效关键帧）+ grid.css
```

### 2.1 分层与模块边界（高内聚低耦合）

```
views / features/*        业务层：只调用 stores 与 api 用例，不拼 URL、不发裸 fetch
stores / composables      状态与组合层：状态机、副作用编排；跨模块能力经 store 暴露
api/                      接口层：REST 用例清单（typed）；只依赖 core/ 与 types/，应用能力走注入
core/                     内核：同步可 import，不含业务、第三方密码学库与浏览器专有 API
optional/                 可选层：只允许动态 import()，按需下载
components/ui             自研控件层：所有页面共享，令牌化样式
components/declarative    插件声明式 UI 渲染器（内核）
```

**内核 / 接口 / 可选层分层（`core/` → `api/` → `optional/`）**

内核要薄——分界线是「它是不是传输原语」：REST 用例清单（原 `core/network/endpoints`）属于业务可用例，
放在 `api/` 接口层，内核只留 `http/rawFetch/ws` 等传输能力。

| 判据 | 归属 |
|---|---|
| 渲染时必须同步判断（密文前缀、Agent 信封 JSON） | `core/` |
| 传输原语（http / rawFetch / ws）、错误归一化 | `core/` |
| REST 用例清单（typed API client） | `api/` |
| 本地缓存原语（idb / boundedCache） | `lib/storage/` |
| 客户端标识（UA 解析 / 设备 ID / 版本号） | `lib/clientIdentity.ts`（`main.ts` 经 `configureHttpDeps` 注入 http） |
| 零依赖字节工具（base64url / UTF-8，仅 E2EE 使用） | `optional/e2ee/` |
| 第三方密码学库（noble 曲线）、Web Crypto 加解密 | `optional/e2ee/` |
| 浏览器专有 API（`window.ai` / `LanguageModel`） | `optional/agent/` |

规则与闸门：

- **`core/` 只允许静态依赖 `core/`、`types/` 与第三方包**：不得静态 import `optional/`、`api/` 与任何应用层
  （`stores/` / `composables/` / `i18n/` / `components/` / `views/` / `features/` / `router/` / `lib/`）。
  `import type` 与动态 `import()` 放行，测试文件不参与校验。
- **`api/` 只允许静态依赖 `api/`、`core/`、`types/` 与第三方包**：不得静态 import `optional/` 与应用层；
  需要应用能力时走注入点——上传层通过 `api/upload/deps.ts` 的 `configureUploadDeps()` 注入
  站点中转开关、文案与 `cacheUploadedBlob`（`main.ts` 装配，未注入时用保守默认值），不再直接
  import `@/stores/site` / `@/i18n`。
- **`lib/` 只允许静态依赖 `lib/`、`core/`、`types/` 与第三方包**：共享基础设施不得反向依赖状态层 /
  组件层；需要 UI 或运行时能力走注册/注入（如 `lib/notice.ts` 的 `setNoticeHandler` 由 `main.ts` 装配）。
- **应用层反向依赖也受约束**：`stores/` 与 `composables/` 不得静态 import `components/` / `views/` /
  `router/` / `features/`；`components/` 不得静态 import `views/` / `router/` / `features/`。
  状态层要弹轻提示时依赖 `lib/notice` 窄接口（`main.ts` 注册 `MessagePlugin` 实现），纯规则放 `lib/`
  （如 `lib/messageRules.ts`），不再直接 import `@/components/ui/feedback` 或组件目录里的纯逻辑。
- `optional/` 可以静态依赖 `core/`（方向只能由外向内）；除登记例外外，其他目录不得静态 import `optional/`。
- 闸门：`node scripts/check-layers.mjs`（已接入 CI 前端 job）按白名单 `LAYER_RULES` 校验上述分层
  （core / api / lib 为白名单，stores / composables / components 按允许集反向约束）；
  `core/` 与 `api/` 无豁免通道，`stores/` 里的静态引用 optional 例外登记在脚本 `ALLOW` 表并注明原因
  （当前仅 `stores/e2ee.ts`——会话密钥环需要同步调用 AES-GCM 信封与字节工具，把 message 也动态化会迫使
  e2ee store 全部读写变异步）。
- 现状收益：noble 曲线独立分包（`ed25519-*.js`），端侧 Agent 实现独立分包（`agent-*.js`），
  两者都不在主入口 chunk 的引用列表里。

- **网络层统一出口**：REST 走 `core/network/http` 的 `http()`（Bearer 注入、错误归一化、401 清 token）；
  非 JSON 响应走同文件的 `rawFetch()`（同一套鉴权 / 超时 / 401 / 取消语义）。调用方传入的
  `AbortSignal` 透传到底层请求：预取消不发请求、进行中取消原样抛 `AbortError`（不归一成超时 `ApiError`）。
  并发 401 走单飞：同一失效会话只清理一次登录态、只回调一次 auth store、只跳转一次，写入新 token 时复位。
  客户端标识请求头（`X-Client-Platform` / `Type` / `Version` / `Device-ID`）不再由内核解析：
  `lib/clientIdentity.ts` 负责 UA 解析 / 设备 ID / 版本号，`main.ts` 启动时经 `configureHttpDeps()` 注入
  （未注入时不带这些头）；`CLIENT_IDENTITY` 同时供 `stores/ws.ts` 拼 WS 握手 query 参数。
  端点一律登记在 `api/` 接口层用例清单里（`@/api` barrel；类型 `api/types.ts`，路径拼装 `api/paths.ts`）；
  WS 传输（连接/心跳/退避重连/握手统计）在 `core/network/ws` 的 `WsChannel`，不含业务。
  业务侧的 WS 状态机（在线集合、断线横幅、kicked 下线、会话探测）在 `stores/ws.ts`，
  通过回调驱动通道——传输不 import 业务 store，依赖方向恒为 `业务 → core`。
- **本地缓存原语**：`lib/storage/idb.ts`（IndexedDB 打开器）与 `lib/storage/boundedCache.ts`
  （带上限 localStorage 缓存，语音时长 / 波形共用）只做存储原语，不含业务键名；
  业务侧不得各自再写 open / 降级或淘汰逻辑。它们属于应用层共享基础设施（不在 `core/` 与 `api/` 白名单内），
  `core/` 与 `api/` 不得引用。
- **业务模块互不侵入**：`features/{chat,contacts,settings}` 各含 README（归属清单 + 边界规则）。
  规则：模块间只允许经由共享层（stores / core/ / api/ / components/ui）调用对方能力；
  模块间跳转用 router 与事件，不直接操作对方组件内部状态。新文件直接落 `features/<模块>/`，
  存量文件按 README 归属清单随重构逐步迁入。已知耦合（ConvSidebar 同时承载会话与联系人、
  DetailPanel 内联好友操作）见各 README「已知耦合」节，隔离需先设计模块间接口再动文件。
- **设计令牌集中**：颜色/圆角/动效真源 = `assets/main.css`（`--td-*` / `--mc-*`），
  页面禁止散落硬编码色值。闸门：`web/scripts/audit-tokens.mjs`（只报告不改码），
  豁免 `var(--token, fallback)` 兜底写法与 JS 内的域数据色（头像色板 / 取色器）。
  已知基线 32 处：AuthScene 装饰场景画（固定视觉稿）与暗色遮罩（遮罩恒黑属设计意图）
  为有意为之，其余（如 AvatarBadge 的 `#e4efff`）随视觉重构逐个映射到令牌。

---

## 3. 状态管理（Pinia）

| store | 职责 | 关键点 |
|---|---|---|
| `auth` | token、当前用户、是否站长 | token 存 `localStorage.mc_token`，由 `core/network/http.ts` 统一读写；登出时同时调用 `POST /api/auth/logout` 清除同源 `mc_auth` cookie（只清 localStorage 的话，退出后 7 天内 `/uploads` 仍可被同浏览器直接打开） |
| `ws` | 连接状态、在线用户集合、收发帧 | `send()` 返回 **boolean**：连接不可用时调用方必须把消息标记为失败，而不是静默丢弃 |
| `conversations` | 会话列表、按会话的消息缓存、未读数、发送队列 | 乐观消息 + `clientMsgId` 幂等；`resync()` 用于断线重连后补数据 |
| `friends` | 好友列表、收到的申请、申请计数 | 与 `conversations` 解耦，好友变更单独推送 |
| `favorites` | 收藏 id 集合（右键菜单判断「收藏 / 取消收藏」） | 一次拉取 200 条 id，本地判断 |
| `e2ee` | 身份私钥、会话密钥环、加解密与 E2EE 开关 | 身份私钥只在解锁后驻留内存；持久副本是口令加密 blob，存 `indexedDB: modernchat-e2ee/identity`（按 `u:<userId>` 账号隔离）；会话 CK 仅内存缓存、不写 localStorage（登出清理旧残留）；`e2ee_state` 帧与 `/api/site` 的 `e2eeEnabled` 同步开关 |
| `agents` | Agent REST、会话绑定与审计缓存 | 与 `conversations` 解耦：AgentBrief 缓存与管理者弹窗状态在此，流式 run 与消息仍在 `conversations` |
| `badge` | 标签页未读角标计数 | 轻量 store；`App.vue` 不静态引入 `conversations`，由 `badge` 承接未读总数 |
| `plugins` | 插件清单（启用 / 停用 / 全局下架） | 与插件宿主 `usePluginHost` 配合 |
| `layout` | 分组栏 / 会话列表 / 详情面板的宽度、常驻 / 抽屉、展开态 | `localStorage.mc_layout`，跨刷新保持 |
| `site` | `GET /api/site` 公开配置 | 30s 轮询、页面不可见时暂停、浅比较避免整屏重渲 |
| `prefs` | 语言、主题、认证页背景色与特效、全站页面背景色与纹理、通话窗口偏好（页面内 / 独立窗口） | 只写 `localStorage`，不影响他人 |
| `callLauncher` / `groupCall` | 通话发起入口（单聊 / 群聊）、群语音通话状态（成员快照、加入 / 离开 / 切中继） | 通过 `stores/ws` 发送 `call.*` 帧；通话状态以服务端广播为准 |
| `videoAutoLoad` | 视频自动加载策略（视口与可见性判断、省流开关） | 与 `videoMemoryGuard` 配合释放非可见视频 |

**数据流**

```
视图 ──调用──▶ store ──HTTP──▶ api/*  ──▶ 后端
  ▲                              │
  └──── WS 帧 ──▶ ws store ──────┘
```

- 只读数据走 REST，写入走 store 动作；视图不直接 `fetch`
- WS 下行帧统一在 `ws.ts` 分发：`message` / `message_update` / `recall` / `reaction` / `message_delivered` / `message_admin_deleted` / `read` / `typing` / `presence` / `user_change` / `conv_change` / `e2ee_state` / `agent_start` / `agent_delta` / `agent_end` / `agent_tool_call` / `agent_approval` / `agent_error` / `kicked` / `notice` / `disconnected` / `server_restart` / `error`；`call.*` 与 `call.group.*` 通话信令在 `onFrame()` 旁路分发
- **`user_change` 由 `ws.ts` 直接消费**：同时更新 `conversations`（单聊 peer + 群成员缓存）与 `friends`（好友 / 申请），本人多端也会更新 `auth.user`；否则昵称/头像要刷新页面才同步（该帧一直由服务端广播）
- **`conv_change` 只做增量**：普通帧（只是来了新消息）不再重拉 `/api/conversations`——`message` 帧已经把最后一条/未读更新到本地；只有 `meta` 帧（成员/群名/公告变化）或**本地还没有该会话**时才 refetch。旧行为是每条别人的消息触发一次全量列表请求 + 整份数组换引用（列表、分组栏、聊天页全部重渲）

---

## 4. 实时链路（WebSocket）

`composables/useWebSocket.ts` 负责组件挂载生命周期（挂载连接 / 卸载断开 / 绑定上行出口），
`core/network/ws.ts` 的 `WsChannel` 负责传输（连接、心跳、重连、握手失败统计），
`stores/ws.ts` 负责业务状态与帧分发。

- **心跳**：客户端 25s 一次 ping，8s 内未收到 pong 判定僵死并强制断开；页面从后台回到前台时
  立即补一帧 ping 并重置超时（后台标签页定时器被浏览器节流，否则会把活连接误判成僵死）
- **握手超时**：`CONNECTING` 超过 10s 主动关闭并进入重连（代理静默丢包时不会永久卡在连接中）
- **重连**：指数退避（1s 起，上限 30s）+ full jitter（在 `[0, delay]` 内随机取等待，避免发布重启 /
  网络恢复时客户端同时重连形成惊群）；`closedByUser` 区分"主动断开"（登出）与"意外断开"；
  握手失败阈值回调里若同步主动断开（探测判定被踢），`onclose` 不再排定重连，`scheduleReconnect` 入口与定时器回调都检查 `closedByUser`
- **快速恢复**：`online` 事件与回到前台时，连接已断开就**立即重连**（跳过退避计时器剩余等待），
  连接还在就补一帧 ping 探活。`visibilitychange` / `online` 监听在 `connect()` 挂载、主动
  `disconnect()` 摘除——自动重连周期内保持挂载，否则网络恢复事件收不到
- **重连后必须补数据**：断线期间服务端不会补发帧，因此 `onopen` 时若非首次连接会调用 `conversations.resync()` → 重拉会话列表 + 当前会话最新消息（按 `clientMsgId` 与本地合并去重）；进入会话或重连后调用 `GET /api/conversations/:id/read-cursors` 合并各成员已读游标补齐「已读 / 已发送」，实时状态仍以 `read` 帧为准
- **断开即清空在线集合**：否则会一直显示过期的"在线"绿点
- **发送失败可见**：`ws.send()` 在连接未就绪时返回 `false`，`conversations.sendText()` 立刻把乐观消息标记为 `failed`，用户可点重发（而不是永远停在"发送中"）
- **服务端全帧复核**：封禁 / `token_version` 失效会让任意上行帧（连 `ping` 也算）返回 `error` 并断开；客户端必须把 `kicked` 帧与“鉴权类断开”当作**需要重新登录**，不能只按普通断线指数退避重连，否则会陷入“重连成功→立刻被踢”的循环
- **握手鉴权**：不再把 JWT 放进查询串（token 会留在代理 / 访问日志与浏览器历史里）。WS 握手依赖登录接口与带 Authorization 的请求补发的 HttpOnly `mc_auth` cookie，同源握手自动携带；服务端仍兼容 `?token=` 供外部客户端使用

上行帧：`chat` / `read` / `delivered` / `recall` / `edit` / `reaction` / `typing` / `ping`，以及 `call.*` / `call.group.*`（一对一与群聊通话信令、媒体切换、连接明细上报）、`agent.invoke` / `agent.cancel` / `agent.approve`（详见后端规格 §3.3）。
- **单聊送达**：收到单聊消息后自动上行 `delivered`，发送方据此展示「已送达」
- **表情回应**：`toggleReaction()` 上行 `reaction`，本地按广播增量维护 `{emoji,count,mine}`
- 上行单帧上限 64 KB（服务端 `maxMsgSize`），前端不需要额外截断，但输入区仍按 `site.maxMessageLength` 提前拦

### 4.1 实时通话（WebRTC + TURN / SFU）

- **信令走 WS、媒体不经主站**：`call.*` 与 `call.group.*` 帧由 `stores/ws.ts` 的 `onFrame()` 旁路分发（不进 `conversations` 消息状态机），上行直接 `useWsStore.send()`。组件在 `components/call/`：`CallOverlay.vue`（一对一）、`GroupCallOverlay.vue`（群聊语音）、`logic.ts`（状态机与路线推导）、`quality.ts`（画质档位与自适应）、`sfu.ts`（SFU WebSocket 连接：接收 SFU 下发的 offer 回 answer、双向转发 ICE candidate）；发起编排与群通话状态在 `stores/callLauncher.ts` / `stores/groupCall.ts`，通话记录渲染与 `callRecordCounterpartId()` 在 `MessageRow.vue` / `lib/messageRules.ts`。
- **一对一状态机**：`idle → incoming（响铃 60s）→ connecting（30s 兜底超时）→ active → ended`。`callId` 由发起端 `crypto.randomUUID()` 生成，服务端去重；**客户端不传 `toSid`**，offer/answer/ICE 的目标设备由服务端按 `callId` 与发送方身份推导；关键帧发送失败（WS 断）立即回滚状态，一方断线后端下发 `call.ended{reason:"disconnect"}`。
- **媒体与配置**：`RTCPeerConnection` + `getUserMedia`；主叫 createOffer → `call.offer`，被叫 setRemoteDescription → createAnswer → `call.answer`；双方 `onicecandidate` 逐条发 `call.ice`。ICE / SFU 配置取登录后的 `GET /api/call/config`（`iceServers`、`forceRelay`、`forceRelayUnavailable`、`forceRelayReason`、`sfuUrl`）；`/api/site` 的 `call:{enabled,configured}` 仅用于判断是否显示通话入口，`mediaDomains` 用于放行外部媒体域名。开启强制中继但拿不到 TURN 时先静默重试（最多 4 次、总预算 5s），仍有 `sfuUrl` 则改走 SFU 服务器中转，否则按原因码提示并结束（不回退直连 / P2P）。
- **SFU 与失败诊断**：视频通话且 `sfuUrl` 非空时走 `sfu.ts`（语音在强制中继回落时也可走 SFU）。服务端在接听 / 切换时下发 `call.sfu{callId, token}`，前端拼到 `sfuUrl?token=`；SFU 连接失败自动重试最多 10 次（单次 10s 超时），进度在浮窗状态栏显示，最终经 `call.diag` 与对端互换诊断并弹出责任提示卡片，仅 10 次全失败才弹最终提示。
- **群聊语音通话**：`GroupCallOverlay` + `stores/groupCall.ts`；进入群会话可由群成员发起 / 加入（`call.group.join`），服务端广播 `call.group.state` 成员快照；成员两两建立 `RTCPeerConnection`（userId 较小方发起 offer），任一成员连接失败即发 `call.group.relay` 全员切中继重建；支持 `call.group.invite` 邀请成员、仅 1 人 60s 无人加入自动关闭；断线自动移出并结算时长。
- **媒体切换与屏幕共享**：`call.switch` 切换语音 ↔ 视频（校验双方目标维度额度，视频切换下发新 SFU 令牌，语音切换重新领 TURN 凭据）；`call.video-state` / `call.peer-state` 同步摄像头 / 屏幕共享状态——双方关闭超过 60s 自动转语音并提示，任一方开启自动转视频并提示。屏幕共享用 `getDisplayMedia` + `replaceTrack` 替换视频轨（本地预览不被覆盖，停止后切回摄像头）。
- **画质档位与自适应（`quality.ts`）**：360P（640×360@24fps，默认，码率上限 800 kbps）/ 720P（1280×720@30fps，1.5 Mbps）/ 1080P（1920×1080@30fps，3 Mbps，仅管理员 / 站长，非管理员本地存了 1080P 也回落 720P）。档位同时作用于采集约束与发送码率上限（受限时 `maintain-framerate` 优先），P2P 与 SFU 均生效，切换无需重新协商 SDP；自动模式每 4s 采样 `getStats()`（可用发送带宽 / RTT / 丢包 / `qualityLimitationReason`），连续 2 次达标升一档，带宽受限 / 丢包 ≥10% / RTT 过高立即降一档并冷却 20s；摄像头轨 `contentHint='motion'`（屏幕共享不标记）。选择持久化到本地；语音通话不显示画质入口。
- **通话窗口与生命周期**：设置页「通话窗口」偏好（页面内 / 独立窗口，独立窗口用 Document Picture-in-Picture，不支持回退）；浮窗可拖动、四角调大小（最小 340×150 语音 / 350×280 视频），位置尺寸持久化并在视口内夹取，拖动 / 缩放按 `requestAnimationFrame` 合帧提交。挂断 / 拒接 / 超时 / 错误统一 `cleanup()` 关闭 `MediaStream` 与 `pc`，组件卸载与 WS 断开同样触发；本地预览播放自愈 `ensureLocalPreviewPlaying()`（挂载、接通、每秒心跳、`visibilitychange`、切档、屏幕共享结束时都补播，点击本地小窗兜底用户手势），通话每秒心跳同时检查远端画面被浏览器暂停时重新 `play()`；全局单视频播放互斥跳过带 `data-call-video` 的通话视频。
- **配额与上报**：进入设置页 / 通话前读取 `GET /api/call/quota`（`voice` / `video` 已用、剩余、是否不限）；语音 30 / 10 分钟提醒，视频 30 分钟提示、剩余 10 分钟起常驻倒计时并每 15s 提示实时剩余，用尽自动结束；通话中每 15s 送 `call.usage` 帧并按需 `POST /api/call/usage`，挂断 / 离开时服务端按已上报秒数去重结算。
- **连接明细**：通话中每 3s 读 `getStats()` 选中候选对，经 `call.transport` 上报协议（udp/tcp）、端口、候选类型与中转类型（turn/sfu/none）；浮窗状态栏按两端候选显示路线（内网直连 / P2P / 服务器中转），群聊取最差的一条汇总。
- **通话记录**：结束后会话内出现 `msgType=call` 消息（`content` 快照 `{peerId, mediaType, seconds, callerName}`）；卡片显示呼出 / 呼入 + 对方名称 + 时长，只有发起方一侧可点击按原媒体类型再次发起；`callerName` 缺失时按消息 `senderId` 反查成员名，不回落 `peerId`（避免呼入记录显示自己）。
- **视觉与可访问性**：来电弹窗与通话浮窗全部用 `--mc-*` / `--td-*` 令牌与自研 `Ui*` 控件，动效只走 `--mc-dur-*` / `--mc-ease-*`；`prefers-reduced-motion` 下自动降级；来电弹窗带明确「接听/拒绝」按钮与状态文案（`i18n` 含 `call` 分组，中英同步）。

---

## 5. 路由与守卫

| 路由 | 访问 | 说明 |
|---|---|---|
| `/login` `/register` | 公开 | 已登录访问会跳回聊天页 |
| `/forgot` | 公开 | 两步：填邮箱 → 填令牌与新密码。**邮件链接带 `?token=` 时自动进入第二步并填入令牌**，随后把 token 从地址栏清掉（避免截图/分享泄漏）；邮件正文同时给出令牌原文，链接被网关改写时仍可手工粘贴 |
| `/terms` `/privacy` | 公开 | 协议正文，仅登录页有入口（协议需可直达） |
| `/settings` | 公开 | 未登录仅可改外观；账号区需登录 |
| `/chat` | 需登录 | 主界面 |
| `/admin` | 需站长 | 站长后台 |

守卫在 `router/index.ts`：刷新时先 `auth.fetchMe()` 拿到角色，再判断是否放行 `/admin`（**不依赖 localStorage 里的角色字段**，避免改角色后旧前端仍能进后台）。

---

## 6. 国际化、主题与偏好

**国际化**：`i18n/index.ts` 默认跟随浏览器语言（`zh` 开头 → 中文，其余英文），选择写入 `localStorage.mc_lang`。新增文案必须在 `zh-CN.ts` 与 `en-US.ts` **同时**加键。服务端返回的中文错误由 `i18n/errors.ts` 映射为英文，未收录的原样透传。

**主题**：`stores/prefs.ts` 以 `:root[theme-mode="dark"|"light"]` 驱动项目自有 `--td-*` 令牌（`assets/tokens.css`），全部控件与页面读同一套变量，切换即全局生效；三态：跟随系统 / 亮 / 暗。`index.html` 的内联脚本在样式生效前预置主题与背景色，**避免首屏闪白 / 闪蓝**。

**颜色规范**：一律用令牌，不写死色值。

- `--td-*`：项目自有设计令牌（`assets/tokens.css`；保留旧前缀以兼容存量样式与插件 `ui:theme` 只放行 `--td-*` 的约定）
- `--mc-text-faint` / `--mc-link` / `--mc-selection` / `--mc-hairline` / `--mc-dur-*` / `--mc-ease-*` / `--mc-scene-color` / `--mc-app-bg` / `--mc-app-pattern`：项目辅助令牌（见 `assets/main.css`）

---

## 7. 性能约定

| 主题 | 做法 | 现状 |
|---|---|---|
| 组件体积 | 全部控件为自研 `Ui*`，**无组件库运行时**，在 SFC 内按需具名 import；`VideoPlayer`（视频消息与全局预览）、`MergeForwardCard`（合并转发）、`ImageLightbox`（点开大图）改为 `defineAsyncComponent`，登录页 `qrcode` 编码库改为点「扫码登录」时动态 import，`uploadCache`（上传后本地 IndexedDB 缓存）改为写入时动态加载 IndexedDB 模块；插件宿主 `usePluginHost` 改为 `pluginHostLazy` 按需加载（先查 active 清单，无启用插件完全不下载宿主 chunk；插件消息经 `whenPluginHost()` 等待宿主就绪，不再永久标记失败）；插件消息的 `DeclarativeNodes` 也改为 `defineAsyncComponent`，只有渲染成功的插件消息才加载（含 Ui* 控件与 markdown 解析器） | 无组件库代码；`Select`、视频、合并转发、灯箱、二维码库、插件宿主、声明式渲染器均按需；生产构建实测见 §9 |
| E2EE 密码学 | `stores/e2ee.ts` 只静态引入编码与消息信封；X25519 身份密钥、会话密钥包装模块在首次创建/解锁/收发密文时动态 `import()`，未启用 E2EE 的用户不下载加密库 | `conversations` chunk gzip **20.86 → 10.46 KB**；`ed25519` chunk **9.77 KB gzip** 仅在 E2EE 操作时加载 |
| 聊天低频弹窗 | `E2EEPanel`、`AgentManagerDialog`、`AgentApprovalDialog`、`AddFriendDialog` 改为 `defineAsyncComponent`，并只在可见 / 打开时通过 `v-if` 挂载；未触发前对应 chunk 不进入首屏请求 | 聊天路由 JS gzip **33.14 → 29.25 KB**、CSS gzip **7.96 → 7.23 KB**；四个弹窗各自成为独立 chunk（E2EE 1.45 KB、Agent 管理 2.92 KB、审批 0.97 KB、加好友 1.65 KB gzip） |
| 入口依赖 | `App.vue` 不再静态 import 会话状态机（`stores/conversations`）：标签页未读角标改由 `stores/badge` 承接，会话 store 加载后就地同步总数。聊天与落地页入口不再包含任何组件库代码 | 登录/首页少下 `conversations` chunk（gzip **-17.9 KB**）；入口 `index` chunk 5.35 KB gzip；登录页扫码库按需（gzip **-8.6 KB**） |
| 插件宿主 | 聊天引导只拉 active 清单（小接口），**没有启用插件时完全不下载** `usePluginHost`（gzip 11.3 KB）；有插件、打开插件管理抽屉或插件页面时才动态 import，插件消息渲染经 `whenPluginHost()` 等待宿主就绪。「无启用插件」负结果缓存 30 秒，避免切会话/插件消息渲染反复拉清单；插件抽屉 force=true 绕过负缓存 | 无插件站点聊天首开少 **11.3 KB gzip**；无插件时不会反复请求 active 清单；插件功能不回归 |
| 轮询与首屏请求 | `/api/site` 每 30 秒带 `If-None-Match`，304 时保留内存 config 与对象引用；登录/注册响应已带回 user，进入聊天页不再重复 `/api/me`；插件宿主与列表并行加载，仍等宿主就绪再绑帧监听 | 聊天首屏少 1 RTT；配置未变零响应体、零订阅重算 |
| 分包 | `manualChunks` 只固定框架核心为 `vendor`；后台页按路由分包，不进首屏 | 首屏 **14 请求 / 269.0 KB**（gzip **90.7 KB**，2026-12-14 实测；初版基线 gzip 133.0 KB）；聊天路由 chunk **29.25 KB gzip**（拆分 E2EE / Agent / 加好友弹窗前 33.14 KB）；登录页扫码库 **8.6 KB gzip**、插件宿主 **11.3 KB gzip**、声明式渲染器 **6.8 KB gzip** 均按需 |
| 传输压缩 | 构建生成 `.gz` / `.br`，nginx `gzip_static on` 优先发预压缩文件 | 首屏 **269.0 KB → 90.7 KB gzip**（-66.3%） |
| 长列表 | 消息流用 `vue-virtual-scroller`；实测 2000 条历史只渲染 21 个 DOM | 已在 `MessagePane` |
| 消息流 item | `DisplayItemBuilder` 按稳定 key 复用日期 / 消息 item；新消息只替换变化的 `msg` 指针，不再为 800 条缓存重建 800+ 个对象，DynamicScroller 不会把全量条目判成新数据 | 已在 `MessagePane`；撤回、日期分隔、历史裁剪与语言切换有回归 |
| 会话侧栏 | `lastMessageAt` / 置顶变化在 store 写入点单条重排（移除 + 二分插入），不再由侧栏 computed 全量 `sort`；每行拆成 `ConversationRow`，草稿、presence、预览与未读只在对应行更新 | 500 行更新基准 **5.17 → 0.083 ms**；500 会话、5000 次增量重排 **226.5 → 76.8 ms** |
| 断线补拉 | 仍按游标串行取最多 10 页，但先收集、最后只 `mergeServerPage` 一次，避免每页排序、索引重建和 Vue 更新 | 10 页 / 1000 条、300 轮合并基准 **1207.6 → 184.3 ms（-84.7%）**；顺序、去重、`hasMore`、裁剪语义不变 |
| 图片 | 头像加 `loading="lazy" + decoding="async"`（100 个会话原本同时发 100 个请求）；消息图片**不能** lazy（与 DynamicScroller 测量冲突，见 §8.2） | 已处理 |
| 本地缓存 | 语音时长 / 波形等派生小数据共用 `lib/storage/boundedCache`：按 `storageKey` 缓存已解析 map，读取只比对 localStorage 原始串（其它标签页写入自动失效），写入在浅拷贝上修改；`idb.ts` 打开失败不缓存失败结果 | 同一条语音重复读不再 parse 整张最多 200 条的 JSON；`setItem` 失败不污染内存镜像 |
| 上传进度 | 进度事件按整数百分比去重：同一百分比内不重复写 reactive 的 `loaded` / `percent`（首次 `loaded=0` 例外），非上传态迟到事件忽略 | 上传卡片重渲降到最多每 1% 一次，不再每个进度事件各重渲一次 |
| E2EE 解密 | 密文信封经 `parseEnvelope` 只 base64url 解码一次（keyId 读取与候选密钥轮试复用同一份 nonce / 密文视图，`envelopeKeyId` 仅解码首 8 字符）；候选密钥列表按 `(convId, keyId)` 缓存并在密钥变更时失效；取钥在 16 路解密并发槽位外完成，旧 CK 回退已挂载时不重复 ECDH | 长密文不再为 4 字节 keyId 解码整条正文；首次打开大量密文会话时取钥不占满槽位阻塞实时消息 |
| 全局监听 | `UiPopup` / `ContextMenu` 的 `scroll` / `resize` **只在打开期间挂载**，`scroll` 带 `passive`；`WsChannel` 的 `visibilitychange` 随连接挂载 / 摘除 | 已处理 |
| 动画 | 只改 `transform` / `opacity`（网格动效用 `background-position`），不触发重排 | 统一在 `main.css` 关键帧 |
| 无障碍 | `prefers-reduced-motion: reduce` 时停掉所有装饰动画 | 认证页背景、消息入场、滑块回弹等均已处理 |
| devtools | `vite-plugin-vue-devtools` 仅在 `mode === 'development'` 启用 | 生产包不含 |

**已经验证过、不必再优化**（附数据，避免重复投入）：

- 后端接口 6–18 ms，不是瓶颈；
- 消息列表虚拟滚动后滚动 60 fps（p95 28.5 ms）；
- 打开 2000 条历史有 115 ms 长任务，是纯 DOM 渲染（每条消息 27 个节点），优化需砍结构、样式回归风险高，**属一次性开销，不做**；
- 会话列表加了 `content-visibility: auto` 会让 `scrollHeight` 从估算值跳到实测值（滚动条"跳一下"），**已回退**；
- dev 环境测出的 112 MB 堆 / 55 MB 传输是 DevTools + 未压缩模块造成的假象，生产首屏是 269.0 KB（gzip 90.7 KB），**结论必须基于 `vite preview`**。

> **Ui* 使用约定**：
> - 表单校验不引入引擎：错误字符串由调用方持有（`errors` + `validators` 映射），字段用 `UiFormField` 包裹，经作用域插槽把 `invalid` 透给控件（红边框）；失焦校验单字段、提交校验全部；
> - 后台表格走 `components/ui/UiTable.vue`（原生 table + `UiPagination`），沿用 `colKey` 列定义与具名插槽，不要在业务里直接散写 `<table>`；
> - 控件全部在 SFC 内具名 import，**不 `app.use` 任何组件库**（项目已无第三方组件库依赖）；
> - 自研 `UiDrawer` / `UiDialog` / `UiPopup` 仍以 `visible` prop 控制，必须写 `v-model:visible="xxx"`，裸 `v-model` 不会生效。

---

## 8. 组件与代码约定

- 组件文件名 PascalCase，事件用 kebab-case，props 显式声明并给默认值
- 图标从 `@/components/ui/icons` **按名导入**（`import { ChatIcon } from '@/components/ui/icons'`），本地内联 SVG，不再依赖外部图标包；需要新图标时在 `components/ui/icons.ts` 按同一 24×24 描边风格补充
- **布局类挂在父容器上，不要穿过组件**：抽屉的 `position/z-index/宽度` 这类布局属性必须由**父组件自己的元素**承载（如 `ChatLayout` 里 `DetailPanel` 外面那层 `div.mc-pane--right`）。原因：父组件的 scoped 样式要作用到子组件根节点，而多根子组件（`DetailPanel` = `.mc-detail` + `ContextMenu` + 若干 `UiDialog`）**不会接收**父级 `class`，且不报错——`is-drawer` 一旦丢失，抽屉就没有 `z-index`，全屏遮罩会盖住整个面板（表现为「能看到详情但点不了按钮」）
- 多根组件若要接收 attrs，必须 `defineOptions({ inheritAttrs: false })` + 根容器 `v-bind="$attrs"`；但即便如此，也不要把布局类交给它
- 样式用 `<style scoped>`；全局仅 `assets/main.css`
- 主题相关一律用令牌，避免暗色下出现"重框"（细描边用 `--mc-hairline` 而非 `--td-component-border`）
- 认证页背景（`components/common/AuthScene.vue`）：纯色基色 + 三种纯 CSS 动效（光晕 / 波纹 / 网格），访客可在右上角调色板自选颜色与特效，偏好存 `localStorage`
- 全站页面背景（`components/common/AppBackgroundPicker.vue`）：预设色 / 自定义色 / 本地图片 + 四种纹理（无 / 网格 / 圆点 / 斜纹）；图片经 canvas 压缩为 webp（不支持时 jpeg），data URL ≤1.5M 字符并写入 `localStorage`；颜色以 30% 透明度叠加在 body 的主题底色上，聊天、设置、后台、协议、登录/找回页统一生效（认证页在自身场景色与特效之上叠加）；**入口只在设置页「外观」分区**（聊天标题栏的悬浮按钮已按信息架构规则移除，仅影响当前浏览器）。层叠实现（`stores/prefs.ts` `buildBgStack`）：纹理 → 颜色 → 图片柔化层 → 图片；**body 盒高只有视口高**（`html/body/#app` 均 `height: 100%`），所以纯色/柔化层必须 `repeat`（平铺纯色渐变无缝，否则整页滚动的页面下半段不叠色），图片层用 `background-attachment: fixed` 视口锁定——变量经 `--mc-app-bg-attachment` 下发到 body

### 8.1 UI 组件层（UnoCSS + Ui*）

**背景**：早期全部依赖 TDesign，体积大且样式不可控。现为**自研控件 + UnoCSS 原子类**的完整闭环——表单、表格、分页、声明式节点全部自有，**无第三方组件库依赖**（TDesign 2026-12-19、Naive UI 2026-12-27 相继移除）；设计令牌 `--td-*` 由 `assets/tokens.css` 项目自有维护，图标为本地 `components/ui/icons.ts`。

| 层 | 位置 | 说明 |
|---|---|---|
| 设计令牌 | `assets/tokens.css` + `assets/main.css` | `--td-*` 亮/暗两套完整色板由项目自有维护；`--mc-*` 定义字号 7 档 / 圆角 4 档 / 时长 3 档 / 缓动 3 条（含 spring）/ 阴影 3 档 / 浮层材质 |
| 原子类 | `uno.config.ts` | 颜色**全部映射到 `--td-*` / `--mc-*`**，亮暗自动跟随；圆角映射 `--mc-radius-*`（避免与 uno 内置 8px 打架） |
| 控件 | `components/ui/` | 18 个自研 `Ui*` 组件 + 2 个设置辅助组件 + `icons`；含表单字段壳 `UiFormField`、表格 `UiTable`、分页 `UiPagination`，无任何组件库依赖 |

```
UiButton  UiInput  UiTag  UiBadge  UiSelect  UiSlider  UiSwitch
UiCheckbox  UiInputNumber  UiTooltip  UiPopup  UiDialog  UiDialogHost
UiDrawer  UiMessageHost  (+ SettingsRow / SettingsSegmented)
```

**写 UnoCSS 时的两条硬性约束**（都踩过坑）：

1. **不要给 CSS 变量用 `/alpha` 修饰**。`bg-success/12` 对 `var(--td-success-color)` 无效，会退化成实心色——配合同色文字就变成"看不见的字"。需要淡色时用预定义档位：`bg-success-soft`、`border-brand-line`（内部是 `color-mix`）。
2. **自研按钮必须显式 `border-none`**。`<button>` 自带浏览器默认边框（`2px outset`）与灰底，暗色下表现为"白圈/白块"；描边变体用 `border-1 border-solid`（项目未引入 preflight，只写 `border` 会缺边）。

**动效**：所有过渡从令牌取（`var(--mc-dur-*)` / `var(--mc-ease-*)`），裸写 `ease-out` 视为不符合约定。滑块拖动放大、开关滑钮 spring、按钮按压 `scale(0.97)` 均已在控件内实现，业务代码不用管。

**浮层与键盘（`composables/useOverlay.ts`）**：`UiDialog` / `UiDrawer` / `UiDialogHost`（全局确认框）打开时锁 body 滚动（引用计数，可嵌套）、把焦点移入容器、Tab/Shift+Tab 在容器内循环、关闭后归还焦点。浮层统一登记到层级栈：**Esc 只关闭最上层浮层**（抽屉里弹确认框或下拉菜单时不会连带关闭下层），Tab 焦点环只由最上层模态浮层接管；`UiPopup` 是非模态浮层，z-index 高于模态框（2700），保证模态框里的 `UiSelect` 下拉不被遮罩压住。`UiTooltip` 顶部空间不足时自动翻到元素下方并夹在视口内。`UiSelect` 是 `role=combobox` + `role=listbox`，支持 ↑/↓/Home/End/Enter/Esc 与 `aria-activedescendant`，选项用 `role=option` + `aria-selected`。

### 8.2 媒体消息（图片 / 语音 / 视频）

- **发送链路**：`mediaApi.upload()`（multipart，**不能复用 `http.request`**——那里写死 `Content-Type: application/json`，FormData 必须让浏览器补 boundary）→ 拿到 URL → `convStore.sendMedia(convId, 'image'|'audio'|'sticker'|'video', url)` → WS `chat` 帧只带 URL。
- **图片**：选图后先 canvas 压缩（最大边 1600、webp q0.82），小于 300 KB 不压、压完更大则用原图、失败回退原图。点击弹出灯箱，`Esc` 关闭。
- **语音**：`MediaRecorder` 录制，**点击开始 / 再点结束**（按住模式在移动端与滚动冲突），60 秒上限、<1 秒丢弃。气泡宽度随时长变化（148–236px）、波形用 24 根峰值柱、同一时刻只播一条；webm 的 `duration=Infinity` 用 seek 逼出真实值。
- **语音波形与拖动 seek**：波形区是 `role="slider"` 的 `.mc-voice__wave`，柱子高度来自 `voiceWaveform.ts` 的峰值百分比（静音段留 12% 底）。**不自动解码**——未点击前只画等高占位柱（零请求），首次播放或首次拖动才 `fetch` → `decodeAudioData` → 按桶取绝对峰值并全局归一化到 0–100，解码完立刻 `close()` AudioContext；结果按 URL 写 localStorage（`mc_voice_waveform`，最多 200 条），重进会话首屏直接出图。拖动用 `pointerdown/move/up`（监听挂 window，拖出气泡也跟随；`touch-action: none` 防滚动抢手势），按下即暂停、松手按原播放态续播；键盘 `←/→`（含 `↑/↓`）±1s、`Home/End` 首尾。解码失败或 `AudioContext` 不可用只降级为占位柱，不影响播放。
- **视频**：输入区「视频」按钮选本地文件（`accept="video/mp4,video/webm,video/quicktime,video/x-m4v"`），前端按 `site.maxVideoMB` 先拦体积，再 `upload(kind=video)`；**不做前端转码**（浏览器转码要 WASM + 长时间占主线程，收益远低于图片压缩）。气泡用 `VideoPlayer` 自研播放器，**不使用原生 `<video controls>`**（原生控制条样式不可控，Chrome 还会在上面叠「下载此媒体」按钮）：未点击前不绑定 `src`（零预请求，只渲染占位播放键 / 封面帧），点击后才加载并自动播放；控制条为播放/暂停、可拖动进度条、当前时间/总时长、静音、全屏，悬停才显示、播放中自动淡出，支持空格/←→/↑↓/m/f 快捷键，播放时自动暂停其它音视频。容器固定 `16:9`（`object-fit: contain`，竖屏留黑边）——`DynamicScroller` 依赖测量高度，等元数据到达再撑开会让列表跳动。视频首帧由 `videoPoster` / `videoPosterCache` 缓存，元数据探测经 `videoMetaQueue` 限并发，`videoAutoLoad` + `videoMemoryGuard` 控制自动加载与内存回收；全局视频预览组件异步加载，不进入首屏预加载清单。
- **上传链路**：`image` / `audio` / `sticker` / `file` / `video` 都先请求 `/api/upload/presign`，成功后优先用响应里的 `postUrl` + `postFields` 发 POST multipart（`file` 字段最后，`withCredentials=false`）——服务端 policy 已签 `content-length-range`，客户端自称的大小无法绕过上限；没有 `postFields` 的旧服务端才回退到无长度约束的 PUT `uploadUrl`。消息里使用响应中的 `publicUrl`（后台配置的 CDN 域名）；仅在存储不支持、预签名失败或直传失败时回退 multipart。上传卡片通过 XHR `upload.onprogress` 实时显示已传字节与百分比。
- **渲染**：`MessageRow` 按 `msgType` 分支（`image` → 图片 + 灯箱；`audio` → `VoiceMessage`；`video` → `VideoPlayer` 自研播放器；`sticker` → 贴纸；`chatcard` → 摘要卡片 + 详情抽屉；`call` → 通话记录卡片，发起方可点击再次发起）。视频右键走通用消息菜单（无「查看大图 / 保存图片」专属项）。
- **图片**：气泡直接使用 `content`（即主图）。前端上传前已压到最大边 1600 / webp q0.82，服务端不再派生 `_t.jpg` 缩略图，因此气泡、灯箱、保存、下载全部同源，无需 404 回退逻辑。表情贴图同样不走缩略图。
- **占位文案**：引用块、会话列表预览、通知、收藏、搜索结果统一按类型给 `[图片]/[语音]/[表情]/[视频]/[聊天记录]`，不能把 `/uploads/...` 地址直接显示出来。合并转发卡片的摘要行按条目类型显示同样占位；卡片快照的正文/URL 只在详情抽屉里展示。
- **坑**：图片**不能加 `loading="lazy"`**——`DynamicScroller` 依赖测量 item 高度，图片未加载时高度为 0 → 永远进不了视口 → 永远不加载（死循环）。虚拟滚动本身已保证只渲染视口附近。
- **`min-item-size` 取接近真实行高的值（当前 88）**：估值偏小会让滚动位置在实测后不断向上漂移（`scrollToBottom` 才需要连补三帧校正）。改动行高（padding/meta/气泡）时要同步调整它。

### 8.3 表情 / 转发 / 群公告 / 群文件

| 功能 | 要点 |
|---|---|
| **表情包** | 表情是「收藏关系 + URL」，文件走 `upload(kind=sticker)`（≤2 MB）。面板在输入框上方，点一下直接发送（`sendMedia(convId,'sticker',url)`），右键删除。消息渲染不套气泡背景，120×120 透明贴图 |
| **消息编辑** | 右键「编辑」只对自己 **5 分钟内、未撤回的文本消息**可见；提交走 WS `edit`，收到 `message_update` 帧后更新本地正文并显示「已编辑」。输入区进入编辑模式时禁用发送附件；`recall` 帧命中正在编辑的消息时直接退出编辑态 |
| **转发** | 右键「转发」→ 弹会话选择框（当前会话禁用）→ `forwardMessage()` 照搬 `content + msgType` 发新消息并打 `forwarded` 标记。**不引用原消息**：原消息撤回/删除不影响转发出去的那条。**已撤回的消息不可转发**（选择框停留期间被撤回也要在发送时再判一次，否则撤回内容会被发出去） |
| **合并转发** | 多选（右键「多选」）→ 选 20 条以内 → `buildMergeCard()` 生成精简快照 → `convStore.sendCard()` 以 `msgType='chatcard'` 发出。`MessageRow` 渲染固定高度摘要卡（`MergeForwardCard.vue`），点击在 Teleport 抽屉里看完整快照（不在虚拟列表内撑高行）。快照条目只存昵称/时间/类型/正文（文本截断、媒体 URL 保留），总预算 11000 字符/48KB，超限逐档收紧到 40 字仍不行则提示减少选中；已撤回消息跳过并提示条数。卡片不走插件渲染管线（`pluginRenders` 跳过），引用/预览统一显示 `[聊天记录]` |
| **群公告** | 存 `conversations.announcement*`（全员共享）。聊天区顶部折叠条，点开看全文与发布者；群主在详情面板编辑/撤销 |
| **群文件** | 详情面板「群文件」：上传（`upload(kind=file)` ≤20 MB）→ 记账 → 列表（名称 / 大小 / 上传者），上传者或群主可删 |
| **会话内搜索** | 详情面板顶部「搜索聊天记录」分区（L2：针对当前会话）：`UiInput` 输入 → 250ms 防抖调 `searchApi.messages(kw, convId)` → 结果列表（发送者/时间/关键词 `<mark>` 高亮）。点击结果走 `convStore.openConversationAtMessage()` → 写 `pendingJumpId` → `MessagePane` 滚动定位并高亮（历史太旧最多向前翻 10 页，找不到则提示）。**Ctrl/Cmd+F** 保留：经 `layout.requestDetailSearch()` 展开详情抽屉（仅抽屉形态且收起时）并聚焦输入框；切换会话自动清空搜索状态。列表栏全局搜索（人/群/消息混合）仍是 L1 |

> **转发 vs 合并转发**：单条转发照搬 `content + msgType`；合并转发是独立的 `chatcard` 消息——把多条消息的**精简快照**以 JSON 放进 `content`（不加数据库列/帧字段），点开卡片看完整快照。快照正文逐条截断并逐档收紧总预算，规避普通文本 1000 字符上限与 WS 64KB 帧限制；后端对快照内的敏感词与媒体 URL 同样校验，搜索排除该类型。原消息后续撤回/删除不影响卡片（与单条转发一致）。

**发送失败与断线**：失败消息的元信息里有「发送失败 · 重发」（所有会话类型都有，点击走 `convStore.resend`，保留引用与 @）；`ws.connected` 与 `ws.hasConnected` 一起决定是否显示顶部「正在重连」提示条——只在连过一次之后才显示，避免首屏连接中闪一条黄条。

**撤回的一致性（收到 `recall` 帧时四处都要动）**：① 消息本身置 `isRecalled` + `recalledAt`；② 引用块快照（`m.replyTo.id` 命中）置撤回，否则别人一直看到撤回前的正文；③ 若正在编辑该消息，直接退出编辑态（否则要等提交才被服务端拒绝）；④ 会话最后一条被撤回时把预览置空、`lastMessageType` 设为 `recalled`（文案由列表按当前语言渲染），并按「该消息是否未读」把本地未读数 -1（与服务端 `RecallUnreadAdjust` 对齐）。

### 8.4 收藏夹

`stores/favorites.ts` + `components/chat/FavoriteDrawer.vue`（`UiDrawer`）。右键消息可收藏；抽屉按收藏时间倒序列出，支持跳回原会话、取消收藏。

> **后端返回空列表时是 `[]` 而不是 `null`**：Go 的 nil slice 会序列化成 `null`，前端 `items.map()` 直接崩、整抽屉白屏。约定所有列表接口都返回空数组，前端 store 再做一层 `Array.isArray()` 收敛。

> **`isFavorited` 是本地判断**：`ids` 来自一次列表拉取（显式请求 200 条，服务端默认 100）。收藏超过 200 条后，更早的消息仍会显示「收藏」——此时点一次是无害的幂等写入。要彻底解决需让服务端提供 `GET /api/messages/:id/favorite` 单条状态查询，当前未做。

### 8.5 运营配置的消费（`stores/site.ts`）

`GET /api/site`（免登录）返回全部可公开配置，`stores/site.ts` 拉一次缓存并**每 30 秒刷新**：

- **为什么轮询**：维护模式可能在用户在线时被站长打开。后端拦截是实时的（REST 503 / WS 拒绝），但界面要靠这 30 秒的探测才能跟上，否则用户得手动刷新。
- **省流与省渲染**：页面不可见（`document.visibilityState !== 'visible'`）时跳过轮询，切回前台立刻补一次；`refresh()` 对返回字段做**浅比较**，值没变就不替换 `config` 对象——`config` 被消息气泡（`canRecall`）、输入区（字数上限）、上传提示等大量订阅，整体替换会让整屏每 30 秒重渲一次。
- **消费点**：浏览器标题与登录页品牌名（`site.name`）、注册入口显隐（`allowRegister`）、输入框 `maxlength` 与字数计数（`maxMessageLength`）、右键菜单撤回时限（`recallMinutes`，0 时整个不显示）、图片超限提示（`maxImageMB`）、注册页邮箱与验证码字段显隐（`requireEmail` / `requireEmailVerify`，服务端给的是实际生效值）。
- **注册邮箱验证**：`AuthView` 在 `requireEmail` 为真时渲染邮箱行、`requireEmailVerify` 为真时再渲染验证码行（`UiInput` + 发送按钮，文案随倒计时变为「{n}s 后重发」）；提交时按需带上 `email` / `emailCode`。验证码冷却秒数由服务端返回，前端只负责倒计时展示。
- **维护拦截**：`App.vue` 按「维护中 && 非管理员 && 不在 /login」渲染 `MaintenanceView`。管理员放行（否则站长把自己锁在门外）、`/login` 放行（管理员要能登录）；后端中间件是硬保障，前端只是让界面跟上。
- **拉取失败用默认值**：默认值是**保守值**（`allowRegister=false`、不渲染邮箱字段），并用 `site.loaded` 控制入口显隐——配置没拉回来之前不露出注册入口，避免用户填完才被 403/503 打回。维护状态的判断仍沿用上一次成功拉取的值，不因一次失败误判成「维护结束」。

### 8.6 本地缓存管理（`composables/localCache.ts`）

设置页「本地缓存」分区只管理 **Cache Storage**（PWA 静态资源），不碰 localStorage 里的登录凭证与偏好：

- **统计**：优先用 `navigator.storage.estimate()` 一次拿到 origin 总占用，减去 localStorage 即为静态缓存的近似值（缓存条目多时不再逐条 `blob()` 读一遍）；estimate 不可用才回退遍历 `caches.keys()`。localStorage 用 `Blob` 估算键值字节数，仅展示、不清理。
- **清空**：删除全部 Cache Storage 条目，保留登录、语言、主题、布局、背景与插件数据；确认弹窗走 `DialogPlugin.confirm`。静态缓存可再生，清空后离线资源在下次访问时重新下载。

### 8.7 消息流阅读辅助

- **回到底部 / 新消息提示**：`MessagePane` 用 `stickToBottom` + `unseenCount` 维护。上翻历史时右下角出现「回到底部」；期间收到别人消息改为「N 条新消息」（最多显示 99+），点击后滚到底并 `markRead`。
- **判定新消息不能用数组长度**：上翻加载历史是**前插**，长度增加但末条 id 不变；改为监听「最后一条已落库消息 id」，切会话 / 清空导致 id 回退时不计。自己发的消息（`senderId === 当前用户`）直接跳回底部，避免发出去却停在历史中段。
- **标签页标题**：`App.vue` 汇总非免打扰会话的未读数，`/chat` 下有未读时设为 `(N) 站点名`，其他路由恢复站点名；`stores/site.ts` 不再直接写 `document.title`（否则 30 秒轮询会把未读前缀覆盖）。

### 8.8 共享格式化与剪贴板（`composables/format.ts` / `composables/clipboard.ts`）

这两个模块是**唯一出口**，新增页面不得再手写等价逻辑：

- **`format.ts`**：`formatHm`（HH:mm）、`formatMonthDay`（M/D）、`formatMonthDayHm`（M/D HH:mm）、`formatFullHm`（YYYY/M/D HH:mm）、`formatYmd`、`formatLocaleDateTime`（后台表格，空值给 `—`、非法值原样返回）、`formatDateLabel`（消息日期分隔，今天/昨天的文案由调用方传入以适配 i18n）、`formatDuration`（mm:ss）、`dayOffset`（0=今天 / 1=昨天 / -1=更早）。入参统一接受 ISO 串 / 时间戳 / `Date`，非法时间返回空串而不是 `Invalid Date`。重构前同一套 `padStart` 在 10 处复制、`toLocaleString` 在 3 处复制，改口径极易漏改。
- **`clipboard.ts`**：`copyText(text): Promise<boolean>`。`navigator.clipboard` 只在安全上下文（https / localhost）可用，内网 `http://` 部署下调用会抛错——重构前全站 6 处直接调用，只有消息气泡一处做了 `execCommand` 回退，导致其余「复制」按钮在内网必然失败。现在统一为先异步 API、失败退回 `document.execCommand('copy')`（临时 textarea 复制后清理 DOM），调用方只按返回值决定成功/失败提示。
- **头像兜底色**在 `config/avatar.ts`（`AVATAR_FALLBACK_COLOR` 品牌蓝 / `GROUP_AVATAR_COLOR` 群聊绿），不再散落在各组件模板里。

---

### 8.9 移动端与安全区（<768）

手机浏览器 + 单栏布局有一批很容易回归的点，改聊天页时按这套口径来：

- **断点只有一个真源**：480 / 768 / 1024 / 1280（`assets/grid.css` + `UI设计方案.md` §3.6）。媒体查询写 **`(max-width: 767px)` / `(min-width: 768px)`**（互补，不留 1px 缝），**不要再写 `max-width: 768px`**——第 768px 那一列会出现「返回按钮显示但两栏仍并存」的双栏怪状态。JS 侧需要同一断点时用 `composables/useMediaQuery.ts`，不要在组件里再存一份断点数值
- **安全区**：`index.html` 的 viewport 带 `viewport-fit=cover` + `interactive-widget=resizes-content`；`main.css` 的 `--mc-safe-top/right/bottom/left` 取 `env(safe-area-inset-*, 0px)`，统一补在 `body` 上，顶栏 / 输入区 / 抽屉因此避开刘海与手势条。**`position: fixed` 的浮层不跟 body 内边距走**（`UiDialog` / `UiDrawer` / `UiMessageHost` / 转发面板 / 上传浮层），新增全屏浮层必须自己引令牌：`padding: max(24px, var(--mc-safe-top)) …` 或 `padding-bottom: var(--mc-safe-bottom)`
- **视口高度用 `dvh`**：`html/body/#app` 是 `height: 100%` 与 `height: 100dvh` 双写（旧浏览器自动忽略后者），对话框 / 抽屉 / 全屏播放器同理。手机上的 `100vh` 是「地址栏隐藏后」的高度，输入区会被顶到地址栏后面
- **输入框字号 ≥16px**：iOS Safari 聚焦 `font-size < 16px` 的输入框会整页放大且失焦不还原。`main.css` 的手机媒体查询把 `input/textarea/select` 提到 16px——选择器刻意带两个 `:not([type=…])` 把特异度抬到 (0,2,1)，才能压过 UnoCSS 的 `text-[13px]`（类选择器 (0,1,0)）；`MessageComposer` 的输入框另有单独声明。表单控件包装层要带 `min-w-0`，否则 16px 后的固有宽度会把「搜索框 + 按钮」这种 flex 行撑出容器
- **单栏互斥**：`<768` 由 `ChatLayout` 的 `has-conv` 在「列表栏 / 消息区」之间切换，同一时刻只显示一栏；进入会话后同时隐藏图标栏（`has-conv :deep(.app-rail) { display: none }`，返回列表走消息头返回键），把宽度让给消息气泡与输入框。列表栏要 `flex: 1 1 auto; width: auto`（它平时按 `--mc-w-conv` 固定 300px，否则 390px 屏右侧空一条底纹、320px 屏直接截掉右半边）；`not(.has-conv)` 时主区整个 `display: none`，只隐藏里面的子元素会留十几像素的窄条
- **隐藏面板必须同时隐藏分隔条**：`<1024` 收起分组栏、`<768` 收起会话栏时，对应的 `PaneResizer`（`.mc-resizer--group` / `.mc-resizer--conv`）要一起 `display: none`，否则屏幕上留一条拖不动的 6px 空白
- **图标栏宽度是令牌**：`--mc-rail-w` 桌面 56px、`<768` 收 48px，`AppRail` 宽度与抽屉 `left` 偏移都读它，不要写死数值
- **会话头动作用插槽，不要浮层**：右上角的通话 / 详情入口通过 `MessagePane` 的 `#actions` 插槽渲染，参与 flex 布局（标题先用自己的省略号截断）。历史上它们是 `position: absolute; right: 90/52/14px` 的三颗浮层按钮——长群名会被压在按钮下面，详情面板常驻时还会浮到详情栏上方，不要改回这种写法
- **窄屏必须给详情入口**：`<lg` 布局把详情面板强制收起，只剩抽屉形态；若 `panes.detail.drawer` 为 false，`layout.open('detail')` 会直接 return（点了没反应）。`ChatLayout.openDetailPane()` 先 `setDrawer('detail', true)` 再 `open`，入口显示条件是 `drawer || narrow`；抽屉右上角另有显式关闭按钮（手机上没有 Esc）

---

## 9. 插件运行时

`composables/usePluginHost.ts` 是前端最复杂的部分：

- 每个插件一个**沙箱 iframe**（`sandbox="allow-scripts"`，**没有 `allow-same-origin`**），插件代码不能直接碰主页面 DOM；iframe 是 opaque origin，拿不到主站 localStorage / cookie / JWT
- **必须用 `srcdoc` 注入**：没有 same-origin 时父页面无权操作 iframe 文档，`document.open/write` 会抛 `SecurityError`，blob URL + `document.write` 的旧方式不可用；`bootHtml` 会把插件代码里的 `</script`、`<script` 转义后再写入
- **CSP 收敛网络出口**：`default-src 'none'`、`script-src/style-src 'unsafe-inline'`、`img-src data:`、`connect-src` 只允许 manifest 的 `allowedHosts`（未声明即 `'none'`），并禁用 `base-uri/form-action/frame-src/object-src/worker-src`
- **权限过滤**：`API_PERMISSION` 控制每个 SDK 方法；`EVENT_PERMISSION` 使 `message:new` / `message:recall` / `presence` 只投递给有 `message:read` 的插件；`ui:actions` 回调在无 `message:read` 时只给消息元信息，不给正文
- **裸 `fetch` 已失效**：插件必须改用 `mc.request`（仓库 SDK 对象名 `api.request`），由宿主页面代发并受 `allowedHosts` + 目标站点 CORS 双重约束；宿主侧 `request` 只接受 http(s)，`hostAllowed` 精确匹配或 `*.` 后缀匹配
- **启动并发**：所有启用插件的代码**并发**拉取（`Promise.all`）后再按顺序挂载——串行 `await` 会让第 N 个插件等前面全部返回（5 个插件 × 200ms ≈ 1 秒）；单个插件失败只记日志并提示，不阻塞其余插件
- 通信走 `postMessage`，主页面校验来源与消息结构后才处理
- 插件 UI 用**声明式描述**（`components/declarative/index.ts`）：插件只描述"这里放一个按钮 / 一段文字 / 一张图"，由主页面用白名单组件渲染，插件拿不到任意 HTML；白名单共 22 个，以 `composables/plugin/uiDesc.ts` 的 `ALLOWED_COMPONENTS` 为准（含 `markdown` 富文本组件，由宿主侧安全解析器渲染，禁用 `v-html`、链接仅 `http(s)`）
- **扩展点**：`registerMessageAction` 注册的菜单项会追加到消息右键菜单（键前缀 `plug:<pluginId>:<actionId>`，`MessagePane` 只把事件投递给注册者）；`conv:read` 提供只读上下文（`me/conv/messages.recent`），`ui:host` 提供 `nav.*` 与 `toast`。**`messages.recent` 只下发已落库的可见消息**（过滤乐观/失败消息，撤回消息的 `content` 置空），插件拿不到撤回原文
- **语言**：插件可用 TypeScript 编写，服务端转译后仍是纯 JS，沙箱侧无需编译；类型声明在 `plugins/modernchat-sdk.d.ts`
- 卸载插件时同步卸载 iframe、移除事件监听、清理状态（面板与菜单动作一并清除），回到纯文本内核

---

## 10. 测试现状与建议

**现状**：前端已有 Vitest 自动化测试（`npm test`，脚本为 `vitest run --pool=forks`；Node 26 下默认 threads 池会挂，必须用 forks）。当前 53 个 spec 文件 / 553 用例（2027-01-02），覆盖：

- E2EE 密码学与端侧 Agent 信封（`optional/e2ee/crypto.test.ts`、`core/message/agentEnvelope.test.ts`、`optional/agent/preset.test.ts`）
- 会话排序 / 断线补拉 / 消息合并 / 本地搜索 / 站点配置浅比较（`stores/*.test.ts`）
- 消息规则 / 虚拟列表 item 复用 / 合并转发快照 / 插件依赖与市场（`lib/messageRules.test.ts`、`components/chat/*.test.ts`、`declarative/markdown.test.ts`）
- 轻提示窄接口（`lib/notice.test.ts`）：未注册处理器时静默忽略、按级别转发与复位
- 插件沙箱、权限表与 UI 描述校验（`composables/plugin/*.test.ts`）
- 网络层（含调用方取消语义）/ 重连退避 / 安全跳转（`core/network/*.test.ts`）、上传超时与重试（`api/upload/index.test.ts`）、接口路径拼装（`api/paths.test.ts`）
- 本地缓存（`lib/storage/boundedCache.test.ts`、`idb.test.ts`）：解析镜像外部变更感知、失败不污染、IDB 迟到成功关库
- 客户端标识（`lib/clientIdentity.test.ts`）：UA 解析、设备 ID 持久化与降级、请求头生成；HTTP 客户端标识注入（`core/network/http.test.ts`）
- 格式化 / 下载 / 浮层与反馈控件 / 通话逻辑 / 视频与语音逻辑 / 深链解析 / i18n 键一致性

**浏览器级冒烟（Playwright）**：`npm run test:e2e`，配置见 `web/playwright.config.ts`，用例在 `web/e2e/`。

- **只验证 happy-dom 覆盖不到的失败面**：应用能否在真浏览器启动（模块加载顺序、样式入口、顶层 `await`、`index.html` 内联脚本）、路由守卫是否真的重定向、启动过程有没有未捕获异常。这类问题会让页面白屏，而单测全绿。
- **不依赖后端与 MySQL**：所有 `/api/**` 用 `page.route` 打桩，`/ws` 用 `page.routeWebSocket` 直接关闭。因此 CI 不需要起服务栈，也不会因为库里的数据不同而忽红忽绿。真实落库/双端加密这类场景属于集成测试的另一层，不放进这个 job。
- **跑在 vite dev server 上**（Playwright 自动拉起，端口 5199）：冒烟要回答的是「源码能否在浏览器里跑起来」，用 dev server 比先 build 再 preview 快几十秒。
- **两个坑**：① `vite` 的 base 是 `/app/`，`baseURL` 必须带上，否则 `/login` 落到站点根；② 本机 Node 解析 `localhost` 优先 `::1`，`webServer.url` 用 `127.0.0.1` 会一直等不到就绪。
- CI 的 `e2e` job 独立于 `web` job（浏览器安装单独缓存，失败时上传 trace 供回放）。
- Vitest 的 `include` 收窄为 `src/**/*.test.ts`（见 `vite.config.ts` 的 `test` 段），否则默认规则会匹配 `e2e/*.spec.ts`，两个 runner 抢同一批用例导致 `npm test` 直接失败。

质量门禁为 `npm run type-check` + `npx oxlint . && npx eslint .` + `npm test` + 构建（+ CI 的 `npm run test:e2e`）。新增功能或修复缺陷时应补对应 spec，不再只依赖类型检查（历史上 `PluginDrawer` 的 `v-model` 绑定问题就是类型检查放行、真机点击才发现的）。

---

## 11. 与后端的契约边界

- **类型**：`web/src/types/proto.ts` 与 `server/internal/model/view.go` 一一对应（字段名、类型、枚举值），改一侧必须改另一侧
- **WS 帧**：`proto.ts` 的 `ClientFrame` / `ServerFrame` 对应后端 `ws/dispatch.go` 的上下行处理；`contracts/ws-frames.json` 是两端共享的金样本，`contracts/ws-frames.schema.json` 用 JSON Schema 约束它的结构，CI 里 `npm run check:contracts` 逐帧校验（字段类型/必填/枚举/多余字段/时间格式）。注意 `read` / `typing` / `recall` / `reaction` 在两个方向形状不同，schema 用 `C_` / `S_` 前缀分开定义
- **错误**：后端返回 `{ error, code? }`，前端 `core/network/http.ts` 归一化成 `ApiError`；中文错误在 `i18n/errors.ts` 中映射为英文。`fetch` 的网络层异常统一包装成「网络连接失败」，非 401 的失败**不会**清登录态（只有 401 才清 token 并跳登录，且带 `?redirect=` 回到原页面）。调用方主动取消（`AbortSignal`）原样抛 `AbortError`，不归一成 `ApiError`，调用方据此区分「放弃请求」与「失败重试」
- **客户端标识**：由 `lib/clientIdentity.ts` 解析（UA → 浏览器 | 系统、`mc_device_id` 持久设备 ID、包版本），`main.ts` 通过 `configureHttpDeps()` 注入给 `core/network/http.ts` 作为 REST 请求头 `X-Client-Platform` / `Type` / `Version` / `Device-ID`，`stores/ws.ts` 用同一份 `CLIENT_IDENTITY` 拼 WS 握手 query；Web 固定 `platform=web`。服务端据此在会话列表里区分设备，桌面 / 移动构建改为自己的标识即可，无需改后端
- **会话管理**：`authApi.sessions()` / `authApi.revokeSession(id)` 对应 `GET` / `DELETE /api/me/sessions`；撤销当前设备时前端自行清 token 并断 WS
- **网络出口**：所有业务请求走 `core/network/http.ts`；页面卸载时仍需发出的请求（退出登录下发过期 cookie）用 `keepalivePost()`，带 Bearer 但不设超时。插件 SDK 代理请求（`credentials:'omit'`）与消息图片 blob 下载是有意保留的裸 fetch，各自已有注释；除此之外禁止 core 外直接 `fetch`
- **改接口的流程**：先改 [后端需求规格.md](后端需求规格.md) → 再改后端与 `proto.ts` → 最后改前端

## 12. 信息架构（新增入口该放哪一层）

界面上不要堆按钮。任何新入口先按下面三层判断，**不要凭手感决定**：

| 层 | 位置 | 只放什么 | 判定 |
|---|---|---|---|
| **L1 主界面** | 图标栏 + 列表栏 | 聊天过程中反复用的动作：切换视图、搜索、发起新对话 | 每天用多次 |
| **L2 上下文面板** | `DetailPanel`（右侧） | 针对**当前会话或当前成员**的动作：会话内搜索、改名群、转让群主、移出成员、退群 | 与当前会话强绑定 |
| **L3 设置页** | `SettingsView` | 全局、低频、一次性配置：账号资料、**登录设备（会话列表）**、外观主题、语言、插件管理、站长后台、关于、退出登录 | 全局 / 低频 / 仅本人或管理员 |

三条硬性约束：

1. **高频动作不许藏进二级菜单**。「加好友 / 新建群聊」常驻列表栏顶部的 `+`（`ConvSidebar`），不要只放在某个「更多」里——用户会认为功能丢了。
2. **低频配置不许占图标栏**。插件管理、站长后台已从图标栏移入设置页（站长分区仅 `auth.isAdmin` 可见）。
3. **移动入口必须保证功能可达**。例如插件面板属于聊天页，设置页用 `router.push('/chat?panel=plugins')` 回去，`ChatLayout` 的 `onMounted` 读 `route.query.panel` 自动展开抽屉并清理 query，避免出现「改完找不到功能」。

当前图标栏只有 4 项：头像（资料卡）、聊天、联系人、设置。**再加图标前先问：它是不是 L2 或 L3 的东西？**

## 13. 布局可调（宽度 + 抽屉形态）

聊天页的三块区域（分组栏 / 会话列表 / 详情面板）都支持**两种形态**与**任意宽度**：

| 形态 | 行为 |
|---|---|
| **常驻（docked）** | 参与 flex 布局，占据固定宽度；区域之间有可拖拽分隔条 |
| **抽屉（drawer）** | 脱离布局、浮在主区之上（`position: absolute`），不挤压消息区；点遮罩或 `Esc` 收起 |

**交互**：

- 拖动分隔条 → 调整该区域宽度（`PaneResizer`，支持键盘 ←/→，Shift 加速）
- 双击分隔条 → 在「常驻 / 抽屉」之间切换，**切成抽屉时立即展开**（否则区域会凭空消失，用户会以为功能丢了）
- 设置页「布局」分区 → 滑块调宽度、分段控件切形态、一键恢复默认
- 抽屉形态下，图标栏的「聊天 / 联系人」按钮改为展开/收起该抽屉；详情抽屉的入口是主区右上角的按钮

**状态**：`stores/layout.ts` 保存 `{ panes: {width, drawer}, opened }` 到 `localStorage.mc_layout`，宽度、形态与展开态**跨刷新保持**。抽屉互斥（同时展开多个会互相遮挡）。

> 实现要点：各区域组件的宽度写 `width: var(--mc-w-conv, 300px)`（默认值与历史硬编码一致，首屏不跳变），宽度值由 `.mc-layout` 的内联 CSS 变量下发。

## 14. 性能策略（2026-11-23）

**图片**：
- 头像统一走 `AvatarBadge`：优先缩略图、`loading="lazy"` + `decoding="async"`，失败回退首字母；消息图片因 DynamicScroller 依赖 item 高度**故意不加 lazy**，只加 `decoding="async"`。
- 自定义背景图片走 canvas WebP 压缩（不支持回退 JPEG），逐级缩小直到落入 600KB 上限（原 1.5MB）。降低上限是因为 localStorage 同步写入大字符串会产生主线程长任务；背景是柔化装饰层，1600px 足够。
- 消息图片：前端上传前压缩到最大边 1600 / WebP q0.82（<300KB 的小图与 GIF 跳过）；服务端 `SaveStream` 再做一次兜底统一转 WebP，覆盖移动端/第三方来源。两端策略一致，任一端失败都回退原图，不阻断发送。
- 首屏空态图写死 `width/height=32` 防 CLS；认证页不再探测不存在的 `login-bg.jpg`，复用设置页的 `appBgImage`。
- 消息图片容器固定 4:3（`aspect-ratio: 4/3`，宽 `min(240px, 62vw)`），`object-fit: contain` 完整显示画面；**不再用 `min-height: 80px` 加自然高度**，否则图片到达时会把虚拟列表整段撑高。同理视频固定 16:9、贴纸固定 120×120。

**代码分割 / Tree Shaking**：
- 主 web：10 条路由全部 `() => import()`；框架核心固定 `vendor`；本地图标 `components/ui/icons.ts` 随引用它的路由/异步 chunk 打包；**无组件库分包**（项目已不依赖任何组件库）。
- 2026-12-14 首屏优化：`App.vue` 不再静态引入会话状态机（未读角标改走轻量 `stores/badge`，少下 `conversations` chunk gzip 17.9 KB）；组件库文案/主题不再进入入口（2026-12-27 起已无组件库依赖）；侧栏搜索结果用语义化 `button`；`VideoPlayer`/`MergeForwardCard`/`ImageLightbox` 改为异步组件，聊天路由 chunk gzip 33.6→29.1 KB；登录页 `qrcode` 改为点扫码时动态 import（少下 8.6 KB gzip）；插件宿主改为 `pluginHostLazy`（无启用插件不下载，gzip 11.3 KB）；插件消息的 `DeclarativeNodes` 改为异步组件（仅插件消息渲染时加载，gzip 6.8 KB）。首屏 14 请求、gzip 133.0→90.7 KB（-31.8%）。
- 2026-12-16 聊天低频弹窗继续拆分：`E2EEPanel`、`AgentManagerDialog`、`AgentApprovalDialog`、`AddFriendDialog` 改用异步组件并只在打开时挂载；聊天路由 JS gzip 33.14→29.25 KB、CSS gzip 7.96→7.23 KB。Agent 管理与审批不在首屏时为 Agent 付费，端侧 E2EE 面板也只在用户点开设置后加载。
- 2026-12-16 消息流 item 继续收敛：`DisplayItemBuilder` 复用日期与消息项对象，单条新消息不再新建 800+ 个 `DisplayItem`；稳定引用让 `DynamicScroller` 只处理真正变化的末条消息，避免全量 item 失效。
- 2026-12-16 会话侧栏拆热路径：排序缓存移入 `stores/conversations`，WS 消息只把当前会话移动到正确位置；`ConversationRow` 隔离行内草稿、presence、预览与未读更新。侧栏不再在每次消息到达时对整表 `sort` + 重渲所有行。
- 2026-12-16 断线补齐收敛写入：`collectBackfillMessages` 先收集最多 10 页，`catchUp` 最后只合并一次；网络仍串行，但本地排序、索引与渲染从 10 次降为 1 次。
- 插件声明式渲染器的 `select` 节点曾导致 `NSelect` 被提前加载；2026-12-27 移除 Naive UI 后改为自研 `UiSelect` / 原生 select 回退，不再为插件控件加载第三方库。
- 2027-01-02 首屏减重与渲染合帧：全局视频预览 `VideoPlayer` 改为按需异步加载、`uploadCache` 写入时动态加载 IndexedDB 模块，两者移出首屏静态预加载；「正在输入」改为独立 `typingTick`，不再触发整份 `displayItems` 重建与虚拟列表 diff；通话浮窗拖动 / 缩放按 `requestAnimationFrame` 合帧提交并同步落定持久化；单视频播放互斥跳过通话 `<video>`（`data-call-video`），本地预览与远端画面每秒心跳补播自愈。
- 2026-12-19 UI 组件库迁移（历史）：TDesign 全量移除，中转 Naive UI 2.45.3 并在 2026-12-27 彻底移除；`--td-*` 令牌由 `assets/tokens.css` 项目自有维护；图标改本地内联 SVG。
- 官网：三个页面改路由懒加载；`marked` 动态 import 并模块级缓存；页面 CSS（home/docs/market）由各自 View import，首屏 CSS 只留令牌/基础/外壳。取消被抬高的 `chunkSizeWarningLimit: 900`，让大包重新暴露。
- 实测：官网首屏 JS 244KB 单包 → `index 34KB + vue-vendor 151KB`（vendor 可长期缓存），`marked 37KB` 仅文档页加载；首屏 CSS 37.6KB → 22.2KB。

**关键渲染路径**：
- 两个 `index.html` 都把防闪烁主题脚本内联在 `<head>`（module script 默认 defer），无字体阻塞（系统字体栈）。
- Vite 构建自动为入口注入 `modulepreload` 与 CSS `<link>`，无需手写 preload。

**避免长任务 / 强制重排**：
- `MessagePane` 滚动回调改 rAF 节流：一帧内多次 scroll 合并为一次 `scrollTop/clientHeight/scrollHeight` 读取，卸载时 `cancelAnimationFrame`。
- 文档页大 Markdown（changelog ~98KB）解析前 `await requestIdleCallback`，`marked.parse` + 三次正则替换不再阻塞用户输入。
- 已有良好实践保持：聊天区 DynamicScroller 虚拟滚动、`onScroll` 在后台跳过、ws 心跳与二维码轮询都有清理、无 `deep: true` 监听。

### 14.1 音视频流传（减少请求 / 减小体积 / 加快响应 / 稳定渲染）

**流式与传输**：媒体只走 URL + HTTP Range，不经 WS（上行帧上限 64KB，只够发 URL）。`/uploads/*` 由标准库 `FileServer` 提供 Range/206 与 `If-Modified-Since`；文件名随机不可变，缓存升级为 `private, max-age=31536000, immutable` 并补 ETag（mtime+size）。上传链路本身已是流式（multipart `MultipartReader` → `SaveStream` → 临时文件原子改名），无整文件 `io.ReadAll`。

**延迟 / 按需加载**：语音 `preload="none"` + 首次点击才绑定 src，历史语音不预取元数据（波形同理，首次播放/拖动才解码）；视频用 `VideoPlayer` 覆盖层，点击才加载并自动播放；合并转发的 audio/video 同样 `preload="none"`。@ 成员列表预热放 `requestIdleCallback`，不与首屏媒体争带宽。

**分层加载**：图片/表情先显示容器骨架底色，解码完成后只改 `opacity` 淡入（不触发重排）。视频固定 16:9 占位、语音气泡宽度用缓存时长预先确定，避免虚拟列表高度跳变。

**稳定渲染补充**：语音时长与波形峰值都按 URL 缓存到 localStorage（各最多 200 条），共用 `lib/storage/boundedCache.ts` 的带上限缓存（写入即刷新顺序、超上限淘汰最早写入、JSON 损坏 / 隐私模式 / 配额不足一律静默降级），webm `Infinity` 时长仍用 seek hack 逼出真实值；全局播放权用 `mc-playing-voice` 键 + `timeupdate` 抢占，暂停范围扩到所有 `<audio>`（含合并转发），卸载时清理自己持有的键。

**未做（收益/风险不划算）**：服务端视频转码/多码率、图片缩略图分层（历史上主动移除了 `_t.jpg` 派生）、内容 hash 秒传——均需改存储结构与消息协议，列为独立分项。

### 14.2 布局稳定性（CLS）

Lighthouse 曾测到 CLS 0.751（FCP/LCP 0.5s、TBT 240ms）。根因不是图片本身，而是**异步内容直接插入或替换已有可见区域**，修复口径如下：

| 位置 | 症状 | 修复 |
|---|---|---|
| 官网 `App.vue` + `site.css` | 路由 chunk 未到达时只有导航和页脚，内容插入后页脚掉到页尾 | `.site-main { min-height: calc(100vh - var(--nav-h)) }` 先占满首屏；页脚始终在视口外 |
| 官网 `DocsView.vue` + `docs.css` | 一行「加载中」被整篇 Markdown 替换 | `.md { min-height: 60vh }` 给正文区预留高度，翻页导航与页脚不跳 |
| web `AuthView.vue` | SSO 状态异步返回后按钮插入，推低链接区 | 登录态下按钮始终渲染，未启用时加 `is-placeholder`（`visibility: hidden`），只切可见性不插 DOM |
| web `MessageRow.vue` | 图片自然高度撑开消息行 | 固定 4:3 容器 + `object-fit: contain`，图片解码前后高度一致 |
| web `MessagePane.vue` | typing 提示出现/消失把输入框推上推下 22px | 提示改为绝对定位浮在输入区上方，不参与 flex 布局 |
| web `App.vue` | 维护配置异步到达时整棵 RouterView 换成维护页 | 维护页改为 `position: fixed` 覆盖层，底层视图不卸载、不参与布局位移 |

**注意**：注册表单的邮箱/邀请码字段随站点配置出现，但进入注册模式本身是用户点击（CLS 规范忽略输入后 500ms 的位移），因此不为此留永久空白。`DynamicScroller` 的 `min-item-size=88` 保持不动——媒体行高度固定后估算误差已显著下降，盲目调大反而让普通文本行过估。**消息图片禁止 `loading="lazy"`** 的约定不变，否则虚拟列表测不到高度会死循环。




### 14.3 Agent 运行时 P0 前端（2026-12-15）

- **职责拆分**：`stores/agents.ts` 只负责 Agent REST（我的 Agent / 会话绑定 / 审计）与 `AgentBrief` 缓存；消息与流式 run 状态留在 `stores/conversations.ts`，避免两个 store 互相 import。
- **流式气泡**：`agent_start` 创建一条负 id 的临时 `Message`（`senderKind='agent'`、`clientMsgId='ar-<runId>'`、`agentRunId`），`agent_delta` 按 `(runId, seq)` 去重后追加正文；`agent_end` 或最终 `message` 帧到达时把临时消息换成服务端 `messageId`，不额外插一条重复消息。`streamTick` 只用于贴底时自动滚动（临时消息 id 不变，`lastMessageId` watcher 不会触发）。
- **断线续读**：`resync` / `openConversation` 调 `GET /conversations/:id/agent-runs`，对 `status=running` 的 run 以 `afterSeq=0` 拉事件重建气泡；若最终消息已随 `loadLatest` 落库，则丢弃临时气泡。实时帧与重放按 seq 去重。
- **入口**：输入框工具栏的 Agent 按钮列出当前会话已绑定且启用的 Agent；选中后显示「正在与 X 对话」chip，发送走 `agent.invoke`，正文仍以调用者普通消息落库。`AgentManagerDialog` 负责创建/启停/删除/绑定；绑定与解绑后服务端广播 `conv_change{meta:true}`，前端刷新 `AgentBrief` 缓存。
- **安全与降级**：Agent 输出只走纯文本插值，不引入 Markdown/`v-html`；E2EE 会话禁用入口（服务端也会拒绝）；无 Agent/无绑定/接口异常时入口保持可用但给出明确空态，不白屏。
- **验证**：`vue-tsc`、`oxlint`、`eslint`、`vitest`（192 项）与 `npm run build` 均通过；完整「注册→创建 Agent→绑定→流式回复」需 MySQL + AI 上游，属集成环境验证。

#### 14.3.1 Agent 工具审批卡片（P1）

- `agent_tool_call` 带 `approvalId` 时在 `stores/conversations.ts` 记录审批状态（`agentApprovals`），`agent_approval` 更新 `pending/approved/rejected/timeout/canceled`；`AgentApprovalDialog` 在 composer 内展示工具、风险、参数摘要与「批准/拒绝」，决策通过 `agent.approve` 上行。
- 审批卡片不落消息表：重连由 `agent_runs` 的 `tool_call`/`approval` 事件按 `(runId, seq)` 恢复；关闭弹窗只是本地 dismiss，审批仍在服务端 pending，直到用户决策或 2 分钟超时。
- 只读工具（`conv_search`）不弹卡片；Agent 的写操作只有批准后才执行，拒绝/超时把「未批准」作为工具结果回给模型，不产生外部副作用。
#### 14.3.2 端侧 Agent（P4）

- **模型后端（2026-12-15 确认）**：默认使用浏览器内置 AI，不随包分发 WebGPU/WASM 权重；不可用时确定性回显。
- `optional/agent/ondevice/envelope.ts` 定义加密前的 Agent 信封 `{v:1,kind:"agent",agent,text}`；`optional/agent/ondevice/agent.ts` 优先调用浏览器内置 AI（`window.ai.languageModel` / `LanguageModel`），不可用时退回确定性回显，全程不发网络请求。
- `stores/conversations.ts` 的 `sendAgentLocal`：先以普通 E2EE 消息发送 prompt，再本地解密历史、生成回复、包信封、用 `wireContent` 加密后作为普通 `chat` 发送；`pushAgentEnvelope` 的乐观消息带 `senderKind='agent'` 与发送者快照，服务端回显密文时保留展示字段。
- 解密路径统一走 `applyPlainToMessage`：解出信封则设置 `senderKind/senderAgentName/senderAgentAvatarColor`，否则按普通文本；`MessageRow` 的 `mine` 对 Agent 气泡返回 false，保证左侧展示。
- **零明文硬约束**：`pushAgentEnvelope` 发送前强制检查 `isCipher(wire)`，失败则标记消息 failed 且不发帧；后端集成测试 `TestE2EEAgentEnvelopeStoresOnlyCiphertext` 断言 DB/搜索/预览均无明文。
- E2EE 会话的 Agent 选择器显示「端侧 Agent（实验）」，发送走 `sendAgentLocal`；非 E2EE 仍走服务端 `agent.invoke`。

#### 14.3.3 Agent 市场深链（P5）

- `optional/agent/preset.ts` 解析 `/app/chat?agent-name=&agent-prompt=`，裁剪到服务端上限；`ChatLayout` 在 `onMounted` 与 query 变化时消费，调用 `agents.openManager(preset)` 并清 query。
- `stores/agents.ts` 的 `managerOpen/managerPreset` 是共享状态；`MessageComposer` 的 `AgentManagerDialog` 使用它，预填名称/系统提示词但不自动创建，用户点「创建」才落库并自动绑定当前会话。
- 市场数据真源是 `plugins/agents.json`，由 `scripts/sync-plugins.mjs` 同步为 `website/public/content/plugins/agents.json`；`index.json` 保持插件-only。官网 `PluginsView` 分别拉取两个文件，Agent 区展示名称/描述/提示词并生成深链；深链不携带代码，只携带元数据。
