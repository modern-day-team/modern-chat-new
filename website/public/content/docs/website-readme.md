# ModernChat 官网（website/）

项目官网：落地页 / 文档站 / 插件市场。**Vue 3 + Vite + TypeScript**，构建产物是纯静态文件，可托管在任意静态服务器（Nginx / Caddy / 对象存储）。

> 不依赖任何组件库：按钮、标签、输入框、图标、代码块全部在 `src/styles` + `src/components` 里手写。理由是官网只有 6 类控件，引一个 UI 库要多背 700 KB JS 和 200 KB CSS。

## 命令

```bash
cd website
npm install
npm run dev        # http://localhost:5174
npm run build      # 产物在 website/dist
npm run preview    # 预览构建产物
npm run type-check # vue-tsc 类型检查
npm run lint       # oxlint + eslint 只检查
```

## 页面

| 路由 | 说明 |
|---|---|
| `/` | 落地页：Hero（一句话定位 + 一键安装命令 + 桌面客户端入口 + 产品界面复刻）、新版本亮点（当前版本新增功能 6 条）、核心能力（三组各 4 项，覆盖消息 / 通话 / 加密 / 治理 / 部署 / 插件 / 客户端）、桌面客户端区块、插件系统（沙箱模型 + 6 项权限表 + 代码示例）、部署（安装脚本 / Docker / 手动三 Tab + 运维清单）、生态（文档 / 插件市场 / 更新日志 / 源码）、收尾 CTA |
| `/download` | 桌面客户端下载页（`/download/` 同样命中）：按 UA 识别 Windows / macOS / Linux 与架构，显示「下载 {系统} 版本」；自动测速直连 GitHub 与加速代理后选最快线路开始下载；手机 / 平板等不支持的系统只显示「前往发布页查看 →」（指向客户端 GitHub Release）；页面另列出客户端支持的功能、安装说明与全部 12 个安装包 |
| `/docs/:file?` | 文档站：分组侧栏（可筛选）+ Markdown 渲染 + 右侧「本页目录」+ 标题锚点 + 代码块复制 + 上下篇；英文模式读 `public/content/docs/en/`，缺失时回退中文并提示 |
| `/plugins` | 插件与 Agent 市场：插件搜索 + 分类 + 卡片（权限标签、下载 JS、源码链接）+ 一键深链装进应用 + Agent 区（读 `agents.json`，生成 `/app/chat?agent-name=&agent-prompt=` 深链） |

首页的产品界面是**用 HTML/CSS 复刻的真实四栏界面**（`components/ProductPreview.vue`），不是截图：切会话、开合详情面板、切暗色都能点，字体与间距按 `web/` 的真实取值。

## 结构

```
website/
├── index.html                  # Vite 入口（title / description / 首屏主题预设）
├── vite.config.ts              # base './'、别名 @ → src、dev 端口 5174
├── public/
│   ├── favicon.ico             # 与 web/public/favicon.ico 同源，换图标两处一起换
│   └── content/                # 静态内容（刻意不放在路由同名目录下，见下文）
│       ├── docs/               # 中文文档副本（由 scripts/sync-docs 生成）
│       │   └── en/             # 英文译本（人工维护）
│       └── plugins/            # 可下载的示例插件 JS
├── scripts/
│   ├── sync-docs.ps1           # 从仓库根同步文档（Windows）
│   └── sync-docs.sh            # 同上（Linux / macOS）
└── src/
    ├── main.ts                 # 装配 router / i18n / 样式分层
    ├── App.vue                 # SiteNav + RouterView + SiteFooter + 标题/描述同步
    ├── router.ts               # history 路由（首页锚点需要）
    ├── theme.ts                # 亮 / 暗 / 跟随系统，与 web/ 共用 localStorage.mc_theme
    ├── links.ts                # 版本号与仓库地址（版本号的唯一来源）
    ├── i18n/
    │   ├── messages.clean.json # 中英文案（含产品预览里的每条消息）
    │   └── index.ts            # vue-i18n 实例 + 语言持久化（mc_site_lang）+ dev 期消息自检
    ├── components/
    │   ├── SiteNav.vue         # 顶部导航（移动端折叠）
    │   ├── SiteFooter.vue      # 页脚（产品 / 文档 / 开发者 / 仓库 四列）
    │   ├── ProductPreview.vue  # 产品界面复刻
    │   ├── CodeCard.vue        # 代码块（复制按钮）
    │   └── UiIcon.vue          # 内联 SVG 图标集
    ├── lib/
    │   └── desktopClient.ts    # 客户端下载：系统 / 架构识别、安装包映射、线路测速
    ├── views/
    │   ├── HomeView.vue        # 落地页
    │   ├── DownloadView.vue    # 桌面客户端下载页
    │   ├── DocsView.vue        # 文档站
    │   └── PluginsView.vue     # 插件市场
    └── styles/
        ├── tokens.css          # 设计令牌（颜色 / 字号 / 圆角 / 动效 / 层次）
        ├── base.css            # reset、排版、按钮、标签、代码块、表格
        ├── site.css            # 导航、页脚、产品界面复刻
        ├── home.css            # 落地页各区块
        ├── download.css        # 客户端下载页（随路由分包）
        ├── docs.css            # 文档站与 Markdown 排版
        └── market.css          # 插件市场
```

## 两条必须遵守的路径约定

1. **静态资源不放路由同名目录。** 文档在 `public/content/docs/`，插件在 `public/content/plugins/`——不是 `public/docs/` 与 `public/plugins/`。因为 `/docs/:file` 与 `/plugins` 是前端路由，若物理目录同名，静态服务器会优先返回真实文件：访问 `/docs/design.md` 会变成一坨裸 Markdown，`/plugins` 甚至可能 403。
2. **文档正文的首个 `h1` 会被剥掉。** 页面标题来自 `DocsView` 的 `DOCS` 表，正文从 `h2` 起，避免同一屏出现两个大标题。

## 文档同步

文档真源在仓库根（`README.md`、`docs/*.md`、`server/README.md`、`web/README.md`），官网只放副本，**不要在 `public/content/docs/` 里手改中文副本**：

```bash
# 在仓库根执行
powershell -File website/scripts/sync-docs.ps1   # Windows
bash website/scripts/sync-docs.sh                # Linux / macOS / Git Bash
```

| 源文件（唯一真源） | 官网文件 |
|---|---|
| `README.md` | `content/docs/getting-started.md` |
| `CHANGELOG.md` | `content/docs/changelog.md` |
| `docs/architecture/设计文档.md` | `content/docs/design.md` |
| `docs/backend/后端需求规格.md` | `content/docs/api-spec.md` |
| `docs/backend/API文档.md` | `content/docs/api-reference.md` |
| `docs/backend/RESTful规范.md` | `content/docs/restful.md` |
| `docs/frontend/前端技术方案.md` | `content/docs/frontend-guide.md` |
| `docs/frontend/UI设计方案.md` | `content/docs/ui-design.md` |
| `docs/ops/运维手册.md` | `content/docs/ops-guide.md` |
| `docs/ops/预发行版.md` | `content/docs/prerelease.md` |
| `docs/ops/语音视频通话服务器配置.md` | `content/docs/call-servers.md` |
| `docs/ops/客户端接入指南.md` | `content/docs/client-guide.md` |
| `docs/architecture/项目组架构与集成.md` | `content/docs/ecosystem.md` |
| `docs/architecture/旧站迁移方案.md` | `content/docs/legacy-migration.md` |
| `docs/architecture/adr/0001-部署拓扑与消息投递.md` | `content/docs/adr-0001-deployment.md` |
| `docs/backend/安全与迁移指南.md` | `content/docs/security-migration-guide.md` |
| `docs/backend/storage-providers.md` | `content/docs/storage-providers.md` |
| `docs/backend/邮件模板.md` | `content/docs/email-templates.md` |
| `docs/backend/email-templates/README.md` | `content/docs/email-templates-readme.md` |
| `docs/plugins/插件开发.md` | `content/docs/plugin-guide.md` |
| `docs/legal/README.md` | `content/docs/legal-readme.md` |
| `docs/collaboration/Git开发与提交规范.md` | `content/docs/git-workflow.md` |
| `docs/collaboration/代码审查技能.md` | `content/docs/code-review-skills.md` |
| `server/README.md` | `content/docs/server-readme.md` |
| `web/README.md` | `content/docs/web-readme.md` |
| `website/README.md` | `content/docs/website-readme.md` |

脚本会把中文源覆盖到 `public/content/docs/`，并检查 `content/docs/en/` 的英文译本是否落后于中文源（落后只提示，不覆盖——英文需人工修订）。新增文档时三处一起改：`docs/` 源文件、两个 sync 脚本的映射表、`DocsView.vue` 的 `DOCS` 表；改完运行 `node website/scripts/check-docs-sync.mjs` 校验映射、镜像与死链（CI 门禁）。

## 文档站交互

`/docs/:file` 不只是渲染 Markdown。运维手册、接口规格这类上千行的文档只靠浏览器 Ctrl+F 读不动，所以补了四件事——全部在 `DocsView.vue` 内，不引第三方库：

| 能力 | 做法 |
| --- | --- |
| 本页目录 | 正文落地后从 `h2` / `h3` 生成；≥1360px 固定在右侧（`position: sticky`），窄屏收成可折叠的「本页目录」（内部限高滚动），滚动时按视口顶部触发带高亮当前小节，都不在带内时保留上一项（滚到长小节底部高亮不会消失） |
| 标题锚点 | 每个 `h2` / `h3` 生成稳定 id：中文保留原字、标点折成 `-`、重名追加序号；hover 或键盘聚焦才显示 `#`，不占正文宽度。`/docs/design.md#3-整体架构` 这类链接可直接分享；带锚点直开文档时，正文异步落地后补一次定位（路由 `scrollBehavior` 跑在正文之前，拿不到元素） |
| 代码复制 | 每个 `pre` 右上角浮出「复制代码」，走 `navigator.clipboard`，2.2 秒后回落；结果同时写进 `role="status"` 供读屏，触屏（`@media (hover: none)`）常显按钮 |
| 侧栏筛选 | 按标题 / 描述 / 文件名即时过滤，命中为空的分组连标题一起隐藏；无匹配时给一句「没有匹配的文档」 |

> 目录、id 与复制按钮都在 DOMPurify 净化**之后**用 `DOMParser` 改 DOM，不拼 HTML 字符串，也不把未净化内容交给 `v-html`。改这块时别把顺序倒过来。

## 插件与 Agent 市场

- 单一真源在仓库 `plugins/examples/` 与 `plugins/agents.json`；由 `node scripts/sync-plugins.mjs` 生成 `public/content/plugins/` 的副本、`index.json` 与 `agents.json`。**不要手改生成物**，CI 用 `node scripts/sync-plugins.mjs --check` 校验漂移。
- 当前可下载插件（9 个）：`weather` / `dice` / `word-count` / `conv-stats` / `search-kit` / `page-kit` / `ai-chat` / `power-kit` / `markdown-demo`；`server-hello.plugin.json` 是管理员服务端插件清单，不进市场。
- 新增示例插件：源码写进 `plugins/examples/` → 跑 `node scripts/sync-plugins.mjs` → 在 `src/views/PluginsView.vue` 的 `PLUGINS` 表补中英文案（名称 / 版本 / 权限自动取自 manifest）。
- Agent 区读取 `agents.json`，生成 `/app/chat?agent-name=&agent-prompt=` 深链；深链只预填管理弹窗元数据，不自动创建或安装代码。

## 桌面客户端下载页（`/download`）

- **版本与地址集中在 `src/links.ts`**：`DESKTOP_VERSION`（当前 `V0.2.0`）、`DESKTOP_REPO`、`DESKTOP_RELEASE`、`DESKTOP_DOWNLOAD_BASE`。客户端发新版本时只改 `DESKTOP_VERSION`，安装包文件名（`Modern-chat-Desktop_{系统}_{架构}_{版本}`）与下载地址都由它派生；若资产命名规则变化，同步改 `src/lib/desktopClient.ts` 的 `DESKTOP_ASSETS` 表（含体积）。
- **系统识别**：`detectPlatform()` 从 UA / `navigator.platform` / `userAgentData.platform` 判断 Windows、macOS、Linux 与 x86_64 / arm64；手机、平板、ChromeOS 等判定为不支持，页面只显示「前往发布页查看 →」并指向 `DESKTOP_RELEASE`。macOS 的 UA 区分不了 Apple Silicon 与 Intel，先按 arm64 推断，Chromium 下再用 `getHighEntropyValues()` 纠正，页面上另有架构切换按钮。
- **自动测速**：`probeRoute()` 对直连 GitHub 与两个加速代理（`gh-proxy.com`、`ghproxy.net`）并发发 `no-cors` 请求，收到响应头即中止并记录耗时，取最短的线路；全部失败回退直连。GitHub Release 与多数代理不带 CORS 头，读不到响应体，所以比的是首字节延迟（含 DNS / TLS / 302），也不会真的把安装包下载两遍。
- **开始下载**：测速完成后主按钮变为「下载 {Windows/macOS/Linux} 版本」，点击用隐藏 `<a>` 触发浏览器下载；页面同时保留「直连下载 / 加速下载 / 发布页」三个兜底入口，以及全部 6 组安装包 + 7z 便携包表格。
- 该页是前端路由，**服务器必须有 history fallback**（`try_files $uri $uri/ /index.html`），否则直接访问 `/download/` 会 404；上线后用 `curl -I https://<域名>/download/` 确认返回 200。

## 版本号

版本号集中在 `src/links.ts` 的 `VERSION`（产品版本，当前 `0.19.0`）与 `DESKTOP_VERSION`（桌面客户端版本，当前 `V0.2.0`），导航与页脚引用 `VERSION`。发版时与 `web/`、`website/package.json` 一起改，`sh scripts/check-version.sh` 会校验（基准是 `CHANGELOG.md` 最新正式版本，同时校验 `links.ts` 与两个 `package.json` / `package-lock.json`）；`DESKTOP_VERSION` 不参与该校验。

## 部署

```bash
cd website && npm run build
# 把 website/dist 交给 nginx
```

history 路由需要 fallback，否则刷新 `/docs`、`/download/` 会 404。文档正文由前端 `fetch('content/docs/*.md')` 读取，**若站点配置里有「禁止访问敏感文件」之类的正则（宝塔面板默认就有，大小写不敏感地匹配 `CHANGELOG.md`、`README.md`、`LICENSE` 等）**，它会把 `/content/docs/changelog.md`、`/content/docs/*-readme.md` 以及 `/docs/changelog.md` 这类 URL 一并拦成 404（表现为文档页「文档加载失败」、刷新 404），必须用 `^~` 前缀块绕开：

```nginx
location / {
    root /var/www/modernchat-site;
    try_files $uri $uri/ /index.html;
}

# 文档镜像（公开内容）：^~ 前缀优先于正则 location，绕开敏感文件拦截
location ^~ /content/docs/ {
    default_type text/plain;
    charset utf-8;
    charset_types text/plain text/markdown;
    try_files $uri =404;
}

# 文档站路由：/docs/changelog.md 等以敏感文件名结尾，同样要绕开正则
location ^~ /docs {
    try_files $uri $uri/ /index.html;
}
```

## 设计约定

官网与产品界面（`web/`）共用同一套语言：**7 档字号、4 档圆角 + 胶囊、三档动效、三级阴影**。改样式前先读 `src/styles/tokens.css`。

| 项 | 约定 |
|---|---|
| 颜色 | 一律走令牌（`--brand` / `--ink*` / `--bg*` / `--line*`），**组件里不写死色值**。实底按钮用 `--brand-solid`，文字/图标用 `--brand`——暗色下两者取值不同，白字压在亮蓝上对比度不够 |
| 字号 | 只用 `--fs-100` … `--fs-900`（官网比产品多两档展示级） |
| 圆角 | 只用 `--r-sm/md/lg/xl/pill` |
| 动效 | 只用 `--dur-*` 与 `--ease-out`（`cubic-bezier(0.22,1,0.36,1)`），不写裸 `ease-out`；`prefers-reduced-motion` 下全部降为 1ms |
| 主题 | 与主站共用 `localStorage.mc_theme` 与 `<html theme-mode>`，导航右上角可切换；产品预览默认跟随站点亮暗，用户点预览里的主题按钮后转为手动 |
| 图标 | 全部内联 SVG（`UiIcon.vue`），**不用 emoji 当图标**——emoji 在不同系统上字形差异大，且无法随文字色变化 |
| 代码块 | 固定深色，不随主题；示例代码里的注释也要走 i18n，否则英文页里会出现中文注释 |
| 图标文件 | `public/favicon.ico` 是 `web/public/favicon.ico` 的副本，换图标时两处一起换 |

> 排查暗色问题的经验：某块内容"看不见"，通常是写了硬编码的浅色背景或深色文字；换成 `var(--bg)` / `var(--ink*)` 即可。

## 说明

- **路由用 history 模式**：首页的 `#capabilities` 等锚点才能正常工作；代价是需要上面的 nginx fallback。若只能纯静态托管（无 rewrite），把 `src/router.ts` 的 `createWebHistory` 改成 `createWebHashHistory`。
- **文案里不能出现裸 `@`**：`vue-i18n` 把 `@` 当 linked message、`|` 当 plural、`{}` 当插值，写错会在渲染期抛 `SyntaxError` 并让整页白屏。需要字面 `@`（如 `@某人`）请写 `{'@'}`。`src/i18n/index.ts` 在 dev 下会把所有消息编译一遍，出错直接打 console。
- **文档页的左右留白**：`.doc` 位于 `.mc-container` 之上，只许写 `padding-block`；写成 `padding` 简写会把容器的 `padding-inline`（gutter）冲成 0，正文和标题直接贴屏幕边。
- **体积**：JS 249 KB（gzip 90 KB）、CSS 38 KB（gzip 8 KB）。
