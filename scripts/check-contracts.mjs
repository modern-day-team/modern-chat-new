#!/usr/bin/env node
/**
 * 跨端契约自检：金样本指纹 + 版本一致性 + WS 帧与 proto.ts 同步。
 *
 * 用法：
 *   node scripts/check-contracts.mjs          生成/刷新 contracts/*.sha256
 *   node scripts/check-contracts.mjs --check  只读校验（CI 使用）
 *
 * 指纹按 LF 归一化后计算，避免 Windows CRLF 与 Linux LF 互相漂移。
 */
import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const contractsDir = join(root, 'contracts')
const FILES = ['ws-frames.json', 'rest-samples.json']
const check = process.argv.includes('--check')
const errors = []

function read(name) {
  return readFileSync(join(contractsDir, name), 'utf8')
}

function normalized(text) {
  return text.replace(/\r\n/g, '\n')
}

function sha256(text) {
  return createHash('sha256').update(normalized(text)).digest('hex')
}

for (const name of FILES) {
  const text = read(name)
  const hash = sha256(text)
  const fingerprintPath = join(contractsDir, `${name}.sha256`)
  if (check) {
    let expected = ''
    try {
      expected = readFileSync(fingerprintPath, 'utf8').trim()
    } catch {
      errors.push(`${name}.sha256 缺失，请运行 node scripts/check-contracts.mjs`)
      continue
    }
    if (expected !== `${hash}  ${name}`) errors.push(`${name} 指纹不匹配：${expected} != ${hash}  ${name}`)
  } else {
    writeFileSync(fingerprintPath, `${hash}  ${name}\n`, 'utf8')
  }
}

const rest = JSON.parse(read('rest-samples.json'))
const changelog = readFileSync(join(root, 'CHANGELOG.md'), 'utf8')
const release = changelog.match(/^## \[(\d+\.\d+\.\d+)\]/m)?.[1]
if (!release) {
  errors.push('CHANGELOG.md 找不到最新正式版本')
} else if (rest.endpoints['GET /api/client/version']?.version !== release) {
  errors.push(`rest-samples.json 版本 ${rest.endpoints['GET /api/client/version']?.version} 与 CHANGELOG ${release} 不一致；跨端版本协商会失准`)
}

const proto = readFileSync(join(root, 'web/src/types/proto.ts'), 'utf8')
const frames = JSON.parse(read('ws-frames.json'))
const frameTypes = new Set()
for (const frame of Object.values(frames.clientToServer ?? {})) frameTypes.add(frame.type)
for (const list of Object.values(frames.serverToClient ?? {})) {
  if (Array.isArray(list)) for (const frame of list) frameTypes.add(frame.type)
  else if (list?.type) frameTypes.add(list.type)
}
// proto.ts 里同一 type 可能出现在联合字面量中（type: 'call.reject' | 'call.accept'），
// 因此只检查类型字符串本身是否出现，而不是完整的 `type: "..."` 片段。
const missing = [...frameTypes].filter(
  (type) => typeof type === 'string' && !proto.includes(`'${type}'`) && !proto.includes(`"${type}"`),
)
if (missing.length) errors.push(`proto.ts 缺少金样本中的帧类型：${missing.join(', ')}`)

if (errors.length) {
  console.error('契约自检失败：')
  for (const e of errors) console.error(`  - ${e}`)
  process.exit(1)
}
console.log(check ? '契约自检通过：指纹、版本与 WS 帧一致' : '契约指纹已更新')
