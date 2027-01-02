# ModernChat 设计文档 v3（插件化网页聊天平台）

> 状态：**已定稿并实施完成（2026-10-24）**。`web/` 与 `server/` 均已按本文档实现；接口字段与验收标准以 [`后端需求规格.md`](后端需求规格.md) 为准（该文档补齐了请求/响应字段、校验规则、错误码与 DoD）。
>
> v3 关键决策：
> - 定位为**插件化聊天平台**：内核只做连接 + 纯文本消息管道 + 插件容器，其余能力皆为插件。
> - 插件采用**方案 A：描述式 UI（Declarative UI）**——插件只产出数据/UI 描述，主站用白名单组件渲染，插件不直接碰 DOM。
> - 统一 `conversations` 表（单聊/群聊同构）；JWT 加 `token_version` 支持主动失效；补 SSRF 防护、限流、幂等、部署架构。

---

## 1. 产品定位与功能范围

### 1.1 一句话定位
一个**前后端分离、插件优先**的网页聊天平台。开箱即可用：账号、好友、单聊/群聊、文本 + 图片 + 语音 + 视频消息；用户还可自己写 JS 插件并安装，给网站加表情、主题、机器人、小游戏等任意能力。

### 1.2 内核 vs 插件（一切皆插件）

**内核（不可禁用）**
- 账号：注册/登录/找回密码、JWT、封禁、token 失效
- 好友、会话（单聊/群聊）、**文本 / 图片 / 语音 / 视频消息收发**、消息漫游、收藏、WebSocket 管道
- **实时通话**：一对一语音 / 视频通话与群聊语音通话（WebRTC；TURN / SFU 服务器中转、画质档位、通话记录与时长配额）
- 文件存储（本地磁盘或 S3 兼容对象存储）
- 插件运行时：加载器、权限模型、事件总线、描述式 UI 渲染器、沙箱
- 站长后台、插件上下架

**插件（可装可卸，卸掉即回到「文本 + 图片 + 语音 + 视频」）**
- 表情回复（对消息加 emoji 表态）、Markdown 渲染、消息提醒音效、自动回复机器人、天气面板、小游戏、自定义消息类型渲染等

> 自定义表情**发送**属于内核（`msgType=sticker`），不是插件能力——它和图片/语音一样是基础通信手段。

> 图片与语音属于 IM 基本盘，因此放在内核；这也让「插件」的定位更纯粹——增强与玩法，而不是补齐基础能力。

### 1.3 本期做 / 不做

**本期做（IM 基本盘 + 插件运行时）**
- 账号（Argon2id + JWT + 找回密码 / 邮箱验证码）、好友（搜索/申请/同意/删除）、拉黑与举报
- 单聊、群聊（创建/搜索/加入/邀请/邀请链接/退群/群成员）、初始公共群、会话列表（最后消息 + 未读 + 归档）
- 已读回执、未读数、撤回（时限后台可配，提示 3 分钟后自动移除）、消息编辑（**5 分钟内、仅文本**）、"对方正在输入"、在线/离线、送达 / 已读状态、多端已读同步
- **图片 / 语音 / 视频消息**（图片发送前压缩，每张图只存一份；视频选本地文件上传，默认 ≤30 MB，原生播放器内联播放）、消息收藏、转发、仅自己删除、清空记录
- 群管理（改群名 / 群头像 / 踢人 / 转让 / 管理员 / 单人禁言 / 全员禁言 / 群公告 / 群文件）、站长后台（封禁/解封/重置密码/插件全局下架/系统设置/备份/在线更新）
- **实时通话**：一对一语音 / 视频通话 + 群聊语音通话（mesh）、TURN / SFU 中转、屏幕共享与语音 ↔ 视频切换、视频画质档位与网络自适应、通话记录消息与连接路线、通话窗口、语音 / 视频分维度月度时长配额与后台通话管理（§14.21）
- 插件沙箱 + 描述式 UI + 权限白名单 + 上传/URL 安装 + 同名升级 + TypeScript 服务端转译
- 界面：中 / 英文切换、亮 / 暗 / 跟随系统主题、区域可拖拽调宽与抽屉形态、PWA、桌面通知 / Web Push
- 运维：维护模式、登录失败锁定、注册邀请码、敏感词、Prometheus 指标、数据库备份、孤儿文件清理
- **端到端加密（E2EE，默认开启）**：每会话 AES-256-GCM 对称密钥（默认启用并由服务端托管，全局开关 `e2ee.enabled` 可关闭），新消息以 `enc2.` 信封（携带 keyId）加密并兼容 `enc1.` 与历史密钥版本；旧 X25519 身份包装为兼容路径；设计与降级矩阵见 §13.28
- **登录增强**：两步验证 2FA（TOTP / 邮箱码 / 恢复码，全部登录路径统一接入）、扫码登录、登录会话管理、SSO 聚合登录与站长转让
- **Agent 运行时**：流式会话 Agent、审计哈希链、内置工具与人类审批、WASM 沙箱 `agentd`、MCP 外部工具源、端侧 Agent（E2EE 会话）、Agent 市场深链与跨会话定时任务（§13.31–§13.40）
- **消息可靠分发**：`message_outbox` 同事务写入 + 后台 worker 至少一次投递、死信查询与重放、有界异步队列；单实例拓扑决策见 ADR-0001

**本期不做（二期）**
- 图片多选发送
- 视频的进阶能力：拍摄即传、前端转码/压缩、播放进度记忆（封面帧已由 `videoPoster` 缓存实现）
- 插件市场的运营体系（安装量 / 评分 / 第三方入驻审核）——官网市场「一键装进应用」深链与 `index.json` 单一真源已实现（2026-11-26，`scripts/sync-plugins.mjs`），剩余为运营层
- 水平扩展（本期单实例，见 §9）；通话状态与 presence 同理不跨实例共享
- 通话的录制 / 服务端转码 / 多人群视频通话（群聊目前仅语音 mesh，视频通话为一对一 + SFU）

> 「表情回应默认入口」原列于此（代码保留、`FEATURES.reactions=false` 隐藏），2026-11-26 已启用（`web/src/config/features.ts` 开关切 true，见 §5 message_reactions 与 §7 reaction 帧）。

---

## 2. 技术栈

| 层 | 选型 | 说明 |
|---|---|---|
| 前端 | Vue 3 + Vite + TS + Pinia + Vue Router | 前后端完全分离 |
| UI | **UnoCSS + 自研 `components/ui/Ui*`** | 18 个自研 `Ui*` 控件覆盖全部界面（含表格、分页、表单字段壳，另有 2 个设置类辅助组件）；无第三方组件库依赖（TDesign 2026-12-19 移除，Naive UI 2026-12-27 移除），见 §2.1 |
| 图标 | 本地 `components/ui/icons.ts` | 24×24 内联 SVG 图标集（39 个），不再依赖外部图标包 |
| 大列表 | `vue-virtual-scroller` | 消息流虚拟滚动 |
| 实时 | 原生 WebSocket 封装 | 心跳 + 重连 |
| 后端 | Go 1.26+ / Gin | `go.mod` 的 `go 1.26.0`；依赖链不允许更低版本 |
| WS | `github.com/gorilla/websocket` | |
| DB | MySQL 8.0 / GORM，utf8mb4 | |
| 鉴权 | JWT HS256（7 天），带 `token_version` | |
| 密码 | `internal/passhash`：新口令 Argon2id（19 MiB / 2 轮 / 1 线程），历史 bcrypt 兼容校验并在线升级 | |
| 限流 | `golang.org/x/time/rate` | 内存令牌桶 |
| 迁移 | 开发 AutoMigrate；生产 `golang-migrate` 版本化 SQL | |

**单机性能目标**：1 万+ WebSocket 同时在线；单消息端到端 P99 < 100ms；历史翻页 < 20ms。

### 2.1 UI 方案说明

**现状：全站 UI 由 UnoCSS 原子类 + 自研 `Ui*` 控件层构成，无任何第三方组件库依赖。TDesign（2026-12-19）与 Naive UI（2026-12-27）均已彻底移除。**

早期全站使用 `tdesign-vue-next`，但遇到两个实际问题，因此逐步迁移：

1. **样式不可控**：改一个按钮的高度/圆角要覆盖多层 TDesign 内部选择器，且升级时容易失效。
2. **体积**：TDesign 全量引入时 chunk 达 1,371 kB。

迁移分多批完成（A–D 去 TDesign，E 去 Naive UI）：

| 阶段 | 替换内容 | 结果 |
|---|---|---|
| A | Button / Input / Tag / Badge | 12 个文件 |
| B | Dialog / Popup / Drawer | 11 处浮层 |
| C | Select / Slider / Switch / Checkbox / InputNumber / Tooltip | 14 个文件 |
| D | 残余组件迁到 Naive UI：认证/找回页 `NForm`/`NFormItem`、后台 `NDataTable`/`NPagination`（封装为 `NaiveTable`）、声明式节点 `NButton`/`NInput`/`NCheckbox`/`NSwitch`/`NDivider`/`NSelect` | 移除 `tdesign-vue-next` 与 `tdesign-icons-vue-next`；图标改为本地 `components/ui/icons.ts` |
| E | 去组件库最后一公里：认证/找回表单 → `UiFormField` + 自研校验、后台表格 → `UiTable`/`UiPagination`、声明式节点 → `Ui*` 控件 | 移除 `naive-ui`（21 个传递依赖）；表单、表格、分页、字段壳全部自有 |

**关键约束**：

- **颜色/圆角/字号/动效一律走令牌**：`--td-*` 由项目自有的 `assets/tokens.css` 维护（沿用旧前缀，兼容 600+ 处存量样式与插件 `api.theme.apply` 只放行 `--td-*` 的契约），`--mc-*` 是项目自建的字号、圆角、时长、缓动、阴影、材质。控件与页面共用同一套令牌，不再有「组件库自带色板 vs 令牌」的双源对齐问题。
- **控件一律按需 import，不注册全局插件**：UI 控件都在 SFC 内具名 import（`components/ui/Ui*`），不 `app.use`，入口包不带第三方组件库运行时。
- **UnoCSS 的 `/alpha` 修饰对 CSS 变量无效**：需要淡色时用 `uno.config.ts` 里用 `color-mix` 预定义的 `*-soft` / `*-line` 档位，不要写 `bg-success/12`。
- **自研按钮必须 `border-none`**：`<button>` 自带浏览器默认边框与灰底，暗色下会成为"白圈/白块"。
- **插件白名单渲染器**（§8.2）走 `components/declarative/`，与主站控件解耦，插件不依赖任何具体组件库。
- **主题**：`:root[theme-mode="dark"]` 切换，三态「跟随系统/亮/暗」，`index.html` 内联脚本预置避免暗色闪白。
- **中英双语**：`vue-i18n`，默认跟随浏览器语言并可切换（`localStorage` 持久化）；全部 UI 文案入语言包，服务端中文错误由前端映射表翻译。

---

## 3. 整体架构

```
┌──────────────────────────────────────────────────────┐
│ 浏览器                                                 │
│  ┌────────────────────────────────────────────────┐  │
│  │ Vue 主应用（含插件宿主）                          │  │
│  │  会话/消息 UI  │  描述式 UI 渲染器(白名单组件)     │  │
│  └───────────────┬────────────────────────────────┘  │
│  ┌───────────────┴────────────────────────────────┐  │
│  │ 插件沙箱 iframe × N (sandbox, 无 same-origin)     │  │
│  │  纯逻辑，postMessage 传数据/UI 描述               │  │
│  └────────────────────────────────────────────────┘  │
└───────────┬───────────────────────────┬──────────────┘
            │ REST /api (JSON)          │ WebSocket /ws
┌───────────┴───────────────────────────┴──────────────┐
│ Nginx：静态资源托管 + 反代 /api + /ws 升级              │
└───────────────────────────┬───────────────────────────┘
┌───────────────────────────┴───────────────────────────┐
│ Go 服务（单实例）：Gin + Hub(分片) + 插件服务           │
└───────────────────────────┬───────────────────────────┘
┌───────────────────────────┴───────────────────────────┐
│ MySQL 8.0：users / conversations / conversation_members │
│           messages / user_conversations / friends /    │
│           plugins / password_resets                    │
└───────────────────────────────────────────────────────┘
```

---

## 4. 目录结构

```
modernchat-new/
├── docs/                   设计文档 / 后端需求规格 / 前端技术方案 / 运维手册 / UI 设计方案 / 插件开发 / 协议正文
├── deploy/                 nginx.conf.example（裸机） nginx.compose.conf（容器）
├── contracts/              跨端契约金样本（ws-frames.json / rest-samples.json + .sha256）
├── website/                官网（落地页 / 文档站 / 插件与 Agent 市场，Vue 3 + Vite，无组件库）
│   ├── public/content/     静态内容：docs（文档副本）/ plugins（插件副本、index.json、agents.json）
│   └── scripts/            sync-docs.sh / sync-docs.ps1 / check-docs-sync.mjs
├── plugins/
│   ├── examples/           用户插件示例（weather / dice / word-count / conv-stats / search-kit / page-kit / ai-chat / power-kit / markdown）+ 服务端插件清单
│   ├── server-examples/    WASM 服务端插件示例（host-kit / qr-kit）
│   └── agents.json         Agent 市场单一真源
├── scripts/                install.sh / package-release.sh / update.sh / update-release.sh / uninstall.sh / coverage.sh /
│                           dev-plugin.mjs / sync-plugins.mjs / check-contracts.mjs / check-version.sh / baseline-ws.k6.js / agent-slo-bench.mjs
├── docker-compose.yml      MySQL + 后端一键环境
├── agentd/                 Rust + Wasmtime 版 Agent 工具沙箱（试点）：与 server/cmd/agentd 同 HTTP 契约
├── server/
│   ├── go.mod  .env.example  Dockerfile
│   ├── migrations/                 版本化 SQL（0001…0052，生产用，ExpectedVersion=52）
│   ├── tests/integration/          集成测试（//go:build integration）
│   ├── data/uploads/               上传的图片 / 语音 / 视频（本地存储时；已 gitignore）
│   ├── cmd/server/main.go          入口
│   ├── cmd/agentd/                 Agent WASM 工具沙箱独立进程（Go + wazero）
│   ├── cmd/wsbench/                单机万连接 WS 基线工具
│   └── internal/
│       ├── config/                 环境变量解析
│       ├── version/                构建版本（ldflags 注入）
│       ├── model/                  GORM 模型 + 响应视图 + 系统设置
│       ├── store/                  数据访问 + migrations 执行器 + secretbox（AES-GCM）+ Redis
│       ├── api/<domain>/           HTTP 传输层：auth/admin/chat/plugin/upload/site/user/migrate
│       ├── httpx/                  共享 HTTP 工具（fail/bind/parse/validate/notifier）
│       ├── middleware/             logger/jwt/ban/admin/limiter/maintenance/guard/bodylimit/cors
│       ├── service/                mailer（热更新）/ storage（本地 + S3）/ push / backup / updater
│       ├── bounded/                有界异步队列（服务端插件事件与定时任务出站）
│       ├── cluster/                Redis Pub/Sub 跨实例事件总线（踢线 / presence 预留）
│       ├── ws/                     hub(64 分片)/serve(读写 pump)/dispatch/presence/outbox/agent/call（一对一与群语音、通话记录、连接明细）
│       ├── sfutoken/ voicegw/      SFU 短期房间令牌签发 / 语音凭据网关（TURN 临时凭据）
│       ├── agentd/ agenttool/      WASM 沙箱客户端 / Agent 工具注册表
│       ├── mcp/                    MCP Streamable HTTP 外部工具源客户端
│       ├── plugin/ serverplugin/   用户插件（manifest/esbuild/SSRF）/ 服务端插件运行时
│       ├── logx/ metrics/          日志轮转 / Prometheus 指标
│       └── router/                 全部路由与中间件装配
└── web/
    ├── vite.config.ts              # /api、/uploads 与 /ws 代理（dev 与 preview）
    ├── uno.config.ts               # 原子类配置：颜色/圆角映射到 CSS 变量
    ├── scripts/precompress.mjs     # 构建后生成 .gz / .br
    └── src/
        ├── core/network/           # REST/WS 传输原语（http.ts / ws.ts / uuid.ts / safeRedirect.ts）
        ├── core/message/           # 密文前缀判定（envelope）与端侧 Agent 信封 JSON 解析（agentEnvelope）
        ├── api/                   # 接口层：按域拆分的 REST 用例 + upload/ 上传编排 + types/paths
        ├── lib/                   # 应用层共享基础设施：clientIdentity / messageRules / notice / storage/（idb / boundedCache）
        ├── optional/e2ee/          # 【可选层·动态 import】E2EE 身份密钥 / 会话密钥包装 / 消息信封 / 字节工具
        ├── optional/agent/         # 【可选层·动态 import】端侧 Agent 本地模型适配与市场深链解析
        ├── features/               # 业务模块边界（chat / contacts / settings）
        ├── stores/                 # auth/ws/conversations(+indexing/drafts/members)/friends/favorites/plugins/prefs/layout/site/e2ee/agents/badge/callLauncher/groupCall/videoAutoLoad 等
        ├── composables/            # useWebSocket / usePluginHost / plugin / notifications / announcement / localCache / useOverlay / videoPoster / singleVideoPlayback 等
        ├── components/
        │   ├── ui/                 # 18 个 Ui* 控件 + SettingsRow / SettingsSegmented
        │   ├── chat/               图标栏/分组栏/会话列表/消息流/输入区/详情面板/插件抽屉/
        │   │                       收藏抽屉/通知抽屉/公告弹窗/语音气泡/视频播放器/好友搜索弹窗/资料弹窗/E2EE 面板/Agent 管理/审批弹窗
        │   ├── common/             AuthScene / AvatarBadge / QuickPrefs / AppBackgroundPicker / PaneResizer / ContextMenu / ImageLightbox / VideoLightbox
        │   ├── call/               一对一与群聊通话浮层（CallOverlay / GroupCallOverlay / logic / quality / sfu）
        │   ├── admin/              OwnerTransferPanel
        │   └── declarative/        白名单渲染器（22 组件，含 markdown）+ 插件面板
        ├── types/proto.ts
        └── views/                  auth（登录/注册/找回/扫码确认/SSO 回调/维护页）/ settings / chat（含群邀请与插件页面）/ legal / admin（含通话管理）
```

---

## 5. 数据库设计（MySQL 8.0，utf8mb4）

### users
| 字段 | 说明 |
|---|---|
| id | 主键 |
| username | 唯一，登录名 |
| password_hash | Argon2id PHC 字符串（`VARCHAR(255)`）；存量 bcrypt 仍可校验，登录时在线升级 |
| nickname | 展示名 |
| avatar_color | 默认头像取色 |
| email | 可空，唯一 |
| email_verified | bool |
| role | `user` / `admin`（首个注册者为 admin） |
| **token_version** | **JWT 版本号，改密/封禁/重置时 +1，旧 token 立即失效** |
| banned_until / ban_reason | 封禁截止（可空）/ 原因 |
| created_at / updated_at | |

### conversations（统一会话，单聊/群聊同构）
| 字段 | 说明 |
|---|---|
| id | 主键，即全局 `conv_id` |
| type | 1=单聊 2=群聊 3=系统公告会话（仅存储公告，不在会话列表展示） |
| name | 群名（单聊为空） |
| avatar | 群头像地址（上传接口返回的 URL；空=默认头像） |
| mute_all | 全员禁言（群主 / 管理员不受影响） |
| owner_id | 群主（单聊 / 初始公共群为空） |
| direct_key | 单聊去重键 `小ID:大ID`，唯一索引 `idx_conversations_direct_key`（迁移 0024）；群聊与存量单聊为 `NULL` |
| announcement / announcement_at / announcement_by | 群公告正文（≤500 字）、发布时间、发布者 |
| created_at | |

### conversation_members（会话成员）
| 字段 | 说明 |
|---|---|
| id | 主键 |
| conversation_id | |
| user_id | |
| role | `owner` / `admin` / `member`（单聊双方均 member） |
| mute_until | 禁言截止时间（NULL=未禁言，到期自动失效） |
| last_read_message_id | 已读到哪条（已读回执） |
| joined_at | |
| 唯一键 | `(conversation_id, user_id)` |

> 单聊：创建一条 `conversation(type=1)` + 2 行成员；群聊：`type=2` + N 行成员。
> 单聊幂等：`EnsureSingle` 在事务内按 `direct_key` 查重/建会话/加成员/初始化收件箱；并发插入时唯一索引只放行一个，失败方回滚后复用已有会话。存量单聊 `direct_key` 为 `NULL`，不影响历史数据。

### friends（好友关系）
`id, user_id, friend_id, status(0=待申请 1=已通过 2=已拒绝), created_at`
> 唯一索引 `uk_friends_pair (user_id, friend_id)`（迁移 0025），并发/重复申请不会再插出同方向重复行；同意时反向记录 upsert，避免互发申请撞索引。另建 `idx_friends_friend_status (friend_id, status)`（迁移 0031）：好友查询多按 `friend_id` 反查（WS 上下线 presence、好友列表），`uk_friends_pair` 以 `user_id` 为最左前缀无法命中。
> 同意后双方各插一条 `status=1`；已存在 status=0/1 关系时拒绝重复申请（409）；拒绝后可重新申请（更新原记录状态）。
> 删除好友：双向删除两条 status=1 记录；已存在的单聊会话与历史消息保留，仅解除好友关系。

### messages
| 字段 | 说明 |
|---|---|
| id | 自增（会话内游标，保证顺序） |
| conversation_id | |
| sender_id | |
| client_msg_id | 客户端生成 UUID，**服务端幂等键**，唯一索引 `(conversation_id, client_msg_id)`，防重连重复发 |
| msg_type | 内置六类：`text` / `image` / `audio` / `sticker` / `video` / `chatcard`（合并转发卡片）；其余为插件注册的自定义类型（字符白名单校验） |
| content | 列为 `TEXT`（迁移 0023）；`text`：长度上限由后台 `chat.maxMessageLength` 控制（最高 5000 字符）；`image` / `audio` / `sticker` / `video`：**本站上传的地址**（本地为 `/uploads/2026/11/xxx.png`，S3 为 `publicBase` 绝对地址），WS 落库前会校验必须落在 `Storage.Owns()` 认得的地址下，禁止外链 |
| is_recalled | 撤回软标记 |
| recalled_at | 撤回时间（服务端写入）；前端据此显示「XXX 撤回了一条消息」并在 **3 分钟后把该提示从聊天记录移除**。为 NULL 的历史撤回消息按已过期处理 |
| edited_at | 编辑时间（服务端写入）；NULL 表示从未编辑，前端据此显示「已编辑」，并只对自己 **5 分钟内**的文本消息展示「编辑」入口 |
| reply_to_id | 引用的消息 id（**须同会话**，落库前校验，防止引用别的会话内容）；NULL 表示普通消息。摘要不落库，查询时批量装配 |
| mentions | 被 @ 的用户 id（JSON 数组，仅群聊）。落库前过滤成「真实成员 + 去重 + 排除自己 + 上限 20」 |
| forwarded | 是否转发消息。转发是「照搬 content + msgType 发一条新消息」，不引用原消息，原消息撤回/删除不影响它。合并转发为 `msg_type=chatcard`，content 是精简快照 JSON（`{v,title,items:[{n,t,m,c}]}`，最多 20 条）：原文截断、**媒体保留站内 URL**，点击卡片展开详情抽屉看完整快照。后端对快照做敏感词与媒体归属校验，搜索排除卡片（避免 JSON 键名污染全文索引），卡片用独立的 12000 字符上限 |
| admin_deleted_at / admin_deleted_by | 管理员 / 群主删除违规消息的时间与执行人；非 NULL 时对所有成员不可见（本体保留供审计） |
| created_at | DATETIME(3) |
| 索引 | `(conversation_id, id)`、`sender_id`（迁移 0021）、FULLTEXT ngram `content`（迁移 0022）；`content` 在迁移 0023 扩为 `TEXT` |

### user_conversations（收件箱 / 会话列表冗余，性能关键）
| 字段 | 说明 |
|---|---|
| user_id | |
| conversation_id | |
| last_message_id / last_message_at | 冗余，用于排序 |
| unread_count | 未读数 |
| pinned | 置顶（**个人设置**：我置顶不代表别人也置顶） |
| muted | 免打扰：只压红点数字（前端显示为小圆点），未读照常累加 |
| archived | 归档：从默认列表收起，可在「归档」筛选查看 |
| cleared_before_id | 清空记录水位：早于该 id 的消息不再下发给该用户（消息本体保留） |
| mention_unread | 有未读的 @我 消息：免打扰下也要显示「有人@我」，上报已读时清零 |
| 唯一键 | `(user_id, conversation_id)` |

> 会话列表查询 `WHERE user_id=? ORDER BY pinned DESC, last_message_at DESC`，不扫消息表。
> 入群/新建会话时初始化本表：last_message_* 同步当前会话最新一条消息，unread_count=0，last_read_message_id=最新消息 id（不追溯历史未读）。
> 删除会话 = 删除该用户这一行；之后新消息由 `UpsertInbox` 重新建行，所以会话会重新出现。

### stickers（个人表情库）
`id, user_id(索引), url(255), created_at`；`(user_id, url)` 唯一，重复收藏幂等。
> 只存 URL，文件在 Storage。删表情不影响已发出的消息（消息里存的是 URL 快照）。

### conversation_files（群文件目录）
`id, conversation_id(索引), uploader_id, name(120), url(255), size, created_at`
> 文件本体在 Storage，这里只记账。保留 `name` 快照——存储里是随机文件名，对人没有意义。
> 删除权限：上传者本人或群主。

### invite_codes（注册邀请码）
`id, code(32, 唯一), created_by(索引), max_uses, uses, expires_at(NULL=永久), disabled, created_at`
> 码由 **crypto/rand 12 字节 hex**（24 位）生成，不用 `math/rand`——邀请码是凭据，必须不可预测。
> 核销是**条件 UPDATE 原子完成**：`UPDATE ... SET uses=uses+1 WHERE code=? AND disabled=0 AND uses<max_uses AND (expires_at IS NULL OR expires_at>NOW())`，
> 全部有效性条件放 WHERE 里由数据库判定，并发注册不会超发最后一个名额。
> 注册中途失败（用户名重复等）通过 `Refund` 退还名额；停用只置 `disabled`，不删除，保留审计线索。

### login_attempts（登录失败锁定）
`id, username(64, 唯一), failed_count, locked_until(NULL=未锁), updated_at`
> 按 **username 而不是 uid** 记：用户不存在时也计数，堵住「用户名不存在」这条绕过路径（同时错误文案保持一致，不泄露账号是否存在）。
> 失败计数用 `ON DUPLICATE KEY UPDATE failed_count = failed_count + 1` 原子自增，达到阈值写 `locked_until` 并清零计数；
> 凭据正确即删除记录；锁定期过后自动清理。阈值可在后台配置，**0 = 关闭**。

### plugins
| 字段 | 说明 |
|---|---|
| id | 主键 |
| name / version / description | 来自 manifest |
| code_text | 插件代码（存服务端，≤1MB） |
| permissions | JSON 权限声明 |
| allowed_hosts | JSON，net 权限可访问的域名/路径白名单 |
| enabled | bool（用户级启停） |
| **global_disabled** | bool，站长全局下架（对所有用户生效，优先于 enabled） |
| installed_by | |
| created_at | |

### admin_audits（站长操作审计）
`id, admin_id, action, target_type, target_id, target_name, detail, ip, created_at`
> 记录后台每一次写操作（封禁 / 解封 / 踢下线 / 重置密码 / 角色调整 / 插件下架与卸载 / 公告）。
> `action` 为短枚举字符串，`detail` 存原因、天数、影响行数等可读信息；写入失败只告警，不阻塞主流程。

### email_codes（注册邮箱验证码）
`id, email(索引), code_hash, purpose(register / change_email), attempts, expires_at(10 分钟), used_at, created_at`
> 只存 **HMAC-SHA256 哈希**（密钥由 `JWT_SECRET` 派生），库被读走也拿不到可用验证码。
> 唯一索引 `uk_email_codes_email_purpose (email, purpose)`（迁移 0025）：同一邮箱同一用途只有一行，发码在事务内行锁并原地重置，避免绕过 60 秒冷却。
> 连续错 5 次自动作废；校验成功即核销（并发提交同一个码只有一次成功）。

### password_resets
`id, user_id, token(唯一,crypto/rand 64hex), expires_at(15 分钟), used(bool), created_at`

### message_deletions（仅自己删除）
`(user_id, message_id)` 复合主键，created_at
> 只影响该用户的查询与分页；消息本体保留，其他成员仍可见。主键保证重复删除幂等。

### message_favorites（消息收藏）
`(user_id, message_id)` 复合主键，created_at；按收藏时间倒序展示。
> 收藏夹 JOIN 消息与发送者，已撤回消息照常可收藏（前端按撤回状态渲染）。

### message_reactions（表情回应）
`(message_id, user_id)` 复合主键 + emoji、created_at；每人对每条消息最多一个表情。
> 历史分页时批量聚合为 `{emoji,count,mine}` 随消息下发；WS 只广播增量（set / remove）。

### user_blocks（拉黑）
`(blocker_id, blocked_id)` 复合主键，created_at；单向记录，业务层按任意方向判断「互不打扰」。
> 拉黑后：单聊不能再发消息、也不能发起新单聊；好友申请双向拦截。

### message_reports（消息举报）
`id, reporter_id + message_id(唯一), reason(≤200), status(0=待处理/1=已处理/2=已忽略), created_at`
> 同一人对同一条消息只能举报一次；管理员删除违规消息走 `messages.admin_deleted_*`，举报记录保留。

### conversation_invites（群邀请链接）
`token(32 hex 主键), conversation_id(索引), created_by, expires_at(NULL=永久), revoked, created_at`
> 任意群成员可生成；免登录可查群信息，加入仍需登录；有效期 0–30 天（0=永久）。

### push_subscriptions（Web Push 订阅）
`id, user_id(索引), endpoint(500, 唯一), p256dh, auth, created_at`
> 每个浏览器端点一行；推送返回 410/404 时按 endpoint 删除。未配置 VAPID 时整体跳过。

### system_settings（运行时配置）
`key(主键,size:64), value(text), encrypted(bool), updated_by, updated_at`
> 后台「系统设置」写入的键值配置，**优先级高于环境变量**（启动时用库里的值覆盖 `Mailer` 等）。
> 仅允许 `store.IsKnownKey` 白名单中的键：`mail.*` / `smtp.*` / `redis.*` / `storage.*` / `site.*`（含 `site.call*` 通话配置、`site.mediaDomains` 媒体域名白名单）/ `chat.*` / `upload.*` / `security.*` / `e2ee.*`。
> 密钥类字段（`smtp.pass`、`mail.apiKey`、`mail.sesSecretKey`、`redis.pass`、`storage.secretKey`、`site.callVoiceGwSecret`、`site.callTurnPass`）以 **AES-256-GCM 加密**存储，
> 密钥由 `JWT_SECRET` 派生（`store/secretbox.go`）——**更换 `JWT_SECRET` 会导致这些值无法解密**。
> 对外接口永不回显密钥明文，只返回 `hasPass` / `hasSecretKey`；提交时空值表示不修改。

### 0033–0052 新增表与字段（按迁移号索引）

| 迁移 | 表 / 字段 | 用途 |
|---|---|---|
| 0033 | `user_sessions` | 登录会话（JWT `sid`、平台/客户端/版本、IP、最近活跃、撤销） |
| 0035–0037 | `plugins` 扩展列 / 服务端插件表 | 服务端插件（JSON manifest / WASM）、插件分发依赖/引擎字段 |
| 0038 | `users.last_login_at` | 最近登录时间 |
| 0039 | `ownership_transfers` | 站长转让申请与审批 |
| 0040 | `users.sso_sub` | 聚合登录 `sub` 绑定 |
| 0041 | `message_outbox` | 消息可靠分发事件队列（同事务写入、`SKIP LOCKED` 领取、租约、死信 `failed`） |
| 0042 | `e2ee_identities` / `e2ee_conv_keys` / `e2ee_protected_urls` + `conversations.e2ee_enabled` | E2EE 身份公钥与加密备份、会话密钥封装、GC 保护集 |
| 0043 | `agents` / `conversation_agents` / `agent_runs` / `agent_run_events` / `agent_audits` + `messages.sender_kind/sender_agent_*` | Agent 运行时、绑定、流式事件与发送者快照 |
| 0044 | `agent_audits.prev_hash/hash` + `agent_audit_heads` | Agent 审计哈希链 |
| 0045 | `agent_approvals` | Agent 工具写/外部操作审批 |
| 0046 | `agent_workflows` | Agent 跨会话定时任务 |
| 0047 | `e2ee_conv_secrets` + `conversations.e2ee_enabled` 默认值 | 服务端托管会话密钥（E2EE 默认开启） |
| 0048 | `users.password_hash` 放宽为 `VARCHAR(255)` | 容纳 Argon2id PHC 字符串（约 97 字符）；列宽 60 会截断成永远验不过的值 |
| 0049 | `e2ee_conv_secrets.key_id` + `e2ee_conv_secret_versions` | 会话密钥版本化轮换：`enc2.` 信封携带 keyId，旧密钥封存历史版本用于解旧密文 |
| 0050 | `call_quota` | 语音 / 视频通话月度配额（`(user_id, period)` 主键，记录 `used_seconds`） |
| 0051 | `call_quota.limit_minutes` | 站长可按用户单独配置月度上限：0 沿用站点默认、-1 不限、正数为分钟数（仅语音维度） |
| 0052 | `call_quota.video_used_seconds` | 语音 / 视频已用时长拆分统计（语音 `used_seconds`、视频 `video_used_seconds`） |

其余新增结构：`messages` 增 `audit_status`/`audit_*`（内容审核异步回调）、`plugin_data`（用户插件账号级 KV）、`templates`/邮件模板等，完整定义以 `server/migrations/` 与 `server/internal/model/` 为准。

---

## 6. REST 接口（前缀 `/api`）

除注册/登录/forgot/reset/logout 外均需 `Authorization: Bearer <token>`。登录态同时会下发同源 `HttpOnly` cookie `mc_auth`，仅用于浏览器加载 `/uploads` 子资源与 WS 握手的免 token 回退；REST 接口仍只认 `Authorization`，避免引入 CSRF 面。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/auth/register` `/api/auth/login` | 返回 `{token, user}`，并下发 `mc_auth` cookie；注册在开启邮箱验证时须带 `email` + `emailCode` |
| POST | `/api/auth/logout` | **免鉴权**，清除 `mc_auth` cookie；不吊销 JWT、不踢 WS（维护模式可用） |
| POST | `/api/auth/email-code` `{email}` | 发送注册验证码（6 位、10 分钟、一次性）；同邮箱 60 秒冷却，冷却期内也返回 200 + 剩余秒数 |
| GET | `/api/me` | 当前用户 |
| POST | `/api/auth/forgot` `{email}` | 发重置链接（开发期打日志） |
| POST | `/api/auth/reset` `{token, newPassword}` | 设新密码（token_version+1） |
| PATCH | `/api/me` `{nickname?, email?, avatar?, avatarThumb?, emailCode?}` | 改资料；**换绑邮箱须带新邮箱验证码**；avatar/avatarThumb 可为 png/jpeg/webp data URL（服务端转存到当前 Storage，DB 只留 URL）或本站上传地址（`Owns` 校验），空串清除；老 data URL 继续兼容 |
| POST | `/api/me/email-code` `{email}` | 发送换绑邮箱验证码（发往新邮箱） |
| POST | `/api/me/logout-others` | 退出所有设备：`token_version+1`，旧 JWT 全部失效；同时 `KickUser` 断开该账号全部已建 WS 连接（含当前设备，需重新登录） |
| GET | `/api/users/search?kw=` | 搜人 |
| GET | `/api/friends` `/api/friends/requests` | 好友 / 收到的申请 |
| POST | `/api/friends/apply` `{toUsername}` | 发申请 |
| POST | `/api/friends/handle` `{requestId, accept}` | 同意/拒绝 |
| DELETE | `/api/friends/:friendId` | 删除好友（双向删除，单聊会话保留） |
| GET | `/api/conversations` | 会话列表（含最后消息、未读） |
| POST | `/api/conversations/single` `{toUserId}` | 发起/复用单聊 |
| POST | `/api/conversations/group` `{name}` | 创建群并自动入群 |
| GET | `/api/conversations/search?kw=` | 搜群（按群名模糊匹配公开群，返回 id/name/成员数） |
| GET | `/api/conversations/:id/messages?beforeId=&afterId=&limit=30` | 历史分页（`beforeId` 降序）；带 `afterId` 时改为升序增量补齐（离线上限 200 条） |
| DELETE | `/api/conversations/:id/messages/:messageId` | 仅自己删除：只从当前账号的记录移除，对方仍可见 |
| GET | `/api/conversations/:id/members` | 成员 |
| POST | `/api/conversations/:id/join` | 加群 |
| POST | `/api/conversations/:id/invite` `{userIds}` | 拉自己的好友入群（最多 50 人，整批超限则整体拒绝） |
| POST | `/api/conversations/:id/invite-link` `{expiresDays:0-30}` | 生成群邀请链接，返回 `{token,path}` |
| GET | `/api/invite/:token` | **免登录**查看邀请群信息 |
| POST | `/api/invite/:token/join` | 通过邀请链接加群 |
| POST | `/api/conversations/:id/leave` | 退群（群主不可退，须先转让） |
| POST | `/api/conversations/:id/read` `{upToId}` | 上报已读（顺带清掉「有人@我」） |
| DELETE | `/api/conversations/:id` | 从自己的列表移除（不退出群、不删消息） |
| POST | `/api/conversations/:id/clear` `{upToId?}` | 清空我的聊天记录（设置个人水位，消息本体保留） |
| PATCH | `/api/conversations/:id/prefs` `{pinned?,muted?,archived?}` | 会话个人设置；不传的字段表示不修改，显式 `false` 才是取消 |
| PUT | `/api/conversations/:id/announcement` `{content}` | 群公告（仅群主，≤500 字）；空串表示撤销；变更后推 `conv_change` |
| GET | `/api/conversations/:id/files` | 群文件列表（新→旧，≤100）；空时 `[]` |
| POST | `/api/conversations/:id/files` `{name,url,size}` | 记一条群文件（URL 须属于本站存储） |
| DELETE | `/api/files/:id` | 删群文件（上传者本人或群主） |
| GET/POST/DELETE | `/api/stickers` `/api/stickers/:id` | 个人表情库：列表 / 收藏（幂等）/ 删除；上限 200 个 |
| GET | `/api/site` | **免登录**公开站点信息：`{name, allowRegister, maintenanceMode, maintenanceMessage, requireInviteCode, requireEmail, requireEmailVerify, maxMessageLength, recallMinutes, maxGroupMembers, maxImageMB, maxAudioMB, maxFileMB, maxVideoMB}`。只暴露能公开的字段（`requireEmail/Verify` 是实际生效值），密钥类配置一律不在此接口 |
| PATCH | `/api/conversations/:id` `{name}` | 群主改群名 |
| PUT | `/api/conversations/:id/avatar` `{avatar}` | 群头像（群主 / 管理员；空串恢复默认） |
| POST | `/api/conversations/:id/kick` `{userId}` | 群主 / 管理员踢人（不能踢群主或其他管理员） |
| POST | `/api/conversations/:id/admin` `{userId, admin}` | 群主设置 / 取消管理员 |
| POST | `/api/conversations/:id/mute` `{userId, minutes}` | 禁言 / 解除禁言（0–43200 分钟，0=解除） |
| POST | `/api/conversations/:id/mute-all` `{muted}` | 群全员禁言（群主 / 管理员仍可发言） |
| POST | `/api/conversations/:id/transfer` `{userId}` | 转让群主 |
| GET | `/api/plugins` `/api/plugins/active` | 我的插件 / 启动拉启用清单 |
| GET | `/api/plugins/:id/code` | 下发插件 JS 代码（本人已安装且启用；响应 `Content-Type: text/javascript`） |
| POST | `/api/upload?kind=image\|audio\|sticker\|file\|video` | multipart 上传图片 / 语音 / 表情 / 群文件 / 视频，按用户 10 次/分限流。**按文件头判定真实类型**（伪装成 .png 的 HTML 会被拒；视频按 `ftyp` brand / Matroska magic 兜底识别容器）；图片 ≤8 MB、语音 ≤5 MB、表情 ≤2 MB、群文件 ≤20 MB、视频 ≤30 MB（均后台可配）；返回 `{kind,size,url}` |
| GET | `/uploads/<年>/<月>/<随机名>.<ext>` | 上传文件的静态服务（始终挂载，兼容历史 URL）。**必须登录**（`Authorization` 或同源 `mc_auth` cookie，`UploadAuth`）；目录列举一律 404；`Cache-Control: private, max-age=3600` + `nosniff`；维护模式下非管理员不可访问。用对象存储时新文件由 S3/CDN 提供，访问控制下沉到桶策略 |
| GET | `/api/favorites?limit=100` | 我的收藏（按收藏时间倒序），空时为 `[]` 而不是 `null` |
| POST | `/api/messages/:messageId/favorite` | 收藏一条消息（须为会话成员），幂等 |
| DELETE | `/api/messages/:messageId/favorite` | 取消收藏 |
| GET | `/api/search/messages?kw=&convId=&limit=` | 消息搜索：`convId` 可选（传了=会话内，省略=全局，只搜本人已加入的会话）；≥2 字符走 FULLTEXT ngram 短语匹配，单字符/索引异常回退 LIKE；排除已撤回/管理员删除/本人删除 |
| GET/POST/DELETE | `/api/users/:id/block` | 查询 / 设置 / 取消拉黑（单向记录，业务层双向拦截） |
| POST | `/api/messages/:messageId/report` `{reason}` | 举报消息（1–200 字，每人每条一次，重复返回 `duplicate:true`） |
| POST | `/api/messages/:messageId/admin-delete` | 管理员 / 群主删除违规消息；广播 `message_admin_deleted`，各端移除 |
| GET | `/api/push/key` | Web Push 公钥与是否启用 `{enabled,key}` |
| POST | `/api/push/subscribe` | 保存订阅 `{endpoint,p256dh,auth}` |
| DELETE | `/api/push/subscribe?endpoint=` | 删除订阅 |
| POST | `/api/plugins/upload` `/api/plugins/from-url` | 上传 / URL 安装 |
| PATCH | `/api/plugins/:id` `{enabled}` | 启用/禁用 |
| DELETE | `/api/plugins/:id` | 卸载 |
| GET | `/api/admin/stats` | 站长：概览统计（用户 / 会话 / 消息 / 插件 / 在线数 / 运行时长） |
| GET | `/api/admin/users?page=&kw=&role=&status=` | 站长：用户列表（关键词 / 角色 / 封禁状态筛选） |
| GET | `/api/admin/users/:id` | 站长：用户详情（含会话、消息、插件计数与在线状态） |
| POST | `/api/admin/users/:id/kick` | 站长：强制下线（不封禁） |
| POST | `/api/admin/users/:id/ban` `{days, reason}` | 封禁（days=0 永久），强制下线 |
| POST | `/api/admin/users/:id/unban` | 解封 |
| POST | `/api/admin/users/:id/reset-password` | 重置密码 |
| GET | `/api/admin/plugins?page=` | 站长：插件按 name 聚合（安装数/启用数/全局状态） |
| POST | `/api/admin/plugins/global-disable` `{name, disabled}` | 按插件名全局下架 / 恢复（影响所有用户） |
| POST | `/api/admin/plugins/purge` `{name, userId?}` | 按插件名强制卸载（物理删除；省略 userId 表示所有用户） |
| POST | `/api/admin/users/:id/role` `{role}` | 设 / 取消站长（至少保留一个站长） |
| POST | `/api/admin/announce` `{content}` | 全站公告：写入系统会话（`type=3`）并推送给所有用户 |
| GET | `/api/admin/audits?page=` | 站长操作审计（封禁 / 踢线 / 角色 / 插件 / 公告） |
| GET | `/api/admin/invites` | 站长：邀请码列表（新→旧，附创建者昵称） |
| POST | `/api/admin/invites` `{maxUses:1-1000, expiresDays:0-365, count:1-20}` | 批量生成邀请码（`expiresDays=0` 永久） |
| POST | `/api/admin/invites/:id/disable` `{disabled}` | 停用 / 启用（不删除，保留审计线索） |
| GET/PUT | `/api/admin/settings` | 系统设置（邮件通道 smtp/api/ses / Redis / 对象存储 / 站点 / 聊天规则 / 上传上限 / 登录安全 / 敏感词 / 存储配额）。密钥类只回 `hasXxx`、留空表示不修改；数值越界返回 400 而非静默收敛 |
| POST | `/api/admin/settings/smtp/test` `{to}` | 用当前通道（SES 借通知模板 / API / SMTP）发测试邮件；失败返回通道原始错误便于排查（不回显凭证），同时落服务端日志 |
| GET | `/api/admin/storage/stats` | 本地附件用量（文件数 / 字节 / 孤儿数） |
| POST | `/api/admin/storage/gc` `{dryRun}` | 清理未被消息 / 表情 / 群文件 / 头像引用的孤儿文件 |
| GET/POST | `/api/admin/backups` | 备份文件列表 / 立即备份（依赖 `mysqldump`） |
| GET | `/api/admin/update/status` | 在线更新状态快照（轮询） |
| GET | `/api/admin/update/check` | 检查最新版本（发行版 Release / 源码 origin/main） |
| POST | `/api/admin/update/start` | 触发更新（仅 systemd 部署；`WEB_UPDATE=false` 关闭） |
| GET | `/api/health` | 探活（免鉴权） |
| GET | `/api/version` | 当前构建版本 `{version, commit, buildTime}`（免鉴权） |
| GET | `/api/metrics` | Prometheus 指标（`METRICS_TOKEN` 非空时需 Bearer） |

约定：错误 `{error:"msg"}`；群管理按 `owner` / `admin` 角色校验；`/api/admin/*` 校验 `role=admin`。
`PATCH /api/me` 换绑邮箱必须核销新邮箱验证码，成功后才落库并置 `email_verified=true`；解绑（空串）不需要验证。
插件上传 / URL 安装命中"同一用户 + 同名插件"时执行**升级覆盖**（复用记录、保留启停、响应头 `X-Plugin-Updated: true`）；升级后权限 / `allowedHosts` 集合变化时另带 `X-Plugin-Perms-Changed: true`（前端强制重新确认，拒绝即停用），安装与升级均写入审计表（`plugin_install` / `plugin_update`）。

> **新增端点以 [后端需求规格 §3.2](后端需求规格.md) 与 `server/internal/router/router.go` 为准**：上表为早期核心视图，后续已补充 2FA / SSO / 扫码登录 / 登录会话（`/api/auth/*`、`/api/me/2fa/*`、`/api/me/sessions`）、`GET /api/client/version`、`GET /api/conversations/:id/read-cursors`（离线补齐已读游标）、通话（`/api/call/config`、`/api/call/quota`、`/api/call/usage` 与站长 `/api/admin/call/{stats,connections,drop,drop-conn}`、`/api/admin/users/:id/call-quota`、`/api/admin/disconnect-all`）、E2EE（`/api/e2ee/*` 七个接口）、Agent 管理与会话绑定/运行重放（`/api/agents/*`、`/api/conversations/:id/agents`、`/agent-runs`）、Agent 定时任务（`/api/agent-workflows*`）、站长死信 outbox（`GET /api/admin/outbox/failed`、`POST /api/admin/outbox/:id/replay`）等；RESTful 资源化端点与 deprecated 兼容端点见 [RESTful规范.md](../backend/RESTful规范.md)。

---

## 7. WebSocket 协议

连接：`GET /ws?token=<JWT>`，token 缺失时回退同源 `mc_auth` cookie（新方式，避免 token 进入访问日志；现有前端仍走 query）；握手校验登录态、`token_version`、封禁状态与维护模式；心跳 25s（服务端另有协议层 ping 兜底）。
握手额外校验 **Origin 白名单**（`FRONTEND_URL` 配置，防跨站 WebSocket 劫持；无 Origin 的非浏览器客户端放行但同样需要 token）。
**每一帧**在路由前统一复核封禁与 `token_version`（`Dispatch` → `checkConnState`），不通过则回 `error` 帧并断开；不再是“只在 chat 帧复核”。所有上行帧还会校验"该用户是否为对应会话成员"，非成员一律丢弃并回 `error` 帧。
`?token=` 仍会进入反向代理/应用访问日志，部署时应关闭或脱敏 `/ws` 的 access log；前端后续可迁移到不带 token 的 cookie 握手（要求同源部署）。详见 [安全与迁移指南.md](安全与迁移指南.md) §3。

### 上行
```ts
type ClientFrame =
  | { type:"chat"; convId:number; clientMsgId:string; content:string; msgType?:string /* 缺省 text；image/audio/sticker/video 的 content 必须是本站上传地址；chatcard 的 content 是快照 JSON（≤12000 字符） */;
      replyToId?:number; mentions?:number[]; forwarded?:boolean }
  | { type:"typing"; convId:number }
  | { type:"read"; convId:number; upToId:number }
  | { type:"delivered"; messageId:number } /* 单聊送达回执：接收方确认后回传发送者 */
  | { type:"recall"; messageId:number }
  | { type:"edit"; messageId:number; content:string } /* 仅本人、5 分钟内、未撤回的 text 消息 */
  | { type:"reaction"; messageId:number; emoji:string; action:"set"|"remove" }
  | { type:"call.invite"; callId:string; toUserId:number; mediaType:"audio"|"video" }
  | { type:"call.accept"|"call.reject"; callId:string }
  | { type:"call.offer"|"call.answer"; callId:string; sdp:string }
  | { type:"call.ice"; callId:string; candidate:string }
  | { type:"call.hangup"; callId:string }
  | { type:"call.usage"; callId:string; seconds:number } /* 通话中每 15s 上报已用秒数，挂断结算时去重 */
  | { type:"call.switch"; callId:string; mediaType:"audio"|"video" } /* 通话中语音 <-> 视频切换 */
  | { type:"call.video-state"; callId:string; video:boolean } /* 本端摄像头/屏幕共享是否开启 */
  | { type:"call.transport"; callId:string; protocol:"udp"|"tcp"|""; port:number;
      candidateType:"host"|"srflx"|"prflx"|"relay"|""; relayKind:"turn"|"sfu"|"none"|"" } /* 后台「通话管理」连接明细 */
  | { type:"call.diag"; callId:string; phase:"retry"|"final"; attempt:number; reason:string;
      hasRelay?:boolean; relayMs?:number; score?:number } /* SFU 连接失败重试进度 / 最终诊断（服务端仅转发给通话对端，不落库） */
  | { type:"call.group.join"; callId:string; convId:number; mediaType:"audio" } /* 发起或加入群聊语音通话（仅群会话，每会话一路，上限 32 人） */
  | { type:"call.group.leave"; callId:string }
  | { type:"call.group.offer"|"call.group.answer"; callId:string; toUserId:number; sdp:string }
  | { type:"call.group.cand"; callId:string; toUserId:number; candidate:string }
  | { type:"call.group.relay"; callId:string } /* 全员切中继并重建 mesh 连接 */
  | { type:"call.group.invite"; callId:string; toUserId:number } /* 邀请群成员加入当前群通话 */
  | { type:"ping" };
```

### 下行
```ts
type ServerFrame =
  | { type:"message"; id:number; convId:number;
      from:{id:number;nickname:string}; content:string;
      msgType:string; /* text | image | audio | sticker | video | chatcard | call | 插件自定义 */ clientMsgId?:string;
      replyToId?:number; replyTo?:ReplyBrief; mentions?:number[]; forwarded?:boolean; createdAt:string }
  | { type:"message_update"; id:number; convId:number; content:string; editedAt:string /* RFC3339，服务端时间 */ }
  | { type:"recall"; messageId:number; convId:number; recalledAt:string /* RFC3339，服务端时间 */ }
  | { type:"reaction"; messageId:number; convId:number; emoji:string; before?:string; userId:number; action:"set"|"remove" }
  | { type:"message_delivered"; messageId:number; convId:number; userId:number }
  | { type:"message_admin_deleted"; messageId:number; convId:number }
  | { type:"read"; convId:number; userId:number; upToId:number }
  | { type:"typing"; convId:number; userId:number }
  | { type:"presence"; userId:number; online:boolean }
  | { type:"user_change"; userId:number; nickname:string; avatar:string; avatarColor:string }
  | { type:"conv_change"; convId:number; meta?:boolean /* true=成员/群名/公告变化 */ }
  | { type:"kicked"; reason:string }
  | { type:"call.incoming"; callId:string; fromUserId:number; nickname:string; avatar?:string; mediaType:"audio"|"video" }
  | { type:"call.accepted"; callId:string; fromSid:string }
  | { type:"call.sfu"; callId:string; token:string } /* 视频通话的短期 SFU 房间令牌（绑定 callId，HMAC 签发） */
  | { type:"call.switched"; callId:string; mediaType:"audio"|"video"; by:number }
  | { type:"call.peer-state"; callId:string; video:boolean }
  | { type:"call.diag"; callId:string; fromUserId:number; phase:"retry"|"final"; attempt:number; reason:string;
      hasRelay?:boolean; relayMs?:number; score?:number } /* 对端 SFU 连接失败重试 / 诊断，最多重试 10 次（单次 10s 超时）后双方互换诊断判定责任方 */
  | { type:"call.rejected"|"call.busy"|"call.ended"; callId:string; reason?:string }
  | { type:"call.offer"|"call.answer"; callId:string; sdp:string }
  | { type:"call.ice"; callId:string; candidate:string }
  | { type:"call.group.state"; callId:string; convId:number; mediaType:"audio"|"video";
      members:Array<{userId:number; nickname:string; avatar?:string}> } /* 群通话全量成员快照 */
  | { type:"call.group.peer"; callId:string; convId:number; fromUserId:number;
      peerType:"offer"|"answer"|"cand"; sdp?:string; candidate?:string } /* 群通话成员间定向信令 */
  | { type:"call.group.relay"; callId:string }
  | { type:"call.group.ended"; callId:string; reason?:string }
  | { type:"call.group.invite"; callId:string; convId:number; convName:string;
      inviterId:number; inviterName:string; mediaType:"audio"|"video" } /* 被邀请加入群通话 */
  | { type:"notice"; level?:"info"|"warning"; message:string } /* 管理员留言提示 */
  | { type:"disconnected"; message?:string } /* 管理员断开全部连接，客户端提示后自动重连 */
  | { type:"server_restart"; message:string } /* 服务即将重启 */
  | { type:"pong" } | { type:"error"; reason:string; clientMsgId?:string };
```

**幂等**：上行 `chat` 带 `clientMsgId`，服务端按唯一索引去重；前端按消息 `id`（回显前按 `clientMsgId`）去重，重连不重复收发。

**实时通话（WebRTC 信令）**：服务端只中继 `call.*` / `call.group.*` 帧、下发 ICE / SFU 配置并按规则结算时长配额与写通话记录，不处理媒体流、不解码不落库。`call.invite` 向对方全部在线连接响铃；被叫 accept 幂等（多端只有第一台生效），**offer/answer/ICE 的目标设备由服务端按 `callId` 与发送方身份推导，客户端不传 `toSid`**（早期设计要求客户端带 `toSid`，但被叫无从得知主叫 sid，会导致 answer 全部被丢弃，已改为服务端推导）；任一方断线/被踢立即结束通话并向对端下发 `call.ended{reason:"disconnect"}`。通话状态仅存 Hub 内存（带 5 分钟 TTL 兜底、callId 去重、60s 未接超时），多实例间不共享忙线 / 群通话状态（与 presence 同属二期边界）。

- **媒体路径**：`GET /api/call/config` 下发 STUN / TURN / `sfuUrl` 与 `forceRelay` 状态（后台配置优先，环境变量兜底；TURN 凭据与 SFU 地址绝不放公开的 `/api/site`，该接口只给 `call:{enabled,configured}`）。视频通话配置了 SFU 地址时走 SFU（服务端接听 / 切换时签发绑定 `callId` 与用户的短期房间令牌 `call.sfu`，SFU 与主站共用 `JWT_SECRET` 签名）；语音默认走 P2P / TURN，强制中继拿不到 TURN 且配置了 SFU 时也走 SFU。SFU 连接失败由前端重试最多 10 次并通过 `call.diag` 互换诊断判定责任方。
- **语音 ↔ 视频切换与画质**：`call.switch` / `call.switched`、`call.video-state` / `call.peer-state` 驱动媒体切换；视频画质三档（360P 默认 / 720P / 1080P 仅管理员，按网络自动升降档，见前端技术方案 §4.1）。
- **群聊语音通话**：`call.group.join/leave/offer/answer/cand/relay/invite` 与 `call.group.state/peer/relay/ended/invite`；前端 mesh 两两建连，userId 较小方发起 offer；每会话同时一路、上限 32 人，仅 1 人 60 秒无人加入自动结束。
- **配额与记录**：月度配额存 `call_quota`（语音 `used_seconds`、视频 `video_used_seconds`，可按用户设置语音上限），发起 / 接听 / 加入 / 切换前校验；`call.usage` 每 15s 上报、挂断按已上报秒数去重结算；`POST /api/call/usage` 供断线前及时上报。已接听且时长 ≥1 秒的通话结束写入 `msgType=call` 记录消息（`{peerId, mediaType, seconds, callerName}`）。后台「通话管理」经 `call.transport` 上报的数据展示连接明细并可逐条 / 批量断开（`call.ended{reason:"admin"}` + `notice`）。
详见后端需求规格 §3.3.1 与 [语音视频通话服务器配置](../ops/语音视频通话服务器配置.md)。
**上行帧上限**：64 KB（`ws/serve.go` 的 `maxMsgSize`）。必须覆盖 `chat.maxMessageLength` 上限 5000 字符在 UTF-8 下的字节数（约 20 KB）加 JSON 开销；原 4 KB 会让管理员调大长度后的合法长消息被直接断连。

---

## 8. 插件系统（方案 A：描述式 UI）

### 8.1 运行时模型
- 每个插件 = 一个文件（≤1MB），代码由服务端下发，前端用 **`srcdoc` 注入到 sandbox iframe**（`sandbox="allow-scripts"`，不给 `allow-same-origin`），不依赖跨域加载。没有 `allow-same-origin` 时父页面无权操作 iframe 文档，`document.open/write` 会抛 `SecurityError`，因此不能用 blob URL + `document.write`。
- 插件**不接触 DOM、不接触主站 window**，只在沙箱内跑逻辑，通过 `postMessage` 与主站桥接层通信；iframe 是 opaque origin（`Origin: null`），拿不到主站 localStorage / cookie / JWT。
- **语言**：JavaScript / TypeScript 均可。上传 `.ts`（`?lang=ts`）或安装以 `.ts` 结尾的 URL 时，服务端用内嵌 **esbuild** 逐文件转译成 ES2020 JS 后入库；前端沙箱不承担编译，插件体积与首屏包体都不受影响。manifest 一律从**源码**解析，转译产物若丢失注释会补回。
- 开发指引见 [`插件开发.md`](插件开发.md)。

### 8.2 描述式 UI 协议
插件要展示界面时，向主站发**UI 描述 JSON**，主站只用白名单组件渲染：

```json
{
  "kind": "panel",
  "title": "天气",
  "body": [
    { "component": "text", "props": { "content": "杭州 晴 22℃" } },
    { "component": "button", "props": { "text": "刷新" }, "action": "refresh" }
  ]
}
```

**白名单组件（共 22 个）**：`text / image / button / input / select / textarea / checkbox / switch / segmented / card / list / divider / link / table / progress / badge / tabs / steps / empty / loading / upload / markdown`（`select` / 表单控件 / `tabs` / `steps` / `empty` / `loading` / `upload` 为 SDK v5 增补；`markdown` 由宿主侧安全解析器渲染）。
- 出现白名单外的组件、`javascript:` 链接、内联脚本等一律拒绝渲染。
- 自定义消息类型同理：`api.registerMessageRenderer("weather", payload => UI 描述)`，主站在消息气泡内渲染。

### 8.3 插件 SDK
| API | 作用 | 权限 |
|---|---|---|
| `api.on(event, fn)` | 监听 `message:new / message:recall / conv:open / presence / ui:action / message:action` | `message:read` |
| `api.send(convId, payload, msgType?)` | 发消息（可自定义类型） | `message:send` |
| `api.registerMessageRenderer(type, fn)` | 注册自定义消息类型的 UI 描述 | `message:render` |
| `api.addSidePanel(desc)` | 发侧边栏 UI 描述 | `ui:panel` |
| `api.registerMessageAction({id,label})` | 消息右键菜单项：点开后收到 `message:action`（只投递给注册者） | `ui:actions` |
| `api.me()` / `api.conv.current()` / `api.conv.members()` / `api.messages.recent(n)` | 只读上下文：本人身份、会话概览、成员、最近 n 条消息摘要 | `conv:read` |
| `api.nav.openConversation(id)` / `api.nav.jumpToMessage(id)` / `api.toast(text, kind?)` | 宿主侧动作：切会话、定位消息、轻提示 | `ui:host` |
| `api.storage.get/set/remove/keys` | 每插件独立命名空间存储 | `storage` |
| `api.request(url, opts)` | **客户端桥接执行**：主站按 `allowed_hosts` 白名单校验后用 fetch 转发，受浏览器 CORS 天然约束，服务端不出站 | `net` |
| `api.theme.apply(cssVars)` | 改主题 | `ui:theme` |
| `api.addPage/setPage/removePage` | 注册带描述式 UI 的完整插件页面（`/plugin/:pluginId/:pageId`） | `ui:page` |
| `api.data.get/set/remove/keys` | 用户级服务端数据（「用户+插件+key」，换设备不丢） | `data` |
| `api.ai.status` / `api.ai.chat` | 服务端统一 AI 代理（密钥只在服务端） | `ai` |
| `api.conv.createSingle/createGroup/rename/invite/leave/join/setPrefs/remove/clear` / `api.conv.files/addFile/removeFile/setAnnouncement/kick/setAdmin/mute/transfer/createInviteLink` | 会话写操作（SDK v5） | `conv:write` |
| `api.message.history` / `api.messages.search` / `api.draft.get/set` | 消息历史 / 全局搜索 / 草稿 | `conv:read`（搜索与草稿为 `ui:host`） |
| `api.message.delete/recall/edit/react/favorite/report` | 消息写动作 | `message:send` |
| `api.users.blockStatus/block/unblock` | 拉黑关系查询与变更 | `ui:host` |
| `api.file.upload` | 宿主读文件（≤1MB）并上传，插件拿不到 DOM File | `file:upload` |

**权限全集**（后端 `server/internal/plugin/manifest.go` 的 `ValidPermissions` 为安装校验真源，前端 `web/src/composables/plugin/permissions.ts` 为调用映射真源，二者必须同步）：`message:read` / `message:send` / `message:render` / `ui:panel` / `storage` / `net` / `ui:theme` / `conv:read` / `conv:write` / `ui:actions` / `ui:host` / `ui:page` / `data` / `ai` / `file:upload`。

**两套插件事件总线（勿混用）**：用户插件（浏览器沙箱）经 `usePluginHost` 派发 `message:new` / `message:recall` / `presence` / `ui:action` / `message:action` / `conv:open`，payload 是浏览器侧 WS 帧（`from` 为 `{id, nickname}` 对象）；服务端插件（WASM / webhook）只有 `message:new`，由 `ws/dispatch.go` 发出，`from` 是数字 uid（`msg.SenderID`），且 manifest 订阅类型被硬限制为 `message:new`。同名不同形状，跨端复用的插件不得假设同一 payload 结构。`presence` 只在用户插件侧存在；`conv_change` 是客户端 WS 帧，不是插件事件。

**描述式 UI 白名单**（SDK v5 增补，与上表同一集合共 22 个）：`text / image / button / input / select / textarea / checkbox / switch / segmented / card / list / divider / link / table / progress / badge / tabs / steps / empty / loading / upload / markdown`。`markdown` 只接受纯文本原文（≤20000 字符），由宿主用安全子集解析器渲染（禁 `v-html`、链接仅 http(s)）。

### 8.4 安全
- 沙箱 `iframe.srcdoc` 注入引导脚本；CSP 为 `default-src 'none'`，仅 `script-src/style-src 'unsafe-inline'`、`img-src data:`，`connect-src` 收敛到 manifest 的 `allowedHosts`（未声明即 `'none'`），并禁用 `base-uri/form-action/frame-src/object-src/worker-src`。`</script` 与 `<script` 在注入前转义，防止提前闭合引导脚本。
- 桥接层按 manifest 权限 + `allowed_hosts` 双重白名单放行；插件**拿不到 JWT**、读不到主站存储、碰不到别的插件。
- **事件按权限过滤**：`message:new` / `message:recall` / `presence` 只投递给声明 `message:read` 的插件；`ui:actions` 的回调在插件没有 `message:read` 时只给消息元信息，不给正文。
- **裸 `fetch` 已失效**：opaque origin + CSP `connect-src` 使插件无法自己发请求，必须改用 `mc.request`（仓库 SDK 对象名 `api.request`）。它仍受 `allowed_hosts` 与目标站点 CORS 双重约束。
- 安装时弹权限清单，确认才装；站长在后台按插件名全局下架（`plugins.global_disabled=1`，所有用户立即停用）。
- **升级**：同一用户再次安装同名插件即版本升级——复用记录（id 不变）、保留启停与下架状态、更新代码与权限声明；已启用的插件在前端确认后立即重载新代码。
- 插件网络请求全部经主站桥接层在浏览器侧执行（§8.3），服务端不出站、无插件侧 SSRF 面；SSRF 防护仅用于 URL 安装。
- **URL 安装防 SSRF**：服务端拉取前解析域名 IP，拒绝私有/保留/回环地址与非 http(s) 协议，限制响应大小与超时。

---

## 9. 后端核心：发消息链路、性能与扩展

### 9.1 发消息链路
1. 校验：会话成员、封禁状态、限流。成员行与会话属性（是否系统会话 / 全员禁言 / 是否单聊）由**一次 `conversation_members JOIN conversations` 取回**（`MemberWithConversation`），不再拆成 `MemberOf` + `ByID` 两次点查；chat / edit / delivered 三条上行链路共用同一个 `memberForFrame`。`client_msg_id` 的幂等由唯一索引兜底：正常新消息直接进入写事务，只有命中唯一键冲突（并发重发 / 断线重试）时才回查并回放原消息，避免每条正常消息先做一次无效 SELECT。
2. 同一事务写 `messages`（拿 id）、批量 upsert 成员的 `user_conversations`（last_message；非发送者 `unread_count+1`）与一条 `message_outbox` 事件。
3. 后台 outbox worker 消费事件：fan-out `message` 帧；未读接收者额外推 `conv_change`；离线成员发 Web Push；触发 `message:new` 插件事件。
4. 打开会话上报 read 时：清 `unread_count`、写 `last_read_message_id`，并向其他在线成员推 `read` 帧。

> 可靠分发：`message_outbox` 与消息同事务提交，进程崩溃不会丢广播；worker 用 `SKIP LOCKED` 领取、失败指数退避重试、处理中租约 2 分钟可重新领取；租约过期回收同样计一次失败尝试（`attempts+1`，达到上限转 `failed` 死信），避免 worker 领完即崩溃时 attempts 永不增长、毒消息无法进死信。事务提交后会非阻塞唤醒 worker（2s 轮询只作兜底），接收端不再固定等一个轮询周期。投递语义为**至少一次**，前端按 message id / clientMsgId 去重。收件箱的 last_message 与未读累加在同一条 `ON DUPLICATE KEY UPDATE` 里完成，避免一条群消息对同一批 `user_conversations` 行加两轮锁。

> 撤回：仅发送者本人、`chat.recallMinutes` 时限内（默认 2 分钟，0=关闭）；若接收方尚未读（其 `last_read_message_id < 撤回消息 id`），对应 `unread_count` 同步 -1。

### 9.2 性能
- Hub 按 **userID** 分 64 片锁（`shards[uid%64]`），广播只锁目标分片；每用户多端（`userID->[]*Client`），下线引用计数。按用户分片能让同一用户的多端落在同一片、每次投递只锁一片；按会话分片则一次 fan-out 需要锁住成员所在的多个分片。
- **查询不物化无关行**：会话列表只取「成员数（一条 `GROUP BY`）+ 单聊对方」，不再把用户所有会话的全部成员行 JOIN `users` 拉回来（20 个满员群从约 4000 行降到几十行）；群搜索同理，一次 `GROUP BY` 取代「命中 N 个群查 N 次 COUNT」。
- **每张图只存一份**：前端上传前已压到最大边 1600 / webp q0.82，服务端不再派生缩略图。早期为省气泡流量生成过 ≤480px 的 `_t.jpg`，实测收益与代价不成比例（76 KB 的图派生出的缩略图仍有 50 KB，只省 26 KB 却多存一个对象、多一次写入），因此统一只留主图，气泡 / 灯箱 / 保存 / 下载同源。存量 `_t.jpg` 由孤儿清理回收。
- **消息搜索走 FULLTEXT**：`messages.content` 建 ngram 全文索引（迁移 `0022`；AutoMigrate 不建全文索引，启动时 `EnsureMessageFulltext` 按 information_schema 幂等补建）。≥2 字符关键词用 `MATCH...AGAINST` 短语模式近似 LIKE 的子串语义（引号内的短语保证连续性），单字符（ngram 最小 token 为 2）与索引异常回退 LIKE。
- **只问布尔就别 COUNT**：`/api/site` 每 30 秒被每个在线客户端轮询，判断「是否已有账号」用 `SELECT 1 ... LIMIT 1`，避免 InnoDB 遍历最小索引全量条目。
- **配置解析结果缓存**：`Ops()` 在每个请求至少被调用两次（维护中间件 + handler），解析结果用 `atomic.Pointer` 缓存，`Save/Invalidate` 时置空；否则每次都要深拷贝配置 map 并解析 ~20 个键。
- **鉴权不拉大字段**：REST Auth 走 `ByIDNoAvatar()`（省略 256KB 的 avatar MEDIUMTEXT，但保留 password_hash / 2FA 列以支持 `Save(me)` 与密码再认证），需要显示头像的 `GET /me`、`UpdateMe` 单独取完整行；`/uploads` 媒体鉴权与 WS 状态复核用更小的 `ByIDBasic()`。
- **短 TTL 缓存与即时失效**：会话成员列表（30s，`ws/membercache.go`）与 presence / user_change 受众集合（20s，`ws/presence.go`）走短 TTL，REST 侧成员增减 / 好友增删经 `InvalidateMembers` / `InvalidateRelated` 即时失效，TTL 只兜未接线的直改库路径；两者都随 `Hub.Run` 每 5 分钟清扫过期条目，避免长运行站点内存单调增长。
- **连接复核对同会话合并**：`checkConnState` 的复核结果按 `uid + sid + token_version` 在 Hub 级缓存 5 秒，并用同键 singleflight 合并缓存过期瞬间的并发 miss。同账号 8 个标签页此前每轮各自查询一次用户 + 会话 JOIN，现在最多共享一次；`checkedAt` 记录真实查库时刻，缓存命中不会把失效窗口续成近 10 秒。按 1 万连接、8 连接/账号的上限模型，复核查询约 2000 QPS → 250 QPS（-87.5%）。缓存随 45 秒连接巡检清扫过期键。
- **发消息只取一次成员列表**：单聊拉黑检查与后续 @ 校验、收件箱扇出共用 `MemberUserIDsCached` 返回的成员 id；单聊对端直接在内存中找，不再为拉黑额外查一次 `OtherMemberID`。叠加「成员 + 会话属性一次 JOIN」，成功发送一条单聊消息比最初的实现少 3 次数据库往返，群聊少 2 次；`delivered`（逐消息逐读者触发）从 2 次点查降为 1 次。
- **鉴权不反射**：`middleware.ParseToken` 对规范 HS256 头的 token 走自建快路径（头部段逐字节比对 → base64 解码 → `hmac.Equal` 常数时间比较 → 一次结构化 JSON 解码），头部非规范形态才回退 `golang-jwt` 通用解析器。`/uploads` 媒体鉴权与 REST Auth 是每请求路径，实测单次 8.2µs / 2824B / 59 allocs → 4.0µs / 1600B / 17 allocs（≈2.1x）；同时只接受 HS256，排除了 `alg` 混淆的发挥空间。
- **限流键表无锁读**：`LimiterStore` 改用 `sync.Map` + 条目内原子时间戳，读路径（命中已有桶）完全不取全局锁，只有「首次建桶」与「有界淘汰」走 `insertMu`。此前所有限流点共用一把 `sync.Mutex`，键表越大、并发越高越慢；实测 256 个 key 并发：1 核 101 → 115ns（略差），8 核 190 → 29ns 且随核数继续下降（≈6.5x）。
- **索引补齐**：`messages(sender_id)`（后台按发送者统计，迁移 `0021`）、`messages(conversation_id)`（游标分页，InnoDB 二级索引叶子含主键即等效 `(conversation_id, id)`）、`(conversation_id, client_msg_id)` 唯一（幂等）、`friends (friend_id, status)`（好友反查 / presence，迁移 `0031`）。
- **消息 outbox 与 fan-out 解耦**：发送者 readPump 只负责校验与事务落库，不再同步遍历成员广播；worker 顺序消费同一会话事件，避免大群 fan-out 阻塞后续帧。
- 每连接 send channel（256）+ 写超时，慢消费者踢出；读/写 pump 分离。
- **群成员上限 200**（控制 fan-out 写放大与单分片热点）；超大群二期走"拉模型"（不做写扩散）。
- 历史游标分页（`beforeId`），禁 OFFSET 深分页。
- 压缩：REST 用 `gin-contrib/gzip`（排除 `/ws`、响应 <1KB 不压缩）；WS 开 `permessage-deflate`（`upgraderFor` 的 `EnableCompression`，连接数压顶时可关）；前端构建产 gzip/brotli。

### 9.3 限流与账号保护
- 登录/注册/找回：每 IP 10 次/分钟。
- 发消息：每用户 20 条/分钟。
- 插件上传/URL 安装：每用户 5 次/分钟。
- 媒体上传（图片 / 语音 / 表情 / 视频 / 群文件）：每用户 10 次/分钟（防止被当图床刷）。
- **登录失败锁定**（`login_attempts` 表，后台可配阈值与时长，0 = 关闭）：按账号累计失败次数，
  达到阈值临时锁定（429 + 剩余分钟数），锁定期过自动清理。按 username 而非 uid 计——
  用户不存在时也计数，堵住「用户名不存在」绕过路径；凭据正确即清零；
  **计数失败只记日志不返回 500**，否则等于给攻击者一个让登录接口瘫痪的手段。与 IP 限流互补。

### 9.4 文件存储（本地 ↔ 对象存储）

消息里的图片 / 语音 / 视频只存 **URL**，具体落在哪由 `service.Storage` 接口决定——换存储实现时数据不用动。视频落盘扩展名由容器嗅探决定（mp4 / webm / mov / m4v），对象存储的 `Content-Type` 按 kind + 扩展名给出（`.webm` 需要区分 `audio/webm` 与 `video/webm`，否则视频会被当音频处理）。上传是**流式**的（`FileStreamSaver`）：multipart 分段边读边写临时文件，本地原子改名、S3 以已知长度上传——文件不整块进内存；本地配额检查走 60s TTL 缓存 + 成功后增量累加。

| 实现 | 触发条件 | URL 形态 | 静态服务 |
|---|---|---|---|
| `LocalStorage` | 后台未配 `storage.endpoint` + `storage.bucket` | `/uploads/2026/11/<128bit>.png` | 后端 `GET /uploads/**`（登录态 + `private, max-age=3600` + 禁止目录列举） |
| `S3Storage` | 后台配了上述两项（MinIO / AWS S3 / OSS / COS，minio-go） | `<publicBase>/2026/11/<128bit>.png` | 由对象存储 / CDN 提供 |

**关键约束**：

1. **类型按文件头判定，不信扩展名**。`http.DetectContentType` 读 magic bytes；webm/m4a 这类返回 `application/octet-stream` 的容器再按特征二次识别。把 HTML 改名成 `.png` 会被拒（否则配合浏览器 MIME 嗅探可变成存储型 XSS）。
2. **文件名 128 位随机**，不可枚举；目录按 `年/月` 分片，避免单目录文件过多。
3. **WS 落库前校验 URL 归属**：`image` / `audio` 的 content 必须是 `Storage.Owns()` 认得的地址，防止用户塞 `https://evil.com/x.png`（消息看起来正常，但接收方会去加载外部资源 → 泄露 IP、可被打点统计）。
4. **S3 配置不完整时回退本地；配置完整后不会静默回退**：bucket 已填但 endpoint / 密钥缺失时用本地，避免上传整体不可用；完整配置下初始化或上传失败直接报错，否则会出现「以为在云端、重装机器全丢」的数据分裂。
5. **切换存储不迁移历史文件**：老消息里的 `/uploads/...` 仍由本地静态服务提供（本地实现保留），新消息走新存储。
6. **S3 模式下 `/uploads` 鉴权不生效**：新文件是 `publicBase` 绝对 URL，访问控制由桶策略/CDN 负责；本地静态服务只覆盖历史文件。附件 GC 也只扫描本地 `DATA_DIR/uploads`，S3 孤儿对象需另配生命周期规则。

### 9.5 扩展边界（明确不模糊）
- **本期只支持单实例**：在线状态、Hub 路由与消息 outbox 消费都在本进程内存；多副本会让连在其他实例上的用户收不到消息，不做水平扩展。
- 二期上多实例需：Go 无状态化 + Redis（在线状态、连接路由、跨实例 pub/sub），届时 Hub 需重写，不作为本期内容。

### 9.6 运营开关（`store.Ops`，全部即时生效）

后台「系统设置」里的可运营参数与 Redis / 存储这类「改了要重启」的基础设施配置是两类（邮件通道 smtp/api/ses 保存即热生效，归入前者）：
前者读 `store.SettingStore.Ops()`——带默认值与范围收敛的类型化读取，`Save` 失效缓存后下一次请求即拿到新值。

| 分组 | 配置项 | 接线点 |
|---|---|---|
| 站点 | `site.name` | 浏览器标题、登录页品牌名（`GET /api/site` 下发） |
| 站点 | `site.allowRegister` | 注册接口 403 + 登录页隐藏注册入口 |
| 站点 | `site.maintenanceMode` / `maintenanceMessage` | 见下 |
| 站点 | `site.requireInviteCode` | 注册必须携带有效邀请码（原子核销，失败退还） |
| 聊天 | `chat.maxMessageLength`（100–5000） | WS 长度校验 + 前端输入框 maxlength / 字数计数 |
| 聊天 | `chat.recallMinutes`（0–60，**0 = 关闭撤回**） | WS 撤回校验 + 前端右键菜单 |
| 聊天 | `chat.maxGroupMembers`（2–2000） | 入群事务校验（并发也卡得住） |
| 上传 | `upload.maxImageMB / maxAudioMB / maxFileMB / maxVideoMB`（1–32 / 1–32 / 1–200 / 1–100） | 上传 handler 用 `MaxBytesReader` 按当前值卡住；`storage.Save` 增加 `maxBytes` 参数（体积是调用方策略，不焊死在存储层） |
| 安全 | `security.loginMaxAttempts`（0 或 2–20）/ `loginLockMinutes`（1–1440） | 登录失败锁定（见 §9.3） |

**维护模式**（`middleware.Maintenance`）：

- 挂在 `authed` 路由组（Auth 之后，能读到角色）与 `register / forgot / reset` 上；管理员放行，其余 **503 + `{maintenance:true, message}`**。
- 白名单不挂中间件：`/api/site`（前端要拿维护文案）、`/api/health`、`/api/version`、**`/api/auth/login`（必须留给管理员登录）**。
- `ws.Serve` 增加 settings 参数：维护中非管理员握手直接 503——REST 被挡但已有连接还能收发就等于没挡。
- 前端：`stores/site.ts` 每 30 秒刷新配置，App 层按「维护中 && 非管理员 && 不在 /login」渲染 `MaintenanceView`；维护页上有「管理员登录」入口形成闭环。
- 管理员仍可访问 `/api/admin/*`（该组不走 `authed` 中间件链），所以能进后台把维护关掉。

**默认值即改造前行为**：`OpsFrom()` 对缺失 / 脏值回落默认，不会因为库里存了个错值把功能卡死；
后台保存时显式校验范围（越界 400），不做静默收敛——站长填 50000 被悄悄改成 5000 会以为没保存成功。

---

## 10. 部署

- 前端 `npm run build` → 静态文件由 Nginx 托管；Nginx 反代 `/api` 到 `:8080`，`/ws` 加 `Upgrade`/`Connection` 头（示例：`deploy/nginx.conf.example` 裸机版 / `deploy/nginx.compose.conf` 容器版）。
- **HTTP/2 / HTTP/3**：TLS 在 nginx 终止，浏览器侧支持 HTTP/2（`http2 on`）与 HTTP/3（`listen 443 quic` + `Alt-Svc: h3`）；回源与 `/ws` 固定 HTTP/1.1（WebSocket 不跑在 h2/h3 上）。QUIC 需要 nginx ≥ 1.26、TLS 1.3 与 UDP 443，见运维手册 §3.4。
- 本地一键环境：`docker-compose.yml`（MySQL 8 + 后端，首次启动 `MIGRATE=true` 自动建表）。
- 生产用 `migrations/` 版本化 SQL 建表，不用 AutoMigrate。
- 生产必须设置 `JWT_SECRET`（release 模式缺省拒绝启动）与 `FRONTEND_URL`（WS Origin 白名单 + 找回密码链接）。
- **安装（发行版模式，推荐）**：`scripts/package-release.sh` 在构建机打 tag 后产出预编译包（ldflags 注入版本号，含后端二进制 + 前端 dist + 迁移 SQL），上传为 GitHub Release 附件；服务器上 `scripts/install.sh` 一键下载部署（架构/发行版自动识别，sha256 校验），**无需 Go / Node / git，服务器不编译任何东西**（细节见运维手册 §3.1）。
- **升级**：三种等价途径——① 仓库源码部署用 `scripts/update.sh`（蓝绿双实例热更新）；② 发行包内 `scripts/update.sh`（下载新 Release 替换后优雅重启）；③ 站长后台「在线更新」页签（`server/internal/service/updater.go`：按更新通道查 GitHub Release——稳定版 `/releases/latest`、尝鲜版取预发行版列表最高版本——与 `/api/version` 比对 → 下载校验 → 原子替换 → systemd 重启；源码在线编译方式已下线）。安全边界：仅站长可触发（Admin 中间件 + 审计）、URL 与命令全部固定（版本号来自 Release 服务端，不接收用户输入）、`WEB_UPDATE=false` 可整体关闭。此接口本质是"管理员账号可触发代码更新"，账号泄露等同服务器可控——早期设计为避免此风险不提供应用内升级，后按用户要求提供，风险面以上述边界收敛。
- **自动更新**（`server/internal/service/autoupdate.go`）：systemd 托管部署下由 `AUTO_UPDATE` 控制（**默认关闭** `false`），每 `AUTO_UPDATE_INTERVAL`（默认 30 分钟）按后台选择的更新通道查一次 GitHub Release（稳定版查 `/releases/latest`；尝鲜版查预发行版列表），发现新版本复用 `Updater.Start()` 的同一条链路（下载 → 校验 → 替换 → 重启），每次触发写 `auto_update` 审计。站长也可在后台「在线更新」页签凭当前登录密码启停（`PUT/DELETE /api/admin/update/auto`，偏好持久化在 `DATA_DIR/logs/update-auto`；更新通道持久化在 `DATA_DIR/logs/update-channel`），重启后仍生效；Docker / 无 systemd 的裸机不自动更新；`WEB_UPDATE=false` 一并关闭。状态随 `/api/admin/update/status` 的 `auto` 字段返回。
- 配置（DB DSN、JWT_SECRET、SMTP）走环境变量，不进仓库。

## 11. 本地运行
```bash
# 后端（任选其一）
docker compose up -d --build        # 一键：MySQL 8 + 后端 :8080
# 或手动：cd server && cp .env.example .env && go run ./cmd/server

# 前端
cd web && npm install && npm run dev  # :5173，代理 /api 与 /ws 到 :8080
```
首个注册账号自动成为站长（`/admin`：用户封禁 / 重置密码 / 插件全局下架）。

## 12. 交付与 Git 约定
- 远端：GitHub `https://github.com/modern-day-team/modern-chat-new.git`，分支 `main`。
- `main` 为受保护分支：从最新 `main` 建短生命周期分支，完成后自动 commit → push 分支 → 创建 PR 到 `main`，CI 全绿且用户审查后合并；不直接 push `main`，AI 不自行合并。
- **文档与代码同步更新**：用户不会去看提交记录，文档是了解功能变更的唯一窗口。每次提交涉及内容更新（新功能、行为变更、入口位置调整、配置项增删、部署方式变化等）时，必须在**同一次提交内**把变更写进对应文档，不得拖延或事后补写：
  - 功能/架构/协议变化 → `docs/architecture/设计文档.md`（必要时同步 §13 实施记录）
  - 接口字段/校验/错误码变化 → `docs/backend/后端需求规格.md`（先改文档再改代码）
  - 前端结构/交互/信息架构变化 → `docs/frontend/前端技术方案.md`
  - 环境变量/部署/运维变化 → `docs/ops/运维手册.md`
  - 用户可见的功能增量 → `CHANGELOG.md`（[未发布] 段）
- `.gitignore` 已忽略 `node_modules/`、`dist/`、`.env`、编译产物、日志。
- 完整规则见 [Git开发与提交规范.md](Git开发与提交规范.md)：分支与提交信息、自检清单、禁止事项、组件协同与 AI 协作约定。

## 13. 评审结论与实施记录

### 13.1 v3 评审补齐（2026-10-24）
群搜索/退群/删好友接口（§6）、`client_msg_id` 唯一键范围（§5）、入群初始化（§5）、撤回未读回退（§9）、插件全局下架字段（§5/§8）、`api.request` 客户端桥接执行（§8）、单聊并发竞态接受（§5）、WS 帧成员校验（§7）。

### 13.2 实施完成（2026-10-24）
- **前端 `web/`**：认证（登录/注册/找回）、聊天四栏（图标栏 / 分组筛选栏 / 会话与联系人列表 / 聊天区 + 详情面板）、连续消息分组与已读/撤回收敛、添加好友弹窗（用户名/昵称搜索、就地同意）、群管理、插件沙箱宿主 + 描述式渲染器、插件管理抽屉、站长后台（用户 + 插件）、响应式（平板收详情 / 手机单面板）、设计规范打磨（对比度、tabular 数字、焦点可达性）。
- **后端 `server/`**：§6 全部接口、§7 WS 协议（64 分片 Hub / 读写 pump / presence / kicked）、插件（manifest 校验 / SSRF / 升级覆盖 / 全局下架）、站长后台、限流三档、结构化日志、优雅停机、`migrations/0001…0032`。
- **测试**：`go build` / `go vet` / `gofmt` / 单元测试 / 集成测试（真实 MySQL 全链路：认证→好友→单聊→WS 收发→幂等→已读→撤回→未读→群聊→封禁踢线→插件安装/升级/SSRF/下架）全绿；前端 `vue-tsc` / `oxlint+eslint` / `vite build` 全绿。
- **安全补强**（代码审查后）：WS Origin 白名单、`JWT_SECRET` 生产强制、找回链接配置化 + 恒定耗时、证书类文件 gitignore。
- **交付配套**：`docker-compose.yml`、`server/Dockerfile`、Nginx 双版配置、示例插件、`scripts/install.sh` / `package-release.sh` / `update.sh` / `uninstall.sh`、`/api/version` 版本核对。

### 13.3 与初版设计的偏差（实现时调整并已回写本文档）
- 发消息链路与 presence 的实现落在 `internal/ws`（与 Hub 强耦合，避免 ws ↔ service 循环依赖）；`internal/service` 承载 mailer / storage / push / backup / updater。
- 新增 `internal/version`（构建版本注入）、admin 插件聚合接口、插件同名升级语义、`/api/health` 与 `/api/version`。
- 规格文档 `后端需求规格.md` 中 `before_id` / `new_password` 统一为 camelCase（`beforeId` / `newPassword`），与前端一致。
- Hub 分片按 **userID** 而非本文 §9.2 写的 `conversation_id`（`shards[uid%64]`）：广播本质是「按用户投递」，按用户分片能让同一用户的多端落在同一片、每次投递只锁一片；若按会话分片，一次 fan-out 需要锁住成员所在的多个分片。锁粒度与热点行为一致，仅分片键不同。
- REST gzip 的最小压缩阈值设为 1KB（`gzip.WithMinLength`）：小于该长度的响应加上 gzip 头与熵不足，压缩后反而更大。

### 13.4 文档补齐与缺陷修复（2026-11-06）
- **文档补齐**：按当前代码回写 §1.3 功能范围、§4 目录结构、§5 数据表（新增删除 / 收藏 / 表情回应 / 拉黑 / 举报 / 邀请链接 / Push 订阅）、§6 全部 REST 路由、§7 完整 WS 帧；`docs/backend/后端需求规格.md`、`docs/frontend/前端技术方案.md`、`docs/ops/运维手册.md`、`web/README.md`、`server/README.md` 同步更新。
- **修复：WS 上行 4 KB 限制**：`chat.maxMessageLength` 可配到 5000 字符（UTF-8 下可超 4 KB），原 `maxMsgSize=4096` 会把合法长消息直接断连且用户收不到 `error`；改为 64 KB。
- **修复：`user_change` 帧前端未处理**：服务端一直广播昵称/头像变更，前端 `ServerFrame` 缺少该类型且没有分支，导致文档承诺的实时同步实际要刷新页面；现补充类型与处理（会话 peer、成员缓存、好友/申请、本人多端）。
- **修复：自己发出的消息不更新会话列表**：发送者本端收不到「纯新消息」的 `conv_change`，消息回显分支没有写 `lastMessage*`，列表预览 / 时间 / 排序会一直停在旧消息；同时去掉「发送即记已读水位」的错误优化，避免转发到有未读的会话后服务端未读数永远清不掉。
- **修复：新成员加入群后列表显示「暂无消息」**：`initInboxes` 只插入空收件箱行，没有按设计（§5）同步当前最新消息；主动加入 / 被邀请 / 注册自动进公共群时统一改为写入最新预览与时间，并把 `last_read` 推到最新，不追溯加入前的历史未读。
- **修复：`FRONTEND_URL` 解析为空导致找回密码 panic**：`FRONTEND_URL=","` 或全空白项时 `FrontendURLs` 为空，`Forgot` 取 `[0]` 越界；现在 `config.Load` 直接返回错误并提示至少配置一个来源。

### 13.5 多端接入（2026-11-23）
- **定位**：`Modernchat-new` 是项目组核心项目；`Modernchat-desktop`（Tauri 2）、`Modernchat-mobile`（Kuikly/KMP）、SSO、Hub 均可独立运行，但都是本项目的组件。新增 `docs/ops/客户端接入指南.md` 作为跨端接入总入口。
- **CORS**：新增 `middleware/cors.go`，按 `FRONTEND_URL` 白名单精确回显 `Access-Control-Allow-Origin`（不回 `*`，因带凭据），预检 `OPTIONS` 直接 204；装在限流之前，避免预检被认证接口的 10/min 误伤。与 WS Origin 白名单共用同一配置。
- **登录会话**：JWT claims 增加 `sid`（128 位随机）；`user_sessions` 表（迁移 0033）只存 sid 不存 token。会话行由 `Auth` / WS 握手**首次见到时 lazy 落库**，因此密码 / 2FA / 扫码 / SSO / 迁移 7 处签发点无需改动；扫码登录的客户端归属也由桌面端首次请求自动带对。老 token 无 sid 时跳过会话校验（兼容存量登录态）。
- **单设备下线**：`GET /api/me/sessions` 列出各端会话，`DELETE /api/me/sessions/:id` 撤销该 sid 并踢对应 WS（`Hub.KickSession`），不影响其他设备；设置页账号卡片新增会话列表（L3，低频、仅本人）。
- **客户端标识与版本协商**：`X-Client-Platform` / `X-Client-Type` / `X-Client-Version`（WS 为 query 参数）入库到会话；`GET /api/client/version` 按 `MIN_CLIENT_VERSION` 提示升级，不阻断旧端。
- **契约同步**：`docs/backend/后端需求规格.md` §3.2/§3.3/§6/§9、`web/src/types/proto.ts`、设置页中英文案同提交更新。
- **安全加固（同批）**：启用会话表后 REST / WS / `/uploads` 三处统一校验 `sid`——无 sid 的存量老 JWT 一律 401（否则单设备撤销只改 `revoked_at`、不改 `tv`，老 token 7 天内可绕过）；`UploadAuth` 补 `ActiveBySID` 校验，被踢设备凭 cookie 也无法读附件。升级后需重新登录一次。
- **高内聚低耦合治理（2026-11-23）**：CORS 与 WS Origin 原各写一套归一化/白名单，现统一为 `middleware.NormalizeOrigin` / `OriginAllowed`（同一安全边界单一实现）；前端 store 裸 `fetch('/api/auth/logout')` 收敛到 `core/network/http.ts` 的 `keepalivePost` 专用出口（插件代理的 `credentials:'omit'` 与图片 blob 下载为有意设计，保留裸 fetch 并注明）。存量 handler 直连 store 的重构列为后续分项，不在本批改动。

### 13.6 业务规则归位内核（2026-11-23）
第一批按「消费方定义窄接口 + 组合根单点装配 + stub 单测」范式收敛三个子系统，handler 只做参数解析与状态码映射：
- **会话管理**：新增 `service/session.go`（`sessionRepo` 窄接口），把列表的「当前设备」标记、单设备撤销的「查 sid → 原子撤销 → 返回 sid 供踢线」合为内核操作；`api/auth/session.go` 删除 `store` 直连，改依赖 `SessionManager` 窄接口 + **显式注入** `Notifier`（原来 `_ Notifier` 丢弃参数、从 gin context 用 `notifyFor(c)` 旁路取，类型不符还会 panic）——与 `user.go` 的 `SetSessions` 旁路一并治理。
- **邀请码**：新增 `service/invite.go`，范围校验、有效期计算、12 字节 CSPRNG 生成与批量创建归内核；`api/admin/invite.go` 只映射哨兵错误到 400/404。
- **退出所有设备**：`SessionService.RevokeAll` 承担会话全量撤销，`UserHandler` 不再直连 `SessionStore`。
- **验证**：新增 `service/session_test.go`（当前标记 + 撤销三分支），`go build` / `go test ./internal/...` 全绿；REST 响应形状与状态码不变。剩余直连 store 的大户（`conversation.go` ~80 处、`auth.go` ~41、`admin.go` ~28）依赖面广，按后续分项逐步收敛。

### 13.7 架构解耦与水平扩展准备（2026-11-25）
本批在「组件可独立运行、联合时走标准契约」前提下做四项收敛，全部有单测与构建验证，REST 响应形状与状态码不变：

- **REST 限流统一到共享配额**：此前 `router.go` 六个限流点（迁移 / 扫码轮询 / 公开插件 / 换邮箱码 / 上传 / AI）硬编码内存令牌桶，多实例下配额被实例数放大；`main.go` 构造的 Redis 限流器只喂给 WS 与认证。现新增 `middleware.LimiterFactory`（按用途名隔离键前缀），main 在 Redis 可用时注入共享配额工厂、否则回退内存；插件宿主发消息改用同一 `MsgLimiter`，使 WS 主链路与服务端插件共用 `u<uid>` 配额，堵住插件绕过限流的群发通道。不同用途即使限流同一 IP/UID 也不再互相挤占（如登录失败多次不再连带拖垮同 IP 的迁移接口）。
- **跨实例踢线广播**：新增 `internal/cluster`（中立事件类型 + Redis Pub/Sub 实现），`ws` 以消费方窄接口 `EventBroadcaster`/`EventSubscriber` 接入，`main` 为唯一装配点。`KickUser`/`KickSession` 踢本实例连接后广播事件，其它实例只踢自己的匹配连接、不二次广播（靠随机 `nodeID` 过滤回声）；Redis 不可用时广播失败只告警，退化为纯单实例，远端仍由 5s 连接级复核兜底；订阅侧首次建连失败只告警不放弃，由总线内部指数退避（200ms～30s）自动重连。此前封禁/单设备下线只断本进程连接，多实例部署下其它实例的用户要等最长 5s 才被复核断开，现已即时生效。
- **业务规则归位内核（第二批）**：新增 `service/favorite.go`（`favoriteRepo` 窄接口），消息存在校验、收藏/取消收藏、列表空数组兜底与 limit 归一化归内核；`ConversationHandler` 收藏方法改依赖消费方窄接口 `FavoriteManager`，经 `SetFavorites` 显式注入，未注入时回退 `MessageStore` 适配（保持单测兼容）。新增 `service/favorite_test.go`。
- **前端跨端反向依赖治理**：`AvatarBadge` 原病态归属 `components/chat/` 却被 `JoinView`/`AdminView` 等非 chat 视图反向引用，已上提到 `components/common/`，12 处 import 同步更新；默认头像取色改用 `--td-brand-color` 令牌。chat 模块 README 同步记录边界治理进度。
- **尚未纳入本批**：handler 直连 store 的大户（conversation 其余 ~70 处、auth ~41、admin ~28）、WS 在线状态的跨实例共享（当前 Presence 仍为本进程内存，多实例下在线列表不聚合）、水平扩展「拉模型」超大群——均按设计 §9.5 的二期边界继续分项推进。

### 13.8 代码结构整理（2026-12-01）
本批为无行为变更的重构，全部经 `go build` / `go vet` / `gofmt` / `go test ./...` 与前端 `type-check` / `oxlint` / `eslint` / `vitest` / `build` 验证，REST 形状、WS 帧、状态码与文案均未改动：

- **handler 公共工具收敛**：`internal(c, err)`（约 250 处调用）与 `randomToken` 原先寄生在 `api/auth/auth.go`，`parseConvID` / `parseMessageID` / `parseUint64` / `parseUint64Default` / `without` 堆在最大的 `api/chat/conversation.go` 尾部；现全部移入 `httpx/common.go`，与 `fail` / `bind` 同处，`auth.go` 与 `conversation.go` 回归各自职责（同包内移动，调用点零改动）。
- **分页口径单一出口**：新增 `parsePaging(c)`（page/pageSize 解析 + 钳制 [1,100] + 默认 1/20），替换 `api/admin/admin.go` 用户 / 插件 / 审计三处完全同构的复写。
- **文本工具下沉为叶子包**：新增 `internal/textutil`（`TruncateRunes`），取代 `service/migrate.go` 与 `store/audit.go` 各自一份的同名实现——store 与 service 共用同一实现，避免任一方向的反向依赖。
- **清理冗余**：删除 `service/image_webp.go` 里遮蔽 Go 内置 `max` 的自定义函数（项目为 Go 1.26，内置 `max` 可直接用于 int）。
- **迁移断号口径已对齐（2026-12-04）**：仓库现存迁移为 0026 `legacy_migration`、0027 `twofa`、0031 起；0028–0030 没有文件，历史文档里的「0029 旧站迁移表 / 0030 群聊管理列」是旧站升级脚本写入 `schema_migrations` 的记录，不补占位迁移。`golang-migrate` 按版本号执行、不要求连续，新库以 `server/migrations/` 现有文件为准。`cmd/server/main.go` 的建表双轨（`RunMigrations` 与 `AutoMigrate` 并存）仍按二期边界单独立项，改动前须在生产库核对 `schema_migrations` 实际版本。

### 13.9 好友域业务规则归位（2026-12-04）
延续 §13.6 / §13.7 的「消费方定义窄接口 + 组合根单点装配 + stub 单测」范式，把好友关系从 handler 直连 store 收敛为 service 内核，REST 形状、状态码与文案均未改动：

- **新增 `service/friend.go`**：`FriendService` 持有 `friendRepo` / `friendUserRepo` / `friendBlockRepo` 三个窄接口（由 `FriendStore` / `UserStore` / `ModerationStore` 实现，单测用假仓储）；申请冲突判定（自检 / 拉黑 / 待申请与已通过双向查重）、拒绝记录的**方向复活**（只复活 `UserID==me` 的本方向记录，反向残留留给 `EnsureAccepted` 收编）、同意时的双向记录与并发待申请清理、列表空数组兜底，全部归内核。
- **哨兵错误隔离存储细节**：`ErrFriendUserNotFound` / `ErrFriendSelf` / `ErrFriendBlocked` / `ErrFriendConflict` / `ErrFriendRequestGone` / `ErrFriendSelfDelete` 由 handler 映射 404/422/403/409；唯一索引冲突在 service 内用 `isDuplicateFriend`（`errors.Is(err, gorm.ErrDuplicatedKey)`）转成 `ErrFriendConflict`，handler 不再依赖 GORM。
- **handler 瘦身为传输层**：`FriendHandler` 只持有 `*service.FriendService`（删除从未使用的 `convs` 死字段），仅做 bind / 调 service / 状态码映射；`notifyFor(c).InvalidateRelated` 通知副作用留在 handler（依赖 gin context），业务方法返回申请人 ID 供其失效广播受众缓存。
- **单测与验证**：新增 `service/friend_test.go`（空数组兜底、自检与拉黑、两类冲突、拒绝复活方向、并发重复键、同意/拒绝状态机、自删校验），`go build` / `go vet` / `go test ./...` 与前端全量检查全绿。
- **会话生命周期归位（同批）**：新增 `service/conversation.go`（`ConversationService` + `convStore` / `convUserStore` / `convFriendStore` / `convBlockStore` / `convMessageStore` 五个消费方窄接口），把单聊准入（自检 / 好友 / 双向拉黑）、建群群名校验与创建者群主初始化、邀请链接有效性（长度 / 存在 / 过期 / 撤销）、退群的群主约束与清理、收件箱初始化（新成员同步最新消息预览、已读游标推到最新、不追溯历史未读）从 handler 收敛到内核。`ConversationHandler` 新增 `ConversationManager` 窄接口，`initInboxes` / `leaveCleanup` / `validInvite` 改为薄包装兼容其余调用点（Join / Invite / Kick 等），通知副作用（`InvalidateMembers` / `ToUsers`）留在 handler（依赖 gin context）。新增 `service/conversation_test.go`（单聊四类准入、群名边界、邀请过期、群主退群、收件箱预览）。
- **剩余直连 store 的大户**：`conversation.go` 其余部分、`auth.go`、`admin.go` 仍待后续分项收敛，按 §9.5 二期边界推进。

### 13.10 后端稳定性与边界加固（2026-12-05）
- **迁移源内嵌与 fail-fast**：`server/migrations/embed.go` 用 `go:embed` 把 SQL 编入二进制，`store.RunMigrations` 改用 `iofs` source，不再依赖进程工作目录；“找不到迁移文件”不再当成功，启动还会比对 `schema_migrations` 与 `ExpectedVersion`（当时 39，现为 46），dirty 或落后直接拒绝启动。新增 `embed_test.go` 校验 up/down 成对且最大版本与常量一致。
- **建表双轨对齐**：`store.AutoMigrate` 补齐 `OwnershipTransfer`，消除 `MIGRATE=false` 环境站长转让缺表。
- **消息链路一致性**：撤回标记与未读回退合并进同一事务，失败不再广播；并发重发命中唯一键时回查原消息并回放，不再误报发送失败。
- **角色与后台更新**：`SetRole` 真实加入 `FOR UPDATE` 行锁；封禁/解封/重置密码改为字段级 `Updates` + `token_version` 表达式自增，不再整行 `Save` 覆盖并发修改。
- **限流与握手**：内存限流改为按空闲时间清理活跃桶，消除 10 分钟边界的双倍配额；WS 握手改用 gin 按 `TRUSTED_PROXIES` 解析后的 `ClientIP()`，同机反代不再绕过 IP 配额。
- **WASM 与 AI**：WASM 使用跨 Runtime 编译缓存 + 16 并发信号量，相同字节码只编译一次；AI 代理 `SafeRequestWithAuthTimeout` 的 `client.Timeout` 改为传入值，管理员配置的长超时真正生效。
- **发信风控**：发信统计查询失败改为 fail-closed，避免计数表故障期间被当无配额发信通道；`LOG_RESET_LINK` 仅记录链接 SHA-256 前缀而非明文。

### 13.11 前端与工程门禁加固（2026-12-05）
- **前端状态机**：乐观消息本地 id 改为「时间戳×1000 + 自增序号」，消除同毫秒碰撞；历史上翻增加 20 页上限（`loadMore` 是前置插入，不能复用裁剪最新消息的 `trimMessages`）；`DynamicScrollerItem` 增加 `sizeDependencies`，编辑/表情/撤回后重新测量。
- **上传与 PWA**：预签名请求加 15s 超时；上传执行进入并发为 3 的全局队列；Service Worker 保留上一版缓存，避免长开页面懒加载 chunk 404；插件深链等待 iframe `addPage` 注册后再判定 notFound。
- **文案与安全**：vue-i18n 字面 `|` 统一用 `{'|'}` 转义，回退语言固定 `zh-CN`；登录 / 2FA / SSO 回流统一 `safeRedirect` 站内白名单；令牌审计改为退出码 1 的真实门禁，上传卡片 / 后台进度条硬编码颜色改走 `--td-*` / `--mc-*` 令牌。
- **包体**：聊天页低频面板改异步组件，第三方组件库大 chunk 不再强制合并；`npm test` 固定 `--pool=forks` 以兼容 Node 26。
- **跨端契约**：新增 `scripts/check-contracts.mjs`，CI 校验 `contracts/*.sha256`（LF 归一化）、REST 版本样本与 CHANGELOG 一致、WS 帧类型存在于 `proto.ts`；金样本版本同步到 0.13.0。
- **CI / 发版**：AI 审查缺密钥时 fail-closed；集成测试在 `DB_DSN` / `CI` 环境下连接失败直接 FAIL；Release 强制 tag 版本号等于 CHANGELOG 基准，增加 `concurrency` 与按 tag 精确资产列表；官网 i18n 特殊字符自检进 CI。
- **运维脚本**：`update-release.sh` 支持指定 tag 并输出版本对比；`install.sh` 强制校验 sha256 与执行位、备份 nginx 配置；Markdown 纳入预压缩并由 nginx `text/markdown` 提供；插件同步校验能发现残留副本；文档站补齐旧站迁移方案与邮件模板目录镜像。

### 13.12 群成员治理归位内核（2026-12-05）
延续 §13.6 / §13.7 / §13.9 的「消费方定义窄接口 + 组合根单点装配 + stub 单测」范式，把群成员治理从 `api/chat/conversation.go` 收敛到 `service/groupmoderation.go`，REST 形状、状态码与文案均未改动：
- **新增 `GroupModerationService`**：`groupMemberRepo` / `groupInboxRepo` 两个消费方窄接口（由 `ConversationStore` / `MessageStore` 实现），把角色层级判定、踢人、禁言、管理员设置、群主转让、群名 / 公告 / 头像 / 全员禁言配置统一归内核；`GroupModerationManager` 由 handler 定义窄接口并在 `NewConversationHandler` 单点注入。
- **哨兵错误隔离存储细节**：`ErrGroupNotFound` / `ErrGroupNotMember` / `ErrGroupOwnerOnly` / `ErrGroupManagerOnly` / `ErrGroupTargetNotMember` / `ErrGroupAdminPeer` 等由 service 定义，`groupFail` 在 handler 统一映射 404 / 403 / 422 / 400，错误文案与迁移前逐字一致。
- **基础设施依赖以回调注入**：群头像 URL 归属由 handler 传入 `owns func(string) bool`（内部走 `Storage.Owns` 或本地前缀兜底），service 不依赖存储实现；`Mute` 接收 handler 注入的 `now time.Time`，时间边界可稳定单测。
- **通知副作用留在传输层**：`InvalidateMembers` / `ToUsers(convMetaFrame)` 仍由 handler 在 service 成功后按原顺序执行；service 只返回变更后的成员 ID 列表与禁言截止时间。
- **单测**：新增 `service/groupmoderation_test.go`，用假仓储覆盖角色矩阵（owner/admin/member × owner/admin/member）、自操作、目标不存在、群主不可变、管理员同级禁止、禁言 0/43200/43201 边界、群名 1-30、公告 500 字与头像 URL 回调；`go test ./...` 全绿。
- **尚未纳入**：入群准入（`Join` / `Invite` / 邀请链接）涉及 `maxGroupMembers` 运营配置，列为 A2 小批；`auth.go`、`admin.go` 其余直连 store 继续按域收敛。

### 13.13 上传直传、CDN 与后台权限修正（2026-12-05）
- **全类型直传**：预签名白名单从 `image/file` 扩展到 `audio/sticker/video`；`presignKindMax` 与 `validatePresign` 使用各类型的后台上限（表情固定 2 MB），支持 mp4 / webm / mov / mp3 / m4a / aac / ogg / opus / wav 等扩展名。
- **跨域直传**：预签名 PUT 不再携带站点 Cookie（`withCredentials=false`），避免对象存储 CORS 因 credentials 预检失败而回退到业务服务器；multipart 仍保留 Cookie 与鉴权。
- **CDN 域名**：`storage.publicBase` 作为消息中的公开文件地址；后台未填协议时自动补 `https://`，留空才回退 Endpoint/Bucket。后台文案改为「CDN 加速域名」。
- **上传小窗主题**：`UploadProgressStack` 的容器色 / 文字色 / 边框全部走设计令牌并补深色主题兜底，不再在亮色界面出现固定深色卡片。
- **后台角色边界**：前端只在当前账号为站长时展示「设为 / 取消管理员」；后端 `SetRole` 继续强制站长专属。
- **管理员编辑用户资料**：新增 `PUT /api/admin/users/:id`，仅允许改昵称与邮箱；邮箱唯一、改后清除已验证标记；非站长不能编辑管理员 / 站长资料。详情弹窗新增编辑表单。

### 13.14 全部登录路径强制 2FA 与恢复码展示修复（2026-12-05）
- **四条登录路径口径统一**：密码登录、聚合登录（SSO）、旧站迁移（`POST /auth/migrate-login`）、扫码登录（`POST /auth/qr/status`）在签发 JWT 前都检查 `u.TwofaEnabled`；已开启账号只签发 5 分钟 2FA 票据并返回 `{twofa:true,ticket,method}`，不签发 JWT，必须 `/auth/2fa/verify` 通过后才落登录态。扫码路径发 2FA 票据前先作废 QR 会话（`qrTakeResult` 已原子消费 + `qrInvalidateSession` 兜底），无重放窗口；SSO 回跳页与登录页（迁移 / 扫码）都继续展示第二因子表单。
- **恢复码换行**：`SettingsView` 的展示与下载由错误的 JS 字面量 `join('\\n')`（反斜杠 + n）改为真实换行 `join('\n')`，配合 `white-space: pre-wrap` 一行显示一个恢复码。
- **缺失文案**：补齐 `settings.twofaDisableLabel` / `settings.twofaDisableHint` / `settings.twofaDisableBtn` 中英文案，设置页不再显示 i18n 键名。
- **验证**：`go test ./...`、`vue-tsc`、oxlint / eslint、Vitest 119 用例与 `npm run build` 全绿。

### 13.15 用户治理归位内核（2026-12-05）
延续 §13.6 / §13.9 / §13.12 的「消费方定义窄接口 + 组合根单点装配 + stub 单测」范式，把用户治理从 `api/admin/admin.go` 收敛到 `service/useradmin.go`，REST 形状、状态码与文案均未改动：
- **新增 `UserAdminService`**：`userAdminRepo` 消费方窄接口（由 `store.UserStore` 实现），把封禁 / 解封 / 重置密码 / 角色调整 / 资料编辑的业务规则统一归内核；`UserAdminManager` 由 handler 定义窄接口并在 `NewAdminHandler` 单点注入。
- **哨兵错误隔离存储细节**：`ErrUserNotFound` / `ErrBanOwnerOnly` / `ErrBanDays` / `ErrEmailTaken` / `ErrAdminProfileOnly` / `ErrSelfRoleChange` / `ErrOwnerImmutable` / `ErrLastStaff` 等由 service 定义，`userAdminFail` 在 handler 统一映射 404 / 403 / 409 / 400，错误文案与迁移前逐字一致。
- **基础设施依赖以回调注入**：密码哈希由 handler 传入 `hashFn func(string) (string, error)`，service 不依赖 bcrypt；封禁时间由 handler 传入 `now time.Time`，时间边界可稳定单测。
- **通知副作用留在传输层**：`KickUser` / `audit` / `slog` 仍由 handler 在 service 成功后执行；service 只返回封禁截止时间与变更标记。
- **单测**：新增 `service/useradmin_test.go`，用假仓储覆盖资料编辑（空字段 / 管理员权限 / 昵称 trim / 邮箱查重 / 解绑）、封禁（天数边界 / 站长不可封 / 永久 100 年 / 原因透传）、解封、重置密码（哈希注入 / tv 自增）、角色调整（非站长 / 非法角色 / 自改 / 站长不可变 / 无变化 / 变更 + tv）；`go test ./...` 全绿。
- **尚未纳入**：公告域（`Announce` / `AnnounceRecipients`）列为下一小批；`admin_settings.go` 的系统设置读写仍直连 store。

### 13.16 项目树与文档/测试/CI 结构治理（2026-12-06）
- **文档分域**：`docs/` 从平铺 17 文件收敛为 `architecture/` `backend/` `frontend/` `ops/` `collaboration/` `plugins/` 六域；`docs/README.md` 提供按角色的阅读路径与权威范围表。接口契约仍以 `backend/后端需求规格.md` 为唯一权威。
- **文档检查**：新增 `website/scripts/check-docs-sync.mjs`，校验 `sync-docs.ps1` / `.sh` 映射一致、中文镜像与源一致、未映射文档、陈旧镜像与 Markdown 死链；CI `repo` 任务执行。
- **测试归位**：集成测试从 `server/test/` 迁入 `server/tests/integration/`，CI 命令与 README 同步；单测继续与源文件同包。
- **前端视图分域**：`views/` 收敛为 `auth/` `chat/` `legal/` `settings/` `admin/`，路由与 `App.vue` 同步；`AdminView` 的 settings 面板已独立为 `AdminSettingsPanel.vue`。
- **示例归位**：`server-examples/` → `plugins/server-examples/`，与用户插件示例同域。
- **后端边界文档**：`server/internal/README.md` 明确 handler → service → store 单向依赖与七域归属；Phase 2 将按 `internal/api/<domain>` 拆包（`handler` 当前仅被 `router` 引用，具备条件）。
- **不变式**：本批只改目录、文档与引用，不改 REST/WS 契约与运行时行为；自检以 `go test ./...`、`vue-tsc`、`vitest`、官网 `type-check/build`、契约与文档检查为准。

### 13.17 后端传输层按域拆包（2026-12-06）
- **`handler` 单包拆为八个域包**：`internal/api/{auth,admin,chat,plugin,upload,site,user,migrate}`。`auth` 含 2FA / SSO / 扫码 / 会话；`admin` 含系统设置 / 更新 / 邀请码；`chat` 含会话 / 消息 / 群治理 / 好友 / 拉黑 / 表情 / 群文件；`site` 含站点配置 / 推送 / AI / 健康检查。
- **共享工具收口 `internal/httpx`**：`fail` / `internal` / `bind` / `parse*` / `validate*` / `avatar` 校验 / `randomToken` / `hashPassword` / `notifier` 与 `Notifier` 接口集中一处；子包不再互相导入。
- **零调用点改动的迁移策略**：每个域包带一个 `compat.go`，用同名小写包装转发到 `httpx`，迁出的 40+ 文件只改 `package` 行即可编译；Phase 3 再逐域删除兼容层、把调用点改为 `httpx.Xxx`。
- **组合根**：`router` 从单包改为逐域导入，构造器与类型加包别名（`authapi` / `adminapi` / `chatapi` / `plugapi` / `uploadapi` / `siteapi` / `userapi` / `migrateapi`），路由注册顺序与中间件不变。
- **不变式**：REST/WS 契约、状态码、错误文案、审计与通知副作用零变化；`go test ./...` 覆盖八个域包、`httpx` 与 `router` 全绿。

### 13.18 删除拆包兼容层（2026-12-06）
- **兼容层清空**：八个域包下的 `compat.go` 全部删除；32 个文件的调用点改为 `httpx.Fail` / `httpx.Bind` / `httpx.Parse*` / `httpx.Validate*` / `httpx.NotifyFor` 等，头像常量与 `Notifier` 类型直接引用 `httpx`。
- **函数值引用单独处理**：`admin.ResetPassword` 传入的 `hashPassword` 改为 `httpx.HashPassword`，避免只替换调用括号而漏掉函数值。
- **结果**：`internal/api/*` 只依赖 `httpx` 与 `service/store/middleware`，不再有同域兼容层；`handler` 包、`compat.go` 与临时迁移脚本均已不存在。
- **自检**：`gofmt` / `go vet` / `go build` / `go test ./...` 全绿；域包与 `httpx`、`router` 测试全部通过。

### 13.19 RESTful 资源端点（2026-12-06）
- **先定规范**：新增 `docs/backend/RESTful规范.md`，约束资源名词复数、方法语义、幂等、状态码、分页、错误体与「新端点先加、旧端点 deprecated」的兼容窗口；认证 / 2FA / SSO / 扫码 / WS / 插件 ABI 列为动作例外。
- **后台用户治理**：新增 `PATCH /admin/users/:id`（资料）、`PUT|DELETE /admin/users/:id/ban`（封禁子资源）、`PUT /admin/users/:id/role`（角色子资源）、`DELETE /admin/users/:id/sessions`（断开会话）、`POST /admin/users/:id/password-resets`（创建重置）。
- **插件 / 邀请码 / 公告**：`PATCH /admin/plugins/:name`、`DELETE /admin/plugins/:name/installations`、`PATCH /admin/invites/:id`、`POST /admin/announcements`。
- **兼容策略**：旧动作端点全部保留为 deprecated 别名，handler 核心抽成共享函数（`setPluginGlobalDisabled` / `purgePlugin`），新旧端点行为、权限、错误文案与响应字段完全一致。
- **测试**：新增 `restful_routes_test.go` 静态校验 10 个规范端点 + 8 个旧别名存在，并确认规范端点仍在 Admin 鉴权组内。
- **后续批次**：群成员、站长转让、运维与在线更新按同一模式迁移，直至客户端 `minVersion` 提升后下线旧端点。

### 13.20 RESTful 第二批：群成员 / 运维 / 在线更新（2026-12-06）
- **群成员资源化**：`POST /conversations/:id/members`（批量拉人）、`PUT|DELETE|PATCH /conversations/:id/members/:userId`（入群/退群/踢人/角色/禁言，按目标是否本人分流）、`PUT /conversations/:id/owner`、`POST /conversations/:id/invite-links`。Join/Invite/Leave/Kick/SetAdmin/Mute 抽出 `joinCore` / `inviteCore` / `leaveCore` / `kickCore` / `setAdminCore` / `muteCore`，新旧端点共用一套规则、通知与错误映射。
- **运维资源化**：`DELETE /admin/storage/orphans?dryRun=`；`GC` 抽出 `gcOrphansCore`，旧 `POST /admin/storage/gc` 保留。
- **在线更新资源化**：`POST /admin/update-jobs`（创建任务）、`PUT /admin/update/channel`（更新通道偏好：稳定版 / 尝鲜版）、`PUT|DELETE /admin/update/auto`（自动更新开关）。源码在线编译与实时源码更新已下线。
- **兼容与测试**：旧动作端点全部保留并标注 deprecated；新增 `api/chat/restful_routes_test.go` 与扩展后的 admin 路由测试，校验规范端点存在、旧别名存在、且规范端点位于已登录 / Admin 鉴权组内。
- **不变式**：权限、错误文案、状态码与 WS 通知顺序不变；`go test ./...` 覆盖 chat/admin/router 与全部域包。

### 13.21 RESTful 第三批：站长转让、会话剩余动作与公告内核（2026-12-06）
- **站长转让工作流**：`GET|POST /admin/ownership-transfers`、`PATCH /admin/ownership-transfers/:id {status: accepted|rejected|cancelled}`、`GET /admin/ownership-transfers/staff`；`RespondOwnership` / `CancelOwnership` 抽出 `respondOwnershipCore` / `cancelOwnershipCore`，PATCH 按 status 分流，旧 `pending/transfer/respond/cancel/staff` 保留为 deprecated。
- **会话剩余动作**：`DELETE /conversations/:id/messages?upToId=`（清空我的记录）、`PUT /conversations/:id/mute-all`、`PUT /conversations/:id/read-cursor`；`Clear` 支持查询参数，旧 `clear/read/mute-all` 保留。
- **公告域归位内核**：新增 `service/announce.go`（`AnnounceService` + `announceRepo` 窄接口），把内容 trim、1-1000 字校验、`store.ErrNoUsers` → `ErrAnnounceNoUsers` 映射从 `api/admin` 收敛到 service；`AdminHandler` 通过 `AnnounceManager` 窄接口注入，邮件副本与 WS 广播仍留在传输层。新增 `service/announce_test.go`。
- **测试**：扩展 admin/chat 路由测试，覆盖站长转让 4 个规范端点 + 4 个旧别名、会话 3 个规范端点 + 3 个旧别名。
- **不变式**：REST/WS 契约、状态码、错误文案与通知顺序不变。

### 13.22 RESTful 第四批：邀请链接撤销与收藏幂等（2026-12-06）
- **邀请链接撤销**：新增 `DELETE /conversations/:id/invite-links/:token`；store 增加 `RevokeInvite`（只 `UPDATE revoked=true`，不物理删除）；仅创建者或群主/管理员可撤销，校验 token 归属会话，重复撤销返回 404。
- **收藏幂等**：`PUT /messages/:messageId/favorite` 与 `DELETE` 成对；旧 `POST` 保留为 deprecated 别名。收藏仍要求调用者是消息所在会话成员。
- **测试**：chat 路由测试补充邀请撤销规范端点与收藏 PUT / 旧 POST；`go test ./...` 全绿。
- **不变式**：错误文案、权限、状态码与通知副作用不变。

### 13.23 性能优化：鉴权轻量行与插件列表去 blob（2026-12-06）
- **鉴权热路径**：`UserStore.ByIDBasic` 在原 `password_hash` 之外再 `Omit` 掉 `avatar`（MEDIUMTEXT）与 `avatar_thumb`（TEXT）；`Auth` 中间件改用该查询。每个已登录 REST 请求少读约 256KB 头像 + 16KB 缩略图 + 60B 哈希。`UploadAuth` 本就用该查询，自动受益。
- **整行写回安全**：2FA 的 TOTP 密钥生成、TOTP 开启、邮箱开启三处 `Save(me)` 改为先 `ByID` 重载完整行再保存；`TwofaDisable` 的密码再认证也改为从重载行取 `PasswordHash`，避免轻量行空哈希导致永远验证失败。
- **插件列表**：`ServerPluginStore.All` 改为 `Select` 列表视图所需元数据列，跳过 `wasm_data`（LONGBLOB，单插件可达 8MB）；新增 `AllBrief`（仅 `name/version/enabled`）供依赖解析使用。站长列表与依赖查询从「读 N×8MB」降到 KB 级。
- **不改契约**：响应字段、权限、错误文案、2FA 行为均不变；`go test ./...` 覆盖 auth/middleware/store/plugin/serverplugin 全绿。

### 13.24 会话活跃时间写库节流（2026-12-06）
- **问题**：`Auth` 中间件每个已登录请求执行一次 `SessionStore.Touch` UPSERT，活跃用户多时写放大明显。
- **方案**：新增 `middleware/session_touch.go` 的 `touchThrottler`，按 SID 每进程 60 秒最多写一次；`Auth` 仅在该窗口外调用 `Touch`。登录时 `Activate` 已创建会话行，节流不影响首次请求；撤销仍由每请求的 `ActiveBySID`（`revoked_at IS NULL`）判定，不降低安全性。
- **资源上界**：节流表超过 4096 项时机会式清理 5×interval 未活跃的 SID，避免随历史登录无限增长。
- **单测**：`session_touch_test.go` 覆盖 59s/60s 边界、不同 SID 独立、空 SID 与清理逻辑。

### 13.25 后台概览计数短 TTL 单飞缓存（2026-12-06）
- **问题**：`GET /api/admin/stats` 每次刷新触发 8 个 `COUNT` 查询（用户总数/今日/封禁/管理员、会话单双、消息总数/今日）加插件三态统计；管理员频繁刷新时重复打库。
- **方案**：`AdminHandler.statsSnapshot` 用 `sync.Mutex` 做单飞加载，命中 15 秒窗口直接返回快照；并发请求在锁内只跑一轮查询；任何一步失败都不写缓存，下次请求重试。
- **实时字段**：在线数与运行时长不进缓存，仍每请求从 WS Hub / 进程启动时间读取。
- **取舍**：概览允许最长 15 秒延迟，换来刷新风暴下的查询收敛；后台其他列表/详情接口不受影响。

### 13.26 admin handler 按职责拆包（2026-12-06）
- **问题**：`api/admin/admin.go` 累积到 615 行，用户治理、插件管理、公告、审计、统计五类 handler 混在一个文件，定位与维护成本高。
- **拆分**：保留 `admin.go` 89 行，只放类型定义、构造器、共享审计 helper 与统计缓存字段；21 个 handler 按职责搬入 `admin_stats.go`（76）、`admin_users.go`（282）、`admin_plugins.go`（135）、`admin_announce.go`（105）、`admin_audits.go`（23）。同包内移动，不新增接口、不改路由、不改请求/响应。
- **文档**：`server/internal/README.md` 传输层入口表同步列出新文件与 `api/chat` 实际的 `conversation_create.go` / `conversation_prefs.go` / `members.go`。
- **不变式**：REST/WS 契约、鉴权、状态码、错误文案与各业务行为不变；`go test ./internal/api/admin ./internal/router` 通过。

### 13.27 审查后安全加固（2026-12-06）
- **权限一致性**：在线更新执行端点 `Start` 增加 `requireOwner`，与更新通道设置 / 自动更新口径对齐；`Check` / `Log` / `Jobs` / `JobLog` 为只读诊断端点，普通管理员仍可访问。
- **搜索健壮性**：`fulltextPhrase` 在构造 BOOLEAN MODE 短语前剔除 `+ - > < ( ) ~ * @` 与引号，清洗后为空则回退 LIKE；`LIKE` 条件统一用 `ESCAPE '!'`，`likeEscape` 同步转义 `!` `%` `_`，不再依赖 `sql_mode`。新增 `store/search_helpers_test.go`。
- **迁移密钥侧信道**：构造 `MigrateHandler` 时预计算 `sha256(LegacyAPISecret)`，校验时对输入做同样哈希后比较固定长度摘要，避免长度不等时 `ConstantTimeCompare` 提前返回。
- **指标端点**：`metrics.Handler(token, allowEmpty)` 在生产（`GIN_MODE=release`）且 token 为空时直接 401，开发环境保留匿名抓取；新增 `metrics/handler_test.go` 覆盖五种鉴权组合。
- **预签名直传限长**：`Presigner` 新增 `PresignPost`，用 minio `PostPolicy.SetContentLengthRange(1, 类型上限)` 签 POST 表单；handler 在保留旧 PUT `uploadUrl` 的同时返回 `postUrl` / `postFields`，前端优先 POST multipart，签名失败则回退 multipart，不再回退无长度约束的 PUT。旧客户端仍走 PUT，但新前端与服务端同发时已闭合该风险。
- **不变式**：REST 响应形状、错误文案与已发布契约不变；仅收紧权限与边界校验。

### 13.28 端到端加密 E2EE（会话级，2026-12-13；2026-12-16 起默认开启 + 服务端托管会话密钥）
**定位与威胁模型**：设计目标为防止「服务端 / 数据库泄露 / 运维窥探」读到消息正文；**不防**已中毒的客户端（XSS 仍可在解锁状态下读取内存中的身份私钥）。本机不再明文持久化私钥，改用口令加密 blob + IndexedDB，降低静态窃取与旧 `localStorage` 副本泄露风险。2026-12-16 起调整为**默认开启**：新会话默认 `e2ee_enabled=1`，迁移 `0047_e2ee_escrow` 回填存量会话，管理端全局开关 `e2ee.enabled` 默认开。同时在原 X25519 身份密钥 + 逐成员包装（下文「兼容路径」）之外新增**方案 A 服务端托管会话密钥**：`GET /api/e2ee/conversations/:id/key` 对已验证成员直接返回明文 CK（`key`），换设备/新成员无需口令身份或逐人重发；此时服务端（管理员）凭托管密钥具备解密能力，后台群聊审查即依赖该能力。

**密钥体系（实用版，非 Signal 双棘轮）**
- **方案 A 托管 CK**：每个会话一把 32B 随机 AES-256 密钥，以 v2 封装 `v2:base64url(nonce12 || AES-256-GCM(KEK, ck))` 封存于 `e2ee_conv_secrets`，其中 `KEK = HKDF-SHA256(主密钥, salt=convId 4 字节大端, info="mc-escrow-ck-v2")`，AAD 为 `mc-escrow-ck-v2|<convId>`；无前缀旧封装仍按 `AES-256-GCM(主密钥, nonce12, aad="mc-escrow-ck|<convId>")` 兼容解封，并在读取时惰性重封为 v2。主密钥取环境变量 `E2EE_MASTER_KEY`（缺省由 `JWT_SECRET` 派生），格式为 32 字节 base64/hex；轮换主密钥时把旧值放入 `E2EE_MASTER_KEY_PREVIOUS`（逗号/分号/空白分隔，可多把），旧封装用旧主密钥解出后自动重封为新主密钥。成员取钥时解封返回 `key`（base64url 无填充）；首次缺失时由服务端生成并封存。
- **身份密钥 IK（兼容旧路径）**：每用户一对 X25519 长期密钥。`ik_priv`（32B）只在解锁后的内存中存在；持久副本为 `PBKDF2-SHA256(passphrase, salt16, 310000) → AES-256-GCM(ik_priv)` 的加密 blob，存 IndexedDB（`modernchat-e2ee/identity`），服务端另存一份用于跨设备恢复，无口令无法解出私钥。`ik_pub`（base64url 32B）上传服务端公开供他人包装，恢复时前端必须比对解出的公钥与服务端公钥。
- **会话密钥 CK（兼容旧路径，已标记废弃）**：每个开启 E2EE 的会话一把 32B 随机 AES-256 密钥；CK 不落盘明文 localStorage，仅在当前页面内存缓存，由服务端托管按需下发。旧 X25519 身份/逐成员包装代码保留用于历史数据解密（前端模块仍按需动态加载，不进入首屏），待 desktop/mobile 确认全部切托管后移除。分发：对每成员取其 `ik_pub`，`ECDH(ik_priv, peer_pub) → HKDF-SHA256(salt=convId, info="mc-e2ee-ck-wrap") → wrapKey → AES-GCM(CK)`，上传 `{convId, toUserId, wrappedCK}`；接收方以 `ECDH(ik_priv, sender_pub)` 派生同一 wrapKey 解出 CK。
- **消息加密**：`AES-256-GCM(CK, nonce12, aad="mc-e2ee|<convId>|<purpose>")`，purpose=`msg`/`edit` 隔离编辑帧。信封支持 `enc1.` + base64url(`[ver=1][nonce12][ciphertext+tag]`) 与版本化 `enc2.` + base64url(`[ver=2][keyId4][nonce12][ciphertext+tag]`)；`e2ee_conv_secrets.key_id` 记录当前版本，轮换后旧密钥封存 `e2ee_conv_secret_versions`，客户端取钥响应带 `keyId` 与 `keys:[{keyId,key}]` 以便解密历史。**`enc1.` 前缀是协议内自描述标志，消息字段名零变更**；开关状态另增下行帧 `e2ee_state`，已纳入金样本。第三方客户端（desktop/mobile）可直接按托管 `key` 用标准 AES-GCM 实现收发，无需 X25519/PBKDF2。

**服务端降级矩阵**（检测到 `content` 以 `enc1.` 或 `enc2.` 开头）
| 能力 | 行为 |
|---|---|
| 敏感词 / chatcard 深校验 / 媒体 URL 归属 | 跳过（服务端无法读正文） |
| 长度 | 按密文长度校验，仍受 64KB 帧上限约束 |
| @ 提及 | 强制清空 `mentions` |
| 会话预览 | 固定 `[加密消息]` |
| 消息搜索 | 排除密文消息（`content NOT LIKE 'enc1.%'` 且非 `enc2.%`） |
| 孤儿文件 GC | 加密文本/卡片内嵌的媒体 URL 由客户端上报保护集，GC 跳过；媒体消息本体为明文 URL，由服务端正常抽取 |

**客户端接入**：发送在 `conversations.ts` 的 `pushAndSend` / `resend` / `editMessage` 三处加密；接收在 `handleIncomingMessage` / `mergeServerPage` / `message_update` 三处解密；乐观消息保留本地明文，回显时用 `clientMsgId` 命中后写入解密结果。收藏抽屉与搜索结果对密文显示占位。

**已知限制（明确不做）**
- **附件不参与加密**：E2EE 仅覆盖文字/卡片正文；图片/语音/视频/文件消息发送明文 URL（文件本体也未加密），服务端与存储可看到 URL；需要端到端加密附件需另设计加密上传与附件密钥。
- 无前向保密 / 双棘轮：CK 泄露可解该会话全部历史；换设备靠恢复口令重新分发。
- **CK 轮换**：关闭后重新开启且会话尚无历史密文时，在同一事务内删除旧托管 CK 与历史版本表（`e2ee_conv_secrets` + `e2ee_conv_secret_versions`），避免残留版本号与重新从 keyId=1 开始的新密钥冲突；支持成员（群聊限群主/管理员）调用 `POST /api/e2ee/conversations/:id/rotate` 手动轮换：旧当前 CK 封存 `e2ee_conv_secret_versions`，新版本号按「当前 + 历史最大 keyId」+1 计算，条件更新同时校验 `key_id` 与 `wrapped_key`（兼容历史残留冲突时把当前密钥归档到新的空闲版本号），新消息用 `enc2.` + 新 `keyId` 加密，旧 `enc1./enc2.` 消息继续用历史密钥解密，轮换后广播 `e2ee_state` 让在线客户端重取密钥列表。
- 群成员变更：托管模式下新成员直接从 `GET /api/e2ee/conversations/:id/key` 取托管 CK，无需补发；兼容旧路径需任一在群且持有 CK 的成员为新人补发 wrappedCK。
- 服务端仍见元数据：谁与谁通信、时间、`msgType`、密文长度；`msgType` 不加密以保留渲染分支。
- 解锁后私钥在内存中，XSS 仍可窃取；缓解手段是零 HTML 注入面 + CSP（另项）。本地持久化已改为口令加密 blob，刷新后需重新解锁。
- 备份 blob 仅恢复时用，口令离线派生，服务端无口令无法解密；口令丢失不可恢复。

### 13.29 E2EE 全链路落地（2026-12-13）
- **原则**：协议字段零变更。密文以 content 内 `enc1.` 前缀自描述，服务端按前缀降级，金样本/desktop/mobile 副本无需同步。
- **服务端**：迁移 0042 建 `e2ee_identities` / `e2ee_conv_keys` / `e2ee_protected_urls` 并给 `conversations` 加 `e2ee_enabled`（ExpectedVersion 41→42，AutoMigrate 同步）；新增 `store/e2ee.go` 与 `api/chat/e2ee.go` 七个 REST 接口（成员校验、公钥严格 base64url 32B、封装目标成员归属校验）；`ws/dispatch.go` 的 handleChat/handleEdit 对密文跳过敏感词/卡片深校验/媒体归属、清空 mentions、长度按密文字节；`previewMap` 与单聊视图把密文预览合成 `msgType=encrypted`；消息搜索排除 `enc1.%`；孤儿 GC 跳过客户端上报的受保护 URL。
- **前端**：`core/crypto/` 落地 X25519/HKDF/AES-GCM（TS 6 类型用 `buf()` 兼容）；`stores/e2ee.ts` 管理密钥环与加解密；`conversations.ts` 的 pushAndSend/resend/editMessage 异步加密、接收点异步解密回填并保留乐观明文；`E2EEPanel.vue` 提供设置口令/恢复/开关/补发密钥 UI；密文在气泡/预览/收藏显示占位。
- **验证**：后端 `go build`/`go vet`/`go test ./...` 全绿（新增公钥解码、密文判定单测）；前端 `vue-tsc`、`oxlint`、`eslint`、`vitest` 169 通过（crypto 12 项）；中英文档与 CHANGELOG 同步。
- **未做**：自动补发密钥（现为手动按钮）、前向保密/双棘轮、合并转发卡片内嵌 URL 的 GC 上报（首版仅直接媒体消息）。

### 13.30 E2EE 安全加固与消息链路可观测（2026-12-13）
- **来源绑定**：`PUT /e2ee/conversations/:id/keys` 的 `fromPublicKey` 必须与调用者 `e2ee_identities.public_key` 一致，未注册身份或冒用他人公钥一律 403；不再只校验格式。
- **关闭门禁**：`PUT /e2ee/conversations/:id` 开启仍限会话成员；关闭在群聊收紧到群主/管理员（`role in {owner,admin}`），防止普通成员把全群静默降级为明文；单聊两名成员行角色恒为 `member`（`EnsureSingle` 不会产生 owner/admin），因此单聊任一成员可关闭；开关写 `admin_audits`（`e2ee_toggle`）。
- **状态广播**：新增下行帧 `e2ee_state {convId, enabled, byUserId}`，与 `proto.ts`、金样本及 desktop/mobile 副本同步；其他端就地切换开关并清理对应会话密钥缓存，避免继续按旧加密态收发。
- **恢复校验**：`GET /e2ee/identity` 一并返回 `publicKey`；前端从备份解出私钥后必须比对公钥一致才落本机，防止备份被替换后用户无感知。
- **本机存储**：身份私钥存 IndexedDB 口令加密 blob（记录 id 按 `u:<userId>` 隔离，同浏览器多账号互不共用）；会话密钥 CK 只在内存缓存，不再写入 localStorage，登出/擦除时清理旧版 `mc_e2ee_ck_*` 与明文身份残留。消息本地缓存 `mc-message-cache` 以账号为作用域存明文（含 E2EE 解密结果），登出清空、超过 24h 在读取时删除；该缓存仍是明文落盘，评估后保留（加密需引入会话密钥生命周期耦合），敏感部署可通过清缓存立即清除。
- **限流**：E2EE 七个 REST 端点共用按 UID 的 `e2ee` 限流桶，压制 `GetIdentities` 批量枚举。
- **关闭后历史取钥**：会话/全局关闭 E2EE 后成员仍可只读取回已有托管 CK，换设备也能解密历史密文；仅 `enabled` 控制新消息是否加密。
- **全局开关同步**：`/api/site` 返回 `e2eeEnabled`，前端 30s 轮询同步到 E2EE store；关闭后所有会话按明文收发（已缓存密钥仍保留用于解密历史）。
- **Outbox 停机**：启动时为 `RunOutbox` 建独立可取消 ctx 与 WaitGroup；停机时先 cancel 并等待本轮 drain，再关闭插件 runtime、Hub 与 DB，消除 worker 在 DB 关闭后仍持事务的竞态。
- **Outbox 指标**：`/api/metrics` 新增 `modernchat_outbox_pending` / `processing` / `failed` / `oldest_pending_age_seconds` 与 `dispatch_total` / `dispatch_failed_total` / `dispatch_duration_seconds`（2026-12-18 起为直方图）；沿用 60s TTL 缓存，不引入高基数标签。
- **CI 门禁**：`Auto Merge` job 在 `gh pr merge --auto` 确实失败时以非 0 退出，不再只打 warning 后显示绿。

### 13.31 Agent 会话运行时 P0（2026-12-15）

**定位**：把 Agent 作为「可审批、可审计、可撤销的会话参与者」引入，先交付**无工具**的纯文本流式 Agent；工具注册表、逐次审批、WASM 执行、MCP 与端侧 Agent 分阶段在其上叠加。P0 不追求多 Agent 编排，也不让 Agent 进入好友/账号体系。

**对原提案的修订（以代码现状为准）**
- 不存在 `participants` 表，`conversation_members` 只有 `(conversation_id, user_id, role)`，全链路按 `user_id` 校验；因此 P0 **不引入影子用户、不改成员表**，而是新建 `agents` 与 `conversation_agents`，成员校验对 Agent 走独立分支。
- 描述式 UI 当时是 **21 个组件**（`web/src/types/proto.ts`；后增 `markdown` 共 22 个），`text` 只渲染纯文本；Agent 输出按纯文本处理，不新增 `approval_card`（P1）也不引入 Markdown。
- 现有 `/api/ai/chat` 是**非流式**代理；P0 新增 OpenAI 兼容 SSE 客户端，复用 `AI_BASE_URL` / `AI_API_KEY` / `AI_MODEL` / `AI_TIMEOUT_SECONDS` / `AI_ALLOW_PRIVATE`。
- WS 帧没有 `seq`，断线恢复靠 REST `afterId` 游标；P0 为 Agent 流单独建 `agent_runs` + `agent_run_events`，以 `(runId, seq)` 重放，最终回复仍落普通消息表。
- Outbox 是单 worker、2s 兜底轮询、batch 20，不存在「8 worker / 256 队列」；P0 的并发控制是进程内信号量（默认 16 并发、每 Agent 4），P2 再拆 `agentd`。
- `admin_audits` 只是站长操作留痕，没有哈希链；P0 新建 `agent_audits`，P1 才加 `prev_hash` 链式校验。

**身份与绑定**
- `agents`：`id, owner_id, name, avatar_color, model, system_prompt, enabled, rate_per_min, daily_limit, max_tokens, created_at, updated_at`；`(owner_id, name)` 唯一。
- `conversation_agents`：`(conversation_id, agent_id)` 唯一；只能绑定自己创建的 Agent；群主/管理员或 Agent owner 可解绑；解绑不删历史消息，仅使其不可再调用。
- Agent 不是 `conversation_members` 成员，不参与好友、搜索、登录、封禁、@用户提及；会话访问控制仍以人类成员为准。

**消息与发送者**
- `messages` 增 `sender_kind`（默认 `user`）与可空 `sender_agent_id`；Agent 消息 `sender_id=0`，并写 `sender_agent_name` / `sender_agent_avatar_color` 快照，避免 Agent 改名/解绑后历史气泡失去发送者信息。
- 最终回复复用 `CreateWithInbox`（收件箱、未读、outbox、`message:new` 插件事件全复用）；`clientMsgId` 固定为 `ar-<runId>`，完成重试幂等。`sender_id=0` 使 `upsertInboxWithUnread` 对所有人类成员未读 +1，符合预期。
- `message` 帧的 `from` 增可选 `kind/agentId/nickname/avatarColor`；普通用户消息不填，保持旧客户端兼容。

**流式与重放**
- `agent.invoke` 先按 `chat` 规则落调用者的 prompt 消息并广播，再启 run；`agent_start(seq=0)` → `agent_delta(seq=1..n)` → `agent_end(messageId, seq=n)`；失败/取消/超时走 `agent_error`，可选 `messageId` 表示已保存部分回复。
- 增量按 **250ms 或 512B** 聚合后写 `agent_run_events`（`PRIMARY KEY(run_id, seq)`，`last_seq` 同事务更新）再广播，避免每 token 一次 DB 写与 WS 帧；客户端按 `(runId, seq)` 去重。
- 重连：`GET /api/conversations/:id/agent-runs?limit=20` 找 `running`，再按 `afterSeq` 拉事件；实时帧与重放按 seq 合并。最终消息可被普通 `afterId` 补齐，因此「流式部分丢失」不影响最终文本。
- 取消：`agent.cancel` 取消上游 context；不落部分回复，run 置 `canceled` 并写审计。超时用 `AI_TIMEOUT_SECONDS`，首 token 与总时长共用同一 context。

**安全与边界**
- E2EE 会话直接拒绝服务端 Agent（提示「加密会话暂不支持服务端 Agent」），不创建 prompt、不调用上游；P4 端侧 Agent 另行接入。
- P0 无工具、无外部副作用，Prompt 注入的爆炸半径仅限「生成一段文本」；工具输出标记、二次确认与审批卡片在 P1/P2 落地。
- Agent 输出按不可信文本插值渲染，禁用 `v-html`；不进入聊天卡片/媒体归属等可信通道。
- 日志不记录 prompt/回复正文；审计只存 sha256。上游 URL 复用 `plugin` 的 SSRF 校验与 `AI_ALLOW_PRIVATE` 开关。
- 配额：消息限流 20/min + `rate_per_min`（按调用者）+ `daily_limit`（按调用者每日 run 数）；进程内 16 并发、单 Agent 4 并发，超限返回 `agent_error` 而非排队无限增长。

**P0 验收**
- 单聊/群聊 `@agent` 触发后能逐段收到 `agent_delta`，结束后落一条 `sender_kind=agent` 的普通消息；
- 断线重连按 `(runId, seq)` 补齐，seq 连续、无重复；最终消息可由 `afterId` 补齐；
- 未配置 AI、E2EE 会话、非成员、未绑定、超配额五种路径均返回 `agent_error` 且不产生 run/消息；
- `agent_audits` 行数与 run 状态迁移一致；仓库自检（go test / vue-tsc / oxlint / eslint / contracts）全绿。

**已知限制**
- 无工具、无审批、无沙箱隔离；Agent 只有文本能力。
- 无跨实例运行状态：run 与并发信号量都在本进程，多副本下需按会话粘性路由（与 ADR-0001 单实例口径一致）。
- 无 Markdown；长回复以纯文本呈现。
- 审计链、月度分区、agentd、MCP、端侧 Agent 均未实现。

### 13.32 Agent 审计链（P1 第一批，2026-12-15）

- **目标**：把 P0 的行级审计升级为 append-only 哈希链，能发现字段篡改、中间行删除与尾行删除；不引入外部锚定或区块链，自托管场景以「链头单独存储 + 校验接口」为边界。
- **表结构**：迁移 0044 给 `agent_audits` 加 `prev_hash` / `hash` 与 `idx_agent_audits_hash`，新建 `agent_audit_heads(agent_id PK, last_hash, last_id, updated_at)`；`ExpectedVersion` 43→44，AutoMigrate 同步。
- **追加**：`RecordAudit` 在同一事务内先 `INSERT ... ON DUPLICATE KEY` 确保链头存在，再 `SELECT ... FOR UPDATE` 锁链头；`hash = sha256(规范化 JSON{prev,runId,agentId,ownerId,conversationId,actorId,action,risk,status,inputHash,outputHash,detail,createdAt})`，写审计后更新链头。行锁让并发追加串行化，不会分叉。
- **校验**：`GET /api/agents/:id/audits/verify` 按 id 升序重算每条 hash，并核对 `prev_hash` 与链头最后 hash；返回 `{ok,count,brokenAt?}`。P0 存量空 hash 行视为链前历史跳过；改字段、删中间行、删尾行都会定位到 `brokenAt`。
- **边界**：链按 Agent 独立；链头与审计行在同一数据库，拥有 DB 写权限的攻击者可以同时改两者（本设计不承诺防有写权限的攻击者）；不做月度分区/冷存，P2 视数据量再定；哈希只覆盖审计元数据，不含 prompt/回复正文。
### 13.33 Agent 工具注册表与 OpenAI tool_calls 解析（P1 第二批，2026-12-15）

- **注册表**：`internal/agenttool` 定义工具元数据（name/description/parameters JSON Schema/risk），name 必须匹配 `^[a-zA-Z0-9_-]{1,64}$`（OpenAI tools 约束），重复注册/非法风险等级直接报错。`Definitions()` 直接产出 chat/completions 的 `tools` 数组，顺序稳定。
- **内置工具**：P1 先注册两个——`conv_search`（会话内检索，风险 read，自动执行）与 `conv_send`（以 Agent 身份发消息，风险 write，必须审批）。执行语义由 `ws` 的 Agent 运行链路按 name 分派，注册表本身不做 IO。
- **流式解析**：`ws.parseAgentSSEChunk` 同时解析 `delta.content` 与 `delta.tool_calls`（含 `finish_reason`）；`agentToolCallAccumulator` 按 `index` 聚合被拆成多个 chunk 的 `id/name/arguments`，`Calls()` 返回完整 JSON 参数供注册表校验。P1 只落解析库与单测，不改变现有 Agent 行为；工具执行、审批帧与审批卡片在 P1 第三批接入。
- **边界**：工具名与参数 schema 是模型可见的不可信输入，执行前必须按注册表校验并限制参数长度；工具输出与用户消息一样按不可信数据处理。

### 13.34 Agent 工具审批（P1 第三批，2026-12-15）

- **工具循环**：`runAgent` 由单次 SSE 改为最多 3 轮「模型 → 工具 → 模型」循环。请求带 `tools`（`internal/agenttool` 的 schema）与 `tool_choice=auto`；`parseAgentSSEChunk` 聚合 `delta.tool_calls`，assistant 消息带 `tool_calls`，工具结果以 `role=tool` + `tool_call_id` 回填。超过 3 轮以「工具调用次数过多」收尾，已产生的文本仍落最终消息。
- **审批**：`write`/`external` 工具先落 `agent_approvals`（迁移 0045），广播 `agent_tool_call` 与 `agent_approval{pending}`；触发者本人或群主/管理员通过 `agent.approve` 决策，`agent_approvals` 行锁 + 内存 waiter 唤醒 run。有效期 2 分钟，超时/取消将工具结果标为未批准并继续模型循环，工具本身绝不执行。
- **执行**：P1 内置 `conv_search`（只读，自动执行，走 `MessageStore.Search`）与 `conv_send`（写，批准后以 Agent 身份落一条普通消息，复用收件箱/outbox）。工具输出与用户消息一样按不可信文本回填模型，不直接拼进 HTML。
- **可重放**：`tool_call` / `approval` / `tool_result` 与文本增量共用 `agent_run_events` 的 seq；重连按 `(runId, seq)` 恢复审批卡片。`agent_audit_heads` 链记录 `tool.approval` / `tool.approved` / `tool.rejected` / `tool.timeout` / `tool.result`。
- **边界**：工具仍在服务端进程内执行，无 WASM 隔离（P2 `agentd` + 沙箱）；服务重启后遗留 `running` run 不会自动恢复（与 P0 单实例口径一致），审批行由 pending 超时/取消清理；P1 不做多工具并发，顺序执行。

### 13.35 Agent WASM 沙箱 agentd（P2，2026-12-15）

- **进程边界**：新增独立 `cmd/agentd`，HTTP + `AGENTD_TOKEN` Bearer 鉴权，只监听回环/内网；主服务用 `internal/agentd.Client` 调用。未配置 `AGENTD_ADDR` 时 `sandbox_echo` 不可用，内置 `conv_search` / `conv_send` 仍在主进程，避免一次性迁移全部工具。
- **执行面**：`WASMExecutor` 从 `AGENTD_WASM_DIR/<tool>.wasm` 加载 WASI 模块，stdin 是参数、stdout 是输出；每次执行新建 Runtime，`WithMemoryLimitPages`（默认 64 MiB）、`WithCloseOnContextDone`、超时 context、64 KiB 输出上限、8 路并发闸门。工具名正则 + `filepath.Abs/Rel` 双校验防路径越界；WASI 默认不提供网络与宿主文件系统。
- **审批联动**：`sandbox_echo` 在注册表中是 `external` 风险，必须经 P1 的审批卡片批准后才调用 agentd；拒绝/超时不执行。调用结果作为工具消息回给模型。
- **运维**：`/healthz` 探活、`/metrics` 导出 `agentd_tool_total/errors/active`；主服务日志只记录「沙箱执行失败」，不记录输入正文。
- **边界**：agentd 与主服务共享数据库之外的进程资源，不做跨机调度；没有模块签名/来源校验（管理员自行放置模块并重启）；没有 per-module 配额（只有进程级闸门/内存/超时）；Sabotage/多租户隔离留待 P2 后续。慢工具只占用 agentd 的并发位与主服务 run goroutine，不阻塞 Hub 的消息分发。
- **Rust + Wasmtime 试点（`agentd/`）**：同一进程边界与 HTTP 契约（`/healthz`、`/metrics`、`/v1/execute` + Bearer + 三个同名指标）用 Rust + Wasmtime 重写，作为「引入 Rust」的第一条技术栈试点：主服务零改动，`AGENTD_ADDR` 指过去即可切换，出问题整进程回退。执行面差异是有意的——模块按 mtime + 长度在进程内缓存并在启动预热（Go 版每次重编译）、超时改 Wasmtime epoch 中断（100ms 粒度，`timeout_ticks` 向上取整）、内存上限改 `StoreLimits`、编译失败清缓存不留旧模块、`proc_exit(0)` 视为成功。HTTP 层用 `tiny_http` + 一请求一线程，复刻「HTTP 不设并发上限 + 8 路闸门 + 1s 排队报忙」的语义。契约与差异清单见 `agentd/README.md`；试点期不纳入 `check-version.sh` 与发行包。

### 13.36 Agent SLO 指标（P5 第一批，2026-12-15）

- **指标**：`/api/metrics` 新增 `modernchat_agent_slo_runs_total{status="started|done|failed|canceled"}`、`run_duration_seconds`、`first_token_seconds`（两者 2026-12-18 起为直方图）、`tool_calls_total`、`approvals_total`。全部用进程内原子量累加，无用户/会话标签，避免高基数。
- **采集点**：`handleAgentInvoke` 建 run 后计 started；`finishAgentRun` 命中终态后计 done/failed/canceled 与耗时；`agentBatcher` 首个文本增量计首 token；`runAgentTool`/`runApprovedTool` 计工具与审批。
- **用途**：首 token P95、run 成功率、工具/审批频率可直接在 Prometheus/Grafana 出面板；P0 验收里的「首 token P95」从口头指标变成可观测数据，但不在本批设硬阈值。
- **直方图化（2026-12-18）**：`run_duration_seconds` 与 `first_token_seconds` 从 sum/count 升级为 Prometheus 直方图（`_bucket{le}` + `_sum` + `_count`），`metrics.hist` 手写实现、每桶一个原子计数、读侧无锁，仍未引入 `client_golang`。桶上界固定为 `0.01/0.025/0.05/0.1/0.25/0.5/1/2.5/5/10/30/60/120/300` 秒，覆盖毫秒级到 5 分钟；`_sum`/`_count` 名字不变，既有看板无需改动，`histogram_quantile(0.95, ...)` 即可算 P95。同一套机制也应用在 outbox 投递耗时（`modernchat_outbox_dispatch_duration_seconds`）。`_bucket` 按累计口径输出——写成本段计数会让分位数算错，`hist_test.go` 锁住该不变式。
- **边界**：进程内计数，多副本需按实例聚合（与 ADR-0001 单实例一致）；重启归零；直方图刻意不带 Agent/用户维度标签（高基数会撑爆 series），只给全局分位数；精确到单次 run 的耗时仍看审计表与日志。

### 13.37 端侧 Agent（P4，2026-12-15）

- **边界**：E2EE 会话继续拒绝服务端 Agent（P0 已落）；P4 改为浏览器端侧执行：解密、生成、加密都在客户端，服务端明文字节数为 0。
- **协议**：端侧回复在加密前包一层 JSON 信封 `{v:1,kind:"agent",agent:{id,name,color},text}`，仍由现有 `enc1.` 信封加密，作为调用者的普通 `chat` 消息发送。WS/REST 字段零变更；接收端解密后解析信封，渲染为 Agent 气泡。
- **流程**：用户在 E2EE 会话选择 Agent 后，prompt 以普通加密消息发送；客户端用本地已解密的历史 + prompt 调端侧模型，回复加密后再发一条 `chat` 帧。发送者本人的乐观消息保留 Agent 展示字段，服务端回显密文时不清除。
- **本地模型**：优先使用浏览器内置 AI（Chrome Prompt API / `window.ai.languageModel`）；不可用时退回确定性的本地回显，仍然不发任何网络请求。**选型结论（2026-12-15 确认）**：不随包分发 WebGPU/WASM 权重，浏览器内置 AI 即 P4 默认模型后端；WebGPU/WASM 权重作为可选后续，不阻塞 P4 验收（硬指标仍是服务端零明文）。
- **隐私**：服务端只看到 `enc1.` 密文与元数据（发送者/时间/长度）；Agent 名称、颜色、正文都在密文内。代价是服务端无法做 Agent 审计/工具审批，端侧工具与沙箱属后续。
- **零明文断言**：前端 `pushAgentEnvelope` 在发送前强制 `isCipher(wire)`，任何退回明文的路径直接失败、不发帧；`TestE2EEAgentEnvelopeStoresOnlyCiphertext`（真实 MySQL）断言消息正文原样存 `enc1.`、DB/搜索不含明文、会话预览为 `encrypted` 且内容为空。
- **限制**：端侧回复的服务端 sender 是用户账号，展示靠客户端解析信封；不支持端侧流式（一次性回复）；旧客户端会看到 JSON；服务端搜索/预览/敏感词对 E2EE 仍按占位处理；`window.ai` 可用性依浏览器/地区而变。

### 13.38 Agent 市场深链（P5 第二批，2026-12-15）

- **单一真源**：`plugins/agents.json` 保存 Agent 市场数据（id/name/description/systemPrompt/quota/deepLink），由 `scripts/sync-plugins.mjs` 原样同步到 `website/public/content/plugins/agents.json`；`index.json` 继续只放 manifest 生成的 plugins，插件市场指纹校验不受影响，`--check` 同时拦住两类漂移。
- **深链**：`/app/chat?agent-name=<名称>&agent-prompt=<系统提示词>`。`core/agentPreset.ts` 只解析与裁剪（name≤30、prompt≤4000），不导航、不落库；`ChatLayout` 消费后清掉 query（刷新不重弹）。
- **人工确认**：深链只把名称/提示词预填到 `AgentManagerDialog`，用户必须点「创建」才 POST `/api/agents`；创建后自动绑定当前会话。深链不能绕过 owner/配额/审批校验。
- **市场页**：官网 `/plugins` 页新增 Agent 区，读取 `agents.json`，展示名称/描述/提示词并生成深链；深链未登录时由登录页重定向，query 可能丢失（当前只在已登录聊天页消费）；不自动安装第三方 Agent 代码，只预填元数据。

### 13.39 MCP 外部工具源（P3，2026-12-15）

- **配置**：`MCP_SERVERS` JSON（≤64KB），每个 server 含 `name/url/token/allowedHosts/timeoutSeconds/allowPrivate/risk`。`name` 全局唯一；URL host 必须命中 `allowedHosts`；`allowPrivate` 默认关闭；`risk` 只允许 `external`/`write`，MCP 工具一律走审批。
- **协议**：`internal/mcp` 实现 Streamable HTTP 上的 JSON-RPC 2.0：`initialize`（保存 `Mcp-Session-Id`）→ `notifications/initialized` → `tools/list` → `tools/call`。响应兼容 `application/json` 与 `text/event-stream`（按 data 行聚合、按 id 取结果）。`plugin.SafeRequestFull` 复用 SSRF/请求头白名单，并新增首跳 host 校验——初始 URL 与重定向都必须命中 `allowedHosts`，白名单外域名 100% 拒绝。
- **注册**：启动时发现工具，模型可见名 `mcp_<server>_<tool>`（清洗非法字符、去重）；`agenttool.Tool` 新增 `Source/Server`，`runAgent` 使用 `Deps.Tools`（内置 + MCP）而不是每次重建内置注册表。
- **执行**：MCP 工具 risk=external/write，经 P1 审批后由 `mcp.Manager.Call` 调 `tools/call`；文本内容拼接为工具结果。失败只影响本次工具调用，作为错误结果回给模型；MCP 不可用不阻塞启动。
- **边界**：只支持 Streamable HTTP，不支持 stdio / SSE 长连接订阅；不做 MCP 资源（resources/prompts）与 sampling；不做工具级配额（进程级超时/并发由 Agent run 与 MCP 客户端 timeout 控制）；MCP server 不可用时不自动重连（重启主服务重新发现）。

### 13.40 Agent 跨会话定时任务（P5 第三批，2026-12-15）

- **表**：迁移 0046 `agent_workflows`（owner/agent/conversation/name/prompt/interval/enabled/next_run_at/last_run_at/last_error），同 owner 同名唯一，interval 5–10080 分钟。
- **调度**：`Hub.RunAgentWorkflows` 每 30s 调用 `ClaimDue`，在事务内 `SELECT ... FOR UPDATE SKIP LOCKED` 领取到期行，并立即把 `next_run_at` 推到 `now+interval`——慢 Agent 不会被重复领取；`MarkRun` 只更新 `last_run_at/last_error`。
- **执行**：任务以 owner 身份走普通 `chat` 链路落 prompt 消息（收件箱/outbox 全复用），再创建 `agent_runs` 并调用 `runAgent`；Agent 回复仍走流式、审批、审计链。会话成员失效、Agent 停用/解绑、E2EE、每日配额、并发满都会写 `last_error` 并跳过本轮，不影响其他任务。
- **交互**：REST 管理 + Agent 管理弹窗的「当前会话定时任务」列表/创建/启停/删除；写工具无人审批会在 2 分钟后超时，任务继续但工具不执行。
- **边界**：单实例进程内调度（与 ADR-0001 一致）；没有跨实例分布式锁；不保证精确到秒（30s 轮询 + 领取时推进）；任务触发与 owner 在线状态无关（消息会落库/推送）。

### 13.41 消息可靠分发 Outbox、死信重放与有界队列（2026-12-16）

- **可靠分发**：`messages`、收件箱与 `message_outbox` 事件在同一事务提交；后台 worker 用 `SELECT ... FOR UPDATE SKIP LOCKED` 领取，失败按指数退避重试，租约 2 分钟可重新领取；投递语义为至少一次，前端按 message id / clientMsgId 去重。无 outbox 的环境（集成测试/降级）走 `DispatchNow` 同步分发。
- **死信与重放**：超过 10 次重试的死信行停在 `failed`；新增 `GET /api/admin/outbox/failed`（脱敏列表，不含成员快照与插件数据）与 `POST /api/admin/outbox/:id/replay`（仅 failed 行可重放，清零计数重新入队，写审计）。
- **有界异步队列**：服务端插件事件广播与定时任务出站从裸 goroutine 改为固定 8 worker + 256 队列的有界池（`internal/bounded`），满载明确丢弃并告警，停机排空在途任务。
- **决策记录**：单实例拓扑与投递语义见 [ADR-0001](adr/0001-部署拓扑与消息投递.md)，不再引入 Redis Streams / 状态外置。

### 13.42 聊天热路径性能优化与稳定性修复（2026-12-16）

- **连接复核与幂等**：WS 连接复核按 `uid + sid + token_version` 共享 5s 缓存 + singleflight，1 万连接模型下复核查询约 2000 QPS → 250 QPS；新消息不再先查 `client_msg_id` 幂等 SELECT，改由唯一索引兜底，仅冲突时回查；单聊拉黑复用本帧成员列表，发送一条单聊消息少 2 次查库。复核 leader panic/Goexit 时 defer 回收并唤醒等待者，不再永久阻塞。
- **前端热路径**：`DisplayItemBuilder` 按稳定 key 复用 item，`ConversationRow` 隔离行更新并把排序移入 store 写入点，侧栏单消息更新成本降幅超过 80%；断线补拉先收集再单次合并；`E2EEPanel` / `AgentManagerDialog` / `AgentApprovalDialog` / `AddFriendDialog` 按需拆包（聊天路由 JS gzip 33.14 → 29.25 KB）；E2EE 密码学模块动态加载；WS 重连加 full jitter；优雅停机前发送 1001 going-away 帧。
- **E2EE 与迁移表名对齐**：`E2EEIdentity` / `E2EEConvKey` / `E2EEProtectedURL` 显式 `TableName()`，`Conversation.E2EEEnabled` 显式列名 `e2ee_enabled`，修正生产按迁移建库后的表名/列名不一致。
- **基线工具与指标**：新增 `server/cmd/wsbench` 万连接基线、`scripts/baseline-ws.k6.js`、`scripts/agent-slo-bench.mjs`；`/api/metrics` 增 outbox、Agent SLO、堆内存与 DB 池指标；实测口径见运维手册 §6.1。
- **全量记录**：见 `CHANGELOG.md` 0.14.0 与 `[未发布]`。

### 13.43 对象存储直传目标域名修复（2026-12-18）

- **根因**：浏览器直传曾把 `storage.publicBase`（CDN 加速域名）同时用作上传目标，表单 POST 打到 CDN 根路径后被拒（400 MalformedPOSTRequest / 403 AccessDenied）；6 MB 级请求在上传途中被提前拒绝时，Chrome 上报为 `net::ERR_HTTP2_PROTOCOL_ERROR`，前端按网络层失败重试 3 次仍失败。
- **修复**：`COSStorage.cosPostEndpoint` 与 `S3Storage.PresignPost` 改回对象存储源站域名（`host` / minio 默认地址），移除 `uploadBase` / `rewriteUploadOrigin`；`publicBase` 仅用于 `PublicURL` 生成读取地址，接口形状与前端代码不变。
- **不变式**：POST policy 仍带 `content-length-range` 与签名校验，不改用无长度约束的 PUT；直传失败与中转回退策略沿用 `storage.allowRelayFallback`。

### 13.45 存活 / 就绪探针拆分（2026-12-18）

- **动机**：ADR-0001「与后续改进的关系」列出 `/livez` 与 `/readyz` 拆分；原实现只有 `/api/health` 恒回 `{"status":"ok"}`，编排器只能用同一信号决定重启与摘流，数据库抖动会被误判成进程死亡。
- **实现**：`api/site/health.go` 新增 `Livez` 与 `Prober.Readyz`。存活探针不触达任何依赖；就绪探针在 2 秒超时内 ping `*sql.DB`，并按 `store.MessageOutboxStore.Backlog()` 判断积压——最早一条 `pending` 事件的 `next_attempt_at` 逾期超过 5 分钟即判 `lagging` 返回 503。
- **为什么单独查积压**：`/api/metrics` 的 outbox 统计带 60s TTL，探针拿它会在 worker 停摆后继续报健康；`Backlog()` 走一条未缓存查询，退避中（到期时间在未来）的事件按 0 处理，只有真该发却没发的事件才推高逾期。
- **降级口径**：`Outbox` 仅在 `Hub.OutboxEnabled()` 为真时注入，同步分发（`DispatchNow`）环境不消费 `message_outbox`，按积压判失败会把实例永久摘流；`DB == nil` 时 `checks.database = unconfigured` 但不算未就绪（测试/嵌入式场景）。
- **边界**：探针不做鉴权也**不走维护中间件**——维护中的实例对「摘流」仍是就绪的；`/api/health` 保留兼容旧部署与 uptime 监控。多实例下就绪只反映本实例，不聚合跨实例状态（与 ADR-0001 单副本一致）。
- **验证**：`api/site/health_test.go` 覆盖存活忽略依赖、DB 失败、积压超阈值 / 未超阈值 / 默认阈值、积压查询失败、未启用 outbox 六类分支；`go build ./...`、`go vet`、相关包 `go test` 全绿。

### 13.46 口令哈希升级到 Argon2id（2026-12-18）

- **动机**：`bcrypt`（cost 10）没有内存硬度，GPU/ASIC 上的离线爆破成本远低于内存硬哈希；并且它把 72 字节以上的口令静默截断——用户以为设了长口令，实际只有前 72 字节参与校验。
- **实现**：新增 `internal/passhash`，`Hash` 产出 PHC 字符串（`m=19456,t=2,p=1`，19 MiB / 2 轮 / 1 线程），`Verify` / `Check` 同时识别 Argon2id 与 bcrypt（`$2a$` / `$2b$` / `$2y$`），`NeedsRehash` 判断参数是否落后。全部调用点（注册、重置、SSO 建号、旧站迁移、2FA 与改密的密码再认证、站长密码校验）统一改走该包，代码里不再直接调 `bcrypt`。
- **参数取舍**：不取 64 MiB 档——登录接口虽按 IP 限流，但同时登录的用户会真正并发占内存，小内存 VPS 上 64 MiB × N 会把进程 OOM。19 MiB 已让离线爆破代价远高于 bcrypt cost 10，同时保持单次校验在几十毫秒量级。
- **在线升级**：登录成功且 `NeedsRehash` 为真时重算写回，走新增的 `UserStore.UpdatePasswordHash`（只改一列，**不** bump `token_version`）。用 `SetPasswordAndBumpTV` 会把用户所有设备踢下线，一次例行升级变成集体掉线。
- **必须配套的迁移**：`users.password_hash` 原为 `VARCHAR(60)`（bcrypt 定长 60），Argon2id 的 PHC 串约 97 字符。迁移 `0048` 放宽到 `VARCHAR(255)` 并同步模型 `size:255`；不迁移的话严格模式注册直接报错、非严格模式静默截断后永远验不过。`ExpectedVersion` 47→48。
- **时序抹平**：用户不存在时执行 `passhash.Check(passhash.Dummy(), ...)`；`Dummy()` 的口令源每次进程启动随机生成，不写死字符串——写死的值一旦被用户设成密码，"永不匹配"的前提就失效。
- **失败口径**：空串、畸形 PHC、版本不兼容一律返回 `ErrInvalidHash` 并按不匹配处理，不 panic、不回退明文比较；`m=0` / `p=0` 这类会让 `argon2.IDKey` panic 的参数在解析阶段就挡掉。
- **不变式（勿退化）**：旧站迁移仍原样保留 `$2y$` bcrypt 哈希（只是校验入口换成 `passhash`），不能改成"迁移时重算"——迁移进程拿不到旧站明文。
- **验证**：`passhash` 单测覆盖往返、盐随机、bcrypt 兼容与待升级标记、参数变更检测、10 种畸形哈希、Dummy 稳定性；`service` 的迁移单测改为断言"bcrypt 原样复制且可校验、明文转 Argon2id、空口令占位不可用空密码登录"；`go build ./...`、`go vet ./...`、`go test ./...` 全绿。

### 13.47 Web 端 UI 组件库由 TDesign 全面切换为 Naive UI（2026-12-19）

- **动机**：前几批已把按钮 / 输入 / 浮层 / 选择器等主力控件迁到自研 `Ui*`，TDesign 仅剩认证页 `TForm`、后台 `TTable`、语言/主题 `ConfigProvider`、声明式节点与图标包；但依赖本身仍在（样式全量引入、图标包独立、配置组件两套主题体系），且腾讯组件库的既定迁移目标为 Naive UI。
- **依赖替换**：移除 `tdesign-vue-next` 与 `tdesign-icons-vue-next`，引入 `naive-ui`（2.45.3）。不再引入任何 TDesign 样式文件。
- **设计令牌自有化**：新增 `web/src/assets/tokens.css`，由项目自行持有完整亮/暗两套 `--td-*` 变量（色板、字号、圆角、尺寸）。保留旧前缀是为了 600+ 处存量样式、`uno.config.ts` 映射与插件主题 API（`ui:theme` / `api.theme.apply` 只放行 `--td-*`）零改动；`components/common/naiveTheme.ts` 通过 `themeOverrides` + `darkTheme` 把 Naive UI 的通用色值对齐同一色板。
- **认证/找回表单**：`TForm/TFormItem` → `NForm/NFormItem`，规则改为 Naive 的 `FormRules`（确认密码用 `validator` 返回 `Error`），提交统一 `validate()` 后执行；紧凑布局下收紧 `NFormItem` 反馈区默认 24px 的最小高度，注册密码提示改为表单项内说明文案。
- **后台表格**：新增 `components/ui/NaiveTable.vue`（`NDataTable` + `NPagination`），兼容原有 `colKey/title/width` 列定义、具名单元格插槽、`pagination` + `page-change` 与 `row-click` 语义，后台用户/插件/服务端插件/审计与群组管理五张表零模板改写；深色/亮色表头与悬停样式改用 `.n-data-table` 选择器。
- **声明式 UI 节点**：`button/input/textarea/checkbox/switch/divider` 改用 Naive 控件（文本域走 `NInput type="textarea"`，开关文案以 `label` 包裹），`DeclarativeSelect.vue` 懒加载 `NSelect` 并在失败时回退原生 `select`；渲染器在自身异步 chunk 内包 `NConfigProvider`，语言与明暗跟随 `prefs`，不进入聊天首屏入口包。
- **配置与图标**：`TdConfig.vue` / `i18n/tdesign.ts` 改为 `NaiveConfig.vue`（仅包裹认证、后台路由）；39 个图标改为 `components/ui/icons.ts` 的本地内联 SVG（导出名不变，支持 `size` 与透传属性），零外部图标依赖。
- **文档同步**：README / AGENTS / 前端技术方案 / UI 设计方案 / 插件令牌口径（`--td-*` 仍为唯一允许插件改写的令牌前缀）一并更新，官网中文与英文镜像同步。
- **验证**：`vue-tsc --build` 通过；`oxlint` 0 警告、`eslint` 0 问题；Vitest 33 文件 309 用例全过；生产构建通过，入口 `index` chunk 5.35 KB gzip，Naive UI 仅随认证/后台/声明式异步 chunk 分包，聊天首屏入口不加载组件库。

### 13.48 三端同步开发：门禁对齐、契约一致与 E2EE 行为收敛（2026-12-19）

- **背景**：核心 `main` 推进到 `0.14.x`（扫码 `bind`、2FA、默认 E2EE、Agent 流式与工具审批），桌面端与移动端此前停留在各自旧基线；本轮按「门禁 → 文档/契约 → 功能 parity」顺序对齐三端。
- **门禁对齐**：桌面端补入与核心一致的 `AI PR Review`（Gatekeeper 0.9.2 / sensenova-6.9-flash，仅 critical 阻断）、`Merge Authorization`、`Delete Merged Branch` 工作流与 `.gatekeeper.yml` / `docs/collaboration/代码审查技能.md`；移动端审查工作流由 Gatekeeper 0.9.1 / 6.8-flash-lite 对齐到 0.9.2 / 6.9-flash。两端仓库需管理员配置变量 `DEVELOPERS` 与密钥 `GATEKEEPER_ACCESS_KEY` / `SENSENOVA_API_KEY`（值与核心一致，不进仓库文件），否则门禁 fail-closed 属预期行为，已在各自 README 记录。
- **契约一致**：三仓 WS 金样本指纹均为 `726df610…`（2026-12-15 版），desktop `contracts/ws-frames.json` 与 mobile `test/fixtures/contracts/ws_frames.json` 与核心逐字节一致。
- **能力矩阵更新**：desktop 技术栈改为 Tauri 2 + React 19 + shadcn/ui（原 Vue 3 已全量迁移），Agent 流式气泡与工具审批已实现；mobile 群管理/收藏/合并转发/通知随大分支合入，H5 E2EE 改为 WebCrypto 真加解密（原占位），扫码确认支持相机扫描；两端 E2EE 解密重试与 pending 态按核心 #181–#184 口径收敛（见《客户端接入指南》）。
- **自动合并**：三仓统一走「分支 + PR → CI/AI 审查全绿 → 原生 auto-merge squash」，AI 不手动 approve / merge。

### 13.49 Web 端移除 Naive UI：UI 层全部自有（2026-12-27）

- **背景**：13.47 把 TDesign 换成 Naive UI 只是换了个依赖来源——`NForm`/`NDataTable`/`NConfigProvider` 带来的仍是「第二套设计系统」：`naiveTheme.ts` 134 行手工对齐 `--td-*`、`AuthView` 里 `:deep(.n-form-item-feedback-wrapper)` 高度 hack，改令牌时不会自动跟随。与「新控件优先扩展 `components/ui/Ui*`，不新引组件库」的约定也不再一致。
- **第 1 批 · 声明式渲染器**（`components/declarative/`）：`NButton`/`NInput`/`NCheckbox`/`NSwitch`/`NDivider`/`NSelect` → `UiButton`/`UiInput`/`UiCheckbox`/`UiSwitch`/原生 `hr`/`UiSelect`；`textarea` 节点改原生元素 + `.mc-dtextarea`；删除 `DeclarativeSelect.vue`（原为按需加载 `NSelect` 的包装与原生降级，改用体量很小的 `UiSelect` 后不再需要）；渲染出口不再包 `NConfigProvider`，本模块不再依赖 prefs/语言包。
- **第 2 批 · 认证与找回**：`NForm`/`NFormItem` → 原生 `<form>` + 新增 `UiFormField`（字段壳只管「控件 + 错误文案」，错误字符串由调用方持有，经作用域插槽把 `invalid` 透给控件）；校验规则改为 `validators` 映射，行为对齐旧 rules（失焦校验单字段、提交校验全部、值变化清除已解决错误、切模式/切步骤清空）；`UiInput` 补 `blur` 事件（空值不触发 `change`）；认证两页不再包 `NaiveConfig`。
- **第 3 批 · 后台表格**：新增 `UiTable`（原生 `table` + `table-layout: fixed`，`colgroup` 落列宽，泛型 SFC `generic="T extends object"` 让调用方模板拿到真实行类型）与 `UiPagination`（首尾恒在、当前页两侧各 1、中间折叠，最多 7 格；用 `UiSelect` 切换每页条数）；契约与 `NaiveTable` 一致（`colKey/title/width`、具名插槽、`pagination` + `page-change`、`row-click`、`#empty`），后台五张表零模板改写；表头/悬停/数字等样式从 `.n-data-table` 选择器搬进组件自身。
- **移除**：`naive-ui` 依赖（21 个传递包）、`NaiveConfig.vue`、`naiveTheme.ts`、`naiveTheme.test.ts`、`NaiveTable.vue`。
- **度量**（`npm run build`，与第 2 批产物对比）：`AdminView` chunk 579.82 kB → **106.00 kB**（gzip 154.64 → **24.35 kB**）；全站产物原始 1633.2 kB → **1171.2 kB**，gzip 503.8 kB → **377.5 kB**（-126.3 kB）。聊天首屏入口不受影响（组件库此前已全部下沉到懒加载路由）。
- **验证**：`vue-tsc --build` 通过；`oxlint`/`eslint` 无问题；Vitest 398 用例（新增 `UiTable.test.ts` 6 例，覆盖插槽/字段两条单元格路径、空态、加载态、分页事件、行点击）；产物中已无 `n-data-table`/`n-form-item`/`n-pagination` 特征串。
- **回滚**：三批各自独立提交，可单独 revert；`UiTable` 保留 `NaiveTable` 的全部契约，回滚任一批不影响其余。

## 14. 重构路线图与阶段记录（2026-12-21 起）

本节是结构性重构的唯一真源：体检结论、优先级、阶段划分、每阶段的验证与回滚口径。**重构只改结构，不改对外契约**——REST 形状、WS 帧、数据库结构在这条线上不动；需要动契约的改动走《后端需求规格》的常规流程，不并入重构。

### 14.1 体检结论（可复现的度量）

规模（`find <dir> -name '*.go' | xargs wc -l`、`wc -l`，均含测试）：

| 区域 | 行数 | 备注 |
|---|---|---|
| `server/` | 63,114 | Go；`internal` 占约 5.96 万（`service` 17,174 / `api` 14,572 / `store` 7,587 / `ws` 7,293） |
| `web/src/` | 50,839 | Vue SFC + TS |
| `website/` | 少量 | 官网，无组件库，结构稳定，暂不纳入 |

超长文件（单一文件承担 3 类及以上职责，是后续拆分的首选目标）：

| 文件 | 行数 | 混住的职责 |
|---|---|---|
| `web/src/views/admin/AdminView.vue` | 4,176 | 8 个后台 tab、表格、批量对话框、轮询与表单状态 |
| `web/src/stores/conversations.ts` | 2,227 | 221 个局部状态 + 拉取/合并/回填/本地缓存 4 类副作用 |
| `web/src/views/settings/SettingsView.vue` | 2,046 | 全部设置分区 + 校验 + 提交 |
| `web/src/core/network/endpoints.ts` | 1,204 | 23 个 api 对象 + 40 余个 interface |
| `server/internal/service/updater.go`（重构前） | 1,833 | 模式判定、版本比较、Release 查询、解包替换、重启编排 |
| `server/internal/ws/dispatch.go`（重构前） | 1,191 | 上行限流、帧路由、聊天链路、轻操作、推送、成员校验 |
| `server/internal/store/conversation.go` | 1,202 | CRUD + 成员 + 邀请 + 偏好 + 列表视图 + 系统会话 |
| `server/internal/router/router.go` | 731 | 231 条路由集中注册 |

结构性问题（按优先级排列，证据均为重构前状态）：

- **P0-1 分层倒挂与目录语义重复**：`web/src/core/network/http.ts` 反向 `import '../../api/uploadWithProgress'`，而 `web/src/api/` 当时只剩这一个模块——`core` 依赖 `api` 与既定的「core 是底层、上层单向依赖」相反，且两个目录表达同一层语义。
- **P0-2 重复实现**：`formatDuration` 在 `composables/format.ts` 与 `components/call/logic.ts` 各写一份，口径不同（`format.ts` 四舍五入并夹取负数，`logic.ts` 直接取模，小数秒会渲染成 `00:59.6`）。
- **P0-3 超长文件**：上表前两条后端文件（`updater.go` / `dispatch.go`）已到「改一处要通读两千行」的程度；同包内按职责拆文件是零行为变更的低风险动作，且能立刻降低后续改动的阅读成本。
- **P1-1 文档与代码漂移**：《前端技术方案》把 `web/src/features/{chat,contacts,settings}` 定义为业务层并要求「新文件直接落 `features/<模块>/`」，但仓库内只有 3 个 README，零实现文件；存量仍全在 `components/chat/*`。两套说法并存比任选其一更糟。
- **P1-2 IndexedDB 样板重复 4 份**：`stores/messageCache.ts`、`composables/uploadCache.ts`、`composables/videoPosterCache.ts`、`stores/e2ee.ts` 各自实现 open / `onupgradeneeded` / `onversionchange` / 失败降级，四份的降级分支不一致（有的 catch 打开失败，有的只判 `indexedDB` 是否存在）。
- **P1-3 接口测试覆盖不均**：`server/internal/api/plugin/`、`server/internal/api/user/` 无测试文件；后台 4,176 行前端只靠 `AdminGroupsPanel` 与 5 个 Go 测试兜底。
- **P2-1 状态与视图巨型化**：`conversations` store 与 `AdminView.vue` 的耦合方向是「视图直接读写 store 内部数组」，缺一层可单测的纯逻辑。
- **P2-2 注册表单体**：`router.go` 731 行集中注册 231 条路由，定位某个接口要全文搜索。
- **P2-3 响应封装口径混用**：`api` 层 233 处直接 `c.JSON` 与 738 处 `httpx.*` 并存。

### 14.2 目标与非目标

目标：单文件职责单一（新代码 ≤ 800 行为目标，存量逐步逼近）；同一语义只有一处实现；目录语义唯一；可读性与可维护性提升，**性能不退化**（拆分不引入新分配、不改热路径顺序）。

非目标：不改 REST / WS 契约与数据库结构；不引入新依赖或替换框架；不做纯格式重排；不为了「分层好看」把 `handler → store` 的既有捷径改成绕行 `service`（`AGENTS.md` 已把两层都列为合法路径）。

### 14.3 优先级、验证与回滚

| 变更 | 优先级 | 风险 | 验证 | 回滚 |
|---|---|---|---|---|
| 同包文件拆分（`updater` / `dispatch`） | P0 | 低（函数体逐字节保留） | `gofmt -l` / `go build` / `go vet` / 包级 `go test` | 单文件级 `git revert` |
| 前端分层归位（`uploadWithProgress`） | P0 | 低 | `vue-tsc` / 相关 vitest | `git revert` |
| 重复实现归并（`formatDuration`） | P0 | 低（口径变化仅影响小数秒） | 新增回归断言 + 全量 vitest | `git revert` |
| 补测试（版本比较/资产挑选） | P0 | 无（只加测试） | `go test -run` 定向 | 删除文件 |
| IndexedDB 公共封装 | P1 | 中（触碰本地缓存与密钥库） | 各缓存既有测试 + 新单测 + 手工冒烟 | `git revert` |
| `features/` 目录收敛 | P1 | 中（大量 import 变更） | `vue-tsc` + 全量 vitest + 手工冒烟 | 按目录回退 |
| `AdminView` 拆 tab 组件 | P2 | 中高（UI 行为） | 逐 tab 手工回归 + 截图比对 | 按 tab 回退 |
| `router.go` 拆注册表 | P2 | 低 | `go build` + 路由清单比对（231 条不变） | `git revert` |

所有变更都必须满足：对外契约零变更（`contracts/` 金样本指纹不变）、`gofmt` / `go vet` / `vue-tsc` / 全量测试绿。

### 14.4 分阶段实施

- **阶段 1（结构整理，已完成，见 14.5）**：P0 三项。目标是先把「两千行文件」和「倒挂依赖」清掉，让后续改动有可读的落点。
- **阶段 2（去重与下沉）**：抽 `web/src/core/storage/idb.ts` 统一四个 IndexedDB 用法；把 `conversations` store 的纯逻辑（合并、排序、回填判定）继续外移到可单测模块；为 `api/plugin`、`api/user` 补契约测试（handler + store 打桩）。
- **阶段 3（目录收敛 + 后台拆分）**：二选一终结 `features/` 双轨——按《前端技术方案》执行迁移（`components/chat/*` → `features/chat/`），或反向修订文档删除 `features/` 说法；随后按 `AdminSettingsPanel` / `AdminGroupsPanel` 的既有先例把 `AdminView` 拆成每 tab 一个组件。
- **阶段 4（后端注册表与响应口径）**：`router.go` 按域拆成多个注册函数（路由条数不变）；统一 `api` 层响应封装，`c.JSON(gin.H{...})` 收敛到 `httpx`。

阶段之间不做「顺手重构」：每个阶段按独立提交单元推进（可同分支连续提交，也可单独分支 + PR；前一阶段 PR 未合并时以后者为主），阶段末更新本节记录，保证任一阶段可单独回滚。

### 14.5 阶段一实施记录（2026-12-21）

- **`service/updater.go` 1,833 行 → 7 个文件**：`updater.go` 462（类型、构造、能力与模式、`Status`、版本比较）、`updater_release.go` 246（`Check` / GitHub 请求 / 资产挑选）、`updater_run.go` 236（两种模式的统一执行入口）、`updater_archive.go` 419（解包、替换、目录交换）、`updater_source.go` 278（一次性克隆工作区与源码构建）、`updater_restart.go` 148（重启与 `beforeRestart`）、`updater_exec.go` 105（`log`/`run`/`gitOutput` 等执行与文件小工具）。同包拆分，函数签名与函数体未改写。
- **`ws/dispatch.go` 1,191 行 → 5 个文件**：`dispatch.go` 249（限流桶、`clientFrame`、`Dispatch` 路由、错误帧与 `messageFrame`）、`dispatch_chat.go` 341（chat 上行链路与内容校验）、`dispatch_topic.go` 283（typing / read / recall / delivered / edit / reaction）、`dispatch_push.go` 183（离线推送收集与固定 worker 池）、`dispatch_guard.go` 172（连接级复核与成员校验）。
- **前端分层归位**：`web/src/api/uploadWithProgress.ts` → `web/src/core/network/uploadWithProgress.ts`（含测试），`core/network/http.ts` 的引用由跨层相对路径改为同目录；`web/src/api/` 目录随之消失，`core/network` 成为网络层唯一入口。
- **时长格式化归并**：删除 `components/call/logic.ts` 的第二份实现，改为从 `composables/format` 再导出，通话计时与语音时长从此同一口径；新增回归断言（`59.6` → `01:00`、`-3` → `00:00`）。
- **补齐版本逻辑测试**：新增 `server/internal/service/updater_version_test.go`，表驱动覆盖 `compareVersion`（11 例，含对称性校验）、`versionParts`（6 例）、`pickReleaseAsset`（5 例，含架构/系统不匹配与空列表）。这三个函数此前无直接测试，而它们决定「有没有更新、下载哪个包」。
- **完整性校验方式**：拆分后用脚本按「非空行多重集」比对重构前后内容，确认除新增的 `package`/`import` 头之外逐行一致，杜绝机械拆分时漏掉无引用函数。
- **验证**：`gofmt -l` 干净、`go build ./...` / `go vet ./...` 通过、`go test ./internal/ws ./internal/service` 通过、全量 `go test ./...` 通过；前端 `vue-tsc --build` 通过、`oxlint` 0 警告、Vitest 38 文件 358 用例通过；`contracts/` 指纹未变（未触碰契约）。
- **回滚**：本阶段无数据与契约变更，任一文件可单独 `git revert`；拆分文件与新增测试均为独立提交单元。

### 14.7 性能优化记录（2026-12-21）

**前端消息合并（`stores/messageMerge.ts`）**

- **问题**：`mergeServerPage` 每收到一批服务端消息都要做四遍全表操作——`new Set(list.map(id))`、`new Map(filter(clientMsgId))`、`list.sort()`、`rebuildMsgIndex()`（整表重建 Map）。会话缓存上限 800 条，群聊高峰每秒十余批时，这四遍全表都在主线程上跑，表现为滚动掉帧；每发一条消息的乐观确认也走同一条全表路径。
- **改法**：把「去重 / 确认 / 排序 / 裁剪」抽成纯函数 `mergeServerMessages`，语义不变（已落库升序 + pending 在后 + 按 clientMsgId 确认），实现改为：去重与 pending 匹配复用 store 已有的 `msgIdx` / `msgByClient`（O(1)）；只对「本批新增的那一小撮」排序后与已有序段做两路归并（`O(n + k log k)`）；返回新增/命中/被裁三组，索引改为增量维护。唯一退回全表排序的情形是多端乱序回执（服务端 id 小于本地最大值），行为与旧实现一致。
- **不变式防御**：实时帧的直插路径（收到自己的回显、Agent 流式收尾）会直接往列表末尾 `push`，列表中可能出现「已落库 → pending → 已落库」或前缀失序。合并前会扫一遍已落库前缀并校验其有序性，把夹在 pending 之后的正 id 消息收进归并段（否则会当成 pending 段过滤掉、消息凭空消失）；前缀失序或回执 id 小于本地最大值时退回整表排序，行为与旧实现一致。
- **基准**（`web/src/stores/messageMerge.test.ts` 内置对照，对照方为重构前的算法并包含其索引整表重建成本，300 轮取均值）：
  - 800 条已加载 + 每批 20 条新消息：0.101ms → 0.017ms/次，**6.08x**
  - 800 条已加载 + 1 条乐观确认（每次发送都会走）：0.076ms → 0.011ms/次，**6.84x**
  （未加不变式校验时为 8.37x / 8.74x；用约 1.3 倍的时间换「任何写入口弄乱顺序都不会丢消息」。）
- **不变的部分**：E2EE 解密回填、会话预览回填、缓存落盘节奏、`hasMore` 判定全部保持原语义（同一函数内逐行保留），仅顺序与索引维护方式改变。
**前端会话侧栏排序（`stores/conversationOrder.ts`）**

- **问题**：每条消息都会经由 `reorderConversation` 把有序数组 `slice()` 一份、插入、再赋回 `shallowRef`。活跃会话通常已在顶部或位置稳定，等于每条消息都换一个新数组，侧栏 v-for 每次都要对整张列表（500 个会话规模）重新 diff 一遍。
- **改法**：新增 `isConversationInPlace` / `reorderConversationList`——数组本身有序，只需比较左右邻居即可判断「位置没变」；位置未变返回 `null`，store 据此**不复制、不赋值**，Vue 也就不会收到新的数组引用。真要越过别的会话时才复制并重排，未变化的会话引用保持稳定，行组件可跳过更新。系统会话（type 3）直接视为就位。
- **基准**（`conversationOrder.test.ts` 内置对照，500 个会话、顺序不变连续 1000 帧）：1.8µs → 0.2µs/帧，**8.1x**；另有确定性用例断言「100 帧全部返回 `null`」，即 0 次数组替换、0 次整表 diff。

**前端本地消息搜索（`stores/localSearch.ts`）**

- **问题**：搜索是「每敲一个字扫一遍」的路径。原实现在循环里对每条消息调用 `content.toLowerCase()`——2 万条消息敲 5 个字就是 10 万次临时字符串分配，全部在主线程；更浪费的是单会话搜索也调 `loadAllCachedMessages()` 把整个 IndexedDB 缓存库 `getAll` 出来再按前缀过滤（几万条消息的副本都要读取 + 反序列化，还用 `readwrite` 事务挡住同库的缓存写入）。
- **改法**：新增 `stores/localSearch.ts`。`contentMatches` 按消息 id 缓存小写正文，并以「内容字符串引用」判断是否失效（编辑、解密回填、重新拉取都会换新字符串），缓存上限 2 万条、超出整表清空，避免长会话无限占内存；`searchableMessage` 把「已落库 / 未撤回 / 非 pending / 文本 / 非密文」的可搜索口径集中一处（原先内存列表与缓存两处各写一份）。单会话搜索改读 `loadCachedMessages(scope, convId)` 的单条记录，全局搜索仍读全量并复用 5 秒 TTL。
- **基准**（`localSearch.test.ts` 内置对照，2 万条消息逐字输入 5 个关键词，20 轮均值）：12.9–13.3ms → 6.0–6.1ms/次，**2.15–2.22x**。
- **数据量**：单会话搜索读取的缓存记录从「整个缓存库」降到 1 条；按 50 个会话 × 800 条缓存计，约 4 万条 → 800 条。

- **顺带修掉三个旧缺陷**：同一批里重复下发同一个 id 会被插入两条；裁剪后 `maxIdByConv` 会被重建为更小的值（现在保持单调，已读水位不会回退）；直插到 pending 之后的正 id 消息在旧实现的整表排序下能归位，而只做归并会丢，现由不变式防御覆盖。

### 14.6 阶段二记录（进行中，2026-12-21）

已完成：

- **`web/src/core/network/endpoints.ts` 1,204 行 → `endpoints/` 目录**：`types.ts`（552 行，全部接口与类型集中一处）、`auth.ts`（106）、`user.ts`（24）、`chat.ts`（171）、`agent.ts`（37）、`plugin.ts`（83）、`admin.ts`（179）、`site.ts`（39），`index.ts` 作为 barrel 统一再导出，业务侧 `@/core/network/endpoints` 导入路径不变。跨域私有辅助函数（`agentPath` / `convAgentPath` / `workflowPath`）随其调用方归入 `agent.ts`，类型文件只留声明。
- **补 `ws` 纯函数用例**：`resolveMentions`（非成员/自己/0/重复/20 人上限）与 `hitBlockedWord`（空词表、空串条目、大小写）此前无直接测试，二者分别决定 @ 提醒的收件人与敏感词拦截结果。
- **本地校验对齐 CI 严格档**：`gofmt -l .` 改为整仓检查、补跑 `staticcheck`（与 CI 同为 0.8.2）与 `go test -race`，均无问题。
- **补 `api/plugin` 纯函数用例**：`decodeStringList`（空/空白/非法 JSON/类型不符）、`jsonSetEqual`（顺序无关、数量与元素差异、重复元素）、`validPluginDataKey`（空/边界/汉字按字符计）。该包此前没有任何测试文件，而三者分别决定依赖列表解析、权限变更是否写审计、插件数据键是否合法。
- **补 i18n 键一致性守卫**：`web/src/i18n/parity.test.ts` 递归扁平化 `zh-CN.ts` / `en-US.ts`，断言两边叶子键与分组路径集合完全相等，并附「扁平化结果非空且含已知键」的自检防止空集合假通过。此前「新增文案两边同步加键」只是约定，漏加只会表现为切换语言时静默回退，属于上线后才能发现的缺陷。
- **`server/internal/store/conversation.go` 1,202 行 → 7 个文件**：`conversation.go`（132，类型与基础读写）、`conversation_member.go`（256，成员/角色/禁言/踢人）、`conversation_prefs.go`（182，收件箱与偏好、已读水位）、`conversation_invite.go`（52，邀请令牌）、`conversation_single.go`（90，单聊组合键与去重创建）、`conversation_view.go`（365，列表视图的分页/预览/成员数组装）、`conversation_system.go`（175，系统会话与默认群）。同包拆分，函数体未改写，非空行多重集比对确认无增删。
- **补会话规则测试**：`IsPublicGroup`（nil、单聊、无名字、名字不同、默认群）与 `CanBypassMuteAll`（群主/管理员放行、普通成员在普通群不豁免、成员行缺失不豁免）。后者是「全员禁言」的豁免判定，判错等于给普通成员开后门，此前只有查库分支被间接覆盖。
- **根 `.gitignore` 补 `*.tsbuildinfo`**：`web/.gitignore` 有该规则、官网侧没有，跑 `vue-tsc --build` 会留下未跟踪产物。
- **IndexedDB 打开逻辑收敛到 `web/src/core/storage/idb.ts`**：`messageCache` / `uploadCache` / `videoPosterCache` 原先各写一份 open + 升级 + 降级，且行为不一致——`uploadCache` 把「打开失败」的 null 永久缓存住（一次瞬时失败整场缓存失效）、也不处理版本变更，另两处则有。统一为 `createIdbOpener`：无 `indexedDB` / open 抛错 / `onerror` / `onblocked` 一律降级为 null 且**不缓存失败**（下次重试）；`onversionchange` 主动关库并清空连接；升级回调由各缓存提供，只负责建 store。新增 `idb.test.ts` 6 例覆盖这些分支。密钥库 `stores/e2ee.ts` 刻意不接入——它与缓存按库名隔离，清空缓存不能碰密钥。

阶段一的教训已并入校验流程：首轮 PR 的 CI 因 `updater_version_test.go` 缺文件尾换行在 `gofmt` 步骤失败——本地当时只按包目录检查，未跑 CI 同款的整仓 `gofmt -l .`。

待做（按 14.3 的风险口径逐步推进）：

- `api/plugin`、`api/user` 的 handler 契约测试（复用 `api/admin` 的 `database/sql/driver` 打桩手法）。打桩实现目前是 `api/admin` 的包内私有代码，直接复制会制造新的重复——先把它提到 `internal/dbkit`（或同类测试辅助包）再复用，是本阶段的前置动作。
- `conversations` store 的纯逻辑继续外移到可单测模块。

### 14.8 后端请求面性能记录（2026-12-23）

阶段一/二处理的是结构（拆文件、归位分层），本阶段处理**每请求固定开销**：不发新请求也省不掉的那部分 CPU，乘以 QPS 就是实打实的成本。全部改动零契约变更、零迁移，可用 `git revert` 单独回滚。

**1. JWT 校验快路径（`middleware/jwt_fast.go`）**

- **问题**：`ParseToken` 在**每一条已认证请求**上执行（REST Auth、`/uploads` 媒体鉴权、WS 握手），此前统一走 `golang-jwt` 的通用解析器：头部按 JSON 解码后按 `alg` 反射选算法，claims 解到 `map[string]any`（每字段一次装箱 + `float64` 转换）。`/uploads` 本身只有几十微秒，这部分是纯粹的固定开销。
- **改法**：本项目只签发一种 token（`HS256` + 固定五字段）。以「头部段与规范头 `{"alg":"HS256","typ":"JWT"}` 逐字节相等」作为适用范围判定，命中后自己完成 base64 解码 → `hmac.Equal` 常数时间比较 → 一次结构化 JSON 解码；头部不是规范形态（如其它工具签发的带 `kid` 的 token）原样回退通用解析器，兼容性零损失。
- **安全性**：只接受 `HS256`，头部段逐字节比对直接排除 `alg:none` / `alg:RS256` 混淆；`uid` / `exp` 用值类型并显式拒零值、`tv` 用指针区分「缺失」与「值为 0」，缺字段即判非法（通用解析器对缺失字段会静默取零值）；`exp` 语义与库一致（`now >= exp` 过期）。
- **基准**（`BenchmarkParseToken` vs `BenchmarkParseTokenViaLib`，`-cpu=1 -count=3`）：8.0–8.3µs / 2824B / 59 allocs → 3.9–4.4µs / 1600B / 17 allocs，**约 2.1x**。

**2. 限流键表去掉全局互斥锁（`middleware/limiter.go`）**

- **问题**：`LimiterStore` 用「一把 `sync.Mutex` + 普通 map」，而所有限流点（登录/注册/找回按 IP、发消息按用户、插件安装按用户、Web Push 等）共用这把锁——同一时刻只有一个 goroutine 能查桶。键表越大、并发越高越慢，8 核下 256 个不同 key 的 `ns/op` 反而比单核高 1.9 倍（互斥锁在核间往返）。
- **改法**：`items` 换 `sync.Map`，条目的最后访问时间换成原子纳秒时间戳，读路径完全不取锁；只有「首次建桶」和「有界淘汰」走 `insertMu`。额外用原子 `count` 维护条目数（`sync.Map` 没有 `Len`），并在测试里断言「计数与实际条数不漂移」——淘汰判定依赖它。
- **不变式**：有界（10 万键）与淘汰语义不变——先清 30 分钟空闲，仍超限才按最后访问时间淘汰最旧 10%，绝不随机删（否则攻击者可靠键洪水重置自己的配额）；并发首次请求仍只建一个桶（双重检查在 `insertMu` 内）。
- **基准**（`BenchmarkLimiterAllow` 与重构前实现在同一进程内 A/B，256 个 key，`-cpu=1,4,8`）：旧 101 / 151 / 190 ns，新 115 / 50 / 29 ns——单核略差约 14ns（`sync.Map` 的代价），4 核 3.0x、8 核 **6.5x**，且随核数继续下降。

**3. 上行链路少一次数据库往返（`store.MemberWithConversation`）**

- **问题**：chat / edit / delivered 都必须先判成员、再判会话属性（是否系统会话 / 全员禁言 / 是否单聊），原实现是 `MemberOf` + `ByID` 两次点查。`delivered` 是**逐消息逐读者**触发的高频帧，每条消息的每个接收者都要多付一次往返。
- **改法**：新增 `ConversationStore.MemberWithConversation`，用一次 `conversation_members JOIN conversations` 取回成员行 + 会话定位字段（type / name / mute_all / owner_id / e2ee_enabled，**不含** avatar 与 announcement）；`memberForFrame` 改为返回 `(成员行, 会话, ok)`，三条上行链路与 `requireMember` 统一走它。会话行只回填定位字段，调用方不能拿它 `Save` 落库。
- **基准**（`tests/integration/perf_bench_test.go`，`-tags integration`，真实 MySQL 8.0.19，200 人群）：两次点查 5.02ms / 218 allocs → 一次 JOIN 1.97ms / 111 allocs，**2.55x**（绝对值包含本机 MySQL + GORM 的开销，比例才是结论；本机临时实例上测得的比例略低，约 1.76x）。
- **验证**：`tests/integration` 全套 17 个用例通过（含 `TestFullChatFlow`、`TestGroupAdminAndMute`、`TestMessageEditReactionSearch`、`TestUnreadReadAndDeleteFlow`），覆盖 chat / edit / 全员禁言 / 送达回执路径。

**回归护栏**

- `BenchmarkParseToken` / `BenchmarkParseTokenViaLib`（`internal/middleware/jwt_fast_test.go`）
- `BenchmarkLimiterAllow` 的 `same-key` / `distinct-keys` 两个子基准（`internal/middleware/limiter_bench_test.go`，用 `-cpu=1,4,8` 看是否又回到全局串行）
- `BenchmarkMemberLookup`（`tests/integration/perf_bench_test.go`，需真实 MySQL）
- 安全口径的测试同步扩写：`TestParseTokenFastPathIsApplicable`（规范头一旦变化会失败并提示更新常量）、`TestParseTokenFastPathMatchesLib`（快慢路径差分）、`TestParseTokenFastPathRejects`（空 token / 段数不对 / 篡改载荷 / `alg:none` / 过期 / 缺 `uid`·`tv`·`exp` / `nbf` 未到 / 错误密钥 / 空密钥）、`TestParseTokenFallsBackForNonCanonicalHeader`；限流侧保留「淘汰最久未访问」「键表有界」「并发只放行突发数」三条。

**未做（有意）**：`metrics` 的每请求 `RWMutex` 计数、`Logger` 中间件的 `slog` 属性切片、`ws.Dispatch` 的 `json.Unmarshal` 都还能再压，但单次成本都在 100ns 量级，相对一次数据库往返可以忽略，且改动面与其收益不成比例；等有真实 CPU profile 指向它们时再动，避免凭猜测改写正确性敏感的代码。

### 14.9 后端请求平面固定开销（2026-12-28）

§14.8 结尾点名的三项里，`metrics` 的每请求 `RWMutex` 与 `Logger` 的 `slog` 属性切片在本轮处理了。起因是把「不含业务 handler 的完整中间件链」单独拿来量（`BenchmarkPlaneFull`）：空 handler 也要 29 allocs / 1.7KB，CPU profile 里 Logger 与 RequestID 是主要来源——它们不随业务量变，但乘以 QPS 就是固定成本。零契约变更、零迁移，可用 `git revert` 单独回滚。

**1. Logger：`slog.Attr` + `LogAttrs`，去掉 `[]any` 装箱与二次切片（`middleware/logger.go`）**

- **问题**：`attrs := []any{...}` 每个请求分配一次，`request_id` 要插到最前又走 `append([]any{"request_id", id}, attrs...)` 复制一次；数字还要装箱成 `any`，`slog.Log` 再逐个转回 `Attr`。
- **改法**：栈上 `[10]slog.Attr` + `slog.Default().LogAttrs`，一次装配零额外切片；字段、顺序、级别判定与慢请求标记逐字不变（新增 `TestLoggerAttrsOrderAndFields` 锁字段与顺序、`TestLoggerWithoutRequestID` 锁「没有关联 ID 时不留空字段」）。
- **基准**（`BenchmarkLoggerAttrs` vs `BenchmarkLoggerAnyArgs`）：4.9–5.3µs / 656B / 3 allocs → 2.8–3.1µs / 80B / 1 alloc，**约 1.6–1.75x**。

**2. 指标计数表去全局读写锁（`metrics/metrics.go`）**

- **问题**：`ObserveHTTP` 与 `ObserveHTTPLatency` 每个请求各拿一次 `RWMutex.RLock`，且与 `/api/metrics` 的渲染互斥——与 §14.8 已改的限流键表同款问题。
- **改法**：`httpCounts` / `latencies` 换 `sync.Map`，读路径只 `Load` + 原子自增；`insertMu` 只保护「首次建 series」（每个 series 一生一次），`latencySeries` 原子计数维持 512 条上限与 dropped 语义（超限仍丢弃新序列并计数，不随机淘汰）。渲染侧改为 `Range` 取键后排序，输出逐字不变。
- **基准**（`BenchmarkObserveHTTPLatency` vs `BenchmarkObserveHTTPLatencyLegacy`，`RunParallel`）：`-cpu=4` 下 202–212ns → 132–163ns，**约 1.4x**；单核持平（`sync.Map` 的读路径优势要跨核并行才显出来）。

**整体**（`BenchmarkPlaneFull`，空 handler + 完整中间件链）：29 allocs / 1738 B → 24 allocs / 1498 B；剩余开销里 Logger 的 `slog` 文本格式化仍是大头（占请求平面约三分之一），要再压得换 handler，不在本轮范围。

**试过但撤回：RequestID 批量取随机（`middleware/requestid.go` 保持原样）**

profile 里 RequestID 也是请求平面的主要开销之一（约 16%），试过两种批量方案，都不划算：

- **共享缓冲 + 互斥锁**（一次 `crypto/rand.Read` 取 512 字节切 32 个 ID）：单核 365–397ns → 178–224ns 看着是 2x，但 `RunParallel` 下 4 核 293ns、8 核 343ns，反而慢于逐请求取（4 核 140ns、8 核 101ns）——全局锁把并行请求串起来了，是净回退。
- **`sync.Pool` 分块**（每 goroutine 一小把 128 字节，无全局锁）：单核 311–316ns vs 375–390ns（约 1.2x），4 核 116–153ns vs 120–138ns 打平，还多一次堆分配。

结论：Go 1.24+ 的 `crypto/rand` 已是进程内 DRBG（逐请求 100–400ns，随核数扩展），批量取的收益来自「省掉它的锁」，而任何共享缓冲都会把这份锁换个地方放回去。保持逐请求 `crypto/rand.Read`，只补一条并发唯一性用例（`TestNewRequestIDConcurrent`）。

**回归护栏**

- `BenchmarkPlaneFull` / `BenchmarkPlaneNoLogger`（`internal/middleware/plane_bench_test.go`）：全链路固定开销（空 handler + 完整中间件链）
- `BenchmarkLoggerAttrs` / `BenchmarkLoggerAnyArgs`（`internal/middleware/plane_bench_test.go`）
- `BenchmarkObserveHTTPLatency` / `BenchmarkObserveHTTPLatencyLegacy`（`internal/metrics/observe_bench_test.go`，用 `-cpu=1,4` 看是否又回到全局串行）
- 语义护栏：`TestLoggerAttrsOrderAndFields` / `TestLoggerWithoutRequestID`、`TestNewRequestIDConcurrent`（16 goroutine × 200 个 ID，`-race` 下无重复无竞态）；指标侧沿用既有用例（series 上限、并发不丢计数、渲染排序与格式）。

**仍未做（有意）**：`ws.Dispatch` 的 `json.Unmarshal`、`SecurityHeaders` 的 `Header().Set` 规范化扫描（profile 里占请求平面约 8%，但改成直写 header map 会牺牲安全头的可读性与可测性）——等有真实 CPU profile 指向它们时再说。


### 14.10 阶段三：后台 tab 拆分（2026-12-29）

`AdminView.vue` 4,176 行 → **3,283 行**（本批先拆自包含面板；`users` / `updates` 见下一批）：

- **抽出的 4 个面板**（各自持有状态、加载、列定义与 scoped 样式；父组件按页签 `v-if` 挂载，组件 `onMounted` 自加载）：
  - `AdminInvitesPanel.vue`（注册邀请码：批量生成 / 停用启用 / 复制 / 过期与用尽判断）
  - `AdminAuditsPanel.vue`（操作审计：分页 + 动作名中文化；`defineExpose({ reload })` 供父组件写后刷新）
  - `AdminPluginsPanel.vue`（用户插件聚合：全局下架 / 强制卸载）
  - `AdminServerPluginsPanel.vue`（服务端插件：manifest + wasm 安装 / 启停 / 卸载）
- **父子通信只剩两个事件 + 一个计数**：面板用 `count` 事件回传条数（面板标题「共 N 项」），`written` 事件告知父组件做写后刷新（概览统计 + 审计 reload）。`switchTab` 因此只剩 settings / updates 两段——这两块仍与父组件共享 `updateStatus` 与轮询，留到下一批一起拆。
- **`confirmDialog` 上提为 `views/admin/confirmDialog.ts`**：原先只在 `AdminView` 内定义，拆出后 `AdminPluginsPanel` 与角色调整共用同一实现。
- **删掉 46 条死 CSS 规则**（约 240 行）：`AdminSettingsPanel` 上提后残留的 `.mc-settings__textarea` / `.mc-ops__*` / `.mail-template-*` / `.settings-skeleton` 等，以及随面板迁走的 `.mc-invites__*` / `.mc-serverplugins__*`。父组件 scoped 样式本来就命不中子组件内部，这些规则在拆分前已经不生效。
- **行为保持**：各面板进入页签才请求（与原 `switchTab` 懒加载一致）；差异是重新进入页签时列表回到第 1 页、筛选条件重置（面板随 `v-if` 卸载），与既有的 `AdminGroupsPanel` 先例一致。
- **验证**：`vue-tsc --build`、`oxlint` / `eslint` 0 报警、`vite build` 通过、Vitest 46 文件 433 用例通过。
- **仍未拆**：`users`（表格 + 筛选 + 详情/封禁弹窗 + 角色调整/重置密码）与 `updates`（在线更新 + GitHub 配置 + 开机自启）。



### 14.11 AI PR 审查与 CI 提速（2026-12-30）

- **背景**：PR 从推送到合并主要卡在两段——`后端（Go）` job（约 5 分 20 秒）与 AI PR Review 的 Gatekeeper 模型推理（2~4 分钟，返工时更长），且 `Auto Merge` 要等审查结束才调度。
- **Go CI 缓存修复**：`server` job 与 `release.yml` 的 `actions/setup-go` 显式指定 `cache-dependency-path: server/go.sum`（仓库根没有 go.sum，此前每次 `Restore cache failed` 导致模块与构建缓存冷启动；实测 `go vet` 87s→19s，后端 job 约 5 分 20 秒→3 分半）；MySQL health-interval 5s→2s。
- **AI PR Review 增量审查**：上次结构化审查通过（评论记录的 head 上 `Gatekeeper` / `gatekeeper` 两条 check 全部 success）且 head 有变化时传 `GATEKEEPER_INCREMENTAL=true`，只审上次 head..当前 head；上次有 critical / 执行异常 / 取消时仍全量重审。重试判定改看 `--json` 的 verdict（缺失或 `UNKNOWN` 才重试），避免带降级备注的结论重复烧 token。
- **按风险分档推理**：`reasoning_effort` 成为 job 级路径列表驱动的选择——命中 `GATEKEEPER_DEEP_REVIEW_PATHS` 或补充安全路径（`.github/**`、`agentd/**`、`web/src/optional/**`、`.gatekeeper.yml`、`docs/collaboration/代码审查技能.md`）走完整推理（`low` + 第二遍专项审查）；其余 PR（UI 组件 / 官网 / 文档 / 开发脚本等）关闭思考（`none`）只跑一遍主审查。快速档未产出有效 verdict 时不消耗重试配额、立即回退 `low` 重跑；确定性安全 / 依赖扫描与 critical 3 票校验不变。
- **Gatekeeper 安装与合并**：私有 PyPI 的 wheelhouse 由默认分支的 `cache-warm.yml`（每周一 + 手动 dispatch）预热到 actions/cache，PR 审查恢复后 `--no-index --find-links` 本地安装（每次约 26s→4s）；`Auto Merge` job 去掉 `needs: review` 与审查并行，PR 事件到来即开启原生 auto-merge（是否合并仍由规则集必过检查决定），最后一个必过检查结束后约 3~4 秒即 Squash 合并。
- **详见**：`docs/ops/运维手册.md` §9。

### 14.12 前端内核健壮性与本地缓存（2026-12-30）

阶段一/二把前端内核（`web/src/core`）的结构与分层立住；本轮处理内核在边界输入上的正确性与重复开销——零契约 / 迁移变更，可用 `git revert` 单独回滚。

**1. 调用方取消语义（`core/network/http.ts`）**

- **问题**：`request()` 的 `fetch` catch 分支把 `AbortError` 一律翻译成「请求超时」（`ApiError(0, ...)`），调用方传入 `AbortSignal` 主动取消（如视频元数据探测超时、切组件放弃请求）时拿不到 `AbortError`，按 abort 区分「放弃」与「失败重试」的判断失效；`rawFetch()` 则直接 `{ ...init, headers, signal: ctrl.signal }` 覆盖掉调用方 `signal`，取消完全不生效。
- **改法**：`request()` 在 catch 里先判 `opts.signal?.aborted`，是则原样抛 `AbortError`；`rawFetch()` 读取 `init.signal`，预取消直接拒绝、进行中通过监听把取消转给内部 `AbortController`，catch 与 401 分支同样优先按 `AbortError` 透传，`finally` 移除调用方监听避免残留。

**2. 上传层网络错误与监听清理（`core/network/upload/`）**

- **`putToPresigned()`**：此前裸 `fetch` 且无重试，网络层失败时英文 `TypeError: Failed to fetch` 直接冒到上传卡片；改为复用 `withUploadRetry`（与 POST 直传同一套退避重试，只重试网络层错误）并把耗尽后的网络错误翻译成 `upload.directNetworkFailed` 文案，`AbortError` 原样透传。
- **`confirmUpload()`**：`fetch` 网络失败同样翻译成 `upload.confirmFailed` 可读文案，不再把英文 `TypeError` 暴露给用户。
- **`uploadWithProgress()`**：`settle()` 统一结算并移除 `signal` 上的 abort 监听，避免已完成 / 已取消的 XHR 在同一 `signal` 上残留回调（重试链共用 signal 时会被重复触发）。

**3. IndexedDB 迟到的打开结果（`core/storage/idb.ts`）**

- **问题**：`onblocked` / `onerror` 已把 Promise 结算为 `null` 后，若 `onsuccess` 仍迟到触发，旧实现会执行 `db.onversionchange = ...` 并让这个连接无人持有——调用方拿不到它，也永远不会关它。
- **改法**：记录 `failed` 标记，迟到的 `onsuccess` 直接 `db.close()` 并返回，不注册 `onversionchange`。失败仍不缓存（下次调用重试），`onversionchange` 主动关库语义不变。

**4. WS 通道生命周期（`core/network/ws.ts`）**

- **`visibilitychange` 监听随连接挂载 / 摘除**：旧实现在构造函数里向 `document` 注册匿名监听且永不摘除——重建 `WsChannel`（登出再登录、测试新建实例）会不断累积旧闭包引用；改为具名 `onVisibilityChange` 字段，`connect()` 挂载、`onclose` / `disconnect()` 摘除。
- **心跳统一 `sendPing()`**：心跳定时器与回前台补 ping 共用同一实现；pong 超时定时器捕获当次 `socket`，到期只在「仍是当前连接」时关闭它，不会误关重连后的新连接；未决超时先清再设。

**5. 本地缓存去重复解析（`core/storage/boundedCache.ts`）**

- **问题**：语音时长 / 波形峰值都按 URL 写进 localStorage（各最多 200 条），`readBoundedEntry()` 每次读取都调 `readBoundedMap()` 把整张 map `JSON.parse` 一遍；同一条语音重进会话、列表重渲染都会重复解析，`writeBoundedEntry()` 也先全量 parse 再序列化。
- **改法**：按 `storageKey` 维护解析镜像 `{ raw, map }`，每次读取只 `localStorage.getItem` 比对原始串（变了——其它标签页写入 / 测试清空——就重新解析）；写入在浅拷贝上修改后 `setItem`，成功才更新镜像（`setItem` 抛错不污染内存）；`readBoundedMap()` 返回副本，调用方改结果不影响缓存。语义保持「写入即刷新顺序、超上限淘汰最早写入、损坏 / 隐私模式 / 配额不足静默降级」。

**验证与回归护栏**

- 新增 / 扩充用例：`http.test.ts`（进行中取消 / 预取消 / rawFetch 取消 / 监听清理）、`upload/index.test.ts`（PUT 网络失败重试成功 / 重试耗尽提示 / abort 监听清理）、`idb.test.ts`（`onblocked` 后迟到 `onsuccess` 关库）、`ws.reconnect.test.ts`（`visibilitychange` 挂载摘除）、`boundedCache.test.ts`（外部改写感知 / 副本隔离 / 隐私模式隔离）。
- `npm test` 48 文件 459 用例、`npm run type-check`、`oxlint` / `eslint`、`npm run check:contracts`、`npm run build`、`node scripts/check-layers.mjs` 全绿；`contracts/` 指纹未变。

### 14.13 WS 连接恢复与 E2EE 解密热路径（2026-12-30）

本轮优化连接恢复延迟与 E2EE 解密重复开销，零契约 / 迁移变更，可单独回滚。

**1. 握手超时（`core/network/ws.ts`）**

- **问题**：只有 `onopen` 之后才启动心跳；连接卡在 `CONNECTING`（代理静默丢包、中间设备吞握手）时既不触发 `onclose` 也没有超时，通道永久停在「连接中」，`connect()` 又因 `readyState === CONNECTING` 直接返回，不会重建。
- **改法**：新增 10s `CONNECT_TIMEOUT`，`connect()` 后计时，超时只关闭当次 `ws`（仍为当前 socket 时），触发 `onclose` 走既有握手失败计数与重连；`onopen` / `onclose` / `disconnect()` 清理计时器。

**2. 立即重连（`core/network/ws.ts`）**

- **问题**：断网或切后台再回来时，重连要等 full jitter 退避剩余时间（最长 30s）；后台标签页定时器被节流还会更久。此前 `visibilitychange` 监听在每次 `onclose` 摘除、下次 `connect()` 才挂回，自动重连周期内收不到恢复事件。
- **改法**：`onOnline` / `onVisibilityChange` 在连接已断开时调用 `reconnectNow()`——清掉待执行的退避定时器、重置 `reconnectDelay`、立即 `connect()`；连接仍 OPEN 时改为补一帧 ping 探活。两个监听器改为 `connect()` 挂载、主动 `disconnect()` 摘除，自动重连周期内保持挂载（沿用同一函数引用，重复 add 不会累积）。

**3. E2EE 信封只解码一次（`optional/e2ee/message.ts`、`stores/e2ee.ts`）**

- **问题**：`envelopeKeyId()` 为读取 `enc2.` 头部的 4 字节 keyId，把整条 base64url 密文完整解码（长消息可达数十 KB）；随后 `decryptContent()` 按候选密钥轮试，每试一把密钥又把整条信封解码一遍——同一密文在「取 keyId + 多个历史密钥回退」路径上被重复解码 N+1 次。
- **改法**：新增 `parseEnvelope()` 一次解码并切出 `{ version, keyId, nonce, ciphertext }` 视图、`decryptParsed()` 直接用视图解；`decryptContent()` 改为两者组合保持签名。`envelopeKeyId()` 只解码前 8 个 base64url 字符（6 字节 = version + keyId + 1 字节 nonce）并校验最小长度，不再解码整条正文（其余字节合法性由 `parseEnvelope` 校验）。`stores/e2ee.ts` 的 `decrypt()` 在进入重试循环前先解析一次，候选密钥轮试复用该视图。

**4. 取钥移到解密槽位之外 + 候选密钥列表缓存（`stores/e2ee.ts`）**

- **问题**：旧 `decrypt()` 先拿 16 路并发槽位再 `prepareDecryptKeys()`（可能 `ensureKey` / `refreshConvInfo` 网络请求）。首次打开含 30-100 条密文的会话时，16 个槽位全被「等同一把钥匙」的任务占住，实时新消息虽在优先队列也进不来，必须等网络返回；且每条密文都重新排序 keyRing、构造去重 Set。
- **改法**：先在槽位外准备候选密钥（`ensureKey` / `fetchConvInfo` 既有 flight 合并，并发消息只发一次请求），拿到候选列表后再申请槽位做纯 Web Crypto 解密；候选密钥列表按 `convId + (enc2 keyId | null)` 缓存（`candidateCache`），密钥变更（`rememberKeyVersion` / `forgetKey` / 旧 CK 回退挂载成功 / `resetRuntime`）清掉对应缓存；`attachLegacyKey()` 在该会话已挂载旧 CK 时直接返回，TTL 内重复 `refreshEnabled` 不再重复 X25519 ECDH。
- **不变式**：候选列表顺序保持「指定 keyId → 当前 CK → 历史 keyId 降序 → 旧包装回退 CK」；所有候选解不开仍属确定性失败直接落占位；密钥未就绪时仍按 `[100, 250, 450, 650]ms` 短退避重试且可被登出 / 调用方 signal 取消；`resetRuntime` 仍丢弃在途结果。

**验证与回归护栏**

- `ws.reconnect.test.ts` 新增：10s 握手超时关闭 CONNECTING socket 并重连、`online` 立即重连、回到前台立即重连、监听挂载 / 摘除覆盖 `online`；`crypto.test.ts` 新增：`parseEnvelope` + `decryptParsed` 候选轮试、长密文 `envelopeKeyId` 快路径与完整解析结果一致。
- `npm test` 48 文件 463 用例、`npm run type-check`、`oxlint` / `eslint` 全绿；`contracts/` 指纹未变。

### 14.14 前端内核上传链路加固与依赖注入（2026-12-31）

零契约 / 迁移变更，可单独回滚。本轮处理上传层在超时、取消上的可靠性缺口，并把内核反向依赖应用层的问题收口。

**1. 上传超时（`core/network/upload/xhr.ts`、`presign.ts`）**

- **问题**：`uploadWithProgress` 从未设置 `xhr.timeout`，`ontimeout` 是死代码；`putToPresigned` 的裸 `fetch` 也没有超时。连接半挂时上传卡片会一直停在「上传中」；XHR 超时 / 网络错误文案写死中文。
- **改法**：新增 `DEFAULT_UPLOAD_TIMEOUT = 300_000`（可经 `options.timeout` 覆盖），`xhr.timeout` 默认 300s；`putToPresigned` 经 `putWithTimeout` 自建 `AbortController`，超时转成 `UploadNetworkError` 走 `withUploadRetry` 重试 3 次，耗尽后仍给出 `upload.directNetworkFailed` 可操作提示。超时 / 网络文案改走注入的 `translate('upload.timeout' | 'upload.networkFailed')`（中英同步）。

**2. 取消贯通 presign / confirm（`presign.ts`、`tracked.ts`）**

- `requestPresign` / `confirmUpload` 新增 `signal?: AbortSignal`，`tracked.ts` 传入本次上传的 `controller.signal`：取消时在途签发、confirm 一并中断并原样抛 `AbortError`。
- `tracked.ts` 遇到 `AbortError` 或 `ApiError(401)` 直接上抛，不再把取消 / 登录失效吞成「直传失败」再去回退中转；`putToPresigned` 取消不重试。

**3. 统一 HTTP 出口（`presign.ts`、`task.ts`、`http.ts`）**

- `requestPresign` / `confirmUpload` 改走 `http.ts` 的 `rawFetch`：自动带 `CLIENT_HEADERS`（设备 ID / 版本）与 Bearer、15s 超时、401 清登录态并跳转登录页，不再各自手写鉴权头。
- `http.upload`（仅 `mediaApi.upload` 使用）下沉为上传层的 `uploadForm`（`core/network/upload/tracked.ts`），`http.ts` 只保留 REST 传输；上传层直接从 `http.ts` 取 token，删除 `setAuthTokenProvider` 注入，`http ↔ upload` 循环依赖消失。

**4. 内核依赖注入与分层闸门（`upload/deps.ts`、`main.ts`、`scripts/check-layers.mjs`）**

- **问题**：`tracked.ts` 静态 import `@/stores/site`、`@/i18n`、`@/composables/uploadCache`，`presign.ts` import `@/i18n`；`stores/site → endpoints → http → upload → tracked → stores/site` 形成循环引用，内核也无法脱离应用层独立测试。
- **改法**：新增 `core/network/upload/deps.ts`（`configureUploadDeps` / `uploadDeps`），注入三项应用能力：`relayFallback`（站点中转开关，默认保守 false）、`translate`（文案，默认与 zh-CN 一致的中文兜底）、`cacheBlob`（上传成功后写入本地 Blob 缓存）。`main.ts` 在 `app.use(pinia/i18n)` 之后装配真实实现；`core/` 不再静态 import 任何 stores / composables / i18n。
- **闸门**：`scripts/check-layers.mjs` 在原有 `core ↛ optional` 之外，新增「`core/` 不得静态引用应用层（stores / composables / i18n / components / views / features / router）」校验（相对路径解析后判断，`import type` 与测试文件放行），CI 前端 job 直接生效。

**验证与回归护栏**

- `upload/index.test.ts` 移除对 i18n / stores / uploadCache 的 mock；新增 XHR 默认 / 自定义超时、POST 超时重试、PUT 超时重试、PUT 取消不重试、presign / confirm 取消透传、presign 带设备头、401 统一处理等 9 个用例。
- `npm test` 48 文件 472 用例、`npm run type-check`、`oxlint` / `eslint`、`npm run check:contracts`、`npm run build`、`node scripts/check-layers.mjs` 全绿；`contracts/` 指纹未变。

### 14.15 前端内核并发与热路径收口（2026-12-31）

零契约 / 迁移变更，可单独回滚。本轮处理网络层并发状态与上传卡片响应式写入两个内核热路径问题。

**1. 401 并发单飞（`core/network/http.ts`）**

- **问题**：token 失效瞬间，首屏多个请求 / 轮询会同时拿到 401；旧实现每个 401 都会各自 `setToken('')`、回调 `unauthorizedHandler`（重置 Pinia 登录态）并写 `location.href`，重复触发登出与跳转。
- **改法**：新增 `handleUnauthorized()` 单飞入口（`request()` 与 `rawFetch()` 共用）：标记 `unauthorizedHandled` 后只清一次 token、只回调一次、只跳转一次；清空 token 不复位标记，新会话写入非空 token（`setToken(token)`）时复位，下一次会话失效仍能正常处理。并发 401 各自仍抛出 `ApiError(401)`。

**2. WS 重连与主动断开竞态（`core/network/ws.ts`）**

- **问题**：`onclose` 在 `onHandshakeFailThreshold()` 之后无条件 `scheduleReconnect()`；若业务回调同步调用 `disconnect()`（探测判定被踢 / 登录失效），仍会被排上重连定时器，定时器到点也未检查 `closedByUser`。
- **改法**：阈值回调后仅在 `!closedByUser` 时排程；`scheduleReconnect()` 入口与定时器回调都检查 `closedByUser`。

**3. 上传进度节流（`core/network/upload/tracked.ts`）**

- **问题**：进度事件约每 50ms 一次，`applyProgress` 每次都写 reactive 的 `task.loaded` / `task.percent`，上传卡片整段上传期间被反复重渲；取消 / 完成后迟到的进度事件仍会写入。
- **改法**：按整数百分比去重——同一百分比内只保留首次写入（首次 `loaded=0` 例外），非 `uploading` 状态直接忽略；已传字节显示粒度变为每 1% 一次。

**验证与回归护栏**

- `http.test.ts` 新增并发 401 单飞（只回调 / 只跳转一次、各自仍抛 401）与重新登录后复位；`ws.reconnect.test.ts` 新增阈值回调同步 `disconnect()` 后不再重连；`upload/index.test.ts` 新增进度节流用例。
- `npm test` 48 文件 476 用例、`npm run type-check`、`oxlint` / `eslint`、`npm run check:contracts`、`npm run build`、`node scripts/check-layers.mjs` 全绿；`contracts/` 指纹未变。

### 14.16 前端分层收口：REST 用例清单迁出内核（2026-12-31）

零行为 / 零契约变更，纯目录搬迁与分层护栏升级。

**背景**：`web/src/core` 把"技术基础性"当成"内核"，装进了大量不属于聊天最小闭环的内容（endpoints 1,144 行、upload 823 行、storage 209 行、codec 125 行）。本轮第一批将 REST 用例清单迁到独立接口层 `api/`，内核只保留传输原语。

**1. endpoints → `web/src/api/`**

- 10 个源文件（`index/types/paths/auth/user/chat/agent/plugin/admin/site`）及 `paths.test.ts` 整体 `git mv` 到 `web/src/api/`；文件内 `../http` 改 `@/core/network/http`；`chat.ts` 的 `uploadForm` 暂留 `@/core/network/upload`（下一批随 upload 迁入 `api/upload`）。
- 业务侧 38 个文件（stores / composables / components / views / tests）只把 `@/core/network/endpoints` 改为 `@/api`，无任何调用改动；`paths.test.ts` 的 `vi.mock('../http')` 同步改为 `@/core/network/http`。

**2. 分层闸门升级（`scripts/check-layers.mjs`）**

- 从黑名单（core 不得引应用层 / optional）改为白名单 `LAYER_RULES`：
  - `core/` 只允许静态依赖 `core/`、`types/` 与第三方包（`../../../package.json` 这类解析到 src 之外的相对路径放行）；
  - `api/` 只允许静态依赖 `api/`、`core/`、`types/` 与第三方包；
  - `optional/` 不得被 core / api 静态引用；其他目录静态引用 optional 仍走 `ALLOW` 登记（当前仅 `stores/e2ee.ts`）。
- 探针验证：`core/__probe_core.ts` 引 `@/api`、`api/__probe_api.ts` 引 `@/stores/auth` 与 `@/optional/e2ee/message` 均被拦截（exit 1），删除探针后恢复通过。

**验证与回归护栏**

- `web`：`npm test` 48 文件 476 用例、`npm run type-check`、`oxlint` / `eslint`、`npm run check:contracts`、`npm run build`（gzip 387.8 KB，与改动前持平）、`node scripts/check-layers.mjs` 全绿。
- 同步 `docs/frontend/前端技术方案.md`（目录树 / 分层规则 / 接口清单位置）、`CHANGELOG.md` 与官网中英文镜像。

### 14.17 前端分层收口：上传层迁入接口层（2026-12-31）

零行为 / 零契约变更，纯目录搬迁。

**背景**：媒体上传属于扩展能力（不是聊天最小闭环），却占据了内核最大一块（823 行）。上文 §14.16 建立 `api/` 接口层后，上传编排天然落在这一层：它消费 `core/network/http` 的 `rawFetch` / `http`，又需要应用能力（站点中转开关、文案、本地 Blob 缓存）注入。

**1. `core/network/upload/` → `web/src/api/upload/`**

- 9 个文件（`deps/env/index/index.test/presign/retry/task/tracked/xhr`）整体 `git mv`；文件内 `../http` 改 `@/core/network/http`，其余相对导入不变。
- 引用点 3 处：`api/chat.ts`（`uploadForm`）、`components/chat/UploadProgressStack.vue`（卡片与取消/重试）、`main.ts`（`configureUploadDeps` 装配，改为 `./api/upload`）。
- `chat.ts` 的 `uploadForm` 从 `@/core/network/upload` 改 `@/api/upload`，上一批遗留的跨层引用归零。

**2. 分层闸门无需改动**

- `api/upload` 只依赖 `api/`、`core/`（`http`）、`types/` 与第三方包（`vue` 的 `reactive`），落回 `LAYER_RULES` 的既有白名单；`node scripts/check-layers.mjs` 直接通过。
- 内核 `core/network/` 现在只剩 `http.ts` / `ws.ts` / `uuid.ts` / `safeRedirect.ts`（593 行），不再有业务编排；`core/` 整体 9 个文件 982 行（含待下一批下沉的 `codec/bytes.ts` 125 行、`storage/` 209 行）。

**验证与回归护栏**

- `web`：`npm test` 48 文件 476 用例（用例数不变，上传用例随目录迁到 `api/upload/index.test.ts`）、`npm run type-check`、`oxlint` / `eslint`、`npm run check:contracts`、`npm run build`（gzip 387.8 KB，与改动前持平）、`node scripts/check-layers.mjs` 全绿。
- 同步 `docs/frontend/前端技术方案.md`（目录树 / 注入点路径 / 单测清单）、`CHANGELOG.md` 与官网中英文镜像。后续批次：`core/storage` → `lib/storage`、`core/codec/bytes.ts` → `optional/e2ee`。

### 14.18 前端分层收口：缓存原语与字节工具下沉（2026-12-31）

零行为 / 零契约变更，纯目录搬迁。

**背景**：`core/` 最后两块不属于聊天最小闭环的内容——本地缓存原语（`storage/`，209 行）与零依赖字节工具（`codec/bytes.ts`，125 行）。前者只有应用层（语音波形/时长缓存、上传缓存、视频首帧缓存、消息索引缓存）在用，放在 `core/` 只是历史惯性；后者仅 E2EE 使用，应随 E2EE 归位。

**1. `core/storage/` → `web/src/lib/storage/`**

- 4 个文件（`idb.ts` / `boundedCache.ts` 及两个测试）`git mv` 到新建的 `web/src/lib/storage/`；5 个引用点（`components/chat/VoiceMessage.vue`、`voiceWaveform.ts`、`composables/uploadCache.ts`、`videoPosterCache.ts`、`stores/messageCache.ts`）路径改 `@/lib/storage/*`。
- `lib/` 定位为应用层共享基础设施，不在 `core/` 与 `api/` 白名单内，`check-layers.mjs` 无需改代码即可拦住 core / api 引用它。

**2. `core/codec/bytes.ts` → `web/src/optional/e2ee/bytes.ts`**

- `git mv` 后 `optional/e2ee/{conversation,identity,message,crypto.test}.ts` 改相对导入 `./bytes`；`stores/e2ee.ts` 与 `stores/e2ee.test.ts` 改 `@/optional/e2ee/bytes`（`stores/e2ee.ts` 已在 `ALLOW` 表，仅补充注释说明新增字节工具来源）。
- 内核 `core/` 只剩 `network/{http,ws,uuid,safeRedirect}` 与 `message/{envelope,agentEnvelope}`：6 个非测试文件约 648 行。

**验证与回归护栏**

- `web`：`npm test` 48 文件 476 用例、`npm run type-check`、`oxlint` / `eslint`、`npm run check:contracts`、`npm run build`（gzip 387.8 KB，与改动前持平）、`node scripts/check-layers.mjs` 全绿。
- 同步 `docs/frontend/前端技术方案.md`（目录树 / 分层表 / 缓存与单测路径）、`CHANGELOG.md` 与官网中英文镜像。

### 14.19 前端分层收口：http 传输层去业务化（2026-12-31）

零行为变更，`core/network/http.ts` 只做传输。

**背景**：`http.ts` 顶部混着三类客户端环境逻辑——UA 解析（`detectClientType`）、`localStorage` 设备 ID（`getDeviceId`）、从 `package.json` 读版本号；它们与「发请求 / 鉴权 / 超时 / 错误归一」无关，也让内核直接依赖浏览器环境与打包配置。沿用上传层 `deps.ts` 的注入模式，把它们交给应用层。

**1. 新文件 `web/src/lib/clientIdentity.ts`**

- 迁移 `detectClientType(ua?)`、`getDeviceId()`（`mc_device_id` 读写 + 隐私模式降级空串）、`CLIENT_IDENTITY`（`platform: 'web'` / `clientType` / `appVersion`）与 `clientRequestHeaders(identity?)`（组装四个 `X-Client-*` 请求头）。
- `detectClientType` 支持显式传入 UA 字符串，便于单测；默认读 `navigator.userAgent`。

**2. `http.ts` 注入请求头**

- 删除 UA 解析 / 设备 ID / 版本号 import；新增 `configureHttpDeps({ clientHeaders })`，内部做浅拷贝后存入模块变量，`request()` 与 `rawFetch()` 统一展开 `...clientHeaders`。未注入时为空对象（单测 / 旧调用方不带这些头）。`keepalivePost` 保持原状（只带 Bearer）。
- `main.ts` 在 `app.use(pinia)` 之前调用 `configureHttpDeps({ clientHeaders: clientRequestHeaders() })`，保证路由守卫触发的首批请求已带上标识头。
- `stores/ws.ts` 的 `CLIENT_IDENTITY` 改为从 `@/lib/clientIdentity` 导入；WS 握手 query 参数不变。

**验证与回归护栏**

- 新增 `lib/clientIdentity.test.ts`（7 个用例）：`detectClientType` 主流浏览器 × 系统、空 UA / 未知浏览器；`getDeviceId` 持久化复用与 `localStorage` 异常降级；`CLIENT_IDENTITY` 版本来自 `package.json`、请求头四项字段、可覆盖 identity。
- `http.test.ts` 新增 3 个注入用例（未注入不带 `X-Client-*`、`request()` 与 `rawFetch()` 共用注入头、注入时拷贝隔离）；`api/upload/index.test.ts` 的「签发请求携带设备头」用例改为显式注入后断言。
- `web`：`npm test` 49 文件 486 用例、`npm run type-check`、`oxlint` / `eslint`、`npm run check:contracts`、`npm run build`（gzip 388.6 KB）、`node scripts/check-layers.mjs` 全绿；`check-layers` 规则无需改动（`lib/` 本就不在内核白名单）。
- 同步 `docs/frontend/前端技术方案.md`、`CHANGELOG.md` 与官网中英文镜像。

### 14.20 应用层依赖收口与后端分层护栏（2026-12-31）

**依赖梳理结论**：前端 `stores / composables → components` 存在 4 处反向依赖（`conversations.ts`、`ws.ts`、`usePluginHost.ts` 引 `components/ui/feedback` 的 `MessagePlugin`；`conversations.ts` 引 `components/chat/messageRules` 纯逻辑），其余跨层方向符合「应用 → 接口 → 内核」；后端 Go 包依赖已满足 `api/<domain>` 域间无互导、`service` 无 Gin / 传输层依赖、`store` 无 HTTP 语义或业务层依赖、`model` 为叶子，但此前只有 README 文档约束、没有 CI 闸门。

**1. 前端：用窄接口 + 共享 lib 拆掉反向依赖**

- 新增 `web/src/lib/notice.ts`（依赖倒置）：`notice.{info,success,warning,error}` 走 `setNoticeHandler` 注册的句柄；`main.ts` 启动时把 `components/ui/feedback` 的 `MessagePlugin` 注册为处理器。`stores/ws.ts`、`stores/conversations.ts`、`composables/usePluginHost.ts` 改依赖 `lib/notice`，不再 import `@/components/ui/feedback`；未注册时静默忽略（单测无 UI 依赖）。
- `components/chat/messageRules.ts` 及测试 `git mv` 到 `web/src/lib/messageRules.ts`（纯函数：撤回时限 / @ 成员识别 / 媒体类型 / 撤回提示 TTL），`stores/conversations.ts` 与 chat 组件/工具改从 `@/lib/messageRules` 导入。
- 验证：新增 `lib/notice.test.ts`（3 用例）；`npm test` 50 文件 494 用例、type-check、oxlint / eslint、build（gzip 389.5 KB）、contracts 全绿。

**2. 前端闸门扩展（`scripts/check-layers.mjs`）**

- `LAYER_RULES` 增加白名单：`lib/` 只允许 `lib/`、`core/`、`types/`；`stores/` / `composables/` 禁止 `components`、`views`、`router`、`features`；`components/` 禁止 `views`、`router`、`features`。`optional/` 静态引用仍只对 `ALLOW`（`stores/e2ee.ts`）放开，core / api 无豁免。
- 探针验证：`stores` 引 `@/components/...`、`composables` 引 components、`components` 引 views、`lib` 引 stores 均被拦截（exit 1），删除后通过。

**3. 后端分层护栏（`scripts/check-layers-server.mjs`）**

- 新增 Node 脚本扫描 `server/internal/**/*.go`（跳过 `_test.go`，214 个文件），按 `server/internal/README.md` 校验：`api/<domain>` 不得导入其它 api 包；`service` 不得依赖 Gin / api / router / middleware / ws；`store` 不得依赖业务层或 `gin` / `net/http`；`model` 为叶子；`httpx` 不得依赖业务 / 持久化 / 装配层；`ws` / `middleware` 不得依赖 `api` / `router`；平台能力包（cluster / config / logx / metrics / textutil / version / passhash / bounded / avatar）不得依赖业务 / 装配层。`router` 为组合根不设限。
- 探针验证：`service` 引 Gin、`api/chat` 引 `api/admin`、`store` 引 `net/http` 均被拦截（exit 1）。
- 接入 CI `repo` job（`check-layers-server` 步骤）与 `scripts/pre-push-check.sh` 常跑组；`server/internal/README.md` 更新 `ws/` 依赖行（补 service / middleware）并登记第 7 条护栏。

### 14.21 实时通话体系：群聊语音、SFU、画质与通话管理（2027-01-01）

**范围**：在原有「一对一 WebRTC 信令中继」之上补齐群聊语音通话、TURN / SFU 服务器中转、媒体切换、画质档位、时长配额、通话记录与后台管理。服务端仍只中继信令与结算时长，不处理媒体流；持久化仅新增 `call_quota`（迁移 `0050`–`0052`）与 `messages.msg_type='call'` 记录消息。

- **群聊语音通话（mesh）**：`call.group.join/leave/offer/answer/cand/relay/invite` 上行与 `call.group.state/peer/relay/ended/invite` 下行；服务端按会话维护一路群通话（成员上限 32，仅 1 人 60s 无人加入自动结束），加入 / 离开 / 断线广播全量成员快照；前端两两建连（userId 较小方发起 offer），内网直连 → P2P → TURN，任一成员失败经 `call.group.relay` 全员切中继；设备断线自动移出并结算时长。
- **SFU 中转**：新增 `site.callSfuUrl`（`SFU_URL` 兜底）与 `internal/sfutoken`——接听 / 语音转视频 / 强制中继回落时用 `JWT_SECRET` 签发绑定 `callId` 与用户的短期令牌（`call.sfu`），SFU 与主站共用同一密钥校验；视频优先走 SFU，强制中继拿不到 TURN 且配置了 SFU 时语音也走 SFU。SFU 侧调优：去掉周期性强制关键帧（仅新订阅方请求一次 + 转发 PLI/FIR）、摄像头轨 `contentHint='motion'`、360P 码率上限 800 kbps、RTCP 低延迟缓冲；前端失败重试 10 次并通过 `call.diag` 互换诊断判定责任提示。
- **强制中继**：`GET /api/call/config` 优先用后台语音网关签发临时 TURN 凭据并按用户缓存到到期前 5 分钟（`voicegw` 每次新建短连接、禁用 HTTP/2 避免复用挂起），其次后台静态 TURN、环境变量 TURN；网关不可用时返回稳定原因码（原始错误只进日志，不返回内部地址 / 网关响应），前端静默重试最多 4 次；仍不可用且有 SFU 则走 SFU，否则提示原因并结束（不回退直连 / P2P）。
- **语音 ↔ 视频与通话窗口**：`call.switch/switched`、`call.video-state/peer-state` 驱动切换（校验目标维度额度、按旧媒体类型结算、视频转语音重新领 TURN、语音转视频重新签发 SFU 令牌）；双方关闭摄像头 / 屏幕共享超 60s 自动转语音，任一方开启自动转视频。视频支持屏幕共享（`getDisplayMedia` + `replaceTrack`）；通话窗口可拖动 / 调大小 / 独立小窗（Document PiP，不支持时回退页面内），位置尺寸持久化。通话中每 3 秒上报 `call.transport`（协议 / 端口 / 候选类型 / 中转类型），供后台「通话管理」展示。
- **画质档位与自适应**：360P（640×360@24fps, 800 kbps 上限，默认）/ 720P（1280×720@30fps, 1.5 Mbps）/ 1080P（1920×1080@30fps, 3 Mbps，仅管理员 / 站长）；同时作用于采集约束与 `setParameters` 码率上限（受限时优先 `maintain-framerate`），P2P 与 SFU 均生效，切换无需重新协商 SDP；自动模式每 4s 采样可用发送带宽 / RTT / 丢包 / `qualityLimitationReason`，连续 2 次达标升一档，受限即降档并冷却 20s。
- **时长配额**：`call_quota(user_id, period, used_seconds, video_used_seconds, limit_minutes)`；语音默认 300 分钟 / 月、视频默认 60 分钟 / 月（0 = 不限制），管理员 / 站长豁免，站长可在后端按用户调整语音上限（0 沿用站点、-1 不限）。发起 / 接听 / 加入群通话 / 媒体切换前校验；挂断或离开时按 `acceptedAt` 结算并扣除 `call.usage` / `POST /api/call/usage` 已上报秒数；语音 30 / 10 分钟提醒、视频 30 分钟提示 + 10 分钟起常驻倒计时，用尽自动结束。
- **通话记录与路线**：结束后写入 `msgType=call` 消息（`{peerId, mediaType, seconds, callerName}`，≥1 秒才写，发送者取发起方，`client_msg_id = 'call' + 32 位 hex`）；前端按 `callerName` / 发送者展示呼出 / 呼入并可点击再次发起；通话中按 `getStats()` 选中候选对显示路线（内网直连 / P2P / 服务器中转）。
- **后台「通话管理」**：`GET /api/admin/call/connections`（连接明细）、`POST /api/admin/call/drop-conn`（单条断开：单聊整路结束、群聊移除成员）、`POST /api/admin/call/drop`（按 `all/audio/video` 批量断开）、`GET /api/admin/call/stats`（当前人数）、`GET/PUT /api/admin/users/:id/call-quota`（查看 / 调整 / 重置用户时长）；断开时受影响用户收 `call.ended{reason:"admin"}`（`call.group.ended`）与含管理员留言的 `notice`，并写审计；`POST /api/admin/disconnect-all` 断开全部连接（`disconnected` 帧，客户端提示后自动重连）。
- **其他**：站点设置新增 `site.mediaDomains`（媒体域名白名单，`/api/site` 下发，空数组不信任任何外部域名）；新增 `GET /api/conversations/:id/read-cursors` 供客户端离线补齐已读游标；端侧 Agent 信封兼容 `enc2.`；E2EE 托管密钥升级为按会话 HKDF 的 `v2:` 封装并支持 `E2EE_MASTER_KEY_PREVIOUS` 主密钥环轮换；插件链路资源上限与真实地址清理见 `CHANGELOG.md` 0.19.0。

### 14.22 首屏减重、渲染合帧与镜像发布（2027-01-02）

- **前端首屏**：全局视频预览 `VideoPlayer` 改为按需异步加载，`uploadCache` 写入时动态加载 IndexedDB 模块，两者移出首屏预加载清单；聊天区「正在输入」使用独立 `typingTick`，不再触发整份 `displayItems` 重建与虚拟列表 diff；通话浮窗拖动 / 缩放按 `requestAnimationFrame` 合帧提交并持久化；修复 `VideoPlayer` 自动探测排队取消产生的未捕获 Promise 拒绝；单视频播放互斥排除通话 `<video>`（`data-call-video`），解决手机端对方画面被本地预览暂停的问题。
- **后端资源边界**：Web Push 多订阅载荷只序列化一次；`PushPreview` 截断不再把整段正文转为 `[]rune`；附件引用收集按消息主键游标每批 500 条分页；`LimiterStore.Stop` 支持回收后台清扫 goroutine。
- **镜像与展示**：新增 `.github/workflows/docker-publish.yml`（由 `release.yml` / `prerelease.yml` 调用，也支持手动 `workflow_dispatch`）推送双架构（`linux/amd64` + `linux/arm64`，`server/Dockerfile` 使用 `$BUILDPLATFORM` 交叉编译避免 QEMU）后端镜像到 `ghcr.io/modern-day-team/modern-chat-new`；正式版标签 `vX.Y.Z` / `X.Y.Z` / `X.Y` / `latest`，预发行版 `vX.Y.Z-pre.NNN` / `edge`，均附 `sha-<短哈希>`，镜像仅含后端、非 root、监听 8080。官网展示页更新到 v0.19.0 并新增桌面客户端下载页 `/download/`（按系统 / 架构匹配安装包，自动测速直连 GitHub 与加速代理后选最快线路）；nginx 对 `/content/docs/` 与 `/docs` 使用 `^~` 前缀 location，避免文档镜像被敏感文件正则拦截导致 404。
