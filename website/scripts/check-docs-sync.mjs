#!/usr/bin/env node
/**
 * 文档同步自检（CI 用，只读）：
 * 1. sync-docs.ps1 / sync-docs.sh 的映射必须一致；
 * 2. 每个映射源文件存在、中文镜像存在且内容一致（LF 归一化）；
 * 3. 除白名单外，docs/ 下每个 .md 都必须有镜像映射；
 * 4. 镜像目录不能有映射之外的陈旧 .md；
 * 5. Markdown 里引用的 docs/xxx.md 路径必须真实存在。
 */
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'

const ROOT = process.cwd()
const DOCS = join(ROOT, 'docs')
const PUBLIC = join(ROOT, 'website/public/content/docs')
const WHITELIST = new Set([
  'docs/README.md',
  'docs/architecture/content-audit.md',
  'docs/collaboration/插件分发与开发体验.md',
])
// 历史版本归档目录：仅仓库内维护，不镜像官网，免「未映射」检查（仍参与死链扫描）
const ARCHIVE_DIRS = ['docs/changelog/']

const errors = []
const norm = (s) => s.replace(/\r\n/g, '\n').replace(/\r/g, '\n')

function parsePs1() {
  const text = readFileSync(join(ROOT, 'website/scripts/sync-docs.ps1'), 'utf8')
  const map = new Map()
  const re = /^\s*'([^']+)'\s*=\s*'([^']+)'/gm
  for (const m of text.matchAll(re)) map.set(m[1], m[2])
  return map
}

function parseSh() {
  const text = readFileSync(join(ROOT, 'website/scripts/sync-docs.sh'), 'utf8')
  const map = new Map()
  const re = /^\s*\["([^"]+)"\]="([^"]+)"/gm
  for (const m of text.matchAll(re)) map.set(m[1], m[2])
  return map
}

function walk(dir) {
  const out = []
  for (const name of readdirSync(dir)) {
    const p = join(dir, name)
    if (statSync(p).isDirectory()) out.push(...walk(p))
    else out.push(p)
  }
  return out
}

const ps1 = parsePs1()
const sh = parseSh()

if (ps1.size === 0) errors.push('sync-docs.ps1 未解析到映射')
if (sh.size === 0) errors.push('sync-docs.sh 未解析到映射')
for (const [src, dst] of ps1) {
  if (sh.get(src) !== dst) errors.push(`映射不一致：${src} → ps1=${dst} sh=${sh.get(src) ?? '(missing)'}`)
}
for (const src of sh.keys()) {
  if (!ps1.has(src)) errors.push(`sh 多出映射：${src}`)
}

for (const [src, dst] of ps1) {
  const srcPath = join(ROOT, src)
  const dstPath = join(PUBLIC, dst)
  if (!existsSync(srcPath)) {
    errors.push(`源文件不存在：${src}`)
    continue
  }
  if (!existsSync(dstPath)) {
    errors.push(`镜像缺失：${dst}（源 ${src}）`)
    continue
  }
  if (norm(readFileSync(srcPath, 'utf8')) !== norm(readFileSync(dstPath, 'utf8'))) {
    errors.push(`镜像陈旧：${dst} 与 ${src} 不一致，请运行 sync-docs`)
  }
}

for (const file of walk(DOCS).filter((f) => f.endsWith('.md'))) {
  const rel = relative(ROOT, file).replace(/\\/g, '/')
  if (ARCHIVE_DIRS.some((dir) => rel.startsWith(dir))) continue
  if (!ps1.has(rel) && !WHITELIST.has(rel)) errors.push(`文档未映射到官网：${rel}`)
}

const expected = new Set(ps1.values())
for (const name of readdirSync(PUBLIC)) {
  if (!name.endsWith('.md')) continue
  if (!expected.has(name)) errors.push(`镜像目录存在未映射文件：${name}`)
}

const linkRe = /docs\/[^\s)"'<>]+?\.md/g
const checked = new Set()
const scan = [join(ROOT, 'README.md'), join(ROOT, 'CHANGELOG.md'), ...walk(DOCS)]
for (const file of scan) {
  if (!file.endsWith('.md') || !existsSync(file)) continue
  // 历史归档是定版快照：其中的引用按当时口径保留，不做死链检查
  if (ARCHIVE_DIRS.some((dir) => relative(ROOT, file).replace(/\\/g, '/').startsWith(dir))) continue
  const text = readFileSync(file, 'utf8')
  for (const m of text.matchAll(linkRe)) {
    const target = m[0].split('#')[0]
    // 示例占位符（docs/*.md / docs/xxx.md）不是真实链接
    if (target.includes('*') || /(^|\/)xxx\.md$/.test(target)) continue
    if (checked.has(target)) continue
    checked.add(target)
    if (!existsSync(join(ROOT, target))) errors.push(`死链：${relative(ROOT, file)} → ${target}`)
  }
}

// 6. 文档内嵌的一键安装脚本必须与 scripts/ 下的脚本文件逐字一致（防止文档与脚本漂移）
//    标记块格式：<!-- install-script:begin --> 换行 ```bash 换行 ...脚本... 换行 ``` 换行 <!-- install-script:end -->
const SCRIPT_EMBEDS = [
  { doc: 'docs/ops/语音视频通话服务器配置.md', script: 'scripts/install-call-server.sh' },
  { doc: 'website/public/content/docs/en/call-servers.md', script: 'scripts/install-call-server.en.sh' },
]
for (const { doc, script } of SCRIPT_EMBEDS) {
  const docPath = join(ROOT, doc)
  const scriptPath = join(ROOT, script)
  if (!existsSync(docPath) || !existsSync(scriptPath)) {
    errors.push(`内嵌安装脚本：缺少 ${doc} 或 ${script}`)
    continue
  }
  const docText = norm(readFileSync(docPath, 'utf8'))
  const m = docText.match(/<!-- install-script:begin -->\n```bash\n([\s\S]*?)\n```\n<!-- install-script:end -->/)
  if (!m) {
    errors.push(`内嵌安装脚本：${doc} 缺少 install-script 标记块`)
    continue
  }
  const embedded = m[1].replace(/\n+$/, '')
  const actual = norm(readFileSync(scriptPath, 'utf8')).replace(/\n+$/, '')
  if (embedded !== actual) {
    errors.push(`内嵌安装脚本过期：${doc} 中的脚本与 ${script} 不一致（请同步更新文档内脚本）`)
  }
}

if (errors.length) {
  console.error(`文档同步自检失败（${errors.length} 项）：`)
  for (const e of errors) console.error(`  - ${e}`)
  process.exit(1)
}
console.log(`文档同步自检通过：${ps1.size} 个映射，${checked.size} 个文档链接，${SCRIPT_EMBEDS.length} 个内嵌脚本`)