#!/usr/bin/env node
/**
 * 分层护栏：`web/src` 的依赖方向只能由外向内。
 *
 * 层次（见 docs/frontend/前端技术方案.md「分层与模块边界」）：
 * - `core/`        传输原语（http / rawFetch / ws / uuid / safeRedirect / 密文前缀判定）。
 *                  只允许静态依赖 `core/`、`types/` 与第三方包；
 * - `api/`         后端交互用例层（REST 用例清单、上传编排）。只允许静态依赖
 *                  `api/`、`core/`、`types/` 与第三方包；应用能力走注入；
 * - `lib/`         客户端共享基础设施（clientIdentity / notice / storage / messageRules）。
 *                  只允许静态依赖 `lib/`、`core/`、`types/` 与第三方包；
 * - `stores/`      状态层：不得依赖 `components/`、`views/`、`router/`、`features/`；
 * - `composables/` 组合层：不得依赖 `components/`、`views/`、`router/`、`features/`；
 * - `components/`  组件层：不得依赖 `views/`、`router/`、`features/`；
 * - `views/` / `router/` / `features/` 应用顶层：可依赖以上各层；
 * - `optional/`    可选层：只允许被动态 import()，不得被任何目录静态依赖（例外登记在 ALLOW）。
 *
 * 动态 `import()` 与 `import type` 不受限制（前者天然分包，后者运行时擦除）。
 * `core/` 与 `api/` 的违规没有豁免通道；其他目录的静态引用可选层例外写在 ALLOW 里并注明原因，
 * 新增例外必须在 PR 里说明，避免静默退化。
 */
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { dirname, join, posix, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..')
const SRC = join(ROOT, 'web', 'src')

/** 允许静态引用可选层的非内核文件（相对 web/src）：{ 文件: 原因 }。 */
const ALLOW = {
  // E2EE 的会话密钥环需要同步调用 AES-GCM 信封（encryptContent / decryptContent 等）
  // 与零依赖字节工具（optional/e2ee/bytes.ts，原 core/codec/bytes.ts）。
  // optional/e2ee/message 只含 Web Crypto 调用、无第三方依赖；真正重的 noble 曲线在
  // identity / conversation，那两个仍走动态 import。把 message 也动态化会迫使 e2ee
  // store 的全部读写变异步，收益不抵风险。
  'stores/e2ee.ts': 'E2EE 状态层需要同步信封与字节工具',
}

/** 各层允许静态依赖的 `web/src` 顶层目录（白名单）；未列出的层沿用「顶层可依赖下层」不设限。 */
const LAYER_RULES = [
  {
    layer: 'core',
    allow: ['core', 'types'],
    reason: '内核只允许静态依赖 core/ 与 types/（传输原语不掺业务、应用层与可选层）',
  },
  {
    layer: 'api',
    allow: ['api', 'core', 'types'],
    reason: 'api 层只允许静态依赖 api/、core/ 与 types/；应用能力请改为注入（main.ts）',
  },
  {
    layer: 'lib',
    allow: ['lib', 'core', 'types'],
    reason: 'lib/ 共享基础设施只允许静态依赖 lib/、core/ 与 types/；UI 反馈等应用能力走注册/注入',
  },
  {
    layer: 'stores',
    allow: ['stores', 'api', 'core', 'lib', 'types', 'config', 'i18n', 'content'],
    reason: 'stores 状态层不得依赖 components / views / router / features（UI 提示走 lib/notice，纯规则放 lib/）',
  },
  {
    layer: 'composables',
    allow: ['composables', 'stores', 'api', 'core', 'lib', 'types', 'config', 'i18n', 'content'],
    reason: 'composables 组合层不得依赖 components / views / router / features（UI 提示走 lib/notice）',
  },
  {
    layer: 'components',
    allow: ['components', 'composables', 'stores', 'api', 'core', 'lib', 'types', 'config', 'i18n', 'content'],
    reason: 'components 组件层不得依赖 views / router / features（页面级编排留在 views/ 或路由层）',
  },
]

function walk(dir) {
  const out = []
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    if (statSync(full).isDirectory()) out.push(...walk(full))
    else if (/\.(ts|vue)$/.test(name)) out.push(full)
  }
  return out
}

/** 去掉注释，避免把注释里的示例代码当成真实依赖。 */
function stripComments(code) {
  return code.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
}

/**
 * 收集一个文件里所有静态 import/export ... from 语句的模块说明符。
 * 逐语句拼接（而不是一个大正则），因为多行具名 import 很常见：
 * 以 import/export 开头的行一直拼到出现 `from '…'` 为止。
 */
function staticImports(code) {
  const hits = []
  const lines = code.split('\n')
  for (let i = 0; i < lines.length; i += 1) {
    const head = lines[i].trim()
    if (!/^(import|export)\b/.test(head)) continue
    // 动态 import(...) / import.meta 不是静态依赖。
    if (/^(import|export)\s*\(/.test(head) || /^import\./.test(head)) continue
    let stmt = head
    let end = i
    while (!/\bfrom\s*['"]/.test(stmt) && end + 1 < lines.length && end - i < 30) {
      end += 1
      stmt += ' ' + lines[end].trim()
    }
    const m = stmt.match(/^(import|export)\s+(type\s+)?[\s\S]*?from\s*['"]([^'"]+)['"]/)
    if (m) hits.push({ spec: m[3], isType: Boolean(m[2]), stmt: `… from '${m[3]}'` })
    i = end
  }
  return hits
}

/**
 * 说明符解析到 `web/src` 下的顶层目录（`@/stores/x` → `stores`、`../i18n` → `i18n`）。
 * 第三方包或解析到 src 之外（如 `../../../package.json`）返回 null。
 */
function resolvedLayer(relFile, spec) {
  let resolved
  if (spec.startsWith('@/')) resolved = spec.slice(2)
  else if (spec.startsWith('.')) resolved = posix.normalize(posix.join(posix.dirname(relFile), spec))
  else return null
  if (resolved === '..' || resolved.startsWith('../')) return null
  return resolved.split('/')[0]
}

function topLayer(relFile) {
  return relFile.split('/')[0]
}

function ruleFor(relFile) {
  const layer = topLayer(relFile)
  return LAYER_RULES.find((r) => r.layer === layer) ?? null
}

const violations = []
const usedAllow = new Set()

for (const file of walk(SRC)) {
  const rel = relative(SRC, file).split('\\').join('/')
  // 测试文件不进产物（vitest 侧静态 import 可选层是为了直接验算法），不参与分层校验。
  if (rel.endsWith('.test.ts')) continue
  const rule = ruleFor(rel)
  for (const imp of staticImports(stripComments(readFileSync(file, 'utf8')))) {
    if (imp.isType) continue // import type / export type 运行时擦除
    const target = resolvedLayer(rel, imp.spec)
    if (imp.spec.startsWith('@/optional/')) {
      if (rel.startsWith('core/') || rel.startsWith('api/')) {
        violations.push({ rel, stmt: imp.stmt, reason: `${topLayer(rel)}/ 层禁止静态引用可选层（无豁免通道）` })
      } else if (ALLOW[rel]) {
        usedAllow.add(rel)
      } else {
        violations.push({
          rel,
          stmt: imp.stmt,
          reason: '禁止静态引用可选层（请用动态 import；确需同步请在 ALLOW 登记理由）',
        })
      }
      continue
    }
    if (rule && target !== null && !rule.allow.includes(target)) {
      violations.push({ rel, stmt: imp.stmt, reason: rule.reason })
    }
  }
}

if (violations.length) {
  console.error('✗ 分层校验发现违规静态引用：')
  for (const v of violations) {
    console.error(`  ${v.rel} ${v.stmt}`)
    console.error(`    ${v.reason}`)
  }
  console.error(
    '\n修复方式：可选层改用动态 import（const m = await import(\'@/optional/…\')）；应用能力改为注入（如 upload/deps.ts、lib/notice）；纯逻辑下沉 lib/；或在 ALLOW 里登记理由。',
  )
  process.exit(1)
}

const stale = Object.keys(ALLOW).filter((rel) => !usedAllow.has(rel))
if (stale.length) {
  console.warn('⚠ ALLOW 中这些豁免已失效（不再静态引用可选层），可以删掉：')
  for (const rel of stale) console.warn(`  ${rel}`)
}

console.log(
  '✓ 分层校验通过：core / api / lib 白名单内依赖，stores / composables / components 未反向依赖 UI、路由或业务模块',
)
const allowed = Object.keys(ALLOW).filter((rel) => usedAllow.has(rel))
if (allowed.length) {
  console.log('  已登记例外（静态引用 optional）：')
  for (const rel of allowed) console.log(`    ${rel}（${ALLOW[rel]}）`)
}
