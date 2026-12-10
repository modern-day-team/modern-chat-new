# 贡献指南

感谢你愿意为 ModernChat 贡献代码、文档、插件或反馈。本指南说明本地开发、分支与提交约定、代码规范、测试要求与 PR 流程，适用于仓库中的 `server/`、`web/`、`website/`、`docs/`、`plugins/` 与 `scripts/`。

参与前请先阅读 [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md)。安全问题请按 [`SECURITY.md`](SECURITY.md) 私密报告，**不要**开公开 Issue。

## 可以贡献什么

- 缺陷修复、性能优化、可访问性与兼容性改进；
- 新功能与插件能力（先开 Issue 讨论设计，避免大改后返工）；
- 文档、示例、中文 / 英文文案与翻译修正；
- 插件示例（`plugins/examples/`）与官网插件市场条目；
- 测试补充、CI 与构建脚本改进。

## 环境准备

| 依赖 | 版本 / 说明 |
| --- | --- |
| Go | 1.26+（以 `server/go.mod` 为准） |
| Node.js | `^22.18.0 || >=24.12.0`（以 `web/package.json` 的 `engines` 为准） |
| MySQL | 8.0+，本地开发必需；库名默认 `modernchat` |
| Redis | 可选；未配置时限流自动降级为内存 |
| Docker | 可选；用于一键起 MySQL + 后端 |

首次开发先看这些文档：

- 接口与字段：[`docs/backend/后端需求规格.md`](docs/backend/后端需求规格.md)
- 架构与取舍：[`docs/architecture/设计文档.md`](docs/architecture/设计文档.md)
- 前端结构与性能坑：[`docs/frontend/前端技术方案.md`](docs/frontend/前端技术方案.md)
- UI 令牌与动效：[`docs/frontend/UI设计方案.md`](docs/frontend/UI设计方案.md)
- 部署与排障：[`docs/ops/运维手册.md`](docs/ops/运维手册.md)

## 本地启动

```bash
# 后端（:8080）
cd server
cp .env.example .env          # 填 DB_DSN 与 JWT_SECRET
go run ./cmd/server           # 开发模式自动 AutoMigrate 建表

# 前端（:5173，已代理 /api /uploads /ws 到 :8080）
cd web
npm install
npm run dev

# 官网（:5174，可选）
cd website
npm install
npm run dev
```

使用 Docker 起 MySQL + 后端时，先按 `docker-compose.yml` 的要求设置 `MYSQL_ROOT_PASSWORD` 与 `JWT_SECRET`，再执行 `docker compose up -d --build`。更完整的部署方式见 [README「快速开始」](README.md#快速开始)。

## 分支与提交

`main` 为受保护分支，**不要直接向 `main` 推送**。每项改动使用短生命周期分支：

- 外部贡献者：先 Fork，再在 Fork 中建分支并提交 PR；
- 组织成员：从最新 `origin/main` 建分支，直接推送到 `origin`。

分支命名使用 kebab-case，带作用域：

```text
feat/web-message-search
fix/server-upload-auth
docs/api-pagination
hotfix/login-redirect
```

开工前与提交前保持同步：

```bash
git fetch origin
git rebase origin/main
```

提交信息使用 [Conventional Commits](https://www.conventionalcommits.org/zh-hans/)，**描述用中文**：

```text
feat(web): 会话列表支持按未读筛选
fix(server): 修正上传接口的 MIME 校验
docs(api): 补充消息搜索分页字段
feat(server)!: 调整 WS 鉴权帧格式

BREAKING CHANGE: 旧客户端需同步升级，迁移说明见……
```

常用 scope：`server`、`web`、`website`、`docs`、`ops`、`plugins`、`ci`。破坏性变更在类型后加 `!`，并在正文写清迁移方式。

一次提交只做一件事；不要把无关重构、格式化、依赖升级混进同一个 PR。

**禁止提交**：`.env` 等本地配置、任何密码 / 令牌 / 私钥 / 服务器地址、`node_modules/`、`dist/`、构建产物与个人 IDE 配置。仓库开启 LF 约束（见 `.gitattributes`），Windows 下请让 git 自动转换。

## 代码约定

### 后端（`server/`）

- 分层保持 `handler → store`；handler 只做参数校验、鉴权与响应，数据访问放 `store`。
- JSON 字段一律 camelCase；时间用 ISO 8601 UTC；错误统一 `{"error": "<中文消息>"}`，401 触发前端跳登录。
- **日志永不记录**密码、令牌、消息正文；登录失败只记录用户名与 IP。
- 改接口时先改 [`docs/backend/后端需求规格.md`](docs/backend/后端需求规格.md)，再同步 `server/` 与 `web/src/types/proto.ts`；REST 形状与错误码保持一致。
- 改表结构要同时处理开发与生产：AutoMigrate 的 model 与 `server/migrations/` 版本化 SQL 都要更新。
- 列表接口无数据返回 `[]`，不要返回 `null`。

### 前端（`web/`）

- 颜色、圆角、动效走设计令牌（`--td-*` / `--mc-*`），不要写死色值；动效只动 `transform` / `opacity`，尊重 `prefers-reduced-motion`。
- 消息正文用 `{{ }}` 插值，全项目**禁用 `v-html`**。
- 消息流图片不要加 `loading="lazy"`（虚拟列表依赖测量高度）。
- 新控件优先复用 / 扩展 `components/ui/Ui*`，不要引入新的组件库。
- 新增文案必须同时更新 `src/i18n/zh-CN.ts` 与 `en-US.ts`。
- UnoCSS 的 `/alpha` 对 CSS 变量无效，淡色用 `*-soft` / `*-line` 档位；自研按钮加 `border-none`。

### 官网与文档（`website/`、`docs/`）

- 文档真源在仓库根 `docs/`；`website/public/content/docs/` 的中文镜像由 `website/scripts/sync-docs.ps1`（或 `.sh`）生成，**不要手改**。
- 新增文档要三处一起改：`docs/` 源文件、两个 sync 脚本的映射表、`DocsView.vue` 的 `DOCS` / `LINK_MAP`；英文镜像 `website/public/content/docs/en/` 需手动对应更新。
- 插件市场单一真源是 `plugins/examples/` 的 manifest；`website/public/content/plugins/` 与 `index.json` 由 `node scripts/sync-plugins.mjs` 生成，**不要手改**。新增示例插件时同步补 `PluginsView.vue` 的中英文案。
- 静态资源不要放在与路由同名的目录（`/docs`、`/plugins` 是前端路由）。
- vue-i18n 文案中的字面 `@`、`|`、`{}` 是特殊字符，按官网现有写法转义。

### 插件（`plugins/examples/`）

- 遵循 [`docs/plugins/插件开发.md`](docs/plugins/插件开发.md) 的 manifest 与权限模型，按最小权限申请。
- 不读取 JWT、localStorage 中的登录态或未授权数据；不发起与声明能力无关的网络请求。
- 示例插件要能在官网「一键装进应用」的深链流程中被正确预填。

### 文档与变更记录

- 接口先文档后代码；功能 / 架构改动进 `docs/architecture/设计文档.md`，前端结构进 `docs/frontend/前端技术方案.md`，配置与部署进 `docs/ops/运维手册.md`。
- 用户可见的新增 / 修复 / 安全加固写入 [`CHANGELOG.md`](CHANGELOG.md) 的 `[未发布]` 段。
- 文档与代码放在**同一次提交 / 同一个 PR**。

## 测试与自检

提交 PR 前请在本地跑完对应部分的检查。CI 会重复这些检查，未通过不会合并。

### 后端

```bash
cd server
gofmt -l .                 # 应无输出
go vet ./...
go test ./...
go test -race ./...        # CI 同款
```

集成测试需要本机 MySQL（读取 `.env` 的 `DB_DSN`）：

```bash
cd server
go test -tags integration ./tests/integration/ -count=1
```

> 集成测试连不上 MySQL 时会 `t.Skip`，`go test` 仍显示 `ok`，看起来通过实际没跑。要真实覆盖率，在 `server/` 目录执行 `../scripts/coverage.sh`。

### 前端

```bash
cd web
npm run type-check
npm test                       # vitest（已配置 --pool=forks）
npx oxlint . && npx eslint .   # 只检查；不要用 npm run lint，它会 --fix 改写源码
node scripts/audit-tokens.mjs
npm run build                  # UI 改动请确认构建通过
```

### 官网

```bash
cd website
npm run type-check
node scripts/check-i18n.mjs
npx oxlint . && npx eslint .
npm run build
```

### 仓库级一致性

```bash
sh scripts/check-version.sh             # 版本号一致（以 CHANGELOG 最新正式版为准）
node scripts/sync-plugins.mjs --check   # 插件市场副本无漂移
node scripts/check-contracts.mjs --check
node website/scripts/check-docs-sync.mjs
```

## Pull Request 流程

1. 开 PR 前先 rebase 到最新 `origin/main`，确保 CI 基于最新代码运行。
2. PR 标题使用与提交信息一致的 Conventional Commits 格式；描述写清：
   - **改了什么、为什么**；
   - **如何验证**（命令、测试、截图或录屏）；
   - 关联 Issue（`Closes #123`）；
   - 破坏性变更与迁移步骤；
   - 涉及 UI 时附亮色 / 暗色截图，涉及接口时附字段变更说明。
3. 一个 PR 聚焦一个主题；改动较大时先开 Draft PR 或 Issue 对齐设计。
4. 仓库启用了自动审查与自动合并：审查门禁（Gatekeeper）与 CI（后端、前端、官网、版本一致性、CodeQL）全绿后，由机器人以 Squash 方式合并。维护者通常不会手动改写你的提交，PR 标题会成为最终提交信息。
5. 审查中的修改请追加提交，合并前无需强行压成一个（Squash 会处理）。不要对已被审查的共享分支做强制推送，除非确有必要并提前说明。
6. 若 CI 失败，请先本地复现并修复；确实与改动无关的环境问题，在 PR 中说明。

## 许可证

本项目使用 [Apache License 2.0](LICENSE)。你提交的贡献将按同一许可证授权（参见 Apache-2.0 第 5 条）；请在提交前确认你有权提交相关代码与素材。

---

再次感谢你的贡献。遇到流程问题可以开 Discussion 提问；安全问题请走私密渠道。