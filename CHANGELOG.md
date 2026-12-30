# 更新日志

本文件记录 ModernChat 的重要变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

> 项目当前处于 `0.x` 阶段，`0.MINOR.PATCH` 中 MINOR 递增表示可能不兼容的变更。

---

## [未发布]

### 修复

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

## [0.19.0] - 2026-12-30

### 新增

**群聊语音通话（mesh）**：群会话头部新增「发起群语音通话」入口，单聊与群聊均可语音通话
- **信令**：新增 `call.group.join/leave/offer/answer/cand/relay` 帧；服务端按会话维护一路群通话（每会话同时只允许一路，成员上限 32），成员加入/离开时广播 `call.group.state` 成员快照，成员间 offer/answer/candidate 定向转发；设备断线自动将其从群通话移除
- **拓扑**：前端 mesh——每个成员与其它成员各建一条 RTCPeerConnection；约定 userId 较小的一方发起 offer，避免双方同时 offer 的协商冲突
- **路线**：内网直连（host）→ P2P（srflx）→ TURN 中继；任一成员连接失败即请求全员切中继（服务端广播 `call.group.relay`，全员重建连接走 relay）
- **STUN**：可配置多台，通话时测速选延迟最低的一台；只填一台时直接使用
- **配额**：沿用月度时长上限与 30/10 分钟提醒、用尽自动结束的既有逻辑

### 修复

**后台系统设置面板样式丢失（运维卡片文字挤在一起）**：`AdminSettingsPanel.vue` 原本没有 scoped 样式块，模板里用到的 `mc-ops__*` / `mc-settings__*` 等 14 个类在拆分面板时被当作死样式删掉
- 补齐 `mc-ops__stats/stat/dir/backups/backup-name`、`mc-settings__actions/field--wide/hint/note/textarea/loading/save/test-to`、邮件模板列表类样式
- `AdminView.vue` 补回在线更新弹窗使用的 `mc-admin__watch-dirs*` 样式

**站长可在后台配置语音通话服务器**：系统设置新增语音网关地址/共享密钥（签发 TURN 临时凭据）与静态 TURN 兜底（地址/账号/密码）、STUN 列表、强制全员中继开关、普通用户每月通话时长
- `/api/call/config` 改为「后台配置优先 → 环境变量兜底」，后台保存后立即生效，无需改 `.env` 重启
- 密钥只写不读、加密落库；`/api/site` 新增 `call.configured`（仅暴露是否已配置，不含任何凭据），前端仅在「开启通话 && 已配置语音服务器」时显示通话图标

## [0.18.0] - 2026-12-30

### 新增

**每次 PR 合并进 main 自动发布预发行版**：`.github/workflows/prerelease.yml` 把「合并即出包」做成常态，测试环境不用等下一次正式发版
- **触发**：`workflow_run`（AI PR Review 成功完成后轮询 PR 合并，覆盖 Auto Merge 用 `GITHUB_TOKEN` 合并后不触发 `push` 工作流的情况）+ `push main`（人工合并 / 直接推送）+ `workflow_dispatch`（手动补发，`force=true` 强制重打）；失败 / 取消 / 关闭未合并的 PR 跳过
- **版本与产物**：tag 为 `v<CHANGELOG 最新正式版>-pre.<NNN>`——前段为稳定版本号，后段为 `pre.` + 三位预发布编号（从 `000` 开始按该稳定版递增，如 `v0.16.0261226-pre.000`）；编号由 publish 作业扫描同基线已有 tag 后原子创建 tag 预留，并发合并不撞号，同一合并提交重跑复用同 tag；基准版本取合并提交上的 `CHANGELOG.md`；复用 `scripts/package-release.sh` 打包双架构附件并发布 `prerelease=true` 的 GitHub Pre-release（标题固定为 tag 本身，说明带合并提交、对比链接与测试环境安装 / 更新命令）
- **不影响正式通道**：预发行版不写回 `package.json` / `links.ts`；GitHub `/releases/latest` 只返回最新正式版，安装脚本默认 `latest`、后台在线更新与自动更新都不会选中预发行版；测试时用 `RELEASE_TAG=<预发行 tag> bash install.sh` 或 `./scripts/update.sh <预发行 tag>` 显式指定
- **幂等与正式版隔离**：同一 PR 重跑 / 多次审查成功时，已存在且四个附件齐全则跳过（`workflow_dispatch` 勾选 `force` 强制重打）；`release.yml` 忽略含 `-` 的预发行 tag，`check-version.sh` 的最新 tag 提示也跳过预发行 tag
- **文档**：新增 [预发行版](docs/ops/预发行版.md) 权威文档（触发路径、`v<稳定版>-pre.<NNN>` 版本号与原子编号分配、幂等 / 权限 / 安全边界、安装更新命令与排障），README / Git 规范 / 运维手册 / 项目组架构与官网中英文镜像同步链接

**本地开发一键启动 `scripts/dev.mjs`（后端热重载）**：把「开三个终端 + 改后端手动重启」压成一条命令
- **并行拉起**：`node scripts/dev.mjs` 默认起后端 :8080 + 前端 :5173，`all` 再加官网 :5174；`server` / `web` / `website` 可单选，`--no-watch` 关闭热重载
- **先编译再替换**：监听 `server/` 下 `.go` / 迁移 SQL / `.env` 改动（忽略 `_test.go` 与运行期 `data/`、`logs/`），`go build` 成功才停旧进程；编译失败时旧进程继续提供服务并打印错误，修复保存自动重试；Windows 用 `.next` 换名避开运行中 exe 不可覆盖
- **启动前体检**：端口占用（8080 / 5173 / 5174）、`node_modules`、`server/.env`、Go 工具链缺失都给明确中文提示；前端直接 `node vite.js` 启动，省掉 npm 包装层
- **退出干净**：Ctrl+C 结束整棵进程树（Windows `taskkill /T`、POSIX 独立进程组），临时可执行文件一并清理

**一键 push 前自检 `scripts/pre-push-check.sh`**：push 前只跑与改动相关的检查组，把 PR「推 → 读 AI 意见 → 改 → 再推」的返工循环压到 1 次
- **按改动路径条件执行**：分组语义对齐 CI 的 filter job——`server/` 或 `contracts/` → 后端 gofmt / vet / test，`web/` 或 `contracts/` → 类型 / lint / 单测 / 分层 / 契约 schema，`website/` → 官网 type-check / lint / i18n，`agentd/` → fmt / clippy / test，`deploy/` → nginx -t；无论改什么都跑「版本 / 契约金样本 / 插件市场 / 文档同步」四个一致性检查
- **PR 体量预警**：排除生成副本 / 锁文件 / 指纹后统计有效改动，超 20 文件 / 800 有效行打 warning（与代码审查技能清单 §5 同口径），超 30 文件 / 1000 行提示先拆 PR
- **口径选项**：`RACE=1` 加 `go test -race`、`FULL=1` 另跑 web / website / WASI 构建（与 CI 完全对齐）；环境缺失时该组跳过、exit 2 提示由 CI 兑底

**语音通话接入 TURN 凭证网关与月度时长配额**：普通用户每月默认 300 分钟语音通话时长，管理员与站长不受限

- **按用户签发 TURN 凭据**：新增 `voicegw` 客户端与语音凭证网关（HMAC-SHA256 签名），`/api/call/config` 按登录用户签发 TURN REST 临时凭据（`username = <过期时间>:<用户名>`），不再下发静态账号；凭据只经登录接口下发，不写日志
- **ICE 择优**：支持配置多台 STUN 服务器，前端先测速再选用最快的一台（只有一台时跳过测速）；通话按「内网直连 → P2P → STUN/TURN 中继」顺序建连
- **强制中继**：管理员可在系统设置里开启「强制语音通话全部走中继」（`iceTransportPolicy: relay`），便于在受限网络下排查
- **月度时长配额**：新增 `call_quota` 表按账期记录已用秒数；发起与接听时校验额度，剩余不足 30 分钟、10 分钟时分别提示一次，之后常驻显示倒计时，额度用尽自动结束通话并提示「本月时长已用尽！」
- **管理端**：系统设置新增「强制中继」「STUN 服务器列表」「普通用户每月通话时长」三项

**语音消息波形与拖动进度**：语音气泡从「一根细进度条」换成 24 根峰值波形，可以点、拖、按键盘定位
- **按需解码**：历史语音仍然 `preload="none"`，未点击前只画等高占位柱、不发任何请求；首次播放或首次拖动时才 `fetch` → `decodeAudioData` → 提峰值，解码完立即关闭 `AudioContext`
- **波形缓存**：峰值按音频 URL（最多 200 条）写进 localStorage，重进会话首屏直接出真实波形、不重复请求；缓存损坏或音频不可解码时静默退回占位柱，不影响播放
- **拖动 seek**：波形区是 `role="slider"`，点击 / 按住拖动都会跳转进度；拖动时暂停、松手按原播放态续播，拖出气泡也能继续跟随（监听挂在 window，触屏 `touch-action: none` 防滚动抢手势）
- **键盘可达**：`←/→`（含 `↑/↓`）±1s、`Home/End` 定位首尾，带 `aria-valuemin/valuemax/valuenow/valuetext`
- **纯逻辑下沉**：峰值提取 / 重采样 / 缓存收进 `web/src/components/chat/voiceWaveform.ts`（+ 测试），`VoiceMessage.vue` 只做渲染与交互；气泡宽度随时长从 148px 到 236px（原 96–220px，给波形留出空间）

**插件管理抽屉的「功能设置」更可用**：权限、依赖与列表此前只有平铺标签，插件一多既找不到也看不懂
- **权限分组与风险标注**：按「读取数据 / 发送与写入 / 界面 / 网络与存储」四组展示（安装、升级确认弹窗同样分行），`message:send`、`conv:write`、`ui:host`、`file:upload`、`net`、`ai` 标为高风险；补全 15 项权限的中英文案（此前 `ui:actions`、`conv:read`、`conv:write`、`ui:host`、`file:upload`、`ui:page`、`data`、`ai` 会直接显示原始权限名）
- **搜索与状态筛选**：支持按名称 / 描述 / 权限 / 域名 / 依赖搜索，「全部 / 已启用 / 已停用 / 需处理」四档带计数；空态区分「没装插件」与「筛没了」
- **依赖可点定位**：依赖标签按就绪状态着色（未安装 / 版本不符 / 未启用为 danger），点击清空筛选并滚动高亮到被依赖的插件
- **卸载前提示反向依赖**：确认弹窗列出依赖它的插件（含是否运行中），避免卸掉地基后其它插件启动失败
- **纯逻辑下沉**：分组 / 筛选 / 反向依赖收进 `web/src/components/chat/pluginSettings.ts`（+ 测试），组件只做渲染（沿用 `pluginDeps.ts` 的做法），不新增任何权限判定

**官网文档站：本页目录 / 标题锚点 / 代码复制 / 侧栏筛选**：24 篇文档里运维手册、接口规格动辄上千行，此前只能靠浏览器 Ctrl+F，而侧栏 24 个链接在一屏里也铺不完

- **本页目录**：正文落地后由 `h2` / `h3` 生成，≥1360px 固定右侧并随滚动高亮当前小节；窄屏收成可折叠抽屉（内部限高滚动）；触发带内没有标题时保留上一项，长小节到底部高亮不会突然消失
- **标题锚点**：`h2` / `h3` 生成稳定 id（中文保留原字、标点折成 `-`、重名追加序号），hover 或键盘聚焦才显示 `#`，可分享到具体小节；带锚点直开文档时正文异步落地后补一次定位（路由 `scrollBehavior` 跑在正文之前拿不到元素）
- **代码复制**：代码块右上角「复制代码」，复制结果写进 `role="status"` 供读屏，触屏设备常显
- **侧栏筛选**：按标题 / 描述 / 文件名即时过滤，空分组连标题一起隐藏，无命中给出提示
- **顺手修的两个版面问题**：`.doc` 用 `padding` 简写把容器左右 gutter 冲成 0（正文与标题贴着屏幕边，窄屏尤其明显）；侧栏比一屏还高，sticky 后底部几篇永远点不到（改为自身滚动）

- **引入 Rust：首个试点是 Rust + Wasmtime 版 agentd（`agentd/`）**：Agent 工具沙箱新增 Rust 实现，与 `server/cmd/agentd` 的进程边界和 HTTP 契约逐项一致（`/healthz`、`/metrics`、`/v1/execute`、Bearer 常量时间鉴权、三个同名指标、同一套 `AGENTD_*` 环境变量与默认值），主服务零改动即可切换与回退（`AGENTD_ADDR` 指过去）。执行面按 Wasmtime 惯用法重写：模块按 `mtime` + 长度在进程内缓存并在启动预热（替换模块不再重启）、超时用 epoch 中断（100ms 粒度）、内存上限用 `StoreLimits`、`proc_exit(0)` 视为成功、编译失败清缓存不留旧版本；`tiny_http` + 一请求一线程复刻「HTTP 不设并发上限 + 8 路闸门 + 1s 排队报忙」的语义。含 27 个单元/端到端测试（HTTP 契约与鉴权、真实 WASI 回显、输出上限三态、`proc_exit` 语义、epoch 超时中断、坏模块换新）与独立 CI job；试点期不纳入版本校验与发行包，说明见 `agentd/README.md`

**GitHub Actions 工作流详细日志**：7 个工作流（`ci.yml` / `ai-review.yml` / `merge-authorization.yml` / `delete-merged-branch.yml` / `release.yml` / `codeql.yml` / `cache-warm.yml`）统一补上可排障的日志
- **运行上下文 / 结果汇总**：每个 job 首步打印事件、PR、ref/sha、run id、runner 等上下文（`::group::` 折叠），末步 `if: always()` 输出状态与耗时并写 `$GITHUB_STEP_SUMMARY` 摘要
- **判定依据不再静默**：filter 输出改动文件数与每组首个命中路径及退化原因；Gatekeeper 输出增量基线/结论、推理档位命中文件与 glob、生效配置（密钥仅显示是否配置）；Merge Authorization / Delete Merged Branch / Release 逐条输出判定与耗时
- **不泄露密钥**：`SENSENOVA_API_KEY` 不落日志，`DB_DSN` 脱敏展示；文档见 `docs/ops/运维手册.md` §9.5

### 变更

**在线更新改为统一从 GitHub 拉取发行版，新增稳定版 / 尝鲜版（预发行版）通道**

- **双通道**：站长后台「在线更新」的「更新方式（二进制 / 源码）」替换为「更新通道」——稳定版取 GitHub 最新正式 Release（`/releases/latest`）；尝鲜版（`beta`）取最新预发行版（Prerelease，`vX.Y.Z-pre.NNN`）与最新正式版中版本号最高者，同主体版本下预发行版视为正式版之后的构建。手动检查、立即更新与自动更新全部跟随所选通道，偏好持久化到 `DATA_DIR/logs/update-channel`
- **移除旧更新方式**：源码在线编译、实时源码监控（`PUT/DELETE /api/admin/update/watch`）、目录配置与一键部署（`update/dirs`、`update/bootstrap`）及其 UI/配置（`SOURCE_WATCH_DEFAULT_ON`、`UPDATE_SOURCE_DIR`、`UPDATE_GIT_URL`）已下线；`scripts/update.sh` 仍保留仓库源码升级用途
- **接口调整**：新增 `PUT /api/admin/update/channel`（`{channel:"stable"|"beta"}`，审计 `web_update_channel`）；`GET /update/check` 改收 `?channel=`，`POST /update-jobs` / `update/start` 改收 `{channel?}`；状态响应 `mode` 改为 `channel`，自动更新状态新增 `channel` 并随通道切换即时重排；`PATCH /update-settings`、`POST /update/mode` 保留兼容（旧 `{mode:"release"}` 视为 `stable`）
- **自动更新**：`AUTO_UPDATE` 仅 systemd 托管部署生效，按当前更新通道定时检查 GitHub Release，发现新版本复用同一条下载 → sha256 校验 → 原子替换 → 重启链路；切到尝鲜版后可自动追预发行版，切回稳定版后只追正式版
- **文档**：同步更新运维手册 §4.2、后端需求规格、API 文档、RESTful 规范、设计文档、预发行版说明与 `.env.example`

### 修复

**前端内核（`web/src/core`）健壮性：请求取消、上传与存储边界收口**
- **调用方取消不再误报超时**：`http.ts` 的 `request` / `rawFetch` 现在正确响应调用方传入的 `AbortSignal`——预取消不发请求，进行中取消原样抛 `AbortError`（此前 `rawFetch` 直接覆盖 `signal` 导致取消失效，`request` 把主动取消误报成「请求超时」），并在结算后移除 abort 监听
- **上传层统一网络错误与清理**：`putToPresigned` 补上网络层失败重试与中文提示（与 POST 直传一致，不再把英文 `TypeError: Failed to fetch` 冒给用户）；`confirmUpload` 网络失败给出可读提示；`uploadWithProgress` 结算后移除 abort 监听，避免已完成 XHR 残留回调
- **IndexedDB 迟到的打开结果不再泄漏**：`onblocked` / `onerror` 已降级为 null 后才触发的 `onsuccess` 立即 `close()` 该连接
- **WS 心跳通道生命周期收口**：`WsChannel` 的 `visibilitychange` 监听随连接挂载/摘除（重建通道不再向 `document` 累积旧引用），心跳统一走 `sendPing()`，pong 超时定时器捕获当次 socket，不会误关重连后的新连接

**agentd（Rust 试点）：输出超限被误报成「执行失败」、退出时切断在跑的工具**
- **输出上限判定失效**：输出管道容量只比上限多 1 字节，模块分块写时最后一笔会被整笔拒绝，缓冲区恰好停在上限上，于是「输出超过上限」被报成「工具执行失败」。容量改为「上限 + 64KiB 余量」，并把「管道被写满 + 执行报错」同样归为超限，两种形态都与 Go 版 `cappedWriter` 语义一致（新增 `tools/fill-wasi` 覆盖恰好成功 / 略超 / 写满三态）
- **闸门名额泄漏**：并发名额改用 RAII 凭证（`GatePermit`），执行路径 panic 不再永久占住一个名额
- **退出切断在跑的工具**：收到 SIGTERM/SIGINT 后先停止接收新请求、等活跃执行收尾（预算 + 10s）再退出，不再把主服务正在等的调用切断成「agentd 请求失败」（对齐 Go 版 `srv.Shutdown`）
- **线程堆积**：活跃请求上限（256）改在 accept 循环里判断，不再先创建线程再回 503，避免慢客户端把 OS 线程堆上去

### 性能

**AI PR 审查提速：按生产代码分档、收缩送审 diff、压缩网关等待**：高风险生产代码审查深度不变（完整推理 + 双遍 + critical 3 票 + fail-closed + 增量审查条件），纯文档 / 镜像 / 测试不再消耗模型预算
- **按实际代码动态分档**：「判断推理档位」先用 `GATEKEEPER_NON_CODE_PATHS` 剔除 `*.md` / `docs/*` / 官网镜像 / `*_test.go` / `*.test.ts` / 锁文件，`.github/**`、`.gatekeeper.yml` 与审查技能清单仍豁免并走完整推理；第二遍专项审查开关由 `GATEKEEPER_DEEP_REVIEW` 静态 1 改为按生产代码是否命中 deep 路径动态输出 `deep=1/0`，取不到文件列表时仍按高风险处理
- **送审 diff 瘦身**：`.gatekeeper.yml` 的 `ignore` 在英文镜像 `website/public/content/docs/en/*.md` 之外，继续忽略 `CHANGELOG.md` / `docs/**` 与各类测试文件——文档一致性由 CI `repo` job、测试由 CI 单测保障；实测 PR #255 的 14 个改动文件只有 3 个生产代码文件进入 prompt（从 ~54k 字符大幅收缩），消除第二遍因长 prompt 300s 超时白等
- **按档位设模型超时**：`GATEKEEPER_LLM_EXTRA.timeout` 由统一 300s 改为完整档 180s / 快速档 120s，避免超时长尾；实测正常审查约 2 分钟
- **缩短网关空等**：可达性预检由 5 次 × 10s + 4 × 15s 退避（最坏 110s）压到 3 次 × 5s + 2 × 5s（最坏 25s）；执行异常重试由 3 次、退避 45s→90s 改为 2 次、10s→20s，拿到真实 verdict 仍直接采用不重试
- **CI 与 AI 审查不再抢 runner**：`ci.yml` 的 filter 与 `scripts/pre-push-check.sh` 对齐，只改工作流定义（`*.yml`，除 `ci.yml` 自身）时不强制全组（应用代码未变，应用组按其他路径判定；常跑组与 Gatekeeper 照跑），改 `ci.yml` 或 `.github/` 其他路径仍全组（fail-safe）

**WS 连接恢复提速与 E2EE 解密热路径**：断网/切后台恢复不再干等退避，密文消息不再重复解码与重复取钥
- **握手超时**：`WsChannel` 新增 10s 握手超时，`CONNECTING` 卡死（代理静默丢包等）时主动关闭并进入重连，不会永久停在连接中
- **立即恢复**：`online` 事件与页面回到前台时，连接已断开则立即重连（跳过 full jitter 退避剩余等待），连接还在则补一帧 ping 探活；监听器在自动重连周期内保持挂载、主动 disconnect 才摘除
- **E2EE 信封只解码一次**：新增 `parseEnvelope` / `decryptParsed`，`enc2.` 的 keyId 与候选密钥轮试复用同一份 nonce / 密文视图；`envelopeKeyId` 只解码前 8 个 base64url 字符（不再为 4 字节 keyId 解码整条长密文）
- **取钥不占解密槽位**：候选密钥准备移到 16 路解密并发槽位之外，首次打开含大量密文的会话时并发消息共用同一取钥 flight，不会占满槽位把实时消息堵在队列里；候选密钥列表按会话 + keyId 缓存并在密钥变更 / 轮换时失效，旧 CK 回退已挂载时不重复 X25519 ECDH

**前端内核本地缓存去重复解析（`core/storage/boundedCache`）**：语音时长 / 波形缓存每次读取都把整张最多 200 条 JSON `parse` 一遍
- **原始串比对的解析镜像**：按 `storageKey` 缓存已解析 map，每次读取只比对 `localStorage` 原始串（变了就重新解析，其它标签页写入 / 清空自动失效）；写入在浅拷贝上修改，`setItem` 失败不污染镜像，`readBoundedMap` 返回副本
- 同一条语音重复读时长 / 波形时不再重复解析整张缓存 JSON；写入同样跳过旧的全量 `JSON.parse`

**AI PR Review 升级 Gatekeeper 0.9.4**：移除 0.9.3 起不再需要的 access key 门禁，用上并发审查与请求复用
- **工作流升级**：`ai-review.yml` 固定版本 0.9.2 → 0.9.4（wheelhouse key / 下载 / 安装三处），`cache-warm.yml` 同步；删除「检查 Gatekeeper 访问 Key」step、所有 `steps.secret` 条件、`GATEKEEPER_ACCESS_KEY` 环境变量与退出码 3 分支，仓库只需 `SENSENOVA_API_KEY`
- **0.9.4 内置并发与复用**：第一遍 / 第二遍专项审查并发（按 `finding_key` 去重）；critical 多票校验跨 finding 共享 4 路并发池；变更文件上下文并发读取；OSV 依赖扫描与模型调用重叠；GitHub PR 元数据与 diff 并发、评论 id 复用、基线配置 / ledger / rules 并行；OpenAI SDK 自动重试显式关闭（`max_retries=0`）
- **文档与缓存**：`运维手册` §9 与英文镜像同步删除 access key 配置 / 退出码 3 说明并更新版本；合并后运行 `gh workflow run cache-warm.yml --ref main` 预热 0.9.4 wheelhouse

**AI PR Review 按风险分档推理**：非高风险 PR 关闭思考，单次审查从 2~4 分钟压到数十秒
- **推理分档**：`ai-review.yml` 新增「判断推理档位」step，按 PR 改动文件是否命中 `GATEKEEPER_DEEP_REVIEW_PATHS` 或补充安全路径（`.github/**`、`agentd/**`、`web/src/optional/**`、`.gatekeeper.yml`、`docs/collaboration/代码审查技能.md`）选择 `GATEKEEPER_LLM_EXTRA`：高风险保持 `reasoning_effort=low` + 第二遍专项审查，其余用 `reasoning_effort=none` 关闭思考、只跑主审查；路径列表移到 job 级 env 供第二遍与推理分档共用
- **依据**：实测单遍 `completion_tokens` 1~2 万且绝大多数是推理 token，关闭思考后只剩实际 findings 文本，审查耗时预计降到数十秒级；确定性安全/依赖扫描与 critical 3 票校验保持不变，取不到文件列表时按高风险处理（fail-safe）；快速档未产出有效 verdict 时不消耗重试配额、立即回退 `reasoning_effort=low` 重跑一次，保证门禁不因提速选项失效

**PR 门禁与 CI 提速**：修掉 Go 缓存失效、Auto Merge 不再等审查完成，并加增量审查
- **Go 缓存修复**：`server` job 与 `release.yml` 的 `actions/setup-go` 显式指定 `cache-dependency-path: server/go.sum`——仓库根没有 go.sum，此前每次 `Restore cache failed`，Go 模块与构建缓存全程冷启动（实测 `go vet` 87s、`go test -race` 128s）；修复后 `go vet` / `staticcheck` / 竞态测试与集成测试共用同一缓存
- **增量审查**：上一次结构化审查通过（评论记录的 head 上 Gatekeeper job/CLI 两条 check 全部 success）且 head 有变化时，向 `gatekeeper review` 传 `GATEKEEPER_INCREMENTAL=true`，只审上次 head..当前 head；上次有 critical、执行异常、被取消或尚无记录时仍全量重审。重试判定改为看 `--json` 的 verdict：缺失或 `UNKNOWN` 才重试，带降级备注但已有结论（增量回退 / 深度审查不可用）不再重复调用模型
- **Auto Merge 与审查并行**：`Auto Merge` job 去掉 `needs: review`，PR 事件到来即开启原生 auto-merge（是否合并仍由规则集必过检查决定，含 Gatekeeper）；Gatekeeper 通过后立即 Squash，省去等 review 完成才调度本 job 的 10~15 秒
- **Gatekeeper 安装缓存**：新增默认分支的 `cache-warm.yml`（每周一定时 + 手动 dispatch）预热 `~/.cache/gatekeeper-wheels`，`ai-review.yml` 恢复后用 `--no-index --find-links` 本地安装（每次约 26s→4s；缓存缺失自动回退联网下载，首次可 `gh workflow run cache-warm.yml --ref main` 立即预热）
- **其它**：`merge-authorization.yml` 打开 `cancel-in-progress` 避免同一 PR 连推排队；Go job 的 MySQL health-interval 5s→2s

**本地自检与单测复跑提速**：`pre-push-check.sh` 的 web eslint 检查加 `--cache`（首次约 30s，之后只查改动文件）；`localSearch` 性能对照测试显式放宽 30s 超时，避免全量 `npm test` 并行跑 48 个文件时被 CPU 抢占误报失败

**Gatekeeper 第二遍专项审查改按高风险路径触发**：纯 UI / 文案 / 样式的小 PR 不再付双遍调用成本
- 新增 `GATEKEEPER_DEEP_REVIEW_PATHS`（`server/internal/**`、`server/cmd/**`、`server/migrations/**`、`contracts/**`、`web/src/core/**`、`web/src/types/proto.ts`、`web/src/stores/e2ee.ts`、`deploy/**`）：命中才跑第二遍，未命中只跑一遍且审查评论标注「跳过第二遍」；需要给某个 PR 补双遍时把对应路径加进列表即可
- critical 候选校验保持 3 票：只在出现 critical 候选时才多花调用，误报 critical 会直接阻断合并、引发人工返工，不降

**CI 按改动路径条件触发应用组**：纯文档 / 变更日志 / 根级脚本的 PR 不再等无关的 4~5 分钟 Go 集成测试
- `ci.yml` 新增 filter job：PR 上按分叉点（merge-base）以来的改动路径判定应用组——`server/`、`contracts/` → 后端（Go）；`web/`、`contracts/` → 前端（web）+ E2E；`website/` → 官网；`agentd/` → Rust agentd；`deploy/` → nginx；`.github/` 变更强制全组，push main 全量照跑
- 跳过的 job 上报 "Success" 不阻塞必过检查（GitHub 官方语义），6 个必过 check 名在每个 PR 上都有上报；故刻意**不**拆成按 paths 触发的多 workflow——整个 workflow 不跑时 check 变「未上报」，PR 永久卡红
- filter 任何异常（取不到 diff 等）全组置 true，等价旧全量行为

**服务端请求平面固定开销：日志属性零装箱、指标计数去全局锁**：中间件链不随业务量变，但每个请求都要付一遍
- **Logger 去 `[]any` 装箱**：`attrs := []any{...}` 与 `append([]any{"request_id", id}, attrs...)` 每个请求分配两次切片，数字还要装箱；改用栈上 `[10]slog.Attr` + `LogAttrs`，字段与顺序逐字不变（4.9–5.3µs / 656B / 3 allocs → 2.8–3.1µs / 80B / 1 alloc，约 1.6–1.75x）
- **指标计数表换 `sync.Map`**：`ObserveHTTP` / `ObserveHTTPLatency` 每请求各拿一次 `RWMutex.RLock` 且与 `/api/metrics` 渲染互斥，改为无锁读 + `insertMu` 只保护首次建 series，512 条上限与 dropped 语义不变（4 核并行约 1.4x）
- 全链路（空 handler + 完整中间件链）29 allocs / 1738 B → 24 allocs / 1498 B；新增 `BenchmarkPlaneFull` 与两组 A/B 基准作回归护栏
- **试过并撤回**：RequestID 批量取随机（共享缓冲 + 互斥锁在 8 核并行下反而比逐请求 `crypto/rand.Read` 慢 3.4 倍；`sync.Pool` 分块只有单核 1.2x、4 核打平），Go 1.24+ 的 `crypto/rand` 已是进程内 DRBG，保持原样，只补并发唯一性用例

**agentd（Rust 试点）：WASI 链接器与 `InstancePre` 复用、冷启动并发只编译一次**
- 40+ 个 WASI 函数定义从「每次执行注册一遍」改为进程内构建一次复用；模块缓存里存 `InstancePre`（编译 + 导入链接），执行时直接实例化
- 每工具一把编译锁：8 路并发首次调用从「各自编译一遍」收敛为「编译一次 + 其余命中缓存」
- 本机 release 实测（Windows/MinGW）：回显单次 241µs → 187µs，8 路并发吞吐 7.0k → 8.9k 次/秒，冷启动 8 并发首调 155ms → 54ms

### 重构

**Web 端移除 Naive UI，UI 层完全自有**：UI 控件此前分两套——自研 `components/ui/Ui*` 与 Naive UI 残余（表单/表格/声明式节点），后者需要 `naiveTheme.ts` 手工对齐 `--td-*` 令牌，改令牌时不会自动跟随
- **声明式 UI 渲染器**（插件面板/消息卡片）：按钮、输入、选择、复选、开关、分隔线改用 `Ui*` 控件，多行输入改原生元素；删除按需加载 `NSelect` 的 `DeclarativeSelect` 包装，渲染出口不再包 `NConfigProvider`
- **登录/注册/找回密码**：表单改用原生 `<form>` + 新增 `UiFormField`（字段壳只管控件与错误文案）+ 自研 `validators` 校验，行为对齐旧规则（失焦校验单字段、提交校验全部、值变化清除已解决错误）；`UiInput` 新增 `blur` 事件
- **后台表格**：新增 `UiTable`（原生 table + 泛型 SFC，保留 `colKey`/`title`/`width`/具名插槽/`row-click`/`#empty` 契约）与 `UiPagination`（首尾恒在、当前页两侧各 1、最多 7 格）；用户/插件/服务端插件/审计/群组五张表零模板改写
- **移除**：`naive-ui` 依赖（21 个传递包）、`NaiveConfig.vue`、`naiveTheme.ts`、`NaiveTable.vue`；后台 `AdminView` chunk gzip **154.6 → 24.4 KB**，全站产物 gzip **503.8 → 377.5 KB**

**内核瘦身：E2EE 与端侧 Agent 下沉为可选层（`web/src/optional/`）**：设计文档一直写「内核尽量薄」，但这两个能力的实现和 `http.ts` 平级住在 `core/` 下，占内核代码 18%
- **下沉**：`core/crypto` → `optional/e2ee`、`core/ondevice` → `optional/agent/ondevice`、`core/agentPreset.ts` → `optional/agent/preset.ts`；`runOnDeviceAgent` 与 `readAgentPresetQuery` 改动态 import，端侧 Agent 实现不再进主包（`agent-*.js` 独立 chunk）
- **上移**：密文前缀判定 → `core/message/envelope.ts`（渲染要同步判断且无密码学原语）、Agent 信封 JSON 解析 → `core/message/agentEnvelope.ts`、base64url/UTF-8 → `core/codec/bytes.ts`（零依赖）
- **闸门**：新增 `scripts/check-layers.mjs` 并接入 CI，禁止 `core/` 静态 import `optional/`；`import type` 与动态 import 放行，例外登记在 `ALLOW` 并注明原因

**拆分两个超大模块**：没有行为变化，只是把职责分开、补上模块边界
- **上传底座**：`core/network/uploadWithProgress.ts`（646 行）→ `core/network/upload/` 六个模块（task / xhr / retry / presign / env / tracked）+ barrel，消除「文件名与导出函数同名」的歧义
- **会话 store**：`stores/conversations.ts`（2241 → 2069 行）抽出 `conversations/indexing.ts`（热路径索引与 IndexedDB 缓存队列）、`conversations/drafts.ts`（草稿去抖与输入态）、`conversations/members.ts`（成员缓存）；发送 / 帧处理 / Agent 流式（约 1400 行）暂不拆，需先补帧处理回归测试

### 修复

**AI PR 审查不再被一次网络抖动刷红**：Gatekeeper 0.9.x 是单线路、单 key，`token.sensenova.cn` 从 GitHub runner 偶发连不上就 `APITimeoutError` / `ConnectTimeout`，`--fail-closed` 直接把整条门禁判红，PR 卡在「审查失败」上只能人工重跑（2026-12 的 #230 即此情况，`feat/server-plugin-db-read` 那一串分支也反复复现）
- **预检**：审查前用 `curl` 打 `${GATEKEEPER_LLM_BASE_URL}/models` 最多 5 次（每次 10s 超时），`000` 视为不可达、401/404 都算通；不可达直接 fail-closed 失败，不再白等 7 分钟才超时
- **有限重试**：只在「执行异常 / `--json` 里没有 verdict」时重试，最多 3 次、退避 45s→90s；拿到真实结论就按结论处理——重试永不覆盖 critical（避免把一次 BLOCK 刷成绿，也不重复烧 token），退出码 3（key 缺失）不重试
- **判定不看退出码**：fail-closed 下执行异常实测为 2（运维手册旧文写的 1 是 0.9.0 之前的观测），因此以 `--json` 的 `degraded` / `verdict` 为准；job `timeout-minutes` 30 → 40 容纳 3 次尝试，`pip install` 拆成独立步骤避免被重试重复执行

**手机端（<768）体验修复**：聊天页此前只在桌面浏览器上验收过，手机上存在一批"能用但难用"的问题
- **iOS 聚焦输入框整页放大**：`font-size < 16px` 的输入框在 Safari 获得焦点时会被整页放大且失焦不还原（聊天输入框 14px、搜索框 13px）。手机媒体查询把 `input/textarea/select` 统一提到 16px；`UiInput` 包装层补 `min-w-0`，否则放大后的固有宽度会把「搜索框 + 新建按钮」撑出容器（320px 下右侧按钮被截掉）
- **刘海屏 / 手势条遮挡顶栏与输入区**：viewport 补 `viewport-fit=cover` 与 `interactive-widget=resizes-content`，新增 `--mc-safe-*` 令牌（取 `env(safe-area-inset-*)`）并在 `body` 统一内边距；对话框、抽屉、轻提示、转发选择、上传浮层这些 `position: fixed` 浮层自己引用令牌。`html/body/#app`、对话框、抽屉、全屏播放器的高度补 `100dvh`，不再被地址栏伸缩顶住
- **手机上根本打不开详情面板**：<lg 布局把详情面板强制收起（只剩抽屉形态），但入口按钮的显示条件是「已是抽屉形态」，默认配置下点不开群成员 / 群设置。改为窄屏一律显示入口，点击时先切抽屉形态再展开（`openDetailPane`）；抽屉右上角新增显式关闭按钮（手机没有 Esc）
- **会话头的通话 / 详情按钮压住群名**：三个绝对定位浮层按钮改为 `MessagePane` 的 `#actions` 插槽，参与头部弹性布局，长群名由自己的省略号截断；顺带修掉「详情面板常驻时按钮浮到详情栏上」。手机端收成 28px 方形按钮 + 2px 间距，320px 屏标题仍有 84px
- **单栏模式下的留白与截断**：<768 会话列表栏改为 `flex: 1 1 auto`（原先固定 300px，390px 屏右侧空一条底纹、320px 屏截掉右半边）；未选中会话时主区整个隐藏（只隐子元素会留十几像素窄条）；被隐藏面板的拖拽分隔条（6px）一起隐藏，不再留下拖不动的空白
- **320px 输入区工具压住「发送」**：6 个工具 + 发送在 320px 宽下溢出重叠，工具行改为可横向滚动（隐藏滚动条）并在 <480 收窄间距，390px 及以上无需滚动
- **断点 768 / 767 不一致**：`MessagePane`、`MessageComposer` 的 `max-width: 768px` 改为 `767px`，与 `ChatLayout` 的 `<768` 互补，第 768px 不再出现「返回按钮显示但仍双栏」
- **其它手机端调整**：图标栏 56 → 48px（新令牌 `--mc-rail-w`，抽屉 `left` 偏移同源）、消息头高 56 → 52px 且左右留白 20 → 12px、消息列表留白 20 → 12px、返回按钮触摸目标 28 → 40px、空态卡片内距收一档

---

## [0.16.0261226] 2026-12-26

### 修复

**头像改为公共 /avatars 路由**：此前头像存于受登录态保护的 /uploads，其它账号与 CDN 回源（不带 Cookie）读到 401 会统一回落默认头像。现改为落盘 dataDir/avatars、走 /avatars/ 免鉴权公开路由（public 长期缓存），启动时幂等迁移历史 /uploads 头像引用；对象存储部署继续返回 CDN 公网地址
- **单聊无法关闭端到端加密**：关闭分支按群主/管理员角色判定，但单聊成员行角色恒为 `member`，导致单聊恒返回 403；改为单聊任一成员可关、群聊仍限群主/管理员。成员查询的数据库错误不再被吞成 403，返回 500 并记日志
- **Outbox 租约回收不递增重试次数**：worker 领取后崩溃/被杀时每次租约到期都原样重领，`attempts` 永不增长、毒消息进不了死信；现在租约过期回收计一次失败尝试（达到上限转 `failed`）。就绪探针的积压统计同时纳入 `processing` 行（按租约到期时刻计逾期），不再在 worker 停滞时误报健康
- **离线 Web Push 并发无上限**：改为固定 worker 池（进程级 8 路并发名额），不再为每条「消息 × 收件人」各起一个 goroutine
- **端到端加密 P0 正确性与安全修复**：加密消息的媒体引用重新上报 GC 保护集（重发也保持明文直发）；全局加密开关经站点配置同步到在线客户端；关闭加密后仍向成员下发已有托管密钥以解密历史；加固 GC 保护集校验并清理僵尸保护项；会话密钥不再明文落盘，隔离账号身份并清理过期缓存（#204）
- **端到端加密历史密文兼容**：兼容旧逐成员包装的历史密文并校验旧身份迁移归属；取钥合并为单次 JOIN 查询成员/开关与旧密钥行；旧 CK 回退增加每会话密钥版本校验，开关变化/登出后不再回填（#207）
- **视频音量归零**：音量滑到 0 时同步设置 `video.volume`，解除静音后不再停在 0（#201）
- **依赖安全升级**：`vite` 升至 8.4.5，修复开发服务器网络暴露导致的远程代码执行（GHSA-p4f5-76q4-ffq7，critical）；传递依赖 `semver` 升至 6.3.2 / 7.8.6，修复 range 解析正则拒绝服务（GHSA-rfgr-cjwv-66j6，moderate）。web 与 website 官方源 `npm audit` 均归零

### 新增

- **服务端插件 `db.read` 只读数据库能力**：按《服务器插件.md》实现。manifest 增加 `db` 配置（`tables` / `maxRows` / `timeoutMs`）与 `db.read` 权限位；新增 `dbproxy.go`（vitess sqlparser 判定只读、递归提取表名、白名单/行数上限 500/结果集字节上限 512KB/超时上限 5s、拒绝 SELECT…INTO、锁定读、LOAD_FILE 等危险函数）、`dbgate.go`（加载阶段授权闸门，未授权/空白名单直接拒绝加载）；`db.query` 宿主调用带限流（60 次/分）与脱敏审计；新增 `DB_READ_DSN` / `DB_READ_ALLOW_TABLES` 配置与独立只读连接池；文档新增 S6 章节
- **官网首页体验完善**：补齐「快速开始」三步流程、「部署清单生成器」与常见问题折叠区；清单生成器带域名/IPv4 校验、加载/空/成功/错误态；代码块复制失败改为可见提示；部署标签支持方向键切换；优化桌面与移动端布局及暗色主题表现
- **会话密钥版本化轮换（enc2 信封）**：会话密钥支持版本化轮换（迁移 `0049_e2ee_key_versions`：`e2ee_conv_secrets.key_id` + 历史版本表）；新消息用 `enc2.` 信封携带 `keyId`，客户端按历史密钥环解旧密文；输入区加密按钮支持手动轮换会话密钥，轮换后广播 `e2ee_state` 让成员重取密钥（#208）
- **端到端加密本地体验**：支持在本地已解密消息与缓存中搜索 E2EE 聊天记录；收藏夹与会话列表预览回填本地解密明文；解密后本地还原 @ 提醒与高亮；重新开启且无历史密文时安全轮换会话密钥；主密钥回退 `JWT_SECRET` 时启动告警（#206）

### 性能

- **后端鉴权热路径不再反射（约 2.1x）**：`ParseToken` 对本站签发的规范 HS256 token 走自建快路径（头部逐字节比对 → base64 → `hmac.Equal` → 一次结构化 JSON 解码），非规范形态才回退通用解析器。每条已认证请求（REST Auth、`/uploads` 媒体鉴权、WS 握手）从 8.2µs / 2824B / 59 allocs 降到 4.0µs / 1600B / 17 allocs；同时只接受 HS256，排除 `alg` 混淆。
- **后端限流键表去掉全局互斥锁（8 核 6.5x）**：`LimiterStore` 改为 `sync.Map` + 条目内原子时间戳，命中已有桶的读路径不再取全局锁，只有「首次建桶」与「有界淘汰」加锁。256 个 key 并发下 8 核 190ns → 29ns 且随核数继续下降；单核略贵约 14ns。有界（10 万键）与「只淘汰最久未访问」的语义不变。
- **后端发消息链路少一次数据库往返（1.76x）**：成员校验与会话属性（系统会话 / 全员禁言 / 单聊）由 `MemberOf` + `ByID` 两次点查合并为一次 `conversation_members JOIN conversations`（`MemberWithConversation`），chat / edit / delivered 三条上行链路共用；`delivered` 是逐消息逐读者触发的高频帧，收益最大。200 人群基准 5.02ms → 1.97ms、allocs 218 → 111（约 2.55x）。
- **端到端加密解密热路径**：解密密文切片零拷贝传入 Web Crypto、优化大输入 base64url 编码、缓存 AAD 并按密钥字节复用 `CryptoKey`、解密队列区分实时/历史优先级并按消息 id 去重、取钥合并成员/开关查询并串行化并发未命中、已缓存密钥时打开会话不再重复取钥（#203 / #205）
- **消息合并热路径**：服务端消息并入本地列表由「每批四次全表操作（重建 Set/Map、全表排序、整表重建索引）」改为「一遍线性归并 + 增量索引」，800 条缓存下批量消息合并快 6.1 倍、单条乐观确认快 6.8 倍；同时修掉同批重复 id 插两遍、裁剪后已读水位回退、直插到 pending 之后的消息在只做归并时丢失三个缺陷
- **本地消息搜索**：搜索循环不再每条消息重建小写正文（改为按消息 id 缓存、正文改写自动失效），单会话搜索只读该会话的缓存记录而非整库 getAll；2 万条消息逐字输入快 2.2 倍，单会话搜索读取的缓存记录约从 4 万条降到 800 条
- **会话侧栏排序**：消息到达但会话位置没变时不再复制整个有序数组、不再触发侧栏整表 diff（500 会话下该路径 1.8µs → 0.2µs/帧，快 8.1 倍；顺序变化时才重排）

### 重构

- **后端超长文件按职责拆分（零行为变更）**：`service/updater.go` 1,833 行拆为 7 个文件（模式判定 / Release 查询 / 执行入口 / 解包替换 / 源码构建 / 重启 / 执行工具），`ws/dispatch.go` 1,191 行拆为 5 个文件（分发与限流 / 聊天链路 / 轻操作 / 离线推送 / 成员校验）；函数签名与函数体未改写，同包拆分不涉及接口与数据变更
- **前端网络层归位**：`src/api/uploadWithProgress.ts` 迁至 `src/core/network/`，去掉 `core` 反向依赖 `api` 的倒挂；`formatDuration` 只保留 `composables/format` 一份实现（此前通话计时对小数秒会显示 `00:59.6`）
- **会话存储按职责拆分**：`store/conversation.go` 1,202 行拆为 7 个文件（基础读写 / 成员 / 偏好与已读 / 邀请 / 单聊 / 列表视图 / 系统会话），同包拆分无行为变更
- **补会话规则测试**：`IsPublicGroup` 与 `CanBypassMuteAll` 的表驱动用例（全员禁言的豁免判定）
- **接口层按域拆分**：1,204 行的 `core/network/endpoints.ts` 拆为 `endpoints/` 目录（类型集中一处、各域 api 各一文件），对外仍从 `@/core/network/endpoints` 导入，调用方零改动
- **本地缓存打开逻辑统一**：消息缓存 / 上传缓存 / 视频首帧缓存共用同一个 IndexedDB 打开器；上传缓存此前一次打开失败就会整场失效、也不处理库版本变更，现在统一为「失败降级且下次重试、版本变更关库重开」
- **版本逻辑补测试**：新增 `compareVersion` / `versionParts` / `pickReleaseAsset` 表驱动用例，覆盖更新判定与安装包挑选的关键分支
- 路线图、优先级与每阶段的验证/回滚口径见[设计文档 §14 重构路线图](docs/architecture/设计文档.md)

## [0.16.0] - 2026-12-20

### 修复

**API 响应被共享缓存导致后台列表为空、提示「服务返回了无法解析的响应」、其他账号看到默认头像**：宝塔「网站加速」插件 site_speed 与 nginx 全局 `proxy_cache` 按 URL 缓存了 `/api/` 与 `/uploads/` 响应，缓存命中时会把其他账号的数据或鉴权失败响应发给当前用户。后端现在对 `/api` 全部响应下发 `Cache-Control: no-store, no-cache, must-revalidate`（401 同样禁止缓存），`/uploads` 响应补 `Vary: Cookie, Authorization`；部署侧已全局关闭 site_speed、注释全局 `proxy_cache` 并清空缓存目录。
**视频首帧每次刷新都要重新下载整段视频**：`VideoThumb` 抓帧结果现在持久化到 IndexedDB（上限 300 条，按保存时间淘汰），刷新页面或重开会话直接命中本地首帧，不再为抓帧重复拉取视频字节。
**缓存队列 thenable 告警**：写入结果改用 `Promise.resolve(result).catch(...)` 处理，兼容非 Promise 的 thenable，避免误报同步写入失败。

### 新增

**在线视频预览支持音量调节**：`VideoPlayer` 控制条新增音量滑杆与数值显示（0-100），拖动立即生效；拖到 0 自动静音，拖离 0 自动取消静音；媒体就绪后同步当前音量与静音状态（换源保持档位）。新增中文「音量」/英文「Volume」文案与对应单测。

## [0.15.0] - 2026-12-19

### 修复

- **代码审查缺陷修复 PR 门禁（#162 rebase + 回归修复）**：分支 rebase 到最新 main 并解决冲突；`reauthPassword` 改用 `passhash.Check`（对齐 Argon2id 迁移，修复编译错误）。站长模型回归：概览「站长数」与 `role=admin` 筛选改按 owner+admin 统计（`CountManagers`），避免首个账号被补任站长后概览显示 0 人；集成测试期望随之恢复。修复迁移 SQL 的 OR 优先级（好友 status 过滤），并改用 GORM 查询构造器消除 Gatekeeper 的 SQL 拼接 critical。处理审查 warning：`AdminDeleteMessage` 消息不存在返回 `(false,nil)`、`ClearHistory` 未读游标取 `max(cursor, cleared)`、`Leave` 先校验成员再判会话类型防枚举、`initInboxes` 失败改为可重试 500、`MarkRead` 兜底分支要求 `upToID>0`、`getBool` 悬空注释归位。

### 新增

- **WS 契约补 JSON Schema 并接入 CI 逐帧校验**：新增 `contracts/ws-frames.schema.json`（draft 2020-12），用 `oneOf` + `type` 常量逐帧判别、`additionalProperties: false`，覆盖 18 个客户端帧与 30 个服务端帧；新增 `web/scripts/check-contracts-schema.mjs`（依赖 `ajv` + `ajv-formats`，以 `npm run check:contracts` 暴露），在 `web` job 里执行——`repo` job 刻意不装 npm 依赖，所以指纹校验仍留在那里。此前的契约只有「样本 + 指纹」，能发现副本被手改，但发现不了样本本身结构错误（字段类型写错、漏字段、时间格式退化成非 RFC3339）。接入时立刻暴露一个真问题：`read` / `typing` / `recall` / `reaction` 四个 `type` 在两个方向形状不同（客户端不带 `userId`），共用命名空间会互相覆盖，schema 因此按方向用 `C_` / `S_` 前缀分开定义。校验器刻意做成逐帧而不是整份 oneOf：一条坏帧会让 ajv 把其它分支的失败原因全吐出来（几百行噪音，真错误被埋掉）
- **可选单二进制部署（`-tags embedweb`）**：新增 `server/internal/webui`，用构建标签把 `web/dist` 嵌入二进制，自托管可以只分发一个可执行文件、不配 nginx 托管静态资源。默认不嵌入（仓库里没有构建产物，做成默认会让 `go build ./...` 直接失败），未加标签时 `Assets()` 返回 `nil`、不注册兜底路由，行为与改造前一致。静态服务语义收窄到「只服务静态站点」：`assets/` 前缀按内容哈希给一年 `immutable`，`index.html` 与其余文件 `no-cache` 保证发版立刻生效；无扩展名的路径回退 `index.html`（刷新 `/chat` 不 404），带扩展名却缺失的路径返回 404（缺失的 `.js` 绝不能以 200 返回 HTML）；只允许 GET/HEAD，路径穿越被 `path.Clean` + `fs.ValidPath` 双重挡掉；`dist/` 缺失或没有 `index.html` 时只记 error 日志并跳过挂载，不影响服务启动。`/api/`、`/ws`、`/uploads/` 下的未匹配路径仍返回 404，不回退成 HTML
- **视频首帧海报捕获工具**：新增 `web/src/composables/videoPoster.ts`——`captureVideoPoster` 用临时 `<video>` + `<canvas>` 解码并抽取一张小尺寸首帧（默认 640×360 / JPEG 0.72），带 `AbortSignal`、15s 超时与完整资源释放（暂停、移除 src、canvas 置 1×1、跨域自动设 `crossOrigin`），`getPosterFrameSize` 按比例缩放且不放大；配套 3 个单测。作为独立可复用工具提供，不改动现有 `VideoPlayer` 的自动加载/大小确认/内存保护逻辑
- **三端同步开发（门禁 / 契约 / E2EE 行为）**：桌面端补入与核心一致的 AI PR Review（Gatekeeper 0.9.2 / sensenova-6.9-flash）、Merge Authorization、Delete Merged Branch 工作流与 `.gatekeeper.yml` / 代码审查规则；移动端审查工作流由 0.9.1 / 6.8-flash-lite 对齐到 0.9.2 / 6.9-flash，两端 README 记录需管理员配置的 `DEVELOPERS` 变量与 `GATEKEEPER_ACCESS_KEY` / `SENSENOVA_API_KEY` 密钥。三仓 WS 金样本指纹统一为 `726df610…`。《项目组架构与集成》能力矩阵更新：desktop 技术栈改为 Tauri 2 + React 19 + shadcn/ui、Agent 流式与工具审批已实现；mobile 群管理/收藏/合并转发/通知随大分支合入、H5 E2EE 改为 WebCrypto 真加解密、扫码确认支持相机扫描。《客户端接入指南》补充 E2EE 解密重试与 pending 口径（最多 6 次短退避 + 正在解密占位，三端一致），桌面端与移动端据此补齐实现；设计文档新增 §13.48 实施记录。

- **HTTP/2 与 HTTP/3（QUIC）部署支持**：示例 nginx 配置在原有 HTTP/2（`http2 on`）基础上新增 UDP 443 的 QUIC 监听与 `Alt-Svc: h3`，浏览器可直接以 h3 访问；`/app/`、`/app/assets/` 与 `sw.js` 这些自带 `add_header` 的 location 同步重复声明 Alt-Svc（nginx 的 `add_header` 不跨层级继承）。`docker-compose.yml` 的 web 示例改用 `nginx:1.27-alpine` 并映射 `443/tcp` 与 `443/udp`；一键安装脚本注明它生成的是纯 HTTP 站点，启用 TLS 后如何补 h2/h3、还要放行 UDP 443。前置条件（nginx ≥ 1.26 且带 `http_v3_module`、TLS 1.3、前置 CDN 需自行开启）、验证命令与边界（回源与 WebSocket 仍是 HTTP/1.1，Go 侧无需配置）写入运维手册 §3.4；CI 新增 `nginx` job，用官方 1.27 镜像对两份示例跑 `nginx -t`，避免 QUIC / Alt-Svc 语法回归

- **前端 Playwright 浏览器冒烟并接入 CI**：新增 `web/playwright.config.ts` 与 `web/e2e/smoke.spec.ts`，`npm run test:e2e` 在真 Chromium 里验证三件事——登录页能否渲染、启动过程有没有未捕获异常、未登录访问受保护深链（如 `/join/:token`）是否被守卫重定向到登录页并带上 `redirect`。覆盖的是 happy-dom 完全测不到的白屏级失败（模块加载顺序、样式入口、顶层 `await`、`index.html` 内联脚本）。Vitest 的 include 收窄到 `src/**/*.test.ts`，避免默认规则把 `e2e/*.spec.ts` 也跑进单测。`/api/**` 全部用 `page.route` 打桩、`/ws` 用 `page.routeWebSocket` 关闭，因此 CI 不需要 MySQL 与后端进程；CI 新增独立 `e2e` job（浏览器安装与 web job 分开），失败时上传 trace。踩到两个环境坑并写进文档：`vite` 的 base 是 `/app/`，`baseURL` 必须带上；本机 Node 解析 `localhost` 优先 `::1`，`webServer.url` 写 `127.0.0.1` 会一直等不到就绪
- **自动加载视频偏好与内存保护**：设置页新增「自动加载视频」开关（默认关闭）及自动加载大小上限（默认 15 MB，可设为 1–1024 MB，支持 0.1 MB 精度）。开启后仅自动预加载不超过上限的视频，点击仍由用户开始播放；大小未知的远端视频由已鉴权的后端确认对象大小（对象存储常因 CORS 拦截浏览器 HEAD），同页限制 2 路并发探测，切换视频或卸载会取消未完成的检查；取不到大小时保留手动加载。首帧加载后轻跳以绘制视频封面，不自动播放。阈值高于 512 MB 保存前需再次确认；页面 JS 堆占用达到 2 GB（或更低的实际堆上限的 85%）时自动恢复 15 MB 并关闭自动加载，再刷新页面提示用户。偏好保存在当前浏览器；此保护依赖 `performance.memory`（Chromium 系），不是整机或其它标签页的内存监控。
- **存活 / 就绪探针拆分**：新增免鉴权 `GET /api/livez` 与 `GET /api/readyz`（`/api/health` 保留兼容）。存活探针不访问任何外部依赖；就绪探针检查数据库 ping 与 outbox 积压——最早一条待分发事件逾期超过 5 分钟、积压查询失败或数据库不可达时返回 503，未启用 outbox 的降级环境自动跳过积压检查。探针单次检查 2 秒超时，数据库卡死时快速返回而非把探针拖成超时；维护模式不影响这两个端点。据此可把「重启进程」与「摘流」分开配置（运维手册 §6）

- **口令哈希升级为 Argon2id，历史 bcrypt 在登录时自动升级**：新增 `server/internal/passhash` 统一入口，新口令写成 PHC 字符串（19 MiB / 2 轮 / 1 线程）。bcrypt 无内存硬度、且 72 字节以上被静默截断，但它仍是存量账号与旧站导入账号的格式，因此校验侧两种都认，登录成功且参数落后时用新算法重算并写回。这条升级路径只改 `password_hash`、**不推进 `token_version`**，不会把用户其他设备踢下线。迁移 `0048` 把 `users.password_hash` 放宽到 `VARCHAR(255)`（保持 60 会让新哈希在严格模式下直接报错、非严格模式下被截断成永远验不过的值）；时序抹平用的 dummy 哈希改为每次进程启动随机生成，不再写死常量。口令长度规则仍保持 6–72 字节不变
- **请求关联 ID（`X-Request-Id`）**：新增 `middleware.RequestID`，为每个请求确定一个关联 ID，写进响应头 `X-Request-Id` 与请求日志（`request_id` 字段，排在最前）。上游 nginx 用内置 `$request_id` 透传时沿用同值，access log 与应用日志因此可以对上；应用只接受 `^[A-Za-z0-9._-]{8,64}$` 的上游值，带换行/引号/超长的值一律替换为新生成的 32 位十六进制随机串——这个头会原样进日志，不校验等于开放日志注入。示例 nginx 配置的四个回源 location 都已加 `proxy_set_header X-Request-Id $request_id;`
- **对象存储直传直连源站、加速域名仅用于读取**：浏览器直传（腾讯云 COS / AWS S3 / MinIO 的 POST 表单与预签名 PUT）始终指向对象存储源站域名，不再把 POST 表单发到 CDN 加速域名（CDN 通常只缓存 GET，转发表单 POST 会返回 400 MalformedPOSTRequest / 403 AccessDenied，大文件上传被提前拒绝时浏览器表现为 `net::ERR_HTTP2_PROTOCOL_ERROR`）；`storage.publicBase` 加速域名只用于生成消息里的读取地址。管理员面板「加速域名」输入框下保留未配置加速域名的风险提示。
- **端到端加密默认开启并由服务端托管会话密钥**：新会话与存量会话默认启用 E2EE（迁移 `0047_e2ee_escrow` 回填 `e2ee_enabled`）。服务端新增 `e2ee_conv_secrets` 表，主密钥为环境变量 `E2EE_MASTER_KEY`（缺省由 `JWT_SECRET` 派生），会话密钥以 AES-256-GCM 封存（AAD `mc-escrow-ck|<会话 id>`）；`GET /api/e2ee/conversations/:id/key` 对已验证成员直接下发可用的会话密钥，换设备或重新登录不再需要口令身份与成员间封装分发。后台群聊消息接口会用托管密钥解密 `enc1.` 密文供管理员审查，解密失败保留原文。聊天端不再暴露用户侧 E2EE 开关，改由系统设置「端到端加密（E2EE）」全局控制（默认开启，`e2ee.enabled`）；关闭后全部会话按明文收发。
- **对象存储全厂商浏览器直传**：只要配置了任意厂商的对象存储，上传默认由浏览器直接上传到对象存储，不再经业务服务器中转。按服务商选择直传协议：腾讯云 COS、AWS S3、MinIO 与自建 S3（`custom`）使用带 `content-length-range` 的表单 POST policy；阿里云 OSS、华为 OBS、百度 BOS、火山 TOS、金山 KS3、UCloud 使用预签名 PUT（无法在签名里约束文件大小），由新增的 `POST /api/upload/confirm` 在服务端核验对象实际大小与类型，超限时自动删除该对象。
- **直传凭据改为一次性消费**：`POST /api/upload/confirm` 取到凭据后立即作废（原子消费），单次签发最多触发一次服务端校验；凭据一旦取出即失效，后续任何校验失败（含参数与凭据不一致）都需重新 presign；凭据条数上界 4096（超出淘汰最早到期者），有效期与预签名 TTL 对齐（预签名到期后再宽限 5 分钟）。
- **「上传失败时允许服务器中转」开关**：后台新增该开关（默认关闭）。关闭时若对象存储已配置，服务器会拒绝中转上传入口并提示「已配置对象存储，上传需直传」；开启后直传失败才允许回退到服务器中转。本地磁盘存储不受影响，始终允许中转。
- **更新重启前向在线客户端广播断连提示**：更新流程触发重启前，服务器向所有已连接的 WebSocket 客户端广播一条 `server_restart` 消息，前端以全局提示显示「服务器即将重启更新，您的连接会暂时断开。」（8 秒）。仅在真正会重启时发送；回调异常不影响重启。
- **腾讯云 COS 浏览器直传**：`COSStorage` 补齐 `Presigner`（手工实现 COS 表单 POST policy 签名，含 `content-length-range`、`key`、`Content-Type`）与 `PublicURL`，`POST /api/upload/presign` 对 COS 返回 `supported: true`，浏览器直接上传到对象存储，不再经业务服务器中转。签名按 COS 实际校验方式实现：`StringToSign` 是 `sha1(policy 原文 JSON)`（不带 `sha1;KeyTime;` 前缀），策略条件里写 `{"q-sign-time": KeyTime}`、表单字段写 `q-key-time`。注意直传路径不经过服务端 `convertToWebP` 图片转码，图片按原始格式上传。
- **发送端本地文件缓存**：本客户端上传成功的文件 Blob 存入 IndexedDB（512 MB 上限、LRU 淘汰），之后在同一浏览器渲染该 URL 时直接使用本地 Blob，不再回源下载；设置页「本地缓存」新增占用统计与清空入口，清理时不影响聊天记录与登录状态。
- **版本更新页：部署方式识别、一键部署与实时源码更新（默认关闭）**：新增 `UPDATE_SOURCE_DIR` / `UPDATE_BINARY_DIR` / `UPDATE_FRONTEND_DIR` / `UPDATE_GIT_URL` / `UPDATE_UNIT` 配置与 systemd 单元自动探测，版本更新页展示部署方式（源码 / 二进制 / Docker）与目录设置；支持一键部署（确认弹窗倒计时 → 站长密码校验 → 实时进度）；「实时源码更新」区块位于「保存设置」按钮上方，开启前有风险提示与密码校验，开启后每 120 秒检查 GitHub 并自动更新。
- **GitHub 账号绑定**：版本更新页可配置 GitHub OAuth App 的 Client ID / Client Secret，或直接填写个人访问令牌（PAT）连接；连接后显示 GitHub 用户名与头像，凭据仅存本机会话文件（0600）。
- **开机自启开关**：版本更新页新增「开机自启」开关，同时展示识别到的 systemd 单元与当前 `is-enabled` 状态；开启 / 关闭都需站长密码二次校验，并写入审计日志（`web_update_boot`）。Docker 部署或未识别到 systemd 单元时开关禁用并说明原因。开关直接操作 `systemctl enable` / `disable`，不写偏好文件，源码更新后的 `git reset --hard` 不会重置该状态。
- **腾讯云 COS 接入官方 SDK**：对象存储 provider 选择 `cos` 时改用 `github.com/tencentyun/cos-go-sdk-v5` 直连（其它 S3 兼容厂商仍走 minio-go），桶域名按地域推导，公开地址统一由 `publicBase`（如 CDN 域名）生成；上传失败显式报错，不再静默落回本地磁盘。
- **文件消息支持内联预览**：从「文件」入口上传的图片、音频、视频现在直接显示在聊天流里，无需先下载再打开。图片按扩展名（png / jpg / jpeg / webp / gif / bmp / avif）直接渲染；音频用播放器展示；视频沿用站内播放器。`.webm` 既可能是音频也可能是视频，消息体又不带 MIME，因此先用 `preload="metadata"` 探测轨道：有画面轨按视频加载，无画面轨按音频加载。加载失败一律回退为原有的下载卡片，行为与之前一致。

### 变更

- **Web 前端 UI 组件库由 TDesign 切换为 Naive UI**：移除 `tdesign-vue-next` / `tdesign-icons-vue-next`，引入 `naive-ui`（2.45.3）。认证/找回页 `TForm/TFormItem` 改为 `NForm/NFormItem`（规则改为 Naive `FormRules`、确认密码用 `validator` 返回 `Error`，收紧反馈区默认 24px 预留高度）；后台五张表格改用 `NDataTable` + `NPagination`，经 `components/ui/NaiveTable.vue` 保留原 `colKey` 列定义、具名插槽、`pagination` 与 `row-click` 语义；插件声明式节点 `button/input/textarea/checkbox/switch/divider/select` 改用 Naive 控件（文本域走 `NInput type="textarea"`，`DeclarativeSelect` 懒加载 `NSelect` 并保留原生降级）；`TdConfig`/`i18n/tdesign.ts` 替换为 `NaiveConfig.vue` + `components/common/naiveTheme.ts`；39 个图标改为 `components/ui/icons.ts` 本地内联 SVG；设计令牌 `--td-*` 由新增的 `web/src/assets/tokens.css` 项目自有维护（保留同名以兼容存量样式与插件 `ui:theme` 只放行 `--td-*` 的约定），Naive UI 通过 `themeOverrides` 对齐同一色板；聊天入口不预加载组件库，Naive 仅随认证/后台/声明式异步 chunk 分包。文档（设计文档 §2.1/§13.47、前端技术方案、UI 设计方案、README、AGENTS）与官网中英文镜像同步更新；`vue-tsc`、oxlint、eslint、Vitest（33 文件 309 用例）与生产构建全部通过

### 修复

- **跨端认证与文档口径对齐（扫码 `bind` 令牌 / 2FA 邮箱发码 / E2EE 托管说明）**：`POST /api/auth/qr/start` 响应新增 `bind`，`POST /api/auth/qr/status` 改为 Cookie 或 body `bind` 任一与签发值一致即放行——解决 Tauri 桌面端与原生端跨站无法保存/携带 `mc_qr_bind` Cookie、确认后轮询恒返回 `expired` 导致扫码登录不可用的问题（浏览器 Cookie 路径保持不变，缺失或不匹配仍作废票据）；`POST /api/auth/2fa/email-code` 改用只读校验票据（`twofaPeekTicket`），不再消耗 verify 的 5 次校验额度，避免重复发码把正确验证码也作废。同步补齐《后端需求规格》《API文档》《客户端接入指南》《设计文档》《项目组架构与集成》中 2FA 响应字段、E2EE 默认开启与服务端托管会话密钥（方案 A）的过时/矛盾描述，并更新移动端形态与跨端能力矩阵
- **文档口径与代码对齐（迁移版本号 / 自动更新默认值）**：README、设计文档、后端需求规格、server/README 与运维手册仍写「0001…0046，ExpectedVersion=46」，而代码实际是 `ExpectedVersion=48`（`0047_e2ee_escrow`、`0048_password_hash_length` 已入库）；同时 `0033–0046` 的迁移概览表漏了这两条，运维按表核对会以为最新只到 0046。现统一为 0048，并补齐 0047 / 0048 的表结构、影响与回滚注意。另修正 `server/.env.example` 把 `AUTO_UPDATE` 写成「默认开」的错误事实——代码是 `getBool("AUTO_UPDATE", false)`、README 与运维手册均为默认关闭，照旧注释配置会与预期相反

- **升级 Go 工具链与 x/net，修复 5 个已知漏洞并接入 govulncheck 门禁**：`govulncheck` 首次扫描发现 5 个标准库漏洞（GO-2026-7037 / 7039 / 7049 / 7051 / 7052，涉及 `net/http`、`mime/multipart` 与 `golang.org/x/net` 的 HTTP/2 实现），上传接口的 `MultipartReader` 与 `FormName` 都在受影响调用路径上。`server/go.mod` 的 `go` 指令升到 `1.26.12`（CI 的 `setup-go` 读 `go-version-file`，自动跟随），`golang.org/x/net` 升到 `v0.64.0`（连带 `x/crypto` / `x/sys` / `x/text`），复扫为 `No vulnerabilities found`。CI 的 `server` job 在 `go vet` 之后新增固定版本 `govulncheck@v1.11.0` 的扫描步骤，用默认 source 模式只拦「代码实际调用到」的漏洞，避免间接依赖的未触达 CVE 把门禁刷成噪音
- **接入 staticcheck 并修掉它报出的 12 处问题**：`server` job 在 `go vet` 之后新增固定版本 `staticcheck@v0.8.2`（覆盖未使用的函数/字段、赋值后未读取、恒真比较、错误文案规范）。修掉的真问题：自动更新重启降级时，方式 1（`systemctl --no-block restart`）的失败原因被方式 2 直接覆盖，日志只剩最后一次尝试——「以为没权限」会被误判成「没装 sudo」，现改为拼接两条原因；`decideBuildScope` 算出的编译范围从未写进任务日志，现于构建前调用 `logBuildScope`，只改前端却重编后端这类情况终于有追溯线索；`config_test` 与 `ws/dispatch_test` 里 `if f() == f()` 形式的断言两侧恒等，等于什么都没验证，改为先取变量再比较；删除三个无人调用的实现（`leaveCleanup` 薄包装、`issuedKeys.forget`、`installSourceArtifacts` 包装），`issuedKeys.take` 本就在读取时原子删除；`totp` 常量组混用显式与无类型声明，改为分开声明以保持无类型（要跟 `len()` 比较）
- **AI 审查升级到 Gatekeeper 0.9.2 并切换模型到 `sensenova-6.9-flash`**：工作流固定 `gatekeeper==0.9.2`，模型 `GATEKEEPER_LLM_MODEL` 由 `sensenova-6.8-flash-lite` 改为 `sensenova-6.9-flash`，沿用 SenseNova 单模型参数、第二遍专项审查与 critical 三票校验；0.9.2 修复本地无变更时 `--json` / SARIF 输出缺失、锁文件判定过宽（文件名含 `lock` 即跳过，现只跳过 npm/pnpm/yarn/bun 等真实锁文件）、依赖扫描误跳过以 `+++` 开头的行、BEFORE/AFTER 结构化 diff 行号偏移等问题；门禁口径不变（`--ci --fail-closed`）。
- **对象存储直传经加速域名失败（400 / 403 / `ERR_HTTP2_PROTOCOL_ERROR`）**：此前把 `storage.publicBase`（CDN 加速域名）当作浏览器直传 POST 表单的目标地址，CDN 不接受表单 POST Object，浏览器只看到网络错误并在上传中途反复重试。现直传 POST 与预签名 PUT 一律打对象存储源站域名，加速域名只用于读取地址。
- **用户侧 E2EE 开关与身份面板移除**：聊天页的 E2EE/OFF 按钮与口令身份面板下线，会话密钥由服务端下发，用户无需再创建或解锁本地加密身份。
- **直传失败提示不区分根因且缺少重试**：浏览器直传失败时前端一律提示「上传失败」，无法区分「上传地址连不上（加速域名不可达 / DNS、证书问题 / 被跨域拦截）」与「服务端返回 4xx/5xx（表单策略或签名问题）」两类根因，排查方向完全不同。现按根因分别提示，并只对真正的网络层失败做最多 3 次尝试（即 2 次重试，退避 600ms / 1200ms；同一预签名策略内覆盖同一对象键，重试安全），重试仍失败才提示检查加速域名与跨域配置；服务端返回的业务错误保留原始信息，用户主动取消上传不再被当作失败，且退避等待可被取消立即打断。
- **配置对象存储后上传仍静默经服务器中转**：预签名不可用或直传 POST 失败（跨域、签名、厂商表单不兼容）时，前端此前一律静默回退 multipart，`POST /api/upload` 会把整份文件再走一遍业务服务器，正是「配了对象存储却仍在服务器中转」的来源。现改为：对象存储场景默认只直传，直传失败直接报可读错误，只有后台显式开启「上传失败时允许服务器中转」才回退；服务端在开关关闭时直接拒绝中转入口（403），不再依赖前端自觉。
- **更新重启失败时仍向全用户广播「即将重启」**：断连提示此前在任何重启尝试之前就发出，`systemctl` 不可用、进程自重启失败时用户会收到一条并不成立的「服务器即将重启更新」。现改为先确认重启会被 systemd 接受（`systemctl --no-block restart`）或 SIGTERM 已成功投递后才广播，失败分支只在后台更新日志写「更新失败：…」，并保持「需手动重启」状态；`server_restart` 消息体为非字符串时前端回退到默认文案。
- **COS 直传签名与发送端本地缓存的健壮性修复**：`PresignPost` 只取一次时钟（此前跨整秒边界时 `q-key-time` 的结束时间可能比 policy 过期时间早约一秒，签名会提前失效）；COS 未配置桶域名时不再签发必然失败的表单直传，改为回退到服务器中转；发送端本地缓存的 LRU 淘汰改为单事务批量删除；从上传响应取 `url` 改为显式类型收窄。

- **上传卡片卡在 100%「上传中」，文件发不出去**：对象存储直传成功返回 `204 No Content`，而上传封装用 `new Response(xhr.responseText, { status: 204 })` 构造响应会抛 `TypeError`，且异常发生在事件回调里不会 reject，Promise 永远不结束——进度条停在 100%、消息发不出去、发送端本地缓存也写不进去。现对 204 / 205 / 304 这类无正文响应改用 `null` 构造响应，并把构造失败显式 reject。
- **后台对象存储 AccessKey 显示成掩码，保存后真实 key 丢失**：设置接口此前回显 `****末4位`，前端把掩码当值回填，用户一改就变成 `****abcd新KEY`，后端又静默丢掉带 `****` 前缀的提交，库里的 AccessKey 始终为空。现在 AccessKey 完整回显（它只是身份标识，真正能签名的是 SecretKey），留空表示不修改；SecretKey 仍只写不读，用「已保存」标记。
- **对象存储配置不完整时设置页误报「已生效」**：生效判断原先只看 endpoint + bucket，缺 AccessKey / SecretKey 时 `NewStorage` 会回退本地磁盘，页面却显示云存储已生效。现改为四项齐全才算生效。
- **登录页缺少「注册账号」入口**：注册入口的渲染条件依赖 `site.loaded`，站点配置加载慢或加载失败时按钮始终不出现；现在不再等待站点配置加载完成（后端 `allowRegister` 仍会二次校验），入口文案由「立即注册」改为「注册账号」。
- **站点配置接口带无效的 gzip 响应头，导致站点配置加载失败、「注册账号」入口消失**：`GET /api/site` 用 `c.Data` 写 JSON 时会预先设置 `Content-Length`，命中 gin-contrib/gzip 的 Content-Length 快速路径——`Content-Encoding: gzip` 头已经写出，响应体却是未压缩的明文，浏览器报 `ERR_CONTENT_DECODING_FAILED`，站点配置永远加载不了。现改为显式设置 `Content-Type` 后直接写响应体（不再预置 `Content-Length`），同类的插件代码接口一并修复。

- **后台「发送测试邮件」在腾讯云 SES 通道下必定失败**：`Mailer.SendTest` 只要配置走 SES 就直接返回「后台不提供测试发送」，且 handler 把真实原因吞成固定的「发送失败，请检查邮件服务器配置」。现在 SES 借「通知」模板（`TENCENT_SES_TEMPLATE_NOTICE`）真实投递一封测试信，未配通知模板时才回退 SMTP / API；失败时返回通道原始错误（不回显凭证），配置错了能直接看出来。
- **系统设置页样式丢失**：`AdminSettingsPanel` 拆为子组件后，`.mc-settings*` 等规则仍在父组件 `scoped` 样式块内，子组件内部元素匹配不到，设置页各分区版式崩坏；现将相关规则移入非 scoped 的 `<style>` 块。
- **登录设备 IP 显示为 `127.0.0.1:端口`**：WS 握手时把 `r.RemoteAddr`（回环地址 + 临时端口）写回 `user_sessions.ip`，现改用 `ClientIP()`；前端同时剥离端口，回环地址仍显示「本机」。
- **后台保存 SMTP 设置会清掉腾讯云 SES 的 region / 发件人**：`reloadSMTP` 不再用数据库空值覆盖 `TENCENT_SES_*` 环境变量。
- **版本更新后自动重启报 `Access denied`**：服务以非 root 身份运行时 `systemctl restart` 需要提权，`restartInstance` 此前只调一次 `systemctl restart`，失败即放弃。现按 `systemctl restart` → `sudo -n systemctl restart` → `sudo -n systemctl --no-block restart` → 进程自重启（SIGTERM，由 systemd `Restart=always` 拉起）逐级降级，并保留可读的降级日志。未识别到 systemd 单元时不再向自身发信号（裸机直启不会因自动更新而永久下线），此时更新标记为「已安装，需手动重启」。
- **后台用户详情弹窗缺少空态**：用户已被删除或接口返回空数据时，弹窗只剩加载占位文案；现补「该用户信息已不可用，请关闭后重试」提示。
- **WS 连接复核 panic 不再永久阻塞等待者**：`connStateFlights.Do` 的 leader 执行复核时若发生 panic（或 `runtime.Goexit`），此前不会清理 in-flight 项也不会关闭 `done`，同会话其它连接会永久阻塞在 `<-c.done`。现在 defer 统一回收并唤醒等待者，把异常转换为控制面错误，leader 与等待者拿到同一份失败结果，按「查询失败不缓存」在下一帧重试。新增 race 回归测试覆盖 16 个并发等待者、leader 错误返回与同键重新发起；无需数据库迁移。

### 性能

- **路由级请求耗时直方图**：`/api/metrics` 新增 `modernchat_http_request_duration_seconds{method,path}`，按路由模板（不是真实 URL）与请求方法聚合，桶与其它耗时指标共用同一组上界。此前只有请求计数与全局动作耗时，「单消息 P99 < 100ms」这类验收指标无法按接口验证——热点接口会被其它接口的均值摊平。序列上限 512 条，超限的新路由丢弃并累加到 `modernchat_http_latency_dropped_series_total`（该计数上涨通常意味着有非模板路径漏进来，而不是容量告警）；0 时长样本照常计入，避免在同一时钟粒度较粗的平台上系统性抬高分位数
- **耗时指标从 sum/count 升级为 Prometheus 直方图**：`modernchat_outbox_dispatch_duration_seconds`、`modernchat_agent_slo_run_duration_seconds`、`modernchat_agent_slo_first_token_seconds` 现在输出 `_bucket{le}` 累计桶。此前只有 sum/count，只能算均值，长尾被平均掉——「首 token P95」这类验收指标实际上无法验证。桶上界固定为 `0.01…300` 秒，`metrics.hist` 手写实现（每桶一个原子计数、读侧无锁），仍未引入 `client_golang`；`_sum` / `_count` 名字不变，既有看板与查询不需要改，`histogram_quantile(0.95, ...)` 可直接出分位数。累计口径由 `hist_test.go` 锁住：写成本段计数会让分位数算成偏低或负值
- **会话侧栏虚拟化**：侧栏此前对全部会话 `v-for`，500 个会话会常驻 500 棵行 DOM 子树。现在改用 `RecycleScroller` 固定 64px 行高，只渲染可见的约 12–15 行，常驻行节点减少约 **97%**，列表更新只触及可见行；切会话时自动把当前项滚入视野，筛选、置顶顺序、右键菜单、草稿/在线/未读状态保持原语义。该比例只衡量常驻 DOM 节点数量，不代表端到端吞吐。
- **E2EE 历史解密不再重复取钥**：打开含 30–100 条密文的会话时，逐条 `decrypt` 会并发发出同样数量的 `getConvKey`；现在按 `convId` 合并 in-flight 请求，30 条历史从 **30 次请求降为 1 次**。取钥失败不再抛未处理 rejection，解密层按占位处理；登出/擦除时递增 epoch，丢弃在途取钥结果，避免旧账号密钥回填到重新登录后的内存缓存。
- **贴底滚动请求按帧合并**：同一 tick 收到多条消息或 Agent 流式增量时，此前每条都排一次 `nextTick` + 两帧校正，10 条突发就是 30 次 `scrollHeight`/`scrollTop` 布局读写；现在只保留最后一次调度，突发合并为 3 次（约 **-90%**）。同时移除 vue-virtual-scroller v3 已废弃的 `size-dependencies`，交给 ResizeObserver 自动测量。
- **WS 扇出跳过离线用户**：`ToUsers` 为消息/presence/user_change 扇出时，先查用户级在线计数，离线用户不再逐个获取分片锁。同机 5 轮中位数（`GOMAXPROCS=8`）显示：200 人群、10 人在线的发送 fanout 由 **6.95µs 降至 5.57µs（-20%）**；2 万相关受众、8 人在线的 presence 场景由 **0.60ms 降至 0.50ms（-16%）**，新增分配为 0。在线索引与分片注册表在同一把分片锁内维护，重复 Register/Unregister 幂等，race 回归通过。
- **WS 发消息热路径再省 1–2 次查库**：正常新消息不再先执行一次 `ByClientMsg` 幂等 SELECT，改用 `(conversation_id, client_msg_id)` 唯一索引兜底，只有并发重发 / 断线重试真正命中冲突时才回查原消息；单聊拉黑检查直接复用本帧已经要取的会话成员列表推导对端，不再额外调用 `OtherMemberID`。成功发送一条单聊消息少 2 次数据库往返，群聊少 1 次；幂等回放、引用摘要、拉黑与敏感词校验语义不变。真实 MySQL 集成 17 项通过，覆盖 `clientMsgId` 重发与单聊拉黑。
- **聊天低频弹窗按需加载**：E2EE 设置面板、Agent 管理弹窗、Agent 审批弹窗与加好友弹窗改为 `defineAsyncComponent`，并用 `v-if` 保证首次打开前不预加载。聊天路由 JS gzip **33.14 → 29.25 KB**、CSS gzip **7.96 → 7.23 KB**；E2EE、Agent 管理、Agent 审批、加好友分别拆成独立 chunk，仅在用户实际打开时下载。
- **WS 连接复核共享缓存**：同一登录会话（`uid + sid + token_version`）的多条连接不再各自每 5 秒重复查询同一份用户 + 会话行。Hub 级短 TTL 缓存加同键 singleflight 合并并发 miss，命中时仍以真实查库时刻计算失效窗口，不延长封禁 / 撤会话的兜底时效。按 1 万连接、每账号 8 标签页的上限模型，复核查询由约 2000 QPS 降至约 250 QPS（**-87.5%**）；单元测试覆盖同会话共享、不同 sid / tv 隔离、并发合并与错误不缓存。
- **消息流虚拟列表 item 稳定复用**：`DisplayItemBuilder` 按消息稳定 key 复用日期与消息 item，只更新真正变化的 `msg` 指针；新消息到达时不再为 800 条缓存重新创建 800+ 个对象，DynamicScroller 也不会把全量条目判成新数据。撤回提示过滤、日期分隔、历史裁剪与语言切换语义保持不变，新增对象引用复用与撤回到期回归测试。
- **会话侧栏不再整表排序/重渲**：`lastMessageAt` 与置顶状态在 store 写入点直接做“移除旧位置 + 二分插入”，侧栏不再为每条消息对全部会话重新排序；行内容拆为 `ConversationRow`，草稿、在线状态和预览文案只在对应行更新。本机 500 行 happy-dom 基准由整表更新约 **5.17 ms** 降至 **0.083 ms**，500 会话增量重排较全量排序在 5000 次更新中耗时 **226.5 → 76.8 ms（-66.1%）**，两者叠加后侧栏单消息更新成本降幅超过 80%。
- **断线补拉只合并一次**：重连补齐仍按游标串行取最多 10 页，但先收集全部页面，最后只执行一次去重、排序、裁剪与索引重建。此前每页都触发一轮 store 更新和 Vue 渲染；10 页 / 1000 条、300 轮纯合并微基准由 **1207.6 ms** 降至 **184.3 ms（-84.7%）**。顺序、去重、`hasMore` 和本地裁剪语义不变，并补 3 个翻页停止条件回归。

- **Service Worker 缓存克隆时机修正**：离线缓存写入此前在 `caches.open()` 的异步回调里才调用 `res.clone()`，此时响应体已被页面消费，控制台报 `Failed to execute 'clone' on 'Response': Response body is already used`。改为拿到响应后立即同步克隆再交给 `cache.put`，并忽略缓存写入失败（配额 / 中断）；带指纹资源与其余静态资源两条分支同时修复。

- **视频消息改为首帧缩略图 + 弹层播放**：聊天列表里不再内嵌 `VideoPlayer`，改用新组件 `VideoThumb` 在进入视口时调用 `captureVideoPoster` 抓首帧做封面（仍受「自动加载视频」开关与体积上限约束），点击后在 `VideoLightbox` 弹层里复用原播放器并打开即播；新增全局 `play` 捕获监听，任一 `<video>` 开始播放即暂停其它视频，避免多条视频同时出声。列表里也不再出现浏览器压在视频上的「下载此媒体」浮层。

- **视频消息链接不加密、直连 CDN**：`pushAndSend()` 不再对媒体消息（video / image / audio / file / sticker）走 E2EE 加密，正文直接发送对象存储 CDN 链接（此前整段 content 被加密成 `enc1.` 信封，接收端解不开就拿不到可播放地址，弹层只能显示"视频加载失败"）；只对文本类内容做端到端加密，媒体消息的 `protectURLs` 上报随之移除。
- **E2EE 历史消息解密提速**：解密并发上限 4 → 16、排队上限 64 → 1024；AES 会话密钥 `importKey` 按密钥缓存（最多 8 把），不再每条消息都重新导入；列表回填只解密真正渲染的那条消息（本地已确认的用 local，不再重复解服务端密文）。整页历史密文接近秒开，不再长时间停在"正在解密…"。
- **消息本地缓存（IndexedDB）**：会话消息（含 E2EE 解密后的明文）在落库/解密后防抖写入本地 IndexedDB；刷新或重开会话时直接读取本地渲染，不再每次向服务器重新拉第一页、也不再重复解密（此前每次刷新都要重新下载并解密整页，白耗带宽）。待发送（pending）消息与「正在解密…」占位不入缓存；本地无缓存时仍走原来的服务器拉取；退出登录（reset）时清空缓存。
> 以上性能数字均为局部微基准、结构性计数或单机 A/B，不等价于全系统端到端吞吐提升 80%。端到端验收仍以 ACK goodput / P99 的同负载 A/B 为准。

## [0.14.0] — 2026-12-16

### 修复
- **E2EE 表名与迁移不一致**：GORM 默认把 `E2EEIdentity` / `E2EEConvKey` / `E2EEProtectedURL` 命名为 `e2_ee_*`，而迁移 0042 建的是 `e2ee_*`。开发期 AutoMigrate 自建同名表掩盖了问题，生产按迁移建库后身份、密钥封装与受保护媒体查询都会报 `Table doesn't exist`。三个模型现在显式 `TableName()`，索引名也与迁移对齐，并补回归测试锁住命名。
- **Gatekeeper 大 PR 审查预算不足**：9 个 Agent 系列 PR 全部因 `BudgetExceeded` 无法完成审查——便宜 key 两条线路各被 240s 单次上限切断后，整轮 600s 预算只剩约 120s，贵 key 兜底（实测约 90~200s）被中途掐断。整轮预算提高到 `GATEKEEPER_LLM_TOTAL_SECONDS=1000`（仍低于 20 分钟 job 上限），保留 240s 单次上限与便宜 key 优先策略；`.gatekeeper.yml` 新增忽略 `website/public/content/docs/*.md`（sync-docs 生成副本）、`website/public/content/plugins/**`（sync-plugins 生成副本）与 `contracts/*.sha256`（指纹），真源仍全量送审，减少大 PR 的 diff 体积与重复意见。
- **E2EE 会话列名与迁移不一致**：`Conversation.E2EEEnabled` 未显式声明列名，GORM 按驼峰拆成 `e2_ee_enabled`，而迁移 0042 建的是 `e2ee_enabled`。开发期 AutoMigrate 自建列掩盖了问题，生产按迁移建库后所有建会话/查会话报 `Unknown column 'e2_ee_enabled'`。现在模型显式 `column:e2ee_enabled`，与迁移/实体形状一致；已用真实 MySQL 跑 `MIGRATE=true` + 建群验证。

- **断线补齐不再误判全局 ID 空洞**：`messages.id` 是全局自增主键，旧前端用同一会话已加载消息相邻 id 的差值推断「缓存缺口」（`hasCacheGap` / `firstGapBelowCursor`），其他会话交错写入就会撑出大间隔，导致每次重连反复空扫、重复拉同一批消息。现在 `needsBackfill` 只信服务端权威信号（未读 > 0 且已读游标有效）；多端已读越过的中间断档由用户上翻历史自然补齐，会话级缺口恢复留待 Sync v2 的服务端游标。补 6 个回归用例覆盖跨会话交错 id 场景。
- **WS 重连加入 full jitter**：重连退避此前固定 1s→2s→4s，发布重启 / 网络恢复时大量客户端按同一节拍重连形成惊群。现在实际等待在 `[0, delay]` 内均匀取值，指数增长上界不变；补 3 个回归用例。
- **优雅停机给 WS 明确的排水关闭码**：`Hub.Close` 关闭连接前发 1001(going away) 帧并附 `server draining, reconnect` 提示，客户端据此区分「服务端排水」与「网络闪断」，可立即按退避重连而不必等握手超时探测。用 `WriteControl` 发送，不经过 `send` 队列，不与 writePump 竞争。

### 新增

- **单机万连接基线工具**：新增 `server/cmd/wsbench`，按账号/来源 IP 准入配额建连（XFF 模拟多来源），输出握手 p99、ping RTT、消息分发 P99 与失败数；实测万连接 10000/10000 无失败，消息 P99 中位数 106.1ms vs main 107.5ms（劣化 -1.4ms，满足 <10ms）。`scripts/baseline-ws.k6.js` 增加 `K6_VUS` / `K6_START_VUS`，运维手册 §6.1 补使用方式、准入上限与本机参考值。
- **Agent 会话运行时（P0）**：新增 `agents` / `conversation_agents` / `agent_runs` / `agent_run_events` / `agent_audits`（迁移 0043，`ExpectedVersion` 42→43），`messages` 增 `sender_kind` / `sender_agent_id` / `sender_agent_name` / `sender_agent_avatar_color`；新增 `/api/agents` 管理、会话绑定、run 列表与 `afterSeq` 重放接口；WS 增 `agent.invoke` / `agent.cancel` 与 `agent_start` / `agent_delta` / `agent_end` / `agent_error` 帧。服务端新增复用 SSRF 防护的 OpenAI 兼容 SSE 网关，增量按 250ms/512B 聚合后先写 `agent_run_events` 再广播，`(runId, seq)` 支持断线续读；最终回复复用普通消息表并带发送者快照。前端增 Agent 选择器、流式气泡、停止按钮与绑定管理弹窗。E2EE 会话暂不支持服务端 Agent（端侧 Agent 属 P4）；P0 无工具、无审批、无沙箱，审计只落 sha256。设计与契约见设计文档 §13.31。
- **Agent 审计链（P1 第一批）**：迁移 0044 给 `agent_audits` 加 `prev_hash` / `hash` 与链头表 `agent_audit_heads`（`ExpectedVersion` 43→44）；每条审计在同一事务内先确保链头、再行锁读取并追加，hash 覆盖审计元数据的规范化 JSON（不含 prompt/回复正文）。`GET /api/agents/:id/audits/verify` 重算整链并返回 `{ok,count,brokenAt?}`；P0 存量空 hash 行视为链前历史。改字段、删中间行、删尾行都会定位到断链处。
- **Agent 工具审批（P1 第三批）**：`runAgent` 改为最多 3 轮工具循环（OpenAI tools + `tool_calls` 聚合），内置 `conv_search`（只读自动执行）与 `conv_send`（写，需审批）；迁移 0045 新增 `agent_approvals`，WS 新增 `agent.approve` 上行与 `agent_tool_call` / `agent_approval` 下行；批准后 2 分钟有效，拒绝/超时不执行且继续模型循环。工具事件与文本增量共用 `(runId, seq)` 重放，审计链记录 tool.* 行；前端新增审批卡片。
- **Agent WASM 沙箱 agentd（P2）**：新增独立 `cmd/agentd`（HTTP + `AGENTD_TOKEN`），WASM 工具经 wazero + WASI 在独立进程执行，带 64 MiB 内存上限、超时、8 路并发闸门与 64 KiB 输出上限；服务端新增 `AGENTD_ADDR`/`AGENTD_TOKEN`/`AGENTD_TIMEOUT_SECONDS`，`sandbox_echo`（external，需审批）未配置时明确拒绝。agentd 仅监听回环/内网，工具名/路径双重校验，WASI 默认无网络与宿主文件系统；`/healthz`/`/metrics` 可观测。部署与安全边界见运维手册 §10、设计文档 §13.35。
- **Agent SLO 指标（P5 第一批）**：`/api/metrics` 新增 `modernchat_agent_slo_runs_total{status}`、`run_duration_seconds_sum|count`、`first_token_seconds_sum|count`、`tool_calls_total`、`approvals_total`；在 run 启动/终态、首个文本增量、工具/审批处采集，进程内原子计数、无高基数标签。
- **端侧 Agent（P4）**：E2EE 会话内 Agent 改为浏览器端侧执行——prompt 以普通加密消息发送，客户端本地解密历史、调用浏览器内置 AI（不可用时确定性回显）、把回复包 `{v:1,kind:"agent",agent,text}` 信封再加密为普通 `chat`；服务端明文字节数为 0，WS/REST 字段零变更。前端新增 `core/ondevice/`、`sendAgentLocal`、信封解析与「端侧 Agent（实验）」入口；发送前强制密文断言，集成测试断言服务端 DB/搜索/预览零明文。旧客户端会看到 JSON、无端侧流式与审计，限制见设计文档 §13.37。
- **Agent 市场深链（P5 第二批）**：新增 `plugins/agents.json`（经 `scripts/sync-plugins.mjs` 同步为 `website/public/content/plugins/agents.json`，`--check` 防漂移），插件 `index.json` 保持 plugins-only；`/app/chat?agent-name=&agent-prompt=` 深链把名称/提示词预填到 Agent 管理弹窗，用户点「创建」才落库（人工确认），创建后自动绑定当前会话。前端新增 `core/agentPreset.ts` 解析/裁剪与单测；官网插件市场页新增 Agent 区，读取同一索引生成深链。
- **MCP 外部工具源（P3）**：新增 `MCP_SERVERS` JSON 配置与 `internal/mcp` Streamable HTTP 客户端（initialize/initialized/tools/list/tools/call，兼容 JSON 与 SSE 响应）；启动时发现工具并以 `mcp_<server>_<tool>` 注册，MCP 工具一律 `external`/`write` 风险走审批。每个 server 必须配置 `allowedHosts`，`plugin.SafeRequestFull` 对首跳与重定向都复检，白名单外域名 100% 拒绝；MCP 不可用只跳过该 server。配置/运维/设计文档已同步。
- **Agent 跨会话定时任务（P5 第三批）**：迁移 0046 新增 `agent_workflows`；服务端每 30s `SKIP LOCKED` 领取到期任务并推进 `next_run_at`，以 owner 身份发 prompt 消息并启动 Agent run（回复走正常流式/审计链路）；新增 `/api/agent-workflows` 列表/创建/修改/删除，前端 Agent 管理弹窗增加当前会话的定时任务列表与创建表单。写工具仍需审批，无人审批会超时且不执行。
- **性能与故障基线**：`/api/metrics` 新增 `modernchat_heap_alloc_bytes` / `heap_sys_bytes` 与 DB 池 `open_connections` / `in_use_connections` / `wait_count_total` / `wait_duration_seconds_total`，补齐提案要求的堆内存与 DB 池等待观测面（O(1) 读取、无高基标签）。新增限流 `NormalizeIP` 与指标 `render` 的 Go 微基准、`scripts/baseline-ws.k6.js`（稳态心跳 RTT / 重连惊群 / 优雅停机排水三场景），并把可证伪验收口径写入运维手册 §6.1 与 `tests/README.md`。微基准与压测脚本只建立基线，不虚构容量或性能提升数字。
- **Outbox 死信重放与有界异步队列**：`message_outbox` 超过 10 次重试的死信行不再无声停留——新增 `GET /api/admin/outbox/failed`（脱敏列表，不含成员快照/插件数据）与 `POST /api/admin/outbox/:id/replay`（仅 failed 行可重放，清零计数重新入队，写审计），接口先写入后端需求规格 §3.2；DB 集成用例覆盖死信/重放全链路。服务端插件的事件广播与定时任务出站从「每事件一个裸 goroutine」改为固定 8 worker + 256 队列的有界池（`internal/bounded`），满载明确丢弃并告警，停机排空在途任务，避免慢端点把 goroutine 打爆。DB 连接池改由 `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` / `DB_CONN_MAX_LIFETIME_MINUTES` 配置（默认 200/50/60min，非法回退），多实例按 MySQL 预算分配总量。接口/配置文档、`.env.example` 与 CHANGELOG 已同步。
- **端到端加密 E2EE（会话级 opt-in）**：新增 `web/src/core/crypto/`（X25519 身份密钥 + 口令派生备份 + ECDH/HKDF 会话密钥包装 + AES-256-GCM 消息信封 `enc1.`），`stores/e2ee.ts` 管理密钥环与收发加解密；服务端迁移 0042 建三张 E2EE 表 + 七个 REST 接口（公钥/备份/会话密钥封装/开关/GC 保护集）。开启后服务端只存密文，敏感词/搜索/预览/@提醒对加密会话降级，消息预览与收藏显示占位；消息区标题栏提供设置口令、跨设备恢复、开关与补发密钥 UI。消息字段零变更（`enc1.` 为 content 内自描述前缀）；开关状态另增下行帧 `e2ee_state`，已同步金样本与 desktop/mobile 副本。设计、威胁模型、降级矩阵见设计文档 §13.28，实施见 §13.29，安全加固见 §13.30。限制：无前向保密，群成员变更需手动补发密钥，口令丢失不可恢复。
- **架构决策记录 ADR-0001**：明确生产只支持单个应用副本，消息投递语义为「数据库同事务 outbox 可靠 + WS 尽力投递 + 断线游标恢复」，不引入 Redis Streams / 状态外置；记录理由、接受的代价与重新评估触发条件。新增 `docs/architecture/adr/`，纳入官网文档映射与索引。
- **消息可靠分发 Outbox**：`messages`、收件箱与 `message_outbox` 事件同事务写入；后台 worker 用 `SELECT ... FOR UPDATE SKIP LOCKED` 消费，异步 fan-out `message` / `conv_change`、离线 Web Push 与 `message:new` 插件事件。进程崩溃不再出现「消息已入库但没广播」；失败按指数退避重试，超过 10 次保留 `failed` 行；租约过期可重新领取。消费语义为至少一次，前端按 message id / clientMsgId 去重。聊天与插件 `message.send` 两条链路统一走该队列。
- **Outbox 可观测指标**：`/api/metrics` 新增 `modernchat_outbox_pending` / `processing` / `failed` / `oldest_pending_age_seconds` 与 `dispatch_total` / `dispatch_failed_total` / `dispatch_duration_seconds_sum|count`；积压排障先看最老待投递事件年龄，指标沿用 60s TTL 缓存且不带高基标签。
- **插件可渲染 Markdown 富文本消息**：描述式 UI 白名单新增 `markdown` 组件——插件把 Markdown 原文放进 `content`，宿主用安全子集解析器（标题/粗斜体/行内码/代码块/链接/列表/引用/分隔线）转成 `h()` 节点渲染；禁 `v-html`、链接仅 http(s)、正文 ≤20000 字符与块数上限，插件无法注入 HTML/脚本。新增示例插件 `markdown.plugin.js`（侧栏输入 + `md` 消息渲染器）并上架官网市场。9 项解析器单测。

### 变更

- **AI 审查升级到 Gatekeeper 0.9.1 并切换到 SenseNova**：工作流固定 `gatekeeper==0.9.1`（`0.8.7.post…` 已从私有索引移除）。0.9.x 模型接口改为显式单值：`GATEKEEPER_LLM_BASE_URL=https://token.sensenova.cn/v1`、`GATEKEEPER_LLM_MODEL=sensenova-6.8-flash-lite`、`GATEKEEPER_LLM_API_KEY` 使用新增 secret `SENSENOVA_API_KEY`，其余请求参数走 `GATEKEEPER_LLM_EXTRA={"reasoning_effort":"low","timeout":300}`；门禁 access key 与模型 key 分离。原多 key / 多线路故障转移、流式与 CALL/TOTAL 预算等 0.8.x 调优变量移除，取代上一处 1000s 预算修复；保留 `GATEKEEPER_FILE_CONTEXT=0`、第二遍专项审查与 `.gatekeeper.yml` 忽略/策略。0.9.1 新增超大 diff 防护（默认 1 MiB 上限、≥64 KiB 删除文件折叠）、BEFORE/AFTER 结构化 diff、证据核对与人工裁定台账；门禁口径不变（`--ci --fail-closed`）。
- **AI 审查全量双遍 + critical 三票校验**：用 Flash Lite 时以更多检查弥补推理深度——所有 PR 都跑第二遍专项审查（移除 `GATEKEEPER_DEEP_REVIEW_PATHS` 路径过滤），critical 候选校验票数 `GATEKEEPER_VERIFY_PASSES` 从 2 提到 3。单次调用与耗时约翻倍，但小 PR 仍远低于 262K 上下文与 20 分钟 job 上限。
- **明确多实例只覆盖限流与踢线**：`message_outbox` 消费与 `message` / `conv_change` 广播都在本进程 Hub 内完成，Redis 不承担消息跨实例投递。README、设计文档与运维手册补充说明：多副本会丢失跨实例消息，生产需单实例或按会话/用户粘性路由。
- **AI 审查与自动合并仅对项目成员开放**：`Merge Authorization` 校验 PR 必须来自本仓库且作者在 `DEVELOPERS` 白名单；fork / 外部作者 PR 直接失败，不进入 Gatekeeper 审查与 Auto Merge。项目成员 PR 在 CI + Gatekeeper + Merge Authorization 全绿后自动 Squash，恢复 required approvals 0；管理员保留紧急 bypass。
- **AI 审查升级到 Gatekeeper 0.7.2**：工作流固定 `gatekeeper==0.7.2`，并用 `actions/setup-python`（固定到提交 SHA）显式指定 Python 3.12（Gatekeeper 要求 ≥3.12，不依赖 runner 默认解释器）。0.7.0 增加多 key / 多线路 LLM 故障转移与启动延迟探测、DeepSeek 推理档位、语言与框架专项规则、技能开关，并把默认规则文件扩展到 `AGENTS.md` 等；0.7.2 记录每次线路尝试（url / error / status / elapsed）并在异常路径写入 `degraded_reason`，上游 524/504 时无需翻 traceback 即可定位线路与耗时，同时切断慢失败、每条线路只试一次，避免 20 分钟 job 超时。顶层 `permissions` 补 `checks: write`，修复门禁读取 check-runs 的 403。门禁保持 `--ci --fail-closed`：只有「审查完成且无 critical」才算绿，上游故障或执行异常时 job 失败阻断合并，不再降级放行后在未审查的情况下自动合并；`GATEKEEPER_LLM_FAILOVER_AFTER=2` 暂保留为保守阈值。
- **AI 审查升级到 Gatekeeper 0.7.5 并针对 524 超时调优**：工作流固定 `gatekeeper==0.7.5`。针对 ovone 网关 524 单次耗时约 125s 拖垮整轮审查的问题，新增 `GATEKEEPER_TIMEOUT_SECONDS=90`（默认 300s，90s 即判超时换线）与 `GATEKEEPER_MAX_CONTEXT_FILES=8`（默认 20，缩小 prompt 体积、降低 prefill 撞上游超时的概率）；保留贵 key 故障转移链与 `GATEKEEPER_LLM_FAILOVER_AFTER=2`。门禁口径不变（`--ci --fail-closed`）。
- **AI 审查升级到 Gatekeeper 0.7.7 并加整轮超时兜底**：工作流固定 `gatekeeper==0.7.7`。针对 0.7.5 下 524 叠加重试仍会顶穿 20 分钟 job 上限的问题，新增 `GATEKEEPER_LLM_TOTAL_SECONDS=600`（整轮模型调用封顶，超时快速 degraded 而非挂住）；沿用 90s 单次超时与 8 文件上下文。0.7.7 内建流式输出、慢失败超 30s 立即换线、失败类型分维度（5xx/524 先换线路，401/403/429 才换 key），贵 key 由兜底顺序使用而非在慢线路上空转。门禁口径不变（`--ci --fail-closed`）。
- **AI 审查升级到 Gatekeeper 0.7.9 并按「关不掉的思考」调优**：工作流固定 `gatekeeper==0.7.9`。0.7.9 新增全链路打点（生效参数、线路链含 key 序号、每次调用的耗时/思考字符数/finish_reason/tokens），实测发现 ovone 忽略 `thinking=disabled`（传了仍产生数千字符思考），压低 `MAX_TOKENS` 反而会被思考吃光导致空正文。因此改用「少轮次 + 小输入」：`GATEKEEPER_DEEP_REVIEW=0`（关第二遍专项审查，调用从 4 次降到 2–3 次）、`GATEKEEPER_MAX_CONTEXT_FILES=6`（原 8），不设 `MAX_TOKENS`（保持不限）。保留 `LLM_TOTAL_SECONDS=600` 整轮封顶。门禁口径不变（`--ci --fail-closed`）。
- **AI 审查升级到 Gatekeeper 0.8.0 并恢复第二遍专项审查（按路径条件）**：工作流固定 `gatekeeper==0.8.0`，`GATEKEEPER_DEEP_REVIEW` 从 `0` 恢复为 `1`（回应此前「关闭第二遍削弱安全覆盖」的审查意见），同时新增 `GATEKEEPER_DEEP_REVIEW_PATHS` 按路径条件触发第二遍：仅当改动命中 `server/internal/api/**`、`server/internal/store/**`、`server/migrations/**`、`contracts/**`、`web/src/stores/e2ee.ts` 时才跑，未命中则跳过并在评论里标注，避免纯文案/样式 PR 白付双遍成本。其余沿用 0.7.9 的整轮封顶 600s、上下文 6 文件、不设 `MAX_TOKENS`。门禁口径不变（`--ci --fail-closed`）。
- **AI 审查升级到 Gatekeeper 0.8.3 应对网关吞吐波动**：工作流固定 `gatekeeper==0.8.3`。实测 ovone 池同样 3 万输入耗时在 65s 与 541s 间波动 5 倍（两次 600s 零输出被预算掐断），故新增三项调优：`GATEKEEPER_LLM_CALL_SECONDS=240`（单次调用超时即换线，不让慢生成吃满整轮预算）、`GATEKEEPER_LLM_REASONING_EFFORT=low`（网关忽略 `thinking` 但认这个参数，压低思考长度）、`GATEKEEPER_FILE_CONTEXT=0`（不注入文件全文，输入从 31k 降到几千，替代原 `MAX_CONTEXT_FILES=6`）。保留 `TOTAL_SECONDS=600` 整轮封顶、按路径条件的第二遍审查与贵 key 故障转移；门禁口径不变（`--ci --fail-closed`）。
- **AI 审查升级到 Gatekeeper 0.8.5**：工作流固定 `gatekeeper==0.8.5`，沿用 0.8.3 的 LLM 调优参数（`GATEKEEPER_LLM_CALL_SECONDS=240`、`GATEKEEPER_LLM_REASONING_EFFORT=low`、`GATEKEEPER_FILE_CONTEXT=0`、`GATEKEEPER_LLM_TOTAL_SECONDS=600`）与按路径条件的第二遍专项审查；门禁口径不变（`--ci --fail-closed`）。
- **AI 审查升级到 Gatekeeper 0.8.7.post121536966159**：工作流固定 `gatekeeper==0.8.7.post121536966159`（CNB 私有 PyPI 的实际可安装版本，带 post 构建号；仅写 `0.8.7` 解析不到该构建），沿用 0.8.3 起的 LLM 调优参数与按路径条件的第二遍专项审查，门禁口径不变（`--ci --fail-closed`）。同步修正运维手册 §9 中此前滞留在 `0.7.2` 的版本标注。
- **CodeQL 改用高级配置**：`server/go.mod` 位于子目录，默认设置的 autobuild 报「Go files were found but not processed」，Go 扫描实际为空。新增 `.github/workflows/codeql.yml`（`build-mode: manual` + `server/` 下 `go build ./...`），并停用仓库 default setup 避免重复分析；仍覆盖 `go` / `javascript-typescript` / `actions`。工作流声明 `workflow_dispatch`，可用 `gh workflow run codeql.yml --ref main` 立即刷新默认分支基线（auto-merge 用 `GITHUB_TOKEN` 的 push 不触发 `push` 工作流）。
- **内核前端规则收敛与清理**：撤回提示的可见性/到期时刻统一到 `messageRules`（`recallNoticeVisible` / `recallNoticeDeadline`），消除 `MessagePane` 与会话 store 两处各自的 3 分钟 TTL；上传校验错误改用哨兵 + `errors.Is` 分类，不再靠错误文案字符串匹配。文件消息文件名复用下载层 `fileNameFromUrl`，修复带签名参数的预签名 URL 显示错误文件名；会话搜索加请求序号丢弃过期响应。清理 29 个中英文死 i18n 键（重复的 `auth.twofaDisable*` / `profile.uploading` 等）。
- **E2EE 开关状态广播与关闭门禁**：`PUT /e2ee/conversations/:id` 开启仍限会话成员，关闭收紧到群主/管理员，防止普通成员把全群静默降级为明文；开关写 `admin_audits` 并向全体成员广播新增下行帧 `e2ee_state {convId, enabled, byUserId}`，其他端就地同步开关与密钥缓存。
- **Outbox 优雅停机**：`RunOutbox` 改为独立可取消 ctx + WaitGroup；停机时先停投递并等本轮 drain 结束，再关闭插件 runtime、Hub 与 DB，消除 worker 在 DB 关闭后仍持有事务的竞态。
- **破坏性变更（E2EE）**：普通成员关闭会话 E2EE 现在返回 403，须由群主/管理员操作；`fromPublicKey` 必须与调用者已注册公钥一致，未先创建加密身份的客户端不能再分发会话密钥。`GET /e2ee/identity` 新增 `publicKey` 字段与新增 `e2ee_state` 帧均为向后兼容增量。

### 修复

- **`/api/site` 缓存不再让配置变更滞后**：序列化缓存命中新增「配置 revision 未变」条件，`SettingStore.Save / Invalidate` 递增版本后下一个请求立即重建；2 秒仅作为 TTL 上限，不再出现保存设置后仍返回旧文案/旧开关的窗口。构建（含 `HasUsers` 查询）移到互斥锁外，避免 DB 抖动时全站请求排队；构建失败返回 500 而不是把 `{"error":...}` 以 200 下发给前端。
- **侧栏搜索结果恢复语义化按钮**：`div + role="button"` 改回原生 `<button type="button">`，Enter/Space 与读屏语义由浏览器提供，并补按钮样式重置（宽度/无边框/继承字体）。
- **HEAD `/uploads` 确保不写 body**：`ServeContent` 之外再套一层丢弃 body 的 writer，HEAD 请求只返回头部（Content-Length/ETag 正常），并补 HEAD 回归测试。
- **鉴权 singleflight 不再无界等待**：`Do` 接收请求 `context`，等待方在客户端断开/超时时立即返回；leader 查询使用独立 5 秒上限 context，避免一次数据库挂起拖住同 key 的所有并发请求。
- **REST 客户端不再把异常响应当成功**：2xx 但响应体是 HTML/非 JSON/标量时抛 `502 服务返回了无法解析的响应`，避免 `{}` 被当作数组下发；会话列表与插件列表补 `Array.isArray` 兜底，接口异常时显示空列表而不是整栏白屏。
- **官网文档站站内跳转恢复**：marked 会把中文文件名百分号编码，`resolveDocLink` 查表前未解码，导致 `docs/` 下约 40 条中文互链点击后被弹回首页；现在先 `decodeURIComponent` 再匹配 `LINK_MAP`。
- **换绑邮箱再认证恢复**：`EmailCodeChange` 用中间件轻量行（`ByIDBasic` 省略 `password_hash`）做 bcrypt 比对，恒失败导致换绑链路死锁；改为先 `ByID` 重载整行。
- **附件 GC 不再误删合并转发媒体**：chatcard 正文是 JSON、媒体在 `items[].c`，不以 `/uploads/` 开头，原前缀匹配会把仍被引用的图片当孤儿删掉；改为匹配任意包含 `/uploads/` 的内容并抽取路径。
- **撤回补成员校验**：退群/被踢成员仍可撤回并广播 `message_update`；与 edit/reaction 一致，先校验当前成员身份。
- **`mc_auth` Secure 判定忽略大小写**：反代传 `X-Forwarded-Proto: HTTPS` 时 cookie 不置 Secure，与 `SetAuthCookie` 的忽略大小写判定口径统一。
- **Auto Merge 开启失败不再静默成功**：`gh pr merge --auto` 连续失败后 job 现在以非 0 退出并打 error 注解；循环期间若 PR 已被合并则仍视为成功，避免「门禁全绿但 PR 永不合并」。

### 性能

- **E2EE 密码学按需加载**：`web/src/stores/e2ee.ts` 只保留编码与消息信封的静态依赖，X25519 身份密钥、会话密钥包装改为首次创建/解锁/收发密文时动态 import。未启用 E2EE 的用户聊天首屏不再下载加密库；实测 `conversations` chunk gzip **20.86 → 10.46 KB**，新增 `ed25519` chunk **9.77 KB gzip** 仅在 E2EE 操作时加载。
- **发消息热路径去掉全量 rune 切片**：`handleChat` / `handleEdit` 在长度校验后直接复用原始字符串，敏感词、卡片、媒体归属与编辑广播不再做 `[]rune` 往返；表情长度校验改用 `utf8.RuneCountInString`。每条消息少一次全量 rune 分配与复制，行为与错误文案不变。
- **插件宿主改为按需加载**：聊天引导只请求 active 清单（小接口），**没有启用插件时完全不下载** `usePluginHost`（gzip 11.3 KB）；有插件、打开插件管理抽屉或进入插件页面时才动态 import。插件消息渲染经 `whenPluginHost()` 等待宿主就绪，期间显示占位而不是永久标记失败；插件抽屉的启停/升级/卸载先确保宿主已启动，避免运行时未登记广播帧监听。「无启用插件」负结果缓存 30 秒，切会话/插件消息渲染不再反复拉清单；抽屉 force 绕过。无插件站点聊天首开少 **11.3 KB gzip**。
- **WS 巡检一轮一查**：`sweepConns` 在一轮巡检内按 `(uid, sid, tv)` 复用 `loadConnState` 结果，同一账号最多 8 条连接不再把巡检查询放大 8 倍。
- **登录页二维码库按需加载**：`qrcode` 从 `AuthView` 静态 import 改为点「扫码登录」时动态 import，登录路由少下约 **8.6 KB gzip**；账号密码登录流程不再加载二维码编码器。
- **合并转发卡片按需加载**：`MergeForwardCard` 改为 `defineAsyncComponent`，聊天路由 chunk gzip 再降约 1.1 KB（30.1→29.0 KB）。
- **会话活跃时间只写不读**：新增 `SessionStore.TouchOnly`，Auth 与 WS 握手的节流 Touch 不再回读整行（旧调用丢弃返回值，纯多一条 SELECT；10k 在线约省 167 次/秒）。
- **WS 握手改为一次轻量 JOIN**：握手改用 `ByIDSession` 同时取「未撤销会话 + 用户轻量行」，不再 `ByID` 全行读取（旧实现每个握手都会读 `password_hash` 与 `avatar` MEDIUMTEXT）；失败路径才回查以保留原有错误提示。
- **视频播放器与图片灯箱按需加载**：`VideoPlayer`（视频消息）与 `ImageLightbox`（点开大图）改为 `defineAsyncComponent`，聊天路由 chunk gzip 33.6→30.1 KB；文本/图片/语音用户不再下载视频播放逻辑。
- **鉴权并发合并（singleflight）**：同一 `uid/sid` 的并发 `Auth` / `UploadAuth` 请求共享在途的「用户 + 会话」查询，查询结束立即删除条目不缓存结果（撤销仍逐请求生效）。每个调用方拿到 `*model.User` 的独立浅拷贝，避免同一可变 struct 进入多个 gin.Context；等待方受请求 `context` 约束，客户端断开/超时即返回；leader 查询用脱离单次请求取消的 5 秒上限 context，避免数据库挂起拖死所有等待者。打开一页图片/视频时，浏览器并行发出的 N 个 `/uploads` 鉴权从 N 次查询降为 1 次。
- **上传静态文件去掉冗余 stat**：`/uploads` 改为一次 `os.Open` + `Stat` 后直接 `http.ServeContent`，Range/206、If-Modified-Since、If-None-Match/304 与 HEAD 全由标准库处理；HEAD 额外用丢弃 body 的 writer 兜底，保证任何包装层都不会给 HEAD 客户端写文件内容。旧实现每个请求约 3 次 `stat` + 1 次 `open`（handler 算 ETag、`onlyFilesFS.Open`、`http.FileServer` 各一次）。新增 200/304/206/404/HEAD 回归测试。
- **`/api/site` 轮询支持 ETag/304**：响应带强 ETag 并做 2 秒上限序列化缓存，但命中需同时满足配置版本（`SettingStore.Revision`）未变——后台保存设置后缓存立即失效，不再等 TTL；构建失败返回 `500 {"error":"站点配置读取失败"}`，不再以 200 下发错误体。匹配 `If-None-Match` 的轮询返回 304 无响应体，前端 304 时保留内存 config 对象引用。
- **会话列表预览与删除标记一次查回**：本人「仅自己删除」与管理员删除的标记随预览内容用一条 `LEFT JOIN message_deletions` 查回；正常路径 `/api/conversations` 从 6 次查询降到 **4 次**（只有最后一条确实被删、需要回退时才补一次预览查询）。
- **WS 成员/受众缓存 singleflight**：`MemberUserIDsCached` 与 `relatedUsers` 缓存 miss 时合并同 key 的在途查询（查询结束即删，不缓存已完成结果）；大群同帧扇出或缓存刚失效时，多连接不再重复打同一张成员表/好友表。
- **鉴权热路径两次查询合并为一次**：启用会话表时，`Auth` / `UploadAuth` 用一条 `JOIN user_sessions ... AND revoked_at IS NULL` 同时取用户轻量行与会话状态，每个已登录 REST/附件请求少一次 DB 往返；撤销仍逐请求校验，失败路径才回查以保留「用户失效 / 封禁 / 会话撤销」的区分提示。`ByIDSession` 与 `ByIDBasic` 一样跳过密码哈希与头像大字段。
- **WS 连接巡检同口径合并**：`loadConnState` 在会话表存在时改用一次 JOIN，10k 在线、每 45 秒一轮的巡检从约 444 QPS 降到约 222 QPS；账号删除/封禁/tv 失效/会话撤销的判定顺序与旧实现一致。
- **聊天首屏少一次 RTT、插件与列表并行**：登录/注册/2FA 响应已带回完整 user，进入聊天页不再重复请求 `/api/me`（刷新后 user 为空仍会补拉）；插件宿主启动（拉清单与插件代码）与会话/好友/收藏列表并行，把串行等待降为两者较慢的一侧。
- **Outbox 批量投递与全行领取**：worker 每批（50 条）用一条 `SELECT ... FOR UPDATE SKIP LOCKED` 直接领取全行（旧路径先查 id、更新、再按 id 回查事件），一次 `IN` 预取消息、一次引用摘要、一条 `DELETE ... IN` 确认；单批数据库往返从约 100–150 次降到 **4–5 次**。`DispatchNow` 复用已落库消息对象，不再按 id 回查。失败仍逐条指数退避，顺序与至少一次语义不变。
- **离线推送订阅批量查询**：一批 outbox 的离线收件人先去重，再按 1000 个/块统一查询订阅，从「每条消息一次 `IN`」降为「每批若干块」；未配置 Web Push 或收件人全在线时零查询。
- **REST 动态响应改用 1 级 gzip**：实测 29 KB JSON 压缩 126µs（默认 6 级 444µs，约 3.5× 快），压缩后仅多 558B；会话列表/消息页这类小体积高 QPS 接口显著降低 CPU。静态资源仍由 nginx 预压缩直接下发。
- **`/api/site` 轮询不再逐次查库**：`hasUsers` 一旦探测到 `true` 就单向记忆化（该事实只会 false→true）。在线客户端每 30 秒轮询一次，此前 1 万在线约每分钟 2 万次 `EXISTS`，现在只在首个账号出现前查询。
- **前端首屏 gzip 133.0 KB → 90.7 KB（-31.8%）**：`App.vue` 不再为了标签页未读角标静态引入整个会话状态机，改由 `stores/badge` 承接（登录/首页少下 `conversations` chunk 17.9 KB gzip）；TDesign `ConfigProvider` 下沉到认证/后台视图内的 `TdConfig`，聊天/落地页入口不再加载 TDesign core（23.6 KB gzip）；TDesign 中文复用组件库内置 `zh_CN`，英文 locale 改为按需加载（2.3 KB gzip）；侧栏搜索结果去掉 TDesign `List`；`VideoPlayer` / `MergeForwardCard` / `ImageLightbox` 改为 `defineAsyncComponent`，聊天路由 chunk gzip 33.6→29.1 KB；登录页 `qrcode` 改为点扫码时动态 import（少下 8.6 KB gzip）；插件宿主按需加载（无启用插件站点少下 11.3 KB gzip）；插件消息的 `DeclarativeNodes` 改为异步组件（仅插件消息渲染时加载，6.8 KB gzip）。首屏 14 请求（异步拆分多出极小共享 chunk）。
- **消息分发改为落库即唤醒**：`message_outbox` 之前固定 500ms 轮询，接收端每条消息平均多 250ms 延迟、空载每秒 2 次事务；现在事务提交后 `NotifyOutbox` 非阻塞唤醒 worker，轮询降为 2s 兜底。
- **收件箱单语句合并写**：原来先 upsert 200 行、再 UPDATE 同一批 200 行累加未读，一条群消息对 `user_conversations` 加两轮行锁；改为同一条 `ON DUPLICATE KEY UPDATE` 里用 `IF(...)` 递增未读，写放大与锁持有时间近似减半（公告写入同样合并）。
- **会话列表预览不再读整列正文**：`previewMap` 改为 `LEFT(content, 80)`，20 个会话不再把最多 5000 字/条的正文整列拉回内存；保留 `enc1.` 前缀判断，E2EE 密文预览仍显示占位。
- **仅自己删除的列表回退批量化**：原来逐会话跑一次 `LIMIT 1` 查最近可见消息（N+1），改为一次 `IN` + `ROW_NUMBER()` 窗口查询取全部会话的回退消息。

### 安全加固

- **E2EE 身份安全加固**：`PUT /e2ee/conversations/:id/keys` 的 `fromPublicKey` 必须等于调用者已注册公钥，杜绝成员冒用他人公钥分发会话密钥；`GET /e2ee/identity` 返回 `publicKey`，跨设备恢复必须比对解出的公钥一致才落本机；身份私钥由 `localStorage` 明文改为 IndexedDB 口令加密 blob，刷新后需重新解锁，旧明文副本在解锁流程中迁移并清除；E2EE 七个 REST 端点补按 UID 限流，压制批量枚举公钥。
- **插件宿主与出站请求**：插件 `name` 限定字母/数字/空格与 `._-`（会进审计与前端渲染）；`fetch` 拒绝 URL userinfo 与 https→http 重定向降级；单插件 KV 键上限 5000（value 仍 ≤64KB）；`auth.qr.start` 按插件 10 次/分钟签发。
- **上传与接口**：预签名校验 `kind` 与实际 MIME 一致（防止用 image 限额签发视频）；`/uploads` 拒绝点文件；CORS 始终发送 `Vary: Origin`；`/api/metrics` 空 token 时开发环境也只放行回环；邀请落地页按 IP 限流，被禁言/全员禁言期间的普通成员不能生成邀请链接。
- **后台密钥回显**：`GET /api/admin/settings` 的 S3 `AccessKey` 只回显末 4 位（`****abcd`）；原样提交掩码视为“不修改”，避免前后端一轮保存把真实 key 覆盖成星号。
- **自动更新默认关闭，更新源强制 https**：发行包只有同源 `.sha256`、无签名，托管账号被接管或 `RELEASE_*` 指向明文镜像时同源校验挡不住替换。`AUTO_UPDATE` 默认改为 `false`（`install.sh` 同步）；显式 `RELEASE_API_URL` / `RELEASE_DL_URL` 非 https 会被拒绝并退回官方派生地址（仅回环地址允许 http）。
- **WASM 单实例内存上限 256 MiB**：运行时配置补 `WithMemoryLimitPages(4096)`，防止模块声明 4 GiB × 16 并发打爆进程。
- **内存限流改为按最后访问时间淘汰**：键表达到上限时不再随机删除 map 元素（可能删掉正在计数的桶，让攻击者靠键洪水重置配额），改为淘汰最久未访问的 10%，并补回归测试。
- **安装器校验数据库密码字符集**：`DB_PASS` 会进入 `CREATE USER` 与 DSN，含 `' " @ : / ? #` 或空格都会破坏 SQL/连接。新建安装强制只允许字母数字与 `. _ ~ ! * ( ) + = -`（8–64 位）；旧安装续跑只告警不阻断。
- **SSO 不再按邮箱自动认领账号**：只有聚合中心 `email_verified=true` 且本站邮箱已验证时才允许按邮箱关联；未验证邮箱要求先登录原账号显式绑定。维护模式下禁止 SSO 新建账号；建号时继承聚合侧邮箱验证状态。
- **管理员重置密码加站长保护**：普通管理员只能重置普通用户或自己；重置站长/其他管理员密码需要站长身份，并保留审计。
- **登录会话模型收紧**：每次登录签发独立随机 sid，不再按设备指纹复用；`Touch` 只更新已有会话、不补建；`Activate` 不再清除 `revoked_at`、不删除同设备其他会话。被单设备下线/退出所有设备的旧 JWT 不会再复活；`/auth/logout` 校验 `token_version`。
- **扫码登录绑定发起浏览器**：`/auth/qr/start` 下发 HttpOnly 绑定 cookie，`/auth/qr/status` 校验一致才签发 JWT；插件确认产生的无绑定票据按过期处理。
- **2FA 加固**：开启 TOTP/邮箱 2FA 必须再认证当前密码；2FA 失败按账号累计并锁定；关闭 2FA 的密码尝试同样计数；用户表更新改为字段级 Update，不再整行 Save 覆盖封禁/密码字段。
- **账号锁定 DoS**：正确密码始终可以登录并清除锁定；锁定只影响错误口令，匿名者不能把账号永久锁死。
- **代理 IP 与限流**：nginx 统一覆盖客户端 `X-Forwarded-For`（含 `/ws`），compose 显式信任 nginx 网段；内存限流器增加容量上限与淘汰，IPv6 按 /64 聚合；WS 全帧限流在 JSON 解析前生效。
- **默认安装日志暴露**：nginx 增加 `/server/`、`/data/`、`/.git/`、`.env` 拒绝规则；安装目录不再可被匿名下载日志。
- **WASM/插件 DoS**：WASM 执行增加有界排队与 3 秒等待超时；`/api/ext` 按用户限流；AI 上下文总量限制 96KB。
- **邮箱枚举/轰炸/注入**：注册发码不再回显邮箱已注册；找回密码统一 200 且异步发信；登录对不存在用户执行 dummy bcrypt；发信风控与验证码计数使用规范化邮箱（去 `+` 别名）；邮件模板变量统一 HTML 转义。
- **插件消息校验对齐 WS**：插件 message.send 补单聊拉黑、系统会话禁写、`file` 媒体归属与 `chatcard` 结构校验；全员禁言期间普通成员不能再编辑消息。
- **预签名 PUT 下线**：`/api/upload/presign` 只返回带 `content-length-range` 的 POST policy，不再返回无长度约束的 PUT 地址；前端删除旧 PUT 直传代码。
- **死信重放 ID 解析限定 32 位**：`POST /api/admin/outbox/:id/replay` 此前按 64 位解析再转 `uint`，32 位平台会静默截断成另一条记录的 ID（CodeQL `go/incorrect-integer-conversion` 告警 #44）；现与其它路径参数统一按 32 位解析，越界值直接 400，并补回归用例。

## [0.13.2] — 2026-12-11

### 新增

- **视频消息自绘播放器**：`VideoPlayer` 取代原生 `<video controls>` 与旧 `LazyVideo`——点击才加载、固定 16:9 占位；自绘播放/暂停、可拖动进度、时间、静音、全屏与下载，支持 Space/K、M、F、方向键 ±5s、双击全屏和 `prefers-reduced-motion`。下载走 blob，避免浏览器叠加「下载此媒体」按钮。
- **图片预览可缩放**：`ImageLightbox` 支持滚轮以光标为中心缩放（1x–8x）、放大后拖拽平移、双击在「适应窗口 / 1:1」间切换、移动端双指捏合；缩放数学抽到 `lightboxMath.ts`，有 15 个单测。
- **好友申请幂等与撤回**：同向重复申请返回成功而非 409；新增 `GET /friends/outgoing` 与 `POST /friends/withdraw`，对话框显示「已申请 + 撤回」且状态不再丢失。
- **聚合登录按 `sub` 绑定**：迁移 0040 新增 `sso_sub`；回调优先按 `sub` 匹配，再按用户名 / 邮箱，聚合中心改名不丢号，存量账号已回填。

### 变更

- **Gatekeeper 门禁策略显式化**：新增 `.gatekeeper.yml`，显式设 `block_on: [critical]`、`require_approval_on: []`、`max_risk: null`，保持「仅 critical 阻断、warning 只展示」的自动合并口径。
- **AI PR 审查从 PR-Agent 切换为 Gatekeeper**：`.github/workflows/ai-review.yml` 固定安装 `gatekeeper==0.6.0`，执行 `gatekeeper review --ci --json`；审查规则改为从基线分支读取 `docs/collaboration/代码审查技能.md`。Gatekeeper CLI 自身以 critical 判定门禁（1 阻断 / 0 放行 / 3 凭据无效），不再需要 PR-Agent 的评论抓取脚本与 `.pr_agent.toml`；仓库 Secret 改为 `GATEKEEPER_ACCESS_KEY`。0.6.0 增加 fail-closed、增量审查、SARIF、独立 verifier，并把 lockfile 纳入 OSV 依赖扫描；影子测试 PR #51（32 秒）与 PR #57（14 秒）均无 critical。

- **`api/admin` 按职责拆包**：`admin.go` 从 615 行收敛到 89 行，仅保留类型、构造与审计 helper；21 个 handler 移入 `admin_stats.go`、`admin_users.go`、`admin_plugins.go`、`admin_announce.go`、`admin_audits.go`。纯文件移动，REST/WS 契约与行为不变。
- **鉴权热路径跳过用户大字段**：`UserStore.ByIDBasic` 再跳过 `avatar` / `avatar_thumb`；`Auth` 中间件改用轻量行，单个已登录请求少读约 272KB。2FA 写回与密码再认证改为先 `ByID` 重载完整行，避免空字段覆盖或校验失败。
- **插件列表不再读 WASM 大字段**：`ServerPluginStore.All` 只取列表元数据，跳过 `wasm_data`；依赖解析用 `AllBrief`（仅 name/version/enabled），从 N×8MB 降到 KB 级。
- **会话活跃时间写库节流**：`Auth` 对同一 SID 每进程 60 秒最多 `Touch` 一次；撤销仍由 `ActiveBySID` 的 `revoked_at IS NULL` 逐请求校验，最坏情况每分钟 N 次写（N=实例数）。
- **后台概览计数缓存**：`GET /admin/stats` 的 8 个 DB 计数与插件三态改为 15 秒单飞缓存；并发刷新只跑一轮查询，失败不写缓存。在线数与运行时长仍实时计算。

### 修复

- **系统设置首次进入/切换页签不加载或覆盖修改**：面板是 `v-if` 懒挂载，切换页签时同步调用 `fetchSettings()` 拿不到 ref，首次进入可能一直用默认值；且每次回来都重新拉取，未保存修改会被覆盖。改为 `nextTick` 后仅在未加载时拉取一次。
- **对象存储服务商预设未加载**：系统设置从未调用 `/admin/settings/storage/providers`，服务商下拉只有「自定义」。现在首次加载设置时并行拉取，AWS / MinIO / OSS 等预设正常出现。
- **设置页布局行串用页面栅格类**：`.settings-layout` 同时用于页面骨架和「布局」每个设置行，行样式的 `padding: 14px 0` / border 会覆盖页面 gutter，行本身也继承页面 grid。拆出 `.settings-layout__row`，页面 padding 与两栏栅格恢复正常；锚点跳转同时尊重 `prefers-reduced-motion`。
- **设置页锚点滚动乱跳**：页面区块顺序与侧栏分组不一致（「布局」在「两步验证」后、「危险操作」在「关于」后），滚动高亮会在侧栏上下跳。页面顺序调整为 外观 → 通知 → 布局 → 账号资料 → 登录设备 → 两步验证 → 本地缓存 → 插件 → 关于 → 危险操作；危险操作固定在最底部，侧栏入口从「账号与安全」分组移出、单独放在锚点栏底部，高亮顺序与页面一致。锚点栏加 `overscroll-behavior: contain`，避免栏内滚动带动整页。
- **对象存储配置不完整时回退本地**：bucket 已填但 endpoint / AccessKey / SecretKey 缺失时不再禁用上传，改为本地存储并记录 warn；完整配置下初始化/上传失败仍直接报错。
- **LIKE 转义补全**：后台群列表、群消息搜索与公开群搜索补上 `ESCAPE '!'`，避免 `likeEscape` 用 `!` 转义后 `%` / `_` 仍被当通配符。
- **metrics token 定长比较**：`/api/metrics` 的 Bearer token 改为 SHA-256 + `subtle.ConstantTimeCompare`，消除时序侧信道。
- **合并后 head 分支删除恢复**：Auto Merge 用 `GITHUB_TOKEN` 合并时不会触发 `pull_request: closed` 工作流，原删分支任务不执行。改为 `delete-merged-branch.yml` 在 `AI PR Review` 完成后清理（`workflow_run`），并加每 6 小时定时兜底；Auto Merge 仍只负责开启自动合并并立即退出。
- **设置保存不再吞配置**：改为字段级存在性感知——未提交的分区 / 字段不写库，显式空串才清空；修复只保存 SMTP 就把 SES 模板 ID、`storage.publicBase` 等旧值清零的问题。密钥留空依旧表示不修改。
- **站长角色不再被降级**：`model.User` 写库前钩子还原 `role='owner'`，普通资料保存不再把站长写成管理员。
- **历史对象存储直连地址归一化**：读写两侧按当前 CDN 公共前缀归一化，旧预签名地址导致的媒体消息「非本站上传地址」拦截消失。
- **更新任务历史不再重复旧版本号**：基线改取 `update-built-sha`，目标 commit 显式落盘；遗留 `restarting` 任务加载时结算为 `success`。
- **文件消息恢复为真正下载**：统一走 `fetch → blob → <a download="原始文件名">`，跨域直链上的 txt 等文本不再被当网页预览；失败时回退新窗口并提示。
- **旧站头像前缀改为环境变量注入**：`LEGACY_UPLOAD_BASE` 拼接相对路径，未配置时留空；已是 `http(s)://` 的地址原样保留。
- **上传进度与文案**：上传任务先 `reactive()` 包装再入数组，进度卡片不再停在 0%；补齐中英 `message.uploading`，不再渲染原始键名。

- **系统设置面板首次进入空白**：`AdminSettingsPanel` 上误加了 `v-if="settingsPanelRef"`，ref 要等组件挂载后才有值，导致面板永远不渲染。移除自引用条件，表单与存储服务商预设正常出现。
- **本地存储上传 401**：multipart `/api/upload` 只带 cookie、没带 `Authorization`，而 `Auth` 中间件只认 Bearer。上传请求补 token，未配置对象存储时本地保存恢复正常。
- **群聊清空历史边界**：`upToId` 在转 `uint` 前先卡上界，避免超大整数回绕导致清空范围异常。

### 安全加固

- **代码扫描告警修复（CodeQL）**：ID 解析统一限定 32 位、列表分配改为固定容量上限、上传文件与发行包解压路径归一化（防路径穿越 / Zip Slip）、插件 URL 拉取增加 scheme 白名单、SSO 清理 cookie 沿用 Secure 策略、邮件头剥离 CR/LF，官网首页代码复制改用 `DOMParser` 取纯文本。

- **在线更新执行仅站长可执行**：`Start` 增加 `requireOwner`，普通管理员不能再拉取代码 / 重启服务；`Check` / `Log` / `Jobs` / `JobLog` 保持只读诊断端点，对所有管理员开放。
- **全文搜索收敛 BOOLEAN 操作符**：`fulltextPhrase` 剔除 `+ - > < ( ) ~ * @` 等操作符，清洗后为空则回退 LIKE，避免搜索语义被用户输入改变或触发前缀扫描。
- **LIKE 转义显式化**：用户与消息 LIKE 条件统一用 `ESCAPE '!'`，`likeEscape` 同步转义 `!` `%` `_`，不再依赖 `sql_mode` 是否开启 `NO_BACKSLASH_ESCAPES`。
- **迁移密钥比较无固定长度侧信道**：先验 SHA-256 再 `ConstantTimeCompare` 固定长度摘要。
- **生产指标端点默认关闭匿名访问**：`GIN_MODE=release` 且 `METRICS_TOKEN` 为空时 `/api/metrics` 直接 401；仅开发环境允许匿名抓取。
- **前端依赖安全升级**：`web` 与 `website` 锁文件升级 `vue-i18n` 11.4.28、`cross-spawn` 7.1.2、`minimatch` 11.0.12，覆盖 Dependabot 报告的 cross-spawn Windows 命令注入（critical）、vue-i18n sanitize 绕过（high）与 minimatch 缓存键问题（low）。
- **预签名直传绑定文件大小**：S3 存储新增带 `content-length-range` 的 POST policy，`POST /upload/presign` 返回 `postUrl` / `postFields`，新前端优先用 POST multipart 上传；客户端自称的大小不再能绕过类型上限。原 PUT `uploadUrl` 保留为旧客户端兼容字段。

## [0.13.1] — 2026-12-06

### 新功能

- **源码更新按变更范围选择性编译**：实时源码更新在克隆 `main` 后先比对「已构建 commit → 目标 commit」的变更文件（优先 GitHub Compare API，失败回退工作区 `git diff`），只编译受影响的一侧——仅后端变更才 `go build`，仅前端变更才 `npm ci + vite build`，仅文档/官网/契约等不参与构建的文件则跳过编译只推进版本记录。仅前端更新不再重启后端进程；无法判定变更范围时保守地全量编译，避免漏编；任务日志会记录基线来源（构建记录 / 安装目录 HEAD 回退 / 无），便于排查为何触发全量编译。同步调整产物安装逻辑，按实际构建侧选择性替换二进制或前端目录。

### 项目结构治理

- **文档按域拆分**：`docs/` 由 17 个平铺巨型文件重组为 `architecture/` `backend/` `frontend/` `ops/` `collaboration/` `plugins/` 六个域；新增 `docs/README.md` 作为按角色阅读的索引与权威范围表，减少同一规则在多篇文档重复展开。
- **文档检查入 CI**：新增 `website/scripts/check-docs-sync.mjs`，校验中英同步脚本映射一致、中文镜像与源文件一致、文档全部有映射、镜像无陈旧文件、Markdown 内 `docs/*.md` 链接无死链；接入 `.github/workflows/ci.yml` 的 `repo` 任务。
- **测试目录归位**：`server/test/integration_test.go` 迁入 `server/tests/integration/`，CI 与 README 路径同步；根 `tests/` 继续作为跨仓库测试说明入口。
- **前端视图分域**：`web/src/views/` 由 14 个平铺文件收敛为 `auth/` `chat/` `legal/` `settings/` `admin/`，路由与 `App.vue` 引用同步。
- **WASM 示例归位**：`server-examples/` 迁入 `plugins/server-examples/`，与用户插件示例同域，根 README、插件文档与 CHANGELOG 引用同步。
- **后端领域边界说明**：新增 `server/internal/README.md`，明确 api → service → store 单向依赖、八个业务域的归属、哨兵错误与副作用约束。
- **后端按域拆包（Phase 2）**：`server/internal/handler`（47 文件 / 9k 行）拆为 `internal/api/{auth,admin,chat,plugin,upload,site,user,migrate}` 八个域包；`fail/bind/parse/validate/notifier` 等共享工具收口到 `internal/httpx`。`router` 改为逐域导入与构造，REST/WS 契约、状态码与错误文案零变化；子包用兼容层保证迁出文件零调用点改动，后续可逐步删除。
- **删除拆包兼容层（Phase 3）**：八个域包的 `compat.go` 全部移除，32 个文件的调用点直接改为 `httpx.Fail` / `Bind` / `Parse*` / `Validate*` / `NotifyFor`；`maxAvatarLen` 与 `Notifier` 类型直接引用 `httpx`。`internal/api/*` 不再有任何同域兼容层，`handler` 包与临时迁移脚本彻底消失。
- **RESTful 第四批（Phase 7）**：邀请链接新增 `DELETE /conversations/:id/invite-links/:token`（仅创建者或群主/管理员，标记 revoked 保留审计）；消息收藏改为 `PUT /messages/:messageId/favorite`（幂等），旧 `POST` 保留为 deprecated。新增 `store.RevokeInvite` 与对应路由回归测试。
- **RESTful 第三批（Phase 6）**：站长转让改为 `GET|POST /admin/ownership-transfers`、`PATCH /admin/ownership-transfers/:id {status}`、`GET .../staff`；会话剩余动作改为 `DELETE /conversations/:id/messages?upToId=`、`PUT .../mute-all`、`PUT .../read-cursor`。旧 ownership/clear/read/mute-all 动作端点保留为 deprecated 别名。公告域业务规则（trim、1-1000 字、无用户）下沉 `service.AnnounceService`，新增 stub 单测。
- **RESTful 第二批（Phase 5）**：群成员改为 `POST /conversations/:id/members`、`PUT|DELETE|PATCH /conversations/:id/members/:userId`、`PUT /conversations/:id/owner`、`POST /conversations/:id/invite-links`；运维改为 `DELETE /admin/storage/orphans?dryRun=`；在线更新改为 `POST /admin/update-jobs`、`PUT|DELETE /admin/update/watch`、`PUT|DELETE /admin/update/auto`、`PATCH /admin/update-settings`。旧 join/leave/kick/admin/mute/transfer/storage-gc/update-start 等动作端点全部保留为 deprecated 别名；新增群成员与运维/更新路由回归测试。
- **RESTful 资源端点（Phase 4）**：新增 [RESTful 规范](../docs/backend/RESTful规范.md)，先迁移后台用户 / 插件 / 邀请码 / 公告：`PATCH /admin/users/:id`、`PUT|DELETE /admin/users/:id/ban`、`PUT /admin/users/:id/role`、`DELETE /admin/users/:id/sessions`、`POST /admin/users/:id/password-resets`、`PATCH /admin/plugins/:name`、`DELETE /admin/plugins/:name/installations`、`PATCH /admin/invites/:id`、`POST /admin/announcements`。旧动作端点全部保留为 deprecated 别名，行为、权限、错误文案与响应字段不变；新增路由存在性与鉴权组回归测试。

## [0.13.0] — 2026-12-05

### 新功能

- **邮件模板本地化与云端同步**：新增 `docs/backend/email-templates/README.md` 说明「API 发信需在厂商控制台上传模板；SMTP 发信优先使用本地 HTML 模板，缺失时从 GitHub raw 下载并落盘」；后台新增「同步邮件模板」按钮，可查看 5 类模板（验证码 / 重置密码 / 账号登录通知 / 通知 / 公告）的本地存在状态并逐类下载，进度实时回显。
- **SES 模板 ID 后台可视化编辑**：邮件服务设置新增验证码 / 重置密码 / 登录通知 / 公告模板 ID 输入项，保存后热生效，不再只能改环境变量；后台同步展示「模板 ↔ 用途」对应关系。

- **实时源码编译更新（调试功能，默认关闭，站长密码授权；轮询 main 分支提交，编译完成后才替换并重启）**：新增 `GET /api/admin/update/log`、`GET /api/admin/update/jobs`、`GET /api/admin/update/jobs/:id/log`、`POST /api/admin/update/watch/enable`（body `{"password"}`）、`POST /api/admin/update/watch/disable`；仅站长（IsOwner）校验当前登录密码后可启用，状态随 `/api/admin/update/status` 新增的 `log` 与 `watch` 返回，日志按 30 行窗口分页。
- **在线更新支持 release / source 双模式与下载进度**：后台「在线更新」可选择下载 GitHub Release 发行包或拉源码本地编译；下载阶段实时展示百分比、已下载 / 总字节，更新检查返回 Release 资产清单（名称 / 大小），供站长确认。`/api/admin/update/status` 新增 `progress`，`/api/admin/update/check` 新增 `assets`，`POST /api/admin/update/start` 接受可选 `mode`。
- **源码更新改用一次性工作区，不再污染安装目录**：`source` 模式改为在安装目录下 `.cache/update-src-*`（即 `<ROOT_DIR>/.cache`，与安装目录同分区，产物才能 rename 原子切换）建临时工作区——克隆 main → 在克隆里编译后端（产物直接落 `bin/.modernchat-server.new`）→ 前端构建后把 `dist` 原子搬到 `web/dist.new` → 前后端齐备才统一安装并重启；**无论成功失败都删除整个工作区**（仓库副本、`node_modules`、`dist` 一并清除），安装目录不再执行 `git pull`、不再留下构建产物。已部署 commit 记入 `DATA_DIR/logs/update-built-sha`，实时源码更新与「检查更新」的本地 SHA 改读该记录（缺失才回退 `git rev-parse HEAD`），避免安装树 HEAD 不再前进导致每 2 分钟重复整轮编译。同时修复以 `www` 身份 `git pull` 因 `.git/objects` 存在 root 属主对象而报 `insufficient permission for adding an object to repository database` 的故障——该路径已不存在。
- **官网插件市场「一键装进应用」闭环**：市场卡片新增一键安装按钮，经深链 `/app/chat?plugin-install=<插件URL>&plugin-name=<名称>` 打开聊天应用的插件抽屉并自动预填 URL——未登录先跳登录（redirect 回流），回来继续装；**不自动安装**，权限确认框始终是人工闸门。深链只预填不执行，杜绝第三方页面诱导静默装插件。
- **市场元数据单一真源**：新增 `scripts/sync-plugins.mjs`——从 `plugins/examples/` 源码的 manifest（首个块注释 JSON）校验并生成官网 `content/plugins/index.json`，同时同步源码副本；官网市场卡片的名称 / 版本 / 权限改为运行时以 index.json 为准（缺失文案用 manifest 描述兜底），版本号不再手写。CI 新增 `sync-plugins --check` 步骤，副本或索引与源码漂移直接红。
- **升级版本过渡可见**：`POST /api/plugins/upload|from-url` 升级响应新增 `X-Plugin-Old-Version` 头，前端确认框展示「v旧 → v新」；降级安装（市场旧包覆盖更高版本）额外警告提示。
- **表情回应开放**：消息气泡下的 emoji 表态（👍 ❤️ 😂 😮 😢 🎉）正式可用。链路此前已完整实现——WS `reaction` 帧（每人每条消息最多一个表情，set/remove，服务端幂等广播）、REST 历史分页聚合 `{emoji,count,mine}`、气泡下方回应条与预设表情选择器——原按设计文档划在二期、以 `FEATURES.reactions=false` 隐藏；现打开开关默认展示。WS/REST 契约无任何变化，跨端契约金样本已含 reaction 帧。
- **邮件通道接入腾讯云 SES**：后台「系统设置 → 邮件服务」发送通道新增 `ses`（官方 SDK `v20201002`），填 SecretId / SecretKey / 地域 / 发件人即可发信。**验证码与重置密码各用一个模板**——腾讯云要求模板体现具体业务、变量:文字 ≤ 1:5 且不接受全变量模板（用一个 `content` 变量装整篇正文会被判「业务场景模糊」而驳回），因此验证码模板用 `code` / `minutes` / `email` / `username` / `year`，重置密码模板用 `token` / `minutes` / `email` / `username` / `year`；站点域名由模板正文写死，程序只填令牌。模板 ID 留空时该场景退回 Simple 纯文本（需向腾讯云申请非模板发送权限）。地域按部署地填（**香港服务器 `ap-hongkong`**，国内站 `ap-guangzhou`），模板与发件域名按地域隔离，填错会查不到模板。SecretKey 加密落库、永不回显；保存即热生效并可直接发测试邮件。环境变量 `MAIL_SES_SECRET_ID` / `SECRET_KEY` / `REGION` / `TEMPLATE_ID` / `RESET_TEMPLATE_ID` 等价可用。REST 形状不变，`smtp` 新增 `sesResetTemplateId` 字段，`smtp.provider` 新增 `ses` 取值。

- **AI PR 审查接入 GitHub Actions**：新增 `.github/workflows/ai-review.yml`，PR 打开/更新时用 PR-Agent（社区版 v0.51.0，固定到 commit）分析 diff 并留下中文审查评论，无需自建服务器。默认走 SenseNova 的 OpenAI 兼容端点 `https://token.sensenova.cn/v1` + `openai/sensenova-6.8-flash`（大模型，`reasoning_effort=low`），密钥只读仓库 Secret `AI_REVIEW_API_KEY`，端点/模型可用仓库变量 `AI_REVIEW_API_BASE` / `AI_REVIEW_MODEL` 覆盖；draft / Bot / fork PR 跳过，同 PR 新推送取消旧运行。审查重点（安全/契约/文档/前端/错误/迁移）写在 `.pr_agent.toml`，AI 只评论、不 approve、不 merge。未配置密钥时只告警跳过，不阻塞 CI。

- **AI 审查通过后自动合并**：新增 `AI 审查门禁` job，`PR-Agent` 与四组 CI 全绿后由 `Auto Merge` job 调用 `gh pr merge --auto --squash` 自动合并；`PR-Agent` 发现 `Possible Issue` / `Security` / `Bug` 时 job 失败并阻断合并。规则集关闭 `required_review_thread_resolution`，避免普通 AI 评论/建议本身成为合并门禁。
- **合并后自动删除 head 分支**：`Auto Merge` job 在 PR 真正进入 `MERGED` 后显式调用 GitHub API 删除同仓库 head 分支，作为 `delete_branch_on_merge` 与 `pull_request: closed` 工作流的兜底，避免分支残留。

### 修复

- **注册页验证码按钮溢出卡片**：窄容器下验证码输入行改为可换行，按钮不再被挤出卡片右边界。
- **启用聚合登录时隐藏本机注册入口**：SSO 开启后注册统一走聚合中心，避免两套注册并存造成账号来源混乱。
- **全部登录路径强制两步验证**：聚合登录（SSO）、旧站迁移、扫码登录在签发 JWT 前都检查 `TwofaEnabled`，已开启账号一律先返回 2FA 票据，必须通过 `/api/auth/2fa/verify` 才能拿到登录态；前端登录页与 SSO 回跳页都会继续展示第二因子表单。至此密码、SSO、迁移、扫码四条登录路径口径一致，无绕过。
- **两步验证恢复码与文案**：恢复码展示 / 下载的换行符由错误的两字符 `\\n` 修正为真实换行；补齐设置页缺失的 `settings.twofaDisableLabel` / `twofaDisableHint` / `twofaDisableBtn` 中英文案，不再显示变量名。
- **上传全类型直传对象存储**：预签名从图片 / 文件扩展到语音、表情、视频，支持 mp4 / webm / mov / mp3 / m4a / aac / ogg / opus / wav；直传 PUT 不再携带站点 Cookie，规避对象存储 CORS credentials 预检失败后回退业务服务器；直传失败才回退 multipart。
- **文件地址走后台 CDN 域名**：`storage.publicBase` 作为消息中的公开地址，未填协议时自动补 `https://`；后台文案改为「CDN 加速域名」，留空才回退 Endpoint/Bucket。
- **上传进度小窗深浅适配**：容器色、文字色、边框全部走主题令牌并补深色兜底，亮色界面不再出现固定深色卡片。
- **后台角色边界**：仅站长显示「设为 / 取消管理员」；管理员可以编辑普通用户昵称 / 邮箱，但不能编辑管理员 / 站长资料，也不能调整角色。
- **迁移不再静默跳过**：版本化 SQL 通过 `go:embed` 编入二进制，不再依赖进程工作目录；缺失迁移源、dirty 或数据库版本低于代码期望时服务直接拒绝启动。`AutoMigrate` 补齐站长转让表，开发/生产建表口径一致。
- **消息撤回与未读回退原子化**：两步合并为同一事务，失败不再广播；并发重发命中唯一键时回查原消息并回放，不再误报发送失败。
- **后台并发写不再整行覆盖**：封禁 / 解封 / 重置密码改字段级更新，`token_version` 用表达式自增；角色变更真实加行锁，防止最后管理员竞态。
- **限流与 WS 握手边界收紧**：内存令牌桶不再每 10 分钟整体清空；WS 握手改用可信代理解析后的 `ClientIP()`，同机反代不再绕过 IP 配额。
- **WASM 与 AI 超时**：WASM 使用跨 Runtime 编译缓存 + 并发上限，避免公开路由反复编译打满 CPU；AI 代理的管理员配置超时真正生效。
- **发信风控故障改拒绝**：发信统计查询失败时不再放行注册 / 验证码 / 重置接口；`LOG_RESET_LINK` 只记录链接哈希前缀。
- **前端状态机与视觉一致性**：乐观消息改用单调本地 id，杜绝同毫秒连发索引碰撞；虚拟列表补 `sizeDependencies`，编辑/表情/撤回后不再高度错乱；历史上翻增加页数上限，避免缓存无限增长。上传补 15s 预签名超时与全局并发队列；PWA 保留上一版缓存，避免长开页面懒加载 404；插件深链等待页面注册完成，不再先闪“页面不存在”。
- **前端安全与文案**：登录 / 2FA / SSO 回流统一走 `safeRedirect` 站内白名单，堵住 `//evil.com` 开放重定向；vue-i18n 文案中的字面 `|` 全部转义，提示不再被截断；固定回退语言为简体中文。令牌审计从“只报告”改为真正门禁，上传卡片与后台进度条硬编码颜色改走主题令牌。
- **首屏包体**：聊天页详情 / 收藏 / 通知 / 插件抽屉 / 通话浮层改为异步组件，TDesign 不再强制合成超大 chunk；`npm test` 固定 `vitest run --pool=forks` 兼容 Node 26。
- **CI 与契约门禁**：新增 `scripts/check-contracts.mjs --check`，校验金样本指纹、版本与 WS 帧同步，REST 版本样本对齐 0.13.0；AI 审查缺密钥时 fail-closed，不再“未审查也自动合并”；集成测试在 CI 下连库失败直接 FAIL，杜绝假通过；发版强制 tag 与 CHANGELOG 版本一致并加并发保护、按 tag 精确上传资产。
- **官网与脚本**：官网 i18n 特殊字符自检进 CI；Markdown 纳入预压缩且 nginx 开启 `text/markdown`；插件同步 `--check` 能发现源码已删的残留副本；`update-release.sh` 的 `TAG` 参数真正生效、`--check` 输出版本对比；安装脚本强制校验 sha256 与执行位并备份 nginx 配置。

- **通话 ICE 配置从未真正下发**：`CallOverlay` 取 `GET /api/call/config` 时用裸 `fetch` 不带 `Authorization` 头，而该接口在鉴权组（仅认 Bearer），登录用户也恒 401 且被静默吞掉——STUN/TURN 配置从未到达 `RTCPeerConnection`，同网靠 host candidates 能通、跨 NAT 部署打不通。改走统一 REST 客户端（带鉴权 / 超时 / 401 处理）。
- **网络抖动不再立即挂断**：WebRTC `disconnected` 常是暂态（ICE 换路径、Wi-Fi 抖动），原先与终态 `failed` 同等处理直接结束通话。现在 `disconnected` 给 10s 宽限，恢复 `connected` 即撤销，超时才挂断；`failed` 仍是终态。
- **信令坏包防护**：SDP / ICE candidate 是对端经服务端**原文转发**的字符串，畸形数据原先在 `handleFrame` 里直接抛未处理异常，会话卡死在「连接中」。坏包解析现在返回 null：candidate 坏包仅丢弃，SDP 坏包结束通话（纯函数 `safeParseJson` 进 `logic.ts` 并补测试）。
- **多端响铃联动**：被叫接听后，其余响铃设备立即收到 `call.ended{reason:"accepted-elsewhere"}` 停止响铃（原先要等满 60s 来电超时才静默）。服务端同时收紧校验：响铃阶段非接听设备伪造的 answer/ICE 一律丢弃（补 ws 回归测试）。
- **声明式渲染防深递归**：插件描述树 `card` / `list` / `tabs` 嵌套深度加 8 层上限，超限渲染占位节点，防止恶意深嵌套把渲染递归打爆。
- **通话收尾一致性**：对方挂断/断线也短暂展示「通话已结束」面板（原先静默消失，与主动挂断行为不一致）；「已在其他设备接听」只给专属提示、不进结束面板。呈现决策抽为纯函数 `endedPresentation` 并补测试。
- **发起/接听防重入**：`startCall` / `accept` 加守卫，快速双击不再在 await 期间并发两路信令（原先会撞出假的「对方正在通话中」）。
- **声明式 Select 降级**：TDesign `Select` 懒加载失败时降级为原生 select（跟随主题令牌），不再永久停留在加载占位。
- **邮箱验证码冷却期不再发出无效码**：冷却命中时 `Issue()` 会把本次生成但未落库的验证码一并返回，调用方照常发信，用户收到一个永远校验不过的码且冷却被绕过。现在冷却期只返回剩余秒数、不发信，并补 store 回归测试。
- **已接听长通话不再被兜底 GC 误删**：`gcLocked` 原先对所有通话统一按 5 分钟清理，超过 5 分钟的正常通话在任意一次 add/snapshot 时被静默移除，双方收不到 `call.ended`、忙线提前释放。现在未接听仍按 5 分钟、已接听放宽到 12 小时，并补 ws 回归测试。
- **确认弹窗旧 handle 不再误关新弹窗**：排队弹窗各自持有唯一 id，`destroy()` 只关自己；旧 handle 迟到调用不会把已经顶上的新弹窗一起关掉，并补 vitest 回归。
- **搜索结果预览补齐媒体类型**：会话搜索命中视频/聊天记录时原先落到「未知类型」，现在分别显示「视频」「聊天记录」占位文案。
- **上传失败提示改为中文错误**：文件、图片/视频/表情/语音上传的错误提示原先直接 `String(err)` 展示 `[object Object]`，现统一走服务端错误映射展示中文。
- **登录页离开时清理 2FA 倒计时**：中途离开登录页时邮箱验证码倒计时定时器立即停止，避免组件卸载后继续跑。
- **手机端视频宽度规则归位**：竖屏视频 `min(70vw,260px)` 规则原先写在父组件 scoped 样式里根本命中不到行组件，现移入 `MessageRow.vue` 自身样式块。
- **内网 http 部署下「复制」按钮必然失败**：`navigator.clipboard` 只在安全上下文（https / localhost）可用，内网 `http://` 下为 `undefined`，而全站 6 处复制逻辑里有 5 处直接调用（仅消息气泡做了 `execCommand` 回退），导致复制邀请链接、邀请码、昵称、版本号、插件 `clipboard.writeText` 一律抛错。现统一走 `composables/clipboard.ts` 的 `copyText()`：先异步 API、失败退回 `execCommand`。
- **后台密钥「已设置」提示显示 i18n 键字面量**：系统设置页用 `t('admin.secretSaved')`，但该键实际定义在 `me` 命名空间下，SMTP 密码 / API Key / SES SecretKey / Redis 密码 / 对象存储 SecretKey 的提示全部显示 `admin.secretSaved`。已在 admin 命名空间补齐中英文案。
- **密码重置令牌永不进入日志**：未配置邮件服务时原会在日志打印含可用令牌的完整重置链接（release 下也仅靠 `ALLOW_RESET_LINK_IN_LOGS` 兜底）。现在彻底移除该路径：`LOG_RESET_LINK` 仅保留旧配置兼容，开启时也只记录脱敏后的目标站点（scheme + host），令牌无论放在 query 还是 path 都不落日志；移除 `ALLOW_RESET_LINK_IN_LOGS` 例外开关，并补脱敏回归测试。
- **列表接口空结果统一为 `[]`**：后台用户 / 插件 / 审计三个分页列表在 GORM 返回 nil slice 时会序列化成 `null`，现统一经 `nonNil` 归一，恒返回空数组。
- **插件相关 400 错误文案统一中文**：插件拉取 / 编译 / SDK 校验、服务端 manifest 解析、WASM 校验原先会把底层英文错误（如 `invalid plugin`、`WASM 编译失败: ...`）直接回显给客户端；现由 `clientErr` 剥掉英文哨兵前缀并用中文兜底，细节只保留在服务端日志。
- **WS 上行帧移除契约外字段**：`clientFrame` 删除已不使用的 `toSid`，与 `contracts/ws-frames.json` 和前端口径一致；目标设备仍由服务端按 `callId` 与发送方身份推导。
- **设计令牌审计补齐**：`web/src/assets/main.css` 三处硬编码 `#fff` 改为 `var(--td-text-color-anti)`。
- **数据库迁移编号口径对齐**：明确仓库现存 0026 / 0027 后直接到 0031，0028–0030 无迁移文件；历史文档中的 0029 / 0030 是旧站升级脚本写入 `schema_migrations` 的记录，不新增占位迁移，避免误建表。

### 重构与清理

本批为无行为变更的结构整理，REST 形状 / WS 帧 / 状态码 / 界面文案均未改动：

- **前端时间格式化收敛**：新增 `composables/format.ts`，统一 `formatHm` / `formatMonthDay` / `formatMonthDayHm` / `formatFullHm` / `formatYmd` / `formatLocaleDateTime` / `formatDateLabel` / `formatDuration` / `dayOffset`。此前同一套 `padStart` 在 10 个组件里各写一遍（`MessageRow` 与 `MessagePane` 的 HH:mm 完全同串）、`toLocaleString` 在 3 处各写一遍，改口径极易漏改。非法时间统一返回空串，不再让 `Invalid Date` 漏到界面。附 `format.test.ts`。
- **头像兜底色常量化**：新增 `config/avatar.ts`（`AVATAR_FALLBACK_COLOR` / `GROUP_AVATAR_COLOR`），替换 6 个组件模板里散落的 `#0052d9` / `#2ba471` 字面量。
- **后端 handler 公共工具收敛**：`internal()` / `randomToken()` / `parseConvID` / `parseMessageID` / `parseUint64` / `parseUint64Default` / `without` 从 `auth.go`、`conversation.go` 尾部移入 `common.go`（同包移动，调用点零改动）；新增 `parsePaging(c)` 统一后台列表的 page/pageSize 解析与钳制，替换 `admin.go` 三处复写。
- **文本截断工具下沉**：新增 `internal/textutil`（`TruncateRunes`），合并 `service/migrate.go` 与 `store/audit.go` 各持一份的同名实现；删除 `service/image_webp.go` 中遮蔽 Go 内置 `max` 的自定义函数。

### 重构与解耦

- **好友域业务规则归位内核**：新增 `service/friend.go`（三个消费方窄接口 + `FriendService`），把申请冲突判定（自检 / 拉黑 / 双向查重）、拒绝记录的方向复活（只复活 `UserID==me` 的本方向记录）、同意时的双向收编与并发待申请清理、列表空数组兜底从 `api/chat/friend.go` 收敛到 service；`FriendHandler` 瘦身为参数解析 + 状态码映射 + 通知副作用（删除从未使用的 `convs` 死字段），哨兵错误统一映射 404/422/403/409，GORM 重复键细节隔离在 service。新增 `service/friend_test.go`（拒绝复活方向、互发申请收编、重复键映射等）。REST 形状、状态码与文案不变。
- **会话生命周期业务规则归位内核**：新增 `service/conversation.go`（`ConversationService` + 五个消费方窄接口），把单聊准入（自检 / 好友 / 拉黑）、建群群名校验与创建者群主初始化、邀请链接有效性（长度 / 存在 / 过期 / 撤销）、退群群主约束、收件箱初始化（新成员同步最新消息预览与已读游标）从 `api/chat/conversation.go` 收敛到 service；handler 的 `initInboxes` / `leaveCleanup` / `validInvite` 改为薄包装兼容其余调用点，通知副作用（`InvalidateMembers` / `ToUsers`）留在 handler。新增 `service/conversation_test.go`（单聊四类准入、群名边界、邀请过期、群主退群、收件箱预览）。REST 形状、状态码与文案不变。
- **群成员治理归位内核**：新增 `service/groupmoderation.go`（`GroupModerationService` + `groupMemberRepo` / `groupInboxRepo` 两个消费方窄接口），把角色层级、踢人、禁言、管理员设置、群主转让、群名 / 公告 / 头像 / 全员禁言配置从 `api/chat/conversation.go` 收敛到 service；`GroupModerationManager` 窄接口由 handler 定义并在构造器单点注入，哨兵错误由 `groupFail` 统一映射 404 / 403 / 422 / 400，错误文案与状态码不变。头像归属校验以 `owns func(string) bool` 回调注入、禁言时间由 handler 传入，service 不依赖存储实现或真实时钟。新增 `service/groupmoderation_test.go`（角色矩阵、自操作、群主不可变、管理员同级禁止、禁言 / 群名 / 公告边界与头像回调）。
- **代码结构优化**：后端 `auth.go`（1165 行）拆为 `auth.go` + `auth_register.go` + `auth_login.go` + `auth_password.go` + `auth_profile.go` + `auth_mail.go`；`conversation.go`（1130 行）拆为 `conversation.go` + `conversation_create.go` + `conversation_prefs.go`；前端 `AdminView.vue`（143KB）settings 面板（约 664 行模板 + 200 行脚本）提取为独立 `AdminSettingsPanel.vue` 组件，AdminView 净减约 850 行。
- **用户治理归位内核**：新增 `service/useradmin.go`（`UserAdminService` + `userAdminRepo` 消费方窄接口），把封禁 / 解封 / 重置密码 / 角色调整 / 资料编辑的业务规则从 `api/admin/admin.go` 收敛到 service；`UserAdminManager` 窄接口由 handler 定义并在构造器单点注入，哨兵错误由 `userAdminFail` 统一映射 404 / 403 / 409 / 400，错误文案与状态码不变。密码哈希以 `hashFn` 回调注入、封禁时间由 handler 传入，service 不依赖 bcrypt 或真实时钟。新增 `service/useradmin_test.go`（资料编辑全路径、封禁天数 / 站长 / 永久 / 原因、解封、重置密码哈希注入、角色调整六类校验）。

### 可观测性与健壮性收敛

- **静默失败补齐服务端日志**：AI 上游失败 / 非 2xx / 响应解析失败（不记响应正文，避免回显用户对话内容）、旧站数据库不可用、迁移密钥试错、`/api/site` 查询用户数失败、跨实例订阅断开与恢复——此前这些路径只回状态码或静默兜底，运维看不到根因。跨实例订阅只在状态翻转时各记一条，Redis 停机期间不会刷屏。
- **插件出站错误不再泄漏底层细节**：URL 安装与外部请求失败时，DNS / 超时 / 连接拒绝原因原先被拼进错误消息，经 `FromURL` 原样回客户端、经 WASM 宿主回给插件，等于暴露服务器出站网络环境。现底层原因只落服务端日志，调用方只收到干净的中文错误。
- **Docker Compose 探活**：后端服务新增 `/api/health` 健康检查（busybox wget，10s 间隔 / 6 次重试 / 15s 启动宽限），`docker compose ps` 可正确反映后端就绪状态。
- **令牌收敛续补**：`UiPopup` 硬编码 `120ms` 改走 `--mc-dur-instant`；头像常量化续补 `UNKNOWN_AVATAR_COLOR`，替换收藏抽屉与消息主区两处 `#7b8290` 字面量。
- **纯逻辑单测补齐**：新增 7 个测试文件覆盖配置布尔判定、限流 key 与命中、域名白名单（SSRF）、SecretBox 加解密、rune 截断、字节格式化、REST 客户端错误归一与 401；附 `tests/README.md` 说明覆盖范围与运行方式。REST/WS 契约与功能行为不变。

### 文档与协同

- **新增《项目组架构与集成》总览文档**（`docs/architecture/项目组架构与集成.md`）：明确"一个核心，四个组件"的定位关系与双重属性（可独立可联合）；登录拓扑三条路径与 **uid 空间约束警示**（同一主仓库实例只接一个身份源，防止共享 `JWT_SECRET` 时跨库串号）；契约真源索引、部署组合（最小 / 标准 / 全套）、版本与发版协同及跨仓库流程约定。官网文档站同步收录（ecosystem.md，中英双语）。
- **新增跨端契约金样本**（`contracts/`）：`ws-frames.json`（WS `ClientFrame` / `ServerFrame` 全帧金样本，与 `proto.ts` 逐字段对应）与 `rest-samples.json`（版本协商 / 当前用户 / 会话列表 / 消息分页关键 REST 响应金样本）。desktop / mobile 各持同步副本并用 `.sha256` 指纹接入 CI 校验——客户端测试直接消费金样本断言"解析口径与主仓库一致"，防止契约漂移。同步流程见 `contracts/README.md`。
- **新增《Git 开发与提交规范》**（`docs/collaboration/Git开发与提交规范.md`）：把此前散落在设计文档 §12、AGENTS.md 与口头约定里的规则收敛成单一真源——唯一远端与 `main` 交付、Conventional Commits + 中文描述、文档与代码同提交、提交前自检清单、禁止事项、组件协同与发版顺序，以及 AI 自动提交的边界。官网文档站同步收录（git-workflow.md，中英双语），设计文档 §12 改为引用。
- **Git 流程补齐分支与 PR**：规范明确 `main` 为受保护分支，所有改动从最新 `main` 建短生命周期分支（`feat/*`、`fix/*`、`docs/*`、`hotfix/*` 等），经 PR 评审 + CI 全绿后以 Squash Merge 合入；禁止直接 push `main`。AI 自动做到「推分支 + 开 PR + 贴自检结果」即停下，不 approve / 不 merge，由用户审查后合并；回滚同样走 `revert` 分支 + PR。设计文档 §12 与官网中英文镜像同步更新。
- **新增《代码审查技能》**（`docs/collaboration/代码审查技能.md`）：把安全审计、正确性与边界、契约与文档、测试与输出要求固化为 PR-Agent 的 `extra_instructions`，每次 PR 审查按同一清单执行。
- **新增《邮件模板》**（`docs/backend/邮件模板.md` + `docs/backend/email-templates/`）：导入 7 个 HTML 邮件模板（验证码 / 重置密码 / 账号中心验证码 / 账号中心重置密码 / 公告 / 通知 / 账号登录通知），记录变量、写死域名与 SES 控制台使用方式；不改动任何发送逻辑。官网文档站同步收录（code-review-skills.md / email-templates.md，中英双语）。

### 性能优化

- **聊天首屏体积下降**：插件声明式渲染器里的 TDesign `Select`（约 140 KB）原先经 `MessageRow` 静态引入，被拉进聊天首屏关键路径，即使插件消息里的 `select` 节点并不常见。改为 `DeclarativeSelect.vue` 挂载时按需动态加载，仅插件确实渲染 `select` 节点时才加载该 chunk——首屏不再为罕见控件买单，`select` chunk 移出关键路径（懒加载 chunk 104 KB / gzip 32 KB）。
- **站点配置轮询不再触发整屏重渲**：`SiteConfig` 标量按值比较，`call` 对象只比 `enabled`，避免服务端每次返回新对象就让 30s 轮询把消息列表全量刷新，并补 vitest 回归。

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

审查发现首版通话存在 4 个高危缺陷（含「通话根本无法建立」），已全部修复并补回归测试：
- **H1 被叫无法回 answer**：原设计要求客户端传 `toSid`，但被叫无从得知主叫 sid，answer/ICE 全被后端丢弃。改为服务端按 `callId` 与发送方身份推导目标设备，客户端不再传 `toSid`；`call.incoming` 带 `fromSid` 仅作展示。
- **H2 重复 callId**：`callManager.add` 增加 ID 去重，避免覆盖通话状态造成永久忙线。
- **H3 timer 竞态**：`snapshot()` 在锁内读取状态副本供 timer/信令路径使用；`setToSID()` 加锁且幂等（多端重复接听只有第一台生效），消除 data race 与「刚接听就被 timeout 误杀」。
- **H4 断线残留**：`Hub.Unregister` 结束该设备参与的通话并向对端下发 `call.ended{reason:"disconnect"}`；前端 `cleanup` 重置状态、`connecting` 加 30s 兜底超时、关键帧发送失败立即回滚。
- 契约与文档同步：`proto.ts` 帧定义、后端需求规格 §3.3.1、设计文档 §7、API 文档 §11.2/11.3、前端技术方案 §4.1、README 与官网中英镜像全部对齐。

### 一对一视频通话（WebRTC）
- **端到端音视频通话**：新增 `call.*` WS 信令帧（invite / accept / reject / offer / answer / ice / hangup），后端只做中继 + 在线与好友/会话成员校验 + 内存态忙线控制（60s 未接自动超时），不处理媒体流、不落库；媒体由浏览器 `RTCPeerConnection` 端到端传输。
- **来电弹窗 + 通话悬浮窗**：新增 `components/call/CallOverlay.vue`，自包含 Teleport、接听/拒接/挂断、麦克风与摄像头开关、远端视频、状态提示；在 `ChatLayout` 以 `ws.onFrame()` 旁路监听驱动，与消息状态机解耦。i18n 新增 `call` 分组（中英）。
- **ICE 配置可部署**：新增登录后接口 `GET /api/call/config` 下发 `iceServers`（含可选 TURN 凭据，不放公开接口）；`/api/site` 只给 `call.enabled` 控制入口显示。默认公开 STUN，`STUN_SERVER/TURN_SERVER/TURN_USER/TURN_PASS` 环境变量可选配置（`server/.env.example` 同步）。
- **边界**：通话状态存 Hub 内存，多实例间不共享忙线（与 presence 同属二期），媒体 P2P 本身不受影响。设计文档 / 后端需求规格 §3.3.1 / API 文档 / 前端技术方案 §4.1 已同步。

### 文档与契约校准

- **`API文档.md` 补齐 8 类已实现端点**：多端会话管理（`/api/me/sessions`、`/api/client/version`）、服务端插件（`/api/server-plugins/*`、`/api/ext*`、`/api/ai/*`）、旧站迁移（`/api/migrate/*`）、站长后台群聊管理（`/api/admin/groups/*`）与存储服务商预设/自检。此前这些端点已在 `router.go` 注册但文档未记载，联调时容易误判为缺失。
- **`设计文档.md` §8.3 SDK 权限表升至 v5**：补齐 ui:page / data / ai / conv:write / file:upload 等权限与对应 API，明确「后端 ValidPermissions 与前端 permissions.ts 两处真源必须同步」，并区分用户插件与服务端插件两套同名不同形状的 `message:new` 事件总线。
- **前端契约字段补齐**：`Message` 增加 `adminDeletedAt` / `adminDeletedBy`、`User` 增加 `createdAt`（后端已返回但前端类型缺失），`ServerFrame.from.nickname` 改可选并补 `pluginPayload`。

### 功能缺失修复

- **SDK v5 权限白名单补齐**：后端 `ValidPermissions` 此前漏登记 `conv:write` / `file:upload`，导致官方 power-kit 示例（已声明这两个权限）安装即 400、SDK v5 会话写与文件上传能力实际不可用。已补齐并加 power-kit manifest 回归测试。
- **nginx 部署示例适配 `/app/`**：web 的 vite base 固定 `/app/`，但 `deploy/nginx.conf.example`、`nginx.compose.conf` 与 `install.sh` 生成的配置仍按"前端独占根路径"编写，按示例部署会 404。现已统一为「官网在根 + 聊天在 `/app/index.html` 回退 + 静态资源正则缓存 + SW 禁缓存 + 媒体上传 210m」，compose 挂载改为 `web/dist → html/app`，install.sh 建 `app/` 软链。
- **官网文档站错链修复**：`DocsView.vue` 的链接映射按 basename 匹配，导致 `server/README.md` 与 `web/README.md` 都跳回项目总览；`UI设计方案.md`/`插件开发.md`/`legal/README.md`/`website/README.md` 未同步到官网。现已改为按仓库根相对路径映射、新增四篇文档的目录条目与中英镜像，未知链接不再静默跳错页。两个 sync 脚本映射表同步补齐。
- **插件市场补收 conv-stats**：TypeScript 插件示例此前未上架，现已在市场列表登记并提供可下载副本。
- **WS 契约字段校准**：`ServerFrame.message.from.nickname` 改为可选（普通消息帧只带 id，系统公告帧才带 nickname），并补声明 `pluginPayload`（服务端插件附带载荷）。

### 架构解耦与水平扩展准备

- **REST 限流统一到共享配额**：迁移 / 扫码轮询 / 公开插件 / 换邮箱码 / 上传 / AI 六处限流点此前走内存令牌桶，多实例下配额被实例数放大；现统一按用途注入限流工厂，Redis 可用时共享配额、否则回退内存。不同用途键前缀隔离，登录失败不再连带限流同 IP 的其它接口；服务端插件发消息与 WS 主链路共用同一用户配额，堵住插件绕过限流群发。
- **跨实例踢线广播**：Redis 可用时，封禁/重置密码（`KickUser`）与单设备下线（`KickSession`）通过 Pub/Sub 广播到全部实例，远端即时断开匹配连接；未配 Redis 时退化为单实例行为，远端由既有 5s 连接级复核兜底。订阅侧首次建连失败或中途断开均指数退避（200ms～30s）自动重连，不会永久失去广播能力。`internal/cluster` 不依赖任何上层包，组件可独立运行。
- **限流计数原子化**：Redis 固定窗口的 `INCR` + 条件 `EXPIRE` 合为 Lua 脚本原子执行，消除进程在两次调用间崩溃留下永不过期键、被随机 key 撑爆 Redis 内存的窗口。
- **业务规则归位内核（第二批）**：新增 `service/favorite.go`，收藏消息的存在校验、收藏/取消收藏、列表空数组兜底与 limit 归一化从 handler 收敛到 service 内核；`ConversationHandler` 改依赖消费方窄接口，附单测。
- **前端跨端依赖治理**：`AvatarBadge` 从 `components/chat/` 上提到 `components/common/`，切断登录页/后台等非 chat 视图对 chat 内部的反向引用；默认取色改用品牌令牌。REST 响应形状、状态码与视觉呈现均不变。

### 插件能力全景扩展（SDK v5）

- **用户插件 API 扩展**：新增 `conv:write`、`file:upload` 权限和 `api.conv.*` / `api.message.*` / `api.users.block*` / `api.file.upload`；插件可创建/管理会话、读写消息历史、撤回/编辑/收藏/举报消息、上传文件，仍全部经过宿主权限校验。
- **描述式 UI 扩展**：新增 `tabs` / `steps` / `empty` / `loading` / `upload` 五类白名单组件；`upload` 由宿主读取文件并限制 1MB，插件拿不到 DOM File 对象。
- **服务端 WASM 宿主 API 扩展**：新增 `message.send`、`conv.list`、`conv.members`、`user.get`、`user.search`、`notification.push`，配套 `server:message` / `server:conv` / `server:user` 权限；所有业务动作绑定当前用户，公开路由不能伪造身份。
- **示例**：新增 `power-kit.plugin.js`，集中演示会话管理、消息历史、文件上传和新 UI 控件。

### 服务端 WASM 插件与 AI 代理

- **WASM 服务端运行时（迁移 0036）**：新增 `runtime: "wasm"` 服务端插件，使用 `wazero` 在受限 WASI 沙箱中执行；支持管理员上传 8MB 内的 `.wasm`，路由通过 `handler: true` 交给插件，`public: true` 可匿名访问。
- **宿主能力**：新增插件专属 KV、受控 HTTP、`ai.chat` 与 `auth.qr.*`；扫码票据复用本站手机确认与一次性登录态，不复制认证逻辑。
- **服务端统一 AI 代理**：新增 `AI_BASE_URL` / `AI_API_KEY` / `AI_MODEL`（可选 `AI_ALLOW_PRIVATE`），用户插件通过 `api.ai.chat()` 使用，密钥只存在服务端；新增 AI 对话示例 `ai-chat.plugin.js`。
- **示例与文档**：新增 `plugins/server-examples/qr-kit` WASM 扫码插件源码、manifest 与构建脚本；SDK 升到 v4，插件开发文档补 WASM ABI、宿主 API 与 AI 配置。

### 插件体系（双层架构）

- **用户插件完整页面（SDK v3）**：新增 `ui:page` 权限与 `api.addPage/setPage/removePage`，插件可向主站注册带标题、图标和描述式 UI 的完整页面；新增 `/plugin/:pluginId/:pageId` 路由、页面动作回传与插件抽屉入口。
- **用户级服务端数据**：新增 `data` 权限与 `api.data.get/set/remove/keys`，插件数据按「用户 + 插件 + key」存服务端，换设备与清浏览器缓存都不丢；单值 ≤64KB。
- **管理员服务端插件**：管理员可在后台用 JSON manifest 安装全站插件，支持全站页面、静态 / 代理 API、`message:new` 事件订阅与定时任务；外部地址强制 HTTPS + `allowedHosts` + SSRF 防护，Webhook 带 HMAC 签名，所有管理动作写入审计。
- **示例与文档**：新增 `page-kit.plugin.js`（SDK v3 用户页面）与 `server-hello.plugin.json`（服务端插件）；官网插件市场登记可下载示例，插件开发指南按用户插件 / 服务端插件两部分重写。
- **集成期修复**：后端 manifest 权限表补齐 `ui:page` / `data`（否则 SDK v3 插件安装被拒）；`/api/ext` 动态插件接口排除 gzip，避免小响应被错误加上 `Content-Encoding: gzip` 导致前端解析失败。

### 插件能力增强（SDK v2）

- **宿主 API 扩展**：新增会话列表 `conv.list`、全局消息搜索 `messages.search`、当前会话草稿 `draft.get/set`、只写剪贴板 `clipboard.writeText`、插件存储 `storage.remove/keys`；SDK 版本升到 `v2`，旧插件无需改动。新能力全部复用既有权限名：读正文仍要求 `message:read`，草稿 / 剪贴板要求 `ui:host`，存储要求 `storage`。
- **描述式 UI 扩展**：新增 `textarea` / `checkbox` / `switch` / `segmented` 四种交互控件，插件面板从静态展示升级为可收集输入、切换模式的轻量工具面板；继续沿用白名单与原始值 props 安全边界。
- **示例与文档**：新增 `plugins/examples/search-kit.plugin.js`，演示消息搜索、草稿、剪贴板、存储管理与新控件；官网插件市场同步可下载副本，`docs/plugins/插件开发.md`、`README.md`、SDK 类型声明同步更新。无新增 manifest 权限名，无需后端改动。

### 安全与部署加固

- **找回密码令牌哈希存储（迁移 0034）**：`password_resets` 的 `token` 列改名 `token_hash`，库中只存 SHA-256 摘要不存明文令牌；迁移会使已发出的明文令牌立即失效（15 分钟有效期，影响可忽略），需重新发起找回流程。代码、模型与迁移三处已对齐。
- **DB_DSN 无弱默认值**：开发/生产均须显式设置 `DB_DSN`，不再静默以 `root:root` 连接数据库。
- **日志脱敏**：邮箱验证码与换绑验证码的发送日志不再记录邮箱地址；密码找回令牌不再以明文入库。
- **HTTPS 与安全响应头**：nginx 示例增加 80→443 跳转、TLSv1.2/1.3、HSTS 与 `X-Frame-Options` / `X-Content-Type-Options` / `Referrer-Policy` / `Permissions-Policy`（静态资源 location 重复声明，避免 nginx `add_header` 不继承的坑）；服务端新增可选 `TLS_CERT_FILE` / `TLS_KEY_FILE` 自托管 TLS。
- **生产日志风险阻断**：`GIN_MODE=release` 下强制关闭 `LOG_RESET_LINK`（含可用令牌的重置链接会写入日志）；确需临时开启必须显式设置 `ALLOW_RESET_LINK_IN_LOGS=true`，并自行限制日志访问权限。
- **错误信息不外泄**：SSO 回调 / 存储连通性测试 / SMTP 测试的失败详情不再直接回显给客户端。
- 依赖升级：`gorilla/websocket`、`golang.org/x/crypto/net`、`klauspost/compress` 等；WebP 编码改用 `golang.org/x/image`（移除 `gen2brain/webp`）。

### 性能（3Mbps 目标）

- **web 首屏减重**：i18n 改为按当前语言懒加载（首屏少下载一整套 ≈14 KB gzip 词条），语言切换先加载目标语言再切换，避免闪出 key；取消图标库强制合成单一首屏 chunk，路由专属图标回到各自分包；公告对话框改为异步组件 + `v-if`，聊天首屏不再加载 TDesign Dialog/表单样式（≈47 KB gzip）
- **SW 缓存策略优化**：带内容指纹的 `/assets/` 命中缓存后不再发网络请求（文件名即版本，避免重复访问白跑流量）；升级 `mc-pwa-v3` 清理旧缓存
- **预压缩产物**：官网与 SSO 构建后生成 `.gz` / `.br`（核心 web 与 Hub 已有），配合 nginx `gzip_static on` 直接发送压缩文件，省去运行时 CPU
- 实测：3Mbps + 80ms RTT 的 Chrome 生产预览首屏 FCP ≈ 1.34s，静态资源传输 ≈178 KB；语言切换往返正常

### 体验优化（设置页）

- **信息架构**：≥1200px 增加左侧锚点导航与滚动高亮，按个性化 / 账号与安全 / 数据与扩展 / 关于分组；窄屏保持单列。账号区拆为「账号资料」「登录设备」「危险操作区」三张卡。
- **控件与状态统一**：新增 `SettingsRow` / `SettingsSegmented`，整页收敛为「左标题说明 + 右控件」；分段选中改为品牌实心、未选中降透明度；当前设备 / 两步验证状态改用 Tag；插件、后台、背景、版本等入口整行可点并带 chevron；危险按钮按「文字 / 描边 / 实心」分级。
- **内容细节**：登录设备显示相对时间与完整 ISO tooltip，`::1` / `127.0.0.1` 显示「本机」，UA 解析为「Chrome · Windows」并配设备图标；前端版本由 Vite 注入 `package.json` 版本 + git hash，关于区支持复制版本信息、更新日志与协议入口；资料保存有脏状态与行内错误反馈。
- **视觉与可访问性**：暗色卡片描边提亮、hover/focus-visible 完整；布局滑杆加单项重置与等宽数值，恢复默认布局收进卡片右上；开发态 Vue DevTools 浮标移到右下角并在设置页缩小避让。
- **设置页细节复修**：设备行按平台显示桌面 / 手机 / 平板 / 笔记本图标（不再复用调色板）；登录设备默认只列前 3 台，多余的可展开 / 收起；常驻 / 抽屉分段器移到布局标题行右侧；输入框清除按钮改用 TDesign `CloseIcon`；禁用按钮改为中性灰态；刷新按钮补 tooltip；退出所有设备确认弹窗使用危险色按钮；宽屏锚点导航在 ≥1200px 显示，底部 devtools 仅开发构建注入。
- **同设备重复登录不再刷会话**：Web 端在浏览器 profile 内持久化 `mc_device_id` 并通过 `X-Client-Device-ID` 上报；登录链路统一按「用户 + 平台 + 客户端类型 + 设备 ID」生成稳定 `sid`，登录成功时激活同一会话行并清理历史重复行。旧客户端无设备 ID 时回退平台 + UA 指纹；应用版本 / IP 变化只更新元数据。2FA / 扫码 / SSO / 迁移路径同样走统一签发入口。
- **服务端版本可注入**：`version` 包在 `-ldflags` 未注入时读取 `VERSION` / `COMMIT` / `BUILD_TIME` 环境变量，`/api/version` 不再固定显示 `dev · unknown`；`server/.env.example` 已补示例。
- **站长后台视觉重构**：标题区补品牌标识与副标题；统计卡改为带图标、语义色和底部强调线的六张卡；全站公告、页签、面板头、筛选工具条、表格与系统设置分区全部收进统一卡片层次；页签带图标、面板头显示数据总量与角色胶囊；用户角色改 Tag，封禁/踢下线/插件下架等危险操作改红色文字按钮；三张表补空态。亮/暗主题与 759px 窄屏均截图自检，无横向溢出。

### 修复

- **CI 真正运行集成测试**：server job 挂 MySQL 8 服务并以 `-tags integration` 执行 `server/test/`；修复过程中发现并解决两个真实问题——`UserSession.SID` 未显式声明列名导致 AutoMigrate 生成 `s_id`，REST/WS 在 lazy 登记前就查会话导致新登录首个请求 401
- **清理脚手架残留**：删除 `web/eslint.config.ts` 中未使用的 Vue ESLint 模板注释（与主仓库其余前端配置保持一致）
- **文档数字校准**：README 自研控件 13→15、迁移上限 0032→0034
- **修复认证页右上角背景设置面板无法打开**：`UiPopup` 用 `props.visible === undefined` 判断非受控模式，但 Vue 会把未传入的 Boolean prop 默认成 `false`，导致点击「背景」按钮后面板始终不显示；现在显式 `default: undefined`，并补非受控/受控两态回归测试
- **修复开发环境下官网「进入聊天室」无法跳转**：开发态入口改为指向 `http://<当前主机>:5173/app/`（生产仍为同源 `/app/`），避免 `/app/` 被官网 dev server 的 history fallback 接住后跳回首页
- **修复 lint 报错**：官网补齐 `oxlint` / `eslint` 配置与依赖（与主仓库 web 同体系，新增 `npm run lint`），CI 官网 job 增加 lint 门禁；两个示例插件（weather / word-count）的未使用 `catch (e)` 改为可选 catch binding，官网副本与 `plugins/examples/` 真源同步；移除一条无用的 `.vue` 模块声明（保留 Vite 客户端类型引用）
- **前端布局稳定性（CLS）**：针对 Lighthouse 实测 CLS 0.751（FCP/LCP 0.5s、TBT 240ms）集中修复异步内容造成的位移。官网给路由视图预留首屏高度、给文档正文预留 60vh，页脚与翻页导航不再被内容插入顶走；web 登录页 SSO 入口改为占位后切可见性；消息图片容器固定 4:3 且 `object-fit: contain`，不再加载完成后撑高虚拟列表；typing 提示改浮层，不推输入框；维护页改固定覆盖层，不再整页替换 RouterView。消息图片仍禁止 `loading="lazy"`（虚拟列表测量依赖）。

---

## [0.12.0] — 2026-11-23

> **升级注意（从 0.11.1 升级）**
>
> - **需执行新迁移 `0033_user_sessions`（登录会话表）**：只建新表、不动存量数据，低峰执行即可，可安全回滚；`MIGRATE=true` 会自动按序执行。老 JWT 无 `sid`，升级后首次请求仍可用（退化为 tv 单因子），下次登录自动带会话标识。
> - 多端接入需在 `FRONTEND_URL` 里登记桌面端 / 移动端的来源（如 `http://localhost:1420`），否则该端 WS 握手与跨源 REST 会被拒；详见 `docs/ops/客户端接入指南.md`。
> - **升级后所有用户需重新登录一次**：安全加固后无 `sid` 的老 JWT 一律拒绝（防止单设备撤销被绕过）。新登录签发的 token 自带 sid，之后无感。
> - **仓库地址**：Gitee 仓库已关闭，项目组所有仓库均已转移至 GitHub。下方历史版本条目里出现的 Gitee 仅作历史背景（记录当时的安装/修复过程），**不再提供下载或更新**；当前唯一仓库与安装 / 更新源为 `https://github.com/modern-day-team/modern-chat-new`。

### 变更

- **图片统一转 WebP（服务端兜底）**：引入纯 Go（wasm2go，无 cgo/无系统依赖）的 `github.com/gen2brain/webp`，在 `SaveStream` 落临时文件后、正式写盘/上传前对 `kind=image|sticker` 统一转 WebP：最长边 1600（与前端压缩一致）、质量 82、保留透明通道；转换前检查像素上限防解压炸弹，GIF 多帧动画跳过，转换失败或反而变大一律保留原图，绝不阻断上传。S3 上传长度按转换后文件重算避免截断。覆盖所有上传来源（Web 前端/移动端/第三方客户端），前端原有的浏览器端压缩保留作为"提前减重"。新增 `TestConvertToWebP` 覆盖回退与跳过分支。
- **音视频流传优化（流式 / 延迟 / 分层 / 按需 / 预加载）**：遵循"减少请求、减小体积、加快响应、稳定渲染"四原则。服务端 `/uploads` 保持 Range/206 流式（标准库 FileServer），文件名随机不可变故缓存升级为 `private, max-age=31536000, immutable` 并补 ETag（mtime+size）支持条件请求，减少 304 往返。前端语音改 `preload="none"` + 首次点击才绑定 src（历史语音零元数据请求），时长按 URL 缓存到 localStorage（最多 200 条）消除气泡宽度跳变，全局暂停选择范围覆盖合并转发里的原生 audio、卸载清理播放权键；视频改 `LazyVideo` 覆盖层，点击才加载并自动播放，仍以 16:9 占位稳住虚拟列表高度；合并转发媒体改 `preload="none"`；图片/表情加载完成淡入（只改 opacity），消除白块闪烁；@ 成员预热改 `requestIdleCallback`，不与首屏媒体争带宽。媒体始终走 URL + HTTP Range，不经 WS（64KB 帧上限下只传 URL）。
- **前端性能优化（图片 / 分包 / 渲染路径 / 长任务）**：官网三个页面改路由级懒加载，`marked` 改动态 import（首屏 JS 244KB 单包 → `index 34KB + vue-vendor 151KB`，解析器 37KB 仅文档页加载），页面 CSS 各自按需引入（首屏 CSS 37.6KB → 22.2KB），取消被抬高的 `chunkSizeWarningLimit`；大 Markdown 解析改 `requestIdleCallback` 让出主线程，避免切换文档时长任务。主 web 的 `MessagePane` 滚动事件改 rAF 节流（合并一帧内多次布局读写）、卸载时取消未执行帧；图标库单独分包避免跨路由重复下载；认证页移除不存在的 `login-bg.jpg` 探测改为复用已配置的自定义背景；背景图 data URL 上限 1.5MB → 600KB（压缩起点 1920px → 1600px），减少 localStorage 同步写入长任务；空态图补 width/height 防 CLS。
- **业务规则归位 service 内核（第一批）**：新增 `service/session.go` 与 `service/invite.go`，会话的「当前设备」标记/单设备撤销原子流程/全量撤销、邀请码的范围校验/有效期/CSPRNG 生成/批量创建全部收进内核；`api/auth/session.go`、`api/admin/invite.go`、`api/user/user.go` 改为依赖消费方定义的窄接口，删除 `store` 直连；会话 handler 的 notifier 从 gin context 旁路取改为显式注入（消除 `_ Notifier` 丢弃参数与类型断言 panic 风险）。新增 `service/session_test.go`；REST 响应形状与状态码不变。
- **跨端视觉风格统一（第一批）**：`docs/frontend/UI设计方案.md` §3.0 补齐跨端统一色板（品牌主色亮 `#0052D9`/暗 `#7CB8FF`、页面底色、容器、浮层、hairline、语义色），作为五端唯一色值真源；官网暗色品牌色由 `#6FA8FF` 对齐为 `#7CB8FF`（含插件市场）；桌面端建立 `src/assets/main.css` 令牌层，App/QrLogin 的硬编码色值/圆角/字号全部改用令牌。官网小部件（28px 图标、聊天气泡尖角）的尺度微调圆角保留，属有意设计。
- **高内聚低耦合治理（第一批）**：CORS 与 WS Origin 的归一化/白名单统一到 `middleware.NormalizeOrigin` / `OriginAllowed`（同一安全边界单一实现，消除两套口径漂移）；前端 store 裸 `fetch('/api/auth/logout')` 收敛到 `core/network/http.ts` 的 `keepalivePost()` 专用出口。存量 handler 直连 store、WS 承担业务规则等历史耦合列为后续分项重构，本批不动以降低风险。
- **安全加固：单设备撤销现在真正生效**：启用登录会话表后，无 `sid` 的存量老 JWT 一律 401（REST / WS / `/uploads` 三处同口径），规避"撤销只改 revoked_at 不改 tv、老 token 在 7 天 TTL 内仍能访问"的越权。同时 `UploadAuth` 补会话撤销校验，被踢设备的浏览器凭 `mc_auth` 也无法继续读附件。**升级影响**：升级后所有旧登录态需重新登录一次（旧 JWT 无 sid）；新签发的 token 均含 sid，无感。
- **头像改存存储层（本地默认，接入对象存储后自动上云）**：此前用户头像是 data URL 直接写进 `users.avatar`（256KB MEDIUMTEXT），列表还要再存一份 64×64 缩略图 data URL。现在 `PATCH /me` 收到 data URL 后由服务端解码并转存到当前 `Storage` 实现——未配对象存储时落 `DATA_DIR/uploads`，配了对象存储就写对应桶 / CDN，数据库只留可访问 URL。已上传的本站 URL 可直接提交（`Owns` 校验，防外链换头像）；旧客户端继续传 data URL 也能用，存量 data URL 照常显示、用户下次换图后自动转为 URL。孤儿清理同时覆盖 `users.avatar_thumb`，换图不再泄漏旧缩略图。顺带修复上一轮 `ByIDNoAvatar` 引入的回归：Auth 恢复加载完整行，避免 2FA 的 `Save(me)` 把头像写成空值（头像改存 URL 后也消除了大字段读放大，无需再省略该列）。**存量影响**：老头像在用户下次换图前仍是 data URL；切换存储后历史头像 URL 不会自动搬迁，与消息附件口径一致。

### 新增

- **桌面端聊天能力接入**（`Modernchat-desktop`）：扫码登录后进入会话列表 → 打开会话看最近 30 条历史 → 发文本消息 → WS `message` 帧实时入列；发送走 `chat` 帧 + `clientMsgId` 幂等替换 optimistic 消息，WS 补 8s pong 超时与指数退避重连（重连自动重拉会话）。第二批接入已读回执（`read` 帧 + REST 兜底、未读红点）、撤回/编辑（`recall`/`edit` 帧 + `message_update` 就地更新）、引用回复（`replyToId` + 引用摘要气泡）、输入状态（2s 节流/3s 过期）、服务端 `error` 帧中文原因提示。图片/语音/转发/@/搜索等按后续分项接入，协议口径以 `web/src/types/proto.ts` 为准。
- **统一登录中心（OAuth Provider）对接就绪**：Hub（`Modernchat-Hub`）已作为项目组 OAuth Provider 落地，本站 SSO 客户端零代码改动即可用——把 `SSO_HUB_URL` 指向 Hub、`SSO_CLIENT_ID/SECRET` 设为 Hub 注册的客户端凭据（secret 仅显示一次），`SSO_SITE_URL`/`SSO_APP_BASE` 按部署填写；五项（`SSO_*` 四项 + `JWT_SECRET`）配齐后登录页出现 SSO 入口，`GET /api/auth/sso/status` 返回 `enabled:true`。详见 `docs/ops/客户端接入指南.md`。
- **扫码登录跨端闭环落地**：桌面端新增二维码登录页（`http://localhost:1420` 开发、`https://tauri.localhost` 生产），2.5s 轮询票据状态并将 confirmed 的 JWT 落本地；移动端新增扫码确认页（`mobile_scanner` 扫描 → 从 `https://<站点>/app/qr/<票据>` 提取票据 → 弹窗确认 → `POST /api/auth/qr/confirm`），入口在设置页。服务端票据本轮未改动（一次性消费与 5 分钟 TTL 沿用既有实现），两端按 `客户端接入指南.md` 的载荷与状态机约定接入。
- **多端接入能力（面向 desktop / mobile / SSO / Hub）**：新增 CORS 中间件（按 `FRONTEND_URL` 白名单精确放行、预检 204）、登录会话管理（`GET /api/me/sessions` 列出各端设备、`DELETE /api/me/sessions/:id` 单设备下线并踢 WS）、客户端标识（`X-Client-Platform` / `X-Client-Type` / `X-Client-Version` 与 WS query 同名参数）与版本协商（`GET /api/client/version` + `MIN_CLIENT_VERSION`，只提示不阻断）。设置页账号卡片新增「登录设备」列表，支持退出指定设备。新增 `docs/ops/客户端接入指南.md` 作为跨端接入总入口。
- **JWT 增加 `sid` 会话标识**：128 位随机值，会话行由 Auth / WS 握手 lazy 落库（7 处签发点无需改动）；只存 sid 不存 token，数据库泄露无法伪造 JWT。单设备撤销即刻生效，老 token 无 sid 时兼容存量登录态。
- **对象存储服务商预设 + 连接自检**：后台「系统设置 → 对象存储」新增「服务商」下拉（AWS S3 / MinIO / 阿里云 OSS / 腾讯云 COS / 华为云 OBS / 百度 BOS / 火山 TOS / 金山 KS3 / UCloud US3 / 自定义），选择后自动带出端点 / 区域模板；`StorageConfig` 新增 `Provider` / `PathStyle`，`minio.Options` 真正设置 `BucketLookup` 与 `Region`——此前一律走默认 DNS 寻址，自建 MinIO / 内网端点会得到 `403 SignatureDoesNotMatch` / DNS 失败。新增 `/api/admin/settings/storage/providers`（预设列表）与 `/api/admin/settings/storage/test`（`HEAD Bucket` 只读自检，不写对象）。老配置无 `provider` 时按 `custom` 处理（path 风格），用 AWS/OSS 且只手填端点的实例升级后请到后台选对应服务商，避免寻址风格变化。七牛 Kodo / 又拍云 USS 自有协议**仍未实现**，超前描述它们的孤儿文档 `docs/backend/storage-providers.md` 已按实际能力重写。
- **邮件多通道（SMTP + HTTP API）**：`config.SMTPConfig` 增加 `Provider`（`smtp` | `api`）与 `APIURL` / `APIKey`，`Mailer` 内部按通道分派（`deliver`），对外方法签名与四个发送场景的失败语义（找回密码静默、验证码显式报错）完全不变。HTTP API 通道用通用 JSON 投递（`POST {apiUrl}`，`{from,to,subject,text}`，`Authorization: Bearer`），不引入厂商 SDK，可填 SendGrid / Resend / Mailgun 等对应端点接入；有 10s 超时与错误状态回显（不含 API Key）。新增环境变量 `MAIL_PROVIDER` / `MAIL_API_URL` / `MAIL_API_KEY`，后台邮件设置页加通道选择与 API 字段，API Key 加密落库、不回显。

---

## [0.11.1] — 2026-11-23

> **升级注意（从 0.11.0 升级）**
>
> - **需执行两个新迁移**：`0031_friend_friend_index`（好友反查索引）与 `0032_user_avatar_thumb`（头像缩略图列）。两者都只改结构、不动数据，低峰执行即可，可安全回滚；`MIGRATE=true` 会自动按序执行。
> - **升级后默认开启自动更新**（`AUTO_UPDATE=true`，仅发行版 + systemd 部署）：每 30 分钟查一次 GitHub Release，发现新 tag 自动升级。不希望自动升级的实例须在 `server/.env` 设 `AUTO_UPDATE=false` 并重启。详见运维手册 §4.2。
> - 头像缩略图由**前端上传时生成**：老头像在用户下次换图前仍以完整图传输；旧客户端换图不带缩略图时会清空旧缩略图（列表回退到主图），不会出现新旧混显。

### 性能

- **列表头像改用 64×64 缩略图（第五轮）**：自定义头像是 data URL（256×256 webp，可达 256KB），会话列表 / 群成员 / 好友列表 / 搜索此前每个用户都回传一次完整主图——200 人群成员列表约 50MB。现在前端上传时从同一个 bitmap 裁出 256px 主图 + 64px 缩略图（webp q0.7，通常 1–4KB），一并 `PATCH /me`；后端新增 `users.avatar_thumb` 列（迁移 **0032**），列表类查询只读缩略图列，`GET /me` / 资料卡仍用完整主图。老数据缩略图为空时前端回退到主图，行为不变；换头像但未带缩略图的旧客户端会清空旧缩略图，避免新旧头像混显。`avatarThumb` 字段出现在 `User` / `UserBrief` / `FriendItem` / `MemberView` 等实体；`PATCH /me` 新增可选 `avatarThumb`（≤16KB，MIME 白名单与主图一致）。**存量影响**：升级需执行迁移 0032（只加列，可空，低峰执行即可，回滚删列）；老头像在用户下次换图前仍走完整图传输。
- **热路径读放大与广播受众扫描修复（第四轮）**：① REST Auth 中间件此前每个请求都 `ByID()` 拉完整用户行——自定义头像的 `avatar` 是 256KB MEDIUMTEXT，100 RPS 即约 25MB/s 的无效 DB 读流量；现在改走新增的 `ByIDNoAvatar()`（只省略 avatar、保留 password_hash 与 2FA 列，避免 `Save(me)` 把哈希写空、2FA 密码校验恒失败），`GET /me` 与 `UpdateMe` 这两个确实需要头像的端点再按 ID 取完整行。② presence / user_change 上下线广播的受众计算（`relatedUsers`）此前每次连接建立/断开都要查「用户全部会话的全部成员 ∪ 好友」，100 个 200 人群 ≈ 2 万行 + 去重 + 逐个 shard 锁在线检查，重连风暴时成倍放大；现在加 20 秒 TTL 缓存，好友接受/删除经 `InvalidateRelated` 即时失效双方、会话成员增减经 `InvalidateMembers` 连带失效受影响成员，短 TTL 只兜未接线的直改库路径。缓存与 `membersCache` 共用每 5 分钟的定时清扫。**存量影响**：无行为变化、无迁移；好友/群成员变更后受众缓存即时失效，未接线的直改库操作最长 20 秒才反映到在线状态广播。
- **热路径查询与渲染开销削减（第三轮）**。**服务端**：① `friends (friend_id, status)` 新增复合索引（迁移 **0031**）——`FriendIDs()` / `PendingToUser()` 按 `friend_id` 反查，但原唯一索引以 `user_id` 为最左前缀无法命中，每次 WS 上下线（presence 广播）都会全表扫描；10 万用户 × 10 好友的关系表上，一次重连风暴可产生上亿行扫描，现在变索引查找；② `handleChat` / `handleEdit` 的重复成员查询合并——此前先 `requireMember()` 查一次 `MemberOf`，紧接着为禁言 / 角色判定再查一次，现在 `memberForFrame()` 一次取足；`handleEdit` 改用 `ByIDMeta()`（`ByIDMeta` 补 `msg_type` 列）不再拉取最多 5000 字的正文；③ `membersCache` 加定时淘汰——TTL 30s 原本只判定"过期重查"却永不删除条目，`Hub.Run()` 每 5 分钟清扫一次过期项，避免长运行站点成员 ID 切片无限累积。**前端**：① 撤回 deadline watcher 改用 `Date.now()`，消除到期回调触发自身反复重排定时器；② 日期分隔的 `toDateString()`（ICU 本地化）按 `createdAt` 缓存，2000 条历史不再每条消息重算 2000 次；③ 会话列表排序把 `localeCompare` 换成 ISO8601 字符串直接比较（字典序即时间序），去掉每次消息到达时的上万次 ICU 调用；④ `DynamicScrollerItem` 改为传插槽的 `active`，视口外条目不再强制激活尺寸观测。**存量影响**：无行为变化，升级需执行迁移 0031（只建索引，低峰执行即可，可安全回滚）。
- **自动更新（发现新 Release tag 自动升级）**：发行版 + `install.sh` 的 systemd 部署下默认开启（`AUTO_UPDATE=true`），服务启动后每 `AUTO_UPDATE_INTERVAL` 分钟（默认 30、下限 5）查一次 GitHub Release，发现新 tag 自动触发升级——与后台「一键更新」走**同一条**链路（下载 → sha256 校验 → 解压路径校验 → 原子替换 → 优雅重启），不新开更新路径。每次自动触发写一条 `auto_update` 审计（`admin_id=0`、`ip=system`），后台「在线更新」页签展示开启状态、上次 / 下次检查时间、远端版本与最近结果。**边界**：源码 / Docker / 裸机不自动更新（tag 在源码模式无语义、自动编译风险高、无 systemd 无法自重启）；`WEB_UPDATE=false` 时一并关闭；只能在服务器 `.env` 配置开关（界面刻意不提供，避免管理员账号泄露后连开关一起被改）。启动后先等一个完整间隔才首查（给健康检查留启动时间），检查失败不阻塞下一轮，手动更新进行中则跳过本轮不排队。`/api/admin/update/status` 新增 `auto` 对象承载运行态。**存量影响**：已部署实例升级后即默认开启自动更新；不希望自动升级的实例须在 `.env` 设 `AUTO_UPDATE=false` 并重启。GitHub 匿名 API 限额 60 次/小时/IP，多实例同 IP 建议配 `GITHUB_TOKEN` 或把间隔调到 ≥30 分钟。

---

## [0.11.0] — 2026-11-23

> **升级注意（从 0.10.3 升级）**
>
> - 安装 / 更新源已切为**仅 GitHub**：旧版 Gitee 安装的实例若 `.env` 里 `RELEASE_API_URL` / `RELEASE_DL_URL` 仍指向 Gitee，在线更新会失败，需手动改成 GitHub 地址（见下方「变更」条目）。
> - 两步验证 2FA 默认关闭，开启后登录流程多一步第二因子；请先在设置页绑定验证器 / 邮箱并**下载恢复码**，再开启。
> - 合并转发现在发出 `chatcard` 消息（帧字段与表结构不变）；老版本客户端收到会当作未知类型显示占位，建议前后端一起升级。
> - 图片不再派生 `_t.jpg` 缩略图，历史缩略图会随孤儿清理回收（24 小时保护期）；无需单独的迁移脚本。

### 变更

- **性能深水区:成员缓存 / 日志异步化 / 消息行组件化 / 索引化 / 反馈组件自研**。**服务端**:① 新增会话成员列表 30s TTL 缓存（`ws/membercache.go`），typing/read/recall/edit/reaction/消息 fan-out 六处热路径切换；邀请/踢出/退群/公告补员四个成员变更入口经新增的 `Notifier.InvalidateMembers` 即时失效，短 TTL 只兜未接线的路径——打字帧热态 0 查库（此前每帧 2 次，100 人同时打字 ≈ 4000 查询/秒）；② 文件日志异步化（4096 行缓冲、满则丢弃计数），slog 调用点只剩 stdout 同步写 + 内存投递，慢磁盘不再反压请求路径，停机排空缓冲。writePump「合并写」经评估否决：多帧 JSON 协议下一个 NextWriter 闭包=一条 WS 消息，合并破坏帧边界，且 fan-out 已 marshal-once。**前端**:① 会话/消息双索引（`convIdx` / `msgIdx` / `msgByClient` / `maxIdByConv` 增量游标）：去重、回显替换、已读游标、撤回/表情/送达定位从逐帧多次 O(n) 线性扫降为 O(1)，索引在全部写入口同步维护，trim/回显替换清理孤儿条目；② 消息行抽为 `MessageRow.vue`：props 只传消息引用与少量标量，宿主状态（高亮/多选/菜单/表情选择器）变化只重渲受影响的行，不再整面板重建可见气泡；成员昵称缓存/已读回执经 provide/inject 的稳定函数读取，插件渲染管线抽到 `pluginRenders.ts` 模块单例；③ 自研 `MessagePlugin` / `DialogPlugin`（`components/ui/feedback.ts` + `UiMessageHost` / `UiDialogHost`）替换 22 个文件里的 TDesign 弹窗与提示，API 形状对齐（destroy/hide/onConfirm/onCancel/onClose、对象按钮、duration），存量调用点只换导入路径。**诚实数据**：本轮 TDesign 反馈组件替换的体积收益仅 ≈3KB gzip——实测「announcement 共享块」143KB 的主体是声明式 UI 的 TButton/TInput/TSelect/TPopup/TTag 与应用共享代码，Dialog/Message 被 tree-shake 后占比很小；替换的价值在依赖方向（TDesign 收敛到后台表格/认证表单/声明式组件）与交互一致性。**存量影响**：确认弹窗改为串行排队（原本叠层，存量调用点无叠层用法）；日志缓冲满时丢弃并计数；其余无行为变化。

- **性能：WS 与列表热路径优化（服务端查库削减 + 前端渲染热点消除）**：基于一轮前后端性能审计的修复，均为低风险改动。**服务端**：① 鉴权读放大——`/uploads` 媒体鉴权与 WS 连接状态复核改用最小列查询（新增 `ByIDBasic`，不含 avatar 的 256KB MEDIUMTEXT 与密码哈希；此前一页图片消息 = N 次媒体请求 = N 次全行拉取。Auth 保持全行：GET /me 与 UpdateMe 依赖完整资料，半缺字段的结构体再保存会把缺列写回零值）；② WS 上行热路径——发消息不再重复查 2-3 次 `MemberOf`（成员行一次取足，禁言判定与全员禁言角色复用），`read` / `delivered` / `reaction` / `recall` 的归属校验改 `ByIDMeta`（不拉 TEXT 正文，这几个是逐消息逐读者的最高频路径）；③ 离线推送订阅改单条 `IN` 查询批量取（此前每离线用户一个 goroutine + 一次单查，大群一条消息 ≈ N 次 RTT；goroutine 只为真正有订阅的用户创建）；④ `/api/metrics` 的用户/消息总量 COUNT 加 60s TTL 缓存（此前每次抓取都全表 COUNT，千万级消息时秒级扫描并挤占 buffer pool）；⑤ 插件列表接口不再拉 `code_text`（≤1MB MEDIUMTEXT，`json:"-"` 会丢弃，前端拉源码走单独端点）；⑥ gzip 排除 `/uploads`（JPEG/视频/音频已是压缩格式，再压白耗 CPU）。**前端**：① `read` 已读上报帧 300ms trailing 去抖（贴底读活跃群时上行帧数 ≈ 消息数，现在合并到最新位置；本地红点清除仍立即生效）；② `message_admin_deleted` 帧不再全量重拉会话列表，本地增量修正预览/未读，仅「被删的是最后一条且本地无该会话消息缓存」时才补拉；③ 撤回提示调度 watcher 去掉中间数组分配；插件消息渲染 `ensureRendered` 改增量扫描（append-only 时只扫新增段）；④ 插件面板组件按面板引用缓存深拷贝副本（此前宿主每次重渲都 `JSON.parse(JSON.stringify)` 整个面板并整体重建声明式节点）；⑤ 草稿写入 300ms 去抖（此前每个按键都写响应式 drafts、会话列表整表重渲；切换会话时组件卸载前落定未决草稿，不丢字）；⑥ WS 回到前台时清掉未决 pong 超时并补一帧 ping（修复后台标签页定时器节流导致的心跳误判反复重连）。**存量影响**：已读回执与草稿红点指示最多延迟 300ms；metrics 总量 gauge 精度降为分钟级；其余无行为变化。

- **插件内核信任链补强（升级重确认 / 安装审计 / 事件权限表收口）**：三条同属「内核做通用底座」的信任闭环。① **升级权限重确认**：同名升级覆盖时服务端比较新旧 `permissions` 与 `allowedHosts` 集合，有变化返回 `X-Plugin-Perms-Changed: true`；前端对已启用插件强制重新确认——确认后重载新代码，取消 / ESC / 遮罩关闭一律视为拒绝并**立即停用**插件（旧授权不再默认延续到新代码，新代码不会在未确认状态下自动运行）。② **安装 / 升级审计落库**：写入审计表（`plugin_install` / `plugin_update`，含版本变化、权限与域名清单、来源与 IP），后台审计页可见「谁在什么时候装了什么」——此前只有 slog 日志，审计表查不到。③ **事件权限表收口**：`api.on` 在沙箱内是本地注册、不走 RPC，宿主侧 `API_PERMISSION.on` 与 `executeCall` 的 `case 'on'` 属死代码，删除；`EVENT_PERMISSION` 补全 `ui:action`→`ui:panel`、`message:action`→`ui:actions` 两条（固化既有定向投递语义），`conv:open` 刻意不设门槛（payload 只有会话 id，设门槛反而逼插件申请更宽权限）。纯面板插件（只有 `ui:panel`）收自己的面板动作无需 `message:read`——行为与既有代码一致，本次是把权限表与文档对齐到真实语义。**存量影响**：升级已启用插件且权限有变化时会多一步确认，拒绝升级的插件被停用（重新启用即运行新版）；审计页新增两类动作记录；文档同步修正「确认后才装」的实际时序（装后默认停用、确认后启用）与 `api.on` 的门槛描述。

- **安装 / 更新源改为仅 GitHub**：Gitee 仓库已弃用，`scripts/install.sh` 移除 Gitee Release 源（`RELEASE_SOURCE` / `RELEASE_REPO_GITEE` 环境变量不再生效），GitHub 仓库默认 `modern-day-team/modern-chat-new`（可用 `RELEASE_REPO_GITHUB` 覆盖）；打包 / 更新脚本、后台在线更新与文档同步只认 GitHub。**存量影响**：已安装实例一般无需改动——`server/.env` 记录的是完整的 `RELEASE_API_URL` / `RELEASE_DL_URL`；但从旧版 Gitee 源安装的实例，这两个地址仍指向 Gitee，在线更新会失败，需手动改成 GitHub 地址（`https://api.github.com/repos/modern-day-team/modern-chat-new/releases/latest` 与 `https://github.com/modern-day-team/modern-chat-new/releases/download`）后重启服务。

- **图片改为「每张只存一份」**：移除服务端 `_t.jpg` 缩略图生成（`service/thumbnail.go` 整体删除，本地与对象存储两条上传路径都不再派生）。原因是收益与代价不成比例——前端上传前已把图压到最大边 1600 / webp q0.82，实测一张 76 KB 的图派生出的缩略图仍有 50 KB，只省 26 KB 却要多存一个对象、多一次写入，后台存储清单里还会显示成「一张图变成两个文件」。现在气泡、灯箱、保存、下载全部使用同一份主图，行为更直观、排查更简单。**存量影响**：历史 `_t.jpg` 不再被任何消息引用，会随「清理孤儿附件」按普通孤儿回收（受 24 小时保护期约束），不需要单独写迁移脚本；旧前端若仍按约定派生缩略图地址，会因为改用了主图而自然失效——两侧已同步修改，无兼容窗口。

- **迁移口径改为「只迁本人数据」**：旧站迁移不再为私聊对端、好友、群成员、群主补建占位账号（早期实现一次迁移能凭空多出几百个空用户，后台用户列表直接被撑爆）。现在一次迁移只落一个人——他自己的账号、他自己发的消息、他加入的群：好友只保留对方已迁移的关系；群照建但只加入已迁移的成员，群主未迁移时群主暂落在迁移用户身上；私聊只保留对端已迁移的会话，群聊按发送者映射落库、发送者未迁移的消息跳过；进度按「扫描过的行数」推进，跳过的消息不会让百分比卡住。**可见后果**：对端还没迁移时，双方私聊记录在新站暂时看不到，等对方自己迁移时会连同两个方向的消息一起带过来。

### 修复

- **插件顶层变量会顶掉宿主注入的 SDK**：插件引导器与插件代码原本在同一作用域执行，插件顶层写 `var api = null` 之类的声明会把宿主注入的 `api` 覆盖成 null，`__mcActivate` 收到 null 直接抛错、插件永不启动。现把插件代码放进独立函数作用域（不能用 `new Function`：沙箱 CSP 未开 `unsafe-eval`），注入对象改名 `sdk`，同时兼容顶层 `function __mcActivate` 与挂到 `window` 两种入口写法。
- **描述式 UI 强制要求 props 导致纯结构面板被判非法**：`list` / `divider` 这类节点业务上不需要 props，旧校验直接丢弃整个面板；现允许 props 缺省。
- **安全：清除文档中的明文凭据（含历史重写）**：会话归档 `CHANGES-summary-2026-11-08.md` 与运维笔记 `deploy-notes.md`、`docs/architecture/content-audit.md` 里带着数据库明文密码、服务器 IP、SSH 端口与七牛审核回调 token。现已全部换成占位符，并重写受影响的历史提交。**这些凭据曾经进过仓库，必须按已泄露处理**：更换 `modernchat_nc` 的数据库密码、确认 SSH 已禁用 root 密码登录、更换 `JWT_SECRET`（会连带使审核回调 token 失效，需到站长后台重新取一次并更新七牛回调地址）。
- **旧站迁移跳转地址写死了生产域名**：`service/migrate.go` 里 `migrateLoginURL` 硬编码 `https://newchat.modern-chat.top/app/login`，换域名或本地联调会把用户导向线上站点。改为由 `FRONTEND_URL` 派生：配置已带 `/app` 时只拼 `/login`，未配置时退化为相对路径 `/app/login`。
- **`/api/migrate/*` 四个端点没有限流**：它们不带 JWT、只校验 `X-Migrate-Secret`，此前对公网可无限次尝试。新增按 IP 限流（120/min、burst 20），同时兜住旧站 PHP 的重试风暴。
- **从根路径迁到 `/app/` 后旧 Service Worker 继续接管官网**：旧 SW 的 scope 是 `/`，而根路径 `/sw.js` 已不存在，浏览器拿不到脚本更新，于是它一直拦截 `/` 与 `/app/`（断网时会把缓存的旧聊天首页当成官网返回）。现在前端启动时主动注销所有 scope 不在当前 base 下的注册。
- **401 跳登录的 `redirect` 会盲切路径前缀**：`client.ts` 里 `p.slice(root.length)` 在路径不含 `/app/` 时（如 `/`、`/app`）会白切 4 个字符，只是被 `|| '/'` 兜住。改为非 base 路径一律按根路径处理。
- **下拉列表一滚动就整块消失**：`UiPopup` 用 `window.addEventListener('scroll', close, { capture: true })` 监听视口滚动来关闭浮层，而 `UiSelect` 的选项列表本身就是 `overflow-auto` 的可滚动容器——scroll 不冒泡但捕获阶段会被 window 拿到，于是选项一滑动浮层就被关掉。修复：滚动处理先判断 `event.target` 是否落在浮层面板或锚点内，是则忽略，只有真正的视口滚动才关闭。
- **后台「设为站长」应为「设为管理员」**：用户列表行内操作与确认弹窗把 `role=admin` 写成了「站长」，与真正的站长（`role=owner`）混淆。中文文案统一改为「设为管理员 / 取消管理员 / 管理员权限 / 管理员」，英文 `roleAdmin` 由 `Owner` 改为 `Admin`；`roleOwner` 的「站长」不动。
- **下拉选择点了没反应（`UiSelect`）**：`UiPopup` 的锚点 `span` 自己绑了 `@click="toggle"`（给不传 `visible` 的非受控浮层用），`UiSelect` 的触发按钮又绑了一次 `toggle`——事件冒泡后 `open` 被连翻两次，面板刚打开就被关掉。后台「对象存储 → 服务商」这类下拉因此完全选不了。修复：触发按钮改为 `@click.stop="toggle"`，只让按钮自己控制开合（`UiPopup` 的非受控行为保持不变）。
- **官网文档页正文空白**：官网是 history 路由 + `base: './'`，文档正文用 `fetch('content/docs/*.md')` 相对地址取。`pushState` 到 `/docs/xxx.md` 后，相对地址会被解析成 `/docs/content/docs/xxx.md`，一律 404，于是除标题外整页空白（深链接刷新同样空白）。修复：官网 `base` 改为 `'/'`（站点部署在域名根），`fetch` 随之变成绝对路径。
- **旧站登录后不弹迁移向导**：`migration_guard.php` 原先用 `users.is_admin` 判断管理员，而旧库该字段有大量误标（573 个普通用户里 4 个是 `1`），这些用户被误判成管理员而直接跳过向导；同时 `MC_SKIP_ADMIN` 默认 `true` 让真正的管理员也看不到向导，容易误以为「迁移没生效」。修复：管理员判定改用 `users.role = 'admin'`（结果缓存在 `$_SESSION['mc_is_admin']`），`MC_SKIP_ADMIN` 默认改为 `false`，管理员同样进入向导，但在向导页底部多一个「暂不迁移，先回旧站」入口，点一下放行 `MC_POSTPONE_SECONDS`（默认 3600 秒）后再回旧站界面，到期自动恢复提示——既不影响维护，也不会让任何人漏掉迁移。
- **插件面板里的输入框打不进字**：描述式 UI 的 `input` 由插件下发 `value`，而插件在用户打字时**故意不重绘**（避免打断输入），宿主持有的描述里 `value` 始终是初始值；渲染器又把它当受控值绑给 `TInput`，于是每次按键都被回写成初始值。修复：渲染器新增 `DeclarativeInput`，自己持有本地值并维护焦点状态，打字只更新本地值，只有插件下发新值且输入框没有焦点时才同步。
- **在线音乐一直停在「正在下载音频…」**：`engine.playOnline` 用 `await res.arrayBuffer()` 把整首歌下载完才解码播放，而音源快慢差别极大（实测酷我首字节 5.4 秒、微信/网易直接 502、QQ 0.26 秒），上游还会按 IP 限流返回 429——没有超时就会永远停在缓冲状态。修复三处：①`playOnline` 加 45 秒 `AbortController` 超时，超时明确提示「音源下载超时，请换一首或换个平台试试」；②服务端中转 `MusicStreamHandler.Stream` 对上游失败/429/5xx 重试一次（300ms 退避），并对 429 单独给出「音源正忙（被上游限流）」的提示；③中转响应加 `X-Accel-Buffering: no`，让 nginx 不做代理缓冲，实测首字节从数秒降到 0.04 秒。

### 新增

- **合并转发升级为聊天记录卡片**：此前多选转发只是把正文拼成一条「【合并转发】」文本（媒体变占位文案），现在发出的是独立的 `chatcard` 消息：`content` 存精简快照 JSON（`{v:1,title,items:[{n,t,m,c}]}`，昵称/时间/类型/正文摘要，最多 20 条），气泡显示固定高度摘要卡，点击在抽屉里看完整快照——文本保留截断后的正文，图片/语音/视频/表情保留站内 URL 可直接查看播放。快照是独立消息，原消息后续撤回/删除不影响（与单条转发一致）。**后端**：敏感词对新类型按 JSON 字段逐个校验（普通 text 分支只查整串会漏）、快照内媒体 URL 同样校验 `Storage.Owns()`（防外链打点）、消息搜索排除 `chatcard`（避免 JSON 键名污染 ngram 全文索引）、Web Push 与会话预览给 `[聊天记录]` 占位；卡片用独立 12000 字符 / 60000 字节上限（不受普通文本 1000 上限约束，仍受 WS 64KB 帧限制）。**前端**：快照总预算 11000 字符 / 48KB，超限逐档把每条摘要收到 40 字，仍不行则提示减少选中；卡片不走插件渲染管线，引用块显示 `[聊天记录]`。**存量影响**：升级后新发的合并转发是卡片，历史「【合并转发】」文本消息仍按原样显示；`msgType` 新增内置值 `chatcard`，帧字段与数据库结构均不变。
- **两步验证 2FA（默认关闭，可开可关）**：账号级第二因子，从零实现（生产树同名功能只有孤儿 i18n 文案，代码未进仓库）。**两种方式**：验证器应用（TOTP，RFC 6238 SHA-1/6 位/30s，自实现约 60 行零依赖，RFC 测试向量回归）与邮箱验证码（复用 email_codes，purpose=twofa）。**流程**：设置页开启——TOTP 生成密钥 + otpauth 二维码（前端 qrcode 库本地渲染）+ 手动录入密钥，或向绑定邮箱发码；校验通过后**生成 8 个一次性恢复码**（sha256 落库，明文仅展示一次，可下载）。**登录**：密码正确后若已开启则不发 JWT，改发 5 分钟票据（每票据最多试 5 次），`POST /auth/2fa/verify` 校验第二因子（6 位码按方式校验 / 8 位十六进制走恢复码，单次核销）通过才登录。**关闭**需密码再认证（恢复码丢失也不会锁死）。数据：users 三列（secret/method/enabled，均不进对外 JSON）+ twofa_recovery_codes 表（迁移 0027）。前端：登录页第二因子表单（方式提示/邮箱发码倒计时/恢复码切换）、设置页两步验证卡片（状态/开启向导/恢复码下载/密码关闭），i18n 双语全量。API 文档与需求规格同步。
- **扫码登录（桌面 ↔ 手机端）**：桌面登录页新增「扫码登录」——生成指向 `/app/qr/<token>` 的二维码，手机端已登录的浏览器 / PWA 扫码后打开确认页一键授权，桌面 2.5s 轮询拿到登录态自动进入聊天。后端新增 `POST /api/auth/qr/start`（免鉴权生成 5 分钟会话）、`POST /api/auth/qr/status`（免鉴权轮询，专用限流 60/min，POST 传 body 防票据进访问日志）、`POST /api/auth/qr/confirm`（**需手机端 JWT**，走 authed 组）；安全设计：token 256 位随机、TTL 5 分钟、登录态一次性消费（首个成功轮询取走，重试拿 expired）、确认人被封禁则作废、会话态存进程内（重启自然作废）。前端：登录页扫码模式（qrcode 库本地渲染二维码、轮询、过期刷新），新增确认页 `QrConfirmView`（未登录时引导先登录再回来）；另加移动端触觉反馈——后台消息通知带 120ms 振动（桌面端无 Vibration API 静默跳过）。接口契约与 API 文档已同步。
- **插件内核补充与加固（SDK v1 / select / 安全面收口）+ 内核单元测试**：按「内核做厚底座」方向补全。**补充**：①`api.users.search(kw)`（站内用户目录搜索，`conv:read` 权限，结果绝不含 email）；②`api.removeSidePanel()`（插件可收起自己的面板，配合 addSidePanel 更新语义）；③`api.version` 宿主 API 级别（插件特性检测，新增能力时递增）；④声明式 UI 新增 `select` 组件（options JSON 数组 ≤50 项，与 input 同款 action 回传）。**加固**：沙箱 → 宿主的 postMessage 目标 origin 从 `*` 收紧为宿主真实 origin（自导航后旧文档不再送达）；iframe 带 `referrerpolicy="no-referrer"`；`api.request` 响应体上限 2MB（流式读取超限中止，防宿主 OOM）；消息右键菜单每插件上限 10 个；`storage` 每插件总量 256KB（原只有单值 64KB）。**测试**：引入 vitest，为内核纯函数建立回归测试（18 例）——声明式 UI 校验的安全拒绝路径（白名单外组件 / javascript: 链接 / props 注入过滤 / 深度截断）、CSP 收敛（allowedHosts 过滤 / 未声明全禁）、`</script>` 转义逃逸、postMessage origin 注入，以及「SDK 每个 call 都已登记权限」的不变量测试；CI 前端 job 增加 `npm test` 步骤。`plugins/modernchat-sdk.d.ts` 与 `docs/plugins/插件开发.md` 同步更新。**存量影响**：已发布插件的 `registerMessageAction` 超 10 个时新增注册会被拒（此前无上限）；`storage` 超 256KB 的写入被拒；其余能力纯增量。
- **API 文档（对接者手册）**：新增 `docs/backend/API文档.md`（官网文档站同步收录，中英双语）——面向对接者的全量接口手册：通用约定（camelCase、错误形状、鉴权、限流表、免鉴权清单）、认证/用户好友/会话消息/文件上传/插件/管理后台/公开端点按域分组速查表、WebSocket 上下行帧全量清单（上行 8 种 / 下行 13 种）与生命周期语义、错误码汇总、实体形状速查。与「后端需求规格」分工：规格管契约与验收口径，API 文档管对接速查；两者均以 `web/src/types/proto.ts` 为唯一字段口径。
- **CI 工作流**：新增 `.github/workflows/ci.yml`——推送 main / PR 自动跑：版本一致性（check-version）、后端 gofmt / vet / test（集成测试无 MySQL 自动跳过）、前端 vue-tsc / oxlint / eslint（只检查不改写）/ 设计令牌审计 / 构建（含预压缩）、官网 type-check 与构建；同分支连推自动取消过期运行。与 `release.yml` 分工：CI 管「每次提交都绿」，release 管发版产物。
- **前端分层结构落地（core/network 统一网络层 + features 模块骨架 + 令牌审计闸门）**：按「网络层统一出口、业务模块互不侵入、设计令牌集中」三层结构调整前端。①网络层收敛到 `web/src/core/network/`：`http.ts`（REST 传输）、`endpoints.ts`（typed 用例清单，原 `api/` 全量迁入）、`ws.ts`（**新增 WsChannel 传输内核**——连接/心跳/指数退避重连/握手失败统计从 `stores/ws.ts` 中抽离为纯传输类，不含业务依赖）；`stores/ws.ts` 瘦身为 WS 业务状态机（在线集合、断线横幅、帧分发、kicked 下线、会话探测），通过回调驱动通道，依赖方向恒为业务 → core。全部 20+ 处导入同步迁移，行为不变（pong 心跳应答不进业务层等语义原样保留）。②新增 `features/{chat,contacts,settings}/` 模块骨架，各含 README（归属清单 + 边界规则 + 已知耦合）；模块间只允许经共享层调用对方能力，新文件直接落 features/，存量按清单逐步迁入。③新增 `web/scripts/audit-tokens.mjs` 设计令牌审计（扫描 style 块硬编码颜色，豁免 `var(--token, fallback)` 与 JS 域数据色）：真实基线 32 处——AuthScene 装饰场景画与暗色遮罩属设计意图，其余（如 AvatarBadge `#e4efff`）随视觉重构逐个映射令牌；`docs/frontend/前端技术方案.md` 新增 §2.1 分层与模块边界。
- **插件沙箱媒体能力（内核通用能力，无业务语义）**：产品内核保持模块化——音乐播放这类功能交给插件生态，内核只提供通用底座。此前插件沙箱 CSP `default-src 'none'` 且没有 `media-src`，插件里 `<audio>`/`<video>` 完全发不出声，「音乐插件」无从做起。现在：① CSP 按 `allowedHosts` 派生 `media-src`（与 `connect-src` 同一信任边界，`blob:` 一并放行以支持先缓冲再播），② 沙箱 iframe 挂载时带 `allow="autoplay"` 委托（播放按钮在宿主声明的面板里，用户手势在宿主文档，跨文档不委托会被浏览器当自动播放拦掉）。能力边界：沙箱无 same-origin，读不到跨域媒体字节，不可缓存/精确 seek，只能顺序播放——需要高级能力时插件用 `api.request` 自行实现。内核不包含任何音乐业务 API；播放器类插件（曲库/搜索/播放列表/歌词）全部由插件自己实现，见 `docs/plugins/插件开发.md` §3.1。**存量影响**：仅放宽 CSP 的媒体维度，`allowedHosts` 未声明的插件依旧发不出任何请求与媒体，无新增权限项。
- **统一登录（聚合登录中心 SSO）**：新增 `api/auth/sso.go`——登录态由聚合登录中心签发，本站只做一次性票据中转：`GET /api/auth/sso/start` 302 到中心授权页（state = HMAC 签名 + 一次性 nonce + Cookie 双绑定，防登录 CSRF；redirect 只允许站内相对路径，防开放重定向）→ `GET /api/auth/sso/callback` code 换令牌、取资料、按用户名（要求邮箱一致，防顶替）/邮箱关联本地账号（没有则建号，密码为随机值）→ 一次性票据（5 分钟）302 回 `/sso/callback` → `POST /api/auth/sso/exchange` 换本站 JWT。票据一次性且不出现在长期令牌链路。配置 `SSO_SITE_URL` / `SSO_APP_BASE` / `SSO_HUB_URL` / `SSO_CLIENT_ID` / `SSO_CLIENT_SECRET`，全部配置才启用，未启用时 `/api/auth/sso/*` 一律 404。前端：登录页「统一登录」入口（按 `/api/auth/sso/status` 显隐）与回跳页 `SsoCallbackView`。
- **在线更新开箱即用（默认官方 GitHub 源）+ 自动发版流水线**：后台图形化更新不再依赖 `RELEASE_API_URL` / `RELEASE_DL_URL`——两者都未配置时按 `RELEASE_REPO_GITHUB`（可指向 fork / 镜像仓库）或默认官方仓库 `modern-day-team/modern-chat-new` 派生 GitHub Release 地址兜底，裸二进制 systemd 部署无需先跑 install.sh 也能在线更新（git clone 部署仍保留源码编译模式）；新增 `GITHUB_TOKEN`（可选）把 GitHub API 限额从匿名 60 次/小时提升到 5000 次/小时并支持私有仓库检查，令牌只随 GitHub 官方域请求发送、不落日志（后端与 install.sh / update.sh 脚本同规则）；「检查更新」响应新增 `remoteNotes`（Release 说明，纯文本展示、服务端截断 8 KB）与 `repo`（托管仓库）字段，更新面板同步展示更新源与说明。新增 `.github/workflows/release.yml`：推送 `v*` tag 自动校验版本一致性 → 运行 `scripts/package-release.sh` 打包双架构附件 → 发布 GitHub Release（`check-version.sh` 不过会拦截发版；手动打包上传流程保留）。**存量影响**：无——`.env` 已显式配置的实例行为不变；`scripts/update.sh --check` 等脚本在 `.env` 缺显式地址时改为自动派生更新源，不再报错退出。
- **官网与聊天室同域部署（`/` + `/app/`）**：官网（`website/`）占站点根，聊天前端（`web/`）挂到 `/app/` 子路径。为此 `vite.config.ts` 改为 `base: '/app/'`，Service Worker 注册、`manifest.webmanifest` 的 `scope`/`start_url`/`icons`、登录跳转（`redirectToLogin`）、默认头像与登录背景图、favicon 全部改为按 `import.meta.env.BASE_URL` 推导，避免「开发时正常、上线后资源 404」；`public/sw.js` 的缓存根改为从 `self.location` 推导，并跳过 `/api`、`/ws`、`/uploads`、`/_dl`。后端与静态资源路径不变（`/api`、`/ws`、`/uploads`、`/_dl` 仍在根），官网导航新增「进入聊天室」按钮（`links.ts` 的 `CHAT_APP = '/app/'`）。nginx 需为 `/app/` 加 SPA 回退（`try_files $uri $uri/ /app/index.html`）并对 `index.html`、`sw.js` 禁缓存。**升级影响**：单独部署到根路径的旧部署方式需同步调整 nginx，否则刷新 `/app/xxx` 会 404。
- **旧站迁移向导（旧站 → 新版一次性迁移）**：旧站（PHP）在 `chat.php` / `mobilechat.php` 登录校验之后插入 `migration_guard.php`——非管理员用户登录后不再进入旧聊天界面，而是进入四步向导：①确认头像/昵称/邮箱；②核对将要迁移的私聊与群聊消息（默认全选，可取消，不含已上传文件）；③带百分比进度条逐批迁移；④完成后跳转 `https://newchat.modern-chat.top/app/login?token=..&key=..&migrated=1` 自动登录，并提示「部分用户没有注册，可能无法向对应用户发送消息」。旧密码（bcrypt `$2y$`）原样复用，用户仍用原密码登录新站；文件类消息转为「【文件未迁移】原名」文本。管理员（`users.role='admin'`）同样走向导，可在向导页点「暂不迁移，先回旧站」放行一段时间（`MC_POSTPONE_SECONDS`，默认 1 小时）以便维护；`MC_SKIP_ADMIN` 仍保留为运维开关，默认 `false`。新增文件：`migrate.php`、`migrate_api.php`、`migrate_config.php`、`migration_guard.php`；新站侧新增 `POST /api/migrate/{preview,start,tick,complete,complete-existing}`（`X-Migrate-Secret` 头校验）与公开的 `POST /api/auth/migrate-login`（一次性票据，10 分钟有效），迁移表由**迁移 0029** 建立。
- **迁移后自动加入「公共聊天室」**：迁移完成阶段会调用 `EnsureDefaultGroup` 并把迁移用户加进默认群（等价于注册时的自动入群），同时生成他的 `user_conversations` 行，落地即可在会话列表里看到公共聊天室，不用等有人说话。
- **发送守卫（未迁移 / 不存在的会话）**：WebSocket `handleChat` 在落库前拦截两类消息——会话不存在（群已解散或只剩历史引用）返回「会话不存在，无法发送消息」；单聊对端在新站没有账号（旧站没迁移过来）返回「对方还没有注册或迁移到新版聊天室，暂时无法发送消息」。避免消息写进没人接收的会话。
- **后台「群聊管理」**：管理员后台新增页签，可查看系统内全部群聊（名称、群主、成员数、消息数、创建时间），搜索与分页；进入详情可看成员列表与历史消息（按 `before` 游标翻页、关键词搜索；已撤回/已管理删除的消息置灰）。接口：`GET /api/admin/groups`、`/api/admin/groups/:id`、`/api/admin/groups/:id/messages`，只读，仅统计 `type=2` 群聊。
- **群聊管理新增封禁 / 解封 / 解散 / 踢出成员**：只读列表之外补上四个写操作——`POST /api/admin/groups/:id/ban`（可带 `reason`，封禁后群内**所有人含群主**都不能发消息，WebSocket 直接回提示）、`DELETE /api/admin/groups/:id/ban`（解封）、`DELETE /api/admin/groups/:id`（解散：事务级联硬删消息与消息从表，按 500 条分批清 reactions/favorites/deletions/reports）、`DELETE /api/admin/groups/:id/members/:userId`（踢出：同时删成员行与收件箱行，踢掉群主时 `owner_id` 置 NULL）。四个动作都写审计（`ban_group` / `unban_group` / `dissolve_group` / `kick_group_member`）、都只接受 `type=2` 群聊（单聊 404）、参数非法先拒绝不查库；前台列表行与详情抽屉都有入口 + 二次确认。**升级需执行迁移 0030**（`conversations` 加 `banned_at` / `banned_by` / `ban_reason` 三列）。三条保护：①默认群「公共聊天室」是注册与迁移的落地群，**不能封禁、不能解散**（列表/详情返回 `default`，前端隐藏这两个入口，接口回 400）；②任何人**不能把自己踢出**群聊；③**管理员之间不能互踢**——只有站长能踢管理员，普通管理员只能踢普通用户。
- **官网重构**：落地页从"看板式介绍"改为以产品本身为中心——首屏用 HTML/CSS 复刻真实四栏界面（可切会话、开合详情面板、切暗色，不是截图），信息架构重排为「核心能力 → 插件系统 → 部署 → 生态」，文档站与插件市场同步换新。视觉改用与 `web/` 同源的设计令牌（7 档字号 / 4 档圆角 / 三档动效 / 三级阴影），图标改为内联 SVG，**移除 TDesign 依赖**：JS 776 KB → 249 KB（gzip 234 KB → 90 KB），CSS 200 KB → 38 KB（gzip 25 KB → 8 KB）。产品预览默认跟随站点亮暗，点预览内的主题按钮后转为手动。
- **官网路径与文档修正**：文档与示例插件的静态文件从 `public/docs/`、`public/plugins/` 移到 `public/content/`，`/docs/xxx.md` 刷新时不再直接返回裸 Markdown（静态服务器以前会抢在 SPA 路由前面命中真实文件），`/plugins` 也不再与目录同名；文档站补齐「安全与迁移指南」（英文译本已存在但中文副本一直没同步），并去掉正文与页面标题重复的一级标题。**运维影响**：`scripts/check-version.sh` 的官网版本校验从"首页徽标文本"改为读 `website/src/links.ts`，发版文档同步更新。
- **Docker 构建镜像源可配置**：`server/Dockerfile` 新增 `GO_IMAGE` / `RUNTIME_IMAGE` / `GOPROXY` / `APK_MIRROR` 四个 build arg，分别覆盖基础镜像、Go module 代理与 Alpine 软件源，默认值全部保持官方源（不传参时行为与之前一致）；`docker-compose.yml` 已透传，README 与运维手册补充国内网络示例（第三方源需自行确认可信度）。

### 修复

- **`/uploads` 改 cookie 鉴权后的存量用户兼容与退出清理**：`mc_auth` cookie 此前只在已登录 REST 请求的响应里下发，存量用户（localStorage 有 JWT、浏览器无 cookie）存在窗口期看不到图片。现在登录/注册响应、WS 握手（部署重启后客户端必然重连）都会回授 cookie，带 Authorization 访问文件时也补发；浏览器正常刷新时首屏 `GET /api/me` 仍会自动获得 cookie，**无需重新登录、旧消息 URL 无需迁移**。另外新增 `POST /api/auth/logout`（免鉴权，维护模式可用）清除 HttpOnly cookie，前端登出时调用，避免退出后 7 天内同浏览器仍能直接打开 `/uploads`。**接口变化**：仅新增一个可选接口，请求/响应结构与既有接口均未改变。
- **好友关系 / 邮箱验证码缺唯一约束（轻微）**：并发发好友申请会插出同方向重复行（申请列表/好友列表出现重复人），邮箱验证码的「查冷却 → 插入」也不是原子的，同一邮箱可同时存在多个有效码并绕过 60 秒冷却。现在 `friends (user_id, friend_id)`、`email_codes (email, purpose)` 加唯一索引；同意好友时反向记录改 upsert（避免互发申请时撞索引），验证码发码改为事务内行锁 + 原地重置单行。**升级需执行迁移 0025**（迁移会先清理同方向重复行，保留已通过 > 待处理 > 已拒绝、同级保留最早一条）。接口契约不变（并发重复申请仍返回 409）。
- **审计日志按字节截断（轻微）**：`Detail[:500]` / `TargetName[:120]` 按字节切，中文会被切成半个多字节字符，写库出现乱码或在严格模式下报错；改为按字符（rune）截断。
- **Web Push 退订可越权（轻微）**：退订接口只按 endpoint 删除，任何登录用户知道别人的 endpoint 就能替对方退订。现在按 `user_id + endpoint` 限定，越权请求影响 0 行；失效端点的服务端清理仍按 endpoint 删除。**接口契约不变**（请求参数不变，仅行为收紧）。
- **重连补齐消息不带引用摘要（轻微）**：断线重连走的 `AfterID` 增量接口没有装配 `reply` 摘要（首屏分页有），增量消息里的引用块会空白到下次刷新。现在补齐路径同样调用 `AttachReply`。
- **HTTP Server 缺超时（轻微）**：`http.Server` 只设了 Addr/Handler，未设 `ReadHeaderTimeout`，慢速发送请求头可长期占用连接（Slowloris）；keep-alive 空闲连接也没有回收上限。现补 `ReadHeaderTimeout=10s`、`IdleTimeout=90s`；**刻意不设** `ReadTimeout/WriteTimeout`（WebSocket 与文件上传下载是长连接，整体超时会误杀正常会话）。
- **WS 握手 token 走 query 进入访问日志（轻微，未改契约）**：保留 `?token=` 兼容现有前端，同时新增同源 `mc_auth` cookie 回退——前端后续可改为不带 token 握手，避免 token 留在反向代理/访问日志里。**本项只是增加兼容路径**，握手参数与帧格式均未变化，前端无需改动。
- **要求邮箱验证但 SMTP 未配置时静默跳过（轻微，行为收紧）**：此前当站点开启「注册必须验证邮箱」而 SMTP 未配置时，注册会降级为免验证，攻击者可借此绕过站点策略。现在除首账号（部署引导）外，这种情况直接返回 503「邮件服务未配置，请联系站长」。**行为变化**：该误配置状态下注册会失败而不是成功；正常配置或关闭该开关的站点不受影响。
- **缩略图解码无尺寸上限（解压炸弹，中等）**：缩略图生成直接 `image.Decode` 整图，几 KB 的图片头声明超大边长时解码器按声明尺寸分配内存（例如 2 万 × 2 万约 1.6 GB），可导致进程 OOM。现在先用 `image.DecodeConfig` 只读头部，像素总数超过 4000 万（约 6325×6325）直接跳过缩略图（前端回退原图），并对整条缩略图生成路径加 `recover`，畸形图片触发解码器 panic 时只记日志、不影响上传。
- **全站公告多步写入无事务（中等）**：`Announce` 依次「取/建系统会话、补齐成员、写消息、全员收件箱、未读 +1」共 5 次独立写入，中途失败会留下「消息已入库但成员/收件箱没更新」的永久不一致，未读 +1 失败还只打日志继续广播。现在 `ConversationStore.Announce` 用单个事务完成全部步骤，任一步失败整体回滚且不广播；无用户时返回 400（接口与前端契约不变）。
- **最后一名站长保护存在并发漏洞（中等）**：`SetRole` 原为「先 `CountByRole` 再 `Save`」，两个站长同时降级对方时都看到还剩 2 人并各自成功，最终一个站长都不剩。现在 `UserStore.SetRole` 在事务内按 id 顺序 `FOR UPDATE` 锁定全部 admin 行，降级判断与写入原子完成；并发请求串行化，第二个会收到「至少需要保留一个站长」。接口与前端契约不变。
- **`MarkRead` 游标可回退（中等）**：条件里带 `unread_count > 0` 兜底历史数据不一致，但更新时直接写入 `last_read_message_id = upToID`——端上补报一个更小的 id 会把游标拽回去，历史消息重新变未读、取新消息分页重复。现在改用 `GREATEST(last_read_message_id, upToID)`，游标只前进；未读清零与 @ 标记清理行为不变。
- **自动更新「假成功」与 tar 解压路径穿越（中等）**：sha256 附件异常时只记日志并 `return`，外层 defer 仍把 phase 置为 `done`，界面显示更新成功但实际未替换；发行包解压依赖外部 `tar -xzf`，恶意/损坏包里的 `../`、绝对路径或链接条目可写到安装目录之外。现在哈希异常调用 `fail` 并中止；改为 Go 内解压，逐条校验路径必须落在目标目录内、拒绝符号/硬链接、解压总量限制 1 GB，并补正常包与恶意包的回归测试。
- **密码重置令牌 TOCTOU、验证码尝试计数非原子（中等）**：`PasswordResetStore.Use` 只做 `Update("used", true)`，不校验令牌是否仍有效，两个并发请求拿同一链接都能改密码；邮箱验证码失败次数是「读-改-写」，并发错误提交会丢计数、5 次上限可被绕过。现在令牌核销改为事务内条件更新（`used=false AND expires_at>now`），`RowsAffected=0` 返回 `ErrResetTokenUsed`，接口回 400「重置链接已失效」；验证码改为单条原子 UPDATE（`attempts = attempts + 1`，达到上限同时写 `used_at`）。
- **Web Push 无并发上限、无超时、endpoint 可任意填（中等）**：`webpush-go` 默认使用无超时的 `http.Client`，端点不响应会长期占用连接；大群群发时每个收件人一个 goroutine、无限并发外连；订阅接口只检查了 `https://` 前缀，endpoint 可被填成内网地址（服务端 SSRF）。现在：① 推送客户端固定 10s 超时；② 全局最多 16 个并发推送，满了直接丢弃（消息本身已在库中）；③ endpoint 必须是 https、无 userinfo、域名属于主流浏览器推送网关（FCM / Mozilla / WNS / Apple），订阅接口与发送侧共用同一校验。**注意**：自建/私有推送网关不在白名单内，如需支持需在 `service.pushEndpointHosts` 增加域名。
- **发消息多步写入无事务、失败仍广播（中等）**：`Create / UpsertInbox / BumpUnread / MarkMention` 各用独立连接，失败只 `slog` 后继续 fan-out，会造成「消息已入库但收件箱 last/未读没更新」「客户端收到消息却对不上库」。现在 `MessageStore.CreateWithInbox` 用一个事务提交全部四步，任一步失败整体回滚并通过 error 帧告知客户端，不再广播。
- **并发创建单聊会生成重复会话（中等）**：单聊创建原为「查重 → 建会话 → 加成员 → 初始化收件箱」四步且无事务、无唯一约束，双击或双方同时发起时可能各建一个会话，之后消息/未读分裂到两条会话。现在新增 `conversations.direct_key`（`小ID:大ID`）唯一索引，`EnsureSingle` 把查重、建会话、加成员、收件箱初始化包进同一事务；并发插入时只有一个成功，失败方回滚后复用已有会话。**升级需执行迁移 0024**；存量单聊 `direct_key` 保持 NULL（不影响现有数据，新会话才开始写入）。
- **插件 URL 安装的 SSRF DNS rebinding（中等）**：`plugin.Fetch` 先 `LookupIP` 校验、再交给 `http.Client` 重新解析并连接，攻击者可让两次解析返回不同地址（校验时公网、连接时内网）。现在校验与连接都在自定义 `DialContext` 内完成：解析后直接拨号已校验的 IP，重定向的每一跳同样受控；并显式禁用环境代理。保留段补上 `100.64.0.0/10`（CGNAT）、`192.0.0.0/24`、`198.18.0.0/15`、`240.0.0.0/4`、文档网段、NAT64 `64:ff9b::/96` 及 IPv4-mapped 地址。
- **「退出所有设备」不踢已连 WS 连接，且多数上行帧不复核连接状态（中等）**：`LogoutOthers` 只把 `token_version+1`，已建立的 WebSocket 仍缓存旧 tv，可继续收发；`Dispatch` 里也只有 `chat` 帧复核封禁/tv，`typing/read/recall/edit/reaction/delivered/ping` 全部绕过。现在：①「退出所有设备」与邮箱重置密码成功后主动 `KickUser` 断开全部连接；②`Dispatch` 在路由任何帧之前统一复核封禁与 `token_version`，失败回 error 帧并断开。握手/接口契约不变（帧格式不变，仅新增 `kicked` 断开行为）。
- **单条消息长度上限与列宽不一致（中等）**：后台允许把「单条消息长度」调到 5000 字符，但 `messages.content` 是 `VARCHAR(1000)`——严格模式下发长消息报 1406、非严格模式静默截断。迁移 `0023` 把列扩为 `TEXT`（5000 个多字节字符约 15KB，远低于 64KB 上限），GORM 模型同步改为 `type:text`。**升级需执行迁移 0023**，回滚为 `VARCHAR(1000)` 会截断超长消息，回滚前先备份。
- **`/uploads` 未鉴权、可列目录、公开缓存一年（严重）**：上传目录原先对所有匿名请求开放，Gin 的 `StaticFS` 还会列出目录内容，私人图片/语音/视频可被枚举；响应携带 `public, max-age=31536000, immutable`，会长期留在代理/共享缓存。现在：① 目录一律 404（`onlyFilesFS`）；② 缓存改为 `private, max-age=3600`；③ 读取必须登录——`Auth` 中间件在已认证响应里顺带下发同源 `HttpOnly` cookie，`/uploads` 同时接受 `Authorization` 与 cookie，历史消息里的旧 URL 无需迁移即可继续打开；④ 维护模式下与 API 一样受控（管理员可访问）。**取舍与限制**：未做逐会话成员校验（文件 URL 不含会话信息，需新增文件归属映射表），登录用户知道 URL 仍可读取；使用 S3 对象存储时，文件由桶策略/CDN 控制，不在本中间件范围内。
- **附件 GC 误删视频与缩略图（严重）**：运维「清理孤儿附件」只把 `image/audio/sticker` 消息算作引用，前端已支持发送视频，导致仍在使用的视频被批量删除；图片派生缩略图（`xxx_t.jpg`）也会被单独判成孤儿。现改为收集所有 `content` 以 `/uploads/` 开头的消息（不再按 `msg_type` 枚举，后续新增消息类型不会漏），并让缩略图跟随原文件生命周期；补 dryRun / 真实删除两种模式的回归测试。
- **所有流式上传丢前 512 字节（严重）**：`LocalStorage.SaveStream` / `S3Storage.SaveStream` 用 `io.ReadFull` 读文件头做类型嗅探后，只把剩余内容写入临时文件，前 512 字节从未写回；S3 分支的 `PutObject` 大小也用的是剩余长度。结果是图片打不开、语音无声音、视频只剩后半段（小于 512 字节的文件甚至直接失败）。现已写回头部、上传长度改用含头总长，并补本地与 S3 分支的逐字节 round-trip 回归测试。
- **昵称/头像实时同步未生效**：服务端一直广播 `user_change` 帧，前端 `ServerFrame` 未声明该类型也没有处理分支，导致对方改了昵称/头像后必须刷新页面才更新。现由 `stores/ws.ts` 统一分发，更新单聊 peer、群成员缓存、好友/申请列表与本人多端。
- **自己发出的消息不更新会话列表**：发送者本端收不到「纯新消息」的 `conv_change`，消息回显分支漏写 `lastMessageId/At/Preview/Type`，列表预览、时间与排序会停在旧消息；同时移除「发送即记已读水位」的错误优化，避免把消息转发到仍有未读的会话后，服务端未读数永远清不掉。
- **WS 上行 4 KB 限制误伤长消息**：`chat.maxMessageLength` 可配到 5000 字符（UTF-8 下超过 4 KB），原 `maxMsgSize=4096` 会让合法长消息在 gorilla 读限制处直接断连且收不到 `error` 帧；上限改为 64 KB。
- **新成员加入群后列表显示「暂无消息」**：`initInboxes` 只插入空收件箱行，没有同步当前最新消息；而打开会话又能看到历史。现在主动加入 / 被邀请 / 注册自动进公共群时都写入最新消息预览与时间，并把 `last_read` 推到最新（不追溯历史未读）。
- **`FRONTEND_URL` 全为空白项时启动后找回密码 panic**：形如 `FRONTEND_URL=","` 或全空格时解析结果为空，WS Origin 白名单拒绝所有浏览器来源，且 `Forgot` 取 `FrontendURLs[0]` 会越界。现在启动阶段直接报错并提示至少配置一个来源（附单元测试）。
- **发版版本号漂移**：`web/package.json` / `web/package-lock.json` 停在 `0.10.2`，官网 `website/package.json`、`package-lock.json` 与首页 Hero 徽标停在 `0.9.0`，与 CHANGELOG 已定版的 `0.10.3` 不一致。已统一对齐为 `0.10.3`；新增 `scripts/check-version.sh`（以 CHANGELOG 最新正式版本为基准核对各包版本与官网徽标，并提示最新 git tag），发版流程说明已补进 README 与运维手册。
- **Docker 镜像版本号恒为 `dev`**：`server/Dockerfile` 构建时只传 `-s -w`，未注入 ldflags，`docker compose` 下 `/api/version` 永远返回 `dev`。现新增 `VERSION` / `COMMIT` / `BUILD_TIME` 三个 build arg（`docker-compose.yml` 已接好，未设置时回退 `dev` / `unknown`），构建上下文没有 `.git` 也能按需传入，不需要为了版本号挂载仓库元数据。
- **插件沙箱在 Chrome 中永不启动（严重）**：`mountRuntime` 用 `contentWindow.document.open/write` 向 `sandbox="allow-scripts"`（无 `allow-same-origin`）的 iframe 写文档，父页对该窗口的文档写入被 `SecurityError` 拒绝，插件代码从未执行——`__mcActivate` 不触发，面板、消息渲染器、侧栏与消息动作全部失效。现改用 `iframe.srcdoc = bootHtml(code)` 注入，**保留无 `allow-same-origin` 的隔离**（插件仍读不到 JWT 与 localStorage）；`ev.source !== iframe.contentWindow` 的来源校验在 `srcdoc` 下继续有效。已用最小插件桩实测：`__mcActivate` 正常执行、双向 `postMessage`、事件分发与 RPC 全部通过。
- **沙箱启动后暴露的权限越界（中等）**：`message:new` / `message:recall` / `presence` 广播未做接收方过滤，只声明 `ui:actions` 的插件也能收到整条消息正文；现按 `permissions.includes('message:read')` 过滤，`runMessageAction` 对无 `message:read` 的插件只下发消息元信息（id / 会话 / 发送者 / 类型 / 时间 / 撤回态）。
- **沙箱无 CSP，插件可裸 `fetch` 绕过 `allowed_hosts`（中等）**：启动 HTML 注入 `Content-Security-Policy`（`default-src 'none'`、脚本/样式仅内联、`connect-src` 只含 `net` 权限声明的主机、禁用 frame/object/worker/form），`net` 权限的主机白名单这才真正生效。
- **实时消息让会话历史不再拉取（中等）**：以 `messagesByConv[convId]` 是否存在判断「已加载首屏」，未打开的会话收到 WS 消息也会建数组，点开时跳过历史拉取（表现为「历史没了」）。改用独立 `loadedFirstPageByConv` 标记区分「已完整加载」与「仅有增量」。
- **首屏 REST 结果覆盖并发 WS 消息（中等）**：首屏返回直接整表赋值，`await` 期间到达的新消息会被覆盖直到重开会话；现首屏也走 `mergeServerPage` 合并。
- **断线补齐顺序错乱（中等）**：`catchUp` 补齐的缺口消息 id 小于已加载最新页，直接 append 会把旧消息排到最新消息之后；合并后统一按 id 归并排序（pending 固定在末尾），积压超一页也不会错序。
- **`fetchMe()` 失败导致聊天页半死（中等）**：非 401 失败（断网 / 502 / 超时）直接在 `onMounted` 抛出，会话列表、通知监听与插件宿主都不会初始化且只能刷新；现单独 try/catch，顶部给出可重试的「重新加载」入口，帧监听与快捷键只在引导成功后绑定且不会重复注册。
- **退出登录不联动 WS 与服务端（中等）**：本地 `logout()` 只清 localStorage，内存中的 Pinia 登录态与 WS 连接仍在收消息；现 `logout()` 通知订阅方断开 WS，`api/client` 的 401 分支同步清空 store。**说明**：后端没有「单会话登出」接口（仅 `POST /api/me/logout-others`），因此未新增服务端调用，接口契约保持不变。
- **已读水位先记后发（中等）**：`markRead` 先写 `lastReportedRead` 再发帧，WS 未连接时 `sendFrame` 返回 false、帧被丢弃，重连 `resync` 也不会补发，服务端未读永远清不掉；现仅在发送成功后记录水位，重连补齐后自动补发。
- **旧 socket 的 `onclose` 误标新连接（中等）**：快速切页时旧连接处于 CLOSING，`connect()` 新建连接后旧回调仍会把 `connected` 置 false、清空在线列表并再排一次重连；现每个回调先判断 `ws === socket`，`disconnect()` 先摘引用再关闭。
- **插件 API 裸 `fetch` 无超时、无 401 处理（中等）**：代码下载、octet-stream 上传、按 URL 安装在代理挂住时永久 pending，401 也不回登录页；现统一走新增的 `rawFetch`（15s 超时、上传 60s，带 Bearer 与 401 同步登出）。
- **消息缓存只增不减**：单会话本地缓存保留最新 800 条，裁剪后保持 `hasMore=true`，仍可继续上翻历史。
- **他端 `read` 帧无条件清零未读**：只有 `upToId` 覆盖本端最新消息时才清未读，避免误清本端尚未看到的消息。
- **桌面通知固定 tag**：改为按会话设置 tag，不同会话的通知不再互相覆盖，同一会话只保留最新一条。
- **缓存用量文案不准确**：`navigator.storage.estimate()` 减去 localStorage 得到的数值含 IndexedDB 等其他存储，而清理只删 PWA 静态缓存；文案改为「站点存储近似值，清理只删除静态缓存」。
- **fire-and-forget 无 catch**：通知点击打开会话、群成员刷新、通知权限请求、`?panel=plugins` 跳转补上 `.catch`，避免未处理的 Promise rejection。
- **上传共用布尔标志**：图片 / 视频 / 语音共用 `uploading`，并发时先完成的一条会提前解除禁用；改为并发计数器。

### 文档

- 按当前代码回写 `docs/architecture/设计文档.md`（功能范围 / 目录 / 数据表 / 完整 REST 与 WS 帧）、`docs/backend/后端需求规格.md`、`docs/frontend/前端技术方案.md`、`docs/ops/运维手册.md`、`web/README.md`、`server/README.md`；修复对已删除的 `update.ps1` / `coverage.ps1` 的引用与 CHANGELOG 中串行的条目。
- 新增 [`docs/backend/安全与迁移指南.md`](docs/backend/安全与迁移指南.md)：把本轮修复整理成接手文档——`/uploads` 鉴权与 cookie 生命周期、登出与 `token_version`、WS 全帧复核与 token 日志风险、插件沙箱/CSP/权限与**裸 `fetch` 已失效**、上传嗅探与 GC 规则、`0023`–`0025` 迁移的上线/回滚、Docker 版本与镜像源参数。README、设计文档、后端需求规格、运维手册、插件开发、前端技术方案同步加入索引并纠正旧描述（`/uploads` 公开长缓存、SMTP 静默降级、`logout-others` 只复核不踢线、单聊“先查后插可接受”等）。

---

## [0.10.3] — 2026-11-06

### 新增

- **发行版安装与更新（不再需要在服务器上编译）**：新增 `scripts/package-release.sh`——构建机打 tag 后一键产出 `modernchat-<版本>-linux-{amd64,arm64}.tar.gz` + `.sha256`（含后端二进制、前端 dist、迁移 SQL、nginx 模板、更新脚本），上传为 Gitee / GitHub Release 附件。`scripts/install.sh` 改为从 Release 下载安装（sha256 校验），服务器**无需 Go / Node / git**；`RELEASE_SOURCE=gitee|github` 选源、`RELEASE_TAG` 指定版本。发行包内自带 `scripts/update.sh`（命令行：查询最新 Release → 下载校验 → 原子替换 → 优雅重启）。站长后台「在线更新」同样支持发行版模式：按安装时记录的 Release 源检查新 tag、下载校验后替换重启（源码 git 部署仍走本地编译模式）。
- **站长后台图形化更新（在线更新页签）**：后台新增「在线更新」页签——检查更新（对比 `origin/main`，显示最新 tag 与提交）、一键更新（拉取最新代码 → 本机编译前后端 → 原子替换产物 → 自动重启当前实例），实时日志在页签内滚动展示（进行中每 2 秒轮询）。安全边界：仅站长可触发、命令全部固定参数（分支锁 `origin/main`，不接收用户输入）、操作写审计（`web_update`）、仅 install.sh 的 systemd 部署可用（Docker / 裸机界面提示改用脚本）、`WEB_UPDATE=false` 环境变量可整体关闭。新增接口 `GET /api/admin/update/{status,check}`、`POST /api/admin/update/start`。
- **安装/卸载体系完善**：① 全程日志——安装镜像到 `/var/log/modernchat/install-*.log`、更新到仓库 `logs/update-*.log`（均带 latest 软链）；② 断点续跑——安装失败后重跑同一命令自动跳过已完成阶段、参数不再重复询问（进度存 `/var/lib/modernchat/install-state`，600 权限），`FORCE=1` 全部重跑；③ 面板路径适配——自动探测宝塔（`/www/server/panel/vhost/nginx`）/ 1Panel / OpenResty 的 nginx 二进制与 vhost 目录并直接写配置 reload，识别不到时可手动指定；④ 完整卸载 `scripts/uninstall.sh`——停服务删单元、只删带生成标记的 nginx 配置、数据库与安装目录默认保留需确认，支持 `AUTO_CONFIRM` / `PURGE_DB` / `DELETE_FILES` 免交互。
- **热更新（升级不停机）**：`scripts/update.sh` 默认蓝绿双实例切换——新二进制原子替换（修复直接覆盖运行中文件会 `ETXTBSH` 的问题）、新实例起备用端口并通过健康检查、nginx upstream 平滑切流、老实例优雅停机，在线用户自动重连并增量补齐消息；任何一步失败自动回滚到老实例。install.sh 部署改为 `modernchat@<端口>` 模板单元；旧式单端口部署升级时自动迁移。前端产物同样原子交换（构建到 `dist.new`）。`--cold` 可强制旧式重启。
- **一键安装脚本（宝塔面板风格）**：全新 Linux 服务器一条命令完成部署——环境自检补装（Go 1.26 / Node 22 / MySQL 8 / nginx，国内镜像可切官方源）→ 从 Gitee 拉最新代码 → 本地编译前后端 → 自动建库建号（已有实例填连接信息即可）→ 生成 `JWT_SECRET` 与 `server/.env` → systemd 常驻 + nginx 配置（静态托管 / `/api` 反代 / `/ws` 升级）→ 输出可直接访问的站点地址（域名优先，无域名用公网 IP:端口）。支持 `INSTALL_DIR` / `DOMAIN` / `DB_MODE` 等环境变量免交互。用法见运维手册 §3.1。
- **安装脚本密码透明化**：应用数据库密码支持 `DB_PASS` 预设或问答中自定义，留空随机生成；安装完成摘要**明示**数据库账号密码（原来只说"密码在 server/.env 的 DB_DSN 里"，用户无从知晓）；自动安装 MySQL 时摘要说明 root 免密（auth_socket）并给出设置 root 密码的命令；安装日志收紧为 600 权限（避免明文密码被本机其他用户读取）。
- **设置页本地缓存管理**：显示 PWA 静态缓存与本地偏好占用，支持一键清空静态缓存；保留登录状态与外观偏好。
- **消息流阅读辅助**：上翻历史时右下角出现「回到底部」；期间收到新消息会显示「N 条新消息」，点击回到底部并标记已读。自己发消息时无论在哪都跳回底部，避免发出后看不见。
- **标签页未读提示**：聊天页有未读时标题显示 `(N) ModernChat`（免打扰会话不计入），切到其他页面恢复站点名。

### 修复

- **补齐 `server/.env.example`**：运维手册 §3.3 手工部署引用了 `cp server/.env.example server/.env` 但文件一直缺失，手工部署者在第 3 步就会卡住。已补齐（与 `config.go` 全部环境变量一一对应，含在线更新 `RELEASE_API_URL` / `RELEASE_DL_URL` 注释示例）；同时修复 `.gitignore` 中自相矛盾的规则（第 24 行 `!.env.example` 放行后又被第 29 行重新忽略，导致示例文件永远进不了仓库）。
- **发行包二进制无可执行位（203/EXEC）**：包在 Windows 上打包时 NTFS 文件没有 POSIX 执行位，解压出的 `bin/modernchat-server` 是 0644，systemd 启动报 `Permission denied`/`status=203` 无限重启。修复：install.sh / 发行包内 update.sh 解压后强制 `chmod 755` 二进制与更新脚本；Go 端 updater 替换二进制后同样补权限——与打包平台无关，双保险。
- **端口问答恒跳过导致部署失败**：端口问答条件写成 `[ -n "${X+x}" ]`，而变量已在开头初始化为空串，条件恒真——`SITE_PORT`/`BACKEND_PORT` 全程为空且从未询问。后果：systemd 启用的是模板单元本身 `modernchat@.service`（被 systemd 拒绝，安装中断于服务阶段）、nginx 将生成 `listen ;`、`FRONTEND_URL` 写成 `http://IP:`。修复为 `[ -n "$X" ]` 判断；`PUBLIC_URL` 不再从断点恢复（改由 `DOMAIN`/`SITE_PORT` 每次推导，避免坏值残留）；配置阶段续跑时校验 `.env` 的 `FRONTEND_URL` 与推导值一致，不一致自动重写 `.env` 修复旧断点的坏值。
- **sha256 校验被 Gitee 反盗链页击穿**：拉取 `.sha256` 附件用了不带 `-L` 的 curl（下载 tar.gz 时带了），Gitee 附件重定向后拿到的是 HTML 反盗链页，被当作校验清单比对，报「期望 `<html><body>You`」并中止安装。三处修复：install.sh 与发行包内 update.sh 的拉取补 `-L`；三处（含 Go 端 updater）都先校验清单必须是 64 位十六进制再比对，异常时降级跳过校验并显示本包哈希，不再误报"被篡改"。
- **install.sh 自动装 MySQL 后建库失败（ERROR 1698）**：预检用 `mysql -uroot`（Unix socket，auth_socket 生效）判定 root 免密通过，但建库时强制 `--protocol=TCP -h127.0.0.1`——Ubuntu 的 root@localhost 仅允许 socket 认证，TCP 直接 Access denied。修复为：免密 root 且目标是本机时改走 Unix socket（远程实例仍走 TCP）。
- **install.sh 跳过提示与 --force 参数**：脚本头部注释与进度提示一直宣称 `--force` 可全部重跑，但从未解析该参数（实际只有 `FORCE=1` 生效），已补上参数解析；所有「跳过已完成阶段」提示现在同时说明重跑方法——只重跑该阶段（删除 state 文件中对应 `STAGE_` 行）或全部重跑（`--force` / `FORCE=1`），不再让用户只看到"跳过了"却不知道怎么重来。
- **install.sh 因未定义变量中断安装**：`set -u` 模式下引用了旧版"自动装 Go/Node"时代残留的 `$MIRROR` 变量（该机制已随发行版模式移除），全新安装在数据库问答后必然报 `MIRROR: unbound variable` 中止，走不到下载发行包阶段。已删除残留的状态记录行。
- **通知抽屉文案编译失败**：`notify.mentions` / `notify.empty` 的中文文案里 `@` 未按 vue-i18n 语法转义成 `{'@'}`，整条消息编译失败、抽屉渲染抛错，loading 结束后 DOM 仍停在「加载中」。已转义并补浏览器回归验证。

### 性能

- **图片消息缩略图**：服务端上传 `kind=image` 时生成 ≤480px 的 JPEG 缩略图（`_t.jpg`，本地 / 对象存储均支持；GIF 与过小图跳过，透明图垫白底），消息气泡加载缩略图、灯箱加载原图——图片密集会话的流量与解码开销显著下降。
- **消息搜索 FULLTEXT**：`messages.content` 增加 ngram 全文索引（迁移 `0022`，启动时幂等兜底）；≥2 字符关键词走短语匹配，单字符与索引异常自动回退 LIKE。**升级需执行迁移 0022**（低峰执行，建索引不锁表）。

---

## [0.10.2] — 2026-11-06

### 性能

- **上传不再整块进内存**：multipart 分段流式交给存储层，边读边写临时文件（本地：原子改名；对象存储：先落临时文件再以已知长度上传）——视频上限调到 100 MB 时，几个并发上传也不会把小实例的内存打爆
- **本地存储配额缓存**：配额检查从「每次上传 `filepath.Walk` 整个上传目录」（5 万个历史文件 = 5 万+ 次 stat）改为 **60 秒 TTL 缓存 + 上传成功增量累加**；管理员清理孤儿文件后最多 1 分钟反映到配额判断

---

## [0.10.1] — 2026-11-06

### 修复

- **发送失败只能看不能重试**：失败消息此前只在单聊的元信息里显示「发送失败」，群聊里连提示都没有，也没有重发入口。现在所有会话类型的失败消息下方都有「发送失败 · 重发」，点击复用 store 的 `resend`（保留引用与 @）
- **断线没有任何提示**：新增顶部「网络已断开，正在重连…」提示条（首次连接时不闪、重连成功即消失），配合失败重发让用户能判断是自己网断了还是服务挂了
- **手机端详情抽屉过宽**：固定 280px 在窄屏上几乎顶满，改为 `min(88vw, 320px)`，保留少量主区可见以便点空白关闭
- **手机端视频气泡偏小**：竖屏视频宽度由 62vw 提到 70vw

### 变更

- 转发与举报浮层支持 **`Esc` 关闭**，并在打开时把焦点移入面板（此前键盘用户会被困在浮层里）
- `web/package.json` 版本对齐为 `0.10.1`（不参与界面展示，仅避免与 git tag 混淆）

---

## [0.10.0] — 2026-11-06

> **升级注意（从 0.9.x 升级）**
>
> - 新增迁移 **`0021_message_sender_index`**（为 `messages.sender_id` 建索引）。MySQL 8 默认走 Online DDL 不锁表，但消息表很大时仍会占用 IO，建议低峰执行并观察 `SHOW PROCESSLIST`。
> - 前置 nginx 的 `client_max_body_size` 需 ≥ **32 MB**：本版视频默认上限 30 MB，nginx 默认 1 MB 会直接回 413（后台调大视频上限时同步调大它）。
> - 「注册需邮箱验证」**默认开启**：升级后新注册需要邮箱 + 6 位验证码。未配 SMTP 时自动降级为不强制（`GET /api/site` 返回生效值），**首个账号始终豁免**；要回到旧行为在后台「系统设置 → 站点」关掉即可。
> - 若换过 `JWT_SECRET`，后台已加密保存的 SMTP / Redis / 对象存储密钥需重填（与本版无关，属既有约束）。

> 注：本版部分能力（消息编辑、会话管理、群管理增强、通知 / PWA、备份等）随 tag 一并合入，初版日志漏记，现已补记。

### 新增

- **视频消息**：输入区「视频」按钮，选本地文件直接发送（mp4 / webm / mov / m4v，默认 ≤30 MB，后台可调 1–100 MB）。气泡用原生播放器内联播放、固定 16:9 占位不抖动，支持引用 / 转发 / 收藏 / 撤回。后端 `upload?kind=video` **按容器特征判定真实类型**（`ftyp` brand / Matroska magic，纯音频 m4a 拒收），对象存储的 `Content-Type` 按音/视频分别给出。
- **注册邮箱验证**：注册页邮箱 + 6 位验证码（60 秒倒计时）。验证码 10 分钟有效、一次性、连错 5 次作废，库里只存 HMAC-SHA256 哈希；新增 `POST /api/auth/email-code` 与 `email_codes` 表（迁移 `0020`）。后台开关默认开、未配 SMTP 自动降级、首账号豁免。
- **换绑邮箱需验证**：`POST /api/me/email-code` 向新邮箱发码，`PATCH /api/me` 核销通过才落库并标记已验证——避免有人把邮箱改成他人地址（抢占唯一索引、让重置链接寄错人）。
- **消息内容搜索**：`GET /api/search/messages`（LIKE 匹配正文，只搜本人已加入的会话，排除已撤回 / 已删除）。两个入口：列表栏搜索框可搜全部会话的消息，详情面板新增「搜索聊天记录」分区（`Ctrl/Cmd+F` 聚焦）；点击结果跳转并高亮。
- **插件支持 TypeScript + 扩展点增强**：上传 `.ts`（或安装 `.ts` 结尾的 URL）由服务端 esbuild 逐文件转译入库，语法错误返回 400 带行号；新增 `registerMessageAction`（消息右键菜单）、`conv:read`（`me` / `conv.current` / `conv.members` / `messages.recent`）、`ui:host`（`nav.*` / `toast`）、描述式 UI 的 `table` / `progress` / `badge` 三个组件。类型声明 `plugins/modernchat-sdk.d.ts`，开发指引 `docs/plugins/插件开发.md`，示例 `plugins/examples/conv-stats.plugin.ts`。
- **媒体消息**：图片（发送前 canvas 压缩至最大边 1600、webp q0.82）与语音（`MediaRecorder`，点击开始/再点结束、60 秒上限）入口；消息只存 URL，落库前校验 URL 必须属于本站存储。
- **表情包**：个人表情库（`stickers`，只存 URL），面板点一下直接发送，支持上传（≤2 MB）与删除；消息渲染为透明贴图。
- **IM 体验增强**：引用回复（气泡上方引用块，点击跳回原消息）、`@` 提醒（成员选择器 + 高亮 + `mention_unread`）、置顶（服务端个人设置，跨设备）、免打扰（红点变圆点）、草稿（切换会话保留 + 列表显示 `[草稿]`）、图片右键菜单（查看大图 / 保存 / 收藏）。
- **消息编辑**：右键「编辑」仅对自己 **5 分钟内、未撤回的文本消息**可见；WS `edit` 上行、`message_update` 广播，`messages.edited_at` 落库并显示「已编辑」。
- **消息可靠性与多端同步**：单聊送达状态（`delivered` / `message_delivered`）、多端已读同步、断线重连增量补齐（按 `clientMsgId` 去重，不再整份重拉）。
- **会话管理**：会话归档 / 取消归档；从自己的列表移除会话（不退出群、不删消息）；清空个人聊天记录（只设个人水位，消息本体保留）。
- **内容治理**：拉黑用户（双向拦截消息与好友申请）、消息举报（同一消息每人一次、理由 1–200 字）、管理员删除违规消息（所有端同步移除）、后台敏感词过滤（命中文本拒发）。
- **群能力**：群公告（群主发布/编辑/撤销，≤500 字，实时推送）、群文件（≤20 MB，类型白名单**不含 html / svg** 防存储型 XSS，上传者或群主可删）、群管理员角色、成员禁言（10 分钟 – 30 天）、全员禁言、群头像、群邀请链接（7 天有效）与好友邀请。
- **注册邀请码**：后台批量生成（可设次数 / 有效期 / 单次最多 20 个），数据库条件 UPDATE 原子核销、并发不超发，注册失败自动退还名额；停用不删除以保留审计线索。
- **登录失败锁定**：按账号累计失败次数（原子自增），达阈值临时锁定，阈值与时长后台可配（0 = 关闭）；凭据正确即清零。
- **维护模式**：后台一键开启后非管理员只见维护页（可自定义文案）；REST 返回 503、WS 拒绝非管理员建连。管理员始终可登录与访问后台，`/api/site`、`/api/health`、`/api/version`、`/auth/login` 保持可用。
- **全站公告弹窗 + 初始公共群聊**：在线收到公告立即弹窗，离线期间的公告下次进入聊天页补弹（同一条只弹一次）；首次启动自动创建「公共聊天室」并纳入现有用户，新注册用户自动加入（主动退群后不会被重新拉回）。
- **桌面通知 + PWA**：浏览器桌面通知、通知抽屉、Service Worker 缓存静态资源（断网保留应用外壳）。
- **Web Push**：配置 VAPID 后页面关闭仍可收到推送；未配置时静默跳过。
- **站长后台增强**：概览统计、用户筛选、用户详情（在线状态 / 会话数 / 消息数）、强制下线、全站公告、角色调整（禁止降级最后一个站长）、按插件名强制卸载、操作审计页签、存储统计与孤儿文件清理。
- **站长备份**：后台「立即备份」与备份文件列表；可选定时备份与保留份数（`BACKUP_INTERVAL_HOURS` / `BACKUP_RETAIN`）。
- **可观测性**：Prometheus `GET /api/metrics`，以 `METRICS_TOKEN` 保护。
- **运营配置即时生效**：站点（名称 / 注册开关）、聊天规则（消息长度 / 撤回时限 / 群成员上限）、上传上限（图片 / 语音 / 群文件 / **视频**）在后台保存即生效，越界显式 400；新增公开接口 `GET /api/site` 供前端统一消费。
- **界面与体验基建**：四栏布局可拖拽调宽、双击分隔条切换「常驻 / 抽屉」（宽度与形态持久化）；全站页面背景自定义（预设色 / 取色 / 本地图片 + 四种纹理，入口只在设置页）；Apple 风格动效与材质令牌；TDesign → UnoCSS + 13 个自研 `Ui*` 控件；静态资源构建期生成 `.gz` / `.br`（首屏 161 KB → 约 65 KB）。
- **文件存储抽象**：`service.Storage` 接口 + 本地 / S3 兼容实现（minio-go，兼容 AWS S3 / MinIO / OSS / COS）；后台可视化配置并 AES-256-GCM 加密落库，密钥永不回显；配了对象存储时失败明确报错、不静默回退本地。
- 文档：`docs/architecture/设计文档.md`、`后端需求规格.md`、`前端技术方案.md`、`运维手册.md`、`UI设计方案.md`、`插件开发.md`。

### 变更

- **表情回应暂未开放**：消息气泡下的 emoji 表态入口已隐藏（`FEATURES.reactions = false`，代码保留，改回 `true` 即可启用）。按设计文档划在二期，本期只做自定义表情**发送**。
- **撤回提示 3 分钟后自动移除**：撤回时间由服务端下发并落库（`messages.recalled_at`），跨刷新 / 跨设备一致；历史遗留无时间的撤回消息按已过期处理。
- **信息架构重整**：图标栏 6 项精简为 4 项（头像 / 聊天 / 联系人 / 设置），加好友与建群提到列表栏顶部常驻，插件管理与后台收进设置页。
- **空会话门面标记改用产品 favicon**，与浏览器标签页图标统一。

### 修复

- **会话详情抽屉点不动**：抽屉布局类曾被挂到多根子组件 `DetailPanel` 上而静默丢失，导致面板没有 `z-index`、被全屏遮罩盖住（看得见点不了），平板上的「抽屉展开可见」也失效。改为由 `ChatLayout` 自己的容器承载布局类。
- **撤回一致性**：未读气泡数、引用块快照、编辑态、会话预览五处不同步；现随 `recall` 帧一并修正（本地未读与服务端 `RecallUnreadAdjust` 对齐，服务端不再写死中文预览），单聊视图补 `lastMessageType`（图片/语音不再显示文件地址）。
- **转发与合并转发**：已撤回消息禁止转发（发送时二次校验，防选择框停留期间被撤回导致内容泄漏）；合并转发跳过已撤回并提示条数、最多 20 条（超出当场拒绝而不是静默丢弃）。
- **消息可靠性**：断线重连合并服务端消息时未清 `pending`，已送达消息 8 秒后被误标「发送失败」；重发丢失引用与 `@`；自动已读过于激进（后台标签页/上翻历史也清红点）；「标记已读」不清「有人@我」。
- **认证链路**：登录/注册回车不提交；401 跳登录丢来源（现带 `?redirect=`）；`fetch()` 网络异常弹英文原文；`fetchMe` 遇网络抖动就登出；首账号邮箱被丢弃（导致该账号永远无法找回密码）；已登录点找回密码链接被守卫踢回聊天页；找回密码链接带 `token` 却不被读取（流程断死，现自动进第二步并在邮件正文附令牌兜底）。
- **后台设置**：加载失败时表单是默认值却仍可保存（会覆盖线上配置，现锁住保存并给重试）；密钥字段看不出是否已配置；资料保存无脏检查且「只改昵称」会清空邮箱验证状态（改为按 diff 提交）；一个插件加载失败会连累全部（逐个隔离，启停失败保留旧运行时，停用回收主题变量）。
- **群与成员**：退群后停在空白会话；群主转让后「删除违规消息」入口不刷新；成员列表加载失败无提示（现给错误与重试），成员/群文件请求补竞态保护，切换会话不再串数据；群文件上限改为跟随后台配置。
- **消息列表与搜索**：搜索结果跳转对已撤回过期/被删消息空转且 `pendingJumpId` 残留；多选模式下点图片/表情选不上；会话列表置顶样式每行 `O(n)` 查找。
- **其它**：页面背景颜色只刷第一屏（纯色层改 `repeat`、图片层 `fixed`）；背景图超配额会删掉已保存的旧图；语音录制中切会话会把录音发到上一个会话；取消编辑会清空原草稿；邀请落地页切换 token 不刷新；窄屏抽屉被 `display:none` 吃掉、平板留一根无效分隔条；插件只读接口 `messages.recent` 泄露撤回原文。

### 性能

- **会话列表少读一个数量级**：成员数改用一条 `GROUP BY`、只有单聊才取对方资料（20 个满员群从约 4000 行/次降到几十行）；群搜索同样一次 `GROUP BY` 取代逐群 `COUNT`（21 次往返 → 2 次）。
- **`/api/site` 不再全表 `COUNT`**：改为 `SELECT 1 ... LIMIT 1`（该接口每 30 秒被每个在线客户端调用）；配置解析结果用 `atomic.Pointer` 缓存，保存时同步失效。
- **补齐 `messages.sender_id` 索引**（迁移 `0021`）：后台按发送者统计不再全表扫描。
- **前端**：普通 `conv_change` 只做增量（不再每条消息重拉会话列表）、站点配置轮询后台跳过 + 浅比较、会话列表去掉 O(n²)、插件代码并发拉取、消息区昵称复用成员缓存、虚拟列表估算行高贴近真实值。

### 安全

- **请求体大小限制**（CWE-770）：新增 `BodyLimit` 中间件（默认 1 MB，插件上传按 `PLUGIN_MAX_SIZE` 放宽），超限返回 **413**；此前超大 JSON 打到登录接口即可占用大量内存。
- **安全响应头**：`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`；`deploy/nginx.*.conf` 同步补齐含 `Permissions-Policy`，并给出 CSP 模板（默认注释——严格 CSP 会让插件沙箱失效）。
- **重置链接不再默认写入日志**：未配 SMTP 时 `LOG_RESET_LINK` 在 release 模式下默认 `false`（日志里的可用令牌等于账户接管入口）。
- **`/ws` 关闭 nginx 访问日志**：WebSocket token 只能走 query，默认 `access_log` 会记录完整 URI（CWE-598）。
- 压缩：REST 走 `gin-contrib/gzip`（排除 `/ws`、<1KB 不压缩），WS 开启 `permessage-deflate`。

---

## [0.9.0] — 2026-10-25

### 新增

- **用户自定义头像**：后端 `users.avatar` 字段 + `PATCH /api/me` 支持 data URL（png/jpeg/webp，≤256 KB）；前端点击头像 hover 相机上传（居中裁切 256×256 webp 压缩）；全站显示，含会话列表、消息气泡、群成员、后台表格
- **个人资料卡**：点击侧栏头像弹出（头像 / 昵称 / @用户名 / 设置 / 退出登录 / 管理后台）
- **飞书式四栏布局**：图标栏（头像、新建、消息、联系人、插件、后台、设置）+ 分组筛选栏（全部消息 / 未读 / 单聊 / 群聊）+ 会话与联系人列表栏 + 聊天区
- **认证页背景可自选**：纯色基色 + 光晕 / 波纹 / 网格三种动效，6 预设色 + 自定义取色器，偏好本地持久化
- **统一设置页**（`/settings`）：语言、主题、账号、版本
- **覆盖率工具**：`scripts/coverage.ps1` / `coverage.sh` 合并单测与集成测试覆盖率，并检测"用例被静默 SKIP"的假通过
- 后端配置 / 版本 / 邮件三个包的单元测试

### 修复

- **`text/plain` 等类型上传永远被拒**：`http.DetectContentType` 对文本返回 `text/plain; charset=utf-8`，带参数导致白名单永远匹配不上（图片/音频返回的 MIME 不带参数，所以之前一直没暴露）。改为先剥离 `;` 后的参数再查表。补回归测试 `TestDetectTypeStripsMimeParameters`
- **迁移版本号重复**：`chat_prefs_reply_mention` 与 `system_settings` 都编到 `0005`，`golang-migrate` 按版本号索引会冲突/跳过。`chat_prefs_reply_mention` 重排为 `0007`
- **同一好友重复出现两次**：`PendingToUser` 只查 `status=0 AND friend_id=我`，未排除"已经是好友"的对；互发申请的竞态或历史残留会让同一个人同时出现在「好友申请」与「我的好友」。改为 `NOT EXISTS` 排除 + 按申请人去重，同意好友时顺带清理这对的其它待处理记录，前端再兜一层去重
- **收藏夹打开即白屏**：后端 `Favorites` 用 `var rows []`，无收藏时 nil slice 序列化成 `null`，前端 `items.map()` 抛 `Cannot read properties of null`。后端初始化空切片 + handler 兜底，前端 store 用 `Array.isArray()` 收敛；同类问题的消息列表（空会话）、好友列表也一并修
- **消息时间戳行显示不全**：`.mc-msg` 用 `margin` 做间距，而 `DynamicScroller` 按 wrapper 高度测量 item，margin 不计入 → 相邻消息的 meta 行互相贴边；`opacity: 0.9` 还会创建合成层把 12px 小字渲染成模糊残影。改用 `padding`、明确行高、去掉 opacity
- **UnoCSS 透明度修饰对 CSS 变量无效**：`bg-success/12` 退化成实心色，配合同色文字变成"绿底绿字"（后台状态列、插件权限标签不可读）。改用 `color-mix` 预定义的 `*-soft` / `*-line` 档位，共修 15 处
- **有 admin 权限却进不去后台**：路由守卫直接读内存态 `auth.user`，刷新或直接访问 `/admin` 时为空 → 判定无权限弹回聊天页。改为有 token 但 user 为空时先 `fetchMe()` 再判
- **详情面板「退群」按钮被压扁成细线**：面板是 flex column 且整体滚动，子项默认 `flex-shrink: 1`，成员一多就等比压缩。给 section/footer 加 `flex-shrink: 0`
- **`<button>` 默认边框在暗色下像白圈**：浏览器默认 `2px outset`，输入框清除按钮尤其明显。所有自研按钮补 `border-none`，描边变体用 `border-1 border-solid`
- **转让群主未同步 `owner_id`**：前端读 `ownerId` 判管理权、后端读成员 `role` 判权限，两边结论相反 → 原群主仍显示管理入口（点了 403）、新群主看不到入口；现改为同一事务内同步
- **插件抽屉打不开**：TDesign `Drawer` 只有 `visible` prop，裸 `v-model` 的值落到 DOM 属性上，抽屉停在屏幕外 → 改用 `v-model:visible`
- **`FRONTEND_URL` 尾随空格导致斜杠未去除**：白名单与浏览器 Origin 不一致，WS 握手被拒
- **断线时发消息永远停在"发送中"**：`ws.send()` 现在返回布尔值，连接不可用即标记失败并支持重发
- **断线重连后不补数据**：重连时自动重拉会话列表与当前会话最新消息（按 `clientMsgId` 合并去重）
- **断线后仍显示他人"在线"**：断开即清空在线集合
- **被踢后点旧会话停在空白页**：打开会话失败回退到选择态
- **后台用户列表无法翻页**：分页总数被一个未赋值的变量覆盖
- **邮件发不出去**：SMTP 认证参数为空、不支持 465 隐式 TLS、中文主题乱码、缺少超时保护
- 好友列表按对方去重（修复添加好友后显示两条）
- 向上翻历史时不再重复播放最后一条消息的入场动画
- 头像 / 昵称变更通过 WebSocket 实时同步

### 性能

- TDesign 改为按需引入（移除 `app.use(TDesign)` 全量注册），组件随路由分包：**首屏 gzip 262 kB → 104 kB**
- `vite-plugin-vue-devtools` 仅开发环境启用

---

## [0.8.0] — 2026-10-24

### 新增

- 统一动效系统：路由 / 会话切换过渡、消息入场与微交互
- 聊天界面体验优化与「添加好友」弹窗（会话列表、新建菜单、空会话页、资料区四处入口）
- 单聊资料面板的「添加好友 / 同意申请」操作
- 会话列表分组筛选（全部 / 未读 / 单聊 / 群聊）
- 头像 / 昵称变更通过 WebSocket 实时同步到会话、好友与群成员列表

---

## [0.7.0] — 2026-10-24

### 新增

- 沉浸式登录页：背景场景组件 `AuthScene`（可换自定义背景图）、居中卡片、注册改链接切换
- 找回密码页重做：复用同一套场景、两步进度指示、保留已填邮箱
- 协议同意勾选框：登录态默认勾选、注册态要求主动勾选、状态本地记忆
- favicon 接入与移动端 `theme-color`（随亮暗主题切换）

### 变更

- 界面文案去开发化：注册副标题、找回密码提示、邮箱说明、后台版本提示改为面向用户的表述，内部规则集中到 README
- 《用户协议》《隐私协议》入口只保留在登录 / 注册页

---

## [0.6.0] — 2026-10-24

### 修复

- 撤回时未读数可能为负
- 群主转让后权限判断不一致
- 重复入群返回 500
- 登录 / 注册限流绕过（收紧可信代理网段）
- GORM 日志明文打印 SQL 参数

### 新增

- 统一动效与主题令牌体系（`--mc-*`）
- 插件面板的声明式渲染白名单

---

[0.11.1]: https://github.com/modern-day-team/modern-chat-new/compare/v0.11.0...v0.11.1
[0.11.0]: https://github.com/modern-day-team/modern-chat-new/compare/v0.10.3...v0.11.0
[0.10.3]: https://github.com/modern-day-team/modern-chat-new/compare/v0.10.2...v0.10.3
[0.10.2]: https://github.com/modern-day-team/modern-chat-new/compare/v0.10.1...v0.10.2
[0.10.1]: https://github.com/modern-day-team/modern-chat-new/compare/v0.10.0...v0.10.1
[0.10.0]: https://github.com/modern-day-team/modern-chat-new/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/modern-day-team/modern-chat-new/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/modern-day-team/modern-chat-new/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/modern-day-team/modern-chat-new/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/modern-day-team/modern-chat-new/releases/tag/v0.6.0
