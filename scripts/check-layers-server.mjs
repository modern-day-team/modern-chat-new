#!/usr/bin/env node
/**
 * 后端分层护栏：`server/internal` 的 Go 包依赖方向。
 *
 * 约束与 server/internal/README.md 一致（传输 → 业务 → 持久化单向）：
 * - `api/<domain>` 不得导入其它 api 包（跨域复用走 httpx / service / store 既有导出）；
 * - `service` 不得依赖 Gin 与传输层（api / router / middleware / ws）；
 * - `store` 不得依赖业务层（api / service / ws / router / middleware / plugin / serverplugin）或 gin / net/http；
 * - `model` 为叶子，不得导入任何其它 internal 包；
 * - `httpx` 只做共享 HTTP 工具，不得依赖业务 / 持久化 / 装配层；
 * - `ws` / `middleware` 不得依赖 `api` / `router`；
 * - 平台能力包（cluster / config / logx / metrics / textutil / version / passhash / bounded / avatar）
 *   不得依赖业务 / 装配层（metrics 读 model、store 用 config/avatar 等向下依赖允许）；
 * - `router` 是组合根，不设限；测试文件（`*_test.go`）不参与校验。
 *
 * 动态运行时注入 / 回调不属于包依赖，不受此脚本约束。
 */
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..')
const INTERNAL = join(ROOT, 'server', 'internal')
const goMod = readFileSync(join(ROOT, 'server', 'go.mod'), 'utf8')
const MODULE = (goMod.match(/^module\s+(\S+)/m) ?? [])[1]
if (!MODULE) {
  console.error('✗ 无法从 server/go.mod 解析 module 名')
  process.exit(1)
}
const PREFIX = `${MODULE}/internal/`

const top = (pkg) => pkg.split('/')[0]
const layerOf = (pkg) => (pkg.startsWith('api/') ? 'api' : top(pkg))

const PLATFORM = new Set([
  'cluster',
  'config',
  'logx',
  'metrics',
  'textutil',
  'version',
  'passhash',
  'bounded',
  'avatar',
])
const BUSINESS_OR_TRANSPORT = new Set([
  'api',
  'service',
  'store',
  'ws',
  'middleware',
  'router',
  'plugin',
  'serverplugin',
])

/** 规则返回 true 表示命中违规。to 为 internal 相对包路径（外部包为 null），imp 为完整 import。 */
const RULES = [
  {
    name: 'api 域间不得互相导入',
    match: (from) => layerOf(from) === 'api',
    check: (to) => to !== null && top(to) === 'api',
  },
  {
    name: 'service 不得依赖 Gin 或传输层',
    match: (from) => layerOf(from) === 'service',
    check: (to, imp) =>
      imp === 'github.com/gin-gonic/gin' ||
      (to !== null && ['api', 'router', 'middleware', 'ws'].includes(top(to))),
  },
  {
    name: 'store 不得依赖业务层或 HTTP 语义',
    match: (from) => layerOf(from) === 'store',
    check: (to, imp) =>
      imp === 'github.com/gin-gonic/gin' ||
      imp === 'net/http' ||
      (to !== null && ['api', 'service', 'ws', 'router', 'middleware', 'plugin', 'serverplugin'].includes(top(to))),
  },
  {
    name: 'model 不得依赖其它 internal 包',
    match: (from) => layerOf(from) === 'model',
    check: (to) => to !== null,
  },
  {
    name: 'httpx 不得依赖业务 / 持久化 / 装配层',
    match: (from) => layerOf(from) === 'httpx',
    check: (to) =>
      to !== null &&
      ['api', 'service', 'store', 'model', 'ws', 'router', 'middleware', 'plugin', 'serverplugin'].includes(top(to)),
  },
  {
    name: 'ws 不得依赖 api / router',
    match: (from) => layerOf(from) === 'ws',
    check: (to) => to !== null && ['api', 'router'].includes(top(to)),
  },
  {
    name: 'middleware 不得依赖 api / router',
    match: (from) => layerOf(from) === 'middleware',
    check: (to) => to !== null && ['api', 'router'].includes(top(to)),
  },
  {
    name: '平台能力包不得依赖业务 / 装配层',
    match: (from) => PLATFORM.has(top(from)),
    check: (to) => to !== null && BUSINESS_OR_TRANSPORT.has(top(to)),
  },
]

function walk(dir) {
  const out = []
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    if (statSync(full).isDirectory()) out.push(...walk(full))
    else if (name.endsWith('.go') && !name.endsWith('_test.go')) out.push(full)
  }
  return out
}

function goImports(text) {
  const src = text.replace(/\/\*[\s\S]*?\*\//g, '')
  const out = []
  for (const m of src.matchAll(/\bimport\s*\(([\s\S]*?)\)/g)) {
    for (const s of m[1].matchAll(/"([^"]+)"/g)) out.push(s[1])
  }
  for (const m of src.matchAll(/^\s*import\s+(?:[\w.]+\s+)?"([^"]+)"/gm)) out.push(m[1])
  return out
}

const violations = []
let fileCount = 0
for (const file of walk(INTERNAL)) {
  const rel = relative(INTERNAL, file).replace(/\\/g, '/')
  if (!rel.includes('/')) continue
  fileCount += 1
  const pkg = rel.split('/').slice(0, -1).join('/')
  const rules = RULES.filter((r) => r.match(pkg))
  if (!rules.length) continue
  for (const imp of goImports(readFileSync(file, 'utf8'))) {
    const to = imp.startsWith(PREFIX) ? imp.slice(PREFIX.length) : null
    for (const rule of rules) {
      if (rule.check(to, imp)) {
        violations.push({ file: `server/internal/${rel}`, pkg, imp, rule: rule.name })
      }
    }
  }
}

if (violations.length) {
  console.error('✗ 后端分层校验发现违规依赖：')
  for (const v of violations) {
    console.error(`  ${v.file}（${v.pkg}）→ ${v.imp}`)
    console.error(`    ${v.rule}`)
  }
  console.error('\n约束见 server/internal/README.md：跨域复用走 httpx / service，业务规则留 service，store 不返回 HTTP 语义。')
  process.exit(1)
}

console.log(
  `✓ 后端分层校验通过（${fileCount} 个 Go 文件）：api 域间无互导，service 无 Gin/传输层依赖，store 无 HTTP 语义或业务依赖，平台包无业务依赖`,
)
