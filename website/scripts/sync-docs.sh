#!/usr/bin/env bash
# ============================================================
# 同步仓库文档 → website/public/content/docs/（中文副本，Vite 会原样拷进 dist）
# 注意：不放 public/docs/ —— 会与前端路由 /docs/:file 撞路径，刷新会变成裸 Markdown
# 用法：在仓库根目录执行  bash website/scripts/sync-docs.sh
# - 中文副本直接覆盖拷贝（仓库文档是唯一真源）
# - 英文译本无法自动生成：若中文源比 en/ 译本新，仅提示需要人工修订
# ============================================================
set -e
cd "$(dirname "$0")/../.."   # 仓库根

declare -A MAP=(
  ["README.md"]="getting-started.md"
  ["CHANGELOG.md"]="changelog.md"
  ["docs/ops/客户端接入指南.md"]="client-guide.md"
  ["docs/architecture/项目组架构与集成.md"]="ecosystem.md"
  ["docs/collaboration/Git开发与提交规范.md"]="git-workflow.md"
  ["docs/collaboration/代码审查技能.md"]="code-review-skills.md"
  ["docs/backend/邮件模板.md"]="email-templates.md"
  ["docs/backend/email-templates/README.md"]="email-templates-readme.md"
  ["docs/architecture/旧站迁移方案.md"]="legacy-migration.md"
  ["docs/architecture/设计文档.md"]="design.md"
  ["docs/architecture/adr/0001-部署拓扑与消息投递.md"]="adr-0001-deployment.md"
  ["docs/backend/后端需求规格.md"]="api-spec.md"
  ["docs/backend/API文档.md"]="api-reference.md"
  ["docs/backend/RESTful规范.md"]="restful.md"
  ["docs/frontend/前端技术方案.md"]="frontend-guide.md"
  ["docs/ops/运维手册.md"]="ops-guide.md"
  ["docs/ops/预发行版.md"]="prerelease.md"
  ["docs/ops/语音视频通话服务器配置.md"]="call-servers.md"
  ["docs/backend/安全与迁移指南.md"]="security-migration-guide.md"
  ["docs/backend/storage-providers.md"]="storage-providers.md"
  ["docs/frontend/UI设计方案.md"]="ui-design.md"
  ["docs/plugins/插件开发.md"]="plugin-guide.md"
  ["docs/legal/README.md"]="legal-readme.md"
  ["server/README.md"]="server-readme.md"
  ["web/README.md"]="web-readme.md"
  ["website/README.md"]="website-readme.md"
)

DST="website/public/content/docs"
EN="$DST/en"
mkdir -p "$EN"

stale=()
for src in "${!MAP[@]}"; do
  dst="${MAP[$src]}"
  cp "$src" "$DST/$dst"
  echo "copied  $src -> $DST/$dst"
  # 英文译本过期检测
  if [ ! -f "$EN/$dst" ]; then
    stale+=("$dst (missing EN)")
  elif [ "$src" -nt "$EN/$dst" ]; then
    stale+=("$dst (older than $src)")
  fi
done

echo ""
if [ ${#stale[@]} -eq 0 ]; then
  echo "OK: all EN translations are up to date."
else
  echo "ATTENTION: ${#stale[@]} EN translation(s) need manual revision:"
  for s in "${stale[@]}"; do echo "  - $EN/$s"; done
  echo "Edit the files under $EN/ to match the updated Chinese docs, then commit."
fi
