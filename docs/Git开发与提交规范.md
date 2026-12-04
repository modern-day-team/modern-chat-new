# Git 开发与提交规范

本规范是 ModernChat 项目组所有仓库的开发与提交基线。核心仓库 `Modernchat-new` 以 `main` 为唯一交付分支；SSO / Hub / mobile / desktop 等组件仓库可独立部署，也可与核心联合，联合时以核心仓库的接口、协议与文档为真源。

> 历史文档中的 Gitee 引用仅作背景。Gitee 旧仓库已全部关闭，**唯一权威远端是 GitHub**。

## 1. 远端与分支

- 唯一远端：`origin` → `https://github.com/modern-day-team/modern-chat-new.git`，本地 `main` 跟踪 `origin/main`，完成后直接 `git push origin main`。
- 主干 `main` 即交付分支，不保留长期功能分支；本仓库不要求 PR，按「完成一个模块即交付」的节奏推进。组件仓库若另有 PR 约定，以各自约定为准，但未合入其交付分支的改动不算交付。
- 每次开始工作前先同步主干：`git fetch origin` 后 `git rebase origin/main`（或 `git pull --rebase`），不在过期 `main` 上堆提交。
- 禁止向 `main` 强推（`git push --force`）、禁止 `reset --hard` 改写已推送历史。确需回滚用 `git revert`，并说明原因。

## 2. 开发循环

1. 明确任务与验收口径，先读对应文档真源（见 §4）。
2. 小步实现：一个提交只做一件事，不把无关重构塞进功能提交。
3. 按 §5 自检，确保提交后代码可直接运行。
4. 按 §4 在同一次提交内更新文档与 `CHANGELOG.md`。
5. 显式 `git add <路径>` → `git commit` → `git push origin main`。**每完成一个模块自动执行，无需等用户提醒**。
6. 推送后用 `git status --short --branch` 确认工作区干净、与远端同步。

若工作区存在非本次任务产生的改动，必须按路径显式 `git add`，不要 `git add -A` 一把梭。

## 3. 提交信息

采用 Conventional Commits + 中文描述：

```
<type>(<scope>): <中文描述>
```

| type | 用途 |
|---|---|
| `feat` | 新功能 |
| `fix` | 修复缺陷 |
| `docs` | 仅文档变更 |
| `refactor` | 不改变行为的重构 |
| `perf` | 性能优化 |
| `test` | 测试增补或调整 |
| `build` | 构建 / 依赖变更 |
| `ci` | CI 配置变更 |
| `chore` | 杂项维护 |
| `revert` | 回滚先前提交 |

- `scope` 用模块名：`server`、`web`、`website`、`docs`、`plugins`、`scripts`、`deploy`、`contracts`；跨模块改动可省略。
- 破坏性变更用 `!` 标记，例如 `feat(api)!: 移除旧版令牌参数`，并在正文写明迁移方式。
- 描述用中文、祈使语气，说清「做了什么」，不写 `update`、`fix bug` 这类空话。
- 需要解释动机或影响面时写正文；正文与标题空一行。

示例：

```
feat(web): 消息图片支持点击查看大图
fix(server): 修复令牌重置链接写入日志
docs(ops): 补充 SES 地域配置说明
refactor(server): 好友域业务规则归位 service 内核
```

## 4. 文档与代码同提交

用户不看提交记录，**文档是了解功能变更的唯一窗口**。涉及下列变化时，必须在同一次提交内同步文档：

| 变化 | 必须更新的文档 |
|---|---|
| 架构 / 取舍 / 实施记录 | `docs/设计文档.md`（含 §13） |
| 接口字段 / 校验 / 错误码 | `docs/后端需求规格.md`（**先改文档，再改代码**），并同步 `web/src/types/proto.ts` 与 `contracts/` 金样本 |
| 前端结构 / 交互 / 信息架构 | `docs/前端技术方案.md`、`docs/UI设计方案.md` |
| 环境变量 / 部署 / 运维 / FAQ | `docs/运维手册.md` |
| 用户可见功能增量 | `CHANGELOG.md` 的 `[未发布]` 段 |
| 开发流程 / 提交规范 / 协同约定 | 本文档 |

补充约定：

- 改完 `docs/` 中文源后，运行 `website/scripts/sync-docs.ps1`（Windows）或 `website/scripts/sync-docs.sh` 同步官网中文镜像；脚本会提示需要人工修订的英文镜像，`website/public/content/docs/en/` 必须对应更新。
- `website/public/content/docs/` 中文副本是生成物，**不要手改**。新增文档要同时改三处：`docs/` 源文件、两个 sync 脚本的映射表、`website/src/views/DocsView.vue` 的 `DOCS` 与 `LINK_MAP` 表。
- 插件市场同理：`public/content/plugins/` 与 `index.json` 由 `node scripts/sync-plugins.mjs` 从 `plugins/examples/` 生成，CI 用 `--check` 校验漂移。

## 5. 提交前自检

通用：

- `git diff --check` 无空白错误；确认无 `.env`、私钥、token、日志、构建产物入库。
- `AGENTS.md`、`.agent/`、`CODEBUDDY.md` 等 AI 本地规则文件只留在本地，**永不进远端**。
- 涉及接口时确认 REST 形状、WS 帧、状态码与文案已按 §4 同步。

后端（`server/`）：

```
gofmt -l .
go vet ./...
go test ./...
# 有本机 MySQL 时再跑：go test -tags integration ./test/
```

前端（`web/`）：

```
npm run type-check
npx oxlint . && npx eslint .
npm test
npm run build        # 涉及构建产物或发布时
```

注意：`npm run lint` 两个子脚本都带 `--fix`，会直接改写源码；提交前只检查用上面的 `npx` 命令。

官网（`website/`）：

```
npm run type-check
npx oxlint . && npx eslint .
npm run build
```

版本与一致性：

```
sh scripts/check-version.sh
node scripts/sync-plugins.mjs --check
powershell -File website/scripts/sync-docs.ps1   # 中文文档改过时
```

改过 `web/src/types/proto.ts` 或 `contracts/` 金样本时，还要同步各组件仓库副本与 `.sha256` 指纹（见 `contracts/README.md`）。

## 6. 禁止事项

- 不提交凭据、私钥、`.env`、`*.log`、`node_modules/`、`dist/`、`dist-release/`。
- 不手改官网文档中文副本与插件市场副本（见 §4）。
- 不把底层英文错误直接回显给客户端；错误统一 `{"error": "<中文消息>"}`。
- 不绕开设计令牌写死颜色 / 圆角 / 动效；不使用 `v-html`；消息图片不加 `loading="lazy"`。
- 不在 `main` 上强推、改历史或提交未自检的代码。
- 不把 AI 本地规则文件提交到远端。
- 不新增无迁移文件的占位版本号（如 0028–0030；历史编号是旧站升级脚本记录）。

## 7. 协同与发版

- 核心项目的接口 / 协议 / 文档是真源；组件项目改造应服务于核心，但必须保留独立部署能力：标准 REST / WS / JWT / OAuth 口径、凭据与配置数据化、特化逻辑放 adapter，不引入硬耦合。
- 跨仓库契约变更：先改 `contracts/` 金样本与 `web/src/types/proto.ts`，再同步各组件副本与指纹，最后各仓库分别按本规范提交。
- 版本号基准是 `CHANGELOG.md` 最新正式版本，需同步 `web/package.json`、`website/package.json`（含 lock）与 `website/src/links.ts` 的 `VERSION`，`scripts/check-version.sh` 校验。
- 发版顺序：打 `vX.Y.Z` tag → 打包 → 上传 GitHub Release 附件（需登录操作）。Windows 打包只用 PowerShell + 系统自带 `tar.exe` / `Get-FileHash`，不要用 bash / WSL。

## 8. AI 协作约定

- AI 完成一个模块后自动 `git add` → `commit` → `push`，无需用户提醒。
- 文档与代码必须在同一次提交内更新；用户可见增量必须写入 `CHANGELOG.md [未发布]`。
- 非本次任务的未提交改动不碰，按路径显式 `git add`。
- AI 本地规则文件只留本地，不提交、不推送。
- 本仓库不自行合并分支；需要合并或回滚时先说明方案，由用户确认后再执行。
