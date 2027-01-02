# ModernChat Web

ModernChat 前端（Vue 3 + Vite + TypeScript + Pinia + Vue Router + UnoCSS + 自研 `Ui*` 控件）。

项目定位、插件开发、升级部署见根目录 [README](../README.md)；完整设计见 [docs/architecture/设计文档.md](../docs/architecture/设计文档.md)；接口字段见 [docs/backend/后端需求规格.md](../docs/backend/后端需求规格.md)；前端结构/交互约定见 [docs/frontend/前端技术方案.md](../docs/frontend/前端技术方案.md)。

> 前端需要后端在 `:8080` 才能登录与收发消息（Vite 已代理 `/api` `/uploads` `/ws`）。

## 命令

```sh
npm install          # 安装依赖
npm run dev          # 开发服务器 :5173（/api、/uploads、/ws 代理到 :8080）
npm run build        # 类型检查 + 生产构建（dist/），并生成 .gz / .br
npm run type-check   # 仅 vue-tsc 类型检查
npm test             # Vitest 单测（vitest run --pool=forks；Node 26 下必须用 forks 池）
npm run test:e2e     # Playwright 浏览器冒烟（e2e/，/api 全打桩，无需后端）
npm run check:contracts   # 跨端契约 schema 逐帧校验（依赖 ajv）
npm run lint         # oxlint + eslint（带 --fix，会改写源码）
npm run format       # prettier 格式化 src/
```

> ⚠️ `lint` 的两个子脚本（`lint:oxlint` / `lint:eslint`）都带 `--fix`，会**直接改写源码**。
> 只想检查不想改文件时，请用 `npx oxlint .` / `npx eslint .`（不带 `--fix`）。

## 结构速览

```text
src/
├── main.ts                 # 应用装配：pinia / i18n / router、依赖注入（upload deps / http 客户端标识）；不注册任何组件库插件
├── App.vue                 # 根组件：RouterView + 全局样式 + 未读角标
├── core/                   # 内核：仅传输原语，可同步静态 import；不含业务、密码学库与浏览器专有 API
│   ├── network/            # 网络层（统一出口，业务只经此对接后端）
│   │   ├── http.ts         # fetch 封装：Bearer 注入、错误归一化、401 清 token；客户端标识经注入
│   │   ├── ws.ts           # WS 传输内核（连接/心跳/full jitter 重连/握手超时/online 快速恢复）
│   │   ├── uuid.ts         # UUID v4（非安全上下文回退）
│   │   └── safeRedirect.ts # 站内跳转白名单
│   └── message/            # envelope（enc1./enc2. 判定）+ agentEnvelope（端侧 Agent 信封 JSON）
├── api/                    # 接口层：只依赖 core/ 与 types/，应用能力走注入
│   ├── {auth,user,chat,agent,plugin,admin,site}.ts  # 按域拆分的 REST 用例（barrel：@/api）
│   ├── upload/             # 上传编排：task / xhr / retry / presign / env / deps / tracked
│   ├── types.ts / paths.ts / index.ts
├── lib/                    # 应用层共享基础设施：不得反向依赖状态/组件层
│   ├── clientIdentity.ts   # UA 解析 / 设备 ID / 版本号（main.ts 注入 http，WS 握手共用）
│   ├── notice.ts           # 轻提示窄接口（stores / composables 用，main.ts 注册实现）
│   ├── messageRules.ts     # 消息规则纯函数（撤回时限 / @ 成员 / 媒体类型 / 通话记录对方 id）
│   └── storage/            # idb.ts（IndexedDB 打开器）+ boundedCache.ts（带上限 localStorage 缓存）
├── optional/               # 可选层：只允许动态 import()，不进主包
│   ├── e2ee/               # X25519 身份、会话密钥包装、AES-GCM 信封、bytes.ts
│   └── agent/              # ondevice/（浏览器内置模型适配）+ preset.ts（市场深链）
├── i18n/                   # index.ts / zh-CN.ts / en-US.ts / errors.ts（中文错误 → 英文）
├── features/               # 业务模块边界（chat / contacts / settings，各含 README）
├── stores/
│   ├── auth.ts             # token、当前用户、isAdmin
│   ├── ws.ts               # WS 连接、心跳/重连、在线集合、帧分发（含 user_change/e2ee_state/agent/call.*）
│   ├── conversations.ts    # 会话列表、消息缓存、未读、乐观消息、reply/edit/reaction、Agent 流式气泡
│   ├── conversations/      # 子系统：indexing / drafts / members
│   ├── messageCache.ts     # 消息 IndexedDB 本地缓存
│   ├── friends.ts / favorites.ts / plugins.ts / prefs.ts / layout.ts / site.ts / e2ee.ts / agents.ts / badge.ts
│   ├── callLauncher.ts     # 通话发起编排（单聊 / 群聊入口）
│   ├── groupCall.ts        # 群聊语音通话状态（成员快照、加入 / 离开 / 切中继）
│   └── videoAutoLoad.ts    # 视频自动加载策略
├── composables/
│   ├── useWebSocket.ts / usePluginHost.ts / plugin/ / pluginHostLazy.ts
│   ├── notifications.ts / announcement.ts / localCache.ts / uploadCache.ts / useUploadCacheUrl.ts
│   ├── videoPoster.ts / videoPosterCache.ts / videoPreview.ts / videoMetaQueue.ts
│   ├── videoMemoryGuard.ts / singleVideoPlayback.ts / useCallWindowTarget.ts / useFloatingWindow.ts
│   ├── format.ts / clipboard.ts / download.ts
│   ├── useMediaQuery.ts / useOverlay.ts / useAppI18n.ts
├── components/
│   ├── ui/                 # 18 个 Ui* 控件 + SettingsRow / SettingsSegmented（无第三方组件库）
│   ├── chat/
│   │   ├── AppRail.vue / GroupPane.vue / ConvSidebar.vue / ConversationRow.vue
│   │   ├── MessagePane.vue / MessageRow.vue / MessageComposer.vue / DetailPanel.vue
│   │   ├── PluginDrawer.vue / FavoriteDrawer.vue / NotificationDrawer.vue
│   │   ├── AnnouncementDialog.vue / VoiceMessage.vue / VideoPlayer.vue / VideoThumb.vue / MergeForwardCard.vue
│   │   ├── ProfileCard.vue / AddFriendDialog.vue / UploadProgressStack.vue
│   │   ├── E2EEPanel.vue / AgentManagerDialog.vue / AgentApprovalDialog.vue
│   │   └── displayItems.ts / mergeCard.ts / pluginMarket.ts / pluginDeps.ts / pluginSettings.ts / pluginRenders.ts / voiceWaveform.ts / video*.ts
│   ├── common/             # AuthScene / AvatarBadge / QuickPrefs / AppBackgroundPicker /
│   │                       # PaneResizer / ContextMenu / ImageLightbox / VideoLightbox
│   ├── call/               # CallOverlay.vue / GroupCallOverlay.vue / logic.ts / quality.ts / sfu.ts
│   ├── admin/              # OwnerTransferPanel.vue
│   └── declarative/        # 描述式 UI 白名单渲染（22 组件，含 markdown 解析器）+ 插件面板
├── types/proto.ts          # WS 帧 / 业务实体 / UI 描述契约（与后端共用口径）
├── views/                  # auth（登录/注册/找回/扫码确认/SSO 回调/维护页）/ chat（ChatLayout/Join/PluginPage/ServerPluginPage）/
│                           # settings / legal / admin（AdminView + 各面板，含 AdminCallPanel 通话管理）
├── router/index.ts         # 路由 + 登录态/站长守卫
└── assets/                 # tokens.css（--td-* 令牌）+ main.css（--mc-* 辅助令牌/工具类/关键帧）+ grid.css
```

## 已实现能力（前端侧）

- **四栏布局**：图标栏 → 分组栏 → 会话/联系人列表 → 聊天区 + 详情面板；三块区域可拖拽调宽、双击分隔条切换常驻 / 抽屉。
- **消息**：文本 / 图片 / 语音 / 视频 / 表情；引用回复、@ 提醒、单条转发、合并转发（`chatcard` 快照卡片，≤20 条）、消息编辑（5 分钟内）、撤回（时限由后台配置）、表情回应（默认开启）、收藏、仅自己删除、举报、搜索。
- **会话**：置顶 / 免打扰 / 归档 / 删除 / 清空；草稿保留；`lastMessageType` 驱动列表占位文案；离线补齐按服务端游标单次合并；进入会话 / 重连后调用 `GET /api/conversations/:id/read-cursors` 补齐多端已读状态。
- **群**：群公告、群文件、群头像、管理员、单人禁言、全员禁言、群邀请链接、拉好友入群、踢人、转让。
- **实时**：心跳 + full jitter 指数退避重连；断线恢复 `resync()`；单聊送达 / 已读；多端已读同步；`user_change` 实时同步昵称/头像；`e2ee_state` 同步 E2EE 开关。
- **实时通话**：一对一语音 / 视频通话与群聊语音通话（mesh），支持 TURN 中继、强制中继、SFU 服务器中转与失败诊断重试、屏幕共享、语音 ↔ 视频切换、视频画质三档与网络自适应、通话窗口（可拖动 / 调大小 / 独立小窗）、连接路线与通话记录卡片（发起方可再次发起）、语音 / 视频月度时长配额与提醒。
- **端到端加密**：服务端托管会话密钥（`enc2.` 版本化，兼容 `enc1.`）；跨设备/成员变更无需口令；关闭与轮换按会话权限控制；密文在气泡/预览/收藏显示占位；浏览器端侧 Agent 信封。
- **Agent**：选择器、流式气泡（按 `(runId, seq)` 去重与断线续读）、停止按钮、工具审批卡片、Agent 管理/绑定弹窗、市场深链预填、端侧 Agent（实验）。
- **账号安全**：两步验证（TOTP / 邮箱 / 恢复码）、登录设备列表与单设备退出、扫码登录确认、SSO 回调、维护页、全站公告弹窗、桌面通知、PWA、中英双语、明暗主题。
- **体验**：标签页未读标题、图片发送前压缩、视频 16:9 内联播放（首帧封面缓存 / 按需自动加载）、登录页背景特效、全站页面背景、布局拖拽调宽。
- **插件**：沙箱 iframe + 描述式 UI（22 组件）+ 权限清单 + TypeScript（服务端转译）+ 自定义消息类型 / 右侧面板 / 完整页面 / 右键动作 / 文件上传。

## 国际化与主题

**语言**：`src/i18n/`，默认跟随浏览器语言（`zh` 开头为中文，其余英文），切换后写入 `localStorage.mc_lang`。
新增文案时在 `zh-CN.ts` / `en-US.ts` 同步加键；服务端返回的中文错误由 `errors.ts` 按消息映射为英文（未收录的透传）。

**主题**：`src/stores/prefs.ts` 以 `:root[theme-mode="dark"|"light"]` 驱动项目自有 `--td-*` 令牌（`src/assets/tokens.css`），全部控件读同一套变量；支持「跟随系统 / 亮 / 暗」三态，持久化在 `localStorage.mc_theme`。项目**无任何第三方组件库依赖**（TDesign 2026-12-19、Naive UI 2026-12-27 均已移除）。
`index.html` 内联脚本在样式生效前预置主题，避免暗色首屏闪白。

自定义颜色一律走令牌：`--td-*` 或 `assets/main.css` 的 `--mc-*`（字号 / 圆角 / 时长 / 缓动 / 阴影 / 材质），不要写死色值；改完运行 `node scripts/audit-tokens.mjs`。

## 设置页

`/settings` 未登录时仅可改外观；账号与其它分区需登录。

- **外观**：语言、主题、全站页面背景（预设色 / 自定义色 / 本地图片 + 网格 / 圆点 / 斜纹）
- **账号 → 资料 / 登录设备 / 两步验证**：昵称、邮箱（换绑需验证码）、各端登录会话与单独退出、TOTP / 邮箱 2FA 与恢复码、退出登录 / 退出所有设备
- **布局**：三块区域宽度、常驻 / 抽屉、恢复默认
- **通话**：通话窗口偏好（页面内 / 独立窗口）；「剩余时长」分区显示语音 / 视频通话剩余与已用（无限制显示「无限制」）
- **插件**：上传 / URL 安装 / 启停 / 卸载（回到聊天页 `?panel=plugins` 打开面板）
- **通知**：桌面通知、Web Push（需后端配置 VAPID）
- **本地缓存**：Cache Storage 用量与一键清空（保留登录与偏好）
- **站长**（仅 `isAdmin`）：跳转 `/admin`
- **关于**：当前构建版本

偏好存 `localStorage`（`mc_lang` / `mc_theme` / `mc_layout` / `mc_scene_*` / `mc_app_*` / 通话窗口偏好），仅作用于当前浏览器。

## 登录页背景

登录 / 找回密码页共用 `components/common/AuthScene.vue`（`AuthView` / `ForgotView` 挂载；协议页只有 `QuickPrefs`，没有背景层）：

- **基色**：默认 `#123a5c`，由 `--mc-scene-color` 驱动
- **特效**：`aurora` 光晕（默认）/ `waves` 波纹 / `grid` 网格 / `none` 纯色
- **访客可自选**：6 个预设色 + 自定义取色器 + 4 种特效 + 恢复默认，偏好存 `localStorage`
- **无障碍 / 性能**：`prefers-reduced-motion` 下停动画；只用 `transform` / `opacity`（网格用 `background-position`）

## 设计约定

- **UI 全部由 UnoCSS + 自研 `Ui*` 控件构成**（18 个 `Ui*` + 2 个设置辅助组件），**无第三方组件库依赖**；图标为本地 SVG 集 `components/ui/icons.ts`。插件 UI 一律走描述式白名单组件。
- 消息正文用 `{{ }}` 文本插值（Vue 自动转义），全项目不使用 `v-html`。
- 数字（时间、未读数、计数）使用 `tabular-nums`。
- 动效只做反馈（hover / focus / 切换），统一使用 `--mc-dur-*` / `--mc-ease-*`，只动 `transform` / `opacity`，并尊重 `prefers-reduced-motion`。
- **UnoCSS 的 `/alpha` 对 CSS 变量无效**：淡色用 `*-soft` / `*-line` 档位。
- **自研按钮必须 `border-none`**：浏览器默认边框在暗色下会成为白圈。
- **布局类不要穿过多根组件**：抽屉的定位 / z-index 由父容器承载（多根组件不会接收父级 class）。
- **图片不能加 `loading="lazy"`**：`DynamicScroller` 依赖测量高度，会导致永远不加载。
- `MessagePane` 的 `min-item-size`（当前 88）接近真实行高，改动气泡 padding / meta 时要同步调整。
- 分层门禁：`node scripts/check-layers.mjs`（`core/` 只依赖 core/types/第三方；`api/` 只依赖 api/core/types/第三方；`lib/` 只依赖 lib/core/types/第三方；`optional/` 只能被动态 import，唯一静态豁免 `stores/e2ee.ts`）。

## 测试现状

前端已接入 **Vitest**（`npm test` → `vitest run --pool=forks`；本机 Node 26 下必须用 forks 池）。当前 **53 个 spec 文件 / 553 用例**，覆盖：E2EE 密码学与端侧 Agent 信封、会话排序与断线补拉、消息规则 / 虚拟列表 item 复用 / 合并转发 / 插件市场、插件沙箱 / 权限 / UI 描述校验、网络层 / 重连 / 安全跳转、格式化 / 下载 / 本地缓存 / 浮层控件、通话逻辑与画质档位 / 群通话、视频与语音逻辑（首帧、自动加载、单视频播放、内存保护）/ 深链解析 / i18n 键一致性。

浏览器冒烟：`npm run test:e2e`（Playwright，`e2e/smoke.spec.ts`，`/api` 用 `page.route` 打桩，不依赖后端与 MySQL）。

质量门禁：`npm run type-check` + `npx oxlint . && npx eslint .` + `npm test` + `npm run check:contracts` + `npm run build` + 根目录 `node scripts/check-layers.mjs`。新增功能或修 bug 时补对应 spec；并同步检查 `zh-CN.ts` / `en-US.ts` 键一致（`node website/scripts/check-i18n.mjs` 思路同样适用于主站文案）。
