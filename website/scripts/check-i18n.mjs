#!/usr/bin/env node
/**
 * 官网 i18n 文案自检：vue-i18n 把 `@` / `|` 当作特殊语法，
 * 未转义会让整页在运行时白屏（DEV 下才有编译自检，CI 原先覆盖不到）。
 *
 * 用 {'@'} / {'|'} 显式转义字面量；本脚本在 CI 对 zh/en 全量 key 做同样检查。
 */
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const messages = JSON.parse(readFileSync(join(root, 'src/i18n/messages.clean.json'), 'utf8'))
const errors = []
const ESCAPED = /\{'[^']*'\}/g

function walk(obj, path = '') {
  for (const [key, value] of Object.entries(obj)) {
    const next = path ? `${path}.${key}` : key
    if (typeof value === 'string') {
      const cleaned = value.replace(ESCAPED, '')
      if (cleaned.includes('@')) errors.push(`${next} 含未转义的 @`)
      if (cleaned.includes('|')) errors.push(`${next} 含未转义的 |（复数分隔符）`)
    } else if (value && typeof value === 'object') {
      walk(value, next)
    }
  }
}

for (const [lang, dict] of Object.entries(messages)) walk(dict, lang)

if (errors.length) {
  console.error('官网 i18n 自检失败：')
  for (const e of errors) console.error(`  - ${e}`)
  process.exit(1)
}
console.log('官网 i18n 自检通过：zh/en 文案无未转义特殊字符')
