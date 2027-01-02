# 预发行版（自动预发布）

> 权威范围：PR 合并进 `main` 自动发布的 GitHub Pre-release 的版本号、触发路径、编号分配、产物、使用与排障。正式发版流程见《[运维手册](运维手册.md)》与 `.github/workflows/release.yml`。

## 定位

- 每次 PR 合并进 `main` 自动发布一个 GitHub Pre-release，供测试环境验证本次合并，不需要等下一次正式发版。
- 预发行版**只用于测试**：标记 `prerelease=true`，不写回 `package.json` / `package-lock.json` / `website/src/links.ts`，不改变 `CHANGELOG.md` 最新正式版本基准。
- 更新通道：后台「在线更新」支持「稳定版 / 尝鲜版」两个通道。**稳定版**（默认）与 `scripts/install.sh` 默认 `RELEASE_TAG=latest` 只认 GitHub `/releases/latest`（最新正式版）；**尝鲜版**（`beta`）从 Release 列表取最新预发行版（与最新正式版中版本号最高者，同主体版本下预发行版更新），自动更新（`AUTO_UPDATE`）跟随所选通道。
- 正式版仍由推送 `vX.Y.Z` tag 触发 `.github/workflows/release.yml`；`release.yml` 忽略含 `-` 的预发行 tag。

## 版本号与产物

| 项 | 规则 |
|---|---|
| tag | `v<稳定版本号>-pre.<NNN>`，如 `v0.16.0261226-pre.000` |
| 稳定版本号 | 取合并提交上 `CHANGELOG.md` 最新正式条目（`## [x.y.z]`，跳过「未发布」） |
| 预发布编号 | `pre.` 后三位数字，从 `000` 开始按同一稳定版递增；`CHANGELOG.md` 定版到新稳定版后重新从 `pre.000` 开始 |
| 扫描范围 | 仅统计 `refs/tags/v<稳定版>-pre.<纯数字>`；其它后缀不参与编号 |
| 附件 | `modernchat-<tag>-linux-amd64.tar.gz`、`...-arm64.tar.gz` 与各自 `.sha256`（与正式版同构） |
| Release 标题 | 固定为 tag 本身（不附加 PR 标题） |
| Release 说明 | 合并提交、基线正式版、对比链接、测试环境安装 / 更新命令（不含 PR 标题 / 作者 / 链接） |

产物由 `scripts/package-release.sh "$TAG"` 生成：前端构建产物 + 注入版本号的后端二进制 + 迁移 SQL + nginx 模板 + 更新脚本；二进制版本即预发行 tag。同一预发行 tag 还会由 `.github/workflows/docker-publish.yml` 构建 `linux/amd64` + `linux/arm64` 后端镜像并推送 `ghcr.io/modern-day-team/modern-chat-new`（标签 `vX.Y.Z-pre.NNN` / `edge` / `sha-<短哈希>`，不覆盖 `latest`）。

## 触发路径

`.github/workflows/prerelease.yml` 三条互补入口：

| 触发 | 场景 | 行为 |
|---|---|---|
| `workflow_run`（`AI PR Review` completed） | Auto Merge 用 `GITHUB_TOKEN` 合并 PR 后 GitHub 不派生 `push` 工作流，靠这条路径兜住 | 仅 `conclusion == success` 时执行；`resolve` 轮询 PR 状态直到合并（最多 20 分钟）；PR 关闭未合并 / 超时 / 找不到关联 PR 跳过 |
| `push`（`branches: [main]`） | 人工合并或直接推送 `main` | 解析推送提交关联的 PR（无关联 PR 时 `pr` 为空）后发布 |
| `workflow_dispatch` | 手动补发 / 重打 | 仅允许在 `main` 上触发（其它分支直接跳过）；输入 `force=true` 时即使同 tag 已存在也重打 |

流程分两个作业：

1. `resolve`（只读权限）：确定合并提交 SHA（PR `mergeCommit.oid`，缺失回退 `merge_commit_sha`）与 PR 号；`workflow_run` 路径最多轮询 20 分钟。
2. `publish`（`contents: write`）：
   - **检出**：`actions/checkout` 显式 `ref: main` + `fetch-depth: 0`（常量 ref，避免 `workflow_run` 特权作业直接检出事件输出触发 CodeQL `actions/untrusted-checkout/critical`），校验 40 位十六进制 SHA 后 `git checkout --detach "$SHA"` 精确构建合并提交；
   - **读基准版本**：从检出的 `CHANGELOG.md` 解析最新正式版本；
   - **分配编号并预留 tag**：`git ls-remote --tags origin "refs/tags/v<base>-pre.*"` 找同基线最大编号，取 `max+1` 格式化为 `%03d`，用 `gh api -X POST repos/<repo>/git/refs` 原子创建 tag ref 预留；并发撞号时重查递增（最多 8 次）；若已有指向同一合并提交的 tag 则复用；
   - **幂等检查**：同 tag 的 Release 已存在且四个附件齐全 → 跳过（`workflow_dispatch` + `force=true` 除外）；
   - **版本一致性校验**：`sh scripts/check-version.sh`；
   - **打包并发布**：`scripts/package-release.sh "$TAG"` → `gh release create --prerelease`（已存在则 `gh release edit --prerelease` + `gh release upload --clobber`）。

并发与幂等：

- `resolve` 同一 PR 取消旧运行；`publish` 按 PR 号（无 PR 用 SHA）串行，同一 PR 重复触发不会并行构建；不同 PR 并行，编号靠原子创建 tag ref 保证唯一。
- 同一合并提交重跑 / 多次审查成功：复用同 tag；Release 附件齐全则跳过，不完整则重建并覆盖附件。
- 构建失败后 tag 已预留但无 Release：同一 PR 重跑复用该 tag；其它 PR 继续递增（可能出现编号空洞，属正常）。

## 权限与安全边界

- workflow 顶层权限只读（`contents: read` / `pull-requests: read`）；`resolve` 显式只读；只有 `publish` 需要 `contents: write`（创建 tag ref 与 Release）。
- 不引入额外 secret，仅使用 `GITHUB_TOKEN`；`workflow_run` 路径不检出事件输出，防止不可信代码在特权上下文执行。
- `workflow_dispatch` 仅限 `main`；预发行 tag 含 `-`，`release.yml` 的 `if: !contains(github.ref_name, '-')` 会跳过，不会被误当正式版。

## 使用方式

安装指定预发行版（测试环境）：

```bash
RELEASE_TAG=v0.16.0261226-pre.000 bash install.sh
```

后台选择「尝鲜版」通道后，检查更新 / 立即更新 / 自动更新都会取最新预发行版；命令行走指定发行包更新：

```bash
./scripts/update.sh v0.16.0261226-pre.000
```

切回最新正式版：

```bash
./scripts/update.sh          # 不带参数走 /releases/latest，只取正式版
```

手动补发 / 强制重打（仅 `main`）：

```bash
gh workflow run prerelease.yml --ref main
gh workflow run prerelease.yml --ref main -f force=true
```

`force=true` 复用同一合并提交已分配的 tag，重新打包并覆盖上传附件。

## 与正式发版 / 更新通道的隔离

| 入口 | 是否选中预发行版 | 说明 |
|---|---|---|
| `install.sh` 默认 `RELEASE_TAG=latest` | 否 | 查询 GitHub `/releases/latest`，只返回最新正式版 |
| 后台「在线更新」稳定版通道 | 否 | 同源 `/releases/latest` |
| 后台「在线更新」尝鲜版通道 | 是 | 从 `/releases` 列表选最新预发行版（含同主体预发行版优先于正式版）；通道偏好落盘 `DATA_DIR/logs/update-channel` |
| 自动更新（`AUTO_UPDATE`） | 跟随通道 | 稳定版不选预发行版；切到尝鲜版后按预发行版检查并自动升级 |
| `scripts/update.sh` 无参数（发行版模式） | 否 | 同上 |
| 显式指定 tag（`RELEASE_TAG=...` / `./scripts/update.sh <tag>`） | 是 | 仅测试环境使用 |
| `release.yml` 正式发版 | 忽略 | 含 `-` 的 tag 不会进入正式发版 job |
| `scripts/check-version.sh` | 忽略 | 「最新 git tag」提示跳过预发行 tag；基准仍是 CHANGELOG 最新正式版 |

## 排障

| 现象 | 排查 |
|---|---|
| 合并后没有预发行版 | 看 Actions 的 `Pre-release` 运行：`workflow_run` 是否 success、`resolve` 是否跳过（PR 关闭 / 超时 / 找不到 PR）、`publish` 是否被跳过（同 tag 附件已齐全）；必要时手动 `gh workflow run prerelease.yml --ref main` |
| 编号不是期望值 | 只统计 `v<当前稳定版>-pre.<纯数字>`；`CHANGELOG.md` 定版到新稳定版后编号重新从 `pre.000` 开始；旧稳定版的预发行 tag 不影响新基线 |
| 想重打同一个 tag | `gh workflow run prerelease.yml --ref main -f force=true`（覆盖该提交已分配 tag 的 Release 与附件） |
| 预留 tag 后构建失败 | 该 tag 保留指向合并提交；重跑同一 PR 会复用；需要清理时用 `gh release delete <tag> --yes --cleanup-tag`（仅删预发行 tag，勿删正式版） |
| 预发行版出现在稳定版更新里 | 检查该 Release 是否被手动改回 `prerelease=false`、或后台更新通道是否为尝鲜版；稳定版通道只查 `/releases/latest` |
| 流水线日志 | `resolve` 输出 `解析结果：sha=... pr=...`；`publish` 的「分配预发布编号并预留 tag」输出「已预留预发布 tag：<tag> → <sha>」或跳过原因 |

## 相关文件

| 文件 | 作用 |
|---|---|
| `.github/workflows/prerelease.yml` | 预发行版流水线（触发、解析、编号预留、打包、发布） |
| `scripts/package-release.sh` | 双架构发行包构建脚本（正式版 / 预发行版共用） |
| `.github/workflows/release.yml` | 正式发版；跳过含 `-` 的预发行 tag |
| `scripts/check-version.sh` | 版本一致性校验；最新 tag 提示忽略预发行 tag |
| `scripts/install.sh` / `scripts/update-release.sh` | 安装 / 更新到指定 tag（默认 `latest` 不选预发行版） |

## 改工作流时的自检

- 用 `yaml.safe_load` 校验 YAML，并把每个 `run:` 块抽出跑 `bash -n`；
- `${{ }}` 只放 `env:` / `with:` / `if:`，不要直接插入 shell；
- 保持 `actions/checkout` 的 `ref: main` 常量（不要把事件输出 / `needs` 输出直接传给 `ref`），目标提交用校验后的 40 位 SHA `git checkout --detach`；
- 保持顶层 / `resolve` 只读权限，写权限只给 `publish`；
- 改编号规则时同步更新本文档与 `CHANGELOG.md`、README、Git 规范、运维手册、项目组架构及官网英文镜像。
