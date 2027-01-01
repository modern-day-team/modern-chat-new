# ============================================================
# 同步仓库文档 → website/public/content/docs/（中文副本，Vite 会原样拷进 dist）
# 注意：不放 public/docs/ —— 那会与前端路由 /docs/:file 撞路径，
# 静态服务器会优先返回 .md 原文，刷新文档页就变成"裸 Markdown"。
# 用法：在仓库根目录执行  .\website\scripts\sync-docs.ps1
# - 中文副本直接覆盖拷贝（仓库文档是唯一真源）
# - 英文译本无法自动生成：若中文源比 en/ 译本新，仅提示需要人工修订
# ============================================================
$ErrorActionPreference = 'Stop'
$root = (Get-Item $PSCommandPath).Directory.Parent.Parent.FullName   # scripts → website → 仓库根
Set-Location $root

$map = [ordered]@{
  'README.md'             = 'getting-started.md'
  'CHANGELOG.md'          = 'changelog.md'
  'docs/ops/客户端接入指南.md'  = 'client-guide.md'
  'docs/architecture/项目组架构与集成.md' = 'ecosystem.md'
  'docs/collaboration/Git开发与提交规范.md' = 'git-workflow.md'
  'docs/collaboration/代码审查技能.md'   = 'code-review-skills.md'
  'docs/backend/邮件模板.md'       = 'email-templates.md'
  'docs/backend/email-templates/README.md' = 'email-templates-readme.md'
  'docs/architecture/旧站迁移方案.md'   = 'legacy-migration.md'
  'docs/architecture/设计文档.md'       = 'design.md'
  'docs/architecture/adr/0001-部署拓扑与消息投递.md' = 'adr-0001-deployment.md'
  'docs/backend/后端需求规格.md'   = 'api-spec.md'
  'docs/backend/API文档.md'        = 'api-reference.md'
  'docs/backend/RESTful规范.md'    = 'restful.md'
  'docs/frontend/前端技术方案.md'   = 'frontend-guide.md'
  'docs/ops/运维手册.md'       = 'ops-guide.md'
  'docs/ops/预发行版.md'       = 'prerelease.md'
  'docs/ops/语音视频通话服务器配置.md' = 'call-servers.md'
  'docs/backend/安全与迁移指南.md'  = 'security-migration-guide.md'
  'docs/backend/storage-providers.md' = 'storage-providers.md'
  'docs/frontend/UI设计方案.md'     = 'ui-design.md'
  'docs/plugins/插件开发.md'       = 'plugin-guide.md'
  'docs/legal/README.md'  = 'legal-readme.md'
  'server/README.md'      = 'server-readme.md'
  'web/README.md'         = 'web-readme.md'
  'website/README.md'     = 'website-readme.md'
}

$dst = 'website/public/content/docs'
$en  = Join-Path $dst 'en'
New-Item -ItemType Directory -Force -Path $en | Out-Null

$stale = @()
foreach ($src in $map.Keys) {
  $name = $map[$src]
  Copy-Item $src (Join-Path $dst $name) -Force
  Write-Host "copied  $src -> $dst/$name"

  $srcFile    = Get-Item $src
  $enFile     = Join-Path $en $name
  if (-not (Test-Path $enFile)) {
    $stale += "$name (missing EN)"
  } elseif ((Get-Item $enFile).LastWriteTime -lt $srcFile.LastWriteTime) {
    $stale += "$name (older than $src)"
  }
}

Write-Host ''
if ($stale.Count -eq 0) {
  Write-Host 'OK: all EN translations are up to date.' -ForegroundColor Green
} else {
  Write-Host ("ATTENTION: {0} EN translation(s) need manual revision:" -f $stale.Count) -ForegroundColor Yellow
  $stale | ForEach-Object { Write-Host "  - $en/$_" }
  Write-Host "Edit the files under $en/ to match the updated Chinese docs, then commit."
}
