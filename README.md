# ModernChat

一个**前后端分离、插件优先**的网页聊天平台。开箱即可用：账号、好友、单聊/群聊、**文本 + 图片 + 语音消息**；用户还可以自己写 JS 插件并安装，给网站加表情、主题、机器人、小游戏等任意能力。

> 状态：前端（`web/`）与后端（`server/`）均已实现并通过测试，可直接运行。

> 当前发行版：**v0.19.0** · [下载 linux-amd64 / linux-arm64 发行包](https://github.com/modern-day-team/modern-chat-new/releases/tag/v0.19.0) · [更新日志](CHANGELOG.md)

---

## 文档索引

| 文档 | 内容 | 什么时候看 |
|---|---|---|
| [README.md](README.md) | 定位、快速开始、插件开发、升级部署 | 第一次接触项目 |
| [docs/ops/客户端接入指南.md](docs/ops/客户端接入指南.md) | 桌面 / 移动 / SSO / Hub 接入主站的来源登记、登录与令牌、WS、会话管理、版本协商 | 开发任何非 Web 端组件 |
| [docs/architecture/设计文档.md](docs/architecture/设计文档.md) | 产品定位、架构、数据库、协议、插件系统、性能边界 | 想理解设计取舍 |
| [docs/backend/后端需求规格.md](docs/backend/后端需求规格.md) | 接口契约（请求/响应字段）、校验规则、错误码、验收标准 | 改接口 / 做联调 / 验收 |
| [docs/frontend/前端技术方案.md](docs/frontend/前端技术方案.md) | 前端结构、状态管理、WS 实时链路、性能约定、易踩的坑 | 改前端 |
| [docs/ops/运维手册.md](docs/ops/运维手册.md) | 环境变量全表、后台可配置项、对象存储、部署、备份升级、日志、排障 FAQ | 部署与运维 |
| [docs/ops/预发行版.md](docs/ops/预发行版.md) | 自动预发布：触发路径、版本号与编号分配、权限与安全边界、安装更新与排障 | 验证合并 / 查预发行版流水线 |
| [docs/ops/语音视频通话服务器配置.md](docs/ops/语音视频通话服务器配置.md) | TURN / SFU 服务器部署、防火墙端口、与主站共用密钥与后台配置 | 部署或排查语音 / 视频通话 |
| [docs/backend/安全与迁移指南.md](docs/backend/安全与迁移指南.md) | 附件鉴权、登出与 token_version、WS 复核、插件沙箱、上传链路、0023–0025 迁移、Docker 参数 | 接手项目 / 排查安全与数据一致性 |
| [docs/backend/storage-providers.md](docs/backend/storage-providers.md) | 对象存储服务商预设、端点/区域/寻址风格、连接自检与已知边界 | 配置对象存储 / 排查 403 |
| [docs/frontend/UI设计方案.md](docs/frontend/UI设计方案.md) | 设计令牌、动效规范、组件手感、验收标准与实施记录 | 改样式 / 加动效 / 新增控件 |
| [docs/plugins/插件开发.md](docs/plugins/插件开发.md) | 用户插件 SDK v5 与 WASM 服务端插件的 ABI、权限与示例 | 写插件 / 接入插件宿主 |
| [docs/architecture/adr/0001-部署拓扑与消息投递.md](docs/architecture/adr/0001-部署拓扑与消息投递.md) | 单实例拓扑、outbox 投递语义与重新评估条件 | 评估多实例 / 消息可靠性 |
| [docs/architecture/项目组架构与集成.md](docs/architecture/项目组架构与集成.md) | 核心仓库与 Hub / SSO / 桌面 / 移动端的边界、登录拓扑与契约金样本 | 跨仓库协作与接入 |
| [contracts/README.md](contracts/README.md) | 跨端契约金样本（WS 帧 / REST 样本）的维护与同步流程 | 改接口契约 / 客户端兼容 |
| [server/README.md](server/README.md) | 后端运行手册（配置、迁移、测试、结构） | 部署与运维后端 |
| [web/README.md](web/README.md) | 前端结构速览与命令 | 改前端 |
| [website/README.md](website/README.md) | 官网结构、命令、文档同步与插件市场 | 改官网 / 文档站 |
| [docs/legal/README.md](docs/legal/README.md) | 用户协议 / 隐私协议的维护方式与合规提示 | 部署上线前替换运营主体信息 |
| [CHANGELOG.md](CHANGELOG.md) | 版本变更记录 | 了解某个功能何时加入、修了什么 |

## 核心理念：内核 vs 插件

**内核（不可禁用）**
- 账号：注册 / 登录 / 找回密码、JWT（含 `token_version` 主动失效）、封禁
- 好友、会话（单聊 / 群聊同构）、纯文本消息收发、消息漫游、WebSocket 管道
- 插件运行时：沙箱加载器、权限模型、事件总线、描述式 UI 渲染器
- 站长后台、插件启停 / 全局下架

**插件（可装可卸，卸掉即回到「文本 + 图片 + 语音」）**
- 表情、Markdown 渲染、提醒音效、自动回复机器人、天气面板、小游戏……全部由插件实现

> 图片与语音属于 IM 基本盘，因此放在内核；插件专注增强与玩法，而不是补齐基础能力。

## 已实现功能

| 模块 | 能力 |
|---|---|
| 账号 | 注册（首注册者=站长）、登录、找回/重置密码（`token_version` 全端失效）、改昵称/邮箱、**自定义头像**（前端裁切压缩至 256px，服务端转存到当前存储——默认本地磁盘、接入对象存储后自动上云，数据库只留 URL；全站显示）、封禁强制下线；**两步验证 2FA**（TOTP App 或邮箱验证码 + 8 个一次性恢复码，关闭/换绑需再认证）；**登录设备管理**（列出各端会话、单设备退出、退出所有设备）；**扫码登录**（桌面展示二维码、手机端确认）；**聚合登录（SSO OAuth）**：启用后注册统一走聚合中心，本机注册入口自动隐藏 |
| 好友 | 按用户名/昵称搜索添加、申请/同意/拒绝/删除（拒绝后可重新申请） |
| 会话 | 单聊幂等复用、群聊（建/搜/加/退，200 人上限）、**初始公共群「公共聊天室」**（首次启动加入全部用户，新注册自动加入，退群后可搜索重新加入）、会话列表（最后消息 + 未读红点 + 分组筛选：全部/未读/单聊/群聊/**归档**）、**归档会话**、**删除会话（仅从自己列表移除）**、**清空聊天记录** |
| 消息 | 文本 / **图片** / **语音** / **视频** 收发、**引用回复**（点引用块跳回原消息并高亮）、**单条 / 合并转发**（合并转发生成聊天记录卡片，最多 20 条，点开看快照详情；媒体保留站内 URL）、**@提醒**（群内 @ 选人、被 @ 高亮、免打扰下仍提示「有人@我」）、**消息搜索**（会话内 + 全局，FULLTEXT ngram）、**编辑**（5 分钟内可改，标「已编辑」）、**表情回应**（默认开启，👍/❤️/😂/😮/😢/🎉，`FEATURES.reactions` 可关）、单聊发送状态（发送中 / 已发送 / 已送达 / 已读）、游标分页、**离线按已读游标增量补齐**、撤回（时限后台可配，提示显示 3 分钟后自动从聊天记录移除）、"对方正在输入"、已读回执、在线状态、`client_msg_id` 幂等、断线重连自动补齐数据、发送失败标记与重发、**仅自己删除** |
| 内容治理 | 拉黑用户（双向拦截消息与好友申请）、消息举报（每人每条一次）、管理员 / 群主删除违规消息（各端同步移除）、后台敏感词过滤 |
| 会话体验 | 置顶（跨设备同步）、消息免打扰（红点显示为小圆点）、**多端已读同步**（同账号任意端读取后其他端同步清未读）、未发送草稿保留并在列表标 `[草稿]`；图片右键可查看大图 / 保存 / 收藏；**桌面通知**（页面在后台时提醒，免打扰会话不提示）、**PWA**（可安装到桌面，静态资源离线缓存） |
| 媒体 | 图片发送前 canvas 压缩（最大边 1600 / webp，每张图只存一份）、点击放大灯箱；语音录制（点击开始/结束，60s 上限）自定义气泡（宽度随时长、**24 根峰值波形**、可拖动 / 键盘 seek、同时只播一条）；视频选本地文件直接发送（mp4/webm/mov/m4v，原生播放器 16:9 内联播放）；文件按**文件头**判真实类型，默认图片 ≤8 MB、语音 ≤5 MB、视频 ≤30 MB、群文件 ≤20 MB（后台可调） |
| 收藏 | 右键消息收藏 / 取消收藏，收藏夹抽屉按时间倒序、可跳回原会话；空态有引导 |
| 表情 / 转发 | 个人表情库（上传 ≤2 MB、点一下即发、右键删除）；右键消息转发到任意会话（单条，气泡标注「转发」） |
| 群协作 | 群公告（群主发布，聊天区顶部折叠条 + 详情面板编辑/撤销）、群文件（≤20 MB，成员可传，上传者或群主可删）、拉好友入群、**群邀请链接**（任意成员可生成，0–30 天有效，落地页免登录可看群信息） |
| 群管理 | 改群名、**群头像**（群主 / 管理员上传，可恢复默认）、**管理员**（群主可设置 / 取消）、**禁言**（群主与管理员可操作，到期自动解除）、**全员禁言**（群主/管理员仍可发言）、拉好友入群、踢人、转让群主（`owner_id` 与成员角色事务同步；群主须先转让才能退群） |
| 实时通话 | 一对一**语音 / 视频通话**与**群聊语音通话**（WebRTC + TURN）：服务端中继 `call.*` 信令并签发 TURN 临时凭据；视频通话可接入 **SFU**（Pion sfu-ws，短期房间令牌绑定 `callId`）由服务器转发，强制中继下语音也可走 SFU；支持屏幕共享、语音 ↔ 视频切换、画质三档（默认 360P / 可切 720P / 仅管理员 1080P，按网络自动升降档）、连接路线显示与通话记录消息（可点击再次发起）、通话窗口（可拖动 / 调大小 / 独立小窗）、语音与视频时长分维度月度配额（可按用户调整，0 = 不限制）、后台「通话管理」连接明细与逐条 / 批量断开；来电弹窗、多端只接听第一台、60s 未接超时、断线自动结束；站长可一键关闭入口 |
| 端到端加密 | **E2EE（默认开启）**：每会话 AES-256-GCM 密钥由服务端托管并支持版本化轮换（`enc2.` + 历史密钥版本，旧 X25519 身份包装为兼容路径）；文字/卡片正文以密文传输，敏感词/搜索/预览/@提醒/媒体归属对密文降级；图片/语音/视频/文件按明文 URL 直发，不参与端到端加密；关闭需群主/管理员 |
| Agent / AI | **Agent 会话运行时**：创建/绑定 Agent，`@Agent` 触发 OpenAI 兼容 SSE 流式回复（按 `(runId, seq)` 聚合与断线重放）；内置工具 `conv_search`（只读）/ `conv_send`（写，需人类审批），`agentd` 独立进程运行 WASM 沙箱工具；MCP 外部工具源（Streamable HTTP + allowedHosts 白名单+审批）；append-only 哈希链审计与校验接口；Agent 市场深链；跨会话定时任务；E2EE 会话走浏览器端侧 Agent（零明文） |
| 插件 | 用户插件：上传 / URL 安装（SSRF 防护）、权限确认、启停、卸载、同名升级、自定义消息渲染、完整插件页面、账号级数据、服务端 AI 对话代理、会话/消息/文件操作、站长全局下架；服务端插件：管理员 JSON manifest / WASM 安装，提供全站页面 / API / 事件 / 定时任务，以及 KV / 受控 HTTP / AI / 扫码 / 消息 / 会话 / 用户宿主能力；描述式 UI 白名单 22 个组件（含安全的 `markdown` 富文本）；官网插件市场与 Agent 市场支持一键深链预填（仍需人工确认） |
| 界面 | 飞书式四栏（图标栏 / 分组栏 / 会话列表 / 聊天区）、统一设置页（外观 / 账号 / 布局 / 插件 / 站长 / 关于）、**全站公告弹窗提醒**（在线即时弹出，离线期间的公告下次进入聊天页补弹，关闭即标记已读；系统通知会话仅作存储，不在会话列表展示）、登录页背景色与特效（光晕/波纹/网格，访客可自选，本地持久化）、全站页面背景（预设色 / 自定义色 / 本地图片 + 网格 / 圆点 / 斜纹；图片自动压缩后存本机，全站生效；**入口只在设置页「外观」**）、连续消息分组、头像/昵称实时同步、中 / 英文切换、亮 / 暗 / 跟随系统主题 |
| 布局 | 分组栏 / 会话列表 / 详情面板均可**拖拽调宽**、双击分隔条在「常驻 / 抽屉」间切换，宽度与形态跨刷新保持，设置页可一键恢复默认 |
| 站长后台 | 概览统计、用户管理（搜索 / 筛选 / 封禁 / 强制下线 / 重置密码 / **语音与视频通话时长查看与调整**）、**通话管理**（当前连接明细与逐条 / 批量断开）、插件上下架、**全站公告**、操作审计、**注册邀请码**（批量生成 / 停用 / 原子核销）、系统设置（SMTP / Redis / 对象存储，密钥加密落库不回显；**站点名 / 注册开关 / 维护模式 / 消息长度 / 撤回时限 / 群上限 / 上传体积 / 登录锁定 / 通话开关与时长配额 / STUN・TURN・SFU・媒体域名白名单**即时生效） |
| 安全与运营 | **维护模式**（非管理员只见维护页，管理员仍可进后台关闭）、**注册邀请码**（后台批量生成 / 停用，原子核销）、**登录失败锁定**（按账号计数 + 临时锁定，与 IP 限流互补） |
| 邮件 | 验证码 / 找回密码 / 登录通知等邮件；支持 SMTP 与**腾讯云 SES**，模板 ID 后台可编辑并保存后热生效，模板缺失时可从仓库同步本地 HTML；未配置发信时重置链接仅落脱敏日志 |
| 运维 | 结构化日志（轮转 + 保留天数）、健康检查 `/api/health`、版本 `/api/version`、Prometheus `/api/metrics`（`METRICS_TOKEN` 可选保护，含 outbox / Agent SLO / 堆内存 / DB 池指标）、三级限流（Redis 共享配额可选）、WS Origin 白名单、**消息可靠分发 outbox**（同事务写入、`SKIP LOCKED` 消费、指数退避、死信列表与重放、租约 2 分钟可重领）、多实例 Redis Pub/Sub 踢线广播（跨实例消息广播仍属二期）、数据库备份（后台手动 / 定时）、附件孤儿清理、发行版一键安装与在线更新（**稳定版 / 尝鲜版（预发行版）双通道**，发现新 Release 可自动升级，`AUTO_UPDATE` 默认关闭，站长可在后台启停，仅 systemd 托管部署生效）、覆盖率脚本（单测 + 集成合并统计） |

**本期不做（二期）**：群管理员进阶权限、完整的水平扩展（Redis 限流与跨实例踢线已支持，outbox 与消息广播仍在单实例完成，多副本会让连在其他实例上的用户收不到消息，见 ADR-0001）、图片多选预览发送、Agent 月分区审计冷存 / 多租户沙箱隔离。一对一语音 / 视频通话与群聊语音通话已实现（WebRTC：媒体走 P2P / TURN / SFU，不经过主站业务进程；信令与通话状态仍在单实例内存，跨实例不共享，与 presence 同属二期边界）。

## 技术栈

| 层 | 选型 |
|---|---|
| 前端 | Vue 3 + Vite + TypeScript + Pinia + Vue Router |
| UI | **UnoCSS 原子类 + 自研控件层 `components/ui/Ui*`**（18 个 `Ui*` 控件 + 2 个设置辅助组件，含表格 `UiTable`、分页 `UiPagination`、表单字段壳 `UiFormField`）；**无第三方组件库依赖**（TDesign 与 Naive UI 均已移除）。图标为本地内联 SVG。颜色/圆角/字号/动效全部走项目自有 `--td-*`（`assets/tokens.css`）与 `--mc-*` 令牌，插件可直接换肤 |
| 大列表 | vue-virtual-scroller（消息流虚拟滚动） |
| 存储 | 本地磁盘（`DATA_DIR/uploads`）或 **S3 兼容对象存储**（MinIO / AWS S3 / OSS / COS），后台可切 |
| 实时 | 原生 WebSocket 封装（心跳 25s + 指数退避重连） |
| 后端 | Go（版本以 `server/go.mod` 为准，依赖链要求 1.26+）/ Gin / gorilla/websocket |
| 数据库 | MySQL 8.0 / GORM，utf8mb4；生产走 `migrations/` 版本化 SQL |

## 目录结构

```
modernchat-new/
├── docs/                       # 架构 / 规格 / 前端 / 运维 / 插件 / 法律 / 协作文档
├── deploy/                     # nginx 配置示例（裸机 / compose 两版）
├── contracts/                  # 跨端契约金样本（ws-frames.json / rest-samples.json + .sha256）
├── agentd/                     # Rust + Wasmtime 版 Agent 工具沙箱（试点，与 server/cmd/agentd 同契约）
├── website/                    # 官网（Vue 3 + Vite，无组件库）：落地页 / 文档站 / 插件与 Agent 市场 / 桌面客户端下载页（/download/） / 桌面客户端下载页 /download/
│   ├── public/content/docs/    # 由仓库文档同步生成的文档站内容（website/scripts/sync-docs.*）
│   ├── public/content/plugins/ # 由 scripts/sync-plugins.mjs 生成的插件副本 / index.json / agents.json
│   └── scripts/sync-docs.*     # 把 README / docs / server / web / website 文档同步到官网
├── plugins/
│   ├── examples/               # 用户插件示例（weather / dice / word-count / conv-stats / search-kit / page-kit / ai-chat / power-kit / markdown）+ 服务端插件清单
│   ├── server-examples/        # WASM 服务端插件示例（host-kit / qr-kit）
│   ├── agents.json             # Agent 市场单一真源（同步为官网 agents.json）
│   └── modernchat-sdk.d.ts     # 插件 SDK 类型声明
├── scripts/                    # install.sh / package-release.sh / update.sh / update-release.sh / uninstall.sh /
│                               # coverage.sh / dev-plugin.mjs / sync-plugins.mjs / check-contracts.mjs /
│                               # check-version.sh / baseline-ws.k6.js / agent-slo-bench.mjs
├── server/                     # Go 后端
│   ├── cmd/server/main.go      # 入口：config → db → hub → router → 优雅停机
│   ├── cmd/agentd/             # Agent WASM 工具沙箱独立进程
│   ├── cmd/wsbench/            # 单机万连接 WS 基线工具
│   ├── internal/
│   │   ├── config/ version/    # 环境变量解析 / 构建版本（ldflags 注入）
│   │   ├── model/ store/       # GORM 模型与响应视图 / 数据访问 + 迁移执行器 + secretbox + outbox
│   │   ├── api/<domain>/       # HTTP 传输层：auth / admin / chat / plugin / upload / site / user / migrate
│   │   ├── httpx/ middleware/  # 共享 HTTP 工具 / 鉴权、限流、维护、Ban、CORS 等中间件
│   │   ├── ws/                 # hub(64 分片) / serve / dispatch / presence / outbox / agent / call（含群语音与连接明细）
│   │   ├── sfutoken/ voicegw/  # SFU 短期房间令牌签发 / 语音凭据网关客户端（TURN 临时凭据）
│   │   ├── agentd/ agenttool/  # WASM 沙箱客户端 / Agent 工具注册表
│   │   ├── mcp/ cluster/       # MCP Streamable HTTP 客户端 / Redis 跨实例事件总线
│   │   ├── plugin/ serverplugin/# 用户插件 manifest/转译/SSRF / 服务端插件运行时
│   │   ├── service/ bounded/   # mailer / storage(本地+S3) / push / backup / updater / 有界异步队列
│   │   ├── logx/ metrics/      # 日志轮转 / Prometheus 指标
│   │   └── router/             # 全部路由与中间件装配
│   ├── migrations/             # 0001_init … 0052_call_quota_video（版本化 SQL，ExpectedVersion=52）
│   ├── tests/integration/      # 集成测试（-tags integration；需 MySQL，详见 server/README）
│   └── Dockerfile
├── web/                        # Vue 前端
│   └── src/
│       ├── core/               # 内核层：仅传输原语（network/http.ts、ws.ts、uuid、safeRedirect）+ message 信封判定
│       ├── api/                # 接口层：按域拆分的 REST 用例 + upload/ 上传编排 + types/paths
│       ├── lib/                # 应用层共享基础设施（clientIdentity / messageRules / notice / storage/）
│       ├── optional/           # 可选层（仅动态 import）：e2ee/ 端到端加密、agent/ 端侧 Agent
│       ├── stores/             # auth / ws / conversations(+indexing/drafts/members) / friends / favorites / plugins / prefs / layout / site / e2ee / agents / badge / callLauncher / groupCall / videoAutoLoad 等
│       ├── composables/        # useWebSocket、usePluginHost、notifications、announcement、localCache、useOverlay、videoPoster / singleVideoPlayback 等
│       ├── features/           # 业务模块边界（chat / contacts / settings）
│       ├── components/
│       │   ├── ui/             # 18 个自研 Ui* 控件 + SettingsRow / SettingsSegmented
│       │   ├── chat/           # 图标栏 / 分组栏 / 会话列表 / 消息流 / 输入区 / 详情面板 / 插件抽屉 / 收藏抽屉 / 通知抽屉 / E2EE 面板 / Agent 管理 / 审批弹窗等
│       │   ├── common/         # AuthScene / AvatarBadge / AppBackgroundPicker / PaneResizer / ContextMenu / ImageLightbox / VideoLightbox
│       │   ├── call/           # 一对一与群聊通话浮层（CallOverlay / GroupCallOverlay / logic / quality / sfu）
│       │   ├── admin/          # OwnerTransferPanel
│       │   └── declarative/    # 描述式 UI 白名单渲染器（22 组件，含 markdown）+ 插件面板
│       ├── types/proto.ts      # WS 帧与业务契约（前后端共用口径）
│       └── views/              # auth（登录/注册/找回/扫码确认/SSO 回调/维护页）/ chat / settings / legal / admin（含通话管理）
├── docker-compose.yml          # MySQL + 后端一键环境
└── bin/ dist-release/          # 本地构建产物 / 发行包输出（gitignore）
```

## 快速开始

### 方式零：生产服务器一键安装（宝塔面板风格）

全新 Linux 服务器（root）**一条命令**完成「装环境 → 下载发行版 → 建库 → 部署 → 给出访问地址」：

```bash
curl -fsSL https://github.com/modern-day-team/modern-chat-new/raw/main/scripts/install.sh | bash
```

脚本自动检测服务器架构（amd64/arm64）与发行版（apt/dnf/yum），下载对应的预编译发行包——服务器**无需 Go / Node / git**，全程不编译。交互问答都有默认值，直接回车即可全自动；也可环境变量预设（`RELEASE_TAG` 指定版本、`DOMAIN`/`DB_MODE` 等）。详见 [运维手册 §3.1](docs/ops/运维手册.md)。

发版流程：每次 PR 合并进 `main` 会自动发布一个 GitHub **预发行版**（tag `v<稳定版本号>-pre.<NNN>`，`pre.` 后三位编号从 `000` 开始递增；双架构附件与正式版相同，标记 `prerelease`，不会被 `latest` 更新通道选中，仅供测试验证；触发路径、编号分配与排障见 [预发行版](docs/ops/预发行版.md)）。正式发版时：更新 `CHANGELOG.md` 定版并同步 `web/`、`website/` 的版本号与官网版本常量后，先运行 `sh scripts/check-version.sh` 确认一致（以 CHANGELOG 最新正式版本为基准），再打 `vX.Y.Z` tag 推送——GitHub Actions 会自动打包双架构发行包并发布正式 Release（后台图形化更新与安装脚本从 Release 下载）；只有在无 Actions 或需要手动重打时，才在构建机运行 `scripts/package-release.sh` 并把 `dist-release/` 下的 tar.gz 与 .sha256 上传为 Release 附件。

### 方式一：Docker 一键起后端（本地开发）

```bash
docker compose up -d --build           # MySQL 8 + 后端（:8080），首次启动自动建表
cd web && npm install && npm run dev   # 前端 :5173
```

需要自定义密钥时修改 `docker-compose.yml` 中的 `JWT_SECRET`（如 `openssl rand -hex 32`）。

镜像构建时通过 build args 注入 `VERSION` / `COMMIT` / `BUILD_TIME`（`/api/version` 可查）；不传则回退 `dev` / `unknown`，构建上下文没有 `.git` 也不会失败。带版本构建并核对：

```bash
VERSION=$(git describe --tags --always) COMMIT=$(git rev-parse --short HEAD) \
BUILD_TIME=$(date -u +%Y-%m-%dT%H:%M:%SZ) docker compose up -d --build
curl http://127.0.0.1:8080/api/version
# 直接构建镜像：docker build --build-arg VERSION=v0.10.3 -t modernchat-server ./server
```

镜像源默认全部走官方源；国内网络可用 build args 覆盖（以下为第三方加速源示例，可用性与可信度请自行确认）：

```bash
GO_IMAGE=docker.m.daocloud.io/library/golang:1.26-alpine \
RUNTIME_IMAGE=docker.m.daocloud.io/library/alpine:3.20 \
GOPROXY=https://goproxy.cn,direct \
APK_MIRROR=mirrors.aliyun.com \
VERSION=$(git describe --tags --always) COMMIT=$(git rev-parse --short HEAD) \
BUILD_TIME=$(date -u +%Y-%m-%dT%H:%M:%SZ) \
docker compose up -d --build

# 直接构建镜像同理
docker build --build-arg GOPROXY=https://goproxy.cn,direct \
  --build-arg APK_MIRROR=mirrors.aliyun.com -t modernchat-server ./server
```

- `GO_IMAGE` / `RUNTIME_IMAGE`：构建阶段与运行阶段的基础镜像
- `GOPROXY`：Go module 代理，默认 `https://proxy.golang.org,direct`
- `APK_MIRROR`：Alpine 软件源域名（只填域名），默认 `dl-cdn.alpinelinux.org`

云端预构建镜像（GitHub Container Registry）：每次 PR 合并生成的预发行版与正式 tag 会由 `.github/workflows/docker-publish.yml` 构建 `linux/amd64` + `linux/arm64` 双架构后端镜像并推送（仅后端，不含 MySQL 与前端静态文件）：

```bash
docker pull ghcr.io/modern-day-team/modern-chat-new:latest      # 最新正式版（同时有 :X.Y.Z / :vX.Y.Z / :X.Y）
docker pull ghcr.io/modern-day-team/modern-chat-new:edge        # 最新预发行版（vX.Y.Z-pre.NNN 同时可精确拉取）
docker pull ghcr.io/modern-day-team/modern-chat-new:sha-1a2b3c4 # 任意工作流构建的提交镜像
```

镜像内的 `VERSION` / `COMMIT` / `BUILD_TIME` 由工作流自动注入（`/api/version` 可查）；可在 Actions 页面手动触发 `Docker Publish`（只推 `sha-<短哈希>`，不覆盖 `latest` / `edge`）。首次发布后若无法匿名拉取，在组织 Packages 设置里把 `modern-chat-new` 可见性改为 Public（工作流会尝试自动设置，权限不足时仅告警）。本地开发仍可用下面的 `docker compose up -d --build` 从源码构建。

### 方式二：手动运行

一条命令并行拉起后端与前端（后端带热重载：保存 `server/**/*.go` 自动重新编译并重启，编译失败时旧进程继续运行、错误直接打在终端）：

```bash
node scripts/dev.mjs                    # 后端 :8080（热重载）+ 前端 :5173
node scripts/dev.mjs all                # 再加官网 :5174
node scripts/dev.mjs server --no-watch  # 只起后端，不监听改动
node scripts/dev.mjs --help             # 全部目标与选项
```

首次运行前准备（脚本会检查并提示缺失项）：

```bash
cd server && cp .env.example .env          # 填 DB_DSN（需自备 MySQL 8.0；MIGRATE=false 时用 AutoMigrate 自动建表）
cd web && npm ci                           # 前端依赖；官网依赖在 website/ 下另装
```

需要手动分步启动时：

```bash
# 后端
cd server && go run ./cmd/server      # :8080

# 前端
cd web && npm run dev                 # http://localhost:5173，已代理 /api 与 /ws 到 :8080

# 官网（可选，另开终端）
cd website && npm run dev             # http://localhost:5174；开发态「进入聊天室」会跳到 :5173/app/
```

首个注册的用户自动成为站长（可访问 `/admin`：用户封禁 / 重置密码 / 插件全局下架）。

### 检查命令

```bash
# 推 PR 前推荐：按改动路径只跑相关检查组（与 CI 分组一致）
sh scripts/pre-push-check.sh

# 前端
cd web && npm run type-check && npx oxlint . && npx eslint . && npm run build
# 注意：不要用 npm run lint，它的两个子脚本带 --fix，会直接改写源码

# 后端
cd server && go build ./... && go vet ./... && go test ./...
cd server && go test -tags integration ./tests/integration/   # 需要本机 MySQL
```

---

## 产品与运营说明（仅文档，不展示在界面）

以下规则写给部署者与开发者，界面文案保持面向用户，不出现内部规则或开发期说明：

- **首个注册账号自动成为站长**（`role=admin`），之后注册的均为普通用户。站长后台提供用户封禁 / 解封 / 随机重置密码、插件全局下架。
- **忘记用户名**：系统不提供用户名找回。站长可在后台为该用户重置密码，再线下告知。
- **找回密码**：走注册邮箱。未配置 SMTP 时，重置链接只打印到服务端日志（见 `server/README.md` 的「日志」一节），需运维从日志取值转交用户。界面统一提示"若该邮箱已注册，重置链接将发送至该邮箱"，不暴露邮箱是否存在。
- **邮箱用途**：注册邮箱验证（默认开启，可后台关闭）、找回密码、换绑邮箱验证。首个注册账号豁免验证码但仍必须填邮箱。**开启验证但未配 SMTP 时注册直接 503**（仅首账号豁免，不再静默降级，防止绕过站点策略批量注册）。
- **升级**：部署机执行 `scripts/update.sh`（详见「更新与升级」），界面只显示当前构建版本，不显示运维命令。

## 插件开发

每个插件是一个 JS 文件（≤1MB），存于服务端，前端以 `srcdoc` 注入 sandbox iframe（`allow-scripts`，无 same-origin）加载。插件不接触 DOM、拿不到 JWT，只通过 `postMessage` 与主站桥接层通信，UI 一律以**描述式 JSON** 交由白名单组件渲染。

> **依赖裸 `fetch` 的插件已失效，必须改用 `mc.request`**（宿主注入的 SDK 对象名是 `api`，代码写作 `api.request`）。沙箱是 opaque origin，且 CSP `connect-src` 只放行 `allowedHosts`。详见 [插件开发.md](docs/plugins/插件开发.md)。

SDK 当前为 **v5**：在 v4 AI 代理之上新增会话管理、消息历史/修改、用户关系、文件上传等宿主 API，并新增 `tabs` / `steps` / `empty` / `loading` / `upload` 描述式控件；v1–v4 API 全部保留。管理员服务端插件支持 `declarative` 与 `wasm` 两种运行时：WASM 在受限沙箱中运行，可通过宿主 KV、受控 HTTP、AI、扫码、消息、会话与用户 API 扩展全站能力。

### 入口约定

在插件文件中定义 `__mcActivate(api)`，宿主加载时会注入 `api` 对象：

```js
// my-plugin.js
function __mcActivate(api) {
  // 1. 监听事件（权限 message:read）
  api.on('message:new', (frame) => {
    // frame: { type:'message', convId, from, content, msgType, ... }
  });

  // 2. 侧边栏面板（权限 ui:panel），按钮动作经 'ui:action' 事件回传
  api.addSidePanel({
    title: '天气',
    body: [
      { component: 'text', props: { content: '杭州 晴 22℃' } },
      { component: 'button', props: { text: '刷新' }, action: 'refresh' },
    ],
  });
  api.on('ui:action', ({ action }) => {
    if (action === 'refresh') {
      // api.request(...) 拉数据后重新 addSidePanel
    }
  });

  // 3. 注册自定义消息类型的渲染（权限 message:render）
  api.registerMessageRenderer('weather', (payload) => ({
    title: '',
    body: [{ component: 'text', props: { content: `${payload.city} ${payload.sky} ${payload.temp}℃` } }],
  }));
}
```

### SDK 一览

| API | 作用 | 所需权限 |
|---|---|---|
| `api.on(event, fn)` | 订阅 `message:new` / `message:recall` / `presence` / `conv:open` / `ui:action` | `message:read` |
| `api.send(convId, payload, msgType?)` | 发消息；对象自动 JSON 序列化 | `message:send` |
| `api.registerMessageRenderer(type, fn)` | 自定义消息类型 → UI 描述，主站在气泡内渲染 | `message:render` |
| `api.addSidePanel(desc)` | 提交侧边栏面板 UI 描述 | `ui:panel` |
| `api.storage.get(key)` / `set(key, value)` | 每插件独立命名空间存储（单值 ≤64KB） | `storage` |
| `api.request(url, opts?)` | 主站代为 fetch，仅放行 `allowedHosts` 匹配域名（受浏览器 CORS 约束） | `net` |
| `api.theme.apply(cssVars)` | 修改 `--td-*` 主题令牌，全站即时换肤 | `ui:theme` |

### Manifest

写在代码**首个块注释**里，服务端解析校验（名称/版本/权限/白名单不合法则拒绝安装）：

```js
/* {
  "name": "weather-demo",
  "version": "1.0.0",
  "description": "示例插件：侧边栏天气面板",
  "permissions": ["message:read", "message:send", "message:render", "ui:panel", "storage"],
  "allowedHosts": ["api.example.com", "*.openweathermap.org"]
} */
```

### 白名单组件

UI 描述仅接受 22 个组件：`text / image / button / input / select / textarea / checkbox / switch / segmented / card / list / divider / link / table / progress / badge / tabs / steps / empty / loading / upload / markdown`。props 只接受原始值；`link`/`image` 仅放行 `http(s)`；`markdown` 只接受纯文本原文（≤20000 字符），由宿主侧安全解析器渲染，链接仅 `http(s)`、禁用 `v-html`；白名单外组件、`javascript:` 链接一律拒绝渲染。详见 [插件开发.md](docs/plugins/插件开发.md)。

### 安装 / 升级

- **上传文件**：聊天页 → 插件管理 → 上传 JS
- **URL 安装**：服务端拉取前做 SSRF 防护（拒绝私网 / 回环 / 非 http(s)，限大小与超时）
- 安装后弹出权限清单，**确认后才启用**
- **升级**：再次上传同名插件即版本升级——复用同一条记录（id 不变、启停状态保留），已启用的插件确认后立即重载新代码
- 站长可在 `/admin` → 「插件」按插件名**全局下架**（对所有用户立即生效）

### 试一试示例插件

仓库自带九个用户插件示例（官网「插件市场」页可直接下载）、一个管理员服务端插件清单与两个 WASM 服务端插件示例：

- [`plugins/examples/weather.plugin.js`](plugins/examples/weather.plugin.js)：侧边栏天气面板 + 自定义 `weather` 消息类型
- [`plugins/examples/dice.plugin.js`](plugins/examples/dice.plugin.js)：掷骰子面板 + 自定义 `dice` 消息类型
- [`plugins/examples/word-count.plugin.js`](plugins/examples/word-count.plugin.js)：会话消息统计面板（`message:new` 事件 + storage 持久化）
- [`plugins/examples/conv-stats.plugin.ts`](plugins/examples/conv-stats.plugin.ts)：TypeScript 会话统计 + 消息右键菜单（`conv:read` / `ui:actions` / 表格 / 进度条 / 徽标）
- [`plugins/examples/search-kit.plugin.js`](plugins/examples/search-kit.plugin.js)：SDK v2 搜索工具箱（会话/消息搜索、草稿、剪贴板）
- [`plugins/examples/page-kit.plugin.js`](plugins/examples/page-kit.plugin.js)：SDK v3 完整页面 + 账号级服务端数据
- [`plugins/examples/ai-chat.plugin.js`](plugins/examples/ai-chat.plugin.js)：SDK v4 AI 对话页面（服务端统一代理）
- [`plugins/examples/power-kit.plugin.js`](plugins/examples/power-kit.plugin.js)：SDK v5 综合能力示例（会话/消息/文件与 tabs/steps/empty/loading/upload）
- [`plugins/examples/markdown.plugin.js`](plugins/examples/markdown.plugin.js)：Markdown 消息示例（宿主安全渲染 `markdown` 组件）
- [`plugins/examples/server-hello.plugin.json`](plugins/examples/server-hello.plugin.json)：管理员服务端插件清单（全站页面 + 静态 API）
- [`plugins/server-examples/host-kit`](plugins/server-examples/host-kit)：WASM 服务端插件，演示宿主 KV / HTTP / 消息 / 用户等宿主能力
- [`plugins/server-examples/qr-kit`](plugins/server-examples/qr-kit)：WASM 服务端插件，演示 `auth.qr.*` 扫码能力

1. 登录后点击侧栏「插件」图标 → 上传该文件 → 确认权限清单并启用
2. 右侧详情面板出现「天气（示例插件）」卡片：点「刷新数据」看面板更新，「发送到当前聊天」把天气发到当前会话
3. 消息气泡中该消息由插件自定义渲染（白名单组件卡片），而不是裸 JSON
4. 站长账号在 `/admin` → 「插件」分区可看到按名称聚合的安装记录，并执行全局下架

示例刻意不发起网络请求；接入真实 API 的写法（`net` 权限 + `allowedHosts` + `api.request`）见文件头注释。

---

## 协议概览

- **REST**：前缀 `/api`，除注册/登录/登出/找回/重置/健康检查/版本外均需 `Authorization: Bearer <token>`；错误统一 `{ "error": "msg" }`。登录会下发同源 `mc_auth` cookie，仅用于 `/uploads` 子资源与 WS 握手回退，REST 仍只认头。全量接口与字段见 [后端需求规格 §3](docs/backend/后端需求规格.md)。
- **附件**：`GET /uploads/**` 必须登录（`Authorization` 或 `mc_auth` cookie），禁止目录列举，缓存 `private, max-age=3600`。S3 模式的新文件由桶/CDN 提供，访问控制下沉。
- **WebSocket**：`GET /ws?token=<JWT>`（兼容旧客户端；token 缺失时回退 `mc_auth` cookie），Origin 白名单校验；**每一帧**都复核封禁与 `token_version`，不通过回 `error` 帧并断开。上行帧包含 `chat / typing / read / delivered / recall / edit / reaction / ping`，以及 `call.*`（一对一与群聊通话信令、媒体切换与连接明细）、`agent.invoke / agent.cancel / agent.approve`；下行帧包含 `message / message_update / recall / reaction / message_delivered / message_admin_deleted / read / typing / presence / user_change / conv_change / kicked / pong / error`，以及 `e2ee_state`、`call.*`、`agent_start / agent_delta / agent_end / agent_tool_call / agent_approval / agent_error`、`notice / disconnected / server_restart`。消息以 `clientMsgId` 幂等去重，单帧上行上限 64 KB；客户端离线补齐已读可用 `GET /api/conversations/:id/read-cursors`。详见 [设计文档 §7](docs/architecture/设计文档.md) 与 [后端需求规格 §3.3](docs/backend/后端需求规格.md)。
- **版本**：`GET /api/version` → `{version, commit, buildTime}`，用于核对升级是否生效。发行包由 `-ldflags` 注入；本地直接构建也可在 `server/.env` 配 `VERSION` / `COMMIT` / `BUILD_TIME` 覆盖默认值。

## 更新与升级

在部署机上**一条命令**完成升级；脚本会自动识别部署形态：

```bash
./scripts/update.sh                          # 发行版：下载最新 Release；源码：git pull + 编译；两者都热更新
./scripts/update.sh dev                      # 源码模式指定分支
./scripts/update.sh --no-restart             # 只准备产物，稍后自己挑时间切换
./scripts/update.sh --cold                   # 强制旧式重启（有秒级中断）
RESTART_CMD="sudo systemctl restart modernchat" ./scripts/update.sh
```

- **发行版部署（install.sh）**：从 `RELEASE_API_URL`（未配置时按 `RELEASE_REPO_GITHUB` / 默认官方仓库派生）查最新 tag → 下载对应 tar.gz + `.sha256` 校验 → 原子替换二进制 / 前端产物 → 优雅重启（蓝绿双实例，在线用户自动重连并补齐消息）。
- **源码部署（git clone）**：`git pull --ff-only`（本地有分叉会直接报错，不自动合并）→ `go build`（注入版本号）→ `npm ci && npm run build` → 蓝绿切换。

Windows 本地开发不走升级脚本：拉取后直接重新构建运行即可。

**核对是否生效**：`curl http://127.0.0.1:8080/api/version`，或看站长后台右上角的构建信息（`版本 · 提交 · 构建时间`）。

> **三种升级方式**：
> - **自动（默认关闭，仅 systemd 托管部署）**：设 `AUTO_UPDATE=true` 后按后台选择的更新通道（稳定版 / 尝鲜版预发行版）定时查 GitHub Release，发现新版本自动升级（与一键更新同一条链路：sha256 校验 + 原子替换 + 优雅重启，写 `auto_update` 审计）。默认关是因为发行包没有签名、sha256 与包同源，托管账号被接管时同源校验挡不住替换。站长也可在后台「在线更新」页签凭当前登录密码启停（`PUT/DELETE /api/admin/update/auto`，偏好持久化到 `DATA_DIR/logs/update-auto`，重启后仍生效）；`WEB_UPDATE=false` 会一并关闭；Docker / 无 systemd 裸机不自动更新。详见运维手册 §4.2。
> - **图形化**：站长后台 → 在线更新页签，选择「稳定版 / 尝鲜版」通道后一键升级 + 自动重启。统一从 GitHub Release 下载预编译发行版（sha256 校验，无需本机编译），不再有源码编译更新方式。安全边界：仅站长可用、目标版本来自 Release 服务端（不接收用户输入）、操作写审计、仅 systemd 托管部署可用、`WEB_UPDATE=false` 可整体关闭。风险与脚本升级本质相同（站长账号可触发代码更新），请保管好管理员账号。
> - **脚本（推荐生产 / 无人值守）**：仓库源码部署用 `scripts/update.sh`（git pull + 编译）；发行包安装目录用 `scripts/update.sh`（下载新 Release 校验替换后重启），详见运维手册 §4。

## 部署

- **一键安装**：`scripts/install.sh`（宝塔面板风格：环境自检补装 → 下载发行版（无需 Go / Node / git）→ 建库 → systemd + nginx → 输出站点地址，详见运维手册 §3.1）
- **Docker**：`docker compose up -d --build` 起 MySQL + 后端；前端构建后可由 `deploy/nginx.compose.conf` 的 nginx 容器托管（用法见 `docker-compose.yml` 末尾注释）
- **裸机**：`go build -o modernchat-server ./cmd/server`；前端 `npm run build` 产物交 Nginx，`/api` 反代 `:8080`，`/ws` 加 `Upgrade` / `Connection` 头（`deploy/nginx.conf.example`）
- **HTTP/2 与 HTTP/3**：示例 nginx 配置默认开启 HTTP/2（`http2 on`），并给出 HTTP/3 的 QUIC 监听与 `Alt-Svc`；需要 nginx ≥ 1.26（带 `http_v3_module`）、TLS 1.3 与放行 UDP 443，浏览器 ↔ nginx 之间生效，回源与 WebSocket 仍是 HTTP/1.1（详见运维手册 §3.4）
- 生产必须设置：`GIN_MODE=release`、`JWT_SECRET`（≥32 字节，缺省拒绝启动）、`FRONTEND_URL`（WS Origin 白名单 + 找回密码链接）、`MIGRATE=true`
- 配置（DB DSN、JWT_SECRET、SMTP）走环境变量，不进仓库
- 本期为**单实例**架构（在线状态、Hub 路由与消息 outbox 消费都在本进程内存）；多副本部署会让连在其他实例上的用户收不到消息，水平扩展列入二期

## 仓库

- 远端：<https://github.com/modern-day-team/modern-chat-new>（分支 `main`）
- 提交约定：每完成一个模块 `git add -A` → commit → push

## 许可证

本项目采用 [Apache License 2.0](LICENSE) 授权，Copyright 2026 Sun-Si-Cheng。

在遵守许可证的前提下可自由使用、修改与分发（含商业用途）；再分发时需保留版权与许可声明，修改过的文件需注明变更。完整条款见 [LICENSE](LICENSE)。

## 协议与合规

站内提供[用户协议](/terms)与[隐私协议](/privacy)页面（中英双语，登录页与个人资料弹窗均有入口），正文维护在 [`web/src/content/legal.ts`](web/src/content/legal.ts)。

自建实例对外运营前，务必替换 `legalMeta` 中的运营主体、联系邮箱与域名，并参阅 [docs/legal/README.md](docs/legal/README.md)（含协议条款与实现代码的对应表、不同法域的合规提示）。
