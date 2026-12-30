#!/usr/bin/env node
/**
 * 内核分层护栏：`web/src/core/**` 是内核，`web/src/optional/**` 是可选层。
 *
 * 约定（见 docs/frontend/前端技术方案.md「内核 / 可选层分层」）：
 * - 内核**不得静态** import 可选层，否则可选层会被拖进主包，内核又变厚；
 * - 内核**不得静态** import 应用层（stores / composables / i18n / components / views /
 *   features / router），依赖方向恒为「应用 → 内核」，否则会形成循环依赖；
 * - 可选层可以静态依赖内核（方向只能由外向内）；
 * - 动态 `import()` 与 `import type` 不受限制（前者天然分包，后者运行时擦除）。
 *
 * `core/**` 的违规没有豁免通道；`core/` 以外的例外写在 ALLOW 里并注明原因，
 * 新增例外必须在 PR 里说明，避免静默退化。
 */
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { dirname, join, posix, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..')
const SRC = join(ROOT, 'web', 'src')

/** 允许静态引用可选层的非内核文件（相对 web/src）：{ 文件: 原因 }。 */
const ALLOW = {
  // E2EE 的会话密钥环需要同步调用 AES-GCM 信封（encryptContent / decryptContent 等）。
  // optional/e2ee/message 只含 Web Crypto 调用、无第三方依赖；真正重的 noble 曲线在
  // identity / conversation，那两个仍走动态 import。把 message 也动态化会迫使 e2ee
  // store 的全部读写变异步，收益不抵风险。
  'stores/e2ee.ts': 'E2EE 状态层需要同步信封工具',
}

/** 应用层顶层目录：内核目录不得静态引用它们（@/ 别名或相对路径都算）。 */
const APP_LAYER_DIRS = ['stores', 'composables', 'components', 'views', 'features', 'router', 'i18n']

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

/** 说明符是否解析到应用层顶层目录（@/stores/x、../i18n 等）；类型/第三方包不算。 */
function resolvesToAppLayer(relFile, spec) {
  let resolved
  if (spec.startsWith('@/')) resolved = spec.slice(2)
  else if (spec.startsWith('.')) resolved = posix.normalize(posix.join(posix.dirname(relFile), spec))
  else return false
  return APP_LAYER_DIRS.some(dir => resolved === dir || resolved.startsWith(`${dir}/`))
}

const violations = []
const usedAllow = new Set()

for (const file of walk(SRC)) {
  const rel = relative(SRC, file).split('\\').join('/')
  // 测试文件不进产物（vitest 側静态 import 可选层是为了直接验算法），不参与分层校验。
  if (rel.endsWith('.test.ts')) continue
  for (const imp of staticImports(stripComments(readFileSync(file, 'utf8')))) {
    if (imp.isType) continue // import type / export type 运行时擦除
    if (imp.spec.startsWith('@/optional/')) {
      const target = imp.spec.slice('@/optional/'.length)
      if (rel.startsWith('core/')) {
        violations.push({ rel, stmt: imp.stmt, reason: '内核目录禁止静态引用可选层（无豁免通道）' })
      } else if (ALLOW[rel]) {
        usedAllow.add(rel)
      } else {
        violations.push({ rel, stmt: imp.stmt, reason: '未登记的静态引用' })
      }
    }
    if (rel.startsWith('core/') && resolvesToAppLayer(rel, imp.spec)) {
      violations.push({
        rel,
        stmt: imp.stmt,
        reason: `内核目录禁止静态引用应用层（${APP_LAYER_DIRS.join(' / ')}），请改为注入或下沉到上层`,
      })
    }
  }
}

if (violations.length) {
  console.error('✗ 内核分层校验发现违规静态引用：')
  for (const v of violations) {
    console.error(`  ${v.rel} ${v.stmt}`)
    console.error(`    ${v.reason}`)
  }
  console.error(
    '\n可选层改用动态 import：const m = await import(\'@/optional/…\')；应用层能力改为注入（如 upload/deps.ts）；或在 ALLOW 里登记理由。',
  )
  process.exit(1)
}

const stale = Object.keys(ALLOW).filter((rel) => !usedAllow.has(rel))
if (stale.length) {
  console.warn('⚠ ALLOW 中这些豁免已失效（不再静态引用可选层），可以删掉：')
  for (const rel of stale) console.warn(`  ${rel}`)
}

console.log('✓ 内核分层校验通过：web/src/core 未静态依赖 web/src/optional 与应用层')
const allowed = Object.keys(ALLOW).filter((rel) => usedAllow.has(rel))
if (allowed.length) {
  console.log('  已登记例外（都在 stores/，不属于内核目录）：')
  for (const rel of allowed) console.log(`    ${rel}（${ALLOW[rel]}）`)
}