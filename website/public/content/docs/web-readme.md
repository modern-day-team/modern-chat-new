# ModernChat Web

ModernChat 前端（Vue 3 + Vite + TypeScript + Pinia + Vue Router + UnoCSS + 自研 `Ui*` 控件）。

项目定位、插件开发、升级部署见根目录 [README](../README.md)；完整设计见 [docs/architecture/设计文档.md](../docs/architecture/设计文档.md)；接口字段见 [docs/backend/后端需求规格.md](../docs/backend/后端需求规格.md)；前端结构/交互约定见 [docs/frontend/前端技术方案.md](../docs/frontend/前端技术方案.md)。

> 前端需要后端在 `:8080` 才能登录与收发消息（Vite 已代理 `/api` / `/uploads` / `/ws`）。

## 命令

```sh
npm install        # 安装依赖
npm run dev        # 开发服务器 :5173（/api 与 /ws 代理到 :8080）
npm run build      # 类型检查 + 生产构建（dist/），并生成 .gz / .br
npm run type-check # 仅 vue-tsc 类型检查
npm test           # Vitest 单测（vitest run --pool=forks；Node 26 下必须用 forks 池）
npm run lint       # oxlint + eslint
npm run format     # prettier 格式化 src/
```

> ⚠️ `lint` 的两个子脚本（`lint:oxlint` / `lint:eslint`）都带 `--fix`，会**直接改写源码**。
> 只想检查不想改文件时，请用 `npx oxlint .` / `npx eslint .`（不带 `--fix`）。

## 结构速览

```text
src/
├── main.ts                 # 应用装配：pinia / i18n / router
├── App.vue                 # 根组件：RouterView + 全局样式 + 未读角标
├── core/                   # 内核：同步可 import，不含第三方密码学库与浏览器专有 API
│   ├── network/            # 网络层（统一出口，业务只经此对接后端）
│   │   ├── http.ts         # fetch 封装：Bearer 注入、错误归一化、401 清 token、会话失效
│   │   ├── upload/         # 上传层：task / xhr / retry / presign / env / tracked
│   │   ├── endpoints/      # 分域接口用例：auth/user/conv/media/favorite/search/plugin/admin/e2ee/agent…
│   │   ├── ws.ts           # WS 传输内核（连接/心跳/full jitter 重连/优雅停机 1001）
│   │   └── safeRedirect.ts # 站内跳转白名单
│   ├── codec/bytes.ts      # base64url / UTF-8 / 字节拼接（零依赖）
│   ├── message/            # envelope（enc1./enc2. 判定）+ agentEnvelope（端侧 Agent 信封 JSON）
│   └── storage/idb.ts      # IndexedDB 打开器
├── optional/               # 可选层：只允许动态 import()，不进主包
│   ├── e2ee/               # X25519 身份、会话密钥包装、AES-GCM 信封（noble 独立分包）
│   └── agent/              # ondevice/（浏览器内置模型适配）+ preset.ts（市场深链）
├── i18n/                   # index.ts / zh-CN.ts / en-US.ts / errors.ts（中文错误 → 英文）
├── features/               # 业务模块边界（chat / contacts / settings，各含 README）
├── stores/
│   ├── auth.ts             # token、当前用户、isAdmin
│   ├── ws.ts               # WS 连接、心跳/重连、在线集合、帧分发（含 user_change/e2ee_state/agent）
│   ├── conversations.ts    # 会话列表、消息缓存、未读、乐观消息、reply/edit/reaction、Agent 流式气泡
│   ├── conversations/      # 子系统：indexing（索引/缓存队列）/ drafts（草稿去抖）/ members（成员缓存）
│   ├── friends.ts          # 好友与申请
│   ├── favorites.ts        # 收藏 id 集合与抽屉
│   ├── e2ee.ts             # 身份私钥、会话密钥环、加解密与 E2EE 开关
│   ├── agents.ts           # Agent 管理 / 绑定 / 审计 REST 与 AgentBrief 缓存
│   ├── badge.ts            # 标签页未读角标
│   ├── plugins.ts          # 插件清单
│   ├── prefs.ts            # 语言 / 主题 / 认证页背景 / 全站页面背景
│   ├── layout.ts           # 三块区域宽度 / 常驻 / 抽屉形态
│   └── site.ts             # GET /api/site 公开配置（30s 轮询 + ETag）
├── composables/
│   ├── useWebSocket.ts     # 挂载连接、卸载断开、绑定上行出口
│   ├── usePluginHost.ts    # 插件沙箱宿主：iframe + postMessage 桥 + 权限白名单 + UI 描述校验
│   ├── plugin/             # uiDesc（白名单校验）/ permissions / sandbox
│   ├── pluginHostLazy.ts   # 无启用插件时不下载宿主 chunk
│   ├── notifications.ts    # 桌面通知 / Web Push
│   ├── announcement.ts     # 全站公告本地已读位置
│   ├── localCache.ts       # Cache Storage 统计与清理
│   ├── format.ts / clipboard.ts / download.ts
│   ├── useOverlay.ts       # 浮层焦点圈定 / body 滚动锁
│   └── useAppI18n.ts       # t + te（错误翻译）
├── components/
│   ├── ui/                 # 15 个 Ui* 控件 + 2 个设置辅助组件
│   ├── chat/
│   │   ├── AppRail.vue / GroupPane.vue / ConvSidebar.vue / ConversationRow.vue
│   │   ├── MessagePane.vue / MessageRow.vue / MessageComposer.vue / DetailPanel.vue
│   │   ├── PluginDrawer.vue / FavoriteDrawer.vue / NotificationDrawer.vue
│   │   ├── AnnouncementDialog.vue / VoiceMessage.vue / VideoPlayer.vue / MergeForwardCard.vue
│   │   ├── ProfileCard.vue / AddFriendDialog.vue / UploadProgressStack.vue
│   │   ├── E2EEPanel.vue / AgentManagerDialog.vue / AgentApprovalDialog.vue
│   │   └── displayItems.ts / messageRules.ts / mergeCard.ts / pluginMarket.ts / pluginDeps.ts / pluginRenders.ts
│   ├── common/             # AuthScene / AvatarBadge / QuickPrefs / AppBackgroundPicker /
│   │                       # PaneResizer / ContextMenu / ImageLightbox / TdConfig
│   ├── call/               # CallOverlay.vue + logic.ts（WebRTC 一对一通话）
│   ├── admin/              # OwnerTransferPanel.vue
│   └── declarative/        # 描述式 UI 白名单渲染（22 组件，含 markdown 解析器）+ 插件面板
├── types/proto.ts          # WS 帧 / 业务实体 / UI 描述契约（与后端共用口径）
├── views/                  # auth（登录/找回/扫码确认/SSO 回调/维护页）/ settings /
│                           # chat（ChatLayout/Join/PluginPage/ServerPluginPage）/ legal / admin
├── router/index.ts         # 路由 + 登录态/站长守卫
└── assets/main.css         # 辅助令牌 --mc-* + 工具类 + 动效关键帧
```

## 已实现能力（前端侧）

- **四栏布局**：图标栏 → 分组栏 → 会话/联系人列表 → 聊天区 + 详情面板；三块区域可拖拽调宽、双击分隔条切换常驻 / 抽屉。
- **消息**：文本 / 图片 / 语音 / 视频 / 表情；引用回复、@ 提醒、单条转发、合并转发（`chatcard` 快照卡片，≤20 条）、消息编辑（5 分钟内）、撤回（时限由后台配置）、表情回应（**默认开启**）、收藏、仅自己删除、举报、搜索。
- **会话**：置顶 / 免打扰 / 归档 / 删除 / 清空；草稿保留；`lastMessageType` 驱动列表占位文案；离线补齐按服务端游标单次合并。
- **群**：群公告、群文件、群头像、管理员、单人禁言、全员禁言、群邀请链接、拉好友入群、踢人、转让。
- **实时**：心跳 + full jitter 指数退避重连；断线恢复 `resync()`；单聊送达 / 已读；多端已读同步；`user_change` 实时同步昵称/头像；`e2ee_state` 同步 E2EE 开关；**一对一语音/视频通话**（WebRTC `CallOverlay` + 服务端信令）。
- **端到端加密**：会话设置口令、跨设备恢复、开关与向新成员补发密钥；浏览器端侧 Agent 信封；密文在气泡/预览/收藏显示占位。
- **Agent**：选择器、流式气泡（按 `(runId, seq)` 去重与断线续读）、停止按钮、工具审批卡片、Agent 管理/绑定弹窗、市场深链预填、端侧 Agent（实验）。
- **账号安全**：两步验证（TOTP / 邮箱 / 恢复码）、登录设备列表与单设备退出、扫码登录确认、SSO 回调、维护页、全站公告弹窗、桌面通知、PWA、中英双语、明暗主题。
- **体验**：标签页未读标题、图片发送前压缩、视频 16:9 内联播放、登录页背景特效、全站页面背景、布局拖拽调宽。
- **插件**：沙箱 iframe + 描述式 UI（22 组件）+ 权限清单 + TypeScript（服务端转译）+ 自定义消息类型 / 右侧面板 / 完整页面 / 右键动作 / 文件上传。

## 国际化与主题

**语言**：`src/i18n/`，默认跟随浏览器语言（`zh` 开头为中文，其余英文），切换后写入 `localStorage.mc_lang`。
新增文案时在 `zh-CN.ts` / `en-US.ts` 同步加键；服务端返回的中文错误由 `errors.ts` 按消息映射为英文（未收录的透传）。

**主题**：`src/stores/prefs.ts` 以 `:root[theme-mode="dark"|"light"]` 驱动项目自有 `--td-*` 令牌（`src/assets/tokens.css`），Naive UI 由 `components/common/NaiveConfig.vue` 同步切换语言与明暗主题；支持「跟随系统 / 亮 / 暗」三态，持久化在 `localStorage.mc_theme`。
`index.html` 内联脚本在样式生效前预置主题，避免暗色首屏闪白。

自定义颜色一律走令牌：`--td-*` 或 `assets/main.css` 的 `--mc-*`（字号 / 圆角 / 时长 / 缓动 / 阴影 / 材质），不要写死色值。

## 设置页

`/settings` 未登录时仅可改外观；账号与其它分区需登录。

- **外观**：语言、主题、全站页面背景（预设色 / 自定义色 / 本地图片 + 网格 / 圆点 / 斜纹）
- **账号 → 资料 / 登录设备 / 两步验证**：昵称、邮箱（换绑需验证码）、各端登录会话与单独退出、TOTP / 邮箱 2FA 与恢复码、退出登录 / 退出所有设备
- **布局**：三块区域宽度、常驻 / 抽屉、恢复默认
- **插件**：上传 / URL 安装 / 启停 / 卸载（回到聊天页 `?panel=plugins` 打开面板）
- **通知**：桌面通知、Web Push（需后端配置 VAPID）
- **本地缓存**：Cache Storage 用量与一键清空（保留登录与偏好）
- **站长**（仅 `isAdmin`）：跳转 `/admin`
- **关于**：当前构建版本

偏好存 `localStorage`（`mc_lang` / `mc_theme` / `mc_layout` / `mc_scene_*` / `mc_app_*`），仅作用于当前浏览器。

## 登录页背景

登录 / 找回密码页共用 `components/common/AuthScene.vue`（`AuthView` / `ForgotView` 挂载；协议页只有 `QuickPrefs`，没有背景层）：

- **基色**：默认 `#123a5c`，由 `--mc-scene-color` 驱动
- **特效**：`aurora` 光晕（默认）/ `waves` 波纹 / `grid` 网格 / `none` 纯色
- **访客可自选**：6 个预设色 + 自定义取色器 + 4 种特效 + 恢复默认，偏好存 `localStorage`
- **无障碍 / 性能**：`prefers-reduced-motion` 下停动画；只用 `transform` / `opacity`（网格用 `background-position`）

## 设计约定

- **UI 以 UnoCSS + 自研 `Ui*` 为主**；残余的认证/找回表单、后台表格与插件声明式节点使用 Naive UI（`NaiveConfig.vue` 提供主题与语言），图标为本地 SVG 集 `components/ui/icons.ts`。插件 UI 一律走描述式白名单组件。
- 消息正文用 `{{ }}` 文本插值（Vue 自动转义），全项目不使用 `v-html`。
- 数字（时间、未读数、计数）使用 `tabular-nums`。
- 动效只做反馈（hover / focus / 切换），统一使用 `--mc-dur-*` / `--mc-ease-*`，只动 `transform` / `opacity`，并尊重 `prefers-reduced-motion`。
- **UnoCSS 的 `/alpha` 对 CSS 变量无效**：淡色用 `*-soft` / `*-line` 档位。
- **自研按钮必须 `border-none`**：浏览器默认边框在暗色下会成为白圈。
- **布局类不要穿过多根组件**：抽屉的定位 / z-index 由父容器承载（多根组件不会接收父级 class）。
- **图片不能加 `loading="lazy"`**：`DynamicScroller` 依赖测量高度，会导致永远不加载。
- `MessagePane` 的 `min-item-size`（当前 88）接近真实行高，改动气泡 padding / meta 时要同步调整。

## 测试现状

前端已接入 **Vitest**（`npm test` → `vitest run --pool=forks`；本机 Node 26 下必须用 forks 池）。当前 33 个 spec 文件覆盖：E2EE 密码学与端侧 Agent 信封、会话排序与断线补拉、消息规则 / 虚拟列表 item 复用 / 合并转发 / 插件市场、插件沙箱 / 权限 / UI 描述校验、网络层 / 重连 / 安全跳转、格式化 / 下载 / 本地缓存 / 浮层控件 / 通话逻辑 / 深链解析。

质量门禁：`npm run type-check` + `npx oxlint . && npx eslint .` + `npm test` + `npm run build`。新增功能或修 bug 时补对应 spec；并同步检查 `zh-CN.ts` / `en-US.ts` 键一致（`node website/scripts/check-i18n.mjs` 思路同样适用于主站文案）。
